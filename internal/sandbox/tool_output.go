package sandbox

import "path/filepath"

// ToolOutputDir is writable by the agent and read-only to sandboxed commands.
func ToolOutputDir(workspace string) string {
	return filepath.Join(workspace, ".caretz", "tool-output")
}

// OutputLimitNotice marks command output that reached the sandbox capture cap.
const OutputLimitNotice = "[output truncated - exceeded 1MB limit]"
