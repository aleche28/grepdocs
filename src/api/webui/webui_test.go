package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

const indexHTML = `<!doctype html><title>GrepDocs</title><script src="/assets/index-abc123.js"></script>`

func testBuild() fstest.MapFS {
	return fstest.MapFS{
		"index.html":              {Data: []byte(indexHTML)},
		"favicon.svg":             {Data: []byte("<svg></svg>")},
		"assets/index-abc123.js":  {Data: []byte("console.log(1)")},
		"assets/index-def456.css": {Data: []byte("body{}")},
		".gitkeep":                {Data: nil},
	}
}

func newTestHandler(t *testing.T) http.Handler {
	t.Helper()
	h, err := New(testBuild())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return h
}

func serve(h http.Handler, method, target string, header http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	for k, v := range header {
		req.Header[k] = v
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestServesIndexForUIPaths(t *testing.T) {
	h := newTestHandler(t)

	for _, target := range []string{
		"/",
		"/index.html", // no redirect to "/", unlike http.FileServer
		"/repositories/12/documents/5",
		"/settings/accounts?result=linked",
		"/no/such/page",
		"/assets",           // the directory itself, never a listing
		"/.gitkeep",         // hidden files are not part of the UI
		"/../../etc/passwd", // cleaned to a path inside the build
	} {
		t.Run(target, func(t *testing.T) {
			rec := serve(h, http.MethodGet, target, nil)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if got := rec.Body.String(); got != indexHTML {
				t.Errorf("body = %q, want index.html", got)
			}
			if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Errorf("Content-Type = %q", got)
			}
			if got := rec.Header().Get("Cache-Control"); got != cacheRevalidate {
				t.Errorf("Cache-Control = %q, want %q", got, cacheRevalidate)
			}
			if rec.Header().Get("ETag") == "" {
				t.Error("no ETag on index.html")
			}
		})
	}
}

func TestIndexRevalidatesWithETag(t *testing.T) {
	h := newTestHandler(t)
	etag := serve(h, http.MethodGet, "/", nil).Header().Get("ETag")

	rec := serve(h, http.MethodGet, "/repositories", http.Header{"If-None-Match": {etag}})

	if rec.Code != http.StatusNotModified {
		t.Fatalf("status = %d, want 304", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("304 has a body: %q", rec.Body.String())
	}
}

func TestServesBuildFiles(t *testing.T) {
	h := newTestHandler(t)

	tests := []struct {
		target, body, contentType, cacheControl string
	}{
		{"/assets/index-abc123.js", "console.log(1)", "text/javascript; charset=utf-8", cacheImmutable},
		{"/assets/index-def456.css", "body{}", "text/css; charset=utf-8", cacheImmutable},
		{"/favicon.svg", "<svg></svg>", "image/svg+xml", cacheRevalidate},
	}
	for _, tt := range tests {
		t.Run(tt.target, func(t *testing.T) {
			rec := serve(h, http.MethodGet, tt.target, nil)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if got := rec.Body.String(); got != tt.body {
				t.Errorf("body = %q, want %q", got, tt.body)
			}
			if got := rec.Header().Get("Content-Type"); got != tt.contentType {
				t.Errorf("Content-Type = %q, want %q", got, tt.contentType)
			}
			if got := rec.Header().Get("Cache-Control"); got != tt.cacheControl {
				t.Errorf("Cache-Control = %q, want %q", got, tt.cacheControl)
			}
		})
	}
}

func TestMissingAssetIsNotFound(t *testing.T) {
	h := newTestHandler(t)

	rec := serve(h, http.MethodGet, "/assets/index-old999.js", nil)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"code":"not_found"`) {
		t.Errorf("body = %q, want the not_found error envelope", rec.Body.String())
	}
}

func TestHeadHasNoBody(t *testing.T) {
	h := newTestHandler(t)

	for _, target := range []string{"/", "/assets/index-abc123.js"} {
		rec := serve(h, http.MethodHead, target, nil)

		if rec.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want 200", target, rec.Code)
		}
		if rec.Body.Len() != 0 {
			t.Errorf("%s: HEAD has a body", target)
		}
	}
}

func TestRejectsOtherMethods(t *testing.T) {
	h := newTestHandler(t)

	rec := serve(h, http.MethodPost, "/repositories", nil)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
	if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
		t.Errorf("Allow = %q, want %q", got, "GET, HEAD")
	}
}

func TestNewWithoutIndex(t *testing.T) {
	build := testBuild()
	delete(build, "index.html")

	if _, err := New(build); err == nil {
		t.Fatal("New succeeded without index.html")
	}
}
