package files

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/makkalot/caretz/lib/memory"
)

// Search reads the selected file on each call.
func (s *Store) Search(ctx context.Context, scope memory.Scope, target memory.Target, query string) ([]memory.Entry, error) {
	if strings.TrimSpace(query) == "" {
		return nil, fmt.Errorf("memory search needs a non-empty query in text")
	}
	query = normalize(query)
	if len(matchWords(query)) == 0 {
		return nil, fmt.Errorf("memory search query must contain a letter or number")
	}
	if _, err := time.Parse(time.DateOnly, query); err == nil {
		return nil, fmt.Errorf("memory search needs entry text beyond a date")
	}
	var name string
	switch target {
	case memory.TargetUser:
		name = UserFile
	case memory.TargetProject:
		name = ProjectFile
	default:
		return nil, fmt.Errorf("memory search target must be %q or %q, got %q", memory.TargetUser, memory.TargetProject, target)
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
		if strings.Contains(normalize(e.text(f.lines)), query) {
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

func hintWordWeight(word string) int {
	switch word {
	case "a", "after", "also", "an", "and", "are", "as", "at", "be", "been", "before",
		"but", "by", "can", "did", "do", "does", "for", "from", "had", "has", "have", "if", "in", "is", "it",
		"no", "not", "of", "on", "or", "so", "than", "that", "the", "then", "this", "to",
		"use", "was", "were", "when", "while", "will", "with":
		return 0
	default:
		return utf8.RuneCountInString(word)
	}
}

// closest prefers a normalized substring, then ranks by the total length
// of distinct shared words after filtering common words. Overlap needs at
// least two characters so a shared initial alone does not suggest a note.
func (f *file) closest(entries []entry, match string) []entry {
	query := normalize(match)
	weights := map[string]int{}
	for _, word := range matchWords(query) {
		if n := hintWordWeight(word); n > 0 {
			weights[word] = n
		}
	}
	if len(weights) == 0 {
		return nil
	}
	type candidate struct {
		entry
		score int
	}
	var candidates []candidate
	for _, e := range entries {
		text := normalize(e.text(f.lines))
		if strings.Contains(text, query) {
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
		if score >= 2 {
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
		text := e.note(f.lines, target).Format(target)
		if runes := []rune(text); len(runes) > maxMatchHintRunes {
			text = string(runes[:maxMatchHintRunes]) + "…"
		}
		hints.WriteByte('\n')
		hints.WriteString(text)
	}
	return hints.String()
}
