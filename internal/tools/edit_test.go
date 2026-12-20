package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHandleEditToolCall(t *testing.T) {
	registry := newTestRegistry()

	t.Run("successful single edit", func(t *testing.T) {
		tmpDir := t.TempDir()
		resolvedTmpDir, err := filepath.EvalSymlinks(tmpDir)
		if err != nil {
			t.Fatal(err)
		}
		origCwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(resolvedTmpDir); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chdir(origCwd) }()

		filePath := filepath.Join(resolvedTmpDir, "test.txt")
		if err := os.WriteFile(filePath, []byte("hello world\nfoo bar\nbaz qux"), 0644); err != nil {
			t.Fatal(err)
		}

		toolCall := makeToolCall("Edit", "edit-1", map[string]any{
			"file_path":  filePath,
			"old_string": "foo bar",
			"new_string": "FOO BAR",
		})

		msg, err := registry.HandleToolCall(toolCall)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		content, _ := os.ReadFile(filePath)
		if !strings.Contains(string(content), "FOO BAR") {
			t.Error("file should contain FOO BAR")
		}
		if strings.Contains(string(content), "foo bar") {
			t.Error("file should not contain original foo bar")
		}

		result := extractToolMessageText(msg)
		if !strings.Contains(result, "Successfully replaced 1 block(s)") {
			t.Errorf("result should confirm edit count, got: %s", result)
		}
		if !strings.Contains(result, "@@") {
			t.Error("result should contain diff")
		}
	})

	t.Run("file not found", func(t *testing.T) {
		tmpDir := t.TempDir()
		resolvedTmpDir, err := filepath.EvalSymlinks(tmpDir)
		if err != nil {
			t.Fatal(err)
		}
		origCwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(resolvedTmpDir); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chdir(origCwd) }()

		nonexistentPath := filepath.Join(resolvedTmpDir, "nonexistent.txt")
		toolCall := makeToolCall("Edit", "edit-2", map[string]any{
			"file_path":  nonexistentPath,
			"old_string": "x",
			"new_string": "y",
		})

		_, err = registry.HandleToolCall(toolCall)
		if err == nil {
			t.Fatal("expected error for nonexistent file")
		}
		if !strings.Contains(err.Error(), "not found") {
			t.Errorf("error should mention not found, got: %v", err)
		}
	})

	t.Run("path safety rejection", func(t *testing.T) {
		toolCall := makeToolCall("Edit", "edit-3", map[string]any{
			"file_path":  "/etc/passwd",
			"old_string": "x",
			"new_string": "y",
		})

		_, err := registry.HandleToolCall(toolCall)
		if err == nil {
			t.Fatal("expected error for unsafe path")
		}
		if !strings.Contains(err.Error(), "access denied") {
			t.Errorf("error should mention access denied, got: %v", err)
		}
	})

	t.Run("empty edits array", func(t *testing.T) {
		tmpDir := t.TempDir()
		resolvedTmpDir, err := filepath.EvalSymlinks(tmpDir)
		if err != nil {
			t.Fatal(err)
		}
		origCwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(resolvedTmpDir); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chdir(origCwd) }()

		filePath := filepath.Join(resolvedTmpDir, "test2.txt")
		if err := os.WriteFile(filePath, []byte("content"), 0644); err != nil {
			t.Fatal(err)
		}

		toolCall := makeToolCall("MultiEdit", "edit-4", map[string]any{
			"file_path": filePath,
			"edits":     []map[string]any{},
		})

		_, err = registry.HandleToolCall(toolCall)
		if err == nil {
			t.Fatal("expected error for empty edits")
		}
		if !strings.Contains(err.Error(), "empty") {
			t.Errorf("error should mention empty, got: %v", err)
		}
	})

	t.Run("edit not found in file", func(t *testing.T) {
		tmpDir := t.TempDir()
		resolvedTmpDir, err := filepath.EvalSymlinks(tmpDir)
		if err != nil {
			t.Fatal(err)
		}
		origCwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(resolvedTmpDir); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chdir(origCwd) }()

		filePath := filepath.Join(resolvedTmpDir, "test3.txt")
		if err := os.WriteFile(filePath, []byte("hello world"), 0644); err != nil {
			t.Fatal(err)
		}

		toolCall := makeToolCall("Edit", "edit-5", map[string]any{
			"file_path":  filePath,
			"old_string": "nonexistent text",
			"new_string": "replacement",
		})

		_, err = registry.HandleToolCall(toolCall)
		if err == nil {
			t.Fatal("expected error for old_text not found")
		}
		if !strings.Contains(err.Error(), "not found") {
			t.Errorf("error should mention not found, got: %v", err)
		}
	})

	t.Run("multi edit and replace_all", func(t *testing.T) {
		dir := t.TempDir()
		resolvedDir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		origCwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(resolvedDir); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chdir(origCwd) }()

		filePath := filepath.Join(resolvedDir, "multi.txt")
		if err := os.WriteFile(filePath, []byte("a x\nb x\nc\n"), 0644); err != nil {
			t.Fatal(err)
		}
		toolCall := makeToolCall("MultiEdit", "edit-6", map[string]any{
			"file_path": filePath,
			"edits": []map[string]any{
				{"old_string": "x", "new_string": "y", "replace_all": true},
				{"old_string": "c", "new_string": "C"},
			},
		})
		if _, err := registry.HandleToolCall(toolCall); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		content, _ := os.ReadFile(filePath)
		if string(content) != "a y\nb y\nC\n" {
			t.Fatalf("content = %q", content)
		}

		ambiguous := makeToolCall("Edit", "edit-7", map[string]any{
			"file_path": filePath, "old_string": "y", "new_string": "z",
		})
		if _, err := registry.HandleToolCall(ambiguous); err == nil || !strings.Contains(err.Error(), "multiple") {
			t.Fatalf("a non-unique old_string without replace_all: err = %v", err)
		}
	})

	t.Run("old field names are refused with a hint", func(t *testing.T) {
		for _, tool := range []string{"Edit", "MultiEdit"} {
			toolCall := makeToolCall(tool, "edit-8", map[string]any{
				"file_path": "a.txt",
				"edits":     []map[string]any{{"old_text": "x", "new_text": "y"}},
			})
			_, err := registry.HandleToolCall(toolCall)
			if err == nil || !strings.Contains(err.Error(), "old_string") {
				t.Fatalf("%s with old_text: err = %v, want a hint naming old_string", tool, err)
			}
		}
	})
}

func TestMultiEditFollowsEdit(t *testing.T) {
	registry := newTestRegistry()
	registry.DisabledTools = map[string]bool{"Edit": true}
	if registry.IsToolEnabled("MultiEdit") {
		t.Fatal("disabling Edit should disable MultiEdit")
	}
	registry.DisabledTools = nil
	registry.EnabledTools = map[string]bool{"Read": true, "Edit": true}
	if !registry.IsToolEnabled("MultiEdit") {
		t.Fatal("enabling Edit should enable MultiEdit")
	}
	registry.EnabledTools = map[string]bool{"Edit": true}
	registry.DisabledTools = map[string]bool{"MultiEdit": true}
	if registry.IsToolEnabled("MultiEdit") {
		t.Fatal("MultiEdit can be disabled on its own")
	}
}
