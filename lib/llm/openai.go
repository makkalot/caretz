package llm

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

type openAIProvider struct {
	apiKey            string
	model             string
	baseURL           string
	httpClient        *http.Client
	requestTimeout    time.Duration
	reasoningEffort   string
	reasoningReplay   ReasoningReplayOptions
	reasoningSource   string
	params            map[string]json.RawMessage
	protocol          string
	maxAttempts       int
	initialBackoff    time.Duration
	maxBackoff        time.Duration
	logf              func(string, ...any)
	chatGPTPlan       bool
	onContextOverflow func(int)

	// streamIdleTimeout ends a chat stream silent this long after its
	// first byte; 0 disables it.
	streamIdleTimeout time.Duration
}

const (
	DefaultRequestTimeout = 5 * time.Minute
	DefaultMaxAttempts    = 3
	DefaultInitialBackoff = 1 * time.Second
	DefaultMaxBackoff     = 1 * time.Minute
	openCodeUserAgent     = "caretz"
)

type OpenAIProviderOptions struct {
	RequestTimeout        time.Duration
	DisableRequestTimeout bool
	MaxAttempts           int
	InitialBackoff        time.Duration
	MaxBackoff            time.Duration
	ReasoningEffort       string
	ReasoningReplay       ReasoningReplayOptions
	// Params are extra top-level request fields, such as temperature or a
	// server-specific option, merged into every chat request. Keys caretz
	// sets itself (see IsReservedRequestParam) are ignored.
	Params     map[string]json.RawMessage
	Protocol   string
	Logf       func(string, ...any)
	HTTPClient *http.Client
	// OnContextOverflow receives the context limit reported by a failed request,
	// or zero when the server did not include a limit.
	OnContextOverflow func(int)
	// ChatGPTPlan shapes requests for ChatGPT plan usage ("Sign in with
	// ChatGPT"): Responses API only, store:false, and developer instead of
	// system items. HTTPClient must then supply the account's bearer token.
	ChatGPTPlan bool
	// StreamIdleTimeout overrides DefaultStreamIdleTimeout; a negative
	// value disables it.
	StreamIdleTimeout time.Duration
}

const (
	ProtocolChatCompletions = "chat-completions"
	ProtocolResponses       = "responses"
)

type chatCompletionParams struct {
	Model           string         `json:"model"`
	Messages        []chatMessage  `json:"messages"`
	Tools           []chatTool     `json:"tools,omitempty"`
	ReasoningEffort string         `json:"reasoning_effort,omitempty"`
	Stream          bool           `json:"stream,omitempty"`
	StreamOptions   *streamOptions `json:"stream_options,omitempty"`
}

type streamOptions struct {
	IncludeUsage       bool `json:"include_usage,omitempty"`
	IncludeObfuscation bool `json:"include_obfuscation,omitempty"`
}

type chatMessage struct {
	Role             string         `json:"role"`
	Content          *string        `json:"content,omitempty"`
	ToolCalls        []chatToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string         `json:"tool_call_id,omitempty"`
	Reasoning        *string        `json:"reasoning,omitempty"`
	ReasoningContent *string        `json:"reasoning_content,omitempty"`
}

type chatToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function chatFunctionCall `json:"function"`
}

type chatFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type chatTool struct {
	Type     string              `json:"type"`
	Function chatFunctionToolDef `json:"function"`
}

type chatFunctionToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

type responsesRequest struct {
	Model          string                `json:"model"`
	Input          []responsesInputItem  `json:"input"`
	Tools          []responsesTool       `json:"tools,omitempty"`
	Reasoning      responsesReasoning    `json:"reasoning,omitempty"`
	Stream         bool                  `json:"stream,omitempty"`
	StreamOptions  responsesStreamOption `json:"stream_options,omitempty"`
	Store          *bool                 `json:"store,omitempty"`
	PromptCacheKey string                `json:"prompt_cache_key,omitempty"`
}

type responsesStreamOption struct {
	IncludeObfuscation bool `json:"include_obfuscation"`
}

type responsesReasoning struct {
	Summary string `json:"summary,omitempty"`
	Effort  string `json:"effort,omitempty"`
}

type responsesInputItem struct {
	Type         string  `json:"type,omitempty"`
	Role         string  `json:"role,omitempty"`
	Content      *string `json:"content,omitempty"`
	CallID       string  `json:"call_id,omitempty"`
	Name         string  `json:"name,omitempty"`
	Args         string  `json:"arguments,omitempty"`
	Output       *string `json:"output,omitempty"`
	rawReasoning json.RawMessage
}

func (item responsesInputItem) MarshalJSON() ([]byte, error) {
	if item.rawReasoning != nil {
		return item.rawReasoning, nil
	}
	type wireItem responsesInputItem
	return json.Marshal(wireItem(item))
}

type responsesTool struct {
	Type        string         `json:"type"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
	Strict      bool           `json:"strict"`
}

type apiError struct {
	StatusCode int
	Message    string
	Type       string
	Code       string
	Body       string
}

// APIErrorStatus returns the HTTP status carried by a provider API error.
// It is useful to turn provider failures into actionable user-facing messages
// without depending on the error's formatted text.
func APIErrorStatus(err error) (int, bool) {
	var apiErr *apiError
	if !errors.As(err, &apiErr) {
		return 0, false
	}
	return apiErr.StatusCode, true
}

func (e *apiError) Error() string {
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		msg = strings.TrimSpace(e.Body)
	}
	if msg == "" {
		msg = http.StatusText(e.StatusCode)
	}
	if hint := chatGPTPlanErrorHints[e.Code]; hint != "" {
		msg += " (" + hint + ")"
	}
	return fmt.Sprintf("%d %s: %s", e.StatusCode, http.StatusText(e.StatusCode), msg)
}

// chatGPTPlanErrorStatus maps the error codes of ChatGPT plan usage to the
// HTTP status they carry, so the ones that arrive inside a stream as
// response.failed retry like the same error sent before the stream opened.
var chatGPTPlanErrorStatus = map[string]int{
	"subscription_sharing_user_not_eligible":      http.StatusForbidden,
	"subscription_sharing_usage_limit_exceeded":   http.StatusTooManyRequests,
	"subscription_sharing_usage_unavailable":      http.StatusServiceUnavailable,
	"subscription_sharing_unsupported_capability": http.StatusBadRequest,
	"subscription_sharing_route_not_supported":    http.StatusForbidden,
	"subscription_sharing_invalid_user":           http.StatusUnauthorized,
	"subscription_sharing_user_unavailable":       http.StatusServiceUnavailable,
	"chatpass_v2_scope_not_authorized":            http.StatusForbidden,
	"chatpass_v2_invalid_authorization_context":   http.StatusForbidden,
}

// chatGPTPlanPermanentErrors fail the same way however often they are sent,
// so they are never retried; a usage limit in particular is not a rate limit
// that clears in seconds.
var chatGPTPlanPermanentErrors = map[string]bool{
	"subscription_sharing_user_not_eligible":      true,
	"subscription_sharing_usage_limit_exceeded":   true,
	"subscription_sharing_unsupported_capability": true,
	"subscription_sharing_route_not_supported":    true,
	"chatpass_v2_scope_not_authorized":            true,
	"chatpass_v2_invalid_authorization_context":   true,
}

var chatGPTPlanErrorHints = map[string]string{
	"subscription_sharing_usage_limit_exceeded": "ChatGPT plan usage limit reached; see ChatGPT Settings > Usage",
	"subscription_sharing_user_not_eligible":    "this ChatGPT account cannot use its plan in other apps",
	"subscription_sharing_invalid_user":         "run caretz auth login chatgpt to sign in again",
	"chatpass_v2_scope_not_authorized":          "run caretz auth login chatgpt and allow plan usage",
}

// streamAPIError turns an error event inside a response stream into the
// same apiError an HTTP error response would give.
func streamAPIError(code, message string) error {
	status, ok := chatGPTPlanErrorStatus[code]
	switch {
	case ok:
	case strings.Contains(code, "rate_limit"):
		status = http.StatusTooManyRequests
	default:
		status = http.StatusInternalServerError
	}
	return &apiError{StatusCode: status, Message: message, Code: code}
}

func isPermanentError(err error) bool {
	var apiErr *apiError
	return errors.As(err, &apiErr) && chatGPTPlanPermanentErrors[apiErr.Code]
}

// NewOpenAIProvider creates a new OpenAI-compatible provider.
func NewOpenAIProvider(apiKey, baseURL, model string) Provider {
	return NewOpenAIProviderWithOptions(apiKey, baseURL, model, OpenAIProviderOptions{})
}

// NewOpenAIProviderWithOptions creates a new OpenAI-compatible provider.
func NewOpenAIProviderWithOptions(apiKey, baseURL, model string, opts OpenAIProviderOptions) Provider {
	if opts.DisableRequestTimeout {
		opts.RequestTimeout = 0
	} else if opts.RequestTimeout <= 0 {
		opts.RequestTimeout = DefaultRequestTimeout
	}
	if opts.MaxAttempts <= 0 {
		opts.MaxAttempts = DefaultMaxAttempts
	}
	switch {
	case opts.StreamIdleTimeout == 0:
		opts.StreamIdleTimeout = DefaultStreamIdleTimeout
	case opts.StreamIdleTimeout < 0:
		opts.StreamIdleTimeout = 0
	}
	if opts.InitialBackoff <= 0 {
		opts.InitialBackoff = DefaultInitialBackoff
	}
	if opts.MaxBackoff <= 0 {
		opts.MaxBackoff = DefaultMaxBackoff
	}
	if opts.MaxBackoff < opts.InitialBackoff {
		opts.MaxBackoff = opts.InitialBackoff
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	if opts.ChatGPTPlan {
		opts.Protocol = ProtocolResponses
	}
	if opts.ReasoningReplay.Mode == "" {
		opts.ReasoningReplay.Mode = DefaultReasoningReplay(model)
	}
	provider := &openAIProvider{
		apiKey:            apiKey,
		model:             model,
		baseURL:           strings.TrimRight(baseURL, "/"),
		httpClient:        httpClient,
		requestTimeout:    opts.RequestTimeout,
		reasoningEffort:   strings.TrimSpace(opts.ReasoningEffort),
		reasoningReplay:   opts.ReasoningReplay,
		params:            opts.Params,
		protocol:          normalizeProtocol(opts.Protocol),
		maxAttempts:       opts.MaxAttempts,
		initialBackoff:    opts.InitialBackoff,
		maxBackoff:        opts.MaxBackoff,
		logf:              opts.Logf,
		chatGPTPlan:       opts.ChatGPTPlan,
		onContextOverflow: opts.OnContextOverflow,

		streamIdleTimeout: opts.StreamIdleTimeout,
	}
	path := "/chat/completions"
	if provider.supportsResponsesAPI() {
		path = "/responses"
	}
	provider.reasoningSource = endpointIdentity(provider.endpoint(path))
	mode := opts.ReasoningReplay.Mode
	if provider.protocol == ProtocolChatCompletions && opts.ReasoningReplay.Local &&
		(mode == ReplayCurrentTurn || mode == ReplayAll) && strings.Contains(strings.ToLower(model), "qwen") {
		provider.params = qwenReplayParams(provider.params)
	}
	return provider
}

// ListOpenAIModels returns the model IDs advertised by an OpenAI-compatible
// provider's /models endpoint.
func ListOpenAIModels(ctx context.Context, apiKey, baseURL string, opts OpenAIProviderOptions) ([]string, error) {
	provider := NewOpenAIProviderWithOptions(apiKey, baseURL, "", opts).(*openAIProvider)
	return provider.listModels(ctx, nil)
}

func (p *openAIProvider) getModelMetadata(ctx context.Context, endpoint string, payload any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	requestCtx := ctx
	cancel := func() {}
	if p.requestTimeout > 0 {
		requestCtx, cancel = context.WithTimeout(ctx, p.requestTimeout)
	}
	defer cancel()

	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	p.setOpenCodeHeaders(req, false)
	if p.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.apiKey)
	}
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return readAPIError(resp)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 10<<20)).Decode(payload); err != nil {
		return fmt.Errorf("decode models response: %w", err)
	}
	return nil
}

func (p *openAIProvider) listModels(ctx context.Context, metadata map[string]modelMetadata) ([]string, error) {
	var payload struct {
		Data []modelMetadata `json:"data"`
		// Models is the ChatGPT plan usage shape; only "list" entries are
		// meant to be offered, and their order is OpenAI's recommendation.
		Models []struct {
			Slug       string `json:"slug"`
			Visibility string `json:"visibility"`
		} `json:"models"`
	}
	if err := p.getModelMetadata(ctx, p.endpoint("/models"), &payload); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(payload.Data)+len(payload.Models))
	for _, item := range payload.Data {
		ids = append(ids, item.ID)
		if id := strings.TrimSpace(item.ID); id != "" && metadata != nil {
			metadata[id] = item
		}
	}
	for _, item := range payload.Models {
		if item.Visibility == "" || item.Visibility == "list" {
			ids = append(ids, item.Slug)
		}
	}
	seen := make(map[string]bool, len(ids))
	models := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		models = append(models, id)
	}
	if len(payload.Models) == 0 {
		sort.Strings(models)
	}
	return models, nil
}

func (p *openAIProvider) GetModel() string {
	return p.model
}

func (p *openAIProvider) GetBaseURL() string {
	return p.baseURL
}

func (p *openAIProvider) ReasoningEffort() string {
	return p.reasoningEffort
}

func (p *openAIProvider) Chat(systemPrompt string, messages []Message, tools []ToolDefinition, onDelta func(string)) (Response, error) {
	return p.ChatContext(context.Background(), systemPrompt, messages, tools, onDelta)
}

func (p *openAIProvider) ChatContext(ctx context.Context, systemPrompt string, messages []Message, tools []ToolDefinition, onDelta func(string)) (Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	params := p.chatCompletionParams(systemPrompt, messages, tools)
	attempts := p.maxAttempts
	if attempts <= 0 {
		attempts = 1
	}

	var lastErr error
	attemptsMade := 0
	for attempt := 1; ; attempt++ {
		attemptsMade = attempt
		if err := ctx.Err(); err != nil {
			return Response{}, err
		}
		requestCtx := ctx
		cancel := func() {}
		if p.requestTimeout > 0 {
			requestCtx, cancel = context.WithTimeout(ctx, p.requestTimeout)
		}
		result, err := p.chatOnce(requestCtx, params, systemPrompt, messages, tools, onDelta)
		cancel()
		if err == nil {
			return result, nil
		}
		if ctx.Err() != nil {
			return Response{}, ctx.Err()
		}
		lastErr = err
		if p.onContextOverflow != nil {
			if overflow, ok := ParseContextSizeError(err); ok {
				p.onContextOverflow(overflow.ContextSize)
			}
		}
		if isPermanentError(err) {
			break
		}
		rateLimited := isRateLimitError(err)
		contextSize := IsContextSizeError(err)
		if contextSize || (!rateLimited && attempt >= attempts) {
			break
		}

		delay := p.retryDelay(attempt)
		if rateLimited {
			p.log("LLM request rate limited on attempt %d after timeout=%s: %v; retrying in %s", attempt, p.timeoutLabel(), err, delay)
		} else {
			p.log("LLM request attempt %d/%d failed after timeout=%s: %v; retrying in %s", attempt, attempts, p.timeoutLabel(), err, delay)
		}
		if handler := retryHandlerFromContext(ctx); handler != nil {
			handler(RetryInfo{
				Attempt:     attempt,
				Delay:       delay,
				Error:       err,
				RateLimited: rateLimited,
			})
		}
		if err := sleepContext(ctx, delay); err != nil {
			return Response{}, err
		}
	}

	if attemptsMade <= 1 {
		p.log("LLM request failed after 1 attempt with timeout=%s: %v", p.timeoutLabel(), lastErr)
		return Response{}, lastErr
	}
	p.log("LLM request failed after %d attempts with timeout=%s: %v", attemptsMade, p.timeoutLabel(), lastErr)
	return Response{}, fmt.Errorf("LLM request failed after %d attempts: %w", attemptsMade, lastErr)
}

func (p *openAIProvider) chatCompletionParams(systemPrompt string, messages []Message, tools []ToolDefinition) chatCompletionParams {
	params := chatCompletionParams{
		Model:    p.model,
		Messages: p.toOpenAIMessages(systemPrompt, messages),
		Tools:    p.toOpenAITools(tools),
	}
	if p.reasoningEffort != "" {
		params.ReasoningEffort = p.reasoningEffort
	}
	return params
}

func (p *openAIProvider) log(format string, args ...any) {
	if p.logf != nil {
		p.logf(format, args...)
	}
}

func (p *openAIProvider) timeoutLabel() string {
	if p.requestTimeout <= 0 {
		return "disabled"
	}
	return p.requestTimeout.String()
}

func (p *openAIProvider) chatOnce(ctx context.Context, params chatCompletionParams, systemPrompt string, messages []Message, tools []ToolDefinition, onDelta func(string)) (Response, error) {
	if p.supportsResponsesAPI() {
		return p.chatResponsesStreaming(ctx, systemPrompt, messages, tools, onDelta)
	}
	result, err := p.chatStreaming(ctx, params, true, onDelta)
	if err != nil {
		// A stream that went idle worked until it stalled: retry it, not
		// the fallbacks for servers that cannot stream.
		if isRateLimitError(err) || IsContextSizeError(err) || errors.Is(err, errStreamIdle) {
			return Response{}, err
		}
		result, err = p.chatStreaming(ctx, params, false, onDelta)
		if err != nil {
			if isRateLimitError(err) || IsContextSizeError(err) {
				return Response{}, err
			}
			result, err = p.chatNonStreaming(ctx, params, onDelta)
		}
	}
	return result, err
}

func (p *openAIProvider) supportsResponsesAPI() bool {
	return p.protocol == ProtocolResponses
}

func normalizeProtocol(protocol string) string {
	if strings.EqualFold(strings.TrimSpace(protocol), ProtocolResponses) {
		return ProtocolResponses
	}
	return ProtocolChatCompletions
}

func (p *openAIProvider) chatResponsesStreaming(ctx context.Context, systemPrompt string, messages []Message, tools []ToolDefinition, onDelta func(string)) (Response, error) {
	params := p.responseNewParams(systemPrompt, messages, tools)
	params.Stream = true
	// The cache key routes a session's requests to the same prompt cache,
	// which raises hit rates on the shared prefix. Empty without a session.
	params.PromptCacheKey = sessionIDFromContext(ctx)

	// The Responses stream shows only a summary of the model's thinking, so
	// it never sets Timing.FirstToken and speed is measured over the request.
	start := time.Now()
	resp, err := p.postJSON(ctx, "/responses", params, true)
	if err != nil {
		return Response{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		return p.readResponsesJSON(ctx, resp, start, onDelta)
	}

	var reasoningBuf strings.Builder
	var completed responsesOutput
	items := make(map[int][]json.RawMessage)
	text := make(map[int]*strings.Builder)
	reasoningHandler := ReasoningHandlerFromContext(ctx)

	err = readSSE(resp.Body, func(data []byte) error {
		var event responsesStreamEvent
		if err := json.Unmarshal(data, &event); err != nil {
			return err
		}
		switch event.Type {
		case "response.output_text.delta":
			if event.Delta != "" {
				if text[event.OutputIndex] == nil {
					text[event.OutputIndex] = new(strings.Builder)
				}
				text[event.OutputIndex].WriteString(event.Delta)
				if onDelta != nil {
					onDelta(event.Delta)
				}
			}
		case "response.reasoning_summary_text.delta":
			if event.Delta != "" {
				reasoningBuf.WriteString(event.Delta)
				if reasoningHandler != nil {
					reasoningHandler(ReasoningUpdate{Delta: event.Delta})
				}
			}
		case "response.reasoning_summary_text.done":
			if strings.TrimSpace(event.Text) != "" {
				reasoningBuf.Reset()
				reasoningBuf.WriteString(event.Text)
				if reasoningHandler != nil {
					reasoningHandler(ReasoningUpdate{Text: event.Text, Done: true})
				}
			}
		case "response.output_item.done":
			items[event.OutputIndex] = append(items[event.OutputIndex], event.Item)
		case "response.completed":
			completed = event.Response
		case "response.failed":
			if code := event.Response.Error.Code; code != "" {
				return streamAPIError(code, event.Response.Error.Message)
			}
			return fmt.Errorf("response failed: %s", event.Response.Error.Message)
		case "response.incomplete":
			return fmt.Errorf("response incomplete: %s", event.Response.IncompleteDetails.Reason)
		case "error":
			if event.Code != "" {
				return streamAPIError(event.Code, event.Message)
			}
			return fmt.Errorf("response error: %s", event.Message)
		}
		return nil
	})
	if err != nil {
		return Response{}, fmt.Errorf("responses stream error: %w", err)
	}
	var streamedText strings.Builder
	var indexes []int
	for i := range items {
		indexes = append(indexes, i)
	}
	for i := range text {
		if _, ok := items[i]; !ok {
			indexes = append(indexes, i)
		}
	}
	sort.Ints(indexes)
	if len(completed.Output) == 0 {
		for _, i := range indexes {
			if part := text[i]; part != nil && !hasResponsesMessage(items[i]) {
				completed.Output = append(completed.Output, responsesTextItem(part.String()))
			}
			completed.Output = append(completed.Output, items[i]...)
		}
	}
	for _, i := range indexes {
		if part := text[i]; part != nil {
			streamedText.WriteString(part.String())
		}
	}
	result, err := p.responsesResult(resp, completed.Output, fromOpenAIResponseUsage(completed.Usage), streamedText.String(), reasoningBuf.String())
	if err != nil {
		return Response{}, err
	}
	if result.ReasoningSummary != "" && reasoningHandler != nil {
		reasoningHandler(ReasoningUpdate{Text: result.ReasoningSummary, Done: true})
	}
	result.Timing = Timing{Start: start, End: time.Now()}
	return result, nil
}

func (p *openAIProvider) responseNewParams(systemPrompt string, messages []Message, tools []ToolDefinition) responsesRequest {
	// The system prompt goes first in input as a developer message rather
	// than in instructions: models don't count instructions toward the
	// cacheable prefix, so every step would pay for it as uncached input.
	// It must stay byte-identical between steps to remain in that prefix.
	var input []responsesInputItem
	if systemPrompt != "" {
		input = append(input, responsesInputItem{Type: "message", Role: "developer", Content: stringPointer(systemPrompt)})
	}
	input = append(input, p.toResponsesInput(messages)...)
	responseParams := responsesRequest{
		Model: p.model,
		Input: input,
		Tools: p.toResponsesTools(tools),
		Reasoning: responsesReasoning{
			Summary: "auto",
		},
		StreamOptions: responsesStreamOption{
			IncludeObfuscation: false,
		},
	}
	if p.reasoningEffort != "" {
		responseParams.Reasoning.Effort = p.reasoningEffort
	}
	if p.chatGPTPlan || p.responsesReplayEnabled() {
		store := false
		responseParams.Store = &store
	}
	return responseParams
}

func (p *openAIProvider) toResponsesInput(messages []Message) []responsesInputItem {
	var input []responsesInputItem
	for _, msg := range p.ReplayMessages(messages) {
		switch msg.Role {
		case RoleSystem:
			role := "system"
			if p.chatGPTPlan {
				// Plan usage rejects system items; developer carries the same weight.
				role = "developer"
			}
			input = append(input, responsesInputItem{Type: "message", Role: role, Content: stringPointer(msg.Content)})
		case RoleAssistant:
			if msg.ResponsesReasoning != nil {
				if ordered := msg.ResponsesReasoning.input(msg); len(ordered) > 0 {
					input = append(input, ordered...)
					continue
				}
			}
			if strings.TrimSpace(msg.Content) != "" {
				input = append(input, responsesInputItem{Type: "message", Role: "assistant", Content: stringPointer(msg.Content)})
			}
			for _, tc := range msg.ToolCalls {
				input = append(input, responsesCallInput(tc))
			}
		case RoleTool:
			input = append(input, responsesInputItem{Type: "function_call_output", CallID: msg.ToolCallID, Output: stringPointer(msg.Content)})
		case RoleUser:
			input = append(input, responsesInputItem{Type: "message", Role: "user", Content: stringPointer(msg.Content)})
		default:
			input = append(input, responsesInputItem{Type: "message", Role: "user", Content: stringPointer(msg.Content)})
		}
	}
	return input
}

func (p *openAIProvider) toResponsesTools(tools []ToolDefinition) []responsesTool {
	var result []responsesTool
	for _, tool := range tools {
		if tool.Name == "" {
			continue
		}
		result = append(result, responsesTool{
			Type:        "function",
			Name:        tool.Name,
			Description: tool.Description,
			Parameters:  normalizeToolParameters(tool.Parameters),
			Strict:      false,
		})
	}
	return result
}

func (p *openAIProvider) retryDelay(attempt int) time.Duration {
	if attempt <= 1 {
		return p.initialBackoff
	}
	delay := p.initialBackoff
	for i := 1; i < attempt; i++ {
		if delay >= p.maxBackoff/2 {
			return p.maxBackoff
		}
		delay *= 2
	}
	if delay > p.maxBackoff {
		return p.maxBackoff
	}
	return delay
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func isRateLimitError(err error) bool {
	var apiErr *apiError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusTooManyRequests {
		return true
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "429 too many requests") ||
		strings.Contains(text, "rate_limit_error") ||
		strings.Contains(text, "rate limit")
}

func (p *openAIProvider) chatStreaming(ctx context.Context, params chatCompletionParams, includeUsage bool, onDelta func(string)) (Response, error) {
	params.Stream = true
	if includeUsage {
		params.StreamOptions = &streamOptions{IncludeUsage: true}
	} else {
		params.StreamOptions = nil
	}

	start := time.Now()
	streamCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	resp, err := p.postJSON(streamCtx, "/chat/completions", params, true)
	if err != nil {
		return Response{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	body := newIdleReader(resp.Body, p.streamIdleTimeout, cancel)
	defer body.stop()

	var contentBuf strings.Builder
	var reasoningBuf strings.Builder
	var rawReasoning, rawReasoningContent reasoningStreamField
	var usage Usage
	var clock tokenClock
	acc := chatStreamAccumulator{toolCalls: map[int]*chatToolCall{}}
	reasoningHandler := ReasoningHandlerFromContext(ctx)

	err = readSSE(body, func(data []byte) error {
		var chunk chatCompletionChunk
		if err := json.Unmarshal(data, &chunk); err != nil {
			return err
		}
		if chunk.Usage != nil {
			usage = fromOpenAIUsage(*chunk.Usage)
		}
		if len(chunk.Choices) == 0 {
			return nil
		}
		choice := chunk.Choices[0]
		acc.addDelta(choice.Delta)
		rawReasoning.add(choice.Delta.Reasoning)
		rawReasoningContent.add(choice.Delta.ReasoningContent)
		// Whitespace alone can be a meaningful reasoning delta.
		reasoning := cmp.Or(reasoningText(choice.Delta.Reasoning), reasoningText(choice.Delta.ReasoningContent))
		if choice.Delta.Content != "" || reasoning != "" || len(choice.Delta.ToolCalls) > 0 {
			clock.tick()
		}
		if reasoning != "" {
			reasoningBuf.WriteString(reasoning)
			if reasoningHandler != nil {
				reasoningHandler(ReasoningUpdate{Delta: reasoning})
			}
		}
		if choice.Delta.Content != "" {
			if onDelta != nil {
				onDelta(choice.Delta.Content)
			}
			contentBuf.WriteString(choice.Delta.Content)
		}
		return nil
	})
	if err != nil {
		return Response{}, fmt.Errorf("stream error: %w", idleCause(streamCtx, err))
	}
	end := time.Now()

	if !acc.hasChoice {
		return Response{}, fmt.Errorf("no choices in response")
	}

	// A reasoning model that reports thinking tokens but streamed none of
	// them thought before the first delta; timing from there would overstate
	// the rate.
	firstToken := clock.firstToken()
	if usage.ReasoningTokens > 0 && reasoningBuf.Len() == 0 {
		firstToken = time.Time{}
	}

	reasoningSummary := cmp.Or(strings.TrimSpace(reasoningBuf.String()), reasoningBuf.String())
	if reasoningSummary != "" && reasoningHandler != nil {
		reasoningHandler(ReasoningUpdate{Text: reasoningSummary, Done: true})
	}
	toolCalls := acc.toolCallList()
	message := Message{
		Role:      RoleAssistant,
		Content:   acc.content.String(),
		ToolCalls: toolCalls,
		Reasoning: p.receivedReasoning(resp, rawReasoning.text(), rawReasoningContent.text()),
	}
	return Response{
		Content:          contentBuf.String(),
		ToolCalls:        toolCalls,
		Usage:            usage,
		Message:          message,
		ReasoningSummary: reasoningSummary,
		Timing:           Timing{Start: start, FirstToken: firstToken, End: end},
	}, nil
}

// tokenClock notes when generated tokens start arriving on a stream.
type tokenClock struct {
	first  time.Time
	chunks int
}

func (c *tokenClock) tick() {
	if c.chunks == 0 {
		c.first = time.Now()
	}
	c.chunks++
}

// firstToken returns when the first token arrived, or zero when the whole
// output came in one chunk, which says nothing about generation speed.
func (c *tokenClock) firstToken() time.Time {
	if c.chunks < 2 {
		return time.Time{}
	}
	return c.first
}

func (p *openAIProvider) chatNonStreaming(ctx context.Context, params chatCompletionParams, onDelta func(string)) (Response, error) {
	params.Stream = false
	params.StreamOptions = nil

	start := time.Now()
	resp, err := p.postJSON(ctx, "/chat/completions", params, false)
	if err != nil {
		return Response{}, fmt.Errorf("request error: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var completion chatCompletionResponse
	if err := json.NewDecoder(resp.Body).Decode(&completion); err != nil {
		return Response{}, err
	}
	end := time.Now()
	if len(completion.Choices) == 0 {
		return Response{}, fmt.Errorf("no choices in response")
	}

	choice := completion.Choices[0]
	if onDelta != nil && choice.Message.Content != "" {
		onDelta(choice.Message.Content)
	}
	reasoningSummary := cmp.Or(strings.TrimSpace(reasoningText(choice.Message.Reasoning)), strings.TrimSpace(reasoningText(choice.Message.ReasoningContent)))
	if reasoningSummary != "" {
		if reasoningHandler := ReasoningHandlerFromContext(ctx); reasoningHandler != nil {
			reasoningHandler(ReasoningUpdate{Text: reasoningSummary, Done: true})
		}
	}
	toolCalls := p.fromOpenAIToolCalls(choice.Message.ToolCalls)

	return Response{
		Content:   choice.Message.Content,
		ToolCalls: toolCalls,
		Usage:     fromOpenAIUsage(completion.Usage),
		Message: Message{Role: RoleAssistant, Content: choice.Message.Content, ToolCalls: toolCalls,
			Reasoning: p.receivedReasoning(resp, choice.Message.Reasoning, choice.Message.ReasoningContent)},
		ReasoningSummary: reasoningSummary,
		Timing:           Timing{Start: start, End: end},
	}, nil
}

// reservedRequestParams are request fields caretz builds itself. Extra
// params may not replace them: they carry the conversation and the
// protocol's plumbing, and reasoning effort has its own setting so a
// session-level override still applies.
var reservedRequestParams = map[string]bool{
	"model":            true,
	"messages":         true,
	"input":            true,
	"instructions":     true,
	"tools":            true,
	"stream":           true,
	"stream_options":   true,
	"store":            true,
	"prompt_cache_key": true,
	"reasoning":        true,
	"reasoning_effort": true,
}

// IsReservedRequestParam reports whether key is a request field caretz sets
// itself. Responses requests allow params.store to override the default.
func IsReservedRequestParam(key string) bool {
	return reservedRequestParams[key]
}

// requestBody encodes payload and merges the provider's extra params into
// its top-level object. Reserved fields keep caretz's value.
func (p *openAIProvider) requestBody(payload any) ([]byte, error) {
	body, err := json.Marshal(payload)
	_, responses := payload.(responsesRequest)
	replay := responses && p.responsesReplayEnabled()
	if err != nil || (len(p.params) == 0 && !replay) {
		return body, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, fmt.Errorf("merge request params: %w", err)
	}
	for key, value := range p.params {
		if IsReservedRequestParam(key) && (!responses || key != "store") {
			continue
		}
		fields[key] = value
	}
	if replay {
		include, err := responsesReplayInclude(fields["include"])
		if err != nil {
			return nil, err
		}
		fields["include"] = include
	}
	return json.Marshal(fields)
}

func (p *openAIProvider) postJSON(ctx context.Context, path string, payload any, stream bool) (*http.Response, error) {
	body, err := p.requestBody(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint(path), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	if p.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.apiKey)
	}
	p.setOpenCodeHeaders(req, true)
	if p.chatGPTPlan {
		setChatGPTRoutingHeaders(req)
	}

	client := p.httpClient
	if requestHasReasoning(payload) {
		// In particular, a 307/308 can forward the entire request body.
		noRedirect := *client
		noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		client = &noRedirect
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
		if p.chatGPTPlan {
			captureChatGPTTurnState(ctx, resp)
		}
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	return nil, readAPIError(resp)
}

func (p *openAIProvider) setOpenCodeHeaders(req *http.Request, includeSession bool) {
	if req == nil || !isOpenCodeURL(req.URL) {
		return
	}
	req.Header.Set("User-Agent", openCodeUserAgent)
	if includeSession {
		if sessionID := sessionIDFromContext(req.Context()); sessionID != "" {
			req.Header.Set("X-Opencode-Session", sessionID)
		}
	}
}

func isOpenCodeURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return host == "opencode.ai" || strings.HasSuffix(host, ".opencode.ai")
}

func (p *openAIProvider) endpoint(path string) string {
	if p.baseURL == "" {
		return "https://api.openai.com/v1" + path
	}
	return strings.TrimRight(p.baseURL, "/") + path
}

func readAPIError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	apiErr := &apiError{StatusCode: resp.StatusCode, Body: string(body)}
	var payload struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		} `json:"error"`
		// Detail is the body of errors raised before a request reaches the
		// model, such as ChatGPT plan usage admission.
		Detail any `json:"detail"`
	}
	if err := json.Unmarshal(body, &payload); err == nil {
		apiErr.Message = payload.Error.Message
		apiErr.Type = payload.Error.Type
		apiErr.Code = payload.Error.Code
		if detail, ok := payload.Detail.(string); ok && apiErr.Message == "" {
			apiErr.Message = detail
		}
	}
	return apiErr
}

func readSSE(r io.Reader, handle func([]byte) error) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	var dataLines []string
	flush := func() error {
		if len(dataLines) == 0 {
			return nil
		}
		data := strings.Join(dataLines, "\n")
		dataLines = dataLines[:0]
		if strings.TrimSpace(data) == "[DONE]" {
			return nil
		}
		return handle([]byte(data))
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := flush(); err != nil {
				return err
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return flush()
}

func reasoningContentFromRaw(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var payload struct {
		Reasoning        string `json:"reasoning"`
		ReasoningContent string `json:"reasoning_content"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return ""
	}
	return cmp.Or(payload.Reasoning, payload.ReasoningContent)
}

type openAIUsage struct {
	PromptTokens       int64 `json:"prompt_tokens"`
	CompletionTokens   int64 `json:"completion_tokens"`
	TotalTokens        int64 `json:"total_tokens"`
	PromptTokensDetail struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetail struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

type responseUsage struct {
	InputTokens        int64 `json:"input_tokens"`
	OutputTokens       int64 `json:"output_tokens"`
	TotalTokens        int64 `json:"total_tokens"`
	InputTokensDetails struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

func fromOpenAIUsage(usage openAIUsage) Usage {
	return Usage{
		PromptTokens:       usage.PromptTokens,
		CachedPromptTokens: usage.PromptTokensDetail.CachedTokens,
		CompletionTokens:   usage.CompletionTokens,
		ReasoningTokens:    usage.CompletionTokensDetail.ReasoningTokens,
		TotalTokens:        usage.TotalTokens,
	}
}

func fromOpenAIResponseUsage(usage responseUsage) Usage {
	return Usage{
		PromptTokens:       usage.InputTokens,
		CachedPromptTokens: usage.InputTokensDetails.CachedTokens,
		CompletionTokens:   usage.OutputTokens,
		ReasoningTokens:    usage.OutputTokensDetails.ReasoningTokens,
		TotalTokens:        usage.TotalTokens,
	}
}

func (p *openAIProvider) toOpenAIMessages(systemPrompt string, messages []Message) []chatMessage {
	var result []chatMessage
	if systemPrompt != "" {
		result = append(result, chatMessage{Role: "system", Content: stringPointer(systemPrompt)})
	}
	for _, msg := range p.ReplayMessages(messages) {
		wire := p.toOpenAIMessage(msg)
		if msg.Reasoning != nil {
			wire.Reasoning = msg.Reasoning.Text
			wire.ReasoningContent = msg.Reasoning.Content
		}
		result = append(result, wire)
	}
	return result
}

func (p *openAIProvider) toOpenAIMessage(msg Message) chatMessage {
	switch msg.Role {
	case RoleSystem:
		return chatMessage{Role: "system", Content: stringPointer(msg.Content)}
	case RoleUser:
		return chatMessage{Role: "user", Content: stringPointer(msg.Content)}
	case RoleAssistant:
		if len(msg.ToolCalls) == 0 {
			return chatMessage{Role: "assistant", Content: stringPointer(msg.Content)}
		}
		var toolCalls []chatToolCall
		for _, tc := range msg.ToolCalls {
			toolCalls = append(toolCalls, chatToolCall{
				ID:   tc.ID,
				Type: "function",
				Function: chatFunctionCall{
					Name:      tc.Name,
					Arguments: sanitizeToolArgumentsForReplay(tc.Arguments),
				},
			})
		}
		var content *string
		if msg.Content != "" {
			content = stringPointer(msg.Content)
		}
		return chatMessage{Role: "assistant", Content: content, ToolCalls: toolCalls}
	case RoleTool:
		return chatMessage{Role: "tool", Content: stringPointer(msg.Content), ToolCallID: msg.ToolCallID}
	default:
		return chatMessage{Role: "user", Content: stringPointer(msg.Content)}
	}
}

func stringPointer(value string) *string {
	return &value
}

func sanitizeToolArgumentsForReplay(arguments string) string {
	trimmed := strings.TrimSpace(arguments)
	if trimmed == "" {
		return "{}"
	}

	var object map[string]any
	if err := json.Unmarshal([]byte(trimmed), &object); err == nil {
		return trimmed
	}

	fallback, err := json.Marshal(map[string]string{
		"_raw_arguments": arguments,
	})
	if err != nil {
		return "{}"
	}
	return string(fallback)
}

func (p *openAIProvider) toOpenAITools(tools []ToolDefinition) []chatTool {
	var result []chatTool
	for _, tool := range tools {
		result = append(result, chatTool{
			Type: "function",
			Function: chatFunctionToolDef{
				Name:        tool.Name,
				Description: tool.Description,
				Parameters:  normalizeToolParameters(tool.Parameters),
			},
		})
	}
	return result
}

func normalizeToolParameters(parameters map[string]any) map[string]any {
	if parameters == nil {
		return nil
	}
	normalized, ok := normalizeSchemaValue(parameters).(map[string]any)
	if !ok {
		return parameters
	}
	return normalized
}

func normalizeSchemaValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, child := range v {
			out[key] = normalizeSchemaValue(child)
		}
		normalizeConflictingAnyOf(out)
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = normalizeSchemaValue(child)
		}
		return out
	case []map[string]any:
		out := make([]map[string]any, len(v))
		for i, child := range v {
			if normalized, ok := normalizeSchemaValue(child).(map[string]any); ok {
				out[i] = normalized
			} else {
				out[i] = child
			}
		}
		return out
	default:
		return v
	}
}

func normalizeConflictingAnyOf(schema map[string]any) {
	if _, hasType := schema["type"]; !hasType {
		return
	}
	if _, hasAnyOf := schema["anyOf"]; !hasAnyOf {
		return
	}
	delete(schema, "anyOf")
}

func (p *openAIProvider) fromOpenAIToolCalls(toolCalls []chatToolCall) []ToolCall {
	var result []ToolCall
	for _, tc := range toolCalls {
		result = append(result, ToolCall{
			ID:        tc.ID,
			Name:      tc.Function.Name,
			Arguments: tc.Function.Arguments,
		})
	}
	return result
}

type chatCompletionResponse struct {
	Choices []struct {
		Message chatCompletionMessage `json:"message"`
	} `json:"choices"`
	Usage openAIUsage `json:"usage"`
}

type chatCompletionMessage struct {
	Role             string         `json:"role"`
	Content          string         `json:"content"`
	ToolCalls        []chatToolCall `json:"tool_calls"`
	Reasoning        *string        `json:"reasoning"`
	ReasoningContent *string        `json:"reasoning_content"`
}

type chatCompletionChunk struct {
	Choices []struct {
		Delta chatCompletionDelta `json:"delta"`
	} `json:"choices"`
	Usage *openAIUsage `json:"usage"`
}

type chatCompletionDelta struct {
	Role             string              `json:"role"`
	Content          string              `json:"content"`
	Reasoning        *string             `json:"reasoning"`
	ReasoningContent *string             `json:"reasoning_content"`
	ToolCalls        []chatToolCallDelta `json:"tool_calls"`
}

type chatToolCallDelta struct {
	Index    int               `json:"index"`
	ID       string            `json:"id"`
	Type     string            `json:"type"`
	Function chatFunctionDelta `json:"function"`
}

type chatFunctionDelta struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type chatStreamAccumulator struct {
	hasChoice bool
	content   strings.Builder
	toolCalls map[int]*chatToolCall
	order     []int
}

func (a *chatStreamAccumulator) addDelta(delta chatCompletionDelta) {
	a.hasChoice = true
	a.content.WriteString(delta.Content)
	for _, tc := range delta.ToolCalls {
		call, ok := a.toolCalls[tc.Index]
		if !ok {
			call = &chatToolCall{Type: "function"}
			a.toolCalls[tc.Index] = call
			a.order = append(a.order, tc.Index)
		}
		if tc.ID != "" {
			call.ID = tc.ID
		}
		if tc.Type != "" {
			call.Type = tc.Type
		}
		if tc.Function.Name != "" {
			call.Function.Name += tc.Function.Name
		}
		if tc.Function.Arguments != "" {
			call.Function.Arguments += tc.Function.Arguments
		}
	}
}

func (a *chatStreamAccumulator) toolCallList() []ToolCall {
	var result []ToolCall
	for _, index := range a.order {
		call := a.toolCalls[index]
		if call == nil {
			continue
		}
		result = append(result, ToolCall{
			ID:        call.ID,
			Name:      call.Function.Name,
			Arguments: call.Function.Arguments,
		})
	}
	return result
}

type responsesStreamEvent struct {
	Type        string          `json:"type"`
	Delta       string          `json:"delta"`
	Text        string          `json:"text"`
	Message     string          `json:"message"`
	OutputIndex int             `json:"output_index"`
	Item        json.RawMessage `json:"item"`
	Code        string          `json:"code"`
	Response    responsesOutput `json:"response"`
}

type responsesOutput struct {
	Output []json.RawMessage `json:"output"`
	Status string            `json:"status"`
	Usage  responseUsage     `json:"usage"`
	Error  struct {
		Message string `json:"message"`
		Code    string `json:"code"`
	} `json:"error"`
	IncompleteDetails struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
}

type responsesOutputItem struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Content   []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Summary []struct {
		Text string `json:"text"`
	} `json:"summary"`
}
