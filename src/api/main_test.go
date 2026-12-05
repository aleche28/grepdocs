package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// testRouter builds the router with a stub UI and a session middleware that records each request
// it wraps.
func testRouter(t *testing.T, withUI bool) (http.Handler, *[]string) {
	t.Helper()
	var sessionPaths []string
	sessions := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sessionPaths = append(sessionPaths, r.URL.Path)
			next.ServeHTTP(w, r)
		})
	}

	var ui http.Handler
	if withUI {
		ui = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<!doctype html>"))
		})
	}

	api := func(r chi.Router) {
		r.Get("/ping", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("pong"))
		})
		// a mounted router, as the real routes are, to check that it gets the JSON 404 too
		auth := chi.NewRouter()
		auth.Get("/google/login", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTemporaryRedirect)
		})
		r.Mount("/auth", auth)
	}

	return newRouter(sessions, ui, api), &sessionPaths
}

func get(h http.Handler, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func assertJSONNotFound(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Errorf("Content-Type = %q, want JSON", got)
	}
	if !strings.Contains(rec.Body.String(), `"code":"not_found"`) {
		t.Errorf("body = %q, want the not_found error envelope", rec.Body.String())
	}
}

func TestRouterServesAPIWithSessions(t *testing.T) {
	h, sessionPaths := testRouter(t, true)

	rec := get(h, "/api/ping")

	if rec.Code != http.StatusOK || rec.Body.String() != "pong" {
		t.Fatalf("GET /api/ping = %d %q, want 200 pong", rec.Code, rec.Body.String())
	}
	if len(*sessionPaths) != 1 {
		t.Errorf("session middleware ran for %v, want /api/ping", *sessionPaths)
	}
}

func TestRouterUnknownAPIPathIsJSON(t *testing.T) {
	h, _ := testRouter(t, true)

	for _, target := range []string{"/api", "/api/", "/api/nope", "/api/auth/nope", "/api/repositories/12/nope"} {
		t.Run(target, func(t *testing.T) {
			assertJSONNotFound(t, get(h, target))
		})
	}
}

func TestRouterServesUIWithoutSessions(t *testing.T) {
	h, sessionPaths := testRouter(t, true)

	for _, target := range []string{"/", "/repositories/12", "/assets/index-abc.js", "/apidocs"} {
		rec := get(h, target)

		if rec.Code != http.StatusOK || rec.Body.String() != "<!doctype html>" {
			t.Errorf("GET %s = %d %q, want the UI", target, rec.Code, rec.Body.String())
		}
	}
	if len(*sessionPaths) != 0 {
		t.Errorf("session middleware ran for %v, want no UI path", *sessionPaths)
	}
}

func TestRouterWithoutUIIsJSONNotFound(t *testing.T) {
	h, _ := testRouter(t, false)

	assertJSONNotFound(t, get(h, "/"))
	assertJSONNotFound(t, get(h, "/repositories/12"))
}
