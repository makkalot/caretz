package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type repetitionTransport func(*http.Request) (*http.Response, error)

func (f repetitionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestRepetitionDetector(t *testing.T) {
	const phrase = "I need to inspect the configuration before choosing the correct test. "
	var near, list, code, table, normal strings.Builder
	for i := range 60 {
		fmt.Fprintf(&list, "%d. Check the output path for generated report %d and record the result\n\n", i, i)
		fmt.Fprintf(&code, "func field%d() int { return offset + %d }\n", i, i)
		fmt.Fprintf(&table, "| Worker %d | %d requests | %d failures |\n", i, i*3, i%3)
	}
	for _, topic := range []string{
		"The request parser should accept both documented reasoning fields. We should capture a fixture from compatible servers to cover the transition.",
		"After cancelling the response body there will be no usage trailer. Compare the observed output with the request estimate to keep the goal budget current.",
		"Test the stream with a tool call following the repeated words. The tool should never run because the response was cancelled before it became a message.",
		"A separate question is whether configuration survives a restart. Exercise the saved model reference in a fresh session and compare the endpoint.",
		"The terminal can show a progress update during the retry. Preserve these notices in the audit log so they are available when debugging a session.",
		"The response eventually produced by the model belongs in the conversation. The temporary instruction should disappear before subsequent API requests.",
	} {
		normal.WriteString(topic + "\n\n")
	}
	for _, detail := range []string{"configuration", "settings", "profile", "options", "defaults"} {
		fmt.Fprintf(&near, "I need to inspect the %s before deciding which test to run. The same setup controls when the existing request is sent, and I should review the relevant file before writing the final answer.\n\n", detail)
	}
	for _, tt := range []struct {
		name      string
		input     string
		reasoning bool
		want      bool
	}{
		{"reasoning exact", strings.Repeat(phrase, 20), true, true},
		{"reasoning near", near.String(), true, true},
		{"answer exact", strings.Repeat(phrase, 40), false, true},
		{"answer near", near.String() + normal.String(), false, false},
		{"UTF-8 split across bytes", strings.Repeat("检查配置后选择正确的测试。", 90), true, true},
		{"list", list.String(), true, false},
		{"code", code.String(), false, false},
		{"table", table.String(), false, false},
		{"normal reasoning", normal.String(), true, false},
		{"indentation", strings.Repeat(" \t", 10_000), true, false},
		{"UTF-8 loop after window compaction", strings.Repeat(" ", 2*repetitionWindow) + strings.Repeat("检查配置。", 200), true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			limits := RepetitionLimits{6, 2000}
			if tt.reasoning {
				limits = RepetitionLimits{4, 600}
			}
			d := newRepetitionDetector(RepetitionLimits{}, limits, tt.reasoning)
			for i := range len(tt.input) {
				if d.add(tt.input[i : i+1]) {
					if !tt.want {
						t.Fatalf("unexpected cut after %d bytes", i+1)
					}
					if tt.name == "reasoning exact" && i+1 > 600+repetitionStride {
						t.Fatalf("late cut after %d bytes", i+1)
					}
					return
				}
			}
			if got := d.finish(); got != tt.want {
				t.Fatalf("detected = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestRepetitionStreamCutsWithoutFallback(t *testing.T) {
	tests := []struct {
		name, frames, stream, source string
	}{
		{"modern reasoning", fmt.Sprintf(`{"choices":[{"delta":{"reasoning":%q}}]}`, strings.Repeat("inspect the request ", 60)), "reasoning", "detector"},
		{"legacy reasoning", fmt.Sprintf(`{"choices":[{"delta":{"reasoning_content":%q}}]}`, strings.Repeat("inspect the request ", 60)), "reasoning", "detector"},
		{"answer", fmt.Sprintf(`{"choices":[{"delta":{"content":%q}}]}`, strings.Repeat("inspect the request ", 120)), "answer", "detector"},
		{"finish reason", `{"choices":[{"delta":{"content":"hi"},"finish_reason":"REPETITION_LIMIT","stop_reason":12}]}`, "answer", "provider"},
		{"stop reason", `{"choices":[{"delta":{"reasoning":"hi"},"finish_reason":"stop","stop_reason":"Detected repetition"}]}`, "reasoning", "provider"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var requests atomic.Int32
			cancelled := make(chan struct{})
			client := &http.Client{Transport: repetitionTransport(func(r *http.Request) (*http.Response, error) {
				if requests.Add(1) != 1 {
					return nil, errors.New("unexpected retry")
				}
				reader, writer := io.Pipe()
				go func() {
					_, _ = fmt.Fprintf(writer, "data: %s\n\n", tt.frames)
					<-r.Context().Done()
					close(cancelled)
					_ = writer.Close()
				}()
				return &http.Response{StatusCode: http.StatusOK, Body: reader}, nil
			})}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			ctx = WithRepetitionGuard(ctx, RepetitionSettings{})
			provider := NewOpenAIProviderWithOptions("", "http://mock", "mock", OpenAIProviderOptions{HTTPClient: client})
			res, err := ChatContext(ctx, provider, "system", []Message{{Role: RoleUser, Content: "start"}}, nil, nil)
			var loop *RepetitionError
			if !errors.As(err, &loop) || loop.Stream != tt.stream || loop.DetectedBy != tt.source {
				t.Fatalf("expected %s repetition from %s, got %v", tt.stream, tt.source, err)
			}
			if res.Content != "" || !loop.Estimated || loop.Usage.PromptTokens <= 0 || loop.Usage.CompletionTokens <= 0 || requests.Load() != 1 {
				t.Fatalf("response=%+v usage=%+v requests=%d", res, loop.Usage, requests.Load())
			}
			select {
			case <-cancelled:
			case <-ctx.Done():
				t.Fatal("server did not observe stream cancellation")
			}
		})
	}
}

func TestRepetitionGuardIgnoresToolArgumentsAndOrdinaryStops(t *testing.T) {
	client := &http.Client{Transport: repetitionTransport(func(_ *http.Request) (*http.Response, error) {
		arguments := strings.Repeat("inspect the request ", 120)
		body := fmt.Sprintf("data: "+`{"choices":[{"delta":{"reasoning":"first"}}]}`+"\n\n"+
			"data: "+`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call","function":{"name":"Write","arguments":%q}}]},"finish_reason":"tool_calls","stop_reason":12}]}`+"\n\n"+
			"data: "+`{"choices":[{"delta":{},"finish_reason":null,"stop_reason":null}]}`+"\n\n", arguments)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	ctx := WithRepetitionGuard(context.Background(), RepetitionSettings{})
	provider := NewOpenAIProviderWithOptions("", "http://mock", "mock", OpenAIProviderOptions{HTTPClient: client})
	res, err := ChatContext(ctx, provider, "", nil, nil, nil)
	if err != nil || len(res.ToolCalls) != 1 || res.ReasoningSummary != "first" {
		t.Fatalf("response=%+v error=%v", res, err)
	}
}
