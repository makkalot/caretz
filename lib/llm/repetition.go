package llm

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	repetitionWindow = 16 * 1024
	repetitionStride = 256
)

// RepetitionLimits requires both a minimum number of copies and a minimum
// total length. Zero fields use the stream's defaults.
type RepetitionLimits struct {
	Repeats    int `json:"repeats,omitempty"`
	Characters int `json:"characters,omitempty"`
}

// RepetitionSettings keeps independent limits for the two output streams.
type RepetitionSettings struct {
	Reasoning RepetitionLimits `json:"reasoning"`
	Answer    RepetitionLimits `json:"answer"`
}

type repetitionKey struct{}
type thinkingOffKey struct{}

// WithRepetitionGuard enables repetition detection for one request.
func WithRepetitionGuard(ctx context.Context, settings RepetitionSettings) context.Context {
	return context.WithValue(ctx, repetitionKey{}, settings)
}

// WithThinkingOff disables thinking for one Chat Completions request.
func WithThinkingOff(ctx context.Context) context.Context {
	return context.WithValue(ctx, thinkingOffKey{}, true)
}

// RepetitionError carries usage for a discarded reply without retaining its text.
type RepetitionError struct {
	Stream     string
	DetectedBy string
	Usage      Usage
	Estimated  bool
}

func (e *RepetitionError) Error() string {
	return "repetition loop detected in " + e.Stream
}

// IsRepetitionError reports whether the reply was cut for repetition.
func IsRepetitionError(err error) bool {
	var repetition *RepetitionError
	return errors.As(err, &repetition)
}

func newRepetitionError(stream, source string, usage Usage, promptBytes, outputBytes int) *RepetitionError {
	estimated := usage.TotalTokens == 0
	if estimated {
		usage = Usage{
			PromptTokens:     int64((promptBytes + 3) / 4),
			CompletionTokens: int64((outputBytes + 3) / 4),
		}
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	return &RepetitionError{Stream: stream, DetectedBy: source, Usage: usage, Estimated: estimated}
}

type repetitionDetector struct {
	limits     RepetitionLimits
	paragraphs bool
	tail       []byte
	pending    int
	z          []int
}

func repetitionDetectors(ctx context.Context) (reasoning, answer *repetitionDetector) {
	settings, ok := ctx.Value(repetitionKey{}).(RepetitionSettings)
	if !ok {
		return nil, nil
	}
	return newRepetitionDetector(settings.Reasoning, RepetitionLimits{4, 600}, true),
		newRepetitionDetector(settings.Answer, RepetitionLimits{6, 2000}, false)
}

func newRepetitionDetector(limits, defaults RepetitionLimits, paragraphs bool) *repetitionDetector {
	if limits.Repeats < 2 {
		limits.Repeats = defaults.Repeats
	}
	if limits.Characters <= 0 {
		limits.Characters = defaults.Characters
	}
	return &repetitionDetector{limits: limits, paragraphs: paragraphs}
}

func (d *repetitionDetector) add(chunk string) bool {
	if d == nil {
		return false
	}
	for len(chunk) > 0 {
		size := min(len(chunk), repetitionStride-d.pending)
		// Keep the window contiguous and reclaim its expired prefix in batches.
		if len(d.tail)+size > 2*repetitionWindow {
			kept := copy(d.tail, d.tail[len(d.tail)-repetitionWindow:])
			d.tail = d.tail[:kept]
		}
		d.tail = append(d.tail, chunk[:size]...)
		chunk = chunk[size:]
		d.pending += size
		if d.pending == repetitionStride {
			d.pending = 0
			if d.detect() {
				return true
			}
		}
	}
	return false
}

func (d *repetitionDetector) finish() bool {
	return d != nil && d.pending > 0 && d.detect()
}

func (d *repetitionDetector) detect() bool {
	tail := d.tail[max(0, len(d.tail)-repetitionWindow):]
	return len(tail) >= d.limits.Characters && (d.exact(tail) || d.paragraphs && d.nearParagraphs(tail))
}

// Compute prefix match lengths (the Z array) over the reversed byte window.
// A match at offset p gives the length of the suffix with period p.
func (d *repetitionDetector) exact(tail []byte) bool {
	n := len(tail)
	maxPeriod := n / d.limits.Repeats
	lastWord := -1
	for end := n; end > n-maxPeriod; {
		r, size := utf8.DecodeLastRune(tail[:end])
		end -= size
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			lastWord = end
			break
		}
	}
	if lastWord < n-maxPeriod {
		return false
	}
	if cap(d.z) < n {
		d.z = make([]int, n, repetitionWindow)
	}
	z := d.z[:n]
	left, right := 0, 0
	for p := 1; p <= maxPeriod; p++ {
		match := 0
		if p < right {
			match = min(right-p, z[p-left])
		}
		for p+match < n && tail[n-1-match] == tail[n-1-p-match] {
			match++
		}
		z[p] = match
		if p+match > right {
			left, right = p, p+match
		}
		length := p + match
		if length/p < d.limits.Repeats || length < d.limits.Characters || lastWord < n-p {
			continue
		}
		if utf8.RuneCount(tail[n-length:]) >= d.limits.Characters {
			return true
		}
	}
	return false
}

func (d *repetitionDetector) nearParagraphs(tail []byte) bool {
	paragraphs := strings.Split(strings.ReplaceAll(string(tail), "\r\n", "\n"), "\n\n")
	for len(paragraphs) > 0 && strings.TrimSpace(paragraphs[len(paragraphs)-1]) == "" {
		paragraphs = paragraphs[:len(paragraphs)-1]
	}
	if len(paragraphs) < d.limits.Repeats {
		return false
	}
	// Try the current paragraph and the most recent complete one.
	return d.paragraphRun(paragraphs) || d.paragraphRun(paragraphs[:len(paragraphs)-1])
}

func (d *repetitionDetector) paragraphRun(paragraphs []string) bool {
	var reference []string
	count, chars := 0, 0
	for i := len(paragraphs) - 1; i >= 0; i-- {
		paragraph := strings.TrimSpace(paragraphs[i])
		if paragraph == "" {
			continue
		}
		marker, _, _ := strings.Cut(paragraph, " ")
		switch {
		case marker == "-", marker == "*", marker == "+",
			strings.HasPrefix(marker, "|"), strings.HasPrefix(marker, "```"):
			return false
		case strings.HasSuffix(marker, "."), strings.HasSuffix(marker, ")"):
			number := marker[:len(marker)-1]
			if number != "" && strings.IndexFunc(number, func(r rune) bool { return !unicode.IsDigit(r) }) < 0 {
				return false
			}
		}
		words := strings.FieldsFunc(strings.ToLower(paragraph), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsNumber(r)
		})
		if len(words) < 8 || reference != nil && !similarParagraphs(reference, words) {
			return false
		}
		if reference == nil {
			reference = words
		}
		count++
		chars += utf8.RuneCountInString(paragraph)
		if count >= d.limits.Repeats && chars >= d.limits.Characters {
			return true
		}
	}
	return false
}

func similarParagraphs(a, b []string) bool {
	if min(len(a), len(b))*5 < max(len(a), len(b))*4 {
		return false
	}
	type pair struct{ first, second string }
	pairs := make(map[pair]int, len(a)-1)
	for i := 1; i < len(a); i++ {
		pairs[pair{a[i-1], a[i]}]++
	}
	matches := 0
	for i := 1; i < len(b); i++ {
		key := pair{b[i-1], b[i]}
		if pairs[key] > 0 {
			matches++
			pairs[key]--
		}
	}
	return matches*10 >= (len(a)+len(b)-2)*4
}
