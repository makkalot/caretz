package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/makkalot/caretz/internal/loopguard"
	"github.com/makkalot/caretz/lib/llm"
)

type replayTestTransport func(*http.Request) (*http.Response, error)

func (transport replayTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestReasoningReplayToolLoopAndResume(t *testing.T) {
	for _, mode := range []string{llm.ReplayCurrentTurn, llm.ReplayAll} {
		t.Run(mode, func(t *testing.T) {
			const toolSteps = 5
			const thinking = "  inspect the next file\n"
			var previous []string
			request := 0
			transport := replayTestTransport(func(req *http.Request) (*http.Response, error) {
				var body struct{ Messages []json.RawMessage }
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				var wire, replayed []string
				for _, message := range body.Messages {
					wire = append(wire, string(message))
					var fields map[string]json.RawMessage
					if err := json.Unmarshal(message, &fields); err != nil {
						t.Fatal(err)
					}
					for _, field := range []string{"reasoning", "reasoning_content"} {
						if value, ok := fields[field]; ok {
							replayed = append(replayed, field+":"+string(value))
						}
					}
				}
				var want []string
				if request <= toolSteps || (request == toolSteps+1 && mode == llm.ReplayAll) {
					for step := 0; step < min(request, toolSteps); step++ {
						want = append(want, fmt.Sprintf("%s:%q", replayField(step), thinking))
					}
				}
				if !slices.Equal(replayed, want) {
					t.Fatalf("request %d replayed %q, want %q", request, replayed, want)
				}
				if request > 0 && request <= toolSteps && (len(wire) < len(previous) || !slices.Equal(wire[:len(previous)], previous)) {
					t.Fatalf("request %d changed the previous request prefix", request)
				}
				previous = wire
				delta := `{"content":"done"}`
				if request < toolSteps {
					delta = fmt.Sprintf(`{%q:%q,"tool_calls":[{"index":0,"id":"call-%d","type":"function","function":{"name":"Bash","arguments":"{\"command\":\"echo example\"}"}}]}`,
						replayField(request), thinking, request)
				}
				request++
				data := fmt.Sprintf("data: {\"choices\":[{\"delta\":%s}]}\n\ndata: [DONE]\n\n", delta)
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}},
					Body: io.NopCloser(strings.NewReader(data)), Request: req}, nil
			})
			provider := func(model string) llm.Provider {
				return llm.NewOpenAIProviderWithOptions("", "https://model.test/v1", model, llm.OpenAIProviderOptions{
					ReasoningReplay: llm.ReasoningReplayOptions{Mode: mode}, HTTPClient: &http.Client{Transport: transport},
				})
			}
			root := filepath.Join(t.TempDir(), "sessions")
			run := func(model, prompt string) {
				t.Helper()
				session := newLoopGuardSession(t, root, provider(model), []string{""})
				if _, err := session.Call(t.Context(), prompt); err != nil {
					t.Fatal(err)
				}
				if err := session.Close(); err != nil {
					t.Fatal(err)
				}
			}
			run("same-model", "inspect the files")
			run("same-model", "resume and verify")
			run("other-model", "check the result")
			if request != toolSteps+3 {
				t.Fatalf("got %d requests, want %d", request, toolSteps+3)
			}
		})
	}
}

func replayField(step int) string {
	if step%2 == 0 {
		return "reasoning"
	}
	return "reasoning_content"
}

func TestResponsesReplayThroughLoopGuardAndResume(t *testing.T) {
	for _, mode := range []string{llm.ReplayCurrentTurn, llm.ReplayAll} {
		t.Run(mode, func(t *testing.T) {
			const toolSteps = 4
			const secret = "opaque-responses-reasoning"
			var steps, judgeCalls int
			var sawNote bool
			transport := replayTestTransport(func(req *http.Request) (*http.Response, error) {
				body, err := io.ReadAll(req.Body)
				if err != nil {
					return nil, err
				}
				var output []any
				text := "done"
				if strings.Contains(string(body), "Trigger: repeat:") {
					judgeCalls++
					if strings.Contains(string(body), secret) {
						t.Error("judge received replay metadata")
					}
					text = stuckVerdict
				} else {
					want := min(steps, toolSteps)
					if steps > toolSteps && mode == llm.ReplayCurrentTurn {
						want = 0
					}
					if got := strings.Count(string(body), secret); got != want {
						t.Errorf("step %d replayed %d items, want %d", steps, got, want)
					}
					sawNote = sawNote || strings.Contains(string(body), "[loop guard]")
					if steps < toolSteps {
						output = append(output,
							map[string]any{"type": "reasoning", "id": fmt.Sprintf("rs_%d", steps), "summary": []any{}, "encrypted_content": secret},
							map[string]any{"type": "function_call", "call_id": fmt.Sprintf("call-%d", steps), "name": "Bash", "arguments": `{"command":"echo example"}`},
						)
						text = ""
					}
					steps++
				}
				if text != "" {
					output = append(output, map[string]any{"type": "message", "content": []map[string]string{{"type": "output_text", "text": text}}})
				}
				data, err := json.Marshal(map[string]any{"status": "completed", "output": output})
				if err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
					Body: io.NopCloser(strings.NewReader(string(data))), Request: req}, nil
			})
			root := filepath.Join(t.TempDir(), "sessions")
			for _, prompts := range [][]string{{"fix the tests", "check the result"}, {"verify the fix"}} {
				p := llm.NewOpenAIProviderWithOptions("", "https://model.test/v1", "model", llm.OpenAIProviderOptions{
					Protocol: llm.ProtocolResponses, ReasoningReplay: llm.ReasoningReplayOptions{Mode: mode}, HTTPClient: &http.Client{Transport: transport},
				})
				session := newLoopGuardSession(t, root, p, []string{"undefined: Foo"})
				session.SetLoopGuard(loopguard.Config{Mode: loopguard.ModeActive})
				for _, prompt := range prompts {
					if _, err := session.Call(t.Context(), prompt); err != nil {
						t.Fatal(err)
					}
				}
				if err := session.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if steps != toolSteps+3 || judgeCalls != 1 || !sawNote {
				t.Fatalf("got %d agent steps, %d judge calls, note present %v", steps, judgeCalls, sawNote)
			}
		})
	}
}

func TestReasoningReplayCompactsLongToolChain(t *testing.T) {
	const older = "This earlier thought must stay out of the summary."
	latest := strings.Repeat("Long thought from the latest tool step. ", 1000)
	step := 0
	transport := replayTestTransport(func(req *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		var delta string
		switch step {
		case 0, 1:
			thought := []string{older, latest}[step]
			delta = fmt.Sprintf(`{"reasoning":%q,"tool_calls":[{"index":0,"id":"call-%d","type":"function","function":{"name":"Bash","arguments":"{\"command\":\"echo example\"}"}}]}`, thought, step)
		case 2:
			if text := string(body); !strings.Contains(text, "<conversation>") && !strings.Contains(text, `\u003cconversation\u003e`) {
				t.Fatal("long reasoning did not trigger a summary request")
			}
			if text := string(body); strings.Contains(text, older) || strings.Contains(text, "Long thought from the latest tool step") {
				t.Fatal("summary request included private reasoning")
			}
			delta = `{"content":"The first tool step checked the setup."}`
		case 3:
			if text := string(body); !strings.Contains(text, "The first tool step checked the setup.") || !strings.Contains(text, latest) || strings.Contains(text, older) {
				t.Fatal("compacted request did not keep just the retained tool step's reasoning")
			}
			delta = `{"content":"done"}`
		default:
			t.Fatalf("unexpected request %d", step)
		}
		step++
		data := fmt.Sprintf("data: {\"choices\":[{\"delta\":%s}]}\n\ndata: [DONE]\n\n", delta)
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}},
			Body: io.NopCloser(strings.NewReader(data)), Request: req}, nil
	})
	p := llm.NewOpenAIProviderWithOptions("", "https://model.test/v1", "model", llm.OpenAIProviderOptions{
		HTTPClient: &http.Client{Transport: transport},
	})
	session := newLoopGuardSession(t, filepath.Join(t.TempDir(), "sessions"), p, []string{""})
	if err := session.SwitchModel(p, 9000, 1000, 2400, 800); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Call(t.Context(), "check the setup"); err != nil {
		t.Fatal(err)
	}
	if step != 4 {
		t.Fatalf("got %d requests, want 4", step)
	}
}
