package collab

import (
	"context"
	"encoding/json"
	"reflect"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/routeutil"
)

// ErrFieldNotWritable means the value of a field restricted to the other kinds of writers is changed.
var ErrFieldNotWritable = errors.New("field is restricted to other writers")

// defaultTimeTolerance is how much a creation time filled by a client can differ from the clock of the server.
const defaultTimeTolerance = 10 * time.Minute

// writerKind returns the kind of the writer, which must not be the server itself.
func writerKind(ctx context.Context, tx *gorm.DB, writer db.SLRecordWriter) (db.WriterKind, error) {
	if writer.WorkflowID != 0 {
		return db.WriterWorkflow, nil
	}
	user, err := db.NewUsersStore(tx).GetByID(ctx, writer.UserID)
	if err != nil && !errors.Is(err, db.ErrUserNotFound) {
		return "", errors.Wrap(err, "get writer")
	}
	if user != nil && user.IsBot() {
		return db.WriterBot, nil
	}
	return db.WriterHuman, nil
}

// checkWriters rejects the record changes collected since the last call if any of them changes a field its writer can not write.
// The writes of the server itself and the fields added by the same transaction are not restricted.
func (h *Hub) checkWriters(ctx context.Context, tx *gorm.DB, e *txEvents) error {
	if e == nil {
		return nil
	}
	pending := lo.Filter(e.pending[e.checked:], func(p *pendingEvent, _ int) bool {
		return p.record != nil && p.record.Kind != RecordDeleted && !p.origin.Writer().IsZero()
	})
	e.checked = len(e.pending)
	// A transaction may write by more than one writer, see Batch.as.
	type key struct {
		tableID int64
		writer  db.SLRecordWriter
	}
	restricted := map[key][]*db.SLField{}
	for _, p := range pending {
		k := key{p.table.ID, p.origin.Writer()}
		fields, ok := restricted[k]
		if !ok {
			list, err := db.NewSLFieldsStore(tx).ListByTableID(ctx, p.table.ID)
			if err != nil {
				return errors.Wrap(err, "list fields")
			}
			if fields = lo.Filter(list, func(f *db.SLField, _ int) bool { return len(f.Writers) > 0 && !e.newFields[f.UID] }); len(fields) > 0 {
				kind, err := writerKind(ctx, tx, k.writer)
				if err != nil {
					return err
				}
				fields = lo.Reject(fields, func(f *db.SLField, _ int) bool { return f.WritableBy(kind) })
			}
			restricted[k] = fields
		}
		if len(fields) == 0 {
			continue
		}
		field, err := changedRestrictedField(ctx, tx, p, fields)
		if err != nil {
			return err
		}
		if field != nil {
			return &OperationError{Key: "collab::field_not_writable", Args: []interface{}{field.Label}, cause: ErrFieldNotWritable}
		}
	}
	return nil
}

// changedRestrictedField returns the first restricted field changed by the event, or nil if there is none. A new record may have the default values,
// and a record added again by undoing its deletion the values it had.
func changedRestrictedField(ctx context.Context, tx *gorm.DB, p *pendingEvent, fields []*db.SLField) (*db.SLField, error) {
	if p.record.Kind == RecordUpdated {
		field, _ := lo.Find(fields, func(f *db.SLField) bool { return lo.Contains(p.record.Fields, f.UID) })
		return field, nil
	}
	data := map[string]interface{}{}
	_ = json.Unmarshal(p.record.Record.Data, &data)
	fields = lo.Filter(fields, func(f *db.SLField, _ int) bool { return data[f.UID] != nil })
	var directory *routeutil.Directory
	if lo.ContainsBy(fields, func(f *db.SLField) bool { return f.Type == db.MemberFieldType }) {
		var err error
		if directory, err = routeutil.LoadDirectory(ctx, tx, p.table.ProjectID); err != nil {
			return nil, err
		}
	}
	fields = lo.Reject(fields, func(f *db.SLField, _ int) bool { return isDefaultValue(f, data[f.UID], directory, p.origin.UserID) })
	if len(fields) == 0 {
		return nil, nil
	}
	deleted, err := db.NewSLRecordsStore(tx).GetDeletedByUID(ctx, p.table.ID, p.record.Record.UID)
	if err != nil {
		if errors.Is(err, db.ErrSLRecordNotFound) {
			return fields[0], nil
		}
		return nil, errors.Wrap(err, "get deleted record")
	}
	restored := map[string]interface{}{}
	_ = json.Unmarshal(deleted.Data, &restored)
	field, _ := lo.Find(fields, func(f *db.SLField) bool { return !reflect.DeepEqual(data[f.UID], restored[f.UID]) })
	return field, nil
}

// isDefaultValue reports whether the value is the one a new record of the user gets in the field.
func isDefaultValue(field *db.SLField, value interface{}, directory *routeutil.Directory, userID int64) bool {
	expected := routeutil.DefaultValue(field, directory, userID)
	if field.Type == db.DateTimeFieldType {
		text, _ := value.(string)
		t, err := time.Parse(time.RFC3339, text)
		return expected != nil && err == nil && time.Since(t).Abs() <= defaultTimeTolerance
	}
	return reflect.DeepEqual(expected, value)
}

// FieldWriters checks the writers given for the field, the rejected ones return an OperationError.
func FieldWriters(kinds []db.WriterKind, hasShortcut bool) (db.FieldWriters, error) {
	writers, err := db.NewFieldWriters(kinds)
	if err != nil {
		return nil, rejectf("field::invalid_writers")
	}
	// The shortcuts are configured by the people, their results count as written by them.
	if hasShortcut && !(&db.SLField{Writers: writers}).WritableBy(db.WriterHuman) {
		return nil, rejectf("field::writers_with_shortcut")
	}
	return writers, nil
}

// setWriters changes the writers of the field, and of its peer as they hold the same links.
func (a *applier) setWriters(field *db.SLField, kinds []db.WriterKind) error {
	if !a.manageWriters && !a.pending.newFields[field.UID] {
		return rejectf("field::writers_manager_only")
	}
	// Otherwise a bot could unlock the fields restricted to the people.
	if a.origin.UserID != 0 {
		if kind, err := writerKind(a.ctx, a.tx, a.origin.Writer()); err != nil {
			return err
		} else if kind == db.WriterBot {
			return rejectf("field::writers_manager_only")
		}
	}
	writers, err := FieldWriters(kinds, field.Shortcut != nil)
	if err != nil {
		return err
	}
	store := db.NewSLFieldsStore(a.tx)
	if err := store.SetWriters(a.ctx, field.ID, writers); err != nil {
		return errors.Wrap(err, "set writers")
	}
	if field.Type != db.RelationFieldType {
		return nil
	}
	peer, target, err := a.peerOf(field)
	if err != nil || peer == nil {
		return err
	}
	if err := store.SetWriters(a.ctx, peer.ID, writers); err != nil {
		return errors.Wrap(err, "set writers of the peer field")
	}
	a.touch(target).Fields = true
	return nil
}
