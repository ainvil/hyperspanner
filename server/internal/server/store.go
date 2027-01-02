package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ainvil/hyperspanner/internal/bundle"
	"github.com/ainvil/hyperspanner/internal/wire"
)

// store is the database. Times come from its clock only.
type store struct {
	db     *pgxpool.Pool
	issuer string // the login provider that the `sub`s belong to
}

// App is one signed-in app of a person, or a browser in which they have signed in to the pages.
type App struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
	Used    time.Time `json:"used"`

	owner string
}

// Machine is one machine of a person, with at most one runner.
type Machine struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
	// UnusedToken: a runner can still join with the machine's last token.
	UnusedToken bool `json:"unusedToken"`
	// ReachesOthers: the person lets its runner connect to their other machines.
	ReachesOthers bool `json:"reachesOthers"`
	// The database does not know these three, nor Needs. SameKey: the server has just refused a second runner with the machine's key.
	Connected bool    `json:"connected"`
	SameKey   bool    `json:"sameKey"`
	Update    *Update `json:"update"` // nil if the runner has the server's version, or does not update itself

	backendFields
	// Deletion is nil unless somebody has asked for it. Only a machine that the server has made has one.
	Deletion *Deletion `json:"deletion"`
	// Setup is nil until the runner has said how far it is with the person's repo and personal/.
	Setup *Setup `json:"setup"`

	setup *wire.Setup // as the runner has said it
	main  []string    // the hashes of the person's folder personal/ and of the shared ones, or nil without a repo

	owner string
	short string // the name for its web addresses
	kept  bool   // the person has said no to an agent that asked to delete it, and no agent has asked since
}

// Update is how a runner stands that updates itself to the server's version.
type Update struct {
	Version string `json:"version"`
	Error   string `json:"error,omitempty"` // why the update failed, or empty while it runs
}

// signin is an app that waits for its token.
type signin struct {
	person    string
	sub       string
	appName   string
	challenge string
}

// Each file brings the tables from the version before its number to that number.
//
//go:embed schema/*.sql
var schema embed.FS

const schemaVersion = 27

func openStore(ctx context.Context, url, issuer string) (*store, error) {
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("HYPERSPANNER_DATABASE_URL: %w", err)
	}
	s := &store{db, issuer}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("could not bring the database up to date: %w", err)
	}
	return s, nil
}

func (s *store) migrate(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// Another server that starts at the same time waits here. The number is an arbitrary one.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7203118)`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_version (version integer NOT NULL)`); err != nil {
			return err
		}
		var version int
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM schema_version`).Scan(&version); err != nil {
			return err
		}
		if version > schemaVersion {
			return fmt.Errorf("its tables have version %d, and this server knows version %d. A newer version of the server has changed them, and they cannot go back. "+
				"Run that version again, or restore a backup of the database from before the update", version, schemaVersion)
		}
		for version < schemaVersion {
			version++
			sql, err := schema.ReadFile(fmt.Sprintf("schema/%d.sql", version))
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return fmt.Errorf("version %d: %w", version, err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO schema_version VALUES ($1)`, version); err != nil {
				return err
			}
		}
		return nil
	})
}

// newSecret makes a token, a key or a code.
func newSecret() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// hash is the only form in which the database holds a secret.
func hash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

// addSignin keeps a sign-in until the person confirms it, for ten minutes at most.
func (s *store) addSignin(ctx context.Context, in signin, secret, state string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM signins WHERE expires <= now()`); err != nil {
			return err
		}
		person, err := s.person(ctx, tx, in.sub)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO signins (secret_hash, state_hash, person, app_name, challenge, expires)
			VALUES ($1, $2, $3, $4, $5, now() + interval '10 minutes')`,
			hash(secret), hash(state), person, in.appName, in.challenge)
		return err
	})
}

// person returns the ID of the person with this `sub`, who can be a new one.
func (s *store) person(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, sub string) (id string, err error) {
	err = db.QueryRow(ctx, `
		INSERT INTO people (issuer, sub) VALUES ($1, $2)
		ON CONFLICT (issuer, sub) DO UPDATE SET sub = excluded.sub RETURNING id`, s.issuer, sub).Scan(&id)
	return id, err
}

var errNoSignin = errors.New("there is no such sign-in, or it has ended")

// confirmSignin replaces the secret of the confirmation page with the app's code, which ends after a minute.
func (s *store) confirmSignin(ctx context.Context, secret, state, code string) error {
	changed, err := s.db.Exec(ctx, `
		UPDATE signins SET secret_hash = $3, confirmed = true, expires = now() + interval '1 minute'
		WHERE secret_hash = $1 AND state_hash = $2 AND NOT confirmed AND expires > now()`, hash(secret), hash(state), hash(code))
	if err == nil && changed.RowsAffected() == 0 {
		err = errNoSignin
	}
	return err
}

// takeSignin ends the sign-in that the code belongs to, so the code works once.
func (s *store) takeSignin(ctx context.Context, code string) (signin, error) {
	var in signin
	err := s.db.QueryRow(ctx, `
		DELETE FROM signins USING people
		WHERE secret_hash = $1 AND confirmed AND expires > now() AND people.id = person
		RETURNING people.id, sub, app_name, challenge`, hash(code)).Scan(&in.person, &in.sub, &in.appName, &in.challenge)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errNoSignin
	}
	return in, err
}

const appColumns = `apps.id, apps.name, apps.created, apps.used, apps.owner`

func scanApp(row pgx.CollectableRow) (App, error) {
	var a App
	err := row.Scan(&a.ID, &a.Name, &a.Created, &a.Used, &a.owner)
	return a, err
}

// addApp adds an app, or a browser, whose token is the secret in its cookie.
func (s *store) addApp(ctx context.Context, owner, name, token string, browser bool) (App, error) {
	rows, _ := s.db.Query(ctx, `
		INSERT INTO apps (owner, name, token_hash, browser) VALUES ($1, $2, $3, $4) RETURNING `+appColumns,
		owner, name, hash(token), browser)
	return pgx.CollectExactlyOneRow(rows, scanApp)
}

// live is the condition for an app whose token works.
const live = `apps.removed IS NULL AND apps.used > now() - CASE WHEN apps.browser THEN interval '30 days' ELSE interval '90 days' END`

// useToken returns the app with this token and notes that it was used, or returns the refusal of the token.
// The secret of a browser is not the token of an app, and the other way around.
func (s *store) useToken(ctx context.Context, token string, browser bool, allowed []string) (App, error) {
	rows, _ := s.db.Query(ctx, `
		UPDATE apps SET used = now() FROM people
		WHERE token_hash = $1 AND `+live+` AND people.id = owner AND issuer = $2 AND sub = ANY($3) AND browser = $4
		RETURNING `+appColumns, hash(token), s.issuer, allowed, browser)
	app, err := pgx.CollectExactlyOneRow(rows, scanApp)
	if !errors.Is(err, pgx.ErrNoRows) {
		return app, err
	}
	var removed, isLive bool
	err = s.db.QueryRow(ctx, `SELECT removed IS NOT NULL, `+live+` FROM apps WHERE token_hash = $1 AND browser = $2`, hash(token), browser).
		Scan(&removed, &isLive)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return App{}, refusedUnknown
	case err != nil:
		return App{}, err
	case removed:
		return App{}, refusedRemoved
	case !isLive:
		return App{}, refusedExpired
	}
	return App{}, refusedPerson
}

func (s *store) apps(ctx context.Context, owner string) ([]App, error) {
	rows, _ := s.db.Query(ctx, `
		SELECT `+appColumns+` FROM apps WHERE owner = $1 AND `+live+` ORDER BY created, id`, owner)
	return pgx.CollectRows(rows, scanApp)
}

// removeApp also finds an app that is removed already, so that a repeated request ends like the first.
func (s *store) removeApp(ctx context.Context, owner, id string) (App, error) {
	rows, _ := s.db.Query(ctx, `
		UPDATE apps SET removed = coalesce(removed, now())
		WHERE owner = $1 AND id::text = $2 RETURNING `+appColumns, owner, id)
	app, err := pgx.CollectExactlyOneRow(rows, scanApp)
	if errors.Is(err, pgx.ErrNoRows) {
		err = refusedNoApp
	}
	return app, err
}

const machineColumns = `machines.id, machines.name, machines.created, coalesce(machines.token_expires > now(), false), machines.reaches_others, machines.owner,
	machines.backend, machines.size, machines.wanted, machines.state, machines.error, machines.sleep_after, machines.deletion, machines.kept, machines.setup->'machine',
	(SELECT ARRAY[personal, coalesce(shared, '')] FROM repos WHERE repos.owner = machines.owner), coalesce(machines.short_name, '')`

// columns is where machineColumns go.
func (m *Machine) columns() []any {
	return []any{&m.ID, &m.Name, &m.Created, &m.UnusedToken, &m.ReachesOthers, &m.owner,
		&m.Backend, &m.Size, &m.Wanted, &m.State, &m.Error, &m.SleepAfter, &m.Deletion, &m.kept, &m.setup, &m.main, &m.short}
}

func scanMachine(row pgx.CollectableRow) (Machine, error) {
	var m Machine
	err := row.Scan(m.columns()...)
	if len(m.main) == 2 {
		m.Setup = setupFor(m.setup, m.main[0], m.main[1])
	} else {
		m.Setup = setupFor(m.setup, "", "")
	}
	return m, err
}

// oneMachine runs a query about one of a person's machines.
func (s *store) oneMachine(ctx context.Context, sql string, args ...any) (Machine, error) {
	rows, _ := s.db.Query(ctx, sql, args...)
	m, err := pgx.CollectExactlyOneRow(rows, scanMachine)
	if errors.Is(err, pgx.ErrNoRows) {
		err = refusedNoMachine
	}
	return m, err
}

func (s *store) addMachine(ctx context.Context, owner, name, token string) (Machine, error) {
	return s.oneMachine(ctx, `
		INSERT INTO machines (owner, name, short_name, token_hash, token_expires) VALUES ($1, $2, new_short_name($2), $3, now() + interval '10 minutes')
		RETURNING `+machineColumns, owner, name, hash(token))
}

// createMachine makes an entry for a machine of a backend, if the server has made fewer than max.
// The attempt is empty for a person's request. A repeat of an agent's gets the same machine again, which can be removed already.
func (s *store) createMachine(ctx context.Context, owner, name, backend string, size Size, max int, attempt string) (m Machine, made bool, err error) {
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// Two requests at the same time must not both take the last place. The number is an arbitrary one.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7203119)`); err != nil {
			return err
		}
		if attempt != "" {
			var id string
			err := tx.QueryRow(ctx, `SELECT id FROM machines WHERE owner = $1 AND attempt = $2`, owner, attempt).Scan(&id)
			if err == nil {
				rows, _ := tx.Query(ctx, `SELECT `+machineColumns+` FROM machines WHERE id = $1 AND removed IS NULL`, id)
				if m, err = pgx.CollectExactlyOneRow(rows, scanMachine); errors.Is(err, pgx.ErrNoRows) {
					err = refusedNoMachine
				}
				return err
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		var all int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM machines WHERE backend IS NOT NULL AND removed IS NULL`).Scan(&all); err != nil {
			return err
		}
		if all >= max {
			return refusedTooMany(max)
		}
		rows, _ := tx.Query(ctx, `
			INSERT INTO machines (owner, name, short_name, backend, size, wanted, state, attempt) VALUES ($1, $2, new_short_name($2), $3, $4, 'running', 'creating', nullif($5, ''))
			RETURNING `+machineColumns, owner, name, backend, size, attempt)
		m, err = pgx.CollectExactlyOneRow(rows, scanMachine)
		made = true
		return err
	})
	return m, made, err
}

// createdBy returns the machines of a backend, of all people.
func (s *store) createdBy(ctx context.Context, backend string) ([]Machine, error) {
	rows, _ := s.db.Query(ctx, `
		SELECT `+machineColumns+` FROM machines WHERE backend = $1 AND removed IS NULL ORDER BY created, id`, backend)
	return pgx.CollectRows(rows, scanMachine)
}

func (s *store) createdMachine(ctx context.Context, id string) (Machine, error) {
	return s.oneMachine(ctx, `SELECT `+machineColumns+` FROM machines WHERE id = $1 AND removed IS NULL`, id)
}

// wantMachine also forgets the last error, so that the next one is of the new request.
func (s *store) wantMachine(ctx context.Context, owner, id, wanted string) (Machine, error) {
	return s.oneMachine(ctx, `
		UPDATE machines SET wanted = $3, error = NULL
		WHERE owner = $1 AND id = $2 AND removed IS NULL RETURNING `+machineColumns, owner, id, wanted)
}

// wakeMachine has a machine run. It changes nothing if that is wanted already, so the last error stays.
func (s *store) wakeMachine(ctx context.Context, owner, id string) (Machine, error) {
	return s.oneMachine(ctx, `
		UPDATE machines SET wanted = 'running', error = CASE WHEN wanted = 'running' THEN error END
		WHERE owner = $1 AND id = $2 AND removed IS NULL RETURNING `+machineColumns, owner, id)
}

// awakeMachine is one that runs and should run. After is the time in minutes after which it goes to sleep, or 0.
type awakeMachine struct {
	ID, Owner string
	After     int
}

func (s *store) sleepTimes(ctx context.Context, backend string) ([]awakeMachine, error) {
	rows, _ := s.db.Query(ctx, `
		SELECT machines.id, owner, coalesce(machines.sleep_after, people.sleep_after)
		FROM machines JOIN people ON people.id = owner
		WHERE backend = $1 AND state = 'running' AND wanted = 'running' AND removed IS NULL AND NOT `+deletionRuns+`
			AND deletion->>'step' IS DISTINCT FROM 'checking'`, backend)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[awakeMachine])
}

func (s *store) sleepAfter(ctx context.Context, person string) (after sleepTime, err error) {
	err = s.db.QueryRow(ctx, `SELECT sleep_after FROM people WHERE id = $1`, person).Scan(&after)
	return after, err
}

func (s *store) setSleepAfter(ctx context.Context, person string, after sleepTime) error {
	_, err := s.db.Exec(ctx, `UPDATE people SET sleep_after = $2 WHERE id = $1`, person, after)
	return err
}

// setSleepAfterOf sets the time of one machine that the server has made, or takes it away if it is nil.
func (s *store) setSleepAfterOf(ctx context.Context, owner, id string, after *sleepTime) (Machine, error) {
	return s.oneMachine(ctx, `
		UPDATE machines SET sleep_after = $3
		WHERE owner = $1 AND id::text = $2 AND removed IS NULL RETURNING `+machineColumns, owner, id, after)
}

// tokenForCreate gives a machine the token for its next create, unless it has joined or is being deleted.
func (s *store) tokenForCreate(ctx context.Context, id, token string, works time.Duration) error {
	_, err := s.oneMachine(ctx, `
		UPDATE machines SET token_hash = $2, token_expires = now() + $3::interval
		WHERE id = $1 AND state = 'creating' AND removed IS NULL AND NOT `+deletionRuns+` RETURNING `+machineColumns, id, hash(token), works)
	return err
}

// noteStart is for before the backend starts a machine.
func (s *store) noteStart(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `UPDATE machines SET starting = true WHERE id = $1`, id)
	return err
}

// noteAction takes a machine from one state to the next, unless it has joined meanwhile.
// A machine that joins after some tries keeps the last problem until then.
func (s *store) noteAction(ctx context.Context, id, from, to, problem string) error {
	_, err := s.db.Exec(ctx, `
		UPDATE machines SET state = $3::text,
			error = CASE WHEN $4::text <> '' THEN $4::text WHEN $3::text = 'joining' THEN error END,
			starting = starting AND $4::text <> ''
		WHERE id = $1 AND state = $2 AND removed IS NULL`, id, from, to, problem)
	return err
}

// noteListed takes over the state from the backend's list, or an empty one for a machine that is not in it.
// If a stopped machine runs without a start of the server's own, somebody else has started it, so the server lets it run.
// A list says nothing about a create that has not worked. If a machine that has to join does not run, it needs another create.
func (s *store) noteListed(ctx context.Context, id, state string) (Machine, error) {
	return s.oneMachine(ctx, `
		UPDATE machines SET
			state = CASE
				WHEN state = 'creating' THEN state
				WHEN $2::text = '' THEN 'gone'
				WHEN key_hash IS NOT NULL THEN $2::text
				WHEN $2::text = 'running' THEN 'joining'
				ELSE 'creating' END,
			wanted = CASE WHEN key_hash IS NOT NULL AND $2::text = 'running' AND state IN ('stopped', 'gone') AND NOT starting THEN 'running' ELSE wanted END,
			starting = false,
			error = CASE WHEN key_hash IS NOT NULL AND $2::text = wanted AND NOT `+deletionRuns+` THEN NULL ELSE error END
		WHERE id = $1 AND removed IS NULL RETURNING `+machineColumns, id, state)
}

// renewToken gives a machine a new token in place of its last one. Its key works until a runner uses the token.
func (s *store) renewToken(ctx context.Context, owner, id, token string) (Machine, error) {
	return s.oneMachine(ctx, `
		UPDATE machines SET token_hash = $3, token_expires = now() + interval '10 minutes'
		WHERE owner = $1 AND id::text = $2 AND removed IS NULL RETURNING `+machineColumns, owner, id, hash(token))
}

func (s *store) machine(ctx context.Context, owner, id string) (Machine, error) {
	return s.oneMachine(ctx, `
		SELECT `+machineColumns+` FROM machines WHERE owner = $1 AND id::text = $2 AND removed IS NULL`, owner, id)
}

func (s *store) machines(ctx context.Context, owner string) ([]Machine, error) {
	rows, _ := s.db.Query(ctx, `
		SELECT `+machineColumns+` FROM machines WHERE owner = $1 AND removed IS NULL ORDER BY created, id`, owner)
	return pgx.CollectRows(rows, scanMachine)
}

// changeMachine changes what is not nil.
func (s *store) changeMachine(ctx context.Context, owner, id string, name *string, reachesOthers *bool) (Machine, error) {
	return s.oneMachine(ctx, `
		UPDATE machines SET name = coalesce($3, name), reaches_others = coalesce($4, reaches_others)
		WHERE owner = $1 AND id::text = $2 AND removed IS NULL RETURNING `+machineColumns, owner, id, name, reachesOthers)
}

// removeMachine also finds a machine that is removed already, as removeApp does. If it was still there, removed is true.
// It refuses one that the server has made and that may still exist, unless the backend has deleted it or the person gives it up.
// Of such a machine, the list of archived sessions stays.
// The links of its folders and the requests for them end, as after unlinkPlugin, and its projects are on no machine.
func (s *store) removeMachine(ctx context.Context, owner, id string, deleted bool) (m Machine, removed bool, err error) {
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var list []byte
		// The next statement sees only what was there when it began. So wait here for a folder or a project that comes to the machine just now.
		err := tx.QueryRow(ctx, `SELECT CASE WHEN backend IS NOT NULL THEN sessions END, removed IS NULL FROM machines WHERE owner = $1 AND id::text = $2 FOR UPDATE`, owner, id).Scan(&list, &removed)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if list, err = onlyArchived(list); err != nil {
			return err
		}
		rows, _ := tx.Query(ctx, `
			WITH ended AS (
				UPDATE machines SET removed = coalesce(removed, now()), token_hash = NULL, token_expires = NULL, deletion = NULL, setup = NULL, update_asked = '', sessions = $4::json
				WHERE owner = $1 AND id::text = $2 AND (backend IS NULL OR state = 'gone' OR removed IS NOT NULL OR $3) RETURNING *
			), unlinked AS (
				DELETE FROM linked_folders USING ended WHERE linked_folders.machine = ended.id
			), unasked AS (
				DELETE FROM link_requests USING ended WHERE link_requests.machine = ended.id
			), emptied AS (
				DELETE FROM project_machines USING ended WHERE project_machines.machine = ended.id)
			SELECT `+machineColumns+` FROM ended AS machines`, owner, id, deleted, list)
		m, err = pgx.CollectExactlyOneRow(rows, scanMachine)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err := s.machine(ctx, owner, id); err != nil {
			return Machine{}, false, err
		}
		err = refusedExists
	}
	return m, removed, err
}

// onlyArchived takes all but the archived sessions out of a machine's list, and returns nil if there are none.
// PostgreSQL itself cannot do that: its functions refuse a text with the character U+0000, which a title can have.
func onlyArchived(list []byte) ([]byte, error) {
	if list == nil {
		return nil, nil
	}
	var all struct {
		Archived []json.RawMessage `json:"archived"`
	}
	if err := json.Unmarshal(list, &all); err != nil || len(all.Archived) == 0 {
		return nil, err
	}
	return json.Marshal(all)
}

var errNotAny = errors.New("the machine has no such deletion any more")

// startDeletion begins a deletion, or an agent's request for one. If the server is to look at the machine, that has to run.
// During a deletion, nobody else may join as it. A machine that has never joined has no session, so there is nothing to look at.
func (s *store) startDeletion(ctx context.Context, m Machine, d Deletion) (Machine, error) {
	return s.oneMachine(ctx, `
		UPDATE machines SET
			deletion = CASE WHEN $3 AND state IN ('creating', 'joining') THEN jsonb_set($2::jsonb, '{step}', '"deleting"') ELSE $2::jsonb END,
			wanted = CASE WHEN $4 THEN 'running' ELSE wanted END,
			error = CASE WHEN $4 THEN NULL ELSE error END,
			kept = kept AND $2::jsonb->>'by' IS NULL,
			token_hash = CASE WHEN $3 THEN NULL ELSE token_hash END,
			token_expires = CASE WHEN $3 THEN NULL ELSE token_expires END
		WHERE id = $1 AND removed IS NULL RETURNING `+machineColumns, m.ID, d, d.Step == stepLooking, d.Step == stepLooking || d.Step == stepChecking)
}

// stepDeletion takes the machine's deletion to another step, unless somebody has given it up. A list that is not nil replaces that of the sessions.
// It returns the list before.
func (s *store) stepDeletion(ctx context.Context, m Machine, step string, loss *Loss, list []byte) (before []byte, err error) {
	d := *m.Deletion
	d.Step, d.Loss = step, loss
	err = s.db.QueryRow(ctx, `
		UPDATE machines SET deletion = $3, sessions = coalesce($4::json, machines.sessions), error = NULL
		FROM (SELECT id, sessions FROM machines WHERE id = $1 FOR UPDATE) AS last
		WHERE machines.id = last.id AND deletion->>'id' = $2 AND deletion->>'step' IN ('checking', 'looking', 'archiving') AND removed IS NULL
		RETURNING last.sessions`, m.ID, d.ID, d, list).Scan(&before)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errNotAny
	}
	return before, err
}

// cancelDeletion also takes a machine that has no deletion, as for a repeated request.
func (s *store) cancelDeletion(ctx context.Context, owner, id string) (Machine, error) {
	m, err := s.oneMachine(ctx, `
		UPDATE machines SET deletion = NULL, kept = kept OR deletion->>'by' IS NOT NULL
		WHERE owner = $1 AND id::text = $2 AND removed IS NULL AND coalesce(deletion->>'step' <> 'deleting', true) RETURNING `+machineColumns, owner, id)
	if errors.Is(err, refusedNoMachine) {
		if _, err := s.machine(ctx, owner, id); err != nil {
			return Machine{}, err
		}
		err = refusedDeleting
	}
	return m, err
}

// deletedMachine is one that the server had made, with its archived sessions as its runner had sent them.
type deletedMachine struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Removed  time.Time         `json:"removed"`
	Sessions []json.RawMessage `json:"sessions"`
}

// archivedSessions returns those of the machines that are removed, the last one first.
func (s *store) archivedSessions(ctx context.Context, owner string) ([]deletedMachine, error) {
	rows, _ := s.db.Query(ctx, `
		SELECT id, name, removed, sessions FROM machines
		WHERE owner = $1 AND removed IS NOT NULL AND sessions IS NOT NULL ORDER BY machines.removed DESC, id`, owner)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (m deletedMachine, err error) {
		var list []byte
		if err := row.Scan(&m.ID, &m.Name, &m.Removed, &list); err != nil {
			return m, err
		}
		var kept struct{ Archived []json.RawMessage }
		err = json.Unmarshal(list, &kept)
		m.Sessions = kept.Archived
		return m, err
	})
}

// takeToken uses up the token, and replaces the key of its machine.
// The runner may be on another computer than the last one, and the person has not let that one reach the other machines.
// Only the first runner of a machine that the server has made is where the person expects it.
func (s *store) takeToken(ctx context.Context, token, key string, allowed []string) (Machine, error) {
	m, err := s.oneMachine(ctx, `
		UPDATE machines SET key_hash = $2, token_hash = NULL, token_expires = NULL,
			reaches_others = reaches_others AND backend IS NOT NULL AND key_hash IS NULL,
			state = CASE WHEN state IN ('creating', 'joining') THEN 'running' ELSE state END,
			error = CASE WHEN state IN ('creating', 'joining') THEN NULL ELSE error END
		FROM people
		WHERE token_hash = $1 AND token_expires > now() AND removed IS NULL
			AND people.id = owner AND issuer = $3 AND sub = ANY($4)
		RETURNING `+machineColumns, hash(token), hash(key), s.issuer, allowed)
	if errors.Is(err, refusedNoMachine) {
		err = refusedToken
	}
	return m, err
}

// useKey returns the machine whose runner has this key, or the refusal of the key.
func (s *store) useKey(ctx context.Context, key string, allowed []string) (Machine, error) {
	var m Machine
	var removed, isAllowed bool
	err := s.db.QueryRow(ctx, `
		SELECT `+machineColumns+`, removed IS NOT NULL, coalesce(issuer = $2 AND sub = ANY($3), false)
		FROM machines JOIN people ON people.id = owner WHERE key_hash = $1`, hash(key), s.issuer, allowed).
		Scan(append(m.columns(), &removed, &isAllowed)...)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Machine{}, refusedUnknownKey
	case err != nil:
		return Machine{}, err
	case removed:
		return Machine{}, refusedMachineRemoved
	case !isAllowed:
		return Machine{}, refusedPerson
	}
	return m, nil
}

// saveSessions replaces the machine's list of sessions.
// It looks at the key again: since the request began, another runner can have joined, or the person can have removed the machine.
// It returns the last list, and those of the person's machines of the backend with a session that waits for news of this list.
// They are wanted to run with the same change, so that a server that ends here does not forget to wake them.
func (s *store) saveSessions(ctx context.Context, machine, key string, list []byte, backend string) (waiting []string, before []byte, err error) {
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var owner string
		var deleting bool // the server has the last list already
		err := tx.QueryRow(ctx, `
			SELECT sessions, owner, coalesce(deletion->>'step' = 'deleting', false) FROM machines
			WHERE id = $1 AND key_hash = $2 AND removed IS NULL FOR UPDATE`, machine, hash(key)).Scan(&before, &owner, &deleting)
		if errors.Is(err, pgx.ErrNoRows) {
			return refusedUnknownKey
		} else if err != nil {
			return err
		}
		if deleting {
			return refusedDeleting
		}
		if _, err := tx.Exec(ctx, `
			UPDATE machines SET sessions = $2, sessions_version = sessions_version + 1 WHERE id = $1`, machine, list); err != nil {
			return err
		}
		news := withNews(before, list)
		if len(news) == 0 {
			return nil
		}
		rows, _ := tx.Query(ctx, `
			SELECT id, sessions FROM machines
			WHERE owner = $1 AND id <> $2 AND backend = $3 AND state <> 'gone' AND removed IS NULL AND strpos(sessions::text, $2::text) > 0`, owner, machine, backend)
		type other struct {
			ID   string
			List []byte
		}
		others, err := pgx.CollectRows(rows, pgx.RowToStructByPos[other])
		if err != nil {
			return err
		}
		for _, o := range others {
			if waitsFor(o.List, machine, news) {
				waiting = append(waiting, o.ID)
			}
		}
		if len(waiting) == 0 {
			return nil
		}
		_, err = tx.Exec(ctx, `UPDATE machines SET wanted = 'running' WHERE id = ANY($1)`, waiting)
		return err
	})
	return waiting, before, err
}

// sessions returns the last list that the machine's runner sent, as it came.
func (s *store) sessions(ctx context.Context, owner, id string) (list []byte, err error) {
	err = s.db.QueryRow(ctx, `
		SELECT sessions FROM machines WHERE owner = $1 AND id::text = $2 AND removed IS NULL`, owner, id).Scan(&list)
	if errors.Is(err, pgx.ErrNoRows) {
		err = refusedNoMachine
	}
	if err == nil && list == nil {
		err = refusedNoSessions
	}
	return list, err
}

// openSessions are the sessions of a machine that are not archived, as its runner has sent them.
type openSessions struct {
	Machine  string          `json:"id"`
	Sessions json.RawMessage `json:"sessions"`
}

// openSessions returns those of the person's machines that have a list, or of one of them if machine is not empty.
func (s *store) openSessions(ctx context.Context, owner, machine string) ([]openSessions, error) {
	rows, _ := s.db.Query(ctx, `
		SELECT id, sessions->'sessions' FROM machines
		WHERE owner = $1 AND ($2 = '' OR id::text = $2) AND removed IS NULL AND sessions IS NOT NULL ORDER BY created, id`, owner, machine)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[openSessions])
}

// sessionsVersion grows with each list of a machine.
type sessionsVersion struct {
	Machine string
	Version int64
}

// sessionsVersions returns those of the person's machines that have a list.
func (s *store) sessionsVersions(ctx context.Context, owner string) ([]sessionsVersion, error) {
	rows, _ := s.db.Query(ctx, `
		SELECT id, sessions_version FROM machines
		WHERE owner = $1 AND removed IS NULL AND sessions IS NOT NULL ORDER BY created, id`, owner)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[sessionsVersion])
}

// Plugin is an installed plugin of a person, as the apps see it.
type Plugin struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// API, Hash and Changed are of the build that runs: the last one of the linked folder, or else the one that stays. Without one, the last two are nil.
	// Hash is also nil if the plugin has no part for the app, or is off.
	API     int        `json:"api"`
	Hash    *string    `json:"hash"`
	Changed *time.Time `json:"changed"`
	Created time.Time  `json:"created"`
	// Machine, Folder and Error are of the linked folder. Without one, they are nil.
	Machine *string `json:"machine"`
	Folder  *string `json:"folder"`
	Error   *string `json:"error"`
	// Stays: without a linked folder, the plugin goes on with what main has, or with the last build of a mod.
	Stays bool `json:"stays"`
	// Off: the person has turned the plugin off, so no part of it runs.
	Off bool `json:"off"`
	// Server is nil if the build that runs has no server part, or the plugin is off. The database knows only the next two (describePlugins).
	Server *ServerPart `json:"server"`
	// MachinePart says whether the machine part of this build can run, as partAsks or partAllowed. It is nil if there is none.
	MachinePart *string `json:"machinePart"`
	// AgentPart says the same of the part for the agent.
	AgentPart *string `json:"agentPart"`

	serverHash *string
	serverYes  bool
}

// runningPlugins has what runs of each plugin of the person $1: the last build of its linked folder, or else the one that stays.
// An old build that waits for the yes to its server part does not ask while a folder is linked, since the yes would then be one to that folder.
// Of a plugin that is off, nothing runs, so it has no hash.
const runningPlugins = `(
	SELECT id, name, api, changed, created, machine, folder, error, stays, is_off, server_code, server_yes, machine_code, machine_yes,
		agent_code, agent_yes, tools,
		CASE WHEN NOT is_off THEN hash END AS hash, CASE WHEN NOT is_off THEN server_hash END AS server_hash,
		CASE WHEN NOT is_off THEN machine_hash END AS machine_hash, CASE WHEN NOT is_off THEN agent_hash END AS agent_hash
	FROM (
		SELECT coalesce(p.id, l.plugin) AS id,
			CASE WHEN l.changed IS NULL AND p.id IS NOT NULL THEN p.name ELSE l.name END AS name,
			CASE WHEN l.changed IS NULL AND p.id IS NOT NULL THEN p.api ELSE l.api END AS api,
			CASE WHEN l.changed IS NULL THEN p.hash ELSE l.hash END AS hash,
			coalesce(l.changed, p.changed) AS changed, coalesce(p.created, l.created) AS created,
			l.machine, l.folder, l.error, p.id IS NOT NULL AS stays,
			EXISTS (SELECT FROM plugins_off o WHERE o.owner = $1 AND o.plugin = coalesce(p.id, l.plugin)) AS is_off,
			CASE WHEN l.changed IS NOT NULL THEN l.server_hash WHEN l.plugin IS NULL OR p.server_yes IS NOT NULL THEN p.server_hash END AS server_hash,
			CASE WHEN l.changed IS NULL THEN p.server_code ELSE l.server_code END AS server_code,
			CASE WHEN l.changed IS NULL THEN p.server_yes ELSE l.server_yes END IS NOT NULL AS server_yes,
			CASE WHEN l.changed IS NULL THEN p.machine_hash ELSE l.machine_hash END AS machine_hash,
			CASE WHEN l.changed IS NULL THEN p.machine_code ELSE l.machine_code END AS machine_code,
			CASE WHEN l.changed IS NULL THEN p.machine_yes ELSE l.machine_yes END IS NOT NULL AS machine_yes,
			CASE WHEN l.changed IS NULL THEN p.agent_hash ELSE l.agent_hash END AS agent_hash,
			CASE WHEN l.changed IS NULL THEN p.agent_code ELSE l.agent_code END AS agent_code,
			CASE WHEN l.changed IS NULL THEN p.agent_yes ELSE l.agent_yes END IS NOT NULL AS agent_yes,
			CASE WHEN l.changed IS NULL THEN p.tools ELSE l.tools END AS tools
		FROM (SELECT * FROM plugins WHERE owner = $1) p
		FULL JOIN (SELECT * FROM linked_folders WHERE owner = $1) l ON l.plugin = p.id
	) AS all_plugins
) AS running`

// plugins returns them in the order in which they were installed.
func (s *store) plugins(ctx context.Context, owner string) ([]Plugin, error) {
	rows, _ := s.db.Query(ctx, `
		SELECT id, name, api, hash, changed, created, machine, folder, error, stays, is_off, server_hash, server_yes,
			CASE WHEN machine_hash IS NULL THEN NULL WHEN machine_yes THEN '`+partAllowed+`' ELSE '`+partAsks+`' END,
			CASE WHEN agent_hash IS NULL THEN NULL WHEN agent_yes THEN '`+partAllowed+`' ELSE '`+partAsks+`' END
		FROM `+runningPlugins+` ORDER BY created, id`, owner)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (p Plugin, err error) {
		err = row.Scan(&p.ID, &p.Name, &p.API, &p.Hash, &p.Changed, &p.Created, &p.Machine, &p.Folder, &p.Error, &p.Stays, &p.Off, &p.serverHash, &p.serverYes, &p.MachinePart, &p.AgentPart)
		return p, err
	})
}

// linkedPlugins returns those whose sources the machine's runner sends.
func (s *store) linkedPlugins(ctx context.Context, machine string) ([]wire.LinkedPlugin, error) {
	rows, _ := s.db.Query(ctx, `
		SELECT plugin, folder, coalesce(source, ''), coalesce(error, '')
		FROM linked_folders WHERE machine = $1 ORDER BY created, plugin`, machine)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[wire.LinkedPlugin])
}

// linkPlugin links a folder to the plugin with this ID, which can be a new one. It refuses to end another link of it.
func (s *store) linkPlugin(ctx context.Context, owner, id, machine, folder string) error {
	return s.onMachine(ctx, owner, machine, func(tx pgx.Tx) error {
		if _, err := endLinkRequest(ctx, tx, owner, machine, folder, true); err != nil {
			return err
		}
		return linkFolder(ctx, tx, owner, id, machine, folder)
	})
}

func linkFolder(ctx context.Context, tx pgx.Tx, owner, id, machine, folder string) error {
	done, err := tx.Exec(ctx, `
		INSERT INTO linked_folders (owner, plugin, machine, folder, name) VALUES ($1, $2, $3, $4, $2)
		ON CONFLICT (owner, plugin) DO UPDATE SET plugin = excluded.plugin
			WHERE linked_folders.machine = excluded.machine AND linked_folders.folder = excluded.folder`, owner, id, machine, folder)
	if err == nil && done.RowsAffected() == 0 {
		err = refusedLinked
	}
	return err
}

// movePlugin links an installed plugin to a folder, and returns the machine of the link before, or an empty text.
// It ends the person's yes to what the folder before brings for the server, the machines and the agents. The last build keeps it.
// The server forgets the source of another folder, since the person could otherwise publish it as the one of this folder.
func (s *store) movePlugin(ctx context.Context, owner, id, machine, folder string) (before string, err error) {
	err = s.onMachine(ctx, owner, machine, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT machine FROM linked_folders WHERE owner = $1 AND plugin = $2 FOR UPDATE`, owner, id).Scan(&before)
		if errors.Is(err, pgx.ErrNoRows) {
			var stays bool
			err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM plugins WHERE owner = $1 AND id = $2)`, owner, id).Scan(&stays)
			if err == nil && !stays {
				err = refusedNoPlugin
			}
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO linked_folders (owner, plugin, machine, folder, name) VALUES ($1, $2, $3, $4, $2)
			ON CONFLICT (owner, plugin) DO UPDATE SET machine = excluded.machine, folder = excluded.folder, error = NULL,
				source = CASE WHEN (linked_folders.machine, linked_folders.folder) = (excluded.machine, excluded.folder) THEN linked_folders.source END,
				archive = CASE WHEN (linked_folders.machine, linked_folders.folder) = (excluded.machine, excluded.folder) THEN linked_folders.archive END,
				server_yes = CASE WHEN linked_folders.server_yes IS NOT NULL AND linked_folders.server_hash IS NOT NULL THEN 'build' END,
				machine_yes = CASE WHEN linked_folders.machine_yes IS NOT NULL AND linked_folders.machine_hash IS NOT NULL THEN 'build' END,
				agent_yes = CASE WHEN linked_folders.agent_yes IS NOT NULL AND linked_folders.agent_hash IS NOT NULL THEN 'build' END`, owner, id, machine, folder)
		if err == nil {
			_, err = endLinkRequest(ctx, tx, owner, machine, folder, true)
		}
		return err
	})
	return before, err
}

// onMachine makes a change that needs the machine.
func (s *store) onMachine(ctx context.Context, owner, machine string, change func(pgx.Tx) error) error {
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// The machine cannot be removed meanwhile.
		err := tx.QueryRow(ctx, `SELECT FROM machines WHERE owner = $1 AND id = $2 AND removed IS NULL FOR SHARE`, owner, machine).Scan()
		if errors.Is(err, pgx.ErrNoRows) {
			return refusedNoMachine
		}
		if err != nil {
			return err
		}
		return change(tx)
	})
	var problem *pgconn.PgError
	if errors.As(err, &problem) && problem.Code == uniqueViolation {
		err = refusedFolderTaken
	}
	return err
}

const uniqueViolation = "23505"

// endLink returns the link's machine.
const endLink = `DELETE FROM linked_folders WHERE owner = $1 AND plugin = $2 RETURNING machine`

func (s *store) unlinkPlugin(ctx context.Context, owner, id string) (machine string, err error) {
	return s.ofPlugin(ctx, endLink, owner, id)
}

// saveBuild keeps the build of a linked folder, if it is still linked on this machine.
func (s *store) saveBuild(ctx context.Context, machine, id, folder string, source *bundle.Source, b *bundle.Build) (owner string, err error) {
	m := source.Manifest()
	return s.ofPlugin(ctx, `
		UPDATE linked_folders SET name = $4, api = $5, source = $6, archive = $13, hash = nullif($7, ''), code = $8, error = NULL,
			server_hash = nullif($9, ''), server_code = $10,
			server_yes = CASE WHEN server_yes = 'link' OR server_hash = $9 THEN server_yes END,
			machine_hash = nullif($11, ''), machine_code = $12,
			machine_yes = CASE WHEN machine_yes = 'link' OR machine_hash = $11 THEN machine_yes END,
			agent_hash = nullif($14, ''), agent_code = $15, tools = $16,
			agent_yes = CASE WHEN agent_yes = 'link' OR agent_hash = $14 THEN agent_yes END,
			changed = CASE WHEN changed IS NULL OR (hash, server_hash, machine_hash, agent_hash) IS DISTINCT FROM (nullif($7, ''), nullif($9, ''), nullif($11, ''), nullif($14, ''))
				THEN now() ELSE changed END
		WHERE machine = $1 AND plugin = $2 AND folder = $3 RETURNING owner`,
		machine, id, folder, m.Name, m.API, source.Hash(), b.Hash, b.App, b.ServerHash, b.Server, b.MachineHash, b.Machine, source.Archive(), b.AgentHash, b.Agent, m.Tools)
}

// saveError keeps the error of a linked folder under the same condition. The plugin gets the name only if the folder has no build.
func (s *store) saveError(ctx context.Context, machine, id, folder, name, problem string) (owner string, err error) {
	return s.ofPlugin(ctx, `
		UPDATE linked_folders SET error = $5, name = CASE WHEN changed IS NULL AND $4 <> '' THEN $4 ELSE name END
		WHERE machine = $1 AND plugin = $2 AND folder = $3 RETURNING owner`,
		machine, id, folder, name, problem)
}

func (s *store) ofPlugin(ctx context.Context, sql string, args ...any) (text string, err error) {
	return ofPlugin(ctx, s.db, sql, args...)
}

// querier is the database, or a transaction there.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// ofPlugin runs a query about one plugin, and returns the one text that it gives.
func ofPlugin(ctx context.Context, db querier, sql string, args ...any) (text string, err error) {
	err = db.QueryRow(ctx, sql, args...).Scan(&text)
	if errors.Is(err, pgx.ErrNoRows) {
		err = refusedNoPlugin
	}
	return text, err
}

func (s *store) pluginCode(ctx context.Context, owner, id, hash string) (code []byte, err error) {
	err = s.db.QueryRow(ctx, `
		SELECT code FROM (
			SELECT code FROM linked_folders WHERE owner = $1 AND plugin = $2 AND hash = $3
			UNION ALL SELECT code FROM plugins WHERE owner = $1 AND id = $2 AND hash = $3) AS builds
		WHERE NOT EXISTS (SELECT FROM plugins_off WHERE owner = $1 AND plugin = $2) LIMIT 1`, owner, id, hash).Scan(&code)
	if errors.Is(err, pgx.ErrNoRows) {
		err = refusedNoPlugin
	}
	return code, err
}
