package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/llm"
)

func TestToolsNoticeIsRepeatedOnlyWhenTheConversationLostIt(t *testing.T) {
	registry, err := (&tools.Registry{WorkspaceDir: t.TempDir()}).WithSessionTool(tools.Tool{
		Definition: llm.ToolDefinition{Name: "Probe", Description: "Probe things.", Parameters: map[string]any{"type": "object"}},
		Handler:    func(context.Context, llm.ToolCall) (string, error) { return "probed", nil },
		Deferred:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	loop := &AgentLoop{toolRegistry: registry}
	if got := loop.withToolsNotice("hi"); got != "hi" {
		t.Fatalf("notice before any announcement: %q", got)
	}
	loop.AnnounceSessionTools("Probe", "NotATool")
	first := loop.withToolsNotice("hi")
	if !strings.Contains(first, `<caretz-tools names="Probe">`) || strings.Contains(first, "NotATool") || StripToolsNotice(first) != "hi" {
		t.Fatalf("first notice = %q", first)
	}
	loop.setActiveMessages([]llm.Message{{Role: llm.RoleUser, Content: first}})
	if got := loop.withToolsNotice("next"); got != "next" {
		t.Fatalf("notice repeated while visible: %q", got)
	}
	// Compaction replaced the message that carried the notice.
	loop.setActiveMessages([]llm.Message{{Role: llm.RoleAssistant, Content: "summary"}})
	if got := loop.withToolsNotice("later"); !strings.Contains(got, `<caretz-tools names="Probe">`) {
		t.Fatalf("notice not repeated after it left the conversation: %q", got)
	}
}
