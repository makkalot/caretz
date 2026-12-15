package app

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/makkalot/caretz/internal/ansi"
	"github.com/makkalot/caretz/internal/config"
	"github.com/makkalot/caretz/internal/output"
	"github.com/makkalot/caretz/lib/llm"
)

const sessionRuntimeFilename = "runtime.json"

type sessionRuntimeState struct {
	ModelRef        string `json:"modelRef,omitempty"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	WorkspaceDir    string `json:"workspaceDir,omitempty"`
	Profile         string `json:"profile,omitempty"`
	// Sandbox holds the sandbox flags typed when the session started. Nil
	// means "unchanged": saveSessionRuntime keeps the grants already saved,
	// so a model switch does not drop them.
	Sandbox *sessionSandboxGrants `json:"sandbox,omitempty"`
	// DenyRules are the permission deny rules the session last ran with, so
	// resuming it with fewer can say which no longer apply.
	DenyRules []string `json:"denyRules,omitempty"`
}

// sessionSandboxGrants records the sandbox flags the user typed, so that
// resuming the session with -s keeps them. Paths are stored absolute.
// --sandbox-env is never stored: NAME=value entries can carry secrets, and
// runtime.json is not private.
type sessionSandboxGrants struct {
	AllowDocker         *bool    `json:"allowDocker,omitempty"`
	AllowLoopback       *bool    `json:"allowLoopback,omitempty"`
	UnrestrictedNetwork *bool    `json:"unrestrictedNetwork,omitempty"`
	AskSandboxOff       *bool    `json:"askSandboxOff,omitempty"`
	SessionExec         *bool    `json:"sessionExec,omitempty"`
	ReadRoots           []string `json:"readRoots,omitempty"`
	WritableRoots       []string `json:"writableRoots,omitempty"`
	NetworkAllow        []string `json:"networkAllow,omitempty"`
	SandboxEnvFiles     []string `json:"sandboxEnvFiles,omitempty"`
}

// sessionSandboxGrantsFromFlags returns the sandbox flags that were typed or
// restored from the session, or nil when there are none.
func sessionSandboxGrantsFromFlags(flags baseFlagValues) (*sessionSandboxGrants, error) {
	var grants sessionSandboxGrants
	set := false
	boolFlag := func(name string, value bool) *bool {
		if !flags.Changed[name] {
			return nil
		}
		set = true
		return &value
	}
	pathsFlag := func(name string, values []string) ([]string, error) {
		if !flags.Changed[name] {
			return nil, nil
		}
		set = true
		paths := make([]string, 0, len(values))
		for _, value := range values {
			path, err := filepath.Abs(value)
			if err != nil {
				return nil, fmt.Errorf("invalid --%s %q: %w", name, value, err)
			}
			paths = append(paths, path)
		}
		return paths, nil
	}
	grants.AllowDocker = boolFlag("allow-docker", flags.AllowDocker)
	grants.AllowLoopback = boolFlag("allow-loopback", flags.AllowLoopback)
	grants.UnrestrictedNetwork = boolFlag("unrestricted-network", flags.UnrestrictedNetwork)
	grants.AskSandboxOff = boolFlag("ask-sandbox-off", flags.AskSandboxOff)
	grants.SessionExec = boolFlag("session-exec", flags.SessionExec)
	var err error
	if grants.ReadRoots, err = pathsFlag("read-root", flags.ReadableRoots); err != nil {
		return nil, err
	}
	if grants.WritableRoots, err = pathsFlag("writable-root", flags.WritableRoots); err != nil {
		return nil, err
	}
	if grants.SandboxEnvFiles, err = pathsFlag("sandbox-env-file", flags.SandboxEnvironmentFile); err != nil {
		return nil, err
	}
	if flags.Changed["network-allow"] {
		set = true
		grants.NetworkAllow = append([]string(nil), flags.NetworkAllowlist...)
	}
	if !set {
		return nil, nil
	}
	return &grants, nil
}

// applySessionSandboxGrants restores saved sandbox flags into flags and
// returns them as command-line arguments, for the restore notice. A flag
// typed on this run wins over the saved value, and a list flag typed again
// replaces the saved list rather than adding to it.
func applySessionSandboxGrants(flags *baseFlagValues, grants *sessionSandboxGrants) []string {
	if grants == nil {
		return nil
	}
	if flags.Changed == nil {
		flags.Changed = map[string]bool{}
	}
	var restored []string
	restoreBool := func(name string, saved *bool) bool {
		if saved == nil || flags.Changed[name] {
			return false
		}
		flags.Changed[name] = true
		restored = append(restored, fmt.Sprintf("--%s=%t", name, *saved))
		return true
	}
	restoreList := func(name string, saved []string) bool {
		if len(saved) == 0 || flags.Changed[name] {
			return false
		}
		flags.Changed[name] = true
		for _, value := range saved {
			restored = append(restored, fmt.Sprintf("--%s=%s", name, value))
		}
		return true
	}
	if restoreBool("allow-docker", grants.AllowDocker) {
		flags.AllowDocker = *grants.AllowDocker
		flags.SandboxFlags.AllowDockerSet = true
	}
	if restoreBool("allow-loopback", grants.AllowLoopback) {
		flags.AllowLoopback = *grants.AllowLoopback
		flags.SandboxFlags.AllowLoopbackSet = true
		flags.SandboxFlags.AllowLoopbackValue = *grants.AllowLoopback
	}
	if restoreBool("unrestricted-network", grants.UnrestrictedNetwork) {
		flags.UnrestrictedNetwork = *grants.UnrestrictedNetwork
		flags.SandboxFlags.UnrestrictedNetworkSet = true
	}
	if restoreBool("ask-sandbox-off", grants.AskSandboxOff) {
		flags.AskSandboxOff = *grants.AskSandboxOff
		flags.SandboxFlags.AskSandboxOffSet = true
		flags.SandboxFlags.AskSandboxOffValue = *grants.AskSandboxOff
	}
	if restoreBool("session-exec", grants.SessionExec) {
		flags.SessionExec = *grants.SessionExec
		flags.SandboxFlags.SessionExecSet = true
		flags.SandboxFlags.SessionExecValue = *grants.SessionExec
	}
	if restoreList("read-root", grants.ReadRoots) {
		flags.ReadableRoots = append(stringListFlag(nil), grants.ReadRoots...)
		flags.SandboxFlags.ReadableRootsSet = true
	}
	if restoreList("writable-root", grants.WritableRoots) {
		flags.WritableRoots = append(stringListFlag(nil), grants.WritableRoots...)
		flags.SandboxFlags.WritableRootsSet = true
	}
	if restoreList("network-allow", grants.NetworkAllow) {
		flags.NetworkAllowlist = append(stringListFlag(nil), grants.NetworkAllow...)
		flags.SandboxFlags.NetworkAllowlistSet = true
	}
	if restoreList("sandbox-env-file", grants.SandboxEnvFiles) {
		flags.SandboxEnvironmentFile = append(stringListFlag(nil), grants.SandboxEnvFiles...)
		flags.SandboxFlags.EnvironmentFilesSet = true
		flags.SandboxFlags.EnvironmentFiles = append([]string(nil), grants.SandboxEnvFiles...)
	}
	return restored
}

// sandboxRestoreNotice tells the user which saved sandbox flags a resumed
// session turned back on, or returns "" when none were restored.
func sandboxRestoreNotice(restored []string) string {
	if len(restored) == 0 {
		return ""
	}
	return "restored sandbox flags from this session: " + strings.Join(restored, " ")
}

// sandboxSkippedNotice tells the user which saved sandbox flags were left
// off, or returns "" when none were.
func sandboxSkippedNotice(skipped []string) string {
	if len(skipped) == 0 {
		return ""
	}
	return "sandbox flags saved with this session were not restored; type them again to use them: " + strings.Join(skipped, " ")
}

// terminalSandboxRestoreConfirm asks on the terminal whether to restore the
// sandbox flags saved with a session. Escape, Ctrl-C and "Skip" keep them off.
func terminalSandboxRestoreConfirm(in io.Reader, out io.Writer) func([]string) (bool, error) {
	return func(saved []string) (bool, error) {
		terminal := ansi.NewTerminal(in, out)
		restore, err := terminal.BeginInput()
		if err != nil {
			return false, err
		}
		defer restore()
		w := terminal.Writer()
		style := output.NewStyle(w)
		_, _ = fmt.Fprintf(w, "\n%s\n", style.Bold(style.Warning("Restore the sandbox flags saved with this session?")))
		for _, flag := range saved {
			_, _ = fmt.Fprintf(w, "  %s\n", flag)
		}
		_, _ = fmt.Fprintf(w, "  %s\n", style.Muted("Only restore flags you typed yourself; a cloned repository can plant saved sessions."))
		choices := []buttonChoice{{label: "Restore", key: 'y', danger: true}, {label: "Skip", key: 'n'}}
		choice, err := readButtonChoice(terminal, choices, 1, time.Time{}, "", nil)
		if err != nil {
			return false, err
		}
		_, _ = fmt.Fprintln(w)
		return choice == 0, nil
	}
}

// droppedDenyRulesWarning names the deny rules a session saved with that the
// rules it resumes with lack, or returns "" when none were dropped. The
// current settings decide; this only says what changed.
func droppedDenyRulesWarning(saved, current []string) string {
	var dropped []string
	for _, rule := range saved {
		if !slices.Contains(current, rule) {
			dropped = append(dropped, rule)
		}
	}
	if len(dropped) == 0 {
		return ""
	}
	return fmt.Sprintf("this session ran with deny rules the current settings don't have, so they no longer apply: %s", strings.Join(dropped, ", "))
}

func sessionRuntimePath(sessionsDir, adapterType, sessionID string) string {
	return filepath.Join(sessionsDir, adapterType, sessionID, sessionRuntimeFilename)
}

func loadSessionRuntime(path string) (sessionRuntimeState, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return sessionRuntimeState{}, false, nil
		}
		return sessionRuntimeState{}, false, fmt.Errorf("read session runtime %s: %w", path, err)
	}
	var state sessionRuntimeState
	if err := json.Unmarshal(data, &state); err != nil {
		return sessionRuntimeState{}, false, fmt.Errorf("parse session runtime %s: %w", path, err)
	}
	state.ModelRef = strings.TrimSpace(state.ModelRef)
	state.Model = strings.TrimSpace(state.Model)
	state.ReasoningEffort = strings.TrimSpace(state.ReasoningEffort)
	state.WorkspaceDir = strings.TrimSpace(state.WorkspaceDir)
	state.Profile = strings.TrimSpace(state.Profile)
	if state.ModelRef == "" && state.Model == "" {
		return sessionRuntimeState{}, false, fmt.Errorf("session runtime %s does not select a model", path)
	}
	return state, true, nil
}

func saveSessionRuntime(path string, state sessionRuntimeState) error {
	state.ModelRef = strings.TrimSpace(state.ModelRef)
	state.Model = strings.TrimSpace(state.Model)
	state.ReasoningEffort = strings.TrimSpace(state.ReasoningEffort)
	state.WorkspaceDir = strings.TrimSpace(state.WorkspaceDir)
	state.Profile = strings.TrimSpace(state.Profile)
	if state.ModelRef == "" && state.Model == "" {
		return fmt.Errorf("session runtime model is required")
	}
	if state.Sandbox == nil {
		previous, found, err := loadSessionRuntime(path)
		if err == nil && found {
			state.Sandbox = previous.Sandbox
		}
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal session runtime: %w", err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return fmt.Errorf("create session runtime directory: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".runtime-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary session runtime: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }() // no-op after successful rename
	if err := tmp.Chmod(0644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set session runtime permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temporary session runtime: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temporary session runtime: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace session runtime %s: %w", path, err)
	}
	return nil
}

func settingsForSessionRuntime(fileConfig config.Config, fallback runtimeSettings, state sessionRuntimeState) (runtimeSettings, error) {
	settings := fallback
	if state.ModelRef != "" {
		resolved, ok, err := fileConfig.ResolveModelRef(state.ModelRef)
		if err != nil {
			return runtimeSettings{}, fmt.Errorf("resolve saved session model %q: %w", state.ModelRef, err)
		}
		if !ok {
			return runtimeSettings{}, fmt.Errorf("saved session model %q is no longer configured", state.ModelRef)
		}
		settings, err = runtimeSettingsForModelSwitch(resolved)
		if err != nil {
			return runtimeSettings{}, fmt.Errorf("restore saved session model %q: %w", state.ModelRef, err)
		}
		settings.ActiveModelRef = state.ModelRef
	} else {
		settings.Model = state.Model
		settings.ActiveModelRef = ""
		settings.Params = nil
		settings.ReasoningReplay = llm.ReasoningReplayOptions{}
	}
	settings.ReasoningEffort = state.ReasoningEffort
	settings.LLMTimeout = fallback.LLMTimeout
	settings.LLMMaxAttempts = fallback.LLMMaxAttempts
	settings.OutputMode = fallback.OutputMode
	settings.Theme = fallback.Theme
	return settings, nil
}

func sessionRuntimeStateFromSettings(settings runtimeSettings, profile string) sessionRuntimeState {
	return sessionRuntimeState{
		ModelRef:        settings.ActiveModelRef,
		Model:           settings.Model,
		ReasoningEffort: settings.ReasoningEffort,
		Profile:         strings.TrimSpace(profile),
	}
}

func applyExplicitSessionRuntimeOverrides(settings *runtimeSettings, selected runtimeSettings, flags baseFlagValues, getenv func(string) string) {
	// The restored provider keeps its own key unless --api-key was typed or a
	// base URL override makes the endpoint ad hoc; OPENAI_API_KEY alone never
	// replaces it.
	baseURLOverride := flags.BaseURL != "" || getenv("OPENAI_API_BASE_URL") != ""
	if flags.APIKey != "" || baseURLOverride {
		settings.APIKey = selected.APIKey
		settings.ExplicitAPIKey = selected.ExplicitAPIKey
	}
	if baseURLOverride {
		settings.clearLocalOnEndpointChange(selected.BaseURL)
		settings.BaseURL = selected.BaseURL
	}
	if flags.ReasoningEffort != "" || getenv("OPENAI_REASONING") != "" {
		settings.ReasoningEffort = selected.ReasoningEffort
	}
	envContextWindow, _ := strconv.Atoi(getenv("CARETZ_CONTEXT_WINDOW"))
	if flags.ContextWindow > 0 || envContextWindow > 0 {
		settings.ContextWindow = selected.ContextWindow
		settings.contextSource = selected.contextSource
	}
	if flags.ReservedTokens > 0 || getenv("CARETZ_RESERVED_TOKENS") != "" {
		settings.ReservedTokens = selected.ReservedTokens
		settings.defaultReserved = selected.defaultReserved
	}
	if flags.KeepRecentTokens > 0 || getenv("CARETZ_KEEP_RECENT_TOKENS") != "" {
		settings.KeepRecentTokens = selected.KeepRecentTokens
		settings.defaultRecent = selected.defaultRecent
	}
	if flags.SummaryTokens > 0 || getenv("CARETZ_SUMMARY_TOKENS") != "" {
		settings.SummaryTokens = selected.SummaryTokens
		settings.defaultSummary = selected.defaultSummary
	}
	settings.deriveContextBudgets()
}
