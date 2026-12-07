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

func (s *surfaceSource) routeCall(n *sitter.Node, kind, method, route string, rest []*sitter.Node) {
	var handler string
	if kind == "http_route" && len(rest) != 0 {
		handler = s.handler(rest[len(rest)-1])
		rest = rest[:len(rest)-1]
	}
	s.entry(n, kind, method, route, handler, s.handlers(rest)...)
}
