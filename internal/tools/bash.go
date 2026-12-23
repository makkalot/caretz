package tools

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/makkalot/caretz/internal/sandbox"
	"github.com/makkalot/caretz/lib/llm"
)

type BashToolArguments struct {
	Command        string `json:"command"`
	TimeoutSeconds *int   `json:"timeout_seconds"`
	Background     bool   `json:"background"`
}

func TruncateBashOutput(output string, maxBytes int) string {
	if len(output) <= maxBytes {
		return output
	}
	chunkSize := maxBytes / 3
	head := output[:chunkSize]
	tail := output[len(output)-chunkSize:]
	return fmt.Sprintf(
		"%s\n\n...[output truncated: %d bytes total, showing first and last %d bytes]...\n\n%s",
		head, len(output), chunkSize, tail,
	)
}

func (r *Registry) handleBashToolCall(ctx context.Context, bashTool llm.ToolCall) (llm.Message, error) {
	var args BashToolArguments
	if err := parseToolArgs(bashTool, &args); err != nil {
		return llm.Message{}, fmt.Errorf("unmarshaling arguments: %w", err)
	}

	command := args.Command
	if command == "" {
		return llm.Message{}, withUnexpectedArgs(bashTool, &args, fmt.Errorf("empty command"))
	}
	// Read the mode once so a switch mid-call cannot mix plan and build rules.
	planMode := r.PlanMode()
	readOnly := r.WorkspaceReadOnly()
	if args.Background && r.noBackgroundJobs {
		return llm.Message{}, fmt.Errorf("background execution is not available in a background subagent; run the command in the foreground")
	}
	if args.Background && !r.SessionExec {
		return llm.Message{}, fmt.Errorf("background execution is not available")
	}
	if args.Background && planMode {
		return llm.Message{}, fmt.Errorf("background execution is not available in plan mode; run the command in the foreground, or ask the user to switch to build mode")
	}
	if args.Background && readOnly {
		return llm.Message{}, fmt.Errorf("background execution is not available in a read-only workspace; run the command in the foreground")
	}
	if args.Background && args.TimeoutSeconds != nil {
		return llm.Message{}, fmt.Errorf("background cannot be combined with timeout_seconds")
	}
	requestedTimeout := 0
	if args.TimeoutSeconds != nil {
		requestedTimeout = *args.TimeoutSeconds
	}
	timeoutSeconds, err := normalizeBashTimeoutSeconds(requestedTimeout)
	if err != nil {
		return llm.Message{}, err
	}

	r.logDebug("Bash tool called: %s", command)

	cwd, err := r.workspaceDir()
	if err != nil {
		return llm.Message{}, fmt.Errorf("getting workspace directory: %w", err)
	}
	// A command the user already approved for the session goes straight to
	// the host, so it does not first run, and partly succeed, in the sandbox.
	if !args.Background && r.canAskSandboxOff() && sandboxOffGranted(ctx, command) {
		return r.runUnsandboxedBash(ctx, bashTool, cwd, command, timeoutSeconds)
	}
	// The live session keeps its writable policy, so plan mode and read-only
	// registries run each command in a fresh read-only sandbox instead.
	if r.SessionExec && !readOnly {
		return r.runSessionBash(ctx, bashTool, cwd, command, timeoutSeconds, args.Background)
	}

	authorizeNetwork := networkAuthorizer(ctx, bashTool, command)
	stdout, stderr, err := r.runSandboxed(ctx, cwd, command, sandbox.RunOptions{TimeoutSeconds: timeoutSeconds, Env: ActorMetadataEnv(ctx), Background: args.Background, ReadOnly: readOnly, AuthorizeNetwork: authorizeNetwork})

	if err != nil {
		if ctx.Err() != nil {
			return llm.Message{Role: llm.RoleTool, ToolCallID: bashTool.ID, Content: stdout + stderr + "\n" + CommandInterruptedNotice}, ctx.Err()
		}
		var blocked *sandbox.NetworkBlockedError
		if errors.As(err, &blocked) {
			return llm.Message{}, networkBlocked(bashTool.ID, command, stdout, stderr, blocked)
		}
		if stderr != "" {
			r.logInfo("Bash tool sandbox error: %s", stderr)
		} else {
			r.logDebug("Bash tool error: %v", err)
		}
		failed := llm.Message{Role: llm.RoleTool, Content: failedCommandOutput(stdout, stderr, err), ToolCallID: bashTool.ID}
		if escalation := r.sandboxOffEscalation(cwd, command, stdout, stderr, args.Background, failed, false); escalation != nil {
			return llm.Message{}, escalation
		}
		return failed, nil
	}

	r.logDebug("Bash tool completed: %d bytes output", len(stdout))
	result := llm.Message{Role: llm.RoleTool, Content: stdout, ToolCallID: bashTool.ID}
	if escalation := r.sandboxOffEscalation(cwd, command, stdout, stderr, args.Background, result, true); escalation != nil {
		return llm.Message{}, escalation
	}
	return result, nil
}

// failedCommandOutput is what the model sees from a sandboxed command that
// failed. A command's stderr usually explains the failure, so it replaces the
// exit status, but it can't say that the command was stopped for running too
// long.
func failedCommandOutput(stdout, stderr string, err error) string {
	if stderr == "" {
		return stdout + fmt.Sprintf("error: %v", err)
	}
	content := stdout + "sandbox error: " + stderr
	if verificationTimeout.MatchString(err.Error()) {
		content = strings.TrimSuffix(content, "\n") + fmt.Sprintf("\nerror: %v", err)
	}
	return content
}

// ForegroundRunner runs an approved unsandboxed command on the user's
// terminal, so programs such as sudo can prompt there. Interactive adapters
// that own a terminal provide one; elsewhere commands run without a TTY.
type ForegroundRunner func(ctx context.Context, cwd, command string, opts sandbox.RunOptions) (string, string, error)

type foregroundRunnerKey struct{}

func WithForegroundRunner(ctx context.Context, run ForegroundRunner) context.Context {
	return context.WithValue(ctx, foregroundRunnerKey{}, run)
}

func (r *Registry) canAskSandboxOff() bool {
	return r.AskSandboxOff && !r.SandboxDisabled && !r.WorkspaceReadOnly() && r.RunUnsandboxed != nil
}

// sandboxOffGranted reports whether the user approved running this exact
// command outside the sandbox. Approvals never cover what a command's output
// claims it needed, such as a host service: the model writes the command and
// so its output, and could print a refusal to escape the sandbox.
func sandboxOffGranted(ctx context.Context, command string) bool {
	return permissionGranted(ctx, PermissionSandboxOff, command) || sessionPermissionGranted(ctx, PermissionSandboxOff, command)
}

// commandRunsSudo matches sudo as a command word, not inside another word.
var commandRunsSudo = regexp.MustCompile(`(?:^|[\s;&|(` + "`" + `])sudo(?:\s|$)`)

// sandboxOffEscalation turns a command whose output shows a sandbox refusal
// into a request for the user to rerun it outside the sandbox. The user, not
// the model, decides: models often retry blocked commands instead of
// reporting the refusal. Generic refusals count only for failed commands, so
// a successful one that merely prints refusal text, such as a log search,
// keeps its result. A hidden host service counts even when the command
// succeeded, since "; echo $?" or a pipe hides its failure, and so does sudo's
// own refusal from a command that runs sudo: models probe with
// "sudo -n true; echo $?" and then conclude sudo can never work. The model writes
// the command and so its output; the refusal is a hint for the user, never a
// reason to trust the command. result is what the model sees when the user
// declines or cannot be asked.
func (r *Registry) sandboxOffEscalation(cwd, command, stdout, stderr string, background bool, result llm.Message, succeeded bool) error {
	if background || !r.canAskSandboxOff() {
		return nil
	}
	denials := r.outputDenials(cwd, stdout+"\n"+stderr)
	if succeeded {
		sudoRefused := commandRunsSudo.MatchString(command) && sandbox.SudoRefused(stdout+"\n"+stderr)
		denials = slices.DeleteFunc(denials, func(denial sandbox.Denial) bool {
			return denial.Kind != sandbox.DenialService && (denial != sandbox.SudoDenial || !sudoRefused)
		})
	}
	if len(denials) == 0 {
		return nil
	}
	blocked := make([]string, 0, len(denials))
	for _, denial := range denials {
		blocked = append(blocked, denial.String())
	}
	reason := "sandbox blocked: " + strings.Join(blocked, "; ")
	if r.SessionExec {
		reason += "; the rerun is a separate process without the session's /tmp or background jobs"
	}
	r.logInfo("Bash tool sandbox refusal, asking the user to rerun outside the sandbox: %s", strings.Join(blocked, "; "))
	return &PermissionError{Capability: PermissionSandboxOff, Target: command, Reason: reason, Command: command, MayHaveRun: true, Fallback: &result}
}

// networkBlocked asks the user to approve the destination the sandbox
// blocked. When the user declines or cannot be asked, as in prompt mode or a
// subagent, the model still sees the command's output and which destination
// was blocked, instead of only "permission approval unavailable".
func networkBlocked(toolCallID, command, stdout, stderr string, blocked *sandbox.NetworkBlockedError) *PermissionError {
	content := stdout
	if stderr != "" {
		content += "sandbox error: " + stderr
	}
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	content += fmt.Sprintf("[sandbox blocked network access to %s]", blocked.Target)
	result := llm.Message{Role: llm.RoleTool, ToolCallID: toolCallID, Content: content}
	return &PermissionError{Capability: PermissionNetwork, Target: blocked.Target, Reason: "sandbox network policy blocked destination", Command: command, MayHaveRun: true, Fallback: &result}
}

// runUnsandboxedBash reruns one user-approved command directly on the host.
// It deliberately bypasses the session supervisor, so it neither sees nor
// changes persistent session state. It runs with the sandbox's granted
// environment. Its result says where it ran, so the model does not take the
// host access it saw for the sandbox's and misread later sandboxed failures.
func (r *Registry) runUnsandboxedBash(ctx context.Context, bashTool llm.ToolCall, cwd, command string, timeoutSeconds int) (llm.Message, error) {
	env, err := r.outsideSandboxEnv(ctx)
	if err != nil {
		return llm.Message{}, err
	}
	run, onTerminal := r.outsideSandboxRunner(ctx)
	where := "without a terminal"
	if onTerminal {
		where = "on the user's terminal"
	}
	r.logInfo("Bash tool running outside the sandbox %s: %s", where, command)
	stdout, stderr, err := run(ctx, cwd, command, sandbox.RunOptions{TimeoutSeconds: timeoutSeconds, Env: env})
	if err != nil && ctx.Err() != nil {
		return llm.Message{Role: llm.RoleTool, ToolCallID: bashTool.ID, Content: stdout + stderr + "\n" + CommandInterruptedNotice}, ctx.Err()
	}
	content := stdout
	if err != nil {
		r.logInfo("Bash tool outside the sandbox failed: %v", err)
		content += stderr + fmt.Sprintf("error: %v", err)
	}
	// An empty result such as "sudo tee FILE > /dev/null" must not read as
	// nothing having happened.
	if content == "" {
		content = "(no output)"
	}
	return llm.Message{Role: llm.RoleTool, Content: unsandboxedResultNote + content, ToolCallID: bashTool.ID}, nil
}

// outsideSandboxRunner runs approved commands on the user's terminal when the
// context provides one, so the user sees the output as it runs.
func (r *Registry) outsideSandboxRunner(ctx context.Context) (run ForegroundRunner, onTerminal bool) {
	if foreground, ok := ctx.Value(foregroundRunnerKey{}).(ForegroundRunner); ok && foreground != nil {
		return foreground, true
	}
	return r.RunUnsandboxed, false
}

// outsideSandboxEnv is the sandbox's granted environment, which approved
// commands keep when they run on the host.
func (r *Registry) outsideSandboxEnv(ctx context.Context) (map[string]string, error) {
	env := map[string]string{}
	if r.SandboxEnvironment != nil {
		granted, err := r.SandboxEnvironment()
		if err != nil {
			return nil, fmt.Errorf("resolving sandbox environment: %w", err)
		}
		maps.Copy(env, granted)
	}
	maps.Copy(env, ActorMetadataEnv(ctx))
	return env, nil
}

// CommandInterruptedNotice marks partial output from an interrupted command.
const CommandInterruptedNotice = "[Command interrupted; output may be incomplete.]"

const unsandboxedResultNote = "[The user approved running this command outside the sandbox; later commands run sandboxed again.]\n"

func normalizeBashTimeoutSeconds(requested int) (int, error) {
	if requested < 0 {
		return 0, fmt.Errorf("timeout_seconds must be >= 0")
	}
	if requested == 0 {
		return sandbox.DefaultTimeoutSeconds, nil
	}
	if requested > sandbox.MaxTimeoutSeconds {
		return sandbox.MaxTimeoutSeconds, nil
	}
	return requested, nil
}
