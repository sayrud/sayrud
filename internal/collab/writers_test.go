package collab

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/importer"
)

const (
	stageField = "fldStage00"
	scopeField = "fldScope00"
)

// writersFixture has the tasks with the stage written by the bots and the workflows, and the scope written by the people.
type writersFixture struct {
	*relationFixture
	bot *db.User
}

func newWritersFixture(t *testing.T) *writersFixture {
	f := &writersFixture{relationFixture: newRelationFixture(t)}
	f.bot = &db.User{Email: "bot@bots.invalid", UserName: "Bot", Kind: db.UserKindBot, OwnerID: f.owner.ID}
	require.NoError(t, f.db.Create(f.bot).Error)
	stage, scope, text := "Stage", "Scope", "text"
	f.commit(f.tasks,
		Action{Action: ActionAddField, FieldUID: stageField, Field: &FieldAttrs{Label: &stage, Type: &text, Metadata: map[string]interface{}{"default": "queued"}, Writers: []db.WriterKind{db.WriterWorkflow, db.WriterBot}}},
		Action{Action: ActionAddField, FieldUID: scopeField, Field: &FieldAttrs{Label: &scope, Type: &text, Writers: []db.WriterKind{db.WriterHuman}}},
	)
	return f
}

// as submits the actions over the WebSocket path as the user with the role.
func (f *writersFixture) as(user *db.User, role db.ProjectRole, table *db.SLTable, actions ...Action) error {
	f.seq++
	require.NoError(f.t, db.NewProjectMembersStore(f.db).Set(f.ctx, f.project.ID, user.ID, role))
	client := &Client{hub: f.hub, project: f.project, projectUID: f.project.UID, userID: user.ID}
	_, err := f.hub.commit(f.ctx, f.project, table, client, "", []Operation{{Actions: actions}}, nil, func(CommitResult) {})
	return err
}

// acceptingShortcuts accepts any shortcut.
type acceptingShortcuts struct{}

func (acceptingShortcuts) ValidateShortcut(_ context.Context, _ []*db.SLField, field *db.SLField) (*db.FieldShortcut, error) {
	return field.Shortcut, nil
}

func (acceptingShortcuts) ShortcutsChanged(context.Context, *db.Project, *db.SLTable, *Change) {}

func (f *writersFixture) data(uid string) map[string]interface{} {
	f.t.Helper()
	record, err := db.NewSLRecordsStore(f.db).GetByUID(f.ctx, f.tasks.ID, uid)
	require.NoError(f.t, err)
	data := map[string]interface{}{}
	require.NoError(f.t, json.Unmarshal(record.Data, &data))
	return data
}

func (f *writersFixture) human(name string) *db.User {
	f.t.Helper()
	user := &db.User{Email: name + "@example.test", UserName: name}
	require.NoError(f.t, f.db.Create(user).Error)
	return user
}

func TestFieldWriters(t *testing.T) {
	f := newWritersFixture(t)
	ann := f.human("ann")
	uid := recordUID("t1")
	set := func(values map[string]interface{}) Action {
		return Action{Action: ActionSetRecord, RecordUID: uid, Values: values}
	}
	batch := func(origin Origin, field string, value interface{}) error {
		return f.hub.Batch(f.ctx, f.project, []*db.SLTable{f.tasks}, BatchOptions{Origin: origin}, func(b *Batch) error {
			_, err := b.UpdateRecord(f.tasks, uid, func(current map[string]interface{}) map[string]interface{} {
				current[field] = value
				return current
			})
			return err
		})
	}

	t.Run("each kind writes its own fields", func(t *testing.T) {
		require.NoError(t, f.as(ann, db.ProjectRoleEditor, f.tasks, set(map[string]interface{}{scopeField: "read"})))
		err := f.as(ann, db.ProjectRoleEditor, f.tasks, set(map[string]interface{}{scopeField: "all", stageField: "done"}))
		f.rejected(err, "collab::field_not_writable")
		assert.ErrorIs(t, err, ErrFieldNotWritable)
		assert.Equal(t, map[string]interface{}{taskTitle[:10]: "t1", scopeField: "read"}, f.data(uid), "the whole changeset is refused")

		require.NoError(t, batch(Origin{UserID: f.bot.ID}, stageField, "working"))
		require.NoError(t, batch(Origin{WorkflowID: 7}, stageField, "waiting"))
		assert.ErrorIs(t, batch(Origin{UserID: f.bot.ID}, scopeField, "all"), ErrFieldNotWritable)
		assert.ErrorIs(t, batch(Origin{WorkflowID: 7}, scopeField, "all"), ErrFieldNotWritable)
		assert.ErrorIs(t, batch(Origin{UserID: ann.ID}, stageField, nil), ErrFieldNotWritable, "clearing is writing")
		before, err := db.NewSLRecordsStore(f.db).GetByUID(f.ctx, f.tasks.ID, uid)
		require.NoError(t, err)
		rev := f.rev(f.tasks)
		require.NoError(t, batch(Origin{UserID: ann.ID}, stageField, "waiting"), "the same value is not a change")
		after, err := db.NewSLRecordsStore(f.db).GetByUID(f.ctx, f.tasks.ID, uid)
		require.NoError(t, err)
		assert.Equal(t, db.SLRecordWriter{WorkflowID: 7}, after.UpdatedBy())
		assert.Equal(t, before.UpdatedAt, after.UpdatedAt)
		assert.Equal(t, rev, f.rev(f.tasks), "there is nothing to reload")
		assert.Equal(t, map[string]interface{}{taskTitle[:10]: "t1", scopeField: "read", stageField: "waiting"}, f.data(uid))
	})

	t.Run("the batch fails at the write", func(t *testing.T) {
		reached := false
		err := f.hub.Batch(f.ctx, f.project, []*db.SLTable{f.tasks}, BatchOptions{Origin: Origin{UserID: ann.ID}}, func(b *Batch) error {
			if _, err := b.CreateRecord(f.tasks, map[string]interface{}{stageField: "done"}); err != nil {
				return err
			}
			reached = true
			return nil
		})
		assert.ErrorIs(t, err, ErrFieldNotWritable)
		assert.False(t, reached)
	})

	t.Run("new records", func(t *testing.T) {
		add := func(name string, values map[string]interface{}) error {
			return f.as(ann, db.ProjectRoleEditor, f.tasks, Action{Action: ActionAddRecord, RecordUID: recordUID(name), Values: values})
		}
		require.NoError(t, add("t4", map[string]interface{}{taskTitle[:10]: "t4"}))
		require.NoError(t, add("t5", map[string]interface{}{stageField: "queued"}), "the default value")
		f.rejected(add("t6", map[string]interface{}{stageField: "done"}), "collab::field_not_writable")
		_, err := f.hub.Import(f.ctx, f.project, f.tasks, ImportOptions{Rows: [][]*importer.Cell{textCells("done")}, Columns: []ImportColumn{{Index: 0, FieldUID: stageField}}, Origin: Origin{UserID: ann.ID}})
		f.rejected(err, "collab::field_not_writable")
		_, err = f.hub.Import(f.ctx, f.project, f.tasks, ImportOptions{Rows: [][]*importer.Cell{textCells("done")}, Columns: []ImportColumn{{Index: 0, FieldUID: stageField}}, Origin: Origin{UserID: f.bot.ID}})
		require.NoError(t, err)
	})

	t.Run("undoing a deletion", func(t *testing.T) {
		before := f.data(uid)
		require.NoError(t, f.as(ann, db.ProjectRoleEditor, f.tasks, Action{Action: ActionDeleteRecords, RecordUIDs: []string{uid}}))
		changed := lo.Assign(before, map[string]interface{}{stageField: "done"})
		f.rejected(f.as(ann, db.ProjectRoleEditor, f.tasks, Action{Action: ActionAddRecord, RecordUID: uid, Values: changed}), "collab::field_not_writable")
		require.NoError(t, f.as(ann, db.ProjectRoleEditor, f.tasks, Action{Action: ActionAddRecord, RecordUID: uid, Values: before}))
		assert.Equal(t, before, f.data(uid))
	})

	t.Run("rest and the server", func(t *testing.T) {
		mutate := func(origin Origin) error {
			return f.hub.MutateRecords(f.ctx, f.project, f.tasks, origin, func(tx *gorm.DB) ([]RecordEvent, error) {
				record, err := db.NewSLRecordsStore(tx).Create(f.ctx, f.tasks.ID, json.RawMessage(`{"`+stageField+`":"done"}`), origin.Writer())
				return []RecordEvent{{Kind: RecordCreated, Record: record}}, err
			}, func() DirtyScope { return DirtyScope{AllRecords: true} })
		}
		assert.ErrorIs(t, mutate(Origin{UserID: ann.ID}), ErrFieldNotWritable)
		require.NoError(t, mutate(Origin{UserID: f.bot.ID}))
		f.commit(f.tasks, set(map[string]interface{}{stageField: "server", scopeField: "server"}))
	})
}

func TestFieldWritersOfNewFields(t *testing.T) {
	f := newWritersFixture(t)
	ann := f.human("ann")
	date, typ := "Started", "datetime"
	writers := []db.WriterKind{db.WriterBot}
	add := func(uid string, values map[string]interface{}) error {
		return f.as(ann, db.ProjectRoleEditor, f.tasks, Action{Action: ActionAddRecord, RecordUID: uid, Values: values})
	}
	// The values come with the field, e.g. duplicating a table.
	require.NoError(t, f.as(ann, db.ProjectRoleEditor, f.tasks,
		Action{Action: ActionAddField, FieldUID: "fldStarted", Field: &FieldAttrs{Label: &date, Type: &typ, Metadata: map[string]interface{}{"default": "now"}, Writers: writers}},
		Action{Action: ActionAddRecord, RecordUID: recordUID("t5"), Values: map[string]interface{}{"fldStarted": "2020-01-01T00:00:00Z"}},
	))
	f.rejected(add(recordUID("t6"), map[string]interface{}{"fldStarted": "2020-01-01T00:00:00Z"}), "collab::field_not_writable")
	now := time.Now().UTC().Format(time.RFC3339)
	require.NoError(t, add(recordUID("t7"), map[string]interface{}{"fldStarted": now}), "the creation time filled by the client")
	// The editors change the writers of a field until it is saved.
	ended := "Ended"
	require.NoError(t, f.as(ann, db.ProjectRoleEditor, f.tasks,
		Action{Action: ActionAddField, FieldUID: "fldEnded00", Field: &FieldAttrs{Label: &ended, Type: &typ}},
		Action{Action: ActionSetField, FieldUID: "fldEnded00", Field: &FieldAttrs{Writers: writers}},
	))
	f.rejected(add(recordUID("t8"), map[string]interface{}{"fldEnded00": now}), "collab::field_not_writable")
}

func TestSetFieldWriters(t *testing.T) {
	f := newWritersFixture(t)
	ann := f.human("ann")
	set := func(role db.ProjectRole, uid string, writers ...db.WriterKind) error {
		return f.as(ann, role, f.tasks, Action{Action: ActionSetField, FieldUID: uid, Field: &FieldAttrs{Writers: writers}})
	}
	f.rejected(set(db.ProjectRoleEditor, stageField, db.WriterHuman), "field::writers_manager_only")
	require.NoError(t, set(db.ProjectRoleManager, stageField, db.WriterBot))
	assert.Equal(t, db.FieldWriters{db.WriterBot}, f.field(stageField).Writers)
	f.rejected(set(db.ProjectRoleManager, stageField, "robot"), "field::invalid_writers")
	err := f.as(f.bot, db.ProjectRoleManager, f.tasks, Action{Action: ActionSetField, FieldUID: scopeField, Field: &FieldAttrs{Writers: []db.WriterKind{db.WriterBot}}})
	f.rejected(err, "field::writers_manager_only")
	require.NoError(t, set(db.ProjectRoleManager, stageField, db.WriterWorkflow, db.WriterBot, db.WriterHuman))
	assert.Nil(t, f.field(stageField).Writers, "all the kinds are no restriction")
	label := "Renamed"
	require.NoError(t, f.as(ann, db.ProjectRoleEditor, f.tasks, Action{Action: ActionSetField, FieldUID: scopeField, Field: &FieldAttrs{Label: &label}}))
	number := "number"
	require.NoError(t, f.as(ann, db.ProjectRoleEditor, f.tasks, Action{Action: ActionSetFieldType, FieldUID: scopeField, Field: &FieldAttrs{Type: &number}}))
	assert.Equal(t, db.FieldWriters{db.WriterHuman}, f.field(scopeField).Writers, "the other settings keep the writers")

	// Both sides of a relation hold the same links, so they have the same writers.
	uid := "fldPeople0"
	peer := f.relate(f.tasks, uid, "People", f.people, map[string]interface{}{"twoWay": true})
	before, err := db.NewSLTablesStore(f.db).GetByUID(f.ctx, f.people.UID)
	require.NoError(t, err)
	require.NoError(t, set(db.ProjectRoleManager, uid, db.WriterBot))
	assert.Equal(t, db.FieldWriters{db.WriterBot}, f.field(peer.UID).Writers)
	changesets, err := db.NewSLChangesetsStore(f.db).ListSince(f.ctx, f.people.ID, before.Rev, 10)
	require.NoError(t, err)
	assert.Len(t, changesets, 1, "the clients of the other table reload its fields")
	link := []interface{}{recordUID("p1")}
	f.rejected(f.as(ann, db.ProjectRoleEditor, f.tasks, Action{Action: ActionSetRecord, RecordUID: recordUID("t1"), Values: map[string]interface{}{uid: link}}), "collab::field_not_writable")
	require.NoError(t, f.hub.Batch(f.ctx, f.project, []*db.SLTable{f.tasks}, BatchOptions{Origin: Origin{UserID: f.bot.ID}}, func(b *Batch) error {
		_, err := b.CreateRecord(f.tasks, map[string]interface{}{uid: link})
		return err
	}), "the other side follows")
	require.NoError(t, f.as(ann, db.ProjectRoleEditor, f.people, Action{Action: ActionDeleteRecords, RecordUIDs: []string{recordUID("p1")}}), "the links to a deleted record are removed for anyone")
	assert.Empty(t, f.links(f.tasks, uid))
	f.commit(f.tasks, Action{Action: ActionSetField, FieldUID: uid, Field: &FieldAttrs{Metadata: map[string]interface{}{"tableUID": f.people.UID}}})
	f.commit(f.tasks, Action{Action: ActionSetField, FieldUID: uid, Field: &FieldAttrs{Metadata: map[string]interface{}{"tableUID": f.people.UID, "twoWay": true}}})
	assert.Equal(t, db.FieldWriters{db.WriterBot}, f.peer(uid).Writers, "a new peer takes the writers of the field")

	// The results of the shortcuts count as written by the people.
	f.hub.SetShortcutHooks(acceptingShortcuts{})
	shortcut := &db.FieldShortcut{ID: "x"}
	f.rejected(f.as(ann, db.ProjectRoleManager, f.tasks, Action{Action: ActionSetFieldShortcut, FieldUID: uid, Shortcut: shortcut}), "field::writers_with_shortcut")
	require.NoError(t, f.as(ann, db.ProjectRoleManager, f.tasks, Action{Action: ActionSetFieldShortcut, FieldUID: stageField, Shortcut: shortcut}))
	f.rejected(set(db.ProjectRoleManager, stageField, db.WriterBot), "field::writers_with_shortcut")
	require.NoError(t, set(db.ProjectRoleManager, stageField, db.WriterHuman))
}

func (f *relationFixture) rev(table *db.SLTable) int64 {
	f.t.Helper()
	current, err := db.NewSLTablesStore(f.db).GetByID(f.ctx, table.ID)
	require.NoError(f.t, err)
	return current.Rev
}

// A transaction writing by two writers checks each of them, whoever comes first.
func TestWritersOfOneTransaction(t *testing.T) {
	f := newWritersFixture(t)
	ann := f.human("ann")
	change := func(origin Origin, field string) (Origin, []RecordEvent) {
		record := &db.SLRecord{UID: recordUID("t1"), SLTableID: f.tasks.ID, Data: []byte(`{"` + field + `":"x"}`)}
		return origin, []RecordEvent{{Kind: RecordUpdated, Record: record, Fields: []string{field}}}
	}
	for name, tc := range map[string]struct {
		first, second string
		err           error
	}{
		"each its own":           {stageField, scopeField, nil},
		"the second the first's": {stageField, stageField, ErrFieldNotWritable},
		"the first the second's": {scopeField, scopeField, ErrFieldNotWritable},
	} {
		events := newWriteEvents(f.project, f.tasks, Origin{})
		origin, changes := change(Origin{UserID: f.bot.ID}, tc.first)
		events.records(f.tasks, origin, changes)
		origin, changes = change(Origin{UserID: ann.ID}, tc.second)
		events.records(f.tasks, origin, changes)
		assert.ErrorIs(t, f.hub.checkWriters(f.ctx, f.db, events), tc.err, name)
	}
}
