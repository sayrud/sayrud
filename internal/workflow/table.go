package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/routeutil"
)

// tableInfo is a table and its fields cached during a run.
type tableInfo struct {
	// table holds the table metadata for this run.
	table *db.SLTable
	// fields are the field definitions used to interpret record values.
	fields []*db.SLField
	// byUID indexes those field definitions by their public identifiers.
	byUID map[string]*db.SLField
	// directory resolves task participants, member and writer fields, and linked records. It is nil when none are needed.
	directory *routeutil.Directory
}

func newTableInfo(table *db.SLTable, fields []*db.SLField) *tableInfo {
	return &tableInfo{table: table, fields: fields, byUID: lo.KeyBy(fields, func(f *db.SLField) string { return f.UID })}
}

// isTask reports whether the records are tasks, which have a stage and someone responsible.
func (info *tableInfo) isTask() bool {
	return db.SLFieldList(info.fields).ByRole(db.FieldRoleStage) != nil
}

// loadDirectory loads the members of the project if the table has tasks, or member, writer or relation fields.
func (info *tableInfo) loadDirectory(ctx context.Context, tx *gorm.DB) error {
	if info.directory != nil || !info.isTask() && !lo.ContainsBy(info.fields, func(f *db.SLField) bool {
		return f.Type == db.MemberFieldType || f.Type == db.RelationFieldType || f.Type.IsWriter()
	}) {
		return nil
	}
	directory, err := routeutil.LoadDirectory(ctx, tx, info.table.ProjectID)
	if err != nil {
		return errors.Wrap(err, "load members")
	}
	info.directory = directory
	return nil
}

// FieldValueError means a value can not be written to a field and results in a 422 response.
type FieldValueError struct {
	Field   string
	Message string
}

func (e *FieldValueError) Error() string {
	return fmt.Sprintf("field %q: %s", e.Field, e.Message)
}

// newMemberField returns a field to convert the members of a variable with, which is not in any table.
func newMemberField(label string) *db.SLField {
	return &db.SLField{Label: label, Type: db.MemberFieldType, Metadata: datatypes.NewJSONType[db.SLFieldMetadata](map[string]interface{}{"multiple": true})}
}

type selectOption struct {
	UID  string `json:"uid"`
	Name string `json:"name"`
}

func fieldOptions(field *db.SLField) []selectOption {
	metadata, _ := field.Metadata.Data().(map[string]interface{})
	raw, _ := json.Marshal(metadata["options"])
	var options []selectOption
	_ = json.Unmarshal(raw, &options)
	return options
}

// WritableField reports whether the field can be written by the workflows: formula, attachment, system and shortcut-generated fields are not writable,
// and neither are the ones restricted to other writers.
func WritableField(field *db.SLField) bool {
	return editableField(field) && field.WritableBy(db.WriterWorkflow)
}

// editableField reports whether the values of the field are given by the writers of the records.
func editableField(field *db.SLField) bool {
	return field.Type != db.FormulaFieldType && field.Type != db.AttachmentFieldType && !field.Type.IsSystem() && field.Shortcut == nil && !field.Type.IsUnknown()
}

// applyDefaults fills the unmapped fields when a workflow creates a record, including the ones restricted to other writers.
func (info *tableInfo) applyDefaults(values map[string]interface{}) {
	for _, field := range info.fields {
		if _, mapped := values[field.UID]; mapped || !editableField(field) {
			continue
		}
		if value := routeutil.DefaultValue(field, info.directory, 0); value != nil {
			values[field.UID] = value
		}
	}
}

// toCellValue converts a value to the field's stored value; single and multiple selects accept option names or UIDs,
// member fields accept the IDs or emails of the members, or the member objects of the variables, url fields accept an address, a Markdown link,
// or the object of the variables, and relation fields accept the UIDs of the records, or the records of the variables.
func toCellValue(field *db.SLField, v interface{}, directory *routeutil.Directory) (interface{}, error) {
	if v == nil {
		return nil, nil
	}
	mismatch := func(expect string) error {
		return &FieldValueError{Field: field.Label, Message: "expects " + expect}
	}
	switch field.Type {
	case db.TextFieldType, db.LongTextFieldType:
		return Text(v), nil
	case db.URLFieldType:
		value := routeutil.NormalizeURL(v)
		if value != nil && !routeutil.CheckValue(field, value) {
			return nil, mismatch("a web address")
		}
		return value, nil
	case db.NumberFieldType:
		switch t := v.(type) {
		case float64:
			return t, nil
		case string:
			if strings.TrimSpace(t) == "" {
				return nil, nil
			}
			f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				return nil, mismatch("a number")
			}
			return f, nil
		}
		return nil, mismatch("a number")
	case db.CheckboxFieldType:
		switch t := v.(type) {
		case bool:
			return t, nil
		case string:
			if t == "true" || t == "false" {
				return t == "true", nil
			}
		}
		return nil, mismatch("a boolean")
	case db.DateTimeFieldType:
		s, ok := v.(string)
		if !ok {
			return nil, mismatch("a date time")
		}
		if s == "" {
			return nil, nil
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.Format(time.RFC3339), nil
		}
		if t, err := time.Parse(time.DateOnly, s); err == nil {
			return t.Format(time.RFC3339), nil
		}
		return nil, mismatch("an RFC 3339 date time")
	case db.SingleSelectFieldType:
		s, ok := v.(string)
		if !ok {
			return nil, mismatch("an option name")
		}
		if s == "" {
			return nil, nil
		}
		uid, ok := optionUID(field, s)
		if !ok {
			return nil, &FieldValueError{Field: field.Label, Message: fmt.Sprintf("has no option %q", s)}
		}
		return uid, nil
	case db.MultiSelectFieldType:
		var names []interface{}
		switch t := v.(type) {
		case string:
			if t == "" {
				return nil, nil
			}
			names = []interface{}{t}
		case []interface{}:
			names = t
		default:
			return nil, mismatch("option names")
		}
		uids := make([]interface{}, 0, len(names))
		for _, n := range names {
			s, ok := n.(string)
			if !ok {
				return nil, mismatch("option names")
			}
			uid, ok := optionUID(field, s)
			if !ok {
				return nil, &FieldValueError{Field: field.Label, Message: fmt.Sprintf("has no option %q", s)}
			}
			uids = append(uids, uid)
		}
		return lo.Uniq(uids), nil
	case db.RelationFieldType:
		items, ok := v.([]interface{})
		if !ok {
			items = []interface{}{v}
		}
		uids := make([]interface{}, 0, len(items))
		for _, item := range items {
			if record, ok := item.(map[string]interface{}); ok {
				item = record["uid"]
			}
			uid, ok := item.(string)
			if !ok {
				return nil, mismatch("record UIDs")
			}
			if uid = strings.TrimSpace(uid); uid != "" && !lo.Contains(uids, interface{}(uid)) {
				uids = append(uids, uid)
			}
		}
		if len(uids) == 0 {
			return nil, nil
		}
		if len(uids) > 1 && !db.RelationOf(field).Multiple {
			return nil, mismatch("a single record")
		}
		return uids, nil
	case db.MemberFieldType:
		var items []interface{}
		switch t := v.(type) {
		case []interface{}:
			items = t
		case string:
			if strings.TrimSpace(t) == "" {
				return nil, nil
			}
			items = []interface{}{t}
		case float64, map[string]interface{}:
			items = []interface{}{t}
		default:
			return nil, mismatch("member IDs or emails")
		}
		ids := make([]interface{}, 0, len(items))
		for _, item := range items {
			if m, ok := item.(map[string]interface{}); ok {
				item = m["id"]
			}
			id, ok := directory.ResolveMember(item)
			if !ok {
				return nil, &FieldValueError{Field: field.Label, Message: fmt.Sprintf("has no member %q", Text(item))}
			}
			if db.MemberOf(field).BotsOnly && !directory.User(id).IsBot() {
				return nil, mismatch("a bot")
			}
			if !lo.Contains(ids, interface{}(float64(id))) {
				ids = append(ids, float64(id))
			}
		}
		if len(ids) == 0 {
			return nil, nil
		}
		if len(ids) > 1 && !db.MemberOf(field).Multiple {
			return nil, mismatch("a single member")
		}
		return ids, nil
	}
	return nil, &FieldValueError{Field: field.Label, Message: "is not writable"}
}

// userOutput returns the variable of a user: id, name, email and isBot, the name and email are empty for a deleted user.
func userOutput(directory *routeutil.Directory, id int64) map[string]interface{} {
	out := map[string]interface{}{"id": float64(id), "name": "", "email": "", "isBot": false}
	if user := directory.User(id); user != nil {
		out["name"], out["email"], out["isBot"] = user.UserName, user.Email, user.IsBot()
	}
	return out
}

// writerOutput returns the variable of the writer of a record, the user variable with workflowId; a workflow writer has id 0 and its name.
func writerOutput(directory *routeutil.Directory, writer db.SLRecordWriter) interface{} {
	if writer.IsZero() {
		return nil
	}
	if writer.WorkflowID != 0 {
		return map[string]interface{}{"id": 0.0, "name": directory.WorkflowName(writer.WorkflowID), "email": "", "isBot": false, "workflowId": float64(writer.WorkflowID)}
	}
	out := userOutput(directory, writer.UserID)
	out["workflowId"] = 0.0
	return out
}

// systemValue returns the output value of a system field of the record.
func systemValue(directory *routeutil.Directory, field *db.SLField, record *db.SLRecord) interface{} {
	switch field.Type {
	case db.CreatedAtFieldType:
		return record.CreatedAt.UTC().Format(time.RFC3339)
	case db.UpdatedAtFieldType:
		return record.UpdatedAt.UTC().Format(time.RFC3339)
	case db.CreatedByFieldType:
		return writerOutput(directory, record.CreatedBy())
	case db.UpdatedByFieldType:
		return writerOutput(directory, record.UpdatedBy())
	}
	return nil
}

func optionUID(field *db.SLField, nameOrUID string) (string, bool) {
	options := fieldOptions(field)
	for _, o := range options {
		if o.UID == nameOrUID {
			return o.UID, true
		}
	}
	for _, o := range options {
		if o.Name == nameOrUID {
			return o.UID, true
		}
	}
	return "", false
}

// displayValue converts a stored value to the output value: option UIDs become names, user IDs become the user variables, linked records get their titles,
// and links always have a title.
func displayValue(field *db.SLField, v interface{}, directory *routeutil.Directory) interface{} {
	switch field.Type {
	case db.MemberFieldType:
		ids := routeutil.MemberIDs(v)
		_ = directory.Preload(ids, nil)
		out := make([]interface{}, 0, len(ids))
		for _, id := range ids {
			out = append(out, userOutput(directory, id))
		}
		return out
	case db.RelationFieldType:
		uids, titles := routeutil.RecordUIDs(v), directory.RecordTitles(field, v)
		out := make([]interface{}, len(uids))
		for i, uid := range uids {
			out[i] = map[string]interface{}{"uid": uid, "title": titles[i]}
		}
		return out
	case db.URLFieldType:
		return map[string]interface{}{"url": routeutil.URLAddress(v), "title": routeutil.URLTitle(v)}
	case db.SingleSelectFieldType:
		s, _ := v.(string)
		for _, o := range fieldOptions(field) {
			if o.UID == s {
				return o.Name
			}
		}
		return nil
	case db.MultiSelectFieldType:
		list, _ := v.([]interface{})
		options := fieldOptions(field)
		out := make([]interface{}, 0, len(list))
		for _, item := range list {
			s, _ := item.(string)
			if o, ok := lo.Find(options, func(o selectOption) bool { return o.UID == s }); ok {
				out = append(out, o.Name)
			}
		}
		return out
	}
	return v
}

// recordOutput returns the shape of a record in variables: uid, createdAt, updatedAt, fields keyed by field UID, and the people responsible for a task.
// Formula fields are calculated in loc like the table view, and are omitted when empty or invalid, so are the unknown writers.
func recordOutput(info *tableInfo, record *db.SLRecord, loc *time.Location) map[string]interface{} {
	data := map[string]interface{}{}
	_ = json.Unmarshal(record.Data, &data)
	fields := map[string]interface{}{}
	formulas := &recordFormulas{info: info, record: record, data: data, loc: loc, stack: map[string]bool{}}
	for _, field := range info.fields {
		if field.Type.IsSystem() {
			if v := systemValue(info.directory, field, record); v != nil {
				fields[field.UID] = v
			}
			continue
		}
		if field.Type == db.FormulaFieldType {
			v, err := formulas.eval(field)
			if t, ok := v.(time.Time); ok {
				v = t.Format(time.RFC3339)
			}
			if err == nil && v != nil {
				fields[field.UID] = v
			}
			continue
		}
		if v, ok := data[field.UID]; ok {
			fields[field.UID] = displayValue(field, v, info.directory)
		}
	}
	out := map[string]interface{}{
		"uid":       record.UID,
		"createdAt": record.CreatedAt.UTC().Format(time.RFC3339),
		"updatedAt": record.UpdatedAt.UTC().Format(time.RFC3339),
		"fields":    fields,
	}
	if info.isTask() && info.directory != nil {
		out["responsible"] = lo.Map(collab.Responsible(info.directory, info.fields, record), func(id int64, _ int) interface{} { return userOutput(info.directory, id) })
	}
	return out
}

// recordFormulas calculates the formula fields of a record, matching TableContext in the frontend utils/engine.ts.
type recordFormulas struct {
	info   *tableInfo
	record *db.SLRecord
	data   map[string]interface{}
	loc    *time.Location
	stack  map[string]bool
}

// eval returns the raw formula value of the field; a non-finite number becomes nil.
func (r *recordFormulas) eval(field *db.SLField) (interface{}, error) {
	metadata, _ := field.Metadata.Data().(map[string]interface{})
	exp, _ := metadata["exp"].(string)
	if strings.TrimSpace(exp) == "" {
		return nil, nil
	}
	f, err := ParseFormula(exp)
	if err != nil {
		return nil, err
	}
	r.stack[field.UID] = true
	defer delete(r.stack, field.UID)
	v, err := f.evalRaw(r.input, r.loc)
	if err != nil {
		return nil, err
	}
	if n, ok := v.(float64); ok && (math.IsNaN(n) || math.IsInf(n, 0)) {
		return nil, nil
	}
	return v, nil
}

// linkedCount is the path after a relation field which references the number of the linked records.
const linkedCount = "count"

// input converts the value of a referenced field to a formula value: options, members, attachments and linked records become names joined by commas,
// writers become the names of the users or workflows, links become their addresses, and a missing field or a circular reference is an error.
// The path after a relation field references the number of the linked records, or a field of the first one.
func (r *recordFormulas) input(name string) (interface{}, error) {
	uid, path, hasPath := strings.Cut(name, ".")
	field, ok := r.info.byUID[uid]
	if !ok {
		return nil, formulaErrorf("field %q not found", uid)
	}
	if hasPath {
		return r.linkedInput(field, path)
	}
	if field.Type == db.FormulaFieldType {
		if r.stack[uid] {
			return nil, formulaErrorf("circular reference")
		}
		return r.eval(field)
	}
	switch field.Type {
	case db.CreatedAtFieldType:
		return r.record.CreatedAt, nil
	case db.UpdatedAtFieldType:
		return r.record.UpdatedAt, nil
	case db.CreatedByFieldType, db.UpdatedByFieldType:
		writer := lo.Ternary(field.Type == db.CreatedByFieldType, r.record.CreatedBy(), r.record.UpdatedBy())
		if name := r.info.directory.WriterName(writer); name != "" {
			return name, nil
		}
		return nil, nil
	}
	v := r.data[uid]
	if list, ok := v.([]interface{}); v == nil || v == "" || (ok && len(list) == 0) {
		if field.Type == db.CheckboxFieldType {
			return false, nil
		}
		return nil, nil
	}
	switch field.Type {
	case db.NumberFieldType:
		if n, ok := jsNumber(v); ok {
			return n, nil
		}
		return math.NaN(), nil
	case db.CheckboxFieldType:
		return jsTruthy(v), nil
	case db.DateTimeFieldType:
		if s, ok := v.(string); ok {
			if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
				return t, nil
			}
		}
		return Text(v), nil
	case db.SingleSelectFieldType, db.MultiSelectFieldType:
		s, _ := fromScope(displayValue(field, v, r.info.directory)).(string)
		return s, nil
	case db.URLFieldType:
		return routeutil.URLAddress(v), nil
	case db.RelationFieldType:
		return strings.Join(r.info.directory.RecordTitles(field, v), ", "), nil
	case db.MemberFieldType:
		if names := r.info.directory.MemberNames(v); names != "" {
			return names, nil
		}
		return nil, nil
	case db.AttachmentFieldType:
		list, _ := v.([]interface{})
		names := make([]string, 0, len(list))
		for _, item := range list {
			file, _ := item.(map[string]interface{})
			if name, _ := file["name"].(string); name != "" {
				names = append(names, name)
			}
		}
		return strings.Join(names, ", "), nil
	}
	return Text(v), nil
}

// linkedInput returns the number of the records linked by the relation field, or the value of a field of the first one, nil if there is none.
func (r *recordFormulas) linkedInput(field *db.SLField, path string) (interface{}, error) {
	if field.Type != db.RelationFieldType {
		return nil, formulaErrorf("field %q has no linked records", field.UID)
	}
	value := r.data[field.UID]
	if path == linkedCount {
		return float64(len(routeutil.RecordUIDs(value))), nil
	}
	record, fields := r.info.directory.FirstLinked(field, value)
	if record == nil {
		return nil, nil
	}
	info := newTableInfo(nil, fields)
	info.directory = r.info.directory
	target, ok := info.byUID[path]
	if !ok {
		return nil, formulaErrorf("linked field %q not found", path)
	}
	// The fields depending on other fields or records may lead back here.
	if target.Type == db.FormulaFieldType || target.Type == db.RelationFieldType {
		return nil, formulaErrorf("linked field %q can not be referenced", path)
	}
	data := map[string]interface{}{}
	_ = json.Unmarshal(record.Data, &data)
	linked := &recordFormulas{info: info, record: record, data: data, loc: r.loc, stack: map[string]bool{}}
	return linked.input(path)
}

// refreshLinks reads the records linked by the records in batch before they are output, instead of the ones read before the earlier steps wrote them.
func (info *tableInfo) refreshLinks(records ...*db.SLRecord) {
	relations := lo.Filter(info.fields, func(f *db.SLField, _ int) bool { return f.Type == db.RelationFieldType })
	if len(relations) == 0 {
		return
	}
	info.directory.ForgetRecords()
	values := map[*db.SLField][]json.RawMessage{}
	for _, record := range records {
		data := map[string]json.RawMessage{}
		_ = json.Unmarshal(record.Data, &data)
		for _, field := range relations {
			values[field] = append(values[field], data[field.UID])
		}
	}
	// The records failed to read are titled by their UIDs.
	_ = info.directory.PreloadLinks(values)
}

// Default and maximum number of records returned by a query.
const (
	DefaultQueryLimit = 20
	MaxQueryLimit     = 100
)

// buildFilters converts parameterized conditions to storage filters; conditions whose value is nil are ignored.
func buildFilters(info *tableInfo, scope Scope, filters []Filter) ([]db.QuerySLRecordsFilter, error) {
	out := make([]db.QuerySLRecordsFilter, 0, len(filters))
	for i := range filters {
		f := &filters[i]
		field, ok := info.byUID[f.FieldUID]
		if !ok {
			return nil, errors.Wrapf(db.ErrSLFieldNotFound, "field %q", f.FieldUID)
		}
		if f.Op == "empty" || f.Op == "not_empty" {
			out = append(out, db.QuerySLRecordsFilter{FieldUID: field.UID, Operation: db.FilterOperation(f.Op)})
			continue
		}
		v, err := scope.Resolve(f.Value)
		if err != nil {
			return nil, err
		}
		if v == nil {
			continue
		}
		value, err := filterValue(field, f.Op, v, info.directory)
		if err != nil {
			return nil, err
		}
		out = append(out, db.QuerySLRecordsFilter{FieldUID: field.UID, Operation: db.FilterOperation(f.Op), Value: value})
	}
	return out, nil
}

func filterValue(field *db.SLField, op string, v interface{}, directory *routeutil.Directory) (string, error) {
	scalar := func(item interface{}) (interface{}, error) {
		switch field.Type {
		case db.MemberFieldType, db.CreatedByFieldType, db.UpdatedByFieldType:
			return userFilterValue(field, item, directory)
		case db.CreatedAtFieldType, db.UpdatedAtFieldType:
			return toCellValue(&db.SLField{Label: field.Label, Type: db.DateTimeFieldType}, item, directory)
		case db.SingleSelectFieldType, db.MultiSelectFieldType:
			s := Text(item)
			if uid, ok := optionUID(field, s); ok {
				return uid, nil
			}
			return s, nil
		case db.NumberFieldType, db.CheckboxFieldType, db.DateTimeFieldType:
			return toCellValue(field, item, directory)
		case db.URLFieldType:
			// The links are compared by their addresses.
			if address := routeutil.URLAddress(item); address != "" {
				return address, nil
			}
		case db.RelationFieldType:
			// The record of a variable stands for its UID.
			if record, ok := item.(map[string]interface{}); ok {
				return Text(record["uid"]), nil
			}
		}
		return Text(item), nil
	}
	if op == "in" || op == "nin" {
		list, ok := v.([]interface{})
		if !ok {
			list = []interface{}{v}
		}
		items := make([]interface{}, 0, len(list))
		for _, item := range list {
			s, err := scalar(item)
			if err != nil {
				return "", err
			}
			items = append(items, s)
		}
		raw, _ := json.Marshal(items)
		return string(raw), nil
	}
	s, err := scalar(v)
	if err != nil {
		return "", err
	}
	return Text(s), nil
}

// userFilterValue converts a condition value of the member and writer fields to the user ID: IDs and the member objects are kept, emails are matched with the members,
// and db.MeFilterValue is kept for the querying user.
func userFilterValue(field *db.SLField, item interface{}, directory *routeutil.Directory) (interface{}, error) {
	if m, ok := item.(map[string]interface{}); ok {
		item = m["id"]
	}
	switch t := item.(type) {
	case float64:
		if t >= 1 && t == math.Trunc(t) {
			return strconv.FormatInt(int64(t), 10), nil
		}
	case string:
		s := strings.TrimSpace(t)
		if s == db.MeFilterValue {
			return s, nil
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
			return s, nil
		}
		if id, ok := directory.ResolveMember(s); ok {
			return strconv.FormatInt(id, 10), nil
		}
	}
	return nil, &FieldValueError{Field: field.Label, Message: fmt.Sprintf("has no member %q", Text(item))}
}
