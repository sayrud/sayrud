package notify

import (
	"context"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"github.com/sirupsen/logrus"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/i18n"
	"github.com/wuhan005/sayrud/internal/workflow"
)

const (
	sendInterval = 30 * time.Second
	// leaseDuration is how long the other instances leave the notifications to the one sending them.
	leaseDuration = 10 * time.Minute
	// retryDelay is before the next attempt after a temporary failure, and rejectedDelay after the others, which need the settings to be fixed.
	retryDelay    = 10 * time.Minute
	rejectedDelay = 2 * time.Hour
	// expiresAfter is when a notification is too old to be sent, longer than the longest delay of the settings.
	expiresAfter = 48 * time.Hour

	pruneInterval = time.Hour
	pruneBatch    = 1000
	// doneRetention and openRetention are how long the notifications are kept.
	doneRetention = 30 * 24 * time.Hour
	openRetention = 90 * 24 * time.Hour
)

// Channel sends the digests outside of the app, e.g. as emails.
type Channel interface {
	// Ready reports whether the channel is configured, nothing is sent until it is.
	Ready(ctx context.Context) (bool, error)
	Send(ctx context.Context, d *Digest) error
}

// Worker sends the notifications still open when they are due, all of a user at once, and deletes the old ones.
type Worker struct {
	// db loads recipients and records for the digest.
	db *gorm.DB
	// store manages notification leases, delivery times, and retention.
	store db.NotificationsStore
	// channel delivers the digest to its recipient.
	channel Channel
	// Now is replaced in tests.
	Now func() time.Time
}

func NewWorker(gormDB *gorm.DB, channel Channel) *Worker {
	return &Worker{db: gormDB, store: db.NewNotificationsStore(gormDB), channel: channel, Now: dbutil.Now}
}

// Run works until ctx is done, several instances may work at the same time.
func (w *Worker) Run(ctx context.Context) {
	ticker := time.NewTicker(sendInterval)
	defer ticker.Stop()
	var pruned time.Time
	for {
		w.sendDue(ctx)
		if now := w.Now(); now.Sub(pruned) >= pruneInterval {
			pruned = now
			w.Prune(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// sendDue sends to the users one by one until nobody is left or it fails, the others wait for the next round then.
func (w *Worker) sendDue(ctx context.Context) {
	for ctx.Err() == nil {
		worked, err := w.RunOnce(ctx)
		if err != nil && ctx.Err() == nil {
			logrus.WithError(err).Warn("Failed to send notifications")
		}
		if err != nil || !worked {
			return
		}
	}
}

// RunOnce sends the open notifications of a user with any due, it reports whether there was such a user.
func (w *Worker) RunOnce(ctx context.Context) (bool, error) {
	if ready, err := w.channel.Ready(ctx); err != nil || !ready {
		return false, err
	}
	now := w.Now()
	lease := now.Add(leaseDuration)
	claimed, err := w.store.ClaimDue(ctx, now, lease)
	if err != nil {
		return false, errors.Wrap(err, "claim due notifications")
	}
	if len(claimed) == 0 {
		return false, nil
	}

	sendErr := w.send(ctx, claimed[0].UserID, lo.Filter(claimed, func(n *db.Notification, _ int) bool { return now.Sub(n.CreatedAt) < expiresAfter }))
	var next *time.Time
	if sendErr != nil {
		next = lo.ToPtr(now.Add(retryDelay))
		var actionErr *workflow.ActionError
		if errors.As(sendErr, &actionErr) && !actionErr.Transient {
			next = lo.ToPtr(now.Add(rejectedDelay))
			if actionErr.Uncertain {
				// It has probably been sent, telling nothing twice is worth more than telling everything.
				next = nil
			}
		}
	}
	ids := lo.Map(claimed, func(n *db.Notification, _ int) int64 { return n.ID })
	if err := w.store.SettleEmail(context.WithoutCancel(ctx), ids, lease, next); err != nil {
		return true, errors.Wrap(err, "settle notifications")
	}
	return true, errors.Wrapf(sendErr, "send to user %d", claimed[0].UserID)
}

// send sends the notifications to the user, unless there is nothing left to tell or the user has been disabled.
func (w *Worker) send(ctx context.Context, userID int64, notifications []*db.Notification) error {
	user, err := db.NewUsersStore(w.db).GetByID(ctx, userID)
	if errors.Is(err, db.ErrUserNotFound) {
		return nil
	} else if err != nil {
		return errors.Wrap(err, "get user")
	}
	if user.Disabled() || len(notifications) == 0 {
		return nil
	}
	records, total, err := w.store.ListRecords(ctx, db.ListNotifiedRecordsOptions{
		UserID:    userID,
		RecordIDs: lo.Uniq(lo.Map(notifications, func(n *db.Notification, _ int) int64 { return n.SLRecordID })),
		Limit:     maxItems,
	})
	if err != nil {
		return errors.Wrap(err, "list records")
	}
	items, err := Load(ctx, w.db, records, notifications)
	if err != nil {
		return errors.Wrap(err, "load records")
	}
	if len(items) == 0 {
		return nil
	}
	settings := db.NewSettingsStore(w.db)
	system, err := settings.GetSystem(ctx)
	if err != nil {
		return errors.Wrap(err, "get system settings")
	}
	personal, err := settings.GetUser(ctx, userID)
	if err != nil {
		return errors.Wrap(err, "get user settings")
	}
	return w.channel.Send(ctx, &Digest{
		User:     user,
		Locale:   i18n.LocaleOf(personal.Language),
		SiteName: system.SiteName,
		SiteURL:  system.ExternalURL,
		Items:    items,
		More:     int(total) - len(records),
	})
}

// Prune deletes the old notifications.
func (w *Worker) Prune(ctx context.Context) {
	now := w.Now()
	for ctx.Err() == nil {
		n, err := w.store.Prune(ctx, now.Add(-doneRetention), now.Add(-openRetention), pruneBatch)
		if err != nil {
			logrus.WithError(err).Error("Failed to delete old notifications")
			return
		}
		if n < pruneBatch {
			return
		}
	}
}
