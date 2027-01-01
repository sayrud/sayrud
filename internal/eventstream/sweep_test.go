package eventstream

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/thanhpk/randstr"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/wuhan005/sayrud/internal/db"
)

func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	if os.Getenv("PGHOST") == "" {
		t.Skip("PGHOST is not set")
	}
	open := func(dsn string) *gorm.DB {
		gormDB, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Discard})
		require.NoError(t, err)
		return gormDB
	}
	admin, schema := open(""), "test_"+strings.ToLower(randstr.Hex(12))
	require.NoError(t, admin.Exec("CREATE SCHEMA "+schema).Error)
	gormDB := open("search_path=" + schema)
	t.Cleanup(func() {
		_ = admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error
		for _, conn := range []*gorm.DB{gormDB, admin} {
			sqlDB, _ := conn.DB()
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, gormDB.AutoMigrate(&db.ProjectEventStream{}, &db.ProjectEvent{}))
	return gormDB
}

func TestSweeper(t *testing.T) {
	ctx := context.Background()
	gormDB := newTestDB(t)
	store := db.NewProjectEventsStore(gormDB)
	events := make([]*db.ProjectEvent, 5)
	for i := range events {
		events[i] = &db.ProjectEvent{Type: db.EventRecordDeleted, ActorKind: db.EventActorSystem}
	}
	_, err := store.Append(ctx, 1, events)
	require.NoError(t, err)
	require.NoError(t, gormDB.Model(&db.ProjectEvent{}).Where("seq <= 4").Update("created_at", time.Now().Add(-40*24*time.Hour)).Error)

	sweeper := NewSweeper(gormDB, 30*24*time.Hour)
	sweeper.Batch, sweeper.MaxBatches = 2, 1
	assert.Equal(t, int64(2), sweeper.SweepOnce(ctx), "a round is bounded")
	sweeper.MaxBatches = 10
	assert.Equal(t, int64(2), sweeper.SweepOnce(ctx))
	assert.Zero(t, sweeper.SweepOnce(ctx), "the last one has not expired")
	head, err := store.Head(ctx, 1)
	require.NoError(t, err)
	assert.Equal(t, int64(4), head.PrunedSeq)
	assert.Equal(t, int64(5), head.LastSeq)
	assert.Equal(t, DefaultRetention, NewSweeper(gormDB, 0).Retention, "an unset retention keeps 30 days")
}
