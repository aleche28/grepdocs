// Package webui serves the UI's production build from the API binary, so an instance runs on one
// origin: the browser loads the UI and calls /api on the same host, and the session cookie stays
// same-origin with no CORS.
//
// The build is embedded at compile time from dist/, which `make ui-embed` fills with a copy of
// src/ui/dist (go:embed cannot reach outside the module, so it cannot embed src/ui/dist itself).
// dist/ holds only a committed .gitkeep until then, so `go build` and `go vet` work without a UI
// build, and the binary then serves the API only.
package webui

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"grepdocs/api/httpx"
)

// all: also embeds .gitkeep, which keeps the pattern valid while dist/ has no build in it.
// Without the prefix, a directory with only hidden files is a compile error.
//
//go:embed all:dist
var embedded embed.FS

const (
	indexFile = "index.html"

	// assetsDir is Vite's build.assetsDir: every file in it has a content hash in its name, so a
	// new build never changes a file under an existing name.
	assetsDir = "assets/"

	cacheImmutable  = "public, max-age=31536000, immutable"
	cacheRevalidate = "no-cache" // stored, but checked with the server before every use
)

// Embedded returns the UI build compiled into the binary, and false when there is none.
func Embedded() (fs.FS, bool) {
	dist, err := fs.Sub(embedded, "dist")
	if err != nil {
		return nil, false // cannot happen: "dist" is a valid path
	}
	if _, err := fs.Stat(dist, indexFile); err != nil {
		return nil, false
	}
	return dist, true
}

type handler struct {
	fsys      fs.FS
	index     []byte
	indexETag string
}

// New serves the UI build in fsys: its files as they are, and index.html for every other path, so
// the UI's router handles the page on a reload or a shared link. Mount it outside /api, so an
// unknown API path never gets the HTML page.
func New(fsys fs.FS) (http.Handler, error) {
	index, err := fs.ReadFile(fsys, indexFile)
	if err != nil {
		return nil, fmt.Errorf("read the UI's %s: %w", indexFile, err)
	}
	// embedded files have no modification time, so the ETag is what lets a browser revalidate
	// index.html with a 304 instead of downloading it again
	sum := sha256.Sum256(index)
	return &handler{
		fsys:      fsys,
		index:     index,
		indexETag: `"` + hex.EncodeToString(sum[:16]) + `"`,
	}, nil
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	// "" for the root; Clean also resolves any ".." so the name stays inside fsys
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")

	if name != "" && name != indexFile && !hidden(name) {
		if info, err := fs.Stat(h.fsys, name); err == nil && !info.IsDir() {
			h.serveFile(w, r, name)
			return
		}
		// A missing hashed file is a page from an older build asking for a chunk this build no
		// longer has. Sending index.html in its place would fail as a script with a MIME type
		// error, which hides the real cause.
		if strings.HasPrefix(name, assetsDir) {
			httpx.WriteError(w, http.StatusNotFound, httpx.CodeNotFound, "not found")
			return
		}
	}

	h.serveIndex(w, r)
}

func (h *handler) serveFile(w http.ResponseWriter, r *http.Request, name string) {
	if strings.HasPrefix(name, assetsDir) {
		w.Header().Set("Cache-Control", cacheImmutable)
	} else {
		// files from Vite's public/ (favicon.svg) keep their name across builds
		w.Header().Set("Cache-Control", cacheRevalidate)
	}
	// sets Content-Type from the extension, and handles HEAD and Range requests
	http.ServeFileFS(w, r, h.fsys, name) //nolint:gosec // an fs.FS opens no path outside its root (fs.ValidPath rejects ".."), and name is cleaned
}

// serveIndex sends index.html, which names the current build's hashed files, so the browser must
// check it on every load to pick up a new release.
func (h *handler) serveIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", cacheRevalidate)
	w.Header().Set("ETag", h.indexETag)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// answers If-None-Match with a 304 from the ETag header set above
	http.ServeContent(w, r, indexFile, time.Time{}, bytes.NewReader(h.index))
}

// hidden reports whether any element of name starts with a dot, such as the .gitkeep that the
// embed pattern also picks up: those are never part of the UI.
func hidden(name string) bool {
	for elem := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(elem, ".") {
			return true
		}
	}
	return false
}
