package slashcmd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/flow"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
)

func testFlowSession(t *testing.T, defs ...flow.Definition) *agent.AgentSession {
	t.Helper()
	return openFlowTestSession(t, t.TempDir(), defs...)
}

func openFlowTestSession(t *testing.T, baseDir string, defs ...flow.Definition) *agent.AgentSession {
	t.Helper()
	session, err := agent.NewAgentSession("test", "flow-main", agent.SessionParams{
		BaseDir: baseDir, WorkspaceDir: t.TempDir(), Provider: &goalMockProvider{chat: func([]llm.Message) (llm.Response, bool) {
			return goalMockAnswer("ok"), true
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	if err := session.InstallIntegration(NewFlowIntegration(defs...)); err != nil {
		t.Fatal(err)
	}
	return session
}

func TestFlowPromptMatching(t *testing.T) {
	controller, err := sessionFlowController(testFlowSession(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, prompt := range []string{
		"Start a research flow on X", "Use the research flow", "Launch another new research flow",
		"What flows do you have?", "Which flows can I use?", "List flows", "Show my flows",
		"Cancel the research flow", "Resume my research",
	} {
		if !matchesFlowPrompt(prompt, controller.registry) {
			t.Errorf("missing announcement for %q", prompt)
		}
	}
	for _, prompt := range []string{
		"Map the authentication flow", "Debug the research flow", "Research how it works",
		"Diagram the authentication flow and the available endpoints", "Now fix the token check",
	} {
		if matchesFlowPrompt(prompt, controller.registry) {
			t.Errorf("unexpected announcement for %q", prompt)
		}
	}
}

func TestFlowToolsAnnouncedAfterReopening(t *testing.T) {
	baseDir := t.TempDir()
	def := (&flowFixture{}).definition()
	session := openFlowTestSession(t, baseDir, def)
	controller, err := sessionFlowController(session)
	if err != nil {
		t.Fatal(err)
	}
	// Bypass start's explicit announcement so the persisted context is clean.
	if _, err := session.StartBackgroundFlow(t.Context(), controller.registry, "fixture", "work", agent.FlowOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFlowTest(t, session)
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := openFlowTestSession(t, baseDir, def)
	for _, message := range reopened.GetContextMessages() {
		if strings.Contains(message.Content, "<caretz-tools") {
			t.Fatal("fixture unexpectedly carried a tool notice across reopen")
		}
	}
	integration, ok := reopened.Integration(flowIntegrationName)
	if !ok || len(integration.(flowIntegration).PromptTools("Can we continue?")) == 0 {
		t.Fatal("existing run did not enable discovery without flow keywords")
	}
	if _, err := reopened.Call(t.Context(), "resume my research"); err != nil {
		t.Fatal(err)
	}
	for _, message := range reopened.GetContextMessages() {
		if strings.Contains(message.Content, "resume my research") && strings.Contains(message.Content, "<caretz-tools") {
			return
		}
	}
	t.Fatal("reopened session did not announce the flow tools")
}

func TestFlowAnswerShortPrefixIsAnswerText(t *testing.T) {
	session := testFlowSession(t, (&flowFixture{}).definition())
	controller, err := sessionFlowController(session)
	if err != nil {
		t.Fatal(err)
	}
	id, err := session.StartBackgroundFlow(t.Context(), controller.registry, "fixture", "work", agent.FlowOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitFlowTest(t, session)
	short := session.BackgroundFlowShortID(id)
	for _, text := range []string{"a narrower focus", short[:1] + " narrower focus", short[:3] + " narrower focus"} {
		run, answer, err := flowAnswerArgs(controller, text)
		if err != nil || run != "" || answer == nil || *answer != text {
			t.Fatalf("parsing %q got run %q, answer %v, error %v", text, run, answer, err)
		}
	}
	run, answer, err := flowAnswerArgs(controller, short+" narrower focus")
	if err != nil || run != id || answer == nil || *answer != "narrower focus" {
		t.Fatalf("short ID got run %q, answer %v, error %v", run, answer, err)
	}
}

func waitFlowTest(t *testing.T, session *agent.AgentSession) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := session.WaitForBackgroundSubagents(ctx); err != nil {
		t.Fatal(err)
	}
}

func flowTool(ctx context.Context, session *agent.AgentSession, name, args string) (string, error) {
	message, err := session.ToolRegistry().HandleToolCallContext(ctx, goalToolCall(tools.SessionToolName, map[string]any{
		"name": name, "arguments": json.RawMessage(args),
	}))
	return message.Content, err
}

func flowCommandTest(ctx context.Context, session *agent.AgentSession, name, args string) (string, error) {
	for _, command := range FlowCommands() {
		if command.Name() == name {
			result, err := command.Run(ctx, session, args)
			return result.Message, err
		}
	}
	return "", fmt.Errorf("unknown command %s", name)
}

type flowFixture struct {
	seed, tail atomic.Int32
	entered    chan struct{}
}

func (f *flowFixture) definition() flow.Definition {
	return flow.Definition{Name: "fixture", Description: "exercise flow controls", AllowModelStart: true, Run: f.run}
}

func (f *flowFixture) run(_ context.Context, steps *flow.Steps, input json.RawMessage) (any, error) {
	if string(input) == `"block"` {
		return flow.Do(steps, "block", 0, func(ctx context.Context, _ int) (bool, error) {
			close(f.entered)
			<-ctx.Done()
			return false, ctx.Err()
		})
	}
	value, err := flow.Do(steps, "seed", input, func(context.Context, json.RawMessage) (string, error) {
		f.seed.Add(1)
		return strings.Repeat("saved text ", 2000), nil
	})
	if err != nil {
		return nil, err
	}
	answer, err := flow.Human(steps, "question", eventing.FlowQuestion{Prompt: "What should the fixture do?"})
	if err != nil {
		return nil, err
	}
	return flow.Do(steps, "tail", []string{value, answer}, func(_ context.Context, input []string) (string, error) {
		if f.tail.Add(1) == 1 {
			return "", fmt.Errorf("temporary tail failure")
		}
		return input[1], nil
	})
}

func TestFlowCommandsAndToolsLifecycle(t *testing.T) {
	for _, model := range []bool{false, true} {
		t.Run(fmt.Sprint("model=", model), func(t *testing.T) {
			fixture := &flowFixture{entered: make(chan struct{})}
			session := testFlowSession(t, fixture.definition())
			controller, err := sessionFlowController(session)
			if err != nil {
				t.Fatal(err)
			}
			ctx := tools.WithQuestionAsker(t.Context(), func(_ context.Context, _ llm.ToolCall, questions []eventing.Question) (eventing.PermissionResolution, error) {
				if len(questions) != 1 || questions[0].Question != "What should the fixture do?" {
					t.Errorf("picker questions = %+v", questions)
				}
				return eventing.PermissionResolution{Decision: eventing.PermissionDecisionAllow, Metadata: eventing.QuestionAnswersMetadata([]eventing.QuestionAnswer{{Other: "direct user answer"}})}, nil
			})
			check := func(command, args, tool, jsonArgs, want string) {
				t.Helper()
				var output string
				var err error
				if model {
					output, err = flowTool(ctx, session, tool, jsonArgs)
				} else {
					output, err = flowCommandTest(ctx, session, command, args)
				}
				if err != nil || !strings.Contains(output, want) {
					t.Fatalf("%s / %s = %q, %v; want %q", command, tool, output, err, want)
				}
			}
			start := func(input string) string {
				t.Helper()
				if model {
					_, err = flowTool(ctx, session, "FlowStart", fmt.Sprintf(`{"flow":"fixture","input":%q}`, input))
				} else {
					// /research has the only user-facing start command. Other
					// registered flows use the same controller.
					_, err = controller.start(ctx, "fixture", input, false)
				}
				if err != nil {
					t.Fatal(err)
				}
				id, err := controller.resolve("")
				if err != nil {
					t.Fatal(err)
				}
				return id
			}
			id := start("first")
			waitFlowTest(t, session)
			check("flow", "", "FlowStatus", "{}", id)
			short := session.BackgroundFlowShortID(id)
			check("flow", short, "FlowStatus", fmt.Sprintf(`{"run":%q}`, short), "What should the fixture do?")
			check("flow:step", id+" seed", "FlowStep", fmt.Sprintf(`{"run":%q,"key":"seed"}`, id), "[truncated]")
			check("flow:answer", "direct user answer", "FlowControl", `{"action":"answer"}`, "queued")
			waitFlowTest(t, session)
			check("flow:step", id+" tail", "FlowStep", fmt.Sprintf(`{"run":%q,"key":"tail"}`, id), "temporary tail failure")
			check("flow:resume", "", "FlowControl", `{"action":"resume"}`, "queued")
			waitFlowTest(t, session)
			check("flow:step", id+" tail", "FlowStep", fmt.Sprintf(`{"run":%q,"key":"tail"}`, id), "direct user answer")
			check("flow:retry", id+" seed", "FlowControl", fmt.Sprintf(`{"action":"retry","run":%q,"key":"seed"}`, id), "queued")
			waitFlowTest(t, session)
			if fixture.seed.Load() != 2 || fixture.tail.Load() != 2 {
				t.Fatalf("retry calls: seed %d, tail %d", fixture.seed.Load(), fixture.tail.Load())
			}
			check("flow:restart", "", "FlowControl", `{"action":"restart"}`, "queued")
			waitFlowTest(t, session)
			newID, err := controller.resolve("")
			if err != nil || newID == id || fixture.seed.Load() != 3 {
				t.Fatalf("restart id = %s, error = %v, seed calls = %d", newID, err, fixture.seed.Load())
			}
			check("flow", id, "FlowStatus", fmt.Sprintf(`{"run":%q}`, id), "fixture · done")
			blocked := start("block")
			select {
			case <-fixture.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("flow did not enter the blocking step")
			}
			check("flow:cancel", "", "FlowControl", `{"action":"cancel"}`, "Cancelling")
			waitFlowTest(t, session)
			check("flow", blocked, "FlowStatus", fmt.Sprintf(`{"run":%q}`, blocked), "fixture · cancelled")
		})
	}
}

func TestFlowToolsRejectModelAnswersAutoApprovalAndForbiddenStarts(t *testing.T) {
	fixture := &flowFixture{}
	forbidden := fixture.definition()
	forbidden.Name, forbidden.AllowModelStart = "private", false
	session := testFlowSession(t, fixture.definition(), forbidden)
	ctx := t.Context()
	for _, prompt := range []string{
		"What is today's date?",
		"Map the authentication flow",
		"Diagram the authentication flow and the available endpoints",
		"Read the test fixture and research how it works",
		"Debug the research flow",
		"what did we do last time",
		"now fix the token check",
	} {
		if _, err := session.Call(ctx, prompt); err != nil {
			t.Fatal(err)
		}
	}
	for _, message := range session.GetContextMessages() {
		if strings.Contains(message.Content, "<caretz-tools") {
			t.Fatalf("unrelated prompt received a tool notice: %s", message.Content)
		}
	}
	if _, err := session.Call(ctx, "What flows are available?"); err != nil {
		t.Fatal(err)
	}
	foundNotice := false
	for _, message := range session.GetContextMessages() {
		if strings.Contains(message.Content, `<caretz-tools names="FlowStart,FlowStatus,FlowStep,FlowControl">`) &&
			strings.Contains(message.Content, "research (") && strings.Contains(message.Content, "fixture (") {
			foundNotice = true
		}
	}
	if !foundNotice {
		t.Fatal("model did not receive the deferred flow notice with registered flows")
	}
	for _, def := range session.ToolRegistry().ToolDefinitions() {
		for _, name := range flowToolNames {
			if def.Name == name {
				t.Fatalf("%s was advertised as a direct tool", name)
			}
		}
	}
	for _, bad := range []struct{ tool, args, want string }{
		{"FlowStart", `{"flow":"private","input":"test"}`, "cannot start"},
		{"FlowStart", `{"flow":"fixture","input":"test","yes":true}`, "unknown field"},
		{"FlowControl", `{"action":"answer","text":"go"}`, "unknown field"},
	} {
		if _, err := flowTool(ctx, session, bad.tool, bad.args); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Fatalf("%s = %v, want %q", bad.args, err, bad.want)
		}
	}
	if _, err := flowTool(ctx, session, "FlowStart", `{"flow":"fixture","input":"test"}`); err != nil {
		t.Fatal(err)
	}
	waitFlowTest(t, session)
	for _, action := range []string{"answer", "resume"} {
		if _, err := flowTool(ctx, session, "FlowControl", fmt.Sprintf(`{"action":%q}`, action)); err == nil ||
			!strings.Contains(err.Error(), "no user question handler") || !strings.Contains(err.Error(), "/flow:answer") {
			t.Fatalf("%s without a picker = %v", action, err)
		}
	}
	controller, err := sessionFlowController(session)
	if err != nil {
		t.Fatal(err)
	}
	state, err := controller.state("")
	if err != nil || state.Status != eventing.FlowWaiting || state.AutoApprove || state.Pending == nil {
		t.Fatalf("state = %+v, %v", state, err)
	}
	child, err := session.NewChildSession("flow-test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Close() }()
	if err := child.InstallIntegration(NewFlowIntegration(fixture.definition())); err != nil {
		t.Fatal(err)
	}
	for _, name := range flowToolNames {
		if child.ToolRegistry().IsToolEnabled(name) {
			t.Fatalf("child can use %s", name)
		}
	}
	if _, err := flowTool(ctx, child, "FlowStatus", "{}"); err == nil {
		t.Fatal("child dispatched a flow tool")
	}
}

func approveFlowTool(t *testing.T, session *agent.AgentSession, name, args, preview string, approve bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(agent.WithPermissionPrompts(t.Context()), 5*time.Second)
	defer cancel()
	sub, err := session.SubscribeAuditEvents(eventing.PermissionRequested)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	done := make(chan error, 1)
	go func() {
		_, err := flowTool(ctx, session, name, args)
		done <- err
	}()
	select {
	case event := <-sub.Events():
		request, err := eventing.DecodePermissionRequest(event)
		if err != nil || request.Capability != "flow_control" || !request.NoSessionGrant ||
			request.Preview != preview || request.Command == "" {
			t.Fatalf("confirmation = %+v, %v", request, err)
		}
		decision := eventing.PermissionDecisionDeny
		if approve {
			decision = eventing.PermissionDecisionAllow
		}
		if err := session.ResolvePermission(eventing.PermissionResolution{RequestID: request.RequestID, Decision: decision}); err != nil {
			t.Fatal(err)
		}
	case err := <-done:
		t.Fatalf("tool finished before user confirmation: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case err := <-done:
		if approve && err != nil || !approve && (err == nil || !strings.Contains(err.Error(), "declined")) {
			t.Fatalf("tool approve=%t = %v", approve, err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestFlowToolsConfirmFileEditsAndResumeAfterCancel(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{})
	def := flow.Definition{Name: "editing", EditsFiles: true, AllowModelStart: true, Run: func(_ context.Context, s *flow.Steps, input json.RawMessage) (any, error) {
		return flow.Do(s, "edit", input, func(ctx context.Context, input json.RawMessage) (string, error) {
			if calls.Add(1) == 1 {
				close(entered)
				<-ctx.Done()
				return "", ctx.Err()
			}
			return string(input), nil
		})
	}}
	session := testFlowSession(t, def)
	start := `{"flow":"editing","input":"original"}`
	approveFlowTool(t, session, "FlowStart", start, `"original"`, false)
	if calls.Load() != 0 {
		t.Fatal("declined start executed the flow")
	}
	approveFlowTool(t, session, "FlowStart", start, `"original"`, true)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("approved flow did not run")
	}
	controller, err := sessionFlowController(session)
	if err != nil {
		t.Fatal(err)
	}
	id, err := controller.resolve("")
	if err != nil {
		t.Fatal(err)
	}
	if err := session.CancelBackgroundFlow(id, false); err != nil {
		t.Fatal(err)
	}
	waitFlowTest(t, session)
	ctx := tools.WithPermissionRequester(t.Context(), func(context.Context, llm.ToolCall, *tools.PermissionError) (bool, error) {
		t.Error("invalid retry key reached user confirmation")
		return false, nil
	})
	if _, err := flowTool(ctx, session, "FlowControl", `{"action":"retry","key":"unknown\nstep"}`); err == nil ||
		!strings.Contains(err.Error(), `has no step "unknown\nstep"`) {
		t.Fatalf("invalid retry key got %v", err)
	}
	approveFlowTool(t, session, "FlowControl", `{"action":"resume"}`, "", false)
	if calls.Load() != 1 {
		t.Fatal("declined resume executed the flow")
	}
	approveFlowTool(t, session, "FlowControl", `{"action":"resume"}`, "", true)
	waitFlowTest(t, session)
	approveFlowTool(t, session, "FlowControl", `{"action":"retry","key":"edit"}`, "", true)
	waitFlowTest(t, session)
	approveFlowTool(t, session, "FlowControl", `{"action":"restart"}`, `"original"`, true)
	waitFlowTest(t, session)
	if calls.Load() != 4 {
		t.Fatalf("flow executed %d times, want four approved executions", calls.Load())
	}
	session.ToolRegistry().SetPlanMode(true)
	if _, err := flowTool(t.Context(), session, "FlowStart", start); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("model start in plan mode = %v", err)
	}
}
