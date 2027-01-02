package agent

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/makkalot/caretz/internal/sessiontools"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/llm"
)

var toolsNoticePattern = regexp.MustCompile(`(?s)\n*<caretz-tools names="([^"]*)">.*?</caretz-tools>`)

func (a *AgentSession) announcePromptTools(prompt string) {
	a.integrationMu.Lock()
	var announcers []sessiontools.PromptToolAnnouncer
	for _, integration := range a.integrations {
		if announcer, ok := integration.(sessiontools.PromptToolAnnouncer); ok {
			announcers = append(announcers, announcer)
		}
	}
	a.integrationMu.Unlock()
	for _, announcer := range announcers {
		if names := announcer.PromptTools(prompt); len(names) != 0 {
			a.AnnounceSessionTools(names...)
		}
	}
}

// AnnounceSessionTools asks for the deferred session tools among names to be
// described to the model. The description goes on the next user message, not
// into the tool definitions or system prompt, so the provider's prompt cache
// stays valid; the model calls the tools through SessionTool. A tool is
// described again only when the conversation no longer shows its notice,
// as after compaction.
func (a *AgentLoop) AnnounceSessionTools(names ...string) {
	a.toolsNoticeMu.Lock()
	defer a.toolsNoticeMu.Unlock()
	for _, name := range names {
		if !containsString(a.toolsNotice, name) {
			a.toolsNotice = append(a.toolsNotice, name)
		}
	}
}

// withToolsNotice appends a <caretz-tools> notice to user message content
// when a tool asked for by AnnounceSessionTools is not described in the
// active conversation.
func (a *AgentLoop) withToolsNotice(content string) string {
	a.toolsNoticeMu.Lock()
	names := append([]string(nil), a.toolsNotice...)
	a.toolsNoticeMu.Unlock()
	if len(names) == 0 {
		return content
	}
	deferred := a.ToolRegistry().DeferredSessionTools(names...)
	announced := announcedSessionTools(a.activeMessages())
	for _, tool := range deferred {
		if !announced[tool.Definition.Name] {
			return content + "\n\n" + formatToolsNotice(deferred)
		}
	}
	return content
}

func announcedSessionTools(messages []llm.Message) map[string]bool {
	announced := map[string]bool{}
	for _, message := range messages {
		if message.Role != llm.RoleUser {
			continue
		}
		for _, match := range toolsNoticePattern.FindAllStringSubmatch(message.Content, -1) {
			for _, name := range strings.Split(match[1], ",") {
				announced[name] = true
			}
		}
	}
	return announced
}

func formatToolsNotice(deferred []tools.Tool) string {
	names := make([]string, 0, len(deferred))
	var body strings.Builder
	for _, tool := range deferred {
		names = append(names, tool.Definition.Name)
		schema, _ := json.Marshal(tool.Definition.Parameters)
		body.WriteString("\n- " + tool.Definition.Name + ": " + tool.Definition.Description + "\n  arguments schema: " + string(schema))
	}
	return `<caretz-tools names="` + strings.Join(names, ",") + `">` +
		"These tools are available now. Call one with SessionTool, for example {\"name\": \"" + names[0] + "\", \"arguments\": {...}}." +
		body.String() + "\n</caretz-tools>"
}

// StripToolsNotice removes the tool notices caretz appends to user messages
// so replayed conversations show what the user typed.
func StripToolsNotice(content string) string {
	if !strings.Contains(content, "<caretz-tools ") {
		return content
	}
	return toolsNoticePattern.ReplaceAllString(content, "")
}

func containsString(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}
