package harness

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

// ACPClient drives `caretz acp` the way an editor does: JSON-RPC requests on
// caretz's stdin, responses and session updates read from its stdout.
type ACPClient struct {
	e      *Env
	args   []string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stderr lockedBuffer
	exited chan error

	mu     sync.Mutex
	lines  []map[string]any
	raw    strings.Builder
	nextID int
}

// StartACP starts `caretz acp` with the endpoint, workspace and config-root
// flags followed by args. Close ends it.
func (e *Env) StartACP(args ...string) *ACPClient {
	e.t.Helper()
	full := append([]string{"acp"}, e.BaseArgs...)
	full = append(full, e.locationArgs()...)
	full = append(full, args...)
	c := &ACPClient{e: e, args: full, exited: make(chan error, 1)}
	c.cmd = exec.Command(binaryPath, full...)
	c.cmd.Dir = e.WorkDir()
	c.cmd.Env = e.environ()
	c.cmd.Stderr = &c.stderr
	stdout, err := c.cmd.StdoutPipe()
	if err != nil {
		e.t.Fatalf("stdout pipe: %v", err)
	}
	if c.stdin, err = c.cmd.StdinPipe(); err != nil {
		e.t.Fatalf("stdin pipe: %v", err)
	}
	if err := c.cmd.Start(); err != nil {
		e.t.Fatalf("start caretz acp: %v", err)
	}
	read := make(chan struct{})
	go func() {
		defer close(read)
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			line := scanner.Bytes()
			var decoded map[string]any
			c.mu.Lock()
			c.raw.Write(line)
			c.raw.WriteByte('\n')
			if json.Unmarshal(line, &decoded) == nil {
				c.lines = append(c.lines, decoded)
			}
			c.mu.Unlock()
		}
	}()
	go func() {
		<-read
		c.exited <- c.cmd.Wait()
	}()
	// A scenario that failed before Close leaves caretz running; Kill on an
	// exited process is a harmless error.
	e.t.Cleanup(func() { _ = c.cmd.Process.Kill() })
	return c
}

// Send writes a JSON-RPC request and returns its id without waiting.
func (c *ACPClient) Send(method string, params any) float64 {
	c.e.t.Helper()
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.mu.Unlock()
	data, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		c.e.t.Fatal(err)
	}
	if _, err := c.stdin.Write(append(data, '\n')); err != nil {
		c.e.t.Fatalf("write %s to caretz acp: %v\n%s", method, err, c.dump())
	}
	return float64(id)
}

// Call sends a request and waits for its response, failing the test on a
// JSON-RPC error. It returns the result.
func (c *ACPClient) Call(method string, params any) map[string]any {
	c.e.t.Helper()
	resp := c.Response(c.Send(method, params))
	if resp["error"] != nil {
		c.e.t.Fatalf("caretz acp %s error: %v\n%s", method, resp["error"], c.dump())
	}
	result, _ := resp["result"].(map[string]any)
	return result
}

// Response waits for the response to request id.
func (c *ACPClient) Response(id float64) map[string]any {
	c.e.t.Helper()
	return c.waitFor(fmt.Sprintf("the response to request %v", id), func(line map[string]any) bool {
		_, notification := line["method"]
		return !notification && line["id"] == id
	})
}

// Update waits for a session/update of kind for which match (nil matches
// all) reports true, and returns its update object.
func (c *ACPClient) Update(kind string, match func(map[string]any) bool) map[string]any {
	c.e.t.Helper()
	line := c.waitFor(fmt.Sprintf("a %q update", kind), func(line map[string]any) bool {
		update := acpUpdate(line)
		return update != nil && update["sessionUpdate"] == kind && (match == nil || match(update))
	})
	return acpUpdate(line)
}

// Updates returns every session/update of kind received so far.
func (c *ACPClient) Updates(kind string) []map[string]any {
	var updates []map[string]any
	for _, line := range c.all() {
		if update := acpUpdate(line); update != nil && update["sessionUpdate"] == kind {
			updates = append(updates, update)
		}
	}
	return updates
}

// AgentText joins the text of every agent_message_chunk received so far:
// what an editor shows as the assistant's answer.
func (c *ACPClient) AgentText() string {
	return c.agentText("agent_message_chunk")
}

// AgentThought joins the reasoning text the editor received.
func (c *ACPClient) AgentThought() string {
	return c.agentText("agent_thought_chunk")
}

func (c *ACPClient) agentText(kind string) string {
	var b strings.Builder
	for _, update := range c.Updates(kind) {
		content, _ := update["content"].(map[string]any)
		if text, ok := content["text"].(string); ok {
			b.WriteString(text)
		}
	}
	return b.String()
}

// Close closes caretz's stdin, as an editor that quits does, and waits for
// it to exit. Stdout of the result is the agent's answer text.
func (c *ACPClient) Close() *Result {
	c.e.t.Helper()
	_ = c.stdin.Close()
	res := &Result{t: c.e.t, Args: c.args}
	select {
	case err := <-c.exited:
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		}
	case <-time.After(DefaultTimeout):
		_ = c.cmd.Process.Kill()
		<-c.exited //nolint:errcheck // killed on timeout; the exit error is expected
		c.e.t.Fatalf("caretz acp did not exit after its input closed\n%s", c.dump())
	}
	res.Stdout, res.Stderr = c.AgentText(), c.stderr.String()
	return res
}

func (c *ACPClient) all() []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.lines)
}

func (c *ACPClient) waitFor(what string, match func(map[string]any) bool) map[string]any {
	c.e.t.Helper()
	deadline := time.Now().Add(DefaultTimeout)
	seen := 0
	for time.Now().Before(deadline) {
		lines := c.all()
		for _, line := range lines[seen:] {
			if match(line) {
				return line
			}
		}
		seen = len(lines)
		select {
		case err := <-c.exited:
			c.exited <- err
			c.e.t.Fatalf("caretz acp exited (%v) while waiting for %s\n%s", err, what, c.dump())
		case <-time.After(10 * time.Millisecond):
		}
	}
	c.e.t.Fatalf("timed out waiting for %s\n%s", what, c.dump())
	return nil
}

func (c *ACPClient) dump() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return fmt.Sprintf("args: %q\n--- stdout ---\n%s\n--- stderr ---\n%s", c.args, c.raw.String(), c.stderr.String())
}

// lockedBuffer is a bytes.Buffer that caretz's stderr can be copied into
// while a failing test reads it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func acpUpdate(line map[string]any) map[string]any {
	if line["method"] != "session/update" {
		return nil
	}
	params, _ := line["params"].(map[string]any)
	update, _ := params["update"].(map[string]any)
	return update
}
