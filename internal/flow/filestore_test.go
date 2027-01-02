package flow

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	session "github.com/makkalot/caretz/internal/context"
	"github.com/makkalot/caretz/lib/eventstore"
	"github.com/makkalot/caretz/lib/types"
)

type fileEvents struct {
	store *session.EventSessionStore
}

func (f fileEvents) Events(_ context.Context, id string) ([]*types.Event, error) {
	return f.store.GetAllEvents(id)
}

func (f fileEvents) Append(_ context.Context, event *types.Event) error {
	return f.store.Append(event)
}

func newFileEvents(t *testing.T, id string) (fileEvents, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "events.jsonpl")
	return openFileEvents(t, id, path), path
}

func openFileEvents(t *testing.T, id, path string) fileEvents {
	t.Helper()
	log, err := eventstore.NewFileMemoryStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := log.Cleanup(); err != nil {
			t.Error(err)
		}
	})
	store, err := session.NewEventSessionStore("test", id, filepath.Dir(path), log)
	if err != nil {
		t.Fatal(err)
	}
	return fileEvents{store: store}
}

// Use a copy so both stores can clean up their own log files.
func reopenFileEvents(t *testing.T, id, original string) fileEvents {
	t.Helper()
	data, err := os.ReadFile(original)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "events.jsonpl")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return openFileEvents(t, id, path)
}

func TestResumeWithFileStore(t *testing.T) {
	const id = "file-run"
	const large = int64(9007199254740993)
	const want = `{"z":9007199254740993,"a":"\u003ctag\u003e"}`
	type payload struct {
		Z int64  `json:"z"`
		A string `json:"a"`
	}
	c := &calls{}
	role := Role{Prompt: "draft"}
	registry := register(t, func(_ context.Context, s *Steps, raw json.RawMessage) (any, error) {
		var input payload
		if err := json.Unmarshal(raw, &input); err != nil {
			return nil, err
		}
		if input.Z != large {
			return nil, fmt.Errorf("run input lost precision: %d", input.Z)
		}
		saved, err := Do(s, "do", input, func(_ context.Context, in payload) (payload, error) {
			c.add("do")
			return in, nil
		})
		if err != nil {
			return nil, err
		}
		if saved.Z != large {
			return nil, fmt.Errorf("Do output lost precision: %d", saved.Z)
		}
		out, err := Agent[payload, json.RawMessage](s, "agent", role, saved, nil)
		if err == nil && string(out) != want {
			return nil, fmt.Errorf("Agent output = %s, want %s", out, want)
		}
		return out, err
	})
	agent := fakeAgent(func(_ context.Context, req AgentRequest) (AgentResult, error) {
		c.add(req.Key)
		if req.Role.AllowedTools == nil || len(req.Role.AllowedTools) != 0 {
			return AgentResult{}, fmt.Errorf("agent allowlist = %#v, want a non-nil empty slice", req.Role.AllowedTools)
		}
		return AgentResult{Output: json.RawMessage(`{ "z": 9007199254740993, "a": "<tag>" }`)}, nil
	})
	store, path := newFileEvents(t, id)
	run := NewRun(id, registry, store, nil, agent)
	if got, err := run.Start(t.Context(), "research", payload{Z: large, A: "<tag>"}, false); err != nil || string(got) != want {
		t.Fatalf("start = %s, %v", got, err)
	}
	role.AllowedTools = []string{}
	reopened := reopenFileEvents(t, id, path)
	run = NewRun(id, registry, reopened, nil, agent)
	if got, err := run.Resume(t.Context()); err != nil || string(got) != want {
		t.Fatalf("resume = %s, %v", got, err)
	}
	if c.counts["do"] != 1 || c.counts["agent"] != 1 {
		t.Fatalf("finished steps reran: %v", c.counts)
	}
	if err := run.Reset(t.Context(), "agent"); err != nil {
		t.Fatal(err)
	}
	if got, err := run.Resume(t.Context()); err != nil || string(got) != want {
		t.Fatalf("resume after reset = %s, %v", got, err)
	}
	if c.counts["do"] != 1 || c.counts["agent"] != 2 {
		t.Fatalf("reset should rerun only the agent: %v", c.counts)
	}
}
