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
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"

	"grepdocs/api/dal"
	"grepdocs/api/httpx"
	"grepdocs/api/models"
	"grepdocs/api/session"
)

type AuthHandler struct {
	oauthConfig *oauth2.Config
	frontendURL string
	dbPool      *pgxpool.Pool
	sessionMgr  *session.SessionManager
}

// AuthRoutes initializes the authentication routes. frontendURL is the UI
// origin the callback redirects to, without a trailing slash.
func AuthRoutes(config *oauth2.Config, frontendURL string, pool *pgxpool.Pool, sm *session.SessionManager) chi.Router {
	h := &AuthHandler{
		oauthConfig: config,
		frontendURL: frontendURL,
		dbPool:      pool,
		sessionMgr:  sm,
	}

	r := chi.NewRouter()

	r.Get("/google/login", h.googleLogin)
	r.Get("/google/callback", h.googleCallback)
	r.Post("/logout", h.logout)

	return r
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
		httpx.WriteInternalError(w, err)
		return
	}

	// Store state in session for verification in callback
	sess, _ := session.GetSession(h.sessionMgr, r)
	sess.SetOAuthStateToken(state)
	sess.SetUIRedirectPage(redirectPath)

	// offline to get a refresh token for long-term access
	url := h.oauthConfig.AuthCodeURL(state, oauth2.AccessTypeOffline)
	http.Redirect(w, r, url, http.StatusTemporaryRedirect)
}

// googleCallback handles the OAuth callback from Google
func (h *AuthHandler) googleCallback(w http.ResponseWriter, r *http.Request) {
	// Get state from session
	sess, _ := session.GetSession(h.sessionMgr, r)
	oauthState := sess.GetOAuthStateToken()
	if oauthState == "" {
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "Oauth state token not found in session")
		return
	}

	// Extract and compare state
	state := r.URL.Query().Get("state")
	if state == "" || state != oauthState {
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "Invalid state parameter")
		return
	}

	// Extract the authorization code from the URL
	code := r.URL.Query().Get("code")
	if code == "" {
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "Code not found in URL")
		return
	}

	// Exchange the code for an access token
	token, err := h.oauthConfig.Exchange(r.Context(), code)
	if err != nil {
		log.Printf("oauth token exchange failed: %v", err)
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "Invalid or expired authorization code")
		return
	}

	// Fetch user info from Google
	userInfo, err := fetchGoogleUserInfo(r.Context(), token.AccessToken)
	if err != nil {
		httpx.WriteInternalError(w, err)
		return
	}

	// Get or create user in database
	q := dal.New(h.dbPool)
	user, err := q.UpsertUserByGoogleId(r.Context(), dal.UpsertUserByGoogleIdParams{
		Fullname: userInfo.FullName,
		Email:    userInfo.Email,
		GoogleID: userInfo.Id,
	})
	if err != nil {
		httpx.WriteInternalError(w, err)
		return
	}

	// authenticate user and save id in session
	sess.SetUserID(user.ID)

	// Regenerate session ID to prevent fixation
	if err := h.sessionMgr.Regenerate(r.Context(), sess); err != nil {
		httpx.WriteInternalError(w, err)
		return
	}

	redirectPath := sess.GetUIRedirectPage()
	if !isValidRedirectPath(redirectPath) {
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "Invalid UI redirect path")
		return
	}

	//nolint:gosec // G710: the origin is FRONTEND_URL and redirectPath passed isValidRedirectPath
	http.Redirect(w, r, h.frontendURL+redirectPath, http.StatusTemporaryRedirect)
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

// fetchGoogleUserInfo fetches user information from Google using the access token
func fetchGoogleUserInfo(ctx context.Context, accessToken string) (*models.GoogleUserInfo, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://www.googleapis.com/oauth2/v2/userinfo", nil)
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
