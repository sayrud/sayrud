package route

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/sso"
	"github.com/wuhan005/sayrud/internal/workflow"
)

func TestCredentialRequests(t *testing.T) {
	sso.SetKey([]byte("0123456789abcdef0123456789abcdef"))
	t.Cleanup(func() { sso.SetKey(nil) })
	ctx := context.Background()
	f := newMCPFixture(t)
	settings, err := db.Settings.GetSystem(ctx)
	require.NoError(t, err)
	settings.NetworkAllowlist = []string{"127.0.0.1"}
	require.NoError(t, db.Settings.SaveSystem(ctx, *settings))
	var requests atomic.Int32
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = fmt.Fprintf(w, "%s %s as %s%s", r.Method, r.URL.Path, r.Header.Get("Authorization"), strings.Repeat(".", 40<<10))
	}))
	t.Cleanup(service.Close)

	// The managers save the credential in the web app.
	session := "session:" + f.session
	credentials := f.base + "/credentials"
	create := func(body args) string {
		t.Helper()
		raw, _ := json.Marshal(body)
		response := call(t, f.router, session, http.MethodPost, credentials, string(raw))
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		assert.NotContains(t, response.Body.String(), "top-secret")
		var created struct{ Data dto.Credential }
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &created))
		return created.Data.UID
	}
	other, err := db.Users.CreateBot(ctx, "other", f.owner.ID)
	require.NoError(t, err)
	require.NoError(t, db.ProjectMembers.Set(ctx, f.project.ID, other.ID, db.ProjectRoleEditor))
	config := args{"auth": "bearer", "hosts": "127.0.0.1", "methods": []string{"GET", "POST"}, "scheme": "any", "bots": []int64{f.bot.ID}}
	secret := args{"token": "top-secret"}
	uid := create(args{"type": "http", "name": "Tracker", "data": config, "secrets": secret})
	create(args{"type": "http", "name": "Of the other", "data": lo.Assign(config, args{"bots": []int64{other.ID}}), "secrets": secret})
	forPerson := create(args{"type": "http", "name": "Of a person", "data": lo.Assign(config, args{"bots": []int64{f.owner.ID}}), "secrets": secret})
	smtp := create(args{"type": "smtp", "name": "Mail", "data": args{"host": "smtp.example.com", "port": 465, "security": "tls", "fromAddress": "a@example.com"}, "secrets": args{"password": "top-secret"}})

	for name, data := range map[string]args{
		"too many hosts": {"data": lo.Assign(config, args{"hosts": strings.Join(lo.Times(51, func(i int) string { return fmt.Sprintf("h%d.example.com", i) }), " ")}), "secrets": secret},
		"a blank secret": {"data": config, "secrets": args{"token": "  "}},
	} {
		raw, _ := json.Marshal(lo.Assign(args{"type": "http", "name": "Refused"}, data))
		assert.Equal(t, http.StatusBadRequest, call(t, f.router, session, http.MethodPost, credentials, string(raw)).Code, name)
	}

	c, record := f.connect(f.botAll), f.createRecord(f.token, "ship it")
	var listed struct {
		Credentials []struct {
			UID, Name      string
			Hosts, Methods []string
		}
	}
	c.call("list_credentials", nil, &listed)
	require.Len(t, listed.Credentials, 1, "only the ones the bot can use")
	assert.Equal(t, uid, listed.Credentials[0].UID)
	assert.Equal(t, []string{"127.0.0.1"}, listed.Credentials[0].Hosts)

	// The bot sends a request, and a retry with the same key only repeats the result.
	request := args{"recordUID": record, "credentialUID": uid, "method": "POST", "url": service.URL + "/issues?token=private", "body": `{"title":"x"}`, "idempotencyKey": newKey()}
	var sent struct {
		Result   workflow.ProxyResponse
		Replayed bool
	}
	c.call("send_http_request", request, &sent)
	assert.Equal(t, http.StatusOK, sent.Result.Status)
	assert.True(t, strings.HasPrefix(sent.Result.Body, "POST /issues as Bearer ***..."), sent.Result.Body[:60])
	assert.Len(t, sent.Result.Body, 32<<10)
	assert.True(t, sent.Result.Truncated)
	c.call("send_http_request", request, &sent)
	assert.True(t, sent.Replayed)
	assert.Equal(t, int32(1), requests.Load())

	// The REST API is the same with the whole body. A request to a dead address is recorded as well.
	send := func(token, credential string, body args) (int, workflow.ProxyResponse, string) {
		t.Helper()
		raw, _ := json.Marshal(lo.Assign(args{"tableUID": f.table.UID, "recordUID": record, "url": service.URL + "/me"}, body))
		response := call(t, f.router, token, http.MethodPost, credentials+"/"+credential+"/requests", string(raw))
		var out struct{ Data workflow.ProxyResponse }
		_ = json.Unmarshal(response.Body.Bytes(), &out)
		return response.Code, out.Data, response.Body.String()
	}
	code, response, raw := send(f.botAll, uid, nil)
	require.Equal(t, http.StatusOK, code, raw)
	assert.True(t, strings.HasPrefix(response.Body, "GET /me as Bearer ***..."))
	assert.Greater(t, len(response.Body), 40<<10)
	service.Close()
	code, response, raw = send(f.botAll, uid, nil)
	require.Equal(t, http.StatusOK, code, raw)
	assert.Zero(t, response.Status)
	assert.NotEmpty(t, response.Error)

	otherToken := f.tokenOf(other, allScopes)
	// Neither the records of other projects nor the ones of other tables are the task.
	elsewhere, err := db.SLTables.Create(ctx, f.projects[1].ID, db.CreateSLTableOptions{Name: "Elsewhere"})
	require.NoError(t, err)
	foreign, err := db.SLRecords.Create(ctx, elsewhere.ID, json.RawMessage(`{}`), db.SLRecordWriter{})
	require.NoError(t, err)
	sibling, err := db.SLTables.Create(ctx, f.project.ID, db.CreateSLTableOptions{Name: "Sibling"})
	require.NoError(t, err)
	for name, tc := range map[string]struct {
		token, credential string
		body              args
		code              int
		message           string
	}{
		"another bot":     {otherToken, uid, nil, http.StatusForbidden, "You can not use the credential"},
		"a chosen person": {f.token, forPerson, nil, http.StatusForbidden, "You can not use the credential"},
		"a person":        {f.token, uid, nil, http.StatusForbidden, "You can not use the credential"},
		"read only":       {f.tokenOf(f.bot, []db.AccessTokenScope{db.AccessTokenScopeRead}), uid, nil, http.StatusForbidden, "write"},
		"another type":    {f.botAll, smtp, nil, http.StatusBadRequest, "The credential is not for sending requests"},
		"another host":    {f.botAll, uid, args{"url": "https://example.com"}, http.StatusBadRequest, "The credential is not for the host example.com"},
		"another method":  {f.botAll, uid, args{"method": "DELETE"}, http.StatusBadRequest, "does not allow the method DELETE, only GET, POST"},
		"no task":         {f.botAll, uid, args{"recordUID": "rec"}, http.StatusNotFound, "The record does not exist"},
		"no table":        {f.botAll, uid, args{"tableUID": "tbl"}, http.StatusNotFound, "The record does not exist"},
		"another project": {f.botAll, uid, args{"tableUID": elsewhere.UID, "recordUID": foreign.UID}, http.StatusNotFound, "The record does not exist"},
		"another table":   {f.botAll, uid, args{"tableUID": sibling.UID}, http.StatusNotFound, "The record does not exist"},
		"no credential":   {f.botAll, "crd", nil, http.StatusNotFound, "The credential does not exist"},
		"no address":      {f.botAll, uid, args{"url": ""}, http.StatusBadRequest, "Give an address"},
		"reserved header": {f.botAll, uid, args{"headers": args{"Cookie": "a=b"}}, http.StatusBadRequest, "The header Cookie can not be set"},
	} {
		code, _, raw := send(tc.token, tc.credential, tc.body)
		assert.Equal(t, tc.code, code, name)
		assert.Contains(t, raw, tc.message, name)
	}
	assert.Contains(t, f.connect(otherToken).fail("send_http_request", lo.Assign(request, args{"idempotencyKey": newKey()})), "You can not use the credential")
	assert.Equal(t, "The credential does not exist", c.fail("send_http_request", lo.Assign(request, args{"idempotencyKey": newKey(), "credentialUID": "crd"})))
	outside, err := db.Credentials.Create(ctx, db.CreateCredentialOptions{ProjectID: f.projects[1].ID, Type: "http", Name: "Outside", Data: []byte(fmt.Sprintf(`{"bots":[%d]}`, f.bot.ID))})
	require.NoError(t, err)
	assert.Equal(t, "The credential does not exist", c.fail("send_http_request", lo.Assign(request, args{"idempotencyKey": newKey(), "credentialUID": outside.UID})))

	// The managers see who has used it for what, only what was really sent.
	uses := call(t, f.router, session, http.MethodGet, credentials+"/"+uid+"/uses", "")
	require.Equal(t, http.StatusOK, uses.Code, uses.Body.String())
	assert.NotContains(t, uses.Body.String(), "private", "the values of the query are not kept")
	var page struct{ Data dto.ListCredentialUsesResp }
	require.NoError(t, json.Unmarshal(uses.Body.Bytes(), &page))
	require.Len(t, page.Data.Items, 3)
	first := page.Data.Items[2]
	assert.Equal(t, []interface{}{f.bot.ID, f.table.UID, record, "ship it", "POST", service.URL + "/issues?token=", 200, ""},
		[]interface{}{first.UserID, first.TableUID, first.RecordUID, first.Title, first.Method, first.URL, first.Status, first.Error})
	assert.NotNil(t, first.FinishedAt)
	assert.NotEmpty(t, page.Data.Items[0].Error)
	require.Equal(t, http.StatusNoContent, call(t, f.router, f.token, http.MethodDelete, f.base+"/tables/"+f.table.UID+"/records/"+record, "").Code)
	uses = call(t, f.router, session, http.MethodGet, fmt.Sprintf("%s/%s/uses?cursor=%d", credentials, uid, page.Data.Items[1].ID), "")
	require.NoError(t, json.Unmarshal(uses.Body.Bytes(), &page))
	require.Len(t, page.Data.Items, 1)
	assert.Empty(t, page.Data.Items[0].Title, "the record is deleted")
	assert.Equal(t, http.StatusBadRequest, call(t, f.router, session, http.MethodGet, credentials+"/"+uid+"/uses?cursor=x", "").Code)
	assert.Equal(t, http.StatusForbidden, call(t, f.router, f.botAll, http.MethodGet, credentials+"/"+uid+"/uses", "").Code, "a bot is no manager")
}
