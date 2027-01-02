package dto

import (
	"time"

	"github.com/wuhan005/sayrud/internal/db"
)

// AdminUser is a user in the member list of the admin console.
type AdminUser struct {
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
	// IsAdmin reports whether the user is a system administrator.
	IsAdmin bool `json:"isAdmin"`
	// IsBot reports whether the account acts as a bot.
	IsBot bool `json:"isBot"`
	// OwnerID is the member owning the bot, 0 for the humans.
	OwnerID int64 `json:"ownerId"`
	// Disabled reports whether access to this account has been disabled.
	Disabled bool `json:"disabled"`
	// OwnedProjectCount counts the projects owned by this account.
	OwnedProjectCount int64 `json:"ownedProjectCount"`
	// OwnedBotCount is the number of its bots, which are deleted along with it.
	OwnedBotCount int64 `json:"ownedBotCount"`
	// LastSignInAt is the time of the user's most recent sign-in, or nil before the first sign-in.
	LastSignInAt *time.Time `json:"lastSignInAt"`
	// CreatedAt records when the account was created.
	CreatedAt time.Time `json:"createdAt"`
	// Providers are the sign-in methods bound by the user.
	Providers []*AuthProviderBrief `json:"providers"`
} // @name AdminUser

func ToAdminUser(user *db.User, ownedProjectCount, ownedBotCount int64, providers []*AuthProviderBrief) *AdminUser {
	if providers == nil {
		providers = []*AuthProviderBrief{}
	}
	return &AdminUser{
		Providers:         providers,
		ID:                user.ID,
		Email:             user.Email,
		EmailMd5:          user.EmailMd5,
		UserName:          user.UserName,
		AvatarURL:         UserAvatarURL(user),
		Color:             UserColor(user.ID),
		IsAdmin:           user.IsAdmin,
		IsBot:             user.IsBot(),
		OwnerID:           user.OwnerID,
		Disabled:          user.Disabled(),
		OwnedProjectCount: ownedProjectCount,
		OwnedBotCount:     ownedBotCount,
		LastSignInAt:      user.LastSignInAt,
		CreatedAt:         user.CreatedAt,
	}
}

type ListAdminUsersResp struct {
	Users []*AdminUser `json:"users"`
	Total int64        `json:"total"`
} // @name ListAdminUsersResp

// Bot is a bot in the bot lists of the admin console and the account settings.
type Bot struct {
	// ID identifies the bot account.
	ID int64 `json:"id"`
	// Email is the address generated for the bot under the reserved bot domain.
	Email string `json:"email"`
	// UserName is the bot's display name.
	UserName string `json:"userName"`
	// AvatarURL points to the uploaded avatar, or is empty for the default avatar.
	AvatarURL string `json:"avatarUrl"`
	// Color is the stable avatar color assigned to the bot.
	Color string `json:"color"`
	// Disabled reports whether access to this account has been disabled.
	Disabled bool `json:"disabled"`
	// Owner is the member owning the bot, whose access the bot never exceeds.
	Owner *UserBrief `json:"owner"`
	// Token is the only access token of the bot without its secret, nil if it has none.
	Token *AccessToken `json:"token"`
	// CreatedAt records when the account was created.
	CreatedAt time.Time `json:"createdAt"`
} // @name Bot

func ToBot(user, owner *db.User, token *AccessToken) *Bot {
	bot := &Bot{
		ID:        user.ID,
		Email:     user.Email,
		UserName:  user.UserName,
		AvatarURL: UserAvatarURL(user),
		Color:     UserColor(user.ID),
		Disabled:  user.Disabled(),
		Token:     token,
		CreatedAt: user.CreatedAt,
	}
	if owner != nil {
		bot.Owner = ToUserBrief(owner)
	}
	return bot
}

// CreateBotResp returns the new bot and the secret of its access token.
type CreateBotResp struct {
	// Bot contains the new bot and the public details of its access token.
	Bot *Bot `json:"bot"`
	// Secret is the plaintext of the token, it can not be retrieved again.
	Secret string `json:"secret"`
} // @name CreateBotResp

type ListAdminBotsResp struct {
	Bots  []*Bot `json:"bots"`
	Total int64  `json:"total"`
} // @name ListAdminBotsResp

// ListMyBotsResp lists the bots of the signed-in member.
type ListMyBotsResp struct {
	// Bots are the bot accounts owned by the signed-in member.
	Bots []*Bot `json:"bots"`
	// Limit is the maximum number of the own bots, 0 if not limited for admins.
	Limit int `json:"limit"`
	// CanCreate reports whether the member may create another bot now.
	CanCreate bool `json:"canCreate"`
} // @name ListMyBotsResp

// AdminProject is a project in the project list of the admin console.
type AdminProject struct {
	// UID is the public identifier of the project.
	UID string `json:"uid"`
	// Name is the project's display name.
	Name string `json:"name"`
	// Icon identifies the icon displayed beside the project name.
	Icon string `json:"icon"`
	// Color is the optional palette color of the project icon.
	Color string `json:"color"`
	// Owner identifies the member who owns the project.
	Owner *UserBrief `json:"owner"`
	// MemberCount is the number of collaborators, excluding the owner.
	MemberCount int64 `json:"memberCount"`
	// TableCount counts the tables in this project.
	TableCount int64 `json:"tableCount"`
	// CreatedAt records when the project was created.
	CreatedAt time.Time `json:"createdAt"`
} // @name AdminProject

type ListAdminProjectsResp struct {
	Projects []*AdminProject `json:"projects"`
	Total    int64           `json:"total"`
} // @name ListAdminProjectsResp

type AdminUserStats struct {
	Total        int64 `json:"total"`
	Disabled     int64 `json:"disabled"`
	Admins       int64 `json:"admins"`
	NewLast7Days int64 `json:"newLast7Days"`
} // @name AdminUserStats

type AdminSystemInfo struct {
	BuildVersion string             `json:"buildVersion"`
	BuildCommit  string             `json:"buildCommit"`
	GoVersion    string             `json:"goVersion"`
	Settings     *db.SystemSettings `json:"settings"`
} // @name AdminSystemInfo

// AdminOverview is the overview of the admin console.
type AdminOverview struct {
	Users          AdminUserStats  `json:"users"`
	Projects       int64           `json:"projects"`
	Tables         int64           `json:"tables"`
	Records        int64           `json:"records"`
	ActiveSessions int64           `json:"activeSessions"`
	RecentUsers    []*AdminUser    `json:"recentUsers"`
	System         AdminSystemInfo `json:"system"`
} // @name AdminOverview
