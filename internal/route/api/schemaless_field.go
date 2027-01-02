// Copyright 2023 E99p1ant. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package api

import (
	"net/http"
	"reflect"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"github.com/sirupsen/logrus"
	"github.com/thanhpk/randstr"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/context"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/form"
	"github.com/wuhan005/sayrud/internal/i18n"
)

// Fielder maps the field of the fieldUID path parameter as *db.SLField, it must belong to the current table.
func (schemalessRoute) Fielder(ctx context.Context, table *db.SLTable) error {
	fieldUID := ctx.Param("fieldUID")
	slField, err := db.SLFields.GetByUID(ctx.Request().Context(), table.ID, fieldUID)
	if err != nil {
		if errors.Is(err, db.ErrSLFieldNotFound) {
			return ctx.ApiError(http.StatusNotFound, "field::not_found")
		}
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to get sl field by UID")
		return ctx.ApiServerError()
	}

	ctx.Map(slField)
	return nil
}

// ListFields
// @Summary List fields
// @Tags Fields
// @Description List all the fields of the table, ordered by position.
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param tableUID path string true "Table UID"
// @Success 200 {array} dto.Field
// @Failure 403 {string} string "Permission denied"
// @Failure 404 {string} string "Project or table not found"
// @Failure 500 {string} string "Internal server error"
// @ID listFields
// @Router /projects/{projectUID}/tables/{tableUID}/fields [get]
func (schemalessRoute) ListFields(ctx context.Context, table *db.SLTable) error {
	slFields, err := db.SLFields.ListByTableID(ctx.Request().Context(), table.ID)
	if err != nil {
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to list sl fields")
		return ctx.ApiServerError()
	}
	fields := dto.ToFields(table, slFields)
	prepareSharedFields(fields, sharedToken(ctx))
	return ctx.ApiSuccess(fields)
}

const ReserveUIDFieldName = "_uid"

var (
	ErrReserveUIDField  = errors.New("reserve uid field name")
	ErrEmptyFieldLabel  = errors.New("empty field label")
	ErrFieldLabelExists = errors.New("field label exists")
)

// checkFieldLabel checks the label is not empty, reserved, or used by other fields.
func checkFieldLabel(label string, otherLabels []string) error {
	switch {
	case label == "":
		return ErrEmptyFieldLabel
	case label == ReserveUIDFieldName:
		return ErrReserveUIDField
	case lo.Contains(otherLabels, label):
		return ErrFieldLabelExists
	default:
		return nil
	}
}

// fieldErrorResponse returns the response of the field validation errors, ok is false if the error is unexpected.
func fieldErrorResponse(err error) (statusCode int, msg string, ok bool) {
	switch {
	case errors.Is(err, db.ErrOptionReference):
		return http.StatusBadRequest, "field::invalid_options_reference", true
	case errors.Is(err, ErrEmptyFieldLabel):
		return http.StatusBadRequest, "field::title_required", true
	case errors.Is(err, ErrReserveUIDField):
		return http.StatusBadRequest, "field::uid_reserved", true
	case errors.Is(err, ErrFieldLabelExists), errors.Is(err, db.ErrSLFieldExists):
		return http.StatusConflict, "field::exists", true
	case errors.Is(err, db.ErrUnexpectedType):
		return http.StatusBadRequest, "field::invalid_type", true
	case errors.Is(err, db.ErrInvalidFieldWriters):
		return http.StatusBadRequest, "field::invalid_writers", true
	case errors.Is(err, db.ErrInvalidFieldRole):
		return http.StatusBadRequest, "field::invalid_role", true
	case errors.Is(err, db.ErrInvalidFieldActions):
		return http.StatusBadRequest, "field::invalid_actions", true
	default:
		return 0, "", false
	}
}

// fieldError responds with the error of writing the fields, the unexpected ones are logged with the message.
func fieldError(ctx context.Context, err error, message string) error {
	if statusCode, msg, ok := fieldErrorResponse(err); ok {
		return ctx.ApiError(statusCode, msg)
	}
	if isLocalized(err) {
		return ctx.ApiErrorFrom(http.StatusBadRequest, err)
	}
	logrus.WithContext(ctx.Request().Context()).WithError(err).Error(message)
	return ctx.ApiServerError()
}

// commitFields applies the field actions the same way as the web app, which keeps the linked tables of the relation fields in step.
// The rejected actions return a localized error.
func commitFields(ctx context.Context, hub *collab.Hub, project *db.Project, table *db.SLTable, actions ...collab.Action) error {
	_, err := hub.CommitServer(ctx.Request().Context(), project, table, []collab.Operation{{Command: "SetFields", Actions: actions}}, nil)
	return rejection(err)
}

// rejection returns the localized error of a rejected action, the other errors are returned as they are.
func rejection(err error) error {
	var opErr *collab.OperationError
	if !errors.As(err, &opErr) {
		return err
	}
	if opErr.Key == "collab::field_label_exists" {
		return ErrFieldLabelExists
	}
	return i18n.Errorf(opErr.Key, opErr.Args...)
}

// createRelationFields creates the fields when any of them is a relation field, which may add a field to the linked table.
func createRelationFields(ctx context.Context, hub *collab.Hub, project *db.Project, table *db.SLTable, fields []form.CreateField) ([]*db.SLField, error) {
	current, err := db.SLFields.ListByTableID(ctx.Request().Context(), table.ID)
	if err != nil {
		return nil, errors.Wrap(err, "list fields")
	}
	labels := lo.Map(current, func(field *db.SLField, _ int) string { return field.Label })
	actions := make([]collab.Action, 0, len(fields))
	uids := make([]string, 0, len(fields))
	for i := range fields {
		field := &fields[i]
		label := strings.TrimSpace(field.Label)
		if err := checkFieldLabel(label, labels); err != nil {
			return nil, err
		}
		labels = append(labels, label)
		uids = append(uids, "fld"+randstr.String(7))
		actions = append(actions, collab.Action{
			Action:   collab.ActionAddField,
			FieldUID: uids[i],
			Field:    &collab.FieldAttrs{Label: &label, Type: &field.Type, Metadata: field.Metadata, Writers: field.Writers, Role: field.Role},
		})
	}
	if err := commitFields(ctx, hub, project, table, actions...); err != nil {
		return nil, err
	}
	created := make([]*db.SLField, 0, len(uids))
	for _, uid := range uids {
		field, err := db.SLFields.GetByUID(ctx.Request().Context(), table.ID, uid)
		if err != nil {
			return nil, errors.Wrap(err, "get field")
		}
		created = append(created, field)
	}
	return created, nil
}

// updateRelationField updates a field which is, or becomes, a relation field, in a way which keeps its peer in step.
func updateRelationField(ctx context.Context, hub *collab.Hub, project *db.Project, table *db.SLTable, field *db.SLField, f form.UpdateField) (*db.SLField, error) {
	var actions []collab.Action
	if f.Type != nil && db.SLFieldType(*f.Type) != field.Type {
		actions = append(actions, collab.Action{Action: collab.ActionSetFieldType, FieldUID: field.UID, Field: &collab.FieldAttrs{Type: f.Type, Metadata: f.Metadata}})
	} else if f.Metadata != nil {
		actions = append(actions, collab.Action{Action: collab.ActionSetField, FieldUID: field.UID, Field: &collab.FieldAttrs{Metadata: f.Metadata}})
	}
	// Update writers after the type and relation changes so a detached peer keeps its own and a removed shortcut does not block it.
	if len(f.Writers) > 0 {
		actions = append(actions, collab.Action{Action: collab.ActionSetField, FieldUID: field.UID, Field: &collab.FieldAttrs{Writers: f.Writers}})
	}
	if f.Label != nil {
		actions = append(actions, collab.Action{Action: collab.ActionSetField, FieldUID: field.UID, Field: &collab.FieldAttrs{Label: f.Label}})
	}
	if len(actions) > 0 {
		if err := commitFields(ctx, hub, project, table, actions...); err != nil {
			return nil, err
		}
	}
	return db.SLFields.GetByID(ctx.Request().Context(), field.ID)
}

// ResolveOptions
// @Summary Resolve referenced select options for a record or draft field
// @Tags Fields
// @Accept json
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param tableUID path string true "Table UID"
// @Param data body form.ResolveFieldOptions true "Field configuration and record values"
// @Success 200 {array} map[string]interface{}
// @Failure 400 {string} string "Invalid option reference"
// @Failure 403 {string} string "Permission denied"
// @ID resolveFieldOptions
// @Router /projects/{projectUID}/tables/{tableUID}/fields/options/resolve [post]
func (schemalessRoute) ResolveOptions(ctx context.Context, table *db.SLTable, tx dbutil.Transactor, f form.ResolveFieldOptions) error {
	var options interface{}
	err := tx.Transaction(func(tx *gorm.DB) error {
		stored, err := db.NewSLFieldsStore(tx).GetByUID(ctx.Request().Context(), table.ID, f.FieldUID)
		if err != nil && !errors.Is(err, db.ErrSLFieldNotFound) {
			return err
		}

		// Keep persisted option IDs while source metadata synchronization is pending.
		if stored == nil || stored.Type != db.SLFieldType(f.Type) || !reflect.DeepEqual(stored.Metadata.Data(), f.Metadata) {
			if err := db.PrepareSelectMetadata(ctx.Request().Context(), tx, table.ID, f.FieldUID, db.SLFieldType(f.Type), f.Metadata); err != nil {
				return err
			}
		}

		fields, err := db.NewSLFieldsStore(tx).ListByTableID(ctx.Request().Context(), table.ID)
		if err != nil {
			return err
		}

		field := &db.SLField{UID: f.FieldUID, SLTableID: table.ID, Type: db.SLFieldType(f.Type), Metadata: datatypes.NewJSONType[db.SLFieldMetadata](f.Metadata)}
		filtered, err := db.FilterReferencedOptions(ctx.Request().Context(), tx, field, fields, f.Data)
		if err != nil {
			return err
		}

		md, _ := filtered.Metadata.Data().(map[string]interface{})
		options = md["options"]
		return nil
	})

	if err != nil {
		if code, msg, ok := fieldErrorResponse(err); ok {
			return ctx.ApiError(code, msg)
		}
		return ctx.ApiServerError()
	}

	if options == nil {
		options = []interface{}{}
	}

	return ctx.ApiSuccess(options)
}

// CreateFields
// @Summary Create fields
// @Tags Fields
// @Description Create fields in batch, which are appended to the end of the table.
// @Accept json
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param tableUID path string true "Table UID"
// @Param data body form.CreateFields true "Fields to create"
// @Success 200 {array} dto.Field
// @Failure 400 {string} string "Invalid label or type"
// @Failure 403 {string} string "Permission denied"
// @Failure 404 {string} string "Project or table not found"
// @Failure 409 {string} string "Field label already exists"
// @Failure 500 {string} string "Internal server error"
// @ID createFields
// @Router /projects/{projectUID}/tables/{tableUID}/fields [post]
func (schemalessRoute) CreateFields(ctx context.Context, hub *collab.Hub, project *db.Project, table *db.SLTable, f form.CreateFields) error {
	var createdFields []*db.SLField
	if lo.ContainsBy(f.Fields, func(field form.CreateField) bool { return db.SLFieldType(field.Type) == db.RelationFieldType }) {
		var err error
		if createdFields, err = createRelationFields(ctx, hub, project, table, f.Fields); err != nil {
			return fieldError(ctx, err, "Failed to create sl fields")
		}
	} else if err := hub.Mutate(ctx.Request().Context(), project, table, func(tx *gorm.DB) error {
		slFieldsStore := db.NewSLFieldsStore(tx)

		currentFields, err := slFieldsStore.ListByTableID(ctx.Request().Context(), table.ID)
		if err != nil {
			return errors.Wrap(err, "list fields")
		}
		labels := lo.Map(currentFields, func(field *db.SLField, _ int) string { return field.Label })

		var position int
		if len(currentFields) > 0 {
			position = currentFields[len(currentFields)-1].Position + 1
		}

		for _, field := range f.Fields {
			label := strings.TrimSpace(field.Label)
			if err := checkFieldLabel(label, labels); err != nil {
				return err
			}

			metadata := field.Metadata
			if metadata == nil {
				metadata = map[string]interface{}{}
			}

			var writers db.FieldWriters
			if len(field.Writers) > 0 {
				if writers, err = db.NewFieldWriters(field.Writers); err != nil {
					return err
				}
			}
			slField, err := slFieldsStore.Create(ctx.Request().Context(), db.CreateSLFieldOptions{
				SLTableID: table.ID,
				Label:     label,
				Type:      db.SLFieldType(field.Type),
				Metadata:  metadata,
				Position:  position,
				Writers:   writers,
				Role:      field.Role,
			})
			if err != nil {
				return errors.Wrap(err, "create")
			}

			createdFields = append(createdFields, slField)
			labels = append(labels, label)
			position++
		}
		return nil
	}, func() collab.DirtyScope { return collab.DirtyScope{Fields: true} }); err != nil {
		return fieldError(ctx, err, "Failed to create sl fields")
	}

	return ctx.ApiSuccess(dto.ToFields(table, createdFields))
}

// UpdateField
// @Summary Update a field
// @Tags Fields
// @Description Update the label, type or metadata of the field. Existing record values are kept as is when the type changes, unless the field is or becomes
// @Description a relation field, whose values are converted from or to the titles of the linked records.
// @Accept json
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param tableUID path string true "Table UID"
// @Param fieldUID path string true "Field UID"
// @Param data body form.UpdateField true "Field properties"
// @Success 200 {object} dto.Field
// @Failure 400 {string} string "Invalid label, type or writers"
// @Failure 403 {string} string "Permission denied, or only the managers can change the writers"
// @Failure 404 {string} string "Project, table or field not found"
// @Failure 409 {string} string "Field label already exists"
// @Failure 500 {string} string "Internal server error"
// @ID updateField
// @Router /projects/{projectUID}/tables/{tableUID}/fields/{fieldUID} [put]
func (schemalessRoute) UpdateField(ctx context.Context, hub *collab.Hub, user *db.User, role db.ProjectRole, project *db.Project, table *db.SLTable, field *db.SLField, f form.UpdateField) error {
	if len(f.Writers) > 0 && (user.IsBot() || !role.AtLeast(db.ProjectRoleManager)) {
		// Otherwise a bot could unlock the fields restricted to the people.
		return ctx.ApiError(http.StatusForbidden, "field::writers_manager_only")
	}

	if field.Type == db.RelationFieldType || (f.Type != nil && db.SLFieldType(*f.Type) == db.RelationFieldType) {
		updatedField, err := updateRelationField(ctx, hub, project, table, field, f)
		if err != nil {
			return fieldError(ctx, err, "Failed to update sl field")
		}
		return ctx.ApiSuccess(dto.ToField(table, updatedField))
	}

	var updatedField *db.SLField
	if err := hub.Mutate(ctx.Request().Context(), project, table, func(tx *gorm.DB) error {
		slFieldsStore := db.NewSLFieldsStore(tx)
		var err error
		field, err = slFieldsStore.GetByID(ctx.Request().Context(), field.ID)
		if err != nil {
			return err
		}

		if f.Label != nil {
			currentFields, err := slFieldsStore.ListByTableID(ctx.Request().Context(), table.ID)
			if err != nil {
				return errors.Wrap(err, "list fields")
			}
			otherLabels := lo.FilterMap(currentFields, func(item *db.SLField, _ int) (string, bool) {
				return item.Label, item.ID != field.ID
			})

			label := strings.TrimSpace(*f.Label)
			if err := checkFieldLabel(label, otherLabels); err != nil {
				return err
			}
			if err := slFieldsStore.SetLabel(ctx.Request().Context(), field.ID, label); err != nil {
				return errors.Wrap(err, "set label")
			}
		}

		if len(f.Writers) > 0 {
			writers, err := collab.FieldWriters(f.Writers, field.Shortcut != nil)
			if err != nil {
				return rejection(err)
			}
			if err := slFieldsStore.SetWriters(ctx.Request().Context(), field.ID, writers); err != nil {
				return errors.Wrap(err, "set writers")
			}
		}

		if f.Type != nil && db.SLFieldType(*f.Type) != field.Type {
			fieldType := db.SLFieldType(*f.Type)
			if !fieldType.Check() {
				return db.ErrUnexpectedType
			}
			if err := checkWorkflowReference(ctx, db.NewWorkflowsStore(tx), project, field.UID, "field::used_by_workflow"); err != nil {
				return err
			}
			metadata := f.Metadata
			if metadata == nil {
				metadata = map[string]interface{}{}
			}
			if err := slFieldsStore.SetType(ctx.Request().Context(), field.ID, fieldType, metadata); err != nil {
				return errors.Wrap(err, "set type")
			}
		} else if f.Metadata != nil {
			if err := slFieldsStore.SetMetadata(ctx.Request().Context(), field.ID, f.Metadata); err != nil {
				return errors.Wrap(err, "set metadata")
			}
		}

		updatedField, err = slFieldsStore.GetByID(ctx.Request().Context(), field.ID)
		if err != nil {
			return errors.Wrap(err, "get field")
		}
		return nil
	}, func() collab.DirtyScope {
		return collab.DirtyScope{Fields: true, AllRecords: f.Type != nil || f.Metadata != nil}
	}); err != nil {
		return fieldError(ctx, err, "Failed to update sl field")
	}

	if f.Type != nil || f.Metadata != nil {
		hub.NotifyChange(ctx.Request().Context(), project, table, &collab.Change{Fields: []string{field.UID}})
	}

	return ctx.ApiSuccess(dto.ToField(table, updatedField))
}

// UpdateFieldPosition
// @Summary Move a field
// @Tags Fields
// @Description Move the field to the zero-based index among the table fields.
// @Accept json
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param tableUID path string true "Table UID"
// @Param fieldUID path string true "Field UID"
// @Param data body form.UpdateFieldPosition true "Field position"
// @Success 204 "No Content"
// @Failure 403 {string} string "Permission denied"
// @Failure 404 {string} string "Project, table or field not found"
// @Failure 500 {string} string "Internal server error"
// @ID updateFieldPosition
// @Router /projects/{projectUID}/tables/{tableUID}/fields/{fieldUID}/position [put]
func (schemalessRoute) UpdateFieldPosition(ctx context.Context, hub *collab.Hub, project *db.Project, table *db.SLTable, field *db.SLField, f form.UpdateFieldPosition) error {
	index := int(f.Position)
	if err := commitFields(ctx, hub, project, table, collab.Action{Action: collab.ActionMoveField, FieldUID: field.UID, Index: &index}); err != nil {
		return fieldError(ctx, err, "Failed to move sl field")
	}

	return ctx.Status(http.StatusNoContent)
}

// DeleteField
// @Summary Delete a field
// @Tags Fields
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param tableUID path string true "Table UID"
// @Param fieldUID path string true "Field UID"
// @Success 204 "No Content"
// @Failure 403 {string} string "Permission denied"
// @Failure 404 {string} string "Project, table or field not found"
// @Failure 500 {string} string "Internal server error"
// @ID deleteField
// @Router /projects/{projectUID}/tables/{tableUID}/fields/{fieldUID} [delete]
func (schemalessRoute) DeleteField(ctx context.Context, hub *collab.Hub, project *db.Project, table *db.SLTable, field *db.SLField) error {
	if field.Type == db.RelationFieldType {
		if err := commitFields(ctx, hub, project, table, collab.Action{Action: collab.ActionDeleteField, FieldUID: field.UID}); err != nil {
			return fieldError(ctx, err, "Failed to delete sl field")
		}
		return ctx.Status(http.StatusNoContent)
	}
	if err := hub.Mutate(ctx.Request().Context(), project, table, func(tx *gorm.DB) error {
		if err := checkWorkflowReference(ctx, db.NewWorkflowsStore(tx), project, field.UID, "field::used_by_workflow"); err != nil {
			return err
		}
		if err := db.NewSLFieldsStore(tx).DeleteByID(ctx.Request().Context(), field.ID); err != nil {
			return errors.Wrap(err, "delete field")
		}
		if err := db.NewSLShortcutJobsStore(tx).DeleteByField(ctx.Request().Context(), table.ID, field.UID); err != nil {
			return errors.Wrap(err, "delete shortcut jobs")
		}
		return db.NewSLRecordsStore(tx).RemoveFieldData(ctx.Request().Context(), table.ID, field.UID)
	}, func() collab.DirtyScope { return collab.DirtyScope{Fields: true, AllRecords: true} }); err != nil {
		return fieldError(ctx, err, "Failed to delete sl field")
	}

	return ctx.Status(http.StatusNoContent)
}

// FieldTypes
// @Summary List field types
// @Tags Fields
// @Description Return the labels of all the field types, keyed by field type.
// @Produce json
// @Param projectUID path string true "Project UID"
// @Success 200 {object} map[string]string
// @Failure 403 {string} string "Permission denied"
// @Failure 404 {string} string "Project not found"
// @ID listFieldTypes
// @Router /projects/{projectUID}/tables/types [get]
func (schemalessRoute) FieldTypes(ctx context.Context) error {
	fieldTypes := make(map[db.SLFieldType]string, len(db.AllFieldTypes))
	for _, fieldType := range db.AllFieldTypes {
		fieldTypes[fieldType] = ctx.Tr(fieldType.LabelKey())
	}
	return ctx.ApiSuccess(fieldTypes)
}
