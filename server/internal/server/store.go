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

// signin is an app that waits for its token.
type signin struct {
	person    string
	sub       string
	appName   string
	port      int
	challenge string
}

// Each file brings the tables from the version before its number to that number.
//
//go:embed schema/*.sql
var schema embed.FS

const schemaVersion = 1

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

// newSecret makes a token or a code.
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
			INSERT INTO signins (secret_hash, state_hash, person, app_name, port, challenge, expires)
			VALUES ($1, $2, $3, $4, $5, $6, now() + interval '10 minutes')`,
			hash(secret), hash(state), person, in.appName, in.port, in.challenge)
		return err
	})
}

var errNoSignin = errors.New("there is no such sign-in, or it has ended")

// confirmSignin replaces the secret of the confirmation page with the app's code, which ends after a minute.
func (s *store) confirmSignin(ctx context.Context, secret, state, code string) (signin, error) {
	return scanSignin(s.db.QueryRow(ctx, `
		UPDATE signins SET secret_hash = $3, confirmed = true, expires = now() + interval '1 minute'
		FROM people
		WHERE secret_hash = $1 AND state_hash = $2 AND NOT confirmed AND expires > now() AND people.id = person
		RETURNING people.id, sub, app_name, port, challenge`, hash(secret), hash(state), hash(code)))
}

// takeSignin ends the sign-in that the code belongs to, so the code works once.
func (s *store) takeSignin(ctx context.Context, code string) (signin, error) {
	return scanSignin(s.db.QueryRow(ctx, `
		DELETE FROM signins USING people
		WHERE secret_hash = $1 AND confirmed AND expires > now() AND people.id = person
		RETURNING people.id, sub, app_name, port, challenge`, hash(code)))
}

func scanSignin(row pgx.Row) (signin, error) {
	var in signin
	err := row.Scan(&in.person, &in.sub, &in.appName, &in.port, &in.challenge)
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
