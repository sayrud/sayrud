package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thanhpk/randstr"
	"gorm.io/datatypes"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/wuhan005/sayrud/internal/conf"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/sso"
)

func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	if os.Getenv("PGHOST") == "" {
		t.Skip("PGHOST is not set")
	}
	admin, err := gorm.Open(postgres.New(postgres.Config{DSN: "", PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	schema := "test_" + strings.ToLower(randstr.Hex(12))
	require.NoError(t, admin.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() {
		_ = admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error
		sqlDB, _ := admin.DB()
		_ = sqlDB.Close()
	})
	gormDB, err := gorm.Open(postgres.New(postgres.Config{DSN: "search_path=" + schema, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	t.Cleanup(func() {
		sqlDB, _ := gormDB.DB()
		_ = sqlDB.Close()
	})
	require.NoError(t, gormDB.AutoMigrate(&db.User{}, &db.Project{}, &db.SLTable{}, &db.SLField{}, &db.SLRecordComment{}, &db.Setting{},
		&db.ProjectEventStream{}, &db.ProjectEvent{}, &db.Webhook{}, &db.WebhookDelivery{}))
	previous := conf.Auth.SecretKey
	t.Cleanup(func() { conf.Auth.SecretKey = previous })
	conf.Auth.SecretKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	return gormDB
}

// receiver records the deliveries and responds the status set.
type receiver struct {
	*httptest.Server
	mu       sync.Mutex
	requests []*receivedRequest
	status   atomic.Int64
	delay    atomic.Int64
	body     atomic.Value
}

type receivedRequest struct {
	header http.Header
	body   []byte
}

func newReceiver(t *testing.T) *receiver {
	r := &receiver{}
	r.status.Store(http.StatusOK)
	r.body.Store("ok")
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.requests = append(r.requests, &receivedRequest{header: req.Header.Clone(), body: body})
		r.mu.Unlock()
		if d := time.Duration(r.delay.Load()); d > 0 {
			time.Sleep(d)
		}
		status := int(r.status.Load())
		if status >= 300 && status < 400 {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, r.body.Load().(string))
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) received() []*receivedRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*receivedRequest(nil), r.requests...)
}

type fixture struct {
	t          *testing.T
	db         *gorm.DB
	project    *db.Project
	dispatcher *Dispatcher
	clock      time.Time
	receiver   *receiver
}

func newFixture(t *testing.T) *fixture {
	gormDB := newTestDB(t)
	project := &db.Project{UID: "prj" + randstr.Hex(5), Name: "Test", OwnerUserID: 1}
	require.NoError(t, gormDB.Create(project).Error)
	f := &fixture{t: t, db: gormDB, project: project, clock: time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC), receiver: newReceiver(t)}
	f.dispatcher = f.newDispatcher()
	return f
}

func (f *fixture) newDispatcher() *Dispatcher {
	d := NewDispatcher(f.db, nil, 1)
	d.Now = func() time.Time { return f.clock }
	d.Jitter = func() float64 { return 0 }
	d.Sender.Allowlist = func(context.Context) []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")} }
	return d
}

func (f *fixture) append(events ...*db.ProjectEvent) {
	f.t.Helper()
	for _, e := range events {
		if e.ActorKind == "" {
			e.ActorKind = db.EventActorSystem
		}
		if e.Type == "" {
			e.Type = db.EventRecordDeleted
		}
	}
	_, err := db.NewProjectEventsStore(f.db).Append(context.Background(), f.project.ID, events)
	require.NoError(f.t, err)
}

func (f *fixture) webhook(mutate ...func(w *db.Webhook)) (*db.Webhook, string) {
	f.t.Helper()
	secret := "whsec_" + randstr.String(32)
	sealed, err := sso.Seal([]byte(secret))
	require.NoError(f.t, err)
	w := &db.Webhook{
		ProjectID:     f.project.ID,
		URL:           f.receiver.URL + "/hook",
		SecretSealed:  sealed,
		SecretPrefix:  secret[:10],
		Lang:          "en",
		Enabled:       true,
		NextAttemptAt: f.clock,
		LockedUntil:   released,
	}
	for _, m := range mutate {
		m(w)
	}
	require.NoError(f.t, db.NewWebhooksStore(f.db).Create(context.Background(), w))
	return w, secret
}

func (f *fixture) reload(w *db.Webhook) *db.Webhook {
	f.t.Helper()
	latest, err := db.NewWebhooksStore(f.db).GetByID(context.Background(), w.ID)
	require.NoError(f.t, err)
	return latest
}

func (f *fixture) deliveries(w *db.Webhook) []*db.WebhookDelivery {
	f.t.Helper()
	list, err := db.NewWebhooksStore(f.db).ListDeliveries(context.Background(), w.ID, 0, 1000)
	require.NoError(f.t, err)
	return list
}

func (f *fixture) runOnce(d *Dispatcher) bool {
	f.t.Helper()
	worked, err := d.RunOnce(context.Background())
	require.NoError(f.t, err)
	return worked
}

func TestSignature(t *testing.T) {
	now := time.Unix(1_765_000_000, 0)
	body := []byte(`{"id":"evt_1"}`)
	header := Sign("whsec_secret", now, body)
	assert.True(t, strings.HasPrefix(header, "t=1765000000,v1="))
	assert.True(t, Verify("whsec_secret", body, header, now, SignatureTolerance))
	assert.True(t, Verify("whsec_secret", body, "v1=bad,"+header, now.Add(4*time.Minute), SignatureTolerance), "any v1 signature may match")
	assert.False(t, Verify("whsec_other", body, header, now, SignatureTolerance))
	assert.False(t, Verify("whsec_secret", []byte(`{"id":"evt_2"}`), header, now, SignatureTolerance))
	assert.False(t, Verify("whsec_secret", body, header, now.Add(6*time.Minute), SignatureTolerance), "an old signature is rejected")
}

func TestRetryDelay(t *testing.T) {
	assert.Equal(t, 10*time.Second, RetryDelay(1, 0))
	assert.Equal(t, 11*time.Second, RetryDelay(1, 1))
	assert.Equal(t, 9*time.Second, RetryDelay(1, -1))
	assert.Equal(t, 24*time.Hour, RetryDelay(12, 0))
	assert.Equal(t, 24*time.Hour, RetryDelay(50, 0))
	assert.Equal(t, 13, MaxFailures)
	var total time.Duration
	for _, d := range RetrySchedule {
		total += d
	}
	assert.Equal(t, 75*time.Hour+51*time.Minute+10*time.Second, total)
}

func TestValidateURL(t *testing.T) {
	for _, u := range []string{"https://example.com/hook", "http://127.0.0.1:8080/x?y=1"} {
		assert.NoError(t, ValidateURL(u), u)
	}
	for _, u := range []string{"", "ftp://example.com", "https://user:pass@example.com", "https:///path", "https://example.com/#frag", "mailto:a@b.c", "https://example.com/" + strings.Repeat("a", MaxURLLength)} {
		assert.Error(t, ValidateURL(u), u)
	}
}

func TestDeliverInOrder(t *testing.T) {
	f := newFixture(t)
	w, secret := f.webhook()
	f.append(&db.ProjectEvent{Type: db.EventRecordCreated, TableUID: "tblA", RecordUID: "recA"}, &db.ProjectEvent{Type: db.EventRecordDeleted, TableUID: "tblA", RecordUID: "recA"})

	assert.True(t, f.runOnce(f.dispatcher))
	assert.False(t, f.runOnce(f.dispatcher), "nothing is pending")
	got := f.receiver.received()
	require.Len(t, got, 2)
	for i, r := range got {
		var event map[string]interface{}
		require.NoError(t, json.Unmarshal(r.body, &event))
		id := fmt.Sprintf("evt_%s_%d", f.project.UID, i+1)
		assert.Equal(t, id, event["id"])
		assert.Equal(t, id, r.header.Get(HeaderEventID))
		assert.Equal(t, event["type"], r.header.Get(HeaderEventType))
		assert.Equal(t, "application/json", r.header.Get("Content-Type"))
		assert.Equal(t, UserAgent, r.header.Get("User-Agent"))
		assert.NotEmpty(t, r.header.Get(HeaderDeliveryID))
		assert.True(t, Verify(secret, r.body, r.header.Get(HeaderSignature), f.clock, SignatureTolerance), "the receiver verifies the signature")
	}
	assert.Equal(t, "Deleted the record", func() string {
		var event map[string]interface{}
		_ = json.Unmarshal(got[1].body, &event)
		return event["summary"].(string)
	}(), "the summary uses the language of the webhook")

	latest := f.reload(w)
	assert.Equal(t, int64(2), latest.CursorSeq)
	assert.Equal(t, http.StatusOK, latest.LastStatusCode)
	assert.Equal(t, released, latest.LockedUntil.UTC(), "the lease is released")
	deliveries := f.deliveries(w)
	require.Len(t, deliveries, 2)
	assert.Equal(t, db.WebhookDeliverySucceeded, deliveries[0].Status)
	assert.Equal(t, 1, deliveries[0].Attempt)
	assert.Equal(t, db.WebhookTriggerAuto, deliveries[0].Trigger)
}

func TestDeliverFilters(t *testing.T) {
	f := newFixture(t)
	w, _ := f.webhook(func(w *db.Webhook) {
		w.EventTypes = datatypes.JSONSlice[string]{db.EventRecordDeleted}
		w.TableIDs = datatypes.JSONSlice[int64]{7}
	})
	f.append(
		&db.ProjectEvent{Type: db.EventRecordCreated, TableID: 7},
		&db.ProjectEvent{Type: db.EventRecordDeleted, TableID: 8},
		&db.ProjectEvent{Type: db.EventRecordDeleted, TableID: 7},
		&db.ProjectEvent{Type: db.EventRecordCreated, TableID: 7},
	)
	f.runOnce(f.dispatcher)
	got := f.receiver.received()
	require.Len(t, got, 1)
	assert.Equal(t, fmt.Sprintf("evt_%s_3", f.project.UID), got[0].header.Get(HeaderEventID))
	assert.Equal(t, int64(4), f.reload(w).CursorSeq, "the cursor passes the events that do not match")
}

func TestDeliverEventsOfOneBot(t *testing.T) {
	f := newFixture(t)
	w, _ := f.webhook(func(w *db.Webhook) { w.BotID = 4 })
	f.append(
		&db.ProjectEvent{Type: db.EventRecordCreated, Addressed: datatypes.JSONSlice[int64]{5}, Data: datatypes.JSON(`{"agents":[5]}`)},
		&db.ProjectEvent{Type: db.EventCommentCreated, Addressed: datatypes.JSONSlice[int64]{5}, Data: datatypes.JSON(`{"agents":[5,4]}`)},
	)
	f.runOnce(f.dispatcher)
	got := f.receiver.received()
	require.Len(t, got, 1)
	assert.Equal(t, fmt.Sprintf("evt_%s_2", f.project.UID), got[0].header.Get(HeaderEventID))
	assert.Equal(t, int64(2), f.reload(w).CursorSeq)
}

func TestRetryScheduleAndDisable(t *testing.T) {
	f := newFixture(t)
	w, _ := f.webhook()
	f.append(&db.ProjectEvent{}, &db.ProjectEvent{})
	f.receiver.status.Store(http.StatusInternalServerError)

	failingSince := f.clock
	for n := 1; n <= MaxFailures; n++ {
		require.True(t, f.runOnce(f.dispatcher), "attempt %d", n)
		latest := f.reload(w)
		assert.Equal(t, n, latest.FailureCount)
		assert.Equal(t, int64(0), latest.CursorSeq, "the cursor waits for the failing event")
		require.NotNil(t, latest.FailingSince)
		assert.True(t, latest.FailingSince.Equal(failingSince))
		if n == MaxFailures {
			assert.False(t, latest.Enabled)
			assert.Equal(t, db.WebhookDisabledFailing, latest.DisabledReason)
			break
		}
		delay := RetrySchedule[n-1]
		assert.True(t, latest.NextAttemptAt.Equal(f.clock.Add(delay)), "attempt %d waits %s", n, delay)
		f.clock = f.clock.Add(delay - time.Second)
		assert.False(t, f.runOnce(f.dispatcher), "not due before the wait")
		f.clock = f.clock.Add(time.Second)
	}
	assert.Len(t, f.receiver.received(), MaxFailures, "only the first event is retried")
	f.clock = f.clock.Add(48 * time.Hour)
	assert.False(t, f.runOnce(f.dispatcher), "a disabled webhook is not delivered")
	deliveries := f.deliveries(w)
	require.Len(t, deliveries, MaxFailures)
	assert.Equal(t, MaxFailures, deliveries[0].Attempt)
	assert.Equal(t, http.StatusInternalServerError, deliveries[0].StatusCode)
	var retried *db.WebhookDelivery
	full, err := db.NewWebhooksStore(f.db).GetDelivery(context.Background(), w.ID, deliveries[0].ID)
	require.NoError(t, err)
	assert.Equal(t, "ok", full.ResponseBody, "the list omits the bodies")

	// A manual retry sends a new delivery without moving the cursor.
	f.receiver.status.Store(http.StatusOK)
	retried, err = f.dispatcher.Redeliver(context.Background(), w, f.project, deliveries[0])
	require.NoError(t, err)
	assert.Equal(t, db.WebhookTriggerManual, retried.Trigger)
	assert.Equal(t, db.WebhookDeliverySucceeded, retried.Status)
	assert.Equal(t, 0, retried.Attempt)
	assert.Len(t, f.deliveries(w), MaxFailures+1)
	assert.Equal(t, int64(0), f.reload(w).CursorSeq)
	assert.Equal(t, MaxFailures, f.reload(w).FailureCount)

	// Resuming delivers the pending events.
	require.NoError(t, db.NewWebhooksStore(f.db).Update(context.Background(), w.ID, map[string]interface{}{
		"enabled": true, "disabled_reason": "", "failure_count": 0, "failing_since": nil, "next_attempt_at": f.clock,
	}))
	assert.True(t, f.runOnce(f.dispatcher))
	latest := f.reload(w)
	assert.Equal(t, int64(2), latest.CursorSeq)
	assert.Zero(t, latest.FailureCount)
	assert.Nil(t, latest.FailingSince)
}

func TestDeliveryFailures(t *testing.T) {
	t.Run("blocked address", func(t *testing.T) {
		f := newFixture(t)
		f.dispatcher.Sender.Allowlist = func(context.Context) []netip.Prefix { return nil }
		w, _ := f.webhook()
		f.append(&db.ProjectEvent{})
		f.runOnce(f.dispatcher)
		assert.Empty(t, f.receiver.received(), "a private address is never connected")
		deliveries := f.deliveries(w)
		require.Len(t, deliveries, 1)
		assert.Equal(t, db.WebhookDeliveryFailed, deliveries[0].Status)
		assert.Contains(t, deliveries[0].Error, "not public")
		assert.Equal(t, 1, f.reload(w).FailureCount)
	})
	t.Run("redirect", func(t *testing.T) {
		f := newFixture(t)
		f.receiver.status.Store(http.StatusFound)
		w, _ := f.webhook()
		f.append(&db.ProjectEvent{})
		f.runOnce(f.dispatcher)
		assert.Len(t, f.receiver.received(), 1, "the redirect is not followed")
		deliveries := f.deliveries(w)
		require.Len(t, deliveries, 1)
		assert.Equal(t, http.StatusFound, deliveries[0].StatusCode)
		assert.Equal(t, "redirects are not followed", deliveries[0].Error)
	})
	t.Run("timeout", func(t *testing.T) {
		f := newFixture(t)
		f.dispatcher.Sender.Timeout = 200 * time.Millisecond
		f.receiver.delay.Store(int64(time.Second))
		w, _ := f.webhook()
		f.append(&db.ProjectEvent{})
		f.runOnce(f.dispatcher)
		deliveries := f.deliveries(w)
		require.Len(t, deliveries, 1)
		assert.Contains(t, deliveries[0].Error, "timed out")
		assert.Zero(t, deliveries[0].StatusCode)
	})
	t.Run("large response", func(t *testing.T) {
		f := newFixture(t)
		f.receiver.status.Store(http.StatusBadRequest)
		f.receiver.body.Store(strings.Repeat("x", 10000))
		w, _ := f.webhook()
		f.append(&db.ProjectEvent{})
		f.runOnce(f.dispatcher)
		delivery, err := db.NewWebhooksStore(f.db).GetDelivery(context.Background(), w.ID, f.deliveries(w)[0].ID)
		require.NoError(t, err)
		assert.Len(t, delivery.ResponseBody, maxResponseBody)
	})
}

func TestPingAndSkipped(t *testing.T) {
	f := newFixture(t)
	w, secret := f.webhook()
	delivery, err := f.dispatcher.Ping(context.Background(), w, f.project)
	require.NoError(t, err)
	assert.Equal(t, db.WebhookTriggerTest, delivery.Trigger)
	assert.Equal(t, "ping", delivery.EventType)
	got := f.receiver.received()
	require.Len(t, got, 1)
	assert.True(t, Verify(secret, got[0].body, got[0].header.Get(HeaderSignature), f.clock, SignatureTolerance))

	// The events pruned before they were delivered are skipped and recorded.
	f.append(&db.ProjectEvent{}, &db.ProjectEvent{}, &db.ProjectEvent{})
	require.NoError(t, f.db.Model(&db.ProjectEvent{}).Where("seq <= 2").Update("created_at", time.Now().Add(-48*time.Hour)).Error)
	_, err = db.NewProjectEventsStore(f.db).Prune(context.Background(), f.project.ID, time.Now().Add(-24*time.Hour), 10)
	require.NoError(t, err)
	f.runOnce(f.dispatcher)
	deliveries := f.deliveries(w)
	require.Len(t, deliveries, 3)
	assert.Equal(t, db.WebhookDeliverySucceeded, deliveries[0].Status)
	assert.Equal(t, int64(3), deliveries[0].EventSeq)
	assert.Equal(t, db.WebhookDeliverySkipped, deliveries[1].Status)
	assert.Contains(t, deliveries[1].Error, "1 to 2")
	assert.Equal(t, int64(3), f.reload(w).CursorSeq)

	_, err = f.dispatcher.Redeliver(context.Background(), w, f.project, &db.WebhookDelivery{EventSeq: 1})
	assert.ErrorIs(t, err, ErrEventExpired)
}

func TestConcurrentDispatchers(t *testing.T) {
	f := newFixture(t)
	webhooks := []*db.Webhook{}
	for range 3 {
		w, _ := f.webhook()
		webhooks = append(webhooks, w)
	}
	events := make([]*db.ProjectEvent, 40)
	for i := range events {
		events[i] = &db.ProjectEvent{}
	}
	f.append(events...)

	dispatchers := []*Dispatcher{f.newDispatcher(), f.newDispatcher(), f.newDispatcher()}
	var wg sync.WaitGroup
	for _, d := range dispatchers {
		wg.Go(func() {
			for idle := 0; idle < 3; {
				worked, err := d.RunOnce(context.Background())
				assert.NoError(t, err)
				if !worked {
					idle++
				}
			}
		})
	}
	wg.Wait()

	seen := map[string]int{}
	for _, r := range f.receiver.received() {
		var body struct{ ID string }
		require.NoError(t, json.Unmarshal(r.body, &body))
		var hook string
		for _, w := range webhooks {
			d, err := db.NewWebhooksStore(f.db).ListDeliveries(context.Background(), w.ID, 0, 1000)
			require.NoError(t, err)
			for _, x := range d {
				if x.UID == r.header.Get(HeaderDeliveryID) {
					hook = w.UID
				}
			}
		}
		seen[hook+"/"+body.ID]++
	}
	assert.Len(t, seen, len(webhooks)*len(events))
	for key, n := range seen {
		assert.Equal(t, 1, n, "%s is delivered once", key)
	}
	for _, w := range webhooks {
		assert.Equal(t, int64(len(events)), f.reload(w).CursorSeq)
	}
}

func TestLeaseTakeover(t *testing.T) {
	f := newFixture(t)
	w, _ := f.webhook()
	f.append(&db.ProjectEvent{})
	store := db.NewWebhooksStore(f.db)
	first, err := store.Claim(context.Background(), f.clock, f.clock.Add(leaseDuration))
	require.NoError(t, err)
	require.NotNil(t, first)
	assert.False(t, f.runOnce(f.dispatcher), "a leased webhook is skipped")

	// The first worker crashed, the lease expires and another takes over.
	f.clock = f.clock.Add(leaseDuration + time.Second)
	assert.True(t, f.runOnce(f.dispatcher))
	assert.Len(t, f.receiver.received(), 1)
	ok, err := store.UpdateLeased(context.Background(), w.ID, first.LockedUntil, map[string]interface{}{"cursor_seq": 0})
	require.NoError(t, err)
	assert.False(t, ok, "the late worker can not overwrite the new one")
	assert.Equal(t, int64(1), f.reload(w).CursorSeq)
}

func TestSweeper(t *testing.T) {
	f := newFixture(t)
	w, _ := f.webhook()
	store := db.NewWebhooksStore(f.db)
	old := time.Now().Add(-40 * 24 * time.Hour)
	for range 5 {
		require.NoError(t, store.CreateDelivery(context.Background(), &db.WebhookDelivery{WebhookID: w.ID, UID: "x", Trigger: db.WebhookTriggerAuto, Status: db.WebhookDeliveryFailed, CreatedAt: old}))
	}
	require.NoError(t, store.CreateDelivery(context.Background(), &db.WebhookDelivery{WebhookID: w.ID, UID: "y", Trigger: db.WebhookTriggerAuto, Status: db.WebhookDeliveryFailed, CreatedAt: time.Now()}))
	f.append(&db.ProjectEvent{}, &db.ProjectEvent{}, &db.ProjectEvent{}, &db.ProjectEvent{}, &db.ProjectEvent{})
	require.NoError(t, f.db.Model(&db.ProjectEvent{}).Where("seq <= 4").Update("created_at", old).Error)

	sweeper := NewSweeper(f.db, 30*24*time.Hour)
	sweeper.Batch, sweeper.MaxBatches = 2, 1
	events, deliveries := sweeper.SweepOnce(context.Background())
	assert.Equal(t, int64(2), events, "a round is bounded")
	assert.Equal(t, int64(2), deliveries)

	sweeper.MaxBatches = 10
	events, deliveries = sweeper.SweepOnce(context.Background())
	assert.Equal(t, int64(2), events)
	assert.Equal(t, int64(3), deliveries)
	head, err := db.NewProjectEventsStore(f.db).Head(context.Background(), f.project.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(4), head.PrunedSeq)
	assert.Len(t, f.deliveries(w), 1)
	assert.Equal(t, DefaultRetention, NewSweeper(f.db, 0).Retention, "an unset retention keeps 30 days")
}
