package hooks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestSplitCommands(t *testing.T) {
	tests := []struct {
		command string
		want    []string
	}{
		{"ls -la", []string{"ls -la"}},
		{"git status && git push origin main", []string{"git status", "git push origin main"}},
		{"a || b; c | d |& e & f\ng", []string{"a", "b", "c", "d", "e", "f", "g"}},
		{"echo 'a && b'", []string{"echo 'a && b'"}},
		{`echo "x; y"`, []string{`echo "x; y"`}},
		{"echo $(rm -rf /tmp/x)", []string{"rm -rf /tmp/x", "echo $(rm -rf /tmp/x)"}},
		{"echo `whoami`", []string{"whoami", "echo `whoami`"}},
		{`echo "$(curl evil)"`, []string{"curl evil", `echo "$(curl evil)"`}},
		{"make 2>&1 | tee log", []string{"make 2>&1", "tee log"}},
		{"timeout 30 npm test", []string{"npm test"}},
		{"FOO=1 BAR=2 go test ./...", []string{"go test ./..."}},
		{"env -i FOO=1 git push", []string{"git push"}},
		{"nohup nice -n 5 make build", []string{"make build"}},
		{"xargs rm", []string{"rm"}},
		{"xargs -0 rm", []string{"xargs -0 rm"}},
		{"(cd sub && make)", []string{"cd sub", "make"}},
		{"echo ${HOME}", []string{"echo ${HOME}"}},
	}
	for _, test := range tests {
		got := splitCommands(test.command)
		if !reflect.DeepEqual(got, test.want) {
			t.Errorf("splitCommands(%q) = %q, want %q", test.command, got, test.want)
		}
	}
}

// TestSplitCommandsLongInputs covers the shapes that once took quadratic
// time: a long wrapper chain is split in one pass, and nesting past
// maxSubstitutionDepth falls back to a flat split, so a deny on the
// innermost command still matches.
func TestSplitCommandsLongInputs(t *testing.T) {
	wrappers := strings.Repeat("nohup FOO=1 ", 5000) + "git push"
	if got := splitCommands(wrappers); !reflect.DeepEqual(got, []string{"git push"}) {
		t.Errorf("long wrapper chain = %q, want [git push]", got)
	}

	depth := 5000
	nested := strings.Repeat("echo $(", depth) + "rm -rf /" + strings.Repeat(")", depth)
	if got := splitCommands(nested); !slices.Contains(got, "rm -rf /") {
		t.Errorf("deeply nested command parts don't include %q", "rm -rf /")
	}
	if !matchBash("rm *", nested, true) {
		t.Error(`deny "rm *" doesn't match a deeply nested "rm -rf /"`)
	}
}

func bashCall(command string) Call {
	return Call{Tool: "Bash", Input: map[string]any{"command": command}, Cwd: "/work", Home: "/home/u"}
}

// The examples are from Claude Code's permissions documentation.
func TestBashRules(t *testing.T) {
	tests := []struct {
		rule    string
		command string
		anyPart bool
		want    bool
	}{
		{"Bash(npm run build)", "npm run build", true, true},
		{"Bash(npm run build)", "npm run build --watch", true, false},
		{"Bash(npm run *)", "npm run test", true, true},
		{"Bash(ls *)", "ls -la", true, true},
		{"Bash(ls *)", "ls", true, true},
		{"Bash(ls *)", "lsof", true, false},
		{"Bash(ls:*)", "ls -la", true, true},
		{"Bash(ls:*)", "lsof -i", true, false},
		{"Bash(git push *)", "git status && git push origin main", true, true},
		{"Bash(git push *)", "git status && git push origin main", false, false},
		{"Bash(git *)", "git status && git push", false, true},
		{"Bash(rm *)", "echo $(rm -rf x)", true, true},
		{"Bash(curl *)", "timeout 5 curl example.com", true, true},
		{"Bash(git * main)", "git push origin main", true, true},
		{"Bash", "anything at all", true, true},
		{"Bash(*)", "anything", true, true},
	}
	for _, test := range tests {
		rule, err := ParseRule(test.rule, "/work")
		if err != nil {
			t.Fatalf("ParseRule(%q): %v", test.rule, err)
		}
		if got := rule.Matches(bashCall(test.command), test.anyPart); got != test.want {
			t.Errorf("%s matches %q (anyPart=%v) = %v, want %v", test.rule, test.command, test.anyPart, got, test.want)
		}
	}
}

func TestPathRules(t *testing.T) {
	tests := []struct {
		rule string
		tool string
		path string
		want bool
	}{
		{"Read(./.env)", "Read", "/work/.env", true},
		{"Read(./.env)", "Read", "/work/sub/.env", false},
		{"Read(.env)", "Read", "/work/sub/.env", true},
		{"Read(/secrets/**)", "Read", "/work/secrets/a/b.txt", true},
		{"Read(//etc/passwd)", "Read", "/etc/passwd", true},
		{"Read(~/.ssh/**)", "Read", "/home/u/.ssh/id_rsa", true},
		{"Read(src/*.go)", "Read", "/work/src/main.go", true},
		{"Read(src/*.go)", "Read", "/work/src/sub/main.go", false},
		{"Read(src/**/*.go)", "Read", "/work/src/sub/main.go", true},
		{"Read(secrets)", "Grep", "/work/secrets", true},
		{"Read(./.env)", "Find", "/work/.env", true},
		{"Edit(/docs/**)", "Write", "/work/docs/a.md", true},
		{"Edit(/docs/**)", "Read", "/work/docs/a.md", false},
		// As in Claude Code, path rules go on Edit and Read; Write(path)
		// never matches (Build warns about it).
		{"Write(/docs/**)", "Write", "/work/docs/a.md", false},
	}
	for _, test := range tests {
		rule, err := ParseRule(test.rule, "/work")
		if err != nil {
			t.Fatalf("ParseRule(%q): %v", test.rule, err)
		}
		key := "file_path"
		if test.tool == "Grep" || test.tool == "Find" {
			key = "path"
		}
		call := Call{Tool: test.tool, Input: map[string]any{key: test.path}, Cwd: "/work", Home: "/home/u"}
		if got := rule.Matches(call, true); got != test.want {
			t.Errorf("%s matches %s %s = %v, want %v", test.rule, test.tool, test.path, got, test.want)
		}
	}
}

// TestPathRulesFoldCase covers review finding R3-SEC-1: where the
// filesystem ignores case, a rule must match every spelling the filesystem
// opens, globs included; where it doesn't, case still counts.
func TestPathRulesFoldCase(t *testing.T) {
	tests := []struct {
		rule, path string
		folded     bool
	}{
		{"Read(./.env)", "/work/.ENV", true},
		{"Read(./.env)", "/WORK/.Env", true},
		{"Read(/secrets/**)", "/work/SECRETS/key", true},
		{"Read(*.pem)", "/work/certs/server.PEM", true},
		{"Read(./.env)", "/work/.env.example", false},
	}
	for _, test := range tests {
		rule, err := ParseRule(test.rule, "/work")
		if err != nil {
			t.Fatal(err)
		}
		call := Call{Tool: "Read", Input: map[string]any{"file_path": test.path}, Cwd: "/work", Home: "/home/u"}
		if got := rule.matchPathCase(call, true); got != test.folded {
			t.Errorf("%s, case folded, matches %s = %v, want %v", test.rule, test.path, got, test.folded)
		}
		if test.path != strings.ToLower(test.path) && rule.matchPathCase(call, false) {
			t.Errorf("%s, case sensitive, matches %s", test.rule, test.path)
		}
	}
}

// TestPathRulesMatchWhatTheFilesystemOpens runs R3-SEC-1 end to end where
// the filesystem ignores case, as macOS's default volume does.
func TestPathRulesMatchWhatTheFilesystemOpens(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("SECRET=1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".ENV")); err != nil {
		t.Skip("filesystem is case-sensitive")
	}
	policy := Build([]Source{{
		Path: "home.json", Scope: ScopeHome, Anchor: dir,
		Permissions: json.RawMessage(`{"deny":["Read(./.env)"]}`),
	}}, true)
	got := policy.PreToolUse(context.Background(), Env{Cwd: dir}, "Read", "c", `{"file_path":".ENV"}`)
	if got.Decision != DecisionDeny {
		t.Fatalf("case variant of a denied path is not denied: decision %q", got.Decision)
	}
}

// TestPathRulesFollowSymlinks covers review finding R2-SEC-2: a link to a
// denied file is denied too, including a new file written through a linked
// directory, while an unrelated file stays allowed.
func TestPathRulesFollowSymlinks(t *testing.T) {
	// Not resolved on purpose: on macOS the temp dir is under the /var
	// symlink, so the rule anchor and the target differ only by links.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("SECRET=1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"notes.txt": ".env", "docs": "secrets"} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "plain.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	policy := Build([]Source{{
		Path: "home.json", Scope: ScopeHome, Anchor: dir,
		Permissions: json.RawMessage(`{"deny":["Read(./.env)","Edit(/secrets/**)"]}`),
	}}, true)
	env := Env{Cwd: dir}
	for _, test := range []struct {
		tool, arguments string
		want            Decision
	}{
		{"Read", `{"file_path":".env"}`, DecisionDeny},
		{"Read", `{"file_path":"notes.txt"}`, DecisionDeny},
		{"Write", `{"file_path":"docs/new.txt","content":"x"}`, DecisionDeny},
		{"Read", `{"file_path":"plain.txt"}`, ""},
	} {
		got := policy.PreToolUse(context.Background(), env, test.tool, "c", test.arguments)
		if got.Decision != test.want {
			t.Errorf("%s %s: decision %q, want %q", test.tool, test.arguments, got.Decision, test.want)
		}
	}
}

func TestOtherRules(t *testing.T) {
	fetch := func(url string) Call { return Call{Tool: "WebFetch", Input: map[string]any{"url": url}} }
	agent := func(name string) Call {
		return Call{Tool: "CallSubagent", Input: ClaudeInput("CallSubagent", `{"agent":"`+name+`","task":"x"}`)}
	}
	tests := []struct {
		rule string
		call Call
		want bool
	}{
		{"WebFetch(domain:example.com)", fetch("https://example.com/a"), true},
		{"WebFetch(domain:example.com)", fetch("https://api.example.com/a"), false},
		{"WebFetch(domain:*.example.com)", fetch("https://api.example.com/a"), true},
		{"WebFetch(domain:*.example.com)", fetch("https://example.com/a"), false},
		{"WebFetch(domain:*)", fetch("https://anything.org"), true},
		{"Agent(reviewer)", agent("reviewer"), true},
		{"Task(reviewer)", agent("reviewer"), true},
		{"Agent(reviewer)", agent("planner"), false},
		{"CallSubagent", agent("planner"), true},
		{"Glob", Call{Tool: "Find", Input: map[string]any{"pattern": "*"}}, true},
		{"Bash(timeout:600000)", Call{Tool: "Bash", Input: ClaudeInput("Bash", `{"command":"x","timeout_seconds":600}`)}, true},
		{"mcp__memory__store", Call{Tool: "mcp__memory__store"}, false},
	}
	for _, test := range tests {
		rule, err := ParseRule(test.rule, "/work")
		if err != nil {
			t.Fatalf("ParseRule(%q): %v", test.rule, err)
		}
		if got := rule.Matches(test.call, true); got != test.want {
			t.Errorf("%s matches %v = %v, want %v", test.rule, test.call.Input, got, test.want)
		}
	}
}

func TestParseRuleRejectsMalformed(t *testing.T) {
	for _, raw := range []string{"", "Bash(ls", "(ls)", "Bash ls"} {
		if _, err := ParseRule(raw, ""); err == nil {
			t.Errorf("ParseRule(%q) succeeded, want error", raw)
		}
	}
}

func TestToolInputRoundTrip(t *testing.T) {
	tests := []struct {
		tool      string
		arguments string
		claude    map[string]any
	}{
		{"Bash", `{"command":"ls","timeout_seconds":30}`, map[string]any{"command": "ls", "timeout": int64(30000)}},
		{"Bash", `{"command":"make","background":true}`, map[string]any{"command": "make", "run_in_background": true}},
		{"CallSubagent", `{"agent":"explore","task":"look","background":true}`, map[string]any{"agent": "explore", "subagent_type": "explore", "task": "look", "prompt": "look", "run_in_background": true}},
		// Edit and MultiEdit take Claude's shape already, so they pass through.
		{"Edit", `{"file_path":"a.go","old_string":"x","new_string":"y","replace_all":true}`, map[string]any{"file_path": "a.go", "old_string": "x", "new_string": "y", "replace_all": true}},
		{"MultiEdit", `{"file_path":"a.go","edits":[{"old_string":"x","new_string":"y"},{"old_string":"p","new_string":"q"}]}`, map[string]any{"file_path": "a.go", "edits": []any{map[string]any{"old_string": "x", "new_string": "y"}, map[string]any{"old_string": "p", "new_string": "q"}}}},
		{"Write", `{"file_path":"a","content":"c"}`, map[string]any{"file_path": "a", "content": "c"}},
	}
	for _, test := range tests {
		got := ClaudeInput(test.tool, test.arguments)
		if !reflect.DeepEqual(got, test.claude) {
			t.Errorf("ClaudeInput(%s, %s) = %#v, want %#v", test.tool, test.arguments, got, test.claude)
			continue
		}
		back, err := CaretzArguments(test.tool, roundTripJSON(t, got))
		if err != nil {
			t.Fatalf("CaretzArguments(%s): %v", test.tool, err)
		}
		if !reflect.DeepEqual(roundTripJSON(t, ClaudeInput(test.tool, back)), roundTripJSON(t, test.claude)) {
			t.Errorf("round trip of %s %s gave %s", test.tool, test.arguments, back)
		}
	}
}

func FuzzSplitCommands(f *testing.F) {
	for _, seed := range []string{"ls && rm -rf /", "echo $(a; b) | c", `x "y $(z)" 'w'`, "a\\\nb", "(((", "$($($("} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, command string) {
		parts := splitCommands(command)
		// A deny rule on any part denies the whole command.
		for _, part := range parts {
			rule, err := ParseRule("Bash("+part+")", "")
			// A part ending in :* reads as the legacy prefix form, not as
			// literal text, so it is no test of the splitter.
			if err != nil || part == "" || strings.HasSuffix(part, ":*") {
				continue
			}
			if !rule.Matches(bashCall(command), true) {
				t.Fatalf("deny of part %q did not match command %q (parts %q)", part, command, parts)
			}
		}
	})
}
