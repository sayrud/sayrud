package dto

import (
	"strconv"
	"time"

	"github.com/wuhan005/sayrud/internal/db"
)

// Profile is the profile of the signed-in user.
type Profile struct {
	// ID identifies the user account.
	ID int64 `json:"id"`
	// Email is the account's lowercase email address.
	Email string `json:"email"`
	// EmailMd5 is the MD5 digest of the lowercase email address used for Gravatar.
	EmailMd5 string `json:"emailMd5"`
	// UserName is the display name shown to collaborators.
	UserName string `json:"userName"`
	// AvatarURL points to the uploaded avatar, or is empty for the default avatar.
	AvatarURL string `json:"avatarUrl"`
	// Color is the avatar color of the user.
	Color string `json:"color"`
	// IsAdmin reports whether the user is a system admin.
	IsAdmin bool `json:"isAdmin"`
	// IsBot reports whether the user is a bot calling the API with access tokens.
	IsBot bool `json:"isBot"`
	// OwnerID is the member owning the bot, 0 for the humans.
	OwnerID int64 `json:"ownerId"`
	// HasPassword reports whether the user has a password, the users created by third-party sign-in have none.
	HasPassword bool `json:"hasPassword"`
	// CreatedAt records when the account was created.
	CreatedAt time.Time `json:"createdAt"`
} // @name Profile

func ToProfile(user *db.User) *Profile {
	return &Profile{
		ID:          user.ID,
		Email:       user.Email,
		EmailMd5:    user.EmailMd5,
		UserName:    user.UserName,
		AvatarURL:   UserAvatarURL(user),
		Color:       UserColor(user.ID),
		IsAdmin:     user.IsAdmin,
		IsBot:       user.IsBot(),
		OwnerID:     user.OwnerID,
		HasPassword: user.HasPassword(),
		CreatedAt:   user.CreatedAt,
	}
}

// UserBrief is the public information of a user shown to the collaborators.
type UserBrief struct {
	// ID identifies the user account.
	ID int64 `json:"id"`
	// Email is the account's lowercase email address.
	Email string `json:"email"`
	// EmailMd5 is the MD5 digest of the lowercase email address used for Gravatar.
	EmailMd5 string `json:"emailMd5"`
	// UserName is the display name shown to collaborators.
	UserName string `json:"userName"`
	// AvatarURL points to the uploaded avatar, or is empty for the default avatar.
	AvatarURL string `json:"avatarUrl"`
	// Color is the stable avatar color assigned to the user.
	Color string `json:"color"`
	// IsBot reports whether the user is a bot calling the API with access tokens.
	IsBot bool `json:"isBot"`
	// OwnerID is the member owning the bot, 0 for the humans.
	OwnerID int64 `json:"ownerId"`
	// OwnerName is the name of the member owning the bot, only filled in the member lists.
	OwnerName string `json:"ownerName,omitempty"`
} // @name UserBrief

func ToUserBrief(user *db.User) *UserBrief {
	return &UserBrief{
		ID:        user.ID,
		Email:     user.Email,
		EmailMd5:  user.EmailMd5,
		UserName:  user.UserName,
		AvatarURL: UserAvatarURL(user),
		Color:     UserColor(user.ID),
		IsBot:     user.IsBot(),
		OwnerID:   user.OwnerID,
	}
}

// UserAvatarURL returns the immutable application URL of an uploaded avatar.
func UserAvatarURL(user *db.User) string {
	if user.AvatarFileUID == "" {
		return ""
	}

	return "/_/avatars/" + user.AvatarFileUID
}

var userColors = []string{"#3370ff", "#f54a45", "#ff8800", "#14c0a7", "#7f3bf5", "#f5319d", "#00b2d6", "#8fac02"}

// UserColor returns the stable avatar color of the user.
func UserColor(userID int64) string {
	return userColors[userID%int64(len(userColors))]
}

// MemberID returns the collaborator identity of the user in the WebSocket presence.
func MemberID(userID int64) string {
	return "usr" + strconv.FormatInt(userID, 10)
}
