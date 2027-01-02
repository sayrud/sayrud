package route

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/sso"
)

func TestInbox(t *testing.T) {
	ctx := context.Background()
	f := newEventsFixture(t)
	ann, err := db.Users.Create(ctx, db.CreateUserOptions{Email: "ann@example.com", UserName: "ann"})
	require.NoError(t, err)
	require.NoError(t, db.ProjectMembers.Set(ctx, f.project.ID, ann.ID, db.ProjectRoleViewer))
	session, err := db.UserSessions.Create(ctx, db.CreateUserSessionOptions{UserID: ann.ID, TTL: time.Hour})
	require.NoError(t, err)
	_, token, err := db.AccessTokens.Create(ctx, db.CreateAccessTokenOptions{UserID: ann.ID, Name: "all", Scopes: allScopes})
	require.NoError(t, err)
	send := func(auth, method, path string, body, out interface{}) int {
		t.Helper()
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		response := call(t, f.router, auth, method, path, string(raw))
		if out != nil {
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &struct{ Data interface{} }{out}))
		}
		return response.Code
	}
	signedIn := "session:" + session
	list := func(query string) (dto.InboxResp, []string) {
		t.Helper()
		var inbox dto.InboxResp
		send(signedIn, http.MethodGet, "/_/inbox"+query, nil, &inbox)
		return inbox, lo.Map(inbox.Items, func(item *dto.InboxItem, _ int) string {
			return item.Title + ":" + strings.Join(lo.Map(item.Reasons, func(r *dto.InboxReason, _ int) string { return string(r.Type) + lo.Ternary(r.Unread, "", " read") }), ",")
		})
	}
	count := func() (int64, []string) {
		t.Helper()
		var resp dto.InboxCountResp
		send(signedIn, http.MethodGet, "/_/inbox/count", nil, &resp)
		return resp.Count, lo.Map(resp.Unread, func(r *dto.InboxRecord, _ int) string { return r.TableUID + "/" + r.RecordUID })
	}
	done := func(body args) {
		t.Helper()
		require.Equal(t, http.StatusNoContent, send(signedIn, http.MethodPost, "/_/inbox/done", body, nil))
	}
	inbox, _ := list("")
	assert.Equal(t, dto.InboxResp{Items: []*dto.InboxItem{}, Users: []*dto.UserBrief{}, Workflows: []*dto.WorkflowName{}}, inbox)

	// Follow the inbox while a question, a mention by the bot and one by a workflow come in.
	server := httptest.NewServer(f.router)
	t.Cleanup(server.Close)
	dial := func(header http.Header) (*websocket.Conn, *http.Response, error) {
		return websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/_/inbox/ws", header)
	}
	conn, _, err := dial(http.Header{"Cookie": {"sayrud_session=" + session}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	next := func(kind string) json.RawMessage {
		t.Helper()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		var message struct {
			Type string
			Data json.RawMessage
		}
		require.NoError(t, conn.ReadJSON(&message))
		require.Equal(t, kind, message.Type)
		return message.Data
	}
	next(collab.MessageHello)
	login, search := f.createRecord(f.botAll, "Login"), f.createRecord(f.botAll, "Search")
	comments := func(record string) string {
		return f.base + "/tables/" + f.table.UID + "/records/" + record + "/comments"
	}
	var question collab.Comment
	send(f.botAll, http.MethodPost, comments(login), args{
		"kind": "attention", "body": fmt.Sprintf("Which one, <@%d>?", f.owner.ID), "attention": args{"options": []args{{"title": "A"}, {"title": "B"}}, "askedUserIds": []int64{ann.ID}},
	}, &question)
	assert.Contains(t, string(next(collab.MessageInbox)), `"title":"Login","actor":"agent","text":"Which one, @owner?"`)
	send(f.botAll, http.MethodPost, comments(login), args{"body": fmt.Sprintf("<@%d> see above", ann.ID)}, nil)
	hub := collab.NewHub(f.db)
	record, err := db.SLRecords.GetByUID(ctx, f.table.ID, search)
	require.NoError(t, err)
	_, err = hub.CreateComment(ctx, f.project, f.table, record, collab.Origin{WorkflowID: f.workflow.ID}, collab.CommentOptions{Body: fmt.Sprintf("<@%d> hi", ann.ID)})
	require.NoError(t, err)

	inbox, items := list("")
	assert.Equal(t, []string{"Login:asked,mentioned", "Search:mentioned"}, items)
	assert.Equal(t, int64(2), inbox.Total)
	item := inbox.Items[0]
	assert.Equal(t, []string{f.project.UID, "Transfer", f.table.UID, "Tasks", login}, []string{item.ProjectUID, item.ProjectName, item.TableUID, item.TableName, item.RecordUID})
	assert.Equal(t, question.Attention.Options, item.Reasons[0].Comment.Attention.Options)
	assert.Equal(t, &db.SLRecordWriter{WorkflowID: f.workflow.ID}, inbox.Items[1].Reasons[0].Actor)
	assert.Equal(t, []*dto.WorkflowName{{ID: f.workflow.ID, Name: "Flow"}}, inbox.Workflows)
	names := lo.Map(inbox.Users, func(u *dto.UserBrief, _ int) string { return u.UserName + "/" + u.OwnerName })
	assert.ElementsMatch(t, []string{"agent/owner", "ann/", "owner/"}, names)
	_, items = list("?limit=1&offset=1")
	assert.Equal(t, []string{"Search:mentioned"}, items)
	n, unread := count()
	assert.Equal(t, int64(2), n)
	assert.ElementsMatch(t, []string{f.table.UID + "/" + login, f.table.UID + "/" + search}, unread)

	// Opening a record leaves the question, which is answered, closed by the bot, or taken out by hand.
	next(collab.MessageInbox)
	done(args{"tableUID": f.table.UID, "recordUID": login, "read": true})
	assert.JSONEq(t, `{}`, string(next(collab.MessageInbox)))
	_, items = list("")
	assert.Equal(t, []string{"Login:asked", "Search:mentioned"}, items)
	_, items = list("?filter=all")
	assert.Equal(t, []string{"Search:mentioned", "Login:asked,mentioned read"}, items)
	done(args{})
	next(collab.MessageInbox)
	n, unread = count()
	assert.Equal(t, int64(1), n)
	assert.Empty(t, unread)
	done(args{})
	done(args{"tableUID": f.table.UID, "recordUID": "recUnknown"})
	done(args{"tableUID": "tblUnknown", "recordUID": login})
	done(args{"tableUID": f.table.UID, "recordUID": login})
	next(collab.MessageInbox)
	n, _ = count()
	assert.Zero(t, n)
	_, items = list("?filter=unread")
	assert.Empty(t, items)
	for _, filter := range []string{"all", "mentioned"} {
		inbox, items = list("?filter=" + filter)
		assert.Equal(t, []string{"Search:mentioned read", "Login:mentioned read,asked read"}, items, filter)
		assert.Equal(t, int64(2), inbox.Total)
	}

	// It is only for the people signed in, each with their own.
	for _, path := range []string{"/_/inbox", "/_/inbox/count", "/_/inbox/ws"} {
		assert.Equal(t, http.StatusForbidden, send(token, http.MethodGet, path, nil, nil), path)
		assert.Equal(t, http.StatusUnauthorized, send("", http.MethodGet, path, nil, nil), path)
	}
	assert.Equal(t, http.StatusForbidden, send(token, http.MethodPost, "/_/inbox/done", args{}, nil))
	_, response, err := dial(http.Header{"Authorization": {"Bearer " + token}})
	require.Error(t, err)
	assert.Equal(t, http.StatusForbidden, response.StatusCode)
	var others dto.InboxResp
	send("session:"+f.session, http.MethodGet, "/_/inbox", nil, &others)
	assert.Equal(t, []string{"Which one, <@" + fmt.Sprint(f.owner.ID) + ">?"}, lo.Map(others.Items, func(item *dto.InboxItem, _ int) string { return item.Reasons[0].Comment.Body }))
	assert.Equal(t, db.NotificationMentioned, others.Items[0].Reasons[0].Type)
}

func TestAdminMail(t *testing.T) {
	f := newTokenRoutesFixture(t)
	sso.SetKey([]byte("0123456789abcdef0123456789abcdef"))
	t.Cleanup(func() { sso.SetKey(nil) })
	send := func(method, path, body string) (int, string) {
		t.Helper()
		response := f.send(false, method, path, body, "Accept-Language", "en")
		return response.Code, response.Body.String()
	}
	code, _ := send(http.MethodGet, "/_/admin/mail", "")
	assert.Equal(t, http.StatusForbidden, code, "for the admins")
	require.NoError(t, f.db.Model(f.owner).Update("is_admin", true).Error)
	code, body := send(http.MethodGet, "/_/admin/mail", "")
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"enabled":false,"host":"","port":587,"security":"starttls"`)
	emailed := func() bool {
		_, body := send(http.MethodGet, "/_/site", "")
		return strings.Contains(body, `"emailNotifications":true`)
	}
	assert.False(t, emailed())

	settings := `"enabled":true,"host":"127.0.0.1","port":25,"security":"none","username":"sayrud","fromAddress":"sayrud@example.com"`
	code, body = send(http.MethodPut, "/_/admin/mail", `{"enabled":true,"port":25,"security":"none"}`)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body, "Fill in the SMTP server")
	code, body = send(http.MethodPut, "/_/admin/mail", `{`+settings+`,"password":"hunter2"}`)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"passwordSet":true`)
	assert.Contains(t, body, `"externalURLSet":false`)
	assert.NotContains(t, body, "hunter2")
	assert.False(t, emailed(), "nothing to link to")
	system, err := db.Settings.GetSystem(context.Background())
	require.NoError(t, err)
	system.ExternalURL = "https://sayrud.example.com"
	require.NoError(t, db.Settings.SaveSystem(context.Background(), *system))
	assert.True(t, emailed())

	saved := func() string {
		t.Helper()
		mail, err := db.Settings.GetMail(context.Background())
		require.NoError(t, err)
		if mail.SealedPassword == "" {
			return ""
		}
		raw, err := sso.Open(mail.SealedPassword)
		require.NoError(t, err)
		return string(raw)
	}
	assert.Equal(t, "hunter2", saved())
	send(http.MethodPut, "/_/admin/mail", `{`+settings+`}`)
	assert.Equal(t, "hunter2", saved(), "kept")
	code, body = send(http.MethodPost, "/_/admin/mail/test", `{`+settings+`}`)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body, "is not public", "the private networks are not reached")
	elsewhere := strings.Replace(settings, "127.0.0.1", "smtp.example.com", 1)
	code, body = send(http.MethodPut, "/_/admin/mail", `{`+elsewhere+`}`)
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `"passwordSet":false`, "it is not for another server")
	assert.Empty(t, saved())
	send(http.MethodPut, "/_/admin/mail", `{`+settings+`,"password":"hunter2"}`)
	assert.Equal(t, "hunter2", saved())
	send(http.MethodPut, "/_/admin/mail", `{`+settings+`,"clearPassword":true}`)
	assert.Empty(t, saved())
	sso.SetKey(nil)
	code, body = send(http.MethodPut, "/_/admin/mail", `{`+settings+`,"password":"hunter2"}`)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body, "Configure auth.secret_key")
}
