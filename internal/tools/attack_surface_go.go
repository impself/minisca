package tools

import (
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

func (s *surfaceSource) goReceiver(n *sitter.Node) string {
	if n == nil {
		return ""
	}
	switch n.Kind() {
	case "identifier", "package_identifier":
		name := s.text(n)
		if library := s.bindings[name]; library != "" {
			return library
		}
		return s.imports[name]
	case "selector_expression":
		return s.bindings[s.field(n, "field")]
	case "call_expression":
		fn := n.ChildByFieldName("function")
		if fn == nil || fn.Kind() != "selector_expression" {
			return ""
		}
		receiver := s.goReceiver(fn.ChildByFieldName("operand"))
		switch s.field(fn, "field") {
		case "NewServeMux":
			if receiver == "net/http" {
				return receiver
			}
		case "New", "Default", "Group":
			if receiver == "gin" {
				return receiver
			}
		case "NewRouter", "With":
			if receiver == "chi" {
				return receiver
			}
		}
	}
	return ""
}

func (s *surfaceSource) goEntry(n *sitter.Node) {
	switch n.Kind() {
	case "function_declaration":
		if s.goPackageMain && s.field(n, "name") == "main" && s.field(n, "parameters") == "()" {
			s.entry(n, "cli_entry", "", "", "main")
		}
	case "method_declaration":
		if s.field(n, "name") == "ServeHTTP" && strings.Contains(s.field(n, "parameters"), ".ResponseWriter") &&
			strings.Contains(s.field(n, "parameters"), ".Request") {
			s.entry(n, "http_handler", "ANY", "", "ServeHTTP")
		}
	case "call_expression":
		fn := n.ChildByFieldName("function")
		if fn == nil || fn.Kind() != "selector_expression" {
			return
		}
		lib := s.goReceiver(fn.ChildByFieldName("operand"))
		name := s.field(fn, "field")
		args := surfaceArguments(n)
		method, kind := "", "http_route"
		if lib == "net/http" && (name == "Handle" || name == "HandleFunc") {
			method = "ANY"
		}
		if lib == "gin" || lib == "chi" {
			method = surfaceHTTPMethod(name)
			if lib == "chi" && (name == "Handle" || name == "HandleFunc") {
				method = "ANY"
			}
			if name == "Group" && lib == "gin" || name == "Mount" && lib == "chi" || name == "Route" && lib == "chi" {
				method, kind = "ANY", "http_mount"
			}
			if lib == "chi" && (name == "Method" || name == "MethodFunc") || name == "Handle" && lib == "gin" {
				if len(args) < 3 {
					return
				}
				verb, _ := s.literal(args[0])
				method = surfaceHTTPMethod(verb)
				if method == "" {
					s.note(n, "method_expression")
					return
				}
				args = args[1:]
			}
		}
		if method == "" || len(args) == 0 {
			return
		}
		route, ok := s.literal(args[0])
		if !ok {
			s.note(n, "path_expression")
			return
		}
		if lib == "net/http" {
			if i := strings.IndexAny(route, " \t"); i >= 0 {
				method, route = route[:i], strings.TrimLeft(route[i:], " \t")
				if method == "" || route == "" || strings.ContainsAny(route, " \t") {
					s.note(n, "unsupported_pattern")
					return
				}
			}
		}
		s.routeCall(n, kind, method, route, args[1:])
	}
}
