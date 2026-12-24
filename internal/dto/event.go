package dto

import (
	"time"

	"github.com/wuhan005/sayrud/internal/db"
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
	// Addressed are the bots explicitly requested: mentioned by a comment, newly put in a member field, whose question is answered or closed by another, or
	// working on the task of record.action.
	Addressed []int64 `json:"addressed"`
	// Agents are the bots working on the task of the record, in its field with the role agent. An update of the field has the ones before and after it.
	Agents []int64 `json:"agents,omitempty"`
	// Summary is the event as text in the language of the request, truncated to 500 characters.
	Summary string `json:"summary"`
	// Truncated reports the summary or any value is shortened, the full content is read from Ref.
	Truncated bool `json:"truncated"`
	// Ref is the API path of the full content relative to /_: the event itself for the record events, the comment for the comment events, the record for record.action.
	Ref string `json:"ref,omitempty"`
	// Changes are the fields of a record event: all the non-empty fields when created, the changed fields when updated.
	Changes []*EventChange `json:"changes,omitempty"`
	// Comment is the current structure of the comment of a comment event.
	Comment *EventComment `json:"comment,omitempty"`
	// Attention is the end of the question of attention.resolved, whose comment is Comment.
	Attention *EventAttention `json:"attention,omitempty"`
	// Action is what is asked for in record.action, the record itself is not changed.
	Action *EventAction `json:"action,omitempty"`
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
	FieldUID   string `json:"fieldUID"`
	FieldLabel string `json:"fieldLabel"`
	FieldType  string `json:"fieldType"`
	// OldValue is absent if empty or larger than 1 KiB.
	OldValue historyValue `json:"oldValue,omitempty"`
	// NewValue is absent if empty or larger than 1 KiB.
	NewValue historyValue `json:"newValue,omitempty"`
	// Truncated reports a value larger than 1 KiB is omitted.
	Truncated bool `json:"truncated,omitempty"`
} // @name ProjectEventChange

// EventComment is the current structure of the comment of a comment event.
type EventComment struct {
	ID        int64      `json:"id"`
	RootID    int64      `json:"rootId"`
	ReplyToID int64      `json:"replyToId"`
	Kind      string     `json:"kind" enums:"comment,report,attention"`
	Mentions  []Mention  `json:"mentions"`
	EditedAt  *time.Time `json:"editedAt" extensions:"x-nullable"`
	// Report is the status of a report, absent for the other kinds and the deleted reports.
	Report *db.CommentReport `json:"report,omitempty"`
	// Attention is the options and the state of a question, and Answers is the answer of a reply to one.
	Attention *db.CommentAttention `json:"attention,omitempty"`
	Answers   *db.CommentAnswers   `json:"answers,omitempty"`
	// Deleted reports the comment has been deleted, its body is no longer available.
	Deleted bool `json:"deleted"`
} // @name ProjectEventComment

// EventAttention is how a question ended.
type EventAttention struct {
	// Status is answered, withdrawn by the bot asking it, or replaced by a newer question.
	Status string `json:"status" enums:"answered,withdrawn,replaced"`
	// AnswerID is the comment ID of the reply answering the question, whose comment.created event with the answers comes before this one.
	AnswerID int64 `json:"answerId,omitempty"`
} // @name ProjectEventAttention

// EventAction is an action or another value of a field someone asks for, e.g. by moving a card to a column which only the agents write.
type EventAction struct {
	FieldUID   string `json:"fieldUID"`
	FieldLabel string `json:"fieldLabel"`
	// ActionUID is the action defined in the metadata of the field, e.g. actStop, actRetry and actReevaluate of the agent tasks. It is absent if a value is asked for.
	ActionUID string `json:"actionUID,omitempty"`
	// Name is the name of the action or the text of the value when asked.
	Name string `json:"name"`
	// Value is the value asked for, absent for an action.
	Value historyValue `json:"value,omitempty"`
} // @name ProjectEventAction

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
