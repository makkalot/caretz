package tools

import (
	"fmt"
	"strings"

	"github.com/makkalot/caretz/lib/llm"
)

// builtInToolNames lists the names isBuiltInToolName accepts, for resolving
// near-miss spellings of them.
var builtInToolNames = []string{
	"Read", "Edit", "MultiEdit", "Write", "Find", "Bash", "Grep", "Ls",
	"UpdateTasks", "ListTasks", "CallSubagent",
	"WebSearch", "WebFetch", "LocalImage", "SendFile", AskUserToolName,
}

var builtInToolKeys = func() map[string]string {
	keys := make(map[string]string, len(builtInToolNames))
	for _, name := range builtInToolNames {
		keys[toolNameKey(name)] = name
	}
	return keys
}()

// toolNameKey folds the spelling differences small models make in tool
// names: case, and the separators '_', '-', '.' and spaces. "web_search",
// "Web-Search" and "websearch" all fold to the key of "WebSearch".
func toolNameKey(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range strings.TrimSpace(name) {
		switch r {
		case '_', '-', '.', ' ':
			continue
		}
		if 'A' <= r && r <= 'Z' {
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (r *Registry) isKnownToolName(name string) bool {
	if isBuiltInToolName(name) {
		return true
	}
	if r == nil {
		return false
	}
	if _, ok := r.sessionTools[name]; ok {
		return true
	}
	if name == SessionToolName && r.hasDeferredSessionTools() {
		return true
	}
	_, ok := r.customTools[name]
	return ok
}

// ResolveToolName returns the registered tool a call's name refers to,
// ignoring case and '_', '-', '.' or space separators, so "bash" and
// "web_search" resolve to "Bash" and "WebSearch". It reports false when no
// tool matches, or when the folded name matches more than one tool, which
// is never guessed at. It does not check whether the tool is enabled.
func (r *Registry) ResolveToolName(name string) (string, bool) {
	if r.isKnownToolName(name) {
		return name, true
	}
	key := toolNameKey(name)
	if key == "" {
		return name, false
	}
	match := ""
	ambiguous := false
	consider := func(candidate string) {
		if toolNameKey(candidate) != key || candidate == match {
			return
		}
		if match != "" {
			ambiguous = true
		}
		match = candidate
	}
	if builtIn, ok := builtInToolKeys[key]; ok {
		consider(builtIn)
	}
	if r != nil {
		for candidate := range r.sessionTools {
			consider(candidate)
		}
		for candidate := range r.customTools {
			consider(candidate)
		}
	}
	if match == "" || ambiguous {
		return name, false
	}
	return match, true
}

// UnknownToolError reports a tool name that matches no tool, listing the
// tools the model can call instead.
func UnknownToolError(name string, defs []llm.ToolDefinition) error {
	names := make([]string, 0, len(defs))
	for _, def := range defs {
		names = append(names, def.Name)
	}
	if len(names) == 0 {
		return fmt.Errorf("unknown tool %q", name)
	}
	return fmt.Errorf("unknown tool %q; available tools: %s", name, strings.Join(names, ", "))
}

// UnavailableToolError explains why a call to name cannot run: either no
// tool has that name, or the tool exists but is disabled. defs are the tools
// offered to the model on this turn.
func (r *Registry) UnavailableToolError(name string, defs []llm.ToolDefinition) error {
	if _, ok := r.ResolveToolName(name); !ok {
		return UnknownToolError(name, defs)
	}
	return fmt.Errorf("tool %s is disabled", name)
}
