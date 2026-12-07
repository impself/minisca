package tools

import (
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

func (s *surfaceSource) pythonReceiver(n *sitter.Node) string {
	if n == nil {
		return ""
	}
	if n.Kind() != "call" {
		return s.bindings[s.text(n)]
	}
	fn := n.ChildByFieldName("function")
	name := s.pythonImportName(fn)
	switch name {
	case "argparse.ArgumentParser":
		return "argparse"
	case "flask.Flask", "flask.Blueprint":
		return "flask"
	case "fastapi.FastAPI", "fastapi.APIRouter":
		return "fastapi"
	}
	if fn != nil && fn.Kind() == "attribute" && s.field(fn, "attribute") == "add_subparsers" &&
		s.pythonReceiver(fn.ChildByFieldName("object")) == "argparse" {
		return "argparse"
	}
	return ""
}

func (s *surfaceSource) pythonImportName(n *sitter.Node) string {
	if n == nil {
		return ""
	}
	if n.Kind() == "attribute" {
		if pkg := s.imports[s.field(n, "object")]; pkg != "" {
			return pkg + "." + s.field(n, "attribute")
		}
	}
	return s.imports[s.text(n)]
}

func (s *surfaceSource) pythonEntry(n *sitter.Node) {
	if n.Kind() == "decorator" {
		s.pythonDecorator(n)
		return
	}
	if n.Kind() != "call" {
		return
	}
	args := surfaceArguments(n)
	if len(args) == 0 {
		return
	}
	fn := n.ChildByFieldName("function")
	if fn == nil {
		return
	}
	if s.pythonImportName(fn) == "django.urls.path" || s.pythonImportName(fn) == "django.urls.re_path" {
		if route, ok := s.literal(args[0]); ok {
			s.routeCall(n, "http_route", "ANY", route, args[1:min(2, len(args))])
		} else {
			s.note(n, "path_expression")
		}
	}
	if fn.Kind() == "attribute" && s.field(fn, "attribute") == "add_parser" &&
		s.pythonReceiver(fn.ChildByFieldName("object")) == "argparse" {
		if route, ok := s.literal(args[0]); ok {
			s.entry(n, "cli_command", "", route, "")
		} else {
			s.note(n, "command_expression")
		}
	}
}

func (s *surfaceSource) pythonDecorator(n *sitter.Node) {
	def := n.Parent().ChildByFieldName("definition")
	if def == nil || def.Kind() != "function_definition" {
		return
	}
	handler := s.field(def, "name")
	call := n.NamedChild(0)
	if call == nil {
		return
	}
	fn := call
	var args []*sitter.Node
	if call.Kind() == "call" {
		fn, args = call.ChildByFieldName("function"), surfaceArguments(call)
	}
	if fn == nil {
		return
	}
	name := s.pythonImportName(fn)
	if name == "click.command" || name == "click.group" || fn.Kind() == "attribute" &&
		s.field(fn, "attribute") == "command" && s.pythonReceiver(fn.ChildByFieldName("object")) == "click" {
		command := strings.ReplaceAll(handler, "_", "-")
		if len(args) > 0 && args[0].Kind() != "keyword_argument" {
			var ok bool
			command, ok = s.literal(args[0])
			if !ok {
				s.note(n, "command_expression")
				return
			}
		}
		s.entry(n, "cli_command", "", command, handler)
		return
	}
	if fn.Kind() != "attribute" {
		return
	}
	lib := s.pythonReceiver(fn.ChildByFieldName("object"))
	verb := s.field(fn, "attribute")
	if lib != "flask" && lib != "fastapi" {
		return
	}
	method := surfaceHTTPMethod(verb)
	if verb == "route" || verb == "api_route" {
		method = "GET"
	}
	if method == "" || len(args) == 0 {
		return
	}
	pathArg := args[0]
	if pathArg.Kind() == "keyword_argument" && (s.field(pathArg, "name") == "path" || s.field(pathArg, "name") == "rule") {
		pathArg = pathArg.ChildByFieldName("value")
	}
	route, ok := s.literal(pathArg)
	if !ok {
		s.note(n, "path_expression")
		return
	}
	for _, arg := range args[1:] {
		if arg.Kind() != "keyword_argument" || s.field(arg, "name") != "methods" {
			continue
		}
		value := arg.ChildByFieldName("value")
		if value == nil || value.Kind() != "list" && value.Kind() != "tuple" {
			s.note(n, "method_expression")
			return
		}
		for i := range value.NamedChildCount() {
			if value.NamedChild(i).Kind() == "comment" {
				continue
			}
			literal, _ := s.literal(value.NamedChild(i))
			if m := surfaceHTTPMethod(literal); m != "" {
				s.entry(n, "http_route", m, route, handler)
			} else {
				s.note(n, "method_expression")
			}
		}
		return
	}
	s.entry(n, "http_route", method, route, handler)
}
