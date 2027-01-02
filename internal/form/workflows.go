package form

import (
	"encoding/json"

	"github.com/wuhan005/sayrud/internal/workflow"
)

type CreateWorkflow struct {
	// Name is the display name of the workflow.
	Name string `json:"name" valid:"required;maxlen:64"`
	// Description is the optional description.
	Description string `json:"description" valid:"maxlen:500"`
	// TriggerType is the trigger type, an empty value creates a blank workflow without a trigger type chosen yet.
	TriggerType string `json:"triggerType" enums:",api,record_created,record_updated,record_matched,record_deleted,date_reached,schedule,comment_created"`
	// Template is the template of the API trigger: blank, create or query, the latter two generate the default spec from the table of TableUID.
	// The date_reached trigger has the templates task_stalled and task_waiting, which remind of the agent tasks without progress and of the ones waiting for a person.
	Template string `json:"template" enums:"blank,create,query,task_stalled,task_waiting"`
	// TableUID is the table used by the template, or the table watched by the record and date triggers.
	TableUID string `json:"tableUID,omitempty"`
	// Timezone is the creator's time zone, e.g. Asia/Shanghai, used by the formulas and the schedule trigger.
	Timezone string `json:"timezone,omitempty"`
} // @name CreateWorkflow

type SaveWorkflowDraft struct {
	// Name is the workflow's display name after saving.
	Name string `json:"name" valid:"required;maxlen:64"`
	// Description is the optional description to save with the draft.
	Description string `json:"description" valid:"maxlen:500"`
	// DraftVersion is the draft version the edit is based on, 409 is returned if someone else has saved it.
	DraftVersion int64 `json:"draftVersion" valid:"required"`
	// Draft contains the trigger and flow definitions being edited.
	Draft workflow.Spec `json:"draft"`
} // @name SaveWorkflowDraft

type PublishWorkflow struct {
	// DraftVersion is the draft version to publish, 409 is returned if the draft has changed.
	DraftVersion int64 `json:"draftVersion" valid:"required"`
} // @name PublishWorkflow

type RollbackWorkflow struct {
	// DraftVersion is the current draft version which the rollback overwrites, 409 is returned if the draft has changed.
	DraftVersion int64 `json:"draftVersion" valid:"required"`
} // @name RollbackWorkflow

type SetWorkflowEnabled struct {
	Enabled bool `json:"enabled"`
} // @name SetWorkflowEnabled

type DebugWorkflow struct {
	// Draft debugs the saved draft if empty.
	Draft *workflow.Spec `json:"draft,omitempty"`
	// Mode is dry_run (rolls back the writes, without running the async flows and external actions) or live (runs for real).
	Mode string `json:"mode" enums:"dry_run,live"`
	// RecordUID is the record used as the triggering record when debugging the record and date triggers, the latest record is used if empty.
	RecordUID string `json:"recordUID,omitempty"`
	// Query supplies the query parameters for the simulated API request.
	Query map[string]string `json:"query,omitempty"`
	// Headers are the HTTP headers supplied to the API trigger during debugging.
	Headers map[string]string `json:"headers,omitempty"`
	// Body is the JSON request body, empty means no request body is sent.
	Body json.RawMessage `json:"body,omitempty" swaggertype:"object"`
} // @name DebugWorkflow

type CreateWorkflowKey struct {
	Name string `json:"name" valid:"required;maxlen:64"`
} // @name CreateWorkflowKey

type SaveCredential struct {
	// Type is the credential type, only used on creation.
	Type string `json:"type"`
	// Name is the label shown when selecting the credential in a workflow.
	Name string `json:"name" valid:"required;maxlen:64"`
	// Data holds the non-secret fields of the credential type DSL.
	Data map[string]interface{} `json:"data"`
	// Secrets are replacement secret values. Empty values preserve the saved secrets.
	Secrets map[string]string `json:"secrets,omitempty"`
	// ClearSecrets specifies which secret fields to remove from the saved credential.
	ClearSecrets []string `json:"clearSecrets,omitempty"`
} // @name SaveCredential

type TestCredential struct {
	// Type selects the credential schema and the test to run.
	Type string `json:"type" valid:"required"`
	// CredentialUID provides the saved secrets for the fields not given.
	CredentialUID string `json:"credentialUID,omitempty"`
	// Data supplies the non-secret field values for this test.
	Data map[string]interface{} `json:"data"`
	// Secrets are temporary secret values that override saved values for this test.
	Secrets map[string]string `json:"secrets,omitempty"`
	// ClearSecrets specifies which saved secrets to omit from this test.
	ClearSecrets []string `json:"clearSecrets,omitempty"`
	// Input holds the values of test.fields in the credential type DSL, e.g. the recipient of the test email.
	Input map[string]string `json:"input"`
} // @name TestCredential

// SendCredentialRequest is an HTTP request to send with a credential.
type SendCredentialRequest struct {
	// TableUID identifies the table containing the task.
	TableUID string `json:"tableUID"`
	// RecordUID identifies the task for which the bot is making the request.
	RecordUID string `json:"recordUID"`
	// Method is GET by default.
	Method string `json:"method,omitempty"`
	// URL is the full destination address of the request.
	URL string `json:"url"`
	// Headers are the headers besides the credential.
	Headers map[string]string `json:"headers,omitempty"`
	// Body is the text of the request, at most 1 MiB.
	Body string `json:"body,omitempty"`
} // @name SendCredentialRequest
