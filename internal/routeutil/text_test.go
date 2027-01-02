package routeutil

import (
	"context"
	"fmt"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"gorm.io/datatypes"

	"github.com/wuhan005/sayrud/internal/db"
)

func TestFormatNumber(t *testing.T) {
	for _, tc := range []struct {
		value  float64
		format string
		want   string
	}{
		{1234.5, "0", "1235"},
		{1234.5, "0.00", "1234.50"},
		{1234567.891, "0,000.00", "1,234,567.89"},
		{0.125, "0.00%", "12.50%"},
		{-1000, "¥0,000.00", "-¥1,000.00"},
		{3, "", "3"},
	} {
		assert.Equal(t, tc.want, FormatNumber(tc.value, tc.format), "%v %q", tc.value, tc.format)
	}
}

func TestRecordTitlesOfOtherFields(t *testing.T) {
	d := (&Directory{}).WithRecords(context.Background(), nil, 1)
	assert.Equal(t, []string{"rec1"}, d.RecordTitles(&db.SLField{Type: db.TextFieldType}, []interface{}{"rec1"}), "only a relation links to records")
}

// A record may be linked by thousands of others, whose titles take time in proportion to their number.
func TestRecordTitlesOfManyLinks(t *testing.T) {
	const n = 4000
	field := &db.SLField{Type: db.RelationFieldType, Metadata: datatypes.NewJSONType[db.SLFieldMetadata](db.RelationMetadata{TableUID: "tbl", Multiple: true}.Map())}
	linked := &titledTable{id: 1, fields: []*db.SLField{{UID: "fldTitle000", Type: db.TextFieldType}}, records: map[string]*db.SLRecord{}}
	value := make([]interface{}, n)
	for i := range value {
		uid := fmt.Sprintf("rec%011d", i)
		value[i], linked.records[uid] = uid, &db.SLRecord{UID: uid, Data: []byte(fmt.Sprintf(`{"fldTitle000":"Task %d"}`, i))}
	}
	linked.records["rec00000000001"] = nil
	d := (&Directory{}).WithRecords(context.Background(), nil, 1)
	d.records.tables["tbl"] = linked

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	titles := d.RecordTitles(field, value)
	runtime.ReadMemStats(&after)
	assert.Equal(t, []string{"Task 0", "rec00000000001", "Task 2"}, titles[:3], "a missing record is called by its UID")
	assert.Len(t, titles, n)
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(20<<20))
}
