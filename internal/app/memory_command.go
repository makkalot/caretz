package app

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/makkalot/caretz/internal/clicmd"
	"github.com/makkalot/caretz/internal/config"
	"github.com/makkalot/caretz/internal/memory"
	"github.com/makkalot/caretz/internal/output"
	libmemory "github.com/makkalot/caretz/lib/memory"
)

type memoryCommandOptions struct {
	Workspace  string `flag:"workspace" help:"Workspace whose memory to use (defaults to the current directory)" group:"Memory location"`
	ConfigRoot string `flag:"config-root" help:"Use the memory kept in this config root; overrides CARETZ_CONFIG_ROOT" group:"Memory location"`
	Peer       string `flag:"peer" help:"Use this peer bot's memory instead of the project's" group:"Memory location"`
	Channel    string `flag:"channel" help:"Use this conversation channel's memory instead of the project's, such as telegram-42" group:"Memory location"`
	User       bool   `flag:"user" help:"Only user memory: how you like to work" group:"Files"`
	Project    bool   `flag:"project" help:"Only project memory: facts about the project" group:"Files"`
}

func newMemoryCLICommand(env cliEnvironment) *clicmd.Command {
	parent := &clicmd.Command{Use: "caretz memory", Short: "Show or edit the notes caretz keeps between sessions"}
	makeAction := func(action, short string) *clicmd.Command {
		return &clicmd.Command{
			Use: "caretz memory " + action, Short: short, Options: &memoryCommandOptions{}, Args: clicmd.NoArgs,
			Run: func(ctx context.Context, result *clicmd.Result) int {
				opts := result.Options.Value.(*memoryCommandOptions)
				return runMemoryCommand(ctx, action, *opts, result.Options.Changed("config-root"), env.options.Memory, env.stdout, env.stderr)
			},
		}
	}
	parent.AddCommand(
		makeAction("show", "Print the memory a new session starts with"),
		makeAction("path", "Print where the memory files live"),
		makeAction("edit", "Open a memory file in $VISUAL or $EDITOR"),
	)
	return parent
}

// memoryPart is user or project memory as the command shows it.
type memoryPart struct {
	label, path, text string
}

func runMemoryCommand(ctx context.Context, action string, opts memoryCommandOptions, configRootSet bool, store libmemory.Store, stdout, stderr io.Writer) int {
	if opts.User && opts.Project {
		output.Errorf(stderr, "--user and --project cannot be combined")
		return 2
	}
	peer, channel := strings.TrimSpace(opts.Peer), strings.TrimSpace(opts.Channel)
	if peer != "" && channel != "" {
		output.Errorf(stderr, "--peer and --channel cannot be combined")
		return 2
	}
	if action == "edit" && !opts.User && !opts.Project {
		output.Errorf(stderr, "memory edit needs --user or --project")
		return 2
	}
	workspace, defaultStore, err := memoryCommandLocation(opts, configRootSet)
	if err != nil {
		output.Errorf(stderr, "%v", err)
		return 1
	}
	if store == nil {
		store = defaultStore
	}
	owner := libmemory.Bot(peer)
	if channel != "" {
		owner = libmemory.Channel(channel)
	}
	scope := memory.Scope(workspace, owner)
	files, hasFiles := store.(libmemory.Files)
	if action != "show" && !hasFiles {
		output.Errorf(stderr, "this memory store keeps no files; use caretz memory show")
		return 1
	}

	parts := []memoryPart{{label: "user"}, {label: "project"}}
	if hasFiles {
		parts[0].path, parts[1].path = files.Paths(scope)
		if parts[0].path == "" {
			output.Errorf(stderr, "invalid memory scope %+v", scope)
			return 1
		}
	}
	if opts.User {
		parts = parts[:1]
	} else if opts.Project {
		parts = parts[1:]
	}
	switch action {
	case "path":
		if len(parts) == 1 {
			_, _ = fmt.Fprintln(stdout, parts[0].path)
		} else {
			_, _ = fmt.Fprintln(stdout, filepath.Dir(parts[0].path))
		}
	case "show":
		recall, err := store.Recall(ctx, scope)
		if err != nil {
			output.Errorf(stderr, "%v", err)
			return 1
		}
		for i := range parts {
			parts[i].text = map[string]string{"user": recall.User, "project": recall.Project}[parts[i].label]
		}
		for i, part := range parts {
			if i > 0 {
				_, _ = fmt.Fprintln(stdout)
			}
			_, _ = fmt.Fprintf(stdout, "==> %s <==\n", cmp.Or(part.path, part.label+" memory"))
			_, _ = fmt.Fprintln(stdout, cmp.Or(strings.TrimSpace(part.text), "(empty)"))
		}
	case "edit":
		if err := editMemoryFile(ctx, parts[0].path); err != nil {
			output.Errorf(stderr, "%v", err)
			return 1
		}
	}
	return 0
}

// memoryCommandLocation finds the workspace and default store the options
// select, the same way a session started with them would.
func memoryCommandLocation(opts memoryCommandOptions, configRootSet bool) (string, libmemory.Store, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", nil, fmt.Errorf("get working directory: %w", err)
	}
	if strings.TrimSpace(opts.Workspace) != "" {
		if cwd, err = resolveRootDir(opts.Workspace); err != nil {
			return "", nil, fmt.Errorf("invalid --workspace %q: %w", opts.Workspace, err)
		}
	}
	configRoot, err := resolveConfigRoot(cwd, opts.ConfigRoot, configRootFlagState{ConfigRootSet: configRootSet}, os.Getenv)
	if err != nil {
		return "", nil, err
	}
	homeConfigPath, err := config.HomeConfigPath()
	if err != nil {
		return "", nil, err
	}
	supplied := configRootSet || strings.TrimSpace(os.Getenv("CARETZ_CONFIG_ROOT")) != ""
	return cwd, defaultMemoryStore(homeConfigPath, configRoot, supplied), nil
}

// editMemoryFile opens path in the user's editor, creating its folder first
// so the editor can save a new file.
func editMemoryFile(ctx context.Context, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create memory folder: %w", err)
	}
	editor := strings.Fields(cmp.Or(os.Getenv("VISUAL"), os.Getenv("EDITOR")))
	if len(editor) == 0 {
		editor = []string{"vi"}
	}
	cmd := exec.CommandContext(ctx, editor[0], append(editor[1:], path)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("editor %s: %w", editor[0], err)
	}
	return nil
}
