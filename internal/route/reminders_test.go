package route

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/workflow"
)

// The web app creates and publishes the reminders of a new task table with these two requests.
func TestReminderWorkflows(t *testing.T) {
	f := newMCPFixture(t)
	send := func(method, path string, body, out interface{}) (int, string) {
		t.Helper()
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		response := call(t, f.router, f.token, method, f.base+path, string(raw), "Accept-Language", "en")
		if out != nil && response.Code == http.StatusOK {
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &struct{ Data interface{} }{out}), response.Body.String())
		}
		return response.Code, response.Body.String()
	}
	reminder := func(template string) args {
		return args{"name": "Reminder", "triggerType": "date_reached", "template": template, "tableUID": f.table.UID}
	}

	code, body := send(http.MethodPost, "/workflows", reminder("task_stalled"), nil)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body, "The table lacks fields of the template")

	stages := args{"options": []args{{"uid": "optWorking", "name": "Working"}, {"uid": "optReview", "name": "Review"}}}
	code, body = send(http.MethodPost, "/tables/"+f.table.UID+"/fields", args{"fields": []args{
		{"label": "Stage", "type": "single_select", "metadata": stages, "role": "stage"},
		{"label": "Last progress", "type": "datetime", "metadata": args{"with_time": true, "default": "now"}, "role": "progress_at"},
	}}, nil)
	require.Equal(t, http.StatusOK, code, body)
	for template, text := range map[string]string{
		"task_stalled": "{{trigger.record.responsible}} This task has made no progress for a while. Please check whether it needs you.",
		"task_waiting": "{{trigger.record.responsible}} This task is still waiting for you.",
	} {
		var wf dto.Workflow
		code, body = send(http.MethodPost, "/workflows", reminder(template), &wf)
		require.Equal(t, http.StatusOK, code, body)
		var spec workflow.Spec
		raw, err := json.Marshal(wf.Draft)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &spec))
		assert.Equal(t, text, spec.Steps[0].Config.(*workflow.CommentConfig).Body.Template)
		var published struct{ Workflow *dto.Workflow }
		code, body = send(http.MethodPost, "/workflows/"+wf.UID+"/publish", args{"draftVersion": wf.DraftVersion}, &published)
		require.Equal(t, http.StatusOK, code, body)
		assert.True(t, published.Workflow.Enabled)
	}
}
