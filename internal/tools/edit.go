package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/makkalot/caretz/lib/llm"
)

// EditEntry is one replacement, in Claude Code's field names.
type EditEntry struct {
	OldText    string `json:"old_string"`
	NewText    string `json:"new_string"`
	ReplaceAll bool   `json:"replace_all,omitempty"`
}

// EditToolArguments are the Edit tool's: one replacement in one file.
type EditToolArguments struct {
	FilePath   string `json:"file_path"`
	OldString  string `json:"old_string"`
	NewString  string `json:"new_string"`
	ReplaceAll bool   `json:"replace_all,omitempty"`
}

// MultiEditToolArguments are the MultiEdit tool's: several replacements in
// one file, each matched against the file as it was before any of them.
type MultiEditToolArguments struct {
	FilePath string      `json:"file_path"`
	Edits    []EditEntry `json:"edits"`
}

var (
	editOldStringSchema = map[string]any{
		"type":        "string",
		"description": "Exact text to replace. Must be unique in the file unless replace_all is set.",
	}
	editNewStringSchema = map[string]any{
		"type":        "string",
		"description": "The text to put in its place.",
	}
	editReplaceAllSchema = map[string]any{
		"type":        "boolean",
		"description": "Replace every occurrence of old_string (default false).",
	}
)

// oldEditFieldsError explains a call in the shape Edit had before it took
// Claude Code's field names, which a resumed session's history may show.
func oldEditFieldsError(call llm.ToolCall) error {
	var raw map[string]any
	if err := json.Unmarshal([]byte(call.Arguments), &raw); err != nil {
		return nil
	}
	old := false
	if edits, ok := raw["edits"].([]any); ok {
		for _, item := range edits {
			if edit, ok := item.(map[string]any); ok {
				if _, has := edit["old_text"]; has {
					old = true
				}
			}
		}
	}
	if !old {
		return nil
	}
	if call.Name == "MultiEdit" {
		return fmt.Errorf("edits[].old_text and new_text are no longer accepted; use edits[].old_string and new_string")
	}
	return fmt.Errorf("edits[].old_text and new_text are no longer accepted; use old_string and new_string for one change, or the MultiEdit tool for several")
}

func NormalizeText(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " \t")
	}
	result := strings.Join(lines, "\n")

	replacer := strings.NewReplacer(
		"\u2018", "'",
		"\u2019", "'",
		"\u201C", "\"",
		"\u201D", "\"",
		"\u2013", "-",
		"\u2014", "-",
		"\u2015", "-",
		"\u00A0", " ",
		"\u2002", " ",
		"\u2003", " ",
		"\u2009", " ",
	)
	return replacer.Replace(result)
}

func FindEditMatch(content string, oldText string) (int, int, error) {
	idx := strings.Index(content, oldText)
	if idx >= 0 {
		if strings.Count(content, oldText) > 1 {
			return 0, 0, fmt.Errorf("matches multiple locations; make it more specific")
		}
		return idx, idx + len(oldText), nil
	}

	normContent := NormalizeText(content)
	normOld := NormalizeText(oldText)
	normIdx := strings.Index(normContent, normOld)
	if normIdx < 0 {
		return 0, 0, errEditNotFound
	}
	if strings.Count(normContent, normOld) > 1 {
		return 0, 0, fmt.Errorf("matches multiple locations (after normalization); make it more specific")
	}

	origLines := strings.Split(content, "\n")
	normLines := strings.Split(normContent, "\n")

	normOffset := 0
	startLine := -1
	startCol := -1
	endLine := -1
	endCol := -1

	for lineIdx := 0; lineIdx < len(normLines); lineIdx++ {
		lineEnd := normOffset + len(normLines[lineIdx])
		if startLine == -1 && normIdx <= lineEnd {
			startLine = lineIdx
			startCol = normIdx - normOffset
		}
		normEnd := normIdx + len(normOld)
		if endLine == -1 && normEnd <= lineEnd+1 {
			endLine = lineIdx
			endCol = normEnd - normOffset
		}
		normOffset = lineEnd + 1
	}

	if startLine == -1 || endLine == -1 {
		return 0, 0, fmt.Errorf("could not map normalized match to original content")
	}

	origStart := 0
	for i := 0; i < startLine; i++ {
		origStart += len(origLines[i]) + 1
	}
	origStart += startCol

	origEnd := 0
	for i := 0; i <= endLine; i++ {
		if i == endLine {
			origEnd += endCol
		} else {
			origEnd += len(origLines[i]) + 1
		}
	}

	return origStart, origEnd, nil
}

func ApplyEdits(content string, edits []EditEntry) (string, error) {
	type resolvedEdit struct {
		start, end int
		newText    string
	}
	var resolved []resolvedEdit

	for i, edit := range edits {
		if edit.OldText == "" {
			return "", fmt.Errorf("edit %d: old_string is empty", i+1)
		}
		if edit.ReplaceAll && strings.Contains(content, edit.OldText) {
			for offset := 0; ; {
				idx := strings.Index(content[offset:], edit.OldText)
				if idx < 0 {
					break
				}
				start := offset + idx
				resolved = append(resolved, resolvedEdit{start: start, end: start + len(edit.OldText), newText: edit.NewText})
				offset = start + len(edit.OldText)
			}
			continue
		}
		start, end, err := FindEditMatch(content, edit.OldText)
		if errors.Is(err, errEditNotFound) {
			err = editMissError(content, edit)
		}
		if err != nil {
			return "", fmt.Errorf("edit %d: %w", i+1, err)
		}
		resolved = append(resolved, resolvedEdit{
			start:   start,
			end:     end,
			newText: edit.NewText,
		})
	}

	sort.Slice(resolved, func(i, j int) bool {
		return resolved[i].start < resolved[j].start
	})

	for i := 1; i < len(resolved); i++ {
		if resolved[i].start < resolved[i-1].end {
			return "", fmt.Errorf("edits overlap: edit regions must not intersect")
		}
	}

	result := content
	for i := len(resolved) - 1; i >= 0; i-- {
		e := resolved[i]
		result = result[:e.start] + e.newText + result[e.end:]
	}
	return result, nil
}

func GenerateDiff(original, modified string, contextLines int) string {
	origLines := strings.Split(original, "\n")
	modLines := strings.Split(modified, "\n")

	prefixLen := 0
	for prefixLen < len(origLines) && prefixLen < len(modLines) &&
		origLines[prefixLen] == modLines[prefixLen] {
		prefixLen++
	}

	suffixLen := 0
	for suffixLen < len(origLines)-prefixLen && suffixLen < len(modLines)-prefixLen &&
		origLines[len(origLines)-1-suffixLen] == modLines[len(modLines)-1-suffixLen] {
		suffixLen++
	}

	if prefixLen == len(origLines) && prefixLen == len(modLines) {
		return ""
	}

	origStart := prefixLen
	origEnd := len(origLines) - suffixLen
	modStart := prefixLen
	modEnd := len(modLines) - suffixLen

	ctxStart := origStart - contextLines
	if ctxStart < 0 {
		ctxStart = 0
	}
	ctxOrigEnd := origEnd + contextLines
	if ctxOrigEnd > len(origLines) {
		ctxOrigEnd = len(origLines)
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n",
		ctxStart+1, ctxOrigEnd-ctxStart,
		ctxStart+1, (modEnd-modStart)+(ctxOrigEnd-ctxStart)-(origEnd-origStart))

	for i := ctxStart; i < origStart; i++ {
		_, _ = fmt.Fprintf(&b, " %s\n", origLines[i])
	}
	for i := origStart; i < origEnd; i++ {
		_, _ = fmt.Fprintf(&b, "-%s\n", origLines[i])
	}
	for i := modStart; i < modEnd; i++ {
		_, _ = fmt.Fprintf(&b, "+%s\n", modLines[i])
	}
	for i := origEnd; i < ctxOrigEnd; i++ {
		_, _ = fmt.Fprintf(&b, " %s\n", origLines[i])
	}

	return b.String()
}

func (r *Registry) handleEditToolCall(ctx context.Context, editTool llm.ToolCall) (llm.Message, error) {
	if err := oldEditFieldsError(editTool); err != nil {
		return llm.Message{}, err
	}
	var args EditToolArguments
	if err := parseToolArgs(editTool, &args); err != nil {
		return llm.Message{}, fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(args.FilePath) == "" {
		return llm.Message{}, withUnexpectedArgs(editTool, &args, fmt.Errorf("file_path is required"))
	}
	if args.OldString == "" {
		return llm.Message{}, withUnexpectedArgs(editTool, &args, fmt.Errorf("old_string is required"))
	}
	edits := []EditEntry{{OldText: args.OldString, NewText: args.NewString, ReplaceAll: args.ReplaceAll}}
	return r.applyFileEdits(ctx, editTool, args.FilePath, edits)
}

func (r *Registry) handleMultiEditToolCall(ctx context.Context, editTool llm.ToolCall) (llm.Message, error) {
	if err := oldEditFieldsError(editTool); err != nil {
		return llm.Message{}, err
	}
	var args MultiEditToolArguments
	if err := parseToolArgs(editTool, &args); err != nil {
		return llm.Message{}, fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(args.FilePath) == "" {
		return llm.Message{}, withUnexpectedArgs(editTool, &args, fmt.Errorf("file_path is required"))
	}
	if len(args.Edits) == 0 {
		return llm.Message{}, withUnexpectedArgs(editTool, &args, fmt.Errorf("edits array is empty"))
	}
	return r.applyFileEdits(ctx, editTool, args.FilePath, args.Edits)
}

func (r *Registry) applyFileEdits(ctx context.Context, editTool llm.ToolCall, path string, edits []EditEntry) (llm.Message, error) {
	r.logDebug("%s tool called: %s (%d edits)", editTool.Name, path, len(edits))

	filePath, cwd, err := r.resolveWorkspacePath(path)
	if err != nil {
		return llm.Message{}, fmt.Errorf("getting workspace path: %w", err)
	}
	location, reason := r.writablePath(ctx, filePath, cwd)
	if reason != "" {
		return llm.Message{}, r.outsideRootPermission(PermissionPathWrite, filePath, reason, false)
	}

	var original, modified string
	err = location.Update(func(data []byte) ([]byte, error) {
		original = string(data)
		var err error
		modified, err = ApplyEdits(original, edits)
		return []byte(modified), err
	})
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return llm.Message{}, fmt.Errorf("file not found: %s", path)
	case err != nil:
		return llm.Message{}, err
	}

	diff := GenerateDiff(original, modified, DiffContextLines)
	result := fmt.Sprintf("Successfully replaced %d block(s) in %s.\n%s", len(edits), path, diff)

	r.logDebug("%s tool completed: %d edits applied to %s", editTool.Name, len(edits), filePath)
	return llm.Message{Role: llm.RoleTool, Content: result, ToolCallID: editTool.ID}, nil
}
