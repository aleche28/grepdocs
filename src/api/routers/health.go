package routers

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"grepdocs/api/httpx"
)

// Check is a dependency the API needs to serve requests: Ping returns nil when it answers.
type Check struct {
	Name string
	Ping func(ctx context.Context) error
}

type pingResult struct {
	index int
	err   error
}

// errNoAnswer is the result of a check until it answers: one that misses the deadline stays
// failed without any code for the timeout
var errNoAnswer = errors.New("no answer before the deadline")

type healthHandler struct {
	timeout time.Duration
	checks  []Check
}

// HealthRoutes serves the liveness and readiness probes. Both are public and meant to be mounted
// outside the session middleware: a probe sends no cookie, so each request would write a new
// session to Redis, and liveness must not depend on Redis. ready waits at most timeout for the
// checks, whether or not their Ping honours the context.
func HealthRoutes(timeout time.Duration, checks ...Check) chi.Router {
	h := &healthHandler{timeout: timeout, checks: checks}

	r := chi.NewRouter()
	r.Get("/live", h.live)
	r.Get("/ready", h.ready)
	return r
}

// live answers as long as the process serves requests, and checks no dependency: a liveness
// probe that failed while Postgres is down would restart every replica during the outage.
func (h *healthHandler) live(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte("live")) // a failed write means the client is gone
}

// ready runs every check concurrently and answers 200 when all of them succeed within the
// timeout, or 503 naming the ones that failed or did not answer. The errors are only logged.
func (h *healthHandler) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
	defer cancel()

	errs := make([]error, len(h.checks))
	for i := range errs {
		errs[i] = errNoAnswer
	}

	// buffered: a check that answers after the deadline can still send, and its goroutine ends
	out := make(chan pingResult, len(h.checks))
	for i, c := range h.checks {
		go func() {
			out <- pingResult{i, c.Ping(ctx)}
		}()
	}

collect:
	for range h.checks {
		select {
		case res := <-out:
			errs[res.index] = res.err // nil on success
		case <-ctx.Done():
			break collect
		}
	}

	var failed []string
	for i, err := range errs {
		if err != nil {
			log.Printf("readiness: %s: %v", h.checks[i].Name, err)
			failed = append(failed, h.checks[i].Name)
		}
	}

	w.Header().Set("Cache-Control", "no-store")
	if len(failed) > 0 {
		httpx.WriteErrorWithDetails(w, http.StatusServiceUnavailable, httpx.CodeServiceUnavailable,
			"not ready", map[string]any{"failed": failed})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}
