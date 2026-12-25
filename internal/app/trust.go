package app

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/makkalot/caretz/internal/ansi"
	"github.com/makkalot/caretz/internal/config"
	"github.com/makkalot/caretz/internal/hooks"
	"github.com/makkalot/caretz/internal/memory"
	"github.com/makkalot/caretz/internal/output"
	"github.com/makkalot/caretz/internal/subagents"
)

// A project's AGENTS.md, skills, and agents come with its repository: they
// steer the assistant, and a linked skills folder makes its target readable to
// commands. They load only once the user trusts the folder. A sandboxed command
// can plant a link in a trusted project, so each link that leads outside it is
// trusted with its target. The project's config, hooks and allow rules are
// trusted by content on top of that (see decideSettingsTrust).

const projectInstructions = "AGENTS.md"

var projectAgentsDir = filepath.Join(".caretz", "agents")

// projectResources names what in the project at cwd needs trust, each with
// its target when it leads outside the project, so the user sees where.
func projectResources(cwd string) []string {
	links := outsideLinks(cwd, cwd)
	var found []string
	add := func(rel string, used func(path string) bool) {
		if i := slices.IndexFunc(links, func(link projectLink) bool { return link.rel == rel }); i >= 0 {
			found = append(found, links[i].String())
		} else if used(filepath.Join(cwd, rel)) {
			found = append(found, rel)
		}
	}
	add(projectInstructions, func(path string) bool {
		_, err := os.Lstat(path)
		return err == nil
	})
	for _, dir := range projectSkillDirs {
		add(dir, func(path string) bool { return hasEntry(path, "*") })
	}
	add(projectAgentsDir, func(path string) bool { return hasEntry(path, "*.md") })
	return found
}

// projectLink is a project file or folder, relative to the project, that
// really is at target, outside the project.
type projectLink struct {
	rel, target string
}

func (l projectLink) String() string { return fmt.Sprintf("%s (a link to %q)", l.rel, l.target) }

// key is how the trust store records the link.
func (l projectLink) key() string { return l.rel + " -> " + l.target }

func linkKeys(links []projectLink) []string {
	keys := make([]string, 0, len(links))
	for _, link := range links {
		keys = append(keys, link.key())
	}
	return keys
}

// outsideLinks finds what caretz would load from dir that really is outside
// the project at root. It compares final locations, so a chain of links or a
// linked parent folder doesn't hide one. Links within the project's git
// repository, its worktrees included, don't count. A link to nothing is left
// out: it loads nothing.
func outsideLinks(root, dir string) []projectLink {
	realRoot, realDir := root, dir
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		realRoot = resolved
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		realDir = resolved
	}
	var links []projectLink
	for _, rel := range append([]string{projectInstructions, projectAgentsDir}, projectSkillDirs...) {
		target, err := filepath.EvalSymlinks(filepath.Join(realDir, rel))
		if err != nil || pathWithin(target, realDir) || pathWithin(target, realRoot) || trustRoot(target) == trustRoot(realRoot) {
			continue
		}
		links = append(links, projectLink{rel: rel, target: target})
	}
	return links
}

func pathWithin(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

// workspaceTrust is what of a project's own files may load.
type workspaceTrust struct {
	folder bool
	// blocked are links in a trusted project that are new or changed.
	blocked []projectLink
}

// allows reports whether the project's file or folder rel may load.
func (t workspaceTrust) allows(rel string) bool {
	return t.folder && !slices.ContainsFunc(t.blocked, func(link projectLink) bool { return link.rel == rel })
}

// readWorkspaceTrust looks up the trust in the project at root and checks the
// links in dir, which is root or a bot's folder in it.
func readWorkspaceTrust(store hooks.TrustStore, root, dir string) (workspaceTrust, error) {
	folder, err := store.FolderTrusted(root)
	if err != nil || !folder {
		return workspaceTrust{}, err
	}
	trusted, err := store.TrustedLinks(root)
	if err != nil {
		return workspaceTrust{}, err
	}
	blocked := slices.DeleteFunc(outsideLinks(root, dir), func(link projectLink) bool {
		return slices.Contains(trusted, link.key())
	})
	return workspaceTrust{folder: true, blocked: blocked}, nil
}

// warning says what the project at cwd brings that caretz ignores, or returns
// "" when it ignores nothing.
func (t workspaceTrust) warning(cwd string) string {
	what, ignored := "this project is", []string(nil)
	if t.folder {
		what = "new or changed links to files outside this project are"
		for _, link := range t.blocked {
			ignored = append(ignored, link.String())
		}
	} else {
		ignored = projectResources(cwd)
	}
	if len(ignored) == 0 {
		return ""
	}
	return fmt.Sprintf("%s not trusted, ignored: %s; run caretz once with --trust-workspace in %s to trust what is there now", what, strings.Join(ignored, ", "), cwd)
}

func hasEntry(dir, pattern string) bool {
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if ok, _ := filepath.Match(pattern, entry.Name()); ok {
			return true
		}
	}
	return false
}

func trustStore(homeConfigPath string) hooks.TrustStore {
	return hooks.TrustStore{Path: hooks.TrustStorePath(homeConfigPath), Project: trustRoot}
}

// trustRoot is the folder whose trust covers cwd: the main checkout of its git
// repository, so worktrees and subfolders aren't asked about again, or cwd
// itself. A repository that holds the whole home folder, as some keep for
// dotfiles, doesn't count: trusting it would trust every download below it.
func trustRoot(cwd string) string {
	root := memory.ProjectRoot(cwd)
	home, err := os.UserHomeDir()
	if err != nil {
		return root
	}
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	if pathWithin(home, root) {
		return cwd
	}
	return root
}

// trustsWorkspace reports whether the flags trust the workspace on this run.
func (f baseFlagValues) trustsWorkspace() bool {
	return f.TrustWorkspace || f.TrustWorkspaceHooks
}

// resolveWorkspaceTrust decides which of its own instructions, skills, and
// agents the project at cwd may bring. The trust flag trusts what is there now
// and records that; otherwise a warning names what is skipped.
func resolveWorkspaceTrust(homeConfigPath, cwd string, trustFlag bool, stderr io.Writer) (workspaceTrust, error) {
	store := trustStore(homeConfigPath)
	trust, err := readWorkspaceTrust(store, cwd, cwd)
	if err != nil {
		return trust, err
	}
	if trustFlag && (!trust.folder || len(trust.blocked) > 0) {
		if err := store.TrustFolder(cwd, linkKeys(outsideLinks(cwd, cwd))...); err != nil {
			return workspaceTrust{}, err
		}
		return readWorkspaceTrust(store, cwd, cwd)
	}
	if warning := trust.warning(cwd); warning != "" {
		output.Warnf(stderr, "%s", warning)
	}
	return trust, nil
}

// workspaceTrustByFlags is the trust in the workspace the flags select, for
// code that runs before the runtime is built.
func workspaceTrustByFlags(flags *baseFlagValues, cwd string) (workspaceTrust, error) {
	if flags.trustsWorkspace() {
		return workspaceTrust{folder: true}, nil
	}
	homeConfigPath, err := config.HomeConfigPath()
	if err != nil {
		return workspaceTrust{}, err
	}
	return readWorkspaceTrust(trustStore(homeConfigPath), cwd, cwd)
}

// trustQuestion is what the user is asked to trust.
type trustQuestion struct {
	title string
	intro string
	items []string
	note  string
}

// trustConfirm asks the user a trust question; false skips the items.
type trustConfirm func(trustQuestion) (bool, error)

func settingsTrustQuestion(cwd string, settings []string) trustQuestion {
	return trustQuestion{
		title: "Trust this project's settings?",
		intro: cwd + " has new or changed config, hooks or allow rules:",
		items: settings,
		note:  "Hooks run commands on their own, and sandbox settings and profiles can let commands reach more than the project. Caretz asks again when these change.",
	}
}

// askWorkspaceTrust asks about an untrusted project that brings its own files,
// or about new links in a trusted one, and records a yes. It reports whether
// the user declined to trust the project.
func askWorkspaceTrust(flags *baseFlagValues, confirm trustConfirm) (declined bool, err error) {
	cwd, _, err := flagRoots(flags)
	if err != nil {
		return false, err
	}
	trust, err := workspaceTrustByFlags(flags, cwd)
	if err != nil {
		return false, err
	}
	links := trust.blocked
	question := trustQuestion{
		title: "Trust this project's links?",
		intro: cwd + " has new or changed links that lead outside the project:",
		note:  "Commands can read a linked skills folder, and a linked AGENTS.md goes to the model. If you didn't add a link, skip it.",
	}
	for _, link := range links {
		question.items = append(question.items, link.String())
	}
	if !trust.folder {
		links = outsideLinks(cwd, cwd)
		question = trustQuestion{
			title: "Trust this project?",
			intro: cwd + " has its own:",
			items: projectResources(cwd),
			note:  "They steer the assistant, and commands can read linked skills folders. Later changes load without asking, except links that lead outside the project.\n  In a git repository, this covers all its subfolders and worktrees.",
		}
	}
	if len(question.items) == 0 {
		return false, nil
	}
	accepted, err := confirm(question)
	if err != nil {
		return false, err
	}
	if !accepted {
		return !trust.folder, nil
	}
	homeConfigPath, err := config.HomeConfigPath()
	if err != nil {
		return false, err
	}
	return false, trustStore(homeConfigPath).TrustFolder(cwd, linkKeys(links)...)
}

// printable quotes text with control characters. The project picks its file
// names, and they must not redraw the question that asks about them.
func printable(text string) string {
	if strings.ContainsFunc(text, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return strconv.Quote(text)
	}
	return text
}

// terminalTrustConfirm asks on the terminal. Escape, Ctrl-C and "Skip" say no.
func terminalTrustConfirm(in io.Reader, out io.Writer) trustConfirm {
	return func(question trustQuestion) (bool, error) {
		terminal := ansi.NewTerminal(in, out)
		restore, err := terminal.BeginInput()
		if err != nil {
			return false, err
		}
		defer restore()
		w := terminal.Writer()
		style := output.NewStyle(w)
		_, _ = fmt.Fprintf(w, "\n%s\n", style.Bold(style.Warning(question.title)))
		_, _ = fmt.Fprintf(w, "  %s\n", question.intro)
		for _, item := range question.items {
			_, _ = fmt.Fprintf(w, "  - %s\n", printable(item))
		}
		_, _ = fmt.Fprintf(w, "  %s\n", style.Muted(question.note))
		choices := []buttonChoice{{label: "Trust", key: 'y', danger: true}, {label: "Skip", key: 'n'}}
		choice, err := readButtonChoice(terminal, choices, 1, time.Time{}, "", nil)
		if err != nil {
			return false, err
		}
		_, _ = fmt.Fprintln(w)
		return choice == 0, nil
	}
}

// loadableAgentDirs is agentDirsForRuntime for the workspace the flags
// select, for code that runs before the runtime is built.
func loadableAgentDirs(flags *baseFlagValues) ([]string, error) {
	cwd, configRoot, err := flagRoots(flags)
	if err != nil {
		return nil, err
	}
	homeAgentsDir, err := config.HomeAgentsDir()
	if err != nil {
		return nil, err
	}
	trust, err := workspaceTrustByFlags(flags, cwd)
	if err != nil {
		return nil, err
	}
	configRootSupplied := flags.ConfigRootFlags.ConfigRootSet || strings.TrimSpace(os.Getenv("CARETZ_CONFIG_ROOT")) != ""
	return agentDirsForRuntime(homeAgentsDir, cwd, configRoot, configRootSupplied, trust), nil
}

// protectedAgentDirs adds the project's agents directory to the ones that
// load: commands may not write it even while the project is untrusted.
func protectedAgentDirs(cwd string, agentsDirs []string) []string {
	return appendUniqueStrings(append([]string(nil), agentsDirs...), subagents.AgentsDir(cwd))
}
