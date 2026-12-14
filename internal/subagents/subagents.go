package subagents

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/makkalot/caretz/internal/frontmatter"
)

const (
	ModeSubagent = "subagent"
	ModePeer     = "peer"
)

// peerNamePattern is the name a peer bot's file may give it. The name comes
// from a possibly untrusted workspace and becomes a message endpoint, a
// session ID and part of the command typed into a terminal pane, so it holds
// nothing a shell or terminal reads specially.
var peerNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

type Frontmatter struct {
	Description string
	Mode        string
	Model       string
	Reasoning   string
	Temperature *float64
	Permission  map[string]string
	// Plan runs the agent in plan mode: no file edits, read-only Bash.
	Plan bool
	// Workspace confines a peer's writes to this directory; the main
	// workspace stays readable. Peer-only.
	Workspace string
	// AcceptFrom limits which endpoints may message a peer. Peer-only.
	AcceptFrom []string
	// Profile selects the runtime profile a peer runs with. Peer-only.
	Profile string
	// RunTimeout caps each turn a message starts in a peer. Peer-only.
	RunTimeout time.Duration
	// Hooks are Claude Code-style hooks, as one line of JSON, that apply
	// only while this agent runs.
	Hooks json.RawMessage
}

type Definition struct {
	Name         string
	Description  string
	Mode         string
	Model        string
	Reasoning    string
	Temperature  *float64
	Permission   map[string]string
	Plan         bool
	Workspace    string
	AcceptFrom   []string
	Profile      string
	RunTimeout   time.Duration
	Hooks        json.RawMessage
	SystemPrompt string
	Path         string
}

// IsPeer reports whether the definition is a long-lived peer bot rather than
// a fresh-child subagent.
func (d Definition) IsPeer() bool { return d.Mode == ModePeer }

// Subagents returns the definitions that run as fresh child sessions.
func Subagents(defs []Definition) []Definition {
	return filterMode(defs, false)
}

// Peers returns the definitions that run as long-lived peer bots.
func Peers(defs []Definition) []Definition {
	return filterMode(defs, true)
}

func filterMode(defs []Definition, peer bool) []Definition {
	out := make([]Definition, 0, len(defs))
	for _, def := range defs {
		if def.IsPeer() == peer {
			out = append(out, def)
		}
	}
	return out
}

func AgentsDir(cwd string) string {
	return filepath.Join(cwd, ".caretz", "agents")
}

func Discover(cwd string) ([]Definition, error) {
	return DiscoverFromDir(AgentsDir(cwd))
}

// DiscoveryError lists the agent files and directories discovery skipped.
// Discovery still returns every definition that loaded, so one broken file
// does not hide the others.
type DiscoveryError struct {
	Problems []error
}

func (e *DiscoveryError) Error() string {
	messages := make([]string, len(e.Problems))
	for i, problem := range e.Problems {
		messages[i] = problem.Error()
	}
	return strings.Join(messages, "; ")
}

func (e *DiscoveryError) Unwrap() []error { return e.Problems }

func discoveryError(problems []error) error {
	if len(problems) == 0 {
		return nil
	}
	return &DiscoveryError{Problems: problems}
}

// DiscoverFromDirs loads the agents in dirs, later directories overriding
// earlier ones by name. It returns every definition that loaded, and a
// *DiscoveryError naming anything it skipped.
func DiscoverFromDirs(dirs []string) ([]Definition, error) {
	merged := map[string]Definition{}
	var problems []error
	for _, dir := range dirs {
		defs, err := DiscoverFromDir(dir)
		var discoveryErr *DiscoveryError
		if errors.As(err, &discoveryErr) {
			problems = append(problems, discoveryErr.Problems...)
		} else if err != nil {
			problems = append(problems, err)
		}
		for _, def := range defs {
			merged[def.Name] = def
		}
	}

	defs := make([]Definition, 0, len(merged))
	for _, def := range merged {
		defs = append(defs, def)
	}
	sort.Slice(defs, func(i, j int) bool { return defs[i].Name < defs[j].Name })
	return defs, discoveryError(problems)
}

// DiscoverFromDir loads the agents in dir. It returns every definition that
// loaded, and a *DiscoveryError naming the files it skipped.
func DiscoverFromDir(dir string) ([]Definition, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, discoveryError([]error{fmt.Errorf("reading agents directory: %w", err)})
	}

	var defs []Definition
	var problems []error
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".md" {
			continue
		}
		def, err := LoadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			problems = append(problems, err)
			continue
		}
		defs = append(defs, def)
	}
	sort.Slice(defs, func(i, j int) bool { return defs[i].Name < defs[j].Name })
	return defs, discoveryError(problems)
}

func Load(cwd, name string) (Definition, error) {
	return LoadFromDir(AgentsDir(cwd), name)
}

func LoadFromDirs(dirs []string, name string) (Definition, error) {
	if name = strings.TrimSpace(name); name == "" {
		return Definition{}, fmt.Errorf("subagent name must not be empty")
	}
	if strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return Definition{}, fmt.Errorf("invalid subagent name %q", name)
	}
	var firstErr error
	for i := len(dirs) - 1; i >= 0; i-- {
		dir := strings.TrimSpace(dirs[i])
		if dir == "" {
			continue
		}
		def, err := LoadFile(filepath.Join(dir, name+".md"))
		if err == nil {
			return def, nil
		}
		if !os.IsNotExist(err) {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
	}
	if firstErr != nil {
		return Definition{}, firstErr
	}
	return Definition{}, fmt.Errorf("reading subagent %s: %w", name, os.ErrNotExist)
}

// Snapshot maps each subagent name to the file that defines it, with later
// directories overriding earlier ones. Files are parsed when they run, so
// edits to a listed file apply, but a definition added after the snapshot is
// never run.
func Snapshot(dirs []string) map[string]string {
	paths := map[string]string{}
	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || filepath.Ext(entry.Name()) != ".md" {
				continue
			}
			paths[strings.TrimSuffix(entry.Name(), ".md")] = filepath.Join(dir, entry.Name())
		}
	}
	return paths
}

func LoadFromSnapshot(paths map[string]string, name string) (Definition, error) {
	if name = strings.TrimSpace(name); name == "" {
		return Definition{}, fmt.Errorf("subagent name must not be empty")
	}
	path, ok := paths[name]
	if !ok {
		return Definition{}, fmt.Errorf("subagent %q not found; agents added after the session started need a new session: %w", name, os.ErrNotExist)
	}
	return LoadFile(path)
}

func LoadFromDir(dir, name string) (Definition, error) {
	if name = strings.TrimSpace(name); name == "" {
		return Definition{}, fmt.Errorf("subagent name must not be empty")
	}
	if strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return Definition{}, fmt.Errorf("invalid subagent name %q", name)
	}
	return LoadFile(filepath.Join(dir, name+".md"))
}

func LoadFile(path string) (Definition, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Definition{}, fmt.Errorf("reading subagent %s: %w", path, err)
	}
	fm, body, err := Parse(data)
	if err != nil {
		return Definition{}, fmt.Errorf("parsing subagent %s: %w", path, err)
	}
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if fm.Mode == ModePeer && !peerNamePattern.MatchString(name) {
		return Definition{}, fmt.Errorf("peer bot %s: name %q must start with a letter or digit and use only letters, digits, '.', '_' and '-'", path, name)
	}
	absPath, _ := filepath.Abs(path)
	return Definition{
		Name:         name,
		Description:  fm.Description,
		Mode:         fm.Mode,
		Model:        fm.Model,
		Reasoning:    fm.Reasoning,
		Temperature:  fm.Temperature,
		Permission:   fm.Permission,
		Plan:         fm.Plan,
		Workspace:    fm.Workspace,
		AcceptFrom:   fm.AcceptFrom,
		Profile:      fm.Profile,
		RunTimeout:   fm.RunTimeout,
		Hooks:        fm.Hooks,
		SystemPrompt: body,
		Path:         absPath,
	}, nil
}

func Parse(content []byte) (Frontmatter, string, error) {
	parsed, err := frontmatter.Parse(content)
	if err != nil {
		return Frontmatter{}, "", err
	}
	fm := Frontmatter{
		Description: strings.TrimSpace(parsed.Fields["description"]),
		Mode:        strings.TrimSpace(parsed.Fields["mode"]),
		Model:       strings.TrimSpace(parsed.Fields["model"]),
		Reasoning:   strings.TrimSpace(parsed.Fields["reasoning"]),
		Permission:  parsed.Maps["permission"],
		Workspace:   strings.TrimSpace(parsed.Fields["workspace"]),
		AcceptFrom:  splitList(parsed.Fields["accept_from"]),
		Profile:     strings.TrimSpace(parsed.Fields["profile"]),
	}
	if temperature := strings.TrimSpace(parsed.Fields["temperature"]); temperature != "" {
		value, err := strconv.ParseFloat(temperature, 64)
		if err != nil {
			return Frontmatter{}, "", fmt.Errorf("invalid frontmatter temperature: %w", err)
		}
		fm.Temperature = &value
	}
	if plan := strings.TrimSpace(parsed.Fields["plan"]); plan != "" {
		value, err := strconv.ParseBool(plan)
		if err != nil {
			return Frontmatter{}, "", fmt.Errorf("invalid frontmatter plan: must be true or false")
		}
		fm.Plan = value
	}
	if value := strings.TrimSpace(parsed.Fields["run_timeout"]); value != "" {
		timeout, err := time.ParseDuration(value)
		if err != nil || timeout <= 0 {
			return Frontmatter{}, "", fmt.Errorf("frontmatter run_timeout must be a positive duration such as 45m or 2h")
		}
		fm.RunTimeout = timeout
	}
	if value := strings.TrimSpace(parsed.Fields["hooks"]); value != "" {
		var events map[string]json.RawMessage
		if err := json.Unmarshal([]byte(value), &events); err != nil {
			return Frontmatter{}, "", fmt.Errorf("frontmatter hooks must be one line of JSON, such as hooks: {\"Stop\": [...]}: %w", err)
		}
		fm.Hooks = json.RawMessage(value)
	}
	if _, ok := parsed.Maps["hooks"]; ok {
		return Frontmatter{}, "", fmt.Errorf("frontmatter hooks must be one line of JSON, such as hooks: {\"Stop\": [...]}, not nested YAML")
	}
	if fm.Description == "" {
		return Frontmatter{}, "", fmt.Errorf("frontmatter missing required field: description")
	}
	switch fm.Mode {
	case ModeSubagent:
		if fm.Workspace != "" || len(fm.AcceptFrom) > 0 || fm.Profile != "" || fm.RunTimeout != 0 {
			return Frontmatter{}, "", fmt.Errorf("frontmatter workspace, accept_from, profile, and run_timeout require mode: peer")
		}
	case ModePeer:
	default:
		return Frontmatter{}, "", fmt.Errorf("frontmatter mode must be subagent or peer")
	}
	if parsed.Body == "" {
		return Frontmatter{}, "", fmt.Errorf("subagent prompt body must not be empty")
	}
	return fm, parsed.Body, nil
}

// splitList parses a comma-separated scalar such as "root, planner".
func splitList(value string) []string {
	var out []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// DisabledTools lists the tools an agent's permission map turns off.
func DisabledTools(permission map[string]string) map[string]bool {
	disabled := map[string]bool{}
	for key, value := range permission {
		if strings.ToLower(strings.TrimSpace(value)) != "deny" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "edit":
			disabled["Edit"] = true
			disabled["Write"] = true
		case "bash":
			disabled["Bash"] = true
		}
	}
	return disabled
}
