package shortcut

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/thanhpk/randstr"
	"gorm.io/datatypes"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/i18n"
)

// newTestDB connects to the PostgreSQL of the PG* environment variables in a temporary schema, and skips the test if not configured.
func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	if os.Getenv("PGHOST") == "" {
		t.Skip("PGHOST is not set")
	}
	admin, err := gorm.Open(postgres.New(postgres.Config{DSN: "", PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	schema := "test_" + strings.ToLower(randstr.String(10))
	require.NoError(t, admin.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() {
		_ = admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error
		if sqlDB, err := admin.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	gormDB, err := gorm.Open(postgres.New(postgres.Config{DSN: "search_path=" + schema, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := gormDB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, gormDB.AutoMigrate(&db.Project{}, &db.SLTable{}, &db.SLField{}, &db.SLRecord{}, &db.SLRecordChange{}, &db.SLRecordComment{}, &db.SLView{}, &db.SLChangeset{},
		&db.CustomFieldShortcut{}, &db.SLShortcutJob{}, &db.Workflow{}, &db.WorkflowRevision{}, &db.ProjectEventStream{}, &db.ProjectEvent{}, &db.Notification{}, &db.Setting{}))
	db.SetDatabaseStore(gormDB)
	return gormDB
}

func strPtr(s string) *string { return &s }

func TestEngine(t *testing.T) {
	gormDB := newTestDB(t)
	ctx := context.Background()

	project := &db.Project{Name: "Test"}
	require.NoError(t, gormDB.Create(project).Error)
	table, err := db.NewSLTablesStore(gormDB).Create(ctx, project.ID, db.CreateSLTableOptions{Name: "Feedback"})
	require.NoError(t, err)

	hub := collab.NewHub(gormDB)
	custom := &db.CustomFieldShortcut{
		UID:        "fscCategry",
		Name:       i18n.LocalText{"": "Category"},
		ResultType: db.SingleSelectFieldType,
		Code:       `function execute(params) { return params.source.includes("support") ? "Service" : "Product" }`,
		Sections: datatypes.NewJSONType([]db.ShortcutSection{{Fields: []db.ShortcutField{
			{Key: "source", Label: i18n.LocalText{"": "Source"}, Widget: db.ShortcutWidgetFieldSelect, Required: true},
		}}}),
		Domains:        datatypes.NewJSONType([]string{}),
		Credentials:    datatypes.NewJSONType([]db.ShortcutCredential{}),
		TimeoutSeconds: 5,
		Enabled:        true,
	}
	require.NoError(t, gormDB.Create(custom).Error)
	disabled := *custom
	disabled.ID, disabled.UID, disabled.Enabled = 0, "fscDisable", false
	require.NoError(t, gormDB.Create(&disabled).Error)
	catalog, err := Catalog(ctx)
	require.NoError(t, err)
	require.Len(t, catalog, 1)
	require.Equal(t, custom.UID, catalog[0].UID)

	engine := NewEngine(gormDB, hub, 1)
	jobs := db.NewSLShortcutJobsStore(gormDB)

	const source, category = "fldSourceX", "fldCategry"
	commit := func(signature string, actions ...collab.Action) {
		t.Helper()
		require.NoError(t, hub.Commit(ctx, project, table, nil, signature, []collab.Operation{{Command: "Test", Actions: actions}}, func(collab.CommitResult) {}))
	}
	waitJobs := func(check func([]*db.SLShortcutJob) bool) []*db.SLShortcutJob {
		t.Helper()
		var list []*db.SLShortcutJob
		require.Eventually(t, func() bool {
			list, err = jobs.ListByTableID(ctx, table.ID)
			require.NoError(t, err)
			return check(list)
		}, 5*time.Second, 20*time.Millisecond)
		return list
	}
	cell := func(recordUID string) interface{} {
		t.Helper()
		record, err := db.NewSLRecordsStore(gormDB).GetByUID(ctx, table.ID, recordUID)
		require.NoError(t, err)
		data := map[string]interface{}{}
		require.NoError(t, json.Unmarshal(record.Data, &data))
		return data[category]
	}
	processNext := func() *db.SLShortcutJob {
		t.Helper()
		job, err := jobs.Claim(ctx)
		require.NoError(t, err)
		require.NotNil(t, job)
		engine.process(ctx, job)
		return job
	}

	// An invalid shortcut rejects the whole changeset.
	err = hub.Commit(ctx, project, table, nil, "invalid", []collab.Operation{{Command: "AddField", Actions: []collab.Action{{
		Action: collab.ActionAddField, FieldUID: category,
		Field: &collab.FieldAttrs{Label: strPtr("Category"), Type: strPtr("single_select"), Shortcut: &db.FieldShortcut{ID: custom.UID, Inputs: map[string]interface{}{}}},
	}}}}, func(collab.CommitResult) {})
	var operationErr *collab.OperationError
	require.ErrorAs(t, err, &operationErr)
	require.Equal(t, "shortcut::input_required", operationErr.Key)

	commit("setup",
		collab.Action{Action: collab.ActionAddField, FieldUID: source, Field: &collab.FieldAttrs{Label: strPtr("Feedback"), Type: strPtr("text")}},
		collab.Action{Action: collab.ActionAddField, FieldUID: category, Field: &collab.FieldAttrs{
			Label: strPtr("Category"), Type: strPtr("single_select"),
			Metadata: map[string]interface{}{"options": []interface{}{
				map[string]interface{}{"uid": "optProduct", "name": "Product", "color": 0},
				map[string]interface{}{"uid": "optService", "name": "Service", "color": 1},
			}},
			Shortcut: &db.FieldShortcut{ID: custom.UID, Inputs: map[string]interface{}{"source": source}, AutoUpdate: true},
		}},
		collab.Action{Action: collab.ActionAddRecord, RecordUID: "recAAAAAAAAAAA", Values: map[string]interface{}{source: "The app crashes"}},
		collab.Action{Action: collab.ActionAddRecord, RecordUID: "recBBBBBBBBBBB", Values: map[string]interface{}{}},
	)

	// Adding the shortcut queues the whole column.
	waitJobs(func(list []*db.SLShortcutJob) bool { return len(list) == 2 })
	processNext()
	processNext()
	require.Equal(t, "optProduct", cell("recAAAAAAAAAAA"))
	require.Nil(t, cell("recBBBBBBBBBBB"))
	waitJobs(func(list []*db.SLShortcutJob) bool { return len(list) == 0 })

	// Changing the input regenerates the cell.
	commit("edit1", collab.Action{Action: collab.ActionSetRecord, RecordUID: "recBBBBBBBBBBB", Values: map[string]interface{}{source: "Slow support"}})
	waitJobs(func(list []*db.SLShortcutJob) bool { return len(list) == 1 })
	claimed, err := jobs.Claim(ctx)
	require.NoError(t, err)

	// The input changes again while running, so the stale result is discarded.
	commit("edit2", collab.Action{Action: collab.ActionSetRecord, RecordUID: "recBBBBBBBBBBB", Values: map[string]interface{}{source: "Rude support"}})
	waitJobs(func(list []*db.SLShortcutJob) bool { return len(list) == 1 && list[0].Token == claimed.Token+1 })
	engine.process(ctx, claimed)
	require.Nil(t, cell("recBBBBBBBBBBB"))

	processNext()
	require.Equal(t, "optService", cell("recBBBBBBBBBBB"))

	// Editing other fields does not regenerate.
	commit("edit3", collab.Action{Action: collab.ActionSetRecord, RecordUID: "recBBBBBBBBBBB", Values: map[string]interface{}{category: "optProduct"}})
	time.Sleep(100 * time.Millisecond)
	list, err := jobs.ListByTableID(ctx, table.ID)
	require.NoError(t, err)
	require.Empty(t, list)

	// Category edits regenerate the column, while palette and ordering edits keep the values.
	metadata := map[string]interface{}{"options": []interface{}{
		map[string]interface{}{"uid": "optService", "name": "Service", "color": 4},
		map[string]interface{}{"uid": "optProduct", "name": "Product", "color": 3},
	}}
	commit("colors", collab.Action{Action: collab.ActionSetField, FieldUID: category, Field: &collab.FieldAttrs{Metadata: metadata}})
	list, err = jobs.ListByTableID(ctx, table.ID)
	require.NoError(t, err)
	require.Empty(t, list)
	metadata["options"] = append(metadata["options"].([]interface{}), map[string]interface{}{"uid": "optOther", "name": "Other", "color": 2})
	commit("categories", collab.Action{Action: collab.ActionSetField, FieldUID: category, Field: &collab.FieldAttrs{Metadata: metadata}})
	waitJobs(func(list []*db.SLShortcutJob) bool { return len(list) == 2 })
	processNext()
	processNext()

	// Only toggling the auto update keeps the values.
	commit("toggle", collab.Action{Action: collab.ActionSetFieldShortcut, FieldUID: category, Shortcut: &db.FieldShortcut{ID: custom.UID, Inputs: map[string]interface{}{"source": source}}})
	time.Sleep(100 * time.Millisecond)
	list, err = jobs.ListByTableID(ctx, table.ID)
	require.NoError(t, err)
	require.Empty(t, list)
	field, err := db.NewSLFieldsStore(gormDB).GetByUID(ctx, table.ID, category)
	require.NoError(t, err)
	require.False(t, field.Shortcut.AutoUpdate)
	metadata["options"] = append(metadata["options"].([]interface{}), map[string]interface{}{"uid": "optExtra", "name": "Extra", "color": 5})
	commit("manualCategories", collab.Action{Action: collab.ActionSetField, FieldUID: category, Field: &collab.FieldAttrs{Metadata: metadata}})
	list, err = jobs.ListByTableID(ctx, table.ID)
	require.NoError(t, err)
	require.Empty(t, list)

	// Invalid outputs fail without retrying.
	require.NoError(t, gormDB.Model(custom).Update("code", `function execute() { return "Unknown" }`).Error)
	_, err = engine.Run(ctx, project, table, &db.SLField{UID: category}, RunScopeRecords, []string{"recAAAAAAAAAAA"})
	require.NoError(t, err)
	processNext()
	list = waitJobs(func(list []*db.SLShortcutJob) bool { return len(list) == 1 })
	require.Equal(t, db.ShortcutJobFailed, list[0].Status)
	require.Equal(t, "shortcut::invalid_output", list[0].Error.Data().Key)
	require.Equal(t, "optProduct", cell("recAAAAAAAAAAA"))

	// Removing the shortcut drops its jobs.
	commit("remove", collab.Action{Action: collab.ActionSetFieldShortcut, FieldUID: category})
	list, err = jobs.ListByTableID(ctx, table.ID)
	require.NoError(t, err)
	require.Empty(t, list)
	field, err = db.NewSLFieldsStore(gormDB).GetByUID(ctx, table.ID, category)
	require.NoError(t, err)
	require.Nil(t, field.Shortcut)

	// Each custom shortcut supports one result type.
	const amount = "fldAmountX"
	amountShortcut := *custom
	amountShortcut.ID, amountShortcut.UID, amountShortcut.Name = 0, "fscAmountX", i18n.LocalText{"": "Amount"}
	amountShortcut.ResultType = db.TextFieldType
	amountShortcut.Code = `function execute(params) { return String(params.source.length) }`
	require.NoError(t, gormDB.Create(&amountShortcut).Error)
	commit("extract", collab.Action{Action: collab.ActionAddField, FieldUID: amount, Field: &collab.FieldAttrs{
		Label: strPtr("Amount"), Type: strPtr("text"),
		Shortcut: &db.FieldShortcut{ID: amountShortcut.UID, Inputs: map[string]interface{}{"source": source}},
	}})
	waitJobs(func(list []*db.SLShortcutJob) bool { return len(list) == 2 })
	processNext()
	processNext()
	_, err = engine.Run(ctx, project, table, &db.SLField{UID: amount}, RunScopeAll, nil)
	require.NoError(t, err)
	waitJobs(func(list []*db.SLShortcutJob) bool { return len(list) == 2 })
	field, err = db.NewSLFieldsStore(gormDB).GetByUID(ctx, table.ID, amount)
	require.NoError(t, err)
	require.NotNil(t, field.Shortcut)

	// Changing to a different type removes the shortcut along with its jobs.
	commit("toNumber", collab.Action{Action: collab.ActionSetFieldType, FieldUID: amount, Field: &collab.FieldAttrs{Type: strPtr("number"), Metadata: map[string]interface{}{"format": "0"}}})
	field, err = db.NewSLFieldsStore(gormDB).GetByUID(ctx, table.ID, amount)
	require.NoError(t, err)
	require.Nil(t, field.Shortcut)
	list, err = jobs.ListByTableID(ctx, table.ID)
	require.NoError(t, err)
	require.Empty(t, list)
}

func TestHandleChangeSystemFields(t *testing.T) {
	gormDB := newTestDB(t)
	ctx := context.Background()
	project := &db.Project{Name: "Test"}
	require.NoError(t, gormDB.Create(project).Error)
	table, err := db.NewSLTablesStore(gormDB).Create(ctx, project.ID, db.CreateSLTableOptions{Name: "Tasks"})
	require.NoError(t, err)
	fields := db.NewSLFieldsStore(gormDB)
	for _, f := range []db.CreateSLFieldOptions{
		{UID: "fldTitle01", Label: "Title", Type: db.TextFieldType},
		{UID: "fldEditor1", Label: "Modified by", Type: db.UpdatedByFieldType},
		{UID: "fldCreatr1", Label: "Created by", Type: db.CreatedByFieldType},
		{UID: "fldByEdit1", Label: "Note by editor", Type: db.TextFieldType, Shortcut: &db.FieldShortcut{ID: "fscSummary", Inputs: map[string]interface{}{"source": "fldEditor1"}, AutoUpdate: true}},
		{UID: "fldByCrea1", Label: "Note by creator", Type: db.TextFieldType, Shortcut: &db.FieldShortcut{ID: "fscSummary", Inputs: map[string]interface{}{"source": "fldCreatr1"}, AutoUpdate: true}},
	} {
		f.SLTableID, f.Metadata = table.ID, map[string]interface{}{}
		_, err := fields.Create(ctx, f)
		require.NoError(t, err)
	}
	engine := NewEngine(gormDB, collab.NewHub(gormDB), 1)
	queued := func() map[string][]string {
		t.Helper()
		list, err := db.NewSLShortcutJobsStore(gormDB).ListByTableID(ctx, table.ID)
		require.NoError(t, err)
		out := map[string][]string{}
		for _, job := range list {
			out[job.FieldUID] = append(out[job.FieldUID], job.RecordUID)
		}
		return out
	}

	server := &collab.Change{Records: map[string][]string{"recServer": {"fldTitle01"}}}
	require.NoError(t, engine.handleChange(ctx, project, table, server))
	require.Empty(t, queued(), "the writes of the server do not regenerate the shortcuts reading the writers")

	updated := &collab.Change{Records: map[string][]string{"recUpdated": {"fldTitle01"}}}
	updated.AddWritten("recUpdated", false, db.SLRecordWriter{UserID: 1})
	require.NoError(t, engine.handleChange(ctx, project, table, updated))
	require.Equal(t, map[string][]string{"fldByEdit1": {"recUpdated"}}, queued(), "an update changes the modifier only")

	created := &collab.Change{Records: map[string][]string{"recCreated": {"fldTitle01"}}}
	created.AddWritten("recCreated", true, db.SLRecordWriter{WorkflowID: 2})
	require.NoError(t, engine.handleChange(ctx, project, table, created))
	jobs := queued()
	require.ElementsMatch(t, []string{"recUpdated", "recCreated"}, jobs["fldByEdit1"])
	require.Equal(t, []string{"recCreated"}, jobs["fldByCrea1"])
}
