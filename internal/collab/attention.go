package collab

import (
	"context"
	"encoding/json"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/routeutil"
)

var (
	// ErrAskedByPerson means the writer of the question is a person, who comments instead.
	ErrAskedByPerson = errors.New("only the bots and the workflows ask questions")
	// ErrNotAsked means the question is for other members.
	ErrNotAsked = errors.New("the question is for others")
	// ErrNotAsker means the question belongs to another writer, only its own can close it.
	ErrNotAsker = errors.New("the question is asked by another")
)

// AttentionResolvedError means the question does not wait for an answer any more.
type AttentionResolvedError struct {
	// Status records whether the question was answered, withdrawn, or replaced.
	Status db.AttentionStatus
	// By is the name of who answered the question.
	By string
}

func (e *AttentionResolvedError) Error() string {
	return "the question is " + string(e.Status)
}

// Ask asks a question on the record by the bot or the workflow of origin, whose options are chosen by a reply. It replaces the pending question of the record,
// and the task of the record waits for the answer.
// It returns ErrAskedByPerson, db.ErrInvalidAttention, or the same errors as CreateComment for the body.
func (h *Hub) Ask(ctx context.Context, project *db.Project, table *db.SLTable, record *db.SLRecord, origin Origin, body string, input db.AttentionInput) (*Comment, error) {
	return h.batchComment(ctx, project, table, record, origin, func(b *Batch) (*db.SLRecordComment, error) {
		return b.Ask(table, record.UID, body, input)
	})
}

// Answer answers the pending question of the record by a reply of the user of origin, and the task of the record goes on. Only the first answer counts.
// It returns an AttentionResolvedError if the question does not wait for an answer, ErrNotAsked, db.ErrInvalidAnswer or db.ErrSLRecordCommentNotFound.
func (h *Hub) Answer(ctx context.Context, project *db.Project, table *db.SLTable, record *db.SLRecord, origin Origin, answers db.CommentAnswers) (*Comment, error) {
	return h.batchComment(ctx, project, table, record, origin, func(b *Batch) (*db.SLRecordComment, error) {
		return b.answer(table, record.UID, answers)
	})
}

// CloseAttention closes the question by the bot of origin, who asked it: it is answered by the reply of answerID, or withdrawn if answerID is 0.
// A question closed before is returned as it is, so that the call can be retried.
// It returns ErrNotAsker or db.ErrSLRecordCommentNotFound.
func (h *Hub) CloseAttention(ctx context.Context, project *db.Project, table *db.SLTable, record *db.SLRecord, origin Origin, commentID, answerID int64) (*Comment, error) {
	return h.batchComment(ctx, project, table, record, origin, func(b *Batch) (*db.SLRecordComment, error) {
		return b.closeOwnAttention(table, record.UID, commentID, answerID)
	})
}

// withdrawAttention closes the question by origin before it is deleted, it does nothing if the comment is not a pending question.
func (h *Hub) withdrawAttention(ctx context.Context, project *db.Project, table *db.SLTable, record *db.SLRecord, origin Origin, commentID int64) error {
	comment, err := db.NewSLRecordCommentsStore(h.db).GetByID(ctx, commentID)
	if err != nil {
		return err
	}
	if comment.Kind != db.SLRecordCommentKindAttention {
		return nil
	}
	return h.Batch(ctx, project, []*db.SLTable{table}, BatchOptions{Origin: origin}, func(b *Batch) error {
		record, err := b.lockRecord(table, record.UID)
		if err != nil {
			return err
		}
		question, attention, err := b.attention(record, commentID)
		if err != nil || attention.Status != db.AttentionPending {
			// Deleted or closed concurrently.
			return lo.Ternary(errors.Is(err, db.ErrSLRecordCommentNotFound), nil, err)
		}
		resume, err := b.closeAttention(table, record, question, db.AttentionWithdrawn, nil)
		if err != nil {
			return err
		}
		return b.resumeTask(table, record.UID, question, resume)
	})
}

// batchComment runs fn in a batch on the table, and returns its comment.
func (h *Hub) batchComment(ctx context.Context, project *db.Project, table *db.SLTable, record *db.SLRecord, origin Origin, fn func(b *Batch) (*db.SLRecordComment, error)) (*Comment, error) {
	var comment *db.SLRecordComment
	err := h.Batch(ctx, project, []*db.SLTable{table}, BatchOptions{Origin: origin}, func(b *Batch) error {
		var err error
		comment, err = fn(b)
		return err
	})
	if err != nil {
		return nil, err
	}
	return NewComment(record.UID, comment), nil
}

// lockRecord locks the record of the table, so that its comments are written one after another.
func (b *Batch) lockRecord(table *db.SLTable, recordUID string) (*db.SLRecord, error) {
	records := db.NewSLRecordsStore(b.tx)
	record, err := records.GetByUID(b.ctx, recordUID)
	if err != nil {
		return nil, err
	}
	if record.SLTableID != table.ID {
		return nil, db.ErrSLRecordNotFound
	}
	return records.Lock(b.ctx, record.ID)
}

// Ask is Hub.Ask within the batch.
func (b *Batch) Ask(table *db.SLTable, recordUID, body string, input db.AttentionInput) (*db.SLRecordComment, error) {
	if kind, err := writerKind(b.ctx, b.tx, b.writer); err != nil {
		return nil, err
	} else if kind == db.WriterHuman {
		return nil, ErrAskedByPerson
	}
	input, err := input.Check()
	if err != nil {
		return nil, err
	}
	if len(input.AskedUserIDs) > 0 {
		directory, err := routeutil.LoadDirectory(b.ctx, b.tx, table.ProjectID)
		if err != nil {
			return nil, err
		}
		for _, id := range input.AskedUserIDs {
			if !directory.IsMember(id) || id == b.writer.UserID {
				return nil, errors.Wrapf(db.ErrInvalidAttention, "user %d can not be asked", id)
			}
		}
	}

	record, err := b.lockRecord(table, recordUID)
	if err != nil {
		return nil, err
	}
	resume := b.stageOf(table, record)
	if record.Attention != nil {
		previous, err := db.NewSLRecordCommentsStore(b.tx).GetByID(b.ctx, record.Attention.CommentID)
		if err != nil {
			return nil, err
		}
		if resume, err = b.closeAttention(table, record, previous, db.AttentionReplaced, nil); err != nil {
			return nil, err
		}
	}
	comment, err := b.createComment(table, recordUID, CommentOptions{
		Body:        body,
		Attention:   &db.CommentAttention{AttentionInput: input, Status: db.AttentionPending},
		ResumeStage: resume,
	})
	if err != nil {
		return nil, err
	}
	return comment, b.setStage(table, recordUID, b.origin, db.TaskStageAnswer)
}

func (b *Batch) answer(table *db.SLTable, recordUID string, answers db.CommentAnswers) (*db.SLRecordComment, error) {
	record, err := b.lockRecord(table, recordUID)
	if err != nil {
		return nil, err
	}
	question, attention, err := b.attention(record, answers.AttentionID)
	if err != nil {
		return nil, err
	}
	if attention.Status != db.AttentionPending {
		resolved := &AttentionResolvedError{Status: attention.Status}
		if attention.Status == db.AttentionAnswered && attention.ResolvedBy != nil {
			directory, err := routeutil.LoadDirectory(b.ctx, b.tx, table.ProjectID)
			if err != nil {
				return nil, err
			}
			resolved.By = directory.WriterName(*attention.ResolvedBy)
		}
		return nil, resolved
	}
	if b.writer == question.Author() || (len(attention.AskedUserIDs) > 0 && !lo.Contains(attention.AskedUserIDs, b.writer.UserID)) {
		return nil, ErrNotAsked
	}
	if answers, err = attention.CheckAnswers(answers); err != nil {
		return nil, err
	}
	reply, err := b.createComment(table, recordUID, CommentOptions{
		Body:      attention.AnswerBody(answers),
		ReplyToID: question.ID,
		Answers:   &answers,
	})
	if err != nil {
		return nil, err
	}
	resume, err := b.closeAttention(table, record, question, db.AttentionAnswered, reply)
	if err != nil {
		return nil, err
	}
	return reply, b.resumeTask(table, recordUID, question, resume)
}

func (b *Batch) closeOwnAttention(table *db.SLTable, recordUID string, commentID, answerID int64) (*db.SLRecordComment, error) {
	record, err := b.lockRecord(table, recordUID)
	if err != nil {
		return nil, err
	}
	question, attention, err := b.attention(record, commentID)
	if err != nil {
		return nil, err
	}
	if b.writer != question.Author() {
		return nil, ErrNotAsker
	}
	if attention.Status != db.AttentionPending {
		return question, nil
	}
	status, reply := db.AttentionWithdrawn, (*db.SLRecordComment)(nil)
	if answerID != 0 {
		reply, err = db.NewSLRecordCommentsStore(b.tx).GetByID(b.ctx, answerID)
		if err != nil {
			return nil, err
		}
		if reply.RootID != question.ID || reply.DeletedAt != nil || reply.Author() == b.writer {
			return nil, db.ErrSLRecordCommentNotFound
		}
		status = db.AttentionAnswered
	}
	resume, err := b.closeAttention(table, record, question, status, reply)
	if err != nil {
		return nil, err
	}
	return question, b.resumeTask(table, recordUID, question, resume)
}

// attention returns the question of the record with the comment ID, the content of a deleted one is cleared.
func (b *Batch) attention(record *db.SLRecord, commentID int64) (*db.SLRecordComment, *db.CommentAttention, error) {
	comment, err := db.NewSLRecordCommentsStore(b.tx).GetByID(b.ctx, commentID)
	if err != nil {
		return nil, nil, err
	}
	attention := comment.Content().Attention
	if comment.SLRecordID != record.ID || attention == nil {
		return nil, nil, db.ErrSLRecordCommentNotFound
	}
	return comment, attention, nil
}

// closeAttention changes the pending question of the locked record to the status by the writer of the batch, or by the author of the reply answering it.
// It returns the stage which the task goes back to.
func (b *Batch) closeAttention(table *db.SLTable, record *db.SLRecord, question *db.SLRecordComment, status db.AttentionStatus, reply *db.SLRecordComment) (db.TaskStage, error) {
	content := question.Content()
	resume := content.ResumeStage
	content.ResumeStage = ""
	attention := content.Attention
	attention.Status, attention.ResolvedBy, attention.ResolvedAt = status, lo.ToPtr(b.writer), lo.ToPtr(dbutil.Now())
	if reply != nil {
		attention.ResolvedBy, attention.AnswerID = lo.ToPtr(reply.Author()), reply.ID
		if answers := reply.Content().Answers; answers != nil {
			attention.AnswerOptionIDs = answers.OptionIDs
		}
	}
	comments := db.NewSLRecordCommentsStore(b.tx)
	if err := comments.SetPayload(b.ctx, question.ID, content); err != nil {
		return "", err
	}
	if err := db.NewSLRecordsStore(b.tx).SetAttention(b.ctx, record.ID, nil); err != nil {
		return "", err
	}
	closed, err := comments.GetByID(b.ctx, question.ID)
	if err != nil {
		return "", err
	}
	*question = *closed
	latest, err := db.NewSLRecordsStore(b.tx).GetByID(b.ctx, record.ID)
	if err != nil {
		return "", errors.Wrap(err, "get record")
	}
	b.comments = append(b.comments, newCommentNotice(b.project, table, latest, CommentUpdated, question))
	b.events.attentionResolved(table, record.UID, b.origin, question)
	return resume, nil
}

// stageOf returns the stage which the task of the record goes back to after a question, empty if the record is not a task or the writer can not write its stage.
func (b *Batch) stageOf(table *db.SLTable, record *db.SLRecord) db.TaskStage {
	fields, err := b.Fields(table)
	if err != nil {
		return ""
	}
	field := db.SLFieldList(fields).ByRole(db.FieldRoleStage)
	if field == nil {
		return ""
	}
	data := map[string]interface{}{}
	_ = json.Unmarshal(record.Data, &data)
	stage, _ := data[field.UID].(string)
	if stage == "" || stage == string(db.TaskStageAnswer) {
		return db.TaskStageWorking
	}
	return db.TaskStage(stage)
}

// setStage changes the stage of the task of the record by origin along with the time of the progress, if it is a task with the stage and origin can write it.
func (b *Batch) setStage(table *db.SLTable, recordUID string, origin Origin, stage db.TaskStage) error {
	fields, err := b.Fields(table)
	if err != nil {
		return err
	}
	field, progressAt := db.SLFieldList(fields).ByRole(db.FieldRoleStage), db.SLFieldList(fields).ByRole(db.FieldRoleProgressAt)
	if field == nil || stage == "" || !routeutil.CheckValue(field, string(stage)) {
		return nil
	}
	if !origin.Writer().IsZero() {
		kind, err := writerKind(b.ctx, b.tx, origin.Writer())
		if err != nil {
			return err
		}
		if !field.WritableBy(kind) {
			return nil
		}
		if progressAt != nil && !progressAt.WritableBy(kind) {
			progressAt = nil
		}
	}
	_, err = b.as(origin).UpdateRecord(table, recordUID, func(current map[string]interface{}) map[string]interface{} {
		current[field.UID] = string(stage)
		if progressAt != nil {
			current[progressAt.UID] = dbutil.Now().UTC().Format(time.RFC3339)
		}
		return current
	})
	return err
}

// resumeTask puts the task back to the stage before the closed question. The people can not write the stage, so it is written as the one asking, or as the
// server if it no longer exists.
func (b *Batch) resumeTask(table *db.SLTable, recordUID string, question *db.SLRecordComment, stage db.TaskStage) error {
	record, err := db.NewSLRecordsStore(b.tx).GetByUID(b.ctx, recordUID)
	if err != nil {
		return err
	}
	fields, err := b.Fields(table)
	if err != nil {
		return err
	}
	field := db.SLFieldList(fields).ByRole(db.FieldRoleStage)
	data := map[string]interface{}{}
	_ = json.Unmarshal(record.Data, &data)
	if field == nil || data[field.UID] != string(db.TaskStageAnswer) {
		return nil
	}
	asker := Origin{UserID: question.AuthorID, WorkflowID: question.AuthorWorkflowID}
	if asker.WorkflowID == 0 {
		if kind, err := writerKind(b.ctx, b.tx, asker.Writer()); err != nil {
			return err
		} else if kind != db.WriterBot {
			asker = Origin{}
		}
	}
	return b.setStage(table, recordUID, asker, stage)
}

// as returns the batch writing the records by another origin, it is only for updating them.
func (b *Batch) as(origin Origin) *Batch {
	other := *b
	other.origin, other.writer = origin, origin.Writer()
	return &other
}
