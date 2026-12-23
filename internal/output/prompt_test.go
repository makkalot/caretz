package output

import (
	"bytes"
	"testing"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
)

func TestPromptOutputWritesOnlyRawFinalResponse(t *testing.T) {
	var stdout bytes.Buffer
	out := NewPromptOutput(&stdout, &bytes.Buffer{})

	response := eventing.NewLLMAgentResponseWithReasoning("ch", "", 0, llm.Message{Role: llm.RoleAssistant, Content: "# Title\n\n**done**\n\n"}, llm.Usage{TotalTokens: 10}, 10, "", llm.Speed{}, 0)
	if err := out.HandleLLMAgentResponseCreated(response); err != nil {
		t.Fatalf("HandleLLMAgentResponseCreated() error = %v", err)
	}
	empty := eventing.NewLLMAgentResponseWithReasoning("ch", "", 0, llm.Message{Role: llm.RoleAssistant, Content: "  "}, llm.Usage{}, 0, "", llm.Speed{}, 0)
	if err := out.HandleLLMAgentResponseCreated(empty); err != nil {
		t.Fatalf("HandleLLMAgentResponseCreated(empty) error = %v", err)
	}

	if got, want := stdout.String(), "# Title\n\n**done**\n"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}

func TestPromptOutputShowsHookNoticesAndFlowProgressOnStderr(t *testing.T) {
	var stdout, stderr bytes.Buffer
	out := NewPromptOutput(&stdout, &stderr)

	for _, event := range []struct{ source, message string }{
		{agent.HooksStatusSource, "Stop hooks skipped"},
		{agent.HookRunStatusSource, "Stop: tests (exit 2, 10ms)"},
		{"compaction", "compacting context"},
		{eventing.AsyncRunFlow, "research · 1/2 steps"},
	} {
		if err := out.HandleStatusUpdated(eventing.NewStatusUpdated("ch", event.source, event.message)); err != nil {
			t.Fatalf("HandleStatusUpdated(%s) error = %v", event.source, err)
		}
	}

	if got, want := stderr.String(), "[hooks] Stop hooks skipped\n[flow] research · 1/2 steps\n"; got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want it left for the answer", stdout.String())
	}
}
