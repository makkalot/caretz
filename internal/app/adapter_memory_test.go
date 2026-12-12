package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/makkalot/caretz/e2e/fakellm"
	"github.com/makkalot/caretz/internal/memory"
)

// Each chat of an adapter keeps its own memory: the prompt recalls only that
// chat's notes and the Memory tool writes only to them, even with a config
// root, which holds a single project set.
func TestAdapterSessionsKeepChannelMemoryApart(t *testing.T) {
	home, root, configRoot := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	for _, key := range []string{"CARETZ_CONFIG_ROOT", "OPENAI_API_MODEL", "OPENAI_API_BASE_URL", "OPENAI_REASONING", "OPENAI_API_KEY"} {
		t.Setenv(key, "")
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(configRoot, "config.json"), `{"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}`)
	// Chats work in their own folders, but their memory belongs to the
	// runtime's project, kept apart only by channel.
	memoryDir := filepath.Join(configRoot, "memory", "projects", memory.ProjectKey(root))
	write(filepath.Join(memoryDir, "memory.md"), "- Shared project fact. (2026-12-01)\n")
	write(filepath.Join(memoryDir, "channels", "telegram-1", "user.md"), "- Chat one prefers German. (2026-12-01)\n")

	llm := fakellm.New(t,
		fakellm.Call("Memory", `{"action":"add","target":"user","text":"Chat one has a dog called Rex."}`),
		fakellm.Text("Noted"),
		fakellm.Text("Hello"),
	)
	var stderr strings.Builder
	rt, code := BuildRuntime(t.Context(), []string{
		"--workspace", root, "--config-root", configRoot, "--base-url", llm.URL, "--model", fakellm.Model,
		"--no-model-discovery", "--memory",
	}, &stderr)
	if code != 0 {
		t.Fatalf("runtime startup=%d: %s", code, stderr.String())
	}

	chatOne, err := rt.NewAdapterSession("telegram", "1", AdapterSessionOptions{WorkspaceDir: filepath.Join(root, "1"), MemoryChannel: "telegram-1"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = chatOne.Close() }()
	if _, err := chatOne.Run(t.Context(), "remember my dog Rex"); err != nil {
		t.Fatal(err)
	}
	chatTwo, err := rt.NewAdapterSession("telegram", "2", AdapterSessionOptions{WorkspaceDir: filepath.Join(root, "2"), MemoryChannel: "telegram-2"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = chatTwo.Close() }()
	if _, err := chatTwo.Run(t.Context(), "hi"); err != nil {
		t.Fatal(err)
	}

	system := func(i int) string { return llm.Request(i).Messages[0].Content }
	if got := system(0); !strings.Contains(got, "Chat one prefers German.") || strings.Contains(got, "Shared project fact.") {
		t.Fatalf("chat one's prompt should recall only its own memory:\n%s", got)
	}
	if got := system(2); strings.Contains(got, "Chat one") || strings.Contains(got, "Shared project fact.") {
		t.Fatalf("chat two's prompt recalled memory that isn't its own:\n%s", got)
	}

	saved, err := os.ReadFile(filepath.Join(memoryDir, "channels", "telegram-1", "user.md"))
	if err != nil || !strings.Contains(string(saved), "Chat one has a dog called Rex.") {
		t.Fatalf("chat one's memory = %q, %v", saved, err)
	}
	for _, other := range []string{filepath.Join(memoryDir, "user.md"), filepath.Join(memoryDir, "channels", "telegram-2", "user.md")} {
		if data, err := os.ReadFile(other); err == nil && strings.Contains(string(data), "Rex") {
			t.Fatalf("%s got chat one's memory: %q", other, data)
		}
	}
}

func TestAdapterSessionRejectsMemoryChannelOutsideTheFolder(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	for _, key := range []string{"CARETZ_CONFIG_ROOT", "OPENAI_API_MODEL", "OPENAI_API_BASE_URL", "OPENAI_REASONING", "OPENAI_API_KEY"} {
		t.Setenv(key, "")
	}
	var stderr strings.Builder
	rt, code := BuildRuntime(t.Context(), []string{
		"--workspace", root, "--config-root", t.TempDir(), "--base-url", "http://127.0.0.1:1/v1", "--model", "m",
		"--no-model-discovery", "--memory",
	}, &stderr)
	if code != 0 {
		t.Fatalf("runtime startup=%d: %s", code, stderr.String())
	}
	for _, bad := range []string{"..", "../x", "a/b", `a\b`} {
		if session, err := rt.NewAdapterSession("telegram", "1", AdapterSessionOptions{WorkspaceDir: root, MemoryChannel: bad}); err == nil {
			_ = session.Close()
			t.Fatalf("MemoryChannel %q should be refused", bad)
		}
	}
}
