package collab

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/importer"
)

// relationFixture has the tasks t1 to t3 and the people p1 to p3, titled by their UIDs without the padding.
type relationFixture struct {
	t       *testing.T
	ctx     context.Context
	db      *gorm.DB
	hub     *Hub
	project *db.Project
	tasks   *db.SLTable
	people  *db.SLTable
	owner   *db.User
	seq     int
}

const (
	taskTitle   = "fldTaskName"
	personTitle = "fldPersName"
	assignee    = "fldAssigned"
)

// recordUID pads the short name of a record, e.g. t1.
func recordUID(name string) string {
	return "rec" + (name + "00000000000")[:11]
}

func newRelationFixture(t *testing.T) *relationFixture {
	gormDB := clusterTestDB(t)
	f := &relationFixture{t: t, ctx: context.Background(), db: gormDB, hub: NewHub(gormDB)}
	f.owner = &db.User{Email: "owner@example.test", UserName: "Owner"}
	require.NoError(t, gormDB.Create(f.owner).Error)
	f.project = &db.Project{UID: "prjRelations", OwnerUserID: f.owner.ID, Name: "Test"}
	require.NoError(t, gormDB.Create(f.project).Error)
	var err error
	f.people, err = db.NewSLTablesStore(gormDB).Create(f.ctx, f.project.ID, db.CreateSLTableOptions{Name: "People"})
	require.NoError(t, err)
	f.tasks, err = db.NewSLTablesStore(gormDB).Create(f.ctx, f.project.ID, db.CreateSLTableOptions{Name: "Tasks"})
	require.NoError(t, err)
	text := "text"
	for table, field := range map[*db.SLTable]string{f.people: personTitle, f.tasks: taskTitle} {
		label := "Name"
		actions := []Action{{Action: ActionAddField, FieldUID: field[:10], Field: &FieldAttrs{Label: &label, Type: &text}}}
		for i := 1; i <= 3; i++ {
			name := fmt.Sprintf("%s%d", ternary(table == f.people, "p", "t"), i)
			actions = append(actions, Action{Action: ActionAddRecord, RecordUID: recordUID(name), Values: map[string]interface{}{field[:10]: name}})
		}
		f.commit(table, actions...)
	}
	return f
}

// try submits the actions as a user of the web app would, without a connection.
func (f *relationFixture) try(table *db.SLTable, actions ...Action) error {
	f.seq++
	_, err := f.hub.commit(f.ctx, f.project, table, nil, fmt.Sprintf("sig-%d", f.seq), []Operation{{Actions: actions}}, nil, func(CommitResult) {})
	return err
}

func (f *relationFixture) commit(table *db.SLTable, actions ...Action) {
	f.t.Helper()
	require.NoError(f.t, f.try(table, actions...))
}

func (f *relationFixture) set(table *db.SLTable, name, fieldUID string, links ...string) {
	f.t.Helper()
	var value interface{}
	if len(links) > 0 {
		value = lo.Map(links, func(l string, _ int) interface{} { return recordUID(l) })
	}
	f.commit(table, Action{Action: ActionSetRecord, RecordUID: recordUID(name), Values: map[string]interface{}{fieldUID: value}})
}

// relate adds a relation field to the table linking to target, and returns its peer if it is two-way.
func (f *relationFixture) relate(table *db.SLTable, fieldUID, label string, target *db.SLTable, metadata map[string]interface{}) *db.SLField {
	f.t.Helper()
	typ := string(db.RelationFieldType)
	f.commit(table, Action{Action: ActionAddField, FieldUID: fieldUID, Field: &FieldAttrs{Label: &label, Type: &typ, Metadata: lo.Assign(map[string]interface{}{"tableUID": target.UID}, metadata)}})
	return f.peer(fieldUID)
}

// field returns the field of any of the tables.
func (f *relationFixture) field(uid string) *db.SLField {
	f.t.Helper()
	field := &db.SLField{}
	require.NoError(f.t, f.db.Where("uid = ?", uid).First(field).Error)
	return field
}

func (f *relationFixture) peer(fieldUID string) *db.SLField {
	f.t.Helper()
	if uid := db.RelationOf(f.field(fieldUID)).PeerFieldUID; uid != "" {
		return f.field(uid)
	}
	return nil
}

// links returns the short names of the linked records of each record with any, e.g. {"t1": "p1 p2"}.
func (f *relationFixture) links(table *db.SLTable, fieldUID string) map[string]string {
	f.t.Helper()
	records, err := db.NewSLRecordsStore(f.db).ListAll(f.ctx, table.ID)
	require.NoError(f.t, err)
	out := map[string]string{}
	for _, record := range records {
		text := ""
		for _, uid := range linksOf(record.Data, fieldUID) {
			text += " " + uid[3:5]
		}
		if text != "" {
			out[record.UID[3:5]] = text[1:]
		}
	}
	return out
}

func (f *relationFixture) rejected(err error, key string) {
	f.t.Helper()
	var opErr *OperationError
	require.ErrorAs(f.t, err, &opErr)
	assert.Equal(f.t, key, opErr.Key)
}

func TestTwoWayRelation(t *testing.T) {
	f := newRelationFixture(t)
	const field = "fldPeople01"
	uid := field[:10]
	peer := f.relate(f.tasks, uid, "People", f.people, map[string]interface{}{"twoWay": true})
	require.NotNil(t, peer)
	assert.Equal(t, f.people.ID, peer.SLTableID)
	assert.Equal(t, "Tasks", peer.Label)
	assert.Equal(t, 1, peer.Position)
	assert.Equal(t, db.RelationMetadata{TableUID: f.tasks.UID, Multiple: true, TwoWay: true, PeerFieldUID: uid}, db.RelationOf(peer))
	assert.Equal(t, db.RelationMetadata{TableUID: f.people.UID, Multiple: true, TwoWay: true, PeerFieldUID: peer.UID}, db.RelationOf(f.field(uid)))

	f.set(f.tasks, "t1", uid, "p1", "p2")
	f.set(f.tasks, "t2", uid, "p2")
	assert.Equal(t, map[string]string{"p1": "t1", "p2": "t1 t2"}, f.links(f.people, peer.UID))
	f.set(f.tasks, "t1", uid, "p2", "p3")
	assert.Equal(t, map[string]string{"p2": "t1 t2", "p3": "t1"}, f.links(f.people, peer.UID), "the links kept stay in order")

	// The other side can be edited as well.
	f.set(f.people, "p1", peer.UID, "t3", "t1")
	assert.Equal(t, map[string]string{"t1": "p2 p3 p1", "t2": "p2", "t3": "p1"}, f.links(f.tasks, uid))
	f.set(f.people, "p2", peer.UID)
	assert.Equal(t, map[string]string{"t1": "p3 p1", "t3": "p1"}, f.links(f.tasks, uid))

	t.Run("one changeset with many changes", func(t *testing.T) {
		link := func(names ...string) interface{} {
			return lo.Map(names, func(n string, _ int) interface{} { return recordUID(n) })
		}
		f.commit(f.tasks,
			Action{Action: ActionSetRecord, RecordUID: recordUID("t1"), Values: map[string]interface{}{uid: link("p1")}},
			Action{Action: ActionSetRecord, RecordUID: recordUID("t1"), Values: map[string]interface{}{uid: link("p2")}},
			Action{Action: ActionAddRecord, RecordUID: recordUID("t4"), Values: map[string]interface{}{uid: link("p2", "p3")}},
			Action{Action: ActionDeleteRecords, RecordUIDs: []string{recordUID("t3")}},
		)
		assert.Equal(t, map[string]string{"t1": "p2", "t4": "p2 p3"}, f.links(f.tasks, uid))
		assert.Equal(t, map[string]string{"p2": "t1 t4", "p3": "t4"}, f.links(f.people, peer.UID))
	})

	t.Run("deleting a record and undoing it", func(t *testing.T) {
		f.commit(f.people, Action{Action: ActionDeleteRecords, RecordUIDs: []string{recordUID("p2")}})
		assert.Equal(t, map[string]string{"t4": "p3"}, f.links(f.tasks, uid))
		f.commit(f.people, Action{Action: ActionAddRecord, RecordUID: recordUID("p2"), Values: map[string]interface{}{
			peer.UID: []interface{}{recordUID("t1"), recordUID("t4"), recordUID("t3")},
		}})
		assert.Equal(t, map[string]string{"t1": "p2", "t4": "p3 p2"}, f.links(f.tasks, uid))
		assert.Equal(t, map[string]string{"p2": "t1 t4", "p3": "t4"}, f.links(f.people, peer.UID), "the link to the record deleted meanwhile is dropped")
	})
}

func TestSingleRelation(t *testing.T) {
	f := newRelationFixture(t)
	uid := "fldPerson0"
	peer := f.relate(f.tasks, uid, "Person", f.people, map[string]interface{}{"multiple": false, "twoWay": true})
	f.set(f.tasks, "t1", uid, "p1")
	f.set(f.tasks, "t2", uid, "p1")
	assert.Equal(t, map[string]string{"p1": "t1 t2"}, f.links(f.people, peer.UID))

	f.set(f.people, "p2", peer.UID, "t1")
	assert.Equal(t, map[string]string{"t1": "p2", "t2": "p1"}, f.links(f.tasks, uid), "t1 allows one person, p2 takes it over")
	assert.Equal(t, map[string]string{"p1": "t2", "p2": "t1"}, f.links(f.people, peer.UID), "and p1 gives it up")

	// Both sides allow one record: one-to-one.
	f.commit(f.people, Action{Action: ActionSetField, FieldUID: peer.UID, Field: &FieldAttrs{Metadata: map[string]interface{}{"tableUID": f.tasks.UID, "multiple": false, "twoWay": true, "peerFieldUID": "fldForged0"}}})
	assert.Equal(t, uid, db.RelationOf(f.field(peer.UID)).PeerFieldUID, "the peer is set by the server")
	f.set(f.tasks, "t3", uid, "p2")
	assert.Equal(t, map[string]string{"t2": "p1", "t3": "p2"}, f.links(f.tasks, uid))
	assert.Equal(t, map[string]string{"p1": "t2", "p2": "t3"}, f.links(f.people, peer.UID))
	f.commit(f.tasks,
		Action{Action: ActionSetRecord, RecordUID: recordUID("t1"), Values: map[string]interface{}{uid: []interface{}{recordUID("p3")}}},
		Action{Action: ActionSetRecord, RecordUID: recordUID("t2"), Values: map[string]interface{}{uid: []interface{}{recordUID("p3")}}},
	)
	assert.Equal(t, map[string]string{"t2": "p3", "t3": "p2"}, f.links(f.tasks, uid), "the last write of a changeset wins")
	assert.Equal(t, map[string]string{"p2": "t3", "p3": "t2"}, f.links(f.people, peer.UID))
}

func TestSelfRelation(t *testing.T) {
	f := newRelationFixture(t)
	uid := "fldParent0"
	peer := f.relate(f.tasks, uid, "Parent", f.tasks, map[string]interface{}{"multiple": false, "twoWay": true})
	assert.Equal(t, f.tasks.ID, peer.SLTableID)
	f.set(f.tasks, "t2", uid, "t1")
	f.set(f.tasks, "t3", uid, "t1")
	assert.Equal(t, map[string]string{"t1": "t2 t3"}, f.links(f.tasks, peer.UID))
	f.set(f.tasks, "t2", peer.UID, "t3", "t2")
	assert.Equal(t, map[string]string{"t2": "t2", "t3": "t2"}, f.links(f.tasks, uid), "a record may link to itself")
	assert.Equal(t, map[string]string{"t2": "t3 t2"}, f.links(f.tasks, peer.UID))
	f.commit(f.tasks, Action{Action: ActionDeleteRecords, RecordUIDs: []string{recordUID("t2")}})
	assert.Empty(t, f.links(f.tasks, uid))
	assert.Empty(t, f.links(f.tasks, peer.UID))

	// The records added together may link to each other, e.g. undoing a deletion.
	f.commit(f.tasks,
		Action{Action: ActionAddRecord, RecordUID: recordUID("t4"), Values: map[string]interface{}{uid: []interface{}{recordUID("t5")}}},
		Action{Action: ActionAddRecord, RecordUID: recordUID("t5"), Values: map[string]interface{}{uid: []interface{}{recordUID("t1")}}},
	)
	assert.Equal(t, map[string]string{"t4": "t5", "t5": "t1"}, f.links(f.tasks, uid))
	assert.Equal(t, map[string]string{"t1": "t5", "t5": "t4"}, f.links(f.tasks, peer.UID))
}

func TestOneWayRelation(t *testing.T) {
	f := newRelationFixture(t)
	uid := "fldPeople0"
	assert.Nil(t, f.relate(f.tasks, uid, "People", f.people, nil))
	assert.True(t, db.RelationOf(f.field(uid)).Multiple, "many records can be linked by default")
	self := "fldSelf000"
	f.relate(f.people, self, "Knows", f.people, nil)
	f.set(f.tasks, "t1", uid, "p1", "p2")
	f.set(f.tasks, "t2", uid, "p2")
	f.set(f.people, "p1", self, "p2", "p3")
	f.set(f.tasks, "t3", uid, "p1", "p1")
	assert.Equal(t, map[string]string{"t1": "p1 p2", "t2": "p2"}, f.links(f.tasks, uid), "a value with duplicates is dropped")
	f.set(f.tasks, "t3", uid, "p1", "p9")
	assert.Equal(t, map[string]string{"t1": "p1 p2", "t2": "p2", "t3": "p1"}, f.links(f.tasks, uid), "and so are the links to missing records")

	f.commit(f.people, Action{Action: ActionDeleteRecords, RecordUIDs: []string{recordUID("p2"), recordUID("p3")}})
	assert.Equal(t, map[string]string{"t1": "p1", "t3": "p1"}, f.links(f.tasks, uid), "the links to deleted records are removed")
	assert.Empty(t, f.links(f.people, self))

	other := &db.Project{UID: "prjOther", OwnerUserID: f.owner.ID, Name: "Other"}
	require.NoError(t, f.db.Create(other).Error)
	foreign, err := db.NewSLTablesStore(f.db).Create(f.ctx, other.ID, db.CreateSLTableOptions{Name: "Foreign"})
	require.NoError(t, err)
	label, typ := "Foreign", string(db.RelationFieldType)
	for _, target := range []string{"", "tblMissing", foreign.UID} {
		err := f.try(f.tasks, Action{Action: ActionAddField, FieldUID: "fldForeign", Field: &FieldAttrs{Label: &label, Type: &typ, Metadata: map[string]interface{}{"tableUID": target}}})
		f.rejected(err, "field::invalid_relation")
	}
	first := 0
	f.rejected(f.try(f.tasks, Action{Action: ActionMoveField, FieldUID: uid, Index: &first}), "collab::primary_field_relation")
	f.rejected(f.try(f.tasks, Action{Action: ActionSetFieldType, FieldUID: taskTitle[:10], Field: &FieldAttrs{Type: &typ, Metadata: map[string]interface{}{"tableUID": f.people.UID}}}), "collab::primary_field_relation")
}

func TestRelationOfWritePaths(t *testing.T) {
	f := newRelationFixture(t)
	uid := "fldPeople0"
	peer := f.relate(f.tasks, uid, "People", f.people, map[string]interface{}{"twoWay": true})
	hooks := &recordingWorkflows{}
	f.hub.SetWorkflowHooks(hooks)
	log := newEventLog(t, f.db, f.project)
	rev := func(table *db.SLTable) int64 {
		latest, err := db.NewSLTablesStore(f.db).GetByID(f.ctx, table.ID)
		require.NoError(t, err)
		return latest.Rev
	}
	origin := Origin{UserID: f.owner.ID}
	value := func(names ...string) json.RawMessage {
		raw, err := json.Marshal(map[string]interface{}{uid: lo.Map(names, func(n string, _ int) string { return recordUID(n) })})
		require.NoError(t, err)
		return raw
	}

	t.Run("rest", func(t *testing.T) {
		before := rev(f.people)
		require.NoError(t, f.hub.MutateRecords(f.ctx, f.project, f.tasks, origin, func(tx *gorm.DB) ([]RecordEvent, error) {
			record, err := db.NewSLRecordsStore(tx).Create(f.ctx, f.tasks.ID, value("p1", "p2"), origin.Writer())
			return []RecordEvent{{Kind: RecordCreated, Record: record}}, err
		}, func() DirtyScope { return DirtyScope{AllRecords: true} }))
		assert.Len(t, f.links(f.people, peer.UID), 2)
		assert.Equal(t, before+1, rev(f.people), "the clients of the linked table reload the records changed")

		events := log.next()
		assert.Equal(t, []string{db.EventRecordCreated, db.EventRecordUpdated, db.EventRecordUpdated}, eventTypes(events))
		for _, e := range events[1:] {
			assert.Equal(t, f.people.UID, e.TableUID)
			assert.Equal(t, f.owner.ID, e.ActorUserID)
			assert.Equal(t, "Tasks", eventData(t, e).Changes[0].FieldLabel)
		}
		changes := recordChanges(t, f.db, f.people, recordUID("p1"))
		require.NotEmpty(t, changes)
		assert.Equal(t, peer.UID, changes[0].FieldUID)
		assert.Equal(t, origin.Writer(), changes[0].Writer())
		person, err := db.NewSLRecordsStore(f.db).GetByUID(f.ctx, f.people.ID, recordUID("p1"))
		require.NoError(t, err)
		assert.Equal(t, origin.Writer(), person.UpdatedBy())
		assert.Equal(t, []string{"Tasks created", "People updated", "People updated"}, hooks.take(), "the workflows of the linked table are triggered")
	})

	t.Run("batch", func(t *testing.T) {
		var during map[string]string
		require.NoError(t, f.hub.Batch(f.ctx, f.project, []*db.SLTable{f.tasks}, BatchOptions{Origin: origin}, func(b *Batch) error {
			if _, err := b.UpdateRecord(f.tasks, recordUID("t1"), func(current map[string]interface{}) map[string]interface{} {
				current[uid] = []interface{}{recordUID("p3")}
				return current
			}); err != nil {
				return err
			}
			record, err := db.NewSLRecordsStore(b.Tx()).GetByUID(f.ctx, f.people.ID, recordUID("p3"))
			if err != nil {
				return err
			}
			during = map[string]string{"p3": string(record.Data)}
			return nil
		}))
		assert.Contains(t, during["p3"], recordUID("t1"), "the following steps read the linked records in step")
		assert.Equal(t, "t1", f.links(f.people, peer.UID)["p3"])
		assert.Equal(t, []string{db.EventRecordUpdated, db.EventRecordUpdated}, eventTypes(log.next()))
		assert.Equal(t, []string{"Tasks updated", "People updated"}, hooks.take())
	})

	t.Run("import", func(t *testing.T) {
		before := rev(f.people)
		rows := make([][]*importer.Cell, 0, 900)
		for range 900 {
			rows = append(rows, textCells("p3"))
		}
		added, err := f.hub.Import(f.ctx, f.project, f.tasks, ImportOptions{Rows: rows, Columns: []ImportColumn{{Index: 0, FieldUID: uid}}, Origin: origin})
		require.NoError(t, err)
		assert.Equal(t, 900, added)
		person, err := db.NewSLRecordsStore(f.db).GetByUID(f.ctx, f.people.ID, recordUID("p3"))
		require.NoError(t, err)
		assert.Len(t, linksOf(person.Data, peer.UID), 901)
		assert.Equal(t, before+1, rev(f.people), "the linked record is written once")
		assert.Equal(t, 901, len(log.next()))
	})

	t.Run("no links changed", func(t *testing.T) {
		before := rev(f.people)
		f.commit(f.tasks, Action{Action: ActionSetRecord, RecordUID: recordUID("t1"), Values: map[string]interface{}{taskTitle[:10]: "renamed"}})
		assert.Equal(t, before, rev(f.people))
	})
}

// recordingWorkflows records the record changes handed to the workflows as "<table> <kind>".
type recordingWorkflows struct {
	// changes records each table name and change kind in event order.
	changes []string
	// comments is the number of the comments handed to the workflows.
	comments int
	// ended records question outcomes, report statuses, and record deletions passed to Resolved.
	ended []string
	// err simulates a failure to resume waiting runs.
	err error
	// queued is how often the workers are woken.
	queued int
}

func (w *recordingWorkflows) RecordsChanged(_ context.Context, _ *gorm.DB, _ *db.Project, table *db.SLTable, _ Origin, events []RecordEvent) (int, error) {
	for _, e := range events {
		w.changes = append(w.changes, table.Name+" "+e.Kind)
	}
	return 0, nil
}

func (w *recordingWorkflows) CommentCreated(context.Context, *gorm.DB, *db.Project, *db.SLTable, Origin, CommentEvent) (int, error) {
	w.comments++
	return 0, nil
}

func (w *recordingWorkflows) Resolved(_ context.Context, _ *gorm.DB, resolutions []Resolution) (int, error) {
	for _, r := range resolutions {
		end := "deleted"
		if r.Comment != nil {
			content := r.Comment.Content()
			if end = string(lo.FromPtr(content.Attention).Status); content.Report != nil {
				end = string(content.Report.Status)
			}
		}
		w.ended = append(w.ended, end)
	}
	return len(resolutions), w.err
}

func (w *recordingWorkflows) RunsQueued() { w.queued++ }

func (w *recordingWorkflows) take() []string {
	changes := w.changes
	w.changes = nil
	return changes
}

func TestRelationFieldChanges(t *testing.T) {
	f := newRelationFixture(t)
	uid := "fldPeople0"
	set := func(metadata map[string]interface{}) {
		t.Helper()
		f.commit(f.tasks, Action{Action: ActionSetField, FieldUID: uid, Field: &FieldAttrs{Metadata: lo.Assign(map[string]interface{}{"tableUID": f.people.UID, "multiple": true}, metadata)}})
	}
	f.relate(f.tasks, uid, "People", f.people, nil)
	f.set(f.tasks, "t1", uid, "p2", "p1")
	f.set(f.tasks, "t2", uid, "p1")

	// Turning it on fills the new field of the linked table.
	set(map[string]interface{}{"twoWay": true})
	first := f.peer(uid)
	require.NotNil(t, first)
	assert.Equal(t, map[string]string{"p1": "t1 t2", "p2": "t1"}, f.links(f.people, first.UID))

	// Turning it off keeps both sides, which no longer follow each other.
	set(nil)
	assert.Nil(t, f.peer(uid))
	assert.Equal(t, db.RelationMetadata{TableUID: f.tasks.UID, Multiple: true}, db.RelationOf(f.field(first.UID)))
	f.set(f.tasks, "t2", uid, "p3")
	assert.Equal(t, map[string]string{"p1": "t1 t2", "p2": "t1"}, f.links(f.people, first.UID))

	set(map[string]interface{}{"twoWay": true})
	second := f.peer(uid)
	assert.Equal(t, "Tasks 2", second.Label, "the name is taken by the first one")
	assert.Equal(t, map[string]string{"p1": "t1", "p2": "t1", "p3": "t2"}, f.links(f.people, second.UID))

	// Allowing one record keeps the first link, and the other side follows.
	set(map[string]interface{}{"multiple": false, "twoWay": true})
	assert.Equal(t, second.UID, f.peer(uid).UID, "the same peer is kept")
	assert.Equal(t, map[string]string{"t1": "p2", "t2": "p3"}, f.links(f.tasks, uid))
	assert.Equal(t, map[string]string{"p2": "t1", "p3": "t2"}, f.links(f.people, second.UID))

	// Converting to text keeps the titles, and back matches them.
	text, relation := "text", string(db.RelationFieldType)
	set(map[string]interface{}{"twoWay": true})
	f.set(f.tasks, "t1", uid, "p2", "p1")
	f.commit(f.tasks, Action{Action: ActionSetFieldType, FieldUID: uid, Field: &FieldAttrs{Type: &text}})
	record, err := db.NewSLRecordsStore(f.db).GetByUID(f.ctx, f.tasks.ID, recordUID("t1"))
	require.NoError(t, err)
	assert.Contains(t, string(record.Data), `"p2, p1"`)
	assert.False(t, db.RelationOf(f.field(second.UID)).TwoWay)
	f.commit(f.tasks, Action{Action: ActionSetRecord, RecordUID: recordUID("t3"), Values: map[string]interface{}{uid: "p3; nobody"}})
	f.commit(f.tasks, Action{Action: ActionSetFieldType, FieldUID: uid, Field: &FieldAttrs{Type: &relation, Metadata: map[string]interface{}{"tableUID": f.people.UID, "multiple": true, "twoWay": true}}})
	assert.Equal(t, map[string]string{"t1": "p2 p1", "t2": "p3", "t3": "p3"}, f.links(f.tasks, uid))
	third := f.peer(uid)
	assert.Equal(t, map[string]string{"p1": "t1", "p2": "t1", "p3": "t2 t3"}, f.links(f.people, third.UID))

	// Linking to another table drops the links.
	set(map[string]interface{}{"tableUID": f.tasks.UID, "twoWay": true})
	assert.Empty(t, f.links(f.tasks, uid))
	assert.False(t, db.RelationOf(f.field(third.UID)).TwoWay)
	assert.Equal(t, f.tasks.ID, f.peer(uid).SLTableID)

	// Deleting either side leaves the other one.
	f.commit(f.tasks, Action{Action: ActionDeleteField, FieldUID: f.peer(uid).UID})
	assert.Equal(t, db.RelationMetadata{TableUID: f.tasks.UID, Multiple: true}, db.RelationOf(f.field(uid)))
}

func TestDeleteLinkedTable(t *testing.T) {
	f := newRelationFixture(t)
	oneWay, twoWay, self := "fldOneWay0", "fldTwoWay0", "fldSelf000"
	f.relate(f.tasks, oneWay, "One way", f.people, nil)
	f.relate(f.tasks, twoWay, "Two way", f.people, map[string]interface{}{"twoWay": true})
	f.relate(f.tasks, self, "Self", f.tasks, nil)
	f.set(f.tasks, "t1", oneWay, "p1", "p3")
	f.set(f.tasks, "t2", twoWay, "p2")
	f.set(f.tasks, "t3", self, "t1")
	log := newEventLog(t, f.db, f.project)
	conn := connectCluster(t, f.hub, f.project, f.tasks, f.owner)

	require.NoError(t, f.hub.DeleteTable(f.ctx, f.project, f.people, Origin{UserID: f.owner.ID}))
	for _, uid := range []string{oneWay, twoWay} {
		assert.Equal(t, db.TextFieldType, f.field(uid).Type)
	}
	records, err := db.NewSLRecordsStore(f.db).ListAll(f.ctx, f.tasks.ID)
	require.NoError(t, err)
	assert.Contains(t, string(records[0].Data), `"p1, p3"`)
	assert.Contains(t, string(records[1].Data), `"p2"`)
	assert.Equal(t, map[string]string{"t3": "t1"}, f.links(f.tasks, self))
	assert.Equal(t, []string{db.EventTableDeleted}, eventTypes(log.next()))
	changes := readClusterMessage(t, conn, MessageNewChanges)
	assert.Contains(t, string(changes.Data), `"fields":true`, "the clients of the other tables reload the converted fields")
}

// TestRelationLocks writes both sides at the same time, which would deadlock or lose updates without a common lock order.
func TestRelationLocks(t *testing.T) {
	f := newRelationFixture(t)
	uid := "fldPeople0"
	peer := f.relate(f.tasks, uid, "People", f.people, map[string]interface{}{"twoWay": true})
	other := NewHub(f.db)
	sqlDB, err := f.db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(12)
	var wg sync.WaitGroup
	errs := make(chan error, 200)
	for i := range 40 {
		task, person := fmt.Sprintf("t%d", i%3+1), fmt.Sprintf("p%d", i%3+1)
		for hub, write := range map[*Hub]struct {
			table       *db.SLTable
			record, fld string
			link        string
		}{f.hub: {f.tasks, task, uid, person}, other: {f.people, fmt.Sprintf("p%d", (i+1)%3+1), peer.UID, task}} {
			wg.Go(func() {
				errs <- hub.Batch(f.ctx, f.project, []*db.SLTable{write.table}, BatchOptions{Origin: Origin{UserID: f.owner.ID}}, func(b *Batch) error {
					_, err := b.UpdateRecord(write.table, recordUID(write.record), func(current map[string]interface{}) map[string]interface{} {
						links, _ := current[write.fld].([]interface{})
						current[write.fld] = lo.Uniq(append(links, recordUID(write.link)))
						return current
					})
					return err
				})
			})
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	inverse := map[string]map[string]bool{}
	for person, tasks := range f.links(f.people, peer.UID) {
		for _, task := range splitNames(tasks) {
			if inverse[task] == nil {
				inverse[task] = map[string]bool{}
			}
			inverse[task][person] = true
		}
	}
	for task, people := range f.links(f.tasks, uid) {
		assert.ElementsMatch(t, splitNames(people), lo.Keys(inverse[task]), "both sides agree")
		assert.Len(t, splitNames(people), 2)
	}
	assert.Len(t, f.links(f.tasks, uid), 3)
}

func splitNames(s string) []string {
	var names []string
	for i := 0; i+2 <= len(s); i += 3 {
		names = append(names, s[i:i+2])
	}
	return names
}

// TestRelationAddedWhileWaiting deletes a record while another transaction is relating its table to a new one.
func TestRelationAddedWhileWaiting(t *testing.T) {
	f := newRelationFixture(t)
	uid := "fldPeople0"
	tx := f.db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, lockTables(f.ctx, tx, f.project.ID, f.tasks.ID, f.people.ID))
	events := newWriteEvents(f.project, f.tasks, Origin{})
	a, err := newApplier(f.ctx, tx, f.tasks, Origin{}, (*Client)(nil).boolText, nil, events)
	require.NoError(t, err)
	label, typ := "People", string(db.RelationFieldType)
	_, err = a.applyActions([]Action{
		{Action: ActionAddField, FieldUID: uid, Field: &FieldAttrs{Label: &label, Type: &typ, Metadata: map[string]interface{}{"tableUID": f.people.UID}}},
		{Action: ActionSetRecord, RecordUID: recordUID("t1"), Values: map[string]interface{}{uid: []interface{}{recordUID("p1"), recordUID("p2")}}},
	})
	require.NoError(t, err)

	done, locked := make(chan error, 1), make(chan error, 1)
	go func() {
		done <- f.try(f.people, Action{Action: ActionDeleteRecords, RecordUIDs: []string{recordUID("p1")}})
	}()
	go func() {
		locked <- f.db.Transaction(func(tx *gorm.DB) error { return lockTables(f.ctx, tx, f.project.ID, f.people.ID) })
	}()
	select {
	case err := <-done:
		t.Fatalf("the deletion does not wait for the lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, tx.Commit().Error)
	assert.ErrorIs(t, <-locked, errRelationsChanged, "the table linking to it is not locked yet")
	require.NoError(t, <-done)
	assert.Equal(t, map[string]string{"t1": "p2"}, f.links(f.tasks, uid), "the deletion starts over and removes the new link")
}

// The field linking back would become the primary field, which makes the table read-only.
func TestTwoWayRelationToEmptyTable(t *testing.T) {
	f := newRelationFixture(t)
	empty, err := db.NewSLTablesStore(f.db).Create(f.ctx, f.project.ID, db.CreateSLTableOptions{Name: "Empty"})
	require.NoError(t, err)
	fields := func() []*db.SLField {
		list, err := db.NewSLFieldsStore(f.db).ListByTableID(f.ctx, empty.ID)
		require.NoError(t, err)
		return list
	}
	const uid = "fldEmpty00"
	typ, text, label := string(db.RelationFieldType), "text", "Empty"
	add := func(twoWay bool) Action {
		return Action{Action: ActionAddField, FieldUID: uid, Field: &FieldAttrs{Label: &label, Type: &typ, Metadata: map[string]interface{}{"tableUID": empty.UID, "twoWay": twoWay}}}
	}
	twoWay := Action{Action: ActionSetField, FieldUID: uid, Field: &FieldAttrs{Metadata: map[string]interface{}{"tableUID": empty.UID, "twoWay": true}}}
	f.rejected(f.try(f.tasks, add(true)), "field::linked_table_empty")
	f.commit(f.tasks, add(false))
	f.rejected(f.try(f.tasks, twoWay), "field::linked_table_empty")
	assert.Empty(t, fields())

	f.commit(empty, Action{Action: ActionAddField, FieldUID: "fldPrimary", Field: &FieldAttrs{Label: lo.ToPtr("Name"), Type: &text}})
	f.commit(f.tasks, twoWay)
	assert.Equal(t, []db.SLFieldType{db.TextFieldType, db.RelationFieldType}, lo.Map(fields(), func(field *db.SLField, _ int) db.SLFieldType { return field.Type }))
}

func TestPeerKeepsOrder(t *testing.T) {
	f := newRelationFixture(t)
	uid := "fldPeople0"
	for _, name := range []string{"t4", "t5"} {
		f.commit(f.tasks, Action{Action: ActionAddRecord, RecordUID: recordUID(name), Values: map[string]interface{}{taskTitle[:10]: name}})
	}
	peer := f.relate(f.tasks, uid, "People", f.people, map[string]interface{}{"twoWay": true})
	// t2 is linked to p2 first.
	f.set(f.people, "p2", peer.UID, "t2")
	f.set(f.people, "p1", peer.UID, "t3", "t2", "t1")
	f.set(f.people, "p3", peer.UID, "t5", "t4")
	require.Equal(t, "p2 p1", f.links(f.tasks, uid)["t2"])

	rev := f.rev(f.people)
	f.commit(f.tasks, Action{Action: ActionSetField, FieldUID: uid, Field: &FieldAttrs{Metadata: map[string]interface{}{"tableUID": f.people.UID, "multiple": false, "twoWay": true}}})
	assert.Equal(t, map[string]string{"p1": "t3 t1", "p2": "t2", "p3": "t5 t4"}, f.links(f.people, peer.UID), "the people have put them in order")
	changesets, err := db.NewSLChangesetsStore(f.db).ListSince(f.ctx, f.people.ID, rev, 10)
	require.NoError(t, err)
	require.Len(t, changesets, 1)
	assert.Contains(t, string(changesets[0].Operations), recordUID("p1"))
	assert.NotContains(t, string(changesets[0].Operations), recordUID("p3"), "its links are the same")
}

// An older record or field of another table has the same UID, which the clients choose.
func TestUIDsOfOtherTables(t *testing.T) {
	f := newAttentionFixture(t)
	const name = "x1"
	f.commit(f.people, Action{Action: ActionAddRecord, RecordUID: recordUID(name), Values: map[string]interface{}{personTitle[:10]: name}})
	f.commit(f.tasks, Action{Action: ActionAddRecord, RecordUID: recordUID(name), Values: map[string]interface{}{taskTitle[:10]: name}})
	_, err := f.reportAs(Origin{UserID: f.bot.ID}, f.tasks, name, "ready", db.CommentReport{Status: db.ReportReady})
	require.NoError(t, err)
	assert.Equal(t, "optReview", f.task(name)[db.FieldRoleStage])

	// The task goes back to its stage after the question.
	question, err := f.hub.Ask(f.ctx, f.project, f.tasks, f.record(name), Origin{UserID: f.bot.ID}, "Merge it?", planInput())
	require.NoError(t, err)
	assert.Equal(t, "optAnswer", f.task(name)[db.FieldRoleStage])
	_, err = f.hub.Answer(f.ctx, f.project, f.tasks, f.record(name), Origin{UserID: f.ann.ID}, db.CommentAnswers{AttentionID: question.ID, OptionIDs: []string{"a"}})
	require.NoError(t, err)
	assert.Equal(t, "optReview", f.task(name)[db.FieldRoleStage])

	// The peer field follows, although another table has an older field with its UID.
	twin, err := db.NewSLTablesStore(f.db).Create(f.ctx, f.project.ID, db.CreateSLTableOptions{Name: "Twin"})
	require.NoError(t, err)
	field, err := db.NewSLFieldsStore(f.db).Create(f.ctx, db.CreateSLFieldOptions{SLTableID: twin.ID, Label: "Older", Type: db.TextFieldType})
	require.NoError(t, err)
	peer := f.relate(f.tasks, "fldPeople0", "People", f.people, map[string]interface{}{"twoWay": true})
	require.NoError(t, f.db.Model(field).Update("uid", peer.UID).Error)
	f.commit(f.tasks, Action{Action: ActionSetField, FieldUID: "fldPeople0", Field: &FieldAttrs{Metadata: map[string]interface{}{"tableUID": f.people.UID}}})
	detached, err := db.NewSLFieldsStore(f.db).GetByUID(f.ctx, f.people.ID, peer.UID)
	require.NoError(t, err)
	assert.False(t, db.RelationOf(detached).TwoWay)
}
