package hooks

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Scope says where a settings block came from, which decides its trust.
type Scope string

const (
	// ScopeHome is ~/.config/caretz/config.json.
	ScopeHome Scope = "home"
	// ScopeConfigRoot is an explicit --config-root config.json.
	ScopeConfigRoot Scope = "config-root"
	// ScopeWorkspace is a workspace .caretz/config.json.
	ScopeWorkspace Scope = "workspace"
	// ScopeClaudeUser is ~/.claude/settings.json.
	ScopeClaudeUser Scope = "claude-user"
	// ScopeClaudeProject is <workspace>/.claude/settings.json.
	ScopeClaudeProject Scope = "claude-project"
	// ScopeClaudeLocal is <workspace>/.claude/settings.local.json.
	ScopeClaudeLocal Scope = "claude-local"
)

// InWorkspace reports whether the scope is a file inside the workspace, which
// caretz treats as untrusted: it can narrow what runs, but its hooks and
// allow rules need the user's trust.
func (s Scope) InWorkspace() bool {
	return s == ScopeWorkspace || s == ScopeClaudeProject || s == ScopeClaudeLocal
}

// Source is one settings block with Claude Code's hooks and permissions
// shape, from a caretz profile or a Claude settings file.
type Source struct {
	Path            string
	Scope           Scope
	Profile         string
	Hooks           json.RawMessage
	Permissions     json.RawMessage
	DisableAllHooks *bool
	// Anchor is the directory a rule path such as /src/** is relative to.
	Anchor string
	// IgnoredSandbox is set when a Claude settings file has a sandbox block,
	// which caretz ignores: its own sandbox settings decide.
	IgnoredSandbox bool
	// Settings lists what else a workspace caretz config sets, as
	// "name: value". Trust covers it, but config applies it, not Policy.
	Settings []string
}

func (s Source) label() string {
	if s.Profile != "" {
		return fmt.Sprintf("%s (profiles.%s)", s.Path, s.Profile)
	}
	return s.Path
}

// Event names a hook event.
type Event string

const (
	PreToolUse         Event = "PreToolUse"
	PostToolUse        Event = "PostToolUse"
	PostToolUseFailure Event = "PostToolUseFailure"
	UserPromptSubmit   Event = "UserPromptSubmit"
	Stop               Event = "Stop"
	SubagentStop       Event = "SubagentStop"
	SessionStart       Event = "SessionStart"
	SessionEnd         Event = "SessionEnd"
)

var supportedEvents = map[Event]bool{
	PreToolUse: true, PostToolUse: true, PostToolUseFailure: true,
	UserPromptSubmit: true, Stop: true, SubagentStop: true, SessionStart: true,
	SessionEnd: true,
}

// knownEvents are Claude Code events caretz parses but doesn't fire yet.
var knownEvents = map[string]bool{
	"Setup": true, "UserPromptExpansion": true, "PreSkillShellCommand": true,
	"PermissionRequest": true, "PermissionDenied": true, "PostToolBatch": true,
	"Notification": true, "MessageDisplay": true, "SubagentStart": true,
	"TaskCreated": true, "TaskCompleted": true, "StopFailure": true,
	"Interrupt": true, "TeammateIdle": true, "InstructionsLoaded": true,
	"ConfigChange": true, "CwdChanged": true, "DirectoryAdded": true,
	"FileChanged": true, "WorktreeCreate": true, "WorktreeRemove": true,
	"PreCompact": true, "PostCompact": true, "PreModelSwitch": true,
	"PostModelSwitch": true, "Elicitation": true, "ElicitationResult": true,
}

// Handler is one hook handler as configured.
type Handler struct {
	Type          string   `json:"type"`
	Command       string   `json:"command"`
	Args          []string `json:"args"`
	Timeout       float64  `json:"timeout"`
	If            string   `json:"if"`
	Async         bool     `json:"async"`
	StatusMessage string   `json:"statusMessage"`
	OnFailure     string   `json:"onFailure"`
}

type matcherGroup struct {
	Matcher string    `json:"matcher"`
	Hooks   []Handler `json:"hooks"`
}

// Permissions is Claude Code's permissions block.
type Permissions struct {
	Allow                 []string `json:"allow"`
	Ask                   []string `json:"ask"`
	Deny                  []string `json:"deny"`
	DefaultMode           string   `json:"defaultMode"`
	AdditionalDirectories []string `json:"additionalDirectories"`
}

// boundHandler is a handler with its matcher and where it came from.
type boundHandler struct {
	Handler
	matcher string
	match   func(string) bool
	ifRule  *Rule
	source  string
}

// key identifies identical handlers from different files, which run once.
func (h boundHandler) key() string {
	data, _ := json.Marshal(struct {
		Matcher string
		Handler Handler
	}{h.matcher, h.Handler})
	return string(data)
}

type boundRule struct {
	Rule
	source string
}

// Policy is the merged hooks and permission rules for a session.
type Policy struct {
	hooks map[Event][]boundHandler
	deny  []boundRule
	ask   []boundRule
	allow []boundRule
	// disabledTools are tools a bare deny rule removes from the model.
	disabledTools []string
	planMode      bool
	// Warnings describe settings caretz ignored.
	Warnings []string
	// Version is the caretz version hooks see in their input's caretz
	// field; empty reads as "dev".
	Version string
	// agentHooks are the trusted frontmatter hooks of agent files, by path,
	// as compact JSON (see TrustAgentHooks).
	agentHooks map[string]string
	// hooksDisabled is set by disableAllHooks, which turns agent hooks off
	// too.
	hooksDisabled bool
	// dontAsk is set by defaultMode "dontAsk": a request for approval is
	// denied instead of asked.
	dontAsk bool
}

// TrustHash returns a digest of the parts of workspace sources that need
// trust: hooks, allow rules, additional directories, disableAllHooks, and
// config settings. An empty string means there is nothing to trust. Deny and
// ask rules only narrow, so changing them doesn't need new trust. Paths count
// relative to workspace, so the same settings in another worktree of the
// project hash the same.
func TrustHash(workspace string, sources []Source) string {
	type widening struct {
		Path, Profile         string
		Hooks                 json.RawMessage
		Allow, AdditionalDirs []string
		DisableAllHooks       *bool
		// Left out when empty, so hashes trusted before it existed still match.
		Settings []string `json:",omitempty"`
	}
	var parts []widening
	for _, source := range sources {
		if !source.Scope.InWorkspace() {
			continue
		}
		path := source.Path
		if rel, err := filepath.Rel(workspace, path); err == nil {
			path = rel
		}
		var permissions Permissions
		_ = json.Unmarshal(nonNull(source.Permissions), &permissions)
		part := widening{Path: path, Profile: source.Profile, Allow: permissions.Allow, AdditionalDirs: permissions.AdditionalDirectories, DisableAllHooks: source.DisableAllHooks, Settings: source.Settings}
		if hasContent(source.Hooks) {
			part.Hooks = compactJSON(source.Hooks)
		}
		if part.Hooks == nil && len(part.Allow) == 0 && len(part.AdditionalDirs) == 0 && part.DisableAllHooks == nil && len(part.Settings) == 0 {
			continue
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return ""
	}
	data, _ := json.Marshal(parts)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// DescribeWidenings lists what trusting the workspace sources allows, one
// line each: every hook with the command it runs, every allow rule, and every
// config setting. The user decides on these, so none is summed up.
func DescribeWidenings(sources []Source) []string {
	var lines []string
	for _, source := range sources {
		if !source.Scope.InWorkspace() {
			continue
		}
		add := func(format string, args ...any) {
			lines = append(lines, source.label()+": "+fmt.Sprintf(format, args...))
		}
		for _, setting := range source.Settings {
			add("%s", setting)
		}
		if source.DisableAllHooks != nil && *source.DisableAllHooks {
			add("disableAllHooks")
		}
		var permissions Permissions
		_ = json.Unmarshal(nonNull(source.Permissions), &permissions)
		for _, rule := range permissions.Allow {
			add("allows %s", rule)
		}
		for _, dir := range permissions.AdditionalDirectories {
			add("additional directory %s", dir)
		}
		if !hasContent(source.Hooks) {
			continue
		}
		var events map[string][]matcherGroup
		if err := json.Unmarshal(source.Hooks, &events); err != nil {
			add("hooks that can't be read: %v", err)
			continue
		}
		names := make([]string, 0, len(events))
		for name := range events {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			for _, group := range events[name] {
				for _, handler := range group.Hooks {
					add("%s hook runs %s", name, strings.Join(append([]string{handler.Command}, handler.Args...), " "))
				}
			}
		}
	}
	return lines
}

// Build merges sources in order. Lists append across sources: no source can
// drop another's deny or ask rule. Workspace hooks, allow rules and
// disableAllHooks apply only when workspaceTrusted.
func Build(sources []Source, workspaceTrusted bool) *Policy {
	policy := &Policy{hooks: map[Event][]boundHandler{}}
	seen := map[string]bool{}
	disableAll := false
	skippedUntrusted := map[string]bool{}
	for _, source := range sources {
		if source.IgnoredSandbox {
			policy.Warnings = append(policy.Warnings, fmt.Sprintf("%s: sandbox ignored; caretz's sandbox is set in profiles.*.sandbox", source.label()))
		}
		trusted := workspaceTrusted || !source.Scope.InWorkspace()
		if source.DisableAllHooks != nil && *source.DisableAllHooks {
			if trusted {
				disableAll = true
			} else {
				skippedUntrusted[source.label()+": disableAllHooks"] = true
			}
		}
		policy.addPermissions(source, trusted, skippedUntrusted)
		if !trusted {
			for _, setting := range source.Settings {
				// The name is enough here; a value can be a whole prompt.
				name, _, _ := strings.Cut(setting, ": ")
				skippedUntrusted[source.label()+": "+name] = true
			}
		}
		if !hasContent(source.Hooks) {
			continue
		}
		if !trusted {
			skippedUntrusted[source.label()+": hooks"] = true
			continue
		}
		policy.addHooks(source, seen)
	}
	if disableAll {
		policy.hooks = map[Event][]boundHandler{}
		policy.hooksDisabled = true
	}
	if len(skippedUntrusted) > 0 {
		skipped := make([]string, 0, len(skippedUntrusted))
		for item := range skippedUntrusted {
			skipped = append(skipped, item)
		}
		sort.Strings(skipped)
		policy.Warnings = append(policy.Warnings, fmt.Sprintf("workspace settings are not trusted, ignored: %s; run once with --trust-workspace to trust them", strings.Join(skipped, ", ")))
	}
	return policy
}

func (p *Policy) addPermissions(source Source, trusted bool, skipped map[string]bool) {
	if !hasContent(source.Permissions) {
		return
	}
	var permissions Permissions
	if err := json.Unmarshal(source.Permissions, &permissions); err != nil {
		p.Warnings = append(p.Warnings, fmt.Sprintf("%s: permissions ignored: %v", source.label(), err))
		return
	}
	add := func(list []string, kind string) []boundRule {
		var rules []boundRule
		for _, raw := range list {
			rule, err := ParseRule(raw, source.Anchor)
			if err != nil {
				p.Warnings = append(p.Warnings, fmt.Sprintf("%s: permissions.%s: %v", source.label(), kind, err))
				continue
			}
			if rule.MCP() {
				p.Warnings = append(p.Warnings, fmt.Sprintf("%s: permissions.%s %q ignored: caretz has no MCP tools", source.label(), kind, raw))
				continue
			}
			if rule.HasSpec {
				switch rule.Tool {
				case "Write", "Glob", "Find", "Grep", "LS", "Ls":
					p.Warnings = append(p.Warnings, fmt.Sprintf("%s: permissions.%s %q never matches; put path rules on Edit(...) or Read(...)", source.label(), kind, raw))
					continue
				}
			}
			rules = append(rules, boundRule{Rule: rule, source: source.label()})
		}
		return rules
	}
	p.deny = append(p.deny, add(permissions.Deny, "deny")...)
	p.ask = append(p.ask, add(permissions.Ask, "ask")...)
	if len(permissions.Allow) > 0 || len(permissions.AdditionalDirectories) > 0 {
		if !trusted {
			skipped[source.label()+": permissions.allow"] = true
		} else {
			// Caretz doesn't prompt for what the sandbox allows, so allow
			// rules have nothing to skip yet; they still parse and count as
			// matches for precedence.
			p.allow = append(p.allow, add(permissions.Allow, "allow")...)
			if len(permissions.AdditionalDirectories) > 0 {
				p.Warnings = append(p.Warnings, fmt.Sprintf("%s: permissions.additionalDirectories ignored; use --read-root or --writable-root", source.label()))
			}
		}
	}
	for _, rule := range p.deny {
		if rule.Bare() && !containsString(p.disabledTools, caretzToolName(rule.Tool)) {
			p.disabledTools = append(p.disabledTools, caretzToolName(rule.Tool))
		}
	}
	switch permissions.DefaultMode {
	case "", "default", "manual", "acceptEdits":
	case "plan":
		p.planMode = true
	case "dontAsk":
		// Stricter, not looser: whatever would ask is denied instead.
		p.dontAsk = true
	default:
		p.Warnings = append(p.Warnings, fmt.Sprintf("%s: permissions.defaultMode %q ignored; settings never relax the caretz sandbox", source.label(), permissions.DefaultMode))
	}
}

func (p *Policy) addHooks(source Source, seen map[string]bool) {
	var events map[string][]matcherGroup
	if err := json.Unmarshal(source.Hooks, &events); err != nil {
		p.Warnings = append(p.Warnings, fmt.Sprintf("%s: hooks ignored: %v", source.label(), err))
		return
	}
	names := make([]string, 0, len(events))
	for name := range events {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		event := Event(name)
		if !supportedEvents[event] {
			if knownEvents[name] {
				p.Warnings = append(p.Warnings, fmt.Sprintf("%s: hooks.%s ignored: caretz doesn't fire this event yet", source.label(), name))
			} else {
				p.Warnings = append(p.Warnings, fmt.Sprintf("%s: hooks.%s ignored: unknown event", source.label(), name))
			}
			continue
		}
		for _, group := range events[name] {
			match, err := compileMatcher(group.Matcher)
			if err != nil {
				p.Warnings = append(p.Warnings, fmt.Sprintf("%s: hooks.%s matcher %q ignored: %v", source.label(), name, group.Matcher, err))
				continue
			}
			for _, handler := range group.Hooks {
				bound := boundHandler{Handler: handler, matcher: group.Matcher, match: match, source: source.label()}
				if handler.Type != "command" {
					p.Warnings = append(p.Warnings, fmt.Sprintf("%s: hooks.%s handler type %q ignored: caretz runs command hooks only", source.label(), name, handler.Type))
					continue
				}
				if strings.TrimSpace(handler.Command) == "" {
					p.Warnings = append(p.Warnings, fmt.Sprintf("%s: hooks.%s handler without command ignored", source.label(), name))
					continue
				}
				if handler.If != "" {
					rule, err := ParseRule(handler.If, source.Anchor)
					if err != nil {
						p.Warnings = append(p.Warnings, fmt.Sprintf("%s: hooks.%s if %q ignored: %v", source.label(), name, handler.If, err))
						continue
					}
					bound.ifRule = &rule
				}
				if seen[name+"\x00"+bound.key()] {
					continue
				}
				seen[name+"\x00"+bound.key()] = true
				p.hooks[event] = append(p.hooks[event], bound)
			}
		}
	}
}

var exactMatcher = regexp.MustCompile(`^[A-Za-z0-9_\-, |]*$`)

// compileMatcher follows Claude Code: empty or * matches everything; only
// letters, digits, _, -, space, comma and | make an exact name or list;
// anything else is an unanchored regular expression.
func compileMatcher(matcher string) (func(string) bool, error) {
	trimmed := strings.TrimSpace(matcher)
	if trimmed == "" || trimmed == "*" {
		return func(string) bool { return true }, nil
	}
	if exactMatcher.MatchString(trimmed) {
		names := map[string]bool{}
		for _, name := range strings.FieldsFunc(trimmed, func(r rune) bool { return r == '|' || r == ',' }) {
			names[strings.TrimSpace(name)] = true
		}
		return func(value string) bool { return names[value] }, nil
	}
	re, err := regexp.Compile(trimmed)
	if err != nil {
		return nil, err
	}
	return re.MatchString, nil
}

// DisabledTools returns the caretz tools bare deny rules remove.
func (p *Policy) DisabledTools() []string {
	if p == nil {
		return nil
	}
	return append([]string(nil), p.disabledTools...)
}

// PlanMode reports whether a settings file asked to start in plan mode.
func (p *Policy) PlanMode() bool { return p != nil && p.planMode }

// DenyRules returns the deny rules as written, without duplicates.
func (p *Policy) DenyRules() []string {
	if p == nil {
		return nil
	}
	var rules []string
	for _, rule := range p.deny {
		if !containsString(rules, rule.Raw) {
			rules = append(rules, rule.Raw)
		}
	}
	return rules
}

// DontAsk reports whether a settings file set defaultMode "dontAsk", so
// approval requests are denied instead of asked.
func (p *Policy) DontAsk() bool { return p != nil && p.dontAsk }

// HasHooks reports whether any hook is configured for event.
func (p *Policy) HasHooks(event Event) bool { return p != nil && len(p.hooks[event]) > 0 }

// Empty reports whether the policy neither runs hooks nor checks rules.
func (p *Policy) Empty() bool {
	if p == nil {
		return true
	}
	for _, handlers := range p.hooks {
		if len(handlers) > 0 {
			return false
		}
	}
	// Trusted agent hooks keep the policy, so the agents' sessions get them;
	// so does dontAsk.
	return len(p.deny) == 0 && len(p.ask) == 0 && len(p.agentHooks) == 0 && !p.dontAsk
}

// Decision is the outcome of permission rules for one call.
type Decision string

const (
	DecisionNone  Decision = ""
	DecisionAllow Decision = "allow"
	DecisionAsk   Decision = "ask"
	DecisionDeny  Decision = "deny"
	DecisionDefer Decision = "defer"
)

// RuleDecision checks call against the rules in Claude Code's order: deny,
// then ask, then allow; the first match decides.
func (p *Policy) RuleDecision(call Call) (Decision, string) {
	if p == nil {
		return DecisionNone, ""
	}
	for _, rule := range p.deny {
		if rule.Matches(call, true) {
			return DecisionDeny, rule.Raw
		}
	}
	for _, rule := range p.ask {
		if rule.Matches(call, true) {
			return DecisionAsk, rule.Raw
		}
	}
	for _, rule := range p.allow {
		if rule.Matches(call, false) {
			return DecisionAllow, rule.Raw
		}
	}
	return DecisionNone, ""
}

func hasContent(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed != "" && trimmed != "null" && trimmed != "{}"
}

func nonNull(raw json.RawMessage) json.RawMessage {
	if !hasContent(raw) {
		return json.RawMessage("{}")
	}
	return raw
}

func compactJSON(raw json.RawMessage) json.RawMessage {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return raw
	}
	data, _ := json.Marshal(value)
	return data
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}
