package db

import (
	"context"
	"time"

	"github.com/cockroachdb/errors"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/dbutil"
)

// IdempotencyKeyStatus is the state of the request of an idempotency key.
type IdempotencyKeyStatus string

const (
	IdempotencyKeyProcessing IdempotencyKeyStatus = "processing"
	IdempotencyKeyCompleted  IdempotencyKeyStatus = "completed"
)

const (
	// idempotencyKeyLock is how long a processing request holds its key before a retry may take it as crashed.
	idempotencyKeyLock = time.Minute
	// idempotencyKeyRetention is how long a key is kept from its first request.
	idempotencyKeyRetention = 24 * time.Hour
)

var _ IdempotencyKeysStore = (*idempotencyKeys)(nil)

// IdempotencyKeys is the default instance of the IdempotencyKeysStore.
var IdempotencyKeys IdempotencyKeysStore

// IdempotencyKeysStore is the persistent interface for the responses of the write requests keyed by the Idempotency-Key header of each user.
type IdempotencyKeysStore interface {
	// Claim marks the key of the user as processing the request of the hash, an expired key is taken as absent,
	// and a processing one whose lock has expired is taken over by the request of the same hash.
	// It returns ErrIdempotencyKeyTaken if the key is held by another request or has been completed.
	Claim(ctx context.Context, userID int64, key, requestHash string) (*IdempotencyClaim, error)
	// Get returns the key of the user.
	// It returns ErrIdempotencyKeyNotFound if there is no such key or it has expired.
	Get(ctx context.Context, userID int64, key string) (*IdempotencyKey, error)
	// Complete saves the response of the claim, it does nothing if the claim has been taken over.
	Complete(ctx context.Context, claim *IdempotencyClaim, resp IdempotentResponse) error
	// Release deletes the key of the claim so that the request can be retried, it does nothing if the claim has been taken over.
	Release(ctx context.Context, claim *IdempotencyClaim) error
	// DeleteExpired deletes at most limit keys expired before now and returns the number deleted, concurrent calls skip the rows of each other.
	DeleteExpired(ctx context.Context, now time.Time, limit int) (int64, error)
}

func NewIdempotencyKeysStore(db *gorm.DB) IdempotencyKeysStore {
	return &idempotencyKeys{db}
}

// IdempotencyKey is the request of an Idempotency-Key of a user and its response once completed.
type IdempotencyKey struct {
	// ID identifies this idempotency record in the database.
	ID int64 `gorm:"primarykey"`
	// UserID scopes the key to the user making the request.
	UserID int64 `gorm:"not null;uniqueIndex:idx_idempotency_keys_user_key"`
	// Key is the caller-supplied identifier shared by retries of the same request.
	Key string `gorm:"type:varchar(255);not null;uniqueIndex:idx_idempotency_keys_user_key"`
	// RequestHash is the hex-encoded SHA-256 digest of the request.
	RequestHash string `gorm:"type:varchar(64);not null"`
	// Status indicates whether the request is still processing or has completed.
	Status IdempotencyKeyStatus `gorm:"type:varchar(16);not null"`
	// ResponseStatus is the HTTP status code to replay for a completed request.
	ResponseStatus int `gorm:"not null;default:0"`
	// ResponseContentType is the Content-Type header to replay with the response.
	ResponseContentType string `gorm:"type:varchar(255);not null;default:''"`
	// ResponseBody holds the response bytes for replay unless ResponseOmitted is set.
	ResponseBody []byte
	// ResponseOmitted reports that the response body was too large to keep.
	ResponseOmitted bool `gorm:"not null;default:false"`
	// LockedUntil is when a processing request is taken as crashed.
	LockedUntil time.Time `gorm:"not null"`
	// ExpiresAt marks the end of the retention period for this key.
	ExpiresAt time.Time `gorm:"not null;index"`
	// CreatedAt records when the key was first claimed.
	CreatedAt time.Time
}

// IdempotencyClaim identifies a claim of a key, LockedUntil tells it apart from a later claim taking it over.
type IdempotencyClaim struct {
	UserID      int64
	Key         string
	LockedUntil time.Time
}

// IdempotentResponse is the response saved for replaying.
type IdempotentResponse struct {
	// Status is the HTTP status code of the original response.
	Status int
	// ContentType is the Content-Type header of the original response.
	ContentType string
	// Body holds the response bytes to return on a retry.
	Body []byte
	// Omitted reports that the body is too large to keep, Body is ignored.
	Omitted bool
}

type idempotencyKeys struct {
	*gorm.DB
}

var (
	ErrIdempotencyKeyNotFound = errors.New("idempotency key does not exist")
	ErrIdempotencyKeyTaken    = errors.New("idempotency key has been taken")
)

func (db *idempotencyKeys) Claim(ctx context.Context, userID int64, key, requestHash string) (*IdempotencyClaim, error) {
	now := dbutil.Now()
	claim := &IdempotencyClaim{UserID: userID, Key: key, LockedUntil: now.Add(idempotencyKeyLock)}
	// The conflicting row is locked before the condition is checked, so only one of the concurrent takeovers succeeds.
	result := db.WithContext(ctx).Exec(`
INSERT INTO idempotency_keys (user_id, key, request_hash, status, response_status, response_content_type, response_body, response_omitted, locked_until, expires_at, created_at)
VALUES (?, ?, ?, ?, 0, '', NULL, FALSE, ?, ?, ?)
ON CONFLICT (user_id, key) DO UPDATE SET
	request_hash = EXCLUDED.request_hash,
	status = EXCLUDED.status,
	response_status = 0,
	response_content_type = '',
	response_body = NULL,
	response_omitted = FALSE,
	locked_until = EXCLUDED.locked_until,
	expires_at = EXCLUDED.expires_at,
	created_at = EXCLUDED.created_at
WHERE idempotency_keys.expires_at <= ?
	OR (idempotency_keys.status = ? AND idempotency_keys.locked_until <= ? AND idempotency_keys.request_hash = EXCLUDED.request_hash)`,
		userID, key, requestHash, IdempotencyKeyProcessing, claim.LockedUntil, now.Add(idempotencyKeyRetention), now,
		now, IdempotencyKeyProcessing, now,
	)
	if result.Error != nil {
		return nil, errors.Wrap(result.Error, "upsert")
	}
	if result.RowsAffected == 0 {
		return nil, ErrIdempotencyKeyTaken
	}
	return claim, nil
}

func (db *idempotencyKeys) Get(ctx context.Context, userID int64, key string) (*IdempotencyKey, error) {
	var k IdempotencyKey
	if err := db.WithContext(ctx).Where("user_id = ? AND key = ? AND expires_at > ?", userID, key, dbutil.Now()).First(&k).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrIdempotencyKeyNotFound
		}
		return nil, errors.Wrap(err, "get")
	}
	return &k, nil
}

// whereClaim matches the row of the claim while it has not been taken over.
func (db *idempotencyKeys) whereClaim(ctx context.Context, claim *IdempotencyClaim) *gorm.DB {
	return db.WithContext(ctx).Model(&IdempotencyKey{}).
		Where("user_id = ? AND key = ? AND status = ? AND locked_until = ?", claim.UserID, claim.Key, IdempotencyKeyProcessing, claim.LockedUntil)
}

func (db *idempotencyKeys) Complete(ctx context.Context, claim *IdempotencyClaim, resp IdempotentResponse) error {
	body := resp.Body
	if resp.Omitted || body == nil {
		body = []byte{}
	}
	return db.whereClaim(ctx, claim).Updates(map[string]interface{}{
		"status":                IdempotencyKeyCompleted,
		"response_status":       resp.Status,
		"response_content_type": truncate(resp.ContentType, 255),
		"response_body":         body,
		"response_omitted":      resp.Omitted,
	}).Error
}

func (db *idempotencyKeys) Release(ctx context.Context, claim *IdempotencyClaim) error {
	return db.whereClaim(ctx, claim).Delete(&IdempotencyKey{}).Error
}

func (db *idempotencyKeys) DeleteExpired(ctx context.Context, now time.Time, limit int) (int64, error) {
	result := db.WithContext(ctx).Exec(
		"DELETE FROM idempotency_keys WHERE id IN (SELECT id FROM idempotency_keys WHERE expires_at <= ? LIMIT ? FOR UPDATE SKIP LOCKED)",
		now, limit,
	)
	if result.Error != nil {
		return 0, errors.Wrap(result.Error, "delete")
	}
	return result.RowsAffected, nil
}
