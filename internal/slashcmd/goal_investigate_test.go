package slashcmd

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/makkalot/caretz/internal/goal"
	"github.com/makkalot/caretz/internal/sandbox"
	"github.com/makkalot/caretz/lib/llm"
)

const goalMarkerInvestigator = "You are an investigator for the planner"

// investigateProvider plays a planner that asks one question, and an
// investigator that answers it after running one command.
type investigateProvider struct {
	mu                              sync.Mutex
	plannerTools, investigatorTools string
	plannerSaw, investigatorPrompt  string
}

func (p *investigateProvider) Chat(_ string, messages []llm.Message, defs []llm.ToolDefinition, _ func(string)) (llm.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	last := messages[len(messages)-1]
	call := func(name, args string) llm.Response {
		calls := []llm.ToolCall{{ID: "call-" + name, Name: name, Arguments: args}}
		return llm.Response{ToolCalls: calls, Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: calls}}
	}
	for _, message := range messages {
		if strings.Contains(message.Content, goalMarkerInvestigator) {
			p.investigatorTools, p.investigatorPrompt = toolNames(defs), message.Content
			if last.Role != llm.RoleTool {
				return call("Bash", `{"command":"python3 --version"}`), nil
			}
			return goalMockAnswer(mustJSON(map[string]any{
				"answer": "The tests run on " + strings.TrimSpace(last.Content) + ".", "confidence": "high",
				"facts": []map[string]string{{"claim": "Makefile calls python3", "source": "Makefile:3"}},
				"ran":   []map[string]any{{"command": "python3 --version", "exit": 0, "excerpt": strings.TrimSpace(last.Content)}},
			})), nil
		}
	}
	if strings.Contains(messages[len(messages)-1].Content, goalMarkerPlanner) || last.Role == llm.RoleTool {
		p.plannerTools = toolNames(defs)
		if last.Role == llm.RoleTool {
			p.plannerSaw = last.Content
			return goalMockAnswer(defaultGoalPlan(1)), nil
		}
		return call(goalInvestigateTool, `{"question":"Which python do the tests run on?"}`), nil
	}
	return llm.Response{}, nil
}

func (p *investigateProvider) GetModel() string   { return "mock" }
func (p *investigateProvider) GetBaseURL() string { return "mock" }

// The planner has no shell. It asks an investigator, which may run
// commands in the workers' sandbox but has no file editing tools, and plans
// from the answer. The
// answer stays in the goal for later planning steps.
func TestGoalPlannerInvestigatesInsteadOfRunningCommands(t *testing.T) {
	provider := &investigateProvider{}
	session := newGoalTestSession(t, t.TempDir(), t.TempDir(), provider)
	defer closeGoalTestSession(t, session)
	var mu sync.Mutex
	readOnly := map[string]bool{}
	session.ToolRegistry().RunSandboxedOptions = func(_ context.Context, _, command string, opts sandbox.RunOptions) (string, string, error) {
		mu.Lock()
		readOnly[command] = opts.ReadOnly
		mu.Unlock()
		if command == "python3 --version" {
			return "Python 3.13.1\n", "", nil
		}
		return defaultGoalRunner(command)
	}
	result := runGoalCommand(t, session, GoalCommand{}, "fix the python version")
	if result.ExitCode != 3 {
		t.Fatalf("goal = %+v", result)
	}
	planner, investigator := ","+provider.plannerTools+",", ","+provider.investigatorTools+","
	for _, name := range []string{"Bash", "Write", "Edit", "TryCheck"} {
		if strings.Contains(planner, ","+name+",") {
			t.Fatalf("planner has %s: %s", name, planner)
		}
	}
	if !strings.Contains(planner, ",Investigate,") {
		t.Fatalf("planner lacks Investigate: %s", planner)
	}
	for _, name := range []string{"Bash", "Read", "Git"} {
		if !strings.Contains(investigator, ","+name+",") {
			t.Fatalf("investigator lacks %s: %s", name, investigator)
		}
	}
	for _, name := range []string{"Write", "Edit", "Investigate", "CallSubagent"} {
		if strings.Contains(investigator, ","+name+",") {
			t.Fatalf("investigator has %s: %s", name, investigator)
		}
	}
	// Investigators run in the workers' sandbox, so test suites that write
	// fixtures behave as they do for grading.
	if ro, ran := readOnly["python3 --version"]; !ran || ro {
		t.Fatalf("investigator command ran=%v read-only=%v", ran, ro)
	}
	if !strings.Contains(provider.investigatorPrompt, "Which python do the tests run on?") {
		t.Fatalf("investigator prompt = %q", provider.investigatorPrompt)
	}
	if !strings.Contains(provider.plannerSaw, "The tests run on Python 3.13.1.") || !strings.Contains(provider.plannerSaw, "Makefile:3") {
		t.Fatalf("planner saw %q", provider.plannerSaw)
	}
	entries := mustLoadGoal(t, session).Entries(goal.EntryInvestigation, 0)
	if len(entries) != 1 || !strings.Contains(entries[0], "Which python do the tests run on?") || !strings.Contains(entries[0], "Python 3.13.1") {
		t.Fatalf("investigations = %q", entries)
	}
}

func TestGoalChildModelNamesTheModel(t *testing.T) {
	session := newGoalTestSession(t, t.TempDir(), t.TempDir(), &goalMockProvider{})
	defer closeGoalTestSession(t, session)
	ctx := context.Background()
	if got := goalChildModel(ctx, session, goal.RoleModel{}); got != "mock (session model)" {
		t.Fatalf("session model = %q", got)
	}
	if got := goalChildModel(ctx, session, goal.RoleModel{Model: "local/mock", Reasoning: "high"}); got != "mock, reasoning high" {
		t.Fatalf("chosen model = %q", got)
	}
	if got := goalChildModel(ctx, session, goal.RoleModel{Model: "fast"}); got != "fast → mock" {
		t.Fatalf("aliased model = %q", got)
	}
}
