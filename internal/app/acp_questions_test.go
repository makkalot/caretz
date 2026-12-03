package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
)

const askUserTestArgs = `{"questions":[` +
	`{"header":"Storage","question":"Which storage should the cache use?","options":[{"label":"SQLite","description":"One file","recommended":true},{"label":"Files"}]},` +
	`{"header":"Telemetry","question":"Which signals?","multi_select":true,"options":[{"label":"Metrics"},{"label":"Logs"},{"label":"Traces"}]}]}`

// askUserACPProvider calls AskUser on its first turn when the tool is
// offered, then finishes. It records whether AskUser was offered and the
// tool result it received.
type askUserACPProvider struct {
	mu      sync.Mutex
	calls   int
	offered []bool
	result  string
}

func (p *askUserACPProvider) Chat(systemPrompt string, messages []llm.Message, defs []llm.ToolDefinition, onDelta func(string)) (llm.Response, error) {
	return p.ChatContext(context.Background(), systemPrompt, messages, defs, onDelta)
}

func (p *askUserACPProvider) ChatContext(_ context.Context, _ string, messages []llm.Message, defs []llm.ToolDefinition, _ func(string)) (llm.Response, error) {
	offered := false
	for _, def := range defs {
		if def.Name == tools.AskUserToolName {
			offered = true
		}
	}
	p.mu.Lock()
	p.calls++
	p.offered = append(p.offered, offered)
	if last := messages[len(messages)-1]; last.Role == llm.RoleTool {
		p.result = last.Content
	}
	asked := p.result != ""
	p.mu.Unlock()
	if offered && !asked {
		call := llm.ToolCall{ID: "call-ask", Name: tools.AskUserToolName, Arguments: askUserTestArgs}
		return llm.Response{ToolCalls: []llm.ToolCall{call}, Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{call}}}, nil
	}
	return llm.Response{Content: "done", Message: llm.Message{Role: llm.RoleAssistant, Content: "done"}}, nil
}

func (p *askUserACPProvider) GetModel() string   { return "mock" }
func (p *askUserACPProvider) GetBaseURL() string { return "mock://test" }

func (p *askUserACPProvider) snapshot() ([]bool, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]bool(nil), p.offered...), p.result
}

// acpLineRecorder collects the server's output lines so a test can wait for
// one while the server keeps writing.
type acpLineRecorder struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	lines []map[string]any
}

func (r *acpLineRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf.Write(p)
	for {
		line, err := r.buf.ReadBytes('\n')
		if err != nil {
			r.buf.Write(line)
			return len(p), nil
		}
		var decoded map[string]any
		if json.Unmarshal(line, &decoded) == nil {
			r.lines = append(r.lines, decoded)
		}
	}
}

func (r *acpLineRecorder) all() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]map[string]any(nil), r.lines...)
}

func (r *acpLineRecorder) waitFor(t *testing.T, what string, match func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, line := range r.all() {
			if match(line) {
				return line
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s in %#v", what, r.all())
	return nil
}

func (r *acpLineRecorder) waitForUpdate(t *testing.T, kind string, match func(map[string]any) bool) map[string]any {
	t.Helper()
	line := r.waitFor(t, kind, func(line map[string]any) bool {
		update := acpLineUpdate(line)
		return update != nil && update["sessionUpdate"] == kind && (match == nil || match(update))
	})
	return acpLineUpdate(line)
}

func (r *acpLineRecorder) waitForResponse(t *testing.T, id float64) map[string]any {
	t.Helper()
	return r.waitFor(t, "response to request", func(line map[string]any) bool {
		_, isNotification := line["method"]
		return !isNotification && line["id"] == id
	})
}

func acpLineUpdate(line map[string]any) map[string]any {
	if line["method"] != "session/update" {
		return nil
	}
	params, _ := line["params"].(map[string]any)
	update, _ := params["update"].(map[string]any)
	return update
}

func acpQuestionMeta(update map[string]any) map[string]any {
	meta, _ := update["_meta"].(map[string]any)
	caretz, _ := meta["caretz"].(map[string]any)
	question, _ := caretz["question"].(map[string]any)
	return question
}

type acpQuestionHarness struct {
	server   *acpServer
	provider *askUserACPProvider
	out      *acpLineRecorder
	writer   *io.PipeWriter
	done     chan error
}

func startACPQuestionHarness(t *testing.T, disableAskUser bool) *acpQuestionHarness {
	t.Helper()
	tmp := t.TempDir()
	provider := &askUserACPProvider{}
	rt := newTestACPRuntime(t, tmp, provider)
	reader, writer := io.Pipe()
	h := &acpQuestionHarness{provider: provider, out: &acpLineRecorder{}, writer: writer, done: make(chan error, 1)}
	h.server = &acpServer{rt: rt, in: reader, out: h.out, sessions: map[string]*acpSession{}, disableAskUser: disableAskUser}
	go func() { h.done <- h.server.Serve(context.Background()) }()
	t.Cleanup(func() { _ = writer.Close() })
	writeRPC(t, writer, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	writeRPC(t, writer, `{"jsonrpc":"2.0","id":2,"method":"session/new","params":{"sessionId":"s1","cwd":`+quoteJSON(tmp)+`}}`)
	h.out.waitForResponse(t, 2)
	return h
}

func (h *acpQuestionHarness) send(t *testing.T, line string) {
	t.Helper()
	writeRPC(t, h.writer, line)
}

func (h *acpQuestionHarness) close(t *testing.T) {
	t.Helper()
	if err := h.writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-h.done; err != nil {
		t.Fatalf("Serve() error = %v", err)
	}
}

const questionPrompt = `{"jsonrpc":"2.0","id":3,"method":"session/prompt","params":{"sessionId":"s1","prompt":[{"type":"text","text":"cache"}],"_meta":{"caretz":{"permissionKinds":["question"]}}}}`

func TestACPAskUserAnsweredThroughResolvePermission(t *testing.T) {
	h := startACPQuestionHarness(t, false)
	initResult, _ := h.out.waitForResponse(t, 1)["result"].(map[string]any)
	if got, _ := json.Marshal(initResult["_meta"]); string(got) != `{"caretz":{"permissionKinds":["question"]}}` {
		t.Fatalf("initialize _meta = %s", got)
	}

	h.send(t, questionPrompt)
	requested := h.out.waitForUpdate(t, "caretz/permission_requested", nil)
	requestID, _ := requested["requestId"].(string)
	turnStarted := h.out.waitForUpdate(t, "caretz/turn_started", nil)
	if requested["kind"] != "question" || requested["toolCallId"] != "call-ask" || requested["turnId"] != turnStarted["turnId"] || requestID == "" {
		t.Fatalf("permission_requested = %#v", requested)
	}
	questions, _ := requested["questions"].([]any)
	second, _ := questions[1].(map[string]any)
	if len(questions) != 2 || second["multiSelect"] != true {
		t.Fatalf("questions = %#v", questions)
	}
	call := h.out.waitForUpdate(t, "tool_call", func(u map[string]any) bool { return u["toolCallId"] == "call-ask" })
	if meta := acpQuestionMeta(call); meta == nil || len(meta["questions"].([]any)) != 2 {
		t.Fatalf("tool_call _meta = %#v", call["_meta"])
	}

	// A client attaching now sees the question in the snapshot.
	h.send(t, `{"jsonrpc":"2.0","id":4,"method":"session/resume","params":{"sessionId":"s1"}}`)
	resumed, _ := h.out.waitForResponse(t, 4)["result"].(map[string]any)
	pending, _ := resumed["pendingPermissions"].([]any)
	if len(pending) != 1 || pending[0].(map[string]any)["requestId"] != requestID {
		t.Fatalf("pendingPermissions = %#v", resumed["pendingPermissions"])
	}

	h.send(t, `{"jsonrpc":"2.0","id":5,"method":"caretz/resolve_permission","params":{"sessionId":"s1","requestId":"`+requestID+`","decision":"allow","answers":[{"selected":["SQLite"]},{"selected":["Metrics","Logs"],"other":"traces too"}]}}`)
	if resp := h.out.waitForResponse(t, 5); resp["error"] != nil {
		t.Fatalf("resolve error = %#v", resp["error"])
	}
	resolved := h.out.waitForUpdate(t, "caretz/permission_resolved", nil)
	if got, _ := json.Marshal(resolved["answers"]); resolved["outcome"] != "answered" || string(got) != `[{"selected":["SQLite"]},{"other":"traces too","selected":["Metrics","Logs"]}]` {
		t.Fatalf("permission_resolved = %#v (answers %s)", resolved, got)
	}
	result := h.out.waitForUpdate(t, "tool_call_update", func(u map[string]any) bool {
		return u["toolCallId"] == "call-ask" && u["status"] == "completed"
	})
	if meta := acpQuestionMeta(result); meta["outcome"] != "answered" || meta["requestId"] != requestID || meta["answers"] == nil {
		t.Fatalf("tool result _meta = %#v", result["_meta"])
	}
	h.out.waitForResponse(t, 3)
	assertHasPromptStop(t, h.out.all(), "end_turn")
	if _, toolResult := h.provider.snapshot(); !strings.Contains(toolResult, "SQLite") || !strings.Contains(toolResult, `"traces too"`) {
		t.Fatalf("model saw %q", toolResult)
	}

	// History carries the same outcome on the tool call.
	before := len(h.out.all())
	h.send(t, `{"jsonrpc":"2.0","id":6,"method":"session/load","params":{"sessionId":"s1"}}`)
	h.out.waitForResponse(t, 6)
	var replayed map[string]any
	for _, line := range h.out.all()[before:] {
		if update := acpLineUpdate(line); update != nil && update["sessionUpdate"] == "tool_call_update" && update["toolCallId"] == "call-ask" {
			replayed = update
		}
	}
	if meta := acpQuestionMeta(replayed); meta["outcome"] != "answered" || meta["answers"] == nil {
		t.Fatalf("replayed tool result = %#v", replayed)
	}
	// The question shares _meta.caretz with the event time, live and replayed.
	for name, update := range map[string]map[string]any{"live call": call, "live result": result, "replayed result": replayed} {
		meta, _ := update["_meta"].(map[string]any)
		caretz, _ := meta["caretz"].(map[string]any)
		if caretz["timestamp"] == nil || caretz["question"] == nil {
			t.Fatalf("%s _meta.caretz = %#v", name, caretz)
		}
	}
	h.close(t)
}

func TestACPResolvePermissionRejectsBadRequests(t *testing.T) {
	h := startACPQuestionHarness(t, false)
	h.send(t, questionPrompt)
	requested := h.out.waitForUpdate(t, "caretz/permission_requested", nil)
	requestID, _ := requested["requestId"].(string)

	cases := []struct {
		params string
		code   float64
	}{
		{`"requestId":"missing","decision":"deny"`, acpErrPermissionNotPending},
		{`"requestId":"` + requestID + `","decision":"allow_session"`, -32602},
		{`"requestId":"` + requestID + `","decision":"allow"`, -32602},
		{`"requestId":"` + requestID + `","decision":"allow","answers":[{"selected":["SQLite"]}]`, -32602},
		{`"requestId":"` + requestID + `","decision":"allow","answers":[{"selected":["SQLite","Files"]},{"other":"x"}]`, -32602},
		{`"requestId":"` + requestID + `","decision":"allow","answers":[{"selected":["Redis"]},{"other":"x"}]`, -32602},
		{`"requestId":"` + requestID + `","decision":"allow","answers":[{"selected":[]},{"other":"x"}]`, -32602},
		{`"requestId":"` + requestID + `","decision":"deny","answers":[]`, -32602},
	}
	for i, tc := range cases {
		id := float64(10 + i)
		h.send(t, `{"jsonrpc":"2.0","id":`+jsonNumber(id)+`,"method":"caretz/resolve_permission","params":{"sessionId":"s1",`+tc.params+`}}`)
		errValue, _ := h.out.waitForResponse(t, id)["error"].(map[string]any)
		if errValue["code"] != tc.code {
			t.Fatalf("case %d (%s): error = %#v, want code %v", i, tc.params, errValue, tc.code)
		}
	}

	h.send(t, `{"jsonrpc":"2.0","id":30,"method":"caretz/resolve_permission","params":{"sessionId":"s1","requestId":"`+requestID+`","decision":"deny"}}`)
	if resp := h.out.waitForResponse(t, 30); resp["error"] != nil {
		t.Fatalf("dismiss error = %#v", resp["error"])
	}
	resolved := h.out.waitForUpdate(t, "caretz/permission_resolved", nil)
	if resolved["outcome"] != "dismissed" || resolved["answers"] != nil {
		t.Fatalf("permission_resolved = %#v", resolved)
	}
	// The first answer wins; a second one finds nothing pending.
	h.send(t, `{"jsonrpc":"2.0","id":31,"method":"caretz/resolve_permission","params":{"sessionId":"s1","requestId":"`+requestID+`","decision":"deny"}}`)
	errValue, _ := h.out.waitForResponse(t, 31)["error"].(map[string]any)
	if errValue["code"] != float64(acpErrPermissionNotPending) {
		t.Fatalf("second resolve error = %#v", errValue)
	}
	h.out.waitForResponse(t, 3)
	if _, toolResult := h.provider.snapshot(); !strings.Contains(toolResult, "dismissed") {
		t.Fatalf("model saw %q", toolResult)
	}
	h.close(t)
}

func TestACPCancelEndsPendingQuestion(t *testing.T) {
	h := startACPQuestionHarness(t, false)
	h.send(t, questionPrompt)
	h.out.waitForUpdate(t, "caretz/permission_requested", nil)
	h.send(t, `{"jsonrpc":"2.0","id":4,"method":"session/cancel","params":{"sessionId":"s1"}}`)
	resolved := h.out.waitForUpdate(t, "caretz/permission_resolved", nil)
	if resolved["outcome"] != "cancelled" {
		t.Fatalf("permission_resolved = %#v", resolved)
	}
	h.out.waitForResponse(t, 3)
	assertHasPromptStop(t, h.out.all(), "cancelled")
	h.send(t, `{"jsonrpc":"2.0","id":5,"method":"session/resume","params":{"sessionId":"s1"}}`)
	resumed, _ := h.out.waitForResponse(t, 5)["result"].(map[string]any)
	if pending, _ := resumed["pendingPermissions"].([]any); len(pending) != 0 {
		t.Fatalf("pendingPermissions after cancel = %#v", pending)
	}
	h.close(t)
}

func TestACPAskUserOfferedOnlyWhenDeclaredAndEnabled(t *testing.T) {
	cases := []struct {
		name     string
		disabled bool
		prompt   string
	}{
		{"undeclared", false, `{"jsonrpc":"2.0","id":3,"method":"session/prompt","params":{"sessionId":"s1","prompt":[{"type":"text","text":"cache"}]}}`},
		{"other kind", false, `{"jsonrpc":"2.0","id":3,"method":"session/prompt","params":{"sessionId":"s1","prompt":[{"type":"text","text":"cache"}],"_meta":{"caretz":{"permissionKinds":["bash"]}}}}`},
		{"disabled", true, questionPrompt},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := startACPQuestionHarness(t, tc.disabled)
			h.send(t, tc.prompt)
			h.out.waitForResponse(t, 3)
			assertHasPromptStop(t, h.out.all(), "end_turn")
			offered, _ := h.provider.snapshot()
			for _, o := range offered {
				if o {
					t.Fatal("AskUser was offered")
				}
			}
			if tc.disabled {
				initResult, _ := h.out.waitForResponse(t, 1)["result"].(map[string]any)
				if got, _ := json.Marshal(initResult["_meta"]); string(got) != `{"caretz":{"permissionKinds":[]}}` {
					t.Fatalf("initialize _meta = %s", got)
				}
			}
			h.close(t)
		})
	}
}

// A bot chat runs on a peer bot's server; the user prompting it can still be
// asked. Turns a peer message starts never ask, since no prompt declared it.
func TestACPPeerBotServerOffersQuestionsToPrompts(t *testing.T) {
	server := &acpServer{peer: &peerLaunch{}}
	declared := acpCaretzMeta{}
	declared.Caretz.PermissionKinds = []string{acpPermissionKindQuestion}
	if !server.questionsOffered(declared) {
		t.Fatal("peer bot server did not offer AskUser to a prompt that declared questions")
	}
	if server.questionsOffered(acpCaretzMeta{}) {
		t.Fatal("peer bot server offered AskUser to a turn that declared nothing")
	}
	server.disableAskUser = true
	if server.questionsOffered(declared) {
		t.Fatal("disable_ask_user did not turn AskUser off for a peer bot")
	}
}

func TestACPQuestionOutcomeTreatsRecoveryAsCancelled(t *testing.T) {
	for decision, want := range map[string]string{
		eventing.PermissionDecisionAllow:     "answered",
		eventing.PermissionDecisionDeny:      "dismissed",
		eventing.PermissionDecisionCancelled: "cancelled",
		eventing.PermissionDecisionExpired:   "cancelled",
	} {
		if got := acpQuestionOutcome(eventing.PermissionResolution{Decision: decision}); got != want {
			t.Fatalf("outcome(%s) = %s, want %s", decision, got, want)
		}
	}
}

func jsonNumber(v float64) string {
	data, _ := json.Marshal(v)
	return string(data)
}
