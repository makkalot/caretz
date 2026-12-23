package app

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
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
// commands. They load only once the user trusts the folder. Its hooks and
// allow rules are trusted by content on top of that (see resolveHooks).

// projectResources names what in the project at cwd needs trust, each with
// its target when it is a link, so the user sees where it leads.
func projectResources(cwd string) []string {
	var found []string
	add := func(rel string, used func(path string) bool) {
		path := filepath.Join(cwd, rel)
		if target, err := os.Readlink(path); err == nil {
			found = append(found, fmt.Sprintf("%s (a link to %q)", rel, target))
		} else if used(path) {
			found = append(found, rel)
		}
	}
	add("AGENTS.md", func(path string) bool {
		_, err := os.Lstat(path)
		return err == nil
	})
	for _, dir := range projectSkillDirs {
		add(dir, func(path string) bool { return hasEntry(path, "*") })
	}
	add(filepath.Join(".caretz", "agents"), func(path string) bool { return hasEntry(path, "*.md") })
	return found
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
	if rel, err := filepath.Rel(root, home); err == nil && filepath.IsLocal(rel) {
		return cwd
	}
	return root
}

// trustsWorkspace reports whether the flags trust the workspace on this run.
func (f baseFlagValues) trustsWorkspace() bool {
	return f.TrustWorkspace || f.TrustWorkspaceHooks
}

// resolveWorkspaceTrust reports whether the project at cwd may bring its own
// instructions, skills, and agents. The trust flag trusts it and records that;
// otherwise an untrusted project gets a warning that names what is skipped.
func resolveWorkspaceTrust(homeConfigPath, cwd string, trustFlag bool, stderr io.Writer) (bool, error) {
	store := trustStore(homeConfigPath)
	trusted, err := store.FolderTrusted(cwd)
	if err != nil || trusted {
		return trusted, err
	}
	if trustFlag {
		return true, store.TrustFolder(cwd)
	}
	if warning := untrustedWorkspaceWarning(cwd); warning != "" {
		output.Warnf(stderr, "%s", warning)
	}
	return false, nil
}

// untrustedWorkspaceWarning says what an untrusted project at cwd brings that
// caretz ignores, or returns "" when it brings nothing.
func untrustedWorkspaceWarning(cwd string) string {
	resources := projectResources(cwd)
	if len(resources) == 0 {
		return ""
	}
	return fmt.Sprintf("this project is not trusted, ignored: %s; run caretz once with --trust-workspace in %s to trust it", strings.Join(resources, ", "), cwd)
}

// workspaceTrustedByFlags reports whether the workspace the flags select is
// trusted, for code that runs before the runtime is built.
func workspaceTrustedByFlags(flags *baseFlagValues, cwd string) (bool, error) {
	if flags.trustsWorkspace() {
		return true, nil
	}
	homeConfigPath, err := config.HomeConfigPath()
	if err != nil {
		return false, err
	}
	return trustStore(homeConfigPath).FolderTrusted(cwd)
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

func hooksTrustQuestion(cwd string, settings []string) trustQuestion {
	return trustQuestion{
		title: "Trust this project's hooks and allow rules?",
		intro: cwd + " has new or changed settings:",
		items: settings,
		note:  "Hooks run commands on their own. Caretz asks again when these settings change.",
	}
}

// askWorkspaceTrust asks about an untrusted project that brings its own files
// and records a yes. It reports whether the user declined.
func askWorkspaceTrust(flags *baseFlagValues, confirm trustConfirm) (declined bool, err error) {
	cwd, _, err := flagRoots(flags)
	if err != nil {
		return false, err
	}
	trusted, err := workspaceTrustedByFlags(flags, cwd)
	if err != nil || trusted {
		return false, err
	}
	resources := projectResources(cwd)
	if len(resources) == 0 {
		return false, nil
	}
	accepted, err := confirm(trustQuestion{
		title: "Trust this project?",
		intro: cwd + " has its own:",
		items: resources,
		note:  "They steer the assistant, and commands can read linked skills folders. Later changes load without asking.\n  In a git repository, this covers all its subfolders and worktrees.",
	})
	if err != nil || !accepted {
		return !accepted, err
	}
	homeConfigPath, err := config.HomeConfigPath()
	if err != nil {
		return false, err
	}
	return false, trustStore(homeConfigPath).TrustFolder(cwd)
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
	trusted, err := workspaceTrustedByFlags(flags, cwd)
	if err != nil {
		return nil, err
	}
	configRootSupplied := flags.ConfigRootFlags.ConfigRootSet || strings.TrimSpace(os.Getenv("CARETZ_CONFIG_ROOT")) != ""
	return agentDirsForRuntime(homeAgentsDir, cwd, configRoot, configRootSupplied, trusted), nil
}

// protectedAgentDirs adds the project's agents directory to the ones that
// load: commands may not write it even while the project is untrusted.
func protectedAgentDirs(cwd string, agentsDirs []string) []string {
	return appendUniqueStrings(append([]string(nil), agentsDirs...), subagents.AgentsDir(cwd))
}
