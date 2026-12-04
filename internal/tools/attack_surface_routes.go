package tools

import (
	"path"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

func (s *surfaceSource) indexImport(language string, n *sitter.Node) {
	switch language {
	case "go":
		if n.Kind() == "package_clause" {
			s.goPackageMain = s.text(n.NamedChild(0)) == "main"
		}
		if n.Kind() != "import_spec" {
			return
		}
		pkg, _ := s.literal(n.ChildByFieldName("path"))
		name := s.field(n, "name")
		if name == "" {
			name = path.Base(pkg)
			if strings.HasPrefix(pkg, "github.com/go-chi/chi/") {
				name = "chi"
			}
		}
		switch {
		case pkg == "net/http":
			s.imports[name] = "net/http"
		case pkg == "github.com/gin-gonic/gin":
			s.imports[name] = "gin"
		case pkg == "github.com/go-chi/chi" || strings.HasPrefix(pkg, "github.com/go-chi/chi/v"):
			s.imports[name] = "chi"
		}
	case "python":
		switch n.Kind() {
		case "import_statement":
			for i := range n.NamedChildCount() {
				child := n.NamedChild(i)
				name, alias := s.text(child), s.text(child)
				if child.Kind() == "aliased_import" {
					name, alias = s.field(child, "name"), s.field(child, "alias")
				}
				s.imports[alias] = name
			}
		case "import_from_statement":
			module := s.field(n, "module_name")
			cursor := n.Walk()
			defer cursor.Close()
			for _, child := range n.ChildrenByFieldName("name", cursor) {
				name, alias := s.text(&child), s.text(&child)
				if child.Kind() == "aliased_import" {
					name, alias = s.field(&child, "name"), s.field(&child, "alias")
				}
				s.imports[alias] = module + "." + name
			}
		}
	case "java":
		if n.Kind() == "import_declaration" {
			name := s.text(n.NamedChild(0))
			if n.NamedChildCount() == 2 && n.NamedChild(1).Kind() == "asterisk" {
				s.imports[name+".*"] = name + ".*"
			} else {
				_, short, _ := strings.CutLast(name, ".")
				s.imports[short] = name
			}
		}
	case "typescript", "tsx":
		if n.Kind() != "import_statement" {
			return
		}
		pkg, _ := s.literal(n.ChildByFieldName("source"))
		if pkg != "express" && pkg != "fastify" {
			return
		}
		walkAST(n, func(child *sitter.Node) {
			switch child.Kind() {
			case "import_clause", "namespace_import":
				first := child.NamedChild(0)
				if first != nil && first.Kind() == "identifier" {
					s.imports[s.text(first)] = pkg
				}
			case "import_specifier":
				name := s.field(child, "name")
				switch name {
				case "Router", "Express", "Application", "FastifyInstance", "fastify":
					alias := s.field(child, "alias")
					if alias == "" {
						alias = name
					}
					s.imports[alias] = pkg
				}
			}
		})
	}
}

func (s *surfaceSource) indexBinding(language string, n *sitter.Node) {
	var name, library string
	switch language {
	case "go":
		switch n.Kind() {
		case "field_declaration", "parameter_declaration", "var_spec":
			qualifier, typ, _ := strings.Cut(strings.TrimPrefix(s.field(n, "type"), "*"), ".")
			switch s.imports[qualifier] {
			case "net/http":
				if typ == "ServeMux" {
					library = "net/http"
				}
			case "gin":
				if typ == "Engine" || typ == "RouterGroup" || typ == "IRouter" || typ == "IRoutes" {
					library = "gin"
				}
			case "chi":
				if typ == "Mux" || typ == "Router" {
					library = "chi"
				}
			}
			name = s.field(n, "name")
		case "short_var_declaration", "assignment_statement":
			left, right := n.ChildByFieldName("left"), n.ChildByFieldName("right")
			if left == nil || right == nil || left.NamedChildCount() != 1 || right.NamedChildCount() != 1 {
				return
			}
			name = s.text(left.NamedChild(0))
			library = s.goReceiver(right.NamedChild(0))
		case "keyed_element":
			name = s.field(n, "key")
			val := n.ChildByFieldName("value")
			if val != nil && val.Kind() == "literal_element" {
				val = val.NamedChild(0)
			}
			library = s.goReceiver(val)
		}
	case "python":
		if n.Kind() == "assignment" {
			name = s.field(n, "left")
			library = s.pythonReceiver(n.ChildByFieldName("right"))
		}
		if n.Kind() == "decorated_definition" {
			decorator := n.NamedChild(0)
			def := n.ChildByFieldName("definition")
			if decorator != nil && def != nil && decorator.Kind() == "decorator" && strings.HasPrefix(s.text(decorator.NamedChild(0)), "click.group") {
				name, library = s.field(def, "name"), "click"
			}
		}
	case "typescript", "tsx":
		switch n.Kind() {
		case "required_parameter", "optional_parameter", "variable_declarator":
			typ := strings.TrimSpace(strings.TrimPrefix(s.field(n, "type"), ":"))
			library = s.imports[typ]
			name = s.field(n, "pattern")
			if n.Kind() == "variable_declarator" {
				name = s.field(n, "name")
				if library == "" {
					library = s.typeScriptReceiver(n.ChildByFieldName("value"))
				}
			}
		}
	}
	if name != "" && library != "" {
		s.bindings[name] = library
	}
}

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

func (s *surfaceSource) routeCall(n *sitter.Node, kind, method, route string, rest []*sitter.Node) {
	var handler string
	if kind == "http_route" && len(rest) != 0 {
		handler = s.handler(rest[len(rest)-1])
		rest = rest[:len(rest)-1]
	}
	s.entry(n, kind, method, route, handler, s.handlers(rest)...)
}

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
