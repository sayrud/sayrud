package routeutil

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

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
