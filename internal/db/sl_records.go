package db

import (
	"context"
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"github.com/thanhpk/randstr"
	escape "github.com/tj/go-pg-escape"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wuhan005/sayrud/internal/dbutil"
)

var _ SLRecordsStore = (*slRecords)(nil)

// SLRecords is the default instance of the SLRecordsStore.
var SLRecords SLRecordsStore

// SLRecordsStore is the persistent interface for the records of schemaless tables.
type SLRecordsStore interface {
	// GetByID returns the record with the given ID.
	// It returns ErrSLRecordNotFound if the record does not exist.
	GetByID(ctx context.Context, slRecordID int64) (*SLRecord, error)
	// GetByUID returns the record of the table with the given UID, which another table may have as well.
	// It returns ErrSLRecordNotFound if the record does not exist.
	GetByUID(ctx context.Context, slTableID int64, slRecordUID string) (*SLRecord, error)
	// GetDeletedByUID returns the record of the table with the given UID as it was when last deleted.
	// It returns ErrSLRecordNotFound if no such record has been deleted.
	GetDeletedByUID(ctx context.Context, slTableID int64, slRecordUID string) (*SLRecord, error)
	// ListByUIDs returns the records of the table with the given UIDs in creation order, the missing ones are skipped.
	ListByUIDs(ctx context.Context, slTableID int64, uids []string) ([]*SLRecord, error)
	// ListLinking returns the records of the table whose value of the relation field has any of the record UIDs, in creation order.
	ListLinking(ctx context.Context, slTableID int64, fieldUID string, recordUIDs []string) ([]*SLRecord, error)
	// ListAll returns all the records of the table in creation order.
	ListAll(ctx context.Context, slTableID int64) ([]*SLRecord, error)
	// HasAttachment checks live attachment fields and records for a file reference.
	HasAttachment(ctx context.Context, slTableID int64, fileUID string) (bool, error)
	// ListUIDs returns the UIDs of the records in creation order, only the ones without the value of the field if emptyFieldUID is not empty.
	ListUIDs(ctx context.Context, slTableID int64, emptyFieldUID string) ([]string, error)
	// Query returns the paginated records matching the filter, group and order options, along with the filtered total count.
	// It returns ErrSLFieldNotFound if any referenced field does not exist, ErrSLFieldNotQueryable if any referenced field is a formula,
	// and ErrUnsupportedFilterOperation, ErrInvalidFilterValue or ErrInvalidSortOrder if the options are invalid.
	Query(ctx context.Context, slTableID int64, options QuerySLRecordsOptions) ([]*SLRecord, int64, error)
	// MatchData checks whether the record values in data match the filters with the same semantics as Query and returns the matching keys; all filters must match if matchAny is false.
	// data may be keyed by any identifier, e.g. the record UID. The system fields are not in data, they return ErrSLFieldNotQueryable.
	MatchData(ctx context.Context, slTableID int64, filters []QuerySLRecordsFilter, matchAny bool, data map[string]json.RawMessage) ([]string, error)
	// The writes below record the history of the records in sl_record_changes with the same connection, except the writes with a zero writer, i.e. the server's own writes.

	// Import creates the records in batch and returns them in the same order as the options, each record has a single created change.
	// It returns ErrSLRecordExists if any UID has been used in the table.
	Import(ctx context.Context, slTableID int64, options ImportSLRecordsOptions) ([]*SLRecord, error)
	// Create creates a record in the table with the data keyed by field UID, the writer is both its creator and modifier.
	Create(ctx context.Context, slTableID int64, jsonBytes json.RawMessage, writer SLRecordWriter) (*SLRecord, error)
	// Update replaces the data of the record with the given ID and records a change for each changed field, a zero writer keeps the previous modifier.
	Update(ctx context.Context, slRecordID int64, jsonBytes json.RawMessage, writer SLRecordWriter) error
	// CountByTableID returns the number of records in the table.
	CountByTableID(ctx context.Context, slTableID int64) (int64, error)
	// Count returns the number of records in the projects that are not deleted.
	Count(ctx context.Context) (int64, error)
	// DeleteByID deletes the record with the given ID and its comments.
	DeleteByID(ctx context.Context, slRecordID int64, writer SLRecordWriter) error
	// DeleteByUIDs deletes the records of the table with the given UIDs and their comments, the missing ones are skipped.
	DeleteByUIDs(ctx context.Context, slTableID int64, uids []string, writer SLRecordWriter) error
	// RemoveFieldData removes the value of the field from all the records of the table.
	RemoveFieldData(ctx context.Context, slTableID int64, fieldUID string) error
	// WriterUserIDs returns the users among userIDs who created, last wrote, changed or commented on any record of the project, e.g. the admins editing it without being members.
	WriterUserIDs(ctx context.Context, projectID int64, userIDs []int64) ([]int64, error)
	// ReferencedMemberIDs returns only the requested users and workflows referenced by live member cells or writers of the table.
	ReferencedMemberIDs(ctx context.Context, slTableID int64, userIDs, workflowIDs []int64) ([]int64, []int64, error)
	// ListMarked returns the UIDs, the comment counts, the pending questions and the requests of the live records of the table with any of them.
	ListMarked(ctx context.Context, slTableID int64) ([]*SLRecord, error)
	// Lock locks the live record until the transaction ends and returns it. The comments of a record are written one after another by locking it.
	// It returns ErrSLRecordNotFound if the record has been deleted.
	Lock(ctx context.Context, slRecordID int64) (*SLRecord, error)
	// SetAttention sets the pending question of the record, nil if it has none.
	SetAttention(ctx context.Context, slRecordID int64, attention *RecordAttention) error
	// SetRequest sets the request of the record, nil if it is answered.
	SetRequest(ctx context.Context, slRecordID int64, request *RecordRequest) error
}

func NewSLRecordsStore(db *gorm.DB) SLRecordsStore {
	return &slRecords{db}
}

func (db *slRecords) HasAttachment(ctx context.Context, slTableID int64, fileUID string) (bool, error) {
	var found bool
	err := db.WithContext(ctx).Raw(`SELECT EXISTS (
		SELECT 1 FROM sl_records r JOIN sl_fields f ON f.sl_table_id = r.sl_table_id
		WHERE r.sl_table_id = ? AND r.deleted_at IS NULL AND f.deleted_at IS NULL
		AND f.type = 'attachment'
		AND r.data @> jsonb_build_object(f.uid, jsonb_build_array(jsonb_build_object('uid', CAST(? AS text))))
	)`, slTableID, fileUID).Scan(&found).Error

	return found, err
}

// SLRecord represents the table records in schemaless tables.
type SLRecord struct {
	// Model contains the primary key and the creation, update and deletion times.
	dbutil.Model

	// SLTableID is the ID of the table the record belongs to.
	SLTableID int64 `gorm:"index;uniqueIndex:idx_sl_table_id_uid, where:deleted_at IS NULL"`
	// UID is the public identifier of the record unique in the table, e.g. "rec" followed by 11 random characters.
	UID string `gorm:"uniqueIndex:idx_sl_table_id_uid, where:deleted_at IS NULL"`
	// Data is the sparse cell values keyed by field UID, the empty values are omitted.
	Data datatypes.JSON `gorm:"type:jsonb"`

	// CreatedByID is the user who created the record, 0 if it was created by a workflow or the writer is unknown.
	CreatedByID int64 `gorm:"not null;default:0"`
	// CreatedByWorkflowID is the workflow which created the record, 0 if it was not created by a workflow.
	CreatedByWorkflowID int64 `gorm:"not null;default:0"`
	// UpdatedByID is the user who last wrote the record, 0 if it was written by a workflow or the writer is unknown.
	UpdatedByID int64 `gorm:"not null;default:0"`
	// UpdatedByWorkflowID is the workflow which last wrote the record, 0 if it was not written by a workflow.
	UpdatedByWorkflowID int64 `gorm:"not null;default:0"`
	// CommentCount is the number of the live comments, maintained with the comments.
	CommentCount int64 `gorm:"not null;default:0"`
	// Attention is the pending question of the record, NULL if there is none. It is maintained with the comments.
	Attention *RecordAttention `gorm:"type:jsonb;serializer:json"`
	// Request is what a person has asked the writer of a field for, NULL if there is nothing or it has been answered.
	Request *RecordRequest `gorm:"type:jsonb;serializer:json"`
}

// SLRecordWriter is the user or the workflow writing a record, at most one of them is set; the zero value means unknown,
// e.g. the server writing back the generated values or converting a field.
type SLRecordWriter struct {
	UserID     int64 `json:"userId,omitempty"`
	WorkflowID int64 `json:"workflowId,omitempty"`
} // @name RecordWriter

// NewSLRecordWriter returns the writer of the user or the workflow, at most one of them is non-zero.
func NewSLRecordWriter(userID, workflowID int64) SLRecordWriter {
	return SLRecordWriter{
		UserID:     userID,
		WorkflowID: workflowID,
	}
}

// IsZero reports whether the writer is unknown.
func (w SLRecordWriter) IsZero() bool {
	return w.UserID == 0 && w.WorkflowID == 0
}

// CreatedBy returns the creator of the record.
func (slRecord *SLRecord) CreatedBy() SLRecordWriter {
	return SLRecordWriter{UserID: slRecord.CreatedByID, WorkflowID: slRecord.CreatedByWorkflowID}
}

// UpdatedBy returns the last writer of the record.
func (slRecord *SLRecord) UpdatedBy() SLRecordWriter {
	return SLRecordWriter{UserID: slRecord.UpdatedByID, WorkflowID: slRecord.UpdatedByWorkflowID}
}

// SetUpdatedBy sets the last writer of the record in memory, a zero writer keeps the previous one as Update does.
func (slRecord *SLRecord) SetUpdatedBy(writer SLRecordWriter) {
	if !writer.IsZero() {
		slRecord.UpdatedByID, slRecord.UpdatedByWorkflowID = writer.UserID, writer.WorkflowID
	}
}

func (slRecord *SLRecord) BeforeCreate(_ *gorm.DB) error {
	if slRecord.UID == "" {
		slRecord.UID = "rec" + randstr.String(11)
	}
	return nil
}

type slRecords struct {
	// DB is the database connection the store operates on.
	*gorm.DB
}

func (db *slRecords) GetByID(ctx context.Context, slRecordID int64) (*SLRecord, error) {
	return db.getBy(ctx, "id = ?", slRecordID)
}

func (db *slRecords) GetByUID(ctx context.Context, slTableID int64, slRecordUID string) (*SLRecord, error) {
	return db.getBy(ctx, "sl_table_id = ? AND uid = ?", slTableID, slRecordUID)
}

func (db *slRecords) GetDeletedByUID(ctx context.Context, slTableID int64, slRecordUID string) (*SLRecord, error) {
	var slRecord SLRecord
	if err := db.WithContext(ctx).Unscoped().Where("sl_table_id = ? AND uid = ? AND deleted_at IS NOT NULL", slTableID, slRecordUID).
		Order("deleted_at DESC, id DESC").First(&slRecord).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSLRecordNotFound
		}
		return nil, errors.Wrap(err, "get")
	}
	return &slRecord, nil
}

// FilterOperation is the comparison operation of a record filter.
type FilterOperation string

const (
	FilterOperationEqual              FilterOperation = "eq"
	FilterOperationNotEqual           FilterOperation = "neq"
	FilterOperationGreaterThan        FilterOperation = "gt"
	FilterOperationLessThan           FilterOperation = "lt"
	FilterOperationGreaterThanOrEqual FilterOperation = "gte"
	FilterOperationLessThanOrEqual    FilterOperation = "lte"
	FilterOperationIn                 FilterOperation = "in"
	FilterOperationNotIn              FilterOperation = "nin"
	FilterOperationLike               FilterOperation = "like"
	FilterOperationEmpty              FilterOperation = "empty"
	FilterOperationNotEmpty           FilterOperation = "not_empty"
)

// QuerySLRecordsFilter is a condition on a field value.
type QuerySLRecordsFilter struct {
	// FieldUID is the UID of the field to compare.
	FieldUID string
	// Operation is the comparison operation.
	Operation FilterOperation
	// Value is a JSON array (e.g. `["a","b"]`, `[1,2]`) for in / nin, and a single value for other operations.
	Value string
	// Or are the alternatives, the condition is met if it or any of them is.
	Or []QuerySLRecordsFilter
}

// all returns the condition and its alternatives.
func (f QuerySLRecordsFilter) all() []QuerySLRecordsFilter {
	return append([]QuerySLRecordsFilter{f}, lo.FlatMap(f.Or, func(or QuerySLRecordsFilter, _ int) []QuerySLRecordsFilter { return or.all() })...)
}

// QuerySLRecordsSort sorts the records by a field value.
type QuerySLRecordsSort struct {
	// FieldUID is the UID of the field to sort by.
	FieldUID string
	// Order is "asc" or "desc", empty is treated as "asc".
	Order string
}

// QuerySLRecordsGroup groups the records by a field value.
type QuerySLRecordsGroup struct {
	// FieldUID is the UID of the field to group by.
	FieldUID string
}

// QuerySLRecordsOptions are the options of querying the records.
type QuerySLRecordsOptions struct {
	// Filter are the conditions the records must all match, or match any of them if MatchAny is true.
	Filter []QuerySLRecordsFilter
	// MatchAny combines the filters with OR instead of the default AND.
	MatchAny bool
	// Order are the sort keys applied in order, the newest records come first for ties.
	Order []QuerySLRecordsSort
	// Group sorts records by the field values before Order, so records in the same group are adjacent.
	Group []QuerySLRecordsGroup
	// Limit is the maximum number of records, it defaults to dbutil.DefaultPageSize if not positive.
	Limit int
	// Offset is the number of records to skip.
	Offset int
	// CurrentUserID replaces the MeFilterValue in the filters of the member and writer fields, which matches nobody if it is 0.
	CurrentUserID int64
}

// MeFilterValue stands for the user querying the records in the filters of the member and writer fields.
const MeFilterValue = "@me"

var (
	ErrSLFieldNotQueryable        = errors.New("sl_field is not queryable")
	ErrUnsupportedFilterOperation = errors.New("unsupported filter operation")
	ErrInvalidFilterValue         = errors.New("invalid filter value")
	ErrInvalidSortOrder           = errors.New("invalid sort order")
)

// Query returns the paginated records matching the filter, group and order options, along with the filtered total count.
// It returns ErrSLFieldNotFound if any referenced field does not exist.
func (db *slRecords) Query(ctx context.Context, slTableID int64, options QuerySLRecordsOptions) ([]*SLRecord, int64, error) {
	fields, err := db.getQueryFields(ctx, slTableID, options)
	if err != nil {
		return nil, 0, err
	}

	orders := make([]string, 0, len(options.Group)+len(options.Order)+1)
	for _, group := range options.Group {
		orders = append(orders, slRecordSortExpr(fields[group.FieldUID])+" ASC NULLS LAST")
	}
	for _, sort := range options.Order {
		direction, err := parseSLRecordSortOrder(sort.Order)
		if err != nil {
			return nil, 0, err
		}
		orders = append(orders, slRecordSortExpr(fields[sort.FieldUID])+" "+direction+" NULLS LAST")
	}
	orders = append(orders, "id DESC")

	q := db.WithContext(ctx).Model(&SLRecord{}).Where("sl_table_id = ?", slTableID)
	conditions := make([]string, 0, len(options.Filter))
	var args []interface{}
	for _, filter := range options.Filter {
		alternatives := make([]string, 0, 1+len(filter.Or))
		for _, f := range filter.all() {
			condition, conditionArgs, err := buildSLRecordFilter(fields[f.FieldUID], f, options.CurrentUserID)
			if err != nil {
				return nil, 0, err
			}
			alternatives = append(alternatives, "("+condition+")")
			args = append(args, conditionArgs...)
		}
		conditions = append(conditions, "("+strings.Join(alternatives, " OR ")+")")
	}
	if len(conditions) > 0 {
		joiner := " AND "
		if options.MatchAny {
			joiner = " OR "
		}
		q = q.Where("("+strings.Join(conditions, joiner)+")", args...)
	}

	var count int64
	if err := q.Count(&count).Error; err != nil {
		return nil, 0, errors.Wrap(err, "count")
	}

	limit, offset := options.Limit, options.Offset
	if limit <= 0 {
		limit = dbutil.DefaultPageSize
	}
	if offset < 0 {
		offset = 0
	}

	var records []*SLRecord
	if err := q.Order(strings.Join(orders, ", ")).Limit(limit).Offset(offset).Find(&records).Error; err != nil {
		return nil, 0, errors.Wrap(err, "find")
	}
	return records, count, nil
}

func (db *slRecords) MatchData(ctx context.Context, slTableID int64, filters []QuerySLRecordsFilter, matchAny bool, data map[string]json.RawMessage) ([]string, error) {
	if len(data) == 0 {
		return []string{}, nil
	}
	if len(filters) == 0 {
		return lo.Keys(data), nil
	}
	fields, err := db.getQueryFields(ctx, slTableID, QuerySLRecordsOptions{Filter: filters})
	if err != nil {
		return nil, err
	}
	conditions := make([]string, 0, len(filters))
	var args []interface{}
	for _, filter := range filters {
		// Only the data is matched, the system values live in the columns of the records.
		if field := fields[filter.FieldUID]; field.Type.IsSystem() {
			return nil, errors.Wrapf(ErrSLFieldNotQueryable, "field %q", field.UID)
		}
		condition, conditionArgs, err := buildSLRecordFilter(fields[filter.FieldUID], filter, 0)
		if err != nil {
			return nil, err
		}
		conditions = append(conditions, "("+condition+")")
		args = append(args, conditionArgs...)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, errors.Wrap(err, "encode data")
	}
	joiner := " AND "
	if matchAny {
		joiner = " OR "
	}
	keys := []string{}
	// The filter conditions reference the data column, which jsonb_each provides for each record.
	if err := db.WithContext(ctx).Table("jsonb_each(?::jsonb) AS t(key, data)", string(raw)).
		Where(strings.Join(conditions, joiner), args...).Pluck("key", &keys).Error; err != nil {
		return nil, errors.Wrap(err, "match")
	}
	return keys, nil
}

var slFieldUIDPattern = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// getQueryFields returns the fields referenced by the query options, keyed by UID.
func (db *slRecords) getQueryFields(ctx context.Context, slTableID int64, options QuerySLRecordsOptions) (map[string]*SLField, error) {
	uids := make([]string, 0, len(options.Filter)+len(options.Order)+len(options.Group))
	for _, filter := range options.Filter {
		uids = append(uids, lo.Map(filter.all(), func(f QuerySLRecordsFilter, _ int) string { return f.FieldUID })...)
	}
	for _, sort := range options.Order {
		uids = append(uids, sort.FieldUID)
	}
	for _, group := range options.Group {
		uids = append(uids, group.FieldUID)
	}
	uids = lo.Uniq(uids)
	if len(uids) == 0 {
		return map[string]*SLField{}, nil
	}
	// UIDs are embedded into the SQL text as literals, restrict the charset to rule out quotes, gorm placeholder `?`, etc.
	for _, uid := range uids {
		if !slFieldUIDPattern.MatchString(uid) {
			return nil, errors.Wrapf(ErrSLFieldNotFound, "field %q", uid)
		}
	}

	var slFields []*SLField
	if err := db.WithContext(ctx).Model(&SLField{}).Where("sl_table_id = ? AND uid IN ?", slTableID, uids).Find(&slFields).Error; err != nil {
		return nil, errors.Wrap(err, "find fields")
	}

	fields := lo.KeyBy(slFields, func(field *SLField) string { return field.UID })
	for _, uid := range uids {
		field, ok := fields[uid]
		if !ok {
			return nil, errors.Wrapf(ErrSLFieldNotFound, "field %q", uid)
		}
		// Formula field values are not stored in data, so they cannot be queried directly.
		if field.Type == FormulaFieldType {
			return nil, errors.Wrapf(ErrSLFieldNotQueryable, "field %q", uid)
		}
	}
	return fields, nil
}

// slRecordFieldExpr returns the SQL expression of the field value, cast by the field type.
// Values with a mismatched JSON type are treated as NULL, so stale data won't break the cast.
func slRecordFieldExpr(field *SLField) string {
	// Do not use escape.Escape with multiple placeholders: it replaces sequentially on the whole string,
	// so a `%L` inside a previous argument would be replaced by the next one and break the quoting.
	key := escape.Literal(field.UID)
	switch field.Type {
	case NumberFieldType:
		return "(CASE WHEN jsonb_typeof(data -> " + key + ") = 'number' THEN (data ->> " + key + ")::NUMERIC END)"
	case CheckboxFieldType:
		// Unchecked records may not have the key, treat them as FALSE.
		return "COALESCE(CASE WHEN jsonb_typeof(data -> " + key + ") = 'boolean' THEN (data ->> " + key + ")::BOOLEAN END, FALSE)"
	case DateTimeFieldType:
		return "(CASE WHEN jsonb_typeof(data -> " + key + ") = 'string' THEN (data ->> " + key + ")::TIMESTAMPTZ END)"
	case MultiSelectFieldType, RelationFieldType:
		return "(data -> " + key + ")"
	case MemberFieldType:
		return "(CASE WHEN jsonb_typeof(data -> " + key + ") = 'array' THEN data -> " + key + " END)"
	case URLFieldType:
		return "(data -> " + key + " ->> 'url')"
	case CreatedAtFieldType:
		return "created_at"
	case UpdatedAtFieldType:
		return "updated_at"
	case CreatedByFieldType:
		return "created_by_id"
	case UpdatedByFieldType:
		return "updated_by_id"
	default:
		return "(data ->> " + key + ")"
	}
}

// slRecordSortExpr returns the SQL expression sorting by the field: members by the first user ID, writers by the user ID and links by the title or the address;
// relations by the first record UID, which only keeps the records of a group adjacent. Empty values are NULL.
func slRecordSortExpr(field *SLField) string {
	switch field.Type {
	case MemberFieldType:
		key := escape.Literal(field.UID)
		return "(CASE WHEN jsonb_typeof(data -> " + key + " -> 0) = 'number' THEN (data -> " + key + " ->> 0)::NUMERIC END)"
	case RelationFieldType:
		return "(" + slRecordFieldExpr(field) + " ->> 0)"
	case URLFieldType:
		return "COALESCE(data -> " + escape.Literal(field.UID) + " ->> 'title', " + slRecordFieldExpr(field) + ")"
	case CreatedByFieldType, UpdatedByFieldType:
		return "NULLIF(" + slRecordFieldExpr(field) + ", 0)"
	default:
		return slRecordFieldExpr(field)
	}
}

var slRecordLikeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func buildSLRecordFilter(field *SLField, filter QuerySLRecordsFilter, currentUserID int64) (string, []interface{}, error) {
	expr := slRecordFieldExpr(field)
	if filter.Operation == FilterOperationEmpty || filter.Operation == FilterOperationNotEmpty {
		condition := "(data -> ? IS NULL OR data -> ? IN ('null'::jsonb, '\"\"'::jsonb, '[]'::jsonb))"
		switch field.Type {
		case CheckboxFieldType:
			condition = "NOT " + expr
			if filter.Operation == FilterOperationNotEmpty {
				condition = expr
			}
			return condition, nil, nil
		case CreatedAtFieldType, UpdatedAtFieldType:
			return lo.Ternary(filter.Operation == FilterOperationEmpty, "FALSE", "TRUE"), nil, nil
		case CreatedByFieldType, UpdatedByFieldType:
			// The records written by workflows have no user but are not empty.
			condition = "(" + expr + " = 0 AND " + strings.TrimSuffix(expr, "_id") + "_workflow_id = 0)"
			if filter.Operation == FilterOperationNotEmpty {
				condition = "NOT " + condition
			}
			return condition, nil, nil
		}
		if filter.Operation == FilterOperationNotEmpty {
			condition = "NOT " + condition
		}
		return condition, []interface{}{field.UID, field.UID}, nil
	}

	unsupported := errors.Wrapf(ErrUnsupportedFilterOperation, "field %q (%s) operation %q", field.UID, field.Type, filter.Operation)

	if field.Type == MemberFieldType || field.Type.IsWriter() {
		return buildSLRecordUserFilter(field, filter, currentUserID, unsupported)
	}
	// The creation and update times are compared as dates.
	if field.Type == CreatedAtFieldType || field.Type == UpdatedAtFieldType {
		field = &SLField{UID: field.UID, Type: DateTimeFieldType}
		if filter.Operation == FilterOperationIn || filter.Operation == FilterOperationNotIn {
			values, err := parseSLRecordFilterValues(field.Type, filter.Value)
			if err != nil {
				return "", nil, err
			}
			if filter.Operation == FilterOperationIn {
				return expr + " IN ?", []interface{}{values}, nil
			}
			return expr + " NOT IN ?", []interface{}{values}, nil
		}
		if filter.Operation == FilterOperationLike {
			return "", nil, unsupported
		}
		value, err := parseSLRecordFilterValue(field.Type, filter.Value)
		if err != nil {
			return "", nil, err
		}
		operator, ok := map[FilterOperation]string{
			FilterOperationEqual:              "=",
			FilterOperationNotEqual:           "<>",
			FilterOperationGreaterThan:        ">",
			FilterOperationLessThan:           "<",
			FilterOperationGreaterThanOrEqual: ">=",
			FilterOperationLessThanOrEqual:    "<=",
		}[filter.Operation]
		if !ok {
			return "", nil, unsupported
		}
		return expr + " " + operator + " ?", []interface{}{value}, nil
	}

	// Multi-select and relation values are arrays of option and record UIDs, matched with "contains" semantics.
	if field.Type == MultiSelectFieldType || field.Type == RelationFieldType {
		switch filter.Operation {
		case FilterOperationEqual:
			return "COALESCE(jsonb_exists(" + expr + ", ?), FALSE)", []interface{}{filter.Value}, nil
		case FilterOperationNotEqual:
			return "NOT COALESCE(jsonb_exists(" + expr + ", ?), FALSE)", []interface{}{filter.Value}, nil
		case FilterOperationIn, FilterOperationNotIn:
			values, err := parseSLRecordFilterValues(field.Type, filter.Value)
			if err != nil {
				return "", nil, err
			}
			placeholders := strings.TrimSuffix(strings.Repeat("?,", len(values)), ",")
			condition := "COALESCE(jsonb_exists_any(" + expr + ", ARRAY[" + placeholders + "]::TEXT[]), FALSE)"
			if filter.Operation == FilterOperationNotIn {
				condition = "NOT " + condition
			}
			return condition, values, nil
		default:
			return "", nil, unsupported
		}
	}

	switch filter.Operation {
	case FilterOperationEqual, FilterOperationNotEqual:
		value, err := parseSLRecordFilterValue(field.Type, filter.Value)
		if err != nil {
			return "", nil, err
		}
		if filter.Operation == FilterOperationEqual {
			return expr + " = ?", []interface{}{value}, nil
		}
		return expr + " IS DISTINCT FROM ?", []interface{}{value}, nil

	case FilterOperationGreaterThan, FilterOperationLessThan, FilterOperationGreaterThanOrEqual, FilterOperationLessThanOrEqual:
		if field.Type != NumberFieldType && field.Type != DateTimeFieldType && !field.Type.IsText() {
			return "", nil, unsupported
		}
		value, err := parseSLRecordFilterValue(field.Type, filter.Value)
		if err != nil {
			return "", nil, err
		}
		operator := map[FilterOperation]string{
			FilterOperationGreaterThan:        ">",
			FilterOperationLessThan:           "<",
			FilterOperationGreaterThanOrEqual: ">=",
			FilterOperationLessThanOrEqual:    "<=",
		}[filter.Operation]
		return expr + " " + operator + " ?", []interface{}{value}, nil

	case FilterOperationIn, FilterOperationNotIn:
		values, err := parseSLRecordFilterValues(field.Type, filter.Value)
		if err != nil {
			return "", nil, err
		}
		if filter.Operation == FilterOperationIn {
			return expr + " IN ?", []interface{}{values}, nil
		}
		return "(" + expr + " IS NULL OR " + expr + " NOT IN ?)", []interface{}{values}, nil

	case FilterOperationLike:
		pattern := "%" + slRecordLikeEscaper.Replace(filter.Value) + "%"
		switch {
		case field.Type.IsText():
			return expr + " ILIKE ?", []interface{}{pattern}, nil
		case field.Type == URLFieldType:
			// The other operations compare the address only.
			return "(" + expr + " ILIKE ? OR data -> ? ->> 'title' ILIKE ?)", []interface{}{pattern, field.UID, pattern}, nil
		}
		return "", nil, unsupported

	default:
		return "", nil, unsupported
	}
}

// parseSLRecordFilterValue parses the filter value into a Go value matching the type of the field SQL expression.
func parseSLRecordFilterValue(fieldType SLFieldType, value string) (interface{}, error) {
	switch fieldType {
	case NumberFieldType:
		v, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		// NaN / Inf would be interpolated as bare words by pgx under the simple protocol, causing SQL syntax errors.
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, errors.Wrapf(ErrInvalidFilterValue, "parse %q as number", value)
		}
		return v, nil
	case CheckboxFieldType:
		v, err := strconv.ParseBool(strings.TrimSpace(value))
		if err != nil {
			return nil, errors.Wrapf(ErrInvalidFilterValue, "parse %q as bool", value)
		}
		return v, nil
	case DateTimeFieldType:
		v, err := time.Parse(time.RFC3339, strings.TrimSpace(value))
		if err != nil {
			return nil, errors.Wrapf(ErrInvalidFilterValue, "parse %q as datetime", value)
		}
		return v, nil
	default:
		return value, nil
	}
}

// parseSLRecordFilterValues parses the JSON array value of in / nin, whose elements can be strings or raw JSON values.
func parseSLRecordFilterValues(fieldType SLFieldType, value string) ([]interface{}, error) {
	items, err := parseSLRecordFilterList(value)
	if err != nil {
		return nil, err
	}

	values := make([]interface{}, 0, len(items))
	for _, s := range items {
		v, err := parseSLRecordFilterValue(fieldType, s)
		if err != nil {
			return nil, err
		}
		values = append(values, v)
	}
	return values, nil
}

// parseSLRecordFilterList returns the elements of the non-empty JSON array value, the strings are unquoted and the other values are kept as raw JSON.
func parseSLRecordFilterList(value string) ([]string, error) {
	var raws []json.RawMessage
	if err := json.Unmarshal([]byte(value), &raws); err != nil || len(raws) == 0 {
		return nil, errors.Wrapf(ErrInvalidFilterValue, "%q is not a non-empty JSON array", value)
	}
	items := make([]string, 0, len(raws))
	for _, raw := range raws {
		s := string(raw)
		var str string
		if err := json.Unmarshal(raw, &str); err == nil {
			s = str
		}
		items = append(items, s)
	}
	return items, nil
}

// buildSLRecordUserFilter matches the member and writer fields by user ID: eq / neq contain or not contain the user, in / nin contain any or none of the users.
func buildSLRecordUserFilter(field *SLField, filter QuerySLRecordsFilter, currentUserID int64, unsupported error) (string, []interface{}, error) {
	var values []string
	switch filter.Operation {
	case FilterOperationEqual, FilterOperationNotEqual:
		values = []string{filter.Value}
	case FilterOperationIn, FilterOperationNotIn:
		var err error
		if values, err = parseSLRecordFilterList(filter.Value); err != nil {
			return "", nil, err
		}
	default:
		return "", nil, unsupported
	}
	ids, err := parseSLRecordUserIDs(values, currentUserID)
	if err != nil {
		return "", nil, err
	}

	negate := filter.Operation == FilterOperationNotEqual || filter.Operation == FilterOperationNotIn
	if len(ids) == 0 {
		return lo.Ternary(negate, "TRUE", "FALSE"), nil, nil
	}
	expr := slRecordFieldExpr(field)
	var condition string
	var args []interface{}
	if field.Type == MemberFieldType {
		parts := make([]string, 0, len(ids))
		for _, id := range ids {
			parts = append(parts, expr+" @> ?::jsonb")
			args = append(args, "["+strconv.FormatInt(id, 10)+"]")
		}
		condition = "COALESCE(" + strings.Join(parts, " OR ") + ", FALSE)"
	} else {
		condition, args = expr+" IN ?", []interface{}{ids}
	}
	if negate {
		condition = "NOT " + condition
	}
	return condition, args, nil
}

// parseSLRecordUserIDs parses the user IDs of the filter values, MeFilterValue is replaced by the current user and dropped if there is none.
func parseSLRecordUserIDs(values []string, currentUserID int64) ([]int64, error) {
	ids := make([]int64, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == MeFilterValue {
			if currentUserID > 0 {
				ids = append(ids, currentUserID)
			}
			continue
		}
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			return nil, errors.Wrapf(ErrInvalidFilterValue, "parse %q as user ID", v)
		}
		ids = append(ids, id)
	}
	return lo.Uniq(ids), nil
}

func parseSLRecordSortOrder(order string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(order)) {
	case "", "asc":
		return "ASC", nil
	case "desc":
		return "DESC", nil
	default:
		return "", errors.Wrapf(ErrInvalidSortOrder, "%q", order)
	}
}

func (db *slRecords) getBy(ctx context.Context, where string, args ...interface{}) (*SLRecord, error) {
	var slRecord SLRecord
	if err := db.WithContext(ctx).Model(&SLRecord{}).Where(where, args...).First(&slRecord).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSLRecordNotFound
		}
		return nil, err
	}
	return &slRecord, nil
}

// ImportSLRecordsOptions are the options of importing records in batch.
type ImportSLRecordsOptions struct {
	// Data are the data of the records keyed by field UID, one item for each record.
	Data []json.RawMessage
	// UIDs are the UIDs of the records in the same order as Data, random UIDs are generated if it is empty.
	UIDs []string
	// Writer is the creator and modifier of all the records.
	Writer SLRecordWriter
}

// newSLRecord returns the record to create, the writer is both its creator and modifier.
func newSLRecord(slTableID int64, jsonBytes json.RawMessage, writer SLRecordWriter) *SLRecord {
	return &SLRecord{
		SLTableID:           slTableID,
		Data:                datatypes.JSON(jsonBytes),
		CreatedByID:         writer.UserID,
		CreatedByWorkflowID: writer.WorkflowID,
		UpdatedByID:         writer.UserID,
		UpdatedByWorkflowID: writer.WorkflowID,
	}
}

// Import creates the records in batch and returns them in the same order as options.Data.
func (db *slRecords) Import(ctx context.Context, slTableID int64, options ImportSLRecordsOptions) ([]*SLRecord, error) {
	records := make([]*SLRecord, 0, len(options.Data))
	for i, jsonBytes := range options.Data {
		record := newSLRecord(slTableID, jsonBytes, options.Writer)
		if i < len(options.UIDs) {
			record.UID = options.UIDs[i]
		}
		records = append(records, record)
	}
	if len(records) == 0 {
		return records, nil
	}

	if err := db.WithContext(ctx).Create(&records).Error; err != nil {
		if dbutil.IsUniqueViolation(err, "idx_sl_table_id_uid") {
			return nil, ErrSLRecordExists
		}
		return nil, errors.Wrap(err, "create")
	}
	if err := db.recordCreated(ctx, records, options.Writer); err != nil {
		return nil, err
	}
	return records, nil
}

func (db *slRecords) Create(ctx context.Context, slTableID int64, jsonBytes json.RawMessage, writer SLRecordWriter) (*SLRecord, error) {
	slRecord := newSLRecord(slTableID, jsonBytes, writer)
	if err := db.WithContext(ctx).Create(slRecord).Error; err != nil {
		return nil, errors.Wrap(err, "create")
	}
	if err := db.recordCreated(ctx, []*SLRecord{slRecord}, writer); err != nil {
		return nil, err
	}
	return slRecord, nil
}

// recordCreated writes a created change for each record, without the field values.
func (db *slRecords) recordCreated(ctx context.Context, records []*SLRecord, writer SLRecordWriter) error {
	if writer.IsZero() || len(records) == 0 {
		return nil
	}
	changes := make([]*SLRecordChange, 0, len(records))
	for _, record := range records {
		changes = append(changes, &SLRecordChange{
			SLTableID:  record.SLTableID,
			SLRecordID: record.ID,
			Kind:       SLRecordChangeCreated,
			UserID:     writer.UserID,
			WorkflowID: writer.WorkflowID,
			CreatedAt:  record.CreatedAt,
		})
	}
	if err := db.WithContext(ctx).CreateInBatches(changes, 1000).Error; err != nil {
		return errors.Wrap(err, "record created changes")
	}
	return nil
}

var (
	ErrSLRecordNotFound = errors.New("sl_record does not exist")
	ErrSLRecordExists   = errors.New("sl_record exists")
)

func (db *slRecords) ListByUIDs(ctx context.Context, slTableID int64, uids []string) ([]*SLRecord, error) {
	var records []*SLRecord
	if len(uids) == 0 {
		return records, nil
	}
	if err := db.WithContext(ctx).Model(&SLRecord{}).Where("sl_table_id = ? AND uid IN ?", slTableID, uids).Order("id ASC").Find(&records).Error; err != nil {
		return nil, errors.Wrap(err, "find")
	}
	return records, nil
}

func (db *slRecords) ListLinking(ctx context.Context, slTableID int64, fieldUID string, recordUIDs []string) ([]*SLRecord, error) {
	var records []*SLRecord
	if len(recordUIDs) == 0 {
		return records, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(recordUIDs)), ",")
	args := append([]interface{}{fieldUID}, lo.ToAnySlice(recordUIDs)...)
	if err := db.WithContext(ctx).Model(&SLRecord{}).Where("sl_table_id = ?", slTableID).
		Where("jsonb_exists_any(data -> ?, ARRAY["+placeholders+"]::TEXT[])", args...).Order("id ASC").Find(&records).Error; err != nil {
		return nil, errors.Wrap(err, "find")
	}
	return records, nil
}

func (db *slRecords) ListAll(ctx context.Context, slTableID int64) ([]*SLRecord, error) {
	var records []*SLRecord
	if err := db.WithContext(ctx).Model(&SLRecord{}).Where("sl_table_id = ?", slTableID).Order("id ASC").Find(&records).Error; err != nil {
		return nil, errors.Wrap(err, "find")
	}
	return records, nil
}

func (db *slRecords) ListUIDs(ctx context.Context, slTableID int64, emptyFieldUID string) ([]string, error) {
	q := db.WithContext(ctx).Model(&SLRecord{}).Where("sl_table_id = ?", slTableID)
	if emptyFieldUID != "" {
		q = q.Where("NOT jsonb_exists(data, ?)", emptyFieldUID)
	}

	var uids []string
	if err := q.Order("id ASC").Pluck("uid", &uids).Error; err != nil {
		return nil, errors.Wrap(err, "pluck")
	}
	return uids, nil
}

func (db *slRecords) DeleteByUIDs(ctx context.Context, slTableID int64, uids []string, writer SLRecordWriter) error {
	if len(uids) == 0 {
		return nil
	}
	var ids []int64
	if err := db.WithContext(ctx).Model(&SLRecord{}).Where("sl_table_id = ? AND uid IN ?", slTableID, uids).Pluck("id", &ids).Error; err != nil {
		return errors.Wrap(err, "pluck")
	}
	return db.deleteByIDs(ctx, ids, writer)
}

// deleteByIDs deletes the records with a deleted change each, then their comments; marking the records deleted first locks their rows,
// so a comment created concurrently either commits before and is deleted here, or finds the record deleted.
func (db *slRecords) deleteByIDs(ctx context.Context, ids []int64, writer SLRecordWriter) error {
	if len(ids) == 0 {
		return nil
	}
	if !writer.IsZero() {
		if err := db.WithContext(ctx).Exec(`INSERT INTO sl_record_changes (sl_table_id, sl_record_id, kind, user_id, workflow_id, created_at)
			SELECT sl_table_id, id, ?, ?, ?, ? FROM sl_records WHERE id IN ? AND deleted_at IS NULL`,
			SLRecordChangeDeleted, writer.UserID, writer.WorkflowID, dbutil.Now(), ids).Error; err != nil {
			return errors.Wrap(err, "record deleted changes")
		}
	}
	if err := db.WithContext(ctx).Where("id IN ?", ids).Delete(&SLRecord{}).Error; err != nil {
		return errors.Wrap(err, "delete")
	}
	if err := db.WithContext(ctx).Where("sl_record_id IN ?", ids).Delete(&SLRecordComment{}).Error; err != nil {
		return errors.Wrap(err, "delete comments")
	}
	return nil
}

func (db *slRecords) RemoveFieldData(ctx context.Context, slTableID int64, fieldUID string) error {
	if err := db.WithContext(ctx).Model(&SLRecord{}).Where("sl_table_id = ? AND jsonb_exists(data, ?)", slTableID, fieldUID).
		Update("data", gorm.Expr("data - ?::TEXT", fieldUID)).Error; err != nil {
		return errors.Wrap(err, "update")
	}
	return nil
}

func (db *slRecords) WriterUserIDs(ctx context.Context, projectID int64, userIDs []int64) ([]int64, error) {
	if len(userIDs) == 0 {
		return []int64{}, nil
	}
	tables := db.WithContext(ctx).Model(&SLTable{}).Select("id").Where("project_id = ?", projectID)
	var created, updated []int64
	if err := db.WithContext(ctx).Model(&SLRecord{}).Where("sl_table_id IN (?) AND created_by_id IN ?", tables, userIDs).
		Distinct().Pluck("created_by_id", &created).Error; err != nil {
		return nil, errors.Wrap(err, "pluck creators")
	}
	if err := db.WithContext(ctx).Model(&SLRecord{}).Where("sl_table_id IN (?) AND updated_by_id IN ?", tables, userIDs).
		Distinct().Pluck("updated_by_id", &updated).Error; err != nil {
		return nil, errors.Wrap(err, "pluck modifiers")
	}
	var changed, commented []int64
	if err := db.WithContext(ctx).Model(&SLRecordChange{}).Where("sl_table_id IN (?) AND user_id IN ?", tables, userIDs).
		Distinct().Pluck("user_id", &changed).Error; err != nil {
		return nil, errors.Wrap(err, "pluck change writers")
	}
	if err := db.WithContext(ctx).Model(&SLRecordComment{}).Where("sl_table_id IN (?) AND author_id IN ?", tables, userIDs).
		Distinct().Pluck("author_id", &commented).Error; err != nil {
		return nil, errors.Wrap(err, "pluck comment authors")
	}
	return lo.Union(created, updated, changed, commented), nil
}

func (db *slRecords) ReferencedMemberIDs(ctx context.Context, slTableID int64, userIDs, workflowIDs []int64) ([]int64, []int64, error) {
	var users, workflows []int64
	if len(userIDs) > 0 {
		err := db.WithContext(ctx).Model(&User{}).Where("id IN ?", userIDs).Where(`EXISTS (
			SELECT 1 FROM sl_records r WHERE r.sl_table_id = ? AND r.deleted_at IS NULL
			AND (r.created_by_id = users.id OR r.updated_by_id = users.id OR EXISTS (
				SELECT 1 FROM sl_fields f WHERE f.sl_table_id = r.sl_table_id
				AND f.deleted_at IS NULL AND f.type = 'member'
				AND r.data @> jsonb_build_object(f.uid, jsonb_build_array(users.id))
			))
		)`, slTableID).Pluck("id", &users).Error
		if err != nil {
			return nil, nil, errors.Wrap(err, "list referenced users")
		}
	}
	if len(workflowIDs) > 0 {
		err := db.WithContext(ctx).Unscoped().Model(&Workflow{}).Where("id IN ?", workflowIDs).Where(`EXISTS (
			SELECT 1 FROM sl_records r WHERE r.sl_table_id = ? AND r.deleted_at IS NULL
			AND (r.created_by_workflow_id = workflows.id OR r.updated_by_workflow_id = workflows.id)
		)`, slTableID).Pluck("id", &workflows).Error
		if err != nil {
			return nil, nil, errors.Wrap(err, "list referenced workflows")
		}
	}
	return users, workflows, nil
}

func (db *slRecords) ListMarked(ctx context.Context, slTableID int64) ([]*SLRecord, error) {
	var records []*SLRecord
	if err := db.WithContext(ctx).Select("id", "uid", "comment_count", "attention", "request").
		Where("sl_table_id = ? AND (comment_count > 0 OR request IS NOT NULL)", slTableID).Order("id ASC").Find(&records).Error; err != nil {
		return nil, errors.Wrap(err, "find")
	}
	return records, nil
}

func (db *slRecords) Lock(ctx context.Context, slRecordID int64) (*SLRecord, error) {
	var record SLRecord
	if err := db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", slRecordID).First(&record).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSLRecordNotFound
		}
		return nil, errors.Wrap(err, "lock")
	}
	return &record, nil
}

func (db *slRecords) SetAttention(ctx context.Context, slRecordID int64, attention *RecordAttention) error {
	return db.setMark(ctx, slRecordID, "attention", attention, attention == nil)
}

func (db *slRecords) SetRequest(ctx context.Context, slRecordID int64, request *RecordRequest) error {
	return db.setMark(ctx, slRecordID, "request", request, request == nil)
}

// setMark replaces the JSON column of the record, which is not a write of the record.
func (db *slRecords) setMark(ctx context.Context, slRecordID int64, column string, mark interface{}, empty bool) error {
	var value interface{}
	if !empty {
		raw, err := json.Marshal(mark)
		if err != nil {
			return errors.Wrapf(err, "encode %s", column)
		}
		value = datatypes.JSON(raw)
	}
	if err := db.WithContext(ctx).Model(&SLRecord{}).Where("id = ?", slRecordID).UpdateColumn(column, value).Error; err != nil {
		return errors.Wrapf(err, "set %s", column)
	}
	return nil
}

// updateWithChangesSQL updates the live record and inserts a change for each field whose value differs by JSON semantics,
// with the label and type of the field at the time. The fields copied from the latest report are left out, as the reports are in the comments.
const updateWithChangesSQL = `WITH prev AS (
	SELECT id, sl_table_id, CASE WHEN jsonb_typeof(data) = 'object' THEN data ELSE '{}'::jsonb END AS data
	FROM sl_records WHERE id = @id AND deleted_at IS NULL FOR UPDATE
), next AS (
	SELECT CASE WHEN jsonb_typeof(CAST(@data AS jsonb)) = 'object' THEN CAST(@data AS jsonb) ELSE '{}'::jsonb END AS data
), updated AS (
	UPDATE sl_records r SET data = CAST(@data AS jsonb), updated_at = @now, updated_by_id = @user, updated_by_workflow_id = @workflow
	FROM prev WHERE r.id = prev.id
)
INSERT INTO sl_record_changes (sl_table_id, sl_record_id, kind, field_uid, field_label, field_type, old_value, new_value, user_id, workflow_id, created_at)
SELECT prev.sl_table_id, prev.id, @kind, k.key, COALESCE(f.label, ''), COALESCE(f.type, ''), prev.data -> k.key, next.data -> k.key, @user, @workflow, @now
FROM prev CROSS JOIN next
CROSS JOIN LATERAL (SELECT jsonb_object_keys(prev.data) UNION SELECT jsonb_object_keys(next.data)) AS k(key)
LEFT JOIN sl_fields f ON f.sl_table_id = prev.sl_table_id AND f.uid = k.key AND f.deleted_at IS NULL
WHERE (prev.data -> k.key) IS DISTINCT FROM (next.data -> k.key) AND COALESCE(f.role, '') NOT IN ('report', 'ended_at', 'progress_at')`

func (db *slRecords) Update(ctx context.Context, slRecordID int64, jsonBytes json.RawMessage, writer SLRecordWriter) error {
	if !writer.IsZero() {
		if err := db.WithContext(ctx).Exec(updateWithChangesSQL, map[string]interface{}{
			"id":       slRecordID,
			"data":     string(jsonBytes),
			"now":      dbutil.Now(),
			"user":     writer.UserID,
			"workflow": writer.WorkflowID,
			"kind":     SLRecordChangeUpdated,
		}).Error; err != nil {
			return errors.Wrap(err, "update")
		}
		return nil
	}
	if err := db.WithContext(ctx).Model(&SLRecord{}).Where("id = ?", slRecordID).Update("data", jsonBytes).Error; err != nil {
		return errors.Wrap(err, "update")
	}
	return nil
}

func (db *slRecords) CountByTableID(ctx context.Context, slTableID int64) (int64, error) {
	var count int64
	if err := db.WithContext(ctx).Model(&SLRecord{}).Where("sl_table_id = ?", slTableID).Count(&count).Error; err != nil {
		return 0, errors.Wrap(err, "count")
	}
	return count, nil
}

func (db *slRecords) Count(ctx context.Context) (int64, error) {
	var count int64
	live := db.WithContext(ctx).Model(&Project{}).Select("id")
	tables := db.WithContext(ctx).Model(&SLTable{}).Select("id").Where("project_id IN (?)", live)
	if err := db.WithContext(ctx).Model(&SLRecord{}).Where("sl_table_id IN (?)", tables).Count(&count).Error; err != nil {
		return 0, errors.Wrap(err, "count")
	}
	return count, nil
}

func (db *slRecords) DeleteByID(ctx context.Context, slRecordID int64, writer SLRecordWriter) error {
	return db.deleteByIDs(ctx, []int64{slRecordID}, writer)
}
