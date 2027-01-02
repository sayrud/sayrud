package route

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/conf"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/eventstream"
	"github.com/wuhan005/sayrud/internal/middleware"
	"github.com/wuhan005/sayrud/internal/notify"
	"github.com/wuhan005/sayrud/internal/shortcut"
	"github.com/wuhan005/sayrud/internal/workflow"
)

// Runtime owns the components which must outlive HTTP requests during draining.
type Runtime struct {
	// Hub coordinates collaborative edits and client connections.
	Hub *collab.Hub
	// Engine executes field shortcuts for the collaboration hub.
	Engine *shortcut.Engine
	// Workflow handles the API requests and the record and schedule triggers of workflows, and runs the jobs in the background.
	Workflow *workflow.Engine
	// db provides the SQL connection checked by the readiness probe.
	db *gorm.DB
	// redis is the client used to check Redis availability.
	redis *redis.Client
	// draining makes readiness checks fail once shutdown begins.
	draining atomic.Bool
	// stopSweep cancels cleanup of expired idempotency keys and events and stops notification delivery.
	stopSweep context.CancelFunc
	// sweepDone is closed when cleanup and notification delivery have stopped.
	sweepDone chan struct{}
}

func NewRuntime(ctx context.Context, gormDB *gorm.DB, client *redis.Client) (*Runtime, error) {
	hub := collab.NewHub(gormDB)
	if err := hub.StartCluster(ctx, client); err != nil {
		return nil, err
	}

	engine := shortcut.NewEngine(gormDB, hub, conf.Shortcut.Workers)
	engine.Start(ctx)

	workflowEngine := workflow.NewEngine(gormDB, hub, client, conf.Shortcut.Workers)
	hub.SetWorkflowHooks(workflowEngine)
	workflowEngine.Start(ctx)

	sweepCtx, stopSweep := context.WithCancel(ctx)
	sweepDone := make(chan struct{})
	go func() {
		defer close(sweepDone)
		var wg sync.WaitGroup
		wg.Go(func() { middleware.SweepIdempotencyKeys(sweepCtx, db.NewIdempotencyKeysStore(gormDB)) })
		wg.Go(func() { eventstream.NewSweeper(gormDB, conf.Events.Retention).Run(sweepCtx) })
		wg.Go(func() { notify.NewWorker(gormDB, notify.NewEmail(db.NewSettingsStore(gormDB))).Run(sweepCtx) })
		wg.Wait()
	}()

	return &Runtime{Hub: hub, Engine: engine, Workflow: workflowEngine, db: gormDB, redis: client, stopSweep: stopSweep, sweepDone: sweepDone}, nil
}

func (r *Runtime) Ready(ctx context.Context) error {
	if r.draining.Load() || !r.Hub.ClusterReady() {
		return fmt.Errorf("service is draining or collaboration is unavailable")
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	sqlDB, err := r.db.DB()
	if err != nil {
		return err
	}
	if err := sqlDB.PingContext(ctx); err != nil {
		return err
	}
	if err := r.redis.Ping(ctx).Err(); err != nil {
		return err
	}

	if r.draining.Load() || !r.Hub.ClusterReady() {
		return fmt.Errorf("service is draining or collaboration is unavailable")
	}

	return nil
}

func (r *Runtime) BeginDrain() {
	r.draining.Store(true)
	r.stopSweep()
	r.Engine.Stop()
	r.Workflow.Stop()
	r.Hub.BeginDrain()
}

// Shutdown is called after ordinary HTTP requests have drained. The deadline
// reserves a final cleanup window for interrupted workers to return their leases.
func (r *Runtime) Shutdown(grace, cleanup context.Context) error {
	r.BeginDrain()
	_ = r.Hub.Shutdown(grace)
	workerErr := r.Engine.Shutdown(grace, cleanup)
	workflowWorkerErr := r.Workflow.Shutdown(grace, cleanup)

	// Workers may have committed new follow-up tasks while draining.
	socketCleanupErr := r.Hub.Shutdown(cleanup)
	backgroundErr := r.Hub.WaitBackground(cleanup)
	r.Hub.CancelBackground()
	r.Hub.StopCluster()
	select {
	case <-r.sweepDone:
	case <-cleanup.Done():
	}

	for _, err := range []error{workerErr, workflowWorkerErr, socketCleanupErr, backgroundErr} {
		if err != nil {
			return err
		}
	}

	return nil
}
