package tools

import (
	"path"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

func (s *surfaceSource) typeScriptReceiver(n *sitter.Node) string {
	if n == nil {
		return ""
	}
	if n.Kind() == "identifier" {
		if lib := s.bindings[s.text(n)]; lib != "" {
			return lib
		}
		return s.imports[s.text(n)]
	}
	if n.Kind() == "call_expression" {
		return s.typeScriptReceiver(n.ChildByFieldName("function"))
	}
	if n.Kind() == "member_expression" && s.field(n, "property") == "Router" && s.typeScriptReceiver(n.ChildByFieldName("object")) == "express" {
		return "express"
	}
	return ""
}

func (s *surfaceSource) typeScriptEntry(n *sitter.Node) {
	if n.Kind() == "export_statement" {
		s.nextRoute(n)
		return
	}
	if n.Kind() != "call_expression" {
		return
	}
	fn := n.ChildByFieldName("function")
	if fn == nil {
		return
	}
	if fn.Kind() == "subscript_expression" && s.typeScriptReceiver(fn.ChildByFieldName("object")) != "" {
		s.note(n, "method_expression")
		return
	}
	if fn.Kind() != "member_expression" {
		return
	}
	lib := s.typeScriptReceiver(fn.ChildByFieldName("object"))
	if lib == "" {
		return
	}
	verb := s.field(fn, "property")
	args := surfaceArguments(n)
	if len(args) == 0 {
		return
	}
	if verb == "route" && lib == "fastify" {
		s.fastifyRoute(n, args[0])
		return
	}
	if verb == "route" && lib == "express" {
		if route, ok := s.literal(args[0]); ok {
			s.entry(n, "http_mount", "ANY", route, "")
		}
		s.note(n, "chained_route_methods")
		return
	}
	method, kind := surfaceHTTPMethod(verb), "http_route"
	if verb == "use" {
		kind, method = "http_mount", "ANY"
	}
	if method == "" || len(args) < 2 {
		return
	}
	route, ok := s.literal(args[0])
	if !ok {
		s.note(n, "path_expression")
		return
	}
	s.routeCall(n, kind, method, route, args[1:])
}

func (s *surfaceSource) fastifyRoute(n, config *sitter.Node) {
	if config.Kind() != "object" {
		s.note(n, "route_options_expression")
		return
	}
	var route, handler, hint string
	var pathSet bool
	var methods *sitter.Node
	for i := range config.NamedChildCount() {
		child := config.NamedChild(i)
		key := s.field(child, "key")
		value := child.ChildByFieldName("value")
		switch strings.Trim(key, "'\"") {
		case "url", "path":
			route, pathSet = s.literal(value)
		case "method":
			methods = value
		case "handler":
			handler = s.handler(value)
		case "preHandler":
			hint = s.handler(value)
		}
	}
	if !pathSet || methods == nil {
		s.note(n, "route_options_expression")
		return
	}
	if methods.Kind() == "array" {
		for i := range methods.NamedChildCount() {
			value := methods.NamedChild(i)
			if value.Kind() != "comment" {
				s.fastifyMethod(n, route, handler, hint, value)
			}
		}
		return
	}
	s.fastifyMethod(n, route, handler, hint, methods)
}

func (s *surfaceSource) fastifyMethod(n *sitter.Node, route, handler, hint string, value *sitter.Node) {
	verb, _ := s.literal(value)
	if method := surfaceHTTPMethod(verb); method != "" {
		s.entry(n, "http_route", method, route, handler, hint)
	} else {
		s.note(n, "method_expression")
	}
}

func (s *surfaceSource) nextRoute(n *sitter.Node) {
	dir, file := path.Split(s.path)
	if file != "route.ts" && file != "route.tsx" {
		return
	}
	dir = strings.TrimPrefix(dir, "src/")
	rel, ok := strings.CutPrefix(dir, "app/")
	if !ok {
		return
	}
	decl := n.ChildByFieldName("declaration")
	if decl == nil {
		if strings.Contains(s.text(n), "{") {
			s.note(n, "route_export_expression")
		}
		return
	}
	if decl.Kind() == "lexical_declaration" {
		decl = decl.NamedChild(0)
		if decl == nil {
			return
		}
	}
	name := s.field(decl, "name")
	method := surfaceHTTPMethod(name)
	if method != name || method == "" || method == "ANY" {
		return
	}
	segments := []string{}
	for part := range strings.SplitSeq(strings.TrimSuffix(rel, "/"), "/") {
		if part == "" || strings.HasPrefix(part, "(") && strings.HasSuffix(part, ")") {
			continue
		}
		if strings.HasPrefix(part, "(") || strings.HasPrefix(part, "@") || strings.HasPrefix(part, "_") {
			s.note(n, "route_segment_expression")
			return
		}
		segments = append(segments, part)
	}
	s.entry(n, "http_route", method, "/"+strings.Join(segments, "/"), name)
}
