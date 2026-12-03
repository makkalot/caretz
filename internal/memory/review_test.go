package memory

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
	libmemory "github.com/makkalot/caretz/lib/memory"
	"github.com/makkalot/caretz/lib/types"
)

// fakeModel answers every review with reply, or fails with err.
type fakeModel struct {
	name, url, reply string
	err              error
	requests         []string
}

func (m *fakeModel) Chat(_ string, messages []llm.Message, _ []llm.ToolDefinition, _ func(string)) (llm.Response, error) {
	m.requests = append(m.requests, messages[len(messages)-1].Content)
	if m.err != nil {
		return llm.Response{}, m.err
	}
	return llm.Response{Content: m.reply}, nil
}
func (m *fakeModel) GetModel() string   { return m.name }
func (m *fakeModel) GetBaseURL() string { return m.url }

// fakeHost is a session: its audit log, and the models refs resolve to.
type fakeHost struct {
	mu      sync.Mutex
	events  []*types.Event
	notices []string
	models  map[string]*fakeModel
}

func (h *fakeHost) ChannelID() string    { return "s1" }
func (h *fakeHost) LLMSessionID() string { return "s1" }
func (h *fakeHost) AuditEvents() ([]*types.Event, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]*types.Event{}, h.events...), nil
}
func (h *fakeHost) AppendAuditEvent(e *types.Event) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, e)
	return nil
}
func (h *fakeHost) PublishAuditEvent(e *types.Event) error {
	var status eventing.Status
	_ = json.Unmarshal([]byte(e.Payload), &status)
	h.notices = append(h.notices, status.Message)
	return nil
}
func (h *fakeHost) SubscribeAuditEvents(...string) (eventing.Subscription, error) {
	return nil, nil
}
func (h *fakeHost) ModelProvider(_ context.Context, ref, _ string) (llm.Provider, error) {
	return h.models[ref], nil
}

func (h *fakeHost) turn(user, answer string) {
	_ = h.AppendAuditEvent(eventing.NewLogMessage("s1", user))
	_ = h.AppendAuditEvent(eventing.NewAgentLogMessageInReplyToWithMetadata("s1", "", "", answer, "cli", "s1"))
}

func (h *fakeHost) reviews() []Reviewed {
	var out []Reviewed
	for _, e := range h.events {
		if e.EventType == ReviewedEvent {
			var r Reviewed
			_ = json.Unmarshal([]byte(e.Payload), &r)
			out = append(out, r)
		}
	}
	return out
}

type memStore struct {
	recall libmemory.Recall
	ops    []libmemory.Op
}

func (s *memStore) Recall(context.Context, libmemory.Scope) (libmemory.Recall, error) {
	return s.recall, nil
}
func (s *memStore) Apply(_ context.Context, _ libmemory.Scope, ops []libmemory.Op) error {
	for _, op := range ops {
		if op.Action == libmemory.ActionRemove && op.Match == "missing" {
			return libmemory.ErrRejected
		}
	}
	s.ops = append(s.ops, ops...)
	return nil
}

func newReviewer(host *fakeHost, store libmemory.Store, cfg ReviewConfig) *reviewer {
	return &reviewer{store: store, scope: libmemory.Scope{Project: "p"}, cfg: cfg.withDefaults(), host: host, logf: func(string, ...any) {}}
}

func TestReviewWaitsForEveryTurnsThenSavesAndMovesTheCursor(t *testing.T) {
	session := &fakeModel{name: "session", url: "http://a", reply: `Sure. {"ops":[{"action":"add","target":"user","text":"Prefers short answers."}]}`}
	host := &fakeHost{models: map[string]*fakeModel{"": session}}
	store := &memStore{recall: libmemory.Recall{Project: "- Use make test. (2026-12-01)"}}
	r := newReviewer(host, store, ReviewConfig{Every: 2})

	host.turn("keep it short please", "OK")
	r.reviewIfDue(context.Background(), 2)
	if len(session.requests) != 0 {
		t.Fatal("one turn is not enough for a review every 2 turns")
	}
	host.turn("and fix the bug", "Fixed")
	r.reviewIfDue(context.Background(), 2)

	if len(session.requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(session.requests))
	}
	request := session.requests[0]
	for _, want := range []string{"- Use make test. (2026-12-01)", "User: keep it short please", "Assistant: Fixed"} {
		if !strings.Contains(request, want) {
			t.Fatalf("review request lacks %q:\n%s", want, request)
		}
	}
	if len(store.ops) != 1 || store.ops[0].Text != "Prefers short answers." {
		t.Fatalf("ops = %+v", store.ops)
	}
	if len(host.notices) != 1 || host.notices[0] != "memory: saved a user entry" {
		t.Fatalf("notices = %q", host.notices)
	}

	// Reviewed turns are not reviewed again, even by the final review.
	r.reviewIfDue(context.Background(), 1)
	if len(session.requests) != 1 {
		t.Fatal("reviewed turns were reviewed again")
	}
	host.turn("thanks", "You're welcome")
	r.reviewIfDue(context.Background(), 1)
	if len(session.requests) != 2 || strings.Contains(session.requests[1], "keep it short") {
		t.Fatalf("second review should see only the new turn:\n%v", session.requests)
	}
}

func TestReviewSkipsBadOpsAndKeepsGoodOnes(t *testing.T) {
	reply := "```json\n" + `{"ops":[
		{"action":"remove","target":"project","match":"missing"},
		{"action":"add","target":"project","text":"token: ghp_abcdefghijklmnopqrstuvwxyz0123456789"},
		{"action":"add","target":"project","section":"Build and test","text":"Run make verify."}
	]}` + "\n```"
	host := &fakeHost{models: map[string]*fakeModel{"": {name: "session", reply: reply}}}
	store := &memStore{}
	r := newReviewer(host, store, ReviewConfig{})
	host.turn("we use make verify now", "Noted")
	r.reviewIfDue(context.Background(), 1)

	if len(store.ops) != 1 || store.ops[0].Text != "Run make verify." || store.ops[0].Section != "Build and test" {
		t.Fatalf("ops = %+v", store.ops)
	}
	reviews := host.reviews()
	if len(reviews) != 1 || len(reviews[0].Rejected) != 2 || len(reviews[0].Applied) != 1 {
		t.Fatalf("reviews = %+v", reviews)
	}
}

func TestReviewFallsBackOnlyWhenUnreachable(t *testing.T) {
	down := &fakeModel{name: "local/qwen", url: "http://local", err: syscall.ECONNREFUSED}
	session := &fakeModel{name: "session", url: "http://cloud", reply: `{"ops":[]}`}
	host := &fakeHost{models: map[string]*fakeModel{"local/qwen": down, "": session}}
	r := newReviewer(host, &memStore{}, ReviewConfig{Models: []ReviewModel{{Ref: "local/qwen"}}})
	host.turn("hi", "hello")
	r.reviewIfDue(context.Background(), 1)

	reviews := host.reviews()
	if len(session.requests) != 1 || len(reviews) != 1 || reviews[0].Model != "session" || len(reviews[0].FallbackFrom) != 1 {
		t.Fatalf("reviews = %+v, session requests = %d", reviews, len(session.requests))
	}
}

func TestReviewKeepsCursorWhenNoModelAnswers(t *testing.T) {
	down := &fakeModel{name: "session", url: "http://local", err: syscall.ECONNREFUSED}
	host := &fakeHost{models: map[string]*fakeModel{"": down}}
	r := newReviewer(host, &memStore{}, ReviewConfig{})
	host.turn("hi", "hello")
	r.reviewIfDue(context.Background(), 1)
	if len(host.reviews()) != 0 {
		t.Fatal("a review no model answered must not move the cursor")
	}
	if pendingMessages(host.events).turns != 1 {
		t.Fatal("the turn should still wait for review")
	}
}

func TestReviewMovesOnFromAReplyThatIsNotJSON(t *testing.T) {
	host := &fakeHost{models: map[string]*fakeModel{"": {name: "session", reply: "Nothing to save."}}}
	r := newReviewer(host, &memStore{}, ReviewConfig{})
	host.turn("hi", "hello")
	r.reviewIfDue(context.Background(), 1)
	reviews := host.reviews()
	if len(reviews) != 1 || reviews[0].Error == "" || pendingMessages(host.events).turns != 0 {
		t.Fatalf("reviews = %+v", reviews)
	}
}

func TestTranscriptKeepsNewestMessages(t *testing.T) {
	var b backlog
	for i := range 40 {
		b.messages = append(b.messages, eventing.LogMessage{Content: strings.Repeat("x", 3000) + string(rune('a'+i%26))})
		b.users = append(b.users, i%2 == 0)
	}
	b.messages = append(b.messages, eventing.LogMessage{Content: "the latest answer " + strings.Repeat("y", 9000)})
	b.users = append(b.users, false)

	transcript := b.transcript()
	if len(transcript) > maxTranscriptChars+maxMessageChars {
		t.Fatalf("transcript is %d characters", len(transcript))
	}
	if !strings.HasSuffix(transcript, "Assistant: the latest answer "+strings.Repeat("y", maxMessageChars-len("the latest answer "))+" [...]") {
		t.Fatalf("transcript should end with the latest message, cut short: ...%s", transcript[len(transcript)-80:])
	}
}

func TestReviewConfigDefaults(t *testing.T) {
	cfg := ReviewConfig{Models: []ReviewModel{{Ref: " a "}, {Ref: "a"}}}.withDefaults()
	if cfg.Every != 10 || cfg.Timeout != time.Minute {
		t.Fatalf("defaults = %+v", cfg)
	}
	if len(cfg.Models) != 2 || cfg.Models[0].Ref != "a" || cfg.Models[1].Ref != "" {
		t.Fatalf("chain = %+v, want a then the session's model", cfg.Models)
	}
}
