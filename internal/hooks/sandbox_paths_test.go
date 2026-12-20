package hooks

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestSandboxPaths(t *testing.T) {
	policy := Build([]Source{{
		Path: "/proj/.claude/settings.json", Scope: ScopeHome, Anchor: "/proj",
		Permissions: json.RawMessage(`{
			"deny": [
				"Read(./secrets/**)",
				"Read(./.env)",
				"Read(//etc/hosts)",
				"Read(~/.aws/*)",
				"Read(/build/)",
				"Read(.env)",
				"Read(./**/*.pem)",
				"Read(./.env*)",
				"Read(//**)",
				"Read(//)",
				"Edit(./go.mod)",
				"Edit(./vendor/**)",
				"Bash(rm *)",
				"WebFetch",
				"Read"
			],
			"ask": ["Read(./notes.md)"]
		}`),
	}}, true)

	hidden, readOnly, unmapped := policy.SandboxPaths("/work", "/home/me")

	wantHidden := []string{"/work/secrets", "/work/.env", "/etc/hosts", "/home/me/.aws", "/proj/build"}
	if !slices.Equal(hidden, wantHidden) {
		t.Errorf("hidden = %q, want %q", hidden, wantHidden)
	}
	wantReadOnly := []string{"/work/go.mod", "/work/vendor"}
	if !slices.Equal(readOnly, wantReadOnly) {
		t.Errorf("readOnly = %q, want %q", readOnly, wantReadOnly)
	}
	wantUnmapped := []string{"Read(.env)", "Read(./**/*.pem)", "Read(./.env*)", "Read(//**)", "Read(//)"}
	if !slices.Equal(unmapped, wantUnmapped) {
		t.Errorf("unmapped = %q, want %q", unmapped, wantUnmapped)
	}
}

func TestSandboxPathsEmpty(t *testing.T) {
	var policy *Policy
	hidden, readOnly, unmapped := policy.SandboxPaths("/work", "/home/me")
	if hidden != nil || readOnly != nil || unmapped != nil {
		t.Fatalf("nil policy gave %q %q %q", hidden, readOnly, unmapped)
	}
}
