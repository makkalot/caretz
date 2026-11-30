package llm

import (
	"context"
	"net/http"
	"sync"
)

// ChatGPT plan usage routes requests by headers, not by the request body:
// the backend derives prompt-cache affinity from the session-id header, and
// pins a turn to one server with a sticky-routing token that it returns on
// the turn's first response and expects back on every later request of that
// turn. Without them, steps of one turn land on servers that don't hold the
// cached prefix. This mirrors the Codex CLI's client contract.
const (
	chatGPTSessionIDHeader = "session-id"
	chatGPTTurnStateHeader = "x-codex-turn-state"
)

type turnStateKey struct{}

// turnState holds the sticky-routing token for one turn. The first token
// the server returns wins, as the token must not change within a turn.
type turnState struct {
	mu    sync.Mutex
	token string
}

// WithTurnState starts a turn's routing scope. Every request made with the
// returned context, or one derived from it, shares the turn's token. Call it
// once per turn: carrying a token into the next turn breaks routing.
func WithTurnState(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, turnStateKey{}, &turnState{})
}

func turnStateFromContext(ctx context.Context) *turnState {
	if ctx == nil {
		return nil
	}
	state, _ := ctx.Value(turnStateKey{}).(*turnState)
	return state
}

func (s *turnState) get() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}

func (s *turnState) capture(token string) {
	if s == nil || token == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == "" {
		s.token = token
	}
}

// setChatGPTRoutingHeaders adds the session and turn routing headers to a
// plan request.
func setChatGPTRoutingHeaders(req *http.Request) {
	ctx := req.Context()
	if sessionID := sessionIDFromContext(ctx); sessionID != "" {
		req.Header.Set(chatGPTSessionIDHeader, sessionID)
	}
	if token := turnStateFromContext(ctx).get(); token != "" {
		req.Header.Set(chatGPTTurnStateHeader, token)
	}
}

// captureChatGPTTurnState keeps the turn's routing token from a response.
func captureChatGPTTurnState(ctx context.Context, resp *http.Response) {
	if resp == nil {
		return
	}
	turnStateFromContext(ctx).capture(resp.Header.Get(chatGPTTurnStateHeader))
}
