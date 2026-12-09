# CI and code quality

Moved from `AGENTS.md`. Read it before changing workflows, lint config, or pinned tool versions.

Four workflows in `.github/workflows/`. `ci.yml` and `security.yml` call `make` from the repo root
(the Makefile does the `cd src/api`, so do not set a default `working-directory`); `image.yml` uses
the Docker actions and `release.yml` uses release-please:

- `ci.yml` — job `check` (`tidy-check`, `vet`, `build`, `test-race`, with Postgres and Redis
  service containers and `TEST_DATABASE_URL` and `TEST_REDIS_ADDR` set for the tests that need
  them), job `lint`
  (`golangci-lint-action`, which also reports formatting, so `fmt-check` is not run separately,
  then `make openapi-lint`), and job `ui` (`ui-install`, `ui-fmt-check`, `ui-lint`, `ui-test`,
  `ui-build`, which also type-checks).
- `security.yml` — `make vuln` (govulncheck) and `make ui-audit` (`npm audit`) on PRs, pushes to
  `main`, a weekly cron, and manually.
- `image.yml` — the release image from the root `Dockerfile`, on the same triggers as
  `security.yml` plus every pushed `vX.Y.Z` tag. Job `build` builds linux/amd64 into Docker, scans
  it with Trivy, smoke-tests it, then builds linux/amd64 and linux/arm64 without pushing. Job
  `push`, only on a push to `main` or of a release tag, rebuilds both from the GitHub Actions build
  cache, pushes them to `ghcr.io/<owner>/grepdocs` with an SBOM and provenance attached, and signs
  the pushed digest with cosign (keyless). A push to `main` is tagged `sha-<short>` and `main`; a
  release tag `vX.Y.Z` is tagged `X.Y.Z`, `X.Y` and `latest`, and a pre-release `vX.Y.Z-rc.N` only
  `X.Y.Z-rc.N`. On a release tag, job `release-notes` then adds a "Container image" section to the
  tag's GitHub release: the pull command, the digest and the `cosign verify` command. `make image`
  builds the same image locally, for the current platform only.
- `release.yml` — release-please, on every push to `main`. It keeps one release PR open with the
  next version and its `CHANGELOG.md` section, computed from the conventional commits since the
  last release; merging it tags `vX.Y.Z` and creates the GitHub release, and the tag starts
  `image.yml`. Cutting a release, and the GitHub App it needs, are in `docs/howto/release.md`.

Image workflow rules:

- Only the `push` job has `packages: write` and `id-token: write`, and it runs only on a push to
  `main` or of a `v*` tag: a PR, including one from a fork, never pushes or signs. Keep any new
  step that needs a write permission in that job. The one exception is `release-notes`, which has
  `contents: write` to edit the release and runs only on a tag, after `push`: in its own job, so
  the `push` job never gets write access to the repository.
- `release-notes` gets the digest from the `push` job's output. It finds its section again by the
  `<!-- image.yml: container image -->` marker, so a re-run replaces it rather than adding a second
  one, and it leaves a tag without a GitHub release (a pre-release pushed by hand) alone.
- The binary reports its build (`grepdocs version`, and the first line of the startup log) from
  the `VERSION` and `REVISION` build args, which the Dockerfile links in with `-X main.version` and
  `-X main.revision` (`src/api/version.go`). The workflow's `VERSION` and `REVISION` env set them:
  the tag and its commit on a release tag, and `dev` with no commit otherwise. Do not pass the
  commit on other builds: a value that changes on every commit rebuilds the Go binary for both
  platforms even when `src/api` and `src/ui` did not change, and re-pushes `main`. Every build step
  passes the same args, or the push job would miss the build job's cache. The smoke test checks
  what `version` prints.
- `sha-<short>` is tagged on `main` only: a release tag of the same commit, whose binary differs,
  would overwrite it.
- Both platforms build on every PR. The Dockerfile's build stages run on `$BUILDPLATFORM` and Go
  cross-compiles, so arm64 needs no QEMU; keep the final stage free of `RUN`, or it would.
- The scan fails on **fixable** HIGH and CRITICAL findings only (`ignore-unfixed`), in OS packages,
  in the Go binary (modules and the Go standard library) and secrets in the image. A finding with
  no fix would fail every build with nothing to do about it. The table goes to the job summary.
  Unlike govulncheck, the scan cannot tell whether vulnerable code is reachable: a Go security
  release fails it until the `toolchain` line in `go.mod` and the `golang` tag of the root
  `Dockerfile` are bumped together (see below). To accept a finding, add its ID to a
  `.trivyignore` at the repo root with a comment giving the reason and a date to review it; never
  lower the severity or drop `exit-code`.
- The weekly run rebuilds and rescans `main`, because new CVEs are published against an image
  that has not changed; it does not push.
- The smoke test runs the image with `--network host` against the job's Postgres and Redis
  services and throwaway settings (a `TOKEN_ENCRYPTION_KEY` generated per run, masked, never
  committed). It waits for the image's own `HEALTHCHECK`, then checks `/api/health/ready`, that `/`
  serves the embedded UI and that an unknown `/api` path is a JSON `404 not_found`. A new required
  setting must be added to its `docker run` too, or the image fails config validation there.
- GHCR creates a new package private: after the first push, set it to public once in the package
  settings. The `org.opencontainers.image.source` annotation links the package to the repository.
- Verify a pushed image with the `cosign verify` command printed in the `push` job's summary: the
  certificate identity is this workflow on the ref it ran for, `refs/heads/main` or
  `refs/tags/vX.Y.Z`.
- The weekly run rescans `main` only, not the released images.

Release workflow rules:

- release-please runs with a token of the release GitHub App (`RELEASE_APP_CLIENT_ID` variable,
  `RELEASE_APP_PRIVATE_KEY` secret), never `GITHUB_TOKEN`. GitHub starts no workflow for a PR or a
  tag created with `GITHUB_TOKEN`, so the release PR would never get the checks the `main` ruleset
  requires, and the tag would never start `image.yml`. The token is narrowed to contents, pull
  requests and issues (for the PR's labels), and only this job can see it.
- How commits map to versions and changelog sections (`bump-minor-pre-major`,
  `bump-patch-for-minor-pre-major`, `changelog-sections` in `release-please-config.json`) is in
  `docs/howto/release.md` → "Versions": change the config and that section together.
- `CHANGELOG.md` and `.release-please-manifest.json` are written by release-please, in its PR:
  never edit them by hand.
- `bootstrap-sha` in `release-please-config.json` is the commit the first release's notes start
  after. It matters only until the first release exists; leave it in place.
- The `concurrency` group never cancels a run: a cancelled run could leave a tag without its
  release.

Rules worth preserving:

- Linting is configured in `src/api/.golangci.yml`. Fix findings rather than suppress them; when a
  finding is a false positive, use `//nolint:<linter> // <reason>` on the line (or the line above).
  `nolintlint` rejects directives without a linter or reason, and flags unused ones. Prefer a
  per-line directive over a global exclusion, so new occurrences are still caught.
- Formatting is gofumpt + gci (imports: standard, third-party, then `grepdocs/api`). Run `make fmt`.
  `gofumpt.module-path` must stay set: without a dot in its first element, `grepdocs/api` looks
  like a standard-library path to gofumpt, and it then fights gci over import groups. Editors hit
  the same trap (gofumpt on stdin cannot see `go.mod`), so `.vscode/settings.json` and `.nvim.lua`
  format Go with `golangci-lint fmt` and this config instead; `.nvim.lua` needs `'exrc'` and `:trust`.
- The Go version is the `toolchain` line in `src/api/go.mod`. CI reads it via `go-version-file`
  (setup-go sets `GOTOOLCHAIN=local`), so bumping that line is how CI's Go changes.
- The UI's Node version is `src/ui/.nvmrc`, which CI reads via `node-version-file`, so bumping it
  is how CI's Node changes. `engines` in `package.json` is the minimum the dependencies need, not
  the version to use.
- `make ui-audit` is `npm audit --omit=dev`: runtime dependencies only, like govulncheck's
  reachable-only report. Dev tooling (ESLint, Vite) never ships to the browser, and a finding there
  would fail the build with no runtime impact.
- After any `go get`, check the `go` line in the diff: a dependency (or a `go tool` dependency,
  which shares the module graph) requiring a newer Go raises it silently.
- Versions: govulncheck is pinned by the `tool` directive in `go.mod`, UI packages by
  `package-lock.json`, actions by commit SHA with a `# vX.Y.Z` comment, and images by tag in
  `docker-compose.yml`, `deploy/compose.yaml` and the `FROM` lines of `.devcontainer/Dockerfile` and the root
  `Dockerfile`; Dependabot (`.github/dependabot.yml`) bumps all of them, and the dev container
  features, weekly. The one exception is the distroless base of the root `Dockerfile`, pinned by
  tag and digest: it has no version tags, so the digest is the only pin, and Dependabot bumps it.
- golangci-lint, sqlc, golang-migrate and vacuum are pinned by the `ARG`s in
  `.devcontainer/Dockerfile`, each with the sha256 of its linux amd64 and arm64 release archive. It
  is the single place for these versions: CI reads `GOLANGCI_LINT_VERSION`, `VACUUM_VERSION` and
  `VACUUM_SHA256_AMD64` from it, and the Makefile reads `VACUUM_VERSION`. Dependabot does not touch
  them: bump a version together with both checksums (take them from the release's checksum file, or
  `shasum -a 256` the archives; sqlc publishes none), and update your local golangci-lint too. Keep
  `SQLC_VERSION` equal to the version in the header of the generated `src/api/dal` files.
- The Postgres and Redis images of the services in `ci.yml`'s `check` job and `image.yml`'s
  `build` job are the ones `docker-compose.yml` and `deploy/compose.yaml` run. Dependabot bumps
  both compose files in one PR per image, but not the workflows, so bump both workflows' tags with
  it. The Postgres
  and Redis tests fail rather than skip when `CI` is set and `TEST_DATABASE_URL` or
  `TEST_REDIS_ADDR` is not, so a workflow that loses a variable fails instead of silently testing
  less.
- The `golang` tag of both Dockerfiles should follow the `toolchain` line in `go.mod`. In
  `.devcontainer/Dockerfile` a mismatch is not an error (`GOTOOLCHAIN` stays `auto`, so the newer
  one is downloaded), only slower. The root `Dockerfile` builds in the `golang` image itself, which
  sets `GOTOOLCHAIN=local`: a behind tag silently builds the release with the older Go. Its `node`
  tag follows `src/ui/.nvmrc` the same way; Dependabot cannot see either link, so bump them together.
- The OpenAPI linter is vacuum, run with `go run …@$(VACUUM_VERSION)` from the Makefile (no install
  needed). It is not a `tool` directive on purpose: it requires a newer `go` line than the API's
  and would add its dependencies to the API's module graph. CI downloads the release binary
  instead (compiling it took ~5 min per run), checks it against `VACUUM_SHA256_AMD64` from
  `.devcontainer/Dockerfile`, and calls `make openapi-lint VACUUM=vacuum`; the dev container image
  has the same binary and sets `VACUUM=vacuum`. Bump it in the Dockerfile (see the rule above); a
  checksum mismatch fails the install step. Warnings fail the build (`--fail-severity warn`): fix the spec rather
  than disabling a rule. The ruleset is `src/api/openapi/vacuum.yaml` (recommended rules); it turns
  off only rules that conflict with a project convention, each with its reason. Locally, the first
  run downloads and compiles vacuum (slow); Go caches the binary, so later runs are fast.
- Workflows get `permissions: contents: read` and `persist-credentials: false`; widen per job only
  when a step needs it.

