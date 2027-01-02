package dto

import (
	"time"
)

// Event is an event of the project stream, the same object is posted by the webhooks.
type Event struct {
	// ID is unique and never changes, e.g. evt_prjXXXXXXXXXX_1042; receivers deduplicate by it.
	ID string `json:"id"`
	// Type is the event type, unknown types must be ignored.
	Type string `json:"type" enums:"record.created,record.updated,record.deleted,comment.created,comment.updated,comment.deleted,table.deleted,attention.resolved,record.action"`
	// Cursor is the opaque position of the event, pass it as after to read the events after it.
	Cursor string `json:"cursor"`
	// ProjectUID is the project of the event.
	ProjectUID string `json:"projectUID"`
	// OccurredAt is the time the event is committed.
	OccurredAt time.Time `json:"occurredAt"`
	// TableUID is the table of the event.
	TableUID string `json:"tableUID,omitempty"`
	// RecordUID is the record of the event, absent for table.deleted.
	RecordUID string `json:"recordUID,omitempty"`
	// Actor is the writer of the event.
	Actor EventActor `json:"actor"`
	// Addressed are the bots explicitly requested: mentioned by a comment, or newly put in a member field.
	Addressed []int64 `json:"addressed"`
	// Summary is the event as text in the language of the request, truncated to 500 characters.
	Summary string `json:"summary"`
	// Truncated reports the summary or any value is shortened, the full content is read from Ref.
	Truncated bool `json:"truncated"`
	// Ref is the API path of the full content relative to /_: the event itself for the record events, the comment for the comment events.
	Ref string `json:"ref,omitempty"`
	// Changes are the fields of a record event: all the non-empty fields when created, the changed fields when updated.
	Changes []*EventChange `json:"changes,omitempty"`
	// Comment is the current structure of the comment of a comment event.
	Comment *EventComment `json:"comment,omitempty"`
	// Table is the deleted table of table.deleted.
	Table *EventTable `json:"table,omitempty"`
} // @name ProjectEvent

// EventActor is the writer of an event.
type EventActor struct {
	// Kind is human, bot, workflow, or system for the writes of the server itself.
	Kind string `json:"kind" enums:"human,bot,workflow,system"`
	// UserID is the user of a human or bot writer.
	UserID int64 `json:"userId,omitempty"`
	// WorkflowID is the workflow of a workflow writer.
	WorkflowID int64 `json:"workflowId,omitempty"`
} // @name ProjectEventActor

// EventChange is a field of a record event, the label and the type are those when written.
type EventChange struct {
	// FieldUID identifies the field whose value changed.
	FieldUID string `json:"fieldUID"`
	// FieldLabel is the field's display label at the time of the change.
	FieldLabel string `json:"fieldLabel"`
	// FieldType is the field type used to interpret the recorded values.
	FieldType string `json:"fieldType"`
	// OldValue is absent if empty or larger than 1 KiB.
	OldValue historyValue `json:"oldValue,omitempty"`
	// NewValue is absent if empty or larger than 1 KiB.
	NewValue historyValue `json:"newValue,omitempty"`
	// Truncated reports a value larger than 1 KiB is omitted.
	Truncated bool `json:"truncated,omitempty"`
} // @name ProjectEventChange

// EventComment is the current structure of the comment of a comment event.
type EventComment struct {
	// ID identifies the comment affected by the event.
	ID int64 `json:"id"`
	// RootID identifies the thread's root comment, or is zero for a root comment.
	RootID int64 `json:"rootId"`
	// ReplyToID identifies the comment being replied to, or is zero for a root comment.
	ReplyToID int64 `json:"replyToId"`
	// Kind distinguishes ordinary comments, reports, and requests for attention.
	Kind string `json:"kind" enums:"comment,report,attention"`
	// Mentions are the users and bots mentioned in the comment.
	Mentions []Mention `json:"mentions"`
	// EditedAt is the time of the latest edit, or nil for an unedited comment.
	EditedAt *time.Time `json:"editedAt" extensions:"x-nullable"`
	// Deleted reports the comment has been deleted, its body is no longer available.
	Deleted bool `json:"deleted"`
} // @name ProjectEventComment

// Mention is a user mentioned by a comment.
type Mention struct {
	UserID int64 `json:"userId"`
	IsBot  bool  `json:"isBot,omitempty"`
} // @name ProjectEventMention

// EventTable is the deleted table of table.deleted.
type EventTable struct {
	Name string `json:"name"`
} // @name ProjectEventTable

// EventsResp is a page of the event stream.
type EventsResp struct {
	// Events are the matching project events in stream order.
	Events []*Event `json:"events"`
	// Next is the cursor to read the following events from, always present.
	Next string `json:"next"`
	// HasMore reports there are more events after Next, read again without waiting.
	HasMore bool `json:"hasMore"`
} // @name ProjectEventsResp

// EventCursorExpiredData is the data of the 410 response for an expired cursor.
type EventCursorExpiredData struct {
	// Current is the current position, reading from it skips the pending events.
	Current string `json:"current"`
	// Earliest is the oldest position kept, reading from it skips only the pruned events.
	Earliest string `json:"earliest"`
} // @name ProjectEventCursorExpired
