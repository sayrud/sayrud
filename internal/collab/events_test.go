package collab

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/importer"
)

// eventLog reads the events of the project written after the last read.
type eventLog struct {
	t       *testing.T
	gormDB  *gorm.DB
	project *db.Project
	cursor  int64
}

func newEventLog(t *testing.T, gormDB *gorm.DB, project *db.Project) *eventLog {
	l := &eventLog{t: t, gormDB: gormDB, project: project}
	l.next()
	return l
}

func (l *eventLog) next() []*db.ProjectEvent {
	l.t.Helper()
	store := db.NewProjectEventsStore(l.gormDB)
	head, err := store.Head(context.Background(), l.project.ID)
	require.NoError(l.t, err)
	events, err := store.List(context.Background(), l.project.ID, db.ListProjectEventsOptions{After: l.cursor, Until: head.LastSeq, Limit: 1000})
	require.NoError(l.t, err)
	l.cursor = head.LastSeq
	return events
}

func eventData(t *testing.T, e *db.ProjectEvent) db.ProjectEventData {
	t.Helper()
	var data db.ProjectEventData
	require.NoError(t, json.Unmarshal(e.Data, &data))
	return data
}

func eventTypes(events []*db.ProjectEvent) []string {
	types := make([]string, len(events))
	for i, e := range events {
		types[i] = e.Type
	}
	return types
}

func TestEventsOfWritePaths(t *testing.T) {
	ctx := context.Background()
	gormDB := clusterTestDB(t)
	hub := NewHub(gormDB)
	project, table, owner := testProject(t, gormDB, hub)
	bot := &db.User{Email: "bot@bots.invalid", UserName: "Bot", Kind: db.UserKindBot, OwnerID: owner.ID}
	other := &db.User{Email: "other-bot@bots.invalid", UserName: "Other", Kind: db.UserKindBot, OwnerID: owner.ID}
	require.NoError(t, gormDB.Create([]*db.User{bot, other}).Error)
	members := db.NewProjectMembersStore(gormDB)
	require.NoError(t, members.Set(ctx, project.ID, bot.ID, db.ProjectRoleEditor))
	require.NoError(t, members.Set(ctx, project.ID, other.ID, db.ProjectRoleEditor))
	log := newEventLog(t, gormDB, project)

	t.Run("websocket", func(t *testing.T) {
		conn := connectCluster(t, hub, project, table, owner)
		require.NoError(t, conn.WriteJSON(Message{
			Type:  MessageUserChanges,
			ReqID: 2,
			Data: json.RawMessage(`{"tableUID":"` + table.UID + `","signature":"ws-1","operations":[{"command":"Edit","actions":[` +
				`{"action":"record.add","recordUID":"recWSWSWSWSWSW","values":{"fldAAAAAAA":"new"}},` +
				`{"action":"record.set","recordUID":"recAAAAAAAAAAA","values":{"fldAAAAAAA":"a","fldBBBBBBB":"b"}}]}]}`),
		}))
		readClusterMessage(t, conn, MessageAcceptCommit)
		events := log.next()
		require.Equal(t, []string{db.EventRecordCreated, db.EventRecordUpdated}, eventTypes(events))
		for _, e := range events {
			assert.Equal(t, db.EventActorHuman, e.ActorKind)
			assert.Equal(t, owner.ID, e.ActorUserID)
			assert.Equal(t, table.UID, e.TableUID)
		}
		created := eventData(t, events[0])
		require.Len(t, created.Changes, 1)
		assert.Equal(t, "A", created.Changes[0].FieldLabel)
		assert.JSONEq(t, `"new"`, string(created.Changes[0].NewValue))
		updated := eventData(t, events[1])
		require.Len(t, updated.Changes, 2)
		assert.Equal(t, []string{"fldAAAAAAA", "fldBBBBBBB"}, []string{updated.Changes[0].FieldUID, updated.Changes[1].FieldUID})
		assert.Nil(t, updated.Changes[0].OldValue)

		// Resending the same signature writes nothing.
		require.NoError(t, conn.WriteJSON(Message{
			Type:  MessageUserChanges,
			ReqID: 3,
			Data:  json.RawMessage(`{"tableUID":"` + table.UID + `","signature":"ws-1","operations":[{"command":"Edit","actions":[{"action":"record.set","recordUID":"recAAAAAAAAAAA","values":{"fldAAAAAAA":"z"}}]}]}`),
		}))
		readClusterMessage(t, conn, MessageAcceptCommit)
		assert.Empty(t, log.next())
	})

	t.Run("no changes and field operations", func(t *testing.T) {
		require.NoError(t, hub.Commit(ctx, project, table, nil, "same", []Operation{{Actions: []Action{
			{Action: ActionSetRecord, RecordUID: "recAAAAAAAAAAA", Values: map[string]interface{}{"fldAAAAAAA": "a"}},
		}}}, func(CommitResult) {}))
		label, kind := "C", "text"
		require.NoError(t, hub.Commit(ctx, project, table, nil, "field", []Operation{{Actions: []Action{
			{Action: ActionAddField, FieldUID: "fldCCCCCCC", Field: &FieldAttrs{Label: &label, Type: &kind}},
		}}}, func(CommitResult) {}))
		number := "number"
		require.NoError(t, hub.Commit(ctx, project, table, nil, "convert", []Operation{{Actions: []Action{
			{Action: ActionSetFieldType, FieldUID: "fldCCCCCCC", Field: &FieldAttrs{Type: &number}},
		}}}, func(CommitResult) {}))
		require.NoError(t, hub.Commit(ctx, project, table, nil, "delete-field", []Operation{{Actions: []Action{
			{Action: ActionDeleteField, FieldUID: "fldCCCCCCC"},
		}}}, func(CommitResult) {}))
		assert.Empty(t, log.next(), "unchanged records and field operations produce no events")
	})

	t.Run("server", func(t *testing.T) {
		ok, err := hub.CommitServer(ctx, project, table, []Operation{{Actions: []Action{
			{Action: ActionSetRecord, RecordUID: "recAAAAAAAAAAA", Values: map[string]interface{}{"fldBBBBBBB": "generated"}},
		}}}, nil)
		require.NoError(t, err)
		require.True(t, ok)
		events := log.next()
		require.Len(t, events, 1)
		assert.Equal(t, db.EventRecordUpdated, events[0].Type)
		assert.Equal(t, db.EventActorSystem, events[0].ActorKind)
		assert.Zero(t, events[0].ActorUserID)
	})

	t.Run("rest", func(t *testing.T) {
		var record *db.SLRecord
		require.NoError(t, hub.MutateRecords(ctx, project, table, Origin{UserID: bot.ID}, func(tx *gorm.DB) ([]RecordEvent, error) {
			var err error
			record, err = db.NewSLRecordsStore(tx).Create(ctx, table.ID, json.RawMessage(`{"fldAAAAAAA":"bot"}`), db.SLRecordWriter{UserID: bot.ID})
			return []RecordEvent{{Kind: RecordCreated, Record: record}}, err
		}, func() DirtyScope { return DirtyScope{AllRecords: true} }))
		require.NoError(t, hub.MutateRecords(ctx, project, table, Origin{UserID: bot.ID}, func(tx *gorm.DB) ([]RecordEvent, error) {
			return []RecordEvent{{Kind: RecordDeleted, Record: record}}, db.NewSLRecordsStore(tx).DeleteByID(ctx, record.ID, db.SLRecordWriter{UserID: bot.ID})
		}, func() DirtyScope { return DirtyScope{AllRecords: true} }))
		events := log.next()
		require.Equal(t, []string{db.EventRecordCreated, db.EventRecordDeleted}, eventTypes(events))
		for _, e := range events {
			assert.Equal(t, db.EventActorBot, e.ActorKind)
			assert.Equal(t, bot.ID, e.ActorUserID)
			assert.Equal(t, record.UID, e.RecordUID)
		}
		assert.Empty(t, eventData(t, events[1]).Changes)

		// A failed mutation rolls back its events.
		err := hub.MutateRecords(ctx, project, table, Origin{UserID: bot.ID}, func(tx *gorm.DB) ([]RecordEvent, error) {
			if _, err := db.NewSLRecordsStore(tx).Create(ctx, table.ID, json.RawMessage(`{}`), db.SLRecordWriter{UserID: bot.ID}); err != nil {
				return nil, err
			}
			return nil, assert.AnError
		}, func() DirtyScope { return DirtyScope{} })
		require.ErrorIs(t, err, assert.AnError)
		assert.Empty(t, log.next())
	})

	t.Run("import", func(t *testing.T) {
		n, err := hub.Import(ctx, project, table, ImportOptions{
			Rows:    [][]*importer.Cell{textCells("x"), textCells("y")},
			Columns: []ImportColumn{{Index: 0, FieldUID: "fldAAAAAAA"}},
			Origin:  Origin{UserID: owner.ID},
		})
		require.NoError(t, err)
		require.Equal(t, 2, n)
		events := log.next()
		require.Equal(t, []string{db.EventRecordCreated, db.EventRecordCreated}, eventTypes(events))
		assert.Equal(t, owner.ID, events[1].ActorUserID)
		assert.Equal(t, events[0].Seq+1, events[1].Seq)
	})

	t.Run("workflow batch", func(t *testing.T) {
		origin := Origin{WorkflowID: 42, Depth: 1}
		var created *db.SLRecord
		require.NoError(t, hub.Batch(ctx, project, []*db.SLTable{table}, BatchOptions{Origin: origin}, func(b *Batch) error {
			var err error
			if created, err = b.CreateRecord(table, map[string]interface{}{"fldAAAAAAA": "wf"}); err != nil {
				return err
			}
			if _, err := b.CreateComment(table, created.UID, fmt.Sprintf("please <@%d>", bot.ID)); err != nil {
				return err
			}
			_, err = b.UpdateRecord(table, "recAAAAAAAAAAA", func(current map[string]interface{}) map[string]interface{} {
				current["fldAAAAAAA"] = "by workflow"
				return current
			})
			return err
		}))
		events := log.next()
		require.Equal(t, []string{db.EventRecordCreated, db.EventCommentCreated, db.EventRecordUpdated}, eventTypes(events), "the events keep the order of the writes")
		for _, e := range events {
			assert.Equal(t, db.EventActorWorkflow, e.ActorKind)
			assert.Equal(t, int64(42), e.ActorWorkflowID)
		}
		assert.Equal(t, []int64{bot.ID}, []int64(events[1].Addressed), "a workflow mentioning a bot addresses it")
		assert.Equal(t, created.UID, events[1].RecordUID)
		assert.NotZero(t, events[1].CommentID)

		require.NoError(t, hub.Batch(ctx, project, []*db.SLTable{table}, BatchOptions{Origin: origin, DryRun: true}, func(b *Batch) error {
			_, err := b.CreateRecord(table, map[string]interface{}{"fldAAAAAAA": "dry"})
			return err
		}))
		err := hub.Batch(ctx, project, []*db.SLTable{table}, BatchOptions{Origin: origin}, func(b *Batch) error {
			if _, err := b.CreateRecord(table, map[string]interface{}{"fldAAAAAAA": "failed"}); err != nil {
				return err
			}
			return assert.AnError
		})
		require.ErrorIs(t, err, assert.AnError)
		assert.Empty(t, log.next(), "dry runs and failed batches produce no events")
	})

	t.Run("comments", func(t *testing.T) {
		record, err := db.NewSLRecordsStore(gormDB).GetByUID(ctx, "recAAAAAAAAAAA")
		require.NoError(t, err)
		comment, err := hub.CreateComment(ctx, project, table, record, Origin{UserID: owner.ID}, CommentOptions{
			Body: fmt.Sprintf("hi <@%d> <@%d>", bot.ID, owner.ID),
		})
		require.NoError(t, err)
		_, err = hub.UpdateComment(ctx, project, table, record, Origin{UserID: owner.ID}, comment.ID, fmt.Sprintf("hi <@%d> <@%d>", bot.ID, other.ID))
		require.NoError(t, err)
		reply, err := hub.CreateComment(ctx, project, table, record, Origin{UserID: bot.ID}, CommentOptions{
			Body:      fmt.Sprintf("me <@%d> and <@%d>", bot.ID, other.ID),
			ReplyToID: comment.ID,
		})
		require.NoError(t, err)
		// A manager deletes the comment of the bot.
		require.NoError(t, hub.DeleteComment(ctx, project, table, record, Origin{UserID: owner.ID}, reply.ID))
		require.NoError(t, hub.DeleteComment(ctx, project, table, record, Origin{UserID: owner.ID}, reply.ID))

		events := log.next()
		require.Equal(t, []string{db.EventCommentCreated, db.EventCommentUpdated, db.EventCommentCreated, db.EventCommentDeleted}, eventTypes(events),
			"deleting a deleted comment produces nothing")
		assert.Equal(t, []int64{bot.ID}, []int64(events[0].Addressed), "only the bots are addressed")
		assert.Equal(t, []int64{other.ID}, []int64(events[1].Addressed), "an edit only addresses the newly mentioned bots")
		assert.Equal(t, []int64{other.ID}, []int64(events[2].Addressed), "the writer never addresses itself")
		assert.Equal(t, db.EventActorBot, events[2].ActorKind)
		assert.Equal(t, comment.ID, eventData(t, events[2]).RootID)
		assert.Equal(t, owner.ID, events[3].ActorUserID)
		assert.Equal(t, reply.ID, events[3].CommentID)
		assert.Empty(t, events[3].Addressed)
	})

	t.Run("member field", func(t *testing.T) {
		label, kind := "Assignee", "member"
		require.NoError(t, hub.Commit(ctx, project, table, nil, "member-field", []Operation{{Actions: []Action{
			{Action: ActionAddField, FieldUID: "fldMMMMMMM", Field: &FieldAttrs{Label: &label, Type: &kind, Metadata: map[string]interface{}{"multiple": true}}},
		}}}, func(CommitResult) {}))
		set := func(origin Origin, ids ...int64) []*db.ProjectEvent {
			values := make([]interface{}, len(ids))
			for i, id := range ids {
				values[i] = float64(id)
			}
			require.NoError(t, hub.Batch(ctx, project, []*db.SLTable{table}, BatchOptions{Origin: origin}, func(b *Batch) error {
				_, err := b.UpdateRecord(table, "recAAAAAAAAAAA", func(current map[string]interface{}) map[string]interface{} {
					current["fldMMMMMMM"] = values
					return current
				})
				return err
			}))
			return log.next()
		}
		events := set(Origin{UserID: owner.ID}, owner.ID, bot.ID)
		require.Len(t, events, 1)
		assert.Equal(t, []int64{bot.ID}, []int64(events[0].Addressed))
		events = set(Origin{UserID: owner.ID}, bot.ID, other.ID)
		assert.Equal(t, []int64{other.ID}, []int64(events[0].Addressed), "only the bots newly put in the field are addressed")
		events = set(Origin{UserID: other.ID}, bot.ID)
		assert.Empty(t, events[0].Addressed)
	})

	t.Run("delete table", func(t *testing.T) {
		require.NoError(t, hub.DeleteTable(ctx, project, table, Origin{UserID: owner.ID}))
		events := log.next()
		require.Len(t, events, 1)
		assert.Equal(t, db.EventTableDeleted, events[0].Type)
		assert.Equal(t, table.UID, events[0].TableUID)
		assert.Empty(t, events[0].RecordUID)
		assert.Equal(t, "Test", eventData(t, events[0]).TableName)
	})
}

func TestEventWaiters(t *testing.T) {
	ctx := context.Background()
	gormDB := clusterTestDB(t)
	hub := NewHub(gormDB)
	project, table, _ := testProject(t, gormDB, hub)

	wait, any := hub.WaitEvents(project.ID), hub.WaitEvents(0)
	other := hub.WaitEvents(project.ID + 1)
	require.NoError(t, hub.Commit(ctx, project, table, nil, "wake", []Operation{{Actions: []Action{
		{Action: ActionSetRecord, RecordUID: "recAAAAAAAAAAA", Values: map[string]interface{}{"fldAAAAAAA": "x"}},
	}}}, func(CommitResult) {}))
	for _, ch := range []<-chan struct{}{wait, any} {
		select {
		case <-ch:
		case <-time.After(time.Second):
			t.Fatal("the waiter is not woken")
		}
	}
	select {
	case <-other:
		t.Fatal("the waiters of other projects stay asleep")
	default:
	}

	select {
	case <-hub.Draining():
		t.Fatal("not draining yet")
	default:
	}
	hub.BeginDrain()
	hub.BeginDrain()
	<-hub.Draining()
}

func TestEventWaitersAcrossInstances(t *testing.T) {
	address := os.Getenv("REDIS_TEST_ADDRESS")
	if address == "" {
		t.Skip("REDIS_TEST_ADDRESS is not set")
	}
	ctx := context.Background()
	gormDB := clusterTestDB(t)
	rdb := redis.NewClient(&redis.Options{Addr: address})
	t.Cleanup(func() { _ = rdb.Close() })
	first, second := NewHub(gormDB), NewHub(gormDB)
	project, table, _ := testProject(t, gormDB, first)
	for _, hub := range []*Hub{first, second} {
		require.NoError(t, hub.StartCluster(ctx, rdb))
		t.Cleanup(hub.StopCluster)
	}

	wait := second.WaitEvents(project.ID)
	require.NoError(t, first.Commit(ctx, project, table, nil, "remote", []Operation{{Actions: []Action{
		{Action: ActionSetRecord, RecordUID: "recAAAAAAAAAAA", Values: map[string]interface{}{"fldAAAAAAA": "remote"}},
	}}}, func(CommitResult) {}))
	select {
	case <-wait:
	case <-time.After(3 * time.Second):
		t.Fatal("the waiter on the other instance is not woken")
	}
}
