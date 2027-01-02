package webhook

import (
	"context"
	"time"

	"github.com/sirupsen/logrus"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
)

// DefaultRetention is how long the events and the deliveries are kept if not configured.
const DefaultRetention = 30 * 24 * time.Hour

const (
	sweepInterval  = 10 * time.Minute
	sweepBatch     = 1000
	sweepMaxRounds = 50
)

// Sweeper deletes the events and the webhook deliveries older than the retention.
type Sweeper struct {
	// Events is the store used to find streams and prune expired events.
	Events db.ProjectEventsStore
	// Webhooks is the store used to delete expired delivery records.
	Webhooks db.WebhooksStore
	// Retention sets how long to keep events and delivery records.
	Retention time.Duration
	// Now supplies the time used to compute the retention cutoff.
	Now func() time.Time
	// Batch limits the number of records deleted in one operation.
	Batch int
	// MaxBatches caps the batches per sweep separately for events and deliveries.
	MaxBatches int
}

// NewSweeper returns the sweeper of the database.
func NewSweeper(gormDB *gorm.DB, retention time.Duration) *Sweeper {
	if retention < time.Hour {
		retention = DefaultRetention
	}
	return &Sweeper{
		Events:     db.NewProjectEventsStore(gormDB),
		Webhooks:   db.NewWebhooksStore(gormDB),
		Retention:  retention,
		Now:        dbutil.Now,
		Batch:      sweepBatch,
		MaxBatches: sweepMaxRounds,
	}
}

// Run sweeps every 10 minutes until ctx is done; several instances may sweep at the same time.
func (s *Sweeper) Run(ctx context.Context) {
	ticker := time.NewTicker(sweepInterval)
	defer ticker.Stop()
	for {
		s.SweepOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// SweepOnce runs a round: at most MaxBatches batches of events and of deliveries. It returns the numbers deleted.
func (s *Sweeper) SweepOnce(ctx context.Context) (events, deliveries int64) {
	cutoff := s.Now().Add(-s.Retention)
	for batches := 0; batches < s.MaxBatches && ctx.Err() == nil; {
		streams, err := s.Events.ListPrunable(ctx, cutoff, s.MaxBatches)
		if err != nil {
			logrus.WithError(err).Error("Failed to list the projects of the expired events")
			break
		}
		if len(streams) == 0 {
			break
		}
		progressed := false
		for _, stream := range streams {
			if batches >= s.MaxBatches || ctx.Err() != nil {
				break
			}
			n, err := s.Events.Prune(ctx, stream.ProjectID, cutoff, s.Batch)
			batches++
			if err != nil {
				logrus.WithError(err).WithField("project_id", stream.ProjectID).Error("Failed to prune events")
				continue
			}
			events += int64(n)
			progressed = progressed || n > 0
		}
		if !progressed {
			break
		}
	}
	for range s.MaxBatches {
		if ctx.Err() != nil {
			break
		}
		n, err := s.Webhooks.DeleteDeliveriesBefore(ctx, cutoff, s.Batch)
		if err != nil {
			logrus.WithError(err).Error("Failed to delete expired webhook deliveries")
			break
		}
		deliveries += n
		if n < int64(s.Batch) {
			break
		}
	}
	return events, deliveries
}
