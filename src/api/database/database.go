// Package database holds the schema migrations, embedded in the binary, and applies them.
package database

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"strconv"
	"time"

	"github.com/golang-migrate/migrate/v4"
	migratepgx "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

//go:embed migrations/*.sql
var embedded embed.FS

// ErrSchemaTooNew is returned by Migrate when the database has migrations this binary doesn't
// know, typically because a newer GrepDocs has already migrated it. Running an older binary
// against it could misread or damage data, so it's refused.
var ErrSchemaTooNew = errors.New("database schema is newer than this GrepDocs")

// migrateRunner is the part of *migrate.Migrate the migrator uses; tests pass a fake.
type migrateRunner interface {
	Up() error
	Version() (uint, bool, error)
	Close() (source, database error)
	Force(version int) error
}

type migrator struct {
	m    migrateRunner
	src  source.Driver // the embedded migrations; tests: iofs.New(fstest.MapFS{...}, ".")
	stop chan<- bool   // *migrate.Migrate's GracefulStop: a field, so it can't be in the interface
	last uint          // newest embedded version, computed once in open
}

// Migrate applies every embedded migration the database doesn't have yet. Several instances
// may call it at once: golang-migrate's Postgres advisory lock lets one migrate while the others
// wait, then find nothing left to do.
//
// It refuses a database that is newer than this binary (ErrSchemaTooNew) or dirty (a migration
// that did not complete), naming the fix. When ctx is cancelled it stops between migrations and
// returns an error, never nil.
func Migrate(ctx context.Context, databaseURL string) error {
	m, err := open(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer m.close()

	return m.up(ctx)
}

// SchemaVersion is the migration version a database is at
type SchemaVersion struct {
	Version uint
	Dirty   bool // the migration to Version started but did not complete
	None    bool // no migration has been applied yet
}

// String is what `grepdocs migrate version` prints: "8", "7 (dirty)" or "none"
func (s SchemaVersion) String() string {
	switch {
	case s.None:
		return "none"
	case s.Dirty:
		return fmt.Sprintf("%d (dirty)", s.Version)
	default:
		return strconv.FormatUint(uint64(s.Version), 10)
	}
}

// Version reads the database's migration version. It takes no lock: a migration running in
// another instance shows as dirty until it completes.
func Version(ctx context.Context, databaseURL string) (SchemaVersion, error) {
	m, err := open(ctx, databaseURL)
	if err != nil {
		return SchemaVersion{}, err
	}
	defer m.close()

	return m.version()
}

// Force records the database as clean at version v without running any migration, or with no
// version at all when v is -1. It is the fix for a dirty database, once someone has checked
// that the schema really is at v. v must be -1 or a version embedded in this binary.
func Force(ctx context.Context, databaseURL string, v int) error {
	m, err := open(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer m.close()

	return m.force(v)
}

func open(ctx context.Context, databaseURL string) (*migrator, error) {
	return openWith(ctx, databaseURL, embedded, "migrations")
}

// openWith opens a migrator for the migrations in dir of fsys: the embedded ones, or test ones.
func openWith(ctx context.Context, databaseURL string, fsys fs.FS, dir string) (_ *migrator, err error) {
	// the parser pgxpool uses, so both the URL and the keyword/value forms work
	cfg, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse DATABASE_URL: %w", err)
	}

	src, err := iofs.New(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	// From here on every failure must close what is open. conn is the *sql.DB until the driver
	// takes it over, then the driver, whose Close closes the *sql.DB too.
	var conn interface{ Close() error }
	defer func() {
		if err != nil {
			// the original error matters more than a failed close
			_ = src.Close()
			if conn != nil {
				_ = conn.Close()
			}
		}
	}()

	last, err := lastVersion(src)
	if err != nil {
		return nil, fmt.Errorf("find the newest embedded migration: %w", err)
	}

	// Its own *sql.DB, never one over the API's pool, which closing the driver would close.
	db := stdlib.OpenDB(*cfg)
	conn = db
	// WithInstance pings too, but without a context: ping first so a shutdown signal can
	// interrupt a database that doesn't answer.
	if err := db.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("connect to the database: %w", err)
	}

	drv, err := migratepgx.WithInstance(db, &migratepgx.Config{})
	if err != nil {
		return nil, fmt.Errorf("create migration driver: %w", err)
	}
	conn = drv

	mig, err := migrate.NewWithInstance("iofs", src, "pgx5", drv)
	if err != nil {
		return nil, fmt.Errorf("create migrator: %w", err)
	}
	// Another instance may hold the lock while it migrates: wait longer than the 15s default.
	// A shutdown signal doesn't interrupt this wait, only the steps between migrations.
	mig.LockTimeout = time.Minute

	return &migrator{m: mig, src: src, stop: mig.GracefulStop, last: last}, nil
}

func (m *migrator) up(ctx context.Context) error {
	// Read without the lock, only for the log line: Up reads it again under the lock. The dirty
	// flag is ignored here on purpose, as another instance sets it while a migration runs.
	from, _, err := m.m.Version()
	empty := errors.Is(err, migrate.ErrNilVersion)
	if err != nil && !empty {
		return fmt.Errorf("read schema version: %w", err)
	}

	// Ask golang-migrate to stop between migrations once ctx is cancelled.
	stop := context.AfterFunc(ctx, func() { m.stop <- true })
	defer stop()

	err = m.m.Up()
	var dirty migrate.ErrDirty
	switch {
	case err == nil:
		// Up also returns nil when it stopped early because ctx was cancelled.
		if ctx.Err() != nil {
			return fmt.Errorf("interrupted before every migration was applied: %w", ctx.Err())
		}
		if empty {
			log.Printf("Database schema created at version %d", m.last)
		} else {
			log.Printf("Database schema migrated from version %d to %d", from, m.last)
		}
		return nil
	case errors.Is(err, migrate.ErrNoChange):
		log.Printf("Database schema up to date at version %d", m.last)
		return nil
	case errors.As(err, &dirty):
		return m.dirtyError(dirty.Version)
	}

	// Up failed some other way: was it because the database is newer than this binary?
	if v, _, verr := m.m.Version(); verr == nil && v > m.last {
		return m.tooNewError(v)
	}
	return fmt.Errorf("apply migrations: %w", err)
}

func (m *migrator) version() (SchemaVersion, error) {
	v, dirty, err := m.m.Version()
	switch {
	case errors.Is(err, migrate.ErrNilVersion):
		return SchemaVersion{None: true}, nil
	case err != nil:
		return SchemaVersion{}, fmt.Errorf("read schema version: %w", err)
	}
	return SchemaVersion{Version: v, Dirty: dirty}, nil
}

func (m *migrator) force(v int) error {
	// golang-migrate records any version it is given: an unknown one would make every later
	// start refuse the database as newer than this binary
	if v < -1 {
		return fmt.Errorf("version %d: must be a migration version, or -1 for none", v)
	}
	if v >= 0 {
		r, _, err := m.src.ReadUp(uint(v))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("no migration %d in this binary, which knows up to %d", v, m.last)
		case err != nil:
			return fmt.Errorf("find migration %d: %w", v, err)
		}
		_ = r.Close() // only its existence matters
	}

	if err := m.m.Force(v); err != nil {
		return fmt.Errorf("record version %d: %w", v, err)
	}
	if v == -1 {
		log.Print("Database schema version cleared: the next migration starts from the first one")
	} else {
		log.Printf("Database schema recorded as clean at version %d", v)
	}
	return nil
}

// dirtyError explains a database left dirty at version v: the migration to v started but did
// not complete. Each migration file runs as one batch of statements, which Postgres runs in one
// transaction, so a failed migration has usually rolled back and the schema is still at the
// version before v. Someone must check that before marking it clean: it never happens on its own.
func (m *migrator) dirtyError(v int) error {
	if v > 0 && uint(v) > m.last {
		// a newer GrepDocs was migrating it: this binary must not touch it either way
		return fmt.Errorf("%w (dirty at version %d)", m.tooNewError(uint(v)), v)
	}

	first, err := m.src.First()
	if err != nil {
		return fmt.Errorf("database is dirty at version %d; find the first migration: %w", v, err)
	}
	target := -1 // v is the first migration: there is no version before it
	if uint(v) != first {
		prev, err := m.src.Prev(uint(v))
		if err != nil {
			return fmt.Errorf("database is dirty at version %d; find the version before it: %w", v, err)
		}
		target = int(prev)
	}
	return fmt.Errorf("database is dirty at version %d: that migration did not complete. "+
		"Check that the schema is still at the version before it, then run \"grepdocs migrate force %d\" "+
		"and start GrepDocs again", v, target)
}

func (m *migrator) tooNewError(v uint) error {
	return fmt.Errorf("%w: the database is at version %d, this binary knows up to %d; run a newer GrepDocs",
		ErrSchemaTooNew, v, m.last)
}

// close releases the migration connection; a failure is only logged, the migrations are done
func (m *migrator) close() {
	if err := errors.Join(m.m.Close()); err != nil { // Close returns two errors: Join takes both
		log.Printf("Close the migration connection: %v", err)
	}
}

// lastVersion walks the source to its newest version: source.Driver has no method for it.
func lastVersion(src source.Driver) (uint, error) {
	v, err := src.First()
	if err != nil {
		return 0, err
	}
	for {
		next, err := src.Next(v)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return v, nil // v is the newest
		case err != nil:
			return 0, err
		}
		v = next
	}
}
