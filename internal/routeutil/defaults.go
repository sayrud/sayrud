package routeutil

import (
	"time"

	"github.com/samber/lo"

	"github.com/wuhan005/sayrud/internal/db"
)

// DefaultValue returns the value which a new record gets in the field, nil if there is none. The members who left are skipped,
// and userID is the user creating the record, 0 if it is created by a workflow.
func DefaultValue(field *db.SLField, directory *Directory, userID int64) interface{} {
	metadata, _ := field.Metadata.Data().(map[string]interface{})
	value := metadata["default"]
	switch field.Type {
	case db.TextFieldType, db.LongTextFieldType, db.NumberFieldType, db.SingleSelectFieldType, db.MultiSelectFieldType:
	case db.DateTimeFieldType:
		if value != "now" {
			return nil
		}
		value = time.Now().UTC().Format(time.RFC3339)
	case db.MemberFieldType:
		value = defaultMembers(db.MemberOf(field), directory, userID)
	default:
		return nil
	}
	if !IsStoredValue(field, value) || !CheckValue(field, value) {
		return nil
	}
	return value
}

func defaultMembers(member db.MemberMetadata, directory *Directory, userID int64) []interface{} {
	ids := []interface{}{}
	for _, item := range member.Default {
		id, _ := memberID(item)
		if item == db.MeFilterValue {
			id = userID
		}
		user := directory.User(id)
		if user != nil && directory.IsMember(id) && (user.IsBot() || !member.BotsOnly) {
			ids = append(ids, float64(id))
		}
	}
	return lo.Uniq(ids)
}
