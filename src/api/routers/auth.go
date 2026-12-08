package routers

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"

	"grepdocs/api/dal"
	"grepdocs/api/httpx"
	"grepdocs/api/models"
	"grepdocs/api/session"
)

// googleUserInfoURL is Google's v2 userinfo endpoint
const googleUserInfoURL = "https://www.googleapis.com/oauth2/v2/userinfo"

type AuthHandler struct {
	oauthConfig *oauth2.Config
	userInfoURL string // googleUserInfoURL, or a test server
	frontendURL string
	policy      SignInPolicy
	dbPool      *pgxpool.Pool
	sessionMgr  *session.SessionManager
}

// AuthRoutes initializes the authentication routes. frontendURL is the UI
// origin the callback redirects to, without a trailing slash; policy decides
// which Google accounts may sign in.
func AuthRoutes(config *oauth2.Config, frontendURL string, policy SignInPolicy, pool *pgxpool.Pool, sm *session.SessionManager) chi.Router {
	h := &AuthHandler{
		oauthConfig: config,
		userInfoURL: googleUserInfoURL,
		frontendURL: frontendURL,
		policy:      policy,
		dbPool:      pool,
		sessionMgr:  sm,
	}

	r := chi.NewRouter()

	r.Get("/google/login", h.googleLogin)
	r.Get("/google/callback", h.googleCallback)
	r.Post("/logout", h.logout)

	return r
}

// Values of the error query parameter on FRONTEND_URL/login when Google
// sign-in fails. They are a stable contract mirrored by the UI
// (src/ui/src/api/auth.ts), and never carry Google-supplied text.
const (
	loginErrAccessDenied = "access_denied" // the user cancelled at Google
	loginErrInvalidState = "invalid_state" // state missing or wrong (expired flow, second tab)
	loginErrLoginFailed  = "login_failed"  // Google error, no code, or a bad code
	loginErrNotAllowed   = "not_allowed"   // the account is outside ALLOWED_EMAIL_DOMAINS / ALLOWED_EMAILS
	loginErrServerError  = "server_error"  // anything else
)

// loginErrorURL returns the UI login page that ends a failed sign-in, for the
// UI origin frontend (FRONTEND_URL). redirect is the page the user set out
// for, kept so that signing in again still lands there; "/" and an invalid
// path are left out.
func loginErrorURL(frontend, code, redirect string) string {
	v := url.Values{"error": {code}}
	if redirect != "/" && isValidRedirectPath(redirect) {
		v.Set("redirect", redirect)
	}
	return frontend + "/login?" + v.Encode()
}

// googleAuthError maps Google's OAuth error parameter (RFC 6749 §4.1.2.1) to a
// redirect code. Only a cancel gets its own code: the raw value is
// Google-supplied, so it never reaches the URL.
func googleAuthError(errParam string) string {
	if errParam == "access_denied" {
		return loginErrAccessDenied
	}
	return loginErrLoginFailed
}

// googleLogin initiates the Google OAuth flow
func (h *AuthHandler) googleLogin(w http.ResponseWriter, r *http.Request) {
	redirectPath := r.URL.Query().Get("redirect")
	if !isValidRedirectPath(redirectPath) {
		redirectPath = "/"
	}

	// Generate a random state token for CSRF protection
	state, err := generateStateToken()
	if err != nil {
		log.Printf("auth: generating oauth state: %v", err)
		h.redirectLoginError(w, r, loginErrServerError, redirectPath)
		return
	}

	// Store state in session for verification in callback
	sess, _ := session.GetSession(h.sessionMgr, r)
	sess.SetOAuthStateToken(state)
	sess.SetUIRedirectPage(redirectPath)

	// offline to get a refresh token for long-term access
	authURL := h.oauthConfig.AuthCodeURL(state, oauth2.AccessTypeOffline)
	http.Redirect(w, r, authURL, http.StatusTemporaryRedirect)
}

// googleCallback handles the OAuth callback from Google. It is a full-page
// navigation, so every failure redirects to the UI's login page with an error
// code rather than writing an error envelope.
func (h *AuthHandler) googleCallback(w http.ResponseWriter, r *http.Request) {
	// both single-use: read them before any early return, so neither outlives
	// this flow
	sess, _ := session.GetSession(h.sessionMgr, r)
	sessState := sess.GetOAuthStateToken()
	redirectPath := sess.GetUIRedirectPage()

	userID, failCode := h.signIn(r.Context(), r.URL.Query(), sessState)
	if failCode != "" {
		h.redirectLoginError(w, r, failCode, redirectPath)
		return
	}

	// Regenerate the session ID before it holds the user, to prevent fixation:
	// if this fails, the session saved under the old ID is still anonymous
	if err := h.sessionMgr.Regenerate(r.Context(), sess); err != nil {
		log.Printf("auth: regenerating session: %v", err)
		h.redirectLoginError(w, r, loginErrServerError, redirectPath)
		return
	}
	sess.SetUserID(userID)

	// backstop: googleLogin only stores valid paths
	if !isValidRedirectPath(redirectPath) {
		redirectPath = "/"
	}

	//nolint:gosec // G710: the origin is FRONTEND_URL and redirectPath passed isValidRedirectPath
	http.Redirect(w, r, h.frontendURL+redirectPath, http.StatusTemporaryRedirect)
}

// signIn runs the callback once the session values are read: it checks the
// state, exchanges the code, and loads or creates the user. It returns the
// user's ID, or the redirect code to fail with. An account the sign-in policy
// refuses fails before the database is touched, so no user row is created.
func (h *AuthHandler) signIn(ctx context.Context, query url.Values, sessState string) (int64, string) {
	if sessState == "" || query.Get("state") != sessState {
		return 0, loginErrInvalidState
	}

	// read before code: a cancel comes back with error and no code
	if errParam := query.Get("error"); errParam != "" {
		//nolint:gosec // G706: %q escapes control characters in Google's error param
		log.Printf("auth: google authorization returned error %q", errParam)
		return 0, googleAuthError(errParam)
	}

	code := query.Get("code")
	if code == "" {
		return 0, loginErrLoginFailed
	}

	token, err := h.oauthConfig.Exchange(ctx, code)
	if err != nil {
		log.Printf("auth: google code exchange: %v", err)
		return 0, loginErrLoginFailed
	}

	userInfo, err := fetchGoogleUserInfo(ctx, h.userInfoURL, token.AccessToken)
	if err != nil {
		log.Printf("auth: fetching google user: %v", err)
		return 0, loginErrServerError
	}

	if !h.policy.Allows(userInfo.Email, userInfo.VerifiedEmail) {
		// the domain only: the whole address would put personal data in the logs
		log.Printf("auth: sign-in refused by the allow list (domain %q, verified %v)", emailDomain(userInfo.Email), userInfo.VerifiedEmail)
		return 0, loginErrNotAllowed
	}

	q := dal.New(h.dbPool)
	user, err := q.UpsertUserByGoogleId(ctx, dal.UpsertUserByGoogleIdParams{
		Fullname: userInfo.FullName,
		Email:    userInfo.Email,
		GoogleID: userInfo.Id,
	})
	if err != nil {
		log.Printf("auth: storing user: %v", err)
		return 0, loginErrServerError
	}
	return user.ID, ""
}

func (h *AuthHandler) redirectLoginError(w http.ResponseWriter, r *http.Request, code, redirectPath string) {
	http.Redirect(w, r, loginErrorURL(h.frontendURL, code, redirectPath), http.StatusTemporaryRedirect)
}

// logout handles user logout
func (h *AuthHandler) logout(w http.ResponseWriter, r *http.Request) {
	session, ok := session.GetSession(h.sessionMgr, r)
	if ok {
		if err := h.sessionMgr.Destroy(r.Context(), session); err != nil {
			httpx.WriteInternalError(w, err)
			return
		}
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]string{
		"message": "Logged out successfully",
	})
}

// Helper functions

// generateStateToken generates a random state token for CSRF protection
func generateStateToken() (string, error) {
	b := make([]byte, 32)
	_, err := rand.Read(b)
	if err != nil {
		return "", err
	}
	return base64.URLEncoding.EncodeToString(b), nil
}

// fetchGoogleUserInfo fetches user information from Google's userinfo
// endpoint (googleUserInfoURL in production) using the access token
func fetchGoogleUserInfo(ctx context.Context, endpoint, accessToken string) (*models.GoogleUserInfo, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch user data: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch user data: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("google API returned status: %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	var userInfo models.GoogleUserInfo
	err = json.Unmarshal(body, &userInfo)
	if err != nil {
		return nil, fmt.Errorf("failed to parse user data: %w", err)
	}

	return &userInfo, nil
}

// maxRedirectPathLen bounds the path stored in the session, which any anonymous visitor can set.
const maxRedirectPathLen = 2048

// isValidRedirectPath reports whether path is safe to append to FRONTEND_URL. No whitelist is
// needed: the origin always comes from FRONTEND_URL, and a path that starts with / and has no //
// cannot replace it.
func isValidRedirectPath(path string) bool {
	return len(path) <= maxRedirectPathLen && strings.HasPrefix(path, "/") && !strings.Contains(path, "//")
}
