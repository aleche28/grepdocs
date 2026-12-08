// Package config reads the API's settings from environment variables and
// validates them once, at startup. It is the only code that reads the
// environment: main.go calls Load and passes each value to what needs it.
// docs/configuration.md documents every setting.
//
// Errors name the variable and what is wrong with it, never its value: several
// settings are secrets, and startup errors end up in logs.
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"grepdocs/api/secrets"
)

const (
	defaultRedisAddr   = "localhost:6379"
	defaultFrontendURL = "http://localhost:5173"

	defaultRateLimitAuth = 30
	defaultRateLimitAPI  = 300
)

// Config holds every setting the API reads
type Config struct {
	// Production is ENV=production: Secure session cookies, no Swagger UI
	Production bool

	// MigrateOnStartup applies pending database migrations before the API
	// serves requests
	MigrateOnStartup bool

	DatabaseURL string
	RedisAddr   string

	// FrontendURL is the UI origin the OAuth flows redirect back to, without a
	// trailing slash: callers append a path that starts with /
	FrontendURL string

	// TokenEncryptionKey is the decoded AES-256 key for provider tokens at rest
	TokenEncryptionKey []byte

	Google OAuthClient
	GitHub GitHubApp

	SignIn SignIn

	// TrustedProxies are the reverse proxies whose X-Forwarded-For gives the
	// client's IP address; empty trusts none. Each bare address is a range of one.
	TrustedProxies []netip.Prefix

	RateLimit RateLimit
}

// RateLimit is the most requests a client may make in a minute; 0 turns a
// limit off
type RateLimit struct {
	// Auth limits the requests to /api/auth per client IP: no user is known
	// before sign-in
	Auth int

	// API limits every request under /api per signed-in user, or per client IP
	// without a session, so users behind one address do not share a budget
	API int
}

// SignIn decides which Google accounts may sign in. An account is allowed when
// its email is in AllowedEmails or its domain is in AllowedDomains; with both
// empty, any Google account may (open sign-up). Entries are lowercase.
type SignIn struct {
	AllowedDomains []string
	AllowedEmails  []string
}

// OAuthClient is an OAuth client registered with a provider
type OAuthClient struct {
	ClientID     string
	ClientSecret string
	RedirectURL  string
}

// GitHubApp is the GitHub App accounts are linked through
type GitHubApp struct {
	OAuthClient

	// AppSlug builds the app's install link; empty omits the link
	AppSlug string
}

// Load reads the configuration through getenv (os.Getenv in main.go). It
// reports every invalid setting at once rather than stopping at the first.
//
// Each setting is read with required or optional, which decide what an unset
// one means, and a parser, which checks the format of a set one.
func Load(getenv func(string) string) (*Config, error) {
	l := &loader{getenv: getenv}

	cfg := &Config{
		Production:         optional(l, "ENV", false, parseEnv),
		MigrateOnStartup:   optional(l, "MIGRATE_ON_STARTUP", true, parseBool),
		DatabaseURL:        required(l, "DATABASE_URL", asIs),
		RedisAddr:          optional(l, "REDIS_ADDR", defaultRedisAddr, parseHostPort),
		FrontendURL:        optional(l, "FRONTEND_URL", defaultFrontendURL, parseOrigin),
		TokenEncryptionKey: required(l, "TOKEN_ENCRYPTION_KEY", parseKey),
		Google: OAuthClient{
			ClientID:     required(l, "GOOGLE_CLIENT_ID", asIs),
			ClientSecret: required(l, "GOOGLE_CLIENT_SECRET", asIs),
			RedirectURL:  required(l, "GOOGLE_REDIRECT_URL", parseHTTPURL),
		},
		GitHub: GitHubApp{
			OAuthClient: OAuthClient{
				ClientID:     required(l, "GITHUB_CLIENT_ID", asIs),
				ClientSecret: required(l, "GITHUB_CLIENT_SECRET", asIs),
				RedirectURL:  required(l, "GITHUB_REDIRECT_URL", parseHTTPURL),
			},
			AppSlug: optional(l, "GITHUB_APP_SLUG", "", asIs),
		},
		SignIn: SignIn{
			AllowedDomains: optional(l, "ALLOWED_EMAIL_DOMAINS", nil, parseDomainList),
			AllowedEmails:  optional(l, "ALLOWED_EMAILS", nil, parseEmailList),
		},
		TrustedProxies: optional(l, "TRUSTED_PROXIES", nil, parsePrefixList),
		RateLimit: RateLimit{
			Auth: optional(l, "RATE_LIMIT_AUTH", defaultRateLimitAuth, parsePerMinute),
			API:  optional(l, "RATE_LIMIT_API", defaultRateLimitAPI, parsePerMinute),
		},
	}

	if err := l.err(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// LoadDatabase reads only DATABASE_URL, through getenv like Load. It is for the
// commands that need nothing else, such as `grepdocs migrate`: a migration job
// then needs neither the OAuth secrets nor the token encryption key.
func LoadDatabase(getenv func(string) string) (string, error) {
	l := &loader{getenv: getenv}
	databaseURL := required(l, "DATABASE_URL", asIs)
	if err := l.err(); err != nil {
		return "", err
	}
	return databaseURL, nil
}

// loader reads settings and collects one error per invalid setting
type loader struct {
	getenv func(string) string
	errs   []error
}

// err joins the errors of every invalid setting read so far, or is nil
func (l *loader) err() error {
	if err := errors.Join(l.errs...); err != nil {
		return fmt.Errorf("invalid configuration:\n%w", err)
	}
	return nil
}

// get returns a setting with surrounding whitespace removed, which a .env file
// or a compose file can easily add by accident
func (l *loader) get(name string) string {
	return strings.TrimSpace(l.getenv(name))
}

func (l *loader) fail(name string, err error) {
	l.errs = append(l.errs, fmt.Errorf("%s %w", name, err))
}

// required parses a setting that must be set. Unset or blank is an error.
func required[T any](l *loader, name string, parse func(string) (T, error)) T {
	v := l.get(name)
	if v == "" {
		l.fail(name, errors.New("is required"))
		var zero T
		return zero
	}
	return parseSetting(l, name, v, parse)
}

// optional parses a setting that may be unset or blank, which gives def
func optional[T any](l *loader, name string, def T, parse func(string) (T, error)) T {
	v := l.get(name)
	if v == "" {
		return def
	}
	return parseSetting(l, name, v, parse)
}

func parseSetting[T any](l *loader, name, v string, parse func(string) (T, error)) T {
	parsed, err := parse(v)
	if err != nil {
		l.fail(name, err)
	}
	return parsed
}

// Parsers check the format of a value that is set. Their errors complete the
// sentence "<VARIABLE> ..." and never quote the value.

// asIs accepts any value
func asIs(v string) (string, error) {
	return v, nil
}

// parseEnv reports whether ENV is production. Any value other than the known
// ones is an error: a typo such as "prod" would otherwise run a production
// server with insecure cookies and the Swagger UI.
func parseEnv(v string) (bool, error) {
	switch v {
	case "development":
		return false, nil
	case "production":
		return true, nil
	default:
		return false, errors.New(`must be "production", "development" or empty`)
	}
}

func parseHostPort(v string) (string, error) {
	host, port, err := net.SplitHostPort(v)
	if err != nil || host == "" || port == "" {
		return "", fmt.Errorf("must be host:port, such as %s", defaultRedisAddr)
	}
	return v, nil
}

// parseHTTPURL accepts an absolute http or https URL
func parseHTTPURL(v string) (string, error) {
	if _, err := parseAbsoluteHTTP(v); err != nil {
		return "", err
	}
	return v, nil
}

// parseOrigin accepts an origin (scheme and host only) and trims its trailing
// slashes
func parseOrigin(v string) (string, error) {
	v = strings.TrimRight(v, "/")
	u, err := parseAbsoluteHTTP(v)
	if err != nil {
		return "", err
	}
	if u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", errors.New("must be an origin such as https://docs.example.com, with no path, query or credentials")
	}
	return v, nil
}

// parseAbsoluteHTTP parses an absolute http or https URL. The url.Parse error
// is not wrapped: it quotes the value.
func parseAbsoluteHTTP(v string) (*url.URL, error) {
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("must be an absolute http:// or https:// URL")
	}
	return u, nil
}

// parseKey decodes TOKEN_ENCRYPTION_KEY and checks its length against
// secrets.KeySize, so a wrong key is reported with the other settings rather
// than later by secrets.NewAESGCMCipher.
func parseKey(v string) ([]byte, error) {
	const hint = "generate one with: openssl rand -base64 32"
	key, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		return nil, errors.New("must be base64 (" + hint + ")")
	}
	if len(key) != secrets.KeySize {
		return nil, fmt.Errorf("must decode to %d bytes, got %d (%s)", secrets.KeySize, len(key), hint)
	}
	return key, nil
}

// parseDomainList parses a comma-separated list of email domains, lowercased.
// A domain matches exactly, so a wildcard or a leading dot, which would read as
// "and its subdomains", is an error rather than an entry that never matches.
func parseDomainList(v string) ([]string, error) {
	return parseList(v, func(d string) (string, bool) {
		return d, !strings.ContainsAny(d, "@* \t") && !strings.HasPrefix(d, ".") && !strings.HasSuffix(d, ".")
	}, "must list email domains such as example.com, separated by commas: no @ and no wildcards (subdomains are not matched, list each one)")
}

// parseEmailList parses a comma-separated list of email addresses, lowercased
func parseEmailList(v string) ([]string, error) {
	return parseList(v, func(e string) (string, bool) {
		local, domain, ok := strings.Cut(e, "@")
		return e, ok && local != "" && domain != "" && !strings.ContainsAny(domain, "@") && !strings.ContainsAny(e, " \t")
	}, "must list email addresses such as ada@example.com, separated by commas")
}

// parsePrefixList parses a comma-separated list of IP addresses and CIDR ranges
func parsePrefixList(v string) ([]netip.Prefix, error) {
	return parseList(v, parsePrefix, "must list IP addresses or CIDR ranges such as 10.0.0.1 or 172.16.0.0/12, separated by commas")
}

// parseList splits v on commas, trims and lowercases each entry and parses it
// with parse, which reports whether it is valid. Empty entries, as a trailing
// comma leaves, are skipped, but a list with no entry at all is an error: a
// set list must never silently mean the same as an unset one (open sign-up,
// no trusted proxy).
func parseList[T any](v string, parse func(string) (T, bool), msg string) ([]T, error) {
	var entries []T
	for entry := range strings.SplitSeq(v, ",") {
		entry = strings.ToLower(strings.TrimSpace(entry))
		if entry == "" {
			continue
		}
		parsed, ok := parse(entry)
		if !ok {
			return nil, errors.New(msg)
		}
		entries = append(entries, parsed)
	}
	if len(entries) == 0 {
		return nil, errors.New(msg)
	}
	return entries, nil
}

// parsePrefix parses a CIDR range, masked (10.1.2.3/8 is 10.0.0.0/8), or an
// address as a range of one. A zone (fe80::1%eth0) is refused: a range cannot
// have one.
func parsePrefix(s string) (netip.Prefix, bool) {
	if !strings.Contains(s, "/") {
		addr, err := netip.ParseAddr(s)
		if err != nil || addr.Zone() != "" {
			return netip.Prefix{}, false
		}
		return netip.PrefixFrom(addr, addr.BitLen()), true
	}
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return netip.Prefix{}, false
	}
	return p.Masked(), true
}

// parseBool accepts true or false in any case. strconv.ParseBool is not used:
// its error quotes the value, and it also takes 1, t, T and the like.
func parseBool(v string) (bool, error) {
	switch strings.ToLower(v) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, errors.New("must be true or false")
	}
}

// parsePerMinute parses a number of requests per minute, where 0 turns the
// limit off. The strconv error is not wrapped: it quotes the value.
func parsePerMinute(v string) (int, error) {
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, errors.New("must be a whole number of requests per minute, or 0 to turn the limit off")
	}
	return n, nil
}
