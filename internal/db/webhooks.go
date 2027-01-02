package db

import (
	"context"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/thanhpk/randstr"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The reasons a webhook is disabled.
const (
	// WebhookDisabledManual means a manager paused the webhook.
	WebhookDisabledManual = "manual"
	// WebhookDisabledFailing means the deliveries kept failing and the webhook was disabled automatically.
	WebhookDisabledFailing = "failing"
)

// The triggers of the webhook deliveries.
const (
	WebhookTriggerAuto   = "auto"
	WebhookTriggerManual = "manual"
	WebhookTriggerTest   = "test"
)

// The results of the webhook deliveries.
const (
	WebhookDeliverySucceeded = "succeeded"
	WebhookDeliveryFailed    = "failed"
	// WebhookDeliverySkipped records the events pruned before they were delivered.
	WebhookDeliverySkipped = "skipped"
)

// MaxWebhooksPerProject is the most webhooks of a project.
const MaxWebhooksPerProject = 20

var (
	_ WebhooksStore = (*webhooks)(nil)

	// Webhooks is the default instance of the WebhooksStore.
	Webhooks WebhooksStore
)

// WebhooksStore is the persistent interface for the webhooks of the projects and their deliveries.
type WebhooksStore interface {
	// List returns the webhooks of the project in creation order.
	List(ctx context.Context, projectID int64) ([]*Webhook, error)
	// Count returns the number of the webhooks of the project.
	Count(ctx context.Context, projectID int64) (int64, error)
	// GetByUID returns the webhook of the project.
	// It returns ErrWebhookNotFound if there is no such webhook.
	GetByUID(ctx context.Context, projectID int64, uid string) (*Webhook, error)
	// GetByID returns the webhook with the given ID.
	// It returns ErrWebhookNotFound if there is no such webhook.
	GetByID(ctx context.Context, id int64) (*Webhook, error)
	// Create saves the webhook with a generated UID.
	Create(ctx context.Context, w *Webhook) error
	// Update changes the columns of the webhook.
	Update(ctx context.Context, id int64, columns map[string]interface{}) error
	// Delete deletes the webhook and its deliveries.
	Delete(ctx context.Context, id int64) error
	// Claim leases an enabled webhook due at now with undelivered events until lease, nil if there is none.
	// Concurrent claims skip the rows of each other, so a webhook is delivered by one worker at a time.
	Claim(ctx context.Context, now, lease time.Time) (*Webhook, error)
	// UpdateLeased changes the columns of the webhook while it is still leased until lockedUntil, and reports whether it is.
	UpdateLeased(ctx context.Context, id int64, lockedUntil time.Time, columns map[string]interface{}) (bool, error)

	// CreateDelivery saves the delivery.
	CreateDelivery(ctx context.Context, d *WebhookDelivery) error
	// ListDeliveries returns the deliveries of the webhook before the ID (0 for the newest) in reverse order.
	ListDeliveries(ctx context.Context, webhookID, before int64, limit int) ([]*WebhookDelivery, error)
	// GetDelivery returns the delivery of the webhook.
	// It returns ErrWebhookDeliveryNotFound if there is no such delivery.
	GetDelivery(ctx context.Context, webhookID, id int64) (*WebhookDelivery, error)
	// DeleteDeliveriesBefore deletes at most limit deliveries created before the time and returns the number deleted, concurrent calls skip the rows of each other.
	DeleteDeliveriesBefore(ctx context.Context, before time.Time, limit int) (int64, error)
}

func NewWebhooksStore(db *gorm.DB) WebhooksStore {
	return &webhooks{db}
}

// Webhook posts the events of a project to a URL in order, signed by its secret.
type Webhook struct {
	// ID identifies the webhook in delivery records.
	ID int64 `gorm:"primarykey"`
	// ProjectID identifies the project whose event stream feeds this webhook.
	ProjectID int64 `gorm:"not null;index"`
	// UID is the public identifier used to manage the webhook.
	UID string `gorm:"type:varchar(32);not null;uniqueIndex"`
	// Description is the optional note, at most 200 characters.
	Description string `gorm:"type:varchar(200);not null;default:''"`
	// URL is the destination for signed HTTP POST requests.
	URL string `gorm:"type:text;not null"`
	// EventTypes are the event types delivered, empty for all.
	EventTypes datatypes.JSONSlice[string] `gorm:"type:jsonb;not null"`
	// TableIDs are the tables delivered, empty for all.
	TableIDs datatypes.JSONSlice[int64] `gorm:"type:jsonb;not null"`
	// SecretSealed is the signing secret encrypted like the credentials.
	SecretSealed string `gorm:"type:text;not null"`
	// SecretPrefix is the visible part of the signing secret used to distinguish keys.
	SecretPrefix string `gorm:"type:varchar(16);not null"`
	// Lang is the language of the summaries, the interface language of the manager saving it.
	Lang string `gorm:"type:varchar(16);not null;default:''"`
	// Enabled allows automatic delivery of matching events.
	Enabled bool `gorm:"not null;default:true"`
	// DisabledReason is WebhookDisabledManual or WebhookDisabledFailing when not enabled.
	DisabledReason string `gorm:"type:varchar(16);not null;default:''"`
	// DisabledAt records when automatic delivery was disabled.
	DisabledAt *time.Time
	// CursorSeq is the last sequence number delivered or skipped.
	CursorSeq int64 `gorm:"not null;default:0"`
	// FailureCount counts consecutive failures to deliver the next event.
	FailureCount int `gorm:"not null;default:0"`
	// FailingSince marks the start of the current streak of delivery failures.
	FailingSince *time.Time
	// NextAttemptAt is when the next delivery is due.
	NextAttemptAt time.Time `gorm:"not null;index"`
	// LockedUntil is the expiry time of the current delivery worker's lease.
	LockedUntil time.Time `gorm:"not null"`
	// LastDeliveryAt records the most recent automatic delivery attempt.
	LastDeliveryAt *time.Time
	// LastStatusCode is the HTTP status of the last automatic delivery, or zero if no response arrived.
	LastStatusCode int `gorm:"not null;default:0"`
	// CreatedBy identifies the user who created the webhook.
	CreatedBy int64 `gorm:"not null;default:0"`
	// UpdatedBy identifies the user who last edited the webhook.
	UpdatedBy int64 `gorm:"not null;default:0"`
	// CreatedAt records when the webhook was registered.
	CreatedAt time.Time
	// UpdatedAt records when the webhook was last updated.
	UpdatedAt time.Time
}

// WebhookDelivery is an attempt to deliver an event, a retry or a test of a webhook.
type WebhookDelivery struct {
	// ID identifies this delivery attempt in the database.
	ID int64 `gorm:"primarykey;index:idx_webhook_deliveries_webhook,priority:2"`
	// WebhookID identifies the webhook that made the delivery attempt.
	WebhookID int64 `gorm:"not null;index:idx_webhook_deliveries_webhook,priority:1"`
	// ProjectID identifies the project that owns the webhook.
	ProjectID int64 `gorm:"not null"`
	// UID is sent as Sayrud-Delivery-Id.
	UID string `gorm:"type:varchar(36);not null"`
	// EventSeq is the project sequence number of the event, or zero for a test.
	EventSeq int64 `gorm:"not null;default:0"`
	// EventID identifies the event across delivery attempts.
	EventID string `gorm:"type:varchar(128);not null;default:''"`
	// EventType is the project event type, or ping for a test delivery.
	EventType string `gorm:"type:varchar(32);not null;default:''"`
	// Trigger distinguishes automatic attempts, manual retries, and test deliveries.
	Trigger string `gorm:"type:varchar(8);not null"`
	// Attempt is the number of the automatic attempt of the event, 0 for the others.
	Attempt int `gorm:"not null;default:0"`
	// Status indicates whether delivery succeeded, failed, or was skipped.
	Status string `gorm:"type:varchar(16);not null"`
	// StatusCode is the HTTP response status, or zero if no response arrived.
	StatusCode int `gorm:"not null;default:0"`
	// Error describes why the delivery failed or was skipped.
	Error string `gorm:"type:text;not null;default:''"`
	// DurationMS is the elapsed time of the delivery attempt in milliseconds.
	DurationMS int `gorm:"not null;default:0"`
	// ResponseBody is the first 4 KiB of the response.
	ResponseBody string `gorm:"type:text;not null;default:''"`
	// CreatedAt records when this delivery attempt was logged.
	CreatedAt time.Time `gorm:"not null;index"`
}

type webhooks struct {
	*gorm.DB
}

var (
	ErrWebhookNotFound         = errors.New("webhook does not exist")
	ErrWebhookDeliveryNotFound = errors.New("webhook delivery does not exist")
)

func (db *webhooks) List(ctx context.Context, projectID int64) ([]*Webhook, error) {
	var list []*Webhook
	if err := db.WithContext(ctx).Where("project_id = ?", projectID).Order("id ASC").Find(&list).Error; err != nil {
		return nil, errors.Wrap(err, "list")
	}
	return list, nil
}

func (db *webhooks) Count(ctx context.Context, projectID int64) (int64, error) {
	var n int64
	if err := db.WithContext(ctx).Model(&Webhook{}).Where("project_id = ?", projectID).Count(&n).Error; err != nil {
		return 0, errors.Wrap(err, "count")
	}
	return n, nil
}

func (db *webhooks) get(ctx context.Context, where string, args ...interface{}) (*Webhook, error) {
	var w Webhook
	if err := db.WithContext(ctx).Where(where, args...).First(&w).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrWebhookNotFound
		}
		return nil, errors.Wrap(err, "get")
	}
	return &w, nil
}

func (db *webhooks) GetByUID(ctx context.Context, projectID int64, uid string) (*Webhook, error) {
	return db.get(ctx, "project_id = ? AND uid = ?", projectID, uid)
}

func (db *webhooks) GetByID(ctx context.Context, id int64) (*Webhook, error) {
	return db.get(ctx, "id = ?", id)
}

func (db *webhooks) Create(ctx context.Context, w *Webhook) error {
	w.UID = "whk" + randstr.String(13)
	if w.EventTypes == nil {
		w.EventTypes = datatypes.JSONSlice[string]{}
	}
	if w.TableIDs == nil {
		w.TableIDs = datatypes.JSONSlice[int64]{}
	}
	if err := db.WithContext(ctx).Create(w).Error; err != nil {
		return errors.Wrap(err, "create")
	}
	return nil
}

func (db *webhooks) Update(ctx context.Context, id int64, columns map[string]interface{}) error {
	if err := db.WithContext(ctx).Model(&Webhook{}).Where("id = ?", id).Updates(columns).Error; err != nil {
		return errors.Wrap(err, "update")
	}
	return nil
}

func (db *webhooks) Delete(ctx context.Context, id int64) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("webhook_id = ?", id).Delete(&WebhookDelivery{}).Error; err != nil {
			return errors.Wrap(err, "delete deliveries")
		}
		if err := tx.Where("id = ?", id).Delete(&Webhook{}).Error; err != nil {
			return errors.Wrap(err, "delete")
		}
		return nil
	})
}

func (db *webhooks) Claim(ctx context.Context, now, lease time.Time) (*Webhook, error) {
	var claimed []*Webhook
	if err := db.WithContext(ctx).Raw(`
UPDATE webhooks SET locked_until = ? WHERE id = (
	SELECT w.id FROM webhooks w
	JOIN project_event_streams s ON s.project_id = w.project_id
	JOIN projects p ON p.id = w.project_id AND p.deleted_at IS NULL
	WHERE w.enabled AND w.next_attempt_at <= ? AND w.locked_until < ? AND w.cursor_seq < s.last_seq
	ORDER BY w.next_attempt_at, w.id LIMIT 1
	FOR UPDATE OF w SKIP LOCKED
) RETURNING *`, lease, now, now).Scan(&claimed).Error; err != nil {
		return nil, errors.Wrap(err, "claim")
	}
	if len(claimed) == 0 {
		return nil, nil
	}
	return claimed[0], nil
}

func (db *webhooks) UpdateLeased(ctx context.Context, id int64, lockedUntil time.Time, columns map[string]interface{}) (bool, error) {
	result := db.WithContext(ctx).Model(&Webhook{}).Where("id = ? AND locked_until = ?", id, lockedUntil).Updates(columns)
	if result.Error != nil {
		return false, errors.Wrap(result.Error, "update")
	}
	return result.RowsAffected > 0, nil
}

func (db *webhooks) CreateDelivery(ctx context.Context, d *WebhookDelivery) error {
	if err := db.WithContext(ctx).Create(d).Error; err != nil {
		return errors.Wrap(err, "create delivery")
	}
	return nil
}

func (db *webhooks) ListDeliveries(ctx context.Context, webhookID, before int64, limit int) ([]*WebhookDelivery, error) {
	q := db.WithContext(ctx).Omit("response_body").Where("webhook_id = ?", webhookID)
	if before > 0 {
		q = q.Where("id < ?", before)
	}
	var list []*WebhookDelivery
	if err := q.Order(clause.OrderByColumn{Column: clause.Column{Name: "id"}, Desc: true}).Limit(limit).Find(&list).Error; err != nil {
		return nil, errors.Wrap(err, "list deliveries")
	}
	return list, nil
}

func (db *webhooks) GetDelivery(ctx context.Context, webhookID, id int64) (*WebhookDelivery, error) {
	var d WebhookDelivery
	if err := db.WithContext(ctx).Where("webhook_id = ? AND id = ?", webhookID, id).First(&d).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrWebhookDeliveryNotFound
		}
		return nil, errors.Wrap(err, "get delivery")
	}
	return &d, nil
}

func (db *webhooks) DeleteDeliveriesBefore(ctx context.Context, before time.Time, limit int) (int64, error) {
	result := db.WithContext(ctx).Exec(
		"DELETE FROM webhook_deliveries WHERE id IN (SELECT id FROM webhook_deliveries WHERE created_at < ? LIMIT ? FOR UPDATE SKIP LOCKED)",
		before, limit,
	)
	if result.Error != nil {
		return 0, errors.Wrap(result.Error, "delete deliveries")
	}
	return result.RowsAffected, nil
}
