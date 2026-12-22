package story

import (
	"fmt"
	"strings"
	"time"
)

// Asks is the assistant asking the user a multiple-choice question with
// AskUser. The first option is the one it recommends.
func Asks(header, question string, options ...string) Part {
	opts := make([]map[string]any, len(options))
	for i, label := range options {
		opts[i] = map[string]any{"label": label}
	}
	if len(opts) > 0 {
		opts[0]["recommended"] = true
	}
	args := map[string]any{"questions": []map[string]any{{"header": header, "question": question, "options": opts}}}
	return toolPart("AskUser", args, fmt.Sprintf("asks %q with the options %s", question, quoteList(options)), nil, "the question")
}

// EditorReply is what the user does with a question caretz shows in their
// editor: pick options or dismiss it, at once or after a while.
type EditorReply struct {
	verb     string
	selected []string // nil dismisses
	delay    time.Duration
}

// Choose answers the question with the options labeled labels.
func Choose(labels ...string) EditorReply {
	return EditorReply{verb: "answer " + quoteList(labels), selected: labels}
}

// Dismiss closes the question without answering it.
func Dismiss() EditorReply {
	return EditorReply{verb: "dismiss the question"}
}

// After waits d before replying, as a user who stepped away does.
func (r EditorReply) After(d time.Duration) EditorReply {
	r.delay = d
	r.verb += " after " + d.String()
	return r
}

// AskFromEditor prompts caretz from an editor over the Agent Client Protocol,
// with any extra `caretz acp` flags. The editor declares it can show
// questions, but the scenario expects none.
func (w *When) AskFromEditor(prompt string, flags ...string) *When {
	w.s.t.Helper()
	w.s.record(phaseWhen, w.editorSentence(prompt, flags, ""), nil)
	w.runEditor(prompt, "", nil, flags)
	return w
}

// AskFromEditorInMode picks mode ("build" or "plan") in the editor's mode
// menu, then prompts caretz like AskFromEditor. A refused switch is recorded
// for Then().EditorRefused instead of failing the scenario.
func (w *When) AskFromEditorInMode(mode, prompt string, flags ...string) *When {
	w.s.t.Helper()
	w.s.record(phaseWhen, fmt.Sprintf("I switch my editor to %s mode and ", mode)+strings.TrimPrefix(w.editorSentence(prompt, flags, ""), "I "), nil)
	w.runEditor(prompt, mode, nil, flags)
	return w
}

// AskFromEditorAndAnswer prompts caretz from an editor like AskFromEditor,
// waits for the question caretz asks, and replies to it.
func (w *When) AskFromEditorAndAnswer(prompt string, reply EditorReply, flags ...string) *When {
	w.s.t.Helper()
	w.s.record(phaseWhen, w.editorSentence(prompt, flags, reply.verb), nil)
	w.runEditor(prompt, "", &reply, flags)
	return w
}

func (w *When) editorSentence(prompt string, flags []string, reply string) string {
	text := fmt.Sprintf("I ask caretz %q from my editor", prompt)
	if len(flags) > 0 {
		text += " with `caretz acp " + shellJoin(flags) + "`"
	}
	if reply != "" {
		text += " and " + reply
	}
	return text
}

func (w *When) runEditor(prompt, mode string, reply *EditorReply, flags []string) {
	w.s.t.Helper()
	client := w.s.Env.StartACP(w.s.expandAll(flags)...)
	client.Call("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}})
	session := client.Call("session/new", map[string]any{"cwd": w.s.Env.WorkDir(), "mcpServers": []any{}})
	sessionID, _ := session["sessionId"].(string)
	if mode != "" {
		resp := client.Response(client.Send("session/set_config_option", map[string]any{"sessionId": sessionID, "configId": "mode", "value": mode}))
		if rpcErr, ok := resp["error"].(map[string]any); ok {
			message, _ := rpcErr["message"].(string)
			w.s.editorErrors = append(w.s.editorErrors, message)
		}
	}
	promptID := client.Send("session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    []any{map[string]any{"type": "text", "text": prompt}},
		"_meta":     map[string]any{"caretz": map[string]any{"permissionKinds": []string{"question"}}},
	})
	if reply != nil {
		requested := client.Update("caretz/permission_requested", nil)
		w.s.editorQuestions = append(w.s.editorQuestions, editorQuestionText(requested)...)
		time.Sleep(reply.delay)
		params := map[string]any{"sessionId": sessionID, "requestId": requested["requestId"], "decision": "deny"}
		if reply.selected != nil {
			params["decision"] = "allow"
			params["answers"] = []any{map[string]any{"selected": reply.selected}}
		}
		client.Call("caretz/resolve_permission", params)
	}
	resp := client.Response(promptID)
	result, _ := resp["result"].(map[string]any)
	if result["stopReason"] != "end_turn" {
		w.s.t.Fatalf("story: the editor's prompt ended with %v, want end_turn", resp)
	}
	if reply == nil {
		for _, requested := range client.Updates("caretz/permission_requested") {
			w.s.t.Fatalf("story: caretz asked a question the scenario did not answer: %v", requested)
		}
	}
	w.s.Res = client.Close()
	w.s.editorThought = client.AgentThought()
}

func editorQuestionText(update map[string]any) []string {
	questions, _ := update["questions"].([]any)
	var texts []string
	for _, q := range questions {
		question, _ := q.(map[string]any)
		if text, ok := question["question"].(string); ok {
			texts = append(texts, text)
		}
	}
	return texts
}

// EditorThought checks the reasoning text caretz showed in the editor.
func (th *Then) EditorThought(m Matcher) *Then {
	th.s.t.Helper()
	th.assert("the thinking my editor showed", th.s.editorThought, m)
	return th
}

// EditorAsked checks the questions caretz showed in the editor.
func (th *Then) EditorAsked(m Matcher) *Then {
	th.s.t.Helper()
	th.assert("the question my editor showed", strings.Join(th.s.editorQuestions, "\n"), m)
	return th
}

// EditorRefused checks the errors caretz returned to the editor.
func (th *Then) EditorRefused(m Matcher) *Then {
	th.s.t.Helper()
	th.assert("the error my editor got", strings.Join(th.s.editorErrors, "\n"), m)
	return th
}

func quoteList(items []string) string {
	quoted := make([]string, len(items))
	for i, item := range items {
		quoted[i] = fmt.Sprintf("%q", item)
	}
	return strings.Join(quoted, ", ")
}
