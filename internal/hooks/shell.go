package hooks

import (
	"strings"
)

// splitCommands splits a shell command line into the simple commands a
// permission rule is matched against, as Claude Code does: on &&, ||, ;, |,
// |&, & and newlines outside quotes, plus the contents of $(...) and `...`
// substitutions, recursively. Each part has its leading wrappers (timeout,
// nohup, env assignments, ...) removed. Matching on text is not a security
// boundary; the sandbox is.
func splitCommands(command string) []string {
	return splitCommandsDepth(command, 0)
}

// maxSubstitutionDepth bounds how deep splitCommands recurses into nested
// substitutions. Each level rescans its text, so unbounded nesting such as
// $($($(... costs quadratic time. Past the bound splitFlat takes over; real
// commands never nest this deep.
const maxSubstitutionDepth = 32

func splitCommandsDepth(command string, depth int) []string {
	if depth > maxSubstitutionDepth {
		return splitFlat(command)
	}
	var out []string
	for _, part := range splitTopLevel(command, depth, &out) {
		if stripped := stripWrappers(part); stripped != "" {
			out = append(out, stripped)
		}
	}
	return out
}

// splitTopLevel splits command on its top-level separators and appends the
// split contents of every substitution it meets to nested.
func splitTopLevel(command string, depth int, nested *[]string) []string {
	splitNested := func(text string) {
		*nested = append(*nested, splitCommandsDepth(text, depth+1)...)
	}
	var parts []string
	var current strings.Builder
	flush := func() {
		if part := strings.TrimSpace(current.String()); part != "" {
			parts = append(parts, part)
		}
		current.Reset()
	}
	runes := []rune(command)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch {
		case c == '\\' && i+1 < len(runes):
			current.WriteRune(c)
			current.WriteRune(runes[i+1])
			i++
		case c == '\'':
			end := lastIndex(runes, indexRune(runes, i+1, '\''))
			current.WriteString(string(runes[i : end+1]))
			i = end
		case c == '"':
			end := i + 1
			for ; end < len(runes) && runes[end] != '"'; end++ {
				if runes[end] == '\\' && end+1 < len(runes) {
					end++
					continue
				}
				if runes[end] == '$' && end+1 < len(runes) && runes[end+1] == '(' {
					close := matchParen(runes, end+1)
					splitNested(inner(runes, end+2, close))
					end = lastIndex(runes, close)
					continue
				}
				if runes[end] == '`' {
					close := indexRune(runes, end+1, '`')
					splitNested(inner(runes, end+1, close))
					end = lastIndex(runes, close)
				}
			}
			end = lastIndex(runes, end)
			current.WriteString(string(runes[i : end+1]))
			i = end
		case c == '$' && i+1 < len(runes) && runes[i+1] == '(':
			close := matchParen(runes, i+1)
			splitNested(inner(runes, i+2, close))
			close = lastIndex(runes, close)
			current.WriteString(string(runes[i : close+1]))
			i = close
		case c == '`':
			close := indexRune(runes, i+1, '`')
			splitNested(inner(runes, i+1, close))
			close = lastIndex(runes, close)
			current.WriteString(string(runes[i : close+1]))
			i = close
		case c == '\n' || c == ';':
			flush()
		case c == '&':
			if i+1 < len(runes) && runes[i+1] == '&' {
				i++
			} else if i > 0 && (runes[i-1] == '>' || runes[i-1] == '<') {
				// A redirection such as 2>&1 or >&2, not a separator.
				current.WriteRune(c)
				continue
			} else if i+1 < len(runes) && runes[i+1] == '>' {
				// &> file redirects both streams.
				current.WriteRune(c)
				continue
			}
			flush()
		case c == '|':
			if i+1 < len(runes) && (runes[i+1] == '|' || runes[i+1] == '&') {
				i++
			}
			flush()
		case c == '(' || c == ')' || c == '{' || c == '}':
			// Subshells and groups: their contents are commands of their own.
			if c == '{' || c == '}' {
				if !wordBoundary(runes, i) {
					current.WriteRune(c)
					continue
				}
			}
			flush()
		default:
			current.WriteRune(c)
		}
	}
	flush()
	return parts
}

// splitFlat splits command in one linear pass on every separator and
// substitution delimiter, quoted or not. It over-splits, which only makes a
// deny or ask rule match more parts and an all-parts match less likely, so
// it errs on the strict side.
func splitFlat(command string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(command, func(r rune) bool {
		return strings.ContainsRune("\n;&|()`{}$", r)
	}) {
		if stripped := stripWrappers(part); stripped != "" {
			out = append(out, stripped)
		}
	}
	return out
}

// wordBoundary reports whether the brace at i stands alone, as a group
// delimiter does, rather than inside a word such as ${VAR} or a{b,c}.
func wordBoundary(runes []rune, i int) bool {
	before := i == 0 || isShellSpace(runes[i-1]) || runes[i-1] == ';'
	after := i+1 >= len(runes) || isShellSpace(runes[i+1]) || runes[i+1] == ';'
	return before && after
}

func isShellSpace(r rune) bool { return r == ' ' || r == '\t' || r == '\n' }

// indexRune returns the index of the next want at or after start, or
// len(runes) when it is missing, so an unterminated quote runs to the end.
func indexRune(runes []rune, start int, want rune) int {
	for i := start; i < len(runes); i++ {
		if runes[i] == '\\' && want != '\'' && i+1 < len(runes) {
			i++
			continue
		}
		if runes[i] == want {
			return i
		}
	}
	return len(runes)
}

// matchParen returns the index of the parenthesis closing the one at open,
// skipping quoted text, or len(runes) when it is missing.
func matchParen(runes []rune, open int) int {
	depth := 0
	for i := open; i < len(runes); i++ {
		switch runes[i] {
		case '\\':
			i++
		case '\'':
			i = indexRune(runes, i+1, '\'')
		case '"':
			i = indexRune(runes, i+1, '"')
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return len(runes)
}

// inner returns runes[start:end], clamped to the slice, for the text between
// a substitution's delimiters; an unterminated one runs to the end.
func inner(runes []rune, start, end int) string {
	end = min(end, len(runes))
	if start >= end {
		return ""
	}
	return string(runes[start:end])
}

// lastIndex clamps i to the last index of runes.
func lastIndex(runes []rune, i int) int {
	return min(i, len(runes)-1)
}

// wrapperCommands are prefixes Claude Code removes before matching a rule;
// the value says whether the wrapper takes options and a leading argument.
var wrapperCommands = map[string]func(words []string) int{
	"timeout": skipTimeout,
	"time":    skipFlags,
	"nice":    skipNice,
	"nohup":   skipNone,
	"stdbuf":  skipFlags,
	"command": skipFlags,
	"builtin": skipNone,
	"noglob":  skipNone,
	"xargs": func(words []string) int {
		// Only bare xargs is a transparent wrapper.
		if len(words) > 1 && strings.HasPrefix(words[1], "-") {
			return 0
		}
		return 1
	},
}

func skipNone(_ []string) int { return 1 }

func skipFlags(words []string) int {
	i := 1
	for i < len(words) && strings.HasPrefix(words[i], "-") {
		i++
	}
	return i
}

func skipNice(words []string) int {
	i := 1
	for i < len(words) && strings.HasPrefix(words[i], "-") {
		if words[i] == "-n" {
			i++
		}
		i++
	}
	return i
}

func skipTimeout(words []string) int {
	i := skipFlagsWithValues(words, map[string]bool{"-s": true, "--signal": true, "-k": true, "--kill-after": true})
	if i < len(words) {
		i++ // the duration
	}
	return i
}

func skipFlagsWithValues(words []string, valued map[string]bool) int {
	i := 1
	for i < len(words) && strings.HasPrefix(words[i], "-") {
		if valued[words[i]] {
			i++
		}
		i++
	}
	return i
}

// stripWrappers removes leading environment assignments and wrapper commands
// from one simple command, returning the rest of its original text.
// The command is split into words once, so a long chain of wrappers costs
// linear time.
func stripWrappers(command string) string {
	command = strings.TrimSpace(command)
	words, offsets := shellWords(command)
	start := 0
	for start < len(words) {
		rest := words[start:]
		skip := 0
		if isAssignment(rest[0]) {
			skip = 1
		} else if rest[0] == "env" {
			skip = 1
			for skip < len(rest) && (isAssignment(rest[skip]) || strings.HasPrefix(rest[skip], "-")) {
				skip++
			}
		} else if wrapper, ok := wrapperCommands[rest[0]]; ok {
			skip = wrapper(rest)
		}
		if skip == 0 {
			return strings.TrimSpace(command[offsets[start]:])
		}
		start += skip
	}
	return ""
}

func isAssignment(word string) bool {
	name, _, ok := strings.Cut(word, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

// shellWords splits a simple command into unquoted words and the byte
// offset where each starts in command.
func shellWords(command string) ([]string, []int) {
	var words []string
	var offsets []int
	var current strings.Builder
	inWord := false
	start := 0
	for i := 0; i < len(command); i++ {
		c := command[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n':
			if inWord {
				words, offsets = append(words, current.String()), append(offsets, start)
				current.Reset()
				inWord = false
			}
			continue
		case !inWord:
			inWord, start = true, i
		}
		switch c {
		case '\\':
			if i+1 < len(command) {
				i++
				current.WriteByte(command[i])
			}
		case '\'':
			end := strings.IndexByte(command[i+1:], '\'')
			if end < 0 {
				current.WriteString(command[i+1:])
				i = len(command)
				continue
			}
			current.WriteString(command[i+1 : i+1+end])
			i += end + 1
		case '"':
			j := i + 1
			for ; j < len(command) && command[j] != '"'; j++ {
				if command[j] == '\\' && j+1 < len(command) {
					j++
				}
				current.WriteByte(command[j])
			}
			i = j
		default:
			current.WriteByte(c)
		}
	}
	if inWord {
		words, offsets = append(words, current.String()), append(offsets, start)
	}
	return words, offsets
}
