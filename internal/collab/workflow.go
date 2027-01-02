package collab

import (
	"context"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/db"
)

// The kinds of record changes.
const (
	RecordCreated = "created"
	RecordUpdated = "updated"
	RecordDeleted = "deleted"
)

// RecordEvent is the creation, update or deletion of a record in a write transaction.
type RecordEvent struct {
	// Kind distinguishes record creation, update, and deletion.
	Kind string
	// Record is the record after the write, or the record before the deletion when deleted.
	Record *db.SLRecord
	// Previous is the values before the update, only set for updated.
	Previous datatypes.JSON
	// Fields are the UIDs of the fields whose values changed, only set for updated.
	Fields []string
}

// Origin is the source of a write: user writes carry the user ID, workflow writes carry the workflow ID and execution depth to avoid cyclic triggers,
// and it is the zero value for the writes of the server itself.
type Origin struct {
	UserID     int64
	WorkflowID int64
	Depth      int
}

// Writer returns the writer recorded on the records, the writes of a workflow are attributed to the workflow only.
func (o Origin) Writer() db.SLRecordWriter {
	if o.WorkflowID != 0 {
		return db.SLRecordWriter{WorkflowID: o.WorkflowID}
	}
	return db.SLRecordWriter{UserID: o.UserID}
}

// WorkflowHooks lets workflows enqueue the runs triggered by record changes within the transaction that writes the records.
type WorkflowHooks interface {
	// RecordsChanged enqueues runs for the record changes in the write transaction and returns the number enqueued; returning an error rolls back the write.
	RecordsChanged(ctx context.Context, tx *gorm.DB, project *db.Project, table *db.SLTable, origin Origin, events []RecordEvent) (int, error)
	// CommentCreated enqueues runs for the comment in its write transaction and returns the number enqueued; returning an error rolls back the comment.
	CommentCreated(ctx context.Context, tx *gorm.DB, project *db.Project, table *db.SLTable, origin Origin, event CommentEvent) (int, error)
	// Resolved resumes the runs waiting for the answers and the reports in their write transaction, and returns the number resumed; returning an error rolls back the write.
	Resolved(ctx context.Context, tx *gorm.DB, resolutions []Resolution) (int, error)
	// RunsQueued is called after a transaction that enqueued runs commits.
	RunsQueued()
}

// Resolution is what a workflow run may be waiting for: the end of a question, a report of a bot, or the deletion of the record.
type Resolution struct {
	// SLRecordID identifies the record a suspended workflow job is waiting on.
	SLRecordID int64
	// Comment is the question with how it ended, or the report; nil if the record or its table is deleted.
	Comment *db.SLRecordComment
}

// resolveRuns hands what the runs may be waiting for in the events of the transaction to the workflows.
func (h *Hub) resolveRuns(ctx context.Context, tx *gorm.DB, e *txEvents) error {
	if h.workflows == nil || e == nil {
		return nil
	}
	var resolutions []Resolution
	for _, p := range e.pending {
		switch {
		case p.typ == db.EventRecordDeleted:
			resolutions = append(resolutions, Resolution{SLRecordID: p.record.Record.ID})
		case p.typ == db.EventTableDeleted:
			// The records going with the table are not announced one by one.
			ids, err := db.NewWorkflowJobsStore(tx).ListWaitingRecordIDs(ctx, p.table.ID)
			if err != nil {
				return errors.Wrap(err, "list records waited for")
			}
			for _, id := range ids {
				resolutions = append(resolutions, Resolution{SLRecordID: id})
			}
		case p.typ == db.EventAttentionResolved, p.typ == db.EventCommentCreated && p.comment.Kind == db.SLRecordCommentKindReport:
			resolutions = append(resolutions, Resolution{SLRecordID: p.comment.SLRecordID, Comment: p.comment})
		}
	}
	if len(resolutions) == 0 {
		return nil
	}
	n, err := h.workflows.Resolved(ctx, tx, resolutions)
	e.queued = e.queued || n > 0
	return errors.Wrap(err, "resume runs")
}

// SetWorkflowHooks connects the workflows, it must be called before serving.
func (h *Hub) SetWorkflowHooks(hooks WorkflowHooks) {
	h.workflows = hooks
}

// recordsChanged hands the record changes in the transaction to the workflows and reports whether any runs were enqueued; updates without changes are ignored.
func (h *Hub) recordsChanged(ctx context.Context, tx *gorm.DB, project *db.Project, table *db.SLTable, origin Origin, events []RecordEvent) (bool, error) {
	if h.workflows == nil || project == nil {
		return false, nil
	}
	kept := events[:0:0]
	for _, ev := range events {
		if ev.Kind != RecordUpdated || len(ev.Fields) > 0 {
			kept = append(kept, ev)
		}
	}
	if len(kept) == 0 {
		return false, nil
	}
	n, err := h.workflows.RecordsChanged(ctx, tx, project, table, origin, kept)
	return n > 0, err
}

// tableChanged is recordsChanged for the changes of a table, which are handed over by who has written them: a workflow is not triggered by its own.
func (h *Hub) tableChanged(ctx context.Context, tx *gorm.DB, project *db.Project, t *batchTable) (bool, error) {
	queued := false
	for _, group := range lo.PartitionBy(t.events, func(ev batchEvent) Origin { return ev.origin }) {
		q, err := h.recordsChanged(ctx, tx, project, t.table, group[0].origin, lo.Map(group, func(ev batchEvent, _ int) RecordEvent { return ev.RecordEvent }))
		if err != nil {
			return false, err
		}
		queued = queued || q
	}
	return queued, nil
}

// runsQueued wakes up the workflow workers after committing.
func (h *Hub) runsQueued(queued bool) {
	if queued && h.workflows != nil {
		h.workflows.RunsQueued()
	}
}

// MutateRecords is the same as Mutate, and the record changes returned by mutate are handed to the workflows to enqueue triggers in the same transaction.
// mutate writes the records with origin.Writer().
func (h *Hub) MutateRecords(ctx context.Context, project *db.Project, table *db.SLTable, origin Origin, mutate func(tx *gorm.DB) ([]RecordEvent, error), scope func() DirtyScope) error {
	queued := false
	pending := newWriteEvents(project, table, origin)
	err := h.mutate(ctx, project, table, origin.Writer(), pending, func(tx *gorm.DB) error {
		events, err := mutate(tx)
		if err != nil {
			return err
		}
		pending.records(table, origin, events)
		queued, err = h.recordsChanged(ctx, tx, project, table, origin, events)
		return err
	}, scope)
	if err != nil {
		return err
	}
	h.runsQueued(queued)
	return nil
}
