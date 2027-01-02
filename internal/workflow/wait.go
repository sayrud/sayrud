package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/routeutil"
)

// maxWait is the longest a step waits, the same as the retention of the runs.
const maxWait = runRetention

// waitUnits are the units of WaitTimeout.
var waitUnits = map[string]time.Duration{"minutes": time.Minute, "hours": time.Hour, "days": 24 * time.Hour}

// WaitTimeout is the part of the config of the waiting steps about how long they wait at most.
type WaitTimeout struct {
	// Timeout is the maximum wait in the specified unit. Omitting both fields defaults to one day.
	Timeout int `json:"timeout,omitempty"`
	// Unit is minutes, hours or days.
	Unit string `json:"unit,omitempty" enums:"minutes,hours,days"`
}

// duration returns the longest time to wait, a day if not configured, and whether it is valid.
func (t WaitTimeout) duration() (time.Duration, bool) {
	if t.Timeout == 0 && t.Unit == "" {
		return 24 * time.Hour, true
	}
	d := time.Duration(t.Timeout) * waitUnits[t.Unit]
	return d, t.Timeout > 0 && d > 0 && d <= maxWait
}

// AskConfig is the config of an ask step, the question is asked by the workflow and answered by a click.
type AskConfig struct {
	// TableUID identifies the table containing the record to ask about.
	TableUID string `json:"tableUID"`
	// RecordUID resolves to the record on which to post the question.
	RecordUID *Value `json:"recordUID,omitempty"`
	// Question supplies the Markdown text of the question.
	Question *Value `json:"question,omitempty"`
	// Options resolves to two to five possible answers, one per line.
	Options *Value `json:"options,omitempty"`
	// Asked are the members who can answer, empty for anyone who can comment.
	Asked *Value `json:"asked,omitempty"`
	// Multiple allows more than one option to be selected.
	Multiple bool `json:"multiple,omitempty"`
	// AllowText permits a free-text answer alongside the options.
	AllowText bool `json:"allowText,omitempty"`
	// WaitTimeout limits how long the step waits for an answer.
	WaitTimeout
}

// AgentConfig is the config of an agent step, which gives a task to a bot by mentioning it on a record.
type AgentConfig struct {
	// TableUID identifies the table containing the task.
	TableUID string `json:"tableUID"`
	// RecordUID resolves to the record on which to mention the bot.
	RecordUID *Value `json:"recordUID,omitempty"`
	// BotID is the bot, 0 for the one in the agent field of the record.
	BotID int64 `json:"botID,omitempty"`
	// Task is the Markdown text telling what to do.
	Task *Value `json:"task,omitempty"`
	// WaitTimeout limits how long the step waits for the bot's report.
	WaitTimeout
}

// waitBranches are the outputs deciding the branches of the waiting steps.
var waitBranches = map[string]string{StepAsk: "answered", StepAgent: "done"}

// jobWait is what a suspended job waits for: the end of the question, or a report of the bot on the record.
type jobWait struct {
	StepID     string `json:"stepID"`
	QuestionID int64  `json:"questionID,omitempty"`
	BotID      int64  `json:"botID,omitempty"`
}

// How the waiting ends besides the statuses of the questions and the reports.
const (
	waitTimedOut      = "timeout"
	waitRecordDeleted = "deleted"
)

// missed returns the output of the step if it ends without an answer or a report.
func (w *jobWait) missed(status string) map[string]interface{} {
	if w.QuestionID != 0 {
		return map[string]interface{}{"answered": false, "status": status, "option": "", "options": []interface{}{}, "text": "", "answer": "", "by": nil}
	}
	return map[string]interface{}{"done": false, "status": status, "outcome": "", "report": "", "url": ""}
}

// resolve returns the output of the step after the resolution, nil if it still waits.
func (w *jobWait) resolve(ctx context.Context, tx *gorm.DB, r collab.Resolution) (map[string]interface{}, error) {
	if r.Comment == nil {
		return w.missed(waitRecordDeleted), nil
	}
	content := r.Comment.Content()
	switch {
	case w.QuestionID != 0 && r.Comment.ID == w.QuestionID && content.Attention != nil:
		if content.Attention.Status != db.AttentionAnswered {
			return w.missed(string(content.Attention.Status)), nil
		}
		return answerOutput(ctx, tx, r.Comment.SLTableID, content.Attention)
	case w.BotID != 0 && r.Comment.AuthorID == w.BotID && content.Report != nil:
		return reportOutput(content.Report, r.Comment.Body), nil
	}
	return nil, nil
}

// answerOutput returns the output of an answered question.
func answerOutput(ctx context.Context, tx *gorm.DB, tableID int64, attention *db.CommentAttention) (map[string]interface{}, error) {
	reply, err := db.NewSLRecordCommentsStore(tx).GetByID(ctx, attention.AnswerID)
	if err != nil {
		return nil, errors.Wrap(err, "get answer")
	}
	table, err := db.NewSLTablesStore(tx).GetByID(ctx, tableID)
	if err != nil {
		return nil, errors.Wrap(err, "get table")
	}
	directory, err := routeutil.LoadDirectory(ctx, tx, table.ProjectID)
	if err != nil {
		return nil, err
	}
	titles := lo.FilterMap(attention.Options, func(o db.AttentionOption, _ int) (interface{}, bool) {
		return o.Title, slices.Contains(attention.AnswerOptionIDs, o.ID)
	})
	output := map[string]interface{}{
		"answered": true, "status": string(attention.Status), "option": "", "options": titles, "text": "", "answer": reply.Body, "by": writerOutput(directory, reply.Author()),
	}
	if len(titles) > 0 {
		output["option"] = titles[0]
	}
	if answers := reply.Content().Answers; answers != nil {
		output["text"] = answers.Text
	}
	return output, nil
}

// reportOutput returns the output after the report, nil if the bot goes on working on the task or a person has to unblock it.
func reportOutput(report *db.CommentReport, body string) map[string]interface{} {
	done := false
	switch report.Status {
	case db.ReportReady:
		done = true
	case db.ReportEnded:
		done = report.Outcome == db.TaskOutcomeCompleted || report.Outcome == db.TaskOutcomeMerged
	case db.ReportFailed:
	default:
		return nil
	}
	return map[string]interface{}{"done": done, "status": string(report.Status), "outcome": string(report.Outcome), "report": body, "url": report.URL}
}

// Resolved resumes the runs waiting for the resolutions in their write transaction.
func (e *Engine) Resolved(ctx context.Context, tx *gorm.DB, resolutions []collab.Resolution) (int, error) {
	byRecord := lo.GroupBy(resolutions, func(r collab.Resolution) int64 { return r.SLRecordID })
	jobs := db.NewWorkflowJobsStore(tx)
	resumed := 0
	for _, ids := range lo.Chunk(lo.Keys(byRecord), 1000) {
		waiting, err := jobs.ListWaiting(ctx, ids)
		if err != nil {
			return 0, errors.Wrap(err, "list waiting jobs")
		}
		for _, job := range waiting {
			var wait jobWait
			if err := json.Unmarshal(job.Wait, &wait); err != nil {
				return 0, errors.Wrapf(err, "decode wait of job %d", job.ID)
			}
			for _, r := range byRecord[job.WaitRecordID] {
				output, err := wait.resolve(ctx, tx, r)
				if err != nil {
					return 0, err
				}
				if output == nil {
					continue
				}
				if err := resumeJob(ctx, tx, job, wait.StepID, output); err != nil {
					return 0, err
				}
				resumed++
				break
			}
		}
	}
	return resumed, nil
}

func resumeJob(ctx context.Context, tx *gorm.DB, job *db.WorkflowJob, stepID string, output interface{}) error {
	state := map[string]json.RawMessage{}
	_ = json.Unmarshal(job.State, &state)
	state[stepID] = marshalJSON(output)
	if err := db.NewWorkflowJobsStore(tx).Resume(ctx, job.ID, marshalJSON(state)); err != nil {
		return errors.Wrap(err, "resume job")
	}
	if job.FlowID != MainFlow {
		return nil
	}
	return errors.Wrap(db.NewWorkflowRunsStore(tx).Requeue(ctx, job.RunID), "requeue run")
}

// errSuspended unwinds the execution of a job whose step has started to wait.
var errSuspended = errors.New("the job is suspended")

// decision is what is saved of a condition when the job is suspended, as it may turn out differently by the time the job goes on.
type decision struct {
	Branch string `json:"branch"`
}

// suspend parks the job in the transaction starting what the step waits for, so that they happen together. The steps completed so far, with their outputs in
// state, are not run again.
func (e *Engine) suspend(ctx context.Context, tx *gorm.DB, job *db.WorkflowJob, state map[string]json.RawMessage, trace []TraceStep, step *Step, recordID int64, wait jobWait, timeout time.Duration) error {
	until := dbutil.Now().Add(timeout)
	wait.StepID = step.ID
	for _, t := range trace {
		if t.Type == StepCondition {
			state[t.StepID] = marshalJSON(decision{Branch: t.Branch})
		}
	}
	raw := marshalJSON(append(slices.Clone(trace), TraceStep{StepID: step.ID, Type: step.Type, Name: step.Name, Status: TraceWaiting, WaitUntil: &until}))
	owned, err := db.NewWorkflowJobsStore(tx).Suspend(ctx, job, db.SuspendWorkflowJobOptions{RecordID: recordID, Wait: marshalJSON(wait), Until: until, State: marshalJSON(state), Trace: raw})
	if err != nil {
		return err
	}
	if !owned {
		return errLeaseLost
	}
	if job.FlowID != MainFlow {
		return nil
	}
	return errors.Wrap(db.NewWorkflowRunsStore(tx).Wait(ctx, job.RunID, raw), "mark run as waiting")
}

// recordOf returns the table and the UID of the record which a step is about.
func (x *execution) recordOf(tableUID string, record *Value) (*tableInfo, string, error) {
	info, err := x.table(tableUID)
	if err != nil {
		return nil, "", err
	}
	v, err := x.scope.Resolve(record)
	if err != nil {
		return nil, "", err
	}
	uid := Text(v)
	if uid == "" {
		return nil, "", db.ErrSLRecordNotFound
	}
	return info, uid, nil
}

// question returns the text and the options of the ask step.
func (x *execution) question(cfg *AskConfig, info *tableInfo) (string, db.AttentionInput, error) {
	input := db.AttentionInput{Multiple: cfg.Multiple, AllowText: cfg.AllowText}
	body, err := x.markdown(cfg.Question, info)
	if err != nil {
		return "", input, err
	}
	options, err := x.scope.Resolve(cfg.Options)
	if err != nil {
		return "", input, err
	}
	for _, title := range optionLines(options) {
		input.Options = append(input.Options, db.AttentionOption{Title: title})
	}
	asked, err := x.scope.Resolve(cfg.Asked)
	if err != nil {
		return "", input, err
	}
	directory, err := x.members(info)
	if err != nil {
		return "", input, err
	}
	members, err := toCellValue(askedField, asked, directory)
	if err != nil {
		return "", input, err
	}
	input.AskedUserIDs = routeutil.MemberIDs(members)
	return body, input, nil
}

// askedField accepts the members of a variable the same way as writing a member field.
var askedField = newMemberField("asked")

// optionLines returns the options, one for each line of a text or each item of an array.
func optionLines(v interface{}) []string {
	lines := strings.Split(Text(v), "\n")
	if items, ok := v.([]interface{}); ok {
		lines = lo.Map(items, func(item interface{}, _ int) string { return Text(item) })
	}
	return lo.Compact(lo.Map(lines, func(line string, _ int) string { return strings.TrimSpace(line) }))
}

func (x *execution) ask(step *Step) (interface{}, error) {
	cfg := configOf[AskConfig](step)
	info, recordUID, err := x.recordOf(cfg.TableUID, cfg.RecordUID)
	if err != nil {
		return nil, err
	}
	body, input, err := x.question(cfg, info)
	if err != nil {
		return nil, err
	}
	timeout, _ := cfg.duration()
	return x.wait(info, func(b *collab.Batch) (int64, jobWait, error) {
		comment, err := b.Ask(info.table, recordUID, body, input)
		if err != nil {
			return 0, jobWait{}, err
		}
		return comment.SLRecordID, jobWait{QuestionID: comment.ID}, nil
	}, step, timeout)
}

// previewAsk assumes that the first option is chosen.
func (x *execution) previewAsk(step *Step) (interface{}, error) {
	cfg := configOf[AskConfig](step)
	info, _, err := x.recordOf(cfg.TableUID, cfg.RecordUID)
	if err != nil {
		return nil, err
	}
	body, input, err := x.question(cfg, info)
	if err != nil {
		return nil, err
	}
	if input, err = input.Check(); err != nil {
		return nil, err
	}
	first := input.Options[0].Title
	return map[string]interface{}{
		"question": body, "choices": lo.Map(input.Options, func(o db.AttentionOption, _ int) string { return o.Title }),
		"answered": true, "status": string(db.AttentionAnswered), "option": first, "options": []string{first}, "text": "", "answer": first, "by": nil,
	}, nil
}

// request returns the bot of the agent step and the comment asking it.
func (x *execution) request(cfg *AgentConfig, info *tableInfo, recordUID string) (int64, string, error) {
	task, err := x.markdown(cfg.Task, info)
	if err != nil {
		return 0, "", err
	}
	text := strings.TrimSpace(task)
	if text == "" {
		return 0, "", collab.ErrCommentEmpty
	}
	botID := cfg.BotID
	if botID == 0 {
		record, err := db.NewSLRecordsStore(x.reader()).GetByUID(x.ctx, info.table.ID, recordUID)
		if err != nil {
			return 0, "", err
		}
		if botID = agentOf(info, record); botID == 0 {
			return 0, "", &ActionError{Message: "the record has no agent"}
		}
	}
	return botID, fmt.Sprintf("<@%d> %s", botID, text), nil
}

// agentOf returns the bot in the agent field of the record, 0 if there is none.
func agentOf(info *tableInfo, record *db.SLRecord) int64 {
	field := db.SLFieldList(info.fields).ByRole(db.FieldRoleAgent)
	if field == nil {
		return 0
	}
	data := map[string]interface{}{}
	_ = json.Unmarshal(record.Data, &data)
	id, _ := lo.Find(routeutil.MemberIDs(data[field.UID]), func(id int64) bool { user := info.directory.User(id); return user != nil && user.IsBot() })
	return id
}

func (x *execution) agent(step *Step) (interface{}, error) {
	cfg := configOf[AgentConfig](step)
	info, recordUID, err := x.recordOf(cfg.TableUID, cfg.RecordUID)
	if err != nil {
		return nil, err
	}
	botID, body, err := x.request(cfg, info, recordUID)
	if err != nil {
		return nil, err
	}
	timeout, _ := cfg.duration()
	return x.wait(info, func(b *collab.Batch) (int64, jobWait, error) {
		comment, err := b.CreateComment(info.table, recordUID, body)
		if err != nil {
			return 0, jobWait{}, err
		}
		// The board shows who works on the task.
		if field := db.SLFieldList(info.fields).ByRole(db.FieldRoleAgent); field != nil && WritableField(field) {
			if _, err := b.UpdateRecord(info.table, recordUID, func(data map[string]interface{}) map[string]interface{} {
				if len(routeutil.MemberIDs(data[field.UID])) == 0 {
					data[field.UID] = []interface{}{float64(botID)}
				}
				return data
			}); err != nil {
				return 0, jobWait{}, err
			}
		}
		return comment.SLRecordID, jobWait{BotID: botID}, nil
	}, step, timeout)
}

// previewAgent assumes that the bot finishes the task.
func (x *execution) previewAgent(step *Step) (interface{}, error) {
	cfg := configOf[AgentConfig](step)
	info, recordUID, err := x.recordOf(cfg.TableUID, cfg.RecordUID)
	if err != nil {
		return nil, err
	}
	_, body, err := x.request(cfg, info, recordUID)
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{"request": body, "done": true, "status": string(db.ReportReady), "outcome": "", "report": "", "url": ""}, nil
}

// wait starts what the step waits for and suspends the job in the same transaction.
func (x *execution) wait(info *tableInfo, start func(b *collab.Batch) (int64, jobWait, error), step *Step, timeout time.Duration) (interface{}, error) {
	if err := x.hub.Batch(x.ctx, x.project, []*db.SLTable{info.table}, collab.BatchOptions{Origin: x.origin}, func(b *collab.Batch) error {
		recordID, wait, err := start(b)
		if err != nil {
			return err
		}
		return x.suspend(b.Tx(), step, recordID, wait, timeout)
	}); err != nil {
		return nil, err
	}
	return nil, errSuspended
}

func (c *checker) checkWait(t WaitTimeout, target string) {
	if _, ok := t.duration(); !ok {
		c.add("step.invalid_wait", target)
	}
}

func (c *checker) checkAsk(step *Step, _ *flowScope, target string) error {
	cfg := configOf[AskConfig](step)
	c.checkWait(cfg.WaitTimeout, target)
	// The options with variables are only known when asking.
	var text string
	switch v := cfg.Options; {
	case v == nil:
		return nil
	case v.Kind == ValueTemplate && !TemplatePattern.MatchString(v.Template):
		text = v.Template
	case v.Kind == ValueConst && json.Unmarshal(v.Const, &text) == nil:
	default:
		return nil
	}
	input := db.AttentionInput{Options: lo.Map(optionLines(text), func(title string, _ int) db.AttentionOption { return db.AttentionOption{Title: title} })}
	if _, err := input.Check(); len(input.Options) > 0 && err != nil {
		c.add("step.invalid_choices", target)
	}
	return nil
}

func (c *checker) checkAgent(step *Step, _ *flowScope, target string) error {
	cfg := configOf[AgentConfig](step)
	c.checkWait(cfg.WaitTimeout, target)
	info, err := c.table(cfg.TableUID)
	if err != nil || info == nil {
		return err
	}
	if cfg.BotID == 0 {
		if db.SLFieldList(info.fields).ByRole(db.FieldRoleAgent) == nil {
			c.add("step.no_agent", target)
		}
		return nil
	}
	ok, err := c.isMemberBot(cfg.BotID)
	if err == nil && !ok {
		c.add("trigger.bot_missing", target)
	}
	return err
}
