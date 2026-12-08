package main

import "testing"

func TestFormatVersion(t *testing.T) {
	tests := []struct {
		name     string
		version  string
		revision string
		modified bool
		want     string
	}{
		{"release", "0.1.0", "f67c635fcd1e46cad2b865b7f297faec90917ad1", false, "0.1.0 (f67c635)"},
		{"short revision kept whole", "0.1.0", "f67c63", false, "0.1.0 (f67c63)"},
		{"local build with changes", "dev", "f67c635fcd1e46cad2b865b7f297faec90917ad1", true, "dev (f67c635, modified)"},
		{"no commit known", "dev", "", false, "dev"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatVersion(tc.version, tc.revision, tc.modified); got != tc.want {
				t.Errorf("formatVersion(%q, %q, %v) = %q, want %q", tc.version, tc.revision, tc.modified, got, tc.want)
			}
		})
	}
}

// The link-time revision wins over the VCS information, so an image built from a tree with local
// changes still names the commit it was given.
func TestVersionStringUsesLinkTimeValues(t *testing.T) {
	oldVersion, oldRevision := version, revision
	t.Cleanup(func() { version, revision = oldVersion, oldRevision })
	version, revision = "0.1.0", "f67c635fcd1e46cad2b865b7f297faec90917ad1"

	if got, want := versionString(), "0.1.0 (f67c635)"; got != want {
		t.Errorf("versionString() = %q, want %q", got, want)
	}
}

func TestRunVersion(t *testing.T) {
	if err := run(t.Context(), []string{"version"}); err != nil {
		t.Errorf("run(version) = %v, want nil", err)
	}
}
