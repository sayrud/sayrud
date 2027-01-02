package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/db"
)

// server answers the requests in turn, the last answer is repeated. The requests are recorded.
type server struct {
	*httptest.Server
	requests []request
}

type request struct {
	path   string
	header http.Header
	body   map[string]interface{}
}

type answer struct {
	status int
	body   string
}

func newServer(t *testing.T, answers ...answer) *server {
	s := &server{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := request{path: r.URL.Path, header: r.Header}
		assert.Equal(t, http.MethodPost, r.Method)
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&got.body))
		a := answers[min(len(s.requests), len(answers)-1)]
		s.requests = append(s.requests, got)
		w.WriteHeader(a.status)
		_, _ = w.Write([]byte(a.body))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *server) client(format db.AIFormat, baseURL, apiKey string) *Client {
	return NewClient(&db.AISettings{APIFormat: format, BaseURL: s.URL + baseURL, Model: "model", TimeoutSeconds: 5}, apiKey)
}

func TestComplete(t *testing.T) {
	// The environment of the server is for other programs.
	for _, name := range []string{"OPENAI_API_KEY", "OPENAI_ADMIN_KEY", "OPENAI_ORG_ID", "OPENAI_PROJECT_ID", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"} {
		t.Setenv(name, "from-the-environment")
	}
	t.Setenv("OPENAI_BASE_URL", "http://127.0.0.1:1")
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1")

	type object = map[string]interface{}
	for _, tc := range []struct {
		format                db.AIFormat
		baseURL, path, answer string
		body                  object
		instructions          string
	}{
		{
			format: db.AIFormatChatCompletions, baseURL: "/v1/", path: "/v1/chat/completions",
			body: object{"model": "model", "temperature": 0.0, "messages": []interface{}{
				object{"role": "system", "content": "Be brief"}, object{"role": "user", "content": "Hi"},
			}},
			answer: `{"choices":[{"message":{"role":"assistant","content":"<think>A greeting</think>\n Hello"}}]}`,
		},
		{
			format: db.AIFormatResponses, baseURL: "/v1", path: "/v1/responses", instructions: "instructions",
			body: object{"model": "model", "instructions": "Be brief", "input": "Hi", "store": false},
			answer: `{"status":"completed","error":null,"incomplete_details":null,"output":[
				{"type":"reasoning","summary":[],"content":[{"type":"reasoning_text","text":"A greeting"}]},
				{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Hel"},{"type":"output_text","text":"lo"}]}]}`,
		},
		{
			format: db.AIFormatMessages, baseURL: "/anthropic", path: "/anthropic/v1/messages", instructions: "system",
			body: object{
				"model": "model", "max_tokens": 16000.0, "system": []interface{}{object{"type": "text", "text": "Be brief"}},
				"messages": []interface{}{object{"role": "user", "content": []interface{}{object{"type": "text", "text": "Hi"}}}},
			},
			answer: `{"type":"message","stop_reason":"end_turn","content":[{"type":"thinking","thinking":"A greeting"},{"type":"text","text":"Hello"}]}`,
		},
	} {
		t.Run(string(tc.format), func(t *testing.T) {
			s := newServer(t, answer{http.StatusOK, tc.answer})
			reply, err := s.client(tc.format, tc.baseURL, " key ").Complete(context.Background(), "Be brief", "Hi")
			require.NoError(t, err)
			assert.Equal(t, "Hello", reply)
			got := s.requests[0]
			assert.Equal(t, tc.path, got.path)
			assert.Equal(t, tc.body, got.body)
			assert.Equal(t, "Bearer key", got.header.Get("Authorization"))

			// Neither the instructions nor the key are required.
			_, err = s.client(tc.format, tc.baseURL, "").Complete(context.Background(), "", "Hi")
			require.NoError(t, err)
			got = s.requests[1]
			for name, values := range got.header {
				assert.NotContains(t, strings.Join(values, " "), "from-the-environment", name)
			}
			assert.Empty(t, got.header.Get("Authorization"))
			assert.Empty(t, got.header.Get("x-api-key"))
			if tc.instructions != "" {
				assert.NotContains(t, got.body, tc.instructions)
			} else {
				assert.Len(t, got.body["messages"], 1, "the instructions are the first of the messages")
			}
		})
	}
}

func TestMessagesBaseURL(t *testing.T) {
	s := newServer(t, answer{http.StatusOK, `{"stop_reason":"end_turn","content":[{"type":"text","text":"Hello"}]}`})
	for _, baseURL := range []string{"", "/", "/v1", "/v1/", "/anthropic"} {
		_, err := s.client(db.AIFormatMessages, baseURL, "").Complete(context.Background(), "", "Hi")
		require.NoError(t, err)
	}
	paths := make([]string, len(s.requests))
	for i, r := range s.requests {
		paths[i] = r.path
	}
	assert.Equal(t, []string{"/v1/messages", "/v1/messages", "/v1/messages", "/v1/messages", "/anthropic/v1/messages"}, paths)
}

func TestCompleteErrors(t *testing.T) {
	for _, tc := range []struct {
		name, answer, want string
		format             db.AIFormat
	}{
		{"no choice", `{"choices":[]}`, "no choice in the response", db.AIFormatChatCompletions},
		{"failed", `{"status":"failed","error":{"message":"out of order"},"output":[]}`, "the response is failed: out of order", db.AIFormatResponses},
		{"incomplete", `{"status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[{"type":"message","content":[{"type":"output_text","text":"Hel"}]}]}`, "the response is incomplete: content_filter", db.AIFormatResponses},
		{"declined", `{"status":"completed","output":[{"type":"message","content":[{"type":"refusal","refusal":"I can not help"}]}]}`, "I can not help", db.AIFormatResponses},
		{"no item", `{"output":[]}`, "no text in the response", db.AIFormatResponses},
		{"cut off", `{"stop_reason":"max_tokens","content":[{"type":"text","text":"Hel"}]}`, "no complete reply: max_tokens", db.AIFormatMessages},
		{"refused", `{"stop_reason":"refusal","content":[]}`, "no complete reply: refusal", db.AIFormatMessages},
		{"only thinking", `{"stop_reason":"end_turn","content":[{"type":"thinking","thinking":"Hm"}]}`, "no text in the response", db.AIFormatMessages},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply, err := newServer(t, answer{http.StatusOK, tc.answer}).client(tc.format, "", "key").Complete(context.Background(), "", "Hi")
			require.EqualError(t, err, tc.want)
			assert.Empty(t, reply)
		})
	}
}

var formats = []db.AIFormat{db.AIFormatChatCompletions, db.AIFormatResponses, db.AIFormatMessages}

func TestStatusErrors(t *testing.T) {
	for _, tc := range []struct {
		answer    answer
		want      string
		temporary bool
	}{
		{answer{529, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`}, "status 529: Overloaded", true},
		{answer{http.StatusUnauthorized, `{"error":{"message":"Incorrect API key","type":"invalid_request_error","param":null,"code":"invalid_api_key"}}`}, "status 401: Incorrect API key", false},
		// What other servers and proxies answer.
		{answer{http.StatusNotFound, "404 page not found\n"}, "status 404: 404 page not found", false},
		{answer{http.StatusNotFound, `{"detail":"Not Found"}`}, `status 404: {"detail":"Not Found"}`, false},
		{answer{http.StatusNotFound, `{"error":"model not found"}`}, `status 404: {"error":"model not found"}`, false},
		{answer{http.StatusBadGateway, "<html>" + strings.Repeat("x", 300)}, "status 502: <html>" + strings.Repeat("x", 194), true},
		{answer{http.StatusServiceUnavailable, ""}, "status 503: ", true},
	} {
		for _, format := range formats {
			s := newServer(t, tc.answer)
			_, err := s.client(format, "", "key").Complete(context.Background(), "", "Hi")
			var statusErr *StatusError
			require.ErrorAs(t, err, &statusErr, "%s %s", format, tc.want)
			assert.Equal(t, tc.want, err.Error(), format)
			assert.Equal(t, tc.temporary, statusErr.Temporary(), format)
			assert.Len(t, s.requests, 1, "the callers decide about the retries")
		}
	}
}

func TestResponseLimits(t *testing.T) {
	text := strings.Repeat("x", maxResponseSize)
	for format, body := range map[db.AIFormat]string{
		db.AIFormatChatCompletions: `{"choices":[{"message":{"content":"` + text + `"}}]}`,
		db.AIFormatResponses:       `{"output":[{"type":"message","content":[{"type":"output_text","text":"` + text + `"}]}]}`,
		db.AIFormatMessages:        `{"stop_reason":"end_turn","content":[{"type":"text","text":"` + text + `"}]}`,
	} {
		_, err := newServer(t, answer{http.StatusOK, body}).client(format, "", "").Complete(context.Background(), "", "Hi")
		assert.Error(t, err, "%s: too large", format)

		slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			// The server only notices that the client is gone once the body is read.
			_, _ = io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
		}))
		client := NewClient(&db.AISettings{APIFormat: format, BaseURL: slow.URL, Model: "model"}, "")
		client.Timeout = 50 * time.Millisecond
		_, err = client.Complete(context.Background(), "", "Hi")
		assert.ErrorIs(t, err, context.DeadlineExceeded, format)
		slow.Close()
	}
}

func TestCompleteWithoutTemperature(t *testing.T) {
	for _, message := range []string{
		"Unsupported value: 'temperature' does not support 0 with this model. Only the default (1) value is supported.",
		"Temperature is fixed for this model",
	} {
		s := newServer(t, answer{http.StatusBadRequest, `{"error":{"code":"unsupported_value","message":"` + message + `"}}`}, answer{http.StatusOK, `{"choices":[{"message":{"content":"Hello"}}]}`})
		reply, err := s.client(db.AIFormatChatCompletions, "", "key").Complete(context.Background(), "", "Hi")
		require.NoError(t, err)
		assert.Equal(t, "Hello", reply)
		require.Len(t, s.requests, 2)
		assert.Contains(t, s.requests[0].body, "temperature")
		assert.NotContains(t, s.requests[1].body, "temperature")
	}

	s := newServer(t, answer{http.StatusBadRequest, `{"error":{"message":"The model does not exist"}}`})
	_, err := s.client(db.AIFormatChatCompletions, "", "key").Complete(context.Background(), "", "Hi")
	require.EqualError(t, err, "status 400: The model does not exist")
	assert.Len(t, s.requests, 1)
}
