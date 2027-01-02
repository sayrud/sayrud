package api

import (
	"net/http"

	"github.com/cockroachdb/errors"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/context"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/form"
)

// RequestRecord
// @Summary Ask for an action on a record
// @Tags Records
// @Description Ask the bots or the workflows writing a field for one of its actions, such as stopping a task, or for another value of the field.
// @Description The record is not changed: a record.action event tells the ones writing the field, and the record shows the request until the field changes or
// @Description a bot or a workflow comments on the record, except by a report of progress. A newer request replaces the previous one. Any member may ask.
// @Accept json
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param tableUID path string true "Table UID"
// @Param recordUID path string true "Record UID"
// @Param Idempotency-Key header string false "Replays the first response to the retries with the same key of the user within 24 hours, 1–255 visible ASCII characters"
// @Param data body form.RequestRecord true "Action or value"
// @Success 200 {object} db.RecordRequest
// @Header 200 {string} Idempotent-Replayed "true if the response is replayed for the Idempotency-Key"
// @Failure 400 {string} string "Unknown field or action, or invalid value"
// @Failure 403 {string} string "Permission denied"
// @Failure 404 {string} string "Project, table or record not found"
// @Failure 409 {string} string "The record has changed: it does not offer the action any more or already has the value; or a request with the same Idempotency-Key is in progress"
// @Failure 500 {string} string "Internal server error"
// @ID requestRecord
// @Router /projects/{projectUID}/tables/{tableUID}/records/{recordUID}/requests [post]
func (schemalessRoute) RequestRecord(ctx context.Context, hub *collab.Hub, user *db.User, project *db.Project, table *db.SLTable, record *db.SLRecord, f form.RequestRecord) error {
	request, err := hub.Request(ctx.Request().Context(), project, table, record, collab.Origin{UserID: user.ID}, collab.RequestInput{FieldUID: f.FieldUID, ActionUID: f.ActionUID, Value: f.Value})
	switch {
	case errors.Is(err, collab.ErrInvalidRequest):
		return ctx.ApiError(http.StatusBadRequest, "record::invalid_request")
	case errors.Is(err, collab.ErrActionUnavailable):
		return ctx.ApiError(http.StatusConflict, "record::action_unavailable")
	case errors.Is(err, db.ErrSLRecordNotFound):
		return ctx.ApiError(http.StatusNotFound, "record::not_found")
	case err != nil:
		return recordError(ctx, err, "Failed to request record")
	}
	return ctx.ApiSuccess(request)
}
