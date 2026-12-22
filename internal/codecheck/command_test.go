package codecheck

import (
	"strings"
	"testing"
)

// The command rule keeps code from starting processes outside the sandbox.
// Tools run commands with the registry's runSandboxed; leaving the sandbox
// needs the user's approval first.

// toolCommands lists functions that tools reach and that take part in running a
// command outside the sandbox. The user must have approved that exact command.
var toolCommands = map[string]string{
	"internal/tools.Registry.canAskSandboxOff":              "only checks that a runner is set",
	"internal/tools.Registry.outsideSandboxRunner":          "picks the runner for an approved command",
	"internal/tools.Registry.runUnsandboxedBash":            "runs the command its caller found approved",
	"internal/tools.Registry.handleBashToolCall":            "checks sandboxOffGranted for the exact command first",
	"internal/tools.Registry.RunApprovedInteractiveCommand": "a shell shortcut the user typed and approved",
}

// commands lists other code that starts processes: a function, or a package
// ending in "/". Programs must be fixed or chosen by the user. One that reads
// the workspace must not run programs that the workspace names, as git does.
var commands = map[string]string{
	"caretz.NewClient":                   "gives the registry its runners",
	"internal/app.buildRuntimeFromFlags": "gives the registry its runners",
	"internal/app.runBangPrompt":         "a shell shortcut the user typed, after asking them",
	"internal/app.runOnTerminal":         "runs an approved command on the user's terminal",
	"internal/app.editMemoryFile":        "the user's editor, from a command they typed",
	"internal/app.gitProjectFiles":       "git ls-files, with the config that runs programs turned off",
	"internal/app.hostGitHubAuthToken":   "gh auth token, with fixed arguments",
	"internal/chatgptauth.systemBrowser": "opens the sign-in page",
	"internal/herdr.runCommand":          "the herdr program",
	"internal/panes.runOutputCommand":    "the terminal multiplexer",
}

func commandRule(toolExceptions, exceptions map[string]string) accessRule {
	return accessRule{
		functions: map[string][]string{
			"os":                             {"StartProcess"},
			"os/exec":                        {"Cmd", "Command", "CommandContext"},
			"syscall":                        {"Exec", "ForkExec", "StartProcess"},
			"golang.org/x/sys/unix":          {"Exec"},
			modulePath + "/internal/sandbox": {"RunApproved", "RunApprovedForeground", "RunUnsandboxed"},
		},
		members:        []string{"RunUnsandboxed", "outsideSandboxRunner", "runUnsandboxedBash", "RunApprovedInteractiveCommand"},
		trusted:        map[string]string{"internal/sandbox": "runs commands in the sandbox"},
		toolExceptions: toolExceptions,
		exceptions:     exceptions,
		file:           "internal/codecheck/command_test.go",
		advice:         "run commands through the sandbox",
	}
}

func TestCommandsRunInTheSandbox(t *testing.T) {
	report(t, commandRule(toolCommands, commands).check(loadRepo(t)))
}

func TestCommandRuleCatchesTools(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"starts a process":      {`exec.Command("x").Run()`, "uses os/exec.Command; tools must run commands through the sandbox"},
		"builds a command":      {`(&exec.Cmd{Path: "x"}).Run()`, "uses os/exec.Cmd"},
		"skips the approval":    {`sandbox.RunApproved()`, "internal/sandbox.RunApproved"},
		"uses the raw runner":   {`r.RunUnsandboxed("x")`, "internal/new.tool.run uses RunUnsandboxed"},
		"passes it to a helper": {`helper(r.RunUnsandboxed)`, "internal/new.tool.run uses RunUnsandboxed"},
		"runs in the sandbox":   {`r.runSandboxed("x")`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := parseRepo(t, map[string]string{
				"internal/sandbox/sandbox.go": "package sandbox\nimport \"os/exec\"\nfunc RunApproved() { exec.Command(\"bash\") }\n",
				"internal/new/new.go": `package new
import (
	"os/exec"
	"github.com/makkalot/caretz/internal/sandbox"
	"github.com/makkalot/caretz/internal/tools"
)
var _ exec.Error
var _ sandbox.Config
type tool struct{ RunUnsandboxed func(string) }
func (r *tool) New() tools.Tool { return tools.Tool{Handler: r.run} }
func (r *tool) runSandboxed(string) {}
func helper(func(string)) {}
func (r *tool) run() { ` + tc.body + ` }
`,
			})
			var got []string
			for _, f := range commandRule(nil, nil).check(r) {
				got = append(got, f.text)
			}
			if tc.want == "" && len(got) != 0 || tc.want != "" && !strings.Contains(strings.Join(got, "\n"), tc.want) {
				t.Errorf("findings %q, want %q", got, tc.want)
			}
		})
	}
}
