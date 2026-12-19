package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/makkalot/caretz/lib/llm"
)

type ReadToolArguments struct {
	FilePath string `json:"file_path"`
	Offset   int    `json:"offset"`
	Limit    int    `json:"limit"`
}

func FormatBinaryReadOutput(content []byte, filePath string) string {
	return fmt.Sprintf("[File: %s]\nBinary file contents are not shown.\nSize: %d bytes\nType: %s", filePath, len(content), binaryFileType(filePath))
}

func IsBinaryContent(content []byte, filePath string) bool {
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".apk", ".zip", ".jar", ".war", ".ear", ".tar", ".gz", ".tgz", ".bz2", ".xz", ".7z", ".rar",
		".png", ".jpg", ".jpeg", ".gif", ".webp", ".pdf", ".dex", ".class", ".so", ".dylib", ".dll", ".exe":
		return true
	}
	if len(content) == 0 {
		return false
	}
	sample := content
	if len(sample) > 4096 {
		end := 4096
		for end > 4096-utf8.UTFMax && !utf8.RuneStart(sample[end]) {
			end--
		}
		if end == 4096-utf8.UTFMax {
			return true
		}
		sample = sample[:end]
	}
	if bytesContainZero(sample) {
		return true
	}
	if !utf8.Valid(sample) {
		return true
	}
	control := 0
	for _, b := range sample {
		if b < 0x20 && b != '\n' && b != '\r' && b != '\t' {
			control++
		}
	}
	return control > len(sample)/20
}

func bytesContainZero(content []byte) bool {
	for _, b := range content {
		if b == 0 {
			return true
		}
	}
	return false
}

func binaryFileType(filePath string) string {
	ext := strings.ToLower(filepath.Ext(filePath))
	if ext == "" {
		return "binary"
	}
	return ext[1:] + " binary"
}

func FormatReadOutput(content []byte, filePath string, offset, limit int) string {
	lines := strings.Split(string(content), "\n")

	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	totalLines := len(lines)

	// A negative offset counts back from the end: -20 is the last 20 lines.
	if offset < 0 {
		offset = max(totalLines+offset+1, 1)
	}
	if offset == 0 {
		offset = 1
	}
	if limit <= 0 {
		limit = DefaultReadLimit
	}

	startIdx := offset - 1
	if startIdx > totalLines {
		startIdx = totalLines
	}
	endIdx := startIdx + min(limit, totalLines-startIdx)

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "[File: %s, lines %d-%d of %d total]\n", filePath, startIdx+1, endIdx, totalLines)

	actualEnd := startIdx
	for i := startIdx; i < endIdx; i++ {
		prefix := fmt.Sprintf("%d: ", i+1)
		line := lines[i]
		remaining := MaxReadBytes - b.Len() - len(prefix) - 1
		if len(line) > remaining {
			// Start a fresh page for a line that doesn't fit after earlier lines.
			// If that line is first on the page, show its prefix and advance.
			if i == startIdx {
				notice := fmt.Sprintf("[Line %d is %d bytes. To see the rest, use Bash: sed -n '%dp' -- %s | LC_ALL=C cut -c ",
					i+1, len(line), i+1, Shellquote(filePath))
				cut := max(0, remaining-len(notice)-96)
				for cut > 0 && !utf8.RuneStart(line[cut]) {
					cut--
				}
				_, _ = fmt.Fprintf(&b, "%s%s\n%s%d-]\n", prefix, line[:cut], notice, cut+1)
				actualEnd++
			}
			break
		}
		_, _ = fmt.Fprintf(&b, "%s%s\n", prefix, line)
		actualEnd++
	}

	if actualEnd < endIdx {
		_, _ = fmt.Fprintf(&b, "\n[Showing lines %d-%d of %d (20KB limit). Use offset=%d to continue.]",
			startIdx+1, actualEnd, totalLines, actualEnd+1)
	} else if endIdx < totalLines {
		_, _ = fmt.Fprintf(&b, "\n[Showing lines %d-%d of %d. Use offset=%d to continue.]",
			startIdx+1, endIdx, totalLines, endIdx+1)
	}

	return b.String()
}

func (r *Registry) handleReadToolCall(ctx context.Context, readTool llm.ToolCall) (llm.Message, error) {
	var args ReadToolArguments
	if err := parseToolArgs(readTool, &args); err != nil {
		return llm.Message{}, fmt.Errorf("json unmarshall read tool arguments: %w", err)
	}

	r.logDebug("Read tool called: %s (offset=%d, limit=%d)", args.FilePath, args.Offset, args.Limit)
	r.logDebug("Read arguments: %s", readTool.Arguments)
	if strings.TrimSpace(args.FilePath) == "" {
		return llm.Message{}, withUnexpectedArgs(readTool, &args, fmt.Errorf("file_path is required"))
	}

	filePath, cwd, err := r.resolveWorkspacePath(args.FilePath)
	if err != nil {
		return llm.Message{}, fmt.Errorf("getting workspace path: %w", err)
	}
	safe, reason := r.isPathReadableContext(ctx, filePath, cwd)
	if !safe {
		r.logInfo("Read tool blocked: %s", reason)
		return llm.Message{}, r.outsideRootPermission(PermissionPathRead, filePath, reason, false)
	}

	res, err := os.ReadFile(filePath)
	if err != nil {
		return llm.Message{}, r.readFileError(err, args.FilePath, filePath, cwd)
	}
	if IsBinaryContent(res, args.FilePath) {
		r.logDebug("Read tool skipped binary contents for %s: %d bytes", filePath, len(res))
		return llm.Message{Role: llm.RoleTool, Content: FormatBinaryReadOutput(res, args.FilePath), ToolCallID: readTool.ID}, nil
	}

	output := FormatReadOutput(res, args.FilePath, args.Offset, args.Limit)
	r.logDebug("Read tool completed for %s (offset=%d, limit=%d): %d bytes", filePath, args.Offset, args.Limit, len(res))
	return llm.Message{Role: llm.RoleTool, Content: output, ToolCallID: readTool.ID}, nil
}
