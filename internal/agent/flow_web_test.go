package agent

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/makkalot/caretz/internal/flow"
	"github.com/makkalot/caretz/internal/hooks"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/llm"
)

func TestBackgroundWebHooksAndPermissionRecheck(t *testing.T) {
	const settings = `{
		"permissions":{"deny":["WebFetch(domain:8.8.8.8)"],"ask":["WebFetch(domain:9.9.9.9)"]},
		"hooks":{
			"PreToolUse":[{"matcher":"WebFetch","hooks":[{"type":"command","command":"rewrite"}]}],
			"PostToolUse":[{"matcher":"WebFetch","hooks":[{"type":"command","command":"after"}]}],
			"PostToolUseFailure":[{"matcher":"WebFetch","hooks":[{"type":"command","command":"failed"}]}]
		}
	}`
	for _, tc := range []struct {
		name, updated, stop, wantError string
	}{
		{name: "public rewrite", updated: "https://1.1.1.1/page"},
		{name: "deny rewritten URL", updated: "https://8.8.8.8/denied", wantError: "denied by permission rule"},
		{name: "ask rewritten URL", updated: "https://9.9.9.9/ask", wantError: "no one can approve"},
		{name: "private rewritten URL", updated: "http://127.0.0.1/page", wantError: "blocked private or local address"},
		{name: "stop", stop: `{"continue":false,"stopReason":"stop the flow"}`, wantError: "stopped by hook"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rewrite := tc.stop
			if rewrite == "" {
				rewrite = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","updatedInput":{"url":"` + tc.updated + `","max_bytes":50000}}}`
			}
			runner := &hookRunner{replies: map[string]hooks.CommandResult{
				"rewrite": {Stdout: rewrite},
				"after":   {Stdout: `{"hookSpecificOutput":{"hookEventName":"PostToolUse","updatedToolOutput":"redacted evidence"}}`},
			}}
			session, _ := newHookSession(t, settings, newRecordingParent(), runner)
			var visited []string
			registry := &tools.Registry{HTTPClient: localImageTestHTTP(func(req *http.Request) (*http.Response, error) {
				visited = append(visited, req.URL.String())
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/plain"}},
					Body: io.NopCloser(strings.NewReader("raw evidence"))}, nil
			})}
			if err := session.SwitchRuntime(registry, "test"); err != nil {
				t.Fatal(err)
			}
			owner := &AgentSession{}
			ctx, stop := context.WithCancelCause(t.Context())
			defer stop(nil)
			ctx = context.WithValue(ctx, backgroundWebKey{}, backgroundWebSession{owner: owner, run: session, stop: stop})
			ctx = tools.WithPermissionRequester(ctx, func(_ context.Context, _ llm.ToolCall, _ *tools.PermissionError) (bool, error) {
				t.Error("background tools must not request interactive approval")
				return true, nil
			})
			address, body, err := owner.FetchBackgroundWeb(ctx, tools.WebFetchToolArguments{URL: "https://93.184.216.34/original"})
			if tc.wantError == "" {
				if err != nil || address != tc.updated || body != "redacted evidence" ||
					len(visited) != 1 || visited[0] != tc.updated || len(runner.calls("after")) != 1 {
					t.Fatalf("fetch = %s, %q, %v; visited %v, post hook %v", address, body, err, visited, runner.calls("after"))
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) || len(visited) != 0 {
				t.Fatalf("fetch error = %v, want %q; visited %v", err, tc.wantError, visited)
			} else if tc.stop != "" {
				if !errors.Is(context.Cause(ctx), flow.ErrInterrupted) {
					t.Fatalf("stop cause = %v", context.Cause(ctx))
				}
			} else if len(runner.calls("failed")) != 1 {
				t.Fatalf("failure hook calls = %v", runner.calls("failed"))
			}
		})
	}
}
