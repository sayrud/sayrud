package db

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/dbutil"
)

func TestIdempotencyKeys(t *testing.T) {
	ctx := context.Background()
	gormDB := newTestDB(t, &IdempotencyKey{})
	store := NewIdempotencyKeysStore(gormDB)
	set := func(key string, column string, value interface{}) {
		t.Helper()
		require.NoError(t, gormDB.Model(&IdempotencyKey{}).Where("key = ?", key).Update(column, value).Error)
	}

	claim, err := store.Claim(ctx, 1, "k1", "hash-a")
	require.NoError(t, err)
	got, err := store.Get(ctx, 1, "k1")
	require.NoError(t, err)
	assert.Equal(t, IdempotencyKeyProcessing, got.Status)
	assert.Equal(t, "hash-a", got.RequestHash)
	assert.WithinDuration(t, dbutil.Now().Add(time.Minute), got.LockedUntil, 5*time.Second)
	assert.WithinDuration(t, dbutil.Now().Add(24*time.Hour), got.ExpiresAt, 5*time.Second)

	_, err = store.Claim(ctx, 1, "k1", "hash-a")
	require.ErrorIs(t, err, ErrIdempotencyKeyTaken, "a processing key is held")
	_, err = store.Claim(ctx, 2, "k1", "hash-b")
	require.NoError(t, err, "the keys of other users are separate")
	_, err = store.Get(ctx, 1, "k2")
	require.ErrorIs(t, err, ErrIdempotencyKeyNotFound)

	require.NoError(t, store.Complete(ctx, claim, IdempotentResponse{Status: 201, ContentType: "application/json", Body: []byte(`{"ok":true}`)}))
	got, err = store.Get(ctx, 1, "k1")
	require.NoError(t, err)
	assert.Equal(t, IdempotencyKeyCompleted, got.Status)
	assert.Equal(t, 201, got.ResponseStatus)
	assert.Equal(t, "application/json", got.ResponseContentType)
	assert.Equal(t, []byte(`{"ok":true}`), got.ResponseBody)
	assert.False(t, got.ResponseOmitted)

	set("k1", "locked_until", dbutil.Now().Add(-time.Second))
	_, err = store.Claim(ctx, 1, "k1", "hash-a")
	require.ErrorIs(t, err, ErrIdempotencyKeyTaken, "a completed key is never taken over before it expires")

	t.Run("lock expired", func(t *testing.T) {
		stale, err := store.Claim(ctx, 1, "k3", "hash-a")
		require.NoError(t, err)
		set("k3", "locked_until", dbutil.Now().Add(-time.Second))

		_, err = store.Claim(ctx, 1, "k3", "hash-b")
		require.ErrorIs(t, err, ErrIdempotencyKeyTaken, "only the same request takes over")
		current, err := store.Claim(ctx, 1, "k3", "hash-a")
		require.NoError(t, err)
		assert.True(t, current.LockedUntil.After(stale.LockedUntil))

		require.NoError(t, store.Complete(ctx, stale, IdempotentResponse{Status: 200}))
		require.NoError(t, store.Release(ctx, stale))
		got, err := store.Get(ctx, 1, "k3")
		require.NoError(t, err)
		assert.Equal(t, IdempotencyKeyProcessing, got.Status, "the stale claim neither completes nor releases the key")

		require.NoError(t, store.Release(ctx, current))
		_, err = store.Get(ctx, 1, "k3")
		require.ErrorIs(t, err, ErrIdempotencyKeyNotFound)
	})

	t.Run("omitted body", func(t *testing.T) {
		claim, err := store.Claim(ctx, 1, "k4", "hash-a")
		require.NoError(t, err)
		require.NoError(t, store.Complete(ctx, claim, IdempotentResponse{Status: 200, ContentType: "application/json", Body: []byte("ignored"), Omitted: true}))
		got, err := store.Get(ctx, 1, "k4")
		require.NoError(t, err)
		assert.True(t, got.ResponseOmitted)
		assert.Empty(t, got.ResponseBody)
	})

	t.Run("expired", func(t *testing.T) {
		claim, err := store.Claim(ctx, 1, "k5", "hash-a")
		require.NoError(t, err)
		require.NoError(t, store.Complete(ctx, claim, IdempotentResponse{Status: 200}))
		set("k5", "expires_at", dbutil.Now().Add(-time.Second))

		_, err = store.Get(ctx, 1, "k5")
		require.ErrorIs(t, err, ErrIdempotencyKeyNotFound, "an expired key is absent")
		_, err = store.Claim(ctx, 1, "k5", "hash-b")
		require.NoError(t, err, "an expired key is claimed again by any request")
		got, err := store.Get(ctx, 1, "k5")
		require.NoError(t, err)
		assert.Equal(t, IdempotencyKeyProcessing, got.Status)
		assert.Equal(t, "hash-b", got.RequestHash)
		assert.Zero(t, got.ResponseStatus)
	})

	t.Run("delete expired", func(t *testing.T) {
		require.NoError(t, gormDB.Where("1 = 1").Delete(&IdempotencyKey{}).Error)
		for _, key := range []string{"e1", "e2", "e3", "live"} {
			_, err := store.Claim(ctx, 9, key, "hash")
			require.NoError(t, err)
		}
		require.NoError(t, gormDB.Model(&IdempotencyKey{}).Where("key <> ?", "live").Update("expires_at", dbutil.Now().Add(-time.Minute)).Error)

		deleted, err := store.DeleteExpired(ctx, dbutil.Now(), 2)
		require.NoError(t, err)
		assert.Equal(t, int64(2), deleted, "a call deletes at most limit keys")
		deleted, err = store.DeleteExpired(ctx, dbutil.Now(), 2)
		require.NoError(t, err)
		assert.Equal(t, int64(1), deleted)
		deleted, err = store.DeleteExpired(ctx, dbutil.Now(), 2)
		require.NoError(t, err)
		assert.Zero(t, deleted)

		var left []string
		require.NoError(t, gormDB.Model(&IdempotencyKey{}).Pluck("key", &left).Error)
		assert.Equal(t, []string{"live"}, left)
	})
}
