package db

import (
	"context"
	"time"

	"github.com/cockroachdb/errors"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/dbutil"
)

var _ CredentialUsesStore = (*credentialUses)(nil)

// CredentialUses is the default instance of the CredentialUsesStore.
var CredentialUses CredentialUsesStore

// CredentialUsesStore keeps who has used the credentials for what.
type CredentialUsesStore interface {
	// Create records a use before it happens, so that it leaves a trace however it ends.
	Create(ctx context.Context, use *CredentialUse) error
	// Finish records how the use ended: the status code, 0 without a response, and what went wrong.
	Finish(ctx context.Context, id int64, status int, message string, duration time.Duration) error
	// List returns at most limit uses of the credential whose ID is less than beforeID, the newest first; a non-positive beforeID starts from the newest.
	List(ctx context.Context, credentialID, beforeID int64, limit int) ([]*CredentialUse, error)
	// DeleteBefore deletes the uses before the time and returns their number.
	DeleteBefore(ctx context.Context, before time.Time) (int64, error)
}

func NewCredentialUsesStore(db *gorm.DB) CredentialUsesStore {
	return &credentialUses{db}
}

// CredentialUse is a request sent with a credential by a bot.
type CredentialUse struct {
	ID           int64 `gorm:"primarykey;index:idx_credential_uses_credential,priority:2"`
	ProjectID    int64 `gorm:"not null"`
	CredentialID int64 `gorm:"not null;index:idx_credential_uses_credential,priority:1"`
	// UserID is the bot, and TableUID and RecordUID are the task it is for.
	UserID    int64  `gorm:"not null"`
	TableUID  string `gorm:"not null"`
	RecordUID string `gorm:"not null"`
	Method    string `gorm:"type:varchar(16);not null"`
	// URL is the address without the values of the query.
	URL string `gorm:"type:text;not null"`
	// Status is the status code, 0 without a response; Error is what went wrong.
	Status     int       `gorm:"not null;default:0"`
	Error      string    `gorm:"type:text;not null;default:''"`
	DurationMs int64     `gorm:"not null;default:0"`
	CreatedAt  time.Time `gorm:"index"`
	// FinishedAt is NULL while the request is under way, or if the server stopped meanwhile.
	FinishedAt *time.Time
}

type credentialUses struct {
	*gorm.DB
}

func (db *credentialUses) Create(ctx context.Context, use *CredentialUse) error {
	use.CreatedAt = dbutil.Now()
	return errors.Wrap(db.WithContext(ctx).Create(use).Error, "create")
}

func (db *credentialUses) Finish(ctx context.Context, id int64, status int, message string, duration time.Duration) error {
	return errors.Wrap(db.WithContext(ctx).Model(&CredentialUse{}).Where("id = ?", id).Updates(map[string]interface{}{
		"status": status, "error": message, "duration_ms": duration.Milliseconds(), "finished_at": dbutil.Now(),
	}).Error, "update")
}

func (db *credentialUses) List(ctx context.Context, credentialID, beforeID int64, limit int) ([]*CredentialUse, error) {
	q := db.WithContext(ctx).Where("credential_id = ?", credentialID)
	if beforeID > 0 {
		q = q.Where("id < ?", beforeID)
	}
	var uses []*CredentialUse
	if err := q.Order("id DESC").Limit(limit).Find(&uses).Error; err != nil {
		return nil, errors.Wrap(err, "find")
	}
	return uses, nil
}

func (db *credentialUses) DeleteBefore(ctx context.Context, before time.Time) (int64, error) {
	result := db.WithContext(ctx).Where("created_at < ?", before).Delete(&CredentialUse{})
	return result.RowsAffected, errors.Wrap(result.Error, "delete")
}
