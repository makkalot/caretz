package tools

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/makkalot/caretz/internal/hooks"
	"github.com/makkalot/caretz/internal/sandbox"
)

// hookInputEnv names the file a hook command's stdin is read from.
const hookInputEnv = "CARETZ_HOOK_INPUT"

// RunHookCommand runs a user-configured hook command in the session's
// sandbox, with the same filesystem and network policy as Bash, and input
// on its stdin. It never asks for approvals: a hook that needs more access
// fails. Plan mode makes it read-only like any other command.
func (r *Registry) RunHookCommand(ctx context.Context, command string, input []byte, env map[string]string, timeout time.Duration) (hooks.CommandResult, error) {
	if r == nil {
		return hooks.CommandResult{ExitCode: -1}, fmt.Errorf("tool registry is nil")
	}
	cwd, err := r.workspaceDir()
	if err != nil {
		return hooks.CommandResult{ExitCode: -1}, err
	}
	// The sandbox runners take no stdin, so the input goes in a private
	// file that the command reads as its stdin.
	dir, err := os.MkdirTemp("", "caretz-hook-*")
	if err != nil {
		return hooks.CommandResult{ExitCode: -1}, fmt.Errorf("create hook input directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := os.Chmod(dir, 0o700); err != nil {
		return hooks.CommandResult{ExitCode: -1}, fmt.Errorf("secure hook input directory: %w", err)
	}
	inputPath := filepath.Join(dir, "input.json")
	if err := os.WriteFile(inputPath, input, 0o600); err != nil {
		return hooks.CommandResult{ExitCode: -1}, fmt.Errorf("write hook input: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir, inputPath = resolved, filepath.Join(resolved, "input.json")
	}
	vars := ActorMetadataEnv(ctx)
	if vars == nil {
		vars = map[string]string{}
	}
	for key, value := range env {
		vars[key] = value
	}
	vars[hookInputEnv] = inputPath
	seconds := int(math.Ceil(timeout.Seconds()))
	if seconds <= 0 {
		seconds = sandbox.DefaultTimeoutSeconds
	}
	wrapped := `exec <"$` + hookInputEnv + `"` + "\n" + command
	stdout, stderr, runErr := r.runSandboxed(ctx, cwd, wrapped, sandbox.RunOptions{
		TimeoutSeconds: seconds,
		Env:            vars,
		ReadableRoots:  []string{dir},
	})
	result, err := r.classifyCommandResult(ctx, cwd, command, stdout, stderr, runErr, "run hook command")
	if err != nil {
		return hooks.CommandResult{Stdout: stdout, Stderr: stderr, ExitCode: -1}, err
	}
	if result.TimedOut {
		return hooks.CommandResult{Stdout: stdout, Stderr: stderr, ExitCode: -1}, fmt.Errorf("timed out after %d seconds", seconds)
	}
	for _, denial := range result.Denials {
		if denial.Kind == sandbox.DenialNetwork {
			return hooks.CommandResult{Stdout: stdout, Stderr: stderr, ExitCode: -1}, fmt.Errorf("sandbox blocked network access to %s; allow it with --network-allow", denial.Target)
		}
	}
	return hooks.CommandResult{Stdout: stdout, Stderr: stderr, ExitCode: result.ExitCode}, nil
}
