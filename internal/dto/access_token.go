package dto

import (
	"time"

	"github.com/wuhan005/sayrud/internal/db"
)

// AccessToken is a personal access token, the plaintext is only returned on creation.
type AccessToken struct {
	// ID identifies the token when managing or revoking it.
	ID int64 `json:"id"`
	// Name is the label chosen when the token was created.
	Name string `json:"name"`
	// Prefix is the visible part of the token used to distinguish it from other tokens.
	Prefix string `json:"prefix"`
	// Scopes are the permissions granted to the token.
	Scopes []string `json:"scopes" enums:"read,write,events"`
	// Projects are the projects the token is restricted to, empty if it follows the memberships of the user.
	Projects []*AccessTokenProject `json:"projects"`
	// ExpiresAt is nil if the token never expires.
	ExpiresAt *time.Time `json:"expiresAt"`
	// Expired reports whether the token has reached its expiration time.
	Expired bool `json:"expired"`
	// LastUsedAt is the time of the token's most recent use, or nil for an unused token.
	LastUsedAt *time.Time `json:"lastUsedAt"`
	// LastUsedIP is the client IP address recorded on the most recent use.
	LastUsedIP string `json:"lastUsedIP"`
	// CreatedAt records when the token was issued.
	CreatedAt time.Time `json:"createdAt"`
} // @name AccessToken

// AccessTokenProject is a project an access token is restricted to.
type AccessTokenProject struct {
	// UID is the public identifier of the project.
	UID string `json:"uid"`
	// Name is the project's display name.
	Name string `json:"name"`
	// Icon identifies the icon displayed beside the project name.
	Icon string `json:"icon"`
	// Color is the optional palette color of the project icon.
	Color string `json:"color"`
	// Deleted reports whether the project has been deleted, the token can no longer access it.
	Deleted bool `json:"deleted"`
} // @name AccessTokenProject

// ToAccessToken converts the token, the projects are keyed by ID and the missing ones are deleted.
func ToAccessToken(t *db.AccessToken, projects map[int64]*db.Project, now time.Time) *AccessToken {
	scopes := make([]string, 0, len(t.Scopes))
	for _, s := range t.Scopes {
		scopes = append(scopes, string(s))
	}
	restricted := make([]*AccessTokenProject, 0, len(t.ProjectIDs))
	for _, id := range t.ProjectIDs {
		if p, ok := projects[id]; ok {
			restricted = append(restricted, &AccessTokenProject{UID: p.UID, Name: p.Name, Icon: p.Icon, Color: p.Color})
		} else {
			restricted = append(restricted, &AccessTokenProject{Deleted: true})
		}
	}
	return &AccessToken{
		ID:         t.ID,
		Name:       t.Name,
		Prefix:     t.Prefix,
		Scopes:     scopes,
		Projects:   restricted,
		ExpiresAt:  t.ExpiresAt,
		Expired:    t.Expired(now),
		LastUsedAt: t.LastUsedAt,
		LastUsedIP: t.LastUsedIP,
		CreatedAt:  t.CreatedAt,
	}
}

// CreateAccessTokenResp returns the new token and its plaintext.
type CreateAccessTokenResp struct {
	// Token contains the newly issued token's metadata and access restrictions.
	Token *AccessToken `json:"token"`
	// Secret is the plaintext of the token, it can not be retrieved again.
	Secret string `json:"secret"`
} // @name CreateAccessTokenResp
