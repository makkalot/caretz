package goal

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Compact bounds model prose before it enters an event or another agent's
// prompt. Commands and tool output are never summarized here.
func Compact(value string, limit int) string {
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit-3]) + "..."
}

// Preview is one line of at most max bytes.
func Preview(value string, max int) string {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\n", " "))
	if value == "" {
		return "(empty response)"
	}
	if len(value) <= max {
		return value
	}
	return value[:max-3] + "..."
}

// OutputTail keeps the end of command output, where failures usually are.
func OutputTail(output string, limit int) string {
	output = strings.TrimSpace(output)
	if len(output) <= limit {
		return output
	}
	return "..." + output[len(output)-limit:]
}

// failureLine matches lines where test runners and tools report a failure:
// Go's "--- FAIL", pytest's "E   " and tracebacks, TAP's "not ok", and
// "SomeError:" lines.
var failureLine = regexp.MustCompile(`^\s*(--- FAIL|FAIL(:|\s|$)|panic:|Traceback \(most recent call last\)|E {3}|not ok\b|\w*(Error|Exception):)`)

const (
	// failureContextBefore covers the messages Go prints before its
	// "--- FAIL" line.
	failureContextBefore = 8
	failureContextAfter  = 2
	failureLineMax       = 300
)

// FailureTail keeps the end of command output like OutputTail, but first
// keeps the failure lines, with some context, that the end would cut off.
// A long run whose summary says only "FAIL" then still shows which test
// failed and why. At most limit bytes, plus a few for markers.
func FailureTail(output string, limit int) string {
	output = strings.TrimSpace(output)
	if len(output) <= limit {
		return output
	}
	excerptBudget := limit * 3 / 5
	tailStart := len(output) - (limit - excerptBudget)
	lines := strings.Split(output, "\n")
	type window struct{ from, failure, to int }
	var windows []window
	offset := 0
	for i, line := range lines {
		start := offset
		offset += len(line) + 1
		if start >= tailStart {
			break
		}
		if !failureLine.MatchString(line) {
			continue
		}
		w := window{from: max(0, i-failureContextBefore), failure: i, to: min(len(lines)-1, i+failureContextAfter)}
		if n := len(windows); n > 0 && w.from <= windows[n-1].to+1 {
			windows[n-1].to = w.to
			continue
		}
		windows = append(windows, w)
	}
	if len(windows) == 0 {
		return OutputTail(output, limit)
	}
	render := func(from, to int) string {
		var b strings.Builder
		b.WriteString("...\n")
		for _, line := range lines[from : to+1] {
			if len(line) > failureLineMax {
				line = line[:failureLineMax] + "..."
			}
			b.WriteString(line + "\n")
		}
		return b.String()
	}
	var excerpt strings.Builder
	for _, w := range windows {
		// Drop context from the top until the window fits; the failure
		// line itself is what matters.
		for from := w.from; from <= w.failure; from++ {
			if piece := render(from, w.to); excerpt.Len()+len(piece) <= excerptBudget {
				excerpt.WriteString(piece)
				break
			}
		}
	}
	if excerpt.Len() == 0 {
		return OutputTail(output, limit)
	}
	rest := limit - excerpt.Len()
	return excerpt.String() + "..." + output[len(output)-rest:]
}

// LastLines keeps the last n nonblank lines of output.
func LastLines(output string, n int) string {
	var lines []string
	for _, line := range strings.Split(output, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(Tail(lines, n), "\n")
}

func Tail(values []string, limit int) []string {
	if limit <= 0 || len(values) <= limit {
		return values
	}
	return values[len(values)-limit:]
}

func DefaultString(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func FirstSentence(value string) string {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\n", " "))
	if index := strings.Index(value, ". "); index >= 0 {
		return value[:index+1]
	}
	return value
}

func Contains(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

func sortStrings(values []string) { sort.Strings(values) }

// FailureKey fingerprints a failure report. Task IDs are excluded because
// every replan mints new ones, and numbers are masked so attempt counts and
// timings do not make a repeated failure look new.
func FailureKey(failures []Failure) string {
	parts := make([]string, 0, len(failures))
	for _, failure := range failures {
		source := failure.Source
		if strings.HasPrefix(source, "task ") || strings.HasPrefix(source, "regression ") {
			source = "task"
		}
		parts = append(parts, fmt.Sprintf("%s|%s|%s|%s", source, DefaultString(failure.Key, failure.Check), failure.Status, digits.ReplaceAllString(failure.Reason, "#")))
	}
	sort.Strings(parts)
	data, _ := json.Marshal(parts)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func SummarizeFailures(failures []Failure) string {
	parts := make([]string, 0, len(failures))
	for _, failure := range failures {
		part := failure.Source + " " + failure.Status
		if failure.Check != "" {
			part += " (" + failure.Check + ")"
		}
		parts = append(parts, part+": "+failure.Reason)
	}
	return Compact(strings.Join(parts, "; "), 500)
}

func FailureLines(failures []Failure) []string {
	lines := make([]string, 0, len(failures))
	for _, failure := range failures {
		line := failure.Source
		if failure.Check != "" {
			line += " `" + failure.Check + "`"
		}
		lines = append(lines, line+": "+failure.Reason)
	}
	return lines
}
