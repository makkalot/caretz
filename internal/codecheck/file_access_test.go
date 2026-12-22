package codecheck

import (
	"go/ast"
	"slices"
	"strings"
	"testing"
)

// The file access rule keeps code from opening files directly instead of
// through internal/safefile. Checking a path and then opening it by name is two
// lookups, and a background command can change the path in between.
//
// Code that runs tools is held to more: it is found by following calls from
// every tool handler, and only toolFileAccess can excuse it.

// trustedPackages may open files and aren't followed further.
var trustedPackages = map[string]string{
	"internal/safefile": "implements the safe helpers",
	"internal/sandbox":  "builds the sandbox: sockets, temporary folders and mounts",
}

// toolFileAccess lists functions that tools reach and that open or change files
// directly. The path must not come from the tool's arguments, from repository
// content, or from a sandboxed command.
var toolFileAccess = map[string]string{
	"internal/tools.Registry.RunHookCommand": "private temporary folder for a hook's input",

	"internal/agent.newAgentSessionWithContextManager": "creates the subagent's session folder",
	"internal/agent.pruneOutputFiles":                  "saved results, relative to an open folder handle",
	"internal/agent.toolOutputStore.initialize":        "saved results, relative to an open folder handle",
	"internal/agent.toolOutputStore.openRoot":          "the workspace itself, refusing a link",
	"internal/agent.writeOutputFile":                   "saved results, relative to an open folder handle",
	"lib/eventstore.NewFileMemoryStore":                "the subagent's session log",
	"internal/subagents.LoadFile":                      "a definition found when the session started, chosen by name",
	"internal/subagents.Snapshot":                      "lists the subagent definition folders",

	"internal/peers.RunDir.Live":      "lock file in caretz's peer folder",
	"internal/peers.RunDir.Lock":      "lock file in caretz's peer folder",
	"internal/peers.RunDir.Spool":     "message files caretz names in its peer folder",
	"internal/peers.RunDir.lockPID":   "lock file in caretz's peer folder",
	"internal/peers.ensurePrivateDir": "caretz's peer folder",
}

// fileAccess lists other code that opens or changes files directly: a function,
// or a package ending in "/" whose job is caretz's own files.
var fileAccess = map[string]string{
	"internal/config/":   "config and credentials files at fixed names",
	"internal/explorer/": "session history",
	"internal/peers/":    "peer run folder and message spool",
	"internal/sessions/": "session history",
	"lib/eventstore/":    "session event logs",
	"lib/memory/files/":  "memory files at fixed names",

	"internal/agent.AgentSession.subagentLogEntries":   "session history",
	"internal/agent.readSubagentEndpoints":             "session history",
	"internal/hooks.ClaudeSources":                     "settings files at fixed names",
	"internal/hooks.TrustStore.Trust":                  "hook trust decisions in the config folder",
	"internal/hooks.TrustStore.read":                   "hook trust decisions in the config folder",
	"internal/memory.linkedWorktreeMain":               "git metadata that identifies the project",
	"internal/skills.DiscoverSkillsFromDir":            "skills, which users may link on purpose",
	"internal/skills.LoadAgentInstructions":            "AGENTS.md, which users may link on purpose",
	"internal/subagents.DiscoverFromDir":               "lists a subagent definition folder",
	"internal/slashcmd.atomicGoalFile":                 "goal files in the session folder",
	"internal/slashcmd.goalStore.Sync":                 "goal files in the session folder",
	"internal/slashcmd.goalProofWorktree.remove":       "removes the proof's private temporary folder",
	"internal/slashcmd.newGoalProofWorktree":           "creates the proof's private temporary folder",
	"internal/app.acpFileSender.SendOpenFile":          "copies an already open file into the session folder",
	"internal/app.acpServer.moveLegacyPeerAttachments": "session folder",
	"internal/app.acpServer.prepareACPPrompt":          "attachments in the session folder",
	"internal/app.acpServer.storeACPAttachment":        "attachments in the session folder",
	"internal/app.buildRuntimeFromFlags":               "system prompt file named by the user",
	"internal/app.codingWorktreeGitRoot":               "git metadata that identifies the project",
	"internal/app.copyFile":                            "session history",
	"internal/app.definitionRevision":                  "peer definition file",
	"internal/app.editMemoryFile":                      "memory folder, from a command the user typed",
	"internal/app.ensureAgentsDirs":                    "creates the subagent definition folders",
	"internal/app.loadSessionRuntime":                  "saved session settings",
	"internal/app.preparePeerLaunch":                   "peer workspace folder",
	"internal/app.readSandboxEnvironmentFile":          "environment file named by the user",
	"internal/app.repairSession":                       "session history",
	"internal/app.runAgentCommand":                     "prompt file named on the command line",
	"internal/app.runOnTerminal":                       "the terminal",
	"internal/app.saveSessionRuntime":                  "saved session settings",
	"internal/app.trimSessionTail":                     "session history",
	"internal/app.validateJSONPL":                      "session history",
	"internal/app.walkProjectFiles":                    "names completed while the user types",
	"internal/app.writeACPDebugLogFile":                "debug log",
	"internal/app.writeContextJSONPL":                  "session history",
	"internal/app.writeTrimmedJSONPL":                  "session history",
}

// fileFunctions lists the functions that open, list or change files by name.
var fileFunctions = map[string][]string{
	"os": {
		"Chmod", "Chown", "Chtimes", "CopyFS", "Create", "CreateTemp", "DirFS", "Lchown", "Link", "Mkdir", "MkdirAll", "MkdirTemp",
		"Open", "OpenFile", "OpenInRoot", "OpenRoot", "ReadDir", "ReadFile", "Remove", "RemoveAll", "Rename", "Symlink", "Truncate", "WriteFile",
	},
	"io/ioutil":     {"ReadDir", "ReadFile", "TempDir", "TempFile", "WriteFile"},
	"path/filepath": {"Glob", "Walk", "WalkDir"},
	"syscall":       {"Creat", "Link", "Mkdir", "Open", "Openat", "Rename", "Rmdir", "Symlink", "Truncate", "Unlink"},
	"golang.org/x/sys/unix": {
		"Creat", "Link", "Linkat", "Mkdir", "Mkdirat", "Open", "Openat", "Openat2", "Rename", "Renameat", "Renameat2",
		"Rmdir", "Symlink", "Symlinkat", "Truncate", "Unlink", "Unlinkat",
	},
}

func TestFilesAreOpenedThroughSafefile(t *testing.T) {
	report(t, checkFileAccess(loadRepo(t), toolFileAccess, fileAccess))
}

func checkFileAccess(r *repo, toolAccess, access map[string]string) []finding {
	tools, findings := toolFunctions(r)
	callers := r.reachable(tools, trustedPackages)
	toolNeeded, needed := map[string]bool{}, map[string]bool{}
	for id, uses := range directFileUses(r) {
		pkg := r.decls[id][0].file.pkg
		if trustedPackages[pkg] != "" {
			continue
		}
		caller, isTool := callers[id]
		if isTool {
			if toolAccess[id] != "" {
				toolNeeded[id] = true
				continue
			}
			route := id
			for ; caller != ""; caller = callers[caller] {
				route = caller + " > " + route
			}
			for _, use := range uses {
				use.text += "; tools must open files through internal/safefile (tool code: " + route + ")"
				findings = append(findings, use)
			}
			continue
		}
		if access[id] != "" {
			needed[id] = true
			continue
		}
		if access[pkg+"/"] != "" {
			needed[pkg+"/"] = true
			continue
		}
		for _, use := range uses {
			use.text += "; use internal/safefile, or explain in fileAccess why it's safe"
			findings = append(findings, use)
		}
	}
	findings = append(findings, unneeded(toolAccess, toolNeeded)...)
	return append(findings, unneeded(access, needed)...)
}

func unneeded(exceptions map[string]string, needed map[string]bool) []finding {
	var findings []finding
	for id := range exceptions {
		if !needed[id] {
			findings = append(findings, finding{path: "internal/codecheck/file_access_test.go", text: "exception " + id + " is no longer needed, or is in the wrong list"})
		}
	}
	return findings
}

// directFileUses returns the uses of fileFunctions, called or not, by function.
func directFileUses(r *repo) map[string][]finding {
	found := map[string][]finding{}
	for id, fns := range r.decls {
		for _, fn := range fns {
			ast.Inspect(fn.node, func(node ast.Node) bool {
				if spec, ok := node.(*ast.ImportSpec); ok && spec.Name != nil && spec.Name.Name == "." {
					if target := strings.Trim(spec.Path.Value, "`\""); fileFunctions[target] != nil {
						found[id] = append(found[id], r.finding(fn.file, spec.Pos(), "dot import of %s hides file access", target))
					}
				}
				if target, name, ok := fn.file.imported(node); ok && slices.Contains(fileFunctions[target], name) {
					found[id] = append(found[id], r.finding(fn.file, node.Pos(), "%s uses %s.%s", id, target, name))
				}
				return true
			})
		}
	}
	return found
}

// toolFunctions returns the functions that run tools: everything in
// internal/tools, the handlers given to a tools.Tool with the functions that
// set them, and functions named handle...ToolCall, which the agent loop calls
// itself. It reports tool definitions in packages where it finds none of these.
func toolFunctions(r *repo) ([]string, []finding) {
	var roots []string
	hasHandler := map[string]bool{}
	for id, fns := range r.decls {
		for _, fn := range fns {
			// The enclosing function counts because a handler can be a function
			// literal or a local variable in it.
			addHandler := func(handler ast.Expr) {
				hasHandler[fn.file.pkg] = true
				roots = append(append(roots, id), r.uses(fn.file, handler)...)
			}
			name := id[strings.LastIndexByte(id, '.')+1:]
			if fn.file.pkg == "internal/tools" || strings.HasPrefix(name, "handle") && strings.HasSuffix(name, "ToolCall") {
				hasHandler[fn.file.pkg] = true
				roots = append(roots, id)
			}
			ast.Inspect(fn.node, func(node ast.Node) bool {
				switch node := node.(type) {
				case *ast.CompositeLit:
					for _, literal := range toolLiterals(node) {
						for _, element := range literal.Elts {
							if field, ok := element.(*ast.KeyValueExpr); ok && isIdent(field.Key, "Handler") {
								addHandler(field.Value)
							}
						}
					}
				case *ast.AssignStmt:
					for i, left := range node.Lhs {
						if selector, ok := left.(*ast.SelectorExpr); ok && selector.Sel.Name == "Handler" && len(node.Rhs) == len(node.Lhs) {
							addHandler(node.Rhs[i])
						}
					}
				}
				return true
			})
		}
	}
	var unknown []finding
	for _, file := range r.files {
		ast.Inspect(file.syntax, func(node ast.Node) bool {
			if literal, ok := node.(*ast.CompositeLit); ok && typeName(literal.Type) == "ToolDefinition" && !hasHandler[file.pkg] {
				unknown = append(unknown, r.finding(file, node.Pos(), "tool defined in a package with no handler this check can find; set Handler in a tools.Tool"))
			}
			return true
		})
	}
	return roots, unknown
}

// toolLiterals returns literal when it is a Tool, or its elements when it is a
// list or map of tools that leave out their type.
func toolLiterals(literal *ast.CompositeLit) []*ast.CompositeLit {
	var element ast.Expr
	switch kind := literal.Type.(type) {
	case *ast.ArrayType:
		element = kind.Elt
	case *ast.MapType:
		element = kind.Value
	default:
		if typeName(literal.Type) == "Tool" {
			return []*ast.CompositeLit{literal}
		}
		return nil
	}
	if typeName(element) != "Tool" {
		return nil
	}
	var tools []*ast.CompositeLit
	for _, item := range literal.Elts {
		if field, ok := item.(*ast.KeyValueExpr); ok {
			item = field.Value
		}
		if tool, ok := item.(*ast.CompositeLit); ok && tool.Type == nil {
			tools = append(tools, tool)
		}
	}
	return tools
}

func typeName(expr ast.Expr) string {
	switch expr := expr.(type) {
	case *ast.Ident:
		return expr.Name
	case *ast.SelectorExpr:
		return expr.Sel.Name
	case *ast.StarExpr:
		return typeName(expr.X)
	}
	return ""
}

func isIdent(expr ast.Expr, name string) bool {
	ident, ok := expr.(*ast.Ident)
	return ok && ident.Name == name
}

func TestFileAccessRuleCatchesTools(t *testing.T) {
	const imports = `import (
	"os"
	"github.com/makkalot/caretz/internal/other"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/llm"
)
var _ = os.Args
var _ = other.Name
var _ tools.Tool
var _ llm.ToolCall
`
	const other = `package other
import "os"
const Name = ""
func Load(path string) { os.ReadFile(path) }
func Safe(path string) {}
`
	for name, tc := range map[string]struct{ source, want string }{
		"inline handler": {`func New() tools.Tool { return tools.Tool{Handler: func() { os.ReadFile("x") }} }`,
			"internal/new.New uses os.ReadFile"},
		"handler function": {`func New() tools.Tool { return tools.Tool{Handler: run} }
func run() { os.Open("x") }`, "internal/new.run uses os.Open"},
		"handler method": {`type tool struct{}
func (t *tool) New() tools.Tool { return tools.Tool{Handler: t.run} }
func (t *tool) run() { os.WriteFile("x", nil, 0) }`, "internal/new.tool.run uses os.WriteFile"},
		"list of tools": {`func New() []tools.Tool { return []tools.Tool{{Handler: run}} }
func run() { os.Remove("x") }`, "internal/new.run uses os.Remove"},
		"handler set later": {`func New(tool *tools.Tool) { tool.Handler = run }
func run() { os.Open("x") }`, "internal/new.run uses os.Open"},
		"through a helper": {`func New() tools.Tool { return tools.Tool{Handler: run} }
func run() { helper() }
func helper() { open := os.Open; open("x") }`, "(tool code: internal/new.run > internal/new.helper)"},
		"through another package": {`func New() tools.Tool { return tools.Tool{Handler: run} }
func run() { other.Load("x") }`, "internal/other.Load uses os.ReadFile"},
		"dispatched by name": {`func handleNewToolCall() { os.Open("x") }`, "internal/new.handleNewToolCall uses os.Open"},
		"handler not found":  {`var definition = llm.ToolDefinition{Name: "New"}`, "no handler this check can find"},
		"safe tool": {`func New() tools.Tool { return tools.Tool{Handler: run} }
func run() { other.Safe("x"); os.Getenv("x") }`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := parseRepo(t, map[string]string{"internal/new/new.go": "package new\n" + imports + tc.source, "internal/other/other.go": other})
			// Other code in these packages may open files; tools still may not.
			var got []string
			for _, f := range checkFileAccess(r, nil, map[string]string{"internal/new/": "test", "internal/other/": "test"}) {
				if f.path != "internal/codecheck/file_access_test.go" {
					got = append(got, f.text)
				}
			}
			if tc.want == "" && len(got) != 0 || tc.want != "" && !strings.Contains(strings.Join(got, "\n"), tc.want) {
				t.Errorf("findings %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFileAccessRuleChecksOtherCodeByFunction(t *testing.T) {
	r := parseRepo(t, map[string]string{"internal/app/app.go": `package app
import (
	files "os"
	"path/filepath"
	. "syscall"
)
func Listed() { files.ReadFile("a") }
func Added() { filepath.WalkDir("b", nil) }
func Shadowed() {
	files := struct{ ReadFile func(string) }{}
	files.ReadFile("c")
}
var _ = Getpid
`})
	var got []string
	for _, f := range checkFileAccess(r, map[string]string{"internal/app.Listed": "test"}, map[string]string{"internal/app.Listed": "test", "internal/app.Gone": "test"}) {
		text, _, _ := strings.Cut(f.text, ";")
		got = append(got, text)
	}
	slices.Sort(got)
	want := []string{
		"dot import of syscall hides file access",
		"exception internal/app.Gone is no longer needed, or is in the wrong list",
		"exception internal/app.Listed is no longer needed, or is in the wrong list",
		"internal/app.Added uses path/filepath.WalkDir",
	}
	if !slices.Equal(got, want) {
		t.Errorf("findings %q\nwant     %q", got, want)
	}
}
