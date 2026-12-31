package codecheck

import (
	"go/ast"
	"slices"
	"strings"
)

// accessRule keeps code from using some functions directly when a safe helper
// exists. Code that runs tools is held to more: it is found by following calls
// from every tool handler, and only toolExceptions can excuse it.
type accessRule struct {
	// functions are the ones to avoid, by import path.
	functions map[string][]string
	// members are struct fields that hold such a function, and methods that end
	// up calling one. They match by name, whatever the type.
	members []string
	// trusted packages implement the safe way. They aren't checked, and calls
	// aren't followed into them.
	trusted map[string]string
	// toolExceptions and exceptions give the reason a function may use them.
	// In exceptions, a package ending in "/" covers all its functions that no
	// tool reaches.
	toolExceptions, exceptions map[string]string
	// file is where the exceptions are, and advice says what to use instead.
	file, advice string
}

func (rule accessRule) check(r *repo) []finding {
	tools, findings := toolFunctions(r)
	callers := r.reachable(tools, rule.trusted)
	toolNeeded, needed := map[string]bool{}, map[string]bool{}
	for id, uses := range rule.directUses(r) {
		pkg := r.decls[id][0].file.pkg
		if rule.trusted[pkg] != "" {
			continue
		}
		caller, isTool := callers[id]
		if isTool {
			if rule.toolExceptions[id] != "" {
				toolNeeded[id] = true
				continue
			}
			route := id
			for ; caller != ""; caller = callers[caller] {
				route = caller + " > " + route
			}
			for _, use := range uses {
				use.text += "; tools must " + rule.advice + " (tool code: " + route + ")"
				findings = append(findings, use)
			}
			continue
		}
		if rule.exceptions[id] != "" {
			needed[id] = true
			continue
		}
		if rule.exceptions[pkg+"/"] != "" {
			needed[pkg+"/"] = true
			continue
		}
		for _, use := range uses {
			use.text += "; " + rule.advice + ", or add an exception with a reason in " + rule.file
			findings = append(findings, use)
		}
	}
	findings = append(findings, rule.unneeded(rule.toolExceptions, toolNeeded)...)
	return append(findings, rule.unneeded(rule.exceptions, needed)...)
}

func (rule accessRule) unneeded(exceptions map[string]string, needed map[string]bool) []finding {
	var findings []finding
	for id := range exceptions {
		if !needed[id] {
			findings = append(findings, finding{path: rule.file, text: "exception " + id + " is no longer needed, or is in the wrong list"})
		}
	}
	return findings
}

// directUses returns the uses of the rule's functions and members, called or
// not, by the function they are in.
func (rule accessRule) directUses(r *repo) map[string][]finding {
	found := map[string][]finding{}
	for id, fns := range r.decls {
		for _, fn := range fns {
			ast.Inspect(fn.node, func(node ast.Node) bool {
				if spec, ok := node.(*ast.ImportSpec); ok && spec.Name != nil && spec.Name.Name == "." {
					if target := strings.Trim(spec.Path.Value, "`\""); rule.functions[target] != nil {
						found[id] = append(found[id], r.finding(fn.file, spec.Pos(), "dot import of %s hides its uses", target))
					}
				}
				if target, name, ok := fn.file.imported(node); ok {
					if slices.Contains(rule.functions[target], name) {
						found[id] = append(found[id], r.finding(fn.file, node.Pos(), "%s uses %s.%s", id, target, name))
					}
				} else if selector, ok := node.(*ast.SelectorExpr); ok && slices.Contains(rule.members, selector.Sel.Name) {
					found[id] = append(found[id], r.finding(fn.file, node.Pos(), "%s uses %s", id, selector.Sel.Name))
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
