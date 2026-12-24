package route

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/conf"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/route/api"
	"github.com/wuhan005/sayrud/internal/webhook"
)

type eventPage struct {
	Data struct {
		Events []struct {
			ID        string
			Type      string
			Cursor    string
			RecordUID string
			Actor     struct {
				Kind   string
				UserID int64
			}
			Addressed []int64
			Agents    []int64
			Summary   string
			Ref       string
			Changes   []struct {
				FieldLabel string
				NewValue   json.RawMessage
			}
			Comment *struct{ ID int64 }
			Table   *struct{ Name string }
		}
		Next    string
		HasMore bool
	}
	Msg string
}

// eventsFixture is a project with a table, followed by a bot with tokens.
type eventsFixture struct {
	*tokenRoutesFixture
	project   *db.Project
	table     *db.SLTable
	field     *db.SLField
	bot       *db.User
	botEvents string
	botAll    string
	base      string
}

func newEventsFixture(t *testing.T) *eventsFixture {
	ctx := context.Background()
	f := &eventsFixture{tokenRoutesFixture: newTokenRoutesFixture(t), project: nil}
	f.project = f.projects[0]
	var err error
	f.bot, err = db.Users.CreateBot(ctx, "agent", f.owner.ID)
	require.NoError(t, err)
	require.NoError(t, db.ProjectMembers.Set(ctx, f.project.ID, f.bot.ID, db.ProjectRoleEditor))
	_, f.botEvents, err = db.AccessTokens.Create(ctx, db.CreateAccessTokenOptions{UserID: f.bot.ID, Name: "events", Scopes: []db.AccessTokenScope{db.AccessTokenScopeEvents}})
	require.NoError(t, err)
	_, f.botAll, err = db.AccessTokens.Create(ctx, db.CreateAccessTokenOptions{
		UserID: f.bot.ID, Name: "all", Scopes: []db.AccessTokenScope{db.AccessTokenScopeRead, db.AccessTokenScopeWrite, db.AccessTokenScopeEvents},
	})
	require.NoError(t, err)
	f.table, err = db.SLTables.Create(ctx, f.project.ID, db.CreateSLTableOptions{Name: "Tasks"})
	require.NoError(t, err)
	f.field, err = db.SLFields.Create(ctx, db.CreateSLFieldOptions{SLTableID: f.table.ID, Label: "Title", Type: db.TextFieldType})
	require.NoError(t, err)
	f.base = "/_/projects/" + f.project.UID
	return f
}

// call sends the request with the bearer token, or the session cookie if auth starts with session:.
func call(t *testing.T, router http.Handler, auth, method, path, body string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept-Language", "en")
	if session, ok := strings.CutPrefix(auth, "session:"); ok {
		request.AddCookie(&http.Cookie{Name: "sayrud_session", Value: session})
	} else if auth != "" {
		request.Header.Set("Authorization", "Bearer "+auth)
	}
	for i := 0; i+1 < len(header); i += 2 {
		request.Header.Set(header[i], header[i+1])
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

func (f *eventsFixture) events(auth, query string) (int, eventPage) {
	f.t.Helper()
	response := call(f.t, f.router, auth, http.MethodGet, f.base+"/events?"+query, "")
	var page eventPage
	require.NoError(f.t, json.Unmarshal(response.Body.Bytes(), &page), response.Body.String())
	return response.Code, page
}

func (f *eventsFixture) read(auth, after string, extra ...string) eventPage {
	f.t.Helper()
	query := url.Values{"after": {after}}
	for i := 0; i+1 < len(extra); i += 2 {
		query.Set(extra[i], extra[i+1])
	}
	code, page := f.events(auth, query.Encode())
	require.Equal(f.t, http.StatusOK, code, page.Msg)
	return page
}

func (f *eventsFixture) createRecord(auth, title string, header ...string) string {
	f.t.Helper()
	response := call(f.t, f.router, auth, http.MethodPost, f.base+"/tables/"+f.table.UID+"/records", `{"data":{"`+f.field.UID+`":"`+title+`"}}`, header...)
	require.Equal(f.t, http.StatusOK, response.Code, response.Body.String())
	var created struct{ Data struct{ UID string } }
	require.NoError(f.t, json.Unmarshal(response.Body.Bytes(), &created))
	return created.Data.UID
}

func TestEventsOfOneBot(t *testing.T) {
	ctx := context.Background()
	f := newMCPFixture(t)
	agent, err := db.SLFields.Create(ctx, db.CreateSLFieldOptions{SLTableID: f.table.ID, Label: "Agent", Type: db.MemberFieldType, Role: db.FieldRoleAgent, Metadata: map[string]interface{}{}})
	require.NoError(t, err)
	_, start := f.events(f.botEvents, "")
	mine, others := f.createRecord(f.token, "mine"), f.createRecord(f.token, "others")
	response := call(t, f.router, f.token, http.MethodPut, f.base+"/tables/"+f.table.UID+"/records/"+mine, fmt.Sprintf(`{"data":{"%s":"mine","%s":[%d]}}`, f.field.UID, agent.UID, f.bot.ID))
	require.Equal(t, http.StatusNoContent, response.Code, response.Body.String())
	for _, uid := range []string{mine, others} {
		response = call(t, f.router, f.token, http.MethodPost, f.base+"/tables/"+f.table.UID+"/records/"+uid+"/comments", `{"body":"one more thing"}`)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	}

	all, page := f.read(f.botEvents, start.Data.Next), f.read(f.botEvents, start.Data.Next, "agent", "me")
	assert.Len(t, all.Data.Events, 5)
	require.Len(t, page.Data.Events, 2)
	assert.Equal(t, []string{db.EventRecordUpdated, db.EventCommentCreated}, []string{page.Data.Events[0].Type, page.Data.Events[1].Type})
	assert.Equal(t, []int64{f.bot.ID}, page.Data.Events[1].Agents)
	assert.Empty(t, page.Data.Events[1].Addressed, "nothing is asked of it")
	assert.Equal(t, all.Data.Next, page.Data.Next, "the position passes the events of the others")
	c := f.connect(f.botAll)
	var read struct{ Events []struct{ RecordUID string } }
	c.call("read_events", args{"after": start.Data.Next, "mine": true}, &read)
	assert.Len(t, read.Events, 2)

	owner := f.tokenOf(f.owner, allScopes)
	for query, message := range map[string]string{"agent=me": "Only bots work on tasks", "agent=4": "agent must be me"} {
		code, page := f.events(owner, query)
		assert.Equal(t, http.StatusBadRequest, code)
		assert.Contains(t, page.Msg, message)
	}
	assert.Contains(t, f.connect(owner).fail("read_events", args{"mine": true}), "Only bots work on tasks")
}

func TestEventStreamRoutes(t *testing.T) {
	ctx := context.Background()
	f := newEventsFixture(t)

	code, start := f.events(f.botEvents, "")
	require.Equal(t, http.StatusOK, code, start.Msg)
	assert.Empty(t, start.Data.Events)
	require.NotEmpty(t, start.Data.Next, "the first read returns the current position")
	assert.Equal(t, http.StatusForbidden, call(t, f.router, f.botEvents, http.MethodGet, f.base+"/tables/"+f.table.UID+"/records", "").Code,
		"the events scope does not read the records")
	assert.Equal(t, http.StatusForbidden, call(t, f.router, f.token, http.MethodGet, f.base+"/events", "").Code, "read and write do not read the events")

	record := f.createRecord(f.token, "first")
	page := f.read(f.botEvents, start.Data.Next)
	require.Len(t, page.Data.Events, 1)
	created := page.Data.Events[0]
	assert.Equal(t, db.EventRecordCreated, created.Type)
	assert.Equal(t, record, created.RecordUID)
	assert.Equal(t, "human", created.Actor.Kind)
	assert.Equal(t, f.owner.ID, created.Actor.UserID)
	assert.Equal(t, "Created the record", created.Summary)
	require.Len(t, created.Changes, 1)
	assert.Equal(t, "Title", created.Changes[0].FieldLabel)
	assert.Equal(t, page.Data.Events[0].Cursor, page.Data.Next)

	// A replayed request writes no second event.
	f.createRecord(f.token, "once", "Idempotency-Key", "event-key")
	f.createRecord(f.token, "once", "Idempotency-Key", "event-key")
	replayed := f.read(f.botEvents, page.Data.Next)
	assert.Len(t, replayed.Data.Events, 1)

	comments := f.base + "/tables/" + f.table.UID + "/records/" + record + "/comments"
	response := call(t, f.router, f.token, http.MethodPost, comments, fmt.Sprintf(`{"body":"please <@%d>"}`, f.bot.ID))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	response = call(t, f.router, f.botAll, http.MethodPost, comments, `{"body":"on it"}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	update := call(t, f.router, f.token, http.MethodPut, f.base+"/tables/"+f.table.UID+"/records/"+record, `{"data":{"`+f.field.UID+`":"renamed"}}`)
	require.Equal(t, http.StatusNoContent, update.Code, update.Body.String())

	all := f.read(f.botEvents, replayed.Data.Next)
	require.Len(t, all.Data.Events, 3)
	assert.Equal(t, db.EventCommentCreated, all.Data.Events[0].Type)
	assert.Equal(t, []int64{f.bot.ID}, all.Data.Events[0].Addressed)
	assert.Equal(t, fmt.Sprintf("please <@%d>", f.bot.ID), all.Data.Events[0].Summary)
	assert.Contains(t, all.Data.Events[0].Ref, "/comments/")
	assert.Equal(t, "bot", all.Data.Events[1].Actor.Kind)
	assert.Equal(t, "Title: first → renamed", all.Data.Events[2].Summary)

	others := f.read(f.botEvents, replayed.Data.Next, "excludeSelf", "true")
	assert.Equal(t, []string{db.EventCommentCreated, db.EventRecordUpdated}, []string{others.Data.Events[0].Type, others.Data.Events[1].Type}, "the bot skips its own writes")
	assert.Len(t, others.Data.Events, 2)
	typed := f.read(f.botEvents, start.Data.Next, "types", "comment.*")
	assert.Len(t, typed.Data.Events, 2)
	assert.Equal(t, all.Data.Next, typed.Data.Next, "next passes the events that do not match")
	tabled := f.read(f.botEvents, start.Data.Next, "tables", f.table.UID, "types", db.EventRecordUpdated)
	assert.Len(t, tabled.Data.Events, 1)
	limited := f.read(f.botEvents, start.Data.Next, "limit", "1")
	assert.Len(t, limited.Data.Events, 1)
	assert.True(t, limited.Data.HasMore)
	resumed := f.read(f.botEvents, limited.Data.Next)
	assert.Len(t, resumed.Data.Events, 4, "a stored cursor resumes where it stopped")
	assert.False(t, resumed.Data.HasMore)

	for _, query := range []string{"after=bogus", "types=record.nope", "tables=tblmissing", "limit=0", "limit=1001", "wait=31", "excludeSelf=yes"} {
		code, page := f.events(f.botEvents, query)
		assert.Equal(t, http.StatusBadRequest, code, query+" "+page.Msg)
	}
	code, _ = f.events(f.botEvents, "after="+url.QueryEscape(base64Cursor(f.projects[1].ID, 0)))
	assert.Equal(t, http.StatusBadRequest, code, "a cursor of another project")

	detail := call(t, f.router, f.botEvents, http.MethodGet, f.base+"/events/"+created.ID, "")
	require.Equal(t, http.StatusOK, detail.Code, detail.Body.String())
	assert.Contains(t, detail.Body.String(), `"type":"record.created"`)
	assert.Equal(t, created.Ref, "/projects/"+f.project.UID+"/events/"+created.ID)
	assert.Equal(t, http.StatusNotFound, call(t, f.router, f.botEvents, http.MethodGet, f.base+"/events/evt_x_1", "").Code)

	// The token limited to another project, an outsider and the public links can not read the events.
	_, restricted, err := db.AccessTokens.Create(ctx, db.CreateAccessTokenOptions{
		UserID: f.owner.ID, Name: "other", Scopes: []db.AccessTokenScope{db.AccessTokenScopeEvents}, ProjectIDs: []int64{f.projects[1].ID},
	})
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, call(t, f.router, restricted, http.MethodGet, f.base+"/events", "").Code)
	outsider, err := db.Users.Create(ctx, db.CreateUserOptions{Email: "outsider@example.com", UserName: "outsider"})
	require.NoError(t, err)
	outsiderSession, err := db.UserSessions.Create(ctx, db.CreateUserSessionOptions{UserID: outsider.ID, TTL: time.Hour})
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, call(t, f.router, "session:"+outsiderSession, http.MethodGet, f.base+"/events", "").Code)
	assert.Equal(t, http.StatusOK, call(t, f.router, "session:"+f.session, http.MethodGet, f.base+"/events", "").Code, "a member's session reads the events")
	assert.Equal(t, http.StatusNotFound, call(t, f.router, "", http.MethodGet, "/_/shares/whatever/events", "").Code)

	deleted := call(t, f.router, "session:"+f.session, http.MethodDelete, f.base+"/tables/"+f.table.UID, "")
	require.Equal(t, http.StatusNoContent, deleted.Code, deleted.Body.String())
	tableEvents := f.read(f.botEvents, resumed.Data.Next)
	require.Len(t, tableEvents.Data.Events, 1)
	assert.Equal(t, db.EventTableDeleted, tableEvents.Data.Events[0].Type)
	assert.Equal(t, "Tasks", tableEvents.Data.Events[0].Table.Name)
	assert.Equal(t, `Deleted the table "Tasks"`, tableEvents.Data.Events[0].Summary)

	// Once the events after a cursor are pruned, it expires with the positions to continue from.
	require.NoError(t, f.db.Model(&db.ProjectEvent{}).Where("project_id = ?", f.project.ID).Update("created_at", dbutil.Now().Add(-48*time.Hour)).Error)
	_, err = db.ProjectEvents.Prune(ctx, f.project.ID, dbutil.Now().Add(-24*time.Hour), 3)
	require.NoError(t, err)
	expired := call(t, f.router, f.botEvents, http.MethodGet, f.base+"/events?after="+url.QueryEscape(start.Data.Next), "")
	require.Equal(t, http.StatusGone, expired.Code, expired.Body.String())
	var gone struct {
		Msg  string
		Data struct{ Current, Earliest string }
	}
	require.NoError(t, json.Unmarshal(expired.Body.Bytes(), &gone))
	assert.NotEmpty(t, gone.Msg)
	assert.Equal(t, tableEvents.Data.Next, gone.Data.Current)
	earliest := f.read(f.botEvents, gone.Data.Earliest)
	assert.Len(t, earliest.Data.Events, 3, "the earliest position reads the events kept")
	assert.Equal(t, http.StatusNotFound, call(t, f.router, f.botEvents, http.MethodGet, f.base+"/events/"+created.ID, "").Code, "a pruned event is gone")
}

func base64Cursor(projectID, seq int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("v1:%d:%d", projectID, seq)))
}

func TestEventLongPoll(t *testing.T) {
	ctx := context.Background()
	f := newEventsFixture(t)
	_, start := f.events(f.botEvents, "")

	t.Run("new event", func(t *testing.T) {
		begin := time.Now()
		go func() {
			time.Sleep(300 * time.Millisecond)
			f.createRecord(f.token, "wake")
		}()
		page := f.read(f.botEvents, start.Data.Next, "wait", "10")
		assert.Len(t, page.Data.Events, 1)
		assert.Less(t, time.Since(begin), 5*time.Second, "the wait returns as soon as the event commits")
		start = page
	})

	t.Run("timeout", func(t *testing.T) {
		begin := time.Now()
		page := f.read(f.botEvents, start.Data.Next, "wait", "1")
		assert.Empty(t, page.Data.Events)
		assert.Equal(t, start.Data.Next, page.Data.Next)
		assert.GreaterOrEqual(t, time.Since(begin), time.Second)
	})

	t.Run("filtered events keep waiting", func(t *testing.T) {
		record := f.createRecord(f.token, "ignored")
		go func() {
			time.Sleep(300 * time.Millisecond)
			call(t, f.router, f.token, http.MethodPost, f.base+"/tables/"+f.table.UID+"/records/"+record+"/comments", `{"body":"hi"}`)
		}()
		page := f.read(f.botEvents, start.Data.Next, "wait", "10", "types", "comment.*")
		require.Len(t, page.Data.Events, 1)
		assert.Equal(t, db.EventCommentCreated, page.Data.Events[0].Type)
		start = page
	})

	t.Run("concurrent limit", func(t *testing.T) {
		previous := api.EventWaits.Limit
		api.EventWaits.Limit = 1
		t.Cleanup(func() { api.EventWaits.Limit = previous })
		done := make(chan eventPage, 1)
		go func() { done <- f.read(f.botEvents, start.Data.Next, "wait", "10") }()
		time.Sleep(300 * time.Millisecond)
		response := call(t, f.router, f.botEvents, http.MethodGet, f.base+"/events?wait=5&after="+url.QueryEscape(start.Data.Next), "")
		assert.Equal(t, http.StatusTooManyRequests, response.Code)
		assert.Equal(t, "1", response.Header().Get("Retry-After"))
		assert.Equal(t, http.StatusOK, call(t, f.router, f.botEvents, http.MethodGet, f.base+"/events?after="+url.QueryEscape(start.Data.Next), "").Code,
			"a read without waiting is not limited")
		f.createRecord(f.token, "release")
		start = <-done
	})

	t.Run("scope checked after waiting", func(t *testing.T) {
		narrowed, secret, err := db.AccessTokens.Create(ctx, db.CreateAccessTokenOptions{UserID: f.bot.ID, Name: "narrowed", Scopes: []db.AccessTokenScope{db.AccessTokenScopeEvents}})
		require.NoError(t, err)
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			done <- call(t, f.router, secret, http.MethodGet, f.base+"/events?wait=10&after="+url.QueryEscape(start.Data.Next), "")
		}()
		time.Sleep(300 * time.Millisecond)
		require.NoError(t, db.AccessTokens.UpdateAccess(ctx, narrowed.ID, db.AccessTokenAccess{Scopes: []db.AccessTokenScope{db.AccessTokenScopeRead}}))
		f.createRecord(f.token, "after narrowing")
		response := <-done
		assert.Equal(t, http.StatusForbidden, response.Code)
		assert.JSONEq(t, `{"msg":"The access token lacks the events scope"}`, response.Body.String())
		_, start = f.events(f.botEvents, "")
	})

	t.Run("membership checked after waiting", func(t *testing.T) {
		session, err := db.UserSessions.Create(ctx, db.CreateUserSessionOptions{UserID: f.manager.ID, TTL: time.Hour})
		require.NoError(t, err)
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			done <- call(t, f.router, "session:"+session, http.MethodGet, f.base+"/events?wait=10&after="+url.QueryEscape(start.Data.Next), "")
		}()
		time.Sleep(300 * time.Millisecond)
		require.NoError(t, db.ProjectMembers.Delete(ctx, f.project.ID, f.manager.ID))
		f.createRecord(f.token, "after removal")
		assert.Equal(t, http.StatusForbidden, (<-done).Code)
	})
}

func TestEventLongPollAcrossInstances(t *testing.T) {
	address := os.Getenv("REDIS_TEST_ADDRESS")
	if address == "" {
		t.Skip("REDIS_TEST_ADDRESS is not set")
	}
	ctx := context.Background()
	f := newEventsFixture(t)
	rdb := goredis.NewClient(&goredis.Options{Addr: address})
	t.Cleanup(func() { _ = rdb.Close() })
	runtimes := make([]*Runtime, 2)
	routers := make([]http.Handler, 2)
	for i := range runtimes {
		runtime, err := NewRuntime(ctx, f.db, rdb)
		require.NoError(t, err)
		t.Cleanup(func() {
			grace, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			_ = runtime.Shutdown(grace, grace)
		})
		runtimes[i] = runtime
		routers[i] = New(Options{DB: f.db, Runtime: runtime})
	}
	_, start := f.events(f.botEvents, "")

	done := make(chan *httptest.ResponseRecorder, 1)
	begin := time.Now()
	go func() {
		done <- call(t, routers[1], f.botEvents, http.MethodGet, f.base+"/events?wait=15&after="+url.QueryEscape(start.Data.Next), "")
	}()
	time.Sleep(300 * time.Millisecond)
	f.router = routers[0]
	f.createRecord(f.token, "remote")
	response := <-done
	require.Equal(t, http.StatusOK, response.Code)
	assert.Contains(t, response.Body.String(), db.EventRecordCreated)
	assert.Less(t, time.Since(begin), 5*time.Second, "the other instance is woken through Redis")

	var page eventPage
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &page))
	go func() {
		done <- call(t, routers[1], f.botEvents, http.MethodGet, f.base+"/events?wait=15&after="+url.QueryEscape(page.Data.Next), "")
	}()
	time.Sleep(300 * time.Millisecond)
	begin = time.Now()
	runtimes[1].BeginDrain()
	response = <-done
	require.Equal(t, http.StatusOK, response.Code)
	assert.Contains(t, response.Body.String(), `"events":[]`)
	assert.Less(t, time.Since(begin), 3*time.Second, "draining ends the wait at once")
}

func TestWebhookRoutes(t *testing.T) {
	ctx := context.Background()
	f := newEventsFixture(t)
	previous := conf.Auth.SecretKey
	t.Cleanup(func() { conf.Auth.SecretKey = previous })
	conf.Auth.SecretKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	received := make(chan *http.Request, 10)
	bodies := make(chan []byte, 10)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- r
		bodies <- body
	}))
	t.Cleanup(receiver.Close)
	hooks := f.base + "/webhooks"
	session := "session:" + f.session
	managerSession, err := db.UserSessions.Create(ctx, db.CreateUserSessionOptions{UserID: f.manager.ID, TTL: time.Hour})
	require.NoError(t, err)
	editor, err := db.Users.Create(ctx, db.CreateUserOptions{Email: "editor@example.com", UserName: "editor"})
	require.NoError(t, err)
	require.NoError(t, db.ProjectMembers.Set(ctx, f.project.ID, editor.ID, db.ProjectRoleEditor))
	editorSession, err := db.UserSessions.Create(ctx, db.CreateUserSessionOptions{UserID: editor.ID, TTL: time.Hour})
	require.NoError(t, err)

	body := `{"url":"` + receiver.URL + `/hook","description":"Agent","eventTypes":["record.*"],"tableUIDs":["` + f.table.UID + `"]}`
	assert.Equal(t, http.StatusForbidden, call(t, f.router, f.token, http.MethodPost, hooks, body).Code, "a token can not create a webhook")
	assert.Equal(t, http.StatusForbidden, call(t, f.router, f.token, http.MethodGet, hooks, "").Code, "a token can not read the webhooks")
	assert.Equal(t, http.StatusForbidden, call(t, f.router, "session:"+editorSession, http.MethodGet, hooks, "").Code, "an editor can not manage webhooks")
	for _, bad := range []string{fmt.Sprintf(`{"url":"https://x","botId":%d}`, f.owner.ID), `{"url":"https://x","botId":999}`, `{"url":"ftp://x"}`, `{"url":"https://a:b@x"}`, `{"url":"https://x","eventTypes":["nope"]}`, `{"url":"https://x","tableUIDs":["tblnope"]}`} {
		assert.Equal(t, http.StatusBadRequest, call(t, f.router, session, http.MethodPost, hooks, bad).Code, bad)
	}

	response := call(t, f.router, "session:"+managerSession, http.MethodPost, hooks, body)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var created struct {
		Data struct {
			Webhook struct {
				UID          string
				Status       string
				EventTypes   []string
				TableUIDs    []string
				SecretPrefix string
			}
			Secret string
		}
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &created))
	hook := created.Data.Webhook
	assert.Equal(t, "active", hook.Status)
	assert.Equal(t, []string{db.EventRecordCreated, db.EventRecordUpdated, db.EventRecordDeleted, db.EventRecordAction}, hook.EventTypes)
	assert.Equal(t, []string{f.table.UID}, hook.TableUIDs)
	assert.True(t, strings.HasPrefix(created.Data.Secret, hook.SecretPrefix))
	listed := call(t, f.router, session, http.MethodGet, hooks, "")
	require.Equal(t, http.StatusOK, listed.Code)
	assert.NotContains(t, listed.Body.String(), created.Data.Secret, "the secret is never listed")

	// The receiver on the loopback address is blocked until it is allowed.
	test := call(t, f.router, session, http.MethodPost, hooks+"/"+hook.UID+"/test", "")
	require.Equal(t, http.StatusOK, test.Code, test.Body.String())
	assert.Contains(t, test.Body.String(), `"status":"failed"`)
	assert.Contains(t, test.Body.String(), "not public")
	settings, err := db.Settings.GetSystem(ctx)
	require.NoError(t, err)
	settings.NetworkAllowlist = []string{"127.0.0.1"}
	require.NoError(t, db.Settings.SaveSystem(ctx, *settings))
	test = call(t, f.router, session, http.MethodPost, hooks+"/"+hook.UID+"/test", "")
	require.Equal(t, http.StatusOK, test.Code, test.Body.String())
	assert.Contains(t, test.Body.String(), `"status":"succeeded"`)
	request, raw := <-received, <-bodies
	assert.True(t, webhook.Verify(created.Data.Secret, raw, request.Header.Get(webhook.HeaderSignature), time.Now(), webhook.SignatureTolerance))

	// Deliver an event through a dispatcher and retry it from the list.
	f.createRecord(f.token, "hooked")
	dispatcher := webhook.NewDispatcher(f.db, nil, 1)
	worked, err := dispatcher.RunOnce(ctx)
	require.NoError(t, err)
	require.True(t, worked)
	request, raw = <-received, <-bodies
	assert.Equal(t, db.EventRecordCreated, request.Header.Get(webhook.HeaderEventType))
	assert.True(t, webhook.Verify(created.Data.Secret, raw, request.Header.Get(webhook.HeaderSignature), time.Now(), webhook.SignatureTolerance))
	deliveries := call(t, f.router, session, http.MethodGet, hooks+"/"+hook.UID+"/deliveries?limit=1", "")
	require.Equal(t, http.StatusOK, deliveries.Code, deliveries.Body.String())
	var page struct {
		Data struct {
			Items []struct {
				ID           int64
				Trigger      string
				ResponseBody *string
			}
			NextCursor int64
		}
	}
	require.NoError(t, json.Unmarshal(deliveries.Body.Bytes(), &page))
	require.Len(t, page.Data.Items, 1)
	assert.Equal(t, db.WebhookTriggerAuto, page.Data.Items[0].Trigger)
	assert.Nil(t, page.Data.Items[0].ResponseBody)
	assert.NotZero(t, page.Data.NextCursor)
	retry := call(t, f.router, session, http.MethodPost, fmt.Sprintf("%s/%s/deliveries/%d/retry", hooks, hook.UID, page.Data.Items[0].ID), "")
	require.Equal(t, http.StatusOK, retry.Code, retry.Body.String())
	assert.Contains(t, retry.Body.String(), `"trigger":"manual"`)
	<-received
	<-bodies
	assert.Equal(t, http.StatusNotFound, call(t, f.router, session, http.MethodGet, hooks+"/"+hook.UID+"/deliveries/999999", "").Code)

	paused := call(t, f.router, session, http.MethodPut, hooks+"/"+hook.UID, fmt.Sprintf(`{"url":"%s/hook","enabled":false,"botId":%d}`, receiver.URL, f.bot.ID))
	require.Equal(t, http.StatusOK, paused.Code, paused.Body.String())
	assert.Contains(t, paused.Body.String(), fmt.Sprintf(`"botId":%d`, f.bot.ID))
	assert.Contains(t, paused.Body.String(), `"status":"paused"`)
	assert.Contains(t, paused.Body.String(), `"eventTypes":[]`)
	resumed := call(t, f.router, session, http.MethodPost, hooks+"/"+hook.UID+"/resume", `{"skipBacklog":true}`)
	require.Equal(t, http.StatusOK, resumed.Code, resumed.Body.String())
	assert.Contains(t, resumed.Body.String(), `"status":"active"`)
	regenerated := call(t, f.router, session, http.MethodPost, hooks+"/"+hook.UID+"/secret", "")
	require.Equal(t, http.StatusOK, regenerated.Code)
	assert.NotContains(t, regenerated.Body.String(), created.Data.Secret)
	assert.Equal(t, http.StatusNoContent, call(t, f.router, session, http.MethodDelete, hooks+"/"+hook.UID, "").Code)
	assert.Equal(t, http.StatusNotFound, call(t, f.router, session, http.MethodGet, hooks+"/"+hook.UID, "").Code)
}
