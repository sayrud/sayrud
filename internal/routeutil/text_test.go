package routeutil

import (
	"testing"

	"github.com/stretchr/testify/assert"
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
