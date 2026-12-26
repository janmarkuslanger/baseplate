package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// CoreMigrations create the tables baseplate itself needs.
var CoreMigrations = []Migration{
	{
		Name: "0001_core",
		SQL: map[Dialect]string{
			SQLite: `
CREATE TABLE users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	email TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL DEFAULT '',
	password_hash TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE TABLE sessions (
	token TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL,
	csrf TEXT NOT NULL,
	expires_at INTEGER NOT NULL
);`,
		},
	},
	{
		Name: "0002_links",
		SQL: map[Dialect]string{
			SQLite: `
CREATE TABLE components (
	owner_table TEXT NOT NULL,
	owner_id INTEGER NOT NULL,
	field TEXT NOT NULL,
	component_table TEXT NOT NULL,
	component_id INTEGER NOT NULL,
	position INTEGER NOT NULL
);
CREATE INDEX components_owner ON components(owner_table, owner_id);
CREATE INDEX components_child ON components(component_table, component_id);
CREATE TABLE relations (
	owner_table TEXT NOT NULL,
	owner_id INTEGER NOT NULL,
	field TEXT NOT NULL,
	target_type TEXT NOT NULL,
	target_id INTEGER NOT NULL,
	position INTEGER NOT NULL
);
CREATE INDEX relations_owner ON relations(owner_table, owner_id);
CREATE INDEX relations_target ON relations(target_type, target_id)`,
		},
	},
	{
		Name: "0003_api_keys",
		SQL: map[Dialect]string{
			SQLite: `
CREATE TABLE api_keys (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	scope TEXT NOT NULL,
	hash TEXT NOT NULL UNIQUE,
	hint TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	last_used_at INTEGER NOT NULL DEFAULT 0
)`,
		},
	},
}

// SQLStore implements Store on SQLite through database/sql; package
// storage/sqlite opens the connections.
//
// A store wrapping it (Config.Store) embeds *SQLStore and overrides single
// methods; methods added to Store later are then promoted instead of
// breaking the build. The overrides apply to calls on the wrapper only: the
// views Atomic and RunOnce hand out are plain SQLStores. entries.Service
// saves and deletes on such a view, so a wrapper that must see those calls
// also overrides Atomic (and RunOnce) and wraps the view it passes on.
type SQLStore struct {
	db *sql.DB
	// rdb serves reads outside transactions (see WithReader); nil: db.
	rdb     *sql.DB
	dialect Dialect
	now     func() time.Time
	layout  *layout
	// q is the transaction of a store view handed out by Atomic; nil on
	// the store itself.
	q Querier
}

// NewSQLStore wraps an open connection. SQLite is the only supported
// dialect; Migrate and UseSchema refuse any other. Prefer sqlite.Open, which
// also sets up the locking and the read pool Store relies on.
func NewSQLStore(db *sql.DB, d Dialect) *SQLStore {
	return &SQLStore{db: db, dialect: d, now: time.Now}
}

// WithReader routes reads outside transactions (entries, referrers, users,
// sessions) to r, so they do not queue behind writes on db. r must see
// every write committed on db, as further connections to the same SQLite
// file in WAL mode do. Writes, Atomic, RunOnce and DB stay on db. Close
// closes r too. Call it before the store is used.
func (s *SQLStore) WithReader(r *sql.DB) *SQLStore {
	s.rdb = r
	return s
}

func (s *SQLStore) Dialect() Dialect { return s.dialect }

// DB returns the transaction inside Atomic and RunOnce, the database
// otherwise.
func (s *SQLStore) DB() Querier { return s.conn() }

func (s *SQLStore) Close() error {
	if s.q != nil {
		return errors.New("storage: Close on a transaction view")
	}
	err := s.db.Close()
	if s.rdb != nil {
		err = errors.Join(err, s.rdb.Close())
	}
	return err
}

func (s *SQLStore) Migrate(ctx context.Context, ms []Migration) error {
	if err := s.checkDialect(); err != nil {
		return err
	}
	if _, err := s.conn().ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (name VARCHAR(255) PRIMARY KEY, applied_at BIGINT NOT NULL)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	for _, m := range ms {
		if err := s.applyMigration(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

// applyMigration runs one migration unless it is recorded as applied. The
// check shares the transaction with the script, so processes migrating the
// same database concurrently apply it once (SQLite begins IMMEDIATE).
func (s *SQLStore) applyMigration(ctx context.Context, m Migration) error {
	return s.tx(ctx, func(q Querier) error {
		var n int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE name = ?`, m.Name).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		script, ok := m.SQL[s.dialect]
		if !ok {
			return fmt.Errorf("migration %s has no SQL for dialect %s", m.Name, s.dialect)
		}
		for _, stmt := range splitStatements(script) {
			if _, err := q.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("migration %s: %w", m.Name, err)
			}
		}
		_, err := q.ExecContext(ctx, `INSERT INTO schema_migrations (name, applied_at) VALUES (?, ?)`, m.Name, s.now().Unix())
		return err
	})
}

// RunOnce checks, runs and records fn in one transaction: a failed run
// leaves neither its writes nor a record, and processes starting at the
// same time run it once (SQLite begins IMMEDIATE).
func (s *SQLStore) RunOnce(ctx context.Context, name string, fn func(ctx context.Context, st Store) error) error {
	key := "data:" + name
	return s.inView(ctx, func(v *SQLStore, q Querier) error {
		var n int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE name = ?`, key).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		if err := fn(ctx, v); err != nil {
			return fmt.Errorf("data migration %s: %w", name, err)
		}
		_, err := q.ExecContext(ctx, `INSERT INTO schema_migrations (name, applied_at) VALUES (?, ?)`, key, s.now().Unix())
		return err
	})
}

// splitStatements splits a script on ";" at line ends. Migration scripts
// must not contain semicolons inside string literals.
func splitStatements(script string) []string {
	var out []string
	for _, part := range strings.Split(script, ";") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// --- users ---

func (s *SQLStore) CreateUser(ctx context.Context, u *User) error {
	u.CreatedAt = s.now()
	res, err := s.conn().ExecContext(ctx, `INSERT INTO users (email, name, password_hash, created_at) VALUES (?, ?, ?, ?)`,
		strings.ToLower(u.Email), u.Name, u.PasswordHash, u.CreatedAt.Unix())
	if err != nil {
		return err
	}
	u.ID, err = res.LastInsertId()
	return err
}

func (s *SQLStore) GetUser(ctx context.Context, id int64) (*User, error) {
	return scanUser(s.reader().QueryRowContext(ctx, `SELECT id, email, name, password_hash, created_at FROM users WHERE id = ?`, id))
}

func (s *SQLStore) GetUserByEmail(ctx context.Context, email string) (*User, error) {
	return scanUser(s.reader().QueryRowContext(ctx, `SELECT id, email, name, password_hash, created_at FROM users WHERE email = ?`, strings.ToLower(email)))
}

func (s *SQLStore) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func scanUser(r scanner) (*User, error) {
	var u User
	var created int64
	err := r.Scan(&u.ID, &u.Email, &u.Name, &u.PasswordHash, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u.CreatedAt = time.Unix(created, 0)
	return &u, nil
}

// --- sessions ---

// CreateSession also purges expired sessions; GetSession deletes only those
// presented again, so abandoned ones would otherwise stay forever.
func (s *SQLStore) CreateSession(ctx context.Context, ses *Session) error {
	if _, err := s.conn().ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, s.now().Unix()); err != nil {
		return fmt.Errorf("purge expired sessions: %w", err)
	}
	_, err := s.conn().ExecContext(ctx, `INSERT INTO sessions (token, user_id, csrf, expires_at) VALUES (?, ?, ?, ?)`,
		ses.Token, ses.UserID, ses.CSRF, ses.ExpiresAt.Unix())
	return err
}

// GetSession returns ErrNotFound for unknown and expired sessions alike.
func (s *SQLStore) GetSession(ctx context.Context, token string) (*Session, error) {
	var ses Session
	var exp int64
	err := s.reader().QueryRowContext(ctx, `SELECT token, user_id, csrf, expires_at FROM sessions WHERE token = ?`, token).
		Scan(&ses.Token, &ses.UserID, &ses.CSRF, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	ses.ExpiresAt = time.Unix(exp, 0)
	if s.now().After(ses.ExpiresAt) {
		if err := s.DeleteSession(ctx, token); err != nil {
			return nil, fmt.Errorf("delete expired session: %w", err)
		}
		return nil, ErrNotFound
	}
	return &ses, nil
}

func (s *SQLStore) DeleteSession(ctx context.Context, token string) error {
	_, err := s.conn().ExecContext(ctx, `DELETE FROM sessions WHERE token = ?`, token)
	return err
}

func mustAffect(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

type scanner interface{ Scan(...any) error }
