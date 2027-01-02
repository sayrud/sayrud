package route

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/sso"
)

// TestLongTextAndURLFields writes and reads the values by the REST API and by MCP.
func TestLongTextAndURLFields(t *testing.T) {
	f := newMCPFixture(t)
	notes := f.addField("Notes", db.LongTextFieldType, nil)
	link := f.addField("Link", db.URLFieldType, nil)
	records := f.base + "/tables/" + f.table.UID + "/records"

	body, err := json.Marshal(args{"data": args{notes.UID: "# Plan\n\n- first", link.UID: "[PR 42](https://github.com/acme/app/pull/42)"}})
	require.NoError(t, err)
	response := call(t, f.router, f.token, http.MethodPost, records, string(body))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var created struct {
		Data struct {
			UID  string
			Data map[string]interface{}
		}
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &created))
	stored := map[string]interface{}{notes.UID: "# Plan\n\n- first", link.UID: map[string]interface{}{"url": "https://github.com/acme/app/pull/42", "title": "PR 42"}}
	assert.Equal(t, stored, created.Data.Data)

	// The value read can be written back as is.
	body, err = json.Marshal(args{"data": created.Data.Data})
	require.NoError(t, err)
	response = call(t, f.router, f.token, http.MethodPut, records+"/"+created.Data.UID, string(body))
	require.Equal(t, http.StatusNoContent, response.Code, response.Body.String())
	response = call(t, f.router, f.token, http.MethodPost, records, `{"data":{"`+link.UID+`":"javascript:alert(1)"}}`)
	assert.Equal(t, http.StatusBadRequest, response.Code)
	assert.Contains(t, response.Body.String(), "Field type mismatch")

	c := f.connect(f.botAll)
	record := c.createRecord(args{link.UID: "https://example.com/docs", notes.UID: "text"})
	assert.Equal(t, map[string]interface{}{"url": "https://example.com/docs"}, record.Data[link.UID])
	assert.Equal(t, `Field type mismatch (field "Link")`, c.fail("create_record", args{"data": args{link.UID: "docs"}, "idempotencyKey": newKey()}))
	var found mcpRecords
	c.call("query_records", args{"filter": []args{{"fieldUID": link.UID, "operation": "like", "value": "pr 42"}}}, &found)
	require.Len(t, found.Records, 1)
	assert.Equal(t, stored, found.Records[0].Data)

	// The events and the timeline read by the agents show the address along with the title.
	var timeline struct{ Items []struct{ Summary string } }
	c.call("update_record", args{"recordUID": record.UID, "data": args{link.UID: args{"url": "https://example.com/docs", "title": "Docs"}}, "idempotencyKey": newKey()}, &mcpRecordResult{})
	c.call("get_record_timeline", args{"recordUID": record.UID}, &timeline)
	require.Len(t, timeline.Items, 2)
	assert.Contains(t, []string{timeline.Items[0].Summary, timeline.Items[1].Summary}, "Link: https://example.com/docs → [Docs](https://example.com/docs)")
}

// TestRelationFields links the records of two tables by the REST API and by MCP.
func TestRelationFields(t *testing.T) {
	ctx := context.Background()
	f := newMCPFixture(t)
	people, err := db.SLTables.Create(ctx, f.project.ID, db.CreateSLTableOptions{Name: "People"})
	require.NoError(t, err)
	name, err := db.SLFields.Create(ctx, db.CreateSLFieldOptions{SLTableID: people.ID, Label: "Name", Type: db.TextFieldType})
	require.NoError(t, err)
	f.db.Model(f.table).Update("name", "Tasks")

	send := func(method, path string, body interface{}, out interface{}) int {
		t.Helper()
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		response := call(t, f.router, f.token, method, f.base+"/tables/"+path, string(raw))
		if out != nil {
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &struct{ Data interface{} }{out}), response.Body.String())
		}
		return response.Code
	}
	fieldsOf := func(table *db.SLTable) map[string]*dto.Field {
		t.Helper()
		var list []*dto.Field
		require.Equal(t, http.StatusOK, send(http.MethodGet, table.UID+"/fields", nil, &list))
		return lo.KeyBy(list, func(field *dto.Field) string { return field.Label })
	}

	var created []*dto.Field
	require.Equal(t, http.StatusOK, send(http.MethodPost, f.table.UID+"/fields", args{"fields": []args{
		{"label": "Assignees", "type": "relation", "metadata": args{"tableUID": people.UID, "twoWay": true}},
		{"label": "Note", "type": "text"},
	}}, &created))
	require.Len(t, created, 2)
	assignees := created[0]
	tasks := fieldsOf(people)["Tasks"]
	require.NotNil(t, tasks, "the linked table gets a field linking back")
	assert.Equal(t, map[string]interface{}{"tableUID": people.UID, "multiple": true, "twoWay": true, "peerFieldUID": tasks.UID}, assignees.Metadata)

	var ann dto.Record
	require.Equal(t, http.StatusOK, send(http.MethodPost, people.UID+"/records", args{"data": args{name.UID: "Ann"}}, &ann))
	c := f.connect(f.botAll)
	task := c.createRecord(args{f.field.UID: "Fix login", assignees.UID: []string{ann.UID}})
	assert.Equal(t, `The linked record does not exist (field "Assignees")`, c.fail("create_record", args{"data": args{assignees.UID: []string{"recMissing0000"}}, "idempotencyKey": newKey()}))
	assert.Equal(t, http.StatusBadRequest, send(http.MethodPost, f.table.UID+"/records", args{"data": args{assignees.UID: []string{"recMissing0000"}}}, nil))
	assert.Equal(t, http.StatusBadRequest, send(http.MethodPost, f.table.UID+"/records", args{"data": args{assignees.UID: ann.UID}}, nil), "the value is an array")
	var linked mcpRecord
	c.call("get_record", args{"tableUID": people.UID, "recordUID": ann.UID}, &linked)
	assert.Equal(t, []interface{}{task.UID}, linked.Data[tasks.UID])
	var schema struct{ Fields []map[string]interface{} }
	c.call("get_table_schema", nil, &schema)
	found, _ := lo.Find(schema.Fields, func(field map[string]interface{}) bool { return field["label"] == "Assignees" })
	assert.Equal(t, map[string]interface{}{"uid": assignees.UID, "label": "Assignees", "type": "relation", "multiple": true, "linkedTableUID": people.UID, "twoWay": true}, found)
	var records mcpRecords
	c.call("query_records", args{"filter": []args{{"fieldUID": assignees.UID, "operation": "in", "value": `["` + ann.UID + `"]`}}}, &records)
	assert.Len(t, records.Records, 1)

	// The history of the linked record and the events name the records by their titles.
	var timeline struct{ Items []struct{ Summary string } }
	c.call("get_record_timeline", args{"tableUID": people.UID, "recordUID": ann.UID}, &timeline)
	assert.Contains(t, timeline.Items, struct{ Summary string }{"Tasks: ∅ → Fix login"})
	_, page := f.events(f.botEvents, "after=")
	c.call("update_record", args{"recordUID": task.UID, "data": args{assignees.UID: nil}, "idempotencyKey": newKey()}, &mcpRecordResult{})
	events := f.read(f.botEvents, page.Data.Next)
	summaries := make([]string, 0, len(events.Data.Events))
	for _, e := range events.Data.Events {
		summaries = append(summaries, e.Summary)
	}
	assert.Equal(t, []string{"Assignees: Ann → ∅", "Tasks: Fix login → ∅"}, summaries)

	// The field routes keep the linked table in step.
	field := f.table.UID + "/fields/" + assignees.UID
	assert.Equal(t, http.StatusBadRequest, send(http.MethodPut, field+"/position", args{"position": 0}, nil), "the primary field can not be a relation")
	assert.Equal(t, http.StatusBadRequest, send(http.MethodPut, field, args{"metadata": args{"tableUID": "tblMissing"}}, nil))
	assert.Equal(t, http.StatusConflict, send(http.MethodPost, f.table.UID+"/fields", args{"fields": []args{{"label": "Note", "type": "relation", "metadata": args{"tableUID": people.UID}}}}, nil))
	c.call("update_record", args{"recordUID": task.UID, "data": args{assignees.UID: []string{ann.UID}}, "idempotencyKey": newKey()}, &mcpRecordResult{})
	var updated dto.Field
	require.Equal(t, http.StatusOK, send(http.MethodPut, field, args{"label": "People", "type": "text"}, &updated))
	assert.Equal(t, []string{"People", "text"}, []string{updated.Label, updated.Type})
	assert.Equal(t, map[string]interface{}{"tableUID": f.table.UID, "multiple": true}, fieldsOf(people)["Tasks"].Metadata, "the other side becomes a one-way relation")
	c.call("get_record", args{"recordUID": task.UID}, &linked)
	assert.Equal(t, "Ann", linked.Data[assignees.UID], "the values become the titles")
	require.Equal(t, http.StatusOK, send(http.MethodPut, field, args{"type": "relation", "metadata": args{"tableUID": people.UID, "multiple": false}}, &updated))
	var restored mcpRecord
	c.call("get_record", args{"recordUID": task.UID}, &restored)
	assert.Equal(t, []interface{}{ann.UID}, restored.Data[assignees.UID])
	require.Equal(t, http.StatusNoContent, send(http.MethodDelete, field, nil, nil))
	assert.NotContains(t, fieldsOf(f.table), "People")

	deleted := call(t, f.router, f.token, http.MethodDelete, f.base+"/tables/"+f.table.UID, "")
	require.Equal(t, http.StatusNoContent, deleted.Code)
	assert.Equal(t, "text", fieldsOf(people)["Tasks"].Type)
	c.call("get_record", args{"tableUID": people.UID, "recordUID": ann.UID}, &linked)
	assert.Equal(t, "Fix login", linked.Data[tasks.UID])
}

// TestFieldWriters restricts a field to the bots by the REST API and writes it by REST and by MCP.
func TestFieldWriters(t *testing.T) {
	ctx := context.Background()
	f := newMCPFixture(t)
	send := func(token, method, path string, body interface{}, out interface{}) (int, string) {
		t.Helper()
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		response := call(t, f.router, token, method, f.base+"/tables/"+f.table.UID+path, string(raw))
		if out != nil {
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &struct{ Data interface{} }{out}), response.Body.String())
		}
		return response.Code, response.Body.String()
	}
	var created []*dto.Field
	code, body := send(f.token, http.MethodPost, "/fields", args{"fields": []args{
		{"label": "Stage", "type": "text", "writers": []string{"workflow", "bot"}},
		{"label": "Scope", "type": "text", "writers": []string{"human", "bot", "workflow"}},
	}}, &created)
	require.Equal(t, http.StatusOK, code, body)
	stage, scope := created[0], created[1]
	assert.Equal(t, []db.WriterKind{db.WriterBot, db.WriterWorkflow}, stage.Writers)
	assert.Nil(t, scope.Writers)
	code, _ = send(f.token, http.MethodPost, "/fields", args{"fields": []args{{"label": "Other", "type": "text", "writers": []string{"robot"}}}}, nil)
	assert.Equal(t, http.StatusBadRequest, code)

	c := f.connect(f.botAll)
	task := c.createRecord(args{f.field.UID: "task", stage.UID: "working"})
	record := "/records/" + task.UID
	code, body = send(f.token, http.MethodPut, record, args{"data": args{f.field.UID: "task", stage.UID: "done"}}, nil)
	assert.Equal(t, http.StatusForbidden, code)
	assert.Contains(t, body, `The field \"Stage\" can only be written by others`)
	code, _ = send(f.token, http.MethodPut, record, args{"data": args{f.field.UID: "task"}}, nil)
	assert.Equal(t, http.StatusForbidden, code, "leaving the field out clears it")
	code, body = send(f.token, http.MethodPut, record, args{"data": args{f.field.UID: "renamed", stage.UID: "working"}}, nil)
	assert.Equal(t, http.StatusNoContent, code, body)
	code, _ = send(f.token, http.MethodPost, "/records/batch", args{"data": []args{{f.field.UID: "a"}, {stage.UID: "done"}}}, nil)
	assert.Equal(t, http.StatusForbidden, code)

	// Only the people who can manage the project change the writers, a bot can not even as a manager.
	require.NoError(t, db.ProjectMembers.Set(ctx, f.project.ID, f.bot.ID, db.ProjectRoleManager))
	editor := f.tokenOf(f.member("editor", db.ProjectRoleEditor), allScopes)
	for name, token := range map[string]string{"bot": f.botAll, "editor": editor} {
		code, body = send(token, http.MethodPut, "/fields/"+scope.UID, args{"writers": []string{"bot"}}, nil)
		assert.Equal(t, http.StatusForbidden, code, name)
		assert.Contains(t, body, "Only the people who can manage the base", name)
	}
	var updated dto.Field
	code, body = send(f.token, http.MethodPut, "/fields/"+scope.UID, args{"label": "Allowed", "writers": []string{"human"}}, &updated)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, "Allowed", updated.Label)
	assert.Equal(t, []db.WriterKind{db.WriterHuman}, updated.Writers)

	// Nothing is changed if any part of the update is refused, also not the linked table of a relation field.
	people, err := db.SLTables.Create(ctx, f.project.ID, db.CreateSLTableOptions{Name: "People"})
	require.NoError(t, err)
	_, err = db.SLFields.Create(ctx, db.CreateSLFieldOptions{SLTableID: people.ID, Label: "Name", Type: db.TextFieldType})
	require.NoError(t, err)
	code, body = send(f.token, http.MethodPost, "/fields", args{"fields": []args{{"label": "Owner", "type": "relation", "metadata": args{"tableUID": people.UID, "twoWay": true}}}}, &created)
	require.Equal(t, http.StatusOK, code, body)
	owner := created[0]
	writersOf := func(uid string) db.FieldWriters {
		t.Helper()
		var field db.SLField
		require.NoError(t, f.db.Where("uid = ?", uid).First(&field).Error)
		return field.Writers
	}
	peer, _ := owner.Metadata["peerFieldUID"].(string)
	require.NotEmpty(t, peer)
	for name, tc := range map[string]struct {
		uid  string
		data args
		code int
	}{
		"a taken label":           {stage.UID, args{"label": "Allowed"}, http.StatusConflict},
		"an unknown type":         {stage.UID, args{"type": "robot"}, http.StatusBadRequest},
		"no linked table":         {stage.UID, args{"type": "relation", "metadata": args{"tableUID": "tblMissing"}}, http.StatusBadRequest},
		"a relation, its label":   {owner.UID, args{"label": "Allowed"}, http.StatusConflict},
		"a relation, its table":   {owner.UID, args{"metadata": args{"tableUID": "tblMissing"}}, http.StatusBadRequest},
		"a relation, unknown one": {owner.UID, args{"writers": []string{"robot"}, "label": "Renamed"}, http.StatusBadRequest},
	} {
		before := writersOf(tc.uid)
		code, body = send(f.token, http.MethodPut, "/fields/"+tc.uid, lo.Assign(args{"writers": []string{"human"}}, tc.data), nil)
		assert.Equal(t, tc.code, code, "%s: %s", name, body)
		assert.Equal(t, before, writersOf(tc.uid), name)
	}
	assert.Empty(t, writersOf(peer))
	code, body = send(f.token, http.MethodPut, "/fields/"+owner.UID, args{"label": "Owners", "writers": []string{"human", "bot"}}, &updated)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, "Owners", updated.Label)
	assert.Equal(t, []db.WriterKind{db.WriterHuman, db.WriterBot}, updated.Writers)
	assert.Equal(t, writersOf(owner.UID), writersOf(peer), "both hold the same links")
	code, body = send(f.token, http.MethodPut, "/fields/"+owner.UID, args{}, &updated)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, "Owners", updated.Label)
	// Detaching the peer while changing writers leaves the detached peer as it was.
	code, body = send(f.token, http.MethodPut, "/fields/"+owner.UID, args{"metadata": args{"tableUID": people.UID, "twoWay": false}, "writers": []string{"bot"}}, &updated)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, []db.WriterKind{db.WriterBot}, updated.Writers)
	assert.Equal(t, db.FieldWriters{db.WriterHuman, db.WriterBot}, writersOf(peer))
	// Adding a peer while changing writers gives the new peer the same writers.
	code, body = send(f.token, http.MethodPut, "/fields/"+owner.UID, args{"metadata": args{"tableUID": people.UID, "twoWay": true}, "writers": []string{"human", "bot"}}, &updated)
	require.Equal(t, http.StatusOK, code, body)
	peer2, _ := updated.Metadata["peerFieldUID"].(string)
	require.NotEmpty(t, peer2)
	assert.Equal(t, db.FieldWriters{db.WriterHuman, db.WriterBot}, writersOf(peer2))
	// Converting a two-way relation while changing writers leaves the detached peer as it was.
	code, body = send(f.token, http.MethodPut, "/fields/"+owner.UID, args{"type": "text", "writers": []string{"bot"}}, &updated)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, "text", updated.Type)
	assert.Equal(t, []db.WriterKind{db.WriterBot}, updated.Writers)
	assert.Equal(t, db.FieldWriters{db.WriterHuman, db.WriterBot}, writersOf(peer2))
	code, body = send(f.token, http.MethodDelete, "/fields/"+owner.UID, nil, nil)
	require.Equal(t, http.StatusNoContent, code, body)

	assert.Equal(t, `The field "Allowed" can only be written by others`, c.fail("update_record", args{"recordUID": task.UID, "data": args{scope.UID: "all"}, "idempotencyKey": newKey()}))
	var schema struct {
		Fields []struct {
			Label    string
			ReadOnly bool
			Writers  []string
		}
	}
	c.call("get_table_schema", nil, &schema)
	readOnly := map[string]bool{}
	for _, field := range schema.Fields {
		readOnly[field.Label] = field.ReadOnly
	}
	assert.Equal(t, map[string]bool{"Title": false, "Stage": false, "Allowed": true}, readOnly)
}

func TestPatchRecord(t *testing.T) {
	ctx := context.Background()
	f := newMCPFixture(t)
	table := f.base + "/tables/" + f.table.UID
	response := call(t, f.router, f.token, http.MethodPost, table+"/fields", `{"fields":[{"label":"Note","type":"text"},{"label":"Stage","type":"text","writers":["bot"]}]}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var created struct{ Data []*dto.Field }
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &created))
	title, note, stage := f.field.UID, created.Data[0].UID, created.Data[1].UID
	task := f.connect(f.botAll).createRecord(args{title: "task", note: "keep", stage: "queued"})
	patch := func(token string, data args, header ...string) (int, string) {
		t.Helper()
		raw, err := json.Marshal(args{"data": data})
		require.NoError(t, err)
		response := call(t, f.router, token, http.MethodPatch, table+"/records/"+task.UID, string(raw), header...)
		return response.Code, response.Body.String()
	}
	stored := func() map[string]interface{} {
		record, err := db.SLRecords.GetByUID(ctx, f.table.ID, task.UID)
		require.NoError(t, err)
		data := map[string]interface{}{}
		require.NoError(t, json.Unmarshal(record.Data, &data))
		return data
	}
	_, head := f.events(f.botEvents, "")

	code, body := patch(f.botAll, args{stage: "working"}, "Idempotency-Key", "patch-1")
	require.Equal(t, http.StatusNoContent, code, body)
	assert.Equal(t, map[string]interface{}{title: "task", note: "keep", stage: "working"}, stored(), "the others stay")
	code, _ = patch(f.token, args{title: "renamed", note: nil})
	assert.Equal(t, http.StatusNoContent, code, "a person need not know the stage")
	assert.Equal(t, map[string]interface{}{title: "renamed", stage: "working"}, stored())
	code, _ = patch(f.botAll, args{stage: "review"})
	assert.Equal(t, http.StatusNoContent, code)
	before, err := db.SLRecords.GetByUID(ctx, f.table.ID, task.UID)
	require.NoError(t, err)
	for _, data := range []args{{}, {title: "renamed"}} {
		code, _ = patch(f.token, data)
		assert.Equal(t, http.StatusNoContent, code)
	}
	after, err := db.SLRecords.GetByUID(ctx, f.table.ID, task.UID)
	require.NoError(t, err)
	assert.Equal(t, before, after, "whoever changed it last stays so")
	code, _ = patch(f.botAll, args{stage: "working"}, "Idempotency-Key", "patch-1")
	assert.Equal(t, http.StatusNoContent, code)
	assert.Equal(t, map[string]interface{}{title: "renamed", stage: "review"}, stored(), "a late retry does not bring the old value back")
	page := f.read(f.botEvents, head.Data.Next)
	require.Len(t, page.Data.Events, 3)
	assert.Equal(t, "Stage: queued → working", page.Data.Events[0].Summary)
	assert.Equal(t, "Title: task → renamed; Note: keep → ∅", page.Data.Events[1].Summary)

	code, body = patch(f.token, args{stage: "done"})
	assert.Equal(t, http.StatusForbidden, code)
	assert.Contains(t, body, `The field \"Stage\" can only be written by others`)
	code, _ = patch(f.botAll, args{"fldnone": "x"})
	assert.Equal(t, http.StatusBadRequest, code)
	code, _ = patch(f.tokenOf(f.member("viewer", db.ProjectRoleViewer), allScopes), args{title: "x"})
	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, http.StatusNotFound, call(t, f.router, f.botAll, http.MethodPatch, table+"/records/recnone", `{"data":{}}`).Code)
	assert.Equal(t, map[string]interface{}{title: "renamed", stage: "review"}, stored())
}

// TestUIDsOfOtherProjects reads and writes a record and a field, whose UIDs are also those of older ones in another project.
func TestUIDsOfOtherProjects(t *testing.T) {
	sso.SetKey([]byte("0123456789abcdef0123456789abcdef"))
	t.Cleanup(func() { sso.SetKey(nil) })
	ctx := context.Background()
	f := newMCPFixture(t)
	settings, err := db.Settings.GetSystem(ctx)
	require.NoError(t, err)
	settings.NetworkAllowlist = []string{"127.0.0.1"}
	require.NoError(t, db.Settings.SaveSystem(ctx, *settings))
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("hello")) }))
	t.Cleanup(service.Close)

	other, err := db.SLTables.Create(ctx, f.projects[1].ID, db.CreateSLTableOptions{Name: "Private"})
	require.NoError(t, err)
	olderField, err := db.SLFields.Create(ctx, db.CreateSLFieldOptions{SLTableID: other.ID, Label: "Secret", Type: db.TextFieldType})
	require.NoError(t, err)
	older, err := db.SLRecords.Create(ctx, other.ID, json.RawMessage(`{"`+olderField.UID+`":"private"}`), db.SLRecordWriter{})
	require.NoError(t, err)
	note := f.addField("Note", db.TextFieldType, nil)
	c := f.connect(f.botAll)
	task := c.createRecord(args{f.field.UID: "mine"})
	require.NoError(t, f.db.Model(olderField).Update("uid", note.UID).Error)
	require.NoError(t, f.db.Model(older).Update("uid", task.UID).Error)

	record := f.base + "/tables/" + f.table.UID + "/records/" + task.UID
	require.Equal(t, http.StatusNoContent, call(t, f.router, f.token, http.MethodPatch, record, `{"data":{"`+note.UID+`":"patched"}}`).Code)
	var read mcpRecord
	c.call("get_record", args{"recordUID": task.UID}, &read)
	assert.Equal(t, map[string]interface{}{f.field.UID: "mine", note.UID: "patched"}, read.Data)
	c.call("update_record", args{"recordUID": task.UID, "data": args{note.UID: "updated"}, "idempotencyKey": newKey()}, &mcpRecordResult{})
	response := call(t, f.router, f.token, http.MethodGet, record, "")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"updated"`)
	require.Equal(t, http.StatusOK, call(t, f.router, f.token, http.MethodPost, record+"/comments", `{"body":"hello"}`).Code)

	field := f.base + "/tables/" + f.table.UID + "/fields/" + note.UID
	response = call(t, f.router, f.token, http.MethodPut, field, `{"label":"Remark"}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"label":"Remark"`)

	raw, _ := json.Marshal(args{"type": "http", "name": "Tracker", "data": args{"auth": "bearer", "hosts": "127.0.0.1", "methods": []string{"GET"}, "scheme": "any", "bots": []int64{f.bot.ID}}, "secrets": args{"token": "x"}})
	response = call(t, f.router, "session:"+f.session, http.MethodPost, f.base+"/credentials", string(raw))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var credential struct{ Data dto.Credential }
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &credential))
	raw, _ = json.Marshal(args{"tableUID": f.table.UID, "recordUID": task.UID, "url": service.URL})
	response = call(t, f.router, f.botAll, http.MethodPost, f.base+"/credentials/"+credential.Data.UID+"/requests", string(raw))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "hello")

	// The older ones are as they were.
	kept, err := db.SLRecords.GetByID(ctx, older.ID)
	require.NoError(t, err)
	assert.Contains(t, string(kept.Data), "private")
	keptField, err := db.SLFields.GetByID(ctx, olderField.ID)
	require.NoError(t, err)
	assert.Equal(t, "Secret", keptField.Label)
}
