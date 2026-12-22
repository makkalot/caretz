package slashcmd

import (
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/makkalot/caretz/internal/goal"
	"github.com/makkalot/caretz/internal/safefile"
)

// staticGoalScan gives the first planning step the project's build files,
// verification scripts and available runners, so it starts from facts.
func staticGoalScan(workspace string) map[string]any {
	files := map[string]string{}
	for _, name := range []string{"Makefile", "package.json", "pyproject.toml", "pytest.ini", "go.mod"} {
		data, err := safefile.ReadContained(workspace, name)
		if err == nil {
			files[name] = goal.Compact(string(data), 4000)
		}
	}
	var scripts []string
	if dir, err := safefile.In(workspace, "scripts"); err == nil {
		entries, _ := dir.ReadDir()
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), "verify_") {
				scripts = append(scripts, filepath.Join("scripts", entry.Name()))
			}
		}
	}
	var runners []string
	for _, name := range []string{"go", "make", "npm", "pytest", "python", "python3", "rg", "jq"} {
		if _, err := exec.LookPath(name); err == nil {
			runners = append(runners, name)
		}
	}
	return map[string]any{"files": files, "verify_scripts": scripts, "available_binaries": runners}
}
