// Copyright 2024 E99p1ant. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package db

import (
	"context"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/thanhpk/randstr"
	"github.com/wuhan005/gadget"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wuhan005/sayrud/internal/dbutil"
)

var _ UsersStore = (*users)(nil)

// Users is the default instance of the UsersStore.
var Users UsersStore

// UsersStore is the persistent interface for users.
type UsersStore interface {
	// GetByID returns the user with the given ID.
	// It returns ErrUserNotFound if the user does not exist.
	GetByID(ctx context.Context, userID int64) (*User, error)
	// GetByEmail returns the user with the given email, the email is case-insensitive.
	// It returns ErrUserNotFound if the user does not exist.
	GetByEmail(ctx context.Context, email string) (*User, error)
	// ListByIDs returns the users with the given IDs, the missing ones are omitted.
	ListByIDs(ctx context.Context, userIDs []int64) ([]*User, error)
	// Authenticate returns the user with the given email and password.
	// It returns ErrBadCredential if the email does not exist or the password is wrong.
	Authenticate(ctx context.Context, email, password string) (*User, error)
	// Create creates a new user with the given options.
	// It returns ErrUserAlreadyExisted if the email has been used.
	Create(ctx context.Context, options CreateUserOptions) (*User, error)
	// CreateBot creates an enabled bot without a password owned by the member, its email is generated under the reserved bots.invalid domain.
	// It returns ErrBotOwnerRequired if ownerID is 0.
	CreateBot(ctx context.Context, userName string, ownerID int64) (*User, error)
	// CountBotsByOwner returns the number of the bots owned by the member.
	CountBotsByOwner(ctx context.Context, ownerID int64) (int64, error)
	// CountBotsByOwners returns the number of the bots keyed by owner ID, the members without bots are omitted.
	CountBotsByOwners(ctx context.Context, ownerIDs []int64) (map[int64]int64, error)
	// SetBotOwner hands the bot over to another member.
	// It returns ErrUserNotFound if there is no such bot.
	SetBotOwner(ctx context.Context, id, ownerID int64) error
	// CreateFirstAdmin creates an admin with the given options when there is no human user, which concurrent callers can not bypass.
	// It returns ErrUsersExist if there is any human user.
	CreateFirstAdmin(ctx context.Context, options CreateUserOptions) (*User, error)
	// Exists reports whether there is any human user, including soft-deleted users.
	Exists(ctx context.Context) (bool, error)
	// ClaimLegacyDefault lets the new user take over the passwordless default user of the versions without accounts, along with its projects.
	// It returns ErrUserNotFound if there is no such user, and ErrUserAlreadyExisted if the email has been used.
	ClaimLegacyDefault(ctx context.Context, options CreateUserOptions) (*User, error)
	// Update updates the user with the given ID.
	// It returns ErrUserNotFound if the user does not exist.
	Update(ctx context.Context, id int64, options UpdateUserOptions) error
	// SetAvatar replaces the avatar atomically, returning the updated user and the previous file UID for cleanup.
	SetAvatar(ctx context.Context, id int64, fileUID string) (*User, string, error)
	// UpdatePassword sets the password of the user with the given ID.
	UpdatePassword(ctx context.Context, id int64, password string) error
	// DeleteByID deletes the user with the given ID.
	DeleteByID(ctx context.Context, id int64) error
	// TouchSignIn sets the last sign-in time to now.
	TouchSignIn(ctx context.Context, id int64) error

	// List returns the paginated users along with the total count, the newest first.
	List(ctx context.Context, opts ListUsersOptions) ([]*User, int64, error)
	// Stats returns the counts of the human users.
	Stats(ctx context.Context) (*UserStats, error)
	// Recent returns the limit most recently created human users.
	Recent(ctx context.Context, limit int) ([]*User, error)
	// EnsureAdmin makes the human user with the smallest ID an admin if there is no enabled admin.
	EnsureAdmin(ctx context.Context) error
	// SetAdmin grants or revokes the admin, it returns ErrLastAdmin when revoking the last enabled admin, and ErrUserIsBot when granting a bot.
	SetAdmin(ctx context.Context, id int64, isAdmin bool) error
	// SetDisabled disables or enables the user, disabling also deletes all its sessions. It returns ErrLastAdmin when disabling the last enabled admin.
	SetDisabled(ctx context.Context, id int64, disabled bool) error
	// Delete deletes the user along with its collaborator records, sessions, access tokens, settings, identities and bots, the owned projects are transferred to transferTo.
	// It returns ErrUserOwnsProjects if transferTo is 0 and the user still owns projects, and ErrLastAdmin when deleting the last enabled admin.
	Delete(ctx context.Context, id, transferTo int64) error
}

func NewUsersStore(db *gorm.DB) UsersStore {
	return &users{db}
}

// UserKind tells the people apart from the bots used by agents.
type UserKind string

const (
	UserKindHuman UserKind = "human"
	// UserKindBot can only call the API with access tokens, it has no password, sessions or third-party accounts.
	UserKindBot UserKind = "bot"
)

// BotEmailDomain is the reserved domain of the generated bot emails, which no identity provider can assert.
const BotEmailDomain = "bots.invalid"

// User is a user of the application.
type User struct {
	// Model contains the primary key and the creation, update and deletion times.
	dbutil.Model
	// Email is the unique lowercase email of the user.
	Email string `gorm:"uniqueIndex:idx_user_email, where:deleted_at IS NULL"`
	// EmailMd5 is the MD5 hash of the lowercase email, which is used for the Gravatar avatar.
	EmailMd5 string
	// UserName is the display name of the user.
	UserName string
	// AvatarFileUID identifies the current uploaded avatar, empty for the default avatar.
	AvatarFileUID string `json:"-"`
	// Password is the bcrypt hash of the password, empty if the user can not sign in with a password.
	Password string `json:"-"`
	// IsAdmin reports whether the user is a system admin.
	IsAdmin bool `gorm:"not null;default:false"`
	// Kind is the account type, existing users are humans.
	Kind UserKind `gorm:"type:varchar(16);not null;default:'human'"`
	// OwnerID is the member who owns the bot, whose access the bot never exceeds; 0 for the humans.
	OwnerID int64 `gorm:"not null;default:0;index"`
	// DisabledAt is the time the user was disabled, nil if enabled.
	DisabledAt *time.Time
	// LastSignInAt is the time of the last sign-in.
	LastSignInAt *time.Time
}

// Disabled reports whether the user is disabled.
func (u *User) Disabled() bool {
	return u.DisabledAt != nil
}

// IsBot reports whether the user is a bot.
func (u *User) IsBot() bool {
	return u.Kind == UserKindBot
}

// HasPassword reports whether the user has a password, the users created by third-party sign-in have none.
func (u *User) HasPassword() bool {
	return u.Password != ""
}

type users struct {
	// DB is the database connection the store operates on.
	*gorm.DB
}

// NormalizeEmail returns the email in the stored form.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func (db *users) GetByID(ctx context.Context, userID int64) (*User, error) {
	return db.getBy(ctx, "id = ?", userID)
}

func (db *users) GetByEmail(ctx context.Context, email string) (*User, error) {
	return db.getBy(ctx, "email = ?", NormalizeEmail(email))
}

func (db *users) ListByIDs(ctx context.Context, userIDs []int64) ([]*User, error) {
	var users []*User
	if len(userIDs) == 0 {
		return users, nil
	}
	return users, db.WithContext(ctx).Where("id IN ?", userIDs).Find(&users).Error
}

var ErrUserNotFound = errors.New("user dose not exist")

func (db *users) getBy(ctx context.Context, where string, args ...interface{}) (*User, error) {
	var user User
	if err := db.WithContext(ctx).Model(&User{}).Where(where, args...).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

var ErrBadCredential = errors.New("bad credential")

func (db *users) Authenticate(ctx context.Context, email, password string) (*User, error) {
	user, err := db.GetByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			// Spend the same time as a wrong password, so the response time does not reveal whether the email is registered.
			_ = bcrypt.CompareHashAndPassword(dummyPasswordHash, []byte(password))
			return nil, ErrBadCredential
		}
		return nil, errors.Wrap(err, "get by email")
	}
	if user.IsBot() || user.Password == "" || bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(password)) != nil {
		return nil, ErrBadCredential
	}
	return user, nil
}

var dummyPasswordHash, _ = bcrypt.GenerateFromPassword([]byte("sayrud-dummy-password"), bcrypt.DefaultCost)

func hashPassword(password string) (string, error) {
	if password == "" {
		return "", nil
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", errors.Wrap(err, "hash password")
	}
	return string(hash), nil
}

var ErrUserAlreadyExisted = errors.New("user already existed")

// LegacyDefaultUserEmail is the email of the default user shared by all the visitors before accounts were introduced.
const LegacyDefaultUserEmail = "admin@sayrud.local"

// CreateUserOptions are the options of creating a user.
type CreateUserOptions struct {
	// Email is the unique email of the user.
	Email string
	// UserName is the display name of the user.
	UserName string
	// Password is the plaintext password, it can be empty.
	Password string
}

func (db *users) Create(ctx context.Context, options CreateUserOptions) (*User, error) {
	password, err := hashPassword(options.Password)
	if err != nil {
		return nil, err
	}

	email := NormalizeEmail(options.Email)
	user := &User{
		Email:    email,
		EmailMd5: gadget.Md5(email),
		UserName: options.UserName,
		Password: password,
		Kind:     UserKindHuman,
	}
	if err := db.WithContext(ctx).Create(user).Error; err != nil {
		if dbutil.IsUniqueViolation(err, "idx_user_email") {
			return nil, ErrUserAlreadyExisted
		}
		return nil, err
	}
	return user, nil
}

var ErrBotOwnerRequired = errors.New("a bot must be owned by a member")

func (db *users) CreateBot(ctx context.Context, userName string, ownerID int64) (*User, error) {
	if ownerID == 0 {
		return nil, ErrBotOwnerRequired
	}
	email := "bot-" + strings.ToLower(randstr.String(10)) + "@" + BotEmailDomain
	user := &User{
		Email:    email,
		EmailMd5: gadget.Md5(email),
		UserName: userName,
		Kind:     UserKindBot,
		OwnerID:  ownerID,
	}
	if err := db.WithContext(ctx).Create(user).Error; err != nil {
		return nil, errors.Wrap(err, "create")
	}
	return user, nil
}

func (db *users) CountBotsByOwner(ctx context.Context, ownerID int64) (int64, error) {
	var count int64
	return count, db.WithContext(ctx).Model(&User{}).Where("kind = ? AND owner_id = ?", UserKindBot, ownerID).Count(&count).Error
}

func (db *users) CountBotsByOwners(ctx context.Context, ownerIDs []int64) (map[int64]int64, error) {
	counts := make(map[int64]int64, len(ownerIDs))
	if len(ownerIDs) == 0 {
		return counts, nil
	}
	var rows []struct {
		OwnerID int64
		Count   int64
	}
	if err := db.WithContext(ctx).Model(&User{}).
		Select("owner_id, COUNT(*) AS count").
		Where("kind = ? AND owner_id IN ?", UserKindBot, ownerIDs).
		Group("owner_id").
		Scan(&rows).Error; err != nil {
		return nil, errors.Wrap(err, "count")
	}
	for _, r := range rows {
		counts[r.OwnerID] = r.Count
	}
	return counts, nil
}

func (db *users) SetBotOwner(ctx context.Context, id, ownerID int64) error {
	if ownerID == 0 {
		return ErrBotOwnerRequired
	}
	result := db.WithContext(ctx).Model(&User{}).Where("id = ? AND kind = ?", id, UserKindBot).Update("owner_id", ownerID)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrUserNotFound
	}
	return nil
}

var ErrUsersExist = errors.New("users exist")

// firstAdminLockKey serializes CreateFirstAdmin across the server instances sharing the database.
const firstAdminLockKey = int64(0x7365747570)

func (db *users) CreateFirstAdmin(ctx context.Context, options CreateUserOptions) (*User, error) {
	password, err := hashPassword(options.Password)
	if err != nil {
		return nil, err
	}

	email := NormalizeEmail(options.Email)
	user := &User{
		Email:    email,
		EmailMd5: gadget.Md5(email),
		UserName: options.UserName,
		Password: password,
		IsAdmin:  true,
		Kind:     UserKindHuman,
	}
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", firstAdminLockKey).Error; err != nil {
			return errors.Wrap(err, "lock")
		}

		var exists bool
		if err := tx.Raw("SELECT EXISTS (SELECT 1 FROM users WHERE kind <> ?)", UserKindBot).Scan(&exists).Error; err != nil {
			return errors.Wrap(err, "check users")
		}
		if exists {
			return ErrUsersExist
		}

		return tx.Create(user).Error
	})
	if err != nil {
		return nil, err
	}
	return user, nil
}

func (db *users) Exists(ctx context.Context) (bool, error) {
	var exists bool
	err := db.WithContext(ctx).Raw("SELECT EXISTS (SELECT 1 FROM users WHERE kind <> ?)", UserKindBot).Scan(&exists).Error

	return exists, err
}

func (db *users) ClaimLegacyDefault(ctx context.Context, options CreateUserOptions) (*User, error) {
	password, err := hashPassword(options.Password)
	if err != nil {
		return nil, err
	}

	email := NormalizeEmail(options.Email)
	// The conditional update ensures only one of the concurrent sign-ups takes it over.
	result := db.WithContext(ctx).Model(&User{}).
		Where("email = ? AND COALESCE(password, '') = ''", LegacyDefaultUserEmail).
		Updates(map[string]interface{}{
			"email":     email,
			"email_md5": gadget.Md5(email),
			"user_name": options.UserName,
			"password":  password,
		})
	if result.Error != nil {
		if dbutil.IsUniqueViolation(result.Error, "idx_user_email") {
			return nil, ErrUserAlreadyExisted
		}
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, ErrUserNotFound
	}
	return db.GetByEmail(ctx, email)
}

// UpdateUserOptions are the options of updating a user.
type UpdateUserOptions struct {
	// UserName is the new display name of the user.
	UserName string
}

func (db *users) Update(ctx context.Context, id int64, options UpdateUserOptions) error {
	result := db.WithContext(ctx).Model(&User{}).Where("id = ?", id).Update("user_name", options.UserName)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrUserNotFound
	}
	return nil
}

func (db *users) SetAvatar(ctx context.Context, id int64, fileUID string) (*User, string, error) {
	var user User
	var previous string

	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrUserNotFound
			}

			return err
		}

		previous = user.AvatarFileUID
		if err := tx.Model(&user).Update("avatar_file_uid", fileUID).Error; err != nil {
			return err
		}
		user.AvatarFileUID = fileUID

		return nil
	})

	return &user, previous, err
}

func (db *users) UpdatePassword(ctx context.Context, id int64, password string) error {
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	return db.WithContext(ctx).Model(&User{}).Where("id = ?", id).Update("password", hash).Error
}

func (db *users) DeleteByID(ctx context.Context, id int64) error {
	return db.WithContext(ctx).Delete(&User{}, id).Error
}

func (db *users) TouchSignIn(ctx context.Context, id int64) error {
	return db.WithContext(ctx).Model(&User{}).Where("id = ?", id).UpdateColumn("last_sign_in_at", dbutil.Now()).Error
}

// UserStatus filters the user list by status.
type UserStatus string

const (
	UserStatusAll      UserStatus = ""
	UserStatusActive   UserStatus = "active"
	UserStatusDisabled UserStatus = "disabled"
	UserStatusAdmin    UserStatus = "admin"
)

// ListUsersOptions are the options of listing users.
type ListUsersOptions struct {
	// Pagination selects the page and number of accounts to return.
	dbutil.Pagination
	// Keyword matches the user name or email case-insensitively.
	Keyword string
	// Status filters for active, disabled, or administrator accounts. An empty value includes all accounts.
	Status UserStatus
	// Kind filters the account type, all if empty.
	Kind UserKind
	// OwnerID restricts the list to the bots of this member if not 0.
	OwnerID int64
}

func (db *users) List(ctx context.Context, opts ListUsersOptions) ([]*User, int64, error) {
	q := db.WithContext(ctx).Model(&User{})
	if k := strings.TrimSpace(opts.Keyword); k != "" {
		pattern := "%" + dbutil.EscapeLike(strings.ToLower(k)) + "%"
		q = q.Where("LOWER(user_name) LIKE ? OR email LIKE ?", pattern, pattern)
	}
	if opts.Kind != "" {
		q = q.Where("kind = ?", opts.Kind)
	}
	if opts.OwnerID != 0 {
		q = q.Where("owner_id = ?", opts.OwnerID)
	}
	switch opts.Status {
	case UserStatusActive:
		q = q.Where("disabled_at IS NULL")
	case UserStatusDisabled:
		q = q.Where("disabled_at IS NOT NULL")
	case UserStatusAdmin:
		q = q.Where("is_admin = ?", true)
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, errors.Wrap(err, "count")
	}
	limit, offset := opts.LimitOffset()
	var users []*User
	return users, total, q.Order("id DESC").Limit(limit).Offset(offset).Find(&users).Error
}

// UserStats are the user counts.
type UserStats struct {
	Total        int64
	Disabled     int64
	Admins       int64
	NewLast7Days int64
}

func (db *users) Stats(ctx context.Context) (*UserStats, error) {
	var stats UserStats
	count := func(dst *int64, where string, args ...interface{}) error {
		q := db.WithContext(ctx).Model(&User{}).Where("kind <> ?", UserKindBot)
		if where != "" {
			q = q.Where(where, args...)
		}
		return q.Count(dst).Error
	}
	if err := count(&stats.Total, ""); err != nil {
		return nil, errors.Wrap(err, "count total")
	}
	if err := count(&stats.Disabled, "disabled_at IS NOT NULL"); err != nil {
		return nil, errors.Wrap(err, "count disabled")
	}
	if err := count(&stats.Admins, "is_admin = ?", true); err != nil {
		return nil, errors.Wrap(err, "count admins")
	}
	if err := count(&stats.NewLast7Days, "created_at > ?", dbutil.Now().Add(-7*24*time.Hour)); err != nil {
		return nil, errors.Wrap(err, "count new")
	}
	return &stats, nil
}

func (db *users) Recent(ctx context.Context, limit int) ([]*User, error) {
	var users []*User
	return users, db.WithContext(ctx).Where("kind <> ?", UserKindBot).Order("id DESC").Limit(limit).Find(&users).Error
}

func (db *users) EnsureAdmin(ctx context.Context) error {
	return db.WithContext(ctx).Exec(`UPDATE users SET is_admin = TRUE
WHERE id = (SELECT MIN(id) FROM users WHERE deleted_at IS NULL AND disabled_at IS NULL AND kind <> ?)
  AND NOT EXISTS (SELECT 1 FROM users WHERE is_admin AND deleted_at IS NULL AND disabled_at IS NULL)`, UserKindBot).Error
}

var (
	ErrLastAdmin = errors.New("at least one enabled admin is required")
	ErrUserIsBot = errors.New("the user is a bot")
)

// lockAdmins locks all the admin rows, and returns ErrLastAdmin if no enabled admin would be left after target loses the admin or is disabled or deleted.
func lockAdmins(tx *gorm.DB, target int64) error {
	var admins []*User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("is_admin = ?", true).Find(&admins).Error; err != nil {
		return errors.Wrap(err, "lock admins")
	}
	targetIsAdmin := false
	for _, u := range admins {
		if u.ID == target {
			targetIsAdmin = true
		} else if !u.Disabled() {
			return nil
		}
	}
	if targetIsAdmin {
		return ErrLastAdmin
	}
	return nil
}

func (db *users) SetAdmin(ctx context.Context, id int64, isAdmin bool) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if !isAdmin {
			if err := lockAdmins(tx, id); err != nil {
				return err
			}
		} else {
			var kinds []UserKind
			if err := tx.Model(&User{}).Where("id = ?", id).Pluck("kind", &kinds).Error; err != nil {
				return errors.Wrap(err, "get kind")
			}
			if len(kinds) > 0 && kinds[0] == UserKindBot {
				return ErrUserIsBot
			}
		}
		return updateUser(tx, id, map[string]interface{}{"is_admin": isAdmin})
	})
}

func (db *users) SetDisabled(ctx context.Context, id int64, disabled bool) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if !disabled {
			return updateUser(tx, id, map[string]interface{}{"disabled_at": nil})
		}
		if err := lockAdmins(tx, id); err != nil {
			return err
		}
		if err := updateUser(tx, id, map[string]interface{}{"disabled_at": dbutil.Now()}); err != nil {
			return err
		}
		return tx.Where("user_id = ?", id).Delete(&UserSession{}).Error
	})
}

func updateUser(tx *gorm.DB, id int64, values map[string]interface{}) error {
	result := tx.Model(&User{}).Where("id = ?", id).Updates(values)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrUserNotFound
	}
	return nil
}

var ErrUserOwnsProjects = errors.New("user still owns projects")

func (db *users) Delete(ctx context.Context, id, transferTo int64) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockAdmins(tx, id); err != nil {
			return err
		}

		var owned []int64
		if err := tx.Model(&Project{}).Where("owner_user_id = ?", id).Pluck("id", &owned).Error; err != nil {
			return errors.Wrap(err, "list owned projects")
		}
		if len(owned) > 0 {
			if transferTo == 0 {
				return ErrUserOwnsProjects
			}
			if err := tx.Where("user_id = ? AND project_id IN ?", transferTo, owned).Delete(&ProjectMember{}).Error; err != nil {
				return errors.Wrap(err, "delete memberships of the new owner")
			}
			if err := tx.Model(&Project{}).Where("id IN ?", owned).Update("owner_user_id", transferTo).Error; err != nil {
				return errors.Wrap(err, "transfer projects")
			}
		}

		// Bots never own projects, so they go away with their owner.
		ids := []int64{id}
		var bots []int64
		if err := tx.Model(&User{}).Where("kind = ? AND owner_id = ?", UserKindBot, id).Pluck("id", &bots).Error; err != nil {
			return errors.Wrap(err, "list bots")
		}
		ids = append(ids, bots...)

		if err := tx.Where("user_id IN ?", ids).Delete(&ProjectMember{}).Error; err != nil {
			return errors.Wrap(err, "delete memberships")
		}
		if err := tx.Where("user_id IN ?", ids).Delete(&UserSession{}).Error; err != nil {
			return errors.Wrap(err, "delete sessions")
		}
		if err := tx.Where("user_id IN ?", ids).Delete(&AccessToken{}).Error; err != nil {
			return errors.Wrap(err, "delete access tokens")
		}
		if err := tx.Where("user_id IN ?", ids).Delete(&Setting{}).Error; err != nil {
			return errors.Wrap(err, "delete settings")
		}
		if err := tx.Where("user_id IN ?", ids).Delete(&Notification{}).Error; err != nil {
			return errors.Wrap(err, "delete notifications")
		}
		if err := tx.Where("user_id IN ?", ids).Delete(&UserIdentity{}).Error; err != nil {
			return errors.Wrap(err, "delete identities")
		}
		if len(bots) > 0 {
			if err := tx.Delete(&User{}, bots).Error; err != nil {
				return errors.Wrap(err, "delete bots")
			}
		}
		result := tx.Delete(&User{}, id)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrUserNotFound
		}
		return nil
	})
}
