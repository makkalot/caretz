package slashcmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/makkalot/caretz/internal/goal"
	"github.com/makkalot/caretz/internal/sandbox"
	"github.com/makkalot/caretz/internal/tools"
)

// trialRegistry runs checks with run and records the commands and timeouts.
func trialRegistry(t *testing.T, run func(command string) (string, error)) (registry *tools.Registry, commands *[]string, timeouts *[]int) {
	t.Helper()
	commands, timeouts = &[]string{}, &[]int{}
	registry = &tools.Registry{WorkspaceDir: t.TempDir(), RunSandboxedOptions: func(_ context.Context, _, command string, opts sandbox.RunOptions) (string, string, error) {
		*commands = append(*commands, command)
		*timeouts = append(*timeouts, opts.TimeoutSeconds)
		output, err := run(command)
		return output, "", err
	}}
	return registry, commands, timeouts
}

func evidencePlan(expect, shell string) goal.Proposal {
	return goal.Proposal{Evidence: []goal.EvidenceItem{{ID: "E1", Check: goal.Check{Shell: shell}, Status: "valid", Expect: expect}}}
}

// A check of new behavior with a typo fails before the work just as a good
// one does. The planner has to see its output and gets to fix it, before the
// user is asked to approve anything.
func TestGoalPlannerFixesBrokenEvidenceBeforeApproval(t *testing.T) {
	plan := func(script string) string {
		return fmt.Sprintf(`{"plan_summary":"Add the export.","goal_criteria":["exports"],"evidence":[{"id":"E1","check":{"shell":%q},"covers":"export","status":"valid","expect":"fail"}],"ops":[{"op":"add","ref":"task","kind":"work","title":"export","next_action":"implement","validation":["works"],"check":{"shell":"true # task"}}]}`, script)
	}
	provider := &goalMockProvider{plan: func(call int, _ string) string {
		if call == 1 {
			return plan("check-export reprot.csv")
		}
		return plan("check-export report.csv")
	}}
	session := newGoalTestSession(t, t.TempDir(), t.TempDir(), provider)
	defer closeGoalTestSession(t, session)
	setGoalRunner(session, func(command string) (string, string, error) {
		switch command {
		case "check-export reprot.csv":
			return "", "Traceback: no such file reprot.csv", errors.New("exit status 1")
		case "check-export report.csv":
			return "", "report.csv has no totals", errors.New("exit status 1")
		}
		return defaultGoalRunner(command)
	})
	result := runGoalCommand(t, session, GoalCommand{}, "export totals")
	if result.ExitCode != 3 || provider.workerCalls != 0 {
		t.Fatalf("plan = %+v", result)
	}
	// One look at the typo, one at the fixed check, then the same plan again.
	if len(provider.corrections) != 2 || !strings.Contains(provider.corrections[0], "no such file reprot.csv") || !strings.Contains(provider.corrections[1], "report.csv has no totals") {
		t.Fatalf("corrections = %q", provider.corrections)
	}
	if got := mustLoadGoal(t, session).Evidence.Items[0].Check.Shell; got != "check-export report.csv" {
		t.Fatalf("approved evidence = %q", got)
	}
}

// Evidence runs before the user approves the plan, so it must not change
// the workspace. The planner sees a failure once and is not asked again.
func TestEvidenceTrialsRunReadOnlyAndOnce(t *testing.T) {
	var readOnly []bool
	registry := &tools.Registry{WorkspaceDir: t.TempDir(), RunSandboxedOptions: func(_ context.Context, _, _ string, opts sandbox.RunOptions) (string, string, error) {
		readOnly = append(readOnly, opts.ReadOnly)
		return "totals missing", "", errors.New("exit status 1")
	}}
	trials := newGoalTrials(registry)
	plan := evidencePlan(goal.ExpectFail, "verify")
	err := goal.ValidateTrials(context.Background(), trials, goal.State{}, plan, goal.EvidenceProposal)
	if err == nil || !strings.Contains(err.Error(), "totals missing") {
		t.Fatalf("first validation = %v, want the failure shown", err)
	}
	if err := goal.ValidateTrials(context.Background(), trials, goal.State{}, plan, goal.EvidenceProposal); err != nil {
		t.Fatalf("seen failure rejected again: %v", err)
	}
	if len(readOnly) != 1 || !readOnly[0] {
		t.Fatalf("runs read-only = %v, want one read-only run", readOnly)
	}
}

// A check that writes, such as a build into the workspace, fails in the
// read-only trial for no fault of its own. The run before the first task,
// which may write, grades it instead.
func TestEvidenceThatOnlyNeedsWritesIsLeftToTheBaseline(t *testing.T) {
	registry, commands, _ := trialRegistry(t, func(string) (string, error) {
		return "mkdir: bin: Read-only file system", errors.New("exit status 1")
	})
	trials := newGoalTrials(registry)
	if err := goal.ValidateTrials(context.Background(), trials, goal.State{}, evidencePlan(goal.ExpectPass, "make build"), goal.EvidenceProposal); err != nil {
		t.Fatalf("writing evidence rejected: %v", err)
	}
	if len(*commands) != 1 {
		t.Fatalf("commands = %q", *commands)
	}
}

func TestTrialNeededWritesOnlyForWorkspaceWrites(t *testing.T) {
	workspace, root := t.TempDir(), t.TempDir()
	trials := newGoalTrials(&tools.Registry{WorkspaceDir: workspace, WritableRoots: []string{root}})
	failed := goal.CheckOutcome{Status: goal.CheckEnvBlocked}
	denied := func(denials ...sandbox.Denial) tools.VerificationResult {
		return tools.VerificationResult{ExitCode: 1, Denials: denials}
	}
	tests := []struct {
		name    string
		outcome goal.CheckOutcome
		result  tools.VerificationResult
		want    bool
	}{
		{"workspace write", failed, denied(sandbox.Denial{Kind: sandbox.DenialFilesystem, Target: workspace + "/bin/app"}), true},
		{"writable root", failed, denied(sandbox.Denial{Kind: sandbox.DenialFilesystem, Target: root + "/cache"}), true},
		{"outside the workspace", failed, denied(sandbox.Denial{Kind: sandbox.DenialFilesystem, Target: "/etc/hosts"}), false},
		{"read-only mount", failed, denied(sandbox.Denial{Kind: sandbox.DenialOS, Target: "mkdir: bin: Read-only file system"}), true},
		{"other os refusal", failed, denied(sandbox.SudoDenial), false},
		{"network", failed, denied(sandbox.Denial{Kind: sandbox.DenialNetwork, Target: "pypi.org:443"}), false},
		{"mixed", failed, denied(sandbox.Denial{Kind: sandbox.DenialFilesystem, Target: workspace + "/x"}, sandbox.Denial{Kind: sandbox.DenialNetwork, Target: "pypi.org:443"}), false},
		{"passed", goal.CheckOutcome{Status: goal.CheckPassed}, tools.VerificationResult{Stderr: "Read-only file system"}, false},
		{"plain failure", goal.CheckOutcome{Status: goal.CheckFailed}, tools.VerificationResult{ExitCode: 1, Stdout: "FAIL"}, false},
	}
	for _, test := range tests {
		if got := trials.neededWrites(test.outcome, test.result); got != test.want {
			t.Errorf("%s: neededWrites = %v, want %v", test.name, got, test.want)
		}
	}
}

func TestValidateTrialsComparesWithExpectOnlyBeforeTheWork(t *testing.T) {
	started := goal.State{Tasks: []goal.Task{{ID: "T1", Kind: goal.KindWork, Attempts: 1}}}
	approved := goal.State{Evidence: goal.Evidence{Items: evidencePlan(goal.ExpectPass, "bad").Evidence}}
	missing := evidencePlan(goal.ExpectFail, "bad")
	missing.Evidence[0].Status, missing.Evidence[0].Check.WrittenBy = "missing", "tests"
	change := goal.Proposal{EvidenceChange: &goal.EvidenceChange{Evidence: evidencePlan(goal.ExpectPass, "missing-tool").Evidence}}
	tests := []struct {
		name  string
		state goal.State
		plan  goal.Proposal
		mode  goal.EvidenceMode
		want  string
		runs  int
	}{
		{"guard passes", goal.State{}, evidencePlan(goal.ExpectPass, "good"), goal.EvidenceProposal, "", 1},
		{"new behavior already passes", goal.State{}, evidencePlan(goal.ExpectFail, "good"), goal.EvidenceProposal, "already passes before any work", 1},
		{"guard already fails", goal.State{}, evidencePlan(goal.ExpectPass, "bad"), goal.EvidenceProposal, `set expect "fail" if the goal must make it pass`, 1},
		{"passes after work started", started, evidencePlan(goal.ExpectFail, "good"), goal.EvidenceRevision, "", 1},
		{"cannot run after work started", started, evidencePlan(goal.ExpectFail, "missing-tool"), goal.EvidenceRevision, "cannot run as written", 1},
		{"evidence change cannot run", started, change, goal.EvidenceLocked, "cannot run as written", 1},
		{"unchanged evidence", approved, evidencePlan(goal.ExpectPass, "bad"), goal.EvidenceRetry, "", 0},
		{"written by a check task", goal.State{}, missing, goal.EvidenceProposal, "", 0},
		{"only a question", goal.State{}, goal.Proposal{NeedsHuman: true, Evidence: evidencePlan(goal.ExpectPass, "bad").Evidence}, goal.EvidenceProposal, "", 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			registry, commands, _ := trialRegistry(t, func(command string) (string, error) {
				switch command {
				case "good":
					return "ok", nil
				case "missing-tool":
					return "missing-tool: command not found", errors.New("exit status 127")
				}
				return "broken", errors.New("exit status 1")
			})
			trials := newGoalTrials(registry)
			// A contradiction stays rejected however often it is returned.
			for range 2 {
				err := goal.ValidateTrials(context.Background(), trials, test.state, test.plan, test.mode)
				if (err == nil) != (test.want == "") || (err != nil && !strings.Contains(err.Error(), test.want)) {
					t.Fatalf("ValidateTrials() = %v, want %q", err, test.want)
				}
			}
			if len(*commands) != test.runs {
				t.Fatalf("commands = %q, want %d runs", *commands, test.runs)
			}
		})
	}
}

// Each evidence ID gets a few forms over the planner's corrections, so a
// check that keeps breaking goes to a check task instead.
func TestEvidenceFormsAreCappedPerID(t *testing.T) {
	registry, commands, _ := trialRegistry(t, func(string) (string, error) { return "ok", nil })
	trials := newGoalTrials(registry)
	ctx := context.Background()
	for i := range goalTriesPerID {
		if err := goal.ValidateTrials(ctx, trials, goal.State{}, evidencePlan(goal.ExpectPass, fmt.Sprintf("verify %d", i)), goal.EvidenceProposal); err != nil {
			t.Fatalf("form %d: %v", i, err)
		}
	}
	// A form that was tried is still usable, an untried one is not.
	if err := goal.ValidateTrials(ctx, trials, goal.State{}, evidencePlan(goal.ExpectPass, "verify 0"), goal.EvidenceProposal); err != nil {
		t.Fatalf("tried form rejected: %v", err)
	}
	if err := goal.ValidateTrials(ctx, trials, goal.State{}, evidencePlan(goal.ExpectPass, "verify more"), goal.EvidenceProposal); err == nil || !strings.Contains(err.Error(), "already tried in 3 forms") {
		t.Fatalf("untried form over the cap: %v", err)
	}
	if len(*commands) != goalTriesPerID {
		t.Fatalf("commands = %q", *commands)
	}
}

// A suite slower than planning allows is not the planner's mistake: the run
// before the first task grades it.
func TestSlowEvidenceIsLeftToTheBaseline(t *testing.T) {
	registry, commands, timeouts := trialRegistry(t, func(string) (string, error) {
		return "", errors.New("command timed out after 300 seconds")
	})
	trials := newGoalTrials(registry)
	plan := evidencePlan(goal.ExpectPass, "slow-suite")
	plan.Evidence[0].Check.TimeoutSeconds = goal.MaxCheckTimeoutSeconds
	if err := goal.ValidateTrials(context.Background(), trials, goal.State{}, plan, goal.EvidenceProposal); err != nil {
		t.Fatalf("slow evidence rejected: %v", err)
	}
	if len(*timeouts) != 1 || (*timeouts)[0] != int(goalTrialTimeout/time.Second) {
		t.Fatalf("timeouts = %v", *timeouts)
	}
	// With no planning time left, new evidence is not run at all.
	trials.left = 0
	if err := goal.ValidateTrials(context.Background(), trials, goal.State{}, evidencePlan(goal.ExpectPass, "anything"), goal.EvidenceProposal); err != nil || len(*commands) != 1 {
		t.Fatalf("evidence without time left = %v, commands %q", err, *commands)
	}
}

func TestGoalReplanShowsTheGoalsChanges(t *testing.T) {
	provider := &goalMockProvider{judge: func(call int, _ string) string {
		return fmt.Sprintf(`{"done":%t,"reason":"r","summary":"s","gaps":["totals"]}`, call > 1)
	}}
	session := newGoalTestSession(t, t.TempDir(), t.TempDir(), provider)
	defer closeGoalTestSession(t, session)
	session.ToolRegistry().RunSandboxedOptions = func(_ context.Context, _, command string, _ sandbox.RunOptions) (string, string, error) {
		if strings.HasPrefix(command, "git ls-files") && provider.workerCalls > 0 {
			return "README.md\n", "", nil
		}
		return defaultGoalRunner(command)
	}
	runGoalCommand(t, session, GoalCommand{}, "--yes export rows")
	if len(provider.planPrompts) < 2 || !strings.Contains(provider.planPrompts[0], "(no work has started)") || !strings.Contains(provider.planPrompts[1], "- new README.md") || !strings.Contains(provider.planPrompts[1], "Exports rows.") {
		t.Fatalf("plan prompts = %q", provider.planPrompts)
	}
}
