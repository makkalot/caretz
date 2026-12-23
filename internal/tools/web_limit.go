package tools

import (
	"context"
	"fmt"
	"sync"
)

const DefaultWebSearchesPerTurn = 15

type WebSearchConfig struct {
	MaxPerTurn *int `json:"maxPerTurn"`
}

func (r *Registry) webSearchMaxPerTurn() (int, error) {
	cfg, err := decodeToolConfig[WebSearchConfig](r.toolConfigFor("webSearch"))
	if err != nil {
		return 0, fmt.Errorf("tools.webSearch: %w", err)
	}
	if cfg.MaxPerTurn == nil {
		return DefaultWebSearchesPerTurn, nil
	}
	if *cfg.MaxPerTurn < 0 {
		return 0, fmt.Errorf("tools.webSearch.maxPerTurn must be non-negative")
	}
	return *cfg.MaxPerTurn, nil
}

type webSearchTurnKey struct{}

type webSearchTurn struct {
	mu   sync.Mutex
	max  int
	used int
}

// WithWebSearchTurn starts a fresh search budget, replacing any parent's budget.
func (r *Registry) WithWebSearchTurn(ctx context.Context) (context.Context, error) {
	return r.WithWebSearchBudget(ctx, 0)
}

// WithWebSearchBudget starts a shared budget with previously recorded searches charged.
func (r *Registry) WithWebSearchBudget(ctx context.Context, used int) (context.Context, error) {
	maxPerTurn, err := r.webSearchMaxPerTurn()
	if err != nil {
		return nil, err
	}
	return context.WithValue(ctx, webSearchTurnKey{}, &webSearchTurn{max: maxPerTurn, used: used}), nil
}

func takeWebSearch(ctx context.Context) (notice string, err error) {
	turn, _ := ctx.Value(webSearchTurnKey{}).(*webSearchTurn)
	// Every agent turn installs a counter. Direct registry calls outside a turn are unlimited.
	if turn == nil || turn.max == 0 {
		return "", nil
	}
	turn.mu.Lock()
	defer turn.mu.Unlock()
	if turn.used >= turn.max {
		return "", fmt.Errorf("web search limit reached (%d this turn). Answer with what you have and say what you could not verify", turn.max)
	}
	turn.used++
	remaining := turn.max - turn.used
	if remaining == 1 {
		return "\n[1 web search left this turn]", nil
	}
	if remaining <= 3 {
		return fmt.Sprintf("\n[%d web searches left this turn]", remaining), nil
	}
	return "", nil
}
