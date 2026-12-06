package memory

import (
	"context"
	"encoding/json"
	"errors"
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

// fakeModel answers with replies in order and then with reply, or fails
// with err.
type fakeModel struct {
	name, url, reply string
	replies          []string
	err              error
	requests         []string
	started          chan struct{}
}

func (m *fakeModel) Chat(_ string, messages []llm.Message, _ []llm.ToolDefinition, _ func(string)) (llm.Response, error) {
	m.requests = append(m.requests, messages[len(messages)-1].Content)
	if m.err != nil {
		return llm.Response{}, m.err
	}
	if len(m.replies) > 0 {
		reply := m.replies[0]
		m.replies = m.replies[1:]
		return llm.Response{Content: reply}, nil
	}
	return llm.Response{Content: m.reply}, nil
}

// ChatContext answers like Chat, except that with started set it signals the
// request and then hangs until the review is cancelled.
func (m *fakeModel) ChatContext(ctx context.Context, system string, messages []llm.Message, tools []llm.ToolDefinition, onDelta func(string)) (llm.Response, error) {
	if m.started != nil {
		close(m.started)
		<-ctx.Done()
		return llm.Response{}, ctx.Err()
	}
	return m.Chat(system, messages, tools, onDelta)
}
func (m *fakeModel) GetModel() string   { return m.name }
func (m *fakeModel) GetBaseURL() string { return m.url }

// fakeHost is a session: its audit log, and the models refs resolve to.
type fakeHost struct {
	mu      sync.Mutex
	events  []*types.Event
	notices []string
	models  map[string]*fakeModel
	sub     eventing.Subscription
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
	return h.sub, nil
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
	return &reviewer{store: store, scope: libmemory.Scope{Project: "p"}, cfg: cfg.withDefaults(), host: host, logf: func(string, ...any) {}, planMode: func() bool { return false }}
}

func TestReviewWaitsOutPlanMode(t *testing.T) {
	session := &fakeModel{name: "session", reply: `{"ops":[{"action":"add","target":"user","text":"Prefers short answers."}]}`}
	host := &fakeHost{models: map[string]*fakeModel{"": session}}
	store := &memStore{}
	r := newReviewer(host, store, ReviewConfig{Every: 1})
	plan := true
	r.planMode = func() bool { return plan }

	host.turn("keep it short please", "OK")
	r.reviewIfDue(context.Background(), 1)
	if len(session.requests) != 0 || len(store.ops) != 0 {
		t.Fatal("no review may run in plan mode")
	}
	if pendingMessages(host.events).turns != 1 {
		t.Fatal("the turn should wait for build mode")
	}

	plan = false
	r.reviewIfDue(context.Background(), 1)
	if len(session.requests) != 1 || len(store.ops) != 1 {
		t.Fatalf("back in build mode: requests = %d, ops = %+v", len(session.requests), store.ops)
	}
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
		{"action":"add","target":"project","section":"Facts","text":"Run make verify."}
	]}` + "\n```"
	session := &fakeModel{name: "session", replies: []string{reply}, reply: `{"ops":[]}`}
	host := &fakeHost{models: map[string]*fakeModel{"": session}}
	store := &memStore{}
	r := newReviewer(host, store, ReviewConfig{})
	host.turn("we use make verify now", "Noted")
	r.reviewIfDue(context.Background(), 1)

	if len(store.ops) != 1 || store.ops[0].Text != "Run make verify." || store.ops[0].Section != "Facts" {
		t.Fatalf("ops = %+v", store.ops)
	}
	reviews := host.reviews()
	if len(reviews) != 1 || len(reviews[0].Rejected) != 2 || len(reviews[0].Applied) != 1 {
		t.Fatalf("reviews = %+v", reviews)
	}
	if len(session.requests) != 2 || !strings.Contains(session.requests[1], `remove project "missing"`) || !strings.Contains(session.requests[1], "never save secrets") {
		t.Fatalf("the refused ops should be sent back once with their reasons:\n%v", session.requests)
	}
}

// limitedStore is a memStore with size limits and a refusal of any add
// over 20 characters, like a full file.
type limitedStore struct{ memStore }

func (s *limitedStore) Limits(libmemory.Scope) (int, int) { return 100, 200 }
func (s *limitedStore) Apply(ctx context.Context, scope libmemory.Scope, ops []libmemory.Op) error {
	for _, op := range ops {
		if op.Action == libmemory.ActionAdd && len(op.Text) > 20 {
			return errors.Join(libmemory.ErrRejected, errors.New("project memory would be over its limit"))
		}
	}
	return s.memStore.Apply(ctx, scope, ops)
}

func TestReviewRetriesOnceWithTheRefusalAndMemorySize(t *testing.T) {
	session := &fakeModel{name: "session", replies: []string{
		`{"ops":[{"action":"add","target":"project","section":"aquabase-bg","text":"GPU is 16GB."},{"action":"add","target":"project","section":"Gotchas","text":"HF pulls hit 429 without a token; set HF_HUB_DISABLE_XET=1."}]}`,
		`{"ops":[{"action":"add","target":"project","section":"Facts","text":"aquabase-bg: 16GB."},{"action":"add","target":"project","text":"still far too long for this store"}]}`,
	}, reply: `{"ops":[{"action":"add","target":"project","text":"third try"}]}`}
	host := &fakeHost{models: map[string]*fakeModel{"": session}}
	store := &limitedStore{memStore{recall: libmemory.Recall{Project: strings.Repeat("x", 170)}}}
	r := newReviewer(host, store, ReviewConfig{})
	host.turn("the box has a 16GB GPU", "Noted")
	r.reviewIfDue(context.Background(), 1)

	if len(session.requests) != 2 {
		t.Fatalf("requests = %d, want the review and one retry", len(session.requests))
	}
	if !strings.Contains(session.requests[0], "project: 170 of 200 characters (85%)") {
		t.Fatalf("review request lacks the memory size:\n%s", session.requests[0])
	}
	retry := session.requests[1]
	for _, want := range []string{`section must be one of`, `"aquabase-bg"`, "over its limit", "<memory_size>"} {
		if !strings.Contains(retry, want) {
			t.Fatalf("retry request lacks %q:\n%s", want, retry)
		}
	}
	if len(store.ops) != 1 || store.ops[0].Text != "aquabase-bg: 16GB." {
		t.Fatalf("ops = %+v", store.ops)
	}
	if reviews := host.reviews(); len(reviews) != 1 || len(reviews[0].Applied) != 1 || len(reviews[0].Rejected) != 3 {
		t.Fatalf("reviews = %+v", reviews)
	}
}

func TestReviewDoesNotRetryWhenEverythingApplies(t *testing.T) {
	session := &fakeModel{name: "session", reply: `{"ops":[{"action":"add","target":"user","text":"Prefers short answers."}]}`}
	host := &fakeHost{models: map[string]*fakeModel{"": session}}
	r := newReviewer(host, &memStore{}, ReviewConfig{})
	host.turn("keep it short", "OK")
	r.reviewIfDue(context.Background(), 1)
	if len(session.requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(session.requests))
	}
	if strings.Contains(session.requests[0], "<memory_size>") {
		t.Fatal("a store without limits has no memory size to show")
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

// fakeSubscription delivers the finished turns a test sends it.
type fakeSubscription struct{ events chan *types.Event }

func (s *fakeSubscription) Events() <-chan *types.Event { return s.events }
func (s *fakeSubscription) Close()                      { close(s.events) }

func TestCloseReviewsWhatIsLeftOnlyWithReviewOnClose(t *testing.T) {
	for _, onClose := range []bool{false, true} {
		session := &fakeModel{name: "session", reply: `{"ops":[]}`}
		host := &fakeHost{models: map[string]*fakeModel{"": session}}
		r := newReviewer(host, &memStore{}, ReviewConfig{Every: 5, ReviewOnClose: onClose})
		host.turn("hi", "hello")
		r.close()
		if reviewed := len(session.requests) == 1; reviewed != onClose {
			t.Fatalf("ReviewOnClose=%v: reviewed on close = %v", onClose, reviewed)
		}
		if waiting := pendingMessages(host.events).turns; onClose == (waiting != 0) {
			t.Fatalf("ReviewOnClose=%v: %d turns still waiting", onClose, waiting)
		}
	}
}

func TestCloseCancelsAReviewInProgress(t *testing.T) {
	session := &fakeModel{name: "session", started: make(chan struct{})}
	host := &fakeHost{models: map[string]*fakeModel{"": session}}
	var logged []string
	r := newReviewer(host, &memStore{}, ReviewConfig{Every: 1, Timeout: time.Hour})
	r.logf = func(format string, args ...any) { logged = append(logged, format) }
	sub := &fakeSubscription{events: make(chan *types.Event, 1)}
	host.sub = sub
	if err := r.start(context.Background()); err != nil {
		t.Fatal(err)
	}

	host.turn("hi", "hello")
	sub.events <- nil
	<-session.started
	closed := make(chan struct{})
	go func() { r.close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("close waited for the review instead of cancelling it")
	}
	if len(host.reviews()) != 0 || pendingMessages(host.events).turns != 1 {
		t.Fatal("a cancelled review must leave the turn waiting for the next resume")
	}
	if len(logged) != 0 {
		t.Fatalf("a cancelled review logged %q", logged)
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
