package db

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/dbutil"
)

func newEvents(n int, typ string) []*ProjectEvent {
	events := make([]*ProjectEvent, n)
	for i := range events {
		events[i] = &ProjectEvent{Type: typ, ActorKind: EventActorSystem}
	}
	return events
}

func seqs(events []*ProjectEvent) []int64 {
	out := make([]int64, len(events))
	for i, e := range events {
		out[i] = e.Seq
	}
	return out
}

func TestProjectEvents(t *testing.T) {
	ctx := context.Background()
	gormDB := newTestDB(t, &ProjectEventStream{}, &ProjectEvent{})
	store := NewProjectEventsStore(gormDB)

	head, err := store.Head(ctx, 1)
	require.NoError(t, err)
	assert.Equal(t, int64(0), head.LastSeq, "a project without events starts from 0")

	last, err := store.Append(ctx, 1, newEvents(3, EventRecordCreated))
	require.NoError(t, err)
	assert.Equal(t, int64(3), last)
	other, err := store.Append(ctx, 2, newEvents(1, EventRecordCreated))
	require.NoError(t, err)
	assert.Equal(t, int64(1), other, "each project has its own sequence")

	// A rolled back transaction gives its numbers back, so there is no gap.
	_ = gormDB.Transaction(func(tx *gorm.DB) error {
		_, err := NewProjectEventsStore(tx).Append(ctx, 1, newEvents(2, EventRecordUpdated))
		require.NoError(t, err)
		return assert.AnError
	})
	events := []*ProjectEvent{
		{Type: EventRecordUpdated, TableID: 10, ActorKind: EventActorHuman, ActorUserID: 7},
		{Type: EventCommentCreated, TableID: 11, ActorKind: EventActorBot, ActorUserID: 8},
		{Type: EventRecordDeleted, TableID: 10, ActorKind: EventActorWorkflow, ActorWorkflowID: 3},
	}
	last, err = store.Append(ctx, 1, events)
	require.NoError(t, err)
	assert.Equal(t, int64(6), last)
	assert.Equal(t, []int64{4, 5, 6}, seqs(events))

	all, err := store.List(ctx, 1, ListProjectEventsOptions{After: 0, Until: 6, Limit: 100})
	require.NoError(t, err)
	assert.Equal(t, []int64{1, 2, 3, 4, 5, 6}, seqs(all))
	window, err := store.List(ctx, 1, ListProjectEventsOptions{After: 2, Until: 4, Limit: 100})
	require.NoError(t, err)
	assert.Equal(t, []int64{3, 4}, seqs(window))
	limited, err := store.List(ctx, 1, ListProjectEventsOptions{After: 0, Until: 6, Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, []int64{1, 2}, seqs(limited))
	typed, err := store.List(ctx, 1, ListProjectEventsOptions{Until: 6, Types: []string{EventRecordUpdated, EventRecordDeleted}, Limit: 100})
	require.NoError(t, err)
	assert.Equal(t, []int64{4, 6}, seqs(typed))
	tabled, err := store.List(ctx, 1, ListProjectEventsOptions{Until: 6, TableIDs: []int64{11}, Limit: 100})
	require.NoError(t, err)
	assert.Equal(t, []int64{5}, seqs(tabled))
	others, err := store.List(ctx, 1, ListProjectEventsOptions{After: 3, Until: 6, ExcludeUserID: 7, Limit: 100})
	require.NoError(t, err)
	assert.Equal(t, []int64{5, 6}, seqs(others))

	// The text columns and the JSON keep quotes, backslashes, braces and non-ASCII characters.
	tricky := &ProjectEvent{
		Type: EventCommentCreated, TableUID: `tbl"{},\`, RecordUID: "rec 评论", ActorKind: EventActorHuman,
		Addressed: []int64{3, 4}, Data: datatypes.JSON(`{"changes":[{"fieldUID":"f","fieldLabel":"a \"b\" \\ {c}, 名","fieldType":"text","newValue":"x\ny"}]}`),
	}
	_, err = store.Append(ctx, 3, []*ProjectEvent{tricky})
	require.NoError(t, err)
	stored, err := store.Get(ctx, 3, 1)
	require.NoError(t, err)
	assert.Equal(t, tricky.TableUID, stored.TableUID)
	assert.Equal(t, tricky.RecordUID, stored.RecordUID)
	assert.Equal(t, []int64{3, 4}, []int64(stored.Addressed))
	assert.JSONEq(t, string(tricky.Data), string(stored.Data))
	assert.Equal(t, `{"a\"b","c\\",""}`, pgArray([]string{`a"b`, `c\`, ""}))
	assert.Equal(t, `{1,-2}`, pgArray([]int64{1, -2}))

	got, err := store.Get(ctx, 1, 5)
	require.NoError(t, err)
	assert.Equal(t, EventCommentCreated, got.Type)
	assert.Equal(t, int64(8), got.ActorUserID)
	_, err = store.Get(ctx, 1, 7)
	require.ErrorIs(t, err, ErrProjectEventNotFound)

	t.Run("prune", func(t *testing.T) {
		old := dbutil.Now().Add(-48 * time.Hour)
		require.NoError(t, gormDB.Model(&ProjectEvent{}).Where("project_id = 1 AND seq <= 4").Update("created_at", old).Error)
		require.NoError(t, gormDB.Model(&ProjectEvent{}).Where("project_id = 2").Update("created_at", old).Error)
		// An old event after a new one is kept, only the prefix is pruned.
		require.NoError(t, gormDB.Model(&ProjectEvent{}).Where("project_id = 1 AND seq = 6").Update("created_at", old).Error)
		cutoff := dbutil.Now().Add(-24 * time.Hour)

		prunable, err := store.ListPrunable(ctx, cutoff, 10)
		require.NoError(t, err)
		require.Len(t, prunable, 2)

		n, err := store.Prune(ctx, 1, cutoff, 3)
		require.NoError(t, err)
		assert.Equal(t, 3, n, "a batch deletes at most the limit")
		head, err := store.Head(ctx, 1)
		require.NoError(t, err)
		assert.Equal(t, int64(3), head.PrunedSeq)

		n, err = store.Prune(ctx, 1, cutoff, 3)
		require.NoError(t, err)
		assert.Equal(t, 1, n)
		head, err = store.Head(ctx, 1)
		require.NoError(t, err)
		assert.Equal(t, int64(4), head.PrunedSeq)
		assert.Equal(t, int64(6), head.LastSeq)

		n, err = store.Prune(ctx, 1, cutoff, 3)
		require.NoError(t, err)
		assert.Equal(t, 0, n, "seq 5 is new and blocks the old seq 6")
		rest, err := store.List(ctx, 1, ListProjectEventsOptions{Until: 6, Limit: 100})
		require.NoError(t, err)
		assert.Equal(t, []int64{5, 6}, seqs(rest))

		prunable, err = store.ListPrunable(ctx, cutoff, 10)
		require.NoError(t, err)
		require.Len(t, prunable, 1)
		assert.Equal(t, int64(2), prunable[0].ProjectID)

		// Appending after pruning keeps counting from the last number.
		last, err := store.Append(ctx, 1, newEvents(1, EventRecordCreated))
		require.NoError(t, err)
		assert.Equal(t, int64(7), last)
	})
}

// TestProjectEventsInterleavedCommits checks a reader never skips an event committed after a later one was read.
func TestProjectEventsInterleavedCommits(t *testing.T) {
	ctx := context.Background()
	gormDB := newTestDB(t, &ProjectEventStream{}, &ProjectEvent{})
	store := NewProjectEventsStore(gormDB)
	read := func(after int64) []int64 {
		head, err := store.Head(ctx, 1)
		require.NoError(t, err)
		events, err := store.List(ctx, 1, ListProjectEventsOptions{After: after, Until: head.LastSeq, Limit: 100})
		require.NoError(t, err)
		return seqs(events)
	}

	// A starts writing first but takes its numbers last; B commits in between.
	txA := gormDB.Begin()
	require.NoError(t, txA.Exec("SELECT 1").Error)
	txB := gormDB.Begin()
	_, err := NewProjectEventsStore(txB).Append(ctx, 1, newEvents(2, EventRecordCreated))
	require.NoError(t, err)

	appended := make(chan int64, 1)
	go func() {
		last, err := NewProjectEventsStore(txA).Append(ctx, 1, newEvents(1, EventRecordUpdated))
		assert.NoError(t, err)
		appended <- last
	}()
	select {
	case <-appended:
		t.Fatal("A takes its number only after B ends")
	case <-time.After(200 * time.Millisecond):
	}
	assert.Empty(t, read(0), "uncommitted events are invisible")
	require.NoError(t, txB.Commit().Error)
	last := <-appended
	assert.Equal(t, int64(3), last)

	cursor := int64(0)
	got := read(cursor)
	assert.Equal(t, []int64{1, 2}, got, "A is still uncommitted")
	cursor = got[len(got)-1]
	require.NoError(t, txA.Commit().Error)
	assert.Equal(t, []int64{3}, read(cursor))

	// A rolled back writer releases the counter to the next one without a gap.
	txC := gormDB.Begin()
	_, err = NewProjectEventsStore(txC).Append(ctx, 1, newEvents(1, EventRecordCreated))
	require.NoError(t, err)
	go func() {
		last, err := store.Append(ctx, 1, newEvents(1, EventRecordDeleted))
		assert.NoError(t, err)
		appended <- last
	}()
	time.Sleep(100 * time.Millisecond)
	require.NoError(t, txC.Rollback().Error)
	assert.Equal(t, int64(4), <-appended)
	assert.Equal(t, []int64{4}, read(3))
}

// TestProjectEventsConcurrentReader checks a reader following the stream reads every committed event exactly once in order.
func TestProjectEventsConcurrentReader(t *testing.T) {
	ctx := context.Background()
	gormDB := newTestDB(t, &ProjectEventStream{}, &ProjectEvent{})
	store := NewProjectEventsStore(gormDB)

	const writers, rounds = 6, 15
	var wg sync.WaitGroup
	var mu sync.Mutex
	committed := map[int64]bool{}
	for w := range writers {
		wg.Go(func() {
			for i := range rounds {
				var assigned []int64
				err := gormDB.Transaction(func(tx *gorm.DB) error {
					events := newEvents(1+(w+i)%3, EventRecordUpdated)
					if _, err := NewProjectEventsStore(tx).Append(ctx, 1, events); err != nil {
						return err
					}
					assigned = seqs(events)
					time.Sleep(time.Duration((w*7+i)%3) * time.Millisecond)
					if (w+i)%5 == 0 {
						return assert.AnError
					}
					return nil
				})
				if err == nil {
					mu.Lock()
					for _, s := range assigned {
						committed[s] = true
					}
					mu.Unlock()
				}
			}
		})
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	var read []int64
	cursor := int64(0)
	follow := func() {
		head, err := store.Head(ctx, 1)
		require.NoError(t, err)
		events, err := store.List(ctx, 1, ListProjectEventsOptions{After: cursor, Until: head.LastSeq, Limit: 7})
		require.NoError(t, err)
		for _, e := range events {
			read = append(read, e.Seq)
			cursor = e.Seq
		}
	}
	for finished := false; !finished; {
		select {
		case <-done:
			finished = true
		default:
		}
		follow()
	}
	for {
		before := len(read)
		follow()
		if len(read) == before {
			break
		}
	}

	require.NotEmpty(t, committed)
	assert.Len(t, read, len(committed))
	for i, s := range read {
		assert.True(t, committed[s], "seq %d is committed", s)
		assert.Equal(t, int64(i+1), s, "the numbers are read in order without gaps")
	}
}

// BenchmarkProjectEventsAppendImport measures how long a 50,000-row import holds the counter of the project while saving its events.
func BenchmarkProjectEventsAppendImport(b *testing.B) {
	gormDB := newTestDB(b, &ProjectEventStream{}, &ProjectEvent{})
	data := datatypes.JSON(`{"changes":[{"fieldUID":"fldAAAAAAAAAA","fieldLabel":"Title","fieldType":"text","newValue":"an imported value of a typical length"},{"fieldUID":"fldBBBBBBBBBB","fieldLabel":"Status","fieldType":"singleSelect","newValue":"optAAAAAAAAAA"}]}`)
	for b.Loop() {
		events := make([]*ProjectEvent, 50000)
		for i := range events {
			events[i] = &ProjectEvent{Type: EventRecordCreated, TableID: 1, TableUID: "tblAAAAAAAAAAAAA", RecordUID: fmt.Sprintf("rec%011d", i), ActorKind: EventActorHuman, ActorUserID: 1, Data: data}
		}
		require.NoError(b, gormDB.Transaction(func(tx *gorm.DB) error {
			_, err := NewProjectEventsStore(tx).Append(context.Background(), 1, events)
			return err
		}))
	}
}
