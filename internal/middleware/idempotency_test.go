// Copyright 2026 E99p1ant. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package middleware

import (
	stdcontext "context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/flamego/flamego"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thanhpk/randstr"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/wuhan005/sayrud/internal/context"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/form"
	"github.com/wuhan005/sayrud/internal/i18n"
)

func idempotencyTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	if os.Getenv("PGHOST") == "" {
		t.Skip("PGHOST is not set")
	}
	open := func(dsn string) (*gorm.DB, error) {
		return gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Discard})
	}
	admin, err := open("")
	require.NoError(t, err)
	schema := "test_" + strings.ToLower(randstr.String(10))
	require.NoError(t, admin.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() {
		_ = admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error
		if sqlDB, err := admin.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	gormDB, err := open("search_path=" + schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := gormDB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, gormDB.AutoMigrate(&db.IdempotencyKey{}))
	previous := db.IdempotencyKeys
	t.Cleanup(func() { db.IdempotencyKeys = previous })
	db.IdempotencyKeys = db.NewIdempotencyKeysStore(gormDB)
	return gormDB
}

type echoForm struct {
	// Value is the text echoed by the test handler on a successful request.
	Value string `json:"value"`
	// Status is the status to respond, 200 with the value if zero.
	Status int `json:"status"`
	// Size pads the response to the bytes.
	Size int `json:"size"`
}

// idempotencyFixture serves handlers behind Idempotency, requests choose the user ID by the X-Test-User header.
type idempotencyFixture struct {
	t        *testing.T
	db       *gorm.DB
	router   *flamego.Flame
	executed atomic.Int32
	started  chan struct{}
	release  chan struct{}
}

func newIdempotencyFixture(t *testing.T) *idempotencyFixture {
	f := &idempotencyFixture{t: t, db: idempotencyTestDB(t), started: make(chan struct{}, 1), release: make(chan struct{})}
	router := flamego.New()
	router.Use(flamego.Recovery(), i18n.Middleware(), context.Contexter(nil))
	router.Use(func(c flamego.Context) {
		id, _ := strconv.ParseInt(c.Request().Header.Get("X-Test-User"), 10, 64)
		c.Map(&db.User{Model: dbutil.Model{ID: id}})
	})
	echo := func(ctx context.Context, user *db.User, e echoForm) error {
		n := f.executed.Add(1)
		switch {
		case e.Status == http.StatusNoContent:
			return ctx.Status(http.StatusNoContent)
		case e.Status >= 400:
			return ctx.ApiError(e.Status, "common::invalid_body")
		}
		return ctx.ApiSuccess(map[string]interface{}{
			"value":   e.Value,
			"count":   n,
			"user":    user.ID,
			"padding": strings.Repeat("a", e.Size),
		})
	}
	router.Post("/echo/{id}", Idempotency, form.Bind(echoForm{}), echo)
	router.Put("/echo/{id}", Idempotency, form.Bind(echoForm{}), echo)
	router.Post("/slow", Idempotency, func(ctx context.Context) error {
		f.executed.Add(1)
		f.started <- struct{}{}
		<-f.release
		// The same as a statement running into a canceled context.
		if ctx.Request().Context().Err() != nil {
			return ctx.ApiServerError()
		}
		return ctx.ApiSuccess("done")
	})
	router.Post("/panic", Idempotency, func() {
		f.executed.Add(1)
		panic("boom")
	})
	f.router = router
	return f
}

// send requests as the user, an empty key sends no Idempotency-Key header.
func (f *idempotencyFixture) send(user int64, method, path, key, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Test-User", strconv.FormatInt(user, 10))
	if key != "" {
		request.Header.Set(IdempotencyKeyHeader, key)
	}
	response := httptest.NewRecorder()
	f.router.ServeHTTP(response, request)
	return response
}

func (f *idempotencyFixture) keys() int64 {
	var n int64
	require.NoError(f.t, f.db.Model(&db.IdempotencyKey{}).Count(&n).Error)
	return n
}

func TestIdempotencyReplay(t *testing.T) {
	f := newIdempotencyFixture(t)

	first := f.send(1, http.MethodPost, "/echo/a?x=1&y=2", "key-1", `{"value":"hello"}`)
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	assert.Empty(t, first.Header().Get(IdempotentReplayedHeader))
	assert.JSONEq(t, `{"msg":"success","data":{"value":"hello","count":1,"user":1,"padding":""}}`, first.Body.String(), "form.Bind reads the restored body")

	second := f.send(1, http.MethodPost, "/echo/a?y=2&x=1", "key-1", `{"value":"hello"}`)
	require.Equal(t, http.StatusOK, second.Code)
	assert.Equal(t, "true", second.Header().Get(IdempotentReplayedHeader))
	assert.Equal(t, first.Header().Get("Content-Type"), second.Header().Get("Content-Type"))
	assert.Equal(t, first.Body.String(), second.Body.String(), "the query is compared regardless of the order")
	assert.Equal(t, int32(1), f.executed.Load())

	t.Run("different body", func(t *testing.T) {
		response := f.send(1, http.MethodPost, "/echo/a?x=1&y=2", "key-1", `{"value":"other"}`)
		assert.Equal(t, http.StatusUnprocessableEntity, response.Code)
		response = f.send(1, http.MethodPost, "/echo/a?x=1&y=2", "key-1", `{"value": "hello"}`)
		assert.Equal(t, http.StatusUnprocessableEntity, response.Code, "the raw bytes are compared")
	})

	t.Run("different endpoint", func(t *testing.T) {
		assert.Equal(t, http.StatusUnprocessableEntity, f.send(1, http.MethodPost, "/echo/b?x=1&y=2", "key-1", `{"value":"hello"}`).Code)
		assert.Equal(t, http.StatusUnprocessableEntity, f.send(1, http.MethodPut, "/echo/a?x=1&y=2", "key-1", `{"value":"hello"}`).Code)
		assert.Equal(t, http.StatusUnprocessableEntity, f.send(1, http.MethodPost, "/echo/a", "key-1", `{"value":"hello"}`).Code)
	})

	t.Run("other users", func(t *testing.T) {
		response := f.send(2, http.MethodPost, "/echo/a?x=1&y=2", "key-1", `{"value":"hello"}`)
		require.Equal(t, http.StatusOK, response.Code)
		assert.Empty(t, response.Header().Get(IdempotentReplayedHeader))
		assert.Contains(t, response.Body.String(), `"user":2`)
	})
	assert.Equal(t, int32(2), f.executed.Load())

	t.Run("without the header", func(t *testing.T) {
		before := f.keys()
		for i := 0; i < 2; i++ {
			response := f.send(1, http.MethodPost, "/echo/a", "", `{"value":"plain"}`)
			require.Equal(t, http.StatusOK, response.Code)
			assert.Empty(t, response.Header().Get(IdempotentReplayedHeader))
		}
		assert.Equal(t, int32(4), f.executed.Load())
		assert.Equal(t, before, f.keys())
		assert.Equal(t, http.StatusBadRequest, f.send(1, http.MethodPost, "/echo/a", "", `{`).Code)
	})
}

func TestIdempotencyCachedStatuses(t *testing.T) {
	f := newIdempotencyFixture(t)
	for _, tc := range []struct {
		status int
		cached bool
	}{
		{http.StatusNoContent, true},
		{http.StatusBadRequest, true},
		{http.StatusNotFound, true},
		{http.StatusUnprocessableEntity, true},
		{http.StatusUnauthorized, false},
		{http.StatusForbidden, false},
		{http.StatusConflict, false},
		{http.StatusTooManyRequests, false},
		{http.StatusInternalServerError, false},
		{http.StatusServiceUnavailable, false},
	} {
		t.Run(strconv.Itoa(tc.status), func(t *testing.T) {
			key := "status-" + strconv.Itoa(tc.status)
			body := `{"status":` + strconv.Itoa(tc.status) + `}`
			before := f.executed.Load()
			first := f.send(1, http.MethodPost, "/echo/a", key, body)
			require.Equal(t, tc.status, first.Code)
			second := f.send(1, http.MethodPost, "/echo/a", key, body)
			require.Equal(t, tc.status, second.Code)
			if tc.cached {
				assert.Equal(t, before+1, f.executed.Load())
				assert.Equal(t, "true", second.Header().Get(IdempotentReplayedHeader))
				assert.Equal(t, first.Body.String(), second.Body.String())
				return
			}
			assert.Equal(t, before+2, f.executed.Load(), "the retry runs again")
			assert.Empty(t, second.Header().Get(IdempotentReplayedHeader))
			_, err := db.IdempotencyKeys.Get(stdcontext.Background(), 1, key)
			assert.ErrorIs(t, err, db.ErrIdempotencyKeyNotFound, "the key is released")
		})
	}

	t.Run("bad form", func(t *testing.T) {
		before := f.executed.Load()
		first := f.send(1, http.MethodPost, "/echo/a", "bad-form", `{`)
		require.Equal(t, http.StatusBadRequest, first.Code)
		second := f.send(1, http.MethodPost, "/echo/a", "bad-form", `{`)
		assert.Equal(t, "true", second.Header().Get(IdempotentReplayedHeader), "the binding errors are replayed too")
		assert.Equal(t, before, f.executed.Load())
	})

	t.Run("panic", func(t *testing.T) {
		require.Equal(t, http.StatusInternalServerError, f.send(1, http.MethodPost, "/panic", "panic", "").Code)
		require.Equal(t, http.StatusInternalServerError, f.send(1, http.MethodPost, "/panic", "panic", "").Code)
		_, err := db.IdempotencyKeys.Get(stdcontext.Background(), 1, "panic")
		assert.ErrorIs(t, err, db.ErrIdempotencyKeyNotFound)
	})

	t.Run("large response", func(t *testing.T) {
		body := `{"size":` + strconv.Itoa(idempotentResponseLimit) + `}`
		first := f.send(1, http.MethodPost, "/echo/a", "large", body)
		require.Equal(t, http.StatusOK, first.Code)
		assert.Greater(t, first.Body.Len(), idempotentResponseLimit, "the client still receives the whole response")

		before := f.executed.Load()
		second := f.send(1, http.MethodPost, "/echo/a", "large", body)
		require.Equal(t, http.StatusOK, second.Code)
		assert.Equal(t, before, f.executed.Load())
		assert.Equal(t, "true", second.Header().Get(IdempotentReplayedHeader))
		assert.Contains(t, second.Header().Get("Content-Type"), "application/json")
		var replayed map[string]interface{}
		require.NoError(t, json.Unmarshal(second.Body.Bytes(), &replayed))
		assert.NotContains(t, replayed, "data")
		assert.NotEmpty(t, replayed["msg"])
	})
}

func TestIdempotencyInProgress(t *testing.T) {
	f := newIdempotencyFixture(t)

	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- f.send(1, http.MethodPost, "/slow", "slow", "") }()
	<-f.started
	busy := f.send(1, http.MethodPost, "/slow", "slow", "")
	assert.Equal(t, http.StatusConflict, busy.Code)
	assert.Equal(t, "1", busy.Header().Get("Retry-After"))
	assert.Equal(t, http.StatusUnprocessableEntity, f.send(1, http.MethodPost, "/slow", "slow", "x").Code, "a different request is told the key is reused")
	close(f.release)
	first := <-done
	require.Equal(t, http.StatusOK, first.Code)

	replayed := f.send(1, http.MethodPost, "/slow", "slow", "")
	require.Equal(t, http.StatusOK, replayed.Code)
	assert.Equal(t, "true", replayed.Header().Get(IdempotentReplayedHeader))
	assert.Equal(t, int32(1), f.executed.Load())

	t.Run("lock expired", func(t *testing.T) {
		// A request crashed while processing.
		_, err := db.IdempotencyKeys.Claim(stdcontext.Background(), 1, "crashed", requestHash(httptest.NewRequest(http.MethodPost, "/echo/a", nil), []byte(`{"value":"v"}`)))
		require.NoError(t, err)
		assert.Equal(t, http.StatusConflict, f.send(1, http.MethodPost, "/echo/a", "crashed", `{"value":"v"}`).Code)

		require.NoError(t, f.db.Model(&db.IdempotencyKey{}).Where("key = ?", "crashed").Update("locked_until", dbutil.Now().Add(-time.Second)).Error)
		assert.Equal(t, http.StatusUnprocessableEntity, f.send(1, http.MethodPost, "/echo/a", "crashed", `{"value":"w"}`).Code)
		before := f.executed.Load()
		retried := f.send(1, http.MethodPost, "/echo/a", "crashed", `{"value":"v"}`)
		require.Equal(t, http.StatusOK, retried.Code)
		assert.Empty(t, retried.Header().Get(IdempotentReplayedHeader))
		assert.Equal(t, before+1, f.executed.Load())
		assert.Equal(t, "true", f.send(1, http.MethodPost, "/echo/a", "crashed", `{"value":"v"}`).Header().Get(IdempotentReplayedHeader))
	})

	t.Run("expired", func(t *testing.T) {
		require.Equal(t, http.StatusOK, f.send(1, http.MethodPost, "/echo/a", "old", `{"value":"v"}`).Code)
		require.NoError(t, f.db.Model(&db.IdempotencyKey{}).Where("key = ?", "old").Update("expires_at", dbutil.Now().Add(-time.Second)).Error)
		response := f.send(1, http.MethodPost, "/echo/a", "old", `{"value":"other"}`)
		require.Equal(t, http.StatusOK, response.Code, "an expired key is taken as absent")
		assert.Contains(t, response.Body.String(), `"value":"other"`)
	})
}

func TestIdempotencyConcurrentRequests(t *testing.T) {
	f := newIdempotencyFixture(t)
	const n = 8
	codes := make(chan int, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		go func() {
			<-start
			codes <- f.send(1, http.MethodPost, "/slow", "race", "").Code
		}()
	}
	close(start)
	<-f.started
	// The others are rejected while the first one is held.
	counts := map[int]int{}
	for i := 0; i < n-1; i++ {
		counts[<-codes]++
	}
	close(f.release)
	counts[<-codes]++
	assert.Equal(t, map[int]int{http.StatusOK: 1, http.StatusConflict: n - 1}, counts)
	assert.Equal(t, int32(1), f.executed.Load())
}

// disconnectedWriter is the response to a client that is gone.
type disconnectedWriter struct {
	*httptest.ResponseRecorder
}

func (disconnectedWriter) Write([]byte) (int, error) {
	return 0, errors.New("broken pipe")
}

func TestIdempotencyDisconnect(t *testing.T) {
	f := newIdempotencyFixture(t)
	ctx, disconnect := stdcontext.WithCancel(stdcontext.Background())
	defer disconnect()
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/slow", strings.NewReader("{}"))
	request.Header.Set("X-Test-User", "1")
	request.Header.Set(IdempotencyKeyHeader, "lost")
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.router.ServeHTTP(disconnectedWriter{httptest.NewRecorder()}, request)
	}()
	<-f.started
	disconnect()
	close(f.release)
	<-done

	retried := f.send(1, http.MethodPost, "/slow", "lost", "{}")
	require.Equal(t, http.StatusOK, retried.Code, retried.Body.String())
	assert.Equal(t, "true", retried.Header().Get(IdempotentReplayedHeader))
	assert.JSONEq(t, `{"msg":"success","data":"done"}`, retried.Body.String(), "the saved response is complete although the client got nothing")
	assert.Equal(t, int32(1), f.executed.Load())
}

func TestIdempotentWriteContext(t *testing.T) {
	type key struct{}
	request, disconnect := stdcontext.WithCancel(stdcontext.WithValue(stdcontext.Background(), key{}, "span"))
	defer disconnect()
	const timeout = 100 * time.Millisecond
	ctx, stop := idempotentWriteContext(request, timeout)
	defer stop()
	assert.Equal(t, "span", ctx.Value(key{}))
	time.Sleep(2 * timeout)
	assert.NoError(t, ctx.Err(), "a client that waits is not limited")
	disconnect()
	ends := func(ctx stdcontext.Context) time.Duration {
		begin := time.Now()
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
			t.Error("the write goes on without the client after its time is over")
		}
		return time.Since(begin)
	}
	ends(ctx)

	ctx, stop = idempotentWriteContext(request, timeout)
	defer stop()
	assert.Greater(t, ends(ctx), timeout/2, "the write goes on without the client until its time is over")

	ctx, stop = IdempotentWriteContext(request)
	stop()
	assert.ErrorIs(t, ctx.Err(), stdcontext.Canceled)

	idempotencyTestDB(t)
	claim, err := db.IdempotencyKeys.Claim(stdcontext.Background(), 1, "lock", "hash")
	require.NoError(t, err)
	assert.Greater(t, time.Until(claim.LockedUntil), idempotentWriteTimeout+5*time.Second, "the write ends before the lock of its key")
}

func TestIdempotencyRequestValidation(t *testing.T) {
	f := newIdempotencyFixture(t)
	for _, key := range []string{"has space", strings.Repeat("k", 256), "键", "tab\t"} {
		assert.Equal(t, http.StatusBadRequest, f.send(1, http.MethodPost, "/echo/a", key, `{}`).Code, key)
	}
	assert.Equal(t, http.StatusOK, f.send(1, http.MethodPost, "/echo/a", strings.Repeat("k", 255), `{}`).Code)
	assert.Equal(t, http.StatusOK, f.send(1, http.MethodPost, "/echo/a", "~!#$%&'*+-.^_`|", `{}`).Code)

	request := httptest.NewRequest(http.MethodPost, "/echo/a", strings.NewReader(`{}`))
	request.Header.Set("X-Test-User", "1")
	request.Header.Add(IdempotencyKeyHeader, "a")
	request.Header.Add(IdempotencyKeyHeader, "b")
	response := httptest.NewRecorder()
	f.router.ServeHTTP(response, request)
	assert.Equal(t, http.StatusBadRequest, response.Code, "only one key is accepted")

	request = httptest.NewRequest(http.MethodPost, "/echo/a", strings.NewReader(`{}`))
	request.Header.Set("X-Test-User", "1")
	request.Header[IdempotencyKeyHeader] = []string{""}
	response = httptest.NewRecorder()
	f.router.ServeHTTP(response, request)
	assert.Equal(t, http.StatusBadRequest, response.Code, "an empty key is not omitted")

	tooLarge := `{"value":"` + strings.Repeat("a", idempotentBodyLimit) + `"}`
	assert.Equal(t, http.StatusRequestEntityTooLarge, f.send(1, http.MethodPost, "/echo/a", "large-body", tooLarge).Code)
	assert.Equal(t, int64(2), f.keys(), "the rejected requests take no key")
}

func TestValidIdempotencyKey(t *testing.T) {
	assert.True(t, validIdempotencyKey("a"))
	assert.True(t, validIdempotencyKey("0b8f3c9e-1d2a-4c55-9a51-7c1f2b3e4d5f"))
	assert.False(t, validIdempotencyKey(""))
	assert.False(t, validIdempotencyKey("a b"))
	assert.False(t, validIdempotencyKey("a\x7f"))
	assert.False(t, validIdempotencyKey(strings.Repeat("a", 256)))
}

type sweepStore struct {
	db.IdempotencyKeysStore
	results []int64
	calls   int
	limits  []int
}

func (s *sweepStore) DeleteExpired(_ stdcontext.Context, _ time.Time, limit int) (int64, error) {
	s.limits = append(s.limits, limit)
	s.calls++
	if s.calls <= len(s.results) {
		return s.results[s.calls-1], nil
	}
	return idempotencySweepBatch, nil
}

func TestSweepIdempotencyKeys(t *testing.T) {
	ctx := stdcontext.Background()
	store := &sweepStore{results: []int64{idempotencySweepBatch, idempotencySweepBatch, 3}}
	sweepIdempotencyKeys(ctx, store)
	assert.Equal(t, 3, store.calls, "a round stops at the first batch that is not full")
	assert.Equal(t, []int{idempotencySweepBatch, idempotencySweepBatch, idempotencySweepBatch}, store.limits)

	store = &sweepStore{}
	sweepIdempotencyKeys(ctx, store)
	assert.Equal(t, idempotencySweepBatches, store.calls, "a round deletes at most the batches")

	canceled, cancel := stdcontext.WithCancel(ctx)
	cancel()
	store = &sweepStore{}
	SweepIdempotencyKeys(canceled, store)
	assert.Zero(t, store.calls, "nothing is deleted once the context is done")
}
