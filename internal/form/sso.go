package form

import "github.com/wuhan005/sayrud/internal/sso"

// SaveAuthProvider is the fields shared by creating and updating a sign-in method.
type SaveAuthProvider struct {
	// Name is the provider label shown on the sign-in page.
	Name string `json:"name" valid:"required;maxlen:32"`
	// Icon identifies the icon shown alongside the provider name.
	Icon string `json:"icon"`
	// Enabled allows users to sign in through this provider.
	Enabled bool `json:"enabled"`
	// Config holds the protocol settings, with secrets supplied separately.
	Config sso.Config `json:"config"`
	// ClientSecret is the client secret of OAuth 2.0 or OIDC, empty keeps the saved one when updating.
	ClientSecret string `json:"clientSecret,omitempty"`
	// BindPassword is the password of the LDAP service account, empty keeps the saved one when updating.
	BindPassword string `json:"bindPassword,omitempty"`
	// AutoCreateUser allows the first sign-in to create a local account.
	AutoCreateUser bool `json:"autoCreateUser"`
	// LinkByEmail allows a verified email address to link an existing local account.
	LinkByEmail bool `json:"linkByEmail"`
	// AllowedEmailDomains are the domains permitted to sign in. An empty list allows any email domain.
	AllowedEmailDomains []string `json:"allowedEmailDomains"`
	// AllowedGroups are the groups allowed to sign in. One match suffices, and an empty list allows all groups.
	AllowedGroups []string `json:"allowedGroups"`
}

type CreateAuthProvider struct {
	// SaveAuthProvider contains the provider settings shared with updates.
	SaveAuthProvider
	// Slug is part of the callback URL and can not be changed after creating.
	Slug string `json:"slug"`
	// Type selects the authentication protocol and its configuration.
	Type string `json:"type" enums:"oauth2,oidc,saml,ldap"`
} // @name CreateAuthProvider

type UpdateAuthProvider struct {
	SaveAuthProvider
} // @name UpdateAuthProvider

type SetAuthProviderPositions struct {
	IDs []int64 `json:"ids"`
} // @name SetAuthProviderPositions

type TestAuthProvider struct {
	// ID is the saved provider whose secrets are used if empty, 0 when creating.
	ID int64 `json:"id,omitempty"`
	// Type selects the authentication protocol to test.
	Type string `json:"type" enums:"oauth2,oidc,saml,ldap"`
	// Config contains the proposed provider settings to test without saving.
	Config sso.Config `json:"config"`
	// BindPassword is the password of the LDAP service account.
	BindPassword string `json:"bindPassword,omitempty"`
	// Username is the LDAP user to search, optional.
	Username string `json:"username,omitempty"`
} // @name TestAuthProvider
