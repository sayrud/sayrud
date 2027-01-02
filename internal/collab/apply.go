package collab

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/routeutil"
)

// OperationError rejects the whole changeset, Key is the message key shown to the user in the language of the connection.
type OperationError struct {
	// Key selects the localized message for the rejected changeset.
	Key string
	// Args are the values interpolated into the message.
	Args []interface{}
	// cause is the sentinel of the errors which are not only shown to the user.
	cause error
}

func (e *OperationError) Error() string {
	return e.Key
}

func (e *OperationError) Unwrap() error {
	return e.cause
}

func rejectf(key string, args ...interface{}) error {
	return &OperationError{Key: key, Args: args}
}

// applier applies the operations to a table within a transaction.
//
// The actions targeting the resources deleted concurrently are dropped instead of rejected, and the cell values which no longer
// match the field (e.g. the option was removed concurrently) are dropped, the affected data is reported in dirty for the clients to reload.
type applier struct {
	// ctx is the context of the request applying the operations.
	ctx context.Context
	// tx is the transaction the operations are applied in.
	tx *gorm.DB
	// table is the table the operations are applied to.
	table *db.SLTable

	// fields are the current fields of the table, reloaded after the field actions.
	fields []*db.SLField
	// views are the current views of the table.
	views []*db.SLView
	// dirty is the data changed by the server, which the clients should reload.
	dirty DirtyScope
	// change is the data changed by the operations, which the field shortcuts regenerate the dependent cells by.
	change Change
	// events are the records created, updated or deleted by the operations, which may trigger workflows.
	events []RecordEvent
	// origin is the source of the operations, its writer is recorded on the written records.
	origin Origin
	// directory resolves the members and the linked records when converting the values, it is loaded when first used.
	directory *routeutil.Directory
	// pending collects the changes of the other tables made through the relation fields.
	pending *txEvents

	// manageWriters reports whether the source of the operations can change the writers of the existing fields.
	manageWriters bool

	// boolText returns the text of the checkbox values when converting them to text.
	boolText func(bool) string
	// shortcuts validates the field shortcuts, the shortcuts are rejected if it is nil.
	shortcuts ShortcutHooks
}

func newApplier(ctx context.Context, tx *gorm.DB, table *db.SLTable, origin Origin, boolText func(bool) string, shortcuts ShortcutHooks, pending *txEvents) (*applier, error) {
	a := &applier{ctx: ctx, tx: tx, table: table, origin: origin, boolText: boolText, shortcuts: shortcuts, pending: pending}
	if err := a.reloadFields(); err != nil {
		return nil, err
	}
	return a, nil
}

func (a *applier) reloadFields() error {
	fields, err := db.NewSLFieldsStore(a.tx).ListByTableID(a.ctx, a.table.ID)
	if err != nil {
		return errors.Wrap(err, "list fields")
	}
	a.fields = fields
	return nil
}

func (a *applier) reloadViews() error {
	views, err := db.NewSLViewsStore(a.tx).ListByTableID(a.ctx, a.table.ID)
	if err != nil {
		return errors.Wrap(err, "list views")
	}
	a.views = views
	return nil
}

// members returns the directory of the project members.
func (a *applier) members() (*routeutil.Directory, error) {
	if a.directory == nil {
		directory, err := routeutil.LoadDirectory(a.ctx, a.tx, a.table.ProjectID)
		if err != nil {
			return nil, err
		}
		a.directory = directory
	}
	return a.directory, nil
}

// checkWrite rejects the values of the system fields and the member values with users out of the project, previous is the stored data of the record.
func (a *applier) checkWrite(validator *routeutil.RecordValidator, values, data, previous map[string]interface{}) error {
	if field := validator.ReadOnlyField(values); field != nil {
		return rejectf("collab::field_read_only", field.Label)
	}
	if err := validator.ValidateMembers(a.ctx, a.tx, a.table.ProjectID, data, previous); err != nil {
		if errors.Is(err, routeutil.ErrInvalidMember) {
			return rejectf("collab::invalid_member")
		}
		if errors.Is(err, routeutil.ErrNotBot) {
			return rejectf("record::bots_only")
		}
		return err
	}
	return nil
}

func (a *applier) field(uid string) *db.SLField {
	field, _ := lo.Find(a.fields, func(f *db.SLField) bool { return f.UID == uid })
	return field
}

// apply applies the operations in order and returns the operations actually applied.
func (a *applier) apply(operations []Operation) ([]Operation, error) {
	applied := make([]Operation, 0, len(operations))
	for _, operation := range operations {
		actions, err := a.applyActions(operation.Actions)
		if err != nil {
			return nil, err
		}
		applied = append(applied, Operation{Command: operation.Command, Actions: actions})
	}
	// The records are titled by the primary field, whose title would depend on the linked records.
	if len(a.fields) > 0 && a.fields[0].Type == db.RelationFieldType {
		return nil, rejectf("collab::primary_field_relation")
	}
	return applied, nil
}

func (a *applier) applyActions(actions []Action) ([]Action, error) {
	applied := make([]Action, 0, len(actions))
	for i := 0; i < len(actions); {
		// Batch the consecutive record actions of the same kind, e.g. pasting many cells.
		j := i + 1
		kind := actions[i].Action
		if kind == ActionAddRecord || kind == ActionSetRecord {
			for j < len(actions) && actions[j].Action == kind {
				j++
			}
		}

		var kept []Action
		var err error
		switch kind {
		case ActionAddRecord:
			kept, err = a.addRecords(actions[i:j])
		case ActionSetRecord:
			kept, err = a.setRecords(actions[i:j])
		default:
			var action *Action
			action, err = a.applyAction(actions[i])
			if action != nil {
				kept = []Action{*action}
			}
		}
		if err != nil {
			if errors.Is(err, db.ErrInvalidFieldActions) {
				return nil, rejectf("field::invalid_actions")
			}
			if errors.Is(err, db.ErrOptionReference) {
				return nil, rejectf("field::invalid_options_reference")
			}
			return nil, err
		}
		applied = append(applied, kept...)
		i = j
	}
	return applied, nil
}

// applyAction applies a non-batched action, it returns nil if the action is dropped.
func (a *applier) applyAction(action Action) (*Action, error) {
	switch action.Action {
	case ActionDeleteRecords:
		if err := db.NewSLShortcutJobsStore(a.tx).DeleteByRecords(a.ctx, a.table.ID, action.RecordUIDs); err != nil {
			return nil, errors.Wrap(err, "delete shortcut jobs")
		}
		records, err := db.NewSLRecordsStore(a.tx).ListByUIDs(a.ctx, a.table.ID, action.RecordUIDs)
		if err != nil {
			return nil, errors.Wrap(err, "list records")
		}
		for _, record := range records {
			a.events = append(a.events, RecordEvent{Kind: RecordDeleted, Record: record})
		}
		return &action, db.NewSLRecordsStore(a.tx).DeleteByUIDs(a.ctx, a.table.ID, action.RecordUIDs, a.origin.Writer())
	case ActionAddField:
		return a.addField(action)
	case ActionSetField:
		return a.setField(action)
	case ActionSetFieldType:
		return a.setFieldType(action)
	case ActionSetFieldShortcut:
		return a.setFieldShortcut(action)
	case ActionMoveField:
		return a.moveField(action)
	case ActionDeleteField:
		return a.deleteField(action)
	case ActionAddView:
		return a.addView(action)
	case ActionSetView:
		return a.setView(action)
	case ActionMoveView:
		return a.moveView(action)
	case ActionDeleteView:
		return a.deleteView(action)
	default:
		return nil, rejectf("collab::unsupported_action", action.Action)
	}
}

func (a *applier) addRecords(actions []Action) ([]Action, error) {
	validator := routeutil.NewRecordValidator(a.fields)
	if err := validator.LoadLinks(a.ctx, a.tx, a.table.ProjectID, lo.Map(actions, func(action Action, _ int) map[string]interface{} { return action.Values })...); err != nil {
		return nil, err
	}
	validator.AddLinks(a.table.UID, lo.Map(actions, func(action Action, _ int) string { return action.RecordUID }))
	uids := make([]string, 0, len(actions))
	dataList := make([]json.RawMessage, 0, len(actions))
	for i, action := range actions {
		if !recordUIDPattern.MatchString(action.RecordUID) {
			return nil, rejectf("collab::invalid_record_uid")
		}

		data, dropped := validator.Normalize(action.Values)
		if err := a.checkWrite(validator, action.Values, data, nil); err != nil {
			return nil, err
		}
		// The linked records may have been deleted concurrently.
		dropped = validator.DropMissingLinks(data) != nil || dropped
		referenceChanged, err := validator.NormalizeReferencedOptions(a.ctx, a.tx, data)
		if err != nil {
			return nil, err
		}
		dropped = dropped || referenceChanged

		canonicalized, err := validator.ValidateAttachments(a.ctx, a.tx, a.table.ID, data)
		if err != nil {
			if errors.Is(err, routeutil.ErrInvalidAttachment) {
				return nil, rejectf("attachment::invalid_reference")
			}
			return nil, err
		}
		actions[i].Values = data
		if dropped || canonicalized {
			a.dirty.addRecords(action.RecordUID)
		}
		a.change.AddRecord(action.RecordUID, lo.Keys(data))
		a.change.AddWritten(action.RecordUID, true, a.origin.Writer())
		jsonBytes, err := json.Marshal(data)
		if err != nil {
			return nil, errors.Wrap(err, "encode data")
		}
		uids = append(uids, action.RecordUID)
		dataList = append(dataList, jsonBytes)
	}

	records, err := db.NewSLRecordsStore(a.tx).Import(a.ctx, a.table.ID, db.ImportSLRecordsOptions{
		Data:   dataList,
		UIDs:   uids,
		Writer: a.origin.Writer(),
	})
	if err != nil {
		if errors.Is(err, db.ErrSLRecordExists) {
			return nil, rejectf("collab::record_exists")
		}
		return nil, errors.Wrap(err, "import records")
	}
	for _, record := range records {
		a.events = append(a.events, RecordEvent{Kind: RecordCreated, Record: record})
	}
	return actions, nil
}

func (a *applier) setRecords(actions []Action) ([]Action, error) {
	recordsStore := db.NewSLRecordsStore(a.tx)
	records, err := recordsStore.ListByUIDs(a.ctx, a.table.ID, lo.Uniq(lo.Map(actions, func(action Action, _ int) string { return action.RecordUID })))
	if err != nil {
		return nil, errors.Wrap(err, "list records")
	}

	dataSets := make(map[string]map[string]interface{}, len(records))
	previous := make(map[string]map[string]interface{}, len(records))
	for _, record := range records {
		data, before := map[string]interface{}{}, map[string]interface{}{}
		if err := json.Unmarshal(record.Data, &data); err != nil {
			return nil, errors.Wrapf(err, "decode record %q", record.UID)
		}
		_ = json.Unmarshal(record.Data, &before)
		dataSets[record.UID] = data
		previous[record.UID] = before
	}

	validator := routeutil.NewRecordValidator(a.fields)
	kept := make([]Action, 0, len(actions))
	for _, action := range actions {
		if field := validator.ReadOnlyField(action.Values); field != nil {
			return nil, rejectf("collab::field_read_only", field.Label)
		}
		data, ok := dataSets[action.RecordUID]
		if !ok {
			// The record has been deleted concurrently, the deletion wins.
			continue
		}
		for fieldUID, value := range action.Values {
			if value == nil {
				delete(data, fieldUID)
			} else {
				data[fieldUID] = value
			}
		}
		a.change.AddRecord(action.RecordUID, lo.Keys(action.Values))
		a.change.AddWritten(action.RecordUID, false, a.origin.Writer())
		kept = append(kept, action)
	}

	if err := validator.LoadLinks(a.ctx, a.tx, a.table.ProjectID, lo.Values(dataSets)...); err != nil {
		return nil, err
	}
	writer := a.origin.Writer()
	for _, record := range records {
		data, dropped := validator.Normalize(dataSets[record.UID])
		if err := a.checkWrite(validator, nil, data, previous[record.UID]); err != nil {
			return nil, err
		}
		dropped = validator.DropMissingLinks(data) != nil || dropped
		referenceChanged, err := validator.NormalizeReferencedOptions(a.ctx, a.tx, data)
		if err != nil {
			return nil, err
		}
		dropped = dropped || referenceChanged

		canonicalized, err := validator.ValidateAttachments(a.ctx, a.tx, a.table.ID, data)
		if err != nil {
			if errors.Is(err, routeutil.ErrInvalidAttachment) {
				return nil, rejectf("attachment::invalid_reference")
			}
			return nil, err
		}
		for i := range kept {
			if kept[i].RecordUID == record.UID {
				for uid := range kept[i].Values {
					if field := a.field(uid); field != nil && field.Type == db.AttachmentFieldType {
						kept[i].Values[uid] = data[uid]
					}
				}
			}
		}
		if dropped || canonicalized {
			a.dirty.addRecords(record.UID)
		}
		jsonBytes, err := json.Marshal(data)
		if err != nil {
			return nil, errors.Wrap(err, "encode data")
		}
		if err := recordsStore.Update(a.ctx, record.ID, jsonBytes, writer); err != nil {
			return nil, errors.Wrap(err, "update record")
		}
		updated := *record
		updated.Data, updated.UpdatedAt = datatypes.JSON(jsonBytes), time.Now()
		updated.SetUpdatedBy(writer)
		a.events = append(a.events, RecordEvent{Kind: RecordUpdated, Record: &updated, Previous: record.Data, Fields: changedKeys(record.Data, jsonBytes)})
	}
	return kept, nil
}

// checkFieldLabel checks the label is not empty, reserved, or used by other fields.
func (a *applier) checkFieldLabel(label, fieldUID string) error {
	switch {
	case label == "":
		return rejectf("collab::field_title_required")
	case label == "_uid":
		return rejectf("collab::field_uid_reserved")
	case lo.ContainsBy(a.fields, func(f *db.SLField) bool { return f.Label == label && f.UID != fieldUID }):
		return rejectf("collab::field_label_exists", label)
	default:
		return nil
	}
}

func (a *applier) addField(action Action) (*Action, error) {
	if !fieldUIDPattern.MatchString(action.FieldUID) {
		return nil, rejectf("collab::invalid_field_uid")
	}
	if action.Field == nil || action.Field.Label == nil || action.Field.Type == nil {
		return nil, rejectf("collab::field_title_type_required")
	}
	label := strings.TrimSpace(*action.Field.Label)
	if err := a.checkFieldLabel(label, action.FieldUID); err != nil {
		return nil, err
	}
	metadata := action.Field.Metadata
	if metadata == nil {
		metadata = map[string]interface{}{}
	}
	if err := db.PrepareSelectMetadata(a.ctx, a.tx, a.table.ID, action.FieldUID, db.SLFieldType(*action.Field.Type), metadata); err != nil {
		return nil, err
	}
	var relation db.RelationMetadata
	var target *db.SLTable
	if db.SLFieldType(*action.Field.Type) == db.RelationFieldType {
		var err error
		if relation, target, err = a.relationMetadata(metadata); err != nil {
			return nil, err
		}
		metadata = db.RelationMetadata{TableUID: relation.TableUID, Multiple: relation.Multiple}.Map()
	}

	var writers db.FieldWriters
	if len(action.Field.Writers) > 0 {
		var err error
		if writers, err = FieldWriters(action.Field.Writers, action.Field.Shortcut != nil); err != nil {
			return nil, err
		}
	}

	var shortcut *db.FieldShortcut
	if action.Field.Shortcut != nil {
		var err error
		shortcut, err = a.validateShortcut(&db.SLField{
			UID:      action.FieldUID,
			Label:    label,
			Type:     db.SLFieldType(*action.Field.Type),
			Metadata: datatypes.NewJSONType[db.SLFieldMetadata](metadata),
			Shortcut: action.Field.Shortcut,
		})
		if err != nil {
			return nil, err
		}
		action.Field.Shortcut = shortcut
		if !action.KeepValues {
			a.change.Shortcuts = append(a.change.Shortcuts, action.FieldUID)
		}
	}

	fieldsStore := db.NewSLFieldsStore(a.tx)
	field, err := fieldsStore.Create(a.ctx, db.CreateSLFieldOptions{
		UID:       action.FieldUID,
		SLTableID: a.table.ID,
		Label:     label,
		Type:      db.SLFieldType(*action.Field.Type),
		Metadata:  metadata,
		Position:  len(a.fields),
		Shortcut:  shortcut,
		Writers:   writers,
		Role:      action.Field.Role,
	})
	if err != nil {
		switch {
		case errors.Is(err, db.ErrUnexpectedType):
			return nil, rejectf("collab::invalid_field_type")
		case errors.Is(err, db.ErrInvalidFieldRole):
			return nil, rejectf("field::invalid_role")
		case errors.Is(err, db.ErrSLFieldExists):
			return nil, rejectf("collab::field_exists")
		default:
			return nil, errors.Wrap(err, "create field")
		}
	}
	if action.Index != nil && *action.Index < len(a.fields) {
		if err := fieldsStore.Move(a.ctx, a.table.ID, field.ID, *action.Index); err != nil {
			return nil, errors.Wrap(err, "move field")
		}
	}
	action.Field.Label = &label
	a.pending.addNewField(field.UID)
	if err := a.reloadFields(); err != nil {
		return nil, err
	}
	if relation.TwoWay {
		if err := a.addPeer(a.field(field.UID), target); err != nil {
			return nil, err
		}
	}
	return &action, nil
}

func (a *applier) setField(action Action) (*Action, error) {
	field := a.field(action.FieldUID)
	if field == nil || action.Field == nil {
		return nil, nil
	}
	fieldsStore := db.NewSLFieldsStore(a.tx)

	if action.Field.Label != nil {
		label := strings.TrimSpace(*action.Field.Label)
		if err := a.checkFieldLabel(label, field.UID); err != nil {
			return nil, err
		}
		if err := fieldsStore.SetLabel(a.ctx, field.ID, label); err != nil {
			return nil, errors.Wrap(err, "set label")
		}
		action.Field.Label = &label
	}

	if len(action.Field.Writers) > 0 {
		if err := a.setWriters(field, action.Field.Writers); err != nil {
			return nil, err
		}
		if err := a.reloadFields(); err != nil {
			return nil, err
		}
		field = a.field(field.UID)
	}

	if action.Field.Metadata != nil && field.Type == db.RelationFieldType {
		if err := a.setRelation(field, action.Field.Metadata); err != nil {
			return nil, err
		}
		action.Field.Metadata = db.RelationOf(a.field(field.UID)).Map()
		return &action, nil
	}
	if action.Field.Metadata != nil {
		if err := fieldsStore.SetMetadata(a.ctx, field.ID, action.Field.Metadata); err != nil {
			return nil, errors.Wrap(err, "set metadata")
		}
	}
	if err := a.reloadFields(); err != nil {
		return nil, err
	}

	// The values of a single member field keep only the first member.
	if action.Field.Metadata != nil && field.Type == db.MemberFieldType {
		if err := a.normalizeFieldValues(a.field(field.UID)); err != nil {
			return nil, err
		}
		a.change.Fields = append(a.change.Fields, field.UID)
	}

	// The values of the removed options are no longer valid.
	if action.Field.Metadata != nil && (field.Type == db.SingleSelectFieldType || field.Type == db.MultiSelectFieldType) {
		if err := a.normalizeFieldValues(a.field(field.UID)); err != nil {
			return nil, err
		}
		a.change.Fields = append(a.change.Fields, field.UID)
		// Category changes affect this shortcut too; color and ordering edits do not need another execution.
		oldMD, _ := field.Metadata.Data().(map[string]interface{})
		newMD, _ := a.field(field.UID).Metadata.Data().(map[string]interface{})
		if field.Shortcut != nil && field.Shortcut.AutoUpdate && (!reflect.DeepEqual(optionNames(field), optionNames(a.field(field.UID))) || !reflect.DeepEqual(oldMD["optionsReference"], newMD["optionsReference"])) {
			a.change.Shortcuts = append(a.change.Shortcuts, field.UID)
		}
	}
	return &action, nil
}

// validateShortcut returns the normalized shortcut of the field, which is not saved yet.
func (a *applier) validateShortcut(field *db.SLField) (*db.FieldShortcut, error) {
	if a.shortcuts == nil {
		return nil, rejectf("collab::shortcut_unavailable")
	}
	fields := lo.Filter(a.fields, func(f *db.SLField, _ int) bool { return f.UID != field.UID })
	return a.shortcuts.ValidateShortcut(a.ctx, append(fields, field), field)
}

func (a *applier) setFieldShortcut(action Action) (*Action, error) {
	field := a.field(action.FieldUID)
	if field == nil {
		return nil, nil
	}

	var shortcut *db.FieldShortcut
	if action.Shortcut != nil {
		if !field.WritableBy(db.WriterHuman) {
			return nil, rejectf("field::writers_with_shortcut")
		}
		draft := *field
		draft.Shortcut = action.Shortcut
		var err error
		if shortcut, err = a.validateShortcut(&draft); err != nil {
			return nil, err
		}

		// Only toggling the auto update keeps the generated values.
		sameConfig := field.Shortcut != nil && field.Shortcut.ID == shortcut.ID && reflect.DeepEqual(field.Shortcut.Inputs, shortcut.Inputs)
		if !sameConfig && !action.KeepValues {
			a.change.Shortcuts = append(a.change.Shortcuts, field.UID)
		}
	} else {
		if err := db.NewSLShortcutJobsStore(a.tx).DeleteByField(a.ctx, a.table.ID, field.UID); err != nil {
			return nil, errors.Wrap(err, "delete shortcut jobs")
		}
		a.change.RemovedShortcuts = append(a.change.RemovedShortcuts, field.UID)
	}

	if err := db.NewSLFieldsStore(a.tx).SetShortcut(a.ctx, field.ID, shortcut); err != nil {
		return nil, errors.Wrap(err, "set shortcut")
	}
	action.Shortcut = shortcut
	return &action, a.reloadFields()
}

// normalizeFieldValues drops the values of the field which no longer match the field, and reports the changed records as dirty.
// The member and relation fields allowing a single item keep the first one.
func (a *applier) normalizeFieldValues(field *db.SLField) error {
	return a.updateFieldValues(field.UID, func(record *db.SLRecord, value interface{}) (interface{}, bool) {
		if routeutil.CheckValue(field, value) {
			return value, false
		}
		if values, ok := value.([]interface{}); ok && (field.Type == db.MemberFieldType || field.Type == db.RelationFieldType) && len(values) > 1 {
			if first := values[:1]; routeutil.CheckValue(field, first) {
				return first, true
			}
		}
		if values, ok := value.([]interface{}); ok && field.Type == db.MultiSelectFieldType {
			options := routeutil.OptionUIDs(field)
			kept := lo.Filter(values, func(v interface{}, _ int) bool {
				s, ok := v.(string)
				return ok && lo.Contains(options, s)
			})
			if len(kept) > 0 {
				return kept, true
			}
		}
		return nil, true
	})
}

// updateFieldValues updates the value of the field in all the records, update returns the new value and whether it changes.
func (a *applier) updateFieldValues(fieldUID string, update func(record *db.SLRecord, value interface{}) (interface{}, bool)) error {
	recordsStore := db.NewSLRecordsStore(a.tx)
	records, err := recordsStore.ListAll(a.ctx, a.table.ID)
	if err != nil {
		return errors.Wrap(err, "list records")
	}

	for _, record := range records {
		data := map[string]interface{}{}
		if err := json.Unmarshal(record.Data, &data); err != nil {
			return errors.Wrapf(err, "decode record %q", record.UID)
		}
		value, ok := data[fieldUID]
		next, changed := update(record, value)
		if !changed {
			continue
		}
		if next == nil {
			if !ok {
				continue
			}
			delete(data, fieldUID)
		} else {
			data[fieldUID] = next
		}

		jsonBytes, err := json.Marshal(data)
		if err != nil {
			return errors.Wrap(err, "encode data")
		}
		// The values changed by the server keep the modifiers of the records.
		if err := recordsStore.Update(a.ctx, record.ID, jsonBytes, db.SLRecordWriter{}); err != nil {
			return errors.Wrap(err, "update record")
		}
		a.dirty.addRecords(record.UID)
	}
	return nil
}

func (a *applier) setFieldType(action Action) (*Action, error) {
	field := a.field(action.FieldUID)
	if field == nil || action.Field == nil || action.Field.Type == nil {
		return nil, nil
	}
	newType := db.SLFieldType(*action.Field.Type)
	if !newType.Check() {
		return nil, rejectf("collab::invalid_field_type")
	}
	if newType != field.Type {
		if err := a.checkWorkflowReference(field.UID); err != nil {
			return nil, err
		}
	}
	metadata := action.Field.Metadata
	if metadata == nil {
		metadata = map[string]interface{}{}
	}

	var relation db.RelationMetadata
	var target *db.SLTable
	if newType == db.RelationFieldType {
		if field.Type == newType {
			return &action, a.setRelation(field, metadata)
		}
		var err error
		if relation, target, err = a.relationMetadata(metadata); err != nil {
			return nil, err
		}
		metadata = db.RelationMetadata{TableUID: relation.TableUID, Multiple: relation.Multiple}.Map()
	}
	if err := a.convert(field, newType, metadata); err != nil {
		return nil, err
	}
	if field.Type == db.RelationFieldType {
		if err := a.detachPeer(field); err != nil {
			return nil, err
		}
	}
	if relation.TwoWay {
		if err := a.addPeer(a.field(field.UID), target); err != nil {
			return nil, err
		}
	}

	// The shortcut may not support the new type, it is removed then and the client sets a new one in the same changeset if needed.
	// Otherwise the converted values are regenerated in the new type.
	if converted := a.field(field.UID); converted.Shortcut != nil {
		if _, err := a.validateShortcut(converted); err != nil {
			var operationErr *OperationError
			if !errors.As(err, &operationErr) {
				return nil, err
			}
			if err := a.removeShortcut(converted); err != nil {
				return nil, err
			}
		} else {
			a.change.Shortcuts = append(a.change.Shortcuts, field.UID)
		}
	}
	return &action, nil
}

// convert changes the type of the field and converts its values.
func (a *applier) convert(field *db.SLField, newType db.SLFieldType, metadata map[string]interface{}) error {
	records, err := db.NewSLRecordsStore(a.tx).ListAll(a.ctx, a.table.ID)
	if err != nil {
		return errors.Wrap(err, "list records")
	}
	var directory *routeutil.Directory
	named := func(t db.SLFieldType) bool {
		return t == db.MemberFieldType || t == db.RelationFieldType || t.IsWriter()
	}
	if named(field.Type) || named(newType) {
		if directory, err = a.members(); err != nil {
			return err
		}
	}
	conversion, err := convertField(field, newType, metadata, records, a.boolText, directory)
	if err != nil {
		return errors.Wrap(err, "convert field")
	}

	if err := db.NewSLFieldsStore(a.tx).SetType(a.ctx, field.ID, newType, conversion.metadata); err != nil {
		return errors.Wrap(err, "set type")
	}
	if err := a.reloadFields(); err != nil {
		return err
	}
	if err := a.updateFieldValues(field.UID, func(record *db.SLRecord, _ interface{}) (interface{}, bool) {
		value, ok := conversion.values[record.UID]
		return value, ok
	}); err != nil {
		return err
	}

	// The metadata may be changed by the conversion, e.g. the options generated from the text values.
	a.dirty.Fields = true
	a.change.Fields = append(a.change.Fields, field.UID)
	return nil
}

// hasShortcuts reports whether any field of the table has a shortcut.
func (a *applier) hasShortcuts() bool {
	return lo.ContainsBy(a.fields, func(f *db.SLField) bool { return f.Shortcut != nil })
}

func (a *applier) removeShortcut(field *db.SLField) error {
	if err := db.NewSLFieldsStore(a.tx).SetShortcut(a.ctx, field.ID, nil); err != nil {
		return errors.Wrap(err, "remove shortcut")
	}
	if err := db.NewSLShortcutJobsStore(a.tx).DeleteByField(a.ctx, a.table.ID, field.UID); err != nil {
		return errors.Wrap(err, "delete shortcut jobs")
	}
	a.change.RemovedShortcuts = append(a.change.RemovedShortcuts, field.UID)
	return a.reloadFields()
}

func (a *applier) moveField(action Action) (*Action, error) {
	field := a.field(action.FieldUID)
	if field == nil || action.Index == nil {
		return nil, nil
	}
	if err := db.NewSLFieldsStore(a.tx).Move(a.ctx, a.table.ID, field.ID, *action.Index); err != nil {
		return nil, errors.Wrap(err, "move field")
	}
	return &action, a.reloadFields()
}

func (a *applier) deleteField(action Action) (*Action, error) {
	field := a.field(action.FieldUID)
	if field == nil {
		return nil, nil
	}
	if a.fields[0].UID == field.UID {
		return nil, rejectf("collab::primary_field_undeletable")
	}
	if err := a.checkWorkflowReference(field.UID); err != nil {
		return nil, err
	}
	if field.Type == db.RelationFieldType {
		if err := a.detachPeer(field); err != nil {
			return nil, err
		}
	}
	if err := db.NewSLFieldsStore(a.tx).DeleteByID(a.ctx, field.ID); err != nil {
		return nil, errors.Wrap(err, "delete field")
	}
	if err := db.NewSLRecordsStore(a.tx).RemoveFieldData(a.ctx, a.table.ID, field.UID); err != nil {
		return nil, errors.Wrap(err, "remove field data")
	}
	if err := db.NewSLShortcutJobsStore(a.tx).DeleteByField(a.ctx, a.table.ID, field.UID); err != nil {
		return nil, errors.Wrap(err, "delete shortcut jobs")
	}
	if field.Shortcut != nil {
		a.change.RemovedShortcuts = append(a.change.RemovedShortcuts, field.UID)
	}
	return &action, a.reloadFields()
}

// checkWorkflowReference rejects deleting or changing the type of a field referenced by a published workflow, renaming is not affected.
func (a *applier) checkWorkflowReference(fieldUID string) error {
	wf, err := db.NewWorkflowsStore(a.tx).FindReference(a.ctx, a.table.ProjectID, fieldUID)
	if err != nil {
		if errors.Is(err, db.ErrWorkflowNotFound) {
			return nil
		}
		return errors.Wrap(err, "find workflow reference")
	}
	return rejectf("collab::field_used_by_workflow", wf.Name)
}

func (a *applier) view(uid string) (*db.SLView, error) {
	if a.views == nil {
		if err := a.reloadViews(); err != nil {
			return nil, err
		}
	}
	view, _ := lo.Find(a.views, func(v *db.SLView) bool { return v.UID == uid })
	return view, nil
}

func (a *applier) addView(action Action) (*Action, error) {
	if !viewUIDPattern.MatchString(action.ViewUID) {
		return nil, rejectf("collab::invalid_view_uid")
	}
	if action.View == nil || action.View.Name == nil || action.View.Type == nil {
		return nil, rejectf("collab::view_name_type_required")
	}
	name := strings.TrimSpace(*action.View.Name)
	if name == "" {
		return nil, rejectf("collab::view_name_required")
	}
	config, err := json.Marshal(lo.Ternary(action.View.Config == nil, map[string]interface{}{}, action.View.Config))
	if err != nil {
		return nil, errors.Wrap(err, "encode config")
	}
	if err := a.reloadViews(); err != nil {
		return nil, err
	}

	viewsStore := db.NewSLViewsStore(a.tx)
	view, err := viewsStore.Create(a.ctx, db.CreateSLViewOptions{
		UID:       action.ViewUID,
		SLTableID: a.table.ID,
		Name:      name,
		Type:      db.SLViewType(*action.View.Type),
		Config:    config,
		Position:  len(a.views),
	})
	if err != nil {
		switch {
		case errors.Is(err, db.ErrUnexpectedSLView):
			return nil, rejectf("collab::invalid_view_type")
		case errors.Is(err, db.ErrSLViewExists):
			return nil, rejectf("collab::view_exists")
		default:
			return nil, errors.Wrap(err, "create view")
		}
	}
	if action.Index != nil && *action.Index < len(a.views) {
		if err := viewsStore.Move(a.ctx, a.table.ID, view.ID, *action.Index); err != nil {
			return nil, errors.Wrap(err, "move view")
		}
	}
	action.View.Name = &name
	return &action, a.reloadViews()
}

func (a *applier) setView(action Action) (*Action, error) {
	view, err := a.view(action.ViewUID)
	if err != nil || view == nil || action.View == nil {
		return nil, err
	}

	options := db.UpdateSLViewOptions{}
	if action.View.Name != nil {
		name := strings.TrimSpace(*action.View.Name)
		if name == "" {
			return nil, rejectf("collab::view_name_required")
		}
		action.View.Name = &name
		options.Name = &name
	}
	if action.View.Config != nil {
		options.Config, err = json.Marshal(action.View.Config)
		if err != nil {
			return nil, errors.Wrap(err, "encode config")
		}
	}
	if err := db.NewSLViewsStore(a.tx).Update(a.ctx, view.ID, options); err != nil {
		return nil, errors.Wrap(err, "update view")
	}
	return &action, nil
}

func (a *applier) moveView(action Action) (*Action, error) {
	view, err := a.view(action.ViewUID)
	if err != nil || view == nil || action.Index == nil {
		return nil, err
	}
	if err := db.NewSLViewsStore(a.tx).Move(a.ctx, a.table.ID, view.ID, *action.Index); err != nil {
		return nil, errors.Wrap(err, "move view")
	}
	return &action, a.reloadViews()
}

func (a *applier) deleteView(action Action) (*Action, error) {
	view, err := a.view(action.ViewUID)
	if err != nil || view == nil {
		return nil, err
	}
	if len(a.views) <= 1 {
		return nil, rejectf("collab::keep_one_view")
	}
	if err := db.NewSLViewsStore(a.tx).DeleteByID(a.ctx, view.ID); err != nil {
		return nil, errors.Wrap(err, "delete view")
	}
	return &action, a.reloadViews()
}
