package database

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5"
)

// The tests in this file need Postgres. TEST_DATABASE_URL is a postgres:// URL of a role that may
// create databases, such as the local infra's:
//
//	TEST_DATABASE_URL=postgres://grepdocs:password@localhost:5432/postgres?sslmode=disable make test
//
// Each test creates its own empty database and drops it at the end, so they run in parallel and
// never touch the database the API uses. Unset, they are skipped, except in CI, where they fail:
// a workflow that lost the variable would otherwise pass without running them.

// testDatabase creates an empty database for one test and returns its URL
func testDatabase(t *testing.T) string {
	t.Helper()
	admin := os.Getenv("TEST_DATABASE_URL")
	if admin == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL is unset in CI: the Postgres tests would not run")
		}
		t.Skip("TEST_DATABASE_URL is unset: skipping a test that needs Postgres")
	}
	u, err := url.Parse(admin)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("TEST_DATABASE_URL must be a postgres:// URL") // never print it: it has a password
	}

	name := fmt.Sprintf("grepdocs_test_%016x", rand.Uint64())
	ident := pgx.Identifier{name}.Sanitize()
	adminExec(t.Context(), t, admin, "CREATE DATABASE "+ident)
	t.Cleanup(func() {
		// t.Context is already cancelled when cleanups run. FORCE ends any connection left open.
		adminExec(context.Background(), t, admin, "DROP DATABASE IF EXISTS "+ident+" WITH (FORCE)")
	})

	u.Path = "/" + name
	return u.String()
}

func adminExec(ctx context.Context, t *testing.T, databaseURL, sql string) {
	t.Helper()
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatalf("connect to TEST_DATABASE_URL: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, sql); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// queryRow runs sql in the database at databaseURL and scans its one row into dest
func queryRow(t *testing.T, databaseURL, sql string, dest ...any) {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), databaseURL)
	if err != nil {
		t.Fatalf("connect to the test database: %v", err)
	}
	defer func() { _ = conn.Close(t.Context()) }()
	if err := conn.QueryRow(t.Context(), sql).Scan(dest...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func execSQL(t *testing.T, databaseURL, sql string) {
	t.Helper()
	var ignored int
	queryRow(t, databaseURL, sql+" RETURNING 1", &ignored)
}

// wantSchema fails the test unless schema_migrations records version v with the dirty flag
func wantSchema(t *testing.T, databaseURL string, v uint, dirty bool) {
	t.Helper()
	var gotV int64
	var gotDirty bool
	queryRow(t, databaseURL, "SELECT version, dirty FROM schema_migrations", &gotV, &gotDirty)
	if gotV != int64(v) || gotDirty != dirty {
		t.Errorf("schema_migrations = (%d, dirty %t), want (%d, dirty %t)", gotV, gotDirty, v, dirty)
	}
}

// embeddedVersions lists the embedded migration versions, oldest first
func embeddedVersions(t *testing.T) []uint {
	t.Helper()
	src, err := iofs.New(embedded, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	var versions []uint
	v, err := src.First()
	for ; err == nil; v, err = src.Next(v) {
		versions = append(versions, v)
	}
	return versions
}

// migrateTo brings the database to version v with golang-migrate directly, as an older GrepDocs
// would have left it
func migrateTo(t *testing.T, databaseURL string, v uint) {
	t.Helper()
	m, err := open(t.Context(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer m.close()
	if err := m.m.(*migrate.Migrate).Migrate(v); err != nil {
		t.Fatalf("migrate to version %d: %v", v, err)
	}
}

func TestMigrateEmptyDatabase(t *testing.T) {
	t.Parallel()
	db := testDatabase(t)
	versions := embeddedVersions(t)

	if err := Migrate(t.Context(), db); err != nil {
		t.Fatalf("Migrate() = %v", err)
	}
	wantSchema(t, db, versions[len(versions)-1], false)

	var users, documents bool
	queryRow(t, db, "SELECT to_regclass('users') IS NOT NULL, to_regclass('documents') IS NOT NULL",
		&users, &documents)
	if !users || !documents {
		t.Errorf("tables users, documents exist = %t, %t; want both", users, documents)
	}
}

// Every version an older GrepDocs may have left the database at comes up to the newest.
func TestMigrateFromEveryEarlierVersion(t *testing.T) {
	t.Parallel()
	versions := embeddedVersions(t)
	last := versions[len(versions)-1]
	for _, from := range versions[:len(versions)-1] {
		t.Run(fmt.Sprint(from), func(t *testing.T) {
			t.Parallel()
			db := testDatabase(t)
			migrateTo(t, db, from)

			if err := Migrate(t.Context(), db); err != nil {
				t.Fatalf("Migrate() from version %d = %v", from, err)
			}
			wantSchema(t, db, last, false)
		})
	}
}

func TestMigrateUpToDate(t *testing.T) {
	t.Parallel()
	db := testDatabase(t)
	versions := embeddedVersions(t)

	for i := range 2 {
		if err := Migrate(t.Context(), db); err != nil {
			t.Fatalf("Migrate() run %d = %v", i+1, err)
		}
	}
	wantSchema(t, db, versions[len(versions)-1], false)
}

// Several instances starting at once: the advisory lock lets one migrate, the others then find
// nothing to do. None may fail, and the dirty flag another instance sets mid-migration must not
// stop anyone.
func TestMigrateConcurrently(t *testing.T) {
	t.Parallel()
	db := testDatabase(t)
	versions := embeddedVersions(t)

	const instances = 4
	errs := make([]error, instances)
	var wg sync.WaitGroup
	for i := range instances {
		wg.Go(func() { errs[i] = Migrate(t.Context(), db) })
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("instance %d: Migrate() = %v", i, err)
		}
	}
	wantSchema(t, db, versions[len(versions)-1], false)
}

// The way out of a dirty database, end to end: the newest migration failed and rolled back,
// Migrate names the force command, which marks the version before it clean, and the next
// Migrate applies the newest again.
func TestMigrateDirtyThenForce(t *testing.T) {
	t.Parallel()
	db := testDatabase(t)
	versions := embeddedVersions(t)
	last, prev := versions[len(versions)-1], versions[len(versions)-2]

	migrateTo(t, db, prev)
	execSQL(t, db, fmt.Sprintf("UPDATE schema_migrations SET version = %d, dirty = true", last))

	err := Migrate(t.Context(), db)
	if want := fmt.Sprintf(`"grepdocs migrate force %d"`, prev); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Migrate() on a dirty database = %v, want it to name %s", err, want)
	}
	if v, err := Version(t.Context(), db); err != nil || v.String() != fmt.Sprintf("%d (dirty)", last) {
		t.Errorf("Version() = %v, %v; want %d (dirty)", v, err, last)
	}

	if err := Force(t.Context(), db, int(prev)); err != nil {
		t.Fatalf("Force(%d) = %v", prev, err)
	}
	wantSchema(t, db, prev, false)

	if err := Migrate(t.Context(), db); err != nil {
		t.Fatalf("Migrate() after Force = %v", err)
	}
	wantSchema(t, db, last, false)
}

func TestMigrateRefusesNewerSchema(t *testing.T) {
	t.Parallel()
	db := testDatabase(t)
	versions := embeddedVersions(t)
	last := versions[len(versions)-1]

	if err := Migrate(t.Context(), db); err != nil {
		t.Fatalf("Migrate() = %v", err)
	}
	execSQL(t, db, fmt.Sprintf("UPDATE schema_migrations SET version = %d", last+1))

	if err := Migrate(t.Context(), db); !errors.Is(err, ErrSchemaTooNew) {
		t.Errorf("Migrate() on a newer schema = %v, want ErrSchemaTooNew", err)
	}
	wantSchema(t, db, last+1, false) // untouched
}

func TestVersionOfEmptyDatabase(t *testing.T) {
	t.Parallel()
	db := testDatabase(t)

	v, err := Version(t.Context(), db)
	if err != nil || !v.None {
		t.Errorf("Version() = %v, %v; want none", v, err)
	}
}

// The dirty-database message says a failed migration has rolled back as a whole. That holds
// because the driver sends each file as one batch of statements, which Postgres runs in a single
// transaction: this checks it, with a migration that fails after changing two things.
func TestFailedMigrationRollsBack(t *testing.T) {
	t.Parallel()
	db := testDatabase(t)
	files := fstest.MapFS{
		"1_create_a.up.sql":   {Data: []byte("CREATE TABLE a (id int);")},
		"1_create_a.down.sql": {Data: []byte("DROP TABLE a;")},
		"2_fails.up.sql": {Data: []byte(
			"CREATE TABLE b (id int);\nINSERT INTO a VALUES (1);\nSELECT 1 / 0;")},
		"2_fails.down.sql": {Data: []byte("DROP TABLE b;")},
	}
	m, err := openWith(t.Context(), db, files, ".")
	if err != nil {
		t.Fatal(err)
	}
	defer m.close()

	if err := m.up(t.Context()); err == nil || !strings.Contains(err.Error(), "division by zero") {
		t.Fatalf("up() = %v, want the division by zero", err)
	}
	wantSchema(t, db, 2, true)

	var bExists bool
	var rowsInA int
	queryRow(t, db, "SELECT to_regclass('b') IS NOT NULL, (SELECT count(*) FROM a)", &bExists, &rowsInA)
	if bExists || rowsInA != 0 {
		t.Errorf("after the failed migration: table b exists = %t, rows in a = %d; want neither", bExists, rowsInA)
	}

	if err := m.up(t.Context()); err == nil || !strings.Contains(err.Error(), `"grepdocs migrate force 1"`) {
		t.Errorf("up() on the dirty database = %v, want it to name force 1", err)
	}
}
