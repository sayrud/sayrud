// Copyright 2023 E99p1ant. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package api

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"github.com/sirupsen/logrus"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/context"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/form"
	"github.com/wuhan005/sayrud/internal/routeutil"
)

// Recorder maps the record of the recordUID path parameter as *db.SLRecord, it must belong to the current table.
func (schemalessRoute) Recorder(ctx context.Context, table *db.SLTable) error {
	recordUID := ctx.Param("recordUID")
	slRecord, err := db.SLRecords.GetByUID(ctx.Request().Context(), recordUID)
	if err != nil {
		if errors.Is(err, db.ErrSLRecordNotFound) {
			return ctx.ApiError(http.StatusNotFound, "record::not_found")
		}
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to get sl record by UID")
		return ctx.ApiServerError()
	}

	if slRecord.SLTableID != table.ID {
		return ctx.ApiError(http.StatusNotFound, "record::not_found")
	}

	ctx.Map(slRecord)
	return nil
}

// ListRecords
// @Summary List records
// @Tags Records
// @Description List the records of the table, the newest first.
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param tableUID path string true "Table UID"
// @Param limit query int false "Maximum number of records, defaults to 20"
// @Param offset query int false "Number of records to skip"
// @Success 200 {object} dto.ListRecordsResp
// @Failure 403 {string} string "Permission denied"
// @Failure 404 {string} string "Project or table not found"
// @Failure 500 {string} string "Internal server error"
// @ID listRecords
// @Router /projects/{projectUID}/tables/{tableUID}/records [get]
func (schemalessRoute) ListRecords(ctx context.Context, table *db.SLTable) error {
	slRecords, total, err := db.SLRecords.Query(ctx.Request().Context(), table.ID, db.QuerySLRecordsOptions{
		Limit:  ctx.QueryInt("limit"),
		Offset: ctx.QueryInt("offset"),
	})
	if err != nil {
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to list sl records")
		return ctx.ApiServerError()
	}
	return ctx.ApiSuccess(dto.ListRecordsResp{
		Records: dto.ToRecords(table, slRecords),
		Total:   total,
	})
}

// toRecordFilters returns the conditions with their alternatives.
func toRecordFilters(filters []form.QueryRecordsFilter) []db.QuerySLRecordsFilter {
	return lo.Map(filters, func(item form.QueryRecordsFilter, _ int) db.QuerySLRecordsFilter {
		return db.QuerySLRecordsFilter{
			FieldUID:  item.FieldUID,
			Operation: db.FilterOperation(item.Operation),
			Value:     item.Value,
			Or:        toRecordFilters(item.Or),
		}
	})
}

// QueryRecords
// @Summary Query records
// @Tags Records
// @Description Filter, group and sort the records of the table. Formula fields cannot be queried.
// @Accept json
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param tableUID path string true "Table UID"
// @Param data body form.QueryRecords true "Query options"
// @Success 200 {object} dto.ListRecordsResp
// @Failure 400 {string} string "Invalid field, operation, value or order"
// @Failure 403 {string} string "Permission denied"
// @Failure 404 {string} string "Project or table not found"
// @Failure 500 {string} string "Internal server error"
// @ID queryRecords
// @Router /projects/{projectUID}/tables/{tableUID}/records/query [post]
func (schemalessRoute) QueryRecords(ctx context.Context, user *db.User, table *db.SLTable, f form.QueryRecords) error {
	slRecords, total, err := db.SLRecords.Query(ctx.Request().Context(), table.ID, db.QuerySLRecordsOptions{
		Filter: toRecordFilters(f.Filter),
		Order: lo.Map(f.Order, func(item form.QueryRecordsSort, _ int) db.QuerySLRecordsSort {
			return db.QuerySLRecordsSort{
				FieldUID: item.FieldUID,
				Order:    item.Order,
			}
		}),
		Group: lo.Map(f.Group, func(item form.QueryRecordsGroup, _ int) db.QuerySLRecordsGroup {
			return db.QuerySLRecordsGroup{
				FieldUID: item.FieldUID,
			}
		}),
		Limit:         f.Limit,
		Offset:        f.Offset,
		CurrentUserID: user.ID,
	})
	if err != nil {
		if msg, ok := queryErrorResponse(err); ok {
			return ctx.ApiError(http.StatusBadRequest, msg)
		}
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to query sl records")
		return ctx.ApiServerError()
	}

	return ctx.ApiSuccess(dto.ListRecordsResp{
		Records: dto.ToRecords(table, slRecords),
		Total:   total,
	})
}

// queryErrorResponse returns the message key of the invalid query options, ok is false if the error is unexpected.
func queryErrorResponse(err error) (msg string, ok bool) {
	switch {
	case errors.Is(err, db.ErrSLFieldNotFound):
		return "record::field_not_found", true
	case errors.Is(err, db.ErrSLFieldNotQueryable):
		return "record::formula_not_queryable", true
	case errors.Is(err, db.ErrUnsupportedFilterOperation):
		return "record::unsupported_filter", true
	case errors.Is(err, db.ErrInvalidFilterValue):
		return "record::invalid_filter_value", true
	case errors.Is(err, db.ErrInvalidSortOrder):
		return "record::invalid_order", true
	default:
		return "", false
	}
}

// GetRecord
// @Summary Get a record
// @Tags Records
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param tableUID path string true "Table UID"
// @Param recordUID path string true "Record UID"
// @Success 200 {object} dto.Record
// @Failure 403 {string} string "Permission denied"
// @Failure 404 {string} string "Project, table or record not found"
// @Failure 500 {string} string "Internal server error"
// @ID getRecord
// @Router /projects/{projectUID}/tables/{tableUID}/records/{recordUID} [get]
func (schemalessRoute) GetRecord(ctx context.Context, table *db.SLTable, record *db.SLRecord) error {
	return ctx.ApiSuccess(dto.ToRecord(table, record))
}

// recordErrorResponse returns the response of the record validation errors, ok is false if the error is unexpected.
func recordErrorResponse(err error) (statusCode int, key string, args []interface{}, ok bool) {
	var opErr *collab.OperationError
	switch {
	case errors.Is(err, collab.ErrFieldNotWritable) && errors.As(err, &opErr):
		return http.StatusForbidden, opErr.Key, opErr.Args, true
	case errors.Is(err, routeutil.ErrFieldTypeMismatch):
		return http.StatusBadRequest, "record::field_type_mismatch", nil, true
	case errors.Is(err, db.ErrSLFieldNotFound):
		return http.StatusBadRequest, "record::referenced_field_not_found", nil, true
	case errors.Is(err, routeutil.ErrInvalidAttachment):
		return http.StatusBadRequest, "attachment::invalid_reference", nil, true
	case errors.Is(err, routeutil.ErrFieldReadOnly):
		return http.StatusBadRequest, "record::field_read_only", nil, true
	case errors.Is(err, routeutil.ErrInvalidMember):
		return http.StatusBadRequest, "record::invalid_member", nil, true
	case errors.Is(err, routeutil.ErrNotBot):
		return http.StatusBadRequest, "record::bots_only", nil, true
	case errors.Is(err, routeutil.ErrInvalidLink):
		return http.StatusBadRequest, "record::invalid_link", nil, true
	default:
		return 0, "", nil, false
	}
}

// recordError responds with the error of writing the records, the unexpected ones are logged with the message.
func recordError(ctx context.Context, err error, message string) error {
	if statusCode, key, args, ok := recordErrorResponse(err); ok {
		return ctx.ApiError(statusCode, key, args...)
	}
	logrus.WithContext(ctx.Request().Context()).WithError(err).Error(message)
	return ctx.ApiServerError()
}

// CreateRecord
// @Summary Create a record
// @Tags Records
// @Accept json
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param tableUID path string true "Table UID"
// @Param Idempotency-Key header string false "Replays the first response to the retries with the same key of the user within 24 hours, 1–255 visible ASCII characters"
// @Param data body form.CreateRecord true "Record to create"
// @Success 200 {object} dto.Record
// @Header 200 {string} Idempotent-Replayed "true if the response is replayed for the Idempotency-Key"
// @Failure 400 {string} string "Field not found, value mismatches the field type, read-only field, user out of the project, missing linked record or invalid Idempotency-Key"
// @Failure 403 {string} string "Permission denied, or a field is restricted to other writers"
// @Failure 404 {string} string "Project or table not found"
// @Failure 409 {string} string "A request with the same Idempotency-Key is in progress"
// @Failure 413 {string} string "Request body too large for an Idempotency-Key"
// @Failure 422 {string} string "The Idempotency-Key has been used for a different request"
// @Failure 500 {string} string "Internal server error"
// @ID createRecord
// @Router /projects/{projectUID}/tables/{tableUID}/records [post]
func (schemalessRoute) CreateRecord(ctx context.Context, hub *collab.Hub, user *db.User, project *db.Project, table *db.SLTable, f form.CreateRecord) error {
	var slRecord *db.SLRecord
	origin := collab.Origin{UserID: user.ID}
	if err := hub.MutateRecords(ctx.Request().Context(), project, table, origin, func(tx *gorm.DB) ([]collab.RecordEvent, error) {
		jsonBytes, err := routeutil.Validate(ctx.Request().Context(), tx, table.ID, f.Data, nil)
		if err != nil {
			return nil, errors.Wrap(err, "validate")
		}

		slRecord, err = db.NewSLRecordsStore(tx).Create(ctx.Request().Context(), table.ID, jsonBytes, origin.Writer())
		if err != nil {
			return nil, errors.Wrap(err, "create sl record")
		}
		return []collab.RecordEvent{{Kind: collab.RecordCreated, Record: slRecord}}, nil
	}, func() collab.DirtyScope { return collab.DirtyScope{Records: []string{slRecord.UID}} }); err != nil {
		return recordError(ctx, err, "Failed to create sl record")
	}

	notifyRecordsChange(ctx, hub, project, table, map[string][]string{slRecord.UID: dataKeys(slRecord.Data)}, true, origin.Writer())

	return ctx.ApiSuccess(dto.ToRecord(table, slRecord))
}

// BatchCreateRecords
// @Summary Create records in batch
// @Tags Records
// @Description Create multiple records atomically, none is created if any data is invalid.
// @Accept json
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param tableUID path string true "Table UID"
// @Param Idempotency-Key header string false "Replays the first response to the retries with the same key of the user within 24 hours, 1–255 visible ASCII characters"
// @Param data body form.BatchCreateRecords true "Records to create"
// @Success 200 {array} dto.Record
// @Header 200 {string} Idempotent-Replayed "true if the response is replayed for the Idempotency-Key"
// @Failure 400 {string} string "Field not found, value mismatches the field type, read-only field, user out of the project, missing linked record or invalid Idempotency-Key"
// @Failure 403 {string} string "Permission denied, or a field is restricted to other writers"
// @Failure 404 {string} string "Project or table not found"
// @Failure 409 {string} string "A request with the same Idempotency-Key is in progress"
// @Failure 413 {string} string "Request body too large for an Idempotency-Key"
// @Failure 422 {string} string "The Idempotency-Key has been used for a different request"
// @Failure 500 {string} string "Internal server error"
// @ID batchCreateRecords
// @Router /projects/{projectUID}/tables/{tableUID}/records/batch [post]
func (schemalessRoute) BatchCreateRecords(ctx context.Context, hub *collab.Hub, user *db.User, project *db.Project, table *db.SLTable, f form.BatchCreateRecords) error {
	var slRecords []*db.SLRecord
	origin := collab.Origin{UserID: user.ID}
	if err := hub.MutateRecords(ctx.Request().Context(), project, table, origin, func(tx *gorm.DB) ([]collab.RecordEvent, error) {
		dataList := make([]json.RawMessage, 0, len(f.Data))
		for _, data := range f.Data {
			jsonBytes, err := routeutil.Validate(ctx.Request().Context(), tx, table.ID, data, nil)
			if err != nil {
				return nil, errors.Wrap(err, "validate")
			}
			dataList = append(dataList, jsonBytes)
		}

		var err error
		slRecords, err = db.NewSLRecordsStore(tx).Import(ctx.Request().Context(), table.ID, db.ImportSLRecordsOptions{
			Data:   dataList,
			Writer: origin.Writer(),
		})
		if err != nil {
			return nil, errors.Wrap(err, "import sl records")
		}
		return lo.Map(slRecords, func(r *db.SLRecord, _ int) collab.RecordEvent {
			return collab.RecordEvent{Kind: collab.RecordCreated, Record: r}
		}), nil
	}, func() collab.DirtyScope { return collab.DirtyScope{AllRecords: true} }); err != nil {
		return recordError(ctx, err, "Failed to batch create sl records")
	}

	notifyRecordsChange(ctx, hub, project, table, lo.SliceToMap(slRecords, func(r *db.SLRecord) (string, []string) { return r.UID, dataKeys(r.Data) }), true, origin.Writer())

	return ctx.ApiSuccess(dto.ToRecords(table, slRecords))
}

// UpdateRecord
// @Summary Update a record
// @Tags Records
// @Accept json
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param tableUID path string true "Table UID"
// @Param recordUID path string true "Record UID"
// @Param Idempotency-Key header string false "Replays the first response to the retries with the same key of the user within 24 hours, 1–255 visible ASCII characters"
// @Param data body form.UpdateRecord true "Record data"
// @Success 204 "No Content"
// @Header 204 {string} Idempotent-Replayed "true if the response is replayed for the Idempotency-Key"
// @Failure 400 {string} string "Field not found, value mismatches the field type, read-only field, user out of the project, missing linked record or invalid Idempotency-Key"
// @Failure 403 {string} string "Permission denied, or a field is restricted to other writers"
// @Failure 404 {string} string "Project, table or record not found"
// @Failure 409 {string} string "A request with the same Idempotency-Key is in progress"
// @Failure 413 {string} string "Request body too large for an Idempotency-Key"
// @Failure 422 {string} string "The Idempotency-Key has been used for a different request"
// @Failure 500 {string} string "Internal server error"
// @ID updateRecord
// @Router /projects/{projectUID}/tables/{tableUID}/records/{recordUID} [put]
func (schemalessRoute) UpdateRecord(ctx context.Context, hub *collab.Hub, user *db.User, project *db.Project, table *db.SLTable, record *db.SLRecord, f form.UpdateRecord) error {
	var changed []string
	origin := collab.Origin{UserID: user.ID}
	if err := hub.MutateRecords(ctx.Request().Context(), project, table, origin, func(tx *gorm.DB) ([]collab.RecordEvent, error) {
		latest, err := db.NewSLRecordsStore(tx).GetByID(ctx.Request().Context(), record.ID)
		if err != nil {
			return nil, err
		}

		jsonBytes, err := routeutil.Validate(ctx.Request().Context(), tx, record.SLTableID, f.Data, json.RawMessage(latest.Data))
		if err != nil {
			return nil, errors.Wrap(err, "validate")
		}
		changed = changedKeys(latest.Data, jsonBytes)

		if err := db.NewSLRecordsStore(tx).Update(ctx.Request().Context(), record.ID, jsonBytes, origin.Writer()); err != nil {
			return nil, errors.Wrap(err, "update sl record")
		}
		updated := *latest
		updated.Data, updated.UpdatedAt = datatypes.JSON(jsonBytes), time.Now()
		updated.SetUpdatedBy(origin.Writer())
		return []collab.RecordEvent{{Kind: collab.RecordUpdated, Record: &updated, Previous: latest.Data, Fields: changed}}, nil
	}, func() collab.DirtyScope { return collab.DirtyScope{Records: []string{record.UID}} }); err != nil {
		return recordError(ctx, err, "Failed to update sl record")
	}

	notifyRecordsChange(ctx, hub, project, table, map[string][]string{record.UID: changed}, false, origin.Writer())

	return ctx.Status(http.StatusNoContent)
}

// PatchRecord
// @Summary Change some fields of a record
// @Tags Records
// @Description The fields left out keep their values, also the ones others are writing at the same time.
// @Accept json
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param tableUID path string true "Table UID"
// @Param recordUID path string true "Record UID"
// @Param Idempotency-Key header string false "Replays the first response to the retries with the same key of the user within 24 hours, 1–255 visible ASCII characters"
// @Param data body form.PatchRecord true "Values to change"
// @Success 204 "No Content"
// @Header 204 {string} Idempotent-Replayed "true if the response is replayed for the Idempotency-Key"
// @Failure 400 {string} string "Field not found, value mismatches the field type, read-only field, user out of the project, missing linked record or invalid Idempotency-Key"
// @Failure 403 {string} string "Permission denied, or a field is restricted to other writers"
// @Failure 404 {string} string "Project, table or record not found"
// @Failure 409 {string} string "A request with the same Idempotency-Key is in progress"
// @Failure 413 {string} string "Request body too large for an Idempotency-Key"
// @Failure 422 {string} string "The Idempotency-Key has been used for a different request"
// @Failure 500 {string} string "Internal server error"
// @ID patchRecord
// @Router /projects/{projectUID}/tables/{tableUID}/records/{recordUID} [patch]
func (schemalessRoute) PatchRecord(ctx context.Context, hub *collab.Hub, user *db.User, project *db.Project, table *db.SLTable, record *db.SLRecord, f form.PatchRecord) error {
	options := collab.BatchOptions{Origin: collab.Origin{UserID: user.ID}}
	if err := hub.Batch(ctx.Request().Context(), project, []*db.SLTable{table}, options, func(b *collab.Batch) error {
		_, err := patchRecord(b, table, record.UID, f.Data)
		return err
	}); err != nil {
		if errors.Is(err, db.ErrSLRecordNotFound) {
			return ctx.ApiError(http.StatusNotFound, "record::not_found")
		}
		return recordError(ctx, err, "Failed to patch sl record")
	}
	return ctx.Status(http.StatusNoContent)
}

// patchRecord changes the values of the record in the batch, the other ones stay.
func patchRecord(b *collab.Batch, table *db.SLTable, recordUID string, values map[string]interface{}) (*db.SLRecord, error) {
	return b.UpdateRecord(table, recordUID, func(current map[string]interface{}) map[string]interface{} {
		maps.Copy(current, values)
		return current
	})
}

// DeleteRecord
// @Summary Delete a record
// @Tags Records
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param tableUID path string true "Table UID"
// @Param recordUID path string true "Record UID"
// @Success 204 "No Content"
// @Failure 403 {string} string "Permission denied"
// @Failure 404 {string} string "Project, table or record not found"
// @Failure 500 {string} string "Internal server error"
// @ID deleteRecord
// @Router /projects/{projectUID}/tables/{tableUID}/records/{recordUID} [delete]
func (schemalessRoute) DeleteRecord(ctx context.Context, hub *collab.Hub, user *db.User, project *db.Project, table *db.SLTable, record *db.SLRecord) error {
	origin := collab.Origin{UserID: user.ID}
	if err := hub.MutateRecords(ctx.Request().Context(), project, table, origin, func(tx *gorm.DB) ([]collab.RecordEvent, error) {
		if err := db.NewSLShortcutJobsStore(tx).DeleteByRecords(ctx.Request().Context(), table.ID, []string{record.UID}); err != nil {
			return nil, errors.Wrap(err, "delete shortcut jobs")
		}
		latest, err := db.NewSLRecordsStore(tx).GetByID(ctx.Request().Context(), record.ID)
		if err != nil {
			return nil, err
		}
		if err := db.NewSLRecordsStore(tx).DeleteByID(ctx.Request().Context(), record.ID, origin.Writer()); err != nil {
			return nil, err
		}
		return []collab.RecordEvent{{Kind: collab.RecordDeleted, Record: latest}}, nil
	}, func() collab.DirtyScope { return collab.DirtyScope{Records: []string{record.UID}} }); err != nil {
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to delete sl record")
		return ctx.ApiServerError()
	}

	return ctx.Status(http.StatusNoContent)
}

// notifyRecordsChange tells the field shortcuts the changed fields of the records keyed by record UID, which the writer has created or updated.
func notifyRecordsChange(ctx context.Context, hub *collab.Hub, project *db.Project, table *db.SLTable, records map[string][]string, created bool, writer db.SLRecordWriter) {
	change := &collab.Change{Records: records}
	for uid := range records {
		change.AddWritten(uid, created, writer)
	}
	hub.NotifyChange(ctx.Request().Context(), project, table, change)
}

// dataKeys returns the field UIDs of the stored record data.
func dataKeys(raw []byte) []string {
	data := map[string]json.RawMessage{}
	_ = json.Unmarshal(raw, &data)
	return lo.Keys(data)
}

// changedKeys returns the field UIDs whose values differ between the record data.
func changedKeys(before, after []byte) []string {
	a, b := map[string]json.RawMessage{}, map[string]json.RawMessage{}
	_ = json.Unmarshal(before, &a)
	_ = json.Unmarshal(after, &b)

	var keys []string
	for _, k := range lo.Union(lo.Keys(a), lo.Keys(b)) {
		if !bytes.Equal(compactJSON(a[k]), compactJSON(b[k])) {
			keys = append(keys, k)
		}
	}
	return lo.Ternary(keys == nil, []string{}, keys)
}

func compactJSON(raw json.RawMessage) []byte {
	var buf bytes.Buffer
	if len(raw) == 0 || json.Compact(&buf, raw) != nil {
		return raw
	}
	return buf.Bytes()
}
