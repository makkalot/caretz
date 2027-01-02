// Package flow executes and replays registered Go flows.
package flow

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync"
)

// Func is called from the top on every execution. Code between primitives
// should be deterministic. Put external reads and side effects in steps.
type Func func(context.Context, *Steps, json.RawMessage) (any, error)

type Definition struct {
	Name            string
	Description     string
	AllowModelStart bool
	EditsFiles      bool
	// CheckStart checks runtime prerequisites before a new run is prepared.
	CheckStart func() error
	Run        Func
}

type Registry struct {
	mu    sync.RWMutex
	flows map[string]Definition
}

func (r *Registry) Register(flow Definition) error {
	if flow.Name == "" || flow.Run == nil {
		return fmt.Errorf("a flow needs a name and a function")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.flows[flow.Name]; ok {
		return fmt.Errorf("flow %q is already registered", flow.Name)
	}
	if r.flows == nil {
		r.flows = make(map[string]Definition)
	}
	r.flows[flow.Name] = flow
	return nil
}

func (r *Registry) Lookup(name string) (Definition, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	flow, ok := r.flows[name]
	return flow, ok
}

func (r *Registry) List() []Definition {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := slices.Sorted(maps.Keys(r.flows))
	flows := make([]Definition, 0, len(names))
	for _, name := range names {
		flows = append(flows, r.flows[name])
	}
	return flows
}
