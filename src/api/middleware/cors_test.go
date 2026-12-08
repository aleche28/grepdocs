package middleware

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const testOrigin = "https://docs.example.com"

// serveCORS runs req through CORS(testOrigin) and reports whether the next handler ran
func serveCORS(t *testing.T, req *http.Request) (*httptest.ResponseRecorder, bool) {
	t.Helper()
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	rec := httptest.NewRecorder()
	CORS(testOrigin)(next).ServeHTTP(rec, req)
	return rec, called
}

func preflight(origin string) *http.Request {
	req := httptest.NewRequest(http.MethodOptions, "/api/repositories", nil)
	req.Header.Set("Origin", origin)
	req.Header.Set("Access-Control-Request-Method", http.MethodPost)
	req.Header.Set("Access-Control-Request-Headers", "content-type")
	return req
}

func assertVaryOrigin(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if !slices.Contains(rec.Header().Values("Vary"), "Origin") {
		t.Errorf("Vary = %q, want it to include Origin", rec.Header().Values("Vary"))
	}
}

func assertErrorCode(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status {
		t.Errorf("status = %d, want %d", rec.Code, status)
	}
	if !strings.Contains(rec.Body.String(), `"code":"`+code+`"`) {
		t.Errorf("body = %q, want the %s error envelope", rec.Body.String(), code)
	}
}

func TestCORSAllowsTheFrontendOrigin(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/users/me", nil)
	req.Header.Set("Origin", testOrigin)

	rec, called := serveCORS(t, req)

	if !called {
		t.Fatal("next handler did not run")
	}
	h := rec.Header()
	if got := h.Get("Access-Control-Allow-Origin"); got != testOrigin {
		t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, testOrigin)
	}
	if got := h.Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Errorf("Access-Control-Allow-Credentials = %q, want true", got)
	}
	if got := h.Get("Access-Control-Expose-Headers"); got != "Retry-After" {
		t.Errorf("Access-Control-Expose-Headers = %q, want Retry-After", got)
	}
	assertVaryOrigin(t, rec)
}

func TestCORSIgnoresOtherOrigins(t *testing.T) {
	for _, origin := range []string{
		"https://evil.example.com",
		"https://docs.example.com.evil.example",
		"http://docs.example.com", // another scheme is another origin
		"null",
		"", // same-origin, or not a browser
	} {
		t.Run(origin, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/users/me", nil)
			if origin != "" {
				req.Header.Set("Origin", origin)
			}

			rec, called := serveCORS(t, req)

			if !called {
				t.Fatal("next handler did not run")
			}
			for _, name := range []string{"Access-Control-Allow-Origin", "Access-Control-Allow-Credentials", "Access-Control-Expose-Headers"} {
				if got := rec.Header().Get(name); got != "" {
					t.Errorf("%s = %q, want none", name, got)
				}
			}
			assertVaryOrigin(t, rec)
		})
	}
}

func TestCORSAnswersThePreflight(t *testing.T) {
	rec, called := serveCORS(t, preflight(testOrigin))

	if called {
		t.Error("next handler ran for a preflight")
	}
	if rec.Code != http.StatusNoContent {
		t.Errorf("status = %d, want 204", rec.Code)
	}
	h := rec.Header()
	want := map[string]string{
		"Access-Control-Allow-Origin":      testOrigin,
		"Access-Control-Allow-Credentials": "true",
		"Access-Control-Allow-Methods":     "GET, POST, PATCH, DELETE",
		"Access-Control-Allow-Headers":     "Content-Type",
		"Access-Control-Max-Age":           "600",
	}
	for name, value := range want {
		if got := h.Get(name); got != value {
			t.Errorf("%s = %q, want %q", name, got, value)
		}
	}
	assertVaryOrigin(t, rec)
}

func TestCORSRefusesAnotherOriginsPreflight(t *testing.T) {
	rec, called := serveCORS(t, preflight("https://evil.example.com"))

	if called {
		t.Error("next handler ran for a refused preflight")
	}
	assertErrorCode(t, rec, http.StatusForbidden, "cross_origin")
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("Access-Control-Allow-Origin = %q, want none", got)
	}
}

// An OPTIONS request that is not a preflight (no Access-Control-Request-Method) is routed as any
// other request
func TestCORSPassesOtherOptionsRequests(t *testing.T) {
	req := httptest.NewRequest(http.MethodOptions, "/api/repositories", nil)
	req.Header.Set("Origin", testOrigin)

	_, called := serveCORS(t, req)

	if !called {
		t.Error("next handler did not run")
	}
}

func TestCrossOrigin(t *testing.T) {
	guard := CrossOrigin(testOrigin)

	tests := []struct {
		name, method string
		headers      map[string]string
		wantRefused  bool
	}{
		{"POST from another site", http.MethodPost, map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example.com"}, true},
		{"DELETE from a sibling subdomain", http.MethodDelete, map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "https://evil.example.com"}, true},
		{"POST from another site, old browser", http.MethodPost, map[string]string{"Origin": "https://evil.example.com"}, true},
		{"POST from the frontend origin", http.MethodPost, map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": testOrigin}, false},
		{"POST from the same origin", http.MethodPost, map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "https://api.example.com"}, false},
		{"POST without browser headers", http.MethodPost, nil, false},
		{"GET from another site", http.MethodGet, map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example.com"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				called = true
				w.WriteHeader(http.StatusOK)
			})
			req := httptest.NewRequest(tc.method, "https://api.example.com/api/repositories", nil)
			for name, value := range tc.headers {
				req.Header.Set(name, value)
			}
			rec := httptest.NewRecorder()

			guard(next).ServeHTTP(rec, req)

			if called == tc.wantRefused {
				t.Errorf("next handler ran = %v, want %v", called, !tc.wantRefused)
			}
			if tc.wantRefused {
				assertErrorCode(t, rec, http.StatusForbidden, "cross_origin")
			}
		})
	}
}
