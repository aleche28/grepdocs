package main

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// testFrontend is the UI origin testRouter allows, as FRONTEND_URL
const testFrontend = "https://docs.example.com"

// testRouter builds the router with a stub UI, a session middleware that records each request it
// wraps, a rate limit that marks each response it lets through with X-Limited, 10.0.0.0/8 as the
// trusted proxies and testFrontend as the UI origin.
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
		r.Get("/me", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("me"))
		})
		r.Get("/ip", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(r.RemoteAddr))
		})
		r.Post("/me", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("posted"))
		})
		// a mounted router, as the real routes are, to check that it gets the JSON 404 too
		auth := chi.NewRouter()
		auth.Get("/google/login", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTemporaryRedirect)
		})
		r.Mount("/auth", auth)
	}

	// mounted with a route, as the real health routes are: registering a route on /api before
	// the session middleware is what made chi panic, so a stub without routes would hide it
	health := func(r chi.Router) {
		h := chi.NewRouter()
		h.Get("/live", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("live"))
		})
		r.Mount("/health", h)
	}

	limit := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Limited", "1")
			next.ServeHTTP(w, r)
		})
	}

	return newRouter([]netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}, testFrontend, sessions, limit, ui, api, health), &sessionPaths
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

	rec := get(h, "/api/me")

	if rec.Code != http.StatusOK || rec.Body.String() != "me" {
		t.Fatalf("GET /api/me = %d %q, want 200 me", rec.Code, rec.Body.String())
	}
	if len(*sessionPaths) != 1 {
		t.Errorf("session middleware ran for %v, want /api/me", *sessionPaths)
	}
	if rec.Header().Get("X-Limited") == "" {
		t.Error("rate limit did not run for /api/me")
	}
}

func TestRouterResolvesClientIP(t *testing.T) {
	h, _ := testRouter(t, true)

	tests := []struct {
		name, remote, want string
	}{
		{"from the trusted proxy", "10.0.0.1:51000", "198.51.100.1"},
		{"from anyone else", "192.0.2.1:51000", "192.0.2.1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/ip", nil)
			req.RemoteAddr = tc.remote
			req.Header.Set("X-Forwarded-For", "198.51.100.1")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Body.String() != tc.want {
				t.Errorf("RemoteAddr = %q, want %q", rec.Body.String(), tc.want)
			}
		})
	}
}

func TestRouterServesHealthWithoutSessions(t *testing.T) {
	h, sessionPaths := testRouter(t, true)

	rec := get(h, "/api/health/live")

	if rec.Code != http.StatusOK || rec.Body.String() != "live" {
		t.Fatalf("GET /api/health/live = %d %q, want 200 live", rec.Code, rec.Body.String())
	}
	if len(*sessionPaths) != 0 {
		t.Errorf("session middleware ran for %v, want no health path", *sessionPaths)
	}
	if rec.Header().Get("X-Limited") != "" {
		t.Error("rate limit ran for a health probe")
	}
}

func TestRouterUnknownAPIPathIsJSON(t *testing.T) {
	h, _ := testRouter(t, true)

	for _, target := range []string{
		"/api", "/api/", "/api/nope", "/api/auth/nope", "/api/repositories/12/nope", "/api/health/nope",
	} {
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

func TestRouterAnswersPreflightsBeforeRouting(t *testing.T) {
	h, sessionPaths := testRouter(t, true)

	// /api/me has no OPTIONS route: routing would answer 405
	req := httptest.NewRequest(http.MethodOptions, "/api/me", nil)
	req.Header.Set("Origin", testFrontend)
	req.Header.Set("Access-Control-Request-Method", http.MethodPost)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d, want 204", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != testFrontend {
		t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, testFrontend)
	}
	if len(*sessionPaths) != 0 {
		t.Errorf("session middleware ran for %v, want none for a preflight", *sessionPaths)
	}
}

func TestRouterRefusesCrossSiteRequestsBeforeSessions(t *testing.T) {
	h, sessionPaths := testRouter(t, true)

	send := func(origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/me", nil)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	rec := send("https://evil.example.com")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"code":"cross_origin"`) {
		t.Errorf("POST from another site = %d %q, want 403 cross_origin", rec.Code, rec.Body.String())
	}
	if len(*sessionPaths) != 0 {
		t.Errorf("session middleware ran for %v, want none for a refused request", *sessionPaths)
	}

	if rec := send(testFrontend); rec.Code != http.StatusOK || rec.Body.String() != "posted" {
		t.Errorf("POST from the frontend origin = %d %q, want 200 posted", rec.Code, rec.Body.String())
	}
}

func TestRouterLeavesUIWithoutCORSOrLimit(t *testing.T) {
	h, _ := testRouter(t, true)

	req := httptest.NewRequest(http.MethodGet, "/repositories/12", nil)
	req.Header.Set("Origin", testFrontend)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("Access-Control-Allow-Origin = %q on a UI path, want none", got)
	}
	if rec.Header().Get("X-Limited") != "" {
		t.Error("rate limit ran for a UI path")
	}
}
