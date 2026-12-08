package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestRunUsageErrors checks that a command line the binary doesn't understand is a usageError,
// which main turns into exit code 2. Every case fails before reading the environment or
// connecting to a database, so none needs one.
func TestRunUsageErrors(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"migarte"}, `unknown command "migarte"`},
		{[]string{"healthcheck", "--live"}, "healthcheck takes no arguments"},
		{[]string{"version", "--short"}, "version takes no arguments"},
		{[]string{"migrate", "versions"}, `unknown migrate command "versions"`},
		{[]string{"migrate", "version", "now"}, "migrate version takes no arguments"},
		{[]string{"migrate", "force"}, "migrate force takes one version"},
		{[]string{"migrate", "force", "3", "4"}, "migrate force takes one version"},
		{[]string{"migrate", "force", "three"}, `the version must be a number, not "three"`},
	}
	for _, tc := range tests {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			err := run(t.Context(), tc.args)
			var usage usageError
			if !errors.As(err, &usage) {
				t.Fatalf("run(%q) = %v, want a usageError", tc.args, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("run(%q) = %q, want it to contain %q", tc.args, err, tc.want)
			}
		})
	}
}

func TestRunHelp(t *testing.T) {
	for _, arg := range []string{"help", "-h", "--help"} {
		if err := run(t.Context(), []string{arg}); err != nil {
			t.Errorf("run(%q) = %v, want nil", arg, err)
		}
	}
}

// A force with a negative version is a valid command line: the database package refuses
// versions below -1, so only the arguments are checked here.
func TestMigrateActionAcceptsValidArgs(t *testing.T) {
	for _, args := range [][]string{nil, {"version"}, {"force", "3"}, {"force", "-1"}} {
		action, err := migrateAction(args)
		if err != nil || action == nil {
			t.Errorf("migrateAction(%q) = %v, %v; want an action", args, action != nil, err)
		}
	}
}

func TestHealthcheckReady(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ready"}`))
	}))
	t.Cleanup(srv.Close)

	if err := healthcheck(t.Context(), srv.URL); err != nil {
		t.Errorf("healthcheck = %v, want nil", err)
	}
}

func TestHealthcheckSaysWhatFailed(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{
			name:   "503 names the dependencies",
			status: http.StatusServiceUnavailable,
			body:   `{"error":{"code":"service_unavailable","message":"not ready","details":{"failed":["postgres","redis"]}}}`,
			want:   "not ready: postgres, redis failed",
		},
		{
			name:   "anything else gives status and body",
			status: http.StatusNotFound,
			body:   `{"error":{"code":"not_found","message":"not found"}}` + "\n",
			want:   `not ready: 404 Not Found: {"error":{"code":"not_found","message":"not found"}}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)

			err := healthcheck(t.Context(), srv.URL)
			if err == nil || err.Error() != tc.want {
				t.Errorf("healthcheck = %v, want %q", err, tc.want)
			}
		})
	}
}

// Nothing listening means no response at all: an error, not a panic on the nil response.
func TestHealthcheckServerDown(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()

	err := healthcheck(t.Context(), url)
	if err == nil || !strings.HasPrefix(err.Error(), "not ready: ") {
		t.Errorf("healthcheck = %v, want a not ready error", err)
	}
}

func TestHealthcheckGivesUpAtTheDeadline(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		<-release
	}))
	t.Cleanup(func() {
		close(release) // before Close, which waits for the handler
		srv.Close()
	})

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := healthcheck(ctx, srv.URL)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("healthcheck = %v, want a deadline error", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("gave up after %v, want about 20ms", elapsed)
	}
}
