package db

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/dbutil"
)

// The types of the project events.
const (
	EventRecordCreated     = "record.created"
	EventRecordUpdated     = "record.updated"
	EventRecordDeleted     = "record.deleted"
	EventCommentCreated    = "comment.created"
	EventCommentUpdated    = "comment.updated"
	EventCommentDeleted    = "comment.deleted"
	EventTableDeleted      = "table.deleted"
	EventAttentionResolved = "attention.resolved"
	EventRecordAction      = "record.action"
)

// ProjectEventTypes are all the event types.
var ProjectEventTypes = []string{
	EventRecordCreated, EventRecordUpdated, EventRecordDeleted,
	EventCommentCreated, EventCommentUpdated, EventCommentDeleted,
	EventTableDeleted, EventAttentionResolved, EventRecordAction,
}

// EventActorKind is the kind of the writer of an event.
type EventActorKind string

const (
	EventActorHuman    EventActorKind = "human"
	EventActorBot      EventActorKind = "bot"
	EventActorWorkflow EventActorKind = "workflow"
	EventActorSystem   EventActorKind = "system"
)

// projectEventPruneLock is the high half of the advisory lock key pruning the events of a project.
const projectEventPruneLock = int64(0x65766e74) << 32

var _ ProjectEventsStore = (*projectEvents)(nil)

// ProjectEvents is the default instance of the ProjectEventsStore.
var ProjectEvents ProjectEventsStore

// ProjectEventsStore is the persistent interface for the event stream of the projects.
type ProjectEventsStore interface {
	// Append assigns the next sequence numbers of the project to the events in order and saves them, it returns the last sequence number.
	// It must be the last statement of the write transaction: the counter row stays locked until the transaction ends,
	// so the sequence numbers follow the commit order without gaps.
	Append(ctx context.Context, projectID int64, events []*ProjectEvent) (int64, error)
	// Head returns the counter of the project, the zero counter if the project has no events.
	Head(ctx context.Context, projectID int64) (*ProjectEventStream, error)
	// List returns the events of the project in order of sequence number matching the options.
	List(ctx context.Context, projectID int64, opts ListProjectEventsOptions) ([]*ProjectEvent, error)
	// Get returns the event of the project with the sequence number.
	// It returns ErrProjectEventNotFound if there is no such event or it has been pruned.
	Get(ctx context.Context, projectID, seq int64) (*ProjectEvent, error)
	// ListPrunable returns at most limit counters whose oldest kept event was written before the time.
	ListPrunable(ctx context.Context, before time.Time, limit int) ([]*ProjectEventStream, error)
	// Prune deletes at most limit of the oldest events of the project written before the time, only a consecutive prefix is deleted,
	// and advances the pruned sequence number in the same transaction. It returns the number deleted, 0 if another instance is pruning the project.
	Prune(ctx context.Context, projectID int64, before time.Time, limit int) (int, error)
}

func NewProjectEventsStore(db *gorm.DB) ProjectEventsStore {
	return &projectEvents{db}
}

// ProjectEventStream is the counter of the events of a project.
type ProjectEventStream struct {
	// ProjectID identifies the project whose events use this sequence.
	ProjectID int64 `gorm:"primaryKey;autoIncrement:false"`
	// LastSeq is the largest sequence number assigned.
	LastSeq int64 `gorm:"not null;default:0"`
	// PrunedSeq is the largest sequence number deleted, the events up to it no longer exist.
	PrunedSeq int64 `gorm:"not null;default:0"`
	// CreatedAt records when the project stream was initialized.
	CreatedAt time.Time
	// UpdatedAt records when the stream counters last changed.
	UpdatedAt time.Time
}

// ProjectEvent is an event of the project stream.
type ProjectEvent struct {
	// ProjectID identifies the project stream containing the event.
	ProjectID int64 `gorm:"primaryKey;autoIncrement:false"`
	// Seq is the sequence number in the project, starting from 1 in commit order without gaps.
	Seq int64 `gorm:"primaryKey;autoIncrement:false"`
	// Type identifies the change and determines how to decode Data.
	Type string `gorm:"type:varchar(32);not null"`
	// TableID is the internal table identifier retained after deletion.
	TableID int64 `gorm:"not null;default:0"`
	// TableUID is the public table identifier retained after deletion.
	TableUID string `gorm:"type:varchar(32);not null;default:''"`
	// RecordUID is the record of the event, empty for table.deleted.
	RecordUID string `gorm:"type:varchar(32);not null;default:''"`
	// CommentID is the comment of a comment event.
	CommentID int64 `gorm:"not null;default:0"`
	// ActorKind distinguishes human, bot, workflow, and system changes.
	ActorKind EventActorKind `gorm:"type:varchar(16);not null"`
	// ActorUserID identifies the human or bot that made the change.
	ActorUserID int64 `gorm:"not null;default:0"`
	// ActorWorkflowID identifies the workflow that made the change.
	ActorWorkflowID int64 `gorm:"not null;default:0"`
	// Addressed are the bots explicitly requested by the event.
	Addressed datatypes.JSONSlice[int64] `gorm:"type:jsonb;not null"`
	// Data is the content of the event by type, see ProjectEventData.
	Data datatypes.JSON `gorm:"type:jsonb;not null"`
	// CreatedAt records when the event was written to the stream.
	CreatedAt time.Time `gorm:"not null"`
}

// ProjectEventData is the content of an event: the changes of a record event, the structure of a comment event, or the name of a deleted table.
type ProjectEventData struct {
	// Agents are the bots in the agent field of the record, an update counts the ones before and after it.
	Agents []int64 `json:"agents,omitempty"`
	// Changes are the field values affected by a record event.
	Changes []*ProjectEventChange `json:"changes,omitempty"`
	// RootID identifies the root of a comment thread, or is zero for a root comment.
	RootID int64 `json:"rootId,omitempty"`
	// ReplyToID identifies the comment being replied to, if any.
	ReplyToID int64 `json:"replyToId,omitempty"`
	// Kind distinguishes ordinary comments, reports, and questions.
	Kind string `json:"kind,omitempty"`
	// TableName preserves the name of a deleted table.
	TableName string `json:"tableName,omitempty"`
	// Attention is the end of the question in attention.resolved.
	Attention *ProjectEventAttention `json:"attention,omitempty"`
	// Action is what is asked for in record.action.
	Action *ProjectEventAction `json:"action,omitempty"`
}

// ProjectEventAction is the action or the value of a field asked for, with the names when asked.
type ProjectEventAction struct {
	FieldUID   string      `json:"fieldUID"`
	FieldLabel string      `json:"fieldLabel"`
	ActionUID  string      `json:"actionUID,omitempty"`
	Name       string      `json:"name"`
	Value      interface{} `json:"value,omitempty"`
}

// ProjectEventAttention is how a question ended, with the reply answering it.
type ProjectEventAttention struct {
	Status   AttentionStatus `json:"status"`
	AnswerID int64           `json:"answerId,omitempty"`
}

// ProjectEventChange is the change of a field in a record event, with the label and the type of the field when written.
type ProjectEventChange struct {
	FieldUID   string         `json:"fieldUID"`
	FieldLabel string         `json:"fieldLabel"`
	FieldType  SLFieldType    `json:"fieldType"`
	OldValue   datatypes.JSON `json:"oldValue,omitempty"`
	NewValue   datatypes.JSON `json:"newValue,omitempty"`
}

// ListProjectEventsOptions are the options of listing the events.
type ListProjectEventsOptions struct {
	// After is the exclusive lower bound on event sequence numbers.
	After int64
	// Until is the inclusive upper bound on event sequence numbers.
	Until int64
	// Types are the event types to match, empty for all.
	Types []string
	// TableIDs are the tables to match, empty for all.
	TableIDs []int64
	// BotID matches the events addressed to the bot or about its tasks, 0 for all.
	BotID int64
	// ExcludeUserID excludes the events written by the user if not 0.
	ExcludeUserID int64
	// Limit is the maximum number of the events.
	Limit int
}

type projectEvents struct {
	*gorm.DB
}

var ErrProjectEventNotFound = errors.New("project event does not exist")

func (db *projectEvents) Append(ctx context.Context, projectID int64, events []*ProjectEvent) (int64, error) {
	if len(events) == 0 {
		return 0, errors.New("no events to append")
	}
	// The columns are encoded before the statement, which takes the counter and inserts all the events at once,
	// so the counter row is locked only while the server inserts the rows.
	n := len(events)
	types, tableUIDs, recordUIDs, actorKinds, addressed, data := make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	tableIDs, commentIDs, actorUsers, actorWorkflows := make([]int64, n), make([]int64, n), make([]int64, n), make([]int64, n)
	for i, e := range events {
		if e.Addressed == nil {
			e.Addressed = datatypes.JSONSlice[int64]{}
		}
		if len(e.Data) == 0 {
			e.Data = datatypes.JSON("{}")
		}
		raw, err := json.Marshal([]int64(e.Addressed))
		if err != nil {
			return 0, errors.Wrap(err, "encode addressed")
		}
		types[i], tableUIDs[i], recordUIDs[i], actorKinds[i] = e.Type, e.TableUID, e.RecordUID, string(e.ActorKind)
		addressed[i], data[i] = string(raw), string(e.Data)
		tableIDs[i], commentIDs[i], actorUsers[i], actorWorkflows[i] = e.TableID, e.CommentID, e.ActorUserID, e.ActorWorkflowID
	}
	now := dbutil.Now()
	var last int64
	if err := db.WithContext(ctx).Raw(`
WITH counter AS (
	INSERT INTO project_event_streams (project_id, last_seq, pruned_seq, created_at, updated_at) VALUES (@project, @n, 0, @now, @now)
	ON CONFLICT (project_id) DO UPDATE SET last_seq = project_event_streams.last_seq + EXCLUDED.last_seq, updated_at = EXCLUDED.updated_at
	RETURNING last_seq
), inserted AS (
	INSERT INTO project_events (project_id, seq, type, table_id, table_uid, record_uid, comment_id, actor_kind, actor_user_id, actor_workflow_id, addressed, data, created_at)
	SELECT @project, counter.last_seq - @n + e.ord, e.type, e.table_id, e.table_uid, e.record_uid, e.comment_id, e.actor_kind, e.actor_user_id, e.actor_workflow_id, e.addressed::jsonb, e.data::jsonb, @now
	FROM counter, unnest(
		CAST(@types AS text[]), CAST(@table_ids AS bigint[]), CAST(@table_uids AS text[]), CAST(@record_uids AS text[]), CAST(@comment_ids AS bigint[]),
		CAST(@actor_kinds AS text[]), CAST(@actor_users AS bigint[]), CAST(@actor_workflows AS bigint[]), CAST(@addressed AS text[]), CAST(@data AS text[])
	) WITH ORDINALITY AS e(type, table_id, table_uid, record_uid, comment_id, actor_kind, actor_user_id, actor_workflow_id, addressed, data, ord)
	RETURNING 1
)
SELECT last_seq FROM counter`, map[string]interface{}{
		"project": projectID, "n": n, "now": now,
		"types": pgArray(types), "table_ids": pgArray(tableIDs), "table_uids": pgArray(tableUIDs), "record_uids": pgArray(recordUIDs),
		"comment_ids": pgArray(commentIDs), "actor_kinds": pgArray(actorKinds), "actor_users": pgArray(actorUsers),
		"actor_workflows": pgArray(actorWorkflows), "addressed": pgArray(addressed), "data": pgArray(data),
	}).Scan(&last).Error; err != nil {
		return 0, errors.Wrap(err, "append")
	}
	first := last - int64(n) + 1
	for i, e := range events {
		e.ProjectID, e.Seq, e.CreatedAt = projectID, first+int64(i), now
	}
	return last, nil
}

func (db *projectEvents) Head(ctx context.Context, projectID int64) (*ProjectEventStream, error) {
	var streams []*ProjectEventStream
	if err := db.WithContext(ctx).Where("project_id = ?", projectID).Limit(1).Find(&streams).Error; err != nil {
		return nil, errors.Wrap(err, "get")
	}
	if len(streams) == 0 {
		return &ProjectEventStream{ProjectID: projectID}, nil
	}
	return streams[0], nil
}

func (db *projectEvents) List(ctx context.Context, projectID int64, opts ListProjectEventsOptions) ([]*ProjectEvent, error) {
	q := db.WithContext(ctx).Where("project_id = ? AND seq > ? AND seq <= ?", projectID, opts.After, opts.Until)
	if len(opts.Types) > 0 {
		q = q.Where("type IN ?", opts.Types)
	}
	if len(opts.TableIDs) > 0 {
		q = q.Where("table_id IN ?", opts.TableIDs)
	}
	if opts.BotID != 0 {
		bot := fmt.Sprintf("[%d]", opts.BotID)
		q = q.Where("(addressed @> ? OR data -> 'agents' @> ?)", bot, bot)
	}
	if opts.ExcludeUserID != 0 {
		q = q.Where("actor_user_id <> ?", opts.ExcludeUserID)
	}
	var events []*ProjectEvent
	if err := q.Order("seq ASC").Limit(opts.Limit).Find(&events).Error; err != nil {
		return nil, errors.Wrap(err, "list")
	}
	return events, nil
}

func (db *projectEvents) Get(ctx context.Context, projectID, seq int64) (*ProjectEvent, error) {
	var events []*ProjectEvent
	if err := db.WithContext(ctx).Where("project_id = ? AND seq = ?", projectID, seq).Limit(1).Find(&events).Error; err != nil {
		return nil, errors.Wrap(err, "get")
	}
	if len(events) == 0 {
		return nil, ErrProjectEventNotFound
	}
	return events[0], nil
}

func (db *projectEvents) ListPrunable(ctx context.Context, before time.Time, limit int) ([]*ProjectEventStream, error) {
	var streams []*ProjectEventStream
	if err := db.WithContext(ctx).Raw(`
SELECT s.* FROM project_event_streams s
JOIN project_events e ON e.project_id = s.project_id AND e.seq = s.pruned_seq + 1
WHERE e.created_at < ?
ORDER BY s.project_id LIMIT ?`, before, limit).Scan(&streams).Error; err != nil {
		return nil, errors.Wrap(err, "list")
	}
	return streams, nil
}

func (db *projectEvents) Prune(ctx context.Context, projectID int64, before time.Time, limit int) (int, error) {
	deleted := 0
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked bool
		if err := tx.Raw("SELECT pg_try_advisory_xact_lock(?)", projectEventPruneLock|(projectID&0xffffffff)).Scan(&locked).Error; err != nil {
			return errors.Wrap(err, "lock")
		}
		if !locked {
			return nil
		}
		var stream ProjectEventStream
		if err := tx.Where("project_id = ?", projectID).Take(&stream).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return errors.Wrap(err, "get stream")
		}
		var rows []*ProjectEvent
		if err := tx.Select("seq", "created_at").Where("project_id = ? AND seq > ?", projectID, stream.PrunedSeq).
			Order("seq ASC").Limit(limit).Find(&rows).Error; err != nil {
			return errors.Wrap(err, "list oldest")
		}
		upto := stream.PrunedSeq
		for _, r := range rows {
			// Only a consecutive prefix is deleted, so PrunedSeq stays exact.
			if !r.CreatedAt.Before(before) || r.Seq != upto+1 {
				break
			}
			upto = r.Seq
		}
		if upto == stream.PrunedSeq {
			return nil
		}
		result := tx.Where("project_id = ? AND seq > ? AND seq <= ?", projectID, stream.PrunedSeq, upto).Delete(&ProjectEvent{})
		if result.Error != nil {
			return errors.Wrap(result.Error, "delete")
		}
		// The counter is updated last, after the deletion, so the row is locked only briefly.
		updated := tx.Model(&ProjectEventStream{}).Where("project_id = ? AND pruned_seq = ?", projectID, stream.PrunedSeq).
			Update("pruned_seq", upto)
		if updated.Error != nil {
			return errors.Wrap(updated.Error, "update pruned")
		}
		if updated.RowsAffected == 0 {
			return errors.New("the pruned sequence number changed concurrently")
		}
		deleted = int(result.RowsAffected)
		return nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

// pgArray encodes the values as the text of a PostgreSQL array to be cast in SQL, which works with the simple protocol.
func pgArray[T string | int64](values []T) string {
	var b strings.Builder
	b.WriteByte('{')
	for i, v := range values {
		if i > 0 {
			b.WriteByte(',')
		}
		switch v := any(v).(type) {
		case int64:
			b.WriteString(strconv.FormatInt(v, 10))
		case string:
			b.WriteByte('"')
			b.WriteString(strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v))
			b.WriteByte('"')
		}
	}
	b.WriteByte('}')
	return b.String()
}
