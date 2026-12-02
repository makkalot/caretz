package herdr

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/makkalot/caretz/internal/panes"
)

// Spawner opens panes for background processes in the containing Herdr
// session.
type Spawner struct {
	herdr     panes.Runner
	workspace string
}

// SpawnerOptions configures NewSpawnerFromEnvironment.
type SpawnerOptions struct {
	Getenv  func(string) string
	Run     panes.OutputRunner
	Timeout time.Duration
}

// NewSpawnerFromEnvironment returns nil outside a valid Herdr pane.
func NewSpawnerFromEnvironment(opts SpawnerOptions) *Spawner {
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	if strings.TrimSpace(getenv("HERDR_ENV")) != "1" {
		return nil
	}
	bin := strings.TrimSpace(getenv("HERDR_BIN_PATH"))
	if bin == "" || !filepath.IsAbs(bin) || strings.TrimSpace(getenv("HERDR_PANE_ID")) == "" || strings.TrimSpace(getenv("HERDR_SOCKET_PATH")) == "" {
		return nil
	}
	return &Spawner{herdr: panes.NewRunner(bin, opts.Run, opts.Timeout), workspace: strings.TrimSpace(getenv("HERDR_WORKSPACE_ID"))}
}

// SpawnTab opens one background tab labelled tabLabel in cwd and starts each
// command in its own pane, stacked vertically unless layout is columns. It
// returns the pane IDs it started, in order, even when a later step fails.
func (s *Spawner) SpawnTab(ctx context.Context, tabLabel, cwd string, layout panes.Layout, commands []panes.Command) ([]string, error) {
	if s == nil || len(commands) == 0 {
		return nil, nil
	}
	typedCommands, err := panes.TypedCommands(commands)
	if err != nil {
		return nil, fmt.Errorf("create herdr tab: %w", err)
	}
	args := []string{"tab", "create", "--label", tabLabel, "--cwd", cwd, "--no-focus"}
	if s.workspace != "" {
		args = append(args, "--workspace", s.workspace)
	}
	var created struct {
		Result struct {
			RootPane struct {
				PaneID string `json:"pane_id"`
			} `json:"root_pane"`
		} `json:"result"`
	}
	if err := s.call(ctx, args, &created); err != nil {
		return nil, fmt.Errorf("create herdr tab: %w", err)
	}
	pane := created.Result.RootPane.PaneID
	if pane == "" {
		return nil, fmt.Errorf("create herdr tab: response has no root pane")
	}
	direction := "down"
	if layout == panes.LayoutColumns {
		direction = "right"
	}
	var started []string
	for index, command := range commands {
		typed := typedCommands[index]
		if index > 0 {
			var split struct {
				Result struct {
					Pane struct {
						PaneID string `json:"pane_id"`
					} `json:"pane"`
				} `json:"result"`
			}
			if err := s.call(ctx, []string{"pane", "split", pane, "--direction", direction, "--cwd", cwd, "--no-focus"}, &split); err != nil {
				return started, fmt.Errorf("split herdr pane for %s: %w", command.Label, err)
			}
			if split.Result.Pane.PaneID == "" {
				return started, fmt.Errorf("split herdr pane for %s: response has no pane", command.Label)
			}
			pane = split.Result.Pane.PaneID
		}
		if command.Label != "" {
			_ = s.call(ctx, []string{"pane", "rename", pane, command.Label}, nil)
		}
		if err := s.call(ctx, []string{"pane", "run", pane, typed}, nil); err != nil {
			return started, fmt.Errorf("start %s in herdr pane: %w", command.Label, err)
		}
		started = append(started, pane)
	}
	return started, nil
}

func (s *Spawner) call(ctx context.Context, args []string, out any) error {
	data, err := s.herdr.Output(ctx, args...)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}
