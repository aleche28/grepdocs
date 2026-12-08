package models

type GoogleUserInfo struct {
	Id    string `json:"id"`
	Email string `json:"email"`
	// VerifiedEmail is the v2 userinfo endpoint's name for OIDC's email_verified
	VerifiedEmail bool   `json:"verified_email"`
	FullName      string `json:"name"`
	FirstName     string `json:"given_name"`
	LastName      string `json:"family_name"`
	Picture       string `json:"picture"`
}
