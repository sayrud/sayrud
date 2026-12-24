package route

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dto"
)

func TestRequests(t *testing.T) {
	ctx := context.Background()
	f := newMCPFixture(t)
	viewer := f.member("viewer", db.ProjectRoleViewer)
	viewerToken, strangerToken := f.tokenOf(viewer, allScopes), f.tokenOf(f.member("stranger", ""), allScopes)
	option := func(uid, name string) args { return args{"uid": uid, "name": name, "color": 1} }
	stage, err := db.SLFields.Create(ctx, db.CreateSLFieldOptions{SLTableID: f.table.ID, UID: "fldStage00", Label: "Stage", Type: db.SingleSelectFieldType, Position: 1, Role: db.FieldRoleStage,
		Writers: db.FieldWriters{db.WriterBot}, Metadata: map[string]interface{}{
			"options": []args{option("optWorking", "Working"), option("optEnded", "Ended")},
			"actions": []args{{"uid": "actStop", "name": "Stop", "confirm": "Really?", "options": []string{"optWorking"}}},
		}})
	require.NoError(t, err)
	agent, err := db.SLFields.Create(ctx, db.CreateSLFieldOptions{SLTableID: f.table.ID, UID: "fldAgent00", Label: "Agent", Type: db.MemberFieldType, Position: 2, Role: db.FieldRoleAgent})
	require.NoError(t, err)
	c := f.connect(f.botAll)
	task := c.createRecord(args{f.field.UID: "task", stage.UID: "optWorking", agent.UID: []int64{f.bot.ID}})
	table := f.base + "/tables/" + f.table.UID
	send := func(token, method, path string, body, out interface{}, header ...string) (int, string) {
		t.Helper()
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		response := call(t, f.router, token, method, path, string(raw), header...)
		if out != nil {
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &struct{ Data interface{} }{out}))
		}
		return response.Code, response.Body.String()
	}
	requests := table + "/records/" + task.UID + "/requests"
	marks := func() (dto.RecordCommentCountsResp, *db.RecordRequest) {
		t.Helper()
		var counts dto.RecordCommentCountsResp
		send(viewerToken, http.MethodGet, table+"/comment-counts", nil, &counts)
		var record dto.Record
		send(viewerToken, http.MethodGet, table+"/records/"+task.UID, nil, &record)
		return counts, record.Request
	}

	// A viewer asks to stop the task, and the retry of the call asks only once.
	position := f.read(f.botEvents, "").Data.Next
	var request db.RecordRequest
	header := []string{"Idempotency-Key", newKey()}
	for range 2 {
		send(viewerToken, http.MethodPost, requests, args{"fieldUID": stage.UID, "actionUID": "actStop"}, &request, header...)
	}
	assert.Equal(t, []interface{}{"Stop", viewer.ID}, []interface{}{request.Name, request.By.UserID})
	counts, onRecord := marks()
	assert.Equal(t, "actStop", counts.Requests[task.UID].ActionUID)
	assert.Empty(t, counts.Counts)
	assert.Equal(t, "Stop", onRecord.Name)
	send(f.token, http.MethodPost, requests, args{"fieldUID": stage.UID, "value": "optEnded"}, &request)
	assert.Equal(t, "optEnded", request.Value)

	var events struct{ Events []*dto.Event }
	c.call("read_events", args{"after": position, "types": []string{"record.*"}}, &events)
	require.Len(t, events.Events, 2)
	stop, move := events.Events[0], events.Events[1]
	assert.Equal(t, []interface{}{"record.action", "Asked for the action: Stop", []int64{f.bot.ID}, "human"}, []interface{}{stop.Type, stop.Summary, stop.Addressed, stop.Actor.Kind})
	assert.Equal(t, &dto.EventAction{FieldUID: stage.UID, FieldLabel: "Stage", ActionUID: "actStop", Name: "Stop"}, stop.Action)
	assert.Equal(t, "Asked for a change: Stage → Ended", move.Summary)
	assert.JSONEq(t, `"optEnded"`, string(move.Action.Value))
	assert.Equal(t, http.StatusOK, call(t, f.router, viewerToken, http.MethodGet, "/_"+stop.Ref, "").Code, "ref reads the record")

	for name, tc := range map[string]struct {
		token  string
		in     args
		status int
	}{
		"an unknown field":  {viewerToken, args{"fieldUID": "fldNothing", "actionUID": "actStop"}, http.StatusBadRequest},
		"an unknown action": {viewerToken, args{"fieldUID": stage.UID, "actionUID": "actNothing"}, http.StatusBadRequest},
		"the current value": {viewerToken, args{"fieldUID": stage.UID, "value": "optWorking"}, http.StatusConflict},
		"a stranger":        {strangerToken, args{"fieldUID": stage.UID, "actionUID": "actStop"}, http.StatusForbidden},
	} {
		code, body := send(tc.token, http.MethodPost, requests, tc.in, nil)
		assert.Equal(t, tc.status, code, name+": "+body)
	}

	// The agent ends the task, which no longer offers to stop.
	c.call("write_report", args{"recordUID": task.UID, "status": "ended", "outcome": "stopped", "body": "stopped as asked", "idempotencyKey": newKey()}, &struct{}{})
	counts, onRecord = marks()
	assert.Empty(t, counts.Requests)
	assert.Nil(t, onRecord)
	code, body := send(viewerToken, http.MethodPost, requests, args{"fieldUID": stage.UID, "actionUID": "actStop"}, nil)
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, body, "no longer available")

	// The actions of a field are checked over REST too.
	code, body = send(f.token, http.MethodPost, table+"/fields", args{"fields": []args{{"label": "X", "type": "single_select", "metadata": args{"options": []args{}, "actions": []args{{"uid": "act1"}}}}}}, nil)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body, "An action needs a name")
}
