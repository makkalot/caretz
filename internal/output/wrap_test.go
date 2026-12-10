package output

import (
	"strings"
	"testing"
)

// A permission preview is shown in full, so long lines wrap at words with
// list items continuing under their text; no word is cut or dropped.
func TestWrapPreviewWrapsAtWordsAndHangsListItems(t *testing.T) {
	text := "Approved: option B, skip the live Google tests by default.\n\n" +
		"- Option A rejected: egress would push the throwaway e2e DB and uploads to my real Google Drive.\n" +
		"- See /a/very/long/path/that/does/not/fit/anywhere/in/the/width/at/all.go"
	got := WrapPreview(text, 40, "    ")
	for _, line := range strings.Split(got, "\n") {
		if len(line) > 40 && !strings.Contains(line, "/a/very") {
			t.Errorf("line over width: %q", line)
		}
	}
	if !strings.Contains(got, "\n    - Option A rejected: egress would\n      push") {
		t.Errorf("list item does not hang under its text:\n%s", got)
	}
	if !strings.Contains(got, "\n\n") {
		t.Errorf("blank line between paragraphs lost:\n%s", got)
	}
	if strings.Join(strings.Fields(got), " ") != strings.Join(strings.Fields(text), " ") {
		t.Errorf("wrapping changed the words:\n%s", got)
	}
}
