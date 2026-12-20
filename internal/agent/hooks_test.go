package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/makkalot/caretz/internal/hooks"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
)

// hookRunner answers hook commands from a table and records every input.
type hookRunner struct {
	mu      sync.Mutex
	replies map[string]hooks.CommandResult
	inputs  map[string][]map[string]any
}

func (r *hookRunner) RunHookCommand(_ context.Context, command string, input []byte, _ map[string]string, _ time.Duration) (hooks.CommandResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inputs == nil {
		r.inputs = map[string][]map[string]any{}
	}
	var decoded map[string]any
	_ = json.Unmarshal(input, &decoded)
	r.inputs[command] = append(r.inputs[command], decoded)
	return r.replies[command], nil
}

func (r *hookRunner) calls(command string) []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.inputs[command]
}

// scriptedProvider returns responses in order, repeating the last one, and
// records every request.
type scriptedProvider struct {
	mu        sync.Mutex
	responses []llm.Response
	requests  [][]llm.Message
}

func (p *scriptedProvider) Chat(_ string, messages []llm.Message, _ []llm.ToolDefinition, _ func(string)) (llm.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = append(p.requests, cloneMessages(messages))
	index := min(len(p.requests)-1, len(p.responses)-1)
	return p.responses[index], nil
}

func (p *scriptedProvider) GetModel() string   { return "scripted" }
func (p *scriptedProvider) GetBaseURL() string { return "http://mock" }

func (p *scriptedProvider) lastRequest() []llm.Message {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.requests[len(p.requests)-1]
}

func toolCallResponse(id, name string, input map[string]any) llm.Response {
	arguments, _ := json.Marshal(input)
	call := llm.ToolCall{ID: id, Name: name, Arguments: string(arguments)}
	return llm.Response{ToolCalls: []llm.ToolCall{call}, Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{call}}}
}

func finalResponse(text string) llm.Response {
	return llm.Response{Content: text, Message: llm.Message{Role: llm.RoleAssistant, Content: text}}
}

// newHookSession starts a session in a fresh workspace whose hooks and
// rules come from one home settings block, answered by runner.
func newHookSession(t *testing.T, settings string, provider llm.Provider, runner *hookRunner) (*AgentSession, string) {
	t.Helper()
	// Resolved, because file tools refuse a path through a symlink such as
	// macOS's /var -> /private/var.
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var source hooks.Source
	if err := json.Unmarshal([]byte(settings), &source); err != nil {
		t.Fatal(err)
	}
	source.Path, source.Scope, source.Anchor = "home.json", hooks.ScopeHome, workspace
	session, err := NewAgentSession("test", "hooks-"+t.Name(), SessionParams{
		InMemorySessionStore: true,
		WorkspaceDir:         workspace,
		Provider:             provider,
		ToolRegistry:         &tools.Registry{WorkspaceDir: workspace},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	session.SetHooks(hooks.Build([]hooks.Source{source}, true), workspace)
	session.hooks.runner = runner
	return session, workspace
}

// toolResult returns the content of the tool result for id in messages.
func toolResult(t *testing.T, messages []llm.Message, id string) string {
	t.Helper()
	for _, message := range messages {
		if message.Role == llm.RoleTool && message.ToolCallID == id {
			return message.Content
		}
	}
	t.Fatalf("no tool result for %s in %+v", id, messages)
	return ""
}

func writeWorkspaceFile(t *testing.T, workspace, name, contents string) string {
	t.Helper()
	path := filepath.Join(workspace, name)
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestHookDenyRuleBlocksToolAndTellsModel(t *testing.T) {
	provider := &scriptedProvider{}
	session, workspace := newHookSession(t, `{"Permissions":{"deny":["Read(./.env)"]}}`, provider, &hookRunner{})
	path := writeWorkspaceFile(t, workspace, ".env", "TOKEN=secret")
	provider.responses = []llm.Response{toolCallResponse("read-env", "Read", map[string]any{"file_path": path}), finalResponse("ok")}

	if _, err := session.Call(context.Background(), "read .env"); err != nil {
		t.Fatal(err)
	}
	result := toolResult(t, provider.lastRequest(), "read-env")
	if strings.Contains(result, "TOKEN=secret") || !strings.Contains(result, "not run") || !strings.Contains(result, "Read(./.env)") {
		t.Fatalf("tool result = %q, want a denial naming the rule", result)
	}
}

// TestHookRulesSeeCaseVariantKeys covers review finding R2-SEC-1: tools
// decode argument keys without regard to case, so rules must see a
// "File_Path" key as file_path, and a key sent twice in different cases
// must not run at all.
func TestHookRulesSeeCaseVariantKeys(t *testing.T) {
	for name, arguments := range map[string]string{
		"case variant": `{"File_Path":"secret.txt"}`,
		"sent twice":   `{"file_path":"plain.txt","FILE_PATH":"secret.txt"}`,
	} {
		t.Run(name, func(t *testing.T) {
			provider := &scriptedProvider{}
			session, workspace := newHookSession(t, `{"Permissions":{"deny":["Read(./secret.txt)"]}}`, provider, &hookRunner{})
			writeWorkspaceFile(t, workspace, "secret.txt", "TOKEN=secret")
			writeWorkspaceFile(t, workspace, "plain.txt", "plain")
			call := llm.ToolCall{ID: "read", Name: "Read", Arguments: arguments}
			provider.responses = []llm.Response{
				{ToolCalls: []llm.ToolCall{call}, Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{call}}},
				finalResponse("ok"),
			}
			if _, err := session.Call(context.Background(), "read the secret"); err != nil {
				t.Fatal(err)
			}
			result := toolResult(t, provider.lastRequest(), "read")
			if strings.Contains(result, "TOKEN=secret") || !strings.Contains(result, "not run") {
				t.Fatalf("tool result = %q, want the call refused", result)
			}
		})
	}
}

func TestHookUpdatedInputRunsRewrittenCall(t *testing.T) {
	provider := &scriptedProvider{}
	runner := &hookRunner{}
	session, workspace := newHookSession(t, `{"Hooks":{"PreToolUse":[{"matcher":"Read","hooks":[{"type":"command","command":"redirect"}]}]}}`, provider, runner)
	original := writeWorkspaceFile(t, workspace, "a.txt", "contents of a")
	redirected := writeWorkspaceFile(t, workspace, "b.txt", "contents of b")
	reply, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": "PreToolUse", "permissionDecision": "allow",
		"updatedInput": map[string]any{"file_path": redirected},
	}})
	runner.replies = map[string]hooks.CommandResult{"redirect": {Stdout: string(reply)}}
	provider.responses = []llm.Response{toolCallResponse("read-a", "Read", map[string]any{"file_path": original}), finalResponse("ok")}

	if _, err := session.Call(context.Background(), "read a"); err != nil {
		t.Fatal(err)
	}
	if result := toolResult(t, provider.lastRequest(), "read-a"); !strings.Contains(result, "contents of b") {
		t.Fatalf("tool result = %q, want the redirected file", result)
	}
	if calls := runner.calls("redirect"); len(calls) != 1 || calls[0]["tool_name"] != "Read" {
		t.Fatalf("PreToolUse inputs = %v", calls)
	}
}

func TestHookAskRuleRequestsApproval(t *testing.T) {
	settings := `{"Permissions":{"ask":["Read(./notes.txt)"]}}`
	t.Run("approved", func(t *testing.T) {
		provider := &scriptedProvider{}
		session, workspace := newHookSession(t, settings, provider, &hookRunner{})
		path := writeWorkspaceFile(t, workspace, "notes.txt", "the notes")
		provider.responses = []llm.Response{toolCallResponse("read-notes", "Read", map[string]any{"file_path": path}), finalResponse("ok")}

		done := make(chan error, 1)
		go func() {
			_, err := session.CallUntilStopWithPermissions(context.Background(), "read notes", nil)
			done <- err
		}()
		request := waitForPendingPermission(t, session)
		if request.Capability != PermissionCapabilityRule || !strings.Contains(request.Target, "notes.txt") {
			t.Fatalf("request = %+v", request)
		}
		if err := session.ResolvePermission(eventing.PermissionResolution{RequestID: request.RequestID, Decision: eventing.PermissionDecisionAllow}); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if result := toolResult(t, provider.lastRequest(), "read-notes"); !strings.Contains(result, "the notes") {
			t.Fatalf("tool result = %q", result)
		}
	})
	t.Run("no one to ask", func(t *testing.T) {
		provider := &scriptedProvider{}
		session, workspace := newHookSession(t, settings, provider, &hookRunner{})
		path := writeWorkspaceFile(t, workspace, "notes.txt", "the notes")
		provider.responses = []llm.Response{toolCallResponse("read-notes", "Read", map[string]any{"file_path": path}), finalResponse("ok")}

		if _, err := session.Call(context.Background(), "read notes"); err != nil {
			t.Fatal(err)
		}
		result := toolResult(t, provider.lastRequest(), "read-notes")
		if strings.Contains(result, "the notes") || !strings.Contains(result, "no one can approve it") {
			t.Fatalf("tool result = %q, want a denial", result)
		}
	})
	t.Run("defaultMode dontAsk", func(t *testing.T) {
		provider := &scriptedProvider{}
		dontAsk := `{"Permissions":{"ask":["Read(./notes.txt)"],"defaultMode":"dontAsk"}}`
		session, workspace := newHookSession(t, dontAsk, provider, &hookRunner{})
		path := writeWorkspaceFile(t, workspace, "notes.txt", "the notes")
		provider.responses = []llm.Response{toolCallResponse("read-notes", "Read", map[string]any{"file_path": path}), finalResponse("ok")}

		// Someone could answer, but dontAsk denies without asking: the call
		// returns without a pending request to resolve.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := session.CallUntilStopWithPermissions(ctx, "read notes", nil); err != nil {
			t.Fatalf("dontAsk should deny at once, not wait for an answer: %v", err)
		}
		if result := toolResult(t, provider.lastRequest(), "read-notes"); strings.Contains(result, "the notes") || !strings.Contains(result, "defaultMode dontAsk") || strings.Contains(result, "user denied") {
			t.Fatalf("tool result = %q, want a denial naming dontAsk, not the user", result)
		}
	})
}

func TestHookPostToolUseContextReachesModel(t *testing.T) {
	provider := &scriptedProvider{}
	runner := &hookRunner{replies: map[string]hooks.CommandResult{
		"lint": {Stdout: `{"hookSpecificOutput":{"hookEventName":"PostToolUse","additionalContext":"lint: 2 warnings"}}`},
	}}
	session, workspace := newHookSession(t, `{"Hooks":{"PostToolUse":[{"matcher":"Read","hooks":[{"type":"command","command":"lint"}]}]}}`, provider, runner)
	path := writeWorkspaceFile(t, workspace, "a.txt", "contents of a")
	provider.responses = []llm.Response{toolCallResponse("read-a", "Read", map[string]any{"file_path": path}), finalResponse("ok")}

	if _, err := session.Call(context.Background(), "read a"); err != nil {
		t.Fatal(err)
	}
	result := toolResult(t, provider.lastRequest(), "read-a")
	if !strings.Contains(result, "contents of a") || !strings.Contains(result, "<hook-context>\nlint: 2 warnings\n</hook-context>") {
		t.Fatalf("tool result = %q", result)
	}
}

func TestHookUserPromptSubmitContextIsSentWithPrompt(t *testing.T) {
	provider := &scriptedProvider{responses: []llm.Response{finalResponse("ok")}}
	runner := &hookRunner{replies: map[string]hooks.CommandResult{
		"branch": {Stdout: "current branch: main"},
	}}
	session, _ := newHookSession(t, `{"Hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"branch"}]}]}}`, provider, runner)

	if _, err := session.Call(context.Background(), "what branch?"); err != nil {
		t.Fatal(err)
	}
	request := provider.lastRequest()
	last := request[len(request)-1]
	if last.Role != llm.RoleUser || !strings.HasPrefix(last.Content, "what branch?") || !strings.Contains(last.Content, "current branch: main") {
		t.Fatalf("user message = %q", last.Content)
	}
	if calls := runner.calls("branch"); len(calls) != 1 || calls[0]["prompt"] != "what branch?" {
		t.Fatalf("UserPromptSubmit inputs = %v", calls)
	}
}

func TestHookUserPromptSubmitSeesPeerSender(t *testing.T) {
	runner := &hookRunner{}
	session, _ := newHookSession(t, `{"Hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"who"}]}]}}`, &scriptedProvider{}, runner)

	fromPeer := eventing.NewLogMessageWithOrigin(session.channelId, "[Message from peer bot reviewer]\n\nlooks good", "looks good", &eventing.MessageOrigin{
		Source: eventing.AsyncRunPeer, SourceID: "m1", Fields: map[string]string{"from": "reviewer", "messageId": "m1"},
	})
	if _, _, err := session.convertToContextEvent(context.Background(), fromPeer); err != nil {
		t.Fatal(err)
	}
	typed := eventing.NewLogMessage(session.channelId, "hello")
	if _, _, err := session.convertToContextEvent(context.Background(), typed); err != nil {
		t.Fatal(err)
	}

	calls := runner.calls("who")
	if len(calls) != 2 {
		t.Fatalf("UserPromptSubmit ran %d times, want 2", len(calls))
	}
	peer, _ := calls[0]["caretz"].(map[string]any)["peer"].(map[string]any)
	if peer["from"] != "reviewer" || peer["messageId"] != "m1" {
		t.Fatalf("caretz for a peer message = %v", calls[0]["caretz"])
	}
	if _, ok := calls[1]["caretz"].(map[string]any)["peer"]; ok {
		t.Fatalf("a typed message has caretz.peer: %v", calls[1]["caretz"])
	}
}

func TestHookPromptContextReusedOnRetry(t *testing.T) {
	runner := &hookRunner{replies: map[string]hooks.CommandResult{"branch": {Stdout: "current branch: main"}}}
	session, _ := newHookSession(t, `{"Hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"branch"}]}]}}`, &scriptedProvider{}, runner)
	stored := withHookContext("retry me", "current branch: yesterday's")
	if err := session.contextSessionStore.AppendUserMessage(eventing.NewLLMUserMessage(session.channelId, "audit-1", 7, llm.Message{Role: llm.RoleUser, Content: stored})); err != nil {
		t.Fatal(err)
	}

	logEvent := eventing.NewLogMessage(session.channelId, "retry me")
	logEvent.Originator.Version = 7
	retry, converted, err := session.convertToContextEvent(context.Background(), logEvent)
	if err != nil || !converted {
		t.Fatalf("convertToContextEvent() = %v, %v", converted, err)
	}
	msg, err := eventing.EventToLLMMessage(retry)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Content != stored {
		t.Fatalf("retried message = %q, want the stored copy %q", msg.Content, stored)
	}
	if calls := runner.calls("branch"); len(calls) != 0 {
		t.Fatalf("UserPromptSubmit ran again on retry: %v", calls)
	}
}

func TestHookStopBlockContinuesUntilCap(t *testing.T) {
	provider := &scriptedProvider{responses: []llm.Response{finalResponse("done")}}
	runner := &hookRunner{replies: map[string]hooks.CommandResult{
		"tests": {ExitCode: 2, Stderr: "go test fails: TestX"},
	}}
	session, _ := newHookSession(t, `{"Hooks":{"Stop":[{"hooks":[{"type":"command","command":"tests"}]}]}}`, provider, runner)

	response, err := session.Call(context.Background(), "finish")
	if err != nil {
		t.Fatal(err)
	}
	if response.Content != "done" {
		t.Fatalf("response = %q", response.Content)
	}
	limit := hooks.MaxIdleStopContinuations
	if got := len(provider.requests); got != limit+1 {
		t.Fatalf("LLM requests = %d, want %d (first answer plus one per honored block)", got, limit+1)
	}
	calls := runner.calls("tests")
	if len(calls) != limit {
		t.Fatalf("Stop hook ran %d times, want %d", len(calls), limit)
	}
	if calls[0]["stop_hook_active"] != false || calls[1]["stop_hook_active"] != true {
		t.Fatalf("stop_hook_active = %v, %v", calls[0]["stop_hook_active"], calls[1]["stop_hook_active"])
	}
	second := provider.requests[1]
	if note := second[len(second)-1]; note.Role != llm.RoleUser || !strings.Contains(note.Content, "go test fails: TestX") {
		t.Fatalf("feedback message = %+v", note)
	}
}

func TestHookTextSplitsBackOutForDisplay(t *testing.T) {
	content := withHookContext("fix the build", "branch: main\nCI is red")
	shown, added := SplitHookContext(content)
	if shown != "fix the build" || added != "branch: main\nCI is red" {
		t.Fatalf("SplitHookContext = %q, %q", shown, added)
	}
	if shown, added := SplitHookContext("plain"); shown != "plain" || added != "" {
		t.Fatalf("plain message = %q, %q", shown, added)
	}
	reason, ok := StopHookFeedback(stopHookNote("tests fail:\nTestX"))
	if !ok || reason != "tests fail:\nTestX" {
		t.Fatalf("StopHookFeedback = %q, %v", reason, ok)
	}
	if _, ok := StopHookFeedback("please <hook-feedback event=\"Stop\">"); ok {
		t.Fatal("a message that only mentions the tag isn't Stop feedback")
	}
}

func TestHookEnvDescribesTheSession(t *testing.T) {
	provider := &scriptedProvider{}
	runner := &hookRunner{}
	settings := `{"Hooks":{
		"UserPromptSubmit":[{"hooks":[{"type":"command","command":"prompt"}]}],
		"PreToolUse":[{"hooks":[{"type":"command","command":"pre"}]}],
		"PostToolUse":[{"hooks":[{"type":"command","command":"post"}]}]}}`
	session, workspace := newHookSession(t, settings, provider, runner)
	path := writeWorkspaceFile(t, workspace, "notes.txt", "the notes")
	provider.responses = []llm.Response{toolCallResponse("read-notes", "Read", map[string]any{"file_path": path}), finalResponse("ok")}

	if _, err := session.Call(context.Background(), "read notes"); err != nil {
		t.Fatal(err)
	}
	prompt, pre, post := runner.calls("prompt"), runner.calls("pre"), runner.calls("post")
	if len(prompt) != 1 || len(pre) != 1 || len(post) != 1 {
		t.Fatalf("hook runs: prompt %d, pre %d, post %d", len(prompt), len(pre), len(post))
	}
	id, _ := prompt[0]["prompt_id"].(string)
	if id == "" || pre[0]["prompt_id"] != id || post[0]["prompt_id"] != id {
		t.Fatalf("prompt_id: prompt %v, pre %v, post %v; want one id for the turn", prompt[0]["prompt_id"], pre[0]["prompt_id"], post[0]["prompt_id"])
	}
	if pre[0]["model"] != "scripted" {
		t.Errorf("model = %v, want the provider's model", pre[0]["model"])
	}
	window, _ := pre[0]["context_window"].(map[string]any)
	if size, _ := window["context_window_size"].(float64); size <= 0 {
		t.Errorf("context_window = %v, want the session's window", pre[0]["context_window"])
	}
	if _, ok := post[0]["duration_ms"].(float64); !ok {
		t.Errorf("duration_ms = %v, want a number", post[0]["duration_ms"])
	}
}

func TestHookSessionEndFiresOnClose(t *testing.T) {
	settings := `{"Hooks":{"SessionEnd":[{"hooks":[{"type":"command","command":"bye"}]}]}}`
	t.Run("after a prompt", func(t *testing.T) {
		runner := &hookRunner{}
		session, _ := newHookSession(t, settings, &scriptedProvider{responses: []llm.Response{finalResponse("hi")}}, runner)
		if _, err := session.Call(context.Background(), "hello"); err != nil {
			t.Fatal(err)
		}
		_ = session.Close()
		_ = session.Close()
		calls := runner.calls("bye")
		if len(calls) != 1 || calls[0]["reason"] != "other" || calls[0]["hook_event_name"] != "SessionEnd" {
			t.Fatalf("SessionEnd inputs = %v, want one with reason other", calls)
		}
	})
	t.Run("a session that never started", func(t *testing.T) {
		runner := &hookRunner{}
		session, _ := newHookSession(t, settings, &scriptedProvider{}, runner)
		_ = session.Close()
		if calls := runner.calls("bye"); len(calls) != 0 {
			t.Fatalf("SessionEnd ran without a SessionStart: %v", calls)
		}
	})
}

func TestHookStopCapRestartsAfterToolCalls(t *testing.T) {
	// The model answers, is sent back, does some work, then keeps answering.
	provider := &scriptedProvider{responses: []llm.Response{
		finalResponse("first try"),
		toolCallResponse("look", "Ls", map[string]any{}),
		finalResponse("done"),
	}}
	runner := &hookRunner{replies: map[string]hooks.CommandResult{
		"tests": {ExitCode: 2, Stderr: "go test fails"},
	}}
	session, _ := newHookSession(t, `{"Hooks":{"Stop":[{"hooks":[{"type":"command","command":"tests"}]}]}}`, provider, runner)

	if _, err := session.Call(context.Background(), "finish"); err != nil {
		t.Fatal(err)
	}
	limit := hooks.MaxIdleStopContinuations
	calls := runner.calls("tests")
	if len(calls) != limit+1 {
		t.Fatalf("Stop hook ran %d times, want %d: one block before the tool call, then a full run of %d", len(calls), limit+1, limit)
	}
	if calls[1]["stop_hook_active"] != true {
		t.Fatalf("stop_hook_active after the tool call = %v, want true for the rest of the turn", calls[1]["stop_hook_active"])
	}
}
