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
	"testing"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/app"
	"github.com/makkalot/caretz/internal/flow"
	libruntime "github.com/makkalot/caretz/lib/runtime"
)

// This command exists only in the test. It exercises the embedder entry point
// before any built-in command can start a flow.
type startFixtureFlow struct {
	registry *flow.Registry
	parentID string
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
	if code := app.Run(t.Context(), append(args, "-s", command.parentID, "-p", "/bg"), &stdout, &stderr); code != 0 {
		t.Fatalf("/bg exit %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "fixture: completed") {
		t.Fatalf("/bg did not find the saved flow: %s", stdout.String())
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.requests) != 1 || !strings.Contains(model.requests[0], "fixture-result-7") {
		t.Fatalf("expected one report request with the saved result, got %q", model.requests)
	}
}
