package routers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

func TestIsValidRedirectPath(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{name: "root", in: "/", want: true},
		{name: "page", in: "/repositories/3", want: true},
		{name: "query", in: "/settings/accounts?result=linked&account_id=3", want: true},
		{name: "max length", in: "/" + strings.Repeat("a", maxRedirectPathLen-1), want: true},
		{name: "empty", in: "", want: false},
		{name: "relative", in: "repositories", want: false},
		{name: "protocol-relative", in: "//evil.com", want: false},
		{name: "double slash inside", in: "/a//b", want: false},
		{name: "absolute URL", in: "https://evil.com", want: false},
		{name: "too long", in: "/" + strings.Repeat("a", maxRedirectPathLen), want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isValidRedirectPath(tc.in); got != tc.want {
				t.Errorf("isValidRedirectPath(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestLoginErrorURL(t *testing.T) {
	const base = "http://ui.test"

	tests := []struct {
		name     string
		code     string
		redirect string
		want     string
	}{
		{name: "access denied", code: loginErrAccessDenied, redirect: "/", want: base + "/login?error=access_denied"},
		{name: "invalid state", code: loginErrInvalidState, redirect: "/", want: base + "/login?error=invalid_state"},
		{name: "login failed", code: loginErrLoginFailed, redirect: "/", want: base + "/login?error=login_failed"},
		{name: "server error", code: loginErrServerError, redirect: "/", want: base + "/login?error=server_error"},
		{name: "not allowed", code: loginErrNotAllowed, redirect: "/", want: base + "/login?error=not_allowed"},
		{
			name:     "keeps the page the user set out for",
			code:     loginErrAccessDenied,
			redirect: "/repositories/3?view=raw",
			want:     base + "/login?error=access_denied&redirect=%2Frepositories%2F3%3Fview%3Draw",
		},
		{name: "drops an invalid redirect", code: loginErrAccessDenied, redirect: "//evil.com", want: base + "/login?error=access_denied"},
		{name: "drops an empty redirect", code: loginErrAccessDenied, redirect: "", want: base + "/login?error=access_denied"},
		{name: "values are escaped", code: "a b&c=d", redirect: "/", want: base + "/login?error=a+b%26c%3Dd"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := loginErrorURL(base, tc.code, tc.redirect); got != tc.want {
				t.Errorf("loginErrorURL() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGoogleAuthError(t *testing.T) {
	tests := []struct {
		errParam string
		want     string
	}{
		{errParam: "access_denied", want: loginErrAccessDenied},
		{errParam: "server_error", want: loginErrLoginFailed},
		{errParam: "invalid_scope", want: loginErrLoginFailed},
		{errParam: "ACCESS_DENIED", want: loginErrLoginFailed}, // OAuth error codes are case-sensitive
	}

	for _, tc := range tests {
		t.Run(tc.errParam, func(t *testing.T) {
			if got := googleAuthError(tc.errParam); got != tc.want {
				t.Errorf("googleAuthError(%q) = %q, want %q", tc.errParam, got, tc.want)
			}
		})
	}
}

// TestSignInBeforeUserFetch covers every outcome decided before the call to
// Google's userinfo endpoint, whose URL is fixed, and the database (no seam yet).
func TestSignInBeforeUserFetch(t *testing.T) {
	tests := []struct {
		name          string
		query         url.Values
		sessState     string
		want          string
		wantExchanges int
	}{
		{
			name:  "no state in session",
			query: url.Values{"state": {"s1"}, "code": {"c"}},
			want:  loginErrInvalidState,
		},
		{
			name:      "state mismatch",
			query:     url.Values{"state": {"other"}, "code": {"c"}},
			sessState: "s1",
			want:      loginErrInvalidState,
		},
		{
			name:      "missing state",
			query:     url.Values{"code": {"c"}},
			sessState: "s1",
			want:      loginErrInvalidState,
		},
		{
			name:      "cancel is read before code",
			query:     url.Values{"state": {"s1"}, "error": {"access_denied"}, "code": {"c"}},
			sessState: "s1",
			want:      loginErrAccessDenied,
		},
		{
			name:      "other Google error",
			query:     url.Values{"state": {"s1"}, "error": {"server_error"}},
			sessState: "s1",
			want:      loginErrLoginFailed,
		},
		{
			name:      "missing code",
			query:     url.Values{"state": {"s1"}},
			sessState: "s1",
			want:      loginErrLoginFailed,
		},
		{
			name:          "failed exchange",
			query:         url.Values{"state": {"s1"}, "code": {"c"}},
			sessState:     "s1",
			want:          loginErrLoginFailed,
			wantExchanges: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// a token endpoint that rejects every code, as Google does an expired one
			exchanges := 0
			tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				exchanges++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			}))
			defer tokenSrv.Close()

			h := &AuthHandler{oauthConfig: &oauth2.Config{
				ClientID: "id",
				Endpoint: oauth2.Endpoint{TokenURL: tokenSrv.URL, AuthStyle: oauth2.AuthStyleInParams},
			}}

			userID, got := h.signIn(context.Background(), tc.query, tc.sessState)
			if got != tc.want || userID != 0 {
				t.Errorf("signIn() = (%d, %q), want (0, %q)", userID, got, tc.want)
			}
			if exchanges != tc.wantExchanges {
				t.Errorf("exchanges = %d, want %d", exchanges, tc.wantExchanges)
			}
		})
	}
}

// TestSignInRefusedByPolicy runs signIn past Google's userinfo endpoint, with
// fake token and userinfo servers. The handler has no database pool: reaching
// UpsertUserByGoogleId would panic, so a refused account is shown to fail
// before any user row could be created.
func TestSignInRefusedByPolicy(t *testing.T) {
	policy := SignInPolicy{Domains: []string{"example.com"}, Emails: []string{"ada@gmail.com"}}

	tests := []struct {
		name     string
		userInfo string // userinfo response body
		want     string
	}{
		{
			name:     "domain outside the list",
			userInfo: `{"id":"1","email":"eve@gmail.com","verified_email":true}`,
			want:     loginErrNotAllowed,
		},
		{
			name:     "subdomain of an allowed domain",
			userInfo: `{"id":"1","email":"bob@eu.example.com","verified_email":true}`,
			want:     loginErrNotAllowed,
		},
		{
			name:     "unverified email in an allowed domain",
			userInfo: `{"id":"1","email":"bob@example.com","verified_email":false}`,
			want:     loginErrNotAllowed,
		},
		{
			name:     "verification missing from the response",
			userInfo: `{"id":"1","email":"ada@gmail.com"}`,
			want:     loginErrNotAllowed,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"access_token":"at","token_type":"Bearer","expires_in":3600}`))
			}))
			defer tokenSrv.Close()

			userInfoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("Authorization"); got != "Bearer at" {
					t.Errorf("userinfo Authorization = %q, want %q", got, "Bearer at")
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.userInfo))
			}))
			defer userInfoSrv.Close()

			h := &AuthHandler{
				oauthConfig: &oauth2.Config{
					ClientID: "id",
					Endpoint: oauth2.Endpoint{TokenURL: tokenSrv.URL, AuthStyle: oauth2.AuthStyleInParams},
				},
				userInfoURL: userInfoSrv.URL,
				policy:      policy,
			}

			query := url.Values{"state": {"s1"}, "code": {"c"}}
			userID, got := h.signIn(context.Background(), query, "s1")
			if got != tc.want || userID != 0 {
				t.Errorf("signIn() = (%d, %q), want (0, %q)", userID, got, tc.want)
			}
		})
	}
}
