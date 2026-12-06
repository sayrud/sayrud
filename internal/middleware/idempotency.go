// Copyright 2026 E99p1ant. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package middleware

import (
	"bytes"
	stdcontext "context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/flamego/flamego"
	"github.com/sirupsen/logrus"

	"github.com/wuhan005/sayrud/internal/context"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
)

const (
	// IdempotencyKeyHeader is the request header of the key, the same one the workflow HTTP steps send.
	IdempotencyKeyHeader = "Idempotency-Key"
	// IdempotentReplayedHeader marks a replayed response.
	IdempotentReplayedHeader = "Idempotent-Replayed"
)

const (
	// idempotentBodyLimit bounds the request body read for the digest.
	idempotentBodyLimit = 10 << 20
	// idempotentResponseLimit bounds the response body kept for replaying, only the status is kept beyond it.
	idempotentResponseLimit = 1 << 20
	// idempotentClaimAttempts bounds the claims when the key is released or expires between claiming and reading it.
	idempotentClaimAttempts = 3
	// idempotentSaveTimeout bounds saving the response after the client may have gone.
	idempotentSaveTimeout = 5 * time.Second
)

// Idempotency replays the first response to the retries with the same Idempotency-Key header of the user, so they do not write again.
// It goes after the permission checks and the body limits, and before form.Bind; the requests without the header are untouched.
func Idempotency(ctx context.Context, user *db.User) error {
	r := ctx.Request().Request
	values := r.Header.Values(IdempotencyKeyHeader)
	if len(values) == 0 {
		return nil
	}
	if len(values) > 1 || !validIdempotencyKey(values[0]) {
		return ctx.ApiError(http.StatusBadRequest, "idempotency::invalid_key")
	}
	key := values[0]

	body, err := io.ReadAll(http.MaxBytesReader(ctx.ResponseWriter(), r.Body, idempotentBodyLimit))
	_ = r.Body.Close()
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return ctx.ApiError(http.StatusRequestEntityTooLarge, "idempotency::body_too_large")
		}
		return ctx.ApiError(http.StatusBadRequest, "common::invalid_body")
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	hash := requestHash(r, body)

	c := r.Context()
	var claim *db.IdempotencyClaim
	for attempt := 0; attempt < idempotentClaimAttempts && claim == nil; attempt++ {
		claim, err = db.IdempotencyKeys.Claim(c, user.ID, key, hash)
		if err == nil {
			break
		}
		if !errors.Is(err, db.ErrIdempotencyKeyTaken) {
			logrus.WithContext(c).WithError(err).Error("Failed to claim idempotency key")
			return ctx.ApiServerError()
		}
		existing, err := db.IdempotencyKeys.Get(c, user.ID, key)
		if errors.Is(err, db.ErrIdempotencyKeyNotFound) {
			continue
		}
		if err != nil {
			logrus.WithContext(c).WithError(err).Error("Failed to get idempotency key")
			return ctx.ApiServerError()
		}
		switch {
		case existing.RequestHash != hash:
			return ctx.ApiError(http.StatusUnprocessableEntity, "idempotency::key_reused")
		case existing.Status == db.IdempotencyKeyCompleted:
			return replay(ctx, existing)
		}
		break
	}
	if claim == nil {
		ctx.ResponseWriter().Header().Set("Retry-After", "1")
		return ctx.ApiError(http.StatusConflict, "idempotency::in_progress")
	}

	recorder := &responseRecorder{ResponseWriter: ctx.ResponseWriter()}
	ctx.UseResponseWriter(recorder)
	finished := false
	defer func() {
		// The handlers panicked, the key is released for the retries.
		if !finished {
			settle(c, claim, nil)
		}
	}()
	ctx.Next()
	finished = true

	status := ctx.ResponseWriter().Status()
	if !cacheable(status) {
		settle(c, claim, nil)
		return nil
	}
	settle(c, claim, &db.IdempotentResponse{
		Status:      status,
		ContentType: ctx.ResponseWriter().Header().Get("Content-Type"),
		Body:        recorder.body.Bytes(),
		Omitted:     recorder.omitted,
	})
	return nil
}

// validIdempotencyKey reports whether the key is 1–255 visible ASCII characters.
func validIdempotencyKey(key string) bool {
	if key == "" || len(key) > 255 {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return false
		}
	}
	return true
}

// requestHash returns the hex-encoded SHA-256 of the method, the path, the sorted query and the body, the first three are length-prefixed.
func requestHash(r *http.Request, body []byte) string {
	h := sha256.New()
	for _, part := range []string{r.Method, r.URL.Path, r.URL.Query().Encode()} {
		_, _ = fmt.Fprintf(h, "%d:%s", len(part), part)
	}
	_, _ = h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

// cacheable reports whether a response of the status is replayed: the successes and the client errors except the ones a retry may pass.
func cacheable(status int) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusConflict, http.StatusTooManyRequests:
		return false
	}
	return status >= 200 && status < 300 || status >= 400 && status < 500
}

// replay responds the saved response of the key.
func replay(ctx context.Context, k *db.IdempotencyKey) error {
	w := ctx.ResponseWriter()
	w.Header().Set(IdempotentReplayedHeader, "true")
	if k.ResponseOmitted {
		return ctx.ApiError(k.ResponseStatus, "idempotency::response_omitted")
	}
	if k.ResponseContentType != "" {
		w.Header().Set("Content-Type", k.ResponseContentType)
	}
	w.WriteHeader(k.ResponseStatus)
	if len(k.ResponseBody) > 0 {
		if _, err := w.Write(k.ResponseBody); err != nil {
			logrus.WithContext(ctx.Request().Context()).WithError(err).Warn("Failed to write replayed response")
		}
	}
	return nil
}

// settle saves the response of the claim, or releases the key if resp is nil; it outlives the request since the response may have been sent.
func settle(c stdcontext.Context, claim *db.IdempotencyClaim, resp *db.IdempotentResponse) {
	c, cancel := stdcontext.WithTimeout(stdcontext.WithoutCancel(c), idempotentSaveTimeout)
	defer cancel()
	if resp == nil {
		if err := db.IdempotencyKeys.Release(c, claim); err != nil {
			logrus.WithContext(c).WithError(err).Error("Failed to release idempotency key")
		}
		return
	}
	if err := db.IdempotencyKeys.Complete(c, claim, *resp); err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to save idempotent response")
	}
}

// responseRecorder writes through to the client and keeps a copy of the body up to idempotentResponseLimit.
type responseRecorder struct {
	flamego.ResponseWriter
	body    bytes.Buffer
	omitted bool
}

func (w *responseRecorder) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	if !w.omitted {
		if w.body.Len()+n > idempotentResponseLimit {
			w.omitted = true
			w.body = bytes.Buffer{}
		} else {
			w.body.Write(b[:n])
		}
	}
	return n, err
}

const (
	idempotencySweepInterval = 10 * time.Minute
	idempotencySweepBatch    = 1000
	// idempotencySweepBatches bounds the batches of a round, the rest waits for the next round.
	idempotencySweepBatches = 50
)

// SweepIdempotencyKeys deletes the expired idempotency keys every 10 minutes until ctx is done, every server instance may run it.
func SweepIdempotencyKeys(ctx stdcontext.Context, store db.IdempotencyKeysStore) {
	ticker := time.NewTicker(idempotencySweepInterval)
	defer ticker.Stop()
	for {
		sweepIdempotencyKeys(ctx, store)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// sweepIdempotencyKeys deletes the expired keys batch by batch until a batch is not full.
func sweepIdempotencyKeys(ctx stdcontext.Context, store db.IdempotencyKeysStore) {
	for i := 0; i < idempotencySweepBatches && ctx.Err() == nil; i++ {
		deleted, err := store.DeleteExpired(ctx, dbutil.Now(), idempotencySweepBatch)
		if err != nil {
			if ctx.Err() == nil {
				logrus.WithContext(ctx).WithError(err).Error("Failed to delete expired idempotency keys")
			}
			return
		}
		if deleted < idempotencySweepBatch {
			return
		}
	}
}
