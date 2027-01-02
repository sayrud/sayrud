package dto

import (
	"encoding/json"
	"time"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/workflow"
)

// WorkflowListItem is a workflow in the list.
type WorkflowListItem struct {
	// ID identifies the workflow writing the records and the comments, e.g. RecordWriter.workflowId.
	ID int64 `json:"id"`
	// UID is the workflow UID in the routes.
	UID string `json:"uid"`
	// Name is the display name.
	Name string `json:"name"`
	// Description is the optional description.
	Description string `json:"description"`
	// Position is the order in the sidebar.
	Position int `json:"position"`
	// TriggerType is the trigger type of the draft, empty if not chosen yet.
	TriggerType string `json:"triggerType" enums:",api,record_created,record_updated,record_matched,record_deleted,date_reached,schedule,comment_created"`
	// PublishedTriggerType is the trigger type of the published revision, empty if unpublished.
	PublishedTriggerType string `json:"publishedTriggerType"`
	// Method is the method of the API trigger in the draft, empty for other triggers.
	Method string `json:"method"`
	// Path is the path of the API trigger in the draft, empty for other triggers.
	Path string `json:"path"`
	// PublishedMethod is the method of the API being served, empty if unpublished or for other triggers.
	PublishedMethod string `json:"publishedMethod"`
	// PublishedPath is the path of the API being served, empty if unpublished or for other triggers.
	PublishedPath string `json:"publishedPath"`
	// Enabled reports whether the published revision runs.
	Enabled bool `json:"enabled"`
	// PublishedVersion is the version of the published revision, 0 if unpublished.
	PublishedVersion int `json:"publishedVersion"`
	// PublishedAt is the time of the last publishing, null if unpublished.
	PublishedAt *time.Time `json:"publishedAt"`
	// HasUnpublishedChanges indicates the draft has been modified since the latest publishing.
	HasUnpublishedChanges bool `json:"hasUnpublishedChanges"`
	// StepCount is the number of the steps in the draft, including the async flows.
	StepCount int `json:"stepCount"`
	// AsyncCount is the number of the async flows in the draft.
	AsyncCount int `json:"asyncCount"`
	// CreatedAt is the creation time.
	CreatedAt time.Time `json:"createdAt"`
	// UpdatedAt is the time of the last change.
	UpdatedAt time.Time `json:"updatedAt"`
} // @name WorkflowListItem

// ToWorkflowListItem converts the list item, the trigger type is empty if the draft cannot be parsed.
func ToWorkflowListItem(w *db.Workflow) *WorkflowListItem {
	item := &WorkflowListItem{
		ID:                    w.ID,
		UID:                   w.UID,
		Name:                  w.Name,
		Description:           w.Description,
		PublishedTriggerType:  w.TriggerType,
		Position:              w.Position,
		PublishedMethod:       w.Method,
		PublishedPath:         w.Path,
		Enabled:               w.Enabled,
		PublishedVersion:      w.PublishedVersion,
		PublishedAt:           w.PublishedAt,
		HasUnpublishedChanges: w.PublishedRevisionID == 0 || w.PublishedDraftVersion != w.DraftVersion,
		CreatedAt:             w.CreatedAt,
		UpdatedAt:             w.UpdatedAt,
	}
	if spec, err := workflow.ParseSpec(w.Draft); err == nil {
		item.TriggerType = spec.Trigger.Type
		if spec.IsAPI() {
			item.Method, item.Path = spec.Trigger.API.Method, spec.Trigger.API.Path
		}
		spec.AllSteps(func(*workflow.Step) { item.StepCount++ })
		item.AsyncCount = len(spec.Async)
	}
	return item
}

// Workflow is the workflow in the editor.
type Workflow struct {
	// WorkflowListItem contains the workflow's identity and publication status.
	WorkflowListItem
	// Draft holds the editable workflow definition.
	Draft *workflow.Spec `json:"draft"`
	// DraftVersion identifies the draft revision that the editor must send on save.
	DraftVersion int64 `json:"draftVersion"`
	// Issues are the issues in the draft that must be fixed before publishing.
	Issues []workflow.Issue `json:"issues"`
} // @name Workflow

// WorkflowRevision is a published revision.
type WorkflowRevision struct {
	// Version is the revision number within this workflow, starting at one.
	Version int `json:"version"`
	// TriggerType identifies the event that starts this revision.
	TriggerType string `json:"triggerType"`
	// Method is the HTTP method of the API trigger, empty for other triggers.
	Method string `json:"method"`
	// Path is the request path of the API trigger, empty for other triggers.
	Path string `json:"path"`
	// RestoredFrom is the version this revision rolls back to, 0 if published from the draft.
	RestoredFrom int `json:"restoredFrom"`
	// CreatedAt records when the revision was published.
	CreatedAt time.Time `json:"createdAt"`
	// CreatedBy identifies the member who published the revision.
	CreatedBy *UserBrief `json:"createdBy"`
} // @name WorkflowRevision

// SaveWorkflowDraftResp is the result of saving a draft.
type SaveWorkflowDraftResp struct {
	DraftVersion int64            `json:"draftVersion"`
	Issues       []workflow.Issue `json:"issues"`
	UpdatedAt    time.Time        `json:"updatedAt"`
} // @name SaveWorkflowDraftResp

// PublishWorkflowResp is the result of publishing, the workflow is not published if Issues is not empty.
type PublishWorkflowResp struct {
	Issues   []workflow.Issue `json:"issues"`
	Workflow *Workflow        `json:"workflow,omitempty"`
} // @name PublishWorkflowResp

// DebugWorkflowResp is the result of debugging.
type DebugWorkflowResp struct {
	workflow.RunResult
	Issues []workflow.Issue `json:"issues"`
} // @name DebugWorkflowResp

// WorkflowJob is a background job of a run: an async flow triggered by API, or the main flow of other triggers (flowID is main).
type WorkflowJob struct {
	// ID identifies the job across execution attempts.
	ID int64 `json:"id"`
	// FlowID identifies the async flow in the definition, or main for the primary flow.
	FlowID string `json:"flowID"`
	// Event is the triggering event of the async flow, request_received or succeeded, or the trigger type for the main flow.
	Event string `json:"event"`
	// Status tracks the flow's progress through the job queue.
	Status string `json:"status" enums:"pending,running,waiting,succeeded,failed"`
	// Attempts is the number of attempts counted toward the retry limit.
	Attempts int `json:"attempts"`
	// Error describes the latest failed attempt.
	Error string `json:"error"`
	// Uncertain reports whether a failed external action may have taken effect.
	Uncertain bool `json:"uncertain"`
	// Trace lists the step results of the latest attempt in run details.
	Trace []workflow.TraceStep `json:"trace"`
	// CreatedAt records when the flow was queued.
	CreatedAt time.Time `json:"createdAt"`
	// FinishedAt records when the job reached a terminal state.
	FinishedAt *time.Time `json:"finishedAt"`
} // @name WorkflowJob

func ToWorkflowJob(job *db.WorkflowJob) *WorkflowJob {
	trace := []workflow.TraceStep{}
	_ = json.Unmarshal(job.Trace, &trace)
	return &WorkflowJob{
		ID: job.ID, FlowID: job.FlowID, Event: job.Event, Status: string(job.Status), Attempts: job.Attempts,
		Error: job.Error, Uncertain: job.Uncertain, Trace: trace, CreatedAt: job.CreatedAt, FinishedAt: job.FinishedAt,
	}
}

// WorkflowRun is the run of a trigger.
type WorkflowRun struct {
	// UID is the public run identifier returned as X-Request-Id for API calls.
	UID string `json:"uid"`
	// Version is the workflow version that handled the trigger.
	Version int `json:"version"`
	// Trigger is the source of the run: http, debug, or the trigger type of a background trigger.
	Trigger string `json:"trigger"`
	// Status tracks the run's progress and outcome.
	Status string `json:"status" enums:"queued,running,waiting,succeeded,failed,rejected"`
	// StatusCode is the response status code for an API request.
	StatusCode int `json:"statusCode"`
	// DurationMs is the recorded execution time in milliseconds.
	DurationMs int64 `json:"durationMs"`
	// IP is the IP address of the API caller.
	IP string `json:"ip"`
	// CreatedAt records when the run was created.
	CreatedAt time.Time `json:"createdAt"`
	// Jobs are the background jobs queued for this run.
	Jobs []*WorkflowJob `json:"jobs"`
	// Request holds the API request snapshot in the run details.
	Request json.RawMessage `json:"request,omitempty" swaggertype:"object"`
	// Event holds the background trigger data in the run details.
	Event json.RawMessage `json:"event,omitempty" swaggertype:"object"`
	// Response holds the API response status, headers, and body in the run details.
	Response json.RawMessage `json:"response,omitempty" swaggertype:"object"`
	// Trace lists step results in execution order in the run details.
	Trace []workflow.TraceStep `json:"trace,omitempty"`
	// Error describes a failure or rejection in the run details.
	Error json.RawMessage `json:"error,omitempty" swaggertype:"object"`
} // @name WorkflowRun

func ToWorkflowRun(run *db.WorkflowRun, jobs []*db.WorkflowJob, detail bool) *WorkflowRun {
	out := &WorkflowRun{
		UID: run.UID, Version: run.Version, Trigger: string(run.Trigger), Status: string(run.Status), StatusCode: run.StatusCode,
		DurationMs: run.DurationMs, IP: run.IP, CreatedAt: run.CreatedAt, Jobs: []*WorkflowJob{},
	}
	for _, job := range jobs {
		if job.RunID == run.ID {
			j := ToWorkflowJob(job)
			if !detail {
				j.Trace = nil
			}
			out.Jobs = append(out.Jobs, j)
		}
	}
	if detail {
		out.Request, out.Event = json.RawMessage(run.Request), json.RawMessage(run.Event)
		out.Response, out.Error = json.RawMessage(run.Response), json.RawMessage(run.Error)
		out.Trace = []workflow.TraceStep{}
		_ = json.Unmarshal(run.Trace, &out.Trace)
	}
	return out
}

// WorkflowKey is a credential for calling an API workflow, the plaintext is only returned on creation.
type WorkflowKey struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
	CreatedAt  time.Time  `json:"createdAt"`
} // @name WorkflowKey

func ToWorkflowKey(key *db.WorkflowKey) *WorkflowKey {
	return &WorkflowKey{ID: key.ID, Name: key.Name, Prefix: key.Prefix, LastUsedAt: key.LastUsedAt, CreatedAt: key.CreatedAt}
}

// CreateWorkflowKeyResp returns the new key and its plaintext.
type CreateWorkflowKeyResp struct {
	Key    *WorkflowKey `json:"key"`
	Secret string       `json:"secret"`
} // @name CreateWorkflowKeyResp

// WorkflowModules are the DSL definitions of the step modules and credential types, which the editor renders nodes and forms with.
type WorkflowModules struct {
	// Modules are the step definitions available in the workflow editor.
	Modules []*workflow.ModuleDef `json:"modules"`
	// CredentialTypes define the credential forms that workflow steps can reference.
	CredentialTypes []*workflow.CredentialTypeDef `json:"credentialTypes"`
	// SecretsReady is false if auth.secret_key is not configured, in which case secret fields can not be saved.
	SecretsReady bool `json:"secretsReady"`
} // @name WorkflowModules

// Credential is a project credential without the values of its secret fields.
type Credential struct {
	// UID is the public identifier used to reference the credential in a step.
	UID string `json:"uid"`
	// Type selects the schema for the credential's data and secrets.
	Type string `json:"type"`
	// Name is the label shown in the workflow credential picker.
	Name string `json:"name"`
	// Data contains the non-secret values of the credential fields.
	Data map[string]interface{} `json:"data"`
	// Secrets lists the saved secret fields.
	Secrets []string `json:"secrets"`
	// CreatedAt records when the credential was created.
	CreatedAt time.Time `json:"createdAt"`
	// UpdatedAt records when the credential was last updated.
	UpdatedAt time.Time `json:"updatedAt"`
} // @name Credential

// CredentialUse is a request sent with a credential by a bot.
type CredentialUse struct {
	// ID identifies the credential use in the request log.
	ID int64 `json:"id"`
	// UserID identifies the bot that made the request.
	UserID int64 `json:"userId"`
	// TableUID identifies the table containing the task.
	TableUID string `json:"tableUID"`
	// RecordUID identifies the task the bot was working on.
	RecordUID string `json:"recordUID"`
	// Title is the current record title, or empty if the record was deleted.
	Title string `json:"title"`
	// Method is the HTTP method sent to the destination.
	Method string `json:"method"`
	// URL is the address without the values of the query.
	URL string `json:"url"`
	// Status is the HTTP status code, or zero if no response arrived.
	Status int `json:"status"`
	// Error describes any failure while sending the request or reading the response.
	Error string `json:"error"`
	// DurationMs is the elapsed request time in milliseconds.
	DurationMs int64 `json:"durationMs"`
	// CreatedAt records when the request was logged before sending.
	CreatedAt time.Time `json:"createdAt"`
	// FinishedAt is null while the request is under way, or if the server stopped meanwhile.
	FinishedAt *time.Time `json:"finishedAt" extensions:"x-nullable"`
} // @name CredentialUse

// ToCredentialUse converts the use of the record with the title.
func ToCredentialUse(use *db.CredentialUse, title string) *CredentialUse {
	return &CredentialUse{
		ID: use.ID, UserID: use.UserID, TableUID: use.TableUID, RecordUID: use.RecordUID, Title: title, Method: use.Method, URL: use.URL,
		Status: use.Status, Error: use.Error, DurationMs: use.DurationMs, CreatedAt: use.CreatedAt, FinishedAt: use.FinishedAt,
	}
}

type ListCredentialUsesResp struct {
	// Items are the credential uses on this page, newest first.
	Items []*CredentialUse `json:"items"`
	// NextCursor is the cursor of the next page, 0 if there is none.
	NextCursor int64 `json:"nextCursor"`
} // @name ListCredentialUsesResp

// ToCredential converts the credential, secrets are the names of the saved secret fields.
func ToCredential(c *db.Credential, secrets []string) *Credential {
	data := map[string]interface{}{}
	_ = json.Unmarshal(c.Data, &data)
	if secrets == nil {
		secrets = []string{}
	}
	return &Credential{UID: c.UID, Type: c.Type, Name: c.Name, Data: data, Secrets: secrets, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt}
}
