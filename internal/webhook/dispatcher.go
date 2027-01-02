package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/eventstream"
	"github.com/wuhan005/sayrud/internal/i18n"
	"github.com/wuhan005/sayrud/internal/netguard"
	"github.com/wuhan005/sayrud/internal/sso"
)

const (
	// leaseDuration is how long a worker holds a webhook, renewed after each delivery; it outlasts requestTimeout.
	leaseDuration = time.Minute
	// maxPerClaim is the most events delivered for a webhook before letting the others go first.
	maxPerClaim = 100
	// idleInterval is how often an idle worker looks for due webhooks without a wake-up, e.g. for the retries.
	idleInterval = 5 * time.Second
)

// ErrEventExpired means the event of a delivery has been pruned.
var ErrEventExpired = errors.New("the event has been pruned")

// Waker tells the workers there are new events, it is collab.Hub.
type Waker interface {
	WaitEvents(projectID int64) <-chan struct{}
}

// Dispatcher delivers the events of the projects to the webhooks.
type Dispatcher struct {
	// db loads the project and related data needed to render events.
	db *gorm.DB
	// store leases webhooks, updates their cursors, and records delivery attempts.
	store db.WebhooksStore
	// events is the store for reading events that match each webhook's filters.
	events db.ProjectEventsStore
	// waker notifies idle workers when new events are available.
	waker Waker
	// workers is the number of concurrent delivery workers.
	workers int
	// Now supplies the clock used for delivery leases and retries.
	Now func() time.Time
	// Jitter samples a value in [-1, 1] to vary the retry delay.
	Jitter func() float64
	// Sender signs and sends each delivery to the webhook endpoint.
	Sender *Sender

	// mu protects the cancellation function and serializes closing the stop channel.
	mu sync.Mutex
	// cancel interrupts in-flight deliveries when the shutdown grace period expires.
	cancel context.CancelFunc
	// stop signals workers to stop claiming new deliveries.
	stop chan struct{}
	// wg tracks delivery workers until they exit.
	wg sync.WaitGroup
}

// NewDispatcher returns the dispatcher of the database, waker may be nil.
func NewDispatcher(gormDB *gorm.DB, waker Waker, workers int) *Dispatcher {
	settings := db.NewSettingsStore(gormDB)
	return &Dispatcher{
		db:      gormDB,
		store:   db.NewWebhooksStore(gormDB),
		events:  db.NewProjectEventsStore(gormDB),
		waker:   waker,
		workers: max(1, workers),
		Now:     dbutil.Now,
		Jitter:  func() float64 { return rand.Float64()*2 - 1 },
		Sender: &Sender{Allowlist: func(ctx context.Context) []netip.Prefix {
			return netguard.Allowlist(ctx, settings)
		}},
		stop: make(chan struct{}),
	}
}

// Start runs the workers until Stop.
func (d *Dispatcher) Start(ctx context.Context) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	d.mu.Lock()
	d.cancel = cancel
	d.mu.Unlock()
	for range d.workers {
		d.wg.Go(func() { d.run(ctx) })
	}
}

// Stop stops claiming webhooks, the deliveries in progress continue.
func (d *Dispatcher) Stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	select {
	case <-d.stop:
	default:
		close(d.stop)
	}
}

// Shutdown stops the workers and waits for the deliveries in progress until grace ends, then cancels them; the canceled ones are retried by another instance.
func (d *Dispatcher) Shutdown(grace context.Context) error {
	d.Stop()
	done := make(chan struct{})
	go func() {
		d.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-grace.Done():
		d.mu.Lock()
		if d.cancel != nil {
			d.cancel()
		}
		d.mu.Unlock()
		<-done
		return grace.Err()
	}
}

func (d *Dispatcher) run(ctx context.Context) {
	for {
		select {
		case <-d.stop:
			return
		default:
		}
		var woken <-chan struct{}
		if d.waker != nil {
			woken = d.waker.WaitEvents(0)
		}
		worked, err := d.RunOnce(ctx)
		if err != nil && ctx.Err() == nil {
			logrus.WithError(err).Error("Failed to deliver webhooks")
		}
		if worked {
			continue
		}
		timer := time.NewTimer(idleInterval)
		select {
		case <-d.stop:
			timer.Stop()
			return
		case <-woken:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// RunOnce claims a due webhook and delivers its pending events, it reports whether a webhook was claimed.
func (d *Dispatcher) RunOnce(ctx context.Context) (bool, error) {
	now := d.Now()
	w, err := d.store.Claim(ctx, now, now.Add(leaseDuration))
	if err != nil || w == nil {
		return false, err
	}
	return true, d.process(ctx, w)
}

// released is the lease of a webhook nobody holds.
var released = time.Unix(0, 0).UTC()

// process delivers the pending events of the leased webhook in order until one fails, it is up to date, or maxPerClaim.
func (d *Dispatcher) process(ctx context.Context, w *db.Webhook) error {
	lease := w.LockedUntil
	release := func() {
		if _, err := d.store.UpdateLeased(context.WithoutCancel(ctx), w.ID, lease, map[string]interface{}{"locked_until": released}); err != nil {
			logrus.WithError(err).Warn("Failed to release webhook")
		}
	}
	project, err := db.NewProjectsStore(d.db).GetByID(ctx, w.ProjectID)
	if err != nil {
		release()
		return errors.Wrap(err, "get project")
	}
	secret, err := openSecret(w)
	if err != nil {
		release()
		return errors.Wrap(err, "open secret")
	}

	cursor := w.CursorSeq
	for range maxPerClaim {
		if ctx.Err() != nil {
			release()
			return nil
		}
		page, err := eventstream.Read(ctx, d.events, w.ProjectID, eventstream.Query{After: cursor, Types: w.EventTypes, TableIDs: w.TableIDs, Limit: 1})
		if errors.Is(err, eventstream.ErrCursorExpired) {
			// The events were pruned before they were delivered, skip them and say so.
			skipped := &db.WebhookDelivery{
				WebhookID: w.ID, ProjectID: w.ProjectID, UID: uuid.NewString(), Trigger: db.WebhookTriggerAuto,
				Status: db.WebhookDeliverySkipped, CreatedAt: d.Now(),
				Error: fmt.Sprintf("the events %d to %d were pruned before they were delivered", cursor+1, page.Stream.PrunedSeq),
			}
			if err := d.store.CreateDelivery(ctx, skipped); err != nil {
				release()
				return err
			}
			cursor = page.Stream.PrunedSeq
			if ok, err := d.renew(ctx, w, &lease, map[string]interface{}{"cursor_seq": cursor}); !ok || err != nil {
				return err
			}
			continue
		}
		if err != nil {
			release()
			return errors.Wrap(err, "read events")
		}
		if len(page.Events) == 0 {
			cursor = page.Next
			if ok, err := d.renew(ctx, w, &lease, map[string]interface{}{"cursor_seq": cursor}); !ok || err != nil {
				return err
			}
			if !page.HasMore {
				break
			}
			continue
		}

		event := page.Events[0]
		delivery, result, err := d.deliver(ctx, w, project, secret, event, db.WebhookTriggerAuto, w.FailureCount+1)
		if err != nil {
			release()
			return err
		}
		if result.Canceled {
			release()
			return nil
		}
		now := d.Now()
		columns := map[string]interface{}{"last_delivery_at": delivery.CreatedAt, "last_status_code": result.StatusCode}
		if result.OK {
			cursor = event.Seq
			w.FailureCount, w.FailingSince = 0, nil
			columns["cursor_seq"], columns["failure_count"], columns["failing_since"], columns["next_attempt_at"] = cursor, 0, nil, now
			if ok, err := d.renew(ctx, w, &lease, columns); !ok || err != nil {
				return err
			}
			continue
		}

		failures := w.FailureCount + 1
		columns["failure_count"], columns["locked_until"] = failures, released
		if w.FailingSince == nil {
			columns["failing_since"] = now
		}
		if failures >= MaxFailures {
			columns["enabled"], columns["disabled_reason"], columns["disabled_at"] = false, db.WebhookDisabledFailing, now
		} else {
			columns["next_attempt_at"] = now.Add(RetryDelay(failures, d.Jitter()))
		}
		_, err = d.store.UpdateLeased(context.WithoutCancel(ctx), w.ID, lease, columns)
		return err
	}
	release()
	return nil
}

// renew saves the columns with a new lease, it reports false if the lease has been taken over.
func (d *Dispatcher) renew(ctx context.Context, w *db.Webhook, lease *time.Time, columns map[string]interface{}) (bool, error) {
	next := d.Now().Add(leaseDuration)
	columns["locked_until"] = next
	ok, err := d.store.UpdateLeased(context.WithoutCancel(ctx), w.ID, *lease, columns)
	if err != nil || !ok {
		return false, err
	}
	*lease = next
	return true, nil
}

// deliver renders and sends the event, and saves the delivery unless it is canceled.
func (d *Dispatcher) deliver(ctx context.Context, w *db.Webhook, project *db.Project, secret string, event *db.ProjectEvent, trigger string, attempt int) (*db.WebhookDelivery, Result, error) {
	locale := i18n.LocaleOf(w.Lang)
	renderer := &eventstream.Renderer{DB: d.db, Project: project, Tr: locale.Translate}
	rendered, err := renderer.Render(ctx, []*db.ProjectEvent{event})
	if err != nil {
		return nil, Result{}, errors.Wrap(err, "render event")
	}
	body, err := json.Marshal(rendered[0])
	if err != nil {
		return nil, Result{}, errors.Wrap(err, "encode event")
	}
	return d.send(ctx, w, secret, body, event.Seq, rendered[0].ID, event.Type, trigger, attempt)
}

func (d *Dispatcher) send(ctx context.Context, w *db.Webhook, secret string, body []byte, seq int64, eventID, eventType, trigger string, attempt int) (*db.WebhookDelivery, Result, error) {
	delivery := &db.WebhookDelivery{
		WebhookID: w.ID,
		ProjectID: w.ProjectID,
		UID:       uuid.NewString(),
		EventSeq:  seq,
		EventID:   eventID,
		EventType: eventType,
		Trigger:   trigger,
	}
	if trigger == db.WebhookTriggerAuto {
		delivery.Attempt = attempt
	}
	result := d.Sender.Send(ctx, Request{
		URL:        w.URL,
		Secret:     secret,
		Body:       body,
		EventID:    eventID,
		EventType:  eventType,
		DeliveryID: delivery.UID,
		SentAt:     d.Now(),
	})
	if result.Canceled {
		return delivery, result, nil
	}
	delivery.Status = db.WebhookDeliveryFailed
	if result.OK {
		delivery.Status = db.WebhookDeliverySucceeded
	}
	delivery.StatusCode, delivery.Error, delivery.ResponseBody = result.StatusCode, result.Error, result.ResponseBody
	delivery.DurationMS = int(result.Duration.Milliseconds())
	delivery.CreatedAt = d.Now()
	if err := d.store.CreateDelivery(context.WithoutCancel(ctx), delivery); err != nil {
		return nil, result, err
	}
	return delivery, result, nil
}

// Redeliver sends the event of the delivery again as a manual delivery, the cursor and the failures of the webhook stay the same.
// It returns ErrEventExpired if the event has been pruned.
func (d *Dispatcher) Redeliver(ctx context.Context, w *db.Webhook, project *db.Project, previous *db.WebhookDelivery) (*db.WebhookDelivery, error) {
	if previous.EventSeq == 0 {
		return nil, ErrEventExpired
	}
	event, err := d.events.Get(ctx, w.ProjectID, previous.EventSeq)
	if err != nil {
		if errors.Is(err, db.ErrProjectEventNotFound) {
			return nil, ErrEventExpired
		}
		return nil, err
	}
	secret, err := openSecret(w)
	if err != nil {
		return nil, errors.Wrap(err, "open secret")
	}
	delivery, _, err := d.deliver(ctx, w, project, secret, event, db.WebhookTriggerManual, 0)
	return delivery, err
}

// Ping sends a test request to the webhook.
func (d *Dispatcher) Ping(ctx context.Context, w *db.Webhook, project *db.Project) (*db.WebhookDelivery, error) {
	secret, err := openSecret(w)
	if err != nil {
		return nil, errors.Wrap(err, "open secret")
	}
	id := "ping_" + uuid.NewString()
	body, err := json.Marshal(map[string]interface{}{
		"id":         id,
		"type":       "ping",
		"projectUID": project.UID,
		"webhookUID": w.UID,
		"occurredAt": d.Now(),
	})
	if err != nil {
		return nil, err
	}
	delivery, _, err := d.send(ctx, w, secret, body, 0, id, "ping", db.WebhookTriggerTest, 0)
	return delivery, err
}

// openSecret returns the signing secret of the webhook.
func openSecret(w *db.Webhook) (string, error) {
	raw, err := sso.Open(w.SecretSealed)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
