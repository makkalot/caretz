package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/types"
)

func TestEachPreservesOrderAndRetriesOnlyFailedItems(t *testing.T) {
	bad := errors.New("bad item")
	items := []string{"c", "broken", "a"}
	c := &calls{}
	fail := true
	registry := register(t, func(_ context.Context, s *Steps, _ json.RawMessage) (any, error) {
		results, err := Each(s, "items", items, func(item string) string { return item },
			func(_ context.Context, s *Steps, item string) (string, error) {
				return Do(s, "work", item, func(_ context.Context, item string) (string, error) {
					c.add(item)
					if item == "broken" && fail {
						return "", bad
					}
					return item, nil
				})
			})
		if err != nil {
			return nil, err
		}
		var values []string
		for i, result := range results {
			if fail && items[i] == "broken" {
				if !errors.Is(result.Err, bad) {
					return nil, fmt.Errorf("item error = %v, want %w", result.Err, bad)
				}
			} else if result.Err != nil || result.Value != items[i] {
				return nil, fmt.Errorf("result %d = %+v, want %s", i, result, items[i])
			}
			values = append(values, result.Value)
		}
		return values, nil
	})
	store := &memoryEvents{}
	run := NewRun("items", registry, store, nil, nil)
	if got, err := run.Start(t.Context(), "research", nil, false); err != nil || string(got) != `["c","","a"]` {
		t.Fatalf("start: %s, %v", got, err)
	}
	failed := readState(t, store, "items").Steps["items/broken/work"]
	if failed.Status != eventing.FlowFailed || failed.Error != bad.Error() {
		t.Fatalf("failed step = %+v", failed)
	}
	fail = false
	slices.Reverse(items)
	if got, err := run.Resume(t.Context()); err != nil || string(got) != `["a","broken","c"]` {
		t.Fatalf("resume: %s, %v", got, err)
	}
	if c.counts["a"] != 1 || c.counts["c"] != 1 || c.counts["broken"] != 2 {
		t.Fatalf("calls = %v", c.counts)
	}
}

func TestEachConcurrencyAndCancellation(t *testing.T) {
	for _, cancelRun := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelRun), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			entered := make(chan struct{}, 10)
			release := make(chan struct{})
			var active, maxActive, calls, cancelled atomic.Int32
			registry := register(t, func(_ context.Context, s *Steps, _ json.RawMessage) (any, error) {
				return Each(s, "items", []int{1, 2, 3, 4, 5, 6}, func(i int) string { return fmt.Sprint(i) },
					func(ctx context.Context, s *Steps, i int) (int, error) {
						return Do(s, "work", i, func(ctx context.Context, i int) (int, error) {
							calls.Add(1)
							n := active.Add(1)
							defer active.Add(-1)
							for prev := maxActive.Load(); n > prev && !maxActive.CompareAndSwap(prev, n); prev = maxActive.Load() {
							}
							entered <- struct{}{}
							select {
							case <-release:
								return i, nil
							case <-ctx.Done():
								cancelled.Add(1)
								return 0, ctx.Err()
							}
						})
					})
			})
			store := &memoryEvents{}
			run := NewRun("parallel", registry, store, nil, nil)
			done := make(chan error, 1)
			go func() {
				_, err := run.Start(ctx, "research", nil, false)
				done <- err
			}()
			for range 3 {
				select {
				case <-entered:
				case err := <-done:
					t.Fatalf("run exited early: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			events, err := store.Events(ctx, "parallel")
			if err != nil {
				t.Fatal(err)
			}
			live, err := Replay("parallel", events, true)
			if err != nil || live.Status != eventing.FlowRunning || live.Active != 3 {
				t.Errorf("live state = %+v, %v", live, err)
			}
			if status := readState(t, store, "parallel").Status; status != eventing.FlowInterrupted {
				t.Errorf("offline status = %s", status)
			}
			if cancelRun {
				cancel()
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Fatalf("cancel: %v", err)
				}
				if calls.Load() != 3 || cancelled.Load() != 3 || readState(t, store, "parallel").Status != eventing.FlowCancelled {
					t.Fatalf("cancelled %d of %d calls", cancelled.Load(), calls.Load())
				}
			} else {
				close(release)
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				if calls.Load() != 6 {
					t.Fatalf("calls = %d", calls.Load())
				}
			}
			if maxActive.Load() != 3 {
				t.Fatalf("peak concurrency = %d", maxActive.Load())
			}
		})
	}
}

func TestEachSaveFailureCancelsSiblingsAndRun(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	saveErr := errors.New("store failed")
	store := &memoryEvents{fail: func(e *types.Event) error {
		if e.EventType == eventing.FlowStepCompleted {
			return saveErr
		}
		return nil
	}}
	siblingStarted := make(chan struct{})
	var siblingCancelled atomic.Bool
	registry := register(t, func(_ context.Context, s *Steps, _ json.RawMessage) (any, error) {
		// Even a flow function that ignores the Each error cannot finish this run.
		_, _ = Each(s, "items", []string{"a", "b"}, func(item string) string { return item },
			func(_ context.Context, s *Steps, item string) (string, error) {
				return Do(s, "work", item, func(ctx context.Context, item string) (string, error) {
					if item == "a" {
						select {
						case <-siblingStarted:
							return item, nil
						case <-ctx.Done():
							return "", ctx.Err()
						}
					}
					close(siblingStarted)
					<-ctx.Done()
					siblingCancelled.Store(true)
					return "", ctx.Err()
				})
			})
		return "ignored", nil
	})
	run := NewRun("save-fails", registry, store, nil, nil)
	if _, err := run.Start(ctx, "research", nil, false); !errors.Is(err, saveErr) {
		t.Fatalf("start: %v", err)
	}
	if !siblingCancelled.Load() || readState(t, store, "save-fails").Status != eventing.FlowInterrupted {
		t.Fatal("save failure did not interrupt the run and its sibling")
	}
}

func TestDuplicateKeysAndHumanInsideEach(t *testing.T) {
	t.Run("steps", func(t *testing.T) {
		registry := register(t, func(_ context.Context, s *Steps, _ json.RawMessage) (any, error) {
			if _, err := Scope(s, "same"); err != nil {
				return nil, err
			}
			return Scope(s, "same")
		})
		run := NewRun("duplicate", registry, &memoryEvents{}, nil, nil)
		if _, err := run.Start(t.Context(), "research", nil, false); err == nil || !strings.Contains(err.Error(), "duplicate flow key") {
			t.Fatalf("start: %v", err)
		}
	})
	t.Run("item IDs", func(t *testing.T) {
		registry := register(t, func(_ context.Context, s *Steps, _ json.RawMessage) (any, error) {
			return Each(s, "items", []string{"same", "same"}, func(i string) string { return i },
				func(_ context.Context, _ *Steps, item string) (string, error) {
					t.Error("ran an item despite duplicate IDs")
					return item, nil
				})
		})
		run := NewRun("duplicate", registry, &memoryEvents{}, nil, nil)
		if _, err := run.Start(t.Context(), "research", nil, false); err == nil || !strings.Contains(err.Error(), "items/same") {
			t.Fatalf("start: %v", err)
		}
	})
	for _, scope := range []string{"item", "outer"} {
		t.Run("Human/"+scope, func(t *testing.T) {
			registry := register(t, func(_ context.Context, s *Steps, _ json.RawMessage) (any, error) {
				results, err := Each(s, "items", []string{"a"}, func(i string) string { return i },
					func(_ context.Context, item *Steps, _ string) (string, error) {
						if scope == "outer" {
							item = s
						}
						return Human(item, "ask", eventing.FlowQuestion{Prompt: "Wait?"})
					})
				if err != nil {
					return nil, err
				}
				if results[0].Err == nil {
					return nil, fmt.Errorf("Human inside Each succeeded")
				}
				return results[0].Err.Error(), nil
			})
			store := &memoryEvents{}
			run := NewRun("in-each", registry, store, nil, nil)
			if got, err := run.Start(t.Context(), "research", nil, false); err != nil || !strings.Contains(string(got), "Human cannot be called inside Each") {
				t.Fatalf("start: %s, %v", got, err)
			}
			if readState(t, store, "in-each").Pending != nil {
				t.Fatal("Human inside Each persisted a question")
			}
		})
	}
}
