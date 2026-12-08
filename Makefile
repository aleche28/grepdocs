GO_DIR      := src/api
UI_DIR      := src/ui
ENV_FILE    := $(GO_DIR)/.env
ENV_EXAMPLE := $(GO_DIR)/.env.example
MIGR_PATH   := ./database/migrations
SPEC        := $(GO_DIR)/openapi/openapi.yaml
# where the API embeds the UI build from (go:embed cannot reach src/ui/dist)
WEBUI_DIST  := $(GO_DIR)/webui/dist

# OpenAPI linter, run with `go run` rather than a go.mod tool directive: it requires a newer go
# line than the API's and would add its dependencies to the API's module graph. Go caches the
# binary after the first (slow) build. CI and the dev container use the release binary instead
# (VACUUM=vacuum). The version, with the release checksums, lives in .devcontainer/Dockerfile.
VACUUM_VERSION := v$(shell sed -n 's/^ARG VACUUM_VERSION=//p' .devcontainer/Dockerfile)
VACUUM         ?= go run github.com/daveshanley/vacuum@$(VACUUM_VERSION)

# Tag of the image `make image` builds (override: make image IMAGE=grepdocs:test)
IMAGE ?= grepdocs:dev

# The migration CLI needs a postgres:// URL, so it cannot consume the pgx
# keyword/value format. Extract DATABASE_URL from the env file (overridable on
# the command line, e.g. `make migrate-up DATABASE_URL=...`).
DATABASE_URL ?= $(shell sed -n 's/^[[:space:]]*DATABASE_URL[[:space:]]*=[[:space:]]*"\{0,1\}\([^"]*\)"\{0,1\}[[:space:]]*$$/\1/p' $(ENV_FILE))

.PHONY: help infra-up infra-down not-in-dev-container env run build image test test-race fmt fmt-check vet tidy tidy-check lint openapi-lint vuln ci sqlc-generate migrate-up migrate-down migrate-new \
	ui-install ui-dev ui-build ui-embed ui-embed-clean ui-test ui-typecheck ui-lint ui-fmt ui-fmt-check ui-audit ui-ci

help:
	@echo "GrepDocs targets:"
	@echo "  infra-up        Start Postgres, Redis, pgAdmin in Docker"
	@echo "  infra-down      Stop the Docker infra"
	@echo "  env             Create $(ENV_FILE) from $(ENV_EXAMPLE) if missing"
	@echo "  run             Run the API server (go run .)"
	@echo "  build           Build the API module"
	@echo "  image           Build the release image from the root Dockerfile (needs Docker)"
	@echo "  test            Run the test suite (go test ./...)"
	@echo "  test-race       Run the test suite with the race detector"
	@echo "  fmt             Go format (rewrites files)"
	@echo "  fmt-check       Fail if any file is unformatted (prints the diff)"
	@echo "  vet             Vet Go code"
	@echo "  tidy            Sync go.sum with go.mod"
	@echo "  tidy-check      Fail if go.mod/go.sum are not tidy (prints the diff)"
	@echo "  lint            Run golangci-lint"
	@echo "  openapi-lint    Lint the OpenAPI spec with vacuum"
	@echo "  vuln            Run govulncheck (reachable vulnerabilities only)"
	@echo "  ci              Run every check the CI workflows run"
	@echo "  sqlc-generate   Regenerate src/api/dal from schema + queries.sql"
	@echo "  migrate-up      Apply pending migrations"
	@echo "  migrate-down    Roll back the last migration (COUNT=n for more)"
	@echo "  migrate-new     Scaffold a migration: make migrate-new NAME=create_foo"
	@echo "  ui-install      Install the UI dependencies from package-lock.json (npm ci)"
	@echo "  ui-dev          Run the UI dev server on :5173, proxying /api to :3000"
	@echo "  ui-build        Type-check and build the UI into src/ui/dist"
	@echo "  ui-embed        Build the UI and copy it where the API binary embeds it from"
	@echo "  ui-embed-clean  Remove the embedded UI build: the API serves the API only"
	@echo "  ui-test         Run the UI tests (Vitest)"
	@echo "  ui-typecheck    Type-check the UI"
	@echo "  ui-lint         Run ESLint on the UI"
	@echo "  ui-fmt          Prettier format the UI (rewrites files)"
	@echo "  ui-fmt-check    Fail if any UI file is unformatted"
	@echo "  ui-audit        npm audit of the UI's runtime dependencies"
	@echo "  ui-ci           Every UI check CI runs (needs ui-install first)"

infra-up: not-in-dev-container
	docker compose up -d

infra-down: not-in-dev-container
	docker compose down

# The dev container already runs next to the infra, and its Docker-in-Docker variant has a daemon of
# its own: there `docker compose up` would start a second, empty Postgres/Redis/pgAdmin.
not-in-dev-container:
	@if [ -n "$$GREPDOCS_DEV_CONTAINER" ]; then \
		echo "make infra-* runs on the host, not in the dev container (the container already uses the host's infra)." >&2; \
		exit 1; \
	fi

env:
	@test -f $(ENV_FILE) || (cp $(ENV_EXAMPLE) $(ENV_FILE) && echo "Created $(ENV_FILE) — fill in your secrets.")

run:
	cd $(GO_DIR) && go run .

build:
	cd $(GO_DIR) && go build

# The release image for this machine's platform, as CI builds it (.github/workflows/image.yml). Needs
# Docker: on the host, or in the dev container's Docker variant (.devcontainer/docker/).
image:
	@command -v docker >/dev/null 2>&1 || { \
		echo "make image needs Docker: run it on the host or in the Docker dev container (.devcontainer/docker/)." >&2; \
		exit 1; \
	}
	docker build --build-arg REVISION=$(shell git rev-parse HEAD) -t $(IMAGE) .

test:
	cd $(GO_DIR) && go test ./...

test-race:
	cd $(GO_DIR) && go test -race ./...

fmt:
	cd $(GO_DIR) && golangci-lint fmt

fmt-check:
	cd $(GO_DIR) && golangci-lint fmt --diff

vet:
	cd $(GO_DIR) && go vet ./...

tidy:
	cd $(GO_DIR) && go mod tidy

tidy-check:
	cd $(GO_DIR) && go mod tidy -diff

lint:
	cd $(GO_DIR) && golangci-lint run ./...

openapi-lint:
	$(VACUUM) lint --details --fail-severity warn --ruleset $(GO_DIR)/openapi/vacuum.yaml $(SPEC)

vuln:
	cd $(GO_DIR) && go tool govulncheck ./...

# The ui-* checks need node_modules: run `make ui-install` once first.
ci: tidy-check fmt-check vet lint openapi-lint vuln build test-race ui-ci

ui-install:
	cd $(UI_DIR) && npm ci

ui-dev:
	cd $(UI_DIR) && npm run dev

ui-build:
	cd $(UI_DIR) && npm run build

# The next `make run` or `make build` serves the UI from :3000; set FRONTEND_URL to that origin.
# The copy is a snapshot: run this again after changing the UI, or use `make ui-dev` meanwhile.
ui-embed: ui-build ui-embed-clean
	cp -R $(UI_DIR)/dist/. $(WEBUI_DIST)/

# keeps .gitkeep, without which the go:embed pattern would match nothing and the build would fail
ui-embed-clean:
	find $(WEBUI_DIST) -mindepth 1 ! -name .gitkeep -delete

ui-test:
	cd $(UI_DIR) && npm test

ui-typecheck:
	cd $(UI_DIR) && npm run typecheck

ui-lint:
	cd $(UI_DIR) && npm run lint

ui-fmt:
	cd $(UI_DIR) && npm run format

ui-fmt-check:
	cd $(UI_DIR) && npm run format:check

# runtime dependencies only, like govulncheck's reachable-only report: dev tooling never ships
ui-audit:
	cd $(UI_DIR) && npm audit --omit=dev

ui-ci: ui-fmt-check ui-lint ui-audit ui-test ui-build

sqlc-generate:
	cd $(GO_DIR) && sqlc generate

migrate-up: migrate-check
	cd $(GO_DIR) && migrate -path $(MIGR_PATH) -database "$(DATABASE_URL)" up

migrate-down: migrate-check
	cd $(GO_DIR) && migrate -path $(MIGR_PATH) -database "$(DATABASE_URL)" down $(COUNT)

migrate-new:
	@test -n "$(NAME)" || (echo "Usage: make migrate-new NAME=create_foo" && exit 1)
	cd $(GO_DIR) && migrate create -ext sql -dir $(MIGR_PATH) -seq $(NAME)

migrate-check:
	@test -n "$(DATABASE_URL)" || (echo "DATABASE_URL not found in $(ENV_FILE). Set it in the env file (postgres:// URL form) or pass DATABASE_URL=... on the command line." && exit 1)
	@case "$(DATABASE_URL)" in postgres*|postgresql*) ;; *) echo "DATABASE_URL must use the postgres:// URL form for golang-migrate (see $(ENV_EXAMPLE))." && exit 1 ;; esac
