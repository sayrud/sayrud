package workflow

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/wuhan005/sayrud/internal/db"
)

func TestRelationFormulas(t *testing.T) {
	out := testFormulaFixture(t, "relation_formulas.json")
	assert.Equal(t, []interface{}{
		map[string]interface{}{"uid": "recBob00000000", "title": "Bob"},
		map[string]interface{}{"uid": "recAnn00000000", "title": "Ann"},
	}, out["fldPeople01"])
}

func TestRelationCellValues(t *testing.T) {
	field := func(multiple bool) *db.SLField {
		return &db.SLField{UID: "fldPeople01", Label: "People", Type: db.RelationFieldType, Metadata: datatypes.NewJSONType[db.SLFieldMetadata](map[string]interface{}{"tableUID": "tblPeople", "multiple": multiple})}
	}
	record := map[string]interface{}{"uid": "recAnn00000000", "fields": map[string]interface{}{}}
	for _, tc := range []struct {
		value interface{}
		want  interface{}
	}{
		{"recAnn00000000", []interface{}{"recAnn00000000"}},
		{record, []interface{}{"recAnn00000000"}},
		{[]interface{}{record, "recBob00000000", " recAnn00000000 "}, []interface{}{"recAnn00000000", "recBob00000000"}},
		{"", nil},
		{[]interface{}{}, nil},
		{nil, nil},
	} {
		got, err := toCellValue(field(true), tc.value, nil)
		require.NoError(t, err, "%v", tc.value)
		assert.Equal(t, tc.want, got, "%v", tc.value)
	}
	var fieldErr *FieldValueError
	_, err := toCellValue(field(false), []interface{}{"recAnn00000000", "recBob00000000"}, nil)
	require.ErrorAs(t, err, &fieldErr)
	_, err = toCellValue(field(true), 1.0, nil)
	require.ErrorAs(t, err, &fieldErr)
	value, err := filterValue(field(true), "in", []interface{}{record, "recBob00000000"}, nil)
	require.NoError(t, err)
	assert.Equal(t, `["recAnn00000000","recBob00000000"]`, value)
	p, ok := paramForField(field(true), "k", SourceBody)
	assert.True(t, ok)
	assert.Equal(t, []string{TypeArray, TypeString}, []string{p.Type, p.ItemType})
}

// TestRelationSteps creates a record linking to another one, and reads the change made by the next step.
func TestRelationSteps(t *testing.T) {
	ctx := context.Background()
	f := newLeadFixture(t)
	fixture, _ := loadFormulaFixture(t, "relation_formulas.json")
	linkFormulaFixture(t, fixture, f.db, f.project)
	people, err := db.NewSLFieldsStore(f.db).Create(ctx, db.CreateSLFieldOptions{SLTableID: f.table.ID, Label: "People", Type: db.RelationFieldType, Metadata: map[string]interface{}{"tableUID": "tblPeople", "multiple": true}})
	require.NoError(t, err)
	score, err := db.NewSLFieldsStore(f.db).Create(ctx, db.CreateSLFieldOptions{SLTableID: f.table.ID, Label: "Score", Type: db.FormulaFieldType, Metadata: map[string]interface{}{"exp": "{" + people.UID + ".fldScore001}"}})
	require.NoError(t, err)
	x := &execution{ctx: ctx, db: f.db, hub: f.hub, project: f.project, tables: map[string]*tableInfo{}, scope: Scope{"run": map[string]interface{}{"time": "2026-01-01T00:00:00Z"}}}
	constant := func(v interface{}) Value {
		raw, err := json.Marshal(v)
		require.NoError(t, err)
		return Value{Kind: ValueConst, Const: raw}
	}
	recordFields := func(out interface{}) map[string]interface{} {
		return out.(map[string]interface{})["record"].(map[string]interface{})["fields"].(map[string]interface{})
	}

	created, err := x.write(&Step{ID: "create", Type: StepCreate, Config: &WriteConfig{TableUID: f.table.UID, Fields: []FieldValue{{FieldUID: people.UID, Value: constant("recBob00000000")}}}})
	require.NoError(t, err)
	assert.Equal(t, []interface{}{map[string]interface{}{"uid": "recBob00000000", "title": "Bob"}}, recordFields(created)[people.UID])
	assert.Equal(t, 2.5, recordFields(created)[score.UID])

	bob := constant("recBob00000000")
	_, err = x.write(&Step{ID: "update", Type: StepUpdate, Config: &WriteConfig{TableUID: "tblPeople", RecordUID: &bob, Fields: []FieldValue{{FieldUID: "fldScore001", Value: constant(4)}}}})
	require.NoError(t, err)
	found, err := x.query(&Step{ID: "query", Type: StepQuery, Config: &QueryConfig{TableUID: f.table.UID, Filters: []Filter{{FieldUID: people.UID, Op: "eq", Value: &bob}}}})
	require.NoError(t, err)
	require.Equal(t, 1, found.(map[string]interface{})["count"])
	first := found.(map[string]interface{})["first"].(map[string]interface{})["fields"].(map[string]interface{})
	assert.Equal(t, 4.0, first[score.UID], "the linked record is read again")

	_, err = x.write(&Step{ID: "missing", Type: StepCreate, Config: &WriteConfig{TableUID: f.table.UID, Fields: []FieldValue{{FieldUID: people.UID, Value: constant("recNobody00000")}}}})
	assert.ErrorContains(t, err, "linked record does not exist")
}
