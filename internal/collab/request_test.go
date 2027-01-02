package collab

import (
	"strings"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/db"
)

// newRequestFixture has the tasks with an agent, whose stage offers to stop them at any time and to retry the blocked ones.
func newRequestFixture(t *testing.T) *attentionFixture {
	f := newAttentionFixture(t)
	fields, err := db.NewSLFieldsStore(f.db).ListByTableID(f.ctx, f.tasks.ID)
	require.NoError(t, err)
	metadata := lo.Assign(fields.ByRole(db.FieldRoleStage).Metadata.Data().(map[string]interface{}), map[string]interface{}{"actions": []interface{}{
		map[string]interface{}{"uid": "actStop", "name": "Stop", "icon": "stop", "confirm": "Really?"},
		map[string]interface{}{"uid": "actRetry", "name": "Retry", "options": []interface{}{"optBlocked"}},
	}})
	f.commit(f.tasks,
		Action{Action: ActionSetField, FieldUID: roleField(db.FieldRoleStage), Field: &FieldAttrs{Metadata: metadata}},
		Action{Action: ActionAddField, FieldUID: roleField(db.FieldRoleAgent), Field: &FieldAttrs{Label: lo.ToPtr("Agent"), Type: lo.ToPtr("member"), Role: db.FieldRoleAgent}},
		Action{Action: ActionSetRecord, RecordUID: recordUID("t1"), Values: map[string]interface{}{roleField(db.FieldRoleAgent): userValue(f.bot)}},
	)
	_, err = f.report(db.ReportProgress, "started")
	require.NoError(t, err)
	f.log.next()
	return f
}

func (f *attentionFixture) request(input RequestInput) (*db.RecordRequest, error) {
	f.t.Helper()
	input.FieldUID = lo.CoalesceOrEmpty(input.FieldUID, roleField(db.FieldRoleStage))
	return f.hub.Request(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: f.ann.ID}, input)
}

func TestRequests(t *testing.T) {
	f := newRequestFixture(t)
	workflows := &recordingWorkflows{}
	f.hub.SetWorkflowHooks(workflows)
	before := f.record("t1")
	request, err := f.request(RequestInput{ActionUID: "actStop", Value: "optEnded"})
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), request.CreatedAt, time.Minute)
	assert.Equal(t, &db.RecordRequest{FieldUID: roleField(db.FieldRoleStage), ActionUID: "actStop", Name: "Stop", By: db.SLRecordWriter{UserID: f.ann.ID}, CreatedAt: request.CreatedAt}, request)
	after := f.record("t1")
	assert.Equal(t, request.CreatedAt.UnixMicro(), after.Request.CreatedAt.UnixMicro())
	assert.Equal(t, []interface{}{string(before.Data), before.UpdatedAt, before.UpdatedByID}, []interface{}{string(after.Data), after.UpdatedAt, after.UpdatedByID}, "the record is not changed")
	assert.Empty(t, workflows.take())
	events := f.log.next()
	require.Equal(t, []string{db.EventRecordAction}, eventTypes(events))
	assert.Equal(t, []interface{}{recordUID("t1"), db.EventActorHuman, f.ann.ID, []int64{f.bot.ID}}, []interface{}{events[0].RecordUID, events[0].ActorKind, events[0].ActorUserID, []int64(events[0].Addressed)})
	assert.Equal(t, &db.ProjectEventAction{FieldUID: roleField(db.FieldRoleStage), FieldLabel: "stage", ActionUID: "actStop", Name: "Stop"}, eventData(t, events[0]).Action)

	// A newer request replaces it, here for another stage by moving the card.
	request, err = f.request(RequestInput{Value: "optEnded"})
	require.NoError(t, err)
	assert.Equal(t, []interface{}{"", "optEnded", "optEnded"}, []interface{}{request.ActionUID, request.Value, request.Name})
	assert.Equal(t, "optEnded", f.record("t1").Request.Value)
	assert.Equal(t, "optEnded", eventData(t, f.log.next()[0]).Action.Value)

	for name, tc := range map[string]struct {
		input RequestInput
		err   error
	}{
		"an unknown field":     {RequestInput{FieldUID: "fldNothing", ActionUID: "actStop"}, ErrInvalidRequest},
		"an unknown action":    {RequestInput{ActionUID: "actNothing"}, ErrInvalidRequest},
		"nothing":              {RequestInput{}, ErrInvalidRequest},
		"an unknown option":    {RequestInput{Value: "optNothing"}, ErrInvalidRequest},
		"for another stage":    {RequestInput{ActionUID: "actRetry"}, ErrActionUnavailable},
		"the current stage":    {RequestInput{Value: "optWorking"}, ErrActionUnavailable},
		"an action of a text":  {RequestInput{FieldUID: taskTitle[:10], ActionUID: "actStop"}, ErrInvalidRequest},
		"a value of the wrong": {RequestInput{Value: []interface{}{"optEnded"}}, ErrInvalidRequest},
	} {
		_, err := f.request(tc.input)
		assert.ErrorIs(t, err, tc.err, name)
	}
	assert.Empty(t, f.log.next())

	f.commit(f.tasks, Action{Action: ActionDeleteRecords, RecordUIDs: []string{recordUID("t1")}})
	_, err = f.hub.Request(f.ctx, f.project, f.tasks, after, Origin{UserID: f.ann.ID}, RequestInput{FieldUID: roleField(db.FieldRoleStage), ActionUID: "actStop"})
	assert.ErrorIs(t, err, db.ErrSLRecordNotFound)
}

func TestRequestAnswered(t *testing.T) {
	f := newRequestFixture(t)
	stop := func() {
		t.Helper()
		_, err := f.request(RequestInput{ActionUID: "actStop"})
		require.NoError(t, err)
	}
	pending := func() bool { return f.record("t1").Request != nil }

	// The agent goes on working and the people talk, which answers nothing.
	stop()
	_, err := f.report(db.ReportProgress, "half done")
	require.NoError(t, err)
	assert.True(t, pending())
	f.comment(f.ann, "please")
	assert.True(t, pending())
	require.NoError(t, f.as(f.ann, db.ProjectRoleEditor, f.tasks, Action{Action: ActionSetRecord, RecordUID: recordUID("t1"), Values: map[string]interface{}{taskTitle[:10]: "renamed"}}))
	assert.True(t, pending())

	for name, answer := range map[string]func() error{
		"the stage changes": func() error {
			_, err := f.report(db.ReportBlocked, "stopped")
			return err
		},
		"a comment of the bot": func() error {
			f.comment(f.bot, "I can not stop now")
			return nil
		},
		"a comment of a workflow": func() error {
			_, err := f.hub.CreateComment(f.ctx, f.project, f.tasks, f.record("t1"), Origin{WorkflowID: 7}, CommentOptions{Body: "done"})
			return err
		},
		"a question": func() error {
			_, err := f.close(Origin{UserID: f.bot.ID}, f.ask("Really?", planInput()), 0)
			return err
		},
		"another stage by a workflow": func() error {
			return f.hub.Batch(f.ctx, f.project, []*db.SLTable{f.tasks}, BatchOptions{Origin: Origin{WorkflowID: 7}}, func(b *Batch) error {
				_, err := b.UpdateRecord(f.tasks, recordUID("t1"), func(data map[string]interface{}) map[string]interface{} {
					data[roleField(db.FieldRoleStage)] = lo.Ternary(data[roleField(db.FieldRoleStage)] == "optWaiting", "optWorking", "optWaiting")
					return data
				})
				return err
			})
		},
	} {
		stop()
		require.True(t, pending(), name)
		require.NoError(t, answer(), name)
		assert.False(t, pending(), name)
	}

	_, err = f.report(db.ReportBlocked, "no access")
	require.NoError(t, err)
	request, err := f.request(RequestInput{ActionUID: "actRetry"})
	require.NoError(t, err)
	assert.Equal(t, "Retry", request.Name)
	_, err = f.report(db.ReportProgress, "again")
	require.NoError(t, err)
	assert.False(t, pending(), "progress answers it by the stage")
}

func TestRequestMessages(t *testing.T) {
	f := newRequestFixture(t)
	member := &Client{hub: f.hub, project: f.project, projectUID: f.project.UID, userID: f.ben.ID, out: make(chan []byte, 20), tables: map[string]*db.SLTable{f.tasks.UID: f.tasks}}
	visitor := &Client{hub: f.hub, project: f.project, projectUID: f.project.UID, share: &ShareSession{}, out: make(chan []byte, 20), tables: map[string]*db.SLTable{f.tasks.UID: f.tasks}}
	f.hub.projects[f.project.UID] = map[*Client]struct{}{member: {}, visitor: {}}
	received := func(c *Client) string {
		t.Helper()
		for {
			select {
			case raw := <-c.out:
				if message := string(raw); strings.HasPrefix(message, `{"type":"REQUEST_CHANGED`) {
					return message
				}
			default:
				return ""
			}
		}
	}
	_, err := f.request(RequestInput{ActionUID: "actStop"})
	require.NoError(t, err)
	assert.Contains(t, received(member), `"recordUID":"`+recordUID("t1")+`","request":{"fieldUID":"`+roleField(db.FieldRoleStage)+`","actionUID":"actStop","name":"Stop"`)
	_, err = f.report(db.ReportReady, "stopped")
	require.NoError(t, err)
	assert.Contains(t, received(member), `"recordUID":"`+recordUID("t1")+`"}`, "answered")
	assert.Empty(t, received(visitor))
}

func TestFieldActionsChecked(t *testing.T) {
	f := newRequestFixture(t)
	for name, actions := range map[string]interface{}{
		"not a list":  "stop",
		"no name":     []interface{}{map[string]interface{}{"uid": "act1", "name": " "}},
		"no UID":      []interface{}{map[string]interface{}{"name": "Stop"}},
		"not unique":  []interface{}{map[string]interface{}{"uid": "act1", "name": "Stop"}, map[string]interface{}{"uid": "act1", "name": "Retry"}},
		"too many":    lo.Times(11, func(i int) interface{} { return map[string]interface{}{"uid": string(rune('a' + i)), "name": "Stop"} }),
		"a long name": []interface{}{map[string]interface{}{"uid": "act1", "name": lo.RandomString(51, lo.LettersCharset)}},
	} {
		err := f.as(f.owner, db.ProjectRoleManager, f.tasks, Action{Action: ActionSetField, FieldUID: roleField(db.FieldRoleStage), Field: &FieldAttrs{Metadata: map[string]interface{}{"options": []interface{}{}, "actions": actions}}})
		var opErr *OperationError
		require.True(t, errors.As(err, &opErr), name)
		assert.Equal(t, "field::invalid_actions", opErr.Key, name)
	}
}
