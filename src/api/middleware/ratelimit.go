package middleware

import (
	"context"
	"log"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"grepdocs/api/httpx"
	"grepdocs/api/session"
)

// Counter counts requests per key in fixed windows
type Counter interface {
	// Hit counts one request against key and returns how many the key's current window holds,
	// this one included, and how long until that window ends. A key with no window starts one
	// of length window.
	Hit(ctx context.Context, key string, window time.Duration) (count int64, resetIn time.Duration, err error)
}

// RateLimit lets at most limit requests with the same key through in each window of a key, and
// answers the others 429 too_many_requests with Retry-After set to the seconds left in the
// window. scope names the limit: keys of different limits never share a count. A limit of 0
// turns it off.
//
// The windows are fixed, not sliding: a client can make up to 2*limit requests across the end of
// one window and the start of the next. When the counter fails (Redis is down), the request is
// let through and the error logged: the limit protects the API, it must not take it down.
func RateLimit(counter Counter, scope string, limit int, window time.Duration, key func(*http.Request) string) func(http.Handler) http.Handler {
	if limit <= 0 {
		return func(next http.Handler) http.Handler { return next }
	}
	prefix := "ratelimit:" + scope + ":"
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			count, resetIn, err := counter.Hit(r.Context(), prefix+key(r), window)
			if err != nil {
				log.Printf("rate limit %s: letting the request through: %v", scope, err)
				next.ServeHTTP(w, r)
				return
			}
			if count > int64(limit) {
				// rounded up, and at least 1: a client retrying at once would only be refused again
				seconds := max(1, int(math.Ceil(resetIn.Seconds())))
				w.Header().Set("Retry-After", strconv.Itoa(seconds))
				httpx.WriteError(w, http.StatusTooManyRequests, httpx.CodeTooManyRequests, "Too many requests")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// IPKey keys a request by its client IP, from RemoteAddr as ClientIP sets it, so it must run
// after ClientIP. An IPv6 address is keyed by its /64: one client usually holds a whole /64 and
// could otherwise take a new address, and a new budget, for every request.
func IPKey(r *http.Request) string {
	addr, ok := parseAddr(r.RemoteAddr)
	if !ok {
		// not an IP address (a Unix socket): ClientIP left it as it was
		return "ip:" + r.RemoteAddr
	}
	if addr.Is6() {
		return "ip:" + netip.PrefixFrom(addr, 64).Masked().String()
	}
	return "ip:" + addr.String()
}

// UserOrIPKey keys a request by the user its session is signed in as, or by IPKey when it is not
// signed in. Users behind one address (an office NAT) then each have their own budget. It must
// run inside sm.Handle, which loads the session.
func UserOrIPKey(sm *session.SessionManager) func(*http.Request) string {
	return func(r *http.Request) string {
		if sess, ok := session.GetSession(sm, r); ok && sess.IsAuthenticated() {
			return "user:" + strconv.FormatInt(sess.GetUserID(), 10)
		}
		return IPKey(r)
	}
}

// RedisCounter is a Counter on Redis, shared by every API instance using the same Redis. Each
// key is a counter that expires at the end of its window.
type RedisCounter struct {
	client redis.Scripter
}

func NewRedisCounter(client redis.Scripter) *RedisCounter {
	return &RedisCounter{client: client}
}

// hitScript increments KEYS[1] and returns its count and the milliseconds left before it expires.
// A script, so the first increment sets the expiry in the same atomic step: a counter left
// without one would block its key for good.
var hitScript = redis.NewScript(`
local count = redis.call('INCR', KEYS[1])
if count == 1 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
end
return {count, redis.call('PTTL', KEYS[1])}
`)

func (c *RedisCounter) Hit(ctx context.Context, key string, window time.Duration) (int64, time.Duration, error) {
	res, err := hitScript.Run(ctx, c.client, []string{key}, window.Milliseconds()).Int64Slice()
	if err != nil {
		return 0, 0, err
	}
	return res[0], time.Duration(res[1]) * time.Millisecond, nil
}
