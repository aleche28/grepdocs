package config

import (
	"bytes"
	"encoding/base64"
	"maps"
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"grepdocs/api/secrets"
)

var testKey = bytes.Repeat([]byte{7}, secrets.KeySize)

// load runs Load on a complete, valid environment with overrides applied
func load(overrides map[string]string) (*Config, error) {
	env := map[string]string{
		"DATABASE_URL":         "postgres://grepdocs:secret@localhost:5432/grepdocs",
		"TOKEN_ENCRYPTION_KEY": base64.StdEncoding.EncodeToString(testKey),
		"GOOGLE_CLIENT_ID":     "google-id",
		"GOOGLE_CLIENT_SECRET": "google-secret",
		"GOOGLE_REDIRECT_URL":  "http://localhost:3000/api/auth/google/callback",
		"GITHUB_CLIENT_ID":     "github-id",
		"GITHUB_CLIENT_SECRET": "github-secret",
		"GITHUB_REDIRECT_URL":  "http://localhost:3000/api/accounts/github/callback",
	}
	maps.Copy(env, overrides)
	return Load(func(name string) string { return env[name] })
}

// wantDefaults is the Config load returns with no overrides
func wantDefaults() *Config {
	return &Config{
		MigrateOnStartup:   true,
		DatabaseURL:        "postgres://grepdocs:secret@localhost:5432/grepdocs",
		RedisAddr:          defaultRedisAddr,
		FrontendURL:        defaultFrontendURL,
		TokenEncryptionKey: testKey,
		RateLimit:          RateLimit{Auth: defaultRateLimitAuth, API: defaultRateLimitAPI},
		Google: OAuthClient{
			ClientID:     "google-id",
			ClientSecret: "google-secret",
			RedirectURL:  "http://localhost:3000/api/auth/google/callback",
		},
		GitHub: GitHubApp{
			OAuthClient: OAuthClient{
				ClientID:     "github-id",
				ClientSecret: "github-secret",
				RedirectURL:  "http://localhost:3000/api/accounts/github/callback",
			},
		},
	}
}

func TestLoad(t *testing.T) {
	tests := []struct {
		name string
		set  map[string]string
		want func(c *Config) // changes wantDefaults() into the expected Config
	}{
		{name: "defaults", want: func(*Config) {}},
		{name: "production", set: map[string]string{"ENV": "production"}, want: func(c *Config) { c.Production = true }},
		{name: "development", set: map[string]string{"ENV": "development"}, want: func(*Config) {}},
		{name: "migrations at startup off", set: map[string]string{"MIGRATE_ON_STARTUP": "false"}, want: func(c *Config) { c.MigrateOnStartup = false }},
		{name: "migrations at startup in any case", set: map[string]string{"MIGRATE_ON_STARTUP": " FALSE "}, want: func(c *Config) { c.MigrateOnStartup = false }},
		{name: "migrations at startup on", set: map[string]string{"MIGRATE_ON_STARTUP": "true"}, want: func(*Config) {}},
		{name: "redis address", set: map[string]string{"REDIS_ADDR": "redis:6379"}, want: func(c *Config) { c.RedisAddr = "redis:6379" }},
		{name: "app slug trimmed", set: map[string]string{"GITHUB_APP_SLUG": " grepdocs-dev "}, want: func(c *Config) { c.GitHub.AppSlug = "grepdocs-dev" }},
		{name: "frontend URL", set: map[string]string{"FRONTEND_URL": "https://app.example.com"}, want: func(c *Config) { c.FrontendURL = "https://app.example.com" }},
		{name: "frontend URL trailing slash trimmed", set: map[string]string{"FRONTEND_URL": "https://app.example.com/"}, want: func(c *Config) { c.FrontendURL = "https://app.example.com" }},
		{name: "frontend URL with a port", set: map[string]string{"FRONTEND_URL": "http://localhost:3000"}, want: func(c *Config) { c.FrontendURL = "http://localhost:3000" }},
		{
			name: "allowed domains lowercased and trimmed",
			set:  map[string]string{"ALLOWED_EMAIL_DOMAINS": " Example.com , example.ORG "},
			want: func(c *Config) { c.SignIn.AllowedDomains = []string{"example.com", "example.org"} },
		},
		{
			name: "allowed domains skip empty entries",
			set:  map[string]string{"ALLOWED_EMAIL_DOMAINS": "example.com,,"},
			want: func(c *Config) { c.SignIn.AllowedDomains = []string{"example.com"} },
		},
		{
			name: "allowed emails lowercased and trimmed",
			set:  map[string]string{"ALLOWED_EMAILS": "Ada@Example.com, bob@example.org,"},
			want: func(c *Config) { c.SignIn.AllowedEmails = []string{"ada@example.com", "bob@example.org"} },
		},
		{
			name: "trusted proxies: addresses and ranges",
			set:  map[string]string{"TRUSTED_PROXIES": " 10.0.0.1 , 172.16.0.0/12, ::1,2001:db8::/32,"},
			want: func(c *Config) {
				c.TrustedProxies = []netip.Prefix{
					netip.MustParsePrefix("10.0.0.1/32"),
					netip.MustParsePrefix("172.16.0.0/12"),
					netip.MustParsePrefix("::1/128"),
					netip.MustParsePrefix("2001:db8::/32"),
				}
			},
		},
		{
			name: "trusted proxies: ranges masked",
			set:  map[string]string{"TRUSTED_PROXIES": "10.1.2.3/8"},
			want: func(c *Config) { c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")} },
		},
		{
			name: "rate limits",
			set:  map[string]string{"RATE_LIMIT_AUTH": " 10 ", "RATE_LIMIT_API": "1200"},
			want: func(c *Config) { c.RateLimit = RateLimit{Auth: 10, API: 1200} },
		},
		{
			name: "rate limits off",
			set:  map[string]string{"RATE_LIMIT_AUTH": "0", "RATE_LIMIT_API": "0"},
			want: func(c *Config) { c.RateLimit = RateLimit{} },
		},
		{
			name: "trusted proxies: IPv6 in any case",
			set:  map[string]string{"TRUSTED_PROXIES": "2001:DB8::1,::FFFF:10.0.0.0/104"},
			want: func(c *Config) {
				c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("2001:db8::1/128"), netip.MustParsePrefix("::ffff:10.0.0.0/104")}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := load(tc.set)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			want := wantDefaults()
			tc.want(want)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Load() = %+v, want %+v", got, want)
			}
		})
	}
}

func TestLoadInvalid(t *testing.T) {
	shortKey := base64.StdEncoding.EncodeToString([]byte("too-short-key"))

	tests := []struct {
		name, variable, value string
		want                  string // what the error must say
	}{
		{"missing database URL", "DATABASE_URL", "", "DATABASE_URL is required"},
		{"blank database URL", "DATABASE_URL", "  ", "DATABASE_URL is required"},
		{"missing key", "TOKEN_ENCRYPTION_KEY", "", "TOKEN_ENCRYPTION_KEY is required"},
		{"key not base64", "TOKEN_ENCRYPTION_KEY", "not*base64", "TOKEN_ENCRYPTION_KEY must be base64"},
		{"key too short", "TOKEN_ENCRYPTION_KEY", shortKey, "TOKEN_ENCRYPTION_KEY must decode to 32 bytes, got 13"},
		{"missing Google client ID", "GOOGLE_CLIENT_ID", "", "GOOGLE_CLIENT_ID is required"},
		{"missing Google client secret", "GOOGLE_CLIENT_SECRET", "", "GOOGLE_CLIENT_SECRET is required"},
		{"missing Google redirect URL", "GOOGLE_REDIRECT_URL", "", "GOOGLE_REDIRECT_URL is required"},
		{"relative Google redirect URL", "GOOGLE_REDIRECT_URL", "/api/auth/google/callback", "GOOGLE_REDIRECT_URL must be an absolute"},
		{"missing GitHub client ID", "GITHUB_CLIENT_ID", "", "GITHUB_CLIENT_ID is required"},
		{"missing GitHub client secret", "GITHUB_CLIENT_SECRET", "", "GITHUB_CLIENT_SECRET is required"},
		{"non-http GitHub redirect URL", "GITHUB_REDIRECT_URL", "ftp://localhost/cb", "GITHUB_REDIRECT_URL must be an absolute"},
		{"unknown ENV", "ENV", "prod", "ENV must be"},
		{"migrations at startup not a boolean", "MIGRATE_ON_STARTUP", "yes", "MIGRATE_ON_STARTUP must be true or false"},
		{"redis address without port", "REDIS_ADDR", "redis", "REDIS_ADDR must be host:port"},
		{"redis address without host", "REDIS_ADDR", ":6379", "REDIS_ADDR must be host:port"},
		{"frontend URL of only slashes", "FRONTEND_URL", "/", "FRONTEND_URL must be an absolute"},
		{"frontend URL without scheme", "FRONTEND_URL", "app.example.com", "FRONTEND_URL must be an absolute"},
		{"frontend URL with a path", "FRONTEND_URL", "https://example.com/docs", "FRONTEND_URL must be an origin"},
		{"frontend URL with a query", "FRONTEND_URL", "https://example.com?x=1", "FRONTEND_URL must be an origin"},
		{"frontend URL with credentials", "FRONTEND_URL", "https://u:p@example.com", "FRONTEND_URL must be an origin"},
		{"allowed domain with a wildcard", "ALLOWED_EMAIL_DOMAINS", "*.example.com", "ALLOWED_EMAIL_DOMAINS must list email domains"},
		{"allowed domain with a leading dot", "ALLOWED_EMAIL_DOMAINS", ".example.com", "ALLOWED_EMAIL_DOMAINS must list email domains"},
		{"allowed domain with a trailing dot", "ALLOWED_EMAIL_DOMAINS", "example.com.", "ALLOWED_EMAIL_DOMAINS must list email domains"},
		{"allowed domain with an @", "ALLOWED_EMAIL_DOMAINS", "@example.com", "ALLOWED_EMAIL_DOMAINS must list email domains"},
		{"allowed domain that is an address", "ALLOWED_EMAIL_DOMAINS", "example.com,ada@example.com", "ALLOWED_EMAIL_DOMAINS must list email domains"},
		{"allowed domains separated by spaces", "ALLOWED_EMAIL_DOMAINS", "example.com example.org", "ALLOWED_EMAIL_DOMAINS must list email domains"},
		{"allowed domains only commas", "ALLOWED_EMAIL_DOMAINS", ", ,", "ALLOWED_EMAIL_DOMAINS must list email domains"},
		{"allowed email without @", "ALLOWED_EMAILS", "ada", "ALLOWED_EMAILS must list email addresses"},
		{"allowed email without domain", "ALLOWED_EMAILS", "ada@", "ALLOWED_EMAILS must list email addresses"},
		{"allowed email without local part", "ALLOWED_EMAILS", "@example.com", "ALLOWED_EMAILS must list email addresses"},
		{"allowed email with two @", "ALLOWED_EMAILS", "ada@b@example.com", "ALLOWED_EMAILS must list email addresses"},
		{"allowed emails only commas", "ALLOWED_EMAILS", ",", "ALLOWED_EMAILS must list email addresses"},
		{"trusted proxy not an address", "TRUSTED_PROXIES", "proxy.internal", "TRUSTED_PROXIES must list IP addresses or CIDR ranges"},
		{"trusted proxy with a port", "TRUSTED_PROXIES", "10.0.0.1:80", "TRUSTED_PROXIES must list IP addresses or CIDR ranges"},
		{"trusted proxy with a zone", "TRUSTED_PROXIES", "fe80::1%eth0", "TRUSTED_PROXIES must list IP addresses or CIDR ranges"},
		{"trusted proxy range too long", "TRUSTED_PROXIES", "10.0.0.0/33", "TRUSTED_PROXIES must list IP addresses or CIDR ranges"},
		{"trusted proxies separated by spaces", "TRUSTED_PROXIES", "10.0.0.1 10.0.0.2", "TRUSTED_PROXIES must list IP addresses or CIDR ranges"},
		{"trusted proxies only commas", "TRUSTED_PROXIES", ",", "TRUSTED_PROXIES must list IP addresses or CIDR ranges"},
		{"auth rate limit negative", "RATE_LIMIT_AUTH", "-1", "RATE_LIMIT_AUTH must be a whole number of requests per minute"},
		{"auth rate limit not a number", "RATE_LIMIT_AUTH", "lots", "RATE_LIMIT_AUTH must be a whole number of requests per minute"},
		{"API rate limit with a unit", "RATE_LIMIT_API", "300/m", "RATE_LIMIT_API must be a whole number of requests per minute"},
		{"API rate limit fractional", "RATE_LIMIT_API", "2.5", "RATE_LIMIT_API must be a whole number of requests per minute"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(map[string]string{tc.variable: tc.value})
			if err == nil {
				t.Fatal("Load() error = nil, want an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Load() error = %q, want it to contain %q", err, tc.want)
			}
		})
	}
}

// TestLoadReportsEveryError checks that one run names every invalid setting,
// so an operator fixes them in one pass.
func TestLoadReportsEveryError(t *testing.T) {
	_, err := Load(func(string) string { return "" })
	if err == nil {
		t.Fatal("Load() error = nil, want an error")
	}
	for _, name := range []string{
		"DATABASE_URL", "TOKEN_ENCRYPTION_KEY",
		"GOOGLE_CLIENT_ID", "GOOGLE_CLIENT_SECRET", "GOOGLE_REDIRECT_URL",
		"GITHUB_CLIENT_ID", "GITHUB_CLIENT_SECRET", "GITHUB_REDIRECT_URL",
	} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error does not name %s: %q", name, err)
		}
	}
	for _, optional := range []string{"REDIS_ADDR", "FRONTEND_URL", "GITHUB_APP_SLUG", "ENV", "MIGRATE_ON_STARTUP", "ALLOWED_EMAIL_DOMAINS", "ALLOWED_EMAILS", "TRUSTED_PROXIES"} {
		if strings.Contains(err.Error(), optional) {
			t.Errorf("error names optional %s: %q", optional, err)
		}
	}
}

// TestLoadNeverPrintsValues checks that errors name the setting, not its value.
func TestLoadNeverPrintsValues(t *testing.T) {
	const secret = "s3cr3t-value"
	_, err := load(map[string]string{
		"TOKEN_ENCRYPTION_KEY":  secret + "*",
		"GOOGLE_REDIRECT_URL":   "%zz" + secret,
		"FRONTEND_URL":          "https://" + secret + ".example.com/path",
		"REDIS_ADDR":            secret,
		"ENV":                   secret,
		"MIGRATE_ON_STARTUP":    secret,
		"ALLOWED_EMAIL_DOMAINS": "*." + secret,
		"ALLOWED_EMAILS":        secret,
		"TRUSTED_PROXIES":       secret,
		"RATE_LIMIT_AUTH":       secret,
		"RATE_LIMIT_API":        "-" + secret,
	})
	if err == nil {
		t.Fatal("Load() error = nil, want an error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("error contains a value: %q", err)
	}
}

// TestLoadDatabase checks that only DATABASE_URL is read: the other required
// settings are unset here.
func TestLoadDatabase(t *testing.T) {
	const want = "postgres://grepdocs:secret@localhost:5432/grepdocs"
	got, err := LoadDatabase(func(name string) string {
		if name == "DATABASE_URL" {
			return " " + want + " "
		}
		return ""
	})
	if err != nil {
		t.Fatalf("LoadDatabase() error = %v", err)
	}
	if got != want {
		t.Errorf("LoadDatabase() = %q, want %q", got, want)
	}
}

func TestLoadDatabaseMissing(t *testing.T) {
	_, err := LoadDatabase(func(string) string { return "" })
	if err == nil {
		t.Fatal("LoadDatabase() error = nil, want an error")
	}
	if !strings.Contains(err.Error(), "DATABASE_URL is required") {
		t.Errorf("LoadDatabase() error = %q, want it to contain %q", err, "DATABASE_URL is required")
	}
}
