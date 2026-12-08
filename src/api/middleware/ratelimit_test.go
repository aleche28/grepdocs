package middleware

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"grepdocs/api/models"
)

// fakeCounter counts hits per key, in a window that never ends, and reports resetIn as the time
// left in every window
type fakeCounter struct {
	counts  map[string]int64
	resetIn time.Duration
	err     error
}

func newFakeCounter(resetIn time.Duration) *fakeCounter {
	return &fakeCounter{counts: make(map[string]int64), resetIn: resetIn}
}

func (c *fakeCounter) Hit(_ context.Context, key string, _ time.Duration) (int64, time.Duration, error) {
	if c.err != nil {
		return 0, 0, c.err
	}
	c.counts[key]++
	return c.counts[key], c.resetIn, nil
}

func byRemoteAddr(r *http.Request) string { return r.RemoteAddr }

// hit sends one request from remote through h and returns the response
func hit(h http.Handler, remote string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/repositories", nil)
	req.RemoteAddr = remote
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
}

func TestRateLimit(t *testing.T) {
	counter := newFakeCounter(1500 * time.Millisecond)
	h := RateLimit(counter, "api", 2, time.Minute, byRemoteAddr)(okHandler())

	for i := range 2 {
		if rec := hit(h, "192.0.2.1"); rec.Code != http.StatusOK {
			t.Fatalf("request %d: status = %d, want 200", i+1, rec.Code)
		}
	}

	rec := hit(h, "192.0.2.1")
	assertErrorCode(t, rec, http.StatusTooManyRequests, "too_many_requests")
	// 1.5s left, rounded up
	if got := rec.Header().Get("Retry-After"); got != "2" {
		t.Errorf("Retry-After = %q, want 2", got)
	}

	if rec := hit(h, "192.0.2.2"); rec.Code != http.StatusOK {
		t.Errorf("another key: status = %d, want 200", rec.Code)
	}
	if counter.counts["ratelimit:api:192.0.2.1"] != 3 {
		t.Errorf("counts = %v, want the keys prefixed with ratelimit:api:", counter.counts)
	}
}

func TestRateLimitRetryAfterIsAtLeastOneSecond(t *testing.T) {
	h := RateLimit(newFakeCounter(10*time.Millisecond), "api", 1, time.Minute, byRemoteAddr)(okHandler())
	hit(h, "192.0.2.1")

	rec := hit(h, "192.0.2.1")

	if got := rec.Header().Get("Retry-After"); got != "1" {
		t.Errorf("Retry-After = %q, want 1", got)
	}
}

func TestRateLimitScopesDoNotShareCounts(t *testing.T) {
	counter := newFakeCounter(time.Minute)
	auth := RateLimit(counter, "auth", 1, time.Minute, byRemoteAddr)
	api := RateLimit(counter, "api", 1, time.Minute, byRemoteAddr)
	h := auth(api(okHandler()))

	if rec := hit(h, "192.0.2.1"); rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200: each limit has counted one request", rec.Code)
	}
}

func TestRateLimitOff(t *testing.T) {
	counter := newFakeCounter(time.Minute)
	counter.err = errors.New("must not be called")
	h := RateLimit(counter, "api", 0, time.Minute, byRemoteAddr)(okHandler())

	for range 3 {
		if rec := hit(h, "192.0.2.1"); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	}
	if len(counter.counts) != 0 {
		t.Errorf("counter was called: %v", counter.counts)
	}
}

func TestRateLimitLetsRequestsThroughWhenTheCounterFails(t *testing.T) {
	counter := newFakeCounter(time.Minute)
	counter.err = errors.New("redis: connection refused")
	h := RateLimit(counter, "api", 1, time.Minute, byRemoteAddr)(okHandler())

	for range 3 {
		if rec := hit(h, "192.0.2.1"); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	}
}

func TestIPKey(t *testing.T) {
	tests := []struct{ remote, want string }{
		{"203.0.113.7", "ip:203.0.113.7"},
		{"2001:db8:1:2:aaaa::1", "ip:2001:db8:1:2::/64"},
		{"2001:db8:1:2:bbbb::9", "ip:2001:db8:1:2::/64"},
		{"2001:db8:1:3::1", "ip:2001:db8:1:3::/64"},
		{"@", "ip:@"}, // a Unix socket, left as it was by ClientIP
	}
	for _, tc := range tests {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = tc.remote
		if got := IPKey(req); got != tc.want {
			t.Errorf("IPKey(%q) = %q, want %q", tc.remote, got, tc.want)
		}
	}
}

func TestUserOrIPKey(t *testing.T) {
	store := newFakeStore()
	sess := &models.Session{Id: "sess-1", Data: map[string]any{}, CreatedAt: time.Now(), LastActivityAt: time.Now()}
	sess.SetUserID(7)
	store.sessions[sess.Id] = sess
	sm := newTestManager(store)

	tests := []struct {
		name, cookie, want string
	}{
		{"signed in", sess.Id, "user:7"},
		{"no session", "", "ip:203.0.113.7"},
		{"unknown session", "sess-gone", "ip:203.0.113.7"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			next := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = UserOrIPKey(sm)(r) })
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = "203.0.113.7"
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: "session", Value: tc.cookie})
			}

			sm.Handle(next).ServeHTTP(httptest.NewRecorder(), req)

			if got != tc.want {
				t.Errorf("key = %q, want %q", got, tc.want)
			}
		})
	}
}

// testRedis connects to TEST_REDIS_ADDR (host:port), which the RedisCounter tests need. Unset,
// they are skipped, except in CI, where they fail: a workflow that loses the variable must not
// silently test less. Each test uses keys of its own and deletes them.
func testRedis(t *testing.T) *redis.Client {
	t.Helper()
	addr := os.Getenv("TEST_REDIS_ADDR")
	if addr == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_REDIS_ADDR is unset in CI: the Redis tests would not run")
		}
		t.Skip("TEST_REDIS_ADDR is unset: skipping a test that needs Redis")
	}
	client := redis.NewClient(&redis.Options{Addr: addr, Protocol: 2})
	t.Cleanup(func() { _ = client.Close() })
	if err := client.Ping(t.Context()).Err(); err != nil {
		t.Fatalf("ping TEST_REDIS_ADDR: %v", err)
	}
	return client
}

func testKey(t *testing.T, client *redis.Client) string {
	t.Helper()
	key := "ratelimit:test:" + rand.Text()
	t.Cleanup(func() { client.Del(context.Background(), key) })
	return key
}

func TestRedisCounter(t *testing.T) {
	client := testRedis(t)
	counter := NewRedisCounter(client)
	key := testKey(t, client)

	for want := int64(1); want <= 3; want++ {
		count, resetIn, err := counter.Hit(t.Context(), key, time.Minute)
		if err != nil {
			t.Fatalf("Hit() error = %v", err)
		}
		if count != want {
			t.Errorf("count = %d, want %d", count, want)
		}
		if resetIn <= 0 || resetIn > time.Minute {
			t.Errorf("resetIn = %v, want in (0, 1m]", resetIn)
		}
	}

	other := testKey(t, client)
	if count, _, err := counter.Hit(t.Context(), other, time.Minute); err != nil || count != 1 {
		t.Errorf("another key: Hit() = %d, %v, want 1", count, err)
	}
}

func TestRedisCounterWindowEnds(t *testing.T) {
	client := testRedis(t)
	counter := NewRedisCounter(client)
	key := testKey(t, client)

	if _, _, err := counter.Hit(t.Context(), key, 50*time.Millisecond); err != nil {
		t.Fatalf("Hit() error = %v", err)
	}
	time.Sleep(100 * time.Millisecond)

	count, _, err := counter.Hit(t.Context(), key, 50*time.Millisecond)
	if err != nil {
		t.Fatalf("Hit() error = %v", err)
	}
	if count != 1 {
		t.Errorf("count = %d, want 1: the first window has ended", count)
	}
}
