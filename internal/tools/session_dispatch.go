package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/makkalot/caretz/lib/llm"
)

// SessionToolName is the one tool that calls deferred session tools. Its
// definition never changes, so offering it keeps the request prefix, and the
// provider's prompt cache, stable while deferred tools come and go.
const SessionToolName = "SessionTool"

func sessionToolDefinition() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name:        SessionToolName,
		Description: "Call a tool described in a <caretz-tools> block of this conversation. Only tools listed there exist; without such a block, do not call this.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":      map[string]any{"type": "string", "description": "The tool's name, as listed in the <caretz-tools> block."},
				"arguments": map[string]any{"type": "object", "description": "The tool's arguments, matching the schema listed with it."},
			},
			"required":             []string{"name"},
			"additionalProperties": false,
		},
	}
}

func (r *Registry) hasDeferredSessionTools() bool {
	for _, tool := range r.sessionTools {
		if tool.Deferred {
			return true
		}
	}
	return false
}

func (r *Registry) hasDefaultDeferredSessionTools() bool {
	for _, tool := range r.sessionTools {
		if tool.Deferred && !tool.OnDemand {
			return true
		}
	}
	return false
}

// WithAnnouncedSessionTool offers the dispatcher when an enabled deferred
// tool is announced in the request.
func (r *Registry) WithAnnouncedSessionTool(defs []llm.ToolDefinition, names map[string]bool) []llm.ToolDefinition {
	if len(names) == 0 || !r.IsToolEnabled(SessionToolName) || containsToolDefinition(defs, SessionToolName) {
		return defs
	}
	for name := range names {
		if tool, ok := r.sessionTools[name]; ok && tool.Deferred && !r.isToolExplicitlyDisabled(name) {
			return append(append([]llm.ToolDefinition(nil), defs...), sessionToolDefinition())
		}
	}
	return defs
}

// DeferredSessionTools returns the deferred session tools among names, in
// the order given; names that are not deferred tools of r are skipped.
func (r *Registry) DeferredSessionTools(names ...string) []Tool {
	if r == nil {
		return nil
	}
	var found []Tool
	for _, name := range names {
		if tool, ok := r.sessionTools[name]; ok && tool.Deferred && !r.isToolExplicitlyDisabled(name) {
			found = append(found, tool)
		}
	}
	return found
}

func (r *Registry) dispatchSessionTool(ctx context.Context, call llm.ToolCall) (llm.Message, error) {
	var input struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal([]byte(call.Arguments), &input); err != nil {
		return llm.Message{}, fmt.Errorf("SessionTool arguments: %w", err)
	}
	tool, ok := r.sessionTools[strings.TrimSpace(input.Name)]
	if !ok || !tool.Deferred || r.isToolExplicitlyDisabled(tool.Definition.Name) {
		var names []string
		for name, tool := range r.sessionTools {
			if tool.Deferred && !r.isToolExplicitlyDisabled(name) {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		return llm.Message{}, fmt.Errorf("no session tool %q; available: %s", input.Name, strings.Join(names, ", "))
	}
	arguments := strings.TrimSpace(string(input.Arguments))
	if arguments == "" || arguments == "null" {
		arguments = "{}"
	}
	// Some models send the arguments object as a JSON string.
	var quoted string
	if json.Unmarshal([]byte(arguments), &quoted) == nil {
		arguments = quoted
	}
	content, err := tool.Handler(ctx, llm.ToolCall{ID: call.ID, Name: tool.Definition.Name, Arguments: arguments})
	if err != nil {
		return llm.Message{}, err
	}
	return llm.Message{Role: llm.RoleTool, Content: content, ToolCallID: call.ID}, nil
}
