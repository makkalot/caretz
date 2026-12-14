package hooks

import (
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Rule is one Claude Code permission rule: Tool or Tool(specifier).
type Rule struct {
	Raw     string
	Tool    string
	Spec    string
	HasSpec bool
	// anchor is the directory a rule path starting with a single / is
	// relative to: the project for project settings, ~/.claude for Claude
	// user settings.
	anchor string
}

// Call is a tool call as rules and hooks see it.
type Call struct {
	// Tool is the caretz tool name.
	Tool string
	// Input is the call's input in Claude's shape (see ClaudeInput).
	Input map[string]any
	// Cwd resolves relative paths in the input and in rules.
	Cwd  string
	Home string
}

// ParseRule parses a permission rule. anchor is the directory a rule path
// such as /src/** is relative to.
func ParseRule(raw, anchor string) (Rule, error) {
	raw = strings.TrimSpace(raw)
	rule := Rule{Raw: raw, anchor: anchor}
	open := strings.IndexByte(raw, '(')
	if open < 0 {
		if raw == "" || strings.ContainsAny(raw, ") ") {
			return Rule{}, fmt.Errorf("invalid permission rule %q", raw)
		}
		rule.Tool = raw
		return rule, nil
	}
	if !strings.HasSuffix(raw, ")") || open == 0 {
		return Rule{}, fmt.Errorf("invalid permission rule %q: want Tool or Tool(specifier)", raw)
	}
	rule.Tool = raw[:open]
	rule.Spec = raw[open+1 : len(raw)-1]
	rule.HasSpec = true
	if rule.Spec == "" || rule.Spec == "*" {
		// Tool() and Tool(*) match every use, like a bare name.
		rule.Spec, rule.HasSpec = "", false
	}
	return rule, nil
}

// MCP reports whether the rule names an MCP tool, which caretz doesn't have.
func (r Rule) MCP() bool { return strings.HasPrefix(r.Tool, "mcp__") }

// Bare reports whether the rule names a whole tool.
func (r Rule) Bare() bool { return !r.HasSpec }

// readFamily and editFamily are the tools a Read(...) or Edit(...) rule also
// covers, as in Claude Code: a Read deny blocks Grep and Glob too, and an
// Edit rule covers Write.
var (
	readFamily = map[string]bool{"Read": true, "Grep": true, "Find": true, "Ls": true}
	editFamily = map[string]bool{"Edit": true, "MultiEdit": true, "Write": true}
)

// AppliesTo reports whether the rule names the caretz tool, by its caretz or
// Claude name, or covers it through the Read/Edit families.
func (r Rule) AppliesTo(caretzTool string) bool {
	if r.MCP() {
		return false
	}
	for _, name := range toolNames(caretzTool) {
		if name == r.Tool {
			return true
		}
	}
	if !r.HasSpec {
		return false
	}
	switch r.Tool {
	case "Read":
		return readFamily[caretzTool]
	case "Edit":
		return editFamily[caretzTool]
	}
	return false
}

// Matches reports whether the rule matches call. For Bash, anyPart reports a
// match when one of the command's parts matches (deny and ask rules);
// otherwise every part must match (allow rules).
func (r Rule) Matches(call Call, anyPart bool) bool {
	if !r.AppliesTo(call.Tool) {
		return false
	}
	if !r.HasSpec {
		return true
	}
	if param, value, ok := r.paramSpec(call); ok {
		return fmt.Sprint(call.Input[param]) == value
	}
	switch caretzToolName(r.Tool) {
	case "Bash":
		command, _ := call.Input["command"].(string)
		return matchBash(r.Spec, command, anyPart)
	case "Read", "Edit":
		return r.matchPath(call)
	case "WebFetch":
		target, _ := call.Input["url"].(string)
		return matchDomain(r.Spec, target)
	case "CallSubagent":
		agent, _ := call.Input["subagent_type"].(string)
		return agent == r.Spec
	}
	return false
}

// paramSpec recognizes Tool(param:value), which matches one input field.
// It can't name the fields Claude reserves for the main specifier.
func (r Rule) paramSpec(call Call) (string, string, bool) {
	param, value, ok := strings.Cut(r.Spec, ":")
	if !ok || strings.HasSuffix(r.Spec, ":*") || param == "domain" {
		return "", "", false
	}
	switch param {
	case "command", "file_path", "url", "path":
		return "", "", false
	}
	if _, present := call.Input[param]; !present {
		return "", "", false
	}
	return param, value, true
}

// matchBash matches a Bash rule specifier against a command line.
func matchBash(spec, command string, anyPart bool) bool {
	pattern := bashPattern(spec)
	parts := splitCommands(command)
	if len(parts) == 0 {
		return false
	}
	for _, part := range parts {
		matched := pattern.MatchString(part)
		if anyPart && matched {
			return true
		}
		if !anyPart && !matched {
			return false
		}
	}
	return !anyPart
}

// bashPattern compiles a Bash specifier: * matches anything, ls:* is the
// legacy form of ls *, and a trailing " *" also matches the bare command.
func bashPattern(spec string) *regexp.Regexp {
	if strings.HasSuffix(spec, ":*") {
		spec = strings.TrimSuffix(spec, ":*") + " *"
	}
	var b strings.Builder
	b.WriteString("^")
	if strings.HasSuffix(spec, " *") {
		writeGlob(&b, strings.TrimSuffix(spec, " *"))
		b.WriteString("(?:\\s.*)?$")
		return regexp.MustCompile(b.String())
	}
	writeGlob(&b, spec)
	b.WriteString("$")
	return regexp.MustCompile("(?s)" + b.String())
}

func writeGlob(b *strings.Builder, text string) {
	for i, part := range strings.Split(text, "*") {
		if i > 0 {
			b.WriteString(".*")
		}
		b.WriteString(regexp.QuoteMeta(part))
	}
}

// matchDomain matches WebFetch(domain:host) and WebFetch(domain:*.host).
func matchDomain(spec, target string) bool {
	host, ok := strings.CutPrefix(spec, "domain:")
	if !ok {
		return false
	}
	parsed, err := url.Parse(target)
	if err != nil || parsed.Hostname() == "" {
		return false
	}
	got := strings.ToLower(parsed.Hostname())
	host = strings.ToLower(host)
	switch {
	case host == "*":
		return true
	case strings.HasPrefix(host, "*."):
		return strings.HasSuffix(got, host[1:])
	default:
		return got == host
	}
}

// matchPath matches a Read/Edit rule's gitignore-style path pattern against
// the path the call touches, as written and with symlinks resolved, so a
// link to a denied file is denied too. The resolved target is matched
// against the pattern with its literal directories resolved the same way,
// since an anchor such as macOS's /var or /etc is itself a symlink.
func (r Rule) matchPath(call Call) bool {
	return r.matchPathCase(call, pathsFoldCase)
}

// pathsFoldCase reports whether paths are matched without regard to case:
// on macOS and Windows, whose default filesystems ignore case, .ENV opens
// .env, so a rule for .env must match it. On a case-sensitive volume there
// this matches more than the filesystem does, which only makes a deny or
// ask rule stricter.
const pathsFoldCase = runtime.GOOS == "darwin" || runtime.GOOS == "windows"

func (r Rule) matchPathCase(call Call, foldCase bool) bool {
	target := callPath(call)
	if target == "" {
		return false
	}
	pattern := r.pathPattern(call)
	if globMatchAny(pattern, filepath.ToSlash(target), foldCase) {
		return true
	}
	resolved := resolvePath(target)
	if resolved == target {
		return false
	}
	return globMatchAny(resolvePattern(pattern), filepath.ToSlash(resolved), foldCase)
}

// pathPattern returns the rule's pattern as an absolute, slash-separated
// glob for call.
func (r Rule) pathPattern(call Call) string {
	pattern := r.Spec
	switch {
	case strings.HasPrefix(pattern, "//"):
		pattern = pattern[1:]
	case strings.HasPrefix(pattern, "~/"):
		pattern = filepath.Join(call.Home, pattern[2:])
	case strings.HasPrefix(pattern, "/"):
		base := r.anchor
		if base == "" {
			base = call.Cwd
		}
		pattern = filepath.Join(base, pattern[1:])
	case strings.HasPrefix(pattern, "./"):
		pattern = filepath.Join(call.Cwd, pattern[2:])
	case !strings.Contains(strings.TrimSuffix(pattern, "/"), "/"):
		// A bare name matches at any depth, as in .gitignore.
		return "**/" + strings.TrimSuffix(pattern, "/")
	default:
		pattern = filepath.Join(call.Cwd, pattern)
	}
	return filepath.ToSlash(pattern)
}

// resolvePath resolves symlinks in path. For a path that doesn't exist yet,
// such as a file about to be written, it resolves the deepest existing
// directory and keeps the rest as written.
func resolvePath(path string) string {
	var rest []string
	current := path
	for {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			return filepath.Join(append([]string{resolved}, rest...)...)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return path
		}
		rest = append([]string{filepath.Base(current)}, rest...)
		current = parent
	}
}

// resolvePattern resolves symlinks in the literal directories at the start
// of an absolute glob pattern, up to the first segment with a wildcard.
func resolvePattern(pattern string) string {
	if !strings.HasPrefix(pattern, "/") {
		return pattern
	}
	segments := strings.Split(pattern, "/")
	literal := 1
	for literal < len(segments) && !strings.ContainsAny(segments[literal], "*?[") {
		literal++
	}
	// Resolve the directories only; the last literal segment may be the
	// file the rule names, which a link could replace.
	if literal == len(segments) {
		literal--
	}
	prefix := strings.Join(segments[:literal], "/")
	if prefix == "" {
		return pattern
	}
	resolved := filepath.ToSlash(resolvePath(filepath.FromSlash(prefix)))
	return strings.Join(append([]string{resolved}, segments[literal:]...), "/")
}

// callPath returns the absolute path a file tool call touches.
func callPath(call Call) string {
	path, _ := call.Input["file_path"].(string)
	if path == "" {
		path, _ = call.Input["path"].(string)
	}
	if path == "" {
		if !readFamily[call.Tool] || call.Tool == "Read" {
			return ""
		}
		path = call.Cwd
	}
	if strings.HasPrefix(path, "~/") {
		path = filepath.Join(call.Home, path[2:])
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(call.Cwd, path)
	}
	return filepath.Clean(path)
}

// globMatchAny reports whether pattern matches target or one of its parent
// directories, since a rule for a directory covers what is inside it.
func globMatchAny(pattern, target string, foldCase bool) bool {
	re := globRegexp(pattern, foldCase)
	for current := target; ; {
		if re.MatchString(current) {
			return true
		}
		parent := filepath.ToSlash(filepath.Dir(current))
		if parent == current || parent == "." || parent == "/" {
			return false
		}
		current = parent
	}
}

// globRegexp compiles a path glob: ** spans directories, * and ? stay within
// one path segment.
func globRegexp(pattern string, foldCase bool) *regexp.Regexp {
	var b strings.Builder
	if foldCase {
		b.WriteString("(?i)")
	}
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case c == '*' && i+1 < len(pattern) && pattern[i+1] == '*':
			i++
			if i+1 < len(pattern) && pattern[i+1] == '/' {
				i++
				b.WriteString("(?:.*/)?")
			} else {
				b.WriteString(".*")
			}
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.MustCompile(b.String())
}
