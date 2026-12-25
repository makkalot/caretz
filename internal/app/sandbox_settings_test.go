package app

import (
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/makkalot/caretz/internal/tools"
)

// Terminal and editor sessions build their sandbox from the same settings, so
// every sandbox option must come through sandboxConfig. A new sandbox.Config
// field fails here until it does, or is listed as set elsewhere.
func TestSandboxConfigCarriesEverySetting(t *testing.T) {
	var settings sandboxRuntimeSettings
	v := reflect.ValueOf(&settings).Elem()
	for i := range v.NumField() {
		switch field := v.Field(i); field.Kind() {
		case reflect.Bool:
			field.SetBool(true)
		case reflect.Slice:
			field.Set(reflect.ValueOf([]string{v.Type().Field(i).Name}))
		default:
			t.Fatalf("set %s in this test", v.Type().Field(i).Name)
		}
	}
	cfg := reflect.ValueOf(settings.sandboxConfig(t.TempDir()))
	setElsewhere := []string{
		"ReadOnly",      // plan mode, per session
		"ExtraBinaries", // only when rg is installed
	}
	for i := range cfg.NumField() {
		name := cfg.Type().Field(i).Name
		if !slices.Contains(setElsewhere, name) && cfg.Field(i).IsZero() {
			t.Errorf("sandboxConfig leaves %s unset", name)
		}
	}
}

func TestACPSandboxKeepsReadOnlyPaths(t *testing.T) {
	cwd := t.TempDir()
	hooks := filepath.Join(t.TempDir(), "hooks")
	server := &acpServer{rt: &Runtime{
		ToolRegistry:    &tools.Registry{},
		SessionsDir:     filepath.Join(cwd, ".caretz", "sessions"),
		SandboxSettings: sandboxRuntimeSettings{ReadOnlyPaths: []string{hooks}},
	}}
	for _, mode := range []string{acpModeBuild, acpModePlan} {
		registry := server.acpToolRegistryForMode(cwd, mode)
		if !slices.Contains(registry.ReadOnlyPaths, hooks) {
			t.Errorf("%s: the editor session dropped a read-only path: %q", mode, registry.ReadOnlyPaths)
		}
	}
}
