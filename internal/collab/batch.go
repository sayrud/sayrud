package collab

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/routeutil"
)

// Batch is a transaction that writes records across multiple tables, created by Hub.Batch.
type Batch struct {
	// ctx is the context of the writes.
	ctx context.Context
	// tx is the transaction of the batch.
	tx *gorm.DB
	// hub notifies the changes after committing.
	hub *Hub
	// project is the project of the tables.
	project *db.Project
	// tables are the locked tables keyed by ID.
	tables map[int64]*batchTable
	// origin is BatchOptions.Origin.
	origin Origin
	// writer is the writer of the records and the author of the comments, from origin.
	writer db.SLRecordWriter
	// comments are the comments created, notified after committing.
	comments []*commentNotice
	// queued reports whether the comments enqueued workflow runs.
	queued bool
	// events are the events of the writes in order, saved last.
	events *txEvents
}

// newBatch returns the batch of the transaction writing by origin, the tables are added after they are locked.
func newBatch(ctx context.Context, tx *gorm.DB, hub *Hub, project *db.Project, origin Origin, events *txEvents) *Batch {
	return &Batch{
		events:  events,
		ctx:     ctx,
		tx:      tx,
		hub:     hub,
		project: project,
		tables:  map[int64]*batchTable{},
		origin:  origin,
		writer:  origin.Writer(),
	}
}

type batchTable struct {
	table  *db.SLTable
	fields []*db.SLField
	dirty  DirtyScope
	change Change
	events []batchEvent
}

// batchEvent is a record change with who it is written by, which may be another one than the origin of the batch, see Batch.as.
type batchEvent struct {
	RecordEvent
	origin Origin
}

// BatchOptions are the options of Hub.Batch.
type BatchOptions struct {
	// DryRun rolls back the transaction after fn succeeds, without committing or broadcasting.
	DryRun bool
	// Origin is the source of the writes, by which the record changes trigger workflows.
	Origin Origin
}

var errDryRun = errors.New("dry run")

// Batch runs fn in a single transaction: it first locks tables in ascending ID order, keeping a consistent lock order with other batches and serializing with WebSocket, REST and background writes;
// the record writes in fn append the changeset of each table before committing, which are broadcast and notified to the field shortcuts together after committing.
func (h *Hub) Batch(ctx context.Context, project *db.Project, tables []*db.SLTable, opts BatchOptions, fn func(b *Batch) error) error {
	tables = lo.UniqBy(tables, func(t *db.SLTable) int64 { return t.ID })
	sort.Slice(tables, func(i, j int) bool { return tables[i].ID < tables[j].ID })

	var changesets []*Changeset
	var touched []*batchTable
	var comments []*commentNotice
	queued := false
	var projectID int64
	if project != nil {
		projectID = project.ID
	} else if len(tables) > 0 {
		projectID = tables[0].ProjectID
	}
	events := &txEvents{projectID: projectID, project: project, origin: opts.Origin}
	err := h.transaction(ctx, events, func(tx *gorm.DB) error {
		b := newBatch(ctx, tx, h, project, opts.Origin, events)
		if err := lockTables(ctx, tx, projectID, lo.Map(tables, func(t *db.SLTable, _ int) int64 { return t.ID })...); err != nil {
			return err
		}
		for _, table := range tables {
			b.tables[table.ID] = &batchTable{table: table}
		}

		if err := fn(b); err != nil {
			return err
		}
		if opts.DryRun {
			return errDryRun
		}
		comments, queued = b.comments, b.queued

		for _, table := range tables {
			bt := b.tables[table.ID]
			q, err := h.tableChanged(ctx, tx, project, bt)
			if err != nil {
				return err
			}
			queued = queued || q
			if bt.dirty.IsEmpty() {
				continue
			}
			dirty := bt.dirty
			changeset, err := appendChangeset(ctx, tx, table, "", "", b.writer, []Operation{{
				Command: "Refresh", Actions: []Action{{Action: ActionDirty, Dirty: &dirty}},
			}})
			if err != nil {
				return err
			}
			changesets = append(changesets, changeset)
			touched = append(touched, bt)
		}
		return nil
	})
	if errors.Is(err, errDryRun) {
		return nil
	}
	if err != nil {
		return err
	}

	for i, changeset := range changesets {
		bt := touched[i]
		h.broadcastChangeset(project, changeset, nil)
		h.NotifyChange(ctx, project, bt.table, &bt.change)
		h.notifyOptionReferences(ctx, project, bt.table, changeset.Operations)
	}
	for _, notice := range comments {
		h.notifyComment(notice)
	}
	h.runsQueued(queued)
	return nil
}

// Tx returns the transaction of the batch, e.g. to save the caller's results atomically with the records.
func (b *Batch) Tx() *gorm.DB {
	return b.tx
}

var ErrBatchTableNotLocked = errors.New("the table is not locked by the batch")

func (b *Batch) table(table *db.SLTable) (*batchTable, error) {
	bt, ok := b.tables[table.ID]
	if !ok {
		return nil, ErrBatchTableNotLocked
	}
	if bt.fields == nil {
		fields, err := db.NewSLFieldsStore(b.tx).ListByTableID(b.ctx, table.ID)
		if err != nil {
			return nil, errors.Wrap(err, "list fields")
		}
		bt.fields = fields
	}
	return bt, nil
}

// Fields returns the current fields of the locked table.
func (b *Batch) Fields(table *db.SLTable) ([]*db.SLField, error) {
	bt, err := b.table(table)
	if err != nil {
		return nil, err
	}
	return bt.fields, nil
}

// CreateRecord validates the values keyed by field UID with the same rules as the REST API and creates the record.
func (b *Batch) CreateRecord(table *db.SLTable, data map[string]interface{}) (*db.SLRecord, error) {
	bt, err := b.table(table)
	if err != nil {
		return nil, err
	}
	raw, err := routeutil.Validate(b.ctx, b.tx, table.ID, data, nil)
	if err != nil {
		return nil, err
	}
	record, err := db.NewSLRecordsStore(b.tx).Create(b.ctx, table.ID, raw, b.writer)
	if err != nil {
		return nil, errors.Wrap(err, "create record")
	}

	bt.dirty.addRecords(record.UID)
	bt.change.AddRecord(record.UID, keysOf(raw))
	bt.change.AddWritten(record.UID, true, b.writer)
	event := RecordEvent{Kind: RecordCreated, Record: record}
	bt.events = append(bt.events, batchEvent{event, b.origin})
	b.events.records(table, b.origin, []RecordEvent{event})
	// Fail at the step which may not write the field, and let the following ones read the records linked by this one.
	return record, b.hub.settle(b.ctx, b.tx, b.events)
}

// CreateRecordWithDefaults creates the record like CreateRecord, the fields not in data take their default values as in the web app.
func (b *Batch) CreateRecordWithDefaults(table *db.SLTable, data map[string]interface{}) (*db.SLRecord, error) {
	fields, err := b.Fields(table)
	if err != nil {
		return nil, err
	}
	directory, err := routeutil.LoadDirectory(b.ctx, b.tx, table.ProjectID)
	if err != nil {
		return nil, err
	}
	data = lo.Assign(data)
	for _, field := range fields {
		if _, given := data[field.UID]; given || field.Shortcut != nil {
			continue
		}
		if value := routeutil.DefaultValue(field, directory, b.writer.UserID); value != nil {
			data[field.UID] = value
		}
	}
	return b.CreateRecord(table, data)
}

// UpdateRecord re-reads the record in the transaction and replaces its values, nothing is written if they are the same. It returns db.ErrSLRecordNotFound if the
// record does not belong to the table.
func (b *Batch) UpdateRecord(table *db.SLTable, recordUID string, update func(current map[string]interface{}) map[string]interface{}) (*db.SLRecord, error) {
	bt, err := b.table(table)
	if err != nil {
		return nil, err
	}
	store := db.NewSLRecordsStore(b.tx)
	record, err := store.GetByUID(b.ctx, table.ID, recordUID)
	if err != nil {
		return nil, err
	}

	current := map[string]interface{}{}
	_ = json.Unmarshal(record.Data, &current)
	raw, err := routeutil.Validate(b.ctx, b.tx, table.ID, update(current), json.RawMessage(record.Data))
	if err != nil {
		return nil, err
	}
	changed := changedKeys(record.Data, raw)
	if len(changed) == 0 {
		// The record keeps who changed it last, and when.
		return record, nil
	}
	if err := store.Update(b.ctx, record.ID, raw, b.writer); err != nil {
		return nil, errors.Wrap(err, "update record")
	}
	previous := record.Data
	record.Data, record.UpdatedAt = datatypes.JSON(raw), time.Now()
	record.SetUpdatedBy(b.writer)

	bt.dirty.addRecords(record.UID)
	bt.change.AddRecord(record.UID, changed)
	bt.change.AddWritten(record.UID, false, b.writer)
	event := RecordEvent{Kind: RecordUpdated, Record: record, Previous: previous, Fields: changed}
	bt.events = append(bt.events, batchEvent{event, b.origin})
	b.events.records(table, b.origin, []RecordEvent{event})
	return record, b.hub.settle(b.ctx, b.tx, b.events)
}

func keysOf(raw []byte) []string {
	data := map[string]json.RawMessage{}
	_ = json.Unmarshal(raw, &data)
	return lo.Keys(data)
}

// changedKeys returns the field UIDs whose values differ, compared by JSON semantics, ignoring formatting and the order of object properties.
func changedKeys(before, after []byte) []string {
	a, b := map[string]interface{}{}, map[string]interface{}{}
	_ = json.Unmarshal(before, &a)
	_ = json.Unmarshal(after, &b)
	keys := []string{}
	for _, k := range lo.Union(lo.Keys(a), lo.Keys(b)) {
		if !reflect.DeepEqual(a[k], b[k]) {
			keys = append(keys, k)
		}
	}
	return keys
}
