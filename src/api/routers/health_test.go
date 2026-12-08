package routers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func ok(context.Context) error { return nil }

func failing(msg string) func(context.Context) error {
	return func(context.Context) error { return errors.New(msg) }
}

func getHealth(t *testing.T, timeout time.Duration, path string, checks ...Check) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	HealthRoutes(timeout, checks...).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// readyFailed decodes a 503 from /ready and returns the names in details.failed
func readyFailed(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body %s", rec.Code, rec.Body)
	}
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Details struct {
				Failed []string `json:"failed"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body, err)
	}
	if body.Error.Code != "service_unavailable" {
		t.Errorf("code = %q, want service_unavailable", body.Error.Code)
	}
	return body.Error.Details.Failed
}

func TestLive(t *testing.T) {
	// a failing check must not matter: liveness checks no dependency
	rec := getHealth(t, time.Second, "/live", Check{Name: "postgres", Ping: failing("down")})

	if rec.Code != http.StatusOK || rec.Body.String() != "live" {
		t.Fatalf("GET /live = %d %q, want 200 live", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
}

func TestReadyAllChecksPass(t *testing.T) {
	for _, tc := range []struct {
		name   string
		checks []Check
	}{
		{name: "two checks", checks: []Check{{Name: "postgres", Ping: ok}, {Name: "redis", Ping: ok}}},
		{name: "no checks", checks: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := getHealth(t, time.Second, "/ready", tc.checks...)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body)
			}
			if got := strings.TrimSpace(rec.Body.String()); got != `{"status":"ready"}` {
				t.Errorf("body = %s, want {\"status\":\"ready\"}", got)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", got)
			}
		})
	}
}

func TestReadyNamesFailedChecks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		checks []Check
		want   []string
	}{
		{
			name:   "one fails",
			checks: []Check{{Name: "postgres", Ping: ok}, {Name: "redis", Ping: failing("dial tcp 10.0.0.7:6379: connection refused")}},
			want:   []string{"redis"},
		},
		{
			name:   "both fail, in check order",
			checks: []Check{{Name: "postgres", Ping: failing("password authentication failed")}, {Name: "redis", Ping: failing("refused")}},
			want:   []string{"postgres", "redis"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := getHealth(t, time.Second, "/ready", tc.checks...)

			if got := readyFailed(t, rec); !slices.Equal(got, tc.want) {
				t.Errorf("failed = %v, want %v", got, tc.want)
			}
			// the errors are logged, never sent: they name hosts and credentials problems
			for _, leak := range []string{"10.0.0.7", "password", "refused"} {
				if strings.Contains(rec.Body.String(), leak) {
					t.Errorf("body %s contains the internal error %q", rec.Body, leak)
				}
			}
		})
	}
}

func TestReadyTimesOutACheckThatIgnoresTheContext(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) }) // lets the stuck goroutine end
	stuck := func(context.Context) error {
		<-release // like go-redis reading from a Redis that accepted the connection but stalls
		return nil
	}

	start := time.Now()
	rec := getHealth(t, 20*time.Millisecond, "/ready",
		Check{Name: "postgres", Ping: ok},
		Check{Name: "redis", Ping: stuck},
	)
	elapsed := time.Since(start)

	if got := readyFailed(t, rec); !slices.Equal(got, []string{"redis"}) {
		t.Errorf("failed = %v, want [redis]", got)
	}
	if elapsed > time.Second {
		t.Errorf("answered after %v, want about the 20ms timeout", elapsed)
	}
}

func TestReadyGivesChecksADeadline(t *testing.T) {
	var deadline time.Time
	var hasDeadline bool
	check := func(ctx context.Context) error {
		deadline, hasDeadline = ctx.Deadline()
		return nil
	}

	getHealth(t, time.Minute, "/ready", Check{Name: "postgres", Ping: check})
	end := time.Now()

	if !hasDeadline {
		t.Fatal("the check's context has no deadline")
	}
	if latest := end.Add(time.Minute); deadline.After(latest) {
		t.Errorf("deadline %v is past %v, want within the 1m timeout", deadline, latest)
	}
}
