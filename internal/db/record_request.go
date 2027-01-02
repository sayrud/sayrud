package db

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
)

// Limits of the actions of a field.
const (
	maxFieldActions       = 10
	maxFieldActionName    = 50
	maxFieldActionConfirm = 200
	maxFieldActionUID     = 32
)

// FieldAction is a button of a single select field, by which a person asks the writer of the field for something, e.g. to stop a task. They are stored in the
// metadata as `{"actions": [...]}`.
type FieldAction struct {
	// UID is unique in the field.
	UID string `json:"uid"`
	// Name is the label shown on the action button.
	Name string `json:"name"`
	// Icon is one of the icons known by the web app.
	Icon string `json:"icon,omitempty"`
	// Confirm is the question asked before, empty to ask nothing.
	Confirm string `json:"confirm,omitempty"`
	// Options are the UIDs of the options of the field with which the action is offered, empty for all the records.
	Options []string `json:"options,omitempty"`
}

// ErrInvalidFieldActions means the actions in the metadata of a field are malformed, too many, not unique or too long.
var ErrInvalidFieldActions = errors.New("invalid actions of the field")

// ActionsOf returns the actions of the field, only the single select fields have any.
func ActionsOf(field *SLField) []FieldAction {
	if field.Type != SingleSelectFieldType {
		return nil
	}
	metadata, _ := field.Metadata.Data().(map[string]interface{})
	actions, _ := fieldActions(metadata)
	return actions
}

func fieldActions(metadata map[string]interface{}) ([]FieldAction, error) {
	if metadata["actions"] == nil {
		return nil, nil
	}
	raw, err := json.Marshal(metadata["actions"])
	if err != nil {
		return nil, errors.Wrap(err, "encode actions")
	}
	var actions []FieldAction
	return actions, errors.Wrap(json.Unmarshal(raw, &actions), "decode actions")
}

// CheckFieldActions returns ErrInvalidFieldActions unless the actions in the metadata are valid, there may be none.
func CheckFieldActions(metadata SLFieldMetadata) error {
	md, _ := metadata.(map[string]interface{})
	actions, err := fieldActions(md)
	if err != nil || len(actions) > maxFieldActions || len(lo.UniqBy(actions, func(a FieldAction) string { return a.UID })) < len(actions) {
		return ErrInvalidFieldActions
	}
	for _, a := range actions {
		if a.UID == "" || len(a.UID) > maxFieldActionUID || len(a.Icon) > maxFieldActionUID || strings.TrimSpace(a.Name) == "" ||
			utf8.RuneCountInString(a.Name) > maxFieldActionName || utf8.RuneCountInString(a.Confirm) > maxFieldActionConfirm {
			return ErrInvalidFieldActions
		}
	}
	return nil
}

// RecordRequest is what has been asked of the writer of a field for a record, and not been answered yet.
type RecordRequest struct {
	// FieldUID is the field asked about.
	FieldUID string `json:"fieldUID"`
	// ActionUID is the action of the field, absent if another value is asked for.
	ActionUID string `json:"actionUID,omitempty"`
	// Value is the value asked for, absent for an action.
	Value interface{} `json:"value,omitempty"`
	// Name is the name of the action or the text of the value when asked.
	Name string `json:"name"`
	// By is who asks.
	By SLRecordWriter `json:"by"`
	// CreatedAt records when the action or value was requested.
	CreatedAt time.Time `json:"createdAt"`
} // @name RecordRequest
