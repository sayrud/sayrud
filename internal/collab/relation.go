package collab

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/routeutil"
)

// A relation field holds the UIDs of the records of a linked table. The writes of a table change the records of other tables through the relations:
//   - the peer field of a two-way relation follows its value;
//   - the links to a deleted record are removed.
//
// lockTables locks all the tables involved first, and Hub.transaction updates them after the writes from the record changes collected by txEvents.

// errRelationsChanged restarts the transaction, as a table to lock got related to another one before it was locked.
var errRelationsChanged = errors.New("the relations of the tables changed")

// lockTables locks the tables and the ones whose records their writes may change, in ascending ID order like the other transactions to avoid deadlocks.
// It must be the first statement of a transaction, which is restarted by Hub.transaction if the relations change in the meantime.
func lockTables(ctx context.Context, tx *gorm.DB, projectID int64, tableIDs ...int64) error {
	related := func() ([]int64, error) {
		relations, err := db.NewSLFieldsStore(tx).ListRelations(ctx, projectID)
		if err != nil {
			return nil, errors.Wrap(err, "list relations")
		}
		ids := append([]int64{}, tableIDs...)
		for _, r := range relations {
			if lo.Contains(tableIDs, r.Target.ID) {
				ids = append(ids, r.Table.ID)
			}
			if lo.Contains(tableIDs, r.Table.ID) && db.RelationOf(r.Field).TwoWay {
				ids = append(ids, r.Target.ID)
			}
		}
		return lo.Uniq(ids), nil
	}

	ids, err := related()
	if err != nil {
		return err
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		if err := dbutil.LockTable(ctx, tx, id); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) && !lo.Contains(tableIDs, id) {
				return errRelationsChanged
			}
			return errors.Wrapf(err, "lock table %d", id)
		}
	}
	latest, err := related()
	if err != nil {
		return err
	}
	if !lo.Every(ids, latest) {
		return errRelationsChanged
	}
	return nil
}

// relationTargets returns the IDs of the tables which the field actions link to, they are locked as well.
func (h *Hub) relationTargets(ctx context.Context, projectID int64, operations []Operation) ([]int64, error) {
	var uids []string
	for _, operation := range operations {
		for _, action := range operation.Actions {
			if action.Field != nil {
				if uid, ok := action.Field.Metadata["tableUID"].(string); ok && uid != "" {
					uids = append(uids, uid)
				}
			}
		}
	}
	if len(uids) == 0 {
		return nil, nil
	}
	ids, err := db.NewSLTablesStore(h.db).ResolveUIDs(ctx, projectID, lo.Uniq(uids))
	if err != nil {
		return nil, errors.Wrap(err, "resolve linked tables")
	}
	return lo.Values(ids), nil
}

// linkedRecord is a record changed through the relations of a transaction.
type linkedRecord struct {
	// table provides the schema for the linked record.
	table *db.SLTable
	// record is the stored record being updated.
	record *db.SLRecord
	// data holds the field values as links are added or removed.
	data map[string]interface{}
	// before is the data before the changes.
	before datatypes.JSON
	// changed are the relation fields changed.
	changed map[string]bool
}

// relationSync updates the other side of the relations after the record changes of a transaction.
type relationSync struct {
	// ctx carries cancellation and deadlines for relation updates.
	ctx context.Context
	// tx applies linked record changes in the same transaction as the original writes.
	tx *gorm.DB
	// relations are the relation fields and their target tables.
	relations []*db.SLRelation
	// records are the records read keyed by table ID and UID, nil for the ones which do not exist.
	records map[int64]map[string]*linkedRecord
}

// syncRelations applies the record changes collected since the last call to the records linked by them. The changes of these records are collected as well,
// they are written by the same writer.
func (h *Hub) syncRelations(ctx context.Context, tx *gorm.DB, e *txEvents) error {
	if e == nil {
		return nil
	}
	pending := lo.Filter(e.pending[e.synced:], func(p *pendingEvent, _ int) bool { return p.record != nil })
	e.synced = len(e.pending)
	if len(pending) == 0 {
		return nil
	}
	relations, err := db.NewSLFieldsStore(tx).ListRelations(ctx, e.projectID)
	if err != nil {
		return errors.Wrap(err, "list relations")
	}
	if len(relations) == 0 {
		return nil
	}

	s := &relationSync{ctx: ctx, tx: tx, relations: relations, records: map[int64]map[string]*linkedRecord{}}
	if err := s.apply(pending); err != nil {
		return err
	}
	return s.save(e, pending[0].origin)
}

// peer returns the relation maintained by the two-way relation, nil if it is one-way.
func (s *relationSync) peer(r *db.SLRelation) *db.SLRelation {
	metadata := db.RelationOf(r.Field)
	if !metadata.TwoWay {
		return nil
	}
	peer, _ := lo.Find(s.relations, func(p *db.SLRelation) bool { return p.Field.UID == metadata.PeerFieldUID && p.Table.ID == r.Target.ID })
	return peer
}

func (s *relationSync) apply(pending []*pendingEvent) error {
	type linkChange struct {
		relation       *db.SLRelation
		recordUID      string
		added, removed []string
	}
	var changes []linkChange
	needed := map[int64][]string{}
	deleted := map[int64][]string{}
	for _, p := range pending {
		ev := p.record
		if ev.Kind == RecordDeleted {
			deleted[p.table.ID] = append(deleted[p.table.ID], ev.Record.UID)
		}
		for _, r := range s.relations {
			if r.Table.ID != p.table.ID || s.peer(r) == nil {
				continue
			}
			var before, after []string
			if ev.Kind != RecordCreated {
				before = linksOf(ternary(ev.Kind == RecordDeleted, ev.Record.Data, ev.Previous), r.Field.UID)
			}
			if ev.Kind != RecordDeleted {
				after = linksOf(ev.Record.Data, r.Field.UID)
			}
			removed, added := lo.Difference(before, after)
			if len(added)+len(removed) > 0 {
				changes = append(changes, linkChange{relation: r, recordUID: ev.Record.UID, added: added, removed: removed})
				needed[r.Target.ID] = append(needed[r.Target.ID], append(added, removed...)...)
			}
		}
	}

	for _, r := range s.relations {
		if uids := needed[r.Target.ID]; len(uids) > 0 {
			if err := s.load(r.Target, uids); err != nil {
				return err
			}
			delete(needed, r.Target.ID)
		}
	}
	for _, c := range changes {
		peer := s.peer(c.relation)
		for _, uid := range c.removed {
			if err := s.unlink(peer, uid, c.recordUID); err != nil {
				return err
			}
		}
		for _, uid := range c.added {
			if err := s.link(peer, uid, c.recordUID); err != nil {
				return err
			}
		}
	}

	// The links of the one-way relations to the deleted records can only be found by their values.
	for _, r := range s.relations {
		uids := deleted[r.Target.ID]
		if len(uids) == 0 || s.peer(r) != nil {
			continue
		}
		for _, chunk := range lo.Chunk(uids, 1000) {
			records, err := db.NewSLRecordsStore(s.tx).ListLinking(s.ctx, r.Table.ID, r.Field.UID, chunk)
			if err != nil {
				return errors.Wrap(err, "list linking records")
			}
			for _, record := range records {
				s.add(r.Table, record)
				for _, uid := range lo.Intersect(linksOf(record.Data, r.Field.UID), chunk) {
					if err := s.unlink(r, record.UID, uid); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// load reads the records not read yet.
func (s *relationSync) load(table *db.SLTable, uids []string) error {
	if s.records[table.ID] == nil {
		s.records[table.ID] = map[string]*linkedRecord{}
	}
	missing := lo.Filter(lo.Uniq(uids), func(uid string, _ int) bool { _, ok := s.records[table.ID][uid]; return !ok })
	for _, chunk := range lo.Chunk(missing, 1000) {
		records, err := db.NewSLRecordsStore(s.tx).ListByUIDs(s.ctx, table.ID, chunk)
		if err != nil {
			return errors.Wrap(err, "list linked records")
		}
		for _, uid := range chunk {
			s.records[table.ID][uid] = nil
		}
		for _, record := range records {
			s.add(table, record)
		}
	}
	return nil
}

func (s *relationSync) add(table *db.SLTable, record *db.SLRecord) {
	if s.records[table.ID] == nil {
		s.records[table.ID] = map[string]*linkedRecord{}
	}
	if s.records[table.ID][record.UID] != nil {
		return
	}
	data := map[string]interface{}{}
	_ = json.Unmarshal(record.Data, &data)
	s.records[table.ID][record.UID] = &linkedRecord{table: table, record: record, data: data, before: record.Data, changed: map[string]bool{}}
}

func (s *relationSync) get(table *db.SLTable, uid string) (*linkedRecord, error) {
	if err := s.load(table, []string{uid}); err != nil {
		return nil, err
	}
	return s.records[table.ID][uid], nil
}

// link adds the link to the value of the relation field in the record. A field allowing one record gives up its previous link, whose peer follows.
func (s *relationSync) link(r *db.SLRelation, recordUID, linkUID string) error {
	record, err := s.get(r.Table, recordUID)
	if err != nil || record == nil {
		return err
	}
	links := routeutil.RecordUIDs(record.data[r.Field.UID])
	if lo.Contains(links, linkUID) {
		return nil
	}
	if !db.RelationOf(r.Field).Multiple {
		peer := s.peer(r)
		for _, previous := range links {
			if peer != nil {
				if err := s.unlink(peer, previous, recordUID); err != nil {
					return err
				}
			}
		}
		links = nil
	}
	record.set(r.Field.UID, append(links, linkUID))
	return nil
}

// unlink removes the link from the value of the relation field in the record.
func (s *relationSync) unlink(r *db.SLRelation, recordUID, linkUID string) error {
	record, err := s.get(r.Table, recordUID)
	if err != nil || record == nil {
		return err
	}
	if links := routeutil.RecordUIDs(record.data[r.Field.UID]); lo.Contains(links, linkUID) {
		record.set(r.Field.UID, lo.Without(links, linkUID))
	}
	return nil
}

func (r *linkedRecord) set(fieldUID string, links []string) {
	if len(links) == 0 {
		delete(r.data, fieldUID)
	} else {
		r.data[fieldUID] = lo.ToAnySlice(links)
	}
	r.changed[fieldUID] = true
}

// save writes the changed records and collects their changes.
func (s *relationSync) save(e *txEvents, origin Origin) error {
	writer := origin.Writer()
	records := lo.FlatMap(lo.Values(s.records), func(table map[string]*linkedRecord, _ int) []*linkedRecord {
		return lo.Filter(lo.Values(table), func(r *linkedRecord, _ int) bool { return r != nil && len(r.changed) > 0 })
	})
	sort.Slice(records, func(i, j int) bool { return records[i].record.ID < records[j].record.ID })
	for _, r := range records {
		raw, err := json.Marshal(r.data)
		if err != nil {
			return errors.Wrap(err, "encode data")
		}
		fields := changedKeys(r.before, raw)
		if len(fields) == 0 {
			continue
		}
		if err := db.NewSLRecordsStore(s.tx).Update(s.ctx, r.record.ID, raw, writer); err != nil {
			return errors.Wrap(err, "update linked record")
		}
		updated := *r.record
		updated.Data, updated.UpdatedAt = datatypes.JSON(raw), time.Now()
		updated.SetUpdatedBy(writer)
		event := RecordEvent{Kind: RecordUpdated, Record: &updated, Previous: r.before, Fields: fields}

		related := e.relatedTable(r.table)
		related.dirty.addRecords(updated.UID)
		related.change.AddRecord(updated.UID, fields)
		related.change.AddWritten(updated.UID, false, writer)
		related.events = append(related.events, batchEvent{event, origin})
		e.records(r.table, origin, []RecordEvent{event})
	}
	// The other sides are already updated, and hold the same links as the fields written.
	e.synced, e.checked = len(e.pending), len(e.pending)
	return nil
}

// linksOf returns the record UIDs in the value of the relation field.
func linksOf(data []byte, fieldUID string) []string {
	if len(data) == 0 {
		return nil
	}
	values := map[string]interface{}{}
	if err := json.Unmarshal(data, &values); err != nil {
		return nil
	}
	return routeutil.RecordUIDs(values[fieldUID])
}

// saveRelated hands the changes of the related tables to the workflows, and appends a changeset to each of them for the clients to reload the changes.
func (h *Hub) saveRelated(ctx context.Context, tx *gorm.DB, e *txEvents) error {
	if e == nil {
		return nil
	}
	e.changesets, e.queued = nil, false
	tables := lo.Values(e.related)
	sort.Slice(tables, func(i, j int) bool { return tables[i].table.ID < tables[j].table.ID })
	for _, t := range tables {
		queued, err := h.tableChanged(ctx, tx, e.project, t)
		if err != nil {
			return err
		}
		e.queued = e.queued || queued
		if t.dirty.IsEmpty() {
			continue
		}
		dirty := t.dirty
		changeset, err := appendChangeset(ctx, tx, t.table, "", "", e.origin.Writer(), []Operation{{
			Command: "Refresh", Actions: []Action{{Action: ActionDirty, Dirty: &dirty}},
		}})
		if err != nil {
			return err
		}
		e.changesets = append(e.changesets, changeset)
	}
	return nil
}

// notifyRelated broadcasts the changesets of the related tables after committing.
func (h *Hub) notifyRelated(ctx context.Context, e *txEvents) {
	if e == nil || e.project == nil {
		return
	}
	for _, changeset := range e.changesets {
		h.broadcastChangeset(e.project, changeset, nil)
	}
	for _, t := range e.related {
		h.NotifyChange(ctx, e.project, t.table, &t.change)
	}
	for _, changeset := range e.changesets {
		if t, ok := lo.Find(lo.Values(e.related), func(t *batchTable) bool { return t.table.UID == changeset.TableUID }); ok {
			h.notifyOptionReferences(ctx, e.project, t.table, changeset.Operations)
		}
	}
	h.runsQueued(e.queued)
}

// releaseRelations turns the relation fields of the other tables linking to the table into texts, before the table is deleted.
func (h *Hub) releaseRelations(ctx context.Context, tx *gorm.DB, table *db.SLTable, e *txEvents) error {
	relations, err := db.NewSLFieldsStore(tx).ListRelations(ctx, table.ProjectID)
	if err != nil {
		return errors.Wrap(err, "list relations")
	}
	for _, r := range relations {
		if r.Target.ID != table.ID || r.Table.ID == table.ID {
			continue
		}
		a, err := newApplier(ctx, tx, r.Table, Origin{}, (*Client)(nil).boolText, h.shortcuts, e)
		if err != nil {
			return err
		}
		if err := a.convert(a.field(r.Field.UID), db.TextFieldType, map[string]interface{}{"default": ""}); err != nil {
			return errors.Wrapf(err, "convert field %q", r.Field.UID)
		}
		related := e.relatedTable(r.Table)
		related.dirty.merge(a.dirty)
		related.change.Fields = append(related.change.Fields, r.Field.UID)
	}
	return nil
}

// ---- Relation fields ----

// relationMetadata returns the metadata of a relation field from the given one, and the linked table. The peer is set by addPeer.
func (a *applier) relationMetadata(given map[string]interface{}) (db.RelationMetadata, *db.SLTable, error) {
	metadata := db.RelationMetadata{Multiple: true}
	metadata.TableUID, _ = given["tableUID"].(string)
	metadata.TwoWay, _ = given["twoWay"].(bool)
	if multiple, ok := given["multiple"].(bool); ok {
		metadata.Multiple = multiple
	}
	target, err := db.NewSLTablesStore(a.tx).GetByUID(a.ctx, metadata.TableUID)
	if err != nil && !errors.Is(err, db.ErrSLTableNotFound) {
		return metadata, nil, errors.Wrap(err, "get linked table")
	}
	if target == nil || target.ProjectID != a.table.ProjectID {
		return metadata, nil, rejectf("field::invalid_relation")
	}
	return metadata, target, nil
}

// touch returns the dirty scope of the table, which may be the table of the applier.
func (a *applier) touch(table *db.SLTable) *DirtyScope {
	if table.ID == a.table.ID {
		return &a.dirty
	}
	return &a.pending.relatedTable(table).dirty
}

// addPeer adds the field linking back to the linked table, and fills it with the links of the field.
func (a *applier) addPeer(field *db.SLField, target *db.SLTable) error {
	store := db.NewSLFieldsStore(a.tx)
	fields, err := store.ListByTableID(a.ctx, target.ID)
	if err != nil {
		return errors.Wrap(err, "list linked fields")
	}
	if len(fields) == 0 {
		// The peer would become the primary field, which can not be a relation.
		return rejectf("field::linked_table_empty")
	}
	label := strings.TrimSpace(a.table.Name)
	for n := 2; label == "" || lo.ContainsBy(fields, func(f *db.SLField) bool { return f.Label == label }); n++ {
		label = strings.TrimSpace(a.table.Name + " " + strconv.Itoa(n))
	}
	peer, err := store.Create(a.ctx, db.CreateSLFieldOptions{
		SLTableID: target.ID,
		Label:     label,
		Type:      db.RelationFieldType,
		Metadata:  db.RelationMetadata{TableUID: a.table.UID, Multiple: true, TwoWay: true, PeerFieldUID: field.UID}.Map(),
		Position:  len(fields),
		Writers:   field.Writers,
	})
	if err != nil {
		return errors.Wrap(err, "create peer field")
	}
	metadata := db.RelationOf(field)
	metadata.TwoWay, metadata.PeerFieldUID = true, peer.UID
	if err := store.SetMetadata(a.ctx, field.ID, metadata.Map()); err != nil {
		return errors.Wrap(err, "set peer field")
	}
	// The field is changed after it was submitted, and so is the linked table.
	a.dirty.Fields = true
	a.touch(target).Fields = true
	if err := a.reloadFields(); err != nil {
		return err
	}
	return a.fillPeer(a.field(field.UID))
}

// fillPeer sets the values of the peer field to the links of the field: the links kept stay in order, followed by the new ones in creation order.
// These are derived values, so they are neither recorded in the history nor announced as record changes, like the ones converted with a field.
func (a *applier) fillPeer(field *db.SLField) error {
	peer, target, err := a.peerOf(field)
	if err != nil || peer == nil {
		return err
	}
	store := db.NewSLRecordsStore(a.tx)
	records, err := store.ListAll(a.ctx, a.table.ID)
	if err != nil {
		return errors.Wrap(err, "list records")
	}
	links := map[string][]string{}
	for _, record := range records {
		for _, uid := range linksOf(record.Data, field.UID) {
			links[uid] = append(links[uid], record.UID)
		}
	}
	linked, err := store.ListAll(a.ctx, target.ID)
	if err != nil {
		return errors.Wrap(err, "list linked records")
	}
	for _, record := range linked {
		before := linksOf(record.Data, peer.UID)
		// Intersect keeps the order of its second argument.
		after := append(lo.Intersect(links[record.UID], before), lo.Without(links[record.UID], before...)...)
		if slices.Equal(before, after) {
			continue
		}
		data := map[string]interface{}{}
		if err := json.Unmarshal(record.Data, &data); err != nil {
			return errors.Wrapf(err, "decode record %q", record.UID)
		}
		if len(after) == 0 {
			delete(data, peer.UID)
		} else {
			data[peer.UID] = lo.ToAnySlice(after)
		}
		raw, err := json.Marshal(data)
		if err != nil {
			return errors.Wrap(err, "encode data")
		}
		if err := store.Update(a.ctx, record.ID, raw, db.SLRecordWriter{}); err != nil {
			return errors.Wrap(err, "update linked record")
		}
		a.touch(target).addRecords(record.UID)
	}
	return nil
}

// peerOf returns the peer field of the two-way relation field and its table, nil if there is none.
func (a *applier) peerOf(field *db.SLField) (*db.SLField, *db.SLTable, error) {
	metadata := db.RelationOf(field)
	if !metadata.TwoWay {
		return nil, nil, nil
	}
	target, err := db.NewSLTablesStore(a.tx).GetByUID(a.ctx, metadata.TableUID)
	if err != nil {
		return nil, nil, ternary(errors.Is(err, db.ErrSLTableNotFound), nil, err)
	}
	peer, err := db.NewSLFieldsStore(a.tx).GetByUID(a.ctx, target.ID, metadata.PeerFieldUID)
	if err != nil {
		return nil, nil, ternary(errors.Is(err, db.ErrSLFieldNotFound), nil, err)
	}
	return peer, target, nil
}

// detachPeer makes the peer field a one-way relation, its links are kept.
func (a *applier) detachPeer(field *db.SLField) error {
	peer, target, err := a.peerOf(field)
	if err != nil || peer == nil {
		return err
	}
	metadata := db.RelationOf(peer)
	metadata.TwoWay = false
	if err := db.NewSLFieldsStore(a.tx).SetMetadata(a.ctx, peer.ID, metadata.Map()); err != nil {
		return errors.Wrap(err, "detach peer field")
	}
	a.touch(target).Fields = true
	return nil
}

// setRelation changes the metadata of the relation field, and keeps the peer in step.
func (a *applier) setRelation(field *db.SLField, given map[string]interface{}) error {
	metadata, target, err := a.relationMetadata(given)
	if err != nil {
		return err
	}
	previous := db.RelationOf(field)
	retargeted := metadata.TableUID != previous.TableUID
	keepsPeer := previous.TwoWay && metadata.TwoWay && !retargeted
	if keepsPeer {
		metadata.PeerFieldUID = previous.PeerFieldUID
	} else if err := a.detachPeer(field); err != nil {
		return err
	}
	stored := metadata
	stored.TwoWay = keepsPeer
	if err := db.NewSLFieldsStore(a.tx).SetMetadata(a.ctx, field.ID, stored.Map()); err != nil {
		return errors.Wrap(err, "set metadata")
	}
	if err := a.reloadFields(); err != nil {
		return err
	}
	field = a.field(field.UID)

	if retargeted {
		if err := db.NewSLRecordsStore(a.tx).RemoveFieldData(a.ctx, a.table.ID, field.UID); err != nil {
			return errors.Wrap(err, "remove links")
		}
		a.dirty.AllRecords, a.dirty.Records = true, nil
	} else if previous.Multiple && !metadata.Multiple {
		if err := a.normalizeFieldValues(field); err != nil {
			return err
		}
		if err := a.fillPeer(field); err != nil {
			return err
		}
	}
	a.dirty.Fields = true
	a.change.Fields = append(a.change.Fields, field.UID)
	if metadata.TwoWay && !keepsPeer {
		return a.addPeer(field, target)
	}
	return nil
}
