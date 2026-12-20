package tools

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// errEditNotFound is the error FindEditMatch returns when old_text matches
// nowhere, even after whitespace and Unicode normalization.
var errEditNotFound = errors.New("not found in file")

const (
	// editHintMatches caps how many candidate regions a miss suggests.
	editHintMatches = 3
	// editHintLines caps the lines shown for each candidate region.
	editHintLines = 6
	// editHintAnchors is how many of old_text's lines are compared with the file.
	editHintAnchors = 3
	// editHintMinScore is the similarity below which a region is not suggested.
	editHintMinScore = 0.5
	// editHintDriftWeight scales a line matched one line from where expected.
	editHintDriftWeight = 0.9
	// editHintMaxFileLines bounds the work done for one miss on a huge file.
	editHintMaxFileLines = 100000
)

// editMissError explains an old_text that matches nowhere: either the edit
// seems to be applied already, or these are the closest lines in the file.
func editMissError(content string, edit EditEntry) error {
	if line, ok := appliedEditLine(content, edit); ok {
		return fmt.Errorf("%w, but new_string is already in the file at line %d; the edit seems to be applied already, so re-read the file before editing it again", errEditNotFound, line)
	}
	matches := closestEditMatches(content, edit.OldText, editHintMatches)
	if len(matches) == 0 {
		return fmt.Errorf("%w and no similar lines were found; re-read the file and copy old_string exactly", errEditNotFound)
	}
	lines := strings.Split(content, "\n")
	var b strings.Builder
	b.WriteString("; closest matches (re-read these lines and copy old_string exactly):")
	for _, m := range matches {
		_, _ = fmt.Fprintf(&b, "\nlines %d-%d (%d%% similar):", m.start+1, m.end, int(m.score*100+0.5))
		shown := m.end
		if shown-m.start > editHintLines {
			shown = m.start + editHintLines
		}
		for i := m.start; i < shown; i++ {
			_, _ = fmt.Fprintf(&b, "\n%d: %s", i+1, lines[i])
		}
		if shown < m.end {
			b.WriteString("\n...")
		}
	}
	return fmt.Errorf("%w%s", errEditNotFound, b.String())
}

// appliedEditLine reports the line where a non-blank new_text already
// appears, using the same normalization as matching old_text.
func appliedEditLine(content string, edit EditEntry) (int, bool) {
	if strings.TrimSpace(edit.NewText) == "" {
		return 0, false
	}
	if idx := strings.Index(content, edit.NewText); idx >= 0 {
		return strings.Count(content[:idx], "\n") + 1, true
	}
	normContent := NormalizeText(content)
	if idx := strings.Index(normContent, NormalizeText(edit.NewText)); idx >= 0 {
		// Normalization keeps line breaks, so line numbers carry over.
		return strings.Count(normContent[:idx], "\n") + 1, true
	}
	return 0, false
}

type editHintMatch struct {
	start, end int // file line indexes, end exclusive
	score      float64
}

type editHintAnchor struct {
	offset  int // line index within old_text
	profile []uint32
}

// closestEditMatches finds the file regions most like oldText. It compares
// a few of oldText's longest lines with every file line, then scores each
// region by how well those lines match at their expected offsets, allowing
// one line of drift, so a block with a changed or missing line still ranks.
func closestEditMatches(content, oldText string, limit int) []editHintMatch {
	oldLines := strings.Split(NormalizeText(oldText), "\n")
	first, last := 0, len(oldLines)
	for first < last && strings.TrimSpace(oldLines[first]) == "" {
		first++
	}
	for last > first && strings.TrimSpace(oldLines[last-1]) == "" {
		last--
	}
	oldLines = oldLines[first:last]
	if len(oldLines) == 0 {
		return nil
	}

	anchors := make([]editHintAnchor, 0, len(oldLines))
	for i, line := range oldLines {
		if profile := similarityProfile(line, nil); len(profile) > 0 {
			anchors = append(anchors, editHintAnchor{offset: i, profile: profile})
		}
	}
	sort.SliceStable(anchors, func(i, j int) bool { return len(anchors[i].profile) > len(anchors[j].profile) })
	if len(anchors) > editHintAnchors {
		anchors = anchors[:editHintAnchors]
	}
	if len(anchors) == 0 {
		return nil
	}

	fileLines := strings.Split(NormalizeText(content), "\n")
	if len(fileLines) > editHintMaxFileLines {
		fileLines = fileLines[:editHintMaxFileLines]
	}
	sims := make([][]float64, len(anchors))
	for a := range sims {
		sims[a] = make([]float64, len(fileLines))
	}
	var buf []uint32
	for i, line := range fileLines {
		buf = similarityProfile(line, buf[:0])
		if len(buf) == 0 {
			continue
		}
		for a, anchor := range anchors {
			sims[a][i] = diceSimilarity(anchor.profile, buf)
		}
	}

	// A line found one off its expected place counts slightly less, so the
	// exactly aligned region outranks its shifted neighbours.
	simAt := func(a, line int) float64 {
		best := 0.0
		for d := -1; d <= 1; d++ {
			i := line + d
			if i < 0 || i >= len(fileLines) {
				continue
			}
			s := sims[a][i]
			if d != 0 {
				s *= editHintDriftWeight
			}
			best = max(best, s)
		}
		return best
	}
	var candidates []editHintMatch
	for start := -len(oldLines) + 1; start < len(fileLines); start++ {
		total := 0.0
		for a, anchor := range anchors {
			total += simAt(a, start+anchor.offset)
		}
		score := total / float64(len(anchors))
		if score < editHintMinScore {
			continue
		}
		begin, end := start, start+len(oldLines)
		if begin < 0 {
			begin = 0
		}
		if end > len(fileLines) {
			end = len(fileLines)
		}
		if begin < end {
			candidates = append(candidates, editHintMatch{start: begin, end: end, score: score})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].score > candidates[j].score })

	var picked []editHintMatch
	for _, c := range candidates {
		overlaps := false
		for _, p := range picked {
			if c.start < p.end && p.start < c.end {
				overlaps = true
				break
			}
		}
		if !overlaps {
			picked = append(picked, c)
			if len(picked) == limit {
				break
			}
		}
	}
	return picked
}

// similarityProfile returns the sorted character bigrams of a line with
// case and runs of whitespace folded, appended to buf. A one-character line
// yields that character alone.
func similarityProfile(line string, buf []uint32) []uint32 {
	var prev rune = -1
	space := false
	n := 0
	for _, r := range strings.ToLower(strings.TrimSpace(line)) {
		if r == ' ' || r == '\t' {
			space = true
			continue
		}
		if space {
			if prev >= 0 {
				buf = append(buf, uint32(prev&0xFFFF)<<16|' ')
				prev = ' '
			}
			space = false
		}
		if prev >= 0 {
			buf = append(buf, uint32(prev&0xFFFF)<<16|uint32(r&0xFFFF))
		}
		prev = r
		n++
	}
	if n == 1 {
		buf = append(buf, uint32(prev&0xFFFF))
	}
	slices.Sort(buf)
	return buf
}

// diceSimilarity is the Sørensen–Dice coefficient of two sorted bigram
// multisets: 1 for identical lines, 0 for lines with no bigram in common.
func diceSimilarity(a, b []uint32) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	common := 0
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch {
		case a[i] == b[j]:
			common++
			i++
			j++
		case a[i] < b[j]:
			i++
		default:
			j++
		}
	}
	return 2 * float64(common) / float64(len(a)+len(b))
}
