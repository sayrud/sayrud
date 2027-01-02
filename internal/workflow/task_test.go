package workflow

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/db"
)

// taskFixture turns the leads into tasks of the agent, with the fields of the template in the frontend.
type taskFixture struct {
	*waitFixture
	stage, requester, progressAt, stalled *db.SLField
}

func newTaskFixture(t *testing.T) *taskFixture {
	f := &taskFixture{waitFixture: newWaitFixture(t)}
	field := func(role db.FieldRole, typ db.SLFieldType, metadata map[string]interface{}) *db.SLField {
		created, err := db.NewSLFieldsStore(f.db).Create(f.ctx, db.CreateSLFieldOptions{SLTableID: f.table.ID, Label: string(role), Type: typ, Role: role, Position: 10, Metadata: metadata})
		require.NoError(t, err)
		return created
	}
	f.stage = field(db.FieldRoleStage, db.SingleSelectFieldType, map[string]interface{}{"options": lo.Map(
		[]db.TaskStage{db.TaskStageQueued, db.TaskStageWorking, db.TaskStageAnswer, db.TaskStageReview, db.TaskStageFailed, db.TaskStageEnded}, func(s db.TaskStage, _ int) interface{} {
			return map[string]interface{}{"uid": string(s), "name": strings.TrimPrefix(string(s), "opt"), "color": 1.0}
		})})
	f.requester = field(db.FieldRoleRequester, db.MemberFieldType, map[string]interface{}{"multiple": true})
	f.progressAt = field(db.FieldRoleProgressAt, db.DateTimeFieldType, map[string]interface{}{"with_time": true})
	f.stalled = field(db.FieldRoleStalled, db.FormulaFieldType, map[string]interface{}{"exp": fmt.Sprintf(`DATEDIF({%s}, NOW(), "H")`, f.progressAt.UID)})
	return f
}

// task creates a task of the agent and of Ann, which went on the time ago.
func (f *taskFixture) task(stage db.TaskStage, ago time.Duration, values map[string]interface{}) string {
	return f.create(f.t, lo.Assign(map[string]interface{}{
		f.stage.UID: string(stage), f.progressAt.UID: time.Now().Add(-ago).UTC().Format(time.RFC3339),
		f.agent.UID: []interface{}{float64(f.bot.ID)}, f.requester.UID: []interface{}{float64(f.ann.ID)},
	}, values))
}

func (f *taskFixture) fields() []*db.SLField {
	fields, err := db.NewSLFieldsStore(f.db).ListByTableID(f.ctx, f.table.ID)
	require.NoError(f.t, err)
	return fields
}

// remind publishes the template, which has looked for the due tasks since three hours ago.
func (f *taskFixture) remind(template string) *db.Workflow {
	f.t.Helper()
	spec, err := TaskSpec(template, f.table, f.fields(), func(key string, args ...interface{}) string {
		return strings.TrimSpace(strings.TrimPrefix(key, "workflow::") + " " + fmt.Sprint(args...))
	})
	require.NoError(f.t, err)
	issues, err := Check(f.ctx, f.db, f.project, spec)
	require.NoError(f.t, err)
	require.Empty(f.t, issues)
	wf := f.publish(f.t, template, spec)
	require.NoError(f.t, f.db.Model(wf).Update("cursor", time.Now().Add(-3*time.Hour)).Error)
	return wf
}

// reminders lets the time pass and returns the new comments of the workflow keyed by the record.
func (f *taskFixture) reminders(wf *db.Workflow, passed time.Duration) map[string][]string {
	f.t.Helper()
	var last int64
	require.NoError(f.t, f.db.Model(&db.SLRecordComment{}).Select("COALESCE(MAX(id), 0)").Scan(&last).Error)
	_, err := f.engine.RunDue(f.ctx, time.Now().Add(passed))
	require.NoError(f.t, err)
	f.work()
	var comments []struct{ UID, Body string }
	require.NoError(f.t, f.db.Raw("SELECT r.uid, c.body FROM sl_record_comments c JOIN sl_records r ON r.id = c.sl_record_id WHERE c.id > ? AND c.author_workflow_id = ? ORDER BY c.id", last, wf.ID).Scan(&comments).Error)
	out := map[string][]string{}
	for _, c := range comments {
		out[c.UID] = append(out[c.UID], c.Body)
	}
	return out
}

func (f *taskFixture) record(uid string) *db.SLRecord {
	f.t.Helper()
	record, err := db.NewSLRecordsStore(f.db).GetByUID(f.ctx, f.table.ID, uid)
	require.NoError(f.t, err)
	return record
}

func TestStalledTaskTemplate(t *testing.T) {
	f := newTaskFixture(t)
	wf := f.remind(TemplateTaskStalled)
	long := 2*time.Hour + 10*time.Minute
	working, queued := f.task(db.TaskStageWorking, long, nil), f.task(db.TaskStageQueued, long, nil)
	recent := f.task(db.TaskStageWorking, time.Hour, nil)
	f.task(db.TaskStageEnded, long, nil)
	f.task(db.TaskStageAnswer, long, nil)
	f.task(db.TaskStageQueued, long, map[string]interface{}{f.agent.UID: nil})

	want := []string{fmt.Sprintf("<@%d> <@%d> task_stalled_hours 2", f.ann.ID, f.bot.ID)}
	assert.Equal(t, map[string][]string{working: want, queued: want}, f.reminders(wf, 0), "only the tasks which an agent should work on")
	assert.Empty(t, f.reminders(wf, 30*time.Minute), "once is enough")
	assert.Equal(t, int64(2), f.count(t, &db.ProjectEvent{}, "type = ? AND addressed @> ?::jsonb", db.EventCommentCreated, fmt.Sprintf("[%d]", f.bot.ID)), "the bot can go on by itself")

	// A report starts the time over, and ending the task ends the reminders.
	f.report(f.record(working), f.bot, "still here", db.CommentReport{Status: db.ReportProgress})
	f.report(f.record(queued), f.bot, "done", db.CommentReport{Status: db.ReportEnded})
	assert.Equal(t, []string{recent}, lo.Keys(f.reminders(wf, 90*time.Minute)), "each task has its own time")
	assert.Equal(t, []string{working}, lo.Keys(f.reminders(wf, long)))
}

func TestWaitingTaskTemplate(t *testing.T) {
	f := newTaskFixture(t)
	wf := f.remind(TemplateTaskWaiting)
	asked, review := f.task(db.TaskStageWorking, time.Hour, nil), f.task(db.TaskStageReview, time.Hour, nil)
	f.task(db.TaskStageWorking, time.Hour, nil)
	_, err := f.hub.Ask(f.ctx, f.project, f.table, f.record(asked), collab.Origin{UserID: f.bot.ID}, "Which one?", db.AttentionInput{
		Options: []db.AttentionOption{{Title: "a"}, {Title: "b"}}, AskedUserIDs: []int64{f.ben.ID},
	})
	require.NoError(t, err)

	assert.Empty(t, f.reminders(wf, 22*time.Hour))
	assert.Equal(t, map[string][]string{
		asked:  {fmt.Sprintf("<@%d> task_waiting", f.ben.ID)},
		review: {fmt.Sprintf("<@%d> task_waiting", f.ann.ID)},
	}, f.reminders(wf, 25*time.Hour), "whoever is asked is reminded, or else the requester")
	assert.Empty(t, f.reminders(wf, 60*time.Hour))
}

func TestTaskTemplateFields(t *testing.T) {
	f := newTaskFixture(t)
	tr := func(key string, _ ...interface{}) string { return key }
	spec := func(template string, fields ...*db.SLField) (*Spec, error) {
		return TaskSpec(template, f.table, fields, tr)
	}

	got, err := spec(TemplateTaskStalled, f.stage, f.progressAt)
	require.NoError(t, err)
	assert.Equal(t, "{{trigger.record.responsible}} workflow::task_stalled", got.Steps[0].Config.(*CommentConfig).Body.Template)
	assert.Len(t, got.Trigger.Record.Filters, 1)
	assert.JSONEq(t, `["optQueued","optWorking"]`, string(got.Trigger.Record.Filters[0].Value.Const), "the options can be renamed")
	got, err = spec(TemplateTaskWaiting, f.stage, f.progressAt, f.agent)
	require.NoError(t, err)
	assert.JSONEq(t, `["optAnswer","optReview","optFailed"]`, string(got.Trigger.Record.Filters[0].Value.Const), "the deleted options are left out")

	empty := &db.SLField{UID: "fldEmpty00", Type: db.SingleSelectFieldType, Role: db.FieldRoleStage}
	for _, fields := range [][]*db.SLField{{f.stage}, {f.progressAt}, {empty, f.progressAt}} {
		_, err := spec(TemplateTaskStalled, fields...)
		assert.ErrorIs(t, err, ErrTemplateFields)
	}
	_, err = spec("task", f.stage, f.progressAt)
	assert.Error(t, err)
}

func TestCommentMentionsMembers(t *testing.T) {
	f := newTaskFixture(t)
	gone := f.addUser(t, "Gone", db.UserKindHuman, 0)
	uid := f.task(db.TaskStageReview, time.Hour, map[string]interface{}{f.requester.UID: []interface{}{float64(f.ann.ID), float64(gone.ID), float64(f.ben.ID)}, f.name.UID: "Acme"})
	require.NoError(t, db.NewProjectMembersStore(f.db).Delete(f.ctx, f.project.ID, gone.ID))
	info := newTableInfo(f.table, f.fields())
	require.NoError(t, info.loadDirectory(f.ctx, f.db))
	x := &execution{ctx: context.Background(), db: f.db, project: f.project, scope: Scope{"r": normalize(recordOutput(info, f.record(uid), time.UTC)), "by": writerOutput(info.directory, db.SLRecordWriter{WorkflowID: f.api.ID}),
		"list": []interface{}{"a", "b"}, "none": []interface{}{}, "mixed": []interface{}{map[string]interface{}{"id": 1.0, "isBot": false}, "b"}}}
	people := fmt.Sprintf("<@%d> Gone <@%d>", f.ann.ID, f.ben.ID)
	for template, want := range map[string]string{
		"{{r.fields." + f.requester.UID + "}}: {{r.fields." + f.name.UID + "}}": people + ": Acme",
		"{{r.responsible}}": fmt.Sprintf("<@%d> <@%d>", f.ann.ID, f.ben.ID),
		"{{by}}":            f.api.Name,
		"{{list}}{{none}}":  `["a","b"]`,
		"{{mixed}}":         `[{"id":1,"isBot":false},"b"]`,
		"{{missing}}!":      "!",
	} {
		got, err := x.markdown(&Value{Kind: ValueTemplate, Template: template}, info)
		require.NoError(t, err)
		assert.Equal(t, want, got, template)
	}
	got, err := x.markdown(vp("r.fields."+f.requester.UID), info)
	require.NoError(t, err)
	assert.Equal(t, people, got, "a variable alone")
	got, err = x.markdown(vp("r.fields."+f.requester.UID), newTableInfo(f.table, nil))
	require.NoError(t, err)
	assert.Equal(t, people, got, "on a table without members")
	got, err = x.markdown(nil, info)
	require.NoError(t, err)
	assert.Empty(t, got)

	// Only the tasks have someone responsible, also without any member field.
	require.NoError(t, f.db.Model(&db.SLRecord{}).Where("uid = ?", uid).Update("created_by_id", f.ben.ID).Error)
	responsible := func(fields ...*db.SLField) interface{} {
		info := newTableInfo(f.table, fields)
		require.NoError(t, info.loadDirectory(f.ctx, f.db))
		return recordOutput(info, f.record(uid), time.UTC)["responsible"]
	}
	assert.Nil(t, responsible(f.name, f.requester))
	assert.Equal(t, []interface{}{userOutput(info.directory, f.ben.ID)}, responsible(f.stage))
}
