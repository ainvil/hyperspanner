package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// store is the database. Times come from its clock only.
type store struct {
	db     *pgxpool.Pool
	issuer string // the login provider that the `sub`s belong to
}

// App is one signed-in app of a person.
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
	// The database does not know these three. SameKey: the server has just refused a second runner with the machine's key.
	Connected bool    `json:"connected"`
	SameKey   bool    `json:"sameKey"`
	Update    *Update `json:"update"` // nil if the runner has the server's version, or does not update itself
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

const schemaVersion = 3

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
			return fmt.Errorf("its tables have version %d, and this server knows version %d", version, schemaVersion)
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
		var person string
		if err := tx.QueryRow(ctx, `
			INSERT INTO people (issuer, sub) VALUES ($1, $2)
			ON CONFLICT (issuer, sub) DO UPDATE SET sub = excluded.sub RETURNING id`, s.issuer, in.sub).Scan(&person); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO signins (secret_hash, state_hash, person, app_name, challenge, expires)
			VALUES ($1, $2, $3, $4, $5, now() + interval '10 minutes')`,
			hash(secret), hash(state), person, in.appName, in.challenge)
		return err
	})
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

func (s *store) addApp(ctx context.Context, owner, name, token string) (App, error) {
	rows, _ := s.db.Query(ctx, `
		INSERT INTO apps (owner, name, token_hash) VALUES ($1, $2, $3) RETURNING `+appColumns,
		owner, name, hash(token))
	return pgx.CollectExactlyOneRow(rows, scanApp)
}

// live is the condition for an app whose token works.
const live = `apps.removed IS NULL AND apps.used > now() - interval '90 days'`

// useToken returns the app with this token and notes that it was used, or returns the refusal of the token.
func (s *store) useToken(ctx context.Context, token string, allowed []string) (App, error) {
	rows, _ := s.db.Query(ctx, `
		UPDATE apps SET used = now() FROM people
		WHERE token_hash = $1 AND `+live+` AND people.id = owner AND issuer = $2 AND sub = ANY($3)
		RETURNING `+appColumns, hash(token), s.issuer, allowed)
	app, err := pgx.CollectExactlyOneRow(rows, scanApp)
	if !errors.Is(err, pgx.ErrNoRows) {
		return app, err
	}
	var removed, isLive bool
	err = s.db.QueryRow(ctx, `SELECT removed IS NOT NULL, `+live+` FROM apps WHERE token_hash = $1`, hash(token)).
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

const machineColumns = `machines.id, machines.name, machines.created, coalesce(machines.token_expires > now(), false)`

func scanMachine(row pgx.CollectableRow) (Machine, error) {
	var m Machine
	err := row.Scan(&m.ID, &m.Name, &m.Created, &m.UnusedToken)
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
		INSERT INTO machines (owner, name, token_hash, token_expires) VALUES ($1, $2, $3, now() + interval '10 minutes')
		RETURNING `+machineColumns, owner, name, hash(token))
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

func (s *store) renameMachine(ctx context.Context, owner, id, name string) (Machine, error) {
	return s.oneMachine(ctx, `
		UPDATE machines SET name = $3
		WHERE owner = $1 AND id::text = $2 AND removed IS NULL RETURNING `+machineColumns, owner, id, name)
}

// removeMachine also finds a machine that is removed already, as removeApp does.
func (s *store) removeMachine(ctx context.Context, owner, id string) (Machine, error) {
	return s.oneMachine(ctx, `
		UPDATE machines SET removed = coalesce(removed, now()), token_hash = NULL, token_expires = NULL
		WHERE owner = $1 AND id::text = $2 RETURNING `+machineColumns, owner, id)
}

// takeToken uses up the token, and replaces the key of its machine.
func (s *store) takeToken(ctx context.Context, token, key string, allowed []string) (Machine, error) {
	m, err := s.oneMachine(ctx, `
		UPDATE machines SET key_hash = $2, token_hash = NULL, token_expires = NULL FROM people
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
		Scan(&m.ID, &m.Name, &m.Created, &m.UnusedToken, &removed, &isAllowed)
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
