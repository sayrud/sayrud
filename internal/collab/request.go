package collab

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/routeutil"
)

// MessageRequestChanged tells the subscribers of a table a record has a new request, or its request is answered.
const MessageRequestChanged = "REQUEST_CHANGED"

var (
	// ErrInvalidRequest means the field, the action or the value asked for does not exist.
	ErrInvalidRequest = errors.New("invalid request")
	// ErrActionUnavailable means the record has changed, and no longer offers the action or already has the value.
	ErrActionUnavailable = errors.New("the action is not available")
)

// RequestInput is what is asked of the writer of a field: an action of the field, or another value.
type RequestInput struct {
	// FieldUID identifies the field whose writer receives the request.
	FieldUID string
	// ActionUID selects a configured action, or is empty to request a value.
	ActionUID string
	// Value is only used without ActionUID.
	Value interface{}
}

type requestChangedData struct {
	// TableUID identifies the table containing the request.
	TableUID string `json:"tableUID"`
	// RecordUID identifies the record whose pending request changed.
	RecordUID string `json:"recordUID"`
	// Request is absent if it is answered.
	Request *db.RecordRequest `json:"request,omitempty"`
}

// requestChange is a changed request to announce after committing.
type requestChange struct {
	tableUID, recordUID string
	request             *db.RecordRequest
}

// Request asks the writer of the field for the action or the value by a record.action event, the record itself is not changed. It replaces the pending request.
// It returns ErrInvalidRequest, ErrActionUnavailable or db.ErrSLRecordNotFound if rejected.
func (h *Hub) Request(ctx context.Context, project *db.Project, table *db.SLTable, record *db.SLRecord, origin Origin, input RequestInput) (*db.RecordRequest, error) {
	var request *db.RecordRequest
	events := newWriteEvents(project, table, origin)
	err := h.transaction(ctx, events, func(tx *gorm.DB) error {
		records := db.NewSLRecordsStore(tx)
		locked, err := records.Lock(ctx, record.ID)
		if err != nil {
			return err
		}
		fields, err := events.fieldsOf(ctx, tx, table)
		if err != nil {
			return err
		}
		field, ok := lo.Find(fields, func(f *db.SLField) bool { return f.UID == input.FieldUID })
		if !ok {
			return errors.Wrapf(ErrInvalidRequest, "field %q", input.FieldUID)
		}
		directory, err := events.directoryOf(ctx, tx)
		if err != nil {
			return err
		}
		values := map[string]interface{}{}
		_ = json.Unmarshal(locked.Data, &values)
		if request, err = newRequest(field, values[field.UID], directory, input); err != nil {
			return err
		}
		request.By, request.CreatedAt = origin.Writer(), dbutil.Now()
		if err := records.SetRequest(ctx, record.ID, request); err != nil {
			return err
		}
		events.requests = append(events.requests, requestChange{table.UID, record.UID, request})

		var agents []int64
		if agent := fields.ByRole(db.FieldRoleAgent); agent != nil {
			agents = lo.Filter(memberIDsOf(locked.Data, agent.UID), func(id int64, _ int) bool { user := directory.User(id); return user != nil && user.IsBot() })
		}
		events.action(table, record.UID, origin, field, request, agents)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return request, nil
}

// newRequest checks the request against the current value of the field.
func newRequest(field *db.SLField, current interface{}, directory *routeutil.Directory, input RequestInput) (*db.RecordRequest, error) {
	request := &db.RecordRequest{FieldUID: field.UID}
	if input.ActionUID != "" {
		action, ok := lo.Find(db.ActionsOf(field), func(a db.FieldAction) bool { return a.UID == input.ActionUID })
		if !ok {
			return nil, errors.Wrapf(ErrInvalidRequest, "action %q", input.ActionUID)
		}
		if option, _ := current.(string); len(action.Options) > 0 && !slices.Contains(action.Options, option) {
			return nil, ErrActionUnavailable
		}
		request.ActionUID, request.Name = action.UID, action.Name
		return request, nil
	}
	if input.Value == nil || !routeutil.CheckValue(field, input.Value) {
		return nil, errors.Wrap(ErrInvalidRequest, "value")
	}
	if equalJSON(current, input.Value) {
		return nil, ErrActionUnavailable
	}
	request.Value, request.Name = input.Value, ValueText(field, input.Value, strconv.FormatBool, directory)
	return request, nil
}

func equalJSON(a, b interface{}) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// answerRequests clears the requests answered by the record changes of the transaction: the field asked about has another value.
func (h *Hub) answerRequests(ctx context.Context, tx *gorm.DB, e *txEvents) error {
	if e == nil {
		return nil
	}
	for _, p := range e.pending {
		if p.record == nil || p.record.Kind != RecordUpdated || p.record.Record.Request == nil || !slices.Contains(p.record.Fields, p.record.Record.Request.FieldUID) {
			continue
		}
		if err := clearRequest(ctx, tx, e, p.table, p.record.Record); err != nil {
			return err
		}
	}
	return nil
}

// answerRequest clears the request of the record commented on by a bot or a workflow. The reports of progress are frequent, and do not tell the request is seen.
func answerRequest(ctx context.Context, tx *gorm.DB, e *txEvents, table *db.SLTable, record *db.SLRecord, comment *db.SLRecordComment) error {
	if record.Request == nil {
		return nil
	}
	if report := comment.Content().Report; report != nil && report.Status == db.ReportProgress {
		return nil
	}
	if kind, err := writerKind(ctx, tx, comment.Author()); err != nil || kind == db.WriterHuman {
		return err
	}
	return clearRequest(ctx, tx, e, table, record)
}

func clearRequest(ctx context.Context, tx *gorm.DB, e *txEvents, table *db.SLTable, record *db.SLRecord) error {
	if err := db.NewSLRecordsStore(tx).SetRequest(ctx, record.ID, nil); err != nil {
		return err
	}
	record.Request = nil
	e.requests = append(e.requests, requestChange{tableUID: table.UID, recordUID: record.UID})
	return nil
}

// notifyRequests announces the requests changed by the committed transaction, except to the public visitors.
func (h *Hub) notifyRequests(e *txEvents) {
	if e == nil || e.project == nil {
		return
	}
	for _, r := range e.requests {
		h.broadcastEvent(clusterEvent{
			Kind:       clusterEventComment,
			ProjectUID: e.project.UID,
			TableUID:   r.tableUID,
			Message:    newMessage(MessageRequestChanged, 0, requestChangedData{TableUID: r.tableUID, RecordUID: r.recordUID, Request: r.request}),
		})
	}
}
