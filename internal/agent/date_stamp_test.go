package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/makkalot/caretz/internal/log"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
)

var pacific = time.FixedZone("PST", -8*60*60)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// dateRecordingProvider records every request and replies with the scripted
// responses in order, then with "ok".
type dateRecordingProvider struct {
	mu        sync.Mutex
	responses []llm.Response
	requests  []capturedProviderRequest
}

func (p *dateRecordingProvider) Chat(systemPrompt string, messages []llm.Message, tools []llm.ToolDefinition, _ func(string)) (llm.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = append(p.requests, capturedProviderRequest{SystemPrompt: systemPrompt, Messages: cloneMessages(messages)})
	if len(p.responses) > 0 {
		resp := p.responses[0]
		p.responses = p.responses[1:]
		return resp, nil
	}
	return llm.Response{Content: "ok", Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}}, nil
}

func (p *dateRecordingProvider) GetModel() string   { return "mock-model" }
func (p *dateRecordingProvider) GetBaseURL() string { return "http://mock" }

func (p *dateRecordingProvider) lastMessage(t *testing.T, request int) llm.Message {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if request >= len(p.requests) {
		t.Fatalf("request %d not sent; got %d requests", request, len(p.requests))
	}
	messages := p.requests[request].Messages
	return messages[len(messages)-1]
}

func stampFor(t time.Time) string { return formatDateStamp(t) }

func newDateTestSession(t *testing.T, provider llm.Provider, clock *fakeClock, registry *tools.Registry) *AgentSession {
	t.Helper()
	session, err := NewAgentSession("test", "dates", SessionParams{
		InMemorySessionStore: true,
		Provider:             provider,
		ToolRegistry:         registry,
		SystemPrompt:         "system",
		Now:                  clock.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func TestFormatDateStampShowsLocalAndUTCDates(t *testing.T) {
	evening := time.Date(2026, 11, 29, 18, 0, 0, 0, pacific)
	if got, want := formatDateStamp(evening), "<current_date>local: 2026-11-29 Sunday (UTC-08:00), utc: 2026-11-30</current_date>"; got != want {
		t.Fatalf("formatDateStamp() = %q, want %q", got, want)
	}
	noon := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	if got, want := formatDateStamp(noon), "<current_date>local: 2026-11-29 Sunday (UTC+00:00), utc: 2026-11-29</current_date>"; got != want {
		t.Fatalf("formatDateStamp() = %q, want %q", got, want)
	}
}

func TestDateStamperStampsOnFirstUseAndWhenEitherDateChanges(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 11, 29, 15, 30, 0, 0, pacific)}
	d := newDateStamper(clock.now)

	if got := d.stamp("first"); got != "first\n\n"+stampFor(clock.now()) {
		t.Fatalf("first message = %q, want a stamp", got)
	}
	clock.set(time.Date(2026, 11, 29, 15, 45, 0, 0, pacific))
	if got := d.stamp("same day"); got != "same day" {
		t.Fatalf("same-day message = %q, want no stamp", got)
	}
	// 16:30 PST is 00:30 UTC the next day: only the UTC date changes.
	clock.set(time.Date(2026, 11, 29, 16, 30, 0, 0, pacific))
	if got := d.stamp("utc rolled over"); !strings.Contains(got, "utc: 2026-11-30") || !strings.Contains(got, "local: 2026-11-29") {
		t.Fatalf("UTC date change = %q, want a new stamp", got)
	}
	clock.set(time.Date(2026, 11, 30, 0, 30, 0, 0, pacific))
	if got := d.stamp("local rolled over"); !strings.Contains(got, "local: 2026-11-30 Monday") {
		t.Fatalf("local date change = %q, want a new stamp", got)
	}
	if got := d.forceStamp("summary"); !strings.Contains(got, "<current_date>") {
		t.Fatalf("forced stamp = %q, want a stamp", got)
	}
	if got := d.stamp("after compaction"); !strings.Contains(got, "<current_date>") {
		t.Fatalf("message after a forced stamp = %q, want a stamp too", got)
	}

	var off *dateStamper
	if got := off.stamp("x"); got != "x" {
		t.Fatalf("nil stamper changed content: %q", got)
	}
}

func TestDateStampOnFirstMessageAndAfterMidnightBetweenTurns(t *testing.T) {
	day1 := time.Date(2026, 11, 29, 23, 30, 0, 0, pacific)
	clock := &fakeClock{t: day1}
	provider := &dateRecordingProvider{}
	session := newDateTestSession(t, provider, clock, nil)

	for _, prompt := range []string{"first", "second"} {
		if _, err := session.Call(context.Background(), prompt); err != nil {
			t.Fatal(err)
		}
	}
	day2 := time.Date(2026, 11, 30, 0, 15, 0, 0, pacific)
	clock.set(day2)
	if _, err := session.Call(context.Background(), "third"); err != nil {
		t.Fatal(err)
	}

	want := []string{"first\n\n" + stampFor(day1), "second", "third\n\n" + stampFor(day2)}
	for i, content := range want {
		if got := provider.lastMessage(t, i).Content; got != content {
			t.Fatalf("request %d last message = %q, want %q", i, got, content)
		}
	}
	// Stamps only ever go on new messages: each request starts with the
	// whole previous request unchanged, so the provider's cache holds.
	for i := 1; i < len(provider.requests); i++ {
		prev, next := provider.requests[i-1].Messages, provider.requests[i].Messages
		for j := range prev {
			if next[j].Content != prev[j].Content {
				t.Fatalf("request %d rewrote message %d: %q -> %q", i, j, prev[j].Content, next[j].Content)
			}
		}
		if provider.requests[i].SystemPrompt != provider.requests[0].SystemPrompt {
			t.Fatalf("request %d changed the system prompt", i)
		}
	}
	if !strings.Contains(provider.requests[0].SystemPrompt, dateStampGuidance) {
		t.Fatalf("system prompt = %q, want date guidance", provider.requests[0].SystemPrompt)
	}
}

func TestDateStampGoesOnToolResultWhenMidnightPassesMidTurn(t *testing.T) {
	day1 := time.Date(2026, 11, 29, 23, 59, 0, 0, pacific)
	day2 := time.Date(2026, 11, 30, 0, 1, 0, 0, pacific)
	clock := &fakeClock{t: day1}
	toolCall := func(id string) llm.Response {
		return llm.Response{Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: id, Name: "Wait", Arguments: `{}`}}}}
	}
	provider := &dateRecordingProvider{responses: []llm.Response{toolCall("same-day"), toolCall("crosses-midnight")}}
	calls := 0
	registry := &tools.Registry{Logger: log.New()}
	if err := registry.RegisterTool(tools.Tool{
		Definition: llm.ToolDefinition{Name: "Wait", Description: "Wait", Parameters: map[string]any{"type": "object"}},
		Handler: func(context.Context, llm.ToolCall) (string, error) {
			calls++
			if calls == 2 {
				clock.set(day2)
			}
			return fmt.Sprintf("waited %d", calls), nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	session := newDateTestSession(t, provider, clock, registry)

	if _, err := session.Call(context.Background(), "watch the deploy"); err != nil {
		t.Fatal(err)
	}

	if got := provider.lastMessage(t, 1).Content; got != "waited 1" {
		t.Fatalf("same-day tool result = %q, want no stamp", got)
	}
	if got, want := provider.lastMessage(t, 2).Content, "waited 2\n\n"+stampFor(day2); got != want {
		t.Fatalf("tool result after midnight = %q, want %q", got, want)
	}
	for _, msg := range session.GetContextMessages() {
		if msg.Role == llm.RoleTool && msg.Content == "waited 2" {
			t.Fatal("the stamp was not kept in the session context")
		}
	}
}

func TestDateStampAfterResumeAndKeptInStoredHistory(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 11, 29, 10, 0, 0, 0, pacific)}
	baseDir := t.TempDir()
	open := func(provider llm.Provider) *AgentSession {
		t.Helper()
		session, err := NewAgentSession("test", "resume", SessionParams{BaseDir: baseDir, WorkspaceDir: t.TempDir(), Provider: provider, SystemPrompt: "system", Now: clock.now})
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	first := &dateRecordingProvider{}
	session := open(first)
	if _, err := session.Call(context.Background(), "before restart"); err != nil {
		t.Fatal(err)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}

	second := &dateRecordingProvider{}
	session = open(second)
	defer func() { _ = session.Close() }()
	if _, err := session.Call(context.Background(), "after restart"); err != nil {
		t.Fatal(err)
	}

	restored := second.requests[0].Messages
	if restored[0].Content != first.requests[0].Messages[0].Content {
		t.Fatalf("restored first message = %q, want the stored stamped copy %q", restored[0].Content, first.requests[0].Messages[0].Content)
	}
	if got, want := second.lastMessage(t, 0).Content, "after restart\n\n"+stampFor(clock.now()); got != want {
		t.Fatalf("first message after resume = %q, want %q", got, want)
	}
}

func TestDateStampAfterCompaction(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 11, 29, 10, 0, 0, 0, pacific)}
	summary := "## Goal\nTest compaction.\n## Progress\n### Done\n- Task completed."
	provider := &compactionMockProvider{
		normalResponse:  llm.Response{Content: "ok", Usage: llm.Usage{CompletionTokens: 250, TotalTokens: 250}, Message: llm.Message{Role: llm.RoleAssistant, Content: "ok"}},
		summaryResponse: llm.Response{Content: summary, Usage: llm.Usage{TotalTokens: 700}, Message: llm.Message{Role: llm.RoleAssistant, Content: summary}},
	}
	logger := log.New()
	logger.SetVerbosity(0)
	session, err := NewAgentSession("test", "ch-compact-date", SessionParams{
		BaseDir: t.TempDir(), Logger: logger, Provider: provider, ToolRegistry: &tools.Registry{Logger: logger},
		SystemPrompt: "system", ContextWindow: 5000, ReservedTokens: 1000, KeepRecentTokens: 2000, Now: clock.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("x", 1000)
	for i := 0; i < 8; i++ {
		user := llm.Message{Role: llm.RoleUser, Content: fmt.Sprintf("old user %d", i)}
		asst := llm.Message{Role: llm.RoleAssistant, Content: long}
		if err := session.contextSessionStore.AppendUserMessage(eventing.NewLLMUserMessage("ch-compact-date", "parent-1", 0, user)); err != nil {
			t.Fatal(err)
		}
		if _, err := session.contextSessionStore.AppendAgentResponse(eventing.NewLLMAgentResponse("ch-compact-date", "parent-1", 0, asst, llm.Usage{}, 0)); err != nil {
			t.Fatal(err)
		}
		session.llmMessages = append(session.llmMessages, user, asst)
	}

	if _, err := session.Call(context.Background(), "after a long history"); err != nil {
		t.Fatal(err)
	}
	if provider.SummaryCallCount == 0 || len(provider.NormalMessages) == 0 {
		t.Fatalf("compaction did not run: calls %v", provider.CallKinds)
	}
	stamp := stampFor(clock.now())
	var summaryMessage string
	for _, msg := range provider.NormalMessages[0] {
		if strings.Contains(msg.Content, "<summary>") {
			summaryMessage = msg.Content
		}
	}
	if !strings.Contains(summaryMessage, stamp) {
		t.Fatalf("summary after compaction = %q, want the date stamp", summaryMessage)
	}

	if _, err := session.Call(context.Background(), "next question"); err != nil {
		t.Fatal(err)
	}
	last := provider.NormalMessages[len(provider.NormalMessages)-1]
	if got, want := last[len(last)-1].Content, "next question\n\n"+stamp; got != want {
		t.Fatalf("first message after compaction = %q, want %q", got, want)
	}
}

func TestDateStampOnSubagentFirstMessage(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 11, 29, 10, 0, 0, 0, pacific)}
	provider := &dateRecordingProvider{}
	parent := newDateTestSession(t, provider, clock, nil)
	if _, err := parent.Call(context.Background(), "parent prompt"); err != nil {
		t.Fatal(err)
	}
	child, err := parent.NewChildSessionWithOptions(ChildSessionOptions{Prefix: "child", SystemPrompt: "child system"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Close() }()
	if _, err := child.Call(context.Background(), "child task"); err != nil {
		t.Fatal(err)
	}
	if got, want := provider.lastMessage(t, 1).Content, "child task\n\n"+stampFor(clock.now()); got != want {
		t.Fatalf("child first message = %q, want %q", got, want)
	}
	if !strings.Contains(provider.requests[1].SystemPrompt, dateStampGuidance) {
		t.Fatalf("child system prompt = %q, want date guidance", provider.requests[1].SystemPrompt)
	}
}

func TestDateStampOffChangesNothing(t *testing.T) {
	provider := &dateRecordingProvider{}
	session, err := NewAgentSession("test", "no-dates", SessionParams{InMemorySessionStore: true, Provider: provider, SystemPrompt: "system", DisableCurrentDate: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.Call(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if got := provider.lastMessage(t, 0).Content; got != "hello" {
		t.Fatalf("message = %q, want no stamp", got)
	}
	if strings.Contains(provider.requests[0].SystemPrompt, "<current_date>") {
		t.Fatalf("system prompt = %q, want no date guidance", provider.requests[0].SystemPrompt)
	}
	child, err := session.NewChildSessionWithOptions(ChildSessionOptions{Prefix: "child"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Close() }()
	if child.dates != nil {
		t.Fatal("child session stamps dates although the parent has them off")
	}
}

func TestStoredUserMessageMatchesStampedRetryOnALaterDay(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 11, 29, 10, 0, 0, 0, pacific)}
	session := newDateTestSession(t, &dateRecordingProvider{}, clock, nil)
	stored := "retry me\n\n" + stampFor(clock.now())
	if err := session.contextSessionStore.AppendUserMessage(eventing.NewLLMUserMessage("dates", "audit-1", 7, llm.Message{Role: llm.RoleUser, Content: stored})); err != nil {
		t.Fatal(err)
	}
	clock.set(time.Date(2026, 11, 30, 10, 0, 0, 0, pacific))

	got, ok, err := session.StoredUserMessage(7, StripDateStamp, modeNoticeVariants("retry me")...)
	if err != nil || !ok || got != stored {
		t.Fatalf("stored copy = %q, %v, %v; want %q", got, ok, err, stored)
	}
	if _, ok, _ := session.StoredUserMessage(8, StripDateStamp, modeNoticeVariants("retry me")...); ok {
		t.Fatal("matched a message from another user event")
	}

	// Retrying that turn reuses the stored copy with yesterday's stamp, not a
	// fresh one, so the context still recognizes it.
	logEvent := eventing.NewLogMessage("dates", "retry me")
	logEvent.Originator.Version = 7
	retry, converted, err := session.convertToContextEvent(context.Background(), logEvent)
	if err != nil || !converted {
		t.Fatalf("convertToContextEvent() = %v, %v", converted, err)
	}
	msg, err := eventing.EventToLLMMessage(retry)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Content != stored {
		t.Fatalf("retried message = %q, want the stored copy %q", msg.Content, stored)
	}
}

func TestStripDateStamp(t *testing.T) {
	stamped := "output\n\n" + stampFor(time.Date(2026, 11, 29, 10, 0, 0, 0, pacific))
	if got := StripDateStamp(stamped); got != "output" {
		t.Fatalf("StripDateStamp() = %q, want %q", got, "output")
	}
	if got := StripDateStamp("plain"); got != "plain" {
		t.Fatalf("StripDateStamp() changed plain text: %q", got)
	}
}
