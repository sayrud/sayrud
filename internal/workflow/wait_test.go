package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/db"
)

// waitFixture has the people and the bots answering the workflows of the leads, whose jobs run one by one with work.
type waitFixture struct {
	*leadFixture
	t         *testing.T
	ctx       context.Context
	ann, ben  *db.User
	bot, bot2 *db.User
	agent     *db.SLField
}

func newWaitFixture(t *testing.T) *waitFixture {
	f := &waitFixture{leadFixture: newLeadFixture(t), t: t, ctx: context.Background()}
	f.ann, f.ben = f.addUser(t, "Ann", db.UserKindHuman, 0), f.addUser(t, "Ben", db.UserKindHuman, 0)
	f.bot, f.bot2 = f.addUser(t, "Agent", db.UserKindBot, f.ann.ID), f.addUser(t, "Other", db.UserKindBot, f.ann.ID)
	var err error
	f.agent, err = db.NewSLFieldsStore(f.db).Create(f.ctx, db.CreateSLFieldOptions{SLTableID: f.table.ID, Label: "Agent", Type: db.MemberFieldType, Role: db.FieldRoleAgent, Position: 9, Metadata: map[string]interface{}{}})
	require.NoError(t, err)
	return f
}

// say returns a step commenting on the lead, by which the tests see which steps have run.
func (f *waitFixture) say(id, text string) Step {
	return Step{ID: id, Type: StepComment, Config: &CommentConfig{TableUID: f.table.UID, RecordUID: vp("trigger.record.uid"), Body: &Value{Kind: ValueTemplate, Template: text}}}
}

func (f *waitFixture) askStep(id string, then, otherwise []Step) Step {
	return Step{ID: id, Type: StepAsk, Then: then, Else: otherwise, Config: &AskConfig{
		TableUID: f.table.UID, RecordUID: vp("trigger.record.uid"), Question: &Value{Kind: ValueTemplate, Template: "Approve {{trigger.record.fields." + f.name.UID + "}}?"},
		Options: &Value{Kind: ValueTemplate, Template: "Approve\nReject\n"}, AllowText: true, WaitTimeout: WaitTimeout{Timeout: 2, Unit: "hours"},
	}}
}

func (f *waitFixture) agentStep(cfg AgentConfig, then, otherwise []Step) Step {
	cfg.TableUID, cfg.RecordUID, cfg.Task = f.table.UID, vp("trigger.record.uid"), &Value{Kind: ValueTemplate, Template: "Research the lead"}
	cfg.WaitTimeout = WaitTimeout{Timeout: 1, Unit: "days"}
	return Step{ID: "research", Type: StepAgent, Then: then, Else: otherwise, Config: &cfg}
}

// start publishes the steps for the new leads and adds one, whose first job is run. It returns the workflow and the lead.
func (f *waitFixture) start(steps ...Step) (*db.Workflow, *db.SLRecord) {
	f.t.Helper()
	spec := &Spec{Trigger: Trigger{Type: TriggerRecordCreated, Record: &RecordTrigger{TableUID: f.table.UID}}, Steps: steps}
	issues, err := Check(f.ctx, f.db, f.project, spec)
	require.NoError(f.t, err)
	require.Empty(f.t, issues)
	wf := f.publish(f.t, "Wait", spec)
	uid := f.create(f.t, map[string]interface{}{f.name.UID: "Acme"})
	// The later leads of the tests do not start it again.
	require.NoError(f.t, f.db.Model(wf).Update("enabled", false).Error)
	f.work()
	record, err := db.NewSLRecordsStore(f.db).GetByUID(f.ctx, f.table.ID, uid)
	require.NoError(f.t, err)
	return wf, record
}

// work runs the due jobs, as the workers do.
func (f *waitFixture) work() {
	f.t.Helper()
	for range 20 {
		job, err := f.engine.jobs().Claim(f.ctx)
		require.NoError(f.t, err)
		if job == nil {
			return
		}
		f.engine.runJob(f.ctx, job)
	}
	require.Fail(f.t, "the jobs are run again and again")
}

// expire lets the waiting jobs have waited for too long.
func (f *waitFixture) expire() {
	f.t.Helper()
	require.NoError(f.t, f.db.Model(&db.WorkflowJob{}).Where("status = ?", db.WorkflowJobWaiting).Update("run_after", time.Now().Add(-time.Second)).Error)
}

// run returns the status, the results of the steps as "<id>[ <branch>]", and the comments the workflow has written.
func (f *waitFixture) run(wf *db.Workflow) (string, []string, []string) {
	f.t.Helper()
	runs := f.runs(f.t, wf)
	require.Len(f.t, runs, 1)
	// It is an empty object until the run finishes or waits.
	var trace []TraceStep
	_ = json.Unmarshal(runs[0].Trace, &trace)
	var comments []*db.SLRecordComment
	require.NoError(f.t, f.db.Where("author_workflow_id = ? AND kind = ?", wf.ID, db.SLRecordCommentKindComment).Order("id ASC").Find(&comments).Error)
	return string(runs[0].Status), lo.Map(trace, func(s TraceStep, _ int) string {
			return strings.TrimSpace(s.StepID + " " + lo.CoalesceOrEmpty(s.Branch, lo.Ternary(s.Status == TraceSucceeded, "", s.Status)))
		}),
		lo.Map(comments, func(c *db.SLRecordComment, _ int) string { return c.Body })
}

func (f *waitFixture) question(record *db.SLRecord) *db.SLRecordComment {
	f.t.Helper()
	var question db.SLRecordComment
	require.NoError(f.t, f.db.Where("sl_record_id = ? AND kind = ?", record.ID, db.SLRecordCommentKindAttention).Order("id DESC").First(&question).Error)
	return &question
}

func (f *waitFixture) answer(record *db.SLRecord, option, text string) error {
	_, err := f.hub.Answer(f.ctx, f.project, f.table, record, collab.Origin{UserID: f.ben.ID}, db.CommentAnswers{AttentionID: f.question(record).ID, OptionIDs: []string{option}, Text: text})
	return err
}

func (f *waitFixture) report(record *db.SLRecord, bot *db.User, body string, report db.CommentReport) {
	f.t.Helper()
	_, err := f.hub.CreateReport(f.ctx, f.project, f.table, record, collab.Origin{UserID: bot.ID}, body, report)
	require.NoError(f.t, err)
}

func (f *waitFixture) output(wf *db.Workflow, stepID string) map[string]interface{} {
	f.t.Helper()
	var job db.WorkflowJob
	require.NoError(f.t, f.db.Where("workflow_id = ?", wf.ID).First(&job).Error)
	state := map[string]map[string]interface{}{}
	_ = json.Unmarshal(job.State, &state)
	return state[stepID]
}

func TestAskStep(t *testing.T) {
	f := newWaitFixture(t)
	wf, record := f.start(
		f.say("before", "asking"),
		f.askStep("ask", []Step{f.say("yes", "{{steps.ask.option}}: {{steps.ask.text}} by {{steps.ask.by.name}}")}, []Step{f.say("no", "{{steps.ask.status}}")}),
		f.say("after", "done"),
	)
	status, steps, comments := f.run(wf)
	assert.Equal(t, "waiting", status)
	assert.Equal(t, []string{"before", "ask waiting"}, steps)
	assert.Equal(t, []string{"asking"}, comments)
	var trace []TraceStep
	require.NoError(t, json.Unmarshal(f.runs(t, wf)[0].Trace, &trace))
	assert.WithinDuration(t, time.Now().Add(2*time.Hour), *trace[1].WaitUntil, time.Minute)
	assert.Equal(t, int64(1), f.count(t, &db.WorkflowJob{}, "attempts = 0"), "the attempts start over after waiting")
	question := f.question(record)
	assert.Equal(t, "Approve Acme?", question.Body)
	assert.Equal(t, []db.AttentionOption{{ID: "1", Title: "Approve"}, {ID: "2", Title: "Reject"}}, question.Content().Attention.Options)
	f.work()
	status, _, _ = f.run(wf)
	assert.Equal(t, "waiting", status, "nothing runs meanwhile")

	// Something else on the record is not the answer.
	_, err := f.hub.CreateComment(f.ctx, f.project, f.table, record, collab.Origin{UserID: f.ann.ID}, collab.CommentOptions{Body: "hm", ReplyToID: question.ID})
	require.NoError(t, err)
	f.report(record, f.bot, "ready", db.CommentReport{Status: db.ReportReady})
	status, _, _ = f.run(wf)
	assert.Equal(t, "waiting", status)

	require.NoError(t, f.answer(record, "2", "too expensive"))
	status, _, _ = f.run(wf)
	assert.Equal(t, "queued", status, "resumed together with the answer")
	f.work()
	status, steps, comments = f.run(wf)
	assert.Equal(t, "succeeded", status)
	assert.Equal(t, []string{"before", "ask then", "yes", "after"}, steps)
	assert.Equal(t, []string{"asking", "Reject: too expensive by Ben", "done"}, comments, "the steps before are not repeated")
	require.NoError(t, json.Unmarshal(f.runs(t, wf)[0].Trace, &trace))
	assert.Equal(t, []bool{true, false, false, false}, lo.Map(trace, func(s TraceStep, _ int) bool { return s.Reused }), "the answer is new to the run")
	output := f.output(wf, "ask")
	assert.Equal(t, []interface{}{true, "answered", "Reject", []interface{}{"Reject"}, "Reject\n\ntoo expensive"}, []interface{}{output["answered"], output["status"], output["option"], output["options"], output["answer"]})
	assert.Error(t, f.answer(record, "1", ""))
	assert.Equal(t, int64(1), f.count(t, &db.SLRecordComment{}, "kind = ?", db.SLRecordCommentKindAttention))
}

func TestAskStepWithoutAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		end    func(f *waitFixture, record *db.SLRecord) error
		status string
	}{
		"withdrawn": {func(f *waitFixture, record *db.SLRecord) error {
			return f.hub.DeleteComment(f.ctx, f.project, f.table, record, collab.Origin{UserID: f.ann.ID}, f.question(record).ID)
		}, "withdrawn"},
		"replaced": {func(f *waitFixture, record *db.SLRecord) error {
			_, err := f.hub.Ask(f.ctx, f.project, f.table, record, collab.Origin{UserID: f.bot.ID}, "Something else?", db.AttentionInput{Options: []db.AttentionOption{{Title: "a"}, {Title: "b"}}})
			return err
		}, "replaced"},
		"too late": {func(f *waitFixture, _ *db.SLRecord) error {
			f.expire()
			return nil
		}, "timeout"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newWaitFixture(t)
			wf, record := f.start(f.askStep("ask", []Step{f.say("yes", "yes")}, []Step{f.say("no", "{{steps.ask.status}}{{steps.ask.option}}")}))
			require.NoError(t, tc.end(f, record))
			f.work()
			status, steps, comments := f.run(wf)
			assert.Equal(t, "succeeded", status)
			assert.Equal(t, []string{"ask else", "no"}, steps)
			assert.Equal(t, []string{tc.status}, comments)

			if name == "too late" {
				require.NoError(t, f.answer(record, "1", ""), "the question stays open")
				f.work()
				status, steps, _ = f.run(wf)
				assert.Equal(t, "succeeded", status)
				assert.Equal(t, []string{"ask else", "no"}, steps)
			}
		})
	}

	f := newWaitFixture(t)
	wf, record := f.start(f.askStep("ask", nil, nil))
	f.write(t, func(b *collab.Batch) {
		require.NoError(t, db.NewSLRecordsStore(b.Tx()).DeleteByID(f.ctx, record.ID, db.SLRecordWriter{}))
	})
	status, _, _ := f.run(wf)
	assert.Equal(t, "waiting", status, "deleted behind the hub")
	f = newWaitFixture(t)
	wf, record = f.start(f.askStep("ask", nil, nil))
	_, err := f.hub.CommitServer(f.ctx, f.project, f.table, []collab.Operation{{Actions: []collab.Action{{Action: collab.ActionDeleteRecords, RecordUIDs: []string{record.UID}}}}}, nil)
	require.NoError(t, err)
	assert.Equal(t, "deleted", f.output(wf, "ask")["status"])

	// The workflow is not published any more, so its table can be deleted.
	f = newWaitFixture(t)
	wf, _ = f.start(f.askStep("ask", nil, nil))
	other, _ := f.start(f.agentStep(AgentConfig{BotID: f.bot.ID}, nil, nil))
	untouched, err := db.NewSLTablesStore(f.db).Create(f.ctx, f.project.ID, db.CreateSLTableOptions{Name: "Untouched"})
	require.NoError(t, err)
	require.NoError(t, f.hub.DeleteTable(f.ctx, f.project, untouched, collab.Origin{UserID: f.ann.ID}))
	status, _, _ = f.run(wf)
	assert.Equal(t, "waiting", status)
	require.NoError(t, f.hub.DeleteTable(f.ctx, f.project, f.table, collab.Origin{UserID: f.ann.ID}))
	assert.Equal(t, "deleted", f.output(wf, "ask")["status"])
	assert.Equal(t, "deleted", f.output(other, "research")["status"])
	f.work()
	for _, wf := range []*db.Workflow{wf, other} {
		status, steps, _ := f.run(wf)
		assert.Equal(t, "succeeded", status)
		assert.Len(t, steps, 1)
		assert.Contains(t, steps[0], " else")
	}
}

// Answering puts the task back to the stage which has started the workflow. That is a write of the workflow itself, so it does not ask again.
func TestAskStepPutsStageBack(t *testing.T) {
	for _, end := range []string{"answered", "withdrawn"} {
		f := newWaitFixture(t)
		options := lo.Map([]db.TaskStage{db.TaskStageWorking, db.TaskStageReview, db.TaskStageAnswer}, func(stage db.TaskStage, _ int) interface{} {
			return map[string]interface{}{"uid": string(stage), "name": string(stage), "color": 1.0}
		})
		stage, err := db.NewSLFieldsStore(f.db).Create(f.ctx, db.CreateSLFieldOptions{
			SLTableID: f.table.ID, Label: "Stage", Type: db.SingleSelectFieldType, Role: db.FieldRoleStage, Position: 10, Metadata: map[string]interface{}{"options": options},
		})
		require.NoError(t, err)
		inReview := Trigger{Type: TriggerRecordMatched, Record: &RecordTrigger{TableUID: f.table.UID, Filters: []Filter{{FieldUID: stage.UID, Op: "eq", Value: constOf(string(db.TaskStageReview))}}}}
		asking := f.publish(t, "Approve", &Spec{Trigger: inReview, Steps: []Step{f.askStep("ask", nil, nil)}})
		other := f.publish(t, "Notice", &Spec{Trigger: inReview, Steps: []Step{f.say("note", "in review")}})
		uid := f.create(t, map[string]interface{}{f.name.UID: "Acme", stage.UID: string(db.TaskStageReview)})
		f.work()
		lead := func() (*db.SLRecord, string) {
			record, err := db.NewSLRecordsStore(f.db).GetByUID(f.ctx, f.table.ID, uid)
			require.NoError(t, err)
			data := map[string]interface{}{}
			require.NoError(t, json.Unmarshal(record.Data, &data))
			return record, Text(data[stage.UID])
		}
		record, at := lead()
		require.Equal(t, string(db.TaskStageAnswer), at)

		if end == "answered" {
			require.NoError(t, f.answer(record, "1", ""))
		} else {
			require.NoError(t, f.hub.DeleteComment(f.ctx, f.project, f.table, record, collab.Origin{UserID: f.ann.ID}, f.question(record).ID))
		}
		f.work()
		record, at = lead()
		assert.Equal(t, string(db.TaskStageReview), at, end)
		assert.Nil(t, record.Attention, end)
		if runs := f.runs(t, asking); assert.Len(t, runs, 1, end) {
			assert.Equal(t, db.WorkflowRunSucceeded, runs[0].Status, end)
		}
		assert.Len(t, f.runs(t, other), 2, "the others learn that it is in review again")
	}
}

func TestWaitTwice(t *testing.T) {
	f := newWaitFixture(t)
	wf, record := f.start(f.askStep("first", nil, []Step{f.askStep("second", []Step{f.say("yes", "{{steps.first.status}} {{steps.second.option}}")}, nil)}))
	f.expire()
	f.work()
	status, steps, _ := f.run(wf)
	assert.Equal(t, "waiting", status)
	assert.Equal(t, []string{"first else", "second waiting"}, steps)
	require.NoError(t, f.answer(record, "1", ""))
	f.work()
	status, steps, comments := f.run(wf)
	assert.Equal(t, "succeeded", status)
	assert.Equal(t, []string{"first else", "second then", "yes"}, steps)
	assert.Equal(t, []string{"timeout Approve"}, comments)
	assert.Equal(t, int64(2), f.count(t, &db.SLRecordComment{}, "kind = ?", db.SLRecordCommentKindAttention), "the first is not asked again")
}

func TestWaitSurvivesFailures(t *testing.T) {
	f := newWaitFixture(t)
	delays := jobRetryDelays
	jobRetryDelays = []time.Duration{time.Hour}
	t.Cleanup(func() { jobRetryDelays = delays })
	mail := Step{ID: "mail", Type: StepEmail, Config: &EmailConfig{Credential: f.smtp.UID, To: constOf("ann@example.com"), Subject: vp("steps.ask.status"), Content: constOf("x")}}
	for i, end := range []string{"answered", "timeout"} {
		wf, record := f.start(f.askStep("ask", nil, nil), mail)
		f.actions.fail = 1
		if end == "answered" {
			require.NoError(t, f.answer(record, "1", ""))
		} else {
			f.expire()
		}
		f.work()
		status, _, _ := f.run(wf)
		assert.Equal(t, "running", status, "to be tried again")
		require.NoError(t, f.db.Model(&db.WorkflowJob{}).Where("workflow_id = ?", wf.ID).Update("run_after", time.Now().Add(-time.Second)).Error)
		f.work()
		status, _, _ = f.run(wf)
		assert.Equal(t, "succeeded", status)
		assert.Equal(t, end, f.actions.sent()[i].Subject)
		assert.Equal(t, int64(i+1), f.count(t, &db.SLRecordComment{}, "kind = ?", db.SLRecordCommentKindAttention))
	}

	// A question which can not be asked fails the run at once, without anything left waiting.
	bad := f.askStep("ask", nil, nil)
	bad.Config.(*AskConfig).Options = &Value{Kind: ValueTemplate, Template: "{{trigger.record.uid}}"}
	wf, _ := f.start(bad)
	status, steps, _ := f.run(wf)
	assert.Equal(t, "failed", status)
	assert.Equal(t, []string{"ask failed"}, steps)
	assert.Contains(t, string(f.runs(t, wf)[0].Error), "2 to 5 different options")
	assert.Zero(t, f.count(t, &db.WorkflowJob{}, "status = ?", db.WorkflowJobWaiting))
}

func TestWaitKeepsDecisions(t *testing.T) {
	f := newWaitFixture(t)
	// The lead is renamed while waiting, so that the condition would turn out differently.
	find := Step{ID: "find", Type: StepQuery, Config: &QueryConfig{TableUID: f.table.UID, Filters: []Filter{{FieldUID: f.name.UID, Op: "eq", Value: constOf("Acme")}}}}
	check := Step{ID: "check", Type: StepCondition, Config: &ConditionConfig{Conditions: []Condition{{Left: vv("steps.find.found"), Op: "eq", Right: constOf(true)}}},
		Then: []Step{f.askStep("ask", []Step{f.say("yes", "yes")}, nil)}, Else: []Step{f.say("gone", "gone")}}
	wf, record := f.start(find, check)
	assert.Equal(t, "then", f.output(wf, "check")["branch"])
	require.NoError(t, f.db.Exec(`UPDATE workflow_jobs SET state = jsonb_set(state, '{find,found}', 'false')`).Error)
	require.NoError(t, f.answer(record, "1", ""))
	f.work()
	_, steps, comments := f.run(wf)
	assert.Equal(t, []string{"find", "check then", "ask then", "yes"}, steps)
	assert.Equal(t, []string{"yes"}, comments)
}

func TestAgentStep(t *testing.T) {
	then, otherwise := func(f *waitFixture) []Step {
		return []Step{f.say("done", "{{steps.research.report}}|{{steps.research.outcome}}")}
	}, func(f *waitFixture) []Step {
		return []Step{f.say("undone", "{{steps.research.status}}|{{steps.research.report}}")}
	}
	f := newWaitFixture(t)
	wf, record := f.start(f.agentStep(AgentConfig{BotID: f.bot.ID}, then(f), otherwise(f)))
	status, steps, comments := f.run(wf)
	assert.Equal(t, "waiting", status)
	assert.Equal(t, []string{"research waiting"}, steps)
	assert.Equal(t, []string{fmt.Sprintf("<@%d> Research the lead", f.bot.ID)}, comments)
	var event db.ProjectEvent
	require.NoError(t, f.db.Where("type = ?", db.EventCommentCreated).First(&event).Error)
	assert.Equal(t, []int64{f.bot.ID}, []int64(event.Addressed), "the bot is asked explicitly")
	latest, err := db.NewSLRecordsStore(f.db).GetByID(f.ctx, record.ID)
	require.NoError(t, err)
	assert.Contains(t, string(latest.Data), fmt.Sprintf(`%q: [%d]`, f.agent.UID, f.bot.ID), "the board shows who works on it")

	for _, s := range []db.ReportStatus{db.ReportProgress, db.ReportWaiting, db.ReportBlocked} {
		f.report(record, f.bot, "not yet", db.CommentReport{Status: s})
	}
	f.report(record, f.bot2, "mine is ready", db.CommentReport{Status: db.ReportReady})
	status, _, _ = f.run(wf)
	assert.Equal(t, "waiting", status)
	f.report(record, f.bot, "a good one", db.CommentReport{Status: db.ReportReady, URL: "https://example.com"})
	f.work()
	status, steps, comments = f.run(wf)
	assert.Equal(t, "succeeded", status)
	assert.Equal(t, []string{"research then", "done"}, steps)
	assert.Equal(t, "a good one|", comments[1])
	assert.Equal(t, "https://example.com", f.output(wf, "research")["url"])
	f.report(record, f.bot, "again", db.CommentReport{Status: db.ReportReady})
	f.work()
	_, _, comments = f.run(wf)
	assert.Len(t, comments, 2, "only the first result counts")

	for name, tc := range map[string]struct {
		report db.CommentReport
		want   string
	}{
		"failed":  {db.CommentReport{Status: db.ReportFailed}, "failed|x"},
		"merged":  {db.CommentReport{Status: db.ReportEnded, Outcome: db.TaskOutcomeMerged}, "x|merged"},
		"stopped": {db.CommentReport{Status: db.ReportEnded, Outcome: db.TaskOutcomeStopped}, "ended|x"},
	} {
		wf, record := f.start(f.agentStep(AgentConfig{BotID: f.bot.ID}, then(f), otherwise(f)))
		f.report(record, f.bot, "x", tc.report)
		f.work()
		_, _, comments := f.run(wf)
		assert.Equal(t, tc.want, comments[1], name)
	}
}

func TestAgentOfRecord(t *testing.T) {
	f := newWaitFixture(t)
	wf, _ := f.start(f.agentStep(AgentConfig{}, nil, nil))
	status, _, _ := f.run(wf)
	assert.Equal(t, "failed", status)
	assert.Contains(t, string(f.runs(t, wf)[0].Error), "the record has no agent")
	blank := f.agentStep(AgentConfig{BotID: f.bot.ID}, nil, nil)
	blank.Config.(*AgentConfig).Task = &Value{Kind: ValueTemplate, Template: " {{trigger.record.fields." + f.agent.UID + "}} "}
	wf, _ = f.start(blank)
	assert.Contains(t, string(f.runs(t, wf)[0].Error), "the comment is empty")

	spec := &Spec{Trigger: Trigger{Type: TriggerRecordCreated, Record: &RecordTrigger{TableUID: f.table.UID}}, Steps: []Step{f.agentStep(AgentConfig{}, nil, nil)}}
	wf = f.publish(t, "Assigned", spec)
	uid := f.create(t, map[string]interface{}{f.agent.UID: []interface{}{float64(f.bot2.ID)}})
	f.work()
	status, _, comments := f.run(wf)
	assert.Equal(t, "waiting", status)
	assert.Equal(t, []string{fmt.Sprintf("<@%d> Research the lead", f.bot2.ID)}, comments)
	record, err := db.NewSLRecordsStore(f.db).GetByUID(f.ctx, f.table.ID, uid)
	require.NoError(t, err)
	assert.Contains(t, string(record.Data), fmt.Sprintf(`[%d]`, f.bot2.ID))

	// People in the field are not asked, and a bot asked by the step does not replace the one in the field.
	run := func(cfg AgentConfig, agent *db.User) (string, []string, string) {
		wf := f.publish(t, "Assigned", &Spec{Trigger: spec.Trigger, Steps: []Step{f.agentStep(cfg, nil, nil)}})
		uid := f.create(t, map[string]interface{}{f.agent.UID: []interface{}{float64(agent.ID)}})
		require.NoError(t, f.db.Model(wf).Update("enabled", false).Error)
		f.work()
		status, _, comments := f.run(wf)
		record, err := db.NewSLRecordsStore(f.db).GetByUID(f.ctx, f.table.ID, uid)
		require.NoError(t, err)
		return status, comments, string(record.Data)
	}
	require.NoError(t, f.db.Model(wf).Update("enabled", false).Error)
	status, comments, _ = run(AgentConfig{}, f.ann)
	assert.Equal(t, "failed", status)
	assert.Empty(t, comments)
	status, comments, data := run(AgentConfig{BotID: f.bot.ID}, f.bot2)
	assert.Equal(t, "waiting", status)
	assert.Equal(t, []string{fmt.Sprintf("<@%d> Research the lead", f.bot.ID)}, comments)
	assert.Contains(t, data, fmt.Sprintf(`[%d]`, f.bot2.ID), "the agent is kept")

	// An older record of another table with the same UID, which the clients choose, does not tell who is asked.
	elsewhere, err := db.NewSLTablesStore(f.db).Create(f.ctx, f.project.ID, db.CreateSLTableOptions{Name: "Elsewhere"})
	require.NoError(t, err)
	older, err := db.NewSLRecordsStore(f.db).Create(f.ctx, elsewhere.ID, []byte(fmt.Sprintf(`{%q:[%d]}`, f.agent.UID, f.bot.ID)), db.SLRecordWriter{})
	require.NoError(t, err)
	wf = f.publish(t, "Assigned", spec)
	uid = f.create(t, map[string]interface{}{f.agent.UID: []interface{}{float64(f.bot2.ID)}})
	require.NoError(t, f.db.Model(older).Update("uid", uid).Error)
	f.work()
	status, _, comments = f.run(wf)
	assert.Equal(t, "waiting", status)
	assert.Equal(t, []string{fmt.Sprintf("<@%d> Research the lead", f.bot2.ID)}, comments)
}

func TestWaitTimeout(t *testing.T) {
	for in, want := range map[WaitTimeout]time.Duration{
		{}:                             24 * time.Hour,
		{Timeout: 90, Unit: "minutes"}: 90 * time.Minute,
		{Timeout: 30, Unit: "days"}:    30 * 24 * time.Hour,
		{Timeout: 31, Unit: "days"}:    0,
		{Timeout: -1, Unit: "hours"}:   0,
		{Timeout: 5, Unit: "weeks"}:    0,
		{Unit: "days"}:                 0,
	} {
		got, ok := in.duration()
		assert.Equal(t, want != 0, ok, in)
		if ok {
			assert.Equal(t, want, got)
		}
	}
}

func TestOptionLines(t *testing.T) {
	assert.Equal(t, []string{"Yes", "No"}, optionLines(" Yes\n\n No \r\n"))
	assert.Equal(t, []string{"Yes", "No"}, optionLines([]interface{}{"Yes", "", " No"}), "such as the values of a multiple select")
	assert.Empty(t, optionLines(nil))
}

func TestWaitChecks(t *testing.T) {
	f := newWaitFixture(t)
	codes := func(steps []Step, trigger Trigger, async ...AsyncFlow) []string {
		t.Helper()
		issues, err := Check(f.ctx, f.db, f.project, &Spec{Trigger: trigger, Steps: steps, Async: async})
		require.NoError(t, err)
		return lo.Map(issues, func(i Issue, _ int) string { return i.Code + " " + i.Target })
	}
	created := Trigger{Type: TriggerRecordCreated, Record: &RecordTrigger{TableUID: f.table.UID}}
	ask := func(change func(c *AskConfig)) []Step {
		step := f.askStep("ask", nil, nil)
		change(step.Config.(*AskConfig))
		return []Step{step}
	}
	assert.Empty(t, codes(ask(func(*AskConfig) {}), created))
	assert.Empty(t, codes(ask(func(c *AskConfig) { c.WaitTimeout = WaitTimeout{Timeout: 30, Unit: "days"} }), created))
	assert.Empty(t, codes(ask(func(c *AskConfig) { c.Options = &Value{Kind: ValueTemplate, Template: "{{trigger.record.uid}}"} }), created), "only known when asking")
	assert.Equal(t, []string{"step.invalid_wait step:ask"}, codes(ask(func(c *AskConfig) { c.Timeout = 31; c.Unit = "days" }), created))
	assert.Equal(t, []string{"step.invalid_choices step:ask"}, codes(ask(func(c *AskConfig) { c.Options = &Value{Kind: ValueTemplate, Template: "Only one"} }), created))
	assert.Equal(t, []string{"step.invalid_choices step:ask"}, codes(ask(func(c *AskConfig) { c.Options = constOf("same\nsame") }), created))
	assert.Equal(t, []string{"trigger.bot_missing step:research"}, codes([]Step{f.agentStep(AgentConfig{BotID: f.ann.ID}, nil, nil)}, created))
	require.NoError(t, db.NewSLFieldsStore(f.db).DeleteByID(f.ctx, f.agent.ID))
	assert.Equal(t, []string{"step.no_agent step:research"}, codes([]Step{f.agentStep(AgentConfig{}, nil, nil)}, created))

	// An API answers at once, only its async flows wait.
	api := f.spec.Trigger
	respond := Step{ID: "respond", Type: StepResponse, Config: &ResponseConfig{Status: 200}}
	question := f.askStep("ask", nil, nil)
	question.Config.(*AskConfig).RecordUID, question.Config.(*AskConfig).Question = constOf("rec"), constOf("Really?")
	assert.Equal(t, []string{"step.async_only step:ask"}, codes([]Step{question, respond}, api))
	assert.Empty(t, codes([]Step{respond}, api, AsyncFlow{ID: "later", Event: EventSucceeded, Steps: []Step{question}}))
}

func TestWaitPreview(t *testing.T) {
	f := newWaitFixture(t)
	uid := f.create(t, map[string]interface{}{f.name.UID: "Acme"})
	spec := &Spec{Trigger: Trigger{Type: TriggerRecordCreated, Record: &RecordTrigger{TableUID: f.table.UID}}, Steps: []Step{
		f.agentStep(AgentConfig{BotID: f.bot.ID}, []Step{f.askStep("ask", []Step{f.say("yes", "{{steps.ask.option}}")}, nil)}, nil),
	}}
	wf := f.publish(t, "Wait", spec)
	trigger, err := f.engine.SampleTrigger(f.ctx, f.project, spec, uid)
	require.NoError(t, err)
	result, err := f.engine.Debug(f.ctx, DebugInput{Project: f.project, Workflow: wf, Spec: spec, Trigger: trigger, DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, db.WorkflowRunSucceeded, result.Status)
	assert.Equal(t, []string{"research planned then", "ask planned then", "yes succeeded "}, lo.Map(result.Trace, func(s TraceStep, _ int) string { return s.StepID + " " + s.Status + " " + s.Branch }))
	assert.Contains(t, string(result.Trace[1].Output), `"question":"Approve Acme?"`)
	assert.Contains(t, string(result.Trace[2].Output), "Approve", "the first option is assumed")
	bad := f.askStep("ask", nil, nil)
	bad.Config.(*AskConfig).Options = &Value{Kind: ValueTemplate, Template: "{{trigger.record.uid}}"}
	result, err = f.engine.Debug(f.ctx, DebugInput{Project: f.project, Workflow: wf, Spec: &Spec{Trigger: spec.Trigger, Steps: []Step{bad}}, Trigger: trigger, DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, db.WorkflowRunFailed, result.Status, "asked with a single option")
	assert.Zero(t, f.count(t, &db.SLRecordComment{}, "1 = 1"))
}

func TestWaitInAsyncFlow(t *testing.T) {
	f := newWaitFixture(t)
	question := f.askStep("ask", []Step{{ID: "mail", Type: StepEmail, Config: &EmailConfig{Credential: f.smtp.UID, To: constOf("ann@example.com"), Subject: vp("steps.ask.option"), Content: constOf("x")}}}, nil)
	question.Config.(*AskConfig).RecordUID, question.Config.(*AskConfig).Question = vp("steps.lead.record.uid"), constOf("Really?")
	f.spec.Async = []AsyncFlow{{ID: "later", Event: EventSucceeded, Steps: []Step{question}}}
	f.republish(t)
	response, _ := f.call(t, `{"name":"Acme","email":"a@example.com"}`, nil)
	require.Equal(t, 201, response.Code)
	f.work()
	var record db.SLRecord
	require.NoError(t, f.db.First(&record).Error)
	jobs := func() []string {
		var list []*db.WorkflowJob
		require.NoError(t, f.db.Order("id").Find(&list).Error)
		return lo.Map(list, func(j *db.WorkflowJob, _ int) string {
			var trace []TraceStep
			require.NoError(t, json.Unmarshal(j.Trace, &trace))
			return j.FlowID + " " + string(j.Status) + ": " + trace[0].StepID + " " + trace[0].Status
		})
	}
	assert.Equal(t, []string{"later waiting: ask waiting"}, jobs())
	assert.Equal(t, db.WorkflowRunSucceeded, f.runs(t, f.api)[0].Status, "the API has responded")
	require.NoError(t, f.answer(&record, "1", ""))
	f.work()
	assert.Equal(t, []string{"later succeeded: ask succeeded"}, jobs())
	assert.Equal(t, db.WorkflowRunSucceeded, f.runs(t, f.api)[0].Status)
	assert.Len(t, f.actions.sent(), 1)
}

func TestWaitingRunsKeptAndDeleted(t *testing.T) {
	f := newWaitFixture(t)
	wf, record := f.start(f.askStep("ask", []Step{f.say("yes", "yes")}, nil))
	deleted, err := db.NewWorkflowRunsStore(f.db).DeleteBefore(f.ctx, time.Now().Add(time.Hour))
	require.NoError(t, err)
	assert.Zero(t, deleted, "still in progress")

	require.NoError(t, db.NewWorkflowsStore(f.db).DeleteByID(f.ctx, wf.ID))
	status, _, _ := f.run(wf)
	assert.Equal(t, "failed", status)
	assert.Contains(t, string(f.runs(t, wf)[0].Error), db.WorkflowDeletedMessage)
	assert.Equal(t, int64(1), f.count(t, &db.WorkflowJob{}, "status = ? AND error = ?", db.WorkflowJobFailed, db.WorkflowDeletedMessage))
	require.NoError(t, f.answer(record, "1", ""))
	f.work()
	_, _, comments := f.run(wf)
	assert.Empty(t, comments)
}

func TestWaitWithWorkers(t *testing.T) {
	f := newWaitFixture(t)
	f.engine.Start(f.ctx)
	t.Cleanup(func() { require.NoError(t, f.engine.Shutdown(context.Background(), context.Background())) })
	spec := &Spec{Trigger: Trigger{Type: TriggerRecordCreated, Record: &RecordTrigger{TableUID: f.table.UID}}, Steps: []Step{f.askStep("ask", []Step{f.say("yes", "yes")}, nil)}}
	wf := f.publish(t, "Wait", spec)
	uids := lo.Times(5, func(int) string { return f.create(t, map[string]interface{}{f.name.UID: "Acme"}) })
	statuses := func(want db.WorkflowRunStatus) func() bool {
		return func() bool {
			return lo.EveryBy(f.runs(t, wf), func(r *db.WorkflowRun) bool { return r.Status == want })
		}
	}
	require.Eventually(t, statuses(db.WorkflowRunWaiting), 10*time.Second, 20*time.Millisecond)
	for _, uid := range uids {
		record, err := db.NewSLRecordsStore(f.db).GetByUID(f.ctx, f.table.ID, uid)
		require.NoError(t, err)
		require.NoError(t, f.answer(record, "1", ""))
	}
	require.Eventually(t, statuses(db.WorkflowRunSucceeded), 10*time.Second, 20*time.Millisecond, "the workers are woken by the answers")
	assert.Equal(t, int64(5), f.count(t, &db.SLRecordComment{}, "body = ?", "yes"))
	assert.Zero(t, f.count(t, &db.WorkflowJob{}, "wait IS NOT NULL OR wait_record_id <> 0"))
}

// The question and the suspending of the job are in the same transaction, so a question is never asked without the job waiting for it.
func TestSuspendFailsWithQuestion(t *testing.T) {
	f := newWaitFixture(t)
	tries := 0
	require.NoError(t, f.db.Callback().Update().Before("gorm:update").Register("test:lose_lease", func(tx *gorm.DB) {
		if values, ok := tx.Statement.Dest.(map[string]interface{}); ok && values["status"] == db.WorkflowJobWaiting {
			if tries++; tries == 1 {
				_ = tx.AddError(tx.Session(&gorm.Session{NewDB: true}).Exec("UPDATE workflow_jobs SET token = token + 1").Error)
			}
		}
	}))
	wf, _ := f.start(f.askStep("ask", nil, nil))
	assert.Equal(t, 2, tries, "tried again after losing the lease")
	status, _, _ := f.run(wf)
	assert.Equal(t, "waiting", status)
	assert.Equal(t, int64(1), f.count(t, &db.SLRecordComment{}, "1 = 1"))
}
