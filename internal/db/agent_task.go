package db

import (
	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
)

// FieldRole is the part a field plays in a table of agent tasks, by which the reports of the agents find the fields to write.
type FieldRole string

const (
	// FieldRoleStage is what the task waits for, one of the TaskStage options.
	FieldRoleStage FieldRole = "stage"
	// FieldRoleOutcome is how the task ended, one of the options of TaskOutcome.
	FieldRoleOutcome FieldRole = "outcome"
	// FieldRoleReport is the text of the latest report.
	FieldRoleReport FieldRole = "report"
	// FieldRoleEndedAt is the time of the report ending the task.
	FieldRoleEndedAt FieldRole = "ended_at"
	// FieldRoleProgressAt is when the task last went on: by a report, a question or its answer. A task waiting for an answer has waited since then.
	FieldRoleProgressAt FieldRole = "progress_at"
	// FieldRoleStalled is how long the task has had no progress, empty as long as that is fine.
	FieldRoleStalled FieldRole = "stalled"
	// FieldRoleAgent is the bot working on the task.
	FieldRoleAgent FieldRole = "agent"
	// FieldRoleRequester is the member asking for the task, and FieldRoleWatchers are the others following it.
	FieldRoleRequester FieldRole = "requester"
	FieldRoleWatchers  FieldRole = "watchers"
	// FieldRoleMandate is who allowed the agent to do the task and how far it may go, as the agent understood it.
	FieldRoleMandate FieldRole = "mandate"
)

// fieldRoleTypes are the types of the fields with the roles.
var fieldRoleTypes = map[FieldRole]SLFieldType{
	FieldRoleStage:      SingleSelectFieldType,
	FieldRoleOutcome:    SingleSelectFieldType,
	FieldRoleReport:     LongTextFieldType,
	FieldRoleEndedAt:    DateTimeFieldType,
	FieldRoleProgressAt: DateTimeFieldType,
	FieldRoleStalled:    FormulaFieldType,
	FieldRoleAgent:      MemberFieldType,
	FieldRoleRequester:  MemberFieldType,
	FieldRoleWatchers:   MemberFieldType,
	FieldRoleMandate:    LongTextFieldType,
}

// ErrInvalidFieldRole means the role is unknown, or is not for the fields of the type.
var ErrInvalidFieldRole = errors.New("invalid role of the field")

// CheckFieldRole returns ErrInvalidFieldRole unless a field of the type can take the role, any field can have none.
func CheckFieldRole(role FieldRole, typ SLFieldType) error {
	if role != "" && fieldRoleTypes[role] != typ {
		return ErrInvalidFieldRole
	}
	return nil
}

// ByRole returns the first field with the role, or nil if there is none. A field converted to another type no longer plays its role.
func (fields SLFieldList) ByRole(role FieldRole) *SLField {
	field, _ := lo.Find(fields, func(f *SLField) bool { return f.Role == role && f.Type == fieldRoleTypes[role] })
	return field
}

// TaskStage is what an agent task waits for, it is the UID of an option of the stage field. The users can rename the options.
type TaskStage string

const (
	TaskStageQueued TaskStage = "optQueued"
	// TaskStageWorking means the agent is working on the task.
	TaskStageWorking TaskStage = "optWorking"
	// TaskStageAnswer, TaskStageReview, TaskStageBlocked and TaskStageFailed wait for a person: to answer a question, to review the result, or to unblock the agent.
	TaskStageAnswer  TaskStage = "optAnswer"
	TaskStageReview  TaskStage = "optReview"
	TaskStageBlocked TaskStage = "optBlocked"
	TaskStageFailed  TaskStage = "optFailed"
	// TaskStageWaiting waits for something else to happen, e.g. a CI run.
	TaskStageWaiting TaskStage = "optWaiting"
	TaskStageEnded   TaskStage = "optEnded"
)

// TaskOutcome is how an agent task ended.
type TaskOutcome string

const (
	TaskOutcomeCompleted TaskOutcome = "completed"
	// TaskOutcomeMerged and TaskOutcomeClosed mean the pull request of the task is merged or closed.
	TaskOutcomeMerged TaskOutcome = "merged"
	TaskOutcomeClosed TaskOutcome = "closed"
	// TaskOutcomeStopped means a person stopped the task, and TaskOutcomeDropped there was nothing to do.
	TaskOutcomeStopped TaskOutcome = "stopped"
	TaskOutcomeDropped TaskOutcome = "dropped"
)

// taskOutcomeOptions are the UIDs of the options of the outcome field.
var taskOutcomeOptions = map[TaskOutcome]string{
	TaskOutcomeCompleted: "optCompleted",
	TaskOutcomeMerged:    "optMerged",
	TaskOutcomeClosed:    "optClosed",
	TaskOutcomeStopped:   "optStopped",
	TaskOutcomeDropped:   "optDropped",
}

// Option returns the UID of the option of the outcome field.
func (o TaskOutcome) Option() string {
	return taskOutcomeOptions[o]
}

// ReportStatus is what an agent reports of its task.
type ReportStatus string

const (
	// ReportProgress means the agent goes on working.
	ReportProgress ReportStatus = "progress"
	// ReportWaiting means the agent has nothing to do until something else happens.
	ReportWaiting ReportStatus = "waiting"
	// ReportReady means the result is ready for a person to review.
	ReportReady ReportStatus = "ready"
	// ReportBlocked and ReportFailed mean the agent can not go on without a person.
	ReportBlocked ReportStatus = "blocked"
	ReportFailed  ReportStatus = "failed"
	// ReportEnded ends the task with an outcome.
	ReportEnded ReportStatus = "ended"
)

// reportStages are the stages of the task after the reports.
var reportStages = map[ReportStatus]TaskStage{
	ReportProgress: TaskStageWorking,
	ReportWaiting:  TaskStageWaiting,
	ReportReady:    TaskStageReview,
	ReportBlocked:  TaskStageBlocked,
	ReportFailed:   TaskStageFailed,
	ReportEnded:    TaskStageEnded,
}

// Stage returns the stage of the task after the report.
func (s ReportStatus) Stage() TaskStage {
	return reportStages[s]
}

// CommentReport is the structured part of a report, its text is the body of the comment.
type CommentReport struct {
	// Status decides the stage of the task.
	Status ReportStatus `json:"status" swaggertype:"string" enums:"progress,waiting,ready,blocked,failed,ended"`
	// Outcome is how the task ended, only for ended and completed by default.
	Outcome TaskOutcome `json:"outcome,omitempty" swaggertype:"string" enums:"completed,merged,closed,stopped,dropped"`
	// URL is an optional web address of the details.
	URL string `json:"url,omitempty"`
} // @name CommentReport

// ErrInvalidReport means the status or the outcome is unknown, or the outcome is given to a task which has not ended.
var ErrInvalidReport = errors.New("invalid report")

// Check returns the report with the default outcome, or ErrInvalidReport.
func (r CommentReport) Check() (CommentReport, error) {
	if r.Status.Stage() == "" {
		return r, ErrInvalidReport
	}
	if r.Status == ReportEnded && r.Outcome == "" {
		r.Outcome = TaskOutcomeCompleted
	}
	if (r.Status == ReportEnded) != (r.Outcome.Option() != "") || (r.Outcome != "" && r.Outcome.Option() == "") {
		return r, ErrInvalidReport
	}
	return r, nil
}
