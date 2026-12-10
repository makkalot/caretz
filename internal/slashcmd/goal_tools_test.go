package slashcmd

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/goal"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
)

// pauseOnBlockedWorker starts a goal whose first worker needs a decision,
// with the goal tools installed as a TUI or ACP session has them.
func pauseOnBlockedWorker(t *testing.T) (*agent.AgentSession, *goalMockProvider) {
	t.Helper()
	provider := &goalMockProvider{worker: func(call int, prompt string) string {
		if call == 1 {
			return goalHandoff(prompt, "blocked", "Which rows should be exported?")
		}
		return goalHandoff(prompt, "ok", "exported filtered rows")
	}}
	session := newGoalTestSession(t, t.TempDir(), t.TempDir(), provider)
	if err := session.InstallIntegration(NewGoalIntegration()); err != nil {
		t.Fatal(err)
	}
	if result := runGoalCommand(t, session, GoalCommand{}, "--yes export rows"); result.ExitCode != 4 {
		t.Fatalf("pause = %+v", result)
	}
	return session, provider
}

func goalToolCall(name string, args any) llm.ToolCall {
	data, _ := json.Marshal(args)
	return llm.ToolCall{ID: "call-1", Name: name, Arguments: string(data)}
}

func waitForGoalPermission(t *testing.T, session *agent.AgentSession) eventing.PermissionRequest {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if pending := session.PendingPermissions(); len(pending) == 1 {
			return pending[0]
		}
	}
	t.Fatal("goal change was not put to the user")
	return eventing.PermissionRequest{}
}

func TestPlainTextWhileGoalPausedIsChatNotAnAnswer(t *testing.T) {
	session, provider := pauseOnBlockedWorker(t)
	defer closeGoalTestSession(t, session)
	registry := NewRegistry()
	if err := registry.Register(GoalAnswerCommand{}); err != nil {
		t.Fatal(err)
	}
	if _, handled, err := registry.Execute(context.Background(), session, "why did it stop?"); handled || err != nil {
		t.Fatalf("plain text was taken as a goal answer: handled %v, err %v", handled, err)
	}
	if state := mustLoadGoal(t, session); state.Stage != goal.AwaitingInput || provider.workerCalls != 1 {
		t.Fatalf("goal moved on plain text: %s, worker calls %d", state.Stage, provider.workerCalls)
	}
}

func TestGoalAmendAnswerNeedsApprovalAndWaitsForResume(t *testing.T) {
	session, provider := pauseOnBlockedWorker(t)
	defer closeGoalTestSession(t, session)
	ctx := agent.WithPermissionPrompts(context.Background())
	amend := goalToolCall("GoalAmend", map[string]string{"action": "answer", "text": "filtered rows", "reason": "the issue says filtered"})
	g := goalIntegration{session: session}

	status, err := g.status(ctx, goalToolCall("GoalStatus", map[string]string{}))
	if err != nil || !strings.Contains(status, "Which rows should be exported?") || !strings.Contains(status, "/goal:why") {
		t.Fatalf("GoalStatus = %q, %v", status, err)
	}
	// The user can tell whom they answer: the blocked task's worker.
	for _, want := range []string{"Asked by: the worker of task T1 (", "Your answer goes to: the worker of task T1, which reruns the task with it"} {
		if !strings.Contains(status, want) {
			t.Fatalf("GoalStatus lacks %q:\n%s", want, status)
		}
	}

	for _, decision := range []string{eventing.PermissionDecisionDeny, eventing.PermissionDecisionAllow} {
		result := make(chan string, 1)
		go func() {
			out, err := g.amend(ctx, amend)
			if err != nil {
				out = "error: " + err.Error()
			}
			result <- out
		}()
		request := waitForGoalPermission(t, session)
		if request.Capability != GoalAmendCapability || request.Preview != "filtered rows" || !request.NoSessionGrant || !strings.Contains(request.Command, "/goal:resume") || !strings.Contains(request.Command, "for the worker of task T1") {
			t.Fatalf("permission request = %+v", request)
		}
		if err := session.ResolvePermission(eventing.PermissionResolution{RequestID: request.RequestID, Decision: decision}); err != nil {
			t.Fatal(err)
		}
		out := <-result
		state := mustLoadGoal(t, session)
		switch decision {
		case eventing.PermissionDecisionDeny:
			if !strings.Contains(out, "declined") || state.Stage != goal.AwaitingInput {
				t.Fatalf("denied amend = %q, stage %s", out, state.Stage)
			}
		default:
			if !strings.Contains(out, "/goal:resume") || state.Stage != goal.Working || state.Answer != "filtered rows" || provider.workerCalls != 1 {
				t.Fatalf("approved amend = %q, stage %s, answer %q, worker calls %d", out, state.Stage, state.Answer, provider.workerCalls)
			}
		}
	}

	result := runGoalCommand(t, session, GoalResumeCommand{}, "")
	if !strings.Contains(result.Message, "Goal complete") || !strings.Contains(provider.workerPrompts[1], "User answer: filtered rows") {
		t.Fatalf("resume = %+v", result)
	}
}

// The model calls GoalAmend inside its own turn, which holds the session.
// Recording the answer must not wait for the session the turn already
// holds: it once hung there, and Esc could not end the turn.
func TestGoalAmendInsideAModelTurnFinishesTheTurn(t *testing.T) {
	session, provider := pauseOnBlockedWorker(t)
	defer closeGoalTestSession(t, session)
	provider.chat = func(messages []llm.Message) (llm.Response, bool) {
		last := messages[len(messages)-1]
		switch {
		case last.Role == llm.RoleTool:
			return goalMockAnswer("Recorded; run /goal:resume."), true
		case strings.Contains(last.Content, "answer the goal"):
			call := goalToolCall("GoalAmend", map[string]string{"action": "answer", "text": "filtered rows", "reason": "the user said so"})
			return llm.Response{ToolCalls: []llm.ToolCall{call}, Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{call}}}, true
		}
		return llm.Response{}, false
	}

	var mu sync.Mutex
	var shown []string
	ctx := WithProgress(context.Background(), func(message string) {
		mu.Lock()
		defer mu.Unlock()
		shown = append(shown, message)
	})
	done := make(chan error, 1)
	go func() {
		_, err := session.CallUntilStopWithPermissions(ctx, "answer the goal: filtered rows", nil)
		done <- err
	}()
	request := waitForGoalPermission(t, session)
	if err := session.ResolvePermission(eventing.PermissionResolution{RequestID: request.RequestID, Decision: eventing.PermissionDecisionAllow}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the turn hung after GoalAmend recorded the answer")
	}
	if state := mustLoadGoal(t, session); state.Answer != "filtered rows" {
		t.Fatalf("answer %q, stage %s", state.Answer, state.Stage)
	}
	// The user sees the next step without relying on the model's reply.
	mu.Lock()
	lines := strings.Join(shown, "\n")
	mu.Unlock()
	if !strings.Contains(lines, "your answer is recorded; run /goal:resume") {
		t.Fatalf("progress lacks the next step:\n%s", lines)
	}
	// The task panel catches up on the next step outside the turn.
	if result := runGoalCommand(t, session, GoalResumeCommand{}, ""); !strings.Contains(result.Message, "Goal complete") {
		t.Fatalf("resume = %+v", result)
	}
}

func TestGoalAmendRefusesPausesOnlyTheUserMayResolve(t *testing.T) {
	for name, state := range map[string]goal.State{
		"changed evidence": {Stage: goal.AwaitingInput, TamperedEvidence: []string{"E1 a_test.go (modified)"}},
		"sandbox refusal":  {Stage: goal.AwaitingInput, Blocked: []goal.Failure{{Source: "T9", Status: goal.CheckEnvBlocked}}},
	} {
		if err := goalAmendAllowed(state); err == nil || !strings.Contains(err.Error(), "only the user") {
			t.Errorf("%s: amend allowed: %v", name, err)
		}
	}
	if err := goalAmendAllowed(goal.State{Stage: goal.AwaitingInput}); err != nil {
		t.Fatalf("ordinary question refused: %v", err)
	}
}

// The model cannot move a goal on; its tools name the command the user must
// run, so it does not send them to /goal:resume for a stopped goal.
func TestGoalToolsNameTheUsersNextCommand(t *testing.T) {
	session, _ := pauseOnBlockedWorker(t)
	defer closeGoalTestSession(t, session)
	runGoalCommand(t, session, GoalStopCommand{}, "")
	g := goalIntegration{session: session}
	ctx := agent.WithPermissionPrompts(context.Background())
	status, err := g.status(ctx, goalToolCall("GoalStatus", map[string]string{}))
	if err != nil || !strings.Contains(status, "The user's next command: /goal:retry") {
		t.Fatalf("GoalStatus = %q, %v", status, err)
	}
	_, err = g.amend(ctx, goalToolCall("GoalAmend", map[string]string{"action": "answer", "text": "x", "reason": "y"}))
	if err == nil || !strings.Contains(err.Error(), "/goal:retry") || !strings.Contains(err.Error(), "/goal:resume does not apply") {
		t.Fatalf("amend on a stopped goal = %v", err)
	}
	if got := goalNextCommand(goal.State{Stage: goal.Interrupted}); !strings.HasPrefix(got, "/goal:resume") {
		t.Fatalf("interrupted next = %q", got)
	}
}

// The user approves the exact text, so a wall of text is sent back to the
// model to reshape before anyone is asked; a long change in short bullets
// is fine.
func TestGoalAmendRefusesTextTooLongToApprove(t *testing.T) {
	session, _ := pauseOnBlockedWorker(t)
	defer closeGoalTestSession(t, session)
	ctx := agent.WithPermissionPrompts(context.Background())
	paragraph := strings.Repeat("because ", goalAmendMaxLine/8+1)
	_, err := goalIntegration{session: session}.amend(ctx, goalToolCall("GoalAmend", map[string]string{"action": "answer", "text": "Approve B.\n" + paragraph, "reason": "y"}))
	if err == nil || !strings.Contains(err.Error(), "line 2 is") || len(session.PendingPermissions()) != 0 {
		t.Fatalf("one-paragraph amend = %v, pending %d", err, len(session.PendingPermissions()))
	}
	bullets := "Replace E5 with a check that skips live Google tests.\n" + strings.Repeat("- keep the exit-3 and empty-stdout pins for missing tokens\n", 20)
	if err := goalAmendReadable(bullets); err != nil || len(bullets) <= 800 {
		t.Fatalf("a long change in bullets (%d chars) was refused: %v", len(bullets), err)
	}
	if err := goalAmendReadable(strings.Repeat("- x\n", goalAmendMaxText/4+1)); err == nil {
		t.Fatal("text over the total limit was accepted")
	}
}

func TestGoalAmendWithoutAnyoneToApproveChangesNothing(t *testing.T) {
	session, _ := pauseOnBlockedWorker(t)
	defer closeGoalTestSession(t, session)
	_, err := goalIntegration{session: session}.amend(context.Background(), goalToolCall("GoalAmend", map[string]string{"action": "answer", "text": "x", "reason": "y"}))
	if err == nil || !strings.Contains(err.Error(), "no one can approve") || mustLoadGoal(t, session).Stage != goal.AwaitingInput {
		t.Fatalf("unattended amend = %v", err)
	}
}

func TestGoalToolsStayOutOfGoalRoles(t *testing.T) {
	session, provider := pauseOnBlockedWorker(t)
	defer closeGoalTestSession(t, session)
	if names := toolNames(session.ToolRegistry().ToolDefinitions()); !strings.Contains(names, "SessionTool") {
		t.Fatalf("session lacks the goal tools' dispatcher: %s", names)
	}
	if len(provider.toolSets["worker"]) == 0 || len(provider.toolSets["planner"]) == 0 {
		t.Fatalf("roles' tools were not captured: %v", provider.toolSets)
	}
	for role, defs := range provider.toolSets {
		if names := toolNames(defs); strings.Contains(names, "Goal") || strings.Contains(names, "SessionTool") {
			t.Errorf("%s sees goal tools: %s", role, names)
		}
	}
}

// The goal tools cost nothing until the session has a goal: requests carry
// one fixed dispatcher, so the tool list, and with it the provider's prompt
// cache, never changes. The model learns about the tools from a notice on
// its next message, once.
func TestGoalToolsAreAnnouncedInTheConversationOnceAGoalExists(t *testing.T) {
	provider := &goalMockProvider{worker: func(call int, prompt string) string {
		return goalHandoff(prompt, "blocked", "Which rows should be exported?")
	}}
	session := newGoalTestSession(t, t.TempDir(), t.TempDir(), provider)
	defer closeGoalTestSession(t, session)
	if err := session.InstallIntegration(NewGoalIntegration()); err != nil {
		t.Fatal(err)
	}
	chat := func() string {
		t.Helper()
		if _, err := session.Call(context.Background(), "What did /goal finish?"); err != nil {
			t.Fatal(err)
		}
		return provider.followUpMessages[len(provider.followUpMessages)-1].Content
	}

	if before := chat(); strings.Contains(before, "GoalStatus") {
		t.Fatalf("goal tools announced before any goal: %q", before)
	}
	if result := runGoalCommand(t, session, GoalCommand{}, "--yes export rows"); result.ExitCode != 4 {
		t.Fatalf("pause = %+v", result)
	}
	announced := chat()
	for _, want := range []string{`<caretz-tools names="GoalStatus,GoalReport,GoalRunCheck,GoalAmend">`, "SessionTool", `"target"`} {
		if !strings.Contains(announced, want) {
			t.Fatalf("notice lacks %q: %q", want, announced)
		}
	}
	if again := chat(); strings.Contains(again, "<caretz-tools") {
		t.Fatalf("goal tools announced twice: %q", again)
	}
	for i, names := range provider.followUpTools {
		if names != provider.followUpTools[0] || strings.Contains(names, "Goal") {
			t.Fatalf("request %d changed the tool list: %s, first %s", i, names, provider.followUpTools[0])
		}
	}

	call := goalToolCall(tools.SessionToolName, map[string]any{"name": "GoalStatus", "arguments": map[string]any{}})
	if message, err := session.ToolRegistry().HandleToolCallContext(context.Background(), call); err != nil || !strings.Contains(message.Content, "Which rows should be exported?") {
		t.Fatalf("SessionTool GoalStatus = %q, %v", message.Content, err)
	}
	call = goalToolCall(tools.SessionToolName, map[string]any{"name": "Bash", "arguments": map[string]any{"command": "true"}})
	if _, err := session.ToolRegistry().HandleToolCallContext(context.Background(), call); err == nil || !strings.Contains(err.Error(), "GoalStatus") {
		t.Fatalf("SessionTool ran a tool that is not deferred: %v", err)
	}
}

func TestGoalRunCheckRerunsWithoutChangingTheGoal(t *testing.T) {
	session, _ := pauseOnBlockedWorker(t)
	defer closeGoalTestSession(t, session)
	before := mustLoadGoal(t, session)
	setGoalRunner(session, func(string) (string, string, error) { return "all rows match", "", nil })
	out, err := goalIntegration{session: session}.runCheck(context.Background(), goalToolCall("GoalRunCheck", map[string]string{"target": "T1"}))
	if err != nil || !strings.Contains(out, "T1") || !strings.Contains(out, "passed") || !strings.Contains(out, "all rows match") {
		t.Fatalf("GoalRunCheck = %q, %v", out, err)
	}
	if after := mustLoadGoal(t, session); after.Revision != before.Revision {
		t.Fatalf("rerunning a check changed the goal: revision %d -> %d", before.Revision, after.Revision)
	}
	if _, err := (goalIntegration{session: session}).runCheck(context.Background(), goalToolCall("GoalRunCheck", map[string]string{"target": "T42"})); err == nil {
		t.Fatal("unknown target accepted")
	}
}
