package routers

import (
	"slices"
	"strings"
)

// SignInPolicy decides which Google accounts may sign in, from
// ALLOWED_EMAIL_DOMAINS and ALLOWED_EMAILS (config.SignIn). Entries are
// lowercase. With both lists empty, any Google account may sign in.
type SignInPolicy struct {
	Domains []string
	Emails  []string
}

// open reports whether the policy lets any account in
func (p SignInPolicy) open() bool {
	return len(p.Domains) == 0 && len(p.Emails) == 0
}

// Allows reports whether the account with this email may sign in. verified is
// Google's verified_email: a restricted policy matches only a verified email,
// since anyone can put an unverified address on a Google account. The domain
// must match exactly, so a subdomain of an allowed domain is refused.
func (p SignInPolicy) Allows(email string, verified bool) bool {
	if p.open() {
		return true
	}
	if !verified {
		return false
	}

	email = strings.ToLower(strings.TrimSpace(email))
	at := strings.LastIndexByte(email, '@')
	if at <= 0 || at == len(email)-1 {
		return false
	}
	return slices.Contains(p.Emails, email) || slices.Contains(p.Domains, email[at+1:])
}

// emailDomain returns the part of email after its last @, for logs that should
// not carry the whole address
func emailDomain(email string) string {
	if at := strings.LastIndexByte(email, '@'); at >= 0 {
		return strings.ToLower(email[at+1:])
	}
	return ""
}
