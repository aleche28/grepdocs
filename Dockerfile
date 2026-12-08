# syntax=docker/dockerfile:1

# Release image: the API binary with the UI build embedded, so an instance serves both on one
# origin and one port. Build it from the repo root:
#
#   docker build -t grepdocs .
#
# Configuration comes only from environment variables (docs/configuration.md): .dockerignore keeps
# .env out of the build context, and the binary starts without one.
#
# The two build stages run on the build machine's platform ($BUILDPLATFORM) and Go cross-compiles
# for the target, so a multi-platform build never runs npm or the Go compiler under emulation.

# --- UI ---------------------------------------------------------------------------------------
# Keep the tag in step with src/ui/.nvmrc. The output is plain JS and CSS, the same on every platform.
FROM --platform=$BUILDPLATFORM node:26.14.0-trixie-slim AS ui
WORKDIR /src/ui
# the lock file first, so the dependency layer is reused until it changes
COPY src/ui/package.json src/ui/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY src/ui/ ./
RUN npm run build

# --- API --------------------------------------------------------------------------------------
# Keep the tag in step with the toolchain line in src/api/go.mod, as in .devcontainer/Dockerfile.
# The image sets GOTOOLCHAIN=local, so a newer toolchain line is not downloaded here: the build
# uses this Go, and fails only if the go line in go.mod asks for a newer one.
FROM --platform=$BUILDPLATFORM golang:1.27.4-trixie AS api
WORKDIR /src/api
COPY src/api/ ./
# where go:embed picks the UI up (webui/webui.go), as `make ui-embed` does locally
COPY --from=ui /src/ui/dist/ ./webui/dist/
ARG TARGETOS
ARG TARGETARCH
# What `grepdocs version` and the startup log print (src/api/version.go). The context has no .git,
# so Go records no commit here: image.yml passes a release's tag (the "v" is dropped) and commit,
# and `make image` the commit. Declared just before the build, so they only invalidate this layer.
ARG VERSION=dev
ARG REVISION=
# CGO_ENABLED=0: a static binary, which the distroless static image needs (it has no libc).
# -trimpath drops local paths from the binary; -s -w drop the symbol table and DWARF debug info.
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION#v} -X main.revision=${REVISION}" \
    -o /out/grepdocs .

# --- Runtime ----------------------------------------------------------------------------------
# No shell, package manager or libc: only CA certificates (for Google and GitHub), tzdata and a
# nonroot user (65532). Pinned by digest because distroless has no version tags; Dependabot bumps
# the digest when the image is republished.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=api /out/grepdocs /grepdocs
USER nonroot:nonroot
# Secure session cookies and no Swagger UI. An operator serves the image over HTTPS (Google accepts
# plain-HTTP OAuth redirects only for localhost, where browsers also accept Secure cookies);
# override with -e ENV=development.
ENV ENV=production
# the API listens on :3000 (main.go)
EXPOSE 3000
ENTRYPOINT ["/grepdocs"]

# Readiness, for Compose's `depends_on: condition: service_healthy` and `docker ps`; Kubernetes
# ignores HEALTHCHECK and probes /api/health/live and /api/health/ready itself. Exec form: the
# image has no shell, and `healthcheck` already exits 1 with the reason when the API is not ready.
# - start-period 60s, start-interval 2s: checks every 2s while the API starts (and migrates),
#   without counting failures; the first success ends the start period
# - interval 30s, retries 3: then every 30s, unhealthy after 3 failures in a row (about 1.5 min)
# - timeout 5s: longer than the command's own 3s, itself longer than the readiness check's 2s,
#   so the reason always comes from the innermost timeout
HEALTHCHECK --start-period=60s --start-interval=2s --interval=30s --timeout=5s --retries=3 \
    CMD ["/grepdocs", "healthcheck"]