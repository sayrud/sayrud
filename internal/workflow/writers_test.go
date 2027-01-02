package workflow

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/db"
)

func TestFieldWriters(t *testing.T) {
	ctx := context.Background()
	f := newLeadFixture(t)
	fields := db.NewSLFieldsStore(f.db)
	approval, err := fields.Create(ctx, db.CreateSLFieldOptions{SLTableID: f.table.ID, Label: "Approval", Type: db.TextFieldType, Metadata: map[string]interface{}{"default": "pending"}, Writers: db.FieldWriters{db.WriterHuman}})
	require.NoError(t, err)
	assert.False(t, WritableField(approval))

	step := Step{ID: "create", Type: StepCreate, Config: &WriteConfig{TableUID: f.table.UID, Fields: []FieldValue{{FieldUID: f.name.UID, Value: Value{Kind: ValueConst, Const: json.RawMessage(`"Ann"`)}}}}}
	x := &execution{ctx: ctx, db: f.db, hub: f.hub, project: f.project, tables: map[string]*tableInfo{}, scope: Scope{"run": map[string]interface{}{"time": "2026-01-01T00:00:00Z"}}}
	x.origin.WorkflowID = f.api.ID
	created, err := x.write(&step)
	require.NoError(t, err)
	assert.Equal(t, "pending", created.(map[string]interface{})["record"].(map[string]interface{})["fields"].(map[string]interface{})[approval.UID], "a new record still gets the default value")

	config := step.Config.(*WriteConfig)
	config.Fields = append(config.Fields, FieldValue{FieldUID: approval.UID, Value: Value{Kind: ValueConst, Const: json.RawMessage(`"approved"`)}})
	_, err = x.write(&step)
	var fieldErr *FieldValueError
	require.ErrorAs(t, err, &fieldErr)

	spec := *f.spec
	spec.Steps = append([]Step{step}, spec.Steps...)
	issues, err := Check(ctx, f.db, f.project, &spec)
	require.NoError(t, err)
	assert.Contains(t, issues, Issue{Code: "step.field_not_writable", Target: "step:create", Args: map[string]string{"field": "Approval"}})
}
