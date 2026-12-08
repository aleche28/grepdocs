package routers

import "testing"

func TestSignInPolicyAllows(t *testing.T) {
	domains := SignInPolicy{Domains: []string{"example.com"}}
	emails := SignInPolicy{Emails: []string{"ada@gmail.com"}}
	both := SignInPolicy{Domains: []string{"example.com"}, Emails: []string{"ada@gmail.com"}}

	tests := []struct {
		name     string
		policy   SignInPolicy
		email    string
		verified bool
		want     bool
	}{
		{name: "open", policy: SignInPolicy{}, email: "anyone@gmail.com", verified: true, want: true},
		{name: "open ignores verification", policy: SignInPolicy{}, email: "anyone@gmail.com", verified: false, want: true},

		{name: "domain match", policy: domains, email: "bob@example.com", verified: true, want: true},
		{name: "domain match ignores case", policy: domains, email: "Bob@EXAMPLE.com", verified: true, want: true},
		{name: "other domain", policy: domains, email: "bob@example.org", verified: true, want: false},
		{name: "subdomain not matched", policy: domains, email: "bob@eu.example.com", verified: true, want: false},
		{name: "lookalike suffix", policy: domains, email: "bob@evilexample.com", verified: true, want: false},
		{name: "domain as a prefix", policy: domains, email: "bob@example.com.evil.org", verified: true, want: false},
		{name: "domain in the local part", policy: domains, email: "example.com@evil.org", verified: true, want: false},
		{name: "unverified in domain", policy: domains, email: "bob@example.com", verified: false, want: false},

		{name: "email match", policy: emails, email: "ada@gmail.com", verified: true, want: true},
		{name: "email match ignores case", policy: emails, email: "Ada@Gmail.com", verified: true, want: true},
		{name: "other email on the same domain", policy: emails, email: "eve@gmail.com", verified: true, want: false},
		{name: "unverified email", policy: emails, email: "ada@gmail.com", verified: false, want: false},

		{name: "both lists, by domain", policy: both, email: "bob@example.com", verified: true, want: true},
		{name: "both lists, by email", policy: both, email: "ada@gmail.com", verified: true, want: true},
		{name: "both lists, neither", policy: both, email: "eve@gmail.com", verified: true, want: false},

		{name: "no @", policy: domains, email: "example.com", verified: true, want: false},
		{name: "empty domain", policy: domains, email: "bob@", verified: true, want: false},
		{name: "empty local part", policy: domains, email: "@example.com", verified: true, want: false},
		{name: "empty email", policy: domains, email: "", verified: true, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.policy.Allows(tc.email, tc.verified); got != tc.want {
				t.Errorf("Allows(%q, %v) = %v, want %v", tc.email, tc.verified, got, tc.want)
			}
		})
	}
}
