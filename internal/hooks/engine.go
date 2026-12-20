package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// CommandResult is what one hook command produced.
type CommandResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// CommandRunner runs a hook command with input on its stdin. Caretz runs hook
// commands in the session's sandbox, never directly on the host.
type CommandRunner interface {
	RunHookCommand(ctx context.Context, command string, input []byte, env map[string]string, timeout time.Duration) (CommandResult, error)
}

// Env describes the session a hook runs for.
type Env struct {
	SessionID      string
	TranscriptPath string
	Cwd            string
	ProjectDir     string
	Home           string
	PermissionMode string
	// AgentType names the subagent or peer bot the session runs as.
	AgentType string
	AgentID   string
	// PromptID identifies the user message the current turn answers.
	PromptID string
	// Model, Effort and ContextWindow describe the model the session runs
	// on; hooks see them as model, effort.level and
	// context_window.context_window_size. Empty or 0 leaves a field out.
	Model         string
	Effort        string
	ContextWindow int
	// Peer describes the peer bot whose message started this prompt (from,
	// messageId, and for a reply inReplyTo and status); hooks see it as
	// caretz.peer. Empty for a message a person typed.
	Peer   map[string]string
	Runner CommandRunner
	// Notify shows a message to the user, not the model.
	Notify func(string)
	// Logf records hook activity in the debug log.
	Logf func(format string, args ...any)
	// Ran, when set, gets one line per hook command that ran, such as
	// "PreToolUse guard.sh: exit 0, 12ms", for a client to show.
	Ran func(string)
}

func (e Env) notify(format string, args ...any) {
	if e.Notify != nil {
		e.Notify(fmt.Sprintf(format, args...))
	}
}

func (e Env) logf(format string, args ...any) {
	if e.Logf != nil {
		e.Logf(format, args...)
	}
}

// MaxOutputChars caps hook text that reaches the model, as Claude Code does.
const MaxOutputChars = 10000

const (
	defaultTimeout      = 600 * time.Second
	promptSubmitTimeout = 30 * time.Second
)

// MaxIdleStopContinuations is how many Stop blocks in a row, with no tool
// call between them, a turn honors before it ends anyway. A model that
// answers again without a tool call has changed nothing a check could see,
// so a third identical block would only spend another request; a tool call
// starts the count again.
const MaxIdleStopContinuations = 2

// caretzInfo is the caretz field of a hook's input, so a script can tell
// which client runs it. toolName is the caretz tool name, if any.
func (p *Policy) caretzInfo(toolName string) map[string]any {
	version := p.Version
	if version == "" {
		version = "dev"
	}
	info := map[string]any{"version": version}
	if toolName != "" {
		info["tool_name"] = toolName
	}
	return info
}

// outcome is the merged reply of every handler run for one event.
type outcome struct {
	decision          Decision
	reason            string
	updatedInput      map[string]any
	additionalContext []string
	block             bool
	blockReason       []string
	stop              bool
	stopReason        string
	updatedOutput     *string
	plainContext      []string
}

// handlerReply is one handler's parsed output.
type handlerReply struct {
	Continue           *bool           `json:"continue"`
	StopReason         string          `json:"stopReason"`
	SystemMessage      string          `json:"systemMessage"`
	Decision           string          `json:"decision"`
	Reason             string          `json:"reason"`
	HookSpecificOutput json.RawMessage `json:"hookSpecificOutput"`
}

type specificOutput struct {
	HookEventName            string          `json:"hookEventName"`
	PermissionDecision       string          `json:"permissionDecision"`
	PermissionDecisionReason string          `json:"permissionDecisionReason"`
	UpdatedInput             map[string]any  `json:"updatedInput"`
	AdditionalContext        string          `json:"additionalContext"`
	UpdatedToolOutput        json.RawMessage `json:"updatedToolOutput"`
}

// run runs every handler for event whose matcher matches target and, on
// tool events, whose if rule matches call. Handlers run in parallel; their
// replies merge in config order.
func (p *Policy) run(ctx context.Context, env Env, event Event, target string, call *Call, payload map[string]any) outcome {
	var selected []boundHandler
	for _, handler := range p.hooks[event] {
		// A tool matcher may name the tool by its caretz or Claude name.
		matched := handler.match(target) || call != nil && matchesAnyName(handler.match, call.Tool)
		if !matched {
			continue
		}
		if handler.ifRule != nil && (call == nil || !handler.ifRule.Matches(*call, true)) {
			continue
		}
		selected = append(selected, handler)
	}
	if len(selected) == 0 || env.Runner == nil {
		return outcome{}
	}
	input := commonInput(env, event)
	input["caretz"] = p.caretzInfo("")
	for key, value := range payload {
		input[key] = value
	}
	if len(env.Peer) > 0 {
		if info, ok := input["caretz"].(map[string]any); ok {
			info["peer"] = env.Peer
		}
	}
	data, err := json.Marshal(input)
	if err != nil {
		env.notify("hook input for %s could not be encoded: %v", event, err)
		return outcome{}
	}
	replies := make([]handlerOutcome, len(selected))
	var wg sync.WaitGroup
	for i, handler := range selected {
		if handler.Async {
			go func() {
				result := runHandler(context.WithoutCancel(ctx), env, event, handler, data)
				env.logf("hooks: async %s hook %q finished: exit %d", event, handler.Command, result.exitCode)
			}()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			replies[i] = runHandler(ctx, env, event, handler, data)
		}()
	}
	wg.Wait()
	return mergeReplies(env, event, selected, replies)
}

func matchesAnyName(match func(string) bool, caretzTool string) bool {
	for _, name := range toolNames(caretzTool) {
		if match(name) {
			return true
		}
	}
	return false
}

type handlerOutcome struct {
	ran      bool
	exitCode int
	stdout   string
	stderr   string
	failure  string
}

func runHandler(ctx context.Context, env Env, event Event, handler boundHandler, input []byte) handlerOutcome {
	timeout := defaultTimeout
	if event == UserPromptSubmit {
		timeout = promptSubmitTimeout
	}
	if handler.Timeout > 0 {
		timeout = time.Duration(handler.Timeout * float64(time.Second))
	}
	command := handler.Command
	if len(handler.Args) > 0 {
		words := []string{shellQuote(handler.Command)}
		for _, arg := range handler.Args {
			words = append(words, shellQuote(arg))
		}
		command = strings.Join(words, " ")
	}
	vars := map[string]string{
		"CLAUDE_PROJECT_DIR": env.ProjectDir,
		"CARETZ_PROJECT_DIR": env.ProjectDir,
		"CARETZ_HOOK_EVENT":  string(event),
	}
	start := time.Now()
	result, err := env.Runner.RunHookCommand(ctx, command, input, vars, timeout)
	took := time.Since(start).Round(time.Millisecond)
	env.logf("hooks: %s %q from %s finished: exit %d in %s", event, handler.Command, handler.source, result.ExitCode, took)
	if env.Ran != nil {
		env.Ran(fmt.Sprintf("%s %s: exit %d, %s", event, handler.Command, result.ExitCode, took))
	}
	if err != nil {
		return handlerOutcome{failure: err.Error(), stdout: result.Stdout, stderr: result.Stderr, exitCode: result.ExitCode}
	}
	return handlerOutcome{ran: true, exitCode: result.ExitCode, stdout: result.Stdout, stderr: result.Stderr}
}

func mergeReplies(env Env, event Event, handlers []boundHandler, replies []handlerOutcome) outcome {
	var merged outcome
	rank := map[Decision]int{DecisionNone: 0, DecisionAllow: 1, DecisionAsk: 2, DecisionDefer: 3, DecisionDeny: 4}
	for i, reply := range replies {
		handler := handlers[i]
		if handler.Async {
			continue
		}
		blockingFailure := handler.OnFailure == "block" && event != Stop && event != SubagentStop
		if !reply.ran {
			env.notify("%s hook %q failed: %s", event, handler.Command, reply.failure)
			if blockingFailure {
				merged.block = true
				merged.blockReason = append(merged.blockReason, fmt.Sprintf("hook %q failed: %s", handler.Command, reply.failure))
			}
			continue
		}
		switch reply.exitCode {
		case 0:
			trimmed := strings.TrimSpace(reply.stdout)
			var parsed handlerReply
			if strings.HasPrefix(trimmed, "{") && json.Unmarshal([]byte(trimmed), &parsed) == nil {
				applyReply(env, event, &merged, parsed, rank)
			} else if trimmed != "" && (event == UserPromptSubmit || event == SessionStart) {
				merged.plainContext = append(merged.plainContext, capText(trimmed))
			}
		case 2:
			reason := capText(strings.TrimSpace(reply.stderr))
			if reason == "" {
				reason = fmt.Sprintf("blocked by hook %q", handler.Command)
			}
			switch event {
			case PreToolUse:
				merged.decision = DecisionDeny
				merged.reason = joinReason(merged.reason, reason)
			case UserPromptSubmit, Stop, SubagentStop:
				merged.block = true
				merged.blockReason = append(merged.blockReason, reason)
			case PostToolUse, PostToolUseFailure:
				merged.additionalContext = append(merged.additionalContext, reason)
			default:
				env.notify("%s hook %q: %s", event, handler.Command, reason)
			}
		default:
			message := strings.TrimSpace(reply.stderr)
			if message == "" {
				message = fmt.Sprintf("exit status %d", reply.exitCode)
			}
			env.notify("%s hook %q failed: %s", event, handler.Command, capText(message))
			if blockingFailure {
				merged.block = true
				merged.blockReason = append(merged.blockReason, capText(message))
				if event == PreToolUse {
					merged.decision = DecisionDeny
					merged.reason = joinReason(merged.reason, capText(message))
				}
			}
		}
	}
	return merged
}

func applyReply(env Env, event Event, merged *outcome, reply handlerReply, rank map[Decision]int) {
	if reply.SystemMessage != "" {
		env.notify("%s", capText(reply.SystemMessage))
	}
	if reply.Continue != nil && !*reply.Continue {
		merged.stop = true
		if merged.stopReason == "" {
			merged.stopReason = reply.StopReason
		}
	}
	var specific specificOutput
	if len(reply.HookSpecificOutput) > 0 {
		_ = json.Unmarshal(reply.HookSpecificOutput, &specific)
		if specific.HookEventName != "" && specific.HookEventName != string(event) {
			env.notify("hook reply for %s ignored: hookEventName is %q", event, specific.HookEventName)
			specific = specificOutput{}
		}
	}
	if specific.AdditionalContext != "" {
		merged.additionalContext = append(merged.additionalContext, capText(specific.AdditionalContext))
	}
	switch event {
	case PreToolUse:
		decision := Decision(specific.PermissionDecision)
		reason := specific.PermissionDecisionReason
		// The deprecated top-level form: approve and block.
		switch reply.Decision {
		case "approve":
			if decision == DecisionNone {
				decision, reason = DecisionAllow, reply.Reason
			}
		case "block":
			if decision == DecisionNone {
				decision, reason = DecisionDeny, reply.Reason
			}
		}
		if _, ok := rank[decision]; !ok {
			env.notify("PreToolUse hook reply ignored: unknown permissionDecision %q", decision)
			decision = DecisionNone
		}
		if rank[decision] > rank[merged.decision] {
			merged.decision, merged.reason = decision, capText(reason)
		} else if decision == merged.decision && reason != "" {
			merged.reason = joinReason(merged.reason, capText(reason))
		}
		if specific.UpdatedInput != nil && merged.updatedInput == nil {
			merged.updatedInput = specific.UpdatedInput
		}
	case PostToolUse, PostToolUseFailure, UserPromptSubmit, Stop, SubagentStop:
		if reply.Decision == "block" {
			merged.block = true
			reason := capText(reply.Reason)
			if reason == "" {
				reason = "blocked by hook"
			}
			merged.blockReason = append(merged.blockReason, reason)
		}
		if event == PostToolUse && len(specific.UpdatedToolOutput) > 0 && merged.updatedOutput == nil {
			var text string
			if json.Unmarshal(specific.UpdatedToolOutput, &text) != nil {
				text = string(specific.UpdatedToolOutput)
			}
			text = capText(text)
			merged.updatedOutput = &text
		}
	}
}

func commonInput(env Env, event Event) map[string]any {
	input := map[string]any{
		"session_id":      env.SessionID,
		"transcript_path": env.TranscriptPath,
		"cwd":             env.Cwd,
		"permission_mode": env.PermissionMode,
		"hook_event_name": string(event),
	}
	if env.PromptID != "" {
		input["prompt_id"] = env.PromptID
	}
	if env.AgentType != "" {
		input["agent_type"] = env.AgentType
	}
	if env.AgentID != "" {
		input["agent_id"] = env.AgentID
	}
	if env.Model != "" {
		input["model"] = env.Model
	}
	if env.Effort != "" {
		input["effort"] = map[string]any{"level": env.Effort}
	}
	if env.ContextWindow > 0 {
		input["context_window"] = map[string]any{"context_window_size": env.ContextWindow}
	}
	return input
}

// PreToolUseResult is what rules and hooks decided before a tool call.
type PreToolUseResult struct {
	Decision Decision
	// Reason explains a deny or ask; the model sees it on a deny.
	Reason string
	// Rule is the permission rule that decided, if one did.
	Rule string
	// Arguments replaces the call's arguments when a hook updated its input.
	Arguments         string
	AdditionalContext string
	// Stop ends the turn with StopReason.
	Stop       bool
	StopReason string
}

// PreToolUse applies permission rules and PreToolUse hooks to a call. A
// deny rule decides without running hooks. A hook's allow never overrides a
// deny or ask rule.
func (p *Policy) PreToolUse(ctx context.Context, env Env, toolName, toolCallID, arguments string) PreToolUseResult {
	if p == nil {
		return PreToolUseResult{}
	}
	call := Call{Tool: toolName, Input: ClaudeInput(toolName, arguments), Cwd: env.Cwd, Home: env.Home}
	ruleDecision, rule := p.RuleDecision(call)
	if ruleDecision == DecisionDeny {
		return PreToolUseResult{Decision: DecisionDeny, Rule: rule, Reason: fmt.Sprintf("denied by permission rule %s", rule)}
	}
	result := PreToolUseResult{}
	if ruleDecision == DecisionAsk {
		result.Decision, result.Rule, result.Reason = DecisionAsk, rule, fmt.Sprintf("matches ask rule %s", rule)
	}
	if !p.HasHooks(PreToolUse) {
		return result
	}
	claudeName := ClaudeToolName(toolName)
	out := p.run(ctx, env, PreToolUse, claudeName, &call, map[string]any{
		"tool_name":   claudeName,
		"tool_input":  call.Input,
		"tool_use_id": toolCallID,
		"caretz":      p.caretzInfo(toolName),
	})
	result.AdditionalContext = strings.Join(out.additionalContext, "\n\n")
	result.Stop, result.StopReason = out.stop, out.stopReason
	switch out.decision {
	case DecisionDeny:
		return PreToolUseResult{Decision: DecisionDeny, Reason: out.reason, AdditionalContext: result.AdditionalContext, Stop: out.stop, StopReason: out.stopReason}
	case DecisionAsk:
		if result.Decision != DecisionAsk {
			result.Decision, result.Reason = DecisionAsk, out.reason
		}
	case DecisionAllow:
		if result.Decision == DecisionNone {
			result.Decision = DecisionAllow
		}
	}
	if out.updatedInput != nil {
		arguments, err := CaretzArguments(toolName, out.updatedInput)
		if err != nil {
			return PreToolUseResult{Decision: DecisionDeny, Reason: fmt.Sprintf("a hook's updatedInput is not valid for %s: %v", toolName, err)}
		}
		// The updated input is checked against the rules again, so a hook
		// can't rewrite a call into one a deny rule blocks.
		updated := Call{Tool: toolName, Input: ClaudeInput(toolName, arguments), Cwd: env.Cwd, Home: env.Home}
		if decision, rule := p.RuleDecision(updated); decision == DecisionDeny {
			return PreToolUseResult{Decision: DecisionDeny, Rule: rule, Reason: fmt.Sprintf("denied by permission rule %s", rule)}
		} else if decision == DecisionAsk && result.Decision != DecisionAsk {
			result.Decision, result.Rule, result.Reason = DecisionAsk, rule, fmt.Sprintf("matches ask rule %s", rule)
		}
		result.Arguments = arguments
	}
	return result
}

// PostToolUseResult is what hooks added after a tool call.
type PostToolUseResult struct {
	// AdditionalContext goes next to the tool result for the model.
	AdditionalContext string
	// Output replaces the result the model sees, when set.
	Output     *string
	Stop       bool
	StopReason string
}

// toolResponse is the tool_response a PostToolUse hook sees. For Bash it has
// Claude Code's shape, so a hook reading .tool_response.stdout works; caretz
// keeps one output stream, so stdout holds everything the command printed,
// as the model saw it, and stderr is empty. Other tools send their result
// text, where Claude Code sends a per-tool object.
func toolResponse(toolName, result string) any {
	if toolName != "Bash" {
		return result
	}
	return map[string]any{
		"stdout":           result,
		"stderr":           "",
		"interrupted":      false,
		"isImage":          false,
		"noOutputExpected": false,
	}
}

// PostToolUse runs PostToolUse hooks, or PostToolUseFailure ones when
// failed, for a finished call that took duration.
func (p *Policy) PostToolUse(ctx context.Context, env Env, toolName, toolCallID, arguments, result string, failed bool, duration time.Duration) PostToolUseResult {
	event := PostToolUse
	if failed {
		event = PostToolUseFailure
	}
	if !p.HasHooks(event) {
		return PostToolUseResult{}
	}
	call := Call{Tool: toolName, Input: ClaudeInput(toolName, arguments), Cwd: env.Cwd, Home: env.Home}
	claudeName := ClaudeToolName(toolName)
	payload := map[string]any{
		"tool_name":   claudeName,
		"tool_input":  call.Input,
		"tool_use_id": toolCallID,
		"duration_ms": duration.Milliseconds(),
		"caretz":      p.caretzInfo(toolName),
	}
	if failed {
		payload["error"] = result
		// Hooks don't run for a call the user interrupted.
		payload["is_interrupt"] = false
	} else {
		payload["tool_response"] = toolResponse(toolName, result)
	}
	out := p.run(ctx, env, event, claudeName, &call, payload)
	contexts := append([]string(nil), out.blockReason...)
	contexts = append(contexts, out.additionalContext...)
	return PostToolUseResult{AdditionalContext: strings.Join(contexts, "\n\n"), Output: out.updatedOutput, Stop: out.stop, StopReason: out.stopReason}
}

// PromptResult is what UserPromptSubmit and SessionStart hooks decided.
type PromptResult struct {
	Block             bool
	Reason            string
	AdditionalContext string
	Stop              bool
	StopReason        string
}

// UserPromptSubmit runs UserPromptSubmit hooks for a new user message.
func (p *Policy) UserPromptSubmit(ctx context.Context, env Env, prompt string) PromptResult {
	if !p.HasHooks(UserPromptSubmit) {
		return PromptResult{}
	}
	out := p.run(ctx, env, UserPromptSubmit, "", nil, map[string]any{"prompt": prompt})
	contexts := append(append([]string(nil), out.plainContext...), out.additionalContext...)
	return PromptResult{Block: out.block, Reason: strings.Join(out.blockReason, "\n"), AdditionalContext: strings.Join(contexts, "\n\n"), Stop: out.stop, StopReason: out.stopReason}
}

// SessionStart runs SessionStart hooks; source is startup or resume.
func (p *Policy) SessionStart(ctx context.Context, env Env, source string) PromptResult {
	if !p.HasHooks(SessionStart) {
		return PromptResult{}
	}
	out := p.run(ctx, env, SessionStart, source, nil, map[string]any{"source": source})
	contexts := append(append([]string(nil), out.plainContext...), out.additionalContext...)
	return PromptResult{AdditionalContext: strings.Join(contexts, "\n\n")}
}

// SessionEnd runs SessionEnd hooks as a session closes. reason is Claude
// Code's: "clear", "logout", "prompt_input_exit" or "other". Hooks can't stop
// the session from ending; their replies are ignored.
func (p *Policy) SessionEnd(ctx context.Context, env Env, reason string) {
	if !p.HasHooks(SessionEnd) {
		return
	}
	p.run(ctx, env, SessionEnd, reason, nil, map[string]any{"reason": reason})
}

// StopResult is what Stop or SubagentStop hooks decided.
type StopResult struct {
	// Block keeps the turn going; Reason is given to the model.
	Block  bool
	Reason string
}

// Stop runs Stop hooks, or SubagentStop ones for a child session, when the
// model gives its final answer. active reports that an earlier Stop hook
// already kept this turn going.
func (p *Policy) Stop(ctx context.Context, env Env, lastMessage string, active, subagent bool) StopResult {
	event := Stop
	if subagent {
		event = SubagentStop
	}
	if !p.HasHooks(event) {
		return StopResult{}
	}
	out := p.run(ctx, env, event, env.AgentType, nil, map[string]any{
		"stop_hook_active":       active,
		"last_assistant_message": lastMessage,
	})
	if out.stop {
		return StopResult{}
	}
	return StopResult{Block: out.block, Reason: strings.Join(out.blockReason, "\n")}
}

func capText(text string) string {
	if len(text) <= MaxOutputChars {
		return text
	}
	return strings.ToValidUTF8(text[:MaxOutputChars], "") + "\n[hook output truncated]"
}

func joinReason(existing, reason string) string {
	if existing == "" {
		return reason
	}
	if reason == "" {
		return existing
	}
	return existing + "\n" + reason
}

func shellQuote(word string) string {
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}
