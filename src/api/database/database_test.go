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
	dirty      bool
	versionErr error // returned by every Version call, e.g. migrate.ErrNilVersion
	upErr      error
	forceErr   error
	forced     *int // the version Force was called with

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

func (f *fakeRunner) Version() (uint, bool, error) { return f.version, f.dirty, f.versionErr }
func (f *fakeRunner) Close() (error, error)        { return nil, nil }

func (f *fakeRunner) Force(v int) error {
	f.forced = &v
	return f.forceErr
}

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
			name:     "dirty: forces the version before it, across a gap",
			fake:     fakeRunner{version: 4, upErr: migrate.ErrDirty{Version: 4}},
			contains: []string{"dirty at version 4", `"grepdocs migrate force 3"`},
		},
		{
			name:     "dirty at the first migration: forces no version",
			fake:     fakeRunner{version: 1, upErr: migrate.ErrDirty{Version: 1}},
			contains: []string{"dirty at version 1", `"grepdocs migrate force -1"`},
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

func TestForce(t *testing.T) {
	for _, v := range []int{-1, 1, 3, 4} {
		t.Run(strconv.Itoa(v), func(t *testing.T) {
			f := &fakeRunner{}
			if err := newTestMigrator(t, f).force(v); err != nil {
				t.Fatalf("force(%d) = %v, want nil", v, err)
			}
			if f.forced == nil || *f.forced != v {
				t.Errorf("Force called with %v, want %d", f.forced, v)
			}
		})
	}
}

func TestForceRefuses(t *testing.T) {
	tests := []struct {
		name string
		v    int
		want string
	}{
		{"below -1", -2, "must be a migration version, or -1"},
		{"a gap between migrations", 2, "no migration 2 in this binary, which knows up to 4"},
		{"newer than this binary", 9, "no migration 9"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeRunner{}
			err := newTestMigrator(t, f).force(tc.v)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("force(%d) = %v, want an error containing %q", tc.v, err, tc.want)
			}
			if f.forced != nil {
				t.Errorf("Force called with %d, want it not called", *f.forced)
			}
		})
	}
}

func TestForceFails(t *testing.T) {
	boom := errors.New("boom")
	err := newTestMigrator(t, &fakeRunner{forceErr: boom}).force(3)
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "record version 3") {
		t.Errorf("force(3) = %v, want it to wrap %v", err, boom)
	}
}

func TestVersion(t *testing.T) {
	tests := []struct {
		name string
		fake fakeRunner
		want string
	}{
		{"clean", fakeRunner{version: 4}, "4"},
		{"dirty", fakeRunner{version: 3, dirty: true}, "3 (dirty)"},
		{"empty database", fakeRunner{versionErr: migrate.ErrNilVersion}, "none"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := newTestMigrator(t, &tc.fake).version()
			if err != nil {
				t.Fatalf("version() error = %v", err)
			}
			if got.String() != tc.want {
				t.Errorf("version() = %q, want %q", got, tc.want)
			}
		})
	}

	boom := errors.New("boom")
	if _, err := newTestMigrator(t, &fakeRunner{versionErr: boom}).version(); !errors.Is(err, boom) {
		t.Errorf("version() error = %v, want it to wrap %v", err, boom)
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
