package slashcmd

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/flow"
	"github.com/makkalot/caretz/internal/sessiontools"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
)

const flowIntegrationName = "flow"

var flowToolNames = []string{"FlowStart", "FlowStatus", "FlowStep", "FlowControl"}

func NewFlowIntegration(definitions ...flow.Definition) sessiontools.Factory {
	return func(gateway sessiontools.SessionEventGateway) (sessiontools.Integration, error) {
		session, ok := gateway.(*agent.AgentSession)
		if !ok {
			return nil, fmt.Errorf("flow tools need an agent session, got %T", gateway)
		}
		controller, err := newFlowController(session, definitions)
		if err != nil {
			return nil, err
		}
		return flowIntegration{controller}, nil
	}
}

type flowIntegration struct{ controller flowController }

func (flowIntegration) Name() string                { return flowIntegrationName }
func (flowIntegration) Close() error                { return nil }
func (flowIntegration) Start(context.Context) error { return nil }

func (i flowIntegration) PromptTools(prompt string) []string {
	if !i.controller.session.CanHostFlowTools() {
		return nil
	}
	if runs, _ := i.controller.session.BackgroundFlowRuns(); len(runs) > 0 {
		return flowToolNames
	}
	if matchesFlowPrompt(prompt, i.controller.registry) {
		return flowToolNames
	}
	return nil
}

func matchesFlowPrompt(prompt string, registry *flow.Registry) bool {
	words := strings.FieldsFunc(strings.ToLower(prompt), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_'
	})
	for n, word := range words {
		if slices.ContainsFunc(flowToolNames, func(name string) bool { return strings.EqualFold(name, word) }) {
			return true
		}
		if n+1 == len(words) {
			continue
		}
		next := words[n+1]
		if (word == "available" || word == "registered") && next == "flows" ||
			word == "flows" && (next == "available" || next == "registered") ||
			word == "flows" && next == "are" && n+2 < len(words) &&
				(words[n+2] == "available" || words[n+2] == "registered") ||
			word == "flow" && next == "runs" {
			return true
		}
		target := words[n+1:]
		for len(target) > 0 && slices.Contains([]string{"a", "an", "the", "my", "another", "new"}, target[0]) {
			target = target[1:]
		}
		if len(target) == 0 {
			continue
		}
		switch word {
		case "what", "which", "list", "show":
			if target[0] == "flows" {
				return true
			}
		case "start", "run", "use", "launch":
			if len(target) >= 2 && target[1] == "flow" {
				if _, ok := registry.Lookup(target[0]); ok {
					return true
				}
			}
		case "cancel", "resume", "retry", "restart", "answer":
			if _, ok := registry.Lookup(target[0]); ok {
				return true
			}
		}
	}
	return false
}

func (i flowIntegration) Tools() []tools.Tool {
	if !i.controller.session.CanHostFlowTools() {
		return nil
	}
	stringProp := map[string]any{"type": "string"}
	object := func(properties map[string]any, required ...string) map[string]any {
		schema := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
		if len(required) > 0 {
			schema["required"] = required
		}
		return schema
	}
	var available []string
	for _, def := range i.controller.registry.List() {
		if def.AllowModelStart {
			available = append(available, def.Name+" ("+def.Description+")")
		}
	}
	return []tools.Tool{
		{Definition: llm.ToolDefinition{
			Name: "FlowStart", Description: "Start a registered background flow. Available flows: " + strings.Join(available, ", ") + ". For research, pass the question as a JSON string in input.",
			Parameters: object(map[string]any{"flow": stringProp, "input": map[string]any{"description": "JSON input expected by the flow."}}, "flow", "input"),
		}, Handler: i.start, Deferred: true, OnDemand: true},
		{Definition: llm.ToolDefinition{
			Name: "FlowStatus", Description: "List this session's flow runs, or inspect one using its run ID.",
			Parameters: object(map[string]any{"run": stringProp}),
		}, Handler: i.status, Deferred: true, OnDemand: true},
		{Definition: llm.ToolDefinition{
			Name: "FlowStep", Description: "Inspect a step's input, output and error.",
			Parameters: object(map[string]any{"run": stringProp, "key": stringProp}, "run", "key"),
		}, Handler: i.step, Deferred: true, OnDemand: true},
		{Definition: llm.ToolDefinition{
			Name: "FlowControl", Description: "Answer, resume, retry, restart or cancel a flow. Omit run to use the latest run. Answering opens the original question for the user to answer directly. Retry requires a step key.",
			Parameters: object(map[string]any{
				"run": stringProp, "key": stringProp,
				"action": map[string]any{"type": "string", "enum": []string{"answer", "resume", "retry", "restart", "cancel"}},
			}, "action"),
		}, Handler: i.control, Deferred: true, OnDemand: true},
	}
}

func decodeFlowTool(call llm.ToolCall, input any) error {
	args := strings.TrimSpace(call.Arguments)
	if !strings.HasPrefix(args, "{") || !json.Valid([]byte(args)) {
		return fmt.Errorf("%s requires a JSON object", call.Name)
	}
	decoder := json.NewDecoder(strings.NewReader(args))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(input); err != nil {
		return fmt.Errorf("%s arguments: %w", call.Name, err)
	}
	return nil
}

func (i flowIntegration) start(ctx context.Context, call llm.ToolCall) (string, error) {
	var input struct {
		Flow  string          `json:"flow"`
		Input json.RawMessage `json:"input"`
	}
	if err := decodeFlowTool(call, &input); err != nil {
		return "", err
	}
	if input.Input == nil {
		return "", fmt.Errorf("flow input is required")
	}
	if err := i.allowMutation(); err != nil {
		return "", err
	}
	def, ok := i.controller.registry.Lookup(input.Flow)
	if !ok || !def.AllowModelStart {
		return "", fmt.Errorf("model cannot start flow %q", input.Flow)
	}
	if def.EditsFiles {
		if err := i.confirm(ctx, call, "start "+def.Name, string(input.Input)); err != nil {
			return "", err
		}
	}
	return i.controller.start(ctx, def.Name, input.Input, false)
}

func (i flowIntegration) status(_ context.Context, call llm.ToolCall) (string, error) {
	var input struct{ Run string }
	if err := decodeFlowTool(call, &input); err != nil {
		return "", err
	}
	return i.controller.status(input.Run)
}

func (i flowIntegration) step(ctx context.Context, call llm.ToolCall) (string, error) {
	var input struct{ Run, Key string }
	if err := decodeFlowTool(call, &input); err != nil {
		return "", err
	}
	if input.Run == "" || input.Key == "" {
		return "", fmt.Errorf("run and key are required")
	}
	return i.controller.step(ctx, input.Run, input.Key)
}

func (i flowIntegration) control(ctx context.Context, call llm.ToolCall) (string, error) {
	var input struct{ Action, Run, Key string }
	if err := decodeFlowTool(call, &input); err != nil {
		return "", err
	}
	if err := i.allowMutation(); err != nil {
		return "", err
	}
	if !validFlowAction(input.Action) {
		return "", fmt.Errorf("unknown flow action %q", input.Action)
	}
	if (input.Action == "retry") != (input.Key != "") {
		return "", fmt.Errorf("only retry takes a step key, and it requires one")
	}
	state, err := i.controller.state(input.Run)
	if err != nil {
		return "", err
	}
	action := flowAction{action: input.Action, key: input.Key}
	if input.Action == "cancel" {
		return i.controller.apply(ctx, state, action, true)
	}
	if state.Status == eventing.FlowRunning {
		return "", fmt.Errorf("flow %s is already running", state.ID)
	}
	if err := i.confirmControl(ctx, call, state, action); err != nil {
		return "", err
	}
	if input.Action == "answer" || (input.Action == "resume" && state.Pending != nil) {
		answer, err := flowAnswerFromUser(ctx, call, state)
		if err != nil {
			return "", err
		}
		action.answer = &answer
	}
	return i.controller.apply(ctx, state, action, true)
}

func validFlowAction(action string) bool {
	switch action {
	case "answer", "resume", "retry", "restart", "cancel":
		return true
	default:
		return false
	}
}

func (i flowIntegration) allowMutation() error {
	if !i.controller.session.CanHostFlowTools() {
		return fmt.Errorf("flow controls require a saved main session")
	}
	if i.controller.session.ToolRegistry().WorkspaceReadOnly() {
		return fmt.Errorf("flow changes are disabled in read-only mode")
	}
	return nil
}

func (i flowIntegration) confirmControl(ctx context.Context, call llm.ToolCall, state flow.State, action flowAction) error {
	if action.action == "retry" && !state.HasStep(action.key) {
		return fmt.Errorf("flow %s has no step %q", state.ID, action.key)
	}
	def, ok := i.controller.registry.Lookup(state.Name)
	if !ok {
		return fmt.Errorf("flow %q is no longer registered", state.Name)
	}
	if action.action == "restart" && !def.AllowModelStart {
		return fmt.Errorf("model cannot start flow %q", def.Name)
	}
	editing := def.EditsFiles && (action.action == "retry" || action.action == "restart")
	if !editing && state.Status != eventing.FlowCancelled {
		return nil
	}
	command := action.action + " " + state.Name + " (" + state.ID + ")"
	if action.key != "" {
		command += fmt.Sprintf(" at %q", action.key)
	}
	var preview string
	if action.action == "restart" {
		data, err := i.controller.session.ReadBackgroundFlowValue(ctx, state.ID, state.Input)
		if err != nil {
			return err
		}
		preview = string(data)
	}
	return i.confirm(ctx, call, command, preview)
}

func (i flowIntegration) confirm(ctx context.Context, call llm.ToolCall, command, preview string) error {
	if !tools.PermissionRequesterAvailable(ctx) && !agent.PermissionPromptsAvailable(ctx) {
		return fmt.Errorf("user confirmation is unavailable; ask the user to run the slash command")
	}
	if len(preview) > 4096 {
		return fmt.Errorf("flow input is too large to show for confirmation; use the slash command")
	}
	result, err := i.controller.session.AskPermission(ctx, eventing.PermissionRequest{
		ToolName: call.Name, ToolCallID: call.ID, Capability: "flow_control",
		Target: command, Command: command, Preview: preview, NoSessionGrant: true,
	})
	if err != nil {
		return err
	}
	if result.Decision != eventing.PermissionDecisionAllow {
		return fmt.Errorf("user declined flow action")
	}
	return nil
}

func flowAnswerFromUser(ctx context.Context, call llm.ToolCall, state flow.State) (string, error) {
	if state.Pending == nil || state.Pending.Question == nil {
		return "", fmt.Errorf("flow %s has no pending question", state.ID)
	}
	if !tools.QuestionAskerAvailable(ctx) {
		return "", fmt.Errorf("no user question handler is available; ask the user to run /flow:answer %s TEXT", state.ID)
	}
	original := state.Pending.Question
	question := eventing.Question{Header: "Flow", Question: original.Prompt}
	for _, label := range original.Options {
		question.Options = append(question.Options, eventing.QuestionOption{
			Label: label, Recommended: original.Default != nil && *original.Default == label,
		})
	}
	if len(question.Options) == 0 && original.Default != nil && *original.Default != "" {
		question.Options = []eventing.QuestionOption{{Label: *original.Default, Recommended: true}}
	}
	questions := []eventing.Question{question}
	resolution, err := tools.AskQuestions(ctx, call, questions)
	if err != nil {
		return "", err
	}
	if resolution.Decision != eventing.PermissionDecisionAllow {
		return "", fmt.Errorf("user did not answer the flow question")
	}
	answers, err := eventing.DecodeQuestionAnswers(resolution)
	if err != nil {
		return "", err
	}
	if err := eventing.ValidateQuestionAnswers(questions, answers); err != nil {
		return "", err
	}
	if text := strings.TrimSpace(answers[0].Other); text != "" {
		return text, nil
	}
	return answers[0].Selected[0], nil
}
