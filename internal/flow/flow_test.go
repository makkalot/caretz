package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
	"github.com/makkalot/caretz/lib/types"
)

type memoryEvents struct {
	mu   sync.Mutex
	logs map[string][]*types.Event
	fail func(*types.Event) error
}

func (m *memoryEvents) Events(_ context.Context, id string) ([]*types.Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]*types.Event(nil), m.logs[id]...), nil
}

func (m *memoryEvents) Append(_ context.Context, event *types.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		if err := m.fail(event); err != nil {
			return err
		}
	}
	if m.logs == nil {
		m.logs = make(map[string][]*types.Event)
	}
	id := event.Originator.ID
	m.logs[id] = append(m.logs[id], event)
	return nil
}

type fakeAgent func(context.Context, AgentRequest) (AgentResult, error)

func (f fakeAgent) RunAgent(ctx context.Context, req AgentRequest) (AgentResult, error) {
	return f(ctx, req)
}

type calls struct {
	mu     sync.Mutex
	counts map[string]int
}

func (c *calls) add(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.counts == nil {
		c.counts = make(map[string]int)
	}
	c.counts[key]++
}

func register(t *testing.T, fn Func) *Registry {
	t.Helper()
	r := &Registry{}
	if err := r.Register(Definition{Name: "research", Run: fn}); err != nil {
		t.Fatal(err)
	}
	return r
}

func readState(t *testing.T, store EventStore, id string) State {
	t.Helper()
	events, err := store.Events(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	state, err := Replay(id, events, false)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func fixture(t *testing.T, store EventStore, id string, c *calls) *Run {
	t.Helper()
	registry := register(t, func(_ context.Context, s *Steps, input json.RawMessage) (any, error) {
		round, err := Scope(s, "round 1")
		if err != nil {
			return nil, err
		}
		seed, err := Do(round, "seed", input, func(_ context.Context, in json.RawMessage) (string, error) {
			c.add("round 1/seed")
			var seed string
			err := json.Unmarshal(in, &seed)
			return seed, err
		})
		if err != nil {
			return nil, err
		}
		draft, err := Agent(round, "draft", Role{Prompt: "draft"}, seed, func(out string) error {
			if out == "" {
				return errors.New("empty draft")
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		items, err := Each(round, "items", []string{"b", "a"}, func(id string) string { return id },
			func(_ context.Context, item *Steps, id string) (string, error) {
				return Do(item, "work", draft, func(_ context.Context, in string) (string, error) {
					c.add("round 1/items/" + id + "/work")
					return in + id, nil
				})
			})
		if err != nil {
			return nil, err
		}
		answer, err := Human(round, "approval", eventing.FlowQuestion{Prompt: "Proceed?"})
		if err != nil {
			return nil, err
		}
		if err := errors.Join(items[0].Err, items[1].Err); err != nil {
			return nil, err
		}
		return Do(round, "report", [3]string{items[0].Value, items[1].Value, answer}, func(_ context.Context, parts [3]string) (string, error) {
			c.add("round 1/report")
			return strings.Join(parts[:], ""), nil
		})
	})
	agent := fakeAgent(func(_ context.Context, req AgentRequest) (AgentResult, error) {
		c.add(req.Key)
		return AgentResult{Output: req.Input, Usage: llm.Usage{TotalTokens: 41000}, ChildSessionID: "fresh-child"}, nil
	})
	return NewRun(id, registry, store, nil, agent)
}

func TestResumeEveryEventPrefix(t *testing.T) {
	t.Run("memory", func(t *testing.T) {
		testResumeEveryEventPrefix(t, func(_ *testing.T, id string, prefix []*types.Event) EventStore {
			return &memoryEvents{logs: map[string][]*types.Event{id: append([]*types.Event(nil), prefix...)}}
		})
	})
	t.Run("file", func(t *testing.T) {
		testResumeEveryEventPrefix(t, func(t *testing.T, id string, prefix []*types.Event) EventStore {
			store, path := newFileEvents(t, id)
			for _, event := range prefix {
				copy := *event
				originator := *event.Originator
				copy.Originator = &originator
				if err := store.Append(t.Context(), &copy); err != nil {
					t.Fatal(err)
				}
			}
			return reopenFileEvents(t, id, path)
		})
	})
}

func testResumeEveryEventPrefix(t *testing.T, newStore func(*testing.T, string, []*types.Event) EventStore) {
	t.Helper()
	const id = "4f2a-run"
	const question = "round 1/approval"
	store := newStore(t, id, nil)
	baseline := fixture(t, store, id, &calls{})
	if _, err := baseline.Start(t.Context(), "research", "seed", false); !errors.Is(err, ErrWaiting) {
		t.Fatalf("start: %v", err)
	}
	if err := baseline.Answer(t.Context(), question, "go"); err != nil {
		t.Fatal(err)
	}
	want, err := baseline.Resume(t.Context())
	if err != nil || string(want) != `"seedbseedago"` {
		t.Fatalf("baseline = %s, %v", want, err)
	}
	log, err := store.Events(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	for k := 0; k <= len(log); k++ {
		t.Run(fmt.Sprint(k), func(t *testing.T) {
			store := newStore(t, id, log[:k])
			c := &calls{}
			run := fixture(t, store, id, c)
			before := readState(t, store, id)
			var got json.RawMessage
			var err error
			if k == 0 {
				got, err = run.Start(t.Context(), "research", "seed", false)
			} else {
				got, err = run.Resume(t.Context())
			}
			if errors.Is(err, ErrWaiting) {
				if err := run.Answer(t.Context(), question, "go"); err != nil {
					t.Fatal(err)
				}
				got, err = run.Resume(t.Context())
			}
			if err != nil || string(got) != string(want) {
				t.Fatalf("got %s, %v, want %s", got, err, want)
			}
			after := readState(t, store, id)
			if after.Status != eventing.FlowDone || after.Completed != 5 || after.Active != 0 ||
				after.TotalTokens != 41000 || after.Pending != nil || !strings.Contains(after.Progress(), "41k tokens") {
				t.Fatalf("final state = %+v", after)
			}
			for key := range after.Steps {
				want := 1
				if before.Steps[key].Status == eventing.FlowDone {
					want = 0
				}
				if c.counts[key] != want {
					t.Errorf("%s ran %d times, want %d", key, c.counts[key], want)
				}
			}
		})
	}
}

func TestRoleChangeResetAndRestart(t *testing.T) {
	c := &calls{}
	role := Role{Prompt: "first"}
	registry := register(t, func(_ context.Context, s *Steps, _ json.RawMessage) (any, error) {
		for _, key := range []string{"independent", "same-result"} {
			if _, err := Do(s, key, 0, func(_ context.Context, n int) (int, error) {
				c.add(key)
				return n, nil
			}); err != nil {
				return nil, err
			}
		}
		draft, err := Agent[int, string](s, "role", role, 0, nil)
		if err != nil {
			return nil, err
		}
		return Do(s, "downstream", draft, func(_ context.Context, draft string) (string, error) {
			c.add("downstream")
			return draft, nil
		})
	})
	agent := fakeAgent(func(_ context.Context, req AgentRequest) (AgentResult, error) {
		c.add(req.Key)
		data, err := json.Marshal(req.Role.Prompt)
		return AgentResult{Output: data, ChildSessionID: "child"}, err
	})
	store := &memoryEvents{}
	run := NewRun("before", registry, store, nil, agent)
	if _, err := run.Start(t.Context(), "research", nil, false); err != nil {
		t.Fatal(err)
	}
	role.Prompt = "changed"
	if got, err := run.Resume(t.Context()); err != nil || string(got) != `"changed"` {
		t.Fatalf("changed role: %s, %v", got, err)
	}
	want := map[string]int{"independent": 1, "same-result": 1, "role": 2, "downstream": 2}
	if !reflect.DeepEqual(c.counts, want) {
		t.Fatalf("after prompt change = %v, want %v", c.counts, want)
	}
	if err := run.Reset(t.Context(), "role"); err != nil {
		t.Fatal(err)
	}
	if _, err := run.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	want["role"]++
	if !reflect.DeepEqual(c.counts, want) {
		t.Fatalf("after reset = %v, want %v", c.counts, want)
	}
	revision := readState(t, store, "before").Revision
	fresh := NewRun("after", registry, store, nil, agent)
	if _, err := run.Restart(t.Context(), fresh, false); err != nil {
		t.Fatal(err)
	}
	for key := range want {
		want[key]++
	}
	if !reflect.DeepEqual(c.counts, want) || readState(t, store, "before").Revision != revision {
		t.Fatalf("after restart = %v, want %v and old revision %d", c.counts, want, revision)
	}
}

func TestHumanRestartAndDefault(t *testing.T) {
	defaultAnswer := "yes"
	registry := register(t, func(_ context.Context, s *Steps, _ json.RawMessage) (any, error) {
		return Human(s, "ask", eventing.FlowQuestion{Prompt: "Proceed?", Default: &defaultAnswer})
	})
	store := &memoryEvents{}
	run := NewRun("first", registry, store, nil, nil)
	if _, err := run.Start(t.Context(), "research", nil, false); !errors.Is(err, ErrWaiting) {
		t.Fatalf("start: %v", err)
	}
	if err := run.Answer(t.Context(), "ask", "first answer"); err != nil {
		t.Fatal(err)
	}
	reopened := NewRun("first", registry, store, nil, nil)
	if got, err := reopened.Resume(t.Context()); err != nil || string(got) != `"first answer"` {
		t.Fatalf("reopened: %s, %v", got, err)
	}
	fresh := NewRun("second", registry, store, nil, nil)
	if _, err := reopened.Restart(t.Context(), fresh, false); !errors.Is(err, ErrWaiting) {
		t.Fatalf("restart: %v", err)
	}
	reopened = NewRun("second", registry, store, nil, nil)
	if _, err := reopened.Resume(t.Context()); !errors.Is(err, ErrWaiting) {
		t.Fatalf("resume pending: %v", err)
	}
	if err := reopened.Answer(t.Context(), "ask", "second answer"); err != nil {
		t.Fatal(err)
	}
	if got, err := reopened.Resume(t.Context()); err != nil || string(got) != `"second answer"` {
		t.Fatalf("reopened after restart: %s, %v", got, err)
	}
	auto := NewRun("auto", registry, store, nil, nil)
	if got, err := auto.Start(t.Context(), "research", nil, true); err != nil || string(got) != `"yes"` {
		t.Fatalf("auto: %s, %v", got, err)
	}
	state := readState(t, store, "auto")
	answer := state.questions["ask"].Answer
	if answer == nil || !answer.UsedDefault || answer.Text != defaultAnswer {
		t.Fatalf("auto answer = %+v", answer)
	}
	events, err := store.Events(t.Context(), "auto")
	if err != nil {
		t.Fatal(err)
	}
	prefix := &memoryEvents{logs: map[string][]*types.Event{"auto": events[:2:2]}}
	resumed := NewRun("auto", registry, prefix, nil, nil)
	if got, err := resumed.Resume(t.Context()); err != nil || string(got) != `"yes"` {
		t.Fatalf("resume before default was saved: %s, %v", got, err)
	}
	if answer := readState(t, prefix, "auto").questions["ask"].Answer; answer == nil || !answer.UsedDefault {
		t.Fatalf("resumed default answer = %+v", answer)
	}
	attended := NewRun("attended", registry, store, nil, nil)
	if _, err := auto.Restart(t.Context(), attended, false); !errors.Is(err, ErrWaiting) {
		t.Fatalf("restart with yes disabled: %v", err)
	}
	if state := readState(t, store, "attended"); state.AutoApprove || state.Pending == nil {
		t.Fatalf("attended restart = %+v", state)
	}
}

func TestResetQuestion(t *testing.T) {
	const id = "reset-question"
	registry := register(t, func(_ context.Context, s *Steps, _ json.RawMessage) (any, error) {
		return Human(s, "ask", eventing.FlowQuestion{Prompt: "Proceed?"})
	})
	store := &memoryEvents{}
	run := NewRun(id, registry, store, nil, nil)
	if _, err := run.Start(t.Context(), "research", nil, false); !errors.Is(err, ErrWaiting) {
		t.Fatalf("start: %v", err)
	}
	if err := run.Answer(t.Context(), "ask", "old answer"); err != nil {
		t.Fatal(err)
	}
	if err := run.Reset(t.Context(), "ask"); err != nil {
		t.Fatal(err)
	}
	if _, err := run.Resume(t.Context()); !errors.Is(err, ErrWaiting) {
		t.Fatalf("resume after reset: %v", err)
	}
	if err := run.Reset(t.Context(), "ask"); err != nil {
		t.Fatal(err)
	}
	if state := readState(t, store, id); state.Pending != nil {
		t.Fatalf("reset kept pending question: %+v", state.Pending)
	}
	if _, err := run.Resume(t.Context()); !errors.Is(err, ErrWaiting) {
		t.Fatalf("resume after resetting a pending question: %v", err)
	}
	if err := run.Answer(t.Context(), "ask", "new answer"); err != nil {
		t.Fatal(err)
	}
	if got, err := run.Resume(t.Context()); err != nil || string(got) != `"new answer"` {
		t.Fatalf("resume = %s, %v", got, err)
	}
}

func TestCancelWithInterruptedCause(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	registry := register(t, func(ctx context.Context, _ *Steps, _ json.RawMessage) (any, error) {
		cancel(ErrInterrupted)
		return nil, ctx.Err()
	})
	store := &memoryEvents{}
	run := NewRun("interrupt", registry, store, nil, nil)
	if _, err := run.Start(ctx, "research", nil, false); !errors.Is(err, ErrInterrupted) {
		t.Fatalf("start: %v", err)
	}
	if status := readState(t, store, "interrupt").Status; status != eventing.FlowInterrupted {
		t.Fatalf("status = %s, want interrupted", status)
	}
}

func TestAgentRejectsEmptyOutput(t *testing.T) {
	const id = "empty-output"
	registry := register(t, func(_ context.Context, s *Steps, _ json.RawMessage) (any, error) {
		return Agent[string, json.RawMessage](s, "role", Role{Prompt: "draft"}, "input", nil)
	})
	agent := fakeAgent(func(context.Context, AgentRequest) (AgentResult, error) {
		return AgentResult{}, nil
	})
	store := &memoryEvents{}
	run := NewRun(id, registry, store, nil, agent)
	if _, err := run.Start(t.Context(), "research", nil, false); err == nil || !strings.Contains(err.Error(), "empty step output") {
		t.Fatalf("start error = %v, want empty output error", err)
	}
	state := readState(t, store, id)
	step := state.Steps["role"]
	if state.Status != eventing.FlowFailed || step.Status != eventing.FlowFailed || step.Output != nil {
		t.Fatalf("run status = %s, step = %+v", state.Status, step)
	}
}

func TestAgentValidationAndAttemptMetadata(t *testing.T) {
	type result struct {
		Value string `json:"value"`
	}
	invalid := errors.New("empty value")
	registry := register(t, func(_ context.Context, s *Steps, _ json.RawMessage) (any, error) {
		return Agent(s, "role", Role{Prompt: "prompt", Model: "model", AllowedTools: []string{"read"}}, "input",
			func(out result) error {
				if out.Value == "" {
					return invalid
				}
				return nil
			})
	})
	calls := 0
	agent := fakeAgent(func(_ context.Context, req AgentRequest) (AgentResult, error) {
		if req.RunID != "valid" || req.Key != "role" || string(req.Input) != `"input"` ||
			req.Role.Prompt != "prompt" || req.Role.Model != "model" ||
			!reflect.DeepEqual(req.Role.AllowedTools, []string{"read"}) {
			t.Errorf("agent request = %+v", req)
		}
		calls++
		output := json.RawMessage(`{}`)
		if calls > 1 {
			output = json.RawMessage(`{"value":"valid"}`)
		}
		return AgentResult{Output: output, Usage: llm.Usage{TotalTokens: 10}, ChildSessionID: fmt.Sprint(calls)}, nil
	})
	store := &memoryEvents{}
	run := NewRun("valid", registry, store, nil, agent)
	if _, err := run.Start(t.Context(), "research", nil, false); !errors.Is(err, invalid) {
		t.Fatalf("start: %v", err)
	}
	failed := readState(t, store, "valid")
	if step := failed.Steps["role"]; failed.Status != eventing.FlowFailed || failed.TotalTokens != 10 ||
		step.Status != eventing.FlowFailed || step.ChildSessionID != "1" || step.Output != nil {
		t.Fatalf("failed run = %+v, step = %+v", failed, step)
	}
	for range 2 {
		if got, err := run.Resume(t.Context()); err != nil || string(got) != `{"value":"valid"}` {
			t.Fatalf("resume: %s, %v", got, err)
		}
	}
	done := readState(t, store, "valid")
	if calls != 2 || done.TotalTokens != 20 || done.Steps["role"].ChildSessionID != "2" {
		t.Fatalf("completed run = %+v after %d calls", done, calls)
	}
}

func TestRegistry(t *testing.T) {
	r := &Registry{}
	fn := func(context.Context, *Steps, json.RawMessage) (any, error) { return nil, nil }
	for _, def := range []Definition{
		{Name: "z", Run: fn},
		{Name: "a", Description: "lookup me", AllowModelStart: true, EditsFiles: true, Run: fn},
	} {
		if err := r.Register(def); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Register(Definition{Name: "a", Run: fn}); err == nil {
		t.Fatal("duplicate registration succeeded")
	}
	def, ok := r.Lookup("a")
	if !ok || !def.AllowModelStart || !def.EditsFiles || def.Description != "lookup me" {
		t.Fatalf("lookup = %+v, %v", def, ok)
	}
	list := r.List()
	if len(list) != 2 || list[0].Name != "a" || list[1].Name != "z" {
		t.Fatalf("list = %+v", list)
	}
}
