package output

import (
	"regexp"
	"strings"
)

// listMarker matches the start of a Markdown list item, so wrapped lines of
// the item line up under its text instead of under the marker.
var listMarker = regexp.MustCompile(`^(\s*)([-*+]|\d+[.)])\s+`)

// WrapPreview wraps text at word boundaries to width columns, prefixing every
// line with indent. List items continue under their text. Words longer than
// the width, such as paths or URLs, are kept whole on their own line rather
// than cut, so nothing the user approves is altered.
func WrapPreview(text string, width int, indent string) string {
	if width <= 0 {
		width = 80
	}
	limit := width - len([]rune(indent))
	if limit < 20 {
		limit = 20
	}
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, " \t")
		if strings.TrimSpace(line) == "" {
			out = append(out, "")
			continue
		}
		lead := line[:len(line)-len(strings.TrimLeft(line, " "))]
		hang := lead
		if m := listMarker.FindString(line); m != "" {
			hang = strings.Repeat(" ", len([]rune(m)))
		}
		current := ""
		for _, word := range strings.Fields(line) {
			switch {
			case current == "":
				current = lead + word
			case len([]rune(current))+1+len([]rune(word)) <= limit:
				current += " " + word
			default:
				out = append(out, current)
				current = hang + word
			}
		}
		out = append(out, current)
	}
	for i, line := range out {
		if line != "" {
			out[i] = indent + line
		}
	}
	return strings.Join(out, "\n")
}
