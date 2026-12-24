package route

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/db"
)

// TestLongTextAndURLFields writes and reads the values by the REST API and by MCP.
func TestLongTextAndURLFields(t *testing.T) {
	f := newMCPFixture(t)
	notes := f.addField("Notes", db.LongTextFieldType, nil)
	link := f.addField("Link", db.URLFieldType, nil)
	records := f.base + "/tables/" + f.table.UID + "/records"

	body, err := json.Marshal(args{"data": args{notes.UID: "# Plan\n\n- first", link.UID: "[PR 42](https://github.com/acme/app/pull/42)"}})
	require.NoError(t, err)
	response := call(t, f.router, f.token, http.MethodPost, records, string(body))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var created struct {
		Data struct {
			UID  string
			Data map[string]interface{}
		}
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &created))
	stored := map[string]interface{}{notes.UID: "# Plan\n\n- first", link.UID: map[string]interface{}{"url": "https://github.com/acme/app/pull/42", "title": "PR 42"}}
	assert.Equal(t, stored, created.Data.Data)

	// The value read can be written back as is.
	body, err = json.Marshal(args{"data": created.Data.Data})
	require.NoError(t, err)
	response = call(t, f.router, f.token, http.MethodPut, records+"/"+created.Data.UID, string(body))
	require.Equal(t, http.StatusNoContent, response.Code, response.Body.String())
	response = call(t, f.router, f.token, http.MethodPost, records, `{"data":{"`+link.UID+`":"javascript:alert(1)"}}`)
	assert.Equal(t, http.StatusBadRequest, response.Code)
	assert.Contains(t, response.Body.String(), "Field type mismatch")

	c := f.connect(f.botAll)
	record := c.createRecord(args{link.UID: "https://example.com/docs", notes.UID: "text"})
	assert.Equal(t, map[string]interface{}{"url": "https://example.com/docs"}, record.Data[link.UID])
	assert.Equal(t, `Field type mismatch (field "Link")`, c.fail("create_record", args{"data": args{link.UID: "docs"}, "idempotencyKey": newKey()}))
	var found mcpRecords
	c.call("query_records", args{"filter": []args{{"fieldUID": link.UID, "operation": "like", "value": "pr 42"}}}, &found)
	require.Len(t, found.Records, 1)
	assert.Equal(t, stored, found.Records[0].Data)

	// The events and the timeline read by the agents show the address along with the title.
	var timeline struct{ Items []struct{ Summary string } }
	c.call("update_record", args{"recordUID": record.UID, "data": args{link.UID: args{"url": "https://example.com/docs", "title": "Docs"}}, "idempotencyKey": newKey()}, &mcpRecordResult{})
	c.call("get_record_timeline", args{"recordUID": record.UID}, &timeline)
	require.Len(t, timeline.Items, 2)
	assert.Contains(t, []string{timeline.Items[0].Summary, timeline.Items[1].Summary}, "Link: https://example.com/docs → [Docs](https://example.com/docs)")
}
