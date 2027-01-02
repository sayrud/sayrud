package collab

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/db"
)

// attentionFixture has ann and ben, who are asked by the bot about the tasks.
type attentionFixture struct {
	*writersFixture
	ann, ben *db.User
	log      *eventLog
}

func newAttentionFixture(t *testing.T) *attentionFixture {
	f := &attentionFixture{writersFixture: newTaskFixture(t)}
	f.ann, f.ben = f.human("Ann"), f.human("Ben")
	for _, user := range []*db.User{f.ann, f.ben, f.bot} {
		require.NoError(t, db.NewProjectMembersStore(f.db).Set(f.ctx, f.project.ID, user.ID, db.ProjectRoleEditor))
	}
	f.log = newEventLog(t, f.db, f.project)
	return f
}

func (f *attentionFixture) record(name string) *db.SLRecord {
	f.t.Helper()
	record, err := db.NewSLRecordsStore(f.db).GetByUID(f.ctx, f.tasks.ID, recordUID(name))
	require.NoError(f.t, err)
	return record
}

func planInput() db.AttentionInput {
	return db.AttentionInput{Options: []db.AttentionOption{{ID: "a", Title: "Plan A"}, {ID: "b", Title: "Plan B"}}}
}

func (f *attentionFixture) ask(body string, input db.AttentionInput) *Comment {
	f.t.Helper()
	comment, err := f.hub.Ask(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: f.bot.ID}, body, input)
	require.NoError(f.t, err)
	return comment
}

func (f *attentionFixture) answer(user *db.User, question *Comment, text string, options ...string) (*Comment, error) {
	return f.hub.Answer(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: user.ID}, db.CommentAnswers{AttentionID: question.ID, OptionIDs: options, Text: text})
}

func (f *attentionFixture) close(origin Origin, question *Comment, answerID int64) (*Comment, error) {
	return f.hub.CloseAttention(f.ctx, f.project, f.tasks, f.record("t1"), origin, question.ID, answerID)
}

// state returns the current question.
func (f *attentionFixture) state(question *Comment) *db.CommentAttention {
	f.t.Helper()
	comment, err := db.NewSLRecordCommentsStore(f.db).GetByID(f.ctx, question.ID)
	require.NoError(f.t, err)
	return comment.Content().Attention
}

func (f *attentionFixture) stage() interface{} {
	return f.task("t1")[db.FieldRoleStage]
}

func TestAttentionAnswered(t *testing.T) {
	f := newAttentionFixture(t)
	workflows := &recordingWorkflows{}
	f.hub.SetWorkflowHooks(workflows)
	_, err := f.report(db.ReportProgress, "started")
	require.NoError(t, err)
	f.log.next()

	input := planInput()
	input.AskedUserIDs, input.AllowText = []int64{f.ann.ID}, true
	question := f.ask("Which plan?", input)
	assert.Equal(t, "attention", question.Kind)
	assert.Equal(t, db.AttentionPending, question.Attention.Status)
	assert.Equal(t, &db.RecordAttention{CommentID: question.ID, AskedUserIDs: []int64{f.ann.ID}}, f.record("t1").Attention)
	assert.Equal(t, "optAnswer", f.stage())
	assert.Equal(t, []string{db.EventCommentCreated, db.EventRecordUpdated}, eventTypes(f.log.next()))
	assert.Zero(t, workflows.comments, "a question does not trigger the workflows of the comments")

	// Only the ones asked answer, with the options of the question.
	_, err = f.answer(f.ben, question, "", "a")
	assert.ErrorIs(t, err, ErrNotAsked)
	_, err = f.answer(f.bot, question, "", "a")
	assert.ErrorIs(t, err, ErrNotAsked)
	_, err = f.answer(f.ann, question, "", "a", "b")
	assert.ErrorIs(t, err, db.ErrInvalidAnswer)
	_, err = f.answer(f.ann, &Comment{ID: question.ID + 99}, "", "a")
	assert.ErrorIs(t, err, db.ErrSLRecordCommentNotFound)

	reply, err := f.answer(f.ann, question, "but keep the tests", "b")
	require.NoError(t, err)
	assert.Equal(t, "comment", reply.Kind)
	assert.Equal(t, question.ID, reply.RootID)
	assert.Equal(t, "Plan B\n\nbut keep the tests", reply.Body)
	assert.Equal(t, &db.CommentAnswers{AttentionID: question.ID, OptionIDs: []string{"b"}, Text: "but keep the tests"}, reply.Answers)
	assert.Equal(t, 1, workflows.comments, "an answer is a comment")
	state := f.state(question)
	assert.Equal(t, db.AttentionAnswered, state.Status)
	assert.Equal(t, &db.SLRecordWriter{UserID: f.ann.ID}, state.ResolvedBy)
	assert.Equal(t, reply.ID, state.AnswerID)
	assert.Equal(t, []string{"b"}, state.AnswerOptionIDs)
	assert.WithinDuration(t, time.Now(), *state.ResolvedAt, time.Minute)
	assert.Nil(t, f.record("t1").Attention)
	assert.Equal(t, "optWorking", f.stage(), "the task goes on")

	events := f.log.next()
	require.Equal(t, []string{db.EventCommentCreated, db.EventAttentionResolved, db.EventRecordUpdated}, eventTypes(events))
	assert.Equal(t, []int64{f.bot.ID}, []int64(events[0].Addressed), "the bot gets its answer")
	assert.Empty(t, events[1].Addressed, "only once")
	assert.Equal(t, question.ID, events[1].CommentID)
	assert.JSONEq(t, fmt.Sprintf(`{"kind":"attention","attention":{"status":"answered","answerId":%d}}`, reply.ID), string(events[1].Data))
	assert.Equal(t, f.ann.ID, events[1].ActorUserID)
	assert.Equal(t, f.bot.ID, events[2].ActorUserID, "the stage belongs to the bot")

	_, err = f.answer(f.ann, question, "", "a")
	var resolved *AttentionResolvedError
	require.ErrorAs(t, err, &resolved)
	assert.Equal(t, "Ann", resolved.By)

	// Neither of them can be edited, and deleting the answer does not open the question again.
	for _, c := range []*Comment{question, reply} {
		_, err = f.hub.UpdateComment(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: f.ann.ID}, c.ID, "changed")
		assert.ErrorIs(t, err, ErrCommentNotEditable)
	}
	require.NoError(t, f.hub.DeleteComment(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: f.ann.ID}, reply.ID))
	assert.Equal(t, db.AttentionAnswered, f.state(question).Status)
}

func TestAttentionAnsweredOnce(t *testing.T) {
	f := newAttentionFixture(t)
	question := f.ask("Which plan?", planInput())
	users := []*db.User{f.ann, f.ben, f.owner}
	errs := make([]error, 9)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { _, errs[i] = f.answer(users[i%len(users)], question, "", "a") })
	}
	wg.Wait()
	rejected := lo.CountBy(errs, func(err error) bool {
		var resolved *AttentionResolvedError
		return errors.As(err, &resolved)
	})
	assert.Equal(t, len(errs)-1, rejected, "%v", errs)
	replies, err := db.NewSLRecordCommentsStore(f.db).ListReplies(f.ctx, []int64{question.ID})
	require.NoError(t, err)
	assert.Len(t, replies, 1)
	assert.Equal(t, int64(2), f.record("t1").CommentCount)
}

func TestAttentionClosed(t *testing.T) {
	f := newAttentionFixture(t)
	bot := Origin{UserID: f.bot.ID}
	other := &db.User{Email: "other@bots.invalid", UserName: "Other", Kind: db.UserKindBot, OwnerID: f.owner.ID}
	require.NoError(t, f.db.Create(other).Error)

	// Withdrawn, and closing it again changes nothing.
	question := f.ask("Still needed?", planInput())
	assert.Equal(t, "optAnswer", f.stage())
	_, err := f.close(Origin{UserID: f.ann.ID}, question, 0)
	assert.ErrorIs(t, err, ErrNotAsker)
	_, err = f.close(Origin{UserID: other.ID}, question, 0)
	assert.ErrorIs(t, err, ErrNotAsker)
	f.log.next()
	for range 2 {
		closed, err := f.close(bot, question, 0)
		require.NoError(t, err)
		assert.Equal(t, db.AttentionWithdrawn, closed.Attention.Status)
	}
	events := f.log.next()
	assert.Equal(t, []string{db.EventAttentionResolved, db.EventRecordUpdated}, eventTypes(events))
	assert.Empty(t, events[0].Addressed, "the bot closed it itself")
	assert.Equal(t, "optWorking", f.stage(), "a task without a stage is taken as working")
	_, err = f.answer(f.ann, question, "", "a")
	var resolved *AttentionResolvedError
	require.ErrorAs(t, err, &resolved)
	assert.Empty(t, resolved.By)

	// Answered by a text reply, which does not answer it by itself.
	question = f.ask("Which plan?", planInput())
	reply, err := f.hub.CreateComment(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: f.ben.ID}, CommentOptions{Body: "neither, wait", ReplyToID: question.ID})
	require.NoError(t, err)
	assert.Equal(t, db.AttentionPending, f.state(question).Status)
	own, err := f.hub.CreateComment(f.ctx, f.project, f.tasks, f.record("t1"), bot, CommentOptions{Body: "hello?", ReplyToID: question.ID})
	require.NoError(t, err)
	elsewhere, err := f.hub.CreateComment(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: f.ben.ID}, CommentOptions{Body: "unrelated"})
	require.NoError(t, err)
	for _, c := range []*Comment{own, elsewhere} {
		_, err = f.close(bot, question, c.ID)
		assert.ErrorIs(t, err, db.ErrSLRecordCommentNotFound)
	}
	closed, err := f.close(bot, question, reply.ID)
	require.NoError(t, err)
	assert.Equal(t, db.AttentionAnswered, closed.Attention.Status)
	assert.Equal(t, &db.SLRecordWriter{UserID: f.ben.ID}, closed.Attention.ResolvedBy)
	assert.Equal(t, reply.ID, closed.Attention.AnswerID)
	assert.Empty(t, closed.Attention.AnswerOptionIDs)

	// Replaced by a newer question, here of another bot.
	first := f.ask("First?", planInput())
	f.log.next()
	second, err := f.hub.Ask(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: other.ID}, "Second?", planInput())
	require.NoError(t, err)
	assert.Equal(t, db.AttentionReplaced, f.state(first).Status)
	assert.Equal(t, second.ID, f.record("t1").Attention.CommentID)
	assert.Equal(t, []int64{}, f.record("t1").Attention.AskedUserIDs)
	events = f.log.next()
	require.Equal(t, []string{db.EventAttentionResolved, db.EventCommentCreated}, eventTypes(events))
	assert.Equal(t, []int64{f.bot.ID}, []int64(events[0].Addressed), "the first bot learns that nobody will answer")

	// Deleting the question withdraws it.
	require.NoError(t, f.hub.DeleteComment(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: f.owner.ID}, second.ID))
	assert.Nil(t, f.record("t1").Attention)
	assert.Equal(t, "optWorking", f.stage())
	events = f.log.next()
	require.Equal(t, []string{db.EventAttentionResolved, db.EventRecordUpdated, db.EventCommentDeleted}, eventTypes(events))
	assert.Equal(t, []int64{other.ID}, []int64(events[0].Addressed))
	_, err = f.answer(f.ann, second, "", "a")
	assert.ErrorIs(t, err, db.ErrSLRecordCommentNotFound)
}

func TestAttentionAndStage(t *testing.T) {
	f := newAttentionFixture(t)
	report := func(status db.ReportStatus) {
		t.Helper()
		_, err := f.report(status, string(status))
		require.NoError(t, err)
	}
	report(db.ReportReady)
	question := f.ask("Which plan?", planInput())
	assert.Equal(t, "optAnswer", f.stage())

	// The reports meanwhile are for afterwards.
	report(db.ReportProgress)
	report(db.ReportBlocked)
	assert.Equal(t, map[db.FieldRole]interface{}{db.FieldRoleStage: "optAnswer", db.FieldRoleReport: "blocked"}, f.task("t1"))
	assert.Equal(t, db.AttentionPending, f.state(question).Status)
	question = f.ask("Or this?", planInput())
	_, err := f.answer(f.ann, question, "", "a")
	require.NoError(t, err)
	assert.Equal(t, "optBlocked", f.stage(), "a newer question keeps the stage to go back to")

	// Ending the task withdraws the question.
	question = f.ask("One more?", planInput())
	report(db.ReportEnded)
	assert.Equal(t, "optEnded", f.stage())
	assert.Equal(t, db.AttentionWithdrawn, f.state(question).Status)
	assert.Nil(t, f.record("t1").Attention)

	// The bot moved the task on by itself, or no longer exists.
	question = f.ask("Again?", planInput())
	f.commit(f.tasks, Action{Action: ActionSetRecord, RecordUID: recordUID("t1"), Values: map[string]interface{}{roleField(db.FieldRoleStage): "optWaiting"}})
	_, err = f.answer(f.ann, question, "", "a")
	require.NoError(t, err)
	assert.Equal(t, "optWaiting", f.stage())
	question = f.ask("Bye?", planInput())
	require.NoError(t, f.db.Delete(f.bot).Error)
	_, err = f.answer(f.ann, question, "", "a")
	require.NoError(t, err)
	assert.Equal(t, "optWaiting", f.stage())
}

func TestAskRejected(t *testing.T) {
	f := newAttentionFixture(t)
	outsider := f.human("outsider")
	asked := func(ids ...int64) db.AttentionInput {
		input := planInput()
		input.AskedUserIDs = ids
		return input
	}
	for name, tc := range map[string]struct {
		origin Origin
		body   string
		input  db.AttentionInput
		err    error
	}{
		"a person":          {Origin{UserID: f.ann.ID}, "x", planInput(), ErrAskedByPerson},
		"no question":       {Origin{UserID: f.bot.ID}, "", planInput(), ErrCommentEmpty},
		"no options":        {Origin{UserID: f.bot.ID}, "x", db.AttentionInput{}, db.ErrInvalidAttention},
		"asking an outside": {Origin{UserID: f.bot.ID}, "x", asked(outsider.ID), db.ErrInvalidAttention},
		"asking itself":     {Origin{UserID: f.bot.ID}, "x", asked(f.bot.ID), db.ErrInvalidAttention},
	} {
		_, err := f.hub.Ask(f.ctx, f.project, f.tasks, f.record("t1"), tc.origin, tc.body, tc.input)
		assert.ErrorIs(t, err, tc.err, name)
	}
	assert.Nil(t, f.record("t1").Attention)
	assert.Nil(t, f.stage())

	// The workflows ask as well, also about the records which are not tasks.
	record, err := db.NewSLRecordsStore(f.db).GetByUID(f.ctx, f.people.ID, recordUID("p1"))
	require.NoError(t, err)
	question, err := f.hub.Ask(f.ctx, f.project, f.people, record, Origin{WorkflowID: 7}, "Ship it?", planInput())
	require.NoError(t, err)
	_, err = f.hub.Answer(f.ctx, f.project, f.people, record, Origin{UserID: f.ann.ID}, db.CommentAnswers{AttentionID: question.ID, OptionIDs: []string{"a"}})
	require.NoError(t, err)
	assert.Equal(t, db.AttentionAnswered, f.state(question).Status)
	_, err = f.answer(f.ann, question, "", "a")
	assert.ErrorIs(t, err, db.ErrSLRecordCommentNotFound, "the question belongs to another record")
}

func TestEndsResumeRuns(t *testing.T) {
	f := newAttentionFixture(t)
	workflows := &recordingWorkflows{}
	f.hub.SetWorkflowHooks(workflows)
	take := func() []string {
		ended := workflows.ended
		workflows.ended = nil
		return ended
	}

	question := f.ask("Which plan?", planInput())
	_, err := f.hub.CreateComment(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: f.ann.ID}, CommentOptions{Body: "thinking"})
	require.NoError(t, err)
	assert.Empty(t, take(), "neither a question nor a comment ends the waiting")
	assert.Zero(t, workflows.queued)

	workflows.err = errors.New("out of order")
	_, err = f.answer(f.ann, question, "", "a")
	assert.ErrorIs(t, err, workflows.err)
	assert.Equal(t, db.AttentionPending, f.state(question).Status, "the answer and the runs waiting for it stand or fall together")
	workflows.err = nil
	take()

	_, err = f.answer(f.ann, question, "", "a")
	require.NoError(t, err)
	assert.Equal(t, []string{"answered"}, take())
	assert.Equal(t, 1, workflows.queued, "the workers are woken after committing")

	f.ask("Now?", planInput())
	question = f.ask("And now?", planInput())
	assert.Equal(t, []string{"replaced"}, take())
	require.NoError(t, f.hub.DeleteComment(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: f.bot.ID}, question.ID))
	assert.Equal(t, []string{"withdrawn"}, take())
	_, err = f.report(db.ReportReady, "done")
	require.NoError(t, err)
	assert.Equal(t, []string{"ready"}, take())
	f.commit(f.tasks, Action{Action: ActionDeleteRecords, RecordUIDs: []string{recordUID("t1"), recordUID("t2")}})
	assert.Equal(t, []string{"deleted", "deleted"}, take())
}
