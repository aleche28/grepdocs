package main

import (
	"fmt"
	"runtime/debug"
)

// version and revision name the build. The release image sets both at link time (root
// Dockerfile, from image.yml or `make image`):
//
//	go build -ldflags "-X main.version=0.1.0 -X main.revision=<commit>"
//
// A plain `go build` leaves version at "dev" and revision empty, and versionString then takes the
// commit from the VCS information Go records in a binary built inside a git checkout.
var (
	version  = "dev"
	revision string
)

// shortRevisionLen matches the image's `sha-<short>` tags (docker/metadata-action's default)
const shortRevisionLen = 7

// versionString is how the binary names its build, in the startup log and `grepdocs version`:
// "0.1.0 (abc1234)", "dev (abc1234, modified)", or just the version when no commit is known
func versionString() string {
	if revision != "" {
		return formatVersion(version, revision, false)
	}
	// the commit `go build` recorded, and whether the checkout had uncommitted changes; `go run`,
	// `go test` and a build without .git (the image's context has none) record nothing
	var rev string
	var modified bool
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.modified":
				modified = s.Value == "true"
			}
		}
	}
	return formatVersion(version, rev, modified)
}

func formatVersion(version, revision string, modified bool) string {
	if len(revision) > shortRevisionLen {
		revision = revision[:shortRevisionLen]
	}
	switch {
	case revision == "":
		return version
	case modified:
		return fmt.Sprintf("%s (%s, modified)", version, revision)
	default:
		return fmt.Sprintf("%s (%s)", version, revision)
	}
}
