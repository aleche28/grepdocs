package database

import (
	"context"
	"errors"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/source"
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

// fakeRunner stands in for *migrate.Migrate
type fakeRunner struct {
	version    uint
	versionErr error // returned by every Version call, e.g. migrate.ErrNilVersion
	upErr      error

	stop      <-chan bool // the migrator's stop channel
	waitStop  bool        // Up blocks until the migrator asks it to stop, then returns nil as golang-migrate does
	upCalled  bool
	stoppedUp bool
}

func (f *fakeRunner) Up() error {
	f.upCalled = true
	if f.waitStop {
		<-f.stop
		f.stoppedUp = true
		return nil
	}
	return f.upErr
}

func (f *fakeRunner) Version() (uint, bool, error) { return f.version, false, f.versionErr }
func (f *fakeRunner) Close() (error, error)        { return nil, nil }

// testSource has versions 1, 3 and 4: the gap shows the version before 4 is found, not computed
func testSource(t *testing.T) source.Driver {
	t.Helper()
	files := fstest.MapFS{}
	for _, name := range []string{"1_users", "3_accounts", "4_repositories"} {
		files[name+".up.sql"] = &fstest.MapFile{Data: []byte("SELECT 1;")}
		files[name+".down.sql"] = &fstest.MapFile{Data: []byte("SELECT 1;")}
	}
	src, err := iofs.New(files, ".")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = src.Close() })
	return src
}

func newTestMigrator(t *testing.T, f *fakeRunner) *migrator {
	t.Helper()
	stop := make(chan bool, 1) // buffered like GracefulStop
	f.stop = stop
	return &migrator{m: f, src: testSource(t), stop: stop, last: 4}
}

func TestUpSucceeds(t *testing.T) {
	tests := []struct {
		name string
		fake fakeRunner
	}{
		{"applies pending migrations", fakeRunner{version: 1}},
		{"creates the schema in an empty database", fakeRunner{versionErr: migrate.ErrNilVersion}},
		{"nothing to apply", fakeRunner{version: 4, upErr: migrate.ErrNoChange}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMigrator(t, &tc.fake)
			if err := m.up(t.Context()); err != nil {
				t.Fatalf("up() = %v, want nil", err)
			}
			if !tc.fake.upCalled {
				t.Error("Up was not called")
			}
		})
	}
}

func TestUpFails(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name     string
		fake     fakeRunner
		wantIs   error    // checked with errors.Is when set
		contains []string // every one must be in the message
	}{
		{
			name:     "dirty: marks the version before it clean, across a gap",
			fake:     fakeRunner{version: 4, upErr: migrate.ErrDirty{Version: 4}},
			contains: []string{"dirty at version 4", "UPDATE schema_migrations SET version = 3, dirty = false"},
		},
		{
			name:     "dirty at the first migration: clears the version",
			fake:     fakeRunner{version: 1, upErr: migrate.ErrDirty{Version: 1}},
			contains: []string{"dirty at version 1", "DELETE FROM schema_migrations"},
		},
		{
			name:     "dirty at a version newer than this binary",
			fake:     fakeRunner{version: 7, upErr: migrate.ErrDirty{Version: 7}},
			wantIs:   ErrSchemaTooNew,
			contains: []string{"version 7", "up to 4"},
		},
		{
			// golang-migrate fails on a version its source doesn't have, before migrating
			name:     "schema newer than this binary",
			fake:     fakeRunner{version: 9, upErr: fs.ErrNotExist},
			wantIs:   ErrSchemaTooNew,
			contains: []string{"version 9", "up to 4"},
		},
		{
			name:     "migration fails",
			fake:     fakeRunner{version: 3, upErr: boom},
			wantIs:   boom,
			contains: []string{"apply migrations"},
		},
		{
			name:     "version unreadable",
			fake:     fakeRunner{versionErr: boom},
			wantIs:   boom,
			contains: []string{"read schema version"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMigrator(t, &tc.fake)
			err := m.up(t.Context())
			if err == nil {
				t.Fatal("up() = nil, want an error")
			}
			if tc.wantIs != nil && !errors.Is(err, tc.wantIs) {
				t.Errorf("up() = %v, want errors.Is %v", err, tc.wantIs)
			}
			for _, want := range tc.contains {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("up() = %q, want it to contain %q", err, want)
				}
			}
		})
	}
}

// golang-migrate's Up returns nil when it stops early, so a cancelled ctx must still be an error
func TestUpInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	f := &fakeRunner{version: 1, waitStop: true}
	m := newTestMigrator(t, f)
	err := m.up(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("up() = %v, want context.Canceled", err)
	}
	if !f.stoppedUp {
		t.Error("Up was not asked to stop")
	}
}

// TestEmbeddedMigrations checks the files compiled into the binary: each version has an up and a
// down file, and lastVersion finds the highest.
func TestEmbeddedMigrations(t *testing.T) {
	files, err := fs.Glob(embedded, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no migrations embedded")
	}

	name := regexp.MustCompile(`^migrations/(\d+)_.+\.(up|down)\.sql$`)
	directions := map[uint64]map[string]bool{}
	var highest uint64
	for _, f := range files {
		match := name.FindStringSubmatch(f)
		if match == nil {
			t.Errorf("%s: want <version>_<name>.up.sql or .down.sql", f)
			continue
		}
		v, err := strconv.ParseUint(match[1], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		if directions[v] == nil {
			directions[v] = map[string]bool{}
		}
		directions[v][match[2]] = true
		highest = max(highest, v)
	}
	for v, d := range directions {
		if !d["up"] || !d["down"] {
			t.Errorf("version %d: want both an up and a down file, have %v", v, d)
		}
	}

	src, err := iofs.New(embedded, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = src.Close() })
	last, err := lastVersion(src)
	if err != nil {
		t.Fatalf("lastVersion() = %v", err)
	}
	if uint64(last) != highest {
		t.Errorf("lastVersion() = %d, want %d", last, highest)
	}
}
