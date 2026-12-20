package llm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

type reasoningTestTransport func(http.ResponseWriter, *http.Request)

func (serve reasoningTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer func() { _ = req.Body.Close() }()
	}
	recorder := httptest.NewRecorder()
	serve(recorder, req)
	return recorder.Result(), nil
}

func newReasoningTestProvider(serve reasoningTestTransport) *openAIProvider {
	return NewOpenAIProviderWithOptions("test-key", "http://mock", "mock-model", OpenAIProviderOptions{
		HTTPClient: &http.Client{Transport: serve},
	}).(*openAIProvider)
}

func TestOpenAIChatReasoningFields(t *testing.T) {
	tests := []struct {
		name        string
		fields      string
		streamDelta string
		streamText  string
		messageText string
	}{
		{"vLLM", `"reasoning":" thinking "`, " thinking ", "thinking", "thinking"},
		{"legacy", `"reasoning_content":"legacy"`, "legacy", "legacy", "legacy"},
		{"both", `"reasoning":"preferred","reasoning_content":"legacy"`, "preferred", "preferred", "preferred"},
		{"same text", `"reasoning":"thinking","reasoning_content":"thinking"`, "thinking", "thinking", "thinking"},
		{"empty vLLM field", `"reasoning":"","reasoning_content":"legacy"`, "legacy", "legacy", "legacy"},
		{"null vLLM field", `"reasoning":null,"reasoning_content":"legacy"`, "legacy", "legacy", "legacy"},
		{"whitespace vLLM field", `"reasoning":" \n","reasoning_content":"legacy"`, " \n", " \n", "legacy"},
		{"empty reasoning", `"reasoning":"","reasoning_content":null`, "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Run("streaming", func(t *testing.T) {
				provider := newReasoningTestProvider(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{"+tt.fields+"}}]}\n\n")
					_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"answer\"}}]}\n\n")
					_, _ = fmt.Fprint(w, `data: {"choices":[],"usage":{"completion_tokens":5,"completion_tokens_details":{"reasoning_tokens":3}}}`+"\n\n")
					_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
				})

				var updates []ReasoningUpdate
				ctx := WithReasoningHandler(t.Context(), func(update ReasoningUpdate) {
					updates = append(updates, update)
				})
				resp, err := provider.chatStreaming(ctx, chatCompletionParams{}, true, nil)
				if err != nil {
					t.Fatal(err)
				}
				if got := resp.Usage.ReasoningTokens; got != 3 {
					t.Errorf("reasoning tokens = %d, want 3", got)
				}
				var wantUpdates []ReasoningUpdate
				if tt.streamDelta != "" {
					wantUpdates = []ReasoningUpdate{{Delta: tt.streamDelta}, {Text: tt.streamText, Done: true}}
					if resp.Timing.FirstToken.IsZero() {
						t.Error("reasoning delta was not counted in token timing")
					}
				}
				if resp.ReasoningSummary != tt.streamText || !slices.Equal(updates, wantUpdates) {
					t.Fatalf("summary = %q, updates = %#v; want %q and %#v", resp.ReasoningSummary, updates, tt.streamText, wantUpdates)
				}
			})
			t.Run("non-streaming fallback", func(t *testing.T) {
				provider := newReasoningTestProvider(func(w http.ResponseWriter, r *http.Request) {
					var params chatCompletionParams
					if err := json.NewDecoder(r.Body).Decode(&params); err != nil {
						t.Error(err)
						http.Error(w, "bad request", http.StatusBadRequest)
						return
					}
					if params.Stream {
						http.Error(w, "streaming is unsupported", http.StatusBadRequest)
						return
					}
					_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"answer",`+tt.fields+`}}]}`)
				})

				var updates []ReasoningUpdate
				ctx := WithReasoningHandler(t.Context(), func(update ReasoningUpdate) {
					updates = append(updates, update)
				})
				resp, err := provider.ChatContext(ctx, "", []Message{{Role: RoleUser, Content: "hello"}}, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				var wantUpdates []ReasoningUpdate
				if tt.messageText != "" {
					wantUpdates = []ReasoningUpdate{{Text: tt.messageText, Done: true}}
				}
				if resp.ReasoningSummary != tt.messageText || !slices.Equal(updates, wantUpdates) {
					t.Fatalf("summary = %q, updates = %#v; want %q and %#v", resp.ReasoningSummary, updates, tt.messageText, wantUpdates)
				}
			})
		})
	}
}
