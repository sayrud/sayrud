package api

import (
	"cmp"
	stdcontext "context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/samber/lo"
	"github.com/sirupsen/logrus"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/appconst"
	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/conf"
	"github.com/wuhan005/sayrud/internal/context"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/eventstream"
	"github.com/wuhan005/sayrud/internal/i18n"
	"github.com/wuhan005/sayrud/internal/middleware"
	"github.com/wuhan005/sayrud/internal/redis"
)

// MCP serves the tools for the agents speaking the Model Context Protocol, the tools are in mcp_tools.go.
var MCP mcpRoute

type mcpRoute struct{}

// mcpInstructions tells the model how the tools work together, it takes the name and the ID of the user.
const mcpInstructions = `Sayrud is a collaborative spreadsheet: a project (a "base" in the web app) has tables, a table has fields and records, and a record has a timeline of comments and field changes.
You act as %q, user ID %d.
Everything is addressed by UID: go from list_projects to list_tables to get_table_schema, then query_records.
Record data is keyed by field UID. Select values are option UIDs from get_table_schema, and users are IDs from list_members; mention a user in a comment as <@ID>.
Lists are summaries: a value over 1 KiB is replaced by a preview under "truncated". Read the full content with get_record, get_timeline_item or get_event.
Every write takes an idempotencyKey: a new random UUID for each write. Repeat a key with the same arguments only when you did not get the result of the call; "replayed": true means the write had already been done.`

// Serve handles a message of the Streamable HTTP transport. It is stateless: every request gets its own server with the tools its token grants.
func (mcpRoute) Serve(ctx context.Context, hub *collab.Hub, tx dbutil.Transactor, user *db.User, token *db.AccessToken) {
	c := &mcpCaller{
		ctx:   ctx.Request().Context(),
		hub:   hub,
		db:    gormOf(tx),
		user:  user,
		token: token,
		tr:    ctx.Tr,
	}
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return c.server() }, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		// The protection refuses every request from a reverse proxy on the same host. It keeps the pages rebinding their DNS name to this host
		// from using the credentials of the browser, but this endpoint only takes the token.
		DisableLocalhostProtection: true,
	})
	handler.ServeHTTP(ctx.ResponseWriter(), ctx.Request().Request)
}

// mcpSchemaCache keeps the resolved schemas of mcpTools, since every request has its own server.
var mcpSchemaCache = mcp.NewSchemaCache()

// mcpCaller is the user calling the tools in a request.
type mcpCaller struct {
	// ctx is the context of the HTTP request, except for the writes, see once. The one the SDK passes to the tools is not canceled
	// with the request in the older protocols.
	ctx stdcontext.Context
	// hub applies record and comment changes made through write tools.
	hub *collab.Hub
	// db loads related data when rendering project events for tools.
	db *gorm.DB
	// user is the authenticated user or bot on whose behalf the tools run.
	user *db.User
	// token restricts the tools and projects available to the caller.
	token *db.AccessToken
	// tr translates the messages in the language of the request.
	tr func(key string, args ...interface{}) string
	// calls counts the calls in the request.
	calls atomic.Int32
}

// server returns the server of the request, the tools out of the scopes of the token or not for its user are not listed.
func (c *mcpCaller) server() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{
		Name:    "sayrud",
		Title:   "Sayrud",
		Version: cmp.Or(appconst.BuildVersion, "dev"),
	}, &mcp.ServerOptions{
		Instructions: fmt.Sprintf(mcpInstructions, c.user.UserName, c.user.ID),
		// Without listChanged there is nothing to subscribe to, so subscriptions/listen returns at once instead of holding the connection.
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
		SchemaCache:  mcpSchemaCache,
		// The tools depend on the token, the default is public.
		SetCacheable: func(_ stdcontext.Context, _ mcp.Request, cacheable *mcp.Cacheable) { cacheable.CacheScope = "private" },
	})
	for _, tool := range mcpTools {
		if c.token.HasScope(tool.scope) && (c.user.IsBot() || !tool.botsOnly) {
			tool.register(s, c)
		}
	}
	s.AddReceivingMiddleware(c.guard)
	return s
}

// guard checks the messages before they reach the tools, and turns a panic into an error.
func (c *mcpCaller) guard(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx stdcontext.Context, method string, req mcp.Request) (result mcp.Result, err error) {
		// The SDK handles the messages in goroutines of its own, where a panic is out of reach of flamego.Recovery and ends the process.
		defer func() {
			if p := recover(); p != nil {
				logrus.WithContext(c.ctx).WithField("method", method).Errorf("Panic in MCP server: %v\n%s", p, debug.Stack())
				result, err = nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: c.tr("common::internal_error")}
			}
		}()
		// Only the 2025-03-26 protocol has batches, which put any number of calls in a request.
		if !strings.HasPrefix(method, "notifications/") && c.calls.Add(1) > 1 {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidRequest, Message: "batches are not supported"}
		}
		if call, ok := req.(*mcp.CallToolRequest); ok {
			if err := c.checkCall(call.Params.Name); err != nil {
				return c.failure(call.Params.Name, err), nil
			}
		}
		return next(ctx, method, req)
	}
}

// checkCall counts the call against the limit of the user, and refuses the tools which are not listed.
func (c *mcpCaller) checkCall(name string) error {
	if limit := conf.MCP.CallsPerMinute; limit > 0 {
		count, reset, err := redis.MCPCalls.Count(c.ctx, c.user.ID)
		if err != nil {
			logrus.WithContext(c.ctx).WithError(err).Warn("Failed to count MCP calls")
		} else if count > int64(limit) {
			return i18n.Errorf("mcp::rate_limited", limit, int(reset/time.Second))
		}
	}
	// The unknown tools are left to the SDK.
	tool, ok := lo.Find(mcpTools, func(t mcpTool) bool { return t.name == name })
	if ok && !c.token.HasScope(tool.scope) {
		return i18n.Errorf("auth::token_scope_required", string(tool.scope))
	}
	if ok && tool.botsOnly && !c.user.IsBot() {
		return i18n.Errorf("mcp::bots_only")
	}
	return nil
}

// failure returns the tool error, which the model reads and acts on unlike the errors of the protocol.
func (c *mcpCaller) failure(tool string, err error) *mcp.CallToolResult {
	result := &mcp.CallToolResult{}
	result.SetError(errors.New(c.explain(tool, err)))
	return result
}

// explain returns the message the REST API responds for the error, the unexpected errors are logged and hidden.
// The messages do not tell which field or value is wrong, so they are followed by the context of the error in English.
func (c *mcpCaller) explain(tool string, err error) string {
	var localized *i18n.Error
	if errors.As(err, &localized) {
		return c.tr(localized.Key, localized.Args...)
	}
	key, args, ok := mcpErrorKey(err)
	if !ok {
		logrus.WithContext(c.ctx).WithError(err).WithField("tool", tool).Error("Failed to call MCP tool")
		return c.tr("common::internal_error")
	}
	message := c.tr(key, args...)
	if detail, ok := strings.CutSuffix(err.Error(), ": "+errors.UnwrapAll(err).Error()); ok {
		message += " (" + detail + ")"
	}
	return message
}

// mcpErrorKey returns the message of the errors the agent can act on, ok is false if the error is unexpected.
func mcpErrorKey(err error) (key string, args []interface{}, ok bool) {
	if key, ok := queryErrorResponse(err); ok {
		return key, nil, true
	}
	if _, key, args, ok := recordErrorResponse(err); ok {
		return key, args, true
	}
	if _, key, args, ok := commentErrorKey(err); ok {
		return key, args, true
	}
	switch {
	case errors.Is(err, db.ErrProjectNotFound):
		return "project::not_found", nil, true
	case errors.Is(err, db.ErrSLTableNotFound):
		return "table::not_found", nil, true
	case errors.Is(err, db.ErrSLRecordChangeNotFound):
		return "record::change_not_found", nil, true
	case errors.Is(err, db.ErrProjectEventNotFound):
		return "events::not_found", nil, true
	case errors.Is(err, eventstream.ErrInvalidCursor):
		return "events::invalid_cursor", nil, true
	case errors.Is(err, eventstream.ErrCursorExpired):
		return "events::cursor_expired", nil, true
	case errors.Is(err, eventstream.ErrInvalidType):
		return "events::invalid_type", nil, true
	case errors.Is(err, middleware.ErrIdempotencyKeyReused):
		return "idempotency::key_reused", nil, true
	case errors.Is(err, middleware.ErrIdempotencyInProgress):
		return "idempotency::in_progress", nil, true
	default:
		return "", nil, false
	}
}

// project returns the project if the user has at least the role on it, by the same rules as Projecter and RequireRole.
func (c *mcpCaller) project(uid string, min db.ProjectRole) (*db.Project, error) {
	project, err := db.Projects.GetByUID(c.ctx, uid)
	if err != nil {
		return nil, err
	}
	if !c.token.AllowsProject(project.ID) {
		return nil, i18n.Errorf("auth::token_project_denied")
	}
	role, _, key, err := projectRole(c.ctx, project, c.user, c.token)
	if err != nil {
		return nil, errors.Wrap(err, "get project role")
	}
	if key != "" {
		return nil, i18n.Errorf(key)
	}
	if !role.AtLeast(min) {
		return nil, i18n.Errorf(roleDeniedKeys[min])
	}
	return project, nil
}

// table returns the table with its project, by the same rules as project and Tabler.
func (c *mcpCaller) table(in mcpTableInput, min db.ProjectRole) (*db.Project, *db.SLTable, error) {
	project, err := c.project(in.ProjectUID, min)
	if err != nil {
		return nil, nil, err
	}
	table, err := db.SLTables.GetByUID(c.ctx, in.TableUID)
	if err != nil {
		return nil, nil, err
	}
	if table.ProjectID != project.ID {
		return nil, nil, db.ErrSLTableNotFound
	}
	return project, table, nil
}

// record returns the record with its project and table, by the same rules as table and Recorder.
func (c *mcpCaller) record(in mcpRecordInput, min db.ProjectRole) (*db.Project, *db.SLTable, *db.SLRecord, error) {
	project, table, err := c.table(in.mcpTableInput, min)
	if err != nil {
		return nil, nil, nil, err
	}
	record, err := db.SLRecords.GetByUID(c.ctx, in.RecordUID)
	if err != nil {
		return nil, nil, nil, err
	}
	if record.SLTableID != table.ID {
		return nil, nil, nil, db.ErrSLRecordNotFound
	}
	return project, table, record, nil
}

// mcpWriteInput is the input of a write tool, it embeds mcpWriteKey.
type mcpWriteInput interface {
	key() string
}

type mcpWriteKey struct {
	IdempotencyKey mcpIdempotencyKey `json:"idempotencyKey" jsonschema:"A new random UUID for each write. Repeat it with the same arguments only to retry a call whose result you did not get"`
}

func (k mcpWriteKey) key() string {
	return string(k.IdempotencyKey)
}

// mcpWrite runs a checked write and returns its result. It must use the context, and nothing may fail once it has committed.
type mcpWrite func(ctx stdcontext.Context) (interface{}, error)

// mcpWriteResult is the output of a write tool.
type mcpWriteResult struct {
	// Result holds the JSON result of the original write, including on replay.
	Result json.RawMessage `json:"result"`
	// Replayed reports whether an earlier call completed the write with the same key.
	Replayed bool `json:"replayed"`
}

// once runs the write at most once for the key of the input, a call repeating both gets the first result again.
// The key is kept only if the write succeeds: a failed one has changed nothing, and the agent usually corrects the input and tries again with the same key.
func (c *mcpCaller) once(tool string, in mcpWriteInput, write mcpWrite) (*mcpWriteResult, error) {
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, errors.Wrap(err, "encode input")
	}
	hash := sha256.Sum256(append([]byte("mcp:"+tool+":"), raw...))
	claim, completed, err := middleware.ClaimIdempotencyKey(c.ctx, c.user.ID, in.key(), hex.EncodeToString(hash[:]))
	if err != nil {
		return nil, err
	}
	if completed != nil {
		if completed.ResponseOmitted {
			return nil, i18n.Errorf("idempotency::response_omitted")
		}
		return &mcpWriteResult{Result: completed.ResponseBody, Replayed: true}, nil
	}

	var response *db.IdempotentResponse
	defer func() { middleware.SettleIdempotencyKey(c.ctx, claim, response) }()
	ctx, cancel := middleware.IdempotentWriteContext(c.ctx)
	defer cancel()
	out, err := write(ctx)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(out)
	if err != nil {
		return nil, errors.Wrap(err, "encode result")
	}
	response = &db.IdempotentResponse{
		Status:      http.StatusOK,
		ContentType: "application/json",
		Body:        body,
	}
	return &mcpWriteResult{Result: body}, nil
}

// mcpTool is a tool offered to the tokens with the scope.
type mcpTool struct {
	// name identifies the tool in MCP discovery and calls.
	name string
	// scope is the token permission required to list and call this tool.
	scope db.AccessTokenScope
	// botsOnly offers the tool only to the bots.
	botsOnly bool
	// register adds the tool to the server of the request of the caller.
	register func(s *mcp.Server, c *mcpCaller)
}

func newMCPTool[In any](name string, scope db.AccessTokenScope, description string, annotations *mcp.ToolAnnotations, call func(*mcpCaller, In) (interface{}, error)) mcpTool {
	if annotations.OpenWorldHint == nil {
		annotations.OpenWorldHint = lo.ToPtr(false)
	}
	tool := &mcp.Tool{
		Name:        name,
		Description: description,
		InputSchema: mcpSchema[In](),
		Annotations: annotations,
	}
	return mcpTool{name: name, scope: scope, register: func(s *mcp.Server, c *mcpCaller) {
		mcp.AddTool(s, tool, func(_ stdcontext.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, interface{}, error) {
			out, err := call(c, in)
			if err != nil {
				return c.failure(name, err), nil, nil
			}
			return nil, out, nil
		})
	}}
}

// newMCPReadTool returns a tool that changes nothing.
func newMCPReadTool[In any](name string, scope db.AccessTokenScope, description string, read func(*mcpCaller, In) (interface{}, error)) mcpTool {
	return newMCPTool(name, scope, description, &mcp.ToolAnnotations{ReadOnlyHint: true}, read)
}

// newMCPWriteTool returns a tool that runs once for each idempotency key. prepare checks the access and returns the write,
// so that a replay needs the same access as the write. destructive tells the clients that the tool replaces existing data.
func newMCPWriteTool[In mcpWriteInput](name, description string, destructive bool, prepare func(*mcpCaller, In) (mcpWrite, error)) mcpTool {
	annotations := &mcp.ToolAnnotations{IdempotentHint: true, DestructiveHint: &destructive}
	return newMCPTool(name, db.AccessTokenScopeWrite, description, annotations, onceMCP(name, prepare))
}

// onceMCP runs the writes of a tool once for each idempotency key.
func onceMCP[In mcpWriteInput](name string, prepare func(*mcpCaller, In) (mcpWrite, error)) func(c *mcpCaller, in In) (interface{}, error) {
	return func(c *mcpCaller, in In) (interface{}, error) {
		write, err := prepare(c, in)
		if err != nil {
			return nil, err
		}
		return c.once(name, in, write)
	}
}

// forBots returns the tool offered only to the bots.
func (t mcpTool) forBots() mcpTool {
	t.botsOnly = true
	return t
}

// The arguments with restricted values.
type (
	// mcpLimit is the size of a page, defaultPageLimit if 0.
	mcpLimit int
	// mcpOrder is asc or desc, empty for the default.
	mcpOrder          string
	mcpTimelineItemID string
	mcpIdempotencyKey string
)

func (l mcpLimit) value() int {
	return cmp.Or(int(l), defaultPageLimit)
}

var mcpTypeSchemas = map[reflect.Type]*jsonschema.Schema{
	reflect.TypeFor[mcpLimit]():          {Type: "integer", Minimum: lo.ToPtr(1.0), Maximum: lo.ToPtr(float64(maxPageLimit))},
	reflect.TypeFor[mcpOrder]():          {Type: "string", Enum: []interface{}{"asc", "desc"}},
	reflect.TypeFor[mcpTimelineItemID](): {Type: "string", Pattern: `^(comment|change):[0-9]+$`},
	// The same characters and length as the Idempotency-Key header.
	reflect.TypeFor[mcpIdempotencyKey](): {Type: "string", Pattern: `^[!-~]{1,255}$`},
	reflect.TypeFor[db.FilterOperation](): {Type: "string", Enum: lo.Map([]db.FilterOperation{
		db.FilterOperationEqual, db.FilterOperationNotEqual,
		db.FilterOperationGreaterThan, db.FilterOperationLessThan, db.FilterOperationGreaterThanOrEqual, db.FilterOperationLessThanOrEqual,
		db.FilterOperationIn, db.FilterOperationNotIn, db.FilterOperationLike,
		db.FilterOperationEmpty, db.FilterOperationNotEmpty,
	}, func(o db.FilterOperation, _ int) interface{} { return string(o) })},
	reflect.TypeFor[db.ReportStatus](): {Type: "string", Enum: []interface{}{
		string(db.ReportProgress), string(db.ReportWaiting), string(db.ReportReady), string(db.ReportBlocked), string(db.ReportFailed), string(db.ReportEnded),
	}},
	reflect.TypeFor[db.TaskOutcome](): {Type: "string", Enum: []interface{}{
		string(db.TaskOutcomeCompleted), string(db.TaskOutcomeMerged), string(db.TaskOutcomeClosed), string(db.TaskOutcomeStopped), string(db.TaskOutcomeDropped),
	}},
}

// mcpSchema returns the JSON Schema of the input of a tool.
func mcpSchema[In any]() *jsonschema.Schema {
	schema, err := jsonschema.For[In](&jsonschema.ForOptions{TypeSchemas: mcpTypeSchemas})
	if err != nil {
		panic("mcp: " + err.Error())
	}
	requireArrays(schema)
	return schema
}

// requireArrays makes the arrays of the schema not nullable. They are inferred as nullable, which some model providers reject.
func requireArrays(schema *jsonschema.Schema) {
	if schema == nil {
		return
	}
	if slices.Equal(schema.Types, []string{"null", "array"}) {
		schema.Type, schema.Types = "array", nil
	}
	requireArrays(schema.Items)
	for _, property := range schema.Properties {
		requireArrays(property)
	}
}
