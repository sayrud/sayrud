package collab

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/db"
)

// newTaskFixture has the tasks with the fields the reports write, named by their roles.
func newTaskFixture(t *testing.T) *writersFixture {
	f := newWritersFixture(t)
	options := func(uids ...string) map[string]interface{} {
		return map[string]interface{}{"default": "", "options": lo.Map(uids, func(uid string, i int) interface{} {
			return map[string]interface{}{"uid": uid, "name": uid, "color": float64(i)}
		})}
	}
	f.addTaskField(f.tasks, db.FieldRoleStage, db.SingleSelectFieldType, options("optQueued", "optWorking", "optAnswer", "optReview", "optBlocked", "optWaiting", "optEnded"))
	f.addTaskField(f.tasks, db.FieldRoleOutcome, db.SingleSelectFieldType, options("optCompleted", "optMerged"))
	f.addTaskField(f.tasks, db.FieldRoleReport, db.LongTextFieldType, nil)
	f.addTaskField(f.tasks, db.FieldRoleEndedAt, db.DateTimeFieldType, nil)
	return f
}

func roleField(role db.FieldRole) string {
	return "fld" + (strings.ReplaceAll(string(role), "_", "") + "0000000")[:7]
}

func (f *writersFixture) addTaskField(table *db.SLTable, role db.FieldRole, typ db.SLFieldType, metadata map[string]interface{}) {
	f.t.Helper()
	label, kind := string(role), string(typ)
	f.commit(table, Action{Action: ActionAddField, FieldUID: roleField(role), Field: &FieldAttrs{Label: &label, Type: &kind, Metadata: metadata, Role: role, Writers: []db.WriterKind{db.WriterBot, db.WriterWorkflow}}})
}

// report writes a report of the bot about the first task.
func (f *writersFixture) report(status db.ReportStatus, body string) (*Comment, error) {
	return f.reportAs(Origin{UserID: f.bot.ID}, f.tasks, "t1", body, db.CommentReport{Status: status})
}

func (f *writersFixture) reportAs(origin Origin, table *db.SLTable, name, body string, report db.CommentReport) (*Comment, error) {
	f.t.Helper()
	record, err := db.NewSLRecordsStore(f.db).GetByUID(f.ctx, table.ID, recordUID(name))
	require.NoError(f.t, err)
	return f.hub.CreateReport(f.ctx, f.project, table, record, origin, body, report)
}

// task returns the values of the task keyed by role.
func (f *writersFixture) task(name string) map[db.FieldRole]interface{} {
	data := f.data(recordUID(name))
	values := map[db.FieldRole]interface{}{}
	for _, role := range []db.FieldRole{db.FieldRoleStage, db.FieldRoleOutcome, db.FieldRoleReport, db.FieldRoleEndedAt} {
		if value, ok := data[roleField(role)]; ok {
			values[role] = value
		}
	}
	return values
}

func TestReport(t *testing.T) {
	f := newTaskFixture(t)
	workflows := &recordingWorkflows{}
	f.hub.SetWorkflowHooks(workflows)
	log := newEventLog(t, f.db, f.project)

	comment, err := f.report(db.ReportProgress, "found the cause")
	require.NoError(t, err)
	assert.Equal(t, "report", comment.Kind)
	assert.Equal(t, &db.CommentReport{Status: db.ReportProgress}, comment.Report)
	assert.Equal(t, db.SLRecordWriter{UserID: f.bot.ID}, comment.Author)
	assert.Equal(t, map[db.FieldRole]interface{}{db.FieldRoleStage: "optWorking", db.FieldRoleReport: "found the cause"}, f.task("t1"))
	assert.Equal(t, "t1", f.data(recordUID("t1"))[taskTitle[:10]], "the other fields are kept")
	events := log.next()
	assert.Equal(t, []string{db.EventCommentCreated, db.EventRecordUpdated}, eventTypes(events), "the report comes before the changes by it")
	assert.Equal(t, []string{"Tasks updated"}, workflows.take(), "a report does not trigger the workflows of the comments")
	assert.Zero(t, workflows.comments)

	for status, stage := range map[db.ReportStatus]string{db.ReportWaiting: "optWaiting", db.ReportReady: "optReview", db.ReportBlocked: "optBlocked"} {
		_, err := f.report(status, string(status))
		require.NoError(t, err)
		assert.Equal(t, map[db.FieldRole]interface{}{db.FieldRoleStage: stage, db.FieldRoleReport: string(status)}, f.task("t1"))
	}

	// Ending the task, and resuming it.
	comment, err = f.reportAs(Origin{UserID: f.bot.ID}, f.tasks, "t1", "merged", db.CommentReport{Status: db.ReportEnded, Outcome: db.TaskOutcomeMerged, URL: " www.example.com/pull/1 "})
	require.NoError(t, err)
	assert.Equal(t, "https://www.example.com/pull/1", comment.Report.URL)
	ended := f.task("t1")
	endedAt, err := time.Parse(time.RFC3339, ended[db.FieldRoleEndedAt].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), endedAt, time.Minute)
	delete(ended, db.FieldRoleEndedAt)
	assert.Equal(t, map[db.FieldRole]interface{}{db.FieldRoleStage: "optEnded", db.FieldRoleOutcome: "optMerged", db.FieldRoleReport: "merged"}, ended)
	_, err = f.report(db.ReportProgress, "again")
	require.NoError(t, err)
	assert.Equal(t, map[db.FieldRole]interface{}{db.FieldRoleStage: "optWorking", db.FieldRoleReport: "again"}, f.task("t1"), "a resumed task has no outcome")

	// The report is kept as it is, but it can be deleted.
	record, err := db.NewSLRecordsStore(f.db).GetByUID(f.ctx, f.tasks.ID, recordUID("t1"))
	require.NoError(t, err)
	_, err = f.hub.UpdateComment(f.ctx, f.project, f.tasks, record, Origin{UserID: f.bot.ID}, comment.ID, "edited")
	assert.ErrorIs(t, err, ErrCommentNotEditable)
	require.NoError(t, f.hub.DeleteComment(f.ctx, f.project, f.tasks, record, Origin{UserID: f.bot.ID}, comment.ID))
	deleted, err := db.NewSLRecordCommentsStore(f.db).GetByID(f.ctx, comment.ID)
	require.NoError(t, err)
	assert.Nil(t, deleted.Content().Report)
	assert.Equal(t, "optWorking", f.task("t1")[db.FieldRoleStage])
}

func TestReportRejected(t *testing.T) {
	f := newTaskFixture(t)
	bot, valid := Origin{UserID: f.bot.ID}, db.CommentReport{Status: db.ReportReady}
	for name, tc := range map[string]struct {
		origin Origin
		body   string
		report db.CommentReport
		err    error
	}{
		"a person":              {Origin{UserID: f.owner.ID}, "x", valid, ErrReportByBotsOnly},
		"a workflow":            {Origin{WorkflowID: 7}, "x", valid, ErrReportByBotsOnly},
		"no text":               {bot, " ", valid, ErrCommentEmpty},
		"no status":             {bot, "x", db.CommentReport{}, db.ErrInvalidReport},
		"outcome before ending": {bot, "x", db.CommentReport{Status: db.ReportReady, Outcome: db.TaskOutcomeMerged}, db.ErrInvalidReport},
		"unsafe link":           {bot, "x", db.CommentReport{Status: db.ReportReady, URL: "javascript:alert(1)"}, db.ErrInvalidReport},
		"unknown mention":       {bot, "<@999>", valid, ErrInvalidMention},
	} {
		_, err := f.reportAs(tc.origin, f.tasks, "t1", tc.body, tc.report)
		assert.ErrorIs(t, err, tc.err, name)
	}
	assert.Empty(t, f.task("t1"))
	var comments int64
	require.NoError(t, f.db.Model(&db.SLRecordComment{}).Count(&comments).Error)
	assert.Zero(t, comments)
}

func TestReportWithoutFields(t *testing.T) {
	f := newTaskFixture(t)
	// An ordinary table only keeps the comment.
	comment, err := f.reportAs(Origin{UserID: f.bot.ID}, f.people, "p1", "done", db.CommentReport{Status: db.ReportEnded})
	require.NoError(t, err)
	assert.Equal(t, db.TaskOutcomeCompleted, comment.Report.Outcome)

	// The deleted options, here failed and dropped, leave the field as it was.
	_, err = f.report(db.ReportProgress, "working")
	require.NoError(t, err)
	_, err = f.report(db.ReportFailed, "broken")
	require.NoError(t, err)
	assert.Equal(t, map[db.FieldRole]interface{}{db.FieldRoleStage: "optWorking", db.FieldRoleReport: "broken"}, f.task("t1"))

	// The fields the bots can not write are left out, and so are the ones converted to other types.
	f.commit(f.tasks, Action{Action: ActionSetField, FieldUID: roleField(db.FieldRoleStage), Field: &FieldAttrs{Writers: []db.WriterKind{db.WriterHuman}}})
	text := "text"
	f.commit(f.tasks, Action{Action: ActionSetFieldType, FieldUID: roleField(db.FieldRoleReport), Field: &FieldAttrs{Type: &text}})
	_, err = f.reportAs(Origin{UserID: f.bot.ID}, f.tasks, "t1", "merged", db.CommentReport{Status: db.ReportEnded, Outcome: db.TaskOutcomeMerged})
	require.NoError(t, err)
	task := f.task("t1")
	assert.NotEmpty(t, task[db.FieldRoleEndedAt])
	delete(task, db.FieldRoleEndedAt)
	assert.Equal(t, map[db.FieldRole]interface{}{db.FieldRoleStage: "optWorking", db.FieldRoleReport: "broken", db.FieldRoleOutcome: "optMerged"}, task)

	label, typ := "Bad", "text"
	f.rejected(f.try(f.tasks, Action{Action: ActionAddField, FieldUID: "fldBad0000", Field: &FieldAttrs{Label: &label, Type: &typ, Role: db.FieldRoleStage}}), "field::invalid_role")
}

func TestProgressTime(t *testing.T) {
	f := newAttentionFixture(t)
	f.addTaskField(f.tasks, db.FieldRoleProgressAt, db.DateTimeFieldType, nil)
	uid, old := roleField(db.FieldRoleProgressAt), "2026-01-01T00:00:00Z"
	// moved reports whether the write moves the time, which is long ago before it.
	moved := func(write func() error) bool {
		t.Helper()
		require.NoError(t, f.as(f.bot, db.ProjectRoleEditor, f.tasks, Action{Action: ActionSetRecord, RecordUID: recordUID("t1"), Values: map[string]interface{}{uid: old}}))
		require.NoError(t, write())
		value, _ := f.data(recordUID("t1"))[uid].(string)
		if value == old {
			return false
		}
		at, err := time.Parse(time.RFC3339, value)
		require.NoError(t, err)
		assert.WithinDuration(t, time.Now(), at, time.Minute)
		return true
	}
	report := func(status db.ReportStatus) func() error {
		return func() error {
			_, err := f.report(status, "x")
			return err
		}
	}
	var question *Comment
	ask := func() error {
		question = f.ask("Which plan?", planInput())
		return nil
	}

	assert.True(t, moved(report(db.ReportProgress)))
	assert.True(t, moved(ask), "waiting for the answer since then")
	assert.False(t, moved(report(db.ReportReady)), "the answer is still missing")
	assert.True(t, moved(func() error {
		_, err := f.answer(f.ann, question, "", "a")
		return err
	}), "the bot goes on from now")
	assert.Equal(t, "optReview", f.stage())
	require.NoError(t, ask())
	assert.True(t, moved(func() error {
		_, err := f.close(Origin{UserID: f.bot.ID}, question, 0)
		return err
	}))
	assert.True(t, moved(report(db.ReportEnded)))
	assert.False(t, moved(func() error {
		_, err := f.hub.CreateComment(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: f.bot.ID}, CommentOptions{Body: "hello"})
		return err
	}), "talking is no progress")

	// It is a copy like the text of the report, which is not in the history either.
	for _, change := range recordChanges(t, f.db, f.tasks, recordUID("t1")) {
		assert.NotContains(t, []string{uid, roleField(db.FieldRoleReport), roleField(db.FieldRoleEndedAt)}, change.FieldUID)
	}

	// The time is left alone where the bots can not write it.
	require.NoError(t, f.db.Model(&db.SLField{}).Where("uid = ?", uid).Update("writers", `["human"]`).Error)
	for _, write := range []func() error{report(db.ReportProgress), ask} {
		require.NoError(t, f.db.Exec(`UPDATE sl_records SET data = jsonb_set(data, ?, to_jsonb(?::text)) WHERE uid = ?`, "{"+uid+"}", old, recordUID("t1")).Error)
		require.NoError(t, write())
		assert.Equal(t, old, f.data(recordUID("t1"))[uid])
	}
	assert.Equal(t, "optAnswer", f.stage())
}

func TestEventsOfAgents(t *testing.T) {
	f := newAttentionFixture(t)
	other := f.human("Other")
	require.NoError(t, f.db.Model(other).Update("kind", db.UserKindBot).Error)
	require.NoError(t, db.NewProjectMembersStore(f.db).Set(f.ctx, f.project.ID, other.ID, db.ProjectRoleEditor))
	member := string(db.MemberFieldType)
	f.commit(f.tasks, Action{Action: ActionAddField, FieldUID: roleField(db.FieldRoleAgent), Field: &FieldAttrs{Label: lo.ToPtr("Agent"), Type: &member, Metadata: map[string]interface{}{"multiple": true}, Role: db.FieldRoleAgent}})
	f.log.next()
	// next returns the types of the new events with the agents of their tasks.
	next := func() []string {
		return lo.Map(f.log.next(), func(e *db.ProjectEvent, _ int) string {
			return e.Type + strings.Join(lo.Map(eventData(t, e).Agents, func(id int64, _ int) string {
				return lo.CoalesceOrEmpty(map[int64]string{f.bot.ID: " bot", other.ID: " other"}[id], " someone")
			}), "")
		})
	}
	assign := func(users ...*db.User) {
		require.NoError(t, f.as(f.ann, db.ProjectRoleEditor, f.tasks, Action{Action: ActionSetRecord, RecordUID: recordUID("t1"), Values: map[string]interface{}{roleField(db.FieldRoleAgent): userValue(users...)}}))
	}
	comment := func(name string) {
		_, err := f.hub.CreateComment(f.ctx, f.project, f.tasks, f.record(name), Origin{UserID: f.ann.ID}, CommentOptions{Body: "one more thing"})
		require.NoError(t, err)
	}

	comment("t1")
	assert.Equal(t, []string{"comment.created"}, next(), "nobody works on it yet")
	assign(f.ben, f.bot)
	assert.Equal(t, []string{"record.updated bot"}, next(), "only the bots")
	comment("t1")
	comment("t2")
	assert.Equal(t, []string{"comment.created bot", "comment.created"}, next())
	assign(other)
	assert.Equal(t, []string{"record.updated other bot"}, next(), "the bot learns that the task is given to another")
	question := f.ask("Which plan?", planInput())
	_, err := f.answer(f.ann, question, "", "a")
	require.NoError(t, err)
	assert.Equal(t, []string{"comment.created other", "record.updated other", "comment.created other", "attention.resolved other", "record.updated other"}, next())
	_, err = f.hub.Request(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: f.ann.ID}, RequestInput{FieldUID: roleField(db.FieldRoleStage), Value: "optEnded"})
	require.NoError(t, err)
	require.NoError(t, f.as(f.ann, db.ProjectRoleEditor, f.tasks, Action{Action: ActionDeleteRecords, RecordUIDs: []string{recordUID("t1")}}))
	assert.Equal(t, []string{"record.action other", "record.deleted other"}, next())

	// The filter reads what is addressed to the bot or about its tasks.
	store := db.NewProjectEventsStore(f.db)
	about := func(bot *db.User) int {
		events, err := store.List(f.ctx, f.project.ID, db.ListProjectEventsOptions{Until: 1000, BotID: bot.ID, Limit: 1000})
		require.NoError(t, err)
		return len(events)
	}
	assert.Equal(t, 4, about(f.bot), "its task until it is given to the other, and the answer to its question")
	before := about(other)
	_, err = f.hub.CreateComment(f.ctx, f.project, f.tasks, f.record("t2"), Origin{UserID: f.ann.ID}, CommentOptions{Body: fmt.Sprintf("<@%d>", other.ID)})
	require.NoError(t, err)
	assert.Equal(t, before+1, about(other), "mentioned on the task of nobody")
}
