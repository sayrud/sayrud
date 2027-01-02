package workflow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/wuhan005/sayrud/internal/db"
)

func TestTextFormulas(t *testing.T) {
	out := testFormulaFixture(t, "text_formulas.json")

	assert.Equal(t, "# Plan\n- first", out["fldNotes001"])
	assert.Equal(t, map[string]interface{}{"url": "https://example.com/a", "title": "Docs"}, out["fldLink0001"])
	assert.NotContains(t, out, "fldLink0002")
	assert.Equal(t, map[string]interface{}{"url": "https://example.com", "title": ""}, displayValue(&db.SLField{Type: db.URLFieldType}, map[string]interface{}{"url": "https://example.com"}, nil), "the title can always be referenced")
}

func TestTextCellValues(t *testing.T) {
	notes := &db.SLField{UID: "fldNotes001", Label: "Notes", Type: db.LongTextFieldType, Metadata: datatypes.NewJSONType[db.SLFieldMetadata](map[string]interface{}{"default": "- [ ] todo"})}
	link := &db.SLField{UID: "fldLink0001", Label: "Link", Type: db.URLFieldType}

	got, err := toCellValue(notes, []interface{}{"a", 1.0}, nil)
	require.NoError(t, err)
	assert.Equal(t, `["a",1]`, got)
	values := map[string]interface{}{}
	newTableInfo(&db.SLTable{}, []*db.SLField{notes, link}).applyDefaults(values)
	assert.Equal(t, map[string]interface{}{"fldNotes001": "- [ ] todo"}, values)

	for _, tc := range []struct {
		value interface{}
		want  interface{}
	}{
		{"https://example.com", map[string]interface{}{"url": "https://example.com"}},
		{"[Docs](https://example.com)", map[string]interface{}{"url": "https://example.com", "title": "Docs"}},
		{map[string]interface{}{"url": "https://example.com", "title": ""}, map[string]interface{}{"url": "https://example.com"}},
		{" ", nil},
		{map[string]interface{}{"url": "", "title": ""}, nil},
	} {
		got, err := toCellValue(link, tc.value, nil)
		require.NoError(t, err, "%v", tc.value)
		assert.Equal(t, tc.want, got, "%v", tc.value)
	}
	for _, value := range []interface{}{"example", "javascript:alert(1)", 1.0, []interface{}{"https://example.com"}} {
		_, err := toCellValue(link, value, nil)
		var fieldErr *FieldValueError
		require.ErrorAs(t, err, &fieldErr, "%v", value)
	}

	assert.True(t, WritableField(notes))
	assert.True(t, WritableField(link))
	value, err := filterValue(link, "in", []interface{}{"https://a.example.com", map[string]interface{}{"url": "https://b.example.com", "title": "B"}}, nil)
	require.NoError(t, err)
	assert.Equal(t, `["https://a.example.com","https://b.example.com"]`, value, "links are compared by their addresses")
	for _, field := range []*db.SLField{notes, link} {
		p, ok := paramForField(field, "k", SourceBody)
		assert.True(t, ok)
		assert.Equal(t, TypeString, p.Type)
	}
}
