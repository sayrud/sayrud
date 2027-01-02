package routeutil

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/db"
)

// recordTitles reads the titles of the records linked by the relation values, i.e. the texts of their primary fields.
type recordTitles struct {
	ctx       context.Context
	tx        *gorm.DB
	projectID int64
	tables    map[string]*titledTable
}

// titledTable is a linked table with the titles read so far.
type titledTable struct {
	// id is 0 if the table does not exist in the project.
	id int64
	// fields are the fields of the table in order, the first one is the primary field.
	fields []*db.SLField
	// records are the records read keyed by UID, nil for the ones which do not exist.
	records map[string]*db.SLRecord
	// byTitle are the UIDs of the first records of each title, nil until all the records are read.
	byTitle map[string]string
}

// WithRecords lets the directory title the linked records of the project, which are read when first used.
func (d *Directory) WithRecords(ctx context.Context, tx *gorm.DB, projectID int64) *Directory {
	d.records = &recordTitles{ctx: ctx, tx: tx, projectID: projectID, tables: map[string]*titledTable{}}
	return d
}

// ForgetRecords drops the linked records read so far, as they may have been written since.
func (d *Directory) ForgetRecords() {
	if d != nil && d.records != nil {
		d.records.tables = map[string]*titledTable{}
	}
}

// table returns the linked table of the relation field.
func (r *recordTitles) table(tableUID string) (*titledTable, error) {
	if t, ok := r.tables[tableUID]; ok {
		return t, nil
	}
	t := &titledTable{records: map[string]*db.SLRecord{}}
	table, err := db.NewSLTablesStore(r.tx).GetByUID(r.ctx, tableUID)
	if err != nil && !errors.Is(err, db.ErrSLTableNotFound) {
		return nil, errors.Wrap(err, "get linked table")
	}
	if table != nil && table.ProjectID == r.projectID {
		t.id = table.ID
		if t.fields, err = db.NewSLFieldsStore(r.tx).ListByTableID(r.ctx, table.ID); err != nil {
			return nil, errors.Wrap(err, "list linked fields")
		}
	}
	r.tables[tableUID] = t
	return t, nil
}

// title returns the text of the primary field on a single line. It is the UID of the record if empty, and for the formulas, which are only calculated by
// the clients and the workflows.
func (d *Directory) title(t *titledTable, record *db.SLRecord) string {
	return d.RecordTitle(t.fields, record)
}

// RecordTitle returns the title of the record of the table with the fields, see title.
func (d *Directory) RecordTitle(fields []*db.SLField, record *db.SLRecord) string {
	text := ""
	// The primary field is never a relation, whose title would be read from yet another table.
	if len(fields) > 0 && fields[0].Type != db.RelationFieldType {
		primary := fields[0]
		data := map[string]interface{}{}
		_ = json.Unmarshal(record.Data, &data)
		value := data[primary.UID]
		switch primary.Type {
		case db.CreatedByFieldType:
			value = record.CreatedBy()
		case db.UpdatedByFieldType:
			value = record.UpdatedBy()
		case db.CreatedAtFieldType:
			value = record.CreatedAt.UTC().Format(titleTimeLayout)
		case db.UpdatedAtFieldType:
			value = record.UpdatedAt.UTC().Format(titleTimeLayout)
		case db.URLFieldType:
			value = lo.CoalesceOrEmpty(URLTitle(value), URLAddress(value))
		}
		text = ValueText(primary, value, func(bool) string { return "" }, d)
	}
	text, _, _ = strings.Cut(strings.TrimSpace(text), "\n")
	return lo.CoalesceOrEmpty(strings.TrimSpace(text), record.UID)
}

const titleTimeLayout = "2006-01-02T15:04:05Z07:00"

// PreloadRecords reads the records linked by the values of the relation field in batch.
func (d *Directory) PreloadRecords(field *db.SLField, values ...interface{}) error {
	if d == nil || d.records == nil || field.Type != db.RelationFieldType {
		return nil
	}
	t, err := d.records.table(db.RelationOf(field).TableUID)
	if err != nil || t.id == 0 {
		return err
	}
	missing := make([]string, 0)
	for _, value := range values {
		for _, uid := range RecordUIDs(value) {
			if _, ok := t.records[uid]; !ok {
				missing = append(missing, uid)
			}
		}
	}
	for _, uids := range lo.Chunk(lo.Uniq(missing), 1000) {
		records, err := db.NewSLRecordsStore(d.records.tx).ListByUIDs(d.records.ctx, t.id, uids)
		if err != nil {
			return errors.Wrap(err, "list linked records")
		}
		for _, uid := range uids {
			t.records[uid] = nil
		}
		for _, record := range records {
			t.records[record.UID] = record
		}
	}
	return nil
}

// PreloadLinks is PreloadRecords for the changed values of many fields as JSON, the ones of the other types are skipped.
func (d *Directory) PreloadLinks(raws map[*db.SLField][]json.RawMessage) error {
	for field, list := range raws {
		values := make([]interface{}, len(list))
		for i, raw := range list {
			_ = json.Unmarshal(raw, &values[i])
		}
		if err := d.PreloadRecords(field, values...); err != nil {
			return err
		}
	}
	return nil
}

// RecordTitles returns the titles of the records linked by the value of the relation field in order. The records which no longer exist, or can not be read,
// are titled by their UIDs. A lookup failure only affects the titles.
func (d *Directory) RecordTitles(field *db.SLField, value interface{}) []string {
	return lo.Map(RecordUIDs(value), func(uid string, _ int) string {
		if t, record := d.linkedRecord(field, uid, value); record != nil {
			return d.title(t, record)
		}
		return uid
	})
}

// linkedRecord returns the record linked by the value of the relation field and its table, nil if it does not exist or can not be read.
func (d *Directory) linkedRecord(field *db.SLField, uid string, value interface{}) (*titledTable, *db.SLRecord) {
	if d == nil || d.records == nil || d.PreloadRecords(field, value) != nil {
		return nil, nil
	}
	t := d.records.tables[db.RelationOf(field).TableUID]
	if t == nil {
		// The field is not a relation.
		return nil, nil
	}
	return t, t.records[uid]
}

// FirstLinked returns the first record linked by the value of the relation field and the fields of its table, nil if there is none.
func (d *Directory) FirstLinked(field *db.SLField, value interface{}) (*db.SLRecord, []*db.SLField) {
	uids := RecordUIDs(value)
	if len(uids) == 0 {
		return nil, nil
	}
	t, record := d.linkedRecord(field, uids[0], value)
	if record == nil {
		return nil, nil
	}
	return record, t.fields
}

// MatchRecords parses the text of a cell as the value of the relation field: the records are matched by their titles or UIDs, first by the whole text and
// then by the parts split by the separators of the multiple values. The unmatched parts are dropped, and only the first record is kept if the field allows one.
func (d *Directory) MatchRecords(field *db.SLField, text string) []interface{} {
	text = strings.TrimSpace(text)
	if d == nil || d.records == nil || text == "" {
		return nil
	}
	relation := db.RelationOf(field)
	t, err := d.records.table(relation.TableUID)
	if err != nil || t.id == 0 {
		return nil
	}
	if t.byTitle == nil {
		records, err := db.NewSLRecordsStore(d.records.tx).ListAll(d.records.ctx, t.id)
		if err != nil {
			return nil
		}
		t.byTitle = make(map[string]string, 2*len(records))
		for _, record := range records {
			t.byTitle[record.UID] = record.UID
		}
		for _, record := range records {
			title := d.title(t, record)
			if _, ok := t.byTitle[title]; !ok {
				t.byTitle[title] = record.UID
			}
		}
	}

	if uid, ok := t.byTitle[text]; ok {
		return []interface{}{uid}
	}
	var uids []interface{}
	for _, part := range memberSeparator.Split(text, -1) {
		uid, ok := t.byTitle[strings.TrimSpace(part)]
		if !ok || lo.Contains(uids, interface{}(uid)) {
			continue
		}
		uids = append(uids, uid)
		if !relation.Multiple {
			break
		}
	}
	return uids
}

// RecordUIDs returns the record UIDs of a relation value, the invalid items are skipped.
func RecordUIDs(value interface{}) []string {
	values, _ := value.([]interface{})
	uids := make([]string, 0, len(values))
	for _, item := range values {
		if uid, ok := item.(string); ok {
			uids = append(uids, uid)
		}
	}
	return uids
}
