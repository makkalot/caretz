package app

import (
	"cmp"
	"context"
	"errors"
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
)

type memoryCommandOptions struct {
	Workspace  string `flag:"workspace" help:"Workspace whose memory to use (defaults to the current directory)" group:"Memory location"`
	ConfigRoot string `flag:"config-root" help:"Use the memory kept in this config root; overrides CARETZ_CONFIG_ROOT" group:"Memory location"`
	Peer       string `flag:"peer" help:"Use this peer bot's memory instead of the project's" group:"Memory location"`
	User       bool   `flag:"user" help:"Only user.md: how you like to work" group:"Files"`
	Project    bool   `flag:"project" help:"Only memory.md: facts about the project" group:"Files"`
}

func newMemoryCLICommand(env cliEnvironment) *clicmd.Command {
	parent := &clicmd.Command{Use: "caretz memory", Short: "Show or edit the notes caretz keeps between sessions"}
	makeAction := func(action, short string) *clicmd.Command {
		return &clicmd.Command{
			Use: "caretz memory " + action, Short: short, Options: &memoryCommandOptions{}, Args: clicmd.NoArgs,
			Run: func(ctx context.Context, result *clicmd.Result) int {
				opts := result.Options.Value.(*memoryCommandOptions)
				return runMemoryCommand(ctx, action, *opts, result.Options.Changed("config-root"), env.stdout, env.stderr)
			},
		}
	}
	parent.AddCommand(
		makeAction("show", "Print the memory files"),
		makeAction("path", "Print where the memory files live"),
		makeAction("edit", "Open a memory file in $VISUAL or $EDITOR"),
	)
	return parent
}

func runMemoryCommand(ctx context.Context, action string, opts memoryCommandOptions, configRootSet bool, stdout, stderr io.Writer) int {
	if opts.User && opts.Project {
		output.Errorf(stderr, "--user and --project cannot be combined")
		return 2
	}
	if action == "edit" && !opts.User && !opts.Project {
		output.Errorf(stderr, "memory edit needs --user or --project")
		return 2
	}
	dir, err := memoryCommandDir(opts, configRootSet)
	if err != nil {
		output.Errorf(stderr, "%v", err)
		return 1
	}
	files := []string{memory.UserFile, memory.ProjectFile}
	if opts.User {
		files = files[:1]
	} else if opts.Project {
		files = files[1:]
	}
	switch action {
	case "path":
		if len(files) == 1 {
			_, _ = fmt.Fprintln(stdout, filepath.Join(dir, files[0]))
		} else {
			_, _ = fmt.Fprintln(stdout, dir)
		}
	case "show":
		for i, name := range files {
			if i > 0 {
				_, _ = fmt.Fprintln(stdout)
			}
			path := filepath.Join(dir, name)
			_, _ = fmt.Fprintf(stdout, "==> %s <==\n", path)
			data, err := os.ReadFile(path)
			switch {
			case errors.Is(err, os.ErrNotExist):
				_, _ = fmt.Fprintln(stdout, "(empty)")
			case err != nil:
				output.Errorf(stderr, "%v", err)
				return 1
			default:
				_, _ = fmt.Fprintln(stdout, strings.TrimRight(string(data), "\n"))
			}
		}
	case "edit":
		if err := editMemoryFile(ctx, filepath.Join(dir, files[0])); err != nil {
			output.Errorf(stderr, "%v", err)
			return 1
		}
	}
	return 0
}

// memoryCommandDir finds the memory set the options select, the same way a
// session started with them would.
func memoryCommandDir(opts memoryCommandOptions, configRootSet bool) (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("get working directory: %w", err)
	}
	if strings.TrimSpace(opts.Workspace) != "" {
		if cwd, err = resolveRootDir(opts.Workspace); err != nil {
			return "", fmt.Errorf("invalid --workspace %q: %w", opts.Workspace, err)
		}
	}
	configRoot, err := resolveConfigRoot(cwd, opts.ConfigRoot, configRootFlagState{ConfigRootSet: configRootSet}, os.Getenv)
	if err != nil {
		return "", err
	}
	homeConfigPath, err := config.HomeConfigPath()
	if err != nil {
		return "", err
	}
	supplied := configRootSet || strings.TrimSpace(os.Getenv("CARETZ_CONFIG_ROOT")) != ""
	scope := memory.Resolve(filepath.Dir(homeConfigPath), configRoot, supplied, cwd)
	if name := strings.TrimSpace(opts.Peer); name != "" {
		return scope.PeerDir(name)
	}
	return scope.Dir, nil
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
