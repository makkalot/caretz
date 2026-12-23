//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/app"
	"github.com/makkalot/caretz/internal/flow"
	"github.com/makkalot/caretz/internal/sessiontools"
	"github.com/makkalot/caretz/internal/slashcmd"
	libruntime "github.com/makkalot/caretz/lib/runtime"
)

// This command exists only in the test. It exercises the embedder entry point
// before any built-in command can start a flow.
type startFixtureFlow struct {
	registry *flow.Registry
	parentID string
}

type fixtureFlowToolModel struct {
	calls atomic.Int32
}

func (m *fixtureFlowToolModel) RoundTrip(req *http.Request) (*http.Response, error) {
	defer func() { _ = req.Body.Close() }()
	data, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	text := string(data)
	switch m.calls.Add(1) {
	case 1:
		if !strings.Contains(text, "FlowStart") || !strings.Contains(text, "fixture (") ||
			!strings.Contains(text, `"name":"SessionTool"`) {
			return nil, fmt.Errorf("flow tools were not announced")
		}
		body := "data: " + `{"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"flow-start-1","type":"function","function":{"name":"SessionTool","arguments":"{\"name\":\"FlowStart\",\"arguments\":{\"flow\":\"fixture\",\"input\":\"tool input\"}}"}}]},"finish_reason":"tool_calls"}]}` +
			"\n\ndata: [DONE]\n\n"
		return researchResponse(req, "text/event-stream", body), nil
	case 2:
		if !strings.Contains(text, "queued") {
			return nil, fmt.Errorf("flow tool did not queue a run")
		}
		return researchChat(req, "Started the fixture."), nil
	case 3:
		if !strings.Contains(text, "result from tool input") {
			return nil, fmt.Errorf("flow report missing the result")
		}
		return researchChat(req, "Received the fixture report."), nil
	default:
		return nil, fmt.Errorf("unexpected extra request")
	}
}

func TestFlowStartThroughDeferredModelTool(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	model := &fixtureFlowToolModel{}
	client := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: model}
	t.Cleanup(func() { http.DefaultClient = client })
	def := flow.Definition{Name: "fixture", Description: "Run the fixture", AllowModelStart: true, Run: func(_ context.Context, _ *flow.Steps, input json.RawMessage) (any, error) {
		var text string
		err := json.Unmarshal(input, &text)
		return "result from " + text, err
	}}
	opts := app.Options{SessionIntegrations: []sessiontools.Factory{slashcmd.NewFlowIntegration(def)}}
	args := []string{"--workspace", t.TempDir(), "--config-root", t.TempDir(), "--no-model-discovery",
		"--base-url", "http://127.0.0.1:19477/v1", "--model", "fixture", "--api-key", "fake-key", "--llm-max-attempts", "1",
		"--no-memory", "-p", "Start the fixture flow"}
	var stdout, stderr bytes.Buffer
	if code := app.RunWithOptions(t.Context(), args, &stdout, &stderr, opts); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if model.calls.Load() != 3 || strings.Count(stdout.String(), "Received the fixture report.") != 1 {
		t.Fatalf("model calls = %d, output = %q, stderr = %q", model.calls.Load(), stdout.String(), stderr.String())
	}
}

func (*startFixtureFlow) Name() string        { return "fixture-flow" }
func (*startFixtureFlow) Description() string { return "Start a fixture flow" }
func (*startFixtureFlow) Usage() string       { return "/fixture-flow" }
func (*startFixtureFlow) Aliases() []string   { return nil }
func (c *startFixtureFlow) Run(ctx context.Context, session libruntime.CommandSession, _ string) (libruntime.SlashCommandResult, error) {
	starter, ok := session.(interface {
		StartBackgroundFlow(context.Context, *flow.Registry, string, any, agent.FlowOptions) (string, error)
	})
	if !ok {
		return libruntime.SlashCommandResult{}, fmt.Errorf("session has no background flow runner")
	}
	c.parentID = session.ChannelID()
	id, err := starter.StartBackgroundFlow(ctx, c.registry, "fixture", nil, agent.FlowOptions{})
	return libruntime.SlashCommandResult{Message: "Started " + id}, err
}

type fixtureFlowModel struct {
	mu       sync.Mutex
	requests []string
}

func (m *fixtureFlowModel) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodPost || req.URL.Path != "/v1/chat/completions" {
		return nil, fmt.Errorf("unexpected model request: %s %s", req.Method, req.URL)
	}
	data, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.requests = append(m.requests, string(data))
	m.mu.Unlock()
	body := "data: " + `{"choices":[{"index":0,"delta":{"role":"assistant","content":"I received the fixture result."},"finish_reason":"stop"}]}` +
		"\n\ndata: [DONE]\n\n"
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}},
		Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

func TestOneShotWaitsForBackgroundFlowAndListsIt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	model := &fixtureFlowModel{}
	client := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: model}
	t.Cleanup(func() { http.DefaultClient = client })
	registry := &flow.Registry{}
	if err := registry.Register(flow.Definition{Name: "fixture", Run: func(_ context.Context, steps *flow.Steps, _ json.RawMessage) (any, error) {
		return flow.Do(steps, "work", 7, func(_ context.Context, input int) (string, error) {
			return fmt.Sprintf("fixture-result-%d", input), nil
		})
	}}); err != nil {
		t.Fatal(err)
	}
	command := &startFixtureFlow{registry: registry}
	args := []string{"--workspace", t.TempDir(), "--config-root", t.TempDir(), "--no-model-discovery",
		"--base-url", "http://127.0.0.1:19477/v1", "--model", "fixture", "--api-key", "fake-key", "--llm-max-attempts", "1", "--no-memory"}
	var stdout, stderr bytes.Buffer
	if code := app.RunWithOptions(t.Context(), append(args, "-p", "/fixture-flow"), &stdout, &stderr,
		app.Options{SlashCommands: []libruntime.CustomSlashCommand{command}}); code != 0 {
		t.Fatalf("one-shot exit %d: %s", code, stderr.String())
	}
	if strings.Count(stdout.String(), "I received the fixture result.") != 1 {
		t.Fatalf("flow result was not delivered exactly once: %s", stdout.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := app.Run(t.Context(), append(args, "-s", command.parentID, "-p", "/flow"), &stdout, &stderr); code != 0 {
		t.Fatalf("/flow exit %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "fixture") || !strings.Contains(stdout.String(), "done") {
		t.Fatalf("/flow did not find the saved flow: %s", stdout.String())
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.requests) != 1 || !strings.Contains(model.requests[0], "fixture-result-7") {
		t.Fatalf("expected one report request with the saved result, got %q", model.requests)
	}
}

func TestFlowToolsStayUnannouncedForUnrelatedPrompt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	model := &fixtureFlowModel{}
	client := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: model}
	t.Cleanup(func() { http.DefaultClient = client })
	args := []string{"--workspace", t.TempDir(), "--config-root", t.TempDir(), "--no-model-discovery",
		"--base-url", "http://127.0.0.1:19477/v1", "--model", "fixture", "--api-key", "fake-key", "--llm-max-attempts", "1",
		"--no-memory", "-p", "Map the authentication flow"}
	var stdout, stderr bytes.Buffer
	if code := app.Run(t.Context(), args, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.requests) != 1 || strings.Contains(model.requests[0], "FlowStart") ||
		strings.Contains(model.requests[0], "caretz-tools names") ||
		strings.Contains(model.requests[0], `"name":"SessionTool"`) {
		t.Fatalf("unrelated prompt received flow tool metadata: %q", model.requests)
	}
}
