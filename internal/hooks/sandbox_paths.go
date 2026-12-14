package hooks

import (
	"path/filepath"
	"strings"
)

// SandboxPaths maps path deny rules onto the sandbox, so they stop Bash and
// every other tool, not only the file tools: a Read(...) deny becomes a
// hidden path and an Edit(...) deny a read-only one. Only a rule that names
// one path, or everything under one directory (dir/** or dir/*), can be
// mapped; the rest are returned in unmapped and still stop the file tools.
// Ask rules aren't mapped: the sandbox can't ask.
func (p *Policy) SandboxPaths(cwd, home string) (hidden, readOnly, unmapped []string) {
	if p == nil {
		return nil, nil, nil
	}
	call := Call{Cwd: cwd, Home: home}
	for _, rule := range p.deny {
		if !rule.HasSpec || (rule.Tool != "Read" && rule.Tool != "Edit") {
			continue
		}
		path, ok := sandboxPath(rule.pathPattern(call))
		if !ok {
			unmapped = append(unmapped, rule.Raw)
			continue
		}
		if rule.Tool == "Read" {
			hidden = appendMissing(hidden, path)
		} else {
			readOnly = appendMissing(readOnly, path)
		}
	}
	return hidden, readOnly, unmapped
}

// sandboxPath returns the one path an absolute rule pattern covers: the
// pattern itself when it has no wildcard, or its directory for dir/** and
// dir/*. The filesystem root is never returned.
func sandboxPath(pattern string) (string, bool) {
	for _, suffix := range []string{"/**", "/*"} {
		if strings.HasSuffix(pattern, suffix) {
			pattern = strings.TrimSuffix(pattern, suffix)
			break
		}
	}
	pattern = strings.TrimSuffix(pattern, "/")
	if !strings.HasPrefix(pattern, "/") || strings.ContainsAny(pattern, "*?[") {
		return "", false
	}
	path := filepath.Clean(filepath.FromSlash(pattern))
	if path == string(filepath.Separator) {
		return "", false
	}
	return path, true
}

func appendMissing(list []string, item string) []string {
	if containsString(list, item) {
		return list
	}
	return append(list, item)
}
