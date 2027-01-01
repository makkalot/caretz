package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

type requestCaptureKey struct{}
type idleRequestKey struct{}
type requestTokenEstimateKey struct{}

// CapturedRequest can repeat the last wire-format conversation with an
// appended instruction. It lives only for the lifetime of an idle timer.
type CapturedRequest struct {
	Started       time.Time
	TokenEstimate int
	body          []byte
	path          string
	stream        bool
	provider      *openAIProvider
	sessionID     string
	routingToken  string
}

func WithRequestCapture(ctx context.Context, capture func(CapturedRequest)) context.Context {
	return context.WithValue(ctx, requestCaptureKey{}, capture)
}

func WithRequestTokenEstimate(ctx context.Context, tokens int) context.Context {
	if ctx.Value(requestCaptureKey{}) == nil {
		return ctx
	}
	return context.WithValue(ctx, requestTokenEstimateKey{}, tokens)
}

func (r CapturedRequest) CanSummarize() bool {
	if r.provider == nil {
		return false
	}
	var settings struct {
		ToolChoice json.RawMessage `json:"tool_choice"`
	}
	if json.Unmarshal(r.body, &settings) != nil {
		return false
	}
	var choice string
	return len(settings.ToolChoice) == 0 || (json.Unmarshal(settings.ToolChoice, &choice) == nil && (choice == "auto" || choice == "none"))
}

func (r CapturedRequest) Summarize(ctx context.Context, final Message, instruction string, disableTools bool, outputTokens int) (Response, error) {
	if !r.CanSummarize() {
		return Response{}, fmt.Errorf("idle summary is incompatible with configured tool_choice")
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(r.body, &body); err != nil {
		return Response{}, err
	}
	field, limit := "messages", "max_completion_tokens"
	if r.path == "/responses" {
		field, limit = "input", "max_output_tokens"
	} else if len(body["max_tokens"]) != 0 || (len(body["max_completion_tokens"]) == 0 && !disableTools) {
		limit = "max_tokens"
	}
	var history []json.RawMessage
	if err := json.Unmarshal(body[field], &history); err != nil {
		return Response{}, err
	}
	suffix := []Message{final}
	if final.Content == "" && final.Reasoning == nil && final.ResponsesReasoning == nil {
		suffix = nil
	}
	suffix = append(suffix, Message{Role: RoleUser, Content: instruction, Synthetic: true})
	var encoded []byte
	var err error
	if r.path == "/responses" {
		encoded, err = json.Marshal(r.provider.toResponsesInput(suffix))
	} else {
		encoded, err = json.Marshal(r.provider.toOpenAIMessages("", suffix))
	}
	if err != nil {
		return Response{}, err
	}
	var appended []json.RawMessage
	if err := json.Unmarshal(encoded, &appended); err != nil {
		return Response{}, err
	}
	history = append(history, appended...)
	body[field], _ = json.Marshal(history)
	if disableTools && len(body["tools"]) != 0 {
		body["tool_choice"] = json.RawMessage(`"none"`)
	}
	body[limit], _ = json.Marshal(outputTokens)
	return r.run(ctx, body)
}

func (p *openAIProvider) captureRequest(ctx context.Context, path string, body []byte, stream bool, started time.Time, routingToken string) {
	capture, ok := ctx.Value(requestCaptureKey{}).(func(CapturedRequest))
	if !ok {
		return
	}
	// Retain the session routing state of the request, while accepting the
	// cancellation and deadline of the idle worker.
	tokens, _ := ctx.Value(requestTokenEstimateKey{}).(int)
	capture(CapturedRequest{
		Started: started, TokenEstimate: tokens, body: body, path: path, stream: stream,
		provider: p, sessionID: sessionIDFromContext(ctx), routingToken: routingToken,
	})
}

func (r CapturedRequest) run(ctx context.Context, body map[string]json.RawMessage) (Response, error) {
	p := r.provider
	ctx = WithSessionID(ctx, r.sessionID)
	if r.routingToken != "" {
		ctx = WithTurnState(ctx)
		turnStateFromContext(ctx).capture(r.routingToken)
	}
	ctx = context.WithValue(ctx, idleRequestKey{}, body)
	if p.requestTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, p.requestTimeout)
		defer cancel()
	}
	ignore := func(string) {}
	if r.path == "/responses" {
		return p.chatResponsesStreaming(ctx, "", nil, nil, ignore)
	}
	if r.stream {
		return p.chatStreaming(ctx, chatCompletionParams{}, true, ignore)
	}
	return p.chatNonStreaming(ctx, chatCompletionParams{}, ignore)
}
