package api

import (
	stdcontext "context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flamego/flamego"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/context"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/i18n"
)

// mcpKeysStore records how the claims of the idempotency keys end.
type mcpKeysStore struct {
	// IdempotencyKeysStore supplies the store interface for methods the test does not override.
	db.IdempotencyKeysStore
	// claimed and hashes pair keys with request hashes. The released and completed slices track each outcome.
	claimed, hashes, released, completed []string
	// omitted makes every key completed with a result too large to keep.
	omitted bool
}

func (s *mcpKeysStore) Claim(_ stdcontext.Context, userID int64, key, hash string) (*db.IdempotencyClaim, error) {
	s.claimed, s.hashes = append(s.claimed, key), append(s.hashes, hash)
	if s.omitted {
		return nil, db.ErrIdempotencyKeyTaken
	}
	return &db.IdempotencyClaim{UserID: userID, Key: key}, nil
}

func (s *mcpKeysStore) Get(stdcontext.Context, int64, string) (*db.IdempotencyKey, error) {
	return &db.IdempotencyKey{RequestHash: s.hashes[len(s.hashes)-1], Status: db.IdempotencyKeyCompleted, ResponseOmitted: true}, nil
}

func (s *mcpKeysStore) Release(_ stdcontext.Context, claim *db.IdempotencyClaim) error {
	s.released = append(s.released, claim.Key)
	return nil
}

func (s *mcpKeysStore) Complete(_ stdcontext.Context, claim *db.IdempotencyClaim, _ db.IdempotentResponse) error {
	s.completed = append(s.completed, claim.Key)
	return nil
}

// sendMCP sends the message to the endpoint as a user whose token has all the scopes, and returns the error of the protocol or decodes the result.
func sendMCP(t *testing.T, message string, result interface{}) string {
	t.Helper()
	f := flamego.New()
	f.Use(i18n.Middleware(), context.Contexter(nil))
	f.Map(&collab.Hub{}, &db.User{Model: dbutil.Model{ID: 7}, UserName: "agent", Kind: db.UserKindBot}, &db.AccessToken{ID: 1, UserID: 7, Scopes: db.AccessTokenScopes})
	f.Any("/_/mcp", MCP.Serve)
	request := httptest.NewRequest(http.MethodPost, "/_/mcp", strings.NewReader(message))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Accept-Language", "en")
	response := httptest.NewRecorder()
	f.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var body struct {
		Result json.RawMessage
		Error  *struct{ Message string }
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	if body.Error != nil {
		return body.Error.Message
	}
	require.NoError(t, json.Unmarshal(body.Result, result))
	return ""
}

type mcpCallResult struct {
	IsError bool
	Content []struct{ Text string }
}

func TestMCPToolWrapper(t *testing.T) {
	previousTools, previousKeys := mcpTools, db.IdempotencyKeys
	t.Cleanup(func() { mcpTools, db.IdempotencyKeys = previousTools, previousKeys })
	keys := &mcpKeysStore{}
	db.IdempotencyKeys = keys
	mcpTools = []mcpTool{
		newMCPReadTool("read", db.AccessTokenScopeRead, "Panics", func(*mcpCaller, struct{}) (interface{}, error) { panic("secret detail") }),
		newMCPWriteTool("write", "Panics after claiming the key", false, func(*mcpCaller, mcpWriteKey) (mcpWrite, error) {
			return func(stdcontext.Context) (interface{}, error) { panic("secret detail") }, nil
		}),
		newMCPWriteTool("fine", "Writes", false, func(*mcpCaller, mcpWriteKey) (mcpWrite, error) {
			return func(stdcontext.Context) (interface{}, error) { return "ok", nil }, nil
		}),
	}

	// The SDK does not recover the tools: without the guard this test process ends here.
	for _, params := range []string{`{"name":"read","arguments":{}}`, `{"name":"write","arguments":{"idempotencyKey":"panicked"}}`} {
		assert.Equal(t, "Internal server error", sendMCP(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+params+`}`, nil))
	}
	assert.Equal(t, []string{"panicked"}, keys.claimed)
	assert.Equal(t, []string{"panicked"}, keys.released, "the key is free for a retry")
	assert.Empty(t, keys.completed)

	var result mcpCallResult
	require.Empty(t, sendMCP(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"fine","arguments":{"idempotencyKey":"panicked"}}}`, &result))
	assert.False(t, result.IsError)
	assert.JSONEq(t, `{"result":"ok","replayed":false}`, result.Content[0].Text)
	assert.Equal(t, []string{"panicked"}, keys.completed)
	assert.NotEqual(t, keys.hashes[0], keys.hashes[1], "a key is not shared by two tools with the same arguments")

	keys.omitted = true
	require.Empty(t, sendMCP(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"fine","arguments":{"idempotencyKey":"large"}}}`, &result))
	assert.True(t, result.IsError)
	assert.Contains(t, result.Content[0].Text, "its response was too large to keep")
}

func TestMCPToolDefinitions(t *testing.T) {
	var list struct {
		Tools []struct {
			Name, Description string
			InputSchema       *jsonschema.Schema
			OutputSchema      json.RawMessage
			Annotations       struct {
				ReadOnlyHint, IdempotentHint   bool
				DestructiveHint, OpenWorldHint *bool
			}
		}
	}
	require.Empty(t, sendMCP(t, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, &list))
	require.Len(t, list.Tools, len(mcpTools))

	// The providers of some models refuse a list of types and an array without items.
	var check func(path string, schema *jsonschema.Schema)
	check = func(path string, schema *jsonschema.Schema) {
		assert.NotEmpty(t, schema.Type, path)
		assert.Empty(t, schema.Types, path)
		for name, property := range schema.Properties {
			check(path+"."+name, property)
		}
		if schema.Type == "array" {
			require.NotNil(t, schema.Items, path)
			check(path+"[]", schema.Items)
		}
	}
	scopes := map[string]db.AccessTokenScope{}
	for _, tool := range mcpTools {
		scopes[tool.name] = tool.scope
	}
	for _, tool := range list.Tools {
		assert.NotEmpty(t, tool.Description, tool.Name)
		check(tool.Name, tool.InputSchema)
		for name, property := range tool.InputSchema.Properties {
			assert.NotEmpty(t, property.Description, tool.Name+"."+name)
		}
		write := scopes[tool.Name] == db.AccessTokenScopeWrite
		assert.Equal(t, !write, tool.Annotations.ReadOnlyHint, tool.Name)
		assert.Equal(t, write, tool.Annotations.IdempotentHint, tool.Name)
		if write {
			assert.Contains(t, tool.InputSchema.Required, "idempotencyKey", tool.Name)
			require.NotNil(t, tool.Annotations.DestructiveHint, tool.Name)
			assert.Equal(t, tool.Name == "update_record" || tool.Name == "send_http_request", *tool.Annotations.DestructiveHint, tool.Name)
		}
		require.NotNil(t, tool.Annotations.OpenWorldHint, tool.Name)
		assert.Equal(t, tool.Name == "send_http_request", *tool.Annotations.OpenWorldHint, "%s: the others stay in Sayrud", tool.Name)
		assert.Empty(t, string(tool.OutputSchema), tool.Name)
	}
}
