package route

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	goredis "github.com/redis/go-redis/v9"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/conf"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/redis"
)

// mcpFixture serves the router of eventsFixture over HTTP for the MCP clients, the bot is an editor of the project.
type mcpFixture struct {
	*eventsFixture
	url string
}

func newMCPFixture(t *testing.T) *mcpFixture {
	f := &mcpFixture{eventsFixture: newEventsFixture(t)}
	server := httptest.NewServer(f.router)
	t.Cleanup(server.Close)
	f.url = server.URL + "/_/mcp"
	return f
}

// tokenOf returns a new token of the user, limited to the projects if there are any.
func (f *mcpFixture) tokenOf(user *db.User, scopes []db.AccessTokenScope, projects ...*db.Project) string {
	f.t.Helper()
	_, token, err := db.AccessTokens.Create(context.Background(), db.CreateAccessTokenOptions{
		UserID:     user.ID,
		Name:       "mcp",
		Scopes:     scopes,
		ProjectIDs: lo.Map(projects, func(p *db.Project, _ int) int64 { return p.ID }),
	})
	require.NoError(f.t, err)
	return token
}

// member adds a new user to the project with the role.
func (f *mcpFixture) member(name string, role db.ProjectRole) *db.User {
	f.t.Helper()
	ctx := context.Background()
	user, err := db.Users.Create(ctx, db.CreateUserOptions{Email: name + "@example.com", UserName: name})
	require.NoError(f.t, err)
	if role != "" {
		require.NoError(f.t, db.ProjectMembers.Set(ctx, f.project.ID, user.ID, role))
	}
	return user
}

// addField adds a field to the table.
func (f *mcpFixture) addField(label string, typ db.SLFieldType, metadata map[string]interface{}) *db.SLField {
	f.t.Helper()
	field, err := db.SLFields.Create(context.Background(), db.CreateSLFieldOptions{SLTableID: f.table.ID, Label: label, Type: typ, Metadata: metadata, Position: 9})
	require.NoError(f.t, err)
	return field
}

var allScopes = db.AccessTokenScopes

type bearerTransport string

func (token bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(token))
	r.Header.Set("Accept-Language", "en")
	return http.DefaultTransport.RoundTrip(r)
}

// mcpClient is an MCP session over HTTP.
type mcpClient struct {
	*mcp.ClientSession
	t *testing.T
	f *mcpFixture
}

func (f *mcpFixture) dial(token, version string) (*mcp.ClientSession, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	transport := &mcp.StreamableClientTransport{Endpoint: f.url, HTTPClient: &http.Client{Transport: bearerTransport(token)}}
	return client.Connect(context.Background(), transport, &mcp.ClientSessionOptions{ProtocolVersion: version})
}

func (f *mcpFixture) connect(token string) *mcpClient {
	f.t.Helper()
	session, err := f.dial(token, "")
	require.NoError(f.t, err)
	f.t.Cleanup(func() { _ = session.Close() })
	return &mcpClient{ClientSession: session, t: f.t, f: f}
}

// args are the arguments of a tool, the project and the table of the fixture are added if absent.
type args map[string]interface{}

func (c *mcpClient) callTool(tool string, in args) *mcp.CallToolResult {
	c.t.Helper()
	in = lo.Assign(in)
	schema, err := json.Marshal(c.tools()[tool].InputSchema)
	require.NoError(c.t, err)
	for key, value := range map[string]string{"projectUID": c.f.project.UID, "tableUID": c.f.table.UID} {
		if _, ok := in[key]; !ok && strings.Contains(string(schema), `"`+key+`"`) {
			in[key] = value
		}
	}
	result, err := c.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: in})
	require.NoError(c.t, err)
	return result
}

func (c *mcpClient) tools() map[string]*mcp.Tool {
	c.t.Helper()
	list, err := c.ListTools(context.Background(), nil)
	require.NoError(c.t, err)
	return lo.KeyBy(list.Tools, func(t *mcp.Tool) string { return t.Name })
}

func resultText(result *mcp.CallToolResult) string {
	return result.Content[0].(*mcp.TextContent).Text
}

// call calls the tool and decodes its result.
func (c *mcpClient) call(tool string, in args, out interface{}) {
	c.t.Helper()
	result := c.callTool(tool, in)
	require.False(c.t, result.IsError, "%s: %s", tool, resultText(result))
	structured, err := json.Marshal(result.StructuredContent)
	require.NoError(c.t, err)
	require.JSONEq(c.t, string(structured), resultText(result), "the text has the same content for the clients without structured results")
	require.NoError(c.t, json.Unmarshal(structured, out))
}

// fail calls the tool and returns its error.
func (c *mcpClient) fail(tool string, in args) string {
	c.t.Helper()
	result := c.callTool(tool, in)
	require.True(c.t, result.IsError, "%s: %s", tool, resultText(result))
	assert.Nil(c.t, result.StructuredContent)
	return resultText(result)
}

type mcpRecord struct {
	dto.Record
	Truncated map[string]struct {
		Preview string
		Bytes   int
	}
}

type mcpRecordResult struct {
	Result   mcpRecord
	Replayed bool
}

type mcpCommentResult struct {
	Result struct {
		collab.Comment
		Truncated bool
	}
	Replayed bool
}

type mcpRecords struct {
	Records    []mcpRecord
	Total      int64
	NextOffset int
}

var keySeq int

// newKey returns an idempotency key not used before.
func newKey() string {
	keySeq++
	return "key-" + strconv.Itoa(keySeq)
}

func (c *mcpClient) createRecord(data args) mcpRecord {
	c.t.Helper()
	var created mcpRecordResult
	c.call("create_record", args{"data": data, "idempotencyKey": newKey()}, &created)
	assert.False(c.t, created.Replayed)
	return created.Result
}

func TestMCPFlow(t *testing.T) {
	f := newMCPFixture(t)
	for _, version := range []string{"2025-06-18", "2025-11-25", "2026-07-28"} {
		t.Run(version, func(t *testing.T) {
			session, err := f.dial(f.botAll, version)
			require.NoError(t, err)
			t.Cleanup(func() { _ = session.Close() })
			c := &mcpClient{ClientSession: session, t: t, f: f}
			assert.Equal(t, version, c.InitializeResult().ProtocolVersion)
			assert.Equal(t, "sayrud", c.InitializeResult().ServerInfo.Name)
			assert.Contains(t, c.InitializeResult().Instructions, fmt.Sprintf(`"agent", user ID %d`, f.bot.ID))

			var projects struct {
				Projects []struct {
					UID, Name, Role string
					TableCount      int64
				}
				Total int64
			}
			c.call("list_projects", nil, &projects)
			require.Len(t, projects.Projects, 1, "the bot is a member of one project")
			assert.Equal(t, f.project.UID, projects.Projects[0].UID)
			assert.Equal(t, "editor", projects.Projects[0].Role)
			assert.Equal(t, int64(1), projects.Projects[0].TableCount)

			var tables struct {
				Tables []struct{ UID, Name string }
				Total  int64
			}
			c.call("list_tables", nil, &tables)
			require.Len(t, tables.Tables, 1)
			assert.Equal(t, f.table.UID, tables.Tables[0].UID)

			record := c.createRecord(args{f.field.UID: version})
			var updated mcpRecordResult
			c.call("update_record", args{"recordUID": record.UID, "data": args{f.field.UID: version + " done"}, "idempotencyKey": newKey()}, &updated)
			assert.Equal(t, version+" done", updated.Result.Data[f.field.UID])
			var comment mcpCommentResult
			c.call("add_comment", args{"recordUID": record.UID, "body": "finished", "idempotencyKey": newKey()}, &comment)

			var found mcpRecords
			c.call("query_records", args{"filter": []args{{"fieldUID": f.field.UID, "operation": "like", "value": version}}}, &found)
			require.Len(t, found.Records, 1)
			assert.Equal(t, record.UID, found.Records[0].UID)
			assert.Equal(t, int64(1), found.Records[0].CommentCount)

			var timeline dto.RecordTimelineResp
			c.call("get_record_timeline", args{"recordUID": record.UID, "order": "asc"}, &timeline)
			assert.Equal(t, []string{"Created the record", "Title: " + version + " → " + version + " done", "finished"},
				lo.Map(timeline.Items, func(i *dto.TimelineItem, _ int) string { return i.Summary }))
			assert.Equal(t, f.bot.ID, timeline.Items[2].Actor.UserID)
		})
	}
}

func TestMCPAuthentication(t *testing.T) {
	ctx := context.Background()
	f := newMCPFixture(t)
	past := time.Now().Add(-time.Minute)
	_, expired, err := db.AccessTokens.Create(ctx, db.CreateAccessTokenOptions{UserID: f.owner.ID, Name: "expired", Scopes: allScopes, ExpiresAt: &past})
	require.NoError(t, err)
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	send := func(auth, method string) *httptest.ResponseRecorder {
		return call(t, f.router, auth, method, "/_/mcp", list, "Accept", "application/json, text/event-stream")
	}

	for name, auth := range map[string]string{"no token": "", "session cookie": "session:" + f.session, "unknown token": "sat_unknown", "expired token": expired} {
		response := send(auth, http.MethodPost)
		assert.Equal(t, http.StatusUnauthorized, response.Code, name)
		assert.Equal(t, `Bearer realm="sayrud"`, response.Header().Get("WWW-Authenticate"), name)
	}
	assert.Contains(t, send("", http.MethodPost).Body.String(), "An access token is required")

	require.Equal(t, http.StatusOK, send(f.botAll, http.MethodPost).Code)
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		response := send(f.botAll, method)
		assert.Equal(t, http.StatusMethodNotAllowed, response.Code, method)
		assert.Equal(t, http.MethodPost, response.Header().Get("Allow"))
		assert.Equal(t, http.StatusUnauthorized, send("", method).Code, method)
	}
	preflight := call(t, f.router, "", http.MethodOptions, "/_/mcp", "")
	assert.Equal(t, http.StatusOK, preflight.Code)
	assert.Contains(t, preflight.Header().Get("Access-Control-Allow-Headers"), "Mcp-Protocol-Version")

	// The access is checked again on every request, an open session of the client has none of its own.
	c := f.connect(f.botAll)
	c.createRecord(args{f.field.UID: "before"})
	for _, tc := range []struct {
		name            string
		revoke, restore func() error
	}{
		{"disabled bot", func() error { return db.Users.SetDisabled(ctx, f.bot.ID, true) }, func() error { return db.Users.SetDisabled(ctx, f.bot.ID, false) }},
		{"disabled owner", func() error { return db.Users.SetDisabled(ctx, f.owner.ID, true) }, func() error { return db.Users.SetDisabled(ctx, f.owner.ID, false) }},
		{"deleted tokens", func() error { return db.AccessTokens.DeleteOthers(ctx, f.bot.ID, 0) }, func() error { return nil }},
	} {
		require.NoError(t, tc.revoke())
		_, err := c.CallTool(ctx, &mcp.CallToolParams{Name: "list_projects", Arguments: args{}})
		assert.ErrorContains(t, err, "Unauthorized", tc.name)
		require.NoError(t, tc.restore())
	}
}

func TestMCPScopes(t *testing.T) {
	f := newMCPFixture(t)
	read := []string{"get_record", "get_record_timeline", "get_reference", "get_table_schema", "get_timeline_item", "list_credentials", "list_members", "list_projects", "list_tables", "query_records"}
	events := []string{"get_event", "read_events"}
	write := []string{"add_comment", "ask_question", "close_question", "create_record", "send_http_request", "update_record", "write_report"}
	for _, tc := range []struct {
		scope db.AccessTokenScope
		tools []string
	}{
		{db.AccessTokenScopeRead, read}, {db.AccessTokenScopeEvents, events}, {db.AccessTokenScopeWrite, write},
	} {
		t.Run(string(tc.scope), func(t *testing.T) {
			c := f.connect(f.tokenOf(f.bot, []db.AccessTokenScope{tc.scope}))
			c.t = t
			assert.ElementsMatch(t, tc.tools, lo.Keys(c.tools()))
			for scope, tools := range map[db.AccessTokenScope][]string{db.AccessTokenScopeRead: read, db.AccessTokenScopeEvents: events, db.AccessTokenScopeWrite: write} {
				if scope == tc.scope {
					continue
				}
				for _, tool := range tools {
					result, err := c.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args{}})
					require.NoError(t, err, "a tool error is not an error of the protocol")
					require.True(t, result.IsError, tool)
					assert.Equal(t, fmt.Sprintf("The access token lacks the %s scope", scope), resultText(result))
				}
			}
			_, err := c.CallTool(context.Background(), &mcp.CallToolParams{Name: "delete_everything", Arguments: args{}})
			assert.ErrorContains(t, err, "unknown tool")
		})
	}
	assert.Len(t, f.connect(f.botAll).tools(), len(read)+len(events)+len(write))

	// The tools of the bots are not for the people.
	person := f.connect(f.tokenOf(f.owner, allScopes))
	assert.NotContains(t, person.tools(), "write_report")
	refused, err := person.CallTool(context.Background(), &mcp.CallToolParams{Name: "write_report", Arguments: args{}})
	require.NoError(t, err)
	assert.Equal(t, "This tool is only for bots, use the token of a bot", resultText(refused))

	// A token that only writes gets what it has written, like the REST API.
	c := f.connect(f.tokenOf(f.bot, []db.AccessTokenScope{db.AccessTokenScopeWrite}))
	assert.Equal(t, "blind", c.createRecord(args{f.field.UID: "blind"}).Data[f.field.UID])
}

func TestMCPProjectAccess(t *testing.T) {
	ctx := context.Background()
	f := newMCPFixture(t)
	c := f.connect(f.botAll)
	record := c.createRecord(args{f.field.UID: "task"})
	other := f.projects[1]
	otherTable, err := db.SLTables.Create(ctx, other.ID, db.CreateSLTableOptions{Name: "Other"})
	require.NoError(t, err)
	sibling, err := db.SLTables.Create(ctx, f.project.ID, db.CreateSLTableOptions{Name: "Sibling"})
	require.NoError(t, err)
	comment := args{"recordUID": record.UID, "body": "hi"}
	write := args{"recordUID": record.UID, "data": args{f.field.UID: "x"}}
	withKey := func(in args) args { return lo.Assign(in, args{"idempotencyKey": newKey()}) }

	t.Run("token limited to a project", func(t *testing.T) {
		owner := f.connect(f.tokenOf(f.owner, allScopes, other))
		var projects struct{ Projects []struct{ UID, Role string } }
		owner.call("list_projects", nil, &projects)
		require.Len(t, projects.Projects, 1, "only the projects of the token are listed")
		assert.Equal(t, other.UID, projects.Projects[0].UID)
		assert.Equal(t, "owner", projects.Projects[0].Role)
		for tool, in := range map[string]args{
			"list_tables": {}, "list_members": {}, "get_table_schema": {}, "query_records": {}, "get_record": {"recordUID": record.UID},
			"get_record_timeline": {"recordUID": record.UID}, "get_timeline_item": {"recordUID": record.UID, "itemId": "comment:1"},
			"read_events": {}, "get_event": {"eventId": "evt_" + f.project.UID + "_1"},
			"create_record": withKey(args{"data": args{}}), "update_record": withKey(write), "add_comment": withKey(comment),
		} {
			assert.Equal(t, "The access token cannot access this base", owner.fail(tool, in), tool)
		}
		owner.call("list_tables", args{"projectUID": other.UID}, &struct{}{})
	})

	t.Run("outsider", func(t *testing.T) {
		outsider := f.connect(f.tokenOf(f.member("outsider", ""), allScopes))
		var projects struct{ Projects []struct{ UID string } }
		outsider.call("list_projects", nil, &projects)
		assert.Empty(t, projects.Projects)
		assert.Contains(t, outsider.fail("query_records", nil), "You do not have access to this base")
		assert.Contains(t, outsider.fail("add_comment", withKey(comment)), "You do not have access to this base")
	})

	t.Run("system admin", func(t *testing.T) {
		admin := f.member("admin", "")
		require.NoError(t, db.Users.SetAdmin(ctx, admin.ID, true))
		assert.Contains(t, f.connect(f.tokenOf(admin, allScopes)).fail("list_tables", nil), "You do not have access to this base", "a token is not raised by the admin")
	})

	t.Run("viewer", func(t *testing.T) {
		viewer := f.connect(f.tokenOf(f.member("viewer", db.ProjectRoleViewer), allScopes))
		viewer.call("get_record", args{"recordUID": record.UID}, &mcpRecord{})
		viewer.call("add_comment", withKey(comment), &mcpCommentResult{})
		assert.Equal(t, "You do not have edit permission", viewer.fail("create_record", withKey(args{"data": args{}})))
		assert.Equal(t, "You do not have edit permission", viewer.fail("update_record", withKey(write)))
	})

	t.Run("bot never exceeds its owner", func(t *testing.T) {
		owner := f.member("bot-owner", db.ProjectRoleViewer)
		bot, err := db.Users.CreateBot(ctx, "helper", owner.ID)
		require.NoError(t, err)
		require.NoError(t, db.ProjectMembers.Set(ctx, f.project.ID, bot.ID, db.ProjectRoleManager))
		helper := f.connect(f.tokenOf(bot, allScopes))
		var projects struct{ Projects []struct{ Role string } }
		helper.call("list_projects", nil, &projects)
		require.Len(t, projects.Projects, 1)
		assert.Equal(t, "viewer", projects.Projects[0].Role, "the role is the one that takes effect")
		assert.Equal(t, "You do not have edit permission", helper.fail("update_record", withKey(write)))
		require.NoError(t, db.ProjectMembers.Delete(ctx, f.project.ID, owner.ID))
		assert.Equal(t, "The owner of this bot has no access to this base", helper.fail("get_record", args{"recordUID": record.UID}))
	})

	t.Run("resources of another parent", func(t *testing.T) {
		assert.Equal(t, "The base does not exist", c.fail("list_tables", args{"projectUID": "prjmissing"}))
		assert.Equal(t, "The table does not exist", c.fail("query_records", args{"tableUID": otherTable.UID}))
		assert.Equal(t, "The table does not exist", c.fail("query_records", args{"tableUID": "tblmissing"}))
		assert.Equal(t, "The record does not exist", c.fail("get_record", args{"tableUID": sibling.UID, "recordUID": record.UID}))
		assert.Equal(t, "The record does not exist", c.fail("update_record", withKey(args{"recordUID": "recmissing", "data": args{}})))
		another := c.createRecord(args{f.field.UID: "another"})
		var posted mcpCommentResult
		c.call("add_comment", withKey(comment), &posted)
		item := "comment:" + strconv.FormatInt(posted.Result.ID, 10)
		c.call("get_timeline_item", args{"recordUID": record.UID, "itemId": item}, &collab.Comment{})
		assert.Equal(t, "The comment does not exist", c.fail("get_timeline_item", args{"recordUID": another.UID, "itemId": item}))
		assert.Equal(t, "The change does not exist", c.fail("get_timeline_item", args{"recordUID": record.UID, "itemId": "change:99999"}))
		assert.Equal(t, "The event does not exist or has been deleted", c.fail("get_event", args{"eventId": "evt_" + other.UID + "_1"}))
	})
}

func TestMCPReadTools(t *testing.T) {
	f := newMCPFixture(t)
	c := f.connect(f.botAll)
	status := f.addField("Status", db.SingleSelectFieldType, args{"options": []args{{"uid": "optTodo", "name": "To do", "color": "red"}, {"uid": "optDone", "name": "Done"}}})
	points := f.addField("Points", db.NumberFieldType, args{"format": "0%"})
	assignee := f.addField("Assignee", db.MemberFieldType, args{"multiple": true})
	formula := f.addField("Double", db.FormulaFieldType, args{"exp": "1"})
	created := f.addField("Created", db.CreatedAtFieldType, nil)
	long := strings.Repeat("长", 2000)

	var schema struct {
		Table  struct{ UID, Name string }
		Fields []struct {
			UID, Label, Type, Format      string
			ReadOnly, Generated, Multiple bool
			Options                       []struct{ UID, Name string }
		}
	}
	c.call("get_table_schema", nil, &schema)
	assert.Equal(t, "Tasks", schema.Table.Name)
	require.Len(t, schema.Fields, 6)
	fields := lo.KeyBy(schema.Fields, func(f struct {
		UID, Label, Type, Format      string
		ReadOnly, Generated, Multiple bool
		Options                       []struct{ UID, Name string }
	}) string {
		return f.UID
	})
	assert.Equal(t, []struct{ UID, Name string }{{"optTodo", "To do"}, {"optDone", "Done"}}, fields[status.UID].Options)
	assert.Equal(t, "0%", fields[points.UID].Format)
	assert.True(t, fields[assignee.UID].Multiple)
	assert.True(t, fields[formula.UID].ReadOnly)
	assert.True(t, fields[created.UID].ReadOnly)
	assert.False(t, fields[status.UID].ReadOnly)

	var members struct {
		Members []struct {
			UserID     int64
			Name, Role string
			IsBot      bool
		}
	}
	c.call("list_members", nil, &members)
	require.Len(t, members.Members, 3)
	assert.Equal(t, f.owner.ID, members.Members[0].UserID, "the owner comes first")
	assert.Equal(t, "owner", members.Members[0].Role)
	assert.Equal(t, "agent", members.Members[2].Name)
	assert.True(t, members.Members[2].IsBot)

	first := c.createRecord(args{f.field.UID: "first", status.UID: "optTodo", points.UID: 0.5, assignee.UID: []int64{f.bot.ID}})
	second := c.createRecord(args{f.field.UID: long, status.UID: "optDone", points.UID: 3})
	third := c.createRecord(args{f.field.UID: "third", points.UID: 1})
	uids := func(page mcpRecords) []string {
		return lo.Map(page.Records, func(r mcpRecord, _ int) string { return r.UID })
	}

	t.Run("query", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			in   args
			want []string
		}{
			{"newest first", args{}, []string{third.UID, second.UID, first.UID}},
			{"sort", args{"order": []args{{"fieldUID": points.UID, "order": "desc"}}}, []string{second.UID, third.UID, first.UID}},
			{"all the conditions", args{"filter": []args{{"fieldUID": points.UID, "operation": "gte", "value": "1"}, {"fieldUID": status.UID, "operation": "eq", "value": "optDone"}}}, []string{second.UID}},
			{"in", args{"filter": []args{{"fieldUID": status.UID, "operation": "in", "value": `["optTodo","optDone"]`}}}, []string{second.UID, first.UID}},
			{"empty", args{"filter": []args{{"fieldUID": status.UID, "operation": "empty"}}}, []string{third.UID}},
			{"me", args{"filter": []args{{"fieldUID": assignee.UID, "operation": "eq", "value": "@me"}}}, []string{first.UID}},
			{"no match", args{"filter": []args{{"fieldUID": f.field.UID, "operation": "eq", "value": "none"}}}, []string{}},
		} {
			var page mcpRecords
			c.call("query_records", tc.in, &page)
			assert.Equal(t, tc.want, uids(page), tc.name)
			assert.Equal(t, int64(len(tc.want)), page.Total, tc.name)
			assert.Zero(t, page.NextOffset, tc.name)
		}

		var page mcpRecords
		c.call("query_records", args{"limit": 2}, &page)
		assert.Equal(t, []string{third.UID, second.UID}, uids(page))
		assert.Equal(t, 2, page.NextOffset)
		page = mcpRecords{}
		c.call("query_records", args{"limit": 2, "offset": 2}, &page)
		assert.Equal(t, []string{first.UID}, uids(page))
		assert.Zero(t, page.NextOffset)
	})

	t.Run("query errors", func(t *testing.T) {
		for _, tc := range []struct {
			filter args
			want   string
		}{
			{args{"fieldUID": "fldmissing", "operation": "eq", "value": "x"}, `The field does not exist (field "fldmissing")`},
			{args{"fieldUID": "x' OR 1=1", "operation": "eq", "value": "x"}, `The field does not exist (field "x' OR 1=1")`},
			{args{"fieldUID": formula.UID, "operation": "eq", "value": "x"}, fmt.Sprintf(`Formula fields cannot be used in queries (field %q)`, formula.UID)},
			{args{"fieldUID": status.UID, "operation": "gt", "value": "x"}, fmt.Sprintf(`Unsupported filter condition (field %q (single_select) operation "gt")`, status.UID)},
			{args{"fieldUID": points.UID, "operation": "eq", "value": "many"}, `Invalid filter value (parse "many" as number)`},
		} {
			assert.Equal(t, tc.want, c.fail("query_records", args{"filter": []args{tc.filter}}))
		}
		assert.Contains(t, c.fail("query_records", args{"filter": []args{{"fieldUID": points.UID, "operation": "near", "value": "1"}}}), "enum")
		assert.Contains(t, c.fail("query_records", args{"limit": 101}), "maximum")
		assert.Contains(t, c.fail("query_records", args{"limit": "many"}), "limit")
		assert.Contains(t, c.fail("query_records", args{"sort": "points"}), "sort", "an unknown argument is refused rather than ignored")
		assert.Equal(t, `The field does not exist (field "fldmissing")`, c.fail("query_records", args{"fields": []string{"fldmissing"}}))
		assert.Equal(t, `The field does not exist (field "fldmissing")`, c.fail("get_record", args{"recordUID": first.UID, "fields": []string{"fldmissing"}}))
	})

	t.Run("large values", func(t *testing.T) {
		assert.Contains(t, second.Truncated, f.field.UID, "a write returns a summary as well")
		var page mcpRecords
		c.call("query_records", args{"filter": []args{{"fieldUID": status.UID, "operation": "eq", "value": "optDone"}}}, &page)
		require.Len(t, page.Records, 1)
		record := page.Records[0]
		assert.NotContains(t, record.Data, f.field.UID)
		assert.Equal(t, float64(3), record.Data[points.UID], "the other values stay")
		assert.Equal(t, long[:500*len("长")], record.Truncated[f.field.UID].Preview)
		assert.Equal(t, len(long)+2, record.Truncated[f.field.UID].Bytes)

		page = mcpRecords{}
		c.call("query_records", args{"fields": []string{points.UID}, "limit": 2}, &page)
		assert.Equal(t, map[string]interface{}{points.UID: float64(3)}, page.Records[1].Data)
		assert.Empty(t, page.Records[1].Truncated, "a field left out is not previewed either")

		var full mcpRecord
		c.call("get_record", args{"recordUID": second.UID}, &full)
		assert.Equal(t, long, full.Data[f.field.UID])
		full = mcpRecord{}
		c.call("get_record", args{"recordUID": second.UID, "fields": []string{f.field.UID}}, &full)
		assert.Equal(t, map[string]interface{}{f.field.UID: long}, full.Data)
	})

	t.Run("timeline", func(t *testing.T) {
		c.call("update_record", args{"recordUID": first.UID, "data": args{f.field.UID: long, status.UID: "optDone"}, "idempotencyKey": newKey()}, &mcpRecordResult{})
		var posted mcpCommentResult
		c.call("add_comment", args{"recordUID": first.UID, "body": long, "idempotencyKey": newKey()}, &posted)
		assert.True(t, posted.Result.Truncated)
		assert.Equal(t, long[:500*len("长")], posted.Result.Body)

		var items []*dto.TimelineItem
		cursor := ""
		for {
			var page dto.RecordTimelineResp
			in := args{"recordUID": first.UID, "limit": 1}
			if cursor != "" {
				in["cursor"] = cursor
			}
			c.call("get_record_timeline", in, &page)
			items = append(items, page.Items...)
			if cursor = page.NextCursor; cursor == "" {
				break
			}
		}
		require.Len(t, items, 4, "the comment, two changes and the creation")
		assert.Equal(t, "comment:"+strconv.FormatInt(posted.Result.ID, 10), items[0].ID)
		assert.True(t, items[0].Truncated)
		var full collab.Comment
		c.call("get_timeline_item", args{"recordUID": first.UID, "itemId": items[0].ID}, &full)
		assert.Equal(t, long, full.Body)

		title, ok := lo.Find(items, func(i *dto.TimelineItem) bool { return i.Change != nil && i.Change.FieldUID == f.field.UID })
		require.True(t, ok)
		assert.True(t, title.Truncated)
		assert.Empty(t, title.Change.NewValue)
		var change dto.RecordChange
		c.call("get_timeline_item", args{"recordUID": first.UID, "itemId": title.ID}, &change)
		require.Len(t, change.Fields, 1)
		assert.JSONEq(t, `"first"`, string(change.Fields[0].OldValue))
		assert.JSONEq(t, strconv.Quote(long), string(change.Fields[0].NewValue))
		assert.Contains(t, lo.Map(items, func(i *dto.TimelineItem, _ int) string { return i.Summary }), "Status: To do → Done")

		assert.Equal(t, "Invalid cursor", c.fail("get_record_timeline", args{"recordUID": first.UID, "cursor": "bogus"}))
		assert.Contains(t, c.fail("get_timeline_item", args{"recordUID": first.UID, "itemId": "12"}), "pattern")
	})

	t.Run("pages", func(t *testing.T) {
		for i := 0; i < 51; i++ {
			_, err := db.SLTables.Create(context.Background(), f.project.ID, db.CreateSLTableOptions{Name: "Table " + strconv.Itoa(i)})
			require.NoError(t, err)
		}
		var tables struct {
			Tables []struct{ Name string }
			Total  int64
		}
		c.call("list_tables", nil, &tables)
		assert.Len(t, tables.Tables, 50)
		assert.Equal(t, int64(52), tables.Total)
		c.call("list_tables", args{"page": 2}, &tables)
		require.Len(t, tables.Tables, 2)
		assert.Equal(t, "Table 50", tables.Tables[1].Name)
	})
}

func TestMCPEvents(t *testing.T) {
	ctx := context.Background()
	f := newMCPFixture(t)
	c := f.connect(f.botAll)
	read := func(in args) dto.EventsResp {
		t.Helper()
		var page dto.EventsResp
		c.call("read_events", in, &page)
		return page
	}

	start := read(nil)
	assert.Empty(t, start.Events, "the first read returns the current position")
	require.NotEmpty(t, start.Next)
	long := strings.Repeat("a", 2000)
	task := f.createRecord(f.token, long)
	response := call(t, f.router, f.token, http.MethodPost, f.base+"/tables/"+f.table.UID+"/records/"+task+"/comments", fmt.Sprintf(`{"body":"<@%d> please"}`, f.bot.ID))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	c.call("add_comment", args{"recordUID": task, "body": "on it", "idempotencyKey": newKey()}, &mcpCommentResult{})

	page := read(args{"after": start.Next})
	require.Len(t, page.Events, 3)
	assert.Equal(t, []string{db.EventRecordCreated, db.EventCommentCreated, db.EventCommentCreated}, lo.Map(page.Events, func(e *dto.Event, _ int) string { return e.Type }))
	assert.Equal(t, []int64{f.bot.ID}, page.Events[1].Addressed)
	assert.Equal(t, "bot", page.Events[2].Actor.Kind, "the writes through MCP belong to the bot")
	assert.Equal(t, f.bot.ID, page.Events[2].Actor.UserID)
	assert.False(t, page.HasMore)

	created := page.Events[0]
	assert.True(t, created.Truncated)
	assert.Empty(t, created.Changes[0].NewValue)
	var full dto.Event
	c.call("get_event", args{"eventId": created.ID}, &full)
	assert.JSONEq(t, strconv.Quote(long), string(full.Changes[0].NewValue))
	var comment collab.Comment
	c.call("get_timeline_item", args{"recordUID": task, "itemId": "comment:" + strconv.FormatInt(page.Events[1].Comment.ID, 10)}, &comment)
	assert.Contains(t, comment.Body, "please")

	assert.Len(t, read(args{"after": start.Next, "excludeSelf": true}).Events, 2)
	assert.Len(t, read(args{"after": start.Next, "types": []string{"comment.*"}}).Events, 2)
	assert.Len(t, read(args{"after": start.Next, "tables": []string{f.table.UID}, "types": []string{"record.created", "record.updated"}}).Events, 1)
	limited := read(args{"after": start.Next, "limit": 1})
	assert.Len(t, limited.Events, 1)
	assert.True(t, limited.HasMore)
	assert.Len(t, read(args{"after": limited.Next}).Events, 2)

	assert.Equal(t, "The cursor is invalid", c.fail("read_events", args{"after": "bogus"}))
	assert.Equal(t, "The cursor is invalid", c.fail("read_events", args{"after": base64Cursor(f.project.ID, 999)}), "a cursor after the current position")
	assert.Equal(t, "Unknown event type (record.nope)", c.fail("read_events", args{"types": []string{"record.nope"}}))
	assert.Equal(t, "The table tblmissing does not exist", c.fail("read_events", args{"tables": []string{"tblmissing"}}))
	assert.Equal(t, "The event does not exist or has been deleted", c.fail("get_event", args{"eventId": "evt_" + f.project.UID + "_999"}))
	assert.Equal(t, "The event does not exist or has been deleted", c.fail("get_event", args{"eventId": "bogus"}))

	require.NoError(t, f.db.Model(&db.ProjectEvent{}).Where("project_id = ?", f.project.ID).Update("created_at", dbutil.Now().Add(-48*time.Hour)).Error)
	_, err := db.ProjectEvents.Prune(ctx, f.project.ID, dbutil.Now().Add(-24*time.Hour), 2)
	require.NoError(t, err)
	message := c.fail("read_events", args{"after": start.Next})
	assert.Contains(t, message, "The events after the cursor have been deleted")
	_, positions, ok := strings.Cut(strings.TrimSuffix(message, ")"), "(current: ")
	require.True(t, ok, message)
	current, earliest, ok := strings.Cut(positions, ", earliest: ")
	require.True(t, ok, message)
	assert.Empty(t, read(args{"after": current}).Events)
	assert.Len(t, read(args{"after": earliest}).Events, 1, "the positions in the message can be read from")
}

func TestMCPWriteTools(t *testing.T) {
	ctx := context.Background()
	f := newMCPFixture(t)
	c := f.connect(f.botAll)
	status := f.addField("Status", db.SingleSelectFieldType, args{"options": []args{{"uid": "optTodo", "name": "To do"}, {"uid": "optDone", "name": "Done"}}})
	assignee := f.addField("Assignee", db.MemberFieldType, nil)
	created := f.addField("Created by", db.CreatedByFieldType, nil)
	outsider := f.member("outsider", "")

	record := c.createRecord(args{f.field.UID: "task", status.UID: "optTodo"})
	assert.Equal(t, f.bot.ID, record.CreatedBy.UserID)
	stored, err := db.SLRecords.GetByUID(ctx, f.table.ID, record.UID)
	require.NoError(t, err)

	update := func(data args) mcpRecord {
		t.Helper()
		var updated mcpRecordResult
		c.call("update_record", args{"recordUID": record.UID, "data": data, "idempotencyKey": newKey()}, &updated)
		return updated.Result
	}
	assert.Equal(t, map[string]interface{}{f.field.UID: "task", status.UID: "optDone"}, update(args{status.UID: "optDone"}).Data, "the other fields keep their values")
	assert.Equal(t, map[string]interface{}{status.UID: "optDone"}, update(args{f.field.UID: nil}).Data, "null clears a field")
	assert.Equal(t, map[string]interface{}{status.UID: "optDone"}, update(args{}).Data)
	changes, err := db.SLRecordChanges.ListByRecord(ctx, stored.ID, 0, 10)
	require.NoError(t, err)
	assert.Len(t, changes, 3, "the creation and two updates, the empty one changes nothing")
	for _, change := range changes {
		assert.Equal(t, f.bot.ID, change.UserID)
	}

	for _, tc := range []struct {
		data args
		want string
	}{
		{args{f.field.UID: "ok", status.UID: "Done"}, `Field type mismatch (field "Status")`},
		{args{f.field.UID: 5}, `Field type mismatch (field "Title")`},
		{args{"fldmissing": "x"}, `The field does not exist (field "fldmissing")`},
		{args{created.UID: "x"}, `System fields are read-only (field "Created by")`},
		{args{assignee.UID: []int64{outsider.ID}}, `The member is not in the project (field "Assignee")`},
		{args{assignee.UID: []int64{f.bot.ID, f.owner.ID}}, `Field type mismatch (field "Assignee")`},
	} {
		assert.Equal(t, tc.want, c.fail("create_record", args{"data": tc.data, "idempotencyKey": newKey()}))
		assert.Equal(t, tc.want, c.fail("update_record", args{"recordUID": record.UID, "data": tc.data, "idempotencyKey": newKey()}))
	}
	assert.Contains(t, c.fail("create_record", args{"data": "text", "idempotencyKey": newKey()}), "data")
	assert.Contains(t, c.fail("create_record", args{"data": args{}}), "idempotencyKey", "every write has a key")
	assert.Contains(t, c.fail("create_record", args{"data": args{}, "idempotencyKey": "with space"}), "pattern")
	var count int64
	require.NoError(t, f.db.Model(&db.SLRecord{}).Where("sl_table_id = ?", f.table.ID).Count(&count).Error)
	assert.Equal(t, int64(1), count, "the refused calls write nothing")

	t.Run("options depending on another table", func(t *testing.T) {
		source, err := db.SLTables.Create(ctx, f.project.ID, db.CreateSLTableOptions{Name: "Cities"})
		require.NoError(t, err)
		city, err := db.SLFields.Create(ctx, db.CreateSLFieldOptions{SLTableID: source.ID, Label: "City", Type: db.SingleSelectFieldType,
			Metadata: args{"options": []args{{"uid": "optA", "name": "A"}}}})
		require.NoError(t, err)
		open, err := db.SLFields.Create(ctx, db.CreateSLFieldOptions{SLTableID: source.ID, Label: "Open", Type: db.TextFieldType})
		require.NoError(t, err)
		var row mcpRecordResult
		c.call("create_record", args{"tableUID": source.UID, "data": args{city.UID: "optA", open.UID: "yes"}, "idempotencyKey": newKey()}, &row)
		branch := f.addField("Branch", db.SingleSelectFieldType, args{"optionsReference": args{
			"tableUID": source.UID, "fieldUID": city.UID, "conditions": []args{{"fieldUID": open.UID, "operation": "eq", "value": "yes"}},
		}})
		var schema struct {
			Fields []struct {
				UID     string
				Options []struct{ UID string }
			}
		}
		c.call("get_table_schema", nil, &schema)
		var option string
		for _, field := range schema.Fields {
			if field.UID == branch.UID {
				option = field.Options[0].UID
			}
		}
		require.NotEmpty(t, option)
		visit := c.createRecord(args{f.field.UID: "visit", branch.UID: option})
		c.call("update_record", args{"tableUID": source.UID, "recordUID": row.Result.UID, "data": args{open.UID: "no"}, "idempotencyKey": newKey()}, &row)

		// The value is no longer allowed, although neither the call nor the record has changed it.
		rename := args{"recordUID": visit.UID, "data": args{f.field.UID: "moved"}, "idempotencyKey": newKey()}
		assert.Equal(t, `Field type mismatch (field "Branch": value out of the options allowed by the other fields)`, c.fail("update_record", rename))
		rename["data"] = args{f.field.UID: "moved", branch.UID: nil}
		var renamed mcpRecordResult
		c.call("update_record", rename, &renamed)
		assert.Equal(t, map[string]interface{}{f.field.UID: "moved"}, renamed.Result.Data)
		require.NoError(t, f.db.Where("uid = ?", visit.UID).Delete(&db.SLRecord{}).Error)
	})

	comment := func(in args) mcpCommentResult {
		t.Helper()
		var posted mcpCommentResult
		c.call("add_comment", lo.Assign(args{"recordUID": record.UID, "idempotencyKey": newKey()}, in), &posted)
		return posted
	}
	root := comment(args{"body": fmt.Sprintf("<@%d> done", f.owner.ID)}).Result
	assert.Equal(t, f.bot.ID, root.Author.UserID)
	assert.Equal(t, []db.CommentMention{{UserID: f.owner.ID}}, root.Mentions)
	assert.False(t, root.Truncated)
	reply := comment(args{"body": "really", "replyToId": root.ID}).Result
	assert.Equal(t, root.ID, reply.RootID)
	for _, tc := range []struct {
		in   args
		want string
	}{
		{args{"body": "  "}, "The comment cannot be empty"},
		{args{"body": strings.Repeat("a", collab.MaxCommentLength+1)}, "A comment can have at most 10000 characters"},
		{args{"body": fmt.Sprintf("<@%d> hi", outsider.ID)}, fmt.Sprintf("The mentioned user is not in the project (user %d)", outsider.ID)},
		{args{"body": "hi", "replyToId": 99999}, "The comment does not exist"},
	} {
		assert.Equal(t, tc.want, c.fail("add_comment", lo.Assign(args{"recordUID": record.UID, "idempotencyKey": newKey()}, tc.in)))
	}

	deleted := call(t, f.router, f.token, http.MethodDelete, f.base+"/tables/"+f.table.UID+"/records/"+record.UID, "")
	require.Equal(t, http.StatusNoContent, deleted.Code)
	assert.Equal(t, "The record does not exist", c.fail("update_record", args{"recordUID": record.UID, "data": args{}, "idempotencyKey": newKey()}))
}

func TestMCPIdempotency(t *testing.T) {
	ctx := context.Background()
	f := newMCPFixture(t)
	c := f.connect(f.botAll)
	records := func() int64 {
		var n int64
		require.NoError(t, f.db.Model(&db.SLRecord{}).Where("sl_table_id = ?", f.table.ID).Count(&n).Error)
		return n
	}

	create := args{"data": args{f.field.UID: "once"}, "idempotencyKey": "create"}
	var first, second mcpRecordResult
	c.call("create_record", create, &first)
	// Another client of the same user, with its request IDs counted from the start again.
	f.connect(f.botAll).call("create_record", create, &second)
	assert.False(t, first.Replayed)
	assert.True(t, second.Replayed)
	assert.Equal(t, first.Result, second.Result)
	assert.Equal(t, int64(1), records())

	c.call("create_record", lo.Assign(create, args{"idempotencyKey": "another"}), &second)
	assert.Equal(t, int64(2), records(), "another key writes the same content again")
	f.connect(f.tokenOf(f.owner, allScopes)).call("create_record", create, &second)
	assert.Equal(t, int64(3), records(), "the keys of the users are separate")

	reused := "This Idempotency-Key has been used for a different request"
	assert.Equal(t, reused, c.fail("create_record", args{"data": args{f.field.UID: "other"}, "idempotencyKey": "create"}))
	assert.Equal(t, reused, c.fail("add_comment", args{"recordUID": first.Result.UID, "body": "hi", "idempotencyKey": "create"}))
	rest := call(t, f.router, f.botAll, http.MethodPost, f.base+"/tables/"+f.table.UID+"/records", `{"data":{"`+f.field.UID+`":"once"}}`, "Idempotency-Key", "create")
	assert.Equal(t, http.StatusUnprocessableEntity, rest.Code, "the REST API shares the keys")

	// The same value set again after another one is a new write, only the key tells it from a retry.
	set := func(value, key string) {
		c.call("update_record", args{"recordUID": first.Result.UID, "data": args{f.field.UID: value}, "idempotencyKey": key}, &mcpRecordResult{})
	}
	set("A", "set-1")
	set("B", "set-2")
	set("A", "set-3")
	set("B", "set-2")
	record, err := db.SLRecords.GetByUID(ctx, f.table.ID, first.Result.UID)
	require.NoError(t, err)
	assert.Contains(t, string(record.Data), `"A"`, "a late retry does not overwrite")

	comment := args{"recordUID": first.Result.UID, "body": "done", "idempotencyKey": "comment"}
	var posted, replayed mcpCommentResult
	c.call("add_comment", comment, &posted)
	c.call("add_comment", comment, &replayed)
	assert.True(t, replayed.Replayed)
	assert.Equal(t, posted.Result.ID, replayed.Result.ID)

	// A refused call frees its key for the corrected one.
	before := records()
	assert.Contains(t, c.fail("create_record", args{"data": args{f.field.UID: 1}, "idempotencyKey": "corrected"}), "Field type mismatch")
	c.call("create_record", args{"data": args{f.field.UID: "1"}, "idempotencyKey": "corrected"}, &second)
	assert.False(t, second.Replayed)
	assert.Equal(t, before+1, records())

	// Only one of the calls at the same time writes.
	before = records()
	var wg sync.WaitGroup
	results := make([]*mcp.CallToolResult, 8)
	for i := range results {
		wg.Go(func() {
			results[i], _ = c.CallTool(ctx, &mcp.CallToolParams{Name: "create_record", Arguments: args{
				"projectUID": f.project.UID, "tableUID": f.table.UID, "data": args{f.field.UID: "parallel"}, "idempotencyKey": "parallel",
			}})
		})
	}
	wg.Wait()
	written := 0
	for _, result := range results {
		require.NotNil(t, result)
		if result.IsError {
			assert.Contains(t, resultText(result), "is still being processed")
		} else if strings.Contains(resultText(result), `"replayed":false`) {
			written++
		}
	}
	assert.Equal(t, 1, written)
	assert.Equal(t, before+1, records())

	require.NoError(t, db.ProjectMembers.Set(ctx, f.project.ID, f.bot.ID, db.ProjectRoleViewer))
	assert.Equal(t, "You do not have edit permission", c.fail("create_record", create), "a replay needs the access of the write")
	require.NoError(t, db.ProjectMembers.Delete(ctx, f.project.ID, f.bot.ID))
	assert.Contains(t, c.fail("add_comment", comment), "You do not have access to this base")
}

// TestDisconnectDuringWrite covers the REST API as well, the retries of both rely on the same keys.
func TestDisconnectDuringWrite(t *testing.T) {
	f := newMCPFixture(t)
	data := `{"` + f.field.UID + `":"lost"}`
	for _, tc := range []struct {
		name, url, body string
		processing      string
		replayed        func(response *http.Response, body string) bool
	}{
		{
			"MCP", f.url,
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_record","arguments":{"projectUID":"` + f.project.UID + `","tableUID":"` + f.table.UID + `","data":` + data + `,"idempotencyKey":"MCP"}}}`,
			"is still being processed",
			func(_ *http.Response, body string) bool { return strings.Contains(body, `"replayed":true`) },
		},
		{
			"REST", strings.TrimSuffix(f.url, "/_/mcp") + f.base + "/tables/" + f.table.UID + "/records", `{"data":` + data + `}`,
			"is still being processed",
			func(response *http.Response, _ string) bool {
				return response.Header.Get("Idempotent-Replayed") == "true"
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			send := func(ctx context.Context) (*http.Response, string, error) {
				request, err := http.NewRequestWithContext(ctx, http.MethodPost, tc.url, strings.NewReader(tc.body))
				require.NoError(t, err)
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("Accept", "application/json, text/event-stream")
				request.Header.Set("Idempotency-Key", tc.name)
				response, err := bearerTransport(f.botAll).RoundTrip(request)
				if err != nil {
					return nil, "", err
				}
				defer func() { _ = response.Body.Close() }()
				body, err := io.ReadAll(response.Body)
				return response, string(body), err
			}
			count := func() (n int64) {
				require.NoError(t, f.db.Model(&db.SLRecord{}).Where("sl_table_id = ?", f.table.ID).Count(&n).Error)
				return n
			}
			before := count()

			// The write waits for the lock of the table when the client gives up.
			lock := f.db.Begin()
			t.Cleanup(func() { lock.Rollback() })
			require.NoError(t, dbutil.LockTable(context.Background(), lock, f.table.ID))
			ctx, disconnect := context.WithCancel(context.Background())
			defer disconnect()
			done := make(chan error, 1)
			go func() {
				_, _, err := send(ctx)
				done <- err
			}()
			require.Eventually(t, func() bool {
				_, err := db.IdempotencyKeys.Get(context.Background(), f.bot.ID, tc.name)
				return err == nil
			}, 5*time.Second, 10*time.Millisecond)
			disconnect()
			require.ErrorIs(t, <-done, context.Canceled)
			time.Sleep(200 * time.Millisecond)

			// The write goes on: canceling it while it commits would free the key of a write that has taken effect.
			retry, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, body, err := send(retry)
			require.NoError(t, err, "the key is held by the first request")
			assert.Contains(t, body, tc.processing)
			require.NoError(t, lock.Rollback().Error)
			require.Eventually(t, func() bool {
				response, body, err := send(context.Background())
				return err == nil && response.StatusCode == http.StatusOK && tc.replayed(response, body)
			}, 5*time.Second, 20*time.Millisecond, "the retry gets the result of the first request")
			assert.Equal(t, before+1, count())
		})
	}
}

func TestMCPProtocol(t *testing.T) {
	f := newMCPFixture(t)
	send := func(body string, header ...string) *httptest.ResponseRecorder {
		return call(t, f.router, f.botAll, http.MethodPost, "/_/mcp", body, append([]string{"Accept", "application/json, text/event-stream"}, header...)...)
	}

	// The handshake of a client that knows none of the later versions and headers.
	response := send(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"old","version":"1"}}}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, "application/json", response.Header().Get("Content-Type"))
	assert.Empty(t, response.Header().Get("Mcp-Session-Id"))
	var initialized struct {
		Result struct {
			ProtocolVersion string
			Capabilities    map[string]interface{}
		}
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &initialized))
	assert.Equal(t, "2025-03-26", initialized.Result.ProtocolVersion)
	assert.Equal(t, map[string]interface{}{"tools": map[string]interface{}{}}, initialized.Result.Capabilities)
	assert.Equal(t, http.StatusAccepted, send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`).Code)
	response = send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_projects","arguments":{}}}`)
	assert.Contains(t, response.Body.String(), f.project.UID)

	// A reverse proxy on the same host connects from the loopback address and keeps the public name.
	proxied, err := http.NewRequest(http.MethodPost, f.url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	require.NoError(t, err)
	proxied.Host = "sayrud.example.com"
	proxied.Header.Set("Content-Type", "application/json")
	proxied.Header.Set("Accept", "application/json, text/event-stream")
	pong, err := bearerTransport(f.botAll).RoundTrip(proxied)
	require.NoError(t, err)
	_ = pong.Body.Close()
	assert.Equal(t, http.StatusOK, pong.StatusCode)

	batch := send(`[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","id":2,"method":"ping"},{"jsonrpc":"2.0","id":3,"method":"ping"}]`)
	require.Equal(t, http.StatusOK, batch.Code, batch.Body.String())
	assert.Equal(t, 2, strings.Count(batch.Body.String(), "batches are not supported"), "a request makes a single call")

	meta := `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"new","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}}`
	response = send(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{`+meta+`}}`, "Mcp-Protocol-Version", "2026-07-28", "Mcp-Method", "tools/list")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"cacheScope":"private"`, "the tools depend on the token")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	listen, err := http.NewRequestWithContext(ctx, http.MethodPost, f.url,
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"subscriptions/listen","params":{"notifications":{"toolsListChanged":true},`+meta+`}}`))
	require.NoError(t, err)
	for name, value := range map[string]string{
		"Content-Type": "application/json", "Accept": "application/json, text/event-stream", "Mcp-Protocol-Version": "2026-07-28", "Mcp-Method": "subscriptions/listen",
	} {
		listen.Header.Set(name, value)
	}
	stream, err := bearerTransport(f.botAll).RoundTrip(listen)
	require.NoError(t, err)
	defer func() { _ = stream.Body.Close() }()
	assert.Equal(t, http.StatusOK, stream.StatusCode)
	_, err = io.Copy(io.Discard, stream.Body)
	assert.NoError(t, err, "a subscription does not hold the connection")

	for name, tc := range map[string]struct {
		code   int
		body   string
		header []string
	}{
		"not JSON":     {http.StatusBadRequest, `{`, nil},
		"content type": {http.StatusUnsupportedMediaType, `{}`, []string{"Content-Type", "text/plain"}},
		"accept":       {http.StatusBadRequest, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, []string{"Accept", "application/json"}},
		"too large":    {http.StatusRequestEntityTooLarge, `{"jsonrpc":"2.0","id":1,"method":"` + strings.Repeat("a", 4<<20) + `"}`, nil},
	} {
		assert.Equal(t, tc.code, send(tc.body, tc.header...).Code, name)
	}
}

// isolatedCalls keeps the user IDs of a test apart from the ones of the other tests sharing the Redis.
type isolatedCalls struct {
	redis.MCPCallsStore
	offset int64
}

func (c isolatedCalls) Count(ctx context.Context, userID int64) (int64, time.Duration, error) {
	return c.MCPCallsStore.Count(ctx, c.offset+userID)
}

func TestMCPRateLimit(t *testing.T) {
	address := os.Getenv("REDIS_TEST_ADDRESS")
	if address == "" {
		t.Skip("REDIS_TEST_ADDRESS is not set")
	}
	f := newMCPFixture(t)
	rdb := goredis.NewClient(&goredis.Options{Addr: address})
	previousLimit, previousCalls := conf.MCP.CallsPerMinute, redis.MCPCalls
	t.Cleanup(func() {
		conf.MCP.CallsPerMinute, redis.MCPCalls = previousLimit, previousCalls
		_ = rdb.Close()
	})
	conf.MCP.CallsPerMinute, redis.MCPCalls = 3, isolatedCalls{redis.NewMCPCallsStore(rdb), rand.Int64N(1<<40) + 1<<40}
	// Keep the calls in one window.
	if left := time.Minute - time.Duration(time.Now().Unix()%60)*time.Second; left < 5*time.Second {
		time.Sleep(left)
	}

	c := f.connect(f.botAll)
	c.call("list_projects", nil, &struct{}{})
	c.fail("query_records", args{"limit": 1000})
	other := f.connect(f.tokenOf(f.bot, allScopes))
	other.call("list_projects", nil, &struct{}{})
	message := other.fail("list_projects", nil)
	assert.Regexp(t, `^At most 3 tool calls are allowed per minute, try again in \d+ seconds$`, message, "the tokens of a user share the limit, and the refused calls count")
	assert.Equal(t, message[:20], c.fail("create_record", args{"data": args{}, "idempotencyKey": "limited"})[:20])
	assert.NotEmpty(t, c.tools(), "listing the tools is not limited")
	f.connect(f.tokenOf(f.owner, allScopes)).call("list_projects", nil, &struct{}{})

	// The limit does not take the endpoint down with Redis.
	broken := goredis.NewClient(&goredis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	t.Cleanup(func() { _ = broken.Close() })
	redis.MCPCalls = redis.NewMCPCallsStore(broken)
	c.call("list_projects", nil, &struct{}{})
}
