package agent

import (
	"regexp"
	"strings"
	"sync"
	"time"
)

// dateStampGuidance tells the model how to read the stamps. It never changes,
// so it keeps the system prompt cacheable.
const dateStampGuidance = `Current date:
- Messages carry a <current_date> tag with the local and UTC date at the time they were sent.
- The latest <current_date> tag is today's date. Trust it over your training data when you reason about versions, deadlines, or how recent something is.`

var dateStampPattern = regexp.MustCompile(`\n*<current_date>[^<]*</current_date>`)

// dateStamper decides when a message carries the current date. The model gets
// a stamp on the first message of a session, on the first message after
// compaction, and whenever the local or UTC date changes. Stamps are appended
// to new messages only, so earlier context, and the provider's prompt cache,
// never change.
type dateStamper struct {
	mu   sync.Mutex
	now  func() time.Time
	last string
}

func newDateStamper(now func() time.Time) *dateStamper {
	if now == nil {
		now = time.Now
	}
	return &dateStamper{now: now}
}

// clock returns the stamper's clock so child sessions share it; nil for a nil
// stamper.
func (d *dateStamper) clock() func() time.Time {
	if d == nil {
		return nil
	}
	return d.now
}

// stamp appends the current date to content when the model has not seen it
// yet. A nil stamper, as in a session with the date turned off, changes
// nothing.
func (d *dateStamper) stamp(content string) string {
	if d == nil {
		return content
	}
	tag := formatDateStamp(d.now())
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.last == tag {
		return content
	}
	d.last = tag
	return appendDateStamp(content, tag)
}

// forceStamp appends the current date to content and leaves the next message
// to be stamped too. Compaction uses it: the summary carries the date for the
// request right after compaction, and the next new message carries it after
// any older stamps the kept history brings back.
func (d *dateStamper) forceStamp(content string) string {
	if d == nil {
		return content
	}
	tag := formatDateStamp(d.now())
	d.mu.Lock()
	defer d.mu.Unlock()
	d.last = ""
	return appendDateStamp(content, tag)
}

func appendDateStamp(content, tag string) string {
	if strings.TrimSpace(content) == "" {
		return tag
	}
	return content + "\n\n" + tag
}

// formatDateStamp renders t as the date tag, for example
// <current_date>local: 2026-11-29 Sunday (UTC-08:00), utc: 2026-11-30</current_date>.
func formatDateStamp(t time.Time) string {
	return "<current_date>local: " + t.Format("2006-01-02 Monday") +
		" (UTC" + t.Format("-07:00") + "), utc: " + t.UTC().Format("2006-01-02") +
		"</current_date>"
}

// StripDateStamp removes the date tags caretz appends to messages so replayed
// conversations show what the user typed.
func StripDateStamp(content string) string {
	if !strings.Contains(content, "<current_date>") {
		return content
	}
	return dateStampPattern.ReplaceAllString(content, "")
}

func systemPromptWithDateGuidance(systemPrompt string) string {
	if strings.Contains(systemPrompt, "<current_date> tag") {
		return systemPrompt
	}
	if strings.TrimSpace(systemPrompt) == "" {
		return dateStampGuidance
	}
	return strings.TrimRight(systemPrompt, "\n") + "\n\n" + dateStampGuidance
}
