package files

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/makkalot/caretz/lib/memory"
)

// Search reads the selected file on each call.
func (s *Store) Search(ctx context.Context, scope memory.Scope, target memory.Target, query string) ([]memory.Entry, error) {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return nil, fmt.Errorf("%w: search needs a non-empty query in text", memory.ErrRejected)
	}
	var name string
	switch target {
	case memory.TargetUser:
		name = UserFile
	case memory.TargetProject:
		name = ProjectFile
	default:
		return nil, fmt.Errorf("%w: target must be %q or %q, not %q", memory.ErrRejected, memory.TargetUser, memory.TargetProject, target)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := s.Dir(scope)
	if err != nil {
		return nil, err
	}
	content, err := readFile(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	f := file{lines: splitLines(content)}
	var matches []memory.Entry
	for _, e := range f.entries() {
		if strings.Contains(strings.ToLower(e.text(f.lines)), query) {
			matches = append(matches, e.note(f.lines, target))
		}
	}
	return matches, nil
}

const (
	maxMatchHints     = 3
	maxMatchHintRunes = 440
)

func matchWords(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
}

// closest prefers a case-insensitive substring, then ranks by the total
// length of distinct shared words of at least four characters.
func (f *file) closest(entries []entry, match string) []entry {
	query := normalize(match)
	weights := map[string]int{}
	for _, word := range matchWords(query) {
		if n := utf8.RuneCountInString(word); n >= 4 {
			weights[word] = n
		}
	}
	type candidate struct {
		entry
		score int
	}
	var candidates []candidate
	for _, e := range entries {
		text := normalize(e.text(f.lines))
		if query != "" && strings.Contains(text, query) {
			candidates = append(candidates, candidate{e, len(query) + 1})
			continue
		}
		seen := map[string]bool{}
		score := 0
		for _, word := range matchWords(text) {
			if !seen[word] {
				score += weights[word]
				seen[word] = true
			}
		}
		if score > 0 {
			candidates = append(candidates, candidate{e, score})
		}
	}
	slices.SortStableFunc(candidates, func(a, b candidate) int { return b.score - a.score })
	var hints []entry
	for _, candidate := range candidates {
		hints = append(hints, candidate.entry)
	}
	return hints
}

func (f *file) matchHints(target memory.Target, entries []entry) string {
	if len(entries) == 0 {
		return "; no close entries found"
	}
	var hints strings.Builder
	hints.WriteString("\nClosest current entries:")
	for _, e := range entries[:min(len(entries), maxMatchHints)] {
		text := e.note(f.lines, target).String()
		if runes := []rune(text); len(runes) > maxMatchHintRunes {
			text = string(runes[:maxMatchHintRunes]) + "…"
		}
		hints.WriteByte('\n')
		hints.WriteString(text)
	}
	return hints.String()
}
