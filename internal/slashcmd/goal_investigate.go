package slashcmd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/goal"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/llm"
)

const goalInvestigateTool = "Investigate"

// goalInvestigatorTools are what an investigator may use. It has no file
// editing tools, but its Bash can write the workspace, so that test suites
// writing fixtures, databases or caches run as they do for workers and
// grading. Only its prompt keeps it from changing the project, and frozen
// evidence stays read-only. Not ideal: a throwaway copy of the workspace
// would make the guarantee real.
var goalInvestigatorTools = []string{"Read", "Grep", "Find", "Ls", "LocalImage", "WebFetch", "WebSearch", "Bash", tools.GitToolName}

// goalInvestigations gives the planner investigators: children on the
// worker's model that answer one question each, so the planner learns what
// it needs without exploring or debugging itself. It keeps what they
// answered and spent for the plan event.
type goalInvestigations struct {
	session *agent.AgentSession
	state   goal.State

	mu     sync.Mutex
	asked  []goal.Investigation
	tokens int64
}

func newGoalInvestigations(session *agent.AgentSession, state goal.State) *goalInvestigations {
	return &goalInvestigations{session: session, state: state}
}

// result returns what the investigators answered and spent so far.
func (g *goalInvestigations) result() ([]goal.Investigation, int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]goal.Investigation(nil), g.asked...), g.tokens
}

func (g *goalInvestigations) tool() tools.Tool {
	return tools.Tool{Definition: llm.ToolDefinition{
		Name: goalInvestigateTool,
		Description: "Ask an investigator one specific question about the workspace, its environment or the material the goal links to, " +
			"such as which interpreter the tests use, why a command fails today, or what a linked issue asks for. " +
			"It reads files, runs commands (test suites included) in the same sandbox workers and grading use, and fetches pages, then reports what it found with its sources and the commands it ran. " +
			"It must not change the project, so ask it to explain, not to fix. Ask several questions in parallel when they are independent.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"question": map[string]any{"type": "string", "description": "One specific question, with what you already know that narrows it."},
			},
			"required":             []string{"question"},
			"additionalProperties": false,
		},
	}, Handler: g.investigate}
}

// goalInvestigationReport is what an investigator returns.
type goalInvestigationReport struct {
	Answer     string `json:"answer"`
	Confidence string `json:"confidence"`
	Facts      []struct {
		Claim  string `json:"claim"`
		Source string `json:"source"`
	} `json:"facts"`
	Ran []struct {
		Command string `json:"command"`
		Exit    int    `json:"exit"`
		Excerpt string `json:"excerpt"`
	} `json:"ran"`
}

func (r *goalInvestigationReport) ValidateStructured() error {
	if strings.TrimSpace(r.Answer) == "" {
		return fmt.Errorf("answer is required")
	}
	switch r.Confidence {
	case "high", "medium", "low":
		return nil
	}
	return fmt.Errorf(`confidence must be "high", "medium" or "low"`)
}

// text renders the report for the planner.
func (r goalInvestigationReport) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\nConfidence: %s", strings.TrimSpace(r.Answer), r.Confidence)
	if len(r.Facts) > 0 {
		b.WriteString("\nFacts:")
		for _, fact := range r.Facts {
			fmt.Fprintf(&b, "\n- %s (%s)", strings.TrimSpace(fact.Claim), defaultString(strings.TrimSpace(fact.Source), "no source"))
		}
	}
	if len(r.Ran) > 0 {
		b.WriteString("\nCommands run:")
		for _, run := range r.Ran {
			fmt.Fprintf(&b, "\n- `%s` exit %d", strings.TrimSpace(run.Command), run.Exit)
			if excerpt := strings.TrimSpace(run.Excerpt); excerpt != "" {
				fmt.Fprintf(&b, ": %s", goal.Compact(excerpt, 400))
			}
		}
	}
	return b.String()
}

func (g *goalInvestigations) investigate(ctx context.Context, call llm.ToolCall) (string, error) {
	var input struct {
		Question string `json:"question"`
	}
	if err := json.Unmarshal([]byte(call.Arguments), &input); err != nil {
		return "", err
	}
	question := strings.TrimSpace(input.Question)
	if question == "" {
		return "", fmt.Errorf("question is required")
	}
	registry := goalRegistry(g.session)
	childTools := goalChildTools{registry: registry.WithProtectedPaths(g.state.ProtectedFiles()...).WithoutBackgroundJobs().WithOnlyTools(goalInvestigatorTools...).WithTool(registry.GitTool())}
	role := g.state.Models.Worker
	var report goalInvestigationReport
	stats, err := callGoalJSON(ctx, g.session, "investigator", "Investigate: "+goal.Preview(question, 100), goalInvestigatorPrompt(g.state, g.session.WorkspaceDir(), question), childTools, role, &report)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tokens += goal.BillableTokens(stats)
	if err != nil {
		return "", err
	}
	answer := report.text()
	g.asked = append(g.asked, goal.Investigation{Question: question, Answer: answer, Model: role.Label()})
	return answer, nil
}

func goalInvestigatorPrompt(state goal.State, workspace, question string) string {
	return fmt.Sprintf(`You are an investigator for the planner of a goal harness. Answer the planner's question below with facts you checked yourself.
- Read files, grep and use Git first; run commands only when reading cannot answer, and fetch linked pages when the question is about them.
- You may run anything that answers the question, test suites and builds included, in the same sandbox the workers and the grading use: what fails for you fails for them. Files the tests and tools write as they run (fixtures, databases, caches, build output) are fine.
- Never change the project yourself: do not edit, create, delete, move or reinstall project files, dependencies or environments (no fixes, no git commits, checkouts or stashes, no package installs into the project). Put scratch files in $TMPDIR. If answering needs such a change, say so instead of making it.
- A write the sandbox refuses is a fact to report, with the path; never try to work around it.
- Explain, do not fix. Report what you saw, with the file, line, URL or command that shows it. Say what you could not find out instead of guessing.
Return JSON only: {"answer":"direct answer in a few sentences","confidence":"high|medium|low","facts":[{"claim":"...","source":"file:line, URL or command"}],"ran":[{"command":"...","exit":0,"excerpt":"the few output lines that matter"}]}.
Workspace: %s
Goal (context only): %s
Question: %s`, workspace, state.Goal, question)
}
