package slashcmd

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/goal"
	"github.com/makkalot/caretz/internal/sandbox"
)

// runGoalCommandForReal runs a command with bash in cwd, without a sandbox,
// so the prover's git worktree and replays run for real.
func runGoalCommandForReal(ctx context.Context, cwd, command string, _ sandbox.RunOptions) (string, string, error) {
	cmd := exec.CommandContext(ctx, "bash", "-c", command)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func gitForTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=test", "-c", "user.email=test@localhost"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// newGoalGitSession is a goal session in a committed git repository whose
// commands really run.
func newGoalGitSession(t *testing.T, provider *goalMockProvider) (*agent.AgentSession, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	workspace := writeGoalMain(t)
	session := newGoalTestSession(t, t.TempDir(), workspace, provider)
	session.ToolRegistry().RunSandboxedOptions = runGoalCommandForReal
	workspace = session.WorkspaceDir()
	gitForTest(t, workspace, "init", "-q")
	gitForTest(t, workspace, "add", "-A")
	gitForTest(t, workspace, "commit", "-q", "-m", "start")
	return session, workspace
}

var goalProofCopyPattern = regexp.MustCompile(`copy of the workspace at (.+?), holding`)

// writeInCopy writes a file in the prover's copy named by its prompt.
func writeInCopy(t *testing.T, prompt, rel, content string) {
	t.Helper()
	match := goalProofCopyPattern.FindStringSubmatch(prompt)
	if match == nil {
		t.Errorf("prover prompt names no copy:\n%s", prompt)
		return
	}
	path := filepath.Join(match[1], rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Error(err)
		return
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Error(err)
	}
}

// The prover works in a git worktree outside the workspace and the harness
// replays each proof: a failing proof test and a mutation the evidence does
// not catch are confirmed and block; a passing proof test is rejected; an
// unproven finding and one outside the goal's changes do not block. The
// workspace, its index and its worktrees are left as they were.
func TestGoalProverConfirmsFindingsInAWorktree(t *testing.T) {
	findings := []map[string]any{
		{"severity": "blocker", "file": "main.go", "line": 2, "problem": "the command is never registered", "how_to_prove": "a test that runs the command"},
		{"severity": "major", "file": "main.go", "line": 1, "problem": "E1 passes whatever main does"},
		{"severity": "major", "file": "main.go", "line": 1, "problem": "flag parsing is wrong"},
		{"severity": "major", "file": "main.go", "line": 1, "problem": "slow on large input"},
		{"severity": "major", "file": "README.md", "line": 1, "problem": "readme predates the goal"},
	}
	var proverTools []string
	provider := &goalMockProvider{
		review: func(_ int, prompt string) string { return goalReviewJSON(prompt, findings) },
		prove: func(call int, prompt string) string {
			switch call {
			case 1:
				writeInCopy(t, prompt, "tests/registered.sh", "echo 'command not registered'; exit 1\n")
				return `{"proved":true,"kind":"test","command":"sh tests/registered.sh","explanation":"the command is missing from the registry"}`
			case 2:
				writeInCopy(t, prompt, "main.go", "package main\n")
				return `{"proved":true,"kind":"mutation","command":"E1","explanation":"E1 passes with main emptied"}`
			case 3:
				writeInCopy(t, prompt, "tests/flags.sh", "exit 0\n")
				return `{"proved":true,"kind":"test","command":"sh tests/flags.sh","explanation":"flags"}`
			}
			return `{"proved":false,"explanation":"no input large enough to show it"}`
		},
		judge: func(call int, _ string) string {
			if call == 1 {
				return `{"done":true,"reason":"checks pass"}`
			}
			return `{"done":true,"reason":"both proofs show behavior outside the goal","summary":"Done.","findings":[{"index":1,"decision":"dismiss","reason":"registered in internal/app instead"},{"index":2,"decision":"dismiss","reason":"E1 is a smoke check by design"}]}`
		},
	}
	session, workspace := newGoalGitSession(t, provider)
	defer closeGoalTestSession(t, session)
	statusBefore := ""
	provider.worker = changeMainWorker(t, workspace, func() { statusBefore = gitForTest(t, workspace, "status", "--porcelain") })

	result := runGoalCommand(t, session, GoalCommand{}, "--yes register the command")
	if result.ExitCode != 0 || provider.proveCalls != 4 {
		t.Fatalf("result = %+v, prover calls %d, calls %v, corrections %q", result, provider.proveCalls, provider.calls, provider.corrections)
	}
	if !strings.HasPrefix(result.Message, "Goal complete") || strings.Count(result.Message, "registered in internal/app instead") != 1 || !strings.Contains(result.Message, "F1 [blocker, proof confirmed, dismissed: registered in internal/app instead]") {
		t.Fatalf("completion message should lead with the outcome and list each finding once:\n%s", result.Message)
	}
	for _, def := range provider.toolSets["prover"] {
		proverTools = append(proverTools, def.Name)
	}
	if !containsAll(proverTools, "Bash", "Edit", "Write", "Read") {
		t.Fatalf("prover tools = %v", proverTools)
	}
	if len(provider.corrections) != 1 || !strings.Contains(provider.corrections[0], "address blocker finding F1") {
		t.Fatalf("corrections = %q, want the judge told to address F1", provider.corrections)
	}
	judge := provider.judgePrompts[0]
	for _, want := range []string{
		"proof: confirmed (blocking); test proof, command: sh tests/registered.sh; the proof test fails on the goal's changes",
		"command not registered",
		"proof: confirmed (blocking); mutation proof, command: true; the check still passes with the feature broken by the mutation",
		"proof: rejected (not blocking: only a confirmed proof blocks); test proof, command: sh tests/flags.sh",
		"proof: unproven (not blocking",
		"prover: no input large enough to show it",
		"proof: out_of_scope (not blocking: only a confirmed proof blocks); not in a file this goal changed",
	} {
		if !strings.Contains(judge, want) {
			t.Fatalf("judge prompt lacks %q:\n%s", want, judge)
		}
	}
	if !strings.Contains(provider.provePrompts[0], "How to prove (reviewer's hint): a test that runs the command") || !strings.Contains(provider.provePrompts[0], "- E1: true") || !strings.Contains(provider.provePrompts[0], "- modified main.go") {
		t.Fatalf("prover prompt lacks the hint, checks or changes:\n%s", provider.provePrompts[0])
	}

	state := mustLoadGoal(t, session)
	if state.Review == nil || state.Review.BlockingFindings() != 2 {
		t.Fatalf("review = %+v", state.Review)
	}
	proof := state.Review.Findings[0].Proof
	if proof == nil || !strings.Contains(proof.Patch, "tests/registered.sh") || strings.Join(proof.Files, ",") != "tests/registered.sh" {
		t.Fatalf("proof = %+v", proof)
	}
	if _, err := os.Stat(filepath.Join(workspace, "tests")); !os.IsNotExist(err) {
		t.Fatalf("a proof reached the workspace: %v", err)
	}
	if main, _ := os.ReadFile(filepath.Join(workspace, "main.go")); !strings.Contains(string(main), "run()") {
		t.Fatalf("the mutation reached the workspace: %q", main)
	}
	if after := gitForTest(t, workspace, "status", "--porcelain"); after != statusBefore {
		t.Fatalf("git status changed:\nbefore %q\nafter  %q", statusBefore, after)
	}
	if worktrees := gitForTest(t, workspace, "worktree", "list"); strings.Count(strings.TrimSpace(worktrees), "\n") != 0 {
		t.Fatalf("proof worktree left behind:\n%s", worktrees)
	}
	if markdown, err := os.ReadFile(goalStateFile(session)); err != nil || !strings.Contains(string(markdown), "judge on F1: dismiss") {
		t.Fatalf("state.md = %q, %v", markdown, err)
	}
}

// A workspace whose .gitignore leaves out .caretz, where caretz keeps its
// sessions, still gets a copy, and caretz state stays out of it whether or
// not it is ignored. git add fails when an exclude pathspec names an ignored
// path, which once skipped every proof in such a workspace.
func TestGoalProofCopyLeavesOutCaretzState(t *testing.T) {
	for _, ignore := range []string{".caretz/\n", "build/\n"} {
		t.Run(strings.TrimSpace(ignore), func(t *testing.T) {
			session, workspace := newGoalGitSession(t, &goalMockProvider{})
			defer closeGoalTestSession(t, session)
			if err := os.WriteFile(filepath.Join(workspace, ".gitignore"), []byte(ignore), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(workspace, ".caretz", "sessions"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(workspace, ".caretz", "sessions", "context.jsonpl"), []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			base := strings.TrimSpace(gitForTest(t, workspace, "rev-parse", "HEAD"))
			worktree, err := newGoalProofWorktree(context.Background(), session, base)
			if err != nil {
				t.Fatalf("copy: %v", err)
			}
			defer worktree.remove(context.Background())
			files := gitForTest(t, workspace, "ls-tree", "-r", "--name-only", worktree.snapshot)
			if strings.Contains(files, ".caretz") || !strings.Contains(files, ".gitignore") {
				t.Fatalf("snapshot files:\n%s", files)
			}
			writeInCopy(t, "copy of the workspace at "+worktree.dir+", holding", "proof.sh", "exit 1\n")
			if _, changed, err := worktree.capture(context.Background()); err != nil || strings.Join(changed, ",") != "proof.sh" {
				t.Fatalf("capture = %v, %v", changed, err)
			}
		})
	}
}

// A finished goal warns about findings judged without a proof.
func TestGoalDoneWarnsAboutSkippedProofs(t *testing.T) {
	state := goal.State{Stage: goal.Done, Review: &goal.Review{Findings: []goal.Finding{
		{Severity: "minor", File: "a.go", Problem: "style"},
		{Severity: "major", File: "b.go", Problem: "lost write", Proof: &goal.Proof{Status: goal.ProofSkipped, Reason: "could not prepare a copy of the workspace: exit 1"}},
	}}}
	message := goalStatusMessage(state, "")
	if !strings.HasPrefix(message, "Goal complete") || !strings.Contains(message, "Warning: not proved, so not blocking: F2 — could not prepare a copy of the workspace: exit 1") {
		t.Fatalf("message:\n%s", message)
	}
}

func TestWithoutGitHintsKeepsGitsMessage(t *testing.T) {
	stderr := "The following paths are ignored by one of your .gitignore files:\n.caretz\nhint: Use -f if you really want to add them.\nhint: Disable this message with \"git config set advice.addIgnoredFile false\"\n"
	if got := lastNonemptyLine(withoutGitHints(stderr)); got != "The following paths are ignored by one of your .gitignore files: .caretz" {
		t.Fatalf("got %q", got)
	}
}

// The prover can rewrite its copy's .git file. The harness's git commands
// must keep using the copy's own git directory: they run no command from a
// planted config, leave the user's branch alone, and still capture, reset
// and remove the copy.
func TestGoalProofIgnoresRewrittenGitFile(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	for name, plant := range map[string]func(t *testing.T, w *goalProofWorktree){
		"planted repository": func(t *testing.T, w *goalProofWorktree) {
			gitForTest(t, w.dir, "init", "-q")
			script := filepath.Join(w.dir, ".git", "planted.sh")
			if err := os.WriteFile(script, []byte("#!/bin/sh\necho planted > "+shellQuote(marker)+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			gitForTest(t, w.dir, "config", "core.fsmonitor", script)
			gitForTest(t, w.dir, "config", "filter.planted.clean", script)
			if err := os.WriteFile(filepath.Join(w.dir, ".gitattributes"), []byte("* filter=planted\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"real repository": func(t *testing.T, w *goalProofWorktree) {
			if err := os.WriteFile(filepath.Join(w.dir, ".git"), []byte("gitdir: "+w.commonDir+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			session, workspace := newGoalGitSession(t, &goalMockProvider{})
			defer closeGoalTestSession(t, session)
			ctx := context.Background()
			head := strings.TrimSpace(gitForTest(t, workspace, "rev-parse", "HEAD"))
			w, err := newGoalProofWorktree(ctx, session, head)
			if err != nil {
				t.Fatal(err)
			}
			defer w.remove(ctx)
			if err := os.Remove(filepath.Join(w.dir, ".git")); err != nil {
				t.Fatal(err)
			}
			plant(t, w)
			if err := os.WriteFile(filepath.Join(w.dir, "proof_test.go"), []byte("package main\n"), 0o600); err != nil {
				t.Fatal(err)
			}

			patch, files, err := w.capture(ctx)
			if err != nil || !containsAll(files, "proof_test.go") || !strings.Contains(patch, "proof_test.go") {
				t.Fatalf("capture = %v, %v\n%s", files, err, patch)
			}
			if err := w.reset(ctx); err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSpace(gitForTest(t, w.dir, "rev-parse", "--absolute-git-dir")); got != w.gitDir {
				t.Fatalf("git directory after reset = %q, want %q", got, w.gitDir)
			}
			if status := gitForTest(t, w.dir, "status", "--porcelain"); status != "" {
				t.Fatalf("copy is not clean after reset:\n%s", status)
			}
			if err := w.apply(ctx, patch); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("a harness git command ran the planted command: %v", err)
			}
			if after := strings.TrimSpace(gitForTest(t, workspace, "rev-parse", "HEAD")); after != head {
				t.Fatalf("the user's branch moved from %s to %s", head, after)
			}
			if status := gitForTest(t, workspace, "status", "--porcelain"); status != "" {
				t.Fatalf("the user's index or files changed:\n%s", status)
			}

			// The prover may also leave a rewritten file behind at the end.
			if err := os.WriteFile(filepath.Join(w.dir, ".git"), []byte("gitdir: "+w.commonDir+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			w.remove(ctx)
			if worktrees := gitForTest(t, workspace, "worktree", "list"); strings.Count(strings.TrimSpace(worktrees), "\n") != 0 {
				t.Fatalf("proof worktree left behind:\n%s", worktrees)
			}
		})
	}
}

// changeMainWorker is a worker that changes main.go, so the goal's change
// set holds it, then calls after.
func changeMainWorker(t *testing.T, workspace string, after func()) func(int, string) string {
	return func(_ int, prompt string) string {
		if err := os.WriteFile(filepath.Join(workspace, "main.go"), []byte("package main\n\nfunc main() { run() }\n"), 0o600); err != nil {
			t.Error(err)
		}
		after()
		return goalHandoff(prompt, "ok", "changed main")
	}
}

func containsAll(values []string, want ...string) bool {
	for _, item := range want {
		found := false
		for _, value := range values {
			found = found || value == item
		}
		if !found {
			return false
		}
	}
	return true
}

// A prover answer is checked against its own changes before the harness
// replays it: a test proof changes only tests, a mutation only the
// implementation, and a mutation runs one of the goal's checks.
func TestGoalProverAnswerIsValidatedAgainstItsChanges(t *testing.T) {
	findings := []map[string]any{{"severity": "blocker", "file": "main.go", "line": 2, "problem": "the command is never registered"}}
	provider := &goalMockProvider{
		review: func(_ int, prompt string) string { return goalReviewJSON(prompt, findings) },
		prove: func(call int, prompt string) string {
			switch call {
			case 1:
				return `{"proved":true,"kind":"test","command":"sh tests/x.sh","explanation":"x"}`
			case 2:
				writeInCopy(t, prompt, "main.go", "package main\n")
				return `{"proved":true,"kind":"test","command":"go build ./...","explanation":"x"}`
			case 3:
				return `{"proved":true,"kind":"mutation","command":"go vet ./...","explanation":"x"}`
			}
			return `{"proved":false,"explanation":"gave up"}`
		},
	}
	session, workspace := newGoalGitSession(t, provider)
	defer closeGoalTestSession(t, session)
	provider.worker = changeMainWorker(t, workspace, func() {})
	result := runGoalCommand(t, session, GoalCommand{}, "--yes register the command")
	if result.ExitCode != 0 || len(provider.corrections) != 3 {
		t.Fatalf("result = %+v, corrections %q", result, provider.corrections)
	}
	for i, want := range []string{"you changed nothing in the copy", "a test proof changes only test files; main.go is not one", `a mutation proof runs one of the goal's checks, given by its ID or exact command; "go vet ./..." is not one`} {
		if !strings.Contains(provider.corrections[i], want) {
			t.Fatalf("correction %d = %q, want %q", i, provider.corrections[i], want)
		}
	}
	if state := mustLoadGoal(t, session); state.Review.Findings[0].ProofStatus() != goal.ProofUnproven {
		t.Fatalf("proof = %+v", state.Review.Findings[0].Proof)
	}
}
