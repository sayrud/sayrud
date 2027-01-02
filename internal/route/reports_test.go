package route

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dto"
)

func TestAgentTasks(t *testing.T) {
	ctx := context.Background()
	f := newMCPFixture(t)
	send := func(token, method, path string, body, out interface{}, header ...string) (int, string) {
		t.Helper()
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		response := call(t, f.router, token, method, f.base+"/tables/"+f.table.UID+path, string(raw), header...)
		if out != nil {
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &struct{ Data interface{} }{out}), response.Body.String())
		}
		return response.Code, response.Body.String()
	}

	bots := []string{"bot", "workflow"}
	stages := args{"default": "optQueued", "options": []args{{"uid": "optQueued", "name": "Queued"}, {"uid": "optReview", "name": "Review"}, {"uid": "optEnded", "name": "Ended"}}}
	var created []*dto.Field
	code, body := send(f.token, http.MethodPost, "/fields", args{"fields": []args{
		{"label": "Stage", "type": "single_select", "metadata": stages, "writers": bots, "role": "stage"},
		{"label": "Report", "type": "long_text", "writers": bots, "role": "report"},
		{"label": "Agent", "type": "member", "metadata": args{"multiple": false, "botsOnly": true, "default": []int64{f.bot.ID}}, "role": "agent"},
		{"label": "Requester", "type": "member", "metadata": args{"multiple": false, "default": []string{"@me"}}, "role": "requester"},
		{"label": "Watchers", "type": "member", "metadata": args{"multiple": true}, "role": "watchers"},
	}}, &created)
	require.Equal(t, http.StatusOK, code, body)
	stage, latest, agent, requester, watchers := created[0].UID, created[1].UID, created[2].UID, created[3].UID, created[4].UID
	assert.Equal(t, db.FieldRoleStage, created[0].Role)
	code, body = send(f.token, http.MethodPost, "/fields", args{"fields": []args{{"label": "Other", "type": "text", "role": "stage"}}}, nil)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body, "The role does not match the field type")

	c := f.connect(f.botAll)
	var schema struct {
		Fields []struct {
			Label, Role string
			BotsOnly    bool
		}
	}
	c.call("get_table_schema", nil, &schema)
	assert.Equal(t, "stage", schema.Fields[1].Role)
	assert.True(t, schema.Fields[3].BotsOnly)

	// The defaults of the web app apply to the records of the agents, unless they are given.
	task := c.createRecord(args{f.field.UID: "task"})
	assert.Equal(t, map[string]interface{}{f.field.UID: "task", stage: "optQueued", agent: []interface{}{float64(f.bot.ID)}, requester: []interface{}{float64(f.bot.ID)}}, task.Data)
	other := c.createRecord(args{f.field.UID: "other", requester: []int64{f.owner.ID}, agent: nil})
	assert.Equal(t, map[string]interface{}{f.field.UID: "other", stage: "optQueued", requester: []interface{}{float64(f.owner.ID)}}, other.Data)
	assert.Equal(t, `Only bots can be chosen in this member field (field "Agent")`, c.fail("create_record", args{"data": args{agent: []int64{f.owner.ID}}, "idempotencyKey": newKey()}))
	code, body = send(f.token, http.MethodPost, "/records", args{"data": args{agent: []int64{f.owner.ID}}}, nil)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body, "Only bots can be chosen in this member field")

	position := f.read(f.botEvents, "").Data.Next
	key := newKey()
	report := args{"recordUID": task.UID, "status": "ready", "body": "**Done**, please review", "url": "https://github.com/acme/app/pull/1", "idempotencyKey": key}
	var posted mcpCommentResult
	c.call("write_report", report, &posted)
	assert.Equal(t, &db.CommentReport{Status: db.ReportReady, URL: "https://github.com/acme/app/pull/1"}, posted.Result.Report)
	id := posted.Result.ID
	c.call("write_report", report, &posted)
	assert.True(t, posted.Replayed)
	assert.Equal(t, id, posted.Result.ID)
	stored := func() map[string]interface{} {
		record, err := db.SLRecords.GetByUID(ctx, f.table.ID, task.UID)
		require.NoError(t, err)
		return dto.ToRecord(f.table, record).Data
	}
	assert.Equal(t, "optReview", stored()[stage])
	assert.Equal(t, "**Done**, please review", stored()[latest])

	comments := "/records/" + task.UID + "/comments"
	comment := func(status string) args {
		return args{"kind": "report", "body": "over", "report": args{"status": status}}
	}
	var written collab.Comment
	header := []string{"Idempotency-Key", newKey()}
	for range 2 {
		code, body = send(f.botAll, http.MethodPost, comments, comment("ended"), &written, header...)
		require.Equal(t, http.StatusOK, code, body)
	}
	assert.Equal(t, db.TaskOutcomeCompleted, written.Report.Outcome)
	assert.Equal(t, "optEnded", stored()[stage])

	for _, tc := range []struct {
		token  string
		in     args
		status int
		want   string
	}{
		{f.token, comment("ready"), http.StatusForbidden, "Only bots write reports"},
		{f.botAll, comment("done"), http.StatusBadRequest, "The status, the outcome or the link of the report is invalid"},
		{f.botAll, args{"kind": "report", "body": "x"}, http.StatusBadRequest, "The status, the outcome or the link of the report is invalid"},
		{f.botAll, lo.Assign(comment("ready"), args{"replyToId": id}), http.StatusBadRequest, "The status, the outcome or the link of the report is invalid"},
		{f.botAll, lo.Assign(comment("ready"), args{"kind": "comment"}), http.StatusBadRequest, "The status, the outcome or the link of the report is invalid"},
	} {
		code, body = send(tc.token, http.MethodPost, comments, tc.in, nil)
		assert.Equal(t, tc.status, code, "%v", tc.in)
		assert.Contains(t, body, tc.want, "%v", tc.in)
	}
	code, body = send(f.botAll, http.MethodPut, fmt.Sprintf("%s/%d", comments, id), args{"body": "edited"}, nil)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body, "questions and answers can not be edited")
	require.NoError(t, db.ProjectMembers.Set(ctx, f.project.ID, f.bot.ID, db.ProjectRoleViewer))
	code, _ = send(f.botAll, http.MethodPost, comments, comment("ready"), nil)
	assert.Equal(t, http.StatusForbidden, code, "a report changes the record")
	require.NoError(t, db.ProjectMembers.Set(ctx, f.project.ID, f.bot.ID, db.ProjectRoleEditor))
	assert.Equal(t, "optEnded", stored()[stage])

	// The report tells the stage and the text once in the timeline, and the events carry its status.
	var timeline struct {
		Items []struct {
			Type    string
			Comment *struct{ Report *db.CommentReport }
			Change  *struct{ FieldLabel string }
		}
	}
	c.call("get_record_timeline", args{"recordUID": task.UID, "order": "asc"}, &timeline)
	lines := make([]string, 0, len(timeline.Items))
	for _, item := range timeline.Items {
		switch {
		case item.Comment != nil:
			lines = append(lines, string(item.Comment.Report.Status))
		case item.Change != nil && item.Change.FieldLabel != "":
			lines = append(lines, item.Change.FieldLabel)
		}
	}
	assert.Equal(t, []string{"ready", "Stage", "ended", "Stage"}, lines)
	var events struct {
		Events []struct {
			Type    string
			Comment *struct{ Report *db.CommentReport }
		}
	}
	c.call("read_events", args{"after": position, "types": []string{"comment.*"}}, &events)
	require.Len(t, events.Events, 2)
	assert.Equal(t, db.ReportReady, events.Events[0].Comment.Report.Status)

	// The tasks of the owner: asked for, or watched.
	watched := c.createRecord(args{f.field.UID: "watched", watchers: []int64{f.owner.ID}})
	mine := []args{
		{"fieldUID": stage, "operation": "neq", "value": "optEnded"},
		{"fieldUID": requester, "operation": "in", "value": fmt.Sprintf(`["%d"]`, f.owner.ID), "or": []args{{"fieldUID": watchers, "operation": "in", "value": fmt.Sprintf(`["%d"]`, f.owner.ID)}}},
	}
	var found struct{ Records []struct{ UID string } }
	c.call("query_records", args{"filter": mine}, &found)
	assert.Equal(t, []string{watched.UID, other.UID}, lo.Map(found.Records, func(r struct{ UID string }, _ int) string { return r.UID }))
	code, body = send(f.token, http.MethodPost, "/records/query", args{"filter": mine}, &found)
	require.Equal(t, http.StatusOK, code, body)
	assert.Len(t, found.Records, 2)
	mine[1]["or"] = []args{{"fieldUID": "fldmissing", "operation": "empty"}}
	assert.Equal(t, `The field does not exist (field "fldmissing")`, c.fail("query_records", args{"filter": mine}))
}
