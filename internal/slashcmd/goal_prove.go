package slashcmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/goal"
	"github.com/makkalot/caretz/internal/safefile"
	"github.com/makkalot/caretz/internal/tools"
)

const (
	// goalProofPatchLimit caps a proof's patch; a proof should be small.
	goalProofPatchLimit = 30000
	goalProofTailLimit  = 1500
	// goalProofSetupTimeout bounds the harness's git commands, which hash
	// the whole workspace when the snapshot is taken.
	goalProofSetupTimeout = 300
	goalProofPatchName    = "proof.patch"
	// goalGit runs git without hooks or a file system monitor command.
	goalGit = "git -c core.hooksPath=/dev/null -c core.fsmonitor=false"
	// goalProofPathspec leaves caretz state and caches out of the snapshot
	// and the proof.
	goalProofPathspec = "-- . ':(exclude).caretz'"
	// goalProofAdd stages every file but caretz state. git add exits 1 when
	// an exclude pathspec names an ignored path, so a .caretz the user's
	// .gitignore already leaves out is not named.
	goalProofAdd = "if " + goalGit + " check-ignore -q .caretz; then " + goalGit + " add -A -- .; else " + goalGit + " add -A " + goalProofPathspec + "; fi"
)

// goalProverTools work in the prover's worktree, never the workspace.
var goalProverTools = []string{"Read", "Grep", "Find", "Ls", "Edit", "Write", "Bash"}

// proveGoalFindings asks the prover to demonstrate each finding in a
// throwaway git worktree, then replays every proof itself: only the
// harness's run decides a proof's status. Without a git base revision
// nothing is proved and every finding is skipped.
func proveGoalFindings(ctx context.Context, session *agent.AgentSession, state goal.State, findings []goal.Finding) (goal.Proved, error) {
	proved := goal.Proved{Proofs: make([]goal.Proof, len(findings))}
	if strings.TrimSpace(state.BaseRevision) == "" {
		for i := range proved.Proofs {
			proved.Proofs[i] = goal.Proof{Status: goal.ProofSkipped, Reason: "the workspace is not a git repository, so there is no copy to prove findings in"}
		}
		return proved, nil
	}
	worktree, err := newGoalProofWorktree(ctx, session, state.BaseRevision)
	if err != nil {
		if ctx.Err() != nil {
			return proved, ctx.Err()
		}
		for i := range proved.Proofs {
			proved.Proofs[i] = goal.Proof{Status: goal.ProofSkipped, Reason: "could not prepare a copy of the workspace: " + goal.Preview(err.Error(), 200)}
		}
		return proved, nil
	}
	defer worktree.remove(context.WithoutCancel(ctx))
	for i, finding := range findings {
		proof, tokens, err := worktree.prove(ctx, session, state, i+1, finding)
		proved.Tokens += tokens
		if err != nil {
			return proved, err
		}
		proved.Proofs[i] = proof
	}
	return proved, nil
}

// goalProofWorktree is a git worktree outside the workspace holding a
// snapshot commit of the workspace as it is now.
type goalProofWorktree struct {
	session   *agent.AgentSession
	root      string // temp directory holding the worktree and the patch
	dir       string // the worktree
	commonDir string // the repository's git directory, shared with dir
	gitDir    string // the worktree's own directory inside commonDir
	snapshot  string
}

func newGoalProofWorktree(ctx context.Context, session *agent.AgentSession, base string) (*goalProofWorktree, error) {
	root, err := os.MkdirTemp("", "caretz-goal-proof-")
	if err != nil {
		return nil, err
	}
	// Path checks refuse symlinks, and the temp dir may sit under one.
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	w := &goalProofWorktree{session: session, root: root, dir: filepath.Join(root, "worktree")}
	commonDir, err := goalRunScript(ctx, goalRegistry(session), "git rev-parse --path-format=absolute --git-common-dir")
	if err != nil {
		_ = os.RemoveAll(root)
		return nil, err
	}
	w.commonDir = strings.TrimSpace(commonDir)
	// Hash the workspace into a commit through a scratch index, so the
	// user's index and branches are untouched, then check it out.
	script := fmt.Sprintf(`set -e
idx="$(git rev-parse --git-path caretz-goal-proof-index)"
trap 'rm -f "$idx"' EXIT
cp "$(git rev-parse --git-path index)" "$idx" 2>/dev/null || rm -f "$idx"
export GIT_INDEX_FILE="$idx"
%[3]s
unset GIT_INDEX_FILE
tree="$(GIT_INDEX_FILE="$idx" git write-tree)"
commit="$(git -c user.name=caretz -c user.email=caretz@localhost commit-tree "$tree" -p %[1]s -m 'caretz goal proof snapshot')"
%[4]s worktree add --detach --quiet %[2]s "$commit"
echo "$commit"
git -C %[2]s rev-parse --absolute-git-dir`, shellQuote(base), shellQuote(w.dir), goalProofAdd, goalGit)
	out, err := goalRunScript(ctx, w.harness(), script)
	if err != nil {
		w.remove(context.WithoutCancel(ctx))
		return nil, err
	}
	w.snapshot, w.gitDir, _ = strings.Cut(strings.TrimSpace(out), "\n")
	if !tools.IsCommitID(w.snapshot) {
		w.remove(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("snapshot commit is %q, not a commit ID", goal.Preview(w.snapshot, 80))
	}
	if !filepath.IsAbs(w.gitDir) {
		w.remove(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("the copy's git directory is %q, not an absolute path", goal.Preview(w.gitDir, 80))
	}
	return w, nil
}

// harness runs the harness's own git commands: in the workspace, writing the
// worktree and the shared git directory.
func (w *goalProofWorktree) harness() *tools.Registry {
	return goalRegistry(w.session).WithWritableRoots(w.root, w.commonDir)
}

// git runs a harness git script inside the worktree. The prover can rewrite
// the worktree's .git file, so the script names the git directories itself
// and never follows that file. Of the repository it can write only objects
// and the worktree's own state, not hooks, config or branches.
func (w *goalProofWorktree) git(ctx context.Context, script string) (string, error) {
	registry := goalRegistry(w.session).WithWorkspaceDir(w.dir).
		WithReadableRoots(w.commonDir).
		WithWritableRoots(w.root, w.gitDir, filepath.Join(w.commonDir, "objects"))
	return goalRunScript(ctx, registry, fmt.Sprintf("set -e\nexport GIT_DIR=%s GIT_COMMON_DIR=%s GIT_WORK_TREE=%s\n%s",
		shellQuote(w.gitDir), shellQuote(w.commonDir), shellQuote(w.dir), script))
}

// checks runs proof commands in the worktree, which alone is writable.
func (w *goalProofWorktree) checks() *tools.Registry {
	return goalRegistry(w.session).WithWorkspaceDir(w.dir)
}

// reset returns the worktree to the snapshot, with its original .git file so
// that git also works for the next prover and for proof commands.
func (w *goalProofWorktree) reset(ctx context.Context) error {
	_, err := w.git(ctx, fmt.Sprintf("rm -rf .git\nprintf 'gitdir: %%s\\n' %[3]s > .git\n%[1]s reset -q --hard %[2]s\n%[1]s clean -fdq -e .caretz", goalGit, shellQuote(w.snapshot), shellQuote(w.gitDir)))
	return err
}

// capture records what the prover changed in the worktree as a patch
// against the snapshot, and the files it touches.
func (w *goalProofWorktree) capture(ctx context.Context) (string, []string, error) {
	patchPath := filepath.Join(w.root, goalProofPatchName)
	names, err := w.git(ctx, fmt.Sprintf("%[2]s\n%[1]s diff --cached --no-ext-diff --no-textconv --binary %[3]s > %[4]s\n%[1]s diff --cached --name-only %[3]s", goalGit, goalProofAdd, shellQuote(w.snapshot), shellQuote(patchPath)))
	if err != nil {
		return "", nil, err
	}
	// Commands in the worktree can write next to it, so don't follow links.
	location, err := safefile.In(w.root, goalProofPatchName)
	if err != nil {
		return "", nil, err
	}
	patch, err := location.ReadFile()
	if err != nil {
		return "", nil, err
	}
	var files []string
	for _, line := range strings.Split(names, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			files = append(files, line)
		}
	}
	return string(patch), files, nil
}

func (w *goalProofWorktree) apply(ctx context.Context, patch string) error {
	patchPath := filepath.Join(w.root, goalProofPatchName)
	location, err := safefile.In(w.root, goalProofPatchName)
	if err != nil {
		return err
	}
	if err := location.WriteFile([]byte(patch), 0o600); err != nil {
		return err
	}
	_, err = w.git(ctx, fmt.Sprintf("%s apply --whitespace=nowarn %s", goalGit, shellQuote(patchPath)))
	return err
}

// remove deletes the worktree before pruning its entry from the repository:
// "git worktree remove" refuses a worktree whose .git file was changed.
func (w *goalProofWorktree) remove(ctx context.Context) {
	_ = os.RemoveAll(w.dir)
	if w.commonDir != "" {
		_, _ = goalRunScript(ctx, w.harness(), goalGit+" worktree prune")
	}
	_ = os.RemoveAll(w.root)
}

// goalProverAnswer is the prover's answer about one finding.
type goalProverAnswer struct {
	Proved         bool   `json:"proved"`
	Kind           string `json:"kind"`
	Command        string `json:"command"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	Explanation    string `json:"explanation"`

	validate func(goalProverAnswer) error
}

func (a *goalProverAnswer) ValidateStructuredCandidate(candidate any) error {
	if a.validate == nil {
		return nil
	}
	answer, ok := candidate.(*goalProverAnswer)
	if !ok {
		return fmt.Errorf("expected prover answer")
	}
	return a.validate(*answer)
}

// goalNamedCheck is one of the goal's checks, by evidence or task ID.
type goalNamedCheck struct {
	ID    string
	Check goal.Check
}

// goalProofChecks lists the checks a mutation proof may run: the approved
// evidence and the checks of done tasks.
func goalProofChecks(state goal.State) []goalNamedCheck {
	var checks []goalNamedCheck
	for _, item := range state.Evidence.Items {
		checks = append(checks, goalNamedCheck{item.ID, item.Check})
	}
	for _, task := range state.Tasks {
		if task.Status == goal.TaskDone && !task.Check.Empty() {
			checks = append(checks, goalNamedCheck{state.ShortTaskID(task.ID), task.Check})
		}
	}
	return checks
}

func matchGoalCheck(checks []goalNamedCheck, command string) (goal.Check, bool) {
	command = strings.TrimSpace(command)
	for _, named := range checks {
		check := named.Check
		if command == named.ID || command == check.Key() || command == strings.TrimSpace(check.Shell) || (len(check.Argv) > 0 && command == strings.Join(check.Argv, " ")) {
			return check, true
		}
	}
	return goal.Check{}, false
}

// prove runs the prover on one finding in a clean worktree, then replays
// its proof. An error is returned only when the goal must stop, such as a
// cancelled context.
func (w *goalProofWorktree) prove(ctx context.Context, session *agent.AgentSession, state goal.State, index int, finding goal.Finding) (goal.Proof, int64, error) {
	inconclusive := func(reason string) goal.Proof {
		return goal.Proof{Status: goal.ProofInconclusive, Reason: goal.Preview(reason, 300)}
	}
	if err := w.reset(ctx); err != nil {
		if ctx.Err() != nil {
			return goal.Proof{}, 0, ctx.Err()
		}
		return inconclusive("could not reset the copy: " + err.Error()), 0, nil
	}
	checks := goalProofChecks(state)
	var (
		patch string
		files []string
		check goal.Check
	)
	answer := goalProverAnswer{validate: func(candidate goalProverAnswer) error {
		if !candidate.Proved {
			if strings.TrimSpace(candidate.Explanation) == "" {
				return fmt.Errorf("explanation is required: say what you tried")
			}
			return nil
		}
		command := strings.TrimSpace(candidate.Command)
		if command == "" || strings.ContainsAny(command, "\r\n") {
			return fmt.Errorf("command must be one non-empty line")
		}
		if candidate.TimeoutSeconds < 0 || candidate.TimeoutSeconds > goal.MaxCheckTimeoutSeconds {
			return fmt.Errorf("timeout_seconds must be between 0 and %d", goal.MaxCheckTimeoutSeconds)
		}
		switch candidate.Kind {
		case goal.ProofTest:
			check = goal.Check{Shell: command, TimeoutSeconds: candidate.TimeoutSeconds}
		case goal.ProofMutation:
			matched, ok := matchGoalCheck(checks, command)
			if !ok {
				return fmt.Errorf("a mutation proof runs one of the goal's checks, given by its ID or exact command; %q is not one", command)
			}
			check = matched
		default:
			return fmt.Errorf("kind must be %q or %q", goal.ProofTest, goal.ProofMutation)
		}
		var err error
		if patch, files, err = w.capture(ctx); err != nil {
			return fmt.Errorf("could not read your changes in the copy: %v", err)
		}
		if len(files) == 0 {
			return fmt.Errorf("you changed nothing in the copy; a proof is a change there that the harness replays")
		}
		if len(patch) > goalProofPatchLimit {
			return fmt.Errorf("your changes are %d bytes; keep a proof under %d bytes", len(patch), goalProofPatchLimit)
		}
		for _, file := range files {
			if test := goalTestFile(file); test != (candidate.Kind == goal.ProofTest) {
				if test {
					return fmt.Errorf("a mutation proof changes the implementation, not tests; %s is a test file", file)
				}
				return fmt.Errorf("a test proof changes only test files; %s is not one (test files have _test. or test_ in the name, or live under test/, tests/ or scripts/)", file)
			}
		}
		return nil
	}}
	stats, err := callGoalJSON(ctx, session, "prover", fmt.Sprintf("Prove finding F%d", index), goalProverPrompt(ctx, session, state, w.dir, checks, finding), goalChildTools{registry: goalRegistry(session).WithWorkspaceDir(w.dir).WithOnlyTools(goalProverTools...), isolated: true}, state.Models.ProverModel(), &answer)
	tokens := goal.BillableTokens(stats)
	if err != nil {
		if ctx.Err() != nil {
			return goal.Proof{}, tokens, ctx.Err()
		}
		return inconclusive("the prover gave no usable answer: " + err.Error()), tokens, nil
	}
	if !answer.Proved {
		return goal.Proof{Status: goal.ProofUnproven, Explanation: goal.Compact(answer.Explanation, 600)}, tokens, nil
	}
	command, _ := check.Command()
	proof := goal.Proof{Kind: answer.Kind, Command: command, Timeout: check.TimeoutSeconds, Patch: patch, Files: files, Explanation: goal.Compact(answer.Explanation, 600)}
	proof, err = w.replay(ctx, proof, check)
	return proof, tokens, err
}

// replay re-applies a proof to a clean worktree and runs its command. A
// mutation proof first needs a control run that passes on the clean copy.
func (w *goalProofWorktree) replay(ctx context.Context, proof goal.Proof, check goal.Check) (goal.Proof, error) {
	settle := func(status, reason string, outcome goal.CheckOutcome) (goal.Proof, error) {
		proof.Status, proof.Reason, proof.Tail = status, reason, lastBytes(outcome.Tail, goalProofTailLimit)
		return proof, nil
	}
	fail := func(err error) (goal.Proof, error) {
		if ctx.Err() != nil {
			return proof, ctx.Err()
		}
		return settle(goal.ProofInconclusive, goal.Preview(err.Error(), 300), goal.CheckOutcome{})
	}
	if err := w.reset(ctx); err != nil {
		return fail(fmt.Errorf("could not reset the copy: %w", err))
	}
	if proof.Kind == goal.ProofMutation {
		control, err := runAndClassifyGoalCheck(ctx, w.checks(), check)
		if err != nil {
			return fail(err)
		}
		if control.Status != goal.CheckPassed {
			return settle(goal.ProofInconclusive, "control run on the unchanged copy ended "+control.Status+", so the copy cannot show the check is weak", control)
		}
	}
	if err := w.apply(ctx, proof.Patch); err != nil {
		return fail(fmt.Errorf("the proof does not apply to a clean copy: %w", err))
	}
	outcome, err := runAndClassifyGoalCheck(ctx, w.checks(), check)
	if err != nil {
		return fail(err)
	}
	switch {
	case outcome.Status != goal.CheckPassed && outcome.Status != goal.CheckFailed:
		return settle(goal.ProofInconclusive, "the proof run ended "+outcome.Status+": "+goal.Preview(outcome.Reason, 200), outcome)
	case proof.Kind == goal.ProofTest && outcome.Status == goal.CheckFailed:
		return settle(goal.ProofConfirmed, "the proof test fails on the goal's changes", outcome)
	case proof.Kind == goal.ProofTest:
		return settle(goal.ProofRejected, "the proof test passes on the goal's changes", outcome)
	case outcome.Status == goal.CheckPassed && outcome.Suspect:
		return settle(goal.ProofInconclusive, "the check passed with the mutation, but its output reports a failure", outcome)
	case outcome.Status == goal.CheckPassed:
		return settle(goal.ProofConfirmed, "the check still passes with the feature broken by the mutation", outcome)
	default:
		return settle(goal.ProofRejected, "the check fails on the mutation, so it does test the feature", outcome)
	}
}

func goalProverPrompt(ctx context.Context, session *agent.AgentSession, state goal.State, dir string, checks []goalNamedCheck, finding goal.Finding) string {
	var changed strings.Builder
	if files, err := goalChangeSet(ctx, session, state); err == nil {
		for _, file := range files {
			fmt.Fprintf(&changed, "- %s %s\n", file.Kind, file.Path)
		}
	}
	var listed strings.Builder
	for _, named := range checks {
		fmt.Fprintf(&listed, "- %s: %s\n", named.ID, named.Check.Key())
	}
	return fmt.Sprintf(`You are the prover of a goal harness. A reviewer reported the finding below about this goal's changes. Decide by demonstration whether it is real. You work in a disposable copy of the workspace at %s, holding the goal's changes; your tools work there, and nothing you change reaches the real workspace. When you answer, the harness resets the copy, replays your changes, and runs your command itself. Only its result counts.
Prove the finding one of two ways:
- kind "test": change only test files so the command fails because of the defect the finding describes. It must fail for that reason, not because the test does not compile or the environment lacks something.
- kind "mutation", for a finding that a check is too weak: change only implementation files so the feature the check covers is broken, while the check still passes. The command must be one of the goal's checks below, by ID or exact command.
Run your command before you answer and read its output. If you cannot demonstrate the finding, set proved to false and say what you tried. A finding you cannot prove does not block the goal, so do not force a proof.
Return JSON only: {"proved":true,"kind":"test|mutation","command":"one shell command, run from the copy's root","timeout_seconds":0,"explanation":"what the proof shows"}.
Finding: [%s] %s: %s
Suggested fix: %s
How to prove (reviewer's hint): %s
Goal: %s
Overall criteria:
%s
Goal checks:
%sFiles the goal changed:
%s`, dir, finding.Severity, finding.Location(), finding.Problem, defaultString(finding.Fix, "(none)"), defaultString(finding.HowToProve, "(none)"), state.Goal, strings.Join(state.Evidence.Criteria, "\n"), listed.String(), defaultString(changed.String(), "(unavailable)\n"))
}

// goalRunScript runs a harness command through the sandbox and returns its
// output, or an error when it does not exit 0.
func goalRunScript(ctx context.Context, registry *tools.Registry, script string) (string, error) {
	result, err := registry.RunVerificationCommandWithTimeout(ctx, script, goalProofSetupTimeout)
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 || result.TimedOut {
		return "", fmt.Errorf("exit %d: %s", result.ExitCode, lastNonemptyLine(withoutGitHints(result.Stderr+"\n"+result.Stdout)))
	}
	return result.Stdout, nil
}

// withoutGitHints drops git's "hint:" advice and joins what is left into one
// line, so an error shows git's message rather than its last hint.
func withoutGitHints(output string) string {
	var kept []string
	for _, line := range strings.Split(output, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "hint:") {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, " ")
}

func lastBytes(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return "..." + value[len(value)-limit:]
}
