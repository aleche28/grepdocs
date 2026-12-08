package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"github.com/redis/go-redis/v9"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"grepdocs/api/config"
	"grepdocs/api/credentials"
	"grepdocs/api/database"
	"grepdocs/api/httpx"
	apimiddleware "grepdocs/api/middleware"
	"grepdocs/api/providers"
	"grepdocs/api/reposync"
	"grepdocs/api/routers"
	"grepdocs/api/secrets"
	"grepdocs/api/session"
	"grepdocs/api/syncqueue"
	"grepdocs/api/webui"
)

const serverPort = 3000

func main() {
	// Graceful shutdown on SIGINT/SIGTERM
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:])
	stop() // here, not deferred: os.Exit and log.Fatal skip deferred calls

	var usage usageError
	switch {
	case errors.As(err, &usage):
		fmt.Fprintf(os.Stderr, "%s\n\n%s", usage, usageText)
		os.Exit(2)
	case err != nil:
		log.Fatal(err)
	}
}

func serve(ctx context.Context) error {
	log.Printf("GrepDocs %s", versionString())

	cfg, err := loadConfig()
	if err != nil {
		return err
	}

	googleLoginConfig := &oauth2.Config{
		ClientID:     cfg.Google.ClientID,
		ClientSecret: cfg.Google.ClientSecret,
		RedirectURL:  cfg.Google.RedirectURL,
		Scopes: []string{
			"https://www.googleapis.com/auth/userinfo.email",
			"https://www.googleapis.com/auth/userinfo.profile",
			"openid",
		},
		Endpoint: google.Endpoint,
	}

	tokenCipher, err := secrets.NewAESGCMCipher(cfg.TokenEncryptionKey)
	if err != nil {
		return err
	}

	pool, err := pgxpool.New(context.Background(), cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("create database pool: %w", err)
	}
	defer pool.Close()

	if cfg.MigrateOnStartup {
		err = database.Migrate(ctx, cfg.DatabaseURL)
		if err != nil {
			return fmt.Errorf("apply database migrations: %w", err)
		}
	} else {
		log.Print("Automatic database migrations at startup are disabled.")
	}

	// one client, so one connection pool, for the sessions and the rate limits
	rdb := redis.NewClient(&redis.Options{Addr: cfg.RedisAddr, Protocol: 2})
	defer func() { _ = rdb.Close() }()

	// TODO: maybe in the future migrate to "github.com/alexedwards/scs/v2" to manage session
	rss := session.NewRedisSessionStore(rdb, 1*time.Hour, 12*time.Hour)

	// Credits: https://themsaid.com/building-secure-session-manager-in-go
	sm := session.NewSessionManager(
		rss,
		30*time.Hour,
		1*time.Hour,
		12*time.Hour,
		"session",
		cfg.Production, // Secure cookie only in production, where the API is served over HTTPS
	)

	registry := providers.NewRegistry(providers.NewGitHub(providers.GitHubOptions{
		ClientID:     cfg.GitHub.ClientID,
		ClientSecret: cfg.GitHub.ClientSecret,
		RedirectURL:  cfg.GitHub.RedirectURL,
		AppSlug:      cfg.GitHub.AppSlug,
	}))

	credSvc := credentials.New(pool, tokenCipher, registry)
	syncSvc := reposync.New(pool, credSvc, registry)
	syncPool := syncqueue.New(syncSvc)

	// Cancelled on a shutdown signal, or by serve itself when the server fails: the workers
	// stop, and Shutdown below returns, only once it is.
	ctx, stopWorkers := context.WithCancel(ctx)
	defer stopWorkers()
	syncPool.Start(ctx)

	ids, err := syncSvc.ResetStuck(ctx)
	if err != nil {
		log.Printf("reset stuck repo sync, continuing without reset: %v", err)
	} else {
		// in a goroutine to avoid slowing down the server start:
		// rare scenario where queue size is decreased between restarts
		// and it was full at shutdown, which would cause the EnqueueWait
		// to actually wait, blocking the thread before calling ListenAndServe
		go func() {
			for _, id := range ids {
				if err := syncPool.EnqueueWait(ctx, id); err != nil {
					log.Printf("re-enqueue repo %d: %v", id, err)
					return // ctx cancelled: the rest stay queued, the next startup resets them
				}
			}
		}()
	}

	signInPolicy := routers.SignInPolicy{Domains: cfg.SignIn.AllowedDomains, Emails: cfg.SignIn.AllowedEmails}
	logAccessSettings(cfg)

	counter := apimiddleware.NewRedisCounter(rdb)
	apiLimit := apimiddleware.RateLimit(counter, "api", cfg.RateLimit.API, time.Minute, apimiddleware.UserOrIPKey(sm))
	authLimit := apimiddleware.RateLimit(counter, "auth", cfg.RateLimit.Auth, time.Minute, apimiddleware.IPKey)

	var ui http.Handler
	if build, ok := webui.Embedded(); ok {
		if ui, err = webui.New(build); err != nil {
			return err
		}
	} else {
		log.Println("No UI build embedded: serving the API only (run the UI with `make ui-dev`, or embed it with `make ui-embed`)")
	}

	r := newRouter(
		cfg.TrustedProxies,
		cfg.FrontendURL,
		sm.Handle,
		apiLimit,
		ui,
		func(r chi.Router) {
			// on top of the API limit: signing in costs a token exchange with Google and a database write
			r.With(authLimit).Mount("/auth", routers.AuthRoutes(googleLoginConfig, cfg.FrontendURL, signInPolicy, pool, sm))
			r.Mount("/users", routers.UserRoutes(pool, sm))
			r.Mount("/providers", routers.ProvidersRoutes(sm, registry))
			r.Mount("/accounts", routers.ExternalAccountsRoutes(pool, sm, registry, tokenCipher, credSvc, cfg.FrontendURL))
			r.Mount("/repositories", routers.RepositoriesRoutes(pool, sm, registry, credSvc, syncPool))
			r.Mount("/documents", routers.DocumentsRoutes(pool, sm))

			// Swagger UI for local testing; it calls the API with the browser's session cookie
			if !cfg.Production {
				r.Mount("/docs", routers.DocsRoutes())
			}
		},
		func(r chi.Router) {
			// 2s: less than a probe's own timeout, so the probe gets the 503 naming what failed
			// rather than timing out itself
			r.Mount("/health", routers.HealthRoutes(2*time.Second,
				routers.Check{Name: "postgres", Ping: pool.Ping},
				routers.Check{Name: "redis", Ping: rss.Ping},
			))
		},
	)

	// about timeouts: https://blog.cloudflare.com/the-complete-guide-to-golang-net-http-timeouts/#httplistenandserve-is-doing-it-wrong
	server := &http.Server{
		Addr:              fmt.Sprintf(":%d", serverPort),
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serveErr := make(chan error, 1) // buffered: after a shutdown, nobody reads ErrServerClosed
	go func() { serveErr <- server.ListenAndServe() }()

	var failed error // not err: it may still hold an earlier error that was only logged
	select {
	case <-ctx.Done():
		log.Println("Shutting down server...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			log.Printf("Graceful shutdown failed: %v", err)
		}
	case err := <-serveErr:
		// the server could not start (a port already in use) or stopped on its own
		failed = fmt.Errorf("serve: %w", err)
		stopWorkers()
	}

	syncPool.Shutdown()
	return failed
}

// newRouter serves the routes api registers under /api, inside the session middleware and then
// limit (which may read the session), the routes health registers under /api outside both, and
// the UI build at every other path. With a nil ui, only
// the API is served (in development, Vite serves the UI). Every unknown path under /api, and every
// other path without a UI, is a JSON 404, never the UI's HTML page. The client IP is read from
// X-Forwarded-For only on connections from trustedProxies. Under /api, a page from another origin
// than frontendOrigin cannot read responses (CORS) or send state-changing requests (CSRF).
func newRouter(trustedProxies []netip.Prefix, frontendOrigin string, sessions, limit func(http.Handler) http.Handler, ui http.Handler, api func(chi.Router), health func(chi.Router)) *chi.Mux {
	r := chi.NewRouter()
	// RequestID and ClientIP before Logger, which logs the request ID and RemoteAddr
	r.Use(middleware.RequestID)
	r.Use(apimiddleware.ClientIP(trustedProxies))
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)

	// set before Route: Mount passes it down to the /api router and the routers mounted in it
	r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteError(w, http.StatusNotFound, httpx.CodeNotFound, "not found")
	})

	r.Route("/api", func(r chi.Router) {
		// before routing, which would answer a preflight 405; and before the sessions, so a
		// refused request writes none to Redis. The UI's files need neither: they are public.
		r.Use(apimiddleware.CORS(frontendOrigin))
		r.Use(apimiddleware.CrossOrigin(frontendOrigin))
		// no session for the probes: they send no cookie, so each one would write a new session
		// to Redis, and liveness must not depend on Redis
		health(r)
		// only the API has sessions: the UI's files are the same for everyone, and a session
		// would cost a Redis round trip and a Set-Cookie on each of them. In a group, because chi
		// refuses middleware on a router that already has routes (health's).
		r.Group(func(r chi.Router) {
			r.Use(sessions)
			r.Use(limit)
			api(r)
		})
	})

	if ui != nil {
		r.Handle("/*", ui)
	}
	return r
}

// logAccessSettings says at startup who may sign in, where the client IP comes from and how
// requests are rate limited, so an operator sees what an unset setting means
func logAccessSettings(cfg *config.Config) {
	if len(cfg.SignIn.AllowedDomains) == 0 && len(cfg.SignIn.AllowedEmails) == 0 {
		log.Println("Sign-in is open to any Google account (set ALLOWED_EMAIL_DOMAINS or ALLOWED_EMAILS to restrict it)")
	} else {
		log.Printf("Sign-in restricted to %d email domain(s) and %d address(es)", len(cfg.SignIn.AllowedDomains), len(cfg.SignIn.AllowedEmails))
	}

	if len(cfg.TrustedProxies) == 0 {
		log.Println("No trusted proxy: X-Forwarded-For is ignored (set TRUSTED_PROXIES when running behind a reverse proxy)")
	} else {
		log.Printf("Client IP taken from X-Forwarded-For on connections from %d trusted proxy range(s)", len(cfg.TrustedProxies))
	}

	logRateLimit("RATE_LIMIT_AUTH", cfg.RateLimit.Auth, "per client IP on /api/auth")
	logRateLimit("RATE_LIMIT_API", cfg.RateLimit.API, "per user, or per client IP before sign-in, on /api")
}

func logRateLimit(name string, perMinute int, scope string) {
	if perMinute == 0 {
		log.Printf("%s=0: no rate limit %s", name, scope)
		return
	}
	log.Printf("Rate limit: %d requests a minute %s (%s)", perMinute, scope, name)
}

// loadConfig reads .env when there is one, then the configuration from the
// environment
func loadConfig() (*config.Config, error) {
	if err := loadEnvFile(); err != nil {
		return nil, err
	}
	return config.Load(os.Getenv)
}

// loadEnvFile reads .env into the environment when there is one. A missing .env
// is fine: a container or a service manager sets the variables directly, and
// godotenv never overrides a variable already set.
func loadEnvFile() error {
	var pathErr *fs.PathError
	switch err := godotenv.Load(); {
	case err == nil, errors.Is(err, fs.ErrNotExist):
		// loaded, or no .env: the variables are set in the environment
		return nil
	case errors.As(err, &pathErr):
		return fmt.Errorf("read .env: %w", err)
	default:
		// godotenv's syntax errors quote the file's contents, secrets included
		return errors.New("read .env: invalid syntax (check quoting and variable names)")
	}
}
