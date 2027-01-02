package routeutil

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/db"
)

func TestURLValues(t *testing.T) {
	link := &db.SLField{UID: "fldLink0001", Label: "Link", Type: db.URLFieldType}
	notes := &db.SLField{UID: "fldNotes001", Label: "Notes", Type: db.LongTextFieldType}
	validator := NewRecordValidator([]*db.SLField{link, notes})
	value := func(address string, title ...string) map[string]interface{} {
		v := map[string]interface{}{"url": address}
		if len(title) > 0 {
			v["title"] = title[0]
		}
		return v
	}

	for _, tc := range []struct {
		name  string
		given interface{}
		want  interface{}
	}{
		{"address", "https://example.com", value("https://example.com")},
		{"address with spaces around", " HTTP://example.com/a?b=c#d \n", value("HTTP://example.com/a?b=c#d")},
		{"address without a scheme", "www.example.com/a", value("https://www.example.com/a")},
		{"Markdown link", "[PR [42] fix](https://example.com/(a))", value("https://example.com/(a)", "PR [42] fix")},
		{"object", value("https://example.com", "Docs"), value("https://example.com", "Docs")},
		{"object with an untidy title", value(" https://example.com ", " two\n lines "), value("https://example.com", "two lines")},
		{"object with an empty title", value("https://example.com", " "), value("https://example.com")},
		{"object with a null title", map[string]interface{}{"url": "https://example.com", "title": nil}, value("https://example.com")},
		{"blank text", "  ", nil},
		{"object without an address", value("", "Docs"), nil},
		{"null", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := validator.Validate(map[string]interface{}{link.UID: tc.given})
			require.NoError(t, err)
			if tc.want == nil {
				assert.Empty(t, data)
				return
			}
			assert.Equal(t, map[string]interface{}{link.UID: tc.want}, data)
			assert.True(t, CheckValue(link, tc.want), "the result can be stored as is")
		})
	}

	for name, invalid := range map[string]interface{}{
		"other scheme":             "javascript:alert(1)",
		"other scheme in a link":   "[x](javascript:alert(1))",
		"other scheme in object":   value("ftp://example.com"),
		"no host":                  "https:///path",
		"space":                    "https://example.com/a b",
		"text around":              "see https://example.com",
		"too long":                 "https://example.com/" + strings.Repeat("a", maxURLLength),
		"title too long":           value("https://example.com", strings.Repeat("a", maxURLTitleLength+1)),
		"title of another type":    map[string]interface{}{"url": "https://example.com", "title": 1.0},
		"unknown property":         map[string]interface{}{"url": "https://example.com", "target": "_self"},
		"address of another type":  map[string]interface{}{"url": 1.0},
		"value of another type":    1.0,
		"list":                     []interface{}{"https://example.com"},
		"object without an adress": map[string]interface{}{"title": "Docs"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := validator.Validate(map[string]interface{}{link.UID: invalid})
			assert.ErrorIs(t, err, ErrFieldTypeMismatch)
		})
	}

	// The changesets carry the stored form only.
	data, dropped := validator.Normalize(map[string]interface{}{link.UID: value("https://example.com", "Docs"), notes.UID: "# Title\n\ntext"})
	assert.False(t, dropped)
	assert.Equal(t, map[string]interface{}{link.UID: value("https://example.com", "Docs"), notes.UID: "# Title\n\ntext"}, data)
	for _, untidy := range []interface{}{"https://example.com", value("https://example.com", ""), value("https://example.com", "two\nlines")} {
		data, dropped = validator.Normalize(map[string]interface{}{link.UID: untidy})
		assert.True(t, dropped, "%v", untidy)
		assert.Empty(t, data, "%v", untidy)
	}
	assert.False(t, CheckValue(notes, 1.0))
}

func TestURLText(t *testing.T) {
	for _, v := range []interface{}{
		map[string]interface{}{"url": "https://example.com"},
		map[string]interface{}{"url": "https://example.com/(a)", "title": "A (b) [c]"},
	} {
		assert.Equal(t, v, ParseURL(URLText(v)))
	}
	assert.Equal(t, "[Docs](https://example.com)", URLText(map[string]interface{}{"url": "https://example.com", "title": "Docs"}))
	assert.Empty(t, URLText(nil))
	assert.Nil(t, ParseURL("Docs"))
	assert.Nil(t, ParseURL(""))
}
