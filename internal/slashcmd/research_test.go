package slashcmd

import (
	"strings"
	"testing"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/tools"
)

func TestResearchRequiresWebFetchInSubagentPolicy(t *testing.T) {
	registry := (&tools.Registry{BraveSearchAPIKey: "test"}).WithSubagentTools(tools.SubagentTools{
		DisabledTools: map[string]bool{"WebFetch": true},
	})
	session, err := agent.NewAgentSession("test", "research-policy", agent.SessionParams{
		BaseDir: t.TempDir(), WorkspaceDir: t.TempDir(), Provider: &goalMockProvider{}, ToolRegistry: registry,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	if !session.ToolRegistry().IsToolEnabled("WebFetch") {
		t.Fatal("test requires WebFetch enabled for the main session")
	}
	_, err = (ResearchCommand{}).Run(t.Context(), session, "--yes test question")
	if err == nil || !strings.Contains(err.Error(), "/research requires WebFetch") || session.BackgroundSubagentsRunning() != 0 {
		t.Fatalf("research start = %v, background runs = %d", err, session.BackgroundSubagentsRunning())
	}
}
