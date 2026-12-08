package httpx

import (
	"encoding/json"
	"log"
	"net/http"
)

const (
	CodeNotAuthenticated   = "not_authenticated"
	CodeBadRequest         = "bad_request"
	CodeForbidden          = "forbidden"
	CodeNotFound           = "not_found"
	CodeConflict           = "conflict"
	CodeNotImplemented     = "not_implemented"
	CodeInternal           = "internal"
	CodeAppNotInstalled    = "app_not_installed"
	CodeServiceUnavailable = "service_unavailable"

	// CodeRateLimited is a git provider's rate limit; CodeTooManyRequests is
	// the API's own limit on a client
	CodeRateLimited     = "rate_limited"
	CodeTooManyRequests = "too_many_requests"

	// CodeCrossOrigin refuses a request that another site's page sent: not
	// forbidden, which the UI reads as a linked account to re-link
	CodeCrossOrigin = "cross_origin"
)

func WriteJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		log.Printf("httpx: failed to encode JSON response: %v", err)
	}
}

// WriteRaw writes body unchanged as contentType. The body may be untrusted (e.g. a repository's
// file), so it always forbids content sniffing and sandboxes the response: a browser never runs
// it as a page, whatever it contains.
func WriteRaw(w http.ResponseWriter, status int, contentType string, body []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.WriteHeader(status)
	_, _ = w.Write(body) // a failed write means the client is gone
}

func WriteError(w http.ResponseWriter, status int, code, message string) {
	WriteErrorWithDetails(w, status, code, message, nil)
}

func WriteInternalError(w http.ResponseWriter, err error) {
	log.Printf("internal error: %v", err)
	WriteError(w, http.StatusInternalServerError, CodeInternal, "An internal error occurred")
}

func WriteErrorWithDetails(w http.ResponseWriter, status int, code, message string, details map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	body := map[string]map[string]any{
		"error": {
			"code":    code,
			"message": message,
		},
	}
	if len(details) != 0 {
		body["error"]["details"] = details
	}

	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("httpx: failed to encode JSON error response: %v", err)
	}
}
