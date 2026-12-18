// Package harness builds the real caretz binary and runs it in an isolated
// home, workspace, and config root for end-to-end tests.
package harness

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// DefaultTimeout bounds a single caretz run.
const DefaultTimeout = 2 * time.Minute

var binaryPath string

// BuildBinary compiles caretz once for the test package. Call it from TestMain
// and pass the returned cleanup to defer. The binary is built with -tags e2e,
// which lets scenarios point WebSearch at local fake providers.
// CARETZ_E2E_BINARY skips the build and uses a prebuilt binary instead; build
// it with -tags e2e too, or the web search scenarios reach no fake provider.
func BuildBinary() (cleanup func(), err error) {
	if prebuilt := os.Getenv("CARETZ_E2E_BINARY"); prebuilt != "" {
		binaryPath = prebuilt
		return func() {}, nil
	}
	dir, err := os.MkdirTemp("", "caretz-e2e-bin-")
	if err != nil {
		return nil, err
	}
	cleanup = func() { _ = os.RemoveAll(dir) }
	binaryPath = filepath.Join(dir, "caretz")
	cmd := exec.Command("go", "build", "-tags", "e2e", "-o", binaryPath, "./cmd/caretz")
	cmd.Dir = repoRoot()
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		cleanup()
		return nil, fmt.Errorf("build caretz: %w", err)
	}
	return cleanup, nil
}

func repoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

// Env is an isolated filesystem for one caretz run: its own HOME, workspace,
// and config root, so nothing from the developer's machine leaks in.
type Env struct {
	t          testing.TB
	Home       string
	Workspace  string
	ConfigRoot string
	// Dir, when set, is the folder caretz runs in and is given as its
	// workspace in place of Workspace, such as a subfolder or a git worktree.
	Dir string
	// NoConfigRoot leaves out -config-root, so caretz uses its default
	// config folder under HOME, as a developer's own machine does.
	NoConfigRoot bool
	// BaseArgs are prepended to every Run, typically the model endpoint flags.
	BaseArgs []string
	// ExtraEnv entries (KEY=VALUE) are added to the process environment.
	ExtraEnv []string
}

// New creates an Env whose model endpoint is baseURL.
func New(t testing.TB, baseURL, model string) *Env {
	t.Helper()
	if binaryPath == "" {
		t.Fatal("harness: BuildBinary was not called from TestMain")
	}
	root := t.TempDir()
	e := &Env{
		t:          t,
		Home:       filepath.Join(root, "home"),
		Workspace:  filepath.Join(root, "workspace"),
		ConfigRoot: filepath.Join(root, "config-root"),
		BaseArgs: []string{
			"-base-url", baseURL,
			"-model", model,
			"-api-key", "fake-key",
			"-no-model-discovery",
			"-llm-max-attempts", "1",
		},
	}
	for _, dir := range []string{e.Home, e.Workspace, e.ConfigRoot} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// EnableModelDiscovery drops -no-model-discovery from BaseArgs, so caretz asks
// a local model server for its context window as it does by default.
func (e *Env) EnableModelDiscovery() {
	e.BaseArgs = slices.DeleteFunc(e.BaseArgs, func(arg string) bool {
		return arg == "-no-model-discovery"
	})
}

// WorkDir is the folder caretz runs in: Dir when set, else Workspace.
func (e *Env) WorkDir() string {
	if e.Dir != "" {
		return e.Dir
	}
	return e.Workspace
}

// locationArgs are the workspace and config-root flags every run gets.
func (e *Env) locationArgs() []string {
	args := []string{"-workspace", e.WorkDir()}
	if !e.NoConfigRoot {
		args = append(args, "-config-root", e.ConfigRoot)
	}
	return args
}

// Result is the outcome of one caretz run.
type Result struct {
	t        testing.TB
	Args     []string
	Stdout   string
	Stderr   string
	ExitCode int
	// Killed is set when RunUntilKilled ended the run.
	Killed bool
}

// Run executes caretz with BaseArgs followed by args.
func (e *Env) Run(args ...string) *Result {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), DefaultTimeout)
	defer cancel()

	full := append(append([]string{}, e.BaseArgs...), e.locationArgs()...)
	return e.run(ctx, append(full, args...), "")
}

// RunWithInput is Run with input piped to caretz's stdin, as a user typing
// into an interactive session does. Stdin then reaches EOF, which ends it.
func (e *Env) RunWithInput(input string, args ...string) *Result {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), DefaultTimeout)
	defer cancel()

	full := append(append([]string{}, e.BaseArgs...), e.locationArgs()...)
	return e.run(ctx, append(full, args...), input)
}

// RunSubcommand runs a caretz subcommand such as `session repair ID`, which
// takes no model flags: only the workspace and config root follow args.
func (e *Env) RunSubcommand(args ...string) *Result {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), DefaultTimeout)
	defer cancel()
	full := append(append([]string{}, args...), e.locationArgs()...)
	return e.run(ctx, full, "")
}

// RunConfigCommand runs a caretz command that reads only the config, such as
// `models --refresh`: it takes neither model nor workspace flags, so only the
// config root follows args.
func (e *Env) RunConfigCommand(args ...string) *Result {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), DefaultTimeout)
	defer cancel()
	full := append([]string{}, args...)
	if !e.NoConfigRoot {
		full = append(full, "-config-root", e.ConfigRoot)
	}
	return e.run(ctx, full, "")
}

// run executes caretz with full as its arguments and stdin as its input; an
// empty stdin is the null device.
func (e *Env) run(ctx context.Context, full []string, stdin string) *Result {
	e.t.Helper()
	cmd := exec.CommandContext(ctx, binaryPath, full...)
	cmd.Dir = e.WorkDir()
	cmd.Env = e.environ()
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err := cmd.Run()
	res := &Result{t: e.t, Args: full, Stdout: stdout.String(), Stderr: stderr.String()}
	var exitErr *exec.ExitError
	switch {
	case ctx.Err() != nil:
		e.t.Fatalf("caretz timed out after %s\n%s", DefaultTimeout, res.Dump())
	case errors.As(err, &exitErr):
		res.ExitCode = exitErr.ExitCode()
	case err != nil:
		e.t.Fatalf("run caretz: %v", err)
	}
	return res
}

// RunUntil starts caretz like Run with stdin left open, as an interactive
// session a user hasn't closed, and closes stdin once done reports true. done
// is polled while caretz runs; it should check a durable effect, such as a
// file caretz wrote, so closing stdin can't cut off work still in flight.
// The test fails if caretz exits first or done never holds.
func (e *Env) RunUntil(done func() bool, args ...string) *Result {
	e.t.Helper()
	full := append(append([]string{}, e.BaseArgs...), e.locationArgs()...)
	full = append(full, args...)
	cmd := exec.Command(binaryPath, full...)
	cmd.Dir = e.WorkDir()
	cmd.Env = e.environ()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		e.t.Fatalf("stdin pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		e.t.Fatalf("start caretz: %v", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	res := &Result{t: e.t, Args: full}
	finish := func(err error) *Result {
		res.Stdout, res.Stderr = stdout.String(), stderr.String()
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		}
		return res
	}

	timeout := time.NewTimer(DefaultTimeout)
	defer timeout.Stop()
	poll := time.NewTicker(25 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-poll.C:
			if !done() {
				continue
			}
			_ = stdin.Close()
			select {
			case err := <-exited:
				return finish(err)
			case <-timeout.C:
				_ = cmd.Process.Kill()
				e.t.Fatalf("caretz did not exit after its input closed within %s\n%s", DefaultTimeout, finish(<-exited).Dump())
			}
		case err := <-exited:
			e.t.Fatalf("caretz exited (%v) before the awaited state was reached\n%s", err, finish(err).Dump())
		case <-timeout.C:
			_ = cmd.Process.Kill()
			e.t.Fatalf("the awaited state was not reached within %s\n%s", DefaultTimeout, finish(<-exited).Dump())
		}
	}
}

// RunUntilKilled starts caretz like Run, then kills it with SIGKILL once
// trigger closes, the way a crash or a closed laptop ends it: no cleanup runs.
// The test fails if caretz exits on its own first.
func (e *Env) RunUntilKilled(trigger <-chan struct{}, args ...string) *Result {
	e.t.Helper()
	full := append(append([]string{}, e.BaseArgs...), e.locationArgs()...)
	full = append(full, args...)
	cmd := exec.Command(binaryPath, full...)
	cmd.Dir = e.WorkDir()
	cmd.Env = e.environ()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		e.t.Fatalf("start caretz: %v", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	res := &Result{t: e.t, Args: full}

	timeout := time.NewTimer(DefaultTimeout)
	defer timeout.Stop()
	select {
	case <-trigger:
		_ = cmd.Process.Kill()
		<-exited //nolint:errcheck // killed on purpose; the exit error is expected
		res.Stdout, res.Stderr, res.ExitCode, res.Killed = stdout.String(), stderr.String(), -1, true
		return res
	case err := <-exited:
		res.Stdout, res.Stderr = stdout.String(), stderr.String()
		e.t.Fatalf("caretz exited (%v) before it could be killed\n%s", err, res.Dump())
	case <-timeout.C:
		_ = cmd.Process.Kill()
		<-exited //nolint:errcheck // killed on timeout; the exit error is expected
		res.Stdout, res.Stderr = stdout.String(), stderr.String()
		e.t.Fatalf("caretz never reached the point to kill it within %s\n%s", DefaultTimeout, res.Dump())
	}
	return res
}

// environ builds a minimal environment: no OPENAI_*/CARETZ_* settings from the
// developer's shell, and HOME pointing at the isolated home.
func (e *Env) environ() []string {
	env := []string{
		"HOME=" + e.Home,
		"PATH=" + os.Getenv("PATH"),
		"TMPDIR=" + os.TempDir(),
		"TERM=dumb",
		"NO_COLOR=1",
	}
	if v := os.Getenv("USER"); v != "" {
		env = append(env, "USER="+v)
	}
	return append(env, e.ExtraEnv...)
}

// WriteFile creates a file relative to the workspace.
func (e *Env) WriteFile(rel, content string) {
	e.t.Helper()
	path := filepath.Join(e.Workspace, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// ReadFile returns a workspace file's content, failing the test if it is missing.
func (e *Env) ReadFile(rel string) string {
	e.t.Helper()
	data, err := os.ReadFile(filepath.Join(e.Workspace, rel))
	if err != nil {
		e.t.Fatalf("read workspace file: %v", err)
	}
	return string(data)
}

// Success fails the test unless caretz exited 0.
func (r *Result) Success() *Result {
	r.t.Helper()
	if r.ExitCode != 0 {
		r.t.Fatalf("caretz exited %d\n%s", r.ExitCode, r.Dump())
	}
	return r
}

// Dump renders the run's arguments and output for failure messages.
func (r *Result) Dump() string {
	return fmt.Sprintf("args: %q\n--- stdout ---\n%s\n--- stderr ---\n%s", r.Args, r.Stdout, r.Stderr)
}
