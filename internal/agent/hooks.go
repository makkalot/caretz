package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/makkalot/caretz/internal/hooks"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
	"github.com/makkalot/caretz/lib/types"
)

// HooksStatusSource is the status source of hook messages a user needs to
// see, such as a hook's systemMessage or why hooks ended a turn. Even the
// quiet -p output shows them.
const HooksStatusSource = "hooks"

// HookRunStatusSource is the status source of the line published for each
// hook command that ran. It's routine, so clients show it only when asked
// for detail; messages a user needs come from HooksStatusSource.
const HookRunStatusSource = "hook-run"

// PermissionCapabilityRule is the approval a permission ask rule or a
// PreToolUse hook's "ask" requests for one tool call.
const PermissionCapabilityRule = "tool_rule"

// sessionHooks is the hooks and permission rules a session runs with, plus
// what hooks are told about the session.
type sessionHooks struct {
	policy     *hooks.Policy
	projectDir string
	sessionID  string
	transcript string
	agentType  string
	subagent   bool
	notify     func(string)
	// ran publishes one line per hook command that ran.
	ran func(string)
	// runner replaces the tool registry as the hook command runner; tests
	// set it to answer hooks without a sandbox.
	runner hooks.CommandRunner
	// started is set once SessionStart has fired in this process.
	started bool
	// promptID is the user message the latest turn answered.
	promptID string
}

// HookStopError ends a turn because a hook replied with continue: false.
type HookStopError struct {
	Reason string
}

// Notice is what the user sees for the stop.
func (e *HookStopError) Notice() string {
	if e.Reason == "" {
		return "a hook stopped the turn"
	}
	return "a hook stopped the turn: " + e.Reason
}

func (e *HookStopError) Error() string {
	if e.Reason == "" {
		return "stopped by hook"
	}
	return "stopped by hook: " + e.Reason
}

// PromptBlockedError reports that a UserPromptSubmit hook blocked the prompt.
type PromptBlockedError struct {
	Reason string
}

func (e *PromptBlockedError) Error() string {
	return "prompt blocked by hook: " + e.Reason
}

// SetHooks installs hooks and permission rules for this session's turns.
// Child and sibling sessions inherit them. projectDir is the workspace hooks
// see as CLAUDE_PROJECT_DIR. A nil or empty policy removes them.
func (a *AgentSession) SetHooks(policy *hooks.Policy, projectDir string) {
	a.hooksMu.Lock()
	defer a.hooksMu.Unlock()
	if policy.Empty() {
		a.hooks = nil
		return
	}
	transcript := ""
	if dir := a.SessionDir(); dir != "" {
		transcript = filepath.Join(dir, "context.jsonpl")
	}
	agentType := ""
	if a.hooks != nil {
		agentType = a.hooks.agentType
	}
	a.hooks = &sessionHooks{
		policy:     policy,
		projectDir: projectDir,
		sessionID:  a.channelId,
		transcript: transcript,
		agentType:  agentType,
		subagent:   a.childSession,
		notify: func(message string) {
			if err := a.PublishAuditEvent(eventing.NewStatusUpdated(a.channelId, HooksStatusSource, message)); err != nil {
				a.logger.Warn("hooks: %s", message)
			}
		},
		ran: func(line string) {
			if err := a.PublishAuditEvent(eventing.NewStatusUpdated(a.channelId, HookRunStatusSource, line)); err != nil {
				a.logger.Debug("hooks: %s", line)
			}
		},
	}
}

// HookPolicy returns the session's hooks and permission rules, and the
// project directory they were installed with.
func (a *AgentSession) HookPolicy() (*hooks.Policy, string) {
	a.hooksMu.RLock()
	defer a.hooksMu.RUnlock()
	if a.hooks == nil {
		return nil, ""
	}
	return a.hooks.policy, a.hooks.projectDir
}

// SetHookAgentType names the subagent or peer bot this session runs as, so
// hooks receive it as agent_type and SubagentStop matchers can match it.
func (a *AgentSession) SetHookAgentType(name string) {
	a.hooksMu.Lock()
	defer a.hooksMu.Unlock()
	if a.hooks != nil {
		a.hooks.agentType = name
	}
}

// AddAgentHooks adds the hooks from the frontmatter of the agent file at path
// to this session, which runs as that subagent or peer bot. Hooks caretz
// didn't trust at startup, or that changed since, are skipped with a notice.
func (a *AgentSession) AddAgentHooks(path string, agentHooks json.RawMessage) {
	if len(agentHooks) == 0 {
		return
	}
	policy, projectDir := a.HookPolicy()
	withAgent, warning := policy.ForAgent(path, agentHooks, a.childSession)
	if warning != "" {
		if err := a.PublishAuditEvent(eventing.NewStatusUpdated(a.channelId, HooksStatusSource, warning)); err != nil {
			a.logger.Warn("hooks: %s", warning)
		}
	}
	if withAgent != policy {
		a.SetHooks(withAgent, projectDir)
	}
}

// dontAskDenial tells the model why a call that needed approval didn't run.
const dontAskDenial = "defaultMode dontAsk denies anything that needs approval; work without it or report what you need"

// hooksDontAsk reports whether the session's settings set defaultMode
// dontAsk.
func (a *AgentLoop) hooksDontAsk() bool {
	a.hooksMu.RLock()
	defer a.hooksMu.RUnlock()
	return a.hooks != nil && a.hooks.policy.DontAsk()
}

func (a *AgentSession) inheritHooks(parent *AgentSession) {
	policy, projectDir := parent.HookPolicy()
	a.SetHooks(policy, projectDir)
}

// hookEnv returns the policy and environment hooks run with, or nil when the
// session has none. The prompt id is the message ctx's turn answers, else
// the last one a hook saw, so SessionEnd still names it.
func (a *AgentLoop) hookEnv(ctx context.Context) (*hooks.Policy, hooks.Env, *sessionHooks) {
	a.hooksMu.RLock()
	state := a.hooks
	a.hooksMu.RUnlock()
	if state == nil {
		return nil, hooks.Env{}, nil
	}
	registry := a.ToolRegistry()
	cwd := state.projectDir
	if registry != nil && registry.WorkspaceDir != "" {
		cwd = registry.WorkspaceDir
	}
	// Without a home directory, ~/ rules match nothing and hooks get an
	// empty home; say so rather than fail every tool call.
	home, err := os.UserHomeDir()
	if err != nil {
		a.logger.Debug("hooks: no home directory for ~/ rules: %v", err)
	}
	mode := "default"
	if registry != nil && registry.PlanMode() {
		mode = "plan"
	}
	env := hooks.Env{
		SessionID:      state.sessionID,
		TranscriptPath: state.transcript,
		Cwd:            cwd,
		ProjectDir:     state.projectDir,
		Home:           home,
		PermissionMode: mode,
		AgentType:      state.agentType,
		Notify:         state.notify,
		Ran:            state.ran,
		Logf:           a.logger.Debug,
	}
	if state.subagent {
		env.AgentID = state.sessionID
	}
	env.Model, env.Effort = a.Model(), a.ReasoningEffort()
	if a.contextManager != nil {
		env.ContextWindow = a.contextManager.ContextWindow()
	}
	a.hooksMu.Lock()
	if id := tools.ActorMetadataFromContext(ctx).MessageID; id != "" {
		state.promptID = id
	}
	env.PromptID = state.promptID
	a.hooksMu.Unlock()
	if state.runner != nil {
		env.Runner = state.runner
	} else if registry != nil {
		env.Runner = registry
	}
	return state.policy, env, state
}

// preToolUse applies permission rules and PreToolUse hooks to tc. It returns
// the call to run (its arguments may be updated by a hook), context to add
// to the result, and an error when the call must not run. An "ask" asks the
// user through the session's approval flow; with no one to ask it denies.
func (a *AgentLoop) preToolUse(ctx context.Context, tc llm.ToolCall) (llm.ToolCall, string, error) {
	policy, env, _ := a.hookEnv(ctx)
	if policy == nil {
		return tc, "", nil
	}
	// Rules and hooks must see the arguments the tool will decode, so keys
	// are rewritten to the schema's names first, and the rewritten call is
	// the one that runs.
	if schema := a.toolSchema(tc.Name); schema != nil {
		canonical, err := hooks.CanonicalArguments(tc.Arguments, schema)
		if err != nil {
			return tc, "", fmt.Errorf("not run: %w", err)
		}
		tc.Arguments = canonical
	}
	result := policy.PreToolUse(ctx, env, tc.Name, tc.ID, tc.Arguments)
	if result.Stop {
		return tc, "", a.hookStopped(result.StopReason)
	}
	if result.Arguments != "" {
		tc.Arguments = result.Arguments
	}
	switch result.Decision {
	case hooks.DecisionDeny:
		reason := result.Reason
		if reason == "" {
			reason = "denied by a PreToolUse hook"
		}
		return tc, result.AdditionalContext, fmt.Errorf("not run: %s", reason)
	case hooks.DecisionAsk:
		target := ruleTarget(tc)
		reason := result.Reason
		if reason == "" {
			reason = "a PreToolUse hook asks for approval"
		}
		if a.hooksDontAsk() {
			return tc, result.AdditionalContext, fmt.Errorf("not run: %s; %s", reason, dontAskDenial)
		}
		denial := &tools.PermissionError{Capability: PermissionCapabilityRule, Target: target, Reason: reason, Command: hookCommand(tc)}
		allowed, err := tools.RequestPermission(ctx, tc, denial)
		if errors.Is(err, tools.ErrPermissionApprovalUnavailable) {
			return tc, result.AdditionalContext, fmt.Errorf("not run: %s, and no one can approve it in this session", reason)
		}
		if err != nil {
			return tc, result.AdditionalContext, err
		}
		if !allowed {
			return tc, result.AdditionalContext, fmt.Errorf("not run: %s; the user denied it", reason)
		}
	}
	return tc, result.AdditionalContext, nil
}

// toolSchema returns the JSON schema of the tool the model calls as name,
// from the definitions the session offers, or nil when none is known.
func (a *AgentLoop) toolSchema(name string) map[string]any {
	definitions := a.llmToolDefinitions
	if registry := a.ToolRegistry(); registry != nil {
		definitions = append(slices.Clip(definitions), registry.ToolDefinitions()...)
	}
	for _, definition := range definitions {
		if definition.Name == name {
			return definition.Parameters
		}
	}
	return nil
}

// ruleTarget names what an approval for tc covers: the command for Bash, the
// path for file tools, the URL for WebFetch, otherwise the tool itself.
func ruleTarget(tc llm.ToolCall) string {
	input := hooks.ClaudeInput(tc.Name, tc.Arguments)
	for _, key := range []string{"command", "file_path", "path", "url", "subagent_type", "query"} {
		if value, ok := input[key].(string); ok && strings.TrimSpace(value) != "" {
			return tc.Name + ": " + value
		}
	}
	return tc.Name
}

func hookCommand(tc llm.ToolCall) string {
	if tc.Name != "Bash" {
		return ""
	}
	command, _ := hooks.ClaudeInput(tc.Name, tc.Arguments)["command"].(string)
	return command
}

// postToolUse runs PostToolUse (or PostToolUseFailure) hooks and returns the
// content the model sees for the result. duration is how long the call ran.
func (a *AgentLoop) postToolUse(ctx context.Context, tc llm.ToolCall, content string, failed bool, duration time.Duration) (string, error) {
	policy, env, _ := a.hookEnv(ctx)
	if policy == nil {
		return content, nil
	}
	result := policy.PostToolUse(ctx, env, tc.Name, tc.ID, tc.Arguments, content, failed, duration)
	if result.Output != nil {
		content = *result.Output
	}
	content = withHookContext(content, result.AdditionalContext)
	if result.Stop {
		return content, a.hookStopped(result.StopReason)
	}
	return content, nil
}

// hookStopped ends the turn for a hook that replied continue: false. As in
// Claude Code the stopReason is for the user, not the model, so it goes out
// as a hooks status; callers treat the error as a clean stop.
func (a *AgentLoop) hookStopped(reason string) error {
	stopped := &HookStopError{Reason: reason}
	a.notifyHooks(stopped.Notice())
	return stopped
}

// notifyHooks tells the user, not the model, about something hooks did.
func (a *AgentLoop) notifyHooks(message string) {
	if _, env, _ := a.hookEnv(context.Background()); env.Notify != nil {
		env.Notify(message)
	} else {
		a.logger.Warn("hooks: %s", message)
	}
}

// stopHook runs Stop (SubagentStop in a child) hooks for a final answer and
// reports whether they keep the turn going, with the reason for the model.
func (a *AgentLoop) stopHook(ctx context.Context, answer string, active bool) (bool, string) {
	policy, env, state := a.hookEnv(ctx)
	if policy == nil {
		return false, ""
	}
	result := policy.Stop(ctx, env, answer, active, state.subagent)
	return result.Block, result.Reason
}

// stopState tracks Stop hook blocks over one turn.
type stopState struct {
	// inARow counts blocks with no tool call between them. Past
	// hooks.MaxIdleStopContinuations the hooks no longer run, so a hook the
	// model can't satisfy (say, tests in read-only plan mode) ends the turn
	// instead of looping; a tool call is progress and starts the count again.
	inARow int
	// active is set once a Stop hook has kept the turn going; hooks see it
	// as stop_hook_active for the rest of the turn, as in Claude Code.
	active bool
}

// progressed records that the model made tool calls since the last block.
func (s *stopState) progressed() { s.inARow = 0 }

// stopHookFeedback runs Stop hooks for a final answer and, when one keeps
// the turn going, returns the user note with its reason. Summaries never fire
// Stop hooks.
func (a *AgentLoop) stopHookFeedback(ctx context.Context, summary bool, answer string, state *stopState) (llm.Message, bool) {
	if summary {
		return llm.Message{}, false
	}
	if state.inARow >= hooks.MaxIdleStopContinuations {
		a.notifyHooks(fmt.Sprintf("Stop hooks skipped: they sent the assistant back %d times in a row without a tool call, so the turn ends here", state.inARow))
		return llm.Message{}, false
	}
	block, reason := a.stopHook(ctx, answer, state.active)
	if !block {
		return llm.Message{}, false
	}
	state.inARow++
	state.active = true
	return llm.Message{Role: llm.RoleUser, Content: stopHookNote(reason)}, true
}

// appendStopContinuation stores an answer a Stop hook sent back, as an
// ordinary assistant message, followed by the hook's feedback note.
func (a *AgentLoop) appendStopContinuation(answer, note *types.Event) {
	if _, err := a.contextSessionStore.AppendAgentMessage(answer); err != nil {
		a.logger.Warn("Failed to append agent message to context store: %v", err)
	}
	if err := a.contextSessionStore.AppendUserMessage(note); err != nil {
		a.logger.Warn("Failed to append stop hook feedback to context store: %v", err)
	}
}

// promptHooks runs SessionStart, the first time in this process, and
// UserPromptSubmit for a new user message. It returns context for the model
// to store with the message. origin, when a peer bot sent the message,
// reaches hooks as caretz.peer. messageID is the message's id, the turn's
// prompt_id.
func (a *AgentSession) promptHooks(ctx context.Context, prompt, messageID string, origin *eventing.MessageOrigin) (string, error) {
	policy, env, state := a.hookEnv(ctx)
	if policy == nil {
		return "", nil
	}
	if messageID != "" {
		a.hooksMu.Lock()
		state.promptID = messageID
		a.hooksMu.Unlock()
		env.PromptID = messageID
	}
	if origin != nil && origin.Source == eventing.AsyncRunPeer {
		env.Peer = maps.Clone(origin.Fields)
		if env.Peer == nil {
			env.Peer = map[string]string{}
		}
		if env.AgentType != "" {
			env.Peer["name"] = env.AgentType
		}
	}
	var contexts []string
	a.hooksMu.Lock()
	first := !state.started
	state.started = true
	a.hooksMu.Unlock()
	if first {
		source := "startup"
		if len(a.activeMessages()) > 0 {
			source = "resume"
		}
		if started := policy.SessionStart(ctx, env, source); started.AdditionalContext != "" {
			contexts = append(contexts, started.AdditionalContext)
		}
	}
	submitted := policy.UserPromptSubmit(ctx, env, prompt)
	if submitted.Stop {
		return "", a.hookStopped(submitted.StopReason)
	}
	if submitted.Block {
		return "", &PromptBlockedError{Reason: submitted.Reason}
	}
	if submitted.AdditionalContext != "" {
		contexts = append(contexts, submitted.AdditionalContext)
	}
	return strings.Join(contexts, "\n\n"), nil
}

// sessionEndHooks runs SessionEnd hooks as a top-level session closes, if
// its SessionStart fired in this process. A subagent's end is SubagentStop.
func (a *AgentSession) sessionEndHooks(reason string) {
	policy, env, state := a.hookEnv(context.Background())
	if policy == nil || state.subagent {
		return
	}
	a.hooksMu.RLock()
	started := state.started
	a.hooksMu.RUnlock()
	if started {
		policy.SessionEnd(context.Background(), env, reason)
	}
}

// stopHookNote is the user-role message that gives the model a Stop hook's
// reason for continuing.
const (
	stopHookNoteOpen  = "<hook-feedback event=\"Stop\">\n"
	stopHookNoteClose = "\n</hook-feedback>"
)

func stopHookNote(reason string) string {
	return stopHookNoteOpen + reason + stopHookNoteClose
}

// StopHookFeedback returns the reason in a user message a Stop hook wrote to
// keep the turn going, and false for any other message.
func StopHookFeedback(content string) (string, bool) {
	content = strings.TrimSpace(content)
	if !strings.HasPrefix(content, stopHookNoteOpen) || !strings.HasSuffix(content, stopHookNoteClose) {
		return "", false
	}
	return strings.TrimSuffix(strings.TrimPrefix(content, stopHookNoteOpen), stopHookNoteClose), true
}

// SplitHookContext separates the context hooks added to a message from the
// rest, for display: it returns content without it, and the added text.
func SplitHookContext(content string) (string, string) {
	if !strings.Contains(content, hookContextOpen) {
		return content, ""
	}
	var added []string
	for _, block := range hookContextPattern.FindAllString(content, -1) {
		block = strings.TrimSpace(block)
		block = strings.TrimSuffix(strings.TrimPrefix(block, hookContextOpen), "</hook-context>")
		added = append(added, strings.TrimSpace(block))
	}
	return StripHookContext(content), strings.Join(added, "\n")
}

const hookContextOpen = "<hook-context>"

var hookContextPattern = regexp.MustCompile(`(?s)\n*<hook-context>.*?</hook-context>`)

// withHookContext appends hook context to content in a tag that
// StripHookContext removes again.
func withHookContext(content, context string) string {
	if strings.TrimSpace(context) == "" {
		return content
	}
	return content + "\n\n" + hookContextOpen + "\n" + context + "\n</hook-context>"
}

// StripHookContext removes context hooks added to a message, so a stored
// message still matches what the user typed.
func StripHookContext(content string) string {
	if !strings.Contains(content, hookContextOpen) {
		return content
	}
	return hookContextPattern.ReplaceAllString(content, "")
}
