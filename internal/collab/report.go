package collab

import (
	"context"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/routeutil"
)

// ErrReportByBotsOnly means the writer of the report is not a bot.
var ErrReportByBotsOnly = errors.New("only the bots write reports")

// CreateReport writes a report of the bot of origin about the task of the record: a comment with its status, and the fields of the task in the same transaction.
// It returns ErrReportByBotsOnly, db.ErrInvalidReport, or the same errors as CreateComment for the body.
func (h *Hub) CreateReport(ctx context.Context, project *db.Project, table *db.SLTable, record *db.SLRecord, origin Origin, body string, report db.CommentReport) (*Comment, error) {
	var comment *db.SLRecordComment
	err := h.Batch(ctx, project, []*db.SLTable{table}, BatchOptions{Origin: origin}, func(b *Batch) error {
		var err error
		comment, err = b.CreateReport(table, record.UID, body, report)
		return err
	})
	if err != nil {
		return nil, err
	}
	return NewComment(record.UID, comment), nil
}

// CreateReport is Hub.CreateReport within the batch.
func (b *Batch) CreateReport(table *db.SLTable, recordUID, body string, report db.CommentReport) (*db.SLRecordComment, error) {
	if kind, err := writerKind(b.ctx, b.tx, b.writer); err != nil {
		return nil, err
	} else if kind != db.WriterBot {
		return nil, ErrReportByBotsOnly
	}
	report, err := report.Check()
	if err != nil {
		return nil, err
	}
	if report.URL != "" {
		if report.URL = routeutil.URLAddress(routeutil.ParseURL(report.URL)); report.URL == "" {
			return nil, db.ErrInvalidReport
		}
	}

	comment, err := b.createComment(table, recordUID, CommentOptions{Body: body, Report: &report})
	if err != nil {
		return nil, err
	}
	paused, err := b.reportToQuestion(table, recordUID, report)
	if err != nil {
		return nil, err
	}
	fields, err := b.Fields(table)
	if err != nil {
		return nil, err
	}
	values := reportValues(fields, comment, paused)
	if len(values) == 0 {
		return comment, nil
	}
	_, err = b.UpdateRecord(table, recordUID, func(current map[string]interface{}) map[string]interface{} {
		return lo.Assign(current, values)
	})
	return comment, err
}

// reportToQuestion lets the pending question of the record follow the report: the task keeps waiting for the answer and goes to the reported stage afterwards,
// or the question is withdrawn as the task has ended. It returns whether the task is still waiting.
func (b *Batch) reportToQuestion(table *db.SLTable, recordUID string, report db.CommentReport) (bool, error) {
	record, err := b.lockRecord(table, recordUID)
	if err != nil || record.Attention == nil {
		return false, err
	}
	question, _, err := b.attention(record, record.Attention.CommentID)
	if err != nil {
		return false, err
	}
	if report.Status == db.ReportEnded {
		_, err := b.closeAttention(table, record, question, db.AttentionWithdrawn, nil)
		return false, err
	}
	content := question.Content()
	content.ResumeStage = report.Status.Stage()
	return true, db.NewSLRecordCommentsStore(b.tx).SetPayload(b.ctx, question.ID, content)
}

// reportValues returns the values of the task after the report, a paused task goes on waiting in its stage. The parts without a field, whose option is
// deleted or which the bots can not write are left out.
func reportValues(fields db.SLFieldList, comment *db.SLRecordComment, paused bool) map[string]interface{} {
	report := comment.Content().Report
	values := map[string]interface{}{}
	set := func(role db.FieldRole, value interface{}) {
		field := fields.ByRole(role)
		if field == nil || !field.WritableBy(db.WriterBot) || (value != nil && !routeutil.CheckValue(field, value)) {
			return
		}
		values[field.UID] = value
	}
	reportedAt := comment.CreatedAt.UTC().Format(time.RFC3339)
	if !paused {
		set(db.FieldRoleStage, string(report.Status.Stage()))
		set(db.FieldRoleProgressAt, reportedAt)
	}
	set(db.FieldRoleReport, comment.Body)
	if report.Status == db.ReportEnded {
		set(db.FieldRoleOutcome, report.Outcome.Option())
		set(db.FieldRoleEndedAt, reportedAt)
	} else {
		// The task may have been resumed.
		set(db.FieldRoleOutcome, nil)
		set(db.FieldRoleEndedAt, nil)
	}
	return values
}
