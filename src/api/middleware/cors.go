package middleware

import (
	"net/http"

	"grepdocs/api/httpx"
)

// CORS lets a page at origin (FRONTEND_URL) call the API with the session cookie, for a UI served
// from another origin than the API. A request from origin gets the CORS headers, and its preflight
// is answered here, before routing. A request from any other origin gets none, so the browser
// keeps the response from that page, and its preflight is refused. Same-origin requests, which the
// embedded UI and the Vite dev proxy make, need no CORS headers at all.
//
// CORS only decides what a page may read: a form or a simple request from another site is still
// sent, with the cookie when the browser allows it. CrossOrigin is what refuses those.
func CORS(origin string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			// the CORS headers depend on Origin, so a cache must not serve one origin's answer to another
			h.Add("Vary", "Origin")

			from := r.Header.Get("Origin")
			preflight := r.Method == http.MethodOptions && from != "" &&
				r.Header.Get("Access-Control-Request-Method") != ""

			if from != origin {
				if preflight {
					refuseCrossOrigin(w, r)
					return
				}
				next.ServeHTTP(w, r)
				return
			}

			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
			if !preflight {
				// not a safelisted response header: the UI reads it on 429 and 503
				h.Set("Access-Control-Expose-Headers", "Retry-After")
				next.ServeHTTP(w, r)
				return
			}

			h.Add("Vary", "Access-Control-Request-Method")
			h.Add("Vary", "Access-Control-Request-Headers")
			h.Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE")
			// the only header the UI sets that is not safelisted (application/json is not)
			h.Set("Access-Control-Allow-Headers", "Content-Type")
			h.Set("Access-Control-Max-Age", "600")
			w.WriteHeader(http.StatusNoContent)
		})
	}
}

// CrossOrigin refuses a state-changing request (any method but GET, HEAD and OPTIONS) that a
// browser sent from another site, with a 403 cross_origin, unless it comes from trusted
// (FRONTEND_URL). It is CSRF protection: SameSite=Lax keeps the session cookie off cross-site
// requests, but not off a sibling subdomain's, which is the same site.
//
// It is http.CrossOriginProtection: the browser's Sec-Fetch-Site header says whether the request
// is same-origin, and without it the Origin header's host is compared with Host. A request with
// neither header (curl, a script) is not a browser's and is let through. trusted must be an
// origin, as config.Load checks FRONTEND_URL is: CrossOrigin panics otherwise.
func CrossOrigin(trusted string) func(http.Handler) http.Handler {
	p := http.NewCrossOriginProtection()
	if err := p.AddTrustedOrigin(trusted); err != nil {
		panic("CrossOrigin: " + err.Error())
	}
	p.SetDenyHandler(http.HandlerFunc(refuseCrossOrigin))
	return p.Handler
}

func refuseCrossOrigin(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteError(w, http.StatusForbidden, httpx.CodeCrossOrigin, "Cross-origin request refused")
}
