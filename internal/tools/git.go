package tools

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/makkalot/caretz/internal/sandbox"
	"github.com/makkalot/caretz/lib/llm"
)

const (
	GitToolName = "Git"

	gitDefaultLog = 20
	gitMaxLog     = 100
	gitBlameLines = 100
	gitHistoryEnv = "GIT_OPTIONAL_LOCKS=0 GIT_NO_LAZY_FETCH=1 "
)

// gitRevisionPattern allows branches, tags, commit IDs and suffixes such as
// HEAD~2 or main@{upstream}. It has no leading dash, which git would read as
// an option, and no colon, which would name a file and skip the path checks.
var gitRevisionPattern = regexp.MustCompile(`^[A-Za-z0-9_@][A-Za-z0-9_./@{}~^+-]*$`)

var gitCommitPattern = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// IsCommitID reports whether s is a full SHA-1 or SHA-256 commit ID, the form
// git rev-parse prints.
func IsCommitID(s string) bool { return gitCommitPattern.MatchString(s) }

// gitDiffFlags keep git from running programs the repository configures.
var gitDiffFlags = []string{"--no-ext-diff", "--no-textconv"}

type gitToolArguments struct {
	Action    string `json:"action"`
	Path      string `json:"path"`
	Revision  string `json:"revision"`
	From      string `json:"from"`
	To        string `json:"to"`
	Search    string `json:"search"`
	Message   string `json:"message"`
	Limit     int    `json:"limit"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

// GitTool reads the history of r's workspace without a shell. The model
// picks an action and its parameters, never git options, and the command
// runs in a read-only sandbox. Files hidden from r stay hidden in commits.
// It is not a built-in: a session adds it with WithTool.
func (r *Registry) GitTool() Tool {
	text := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	number := func(description string) map[string]any {
		return map[string]any{"type": "integer", "description": description}
	}
	return Tool{Definition: llm.ToolDefinition{
		Name: GitToolName,
		Description: "Read the workspace's git history. Actions: " +
			"log (commits, newest first; narrow with path, from, to, search or message), " +
			"show (one commit's message and diff; needs revision), " +
			"file (a file's content at a revision; needs revision and path), " +
			"diff (from, default HEAD, to a revision, default the uncommitted files), " +
			"blame (who last changed each line; needs path), " +
			"status (uncommitted and untracked files).",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":     map[string]any{"type": "string", "enum": []string{"log", "show", "file", "diff", "blame", "status"}},
				"path":       text("File or directory, relative to the workspace."),
				"revision":   text("Commit, branch or tag, such as HEAD~2. For show, file and blame."),
				"from":       text("Start of the range, exclusive for log. For log and diff."),
				"to":         text("End of the range. For log and diff."),
				"search":     text("log: only commits that add or remove this exact text."),
				"message":    text("log: only commits whose message contains this text."),
				"limit":      number(fmt.Sprintf("log: number of commits, default %d, at most %d.", gitDefaultLog, gitMaxLog)),
				"start_line": number("blame: first line."),
				"end_line":   number("blame: last line."),
			},
			"required":             []string{"action"},
			"additionalProperties": false,
		},
	}, Handler: r.handleGitToolCall}
}

func (r *Registry) handleGitToolCall(ctx context.Context, call llm.ToolCall) (string, error) {
	var args gitToolArguments
	if err := parseToolArgs(call, &args); err != nil {
		return "", fmt.Errorf("unmarshaling arguments: %w", err)
	}
	cwd, err := r.workspaceDir()
	if err != nil {
		return "", err
	}
	hidden, err := r.gitHiddenPaths(cwd)
	if err != nil {
		return "", err
	}
	path, err := r.gitPath(cwd, args.Path, hidden)
	if err != nil {
		return "", err
	}
	// "." keeps the output inside a workspace that is part of a larger
	// repository.
	files := []string{"--", "."}
	if path != "" {
		files[1] = ":(literal)" + path
	}
	for _, name := range hidden {
		files = append(files, ":(exclude,icase,literal)"+name)
	}
	git := gitReader{registry: r.WithReadOnlyWorkspace()}

	var command []string
	switch args.Action {
	case "log":
		command, err = git.logCommand(ctx, args)
	case "show":
		var commit string
		if commit, err = git.commit(ctx, "revision", args.Revision); err == nil {
			command = append([]string{"show", "--stat", "--patch", "--date=short", "--format=commit %H%nAuthor: %an%nDate: %ad%n%n%B"}, gitDiffFlags...)
			command = append(command, commit)
		}
	case "file":
		if path == "" {
			return "", fmt.Errorf("file needs a path")
		}
		var commit string
		if commit, err = git.commit(ctx, "revision", args.Revision); err == nil {
			command, files = []string{"cat-file", "blob", commit + ":./" + path}, nil
		}
	case "diff":
		command, err = git.diffCommand(ctx, args)
	case "blame":
		if path == "" {
			return "", fmt.Errorf("blame needs a path")
		}
		command, err = git.blameCommand(ctx, args)
		files = []string{"--", path}
	case "status":
		command = []string{"status", "--short", "--branch"}
	default:
		return "", fmt.Errorf("action must be log, show, file, diff, blame or status")
	}
	if err != nil {
		return "", err
	}
	output, err := git.run(ctx, append(command, files...)...)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(output) == "" {
		return "(no output: nothing matches)", nil
	}
	return output, nil
}

// gitReader runs git commands the harness built.
type gitReader struct{ registry *Registry }

func (g gitReader) run(ctx context.Context, args ...string) (string, error) {
	command := gitHistoryEnv + "git --no-pager -c core.hooksPath=/dev/null -c core.fsmonitor=false -c core.quotePath=false -c color.ui=false -c log.showSignature=false"
	for _, arg := range args {
		command += " '" + strings.ReplaceAll(arg, "'", `'"'"'`) + "'"
	}
	cwd, err := g.registry.workspaceDir()
	if err != nil {
		return "", err
	}
	stdout, stderr, runErr := g.registry.runSandboxed(ctx, cwd, command, sandbox.RunOptions{
		TimeoutSeconds: sandbox.DefaultTimeoutSeconds, Env: ActorMetadataEnv(ctx),
	})
	result, err := g.registry.classifyFullCommandResult(ctx, cwd, command, stdout, stderr, runErr, "run git command")
	if err != nil {
		return "", err
	}
	if result.TimedOut {
		return "", fmt.Errorf("git %s timed out; narrow it with path or a range", args[0])
	}
	if result.ExitCode != 0 {
		return "", fmt.Errorf("git %s failed: %s", args[0], strings.TrimSpace(result.Stderr+"\n"+result.Stdout))
	}
	return result.Stdout, nil
}

// commit resolves a revision to a commit ID. A blob or tree ID is refused:
// showing one directly would skip the path checks.
func (g gitReader) commit(ctx context.Context, field, revision string) (string, error) {
	revision = strings.TrimSpace(revision)
	if revision == "" {
		return "", fmt.Errorf("%s is required", field)
	}
	if !gitRevisionPattern.MatchString(revision) || strings.Contains(revision, "..") {
		return "", fmt.Errorf("%s %q must name one commit, branch or tag; use from and to for a range, and path for a file", field, revision)
	}
	output, err := g.run(ctx, "rev-parse", "--verify", revision+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("%s %q is not a commit here: %w", field, revision, err)
	}
	commit := strings.TrimSpace(output)
	if !IsCommitID(commit) {
		return "", fmt.Errorf("%s %q did not resolve to a commit", field, revision)
	}
	return commit, nil
}

func (g gitReader) logCommand(ctx context.Context, args gitToolArguments) ([]string, error) {
	limit := args.Limit
	if limit <= 0 {
		limit = gitDefaultLog
	}
	command := append([]string{"log", fmt.Sprintf("--max-count=%d", min(limit, gitMaxLog)), "--date=short", "--format=%h %ad %an: %s"}, gitDiffFlags...)
	if args.Search != "" {
		command = append(command, "-S"+args.Search)
	}
	if args.Message != "" {
		command = append(command, "--fixed-strings", "--regexp-ignore-case", "--grep="+args.Message)
	}
	to, err := g.commit(ctx, "to", defaultRevision(args.To))
	if err != nil {
		return nil, err
	}
	command = append(command, to)
	if strings.TrimSpace(args.From) != "" {
		from, err := g.commit(ctx, "from", args.From)
		if err != nil {
			return nil, err
		}
		command = append(command, "^"+from)
	}
	return command, nil
}

func (g gitReader) diffCommand(ctx context.Context, args gitToolArguments) ([]string, error) {
	command := append([]string{"diff", "--stat", "--patch"}, gitDiffFlags...)
	from, err := g.commit(ctx, "from", defaultRevision(args.From))
	if err != nil {
		return nil, err
	}
	command = append(command, from)
	if strings.TrimSpace(args.To) != "" {
		to, err := g.commit(ctx, "to", args.To)
		if err != nil {
			return nil, err
		}
		command = append(command, to)
	}
	return command, nil
}

func (g gitReader) blameCommand(ctx context.Context, args gitToolArguments) ([]string, error) {
	command := []string{"blame", "--no-textconv", "--date=short"}
	if args.StartLine > 0 || args.EndLine > 0 {
		start, end := max(args.StartLine, 1), args.EndLine
		if end <= 0 {
			end = start + gitBlameLines - 1
		}
		if end < start {
			return nil, fmt.Errorf("end_line %d is before start_line %d", end, start)
		}
		command = append(command, fmt.Sprintf("-L%d,%d", start, end))
	}
	if strings.TrimSpace(args.Revision) != "" {
		commit, err := g.commit(ctx, "revision", args.Revision)
		if err != nil {
			return nil, err
		}
		command = append(command, commit)
	}
	return command, nil
}

func defaultRevision(revision string) string {
	if strings.TrimSpace(revision) == "" {
		return "HEAD"
	}
	return revision
}

// gitPath returns path relative to the workspace, or "" for all of it. The
// file may exist only in history, so this checks names, not the disk.
func (r *Registry) gitPath(cwd, path string, hidden []string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", nil
	}
	if filepath.IsAbs(path) {
		rel, err := filepath.Rel(cwd, path)
		if err != nil {
			return "", err
		}
		path = rel
	}
	path = filepath.Clean(path)
	if !filepath.IsLocal(path) {
		return "", fmt.Errorf("path %s is outside the workspace", path)
	}
	if path == "." {
		return "", nil
	}
	slashed := filepath.ToSlash(path)
	refused := r.isHiddenPath(filepath.Join(cwd, path))
	for _, name := range hidden {
		refused = refused || strings.EqualFold(slashed, name) || strings.HasPrefix(strings.ToLower(slashed), strings.ToLower(name)+"/")
	}
	if refused {
		return "", fmt.Errorf("access denied: %s is a protected path", path)
	}
	return slashed, nil
}

// gitHiddenPaths lists the hidden paths inside the workspace, relative to
// it. The sandbox hides them on disk, but their committed content is in
// git's object store, so every command has to leave them out by name.
func (r *Registry) gitHiddenPaths(cwd string) ([]string, error) {
	if r.isHiddenPath(cwd) {
		return nil, fmt.Errorf("access denied: the workspace is a protected path")
	}
	roots := []string{cwd}
	if resolved, err := sandbox.AccessPath(cwd); err == nil && resolved != cwd {
		roots = append(roots, resolved)
	}
	seen := map[string]bool{}
	var names []string
	for _, hidden := range r.hiddenPaths() {
		forms := []string{hidden}
		if resolved, err := sandbox.AccessPath(hidden); err == nil && resolved != hidden {
			forms = append(forms, resolved)
		}
		for _, form := range forms {
			for _, root := range roots {
				rel, err := filepath.Rel(root, form)
				if err != nil || !filepath.IsLocal(rel) || seen[rel] {
					continue
				}
				seen[rel] = true
				names = append(names, filepath.ToSlash(rel))
			}
		}
	}
	return names, nil
}
