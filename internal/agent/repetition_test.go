package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/makkalot/caretz/internal/loopguard"
	"github.com/makkalot/caretz/lib/llm"
)

type repetitionTestTransport func(*http.Request) (*http.Response, error)

func (f repetitionTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestRepetitionRecoveryAndUsage(t *testing.T) {
	for _, tt := range []struct {
		name        string
		model       string
		cutReplies  int
		wantFailure bool
	}{
		{"note", "plain", 1, false},
		{"thinking off", "Qwen", 2, false},
		{"third cut", "Qwen", 3, true},
		{"no thinking switch", "plain", 2, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			type request struct {
				Messages []struct {
					Role, Content string
				}
				Kwargs map[string]json.RawMessage `json:"chat_template_kwargs"`
			}
			const loopText = "rebuild the same request "
			var requests []request
			client := &http.Client{Transport: repetitionTestTransport(func(req *http.Request) (*http.Response, error) {
				var body request
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					return nil, err
				}
				requests = append(requests, body)
				text := "finished"
				if len(requests) <= tt.cutReplies {
					text = strings.Repeat(loopText, 120)
				}
				data, _ := json.Marshal(text)
				stream := "data: {\"choices\":[{\"delta\":{\"content\":" + string(data) + "}}]}\n\n" +
					"data: {\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":2,\"total_tokens\":12}}\n\n"
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(stream))}, nil
			})}
			provider := llm.NewOpenAIProviderWithOptions("", "http://mock", tt.model, llm.OpenAIProviderOptions{
				HTTPClient: client, LocalModel: true,
				Params: map[string]json.RawMessage{"chat_template_kwargs": json.RawMessage(`{"custom":"keep"}`)},
			})
			session := newLoopGuardSession(t, filepath.Join(t.TempDir(), "sessions"), provider, []string{""})
			t.Cleanup(func() { _ = session.Close() })
			session.SetLoopGuard(loopguard.Config{Mode: loopguard.ModeOff})
			cleared := false
			session.SetAssistantDeltaHandler(func(_ string, clear bool) { cleared = cleared || clear })
			res, err := session.Call(context.Background(), "write the result")
			wantRequests := tt.cutReplies
			if tt.wantFailure {
				if classifyRecoveryReason(err) != "repetition_loop" {
					t.Fatalf("error = %v, want repetition loop", err)
				}
			} else {
				wantRequests++
				if err != nil || res.Content != "finished" {
					t.Fatalf("response=%+v error=%v", res, err)
				}
			}
			if !cleared || len(requests) != wantRequests {
				t.Fatalf("cleared=%t requests=%d, want %d", cleared, len(requests), wantRequests)
			}
			original := requests[0].Messages
			for i, req := range requests[1:] {
				if len(req.Messages) != len(original) {
					t.Fatalf("retry %d changed the message count", i+1)
				}
				for j, msg := range req.Messages {
					want := original[j]
					if j == len(original)-1 {
						want.Content += "\n\n" + repetitionNote
					}
					if msg != want {
						t.Fatalf("retry %d changed message %d", i+1, j)
					}
				}
				if string(req.Kwargs["custom"]) != `"keep"` || (string(req.Kwargs["enable_thinking"]) == "false") != (i == 1) {
					t.Fatalf("retry %d kwargs=%s", i+1, req.Kwargs)
				}
			}
			stats, err := session.SessionStats()
			if err != nil || stats.CompletionTokens <= 2 {
				t.Fatalf("stats=%+v error=%v", stats, err)
			}
			for _, msg := range session.activeMessages() {
				if strings.Contains(msg.Content, loopText) || strings.Contains(msg.Content, repetitionNote) {
					t.Fatalf("recovery content entered history: %q", msg.Content)
				}
			}
			events, err := session.AuditEvents()
			if err != nil {
				t.Fatal(err)
			}
			var records []repetitionRecord
			for _, event := range events {
				if event.EventType == LoopGuardRepetitionEvent {
					var record repetitionRecord
					if err := json.Unmarshal([]byte(event.Payload), &record); err != nil {
						t.Fatal(err)
					}
					records = append(records, record)
				}
			}
			if len(records) != wantRequests || records[len(records)-1].Recovered == tt.wantFailure {
				t.Fatalf("unexpected audit records: %+v", records)
			}
		})
	}
}

func TestRepetitionRecoveryLimitAcrossSuccessfulSteps(t *testing.T) {
	r := repetitionRecovery{
		hooks: &loopGuardHooks{
			notify:           func(string) {},
			recordRepetition: func(repetitionRecord) {},
		},
	}
	loop := &llm.RepetitionError{Stream: "reasoning"}
	for step := 1; step <= maxRepetitionRecoveries; step++ {
		if _, retry := r.cut(loop, step); !retry || r.last.Action != "note" {
			t.Fatalf("step %d should retry with a note, got %+v", step, r.last)
		}
		r.recovered()
	}
	if _, retry := r.cut(loop, maxRepetitionRecoveries+1); retry || r.last.Action != "end_turn" {
		t.Fatalf("exhausted recovery should end the turn, got %+v", r.last)
	}
}
