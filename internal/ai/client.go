package ai

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	anthropicoption "github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/cockroachdb/errors"
	"github.com/openai/openai-go/v3"
	openaioption "github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/responses"

	"github.com/wuhan005/sayrud/internal/db"
)

// Client sends prompts to the model in the API format of its server.
type Client struct {
	Format  db.AIFormat
	BaseURL string
	APIKey  string
	Model   string
	Timeout time.Duration
}

// NewClient returns the client of the model with the plaintext API key.
func NewClient(s *db.AISettings, apiKey string) *Client {
	return &Client{
		Format:  s.APIFormat,
		BaseURL: strings.TrimRight(strings.TrimSpace(s.BaseURL), "/"),
		APIKey:  strings.TrimSpace(apiKey),
		Model:   strings.TrimSpace(s.Model),
		Timeout: s.Timeout(),
	}
}

// StatusError is a non-2xx response.
type StatusError struct {
	StatusCode int
	Message    string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("status %d: %s", e.StatusCode, e.Message)
}

// Temporary reports whether the request may succeed later, e.g. after being rate limited or a server error.
func (e *StatusError) Temporary() bool {
	return e.StatusCode == http.StatusTooManyRequests || e.StatusCode == http.StatusRequestTimeout || e.StatusCode >= 500
}

const (
	// maxResponseSize limits the response body of completion requests.
	maxResponseSize = 4 << 20
	// maxTokens limits the replies of the Messages API, which requires a limit. It includes the thinking.
	maxTokens = 16000
)

// Complete returns the reply of the model to the prompt, system is empty if there are no instructions.
func (c *Client) Complete(ctx context.Context, system, prompt string) (string, error) {
	complete := c.chatCompletions
	switch c.Format {
	case db.AIFormatResponses:
		complete = c.responses
	case db.AIFormatMessages:
		complete = c.messages
	}
	reply, err := complete(ctx, system, prompt)
	if err != nil {
		return "", err
	}
	return stripThinking(reply), nil
}

// openaiOptions are for the services of OpenAI, which are created without the client as it takes the keys and the addresses in the environment of the server.
// The callers decide about the retries.
func (c *Client) openaiOptions() []openaioption.RequestOption {
	options := []openaioption.RequestOption{
		openaioption.WithBaseURL(c.BaseURL), openaioption.WithRequestTimeout(c.Timeout), openaioption.WithMaxRetries(0), openaioption.WithMiddleware(middleware),
	}
	if c.APIKey != "" {
		options = append(options, openaioption.WithAPIKey(c.APIKey))
	}
	return options
}

// chatCompletions calls the Chat Completions API of OpenAI, which most of the other vendors offer as well.
func (c *Client) chatCompletions(ctx context.Context, system, prompt string) (string, error) {
	service := openai.NewChatCompletionService(c.openaiOptions()...)
	// The temperature is 0 so that the results are stable.
	params := openai.ChatCompletionNewParams{Model: c.Model, Temperature: openai.Float(0)}
	if system != "" {
		params.Messages = append(params.Messages, openai.SystemMessage(system))
	}
	params.Messages = append(params.Messages, openai.UserMessage(prompt))

	completion, err := service.New(ctx, params)
	// Some reasoning models of OpenAI refuse any other temperature than the default.
	var statusErr *StatusError
	if errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusBadRequest && strings.Contains(strings.ToLower(statusErr.Message), "temperature") {
		params.Temperature = param.Opt[float64]{}
		completion, err = service.New(ctx, params)
	}
	if err != nil {
		return "", err
	}
	if len(completion.Choices) == 0 {
		return "", errors.New("no choice in the response")
	}
	return completion.Choices[0].Message.Content, nil
}

// responses calls the Responses API of OpenAI.
func (c *Client) responses(ctx context.Context, system, prompt string) (string, error) {
	service := responses.NewResponseService(c.openaiOptions()...)
	params := responses.ResponseNewParams{
		Model: c.Model,
		Input: responses.ResponseNewParamsInputUnion{OfString: openai.String(prompt)},
		// The responses are kept by OpenAI unless told otherwise.
		Store: openai.Bool(false),
	}
	if system != "" {
		params.Instructions = openai.String(system)
	}
	response, err := service.New(ctx, params)
	if err != nil {
		return "", err
	}
	if response.Status != "" && response.Status != responses.ResponseStatusCompleted {
		return "", errors.Newf("the response is %s: %s", response.Status, cmp.Or(response.Error.Message, response.IncompleteDetails.Reason))
	}
	if text := response.OutputText(); text != "" {
		return text, nil
	}
	for _, item := range response.Output {
		for _, content := range item.Content {
			if content.Refusal != "" {
				return "", errors.New(content.Refusal)
			}
		}
	}
	return "", errors.New("no text in the response")
}

// messages calls the Messages API of Anthropic. It sends no temperature, which the newer models refuse.
func (c *Client) messages(ctx context.Context, system, prompt string) (string, error) {
	options := []anthropicoption.RequestOption{
		// Nor does it take the keys and the addresses in the environment of the server.
		anthropicoption.WithoutEnvironmentDefaults(),
		// The SDK adds the version to the path. The vendors give the base URL without it, unlike the ones of the APIs of OpenAI.
		anthropicoption.WithBaseURL(strings.TrimSuffix(c.BaseURL, "/v1")),
		anthropicoption.WithRequestTimeout(c.Timeout), anthropicoption.WithMaxRetries(0), anthropicoption.WithMiddleware(middleware),
	}
	if c.APIKey != "" {
		options = append(options, anthropicoption.WithAPIKey(c.APIKey))
	}
	client := anthropic.NewClient(options...)
	params := anthropic.MessageNewParams{
		Model:     c.Model,
		MaxTokens: maxTokens,
		Messages:  []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(prompt))},
	}
	if system != "" {
		params.System = []anthropic.TextBlockParam{{Text: system}}
	}
	message, err := client.Messages.New(ctx, params)
	if err != nil {
		return "", err
	}
	// What is there of a reply cut off or refused midway is of no use.
	switch message.StopReason {
	case anthropic.StopReasonMaxTokens, anthropic.StopReasonModelContextWindowExceeded, anthropic.StopReasonRefusal:
		return "", errors.Newf("no complete reply: %s", message.StopReason)
	}
	var text strings.Builder
	for _, content := range message.Content {
		if content.Type == "text" {
			text.WriteString(content.Text)
		}
	}
	if text.Len() == 0 {
		return "", errors.New("no text in the response")
	}
	return text.String(), nil
}

// middleware is the one of both SDKs, which only know the servers of their own vendors. It returns the error responses as a StatusError whatever they contain, has
// the others read as JSON also if the server does not say so, and limits their size.
func middleware(req *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	resp, err := next(req)
	if err != nil {
		return resp, err
	}
	body := io.LimitReader(resp.Body, maxResponseSize)
	if resp.StatusCode >= http.StatusMultipleChoices {
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(body)
		if err != nil {
			return nil, errors.Wrap(err, "read response")
		}
		return nil, &StatusError{StatusCode: resp.StatusCode, Message: errorMessage(raw)}
	}
	resp.Header.Set("Content-Type", "application/json")
	resp.Body = struct {
		io.Reader
		io.Closer
	}{body, resp.Body}
	return resp, nil
}

// errorMessage returns the message of the error body, which OpenAI and Anthropic have at the same place, or the beginning of the raw body.
func errorMessage(raw []byte) string {
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &body); err == nil && body.Error.Message != "" {
		return body.Error.Message
	}
	s := strings.TrimSpace(string(raw))
	if len(s) > 200 {
		s = strings.ToValidUTF8(s[:200], "")
	}
	return s
}

// stripThinking removes the leading `<think>...</think>` block emitted by some reasoning models.
func stripThinking(content string) string {
	trimmed := strings.TrimSpace(content)
	if strings.HasPrefix(trimmed, "<think>") {
		if end := strings.Index(trimmed, "</think>"); end >= 0 {
			trimmed = trimmed[end+len("</think>"):]
		}
	}
	return strings.TrimSpace(trimmed)
}
