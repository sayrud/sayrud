package db

import (
	"database/sql/driver"
	"encoding/json"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
)

// WriterKind is a kind of the writers which the values of a field can be restricted to.
type WriterKind string // @name WriterKind

const (
	WriterHuman    WriterKind = "human"
	WriterBot      WriterKind = "bot"
	WriterWorkflow WriterKind = "workflow"
)

// WriterKinds are all the kinds of writers, in the order shown to the users.
var WriterKinds = []WriterKind{WriterHuman, WriterBot, WriterWorkflow}

// FieldWriters are the kinds of the writers of a field, empty means everyone who can edit the records.
type FieldWriters []WriterKind

// ErrInvalidFieldWriters means there is an unknown kind of writers, or none at all.
var ErrInvalidFieldWriters = errors.New("invalid writers of the field")

// NewFieldWriters checks the kinds, and returns them in order. All the kinds are the same as no restriction.
func NewFieldWriters(kinds []WriterKind) (FieldWriters, error) {
	if len(kinds) == 0 || !lo.Every(WriterKinds, kinds) {
		return nil, ErrInvalidFieldWriters
	}
	writers := lo.Filter(WriterKinds, func(kind WriterKind, _ int) bool { return lo.Contains(kinds, kind) })
	if len(writers) == len(WriterKinds) {
		return nil, nil
	}
	return writers, nil
}

// Value implements driver.Valuer, no restriction is saved as NULL.
func (w FieldWriters) Value() (driver.Value, error) {
	if len(w) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal([]WriterKind(w))
	return string(raw), err
}

// Scan implements sql.Scanner.
func (w *FieldWriters) Scan(src interface{}) error {
	*w = nil
	switch v := src.(type) {
	case nil:
		return nil
	case []byte:
		return json.Unmarshal(v, (*[]WriterKind)(w))
	case string:
		return json.Unmarshal([]byte(v), (*[]WriterKind)(w))
	default:
		return errors.Newf("unexpected type %T", src)
	}
}

// WritableBy reports whether the writers of the kind can change the values of the field.
func (slField *SLField) WritableBy(kind WriterKind) bool {
	return len(slField.Writers) == 0 || lo.Contains(slField.Writers, kind)
}
