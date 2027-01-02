package eventstream

import (
	"context"
	"time"

	"github.com/sirupsen/logrus"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
)

// DefaultRetention is how long the events are kept if not configured.
const DefaultRetention = 30 * 24 * time.Hour

const (
	sweepInterval  = 10 * time.Minute
	sweepBatch     = 1000
	sweepMaxRounds = 50
)

// Sweeper deletes the events older than the retention.
type Sweeper struct {
	// Events is the store used to find streams and prune expired events.
	Events db.ProjectEventsStore
	// Retention sets how long to keep events.
	Retention time.Duration
	// Now supplies the time used to compute the retention cutoff.
	Now func() time.Time
	// Batch limits the number of records deleted in one operation.
	Batch int
	// MaxBatches limits how many batches of events a sweep can delete.
	MaxBatches int
}

// NewSweeper returns the sweeper of the database.
func NewSweeper(gormDB *gorm.DB, retention time.Duration) *Sweeper {
	if retention < time.Hour {
		retention = DefaultRetention
	}
	return &Sweeper{
		Events:     db.NewProjectEventsStore(gormDB),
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

// SweepOnce runs a round of at most MaxBatches batches, and returns the number of the events deleted.
func (s *Sweeper) SweepOnce(ctx context.Context) int64 {
	var deleted int64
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
			deleted += int64(n)
			progressed = progressed || n > 0
		}
		if !progressed {
			break
		}
	}
	return deleted
}
