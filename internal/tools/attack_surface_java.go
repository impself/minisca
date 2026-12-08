package tools

import (
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

func (s *surfaceSource) javaEntry(n *sitter.Node) {
	switch n.Kind() {
	case "method_invocation":
		if s.field(n, "name") == "createContext" &&
			(s.imports["HttpServer"] == "com.sun.net.httpserver.HttpServer" || s.imports["com.sun.net.httpserver.*"] != "") {
			args := surfaceArguments(n)
			if len(args) == 0 {
				return
			}
			if route, ok := s.literalOrNote(args[0], "path_expression"); ok {
				s.routeCall(n, "http_route", "ANY", route, args[1:])
			}
		}
	case "method_declaration":
		name := s.field(n, "name")
		mods := n.NamedChild(0)
		if name == "main" && mods != nil && mods.Kind() == "modifiers" &&
			s.field(n, "type") == "void" && strings.Contains(s.field(n, "parameters"), "String") {
			words := strings.Fields(s.text(mods))
			if slices.Contains(words, "public") && slices.Contains(words, "static") {
				s.entry(n, "cli_entry", "", "", name)
			}
		}
		if name == "handle" && (s.imports["HttpHandler"] == "com.sun.net.httpserver.HttpHandler" || s.imports["com.sun.net.httpserver.*"] != "") &&
			strings.Contains(s.field(n, "parameters"), "HttpExchange") {
			s.entry(n, "http_handler", "ANY", "", name)
			s.javaHTTPPaths(n)
		}
		if mods != nil && mods.Kind() == "modifiers" {
			s.springRoutes(n, mods, name)
			s.jaxRSRoutes(n, mods, name)
		}
		s.servletRoutes(n, name)
	}
}

func (s *surfaceSource) javaHTTPPaths(n *sitter.Node) {
	requestPaths := make(map[string]bool)
	walkAST(n.ChildByFieldName("body"), func(child *sitter.Node) {
		if child.Kind() == "variable_declarator" && strings.HasSuffix(s.field(child, "value"), ".getRequestURI().getPath()") {
			requestPaths[s.field(child, "name")] = true
		}
		if child.Kind() != "if_statement" {
			return
		}
		condition := child.ChildByFieldName("condition")
		if condition == nil || condition.NamedChildCount() != 1 {
			return
		}
		cond := condition.NamedChild(0)
		if cond.Kind() != "method_invocation" || !requestPaths[s.field(cond, "object")] {
			return
		}
		name := s.field(cond, "name")
		if name != "startsWith" && name != "equals" {
			return
		}
		args := surfaceArguments(cond)
		if len(args) != 1 {
			return
		}
		route, ok := s.literalOrNote(args[0], "path_expression")
		if !ok {
			return
		}
		kind := "http_route"
		if name == "startsWith" {
			kind = "http_path_prefix"
		}
		s.entry(cond, kind, "ANY", route, "")
	})
}

const springAnnotations = "org.springframework.web.bind.annotation."

func (s *surfaceSource) springMapping(n *sitter.Node) string {
	if n.Kind() != "annotation" && n.Kind() != "marker_annotation" {
		return ""
	}
	name := s.field(n, "name")
	if short, ok := strings.CutPrefix(name, springAnnotations); ok {
		name = short
	} else if s.imports[name] != springAnnotations+name && s.imports[springAnnotations+"*"] == "" {
		return ""
	}
	if name == "RequestMapping" {
		return "ANY"
	}
	if name, ok := strings.CutSuffix(name, "Mapping"); ok {
		return surfaceHTTPMethod(name)
	}
	return ""
}

func (s *surfaceSource) springRoutes(method, modifiers *sitter.Node, handler string) {
	for i := range modifiers.NamedChildCount() {
		n := modifiers.NamedChild(i)
		verb := s.springMapping(n)
		if verb == "" {
			continue
		}
		routes, verbs := s.springValues(n, verb)
		if routes == nil || verbs == nil {
			s.note(n, "mapping_expression")
			continue
		}
		prefixes, classVerbs := s.springClassMapping(method)
		if prefixes == nil || classVerbs == nil {
			s.note(n, "class_mapping_expression")
			continue
		}
		if slices.Contains(verbs, "ANY") {
			verbs = classVerbs
		} else if !slices.Contains(classVerbs, "ANY") {
			for _, classVerb := range classVerbs {
				if !slices.Contains(verbs, classVerb) {
					verbs = append(verbs, classVerb)
				}
			}
		}
		for _, prefix := range prefixes {
			for _, route := range routes {
				url := "/" + strings.TrimLeft(prefix, "/")
				if route != "" {
					url = strings.TrimRight(url, "/") + "/" + strings.TrimLeft(route, "/")
				}
				for _, m := range verbs {
					// entry 到达上限时自行 markTruncated 并停止追加，这里无需重复检查。
					s.entry(n, "http_route", m, url, handler)
				}
			}
		}
	}
}

func (s *surfaceSource) springClassMapping(method *sitter.Node) (routes, verbs []string) {
	owner := method.Parent().Parent()
	if owner != nil {
		mods := owner.NamedChild(0)
		if mods != nil && mods.Kind() == "modifiers" {
			for i := range mods.NamedChildCount() {
				n := mods.NamedChild(i)
				if verb := s.springMapping(n); verb != "" {
					return s.springValues(n, verb)
				}
			}
		}
	}
	return []string{""}, []string{"ANY"}
}

func (s *surfaceSource) springValues(n *sitter.Node, verb string) (routes, verbs []string) {
	routes, verbs = []string{""}, []string{verb}
	for _, arg := range surfaceArguments(n) {
		key, value := "path", arg
		if arg.Kind() == "element_value_pair" {
			key, value = s.field(arg, "key"), arg.ChildByFieldName("value")
		}
		switch key {
		case "value", "path":
			routes = s.springList(value, false)
		case "method":
			verbs = s.springList(value, true)
		}
	}
	return routes, verbs
}

func (s *surfaceSource) springList(n *sitter.Node, method bool) []string {
	if n == nil {
		return nil
	}
	nodes := []*sitter.Node{n}
	if n.Kind() == "element_value_array_initializer" {
		nodes = surfaceChildren(n)
	}
	var values []string
	for _, node := range nodes {
		if method {
			if node.Kind() != "field_access" || !strings.HasSuffix(s.field(node, "object"), "RequestMethod") {
				return nil
			}
			name := surfaceHTTPMethod(s.field(node, "field"))
			if name == "" {
				return nil
			}
			values = append(values, name)
		} else {
			value, ok := s.literal(node)
			if !ok || strings.Contains(value, "#{") {
				return nil
			}
			values = append(values, value)
		}
	}
	return values
}

var servletMethodVerbs = map[string]string{
	"doGet":     "GET",
	"doPost":    "POST",
	"doPut":     "PUT",
	"doDelete":  "DELETE",
	"doHead":    "HEAD",
	"doOptions": "OPTIONS",
	"doPatch":   "PATCH",
	"service":   "ANY",
}

// servletRoutes 识别 Jakarta / javax HttpServlet 入口（@WebServlet 及 doGet/doPost 等生命周期方法）。
func (s *surfaceSource) servletRoutes(method *sitter.Node, name string) {
	verb, ok := servletMethodVerbs[name]
	if !ok {
		return
	}
	if !strings.Contains(s.field(method, "parameters"), "HttpServletRequest") {
		return
	}
	routes := s.webServletClassRoutes(method)
	if len(routes) == 0 {
		s.entry(method, "http_handler", verb, "", name)
		return
	}
	for _, route := range routes {
		s.entry(method, "http_route", verb, route, name)
	}
}

func (s *surfaceSource) webServletClassRoutes(method *sitter.Node) []string {
	parent := method.Parent()
	if parent == nil {
		return nil
	}
	owner := parent.Parent()
	if owner == nil {
		return nil
	}
	mods := owner.NamedChild(0)
	if mods == nil || mods.Kind() != "modifiers" {
		return nil
	}
	for i := range mods.NamedChildCount() {
		ann := mods.NamedChild(i)
		if ann.Kind() != "annotation" && ann.Kind() != "marker_annotation" {
			continue
		}
		annName := s.field(ann, "name")
		if annName != "WebServlet" && !strings.HasSuffix(annName, ".WebServlet") {
			continue
		}
		var routes []string
		for _, arg := range surfaceArguments(ann) {
			key, val := "value", arg
			if arg.Kind() == "element_value_pair" {
				key, val = s.field(arg, "key"), arg.ChildByFieldName("value")
			}
			if key != "value" && key != "urlPatterns" {
				continue
			}
			if parsed := s.springList(val, false); len(parsed) > 0 {
				routes = append(routes, parsed...)
			}
		}
		return routes
	}
	return nil
}

// jaxRSRoutes 识别 JAX-RS (@Path + @GET/@POST/...) 入口。
func (s *surfaceSource) jaxRSRoutes(method, modifiers *sitter.Node, handler string) {
	var verb string
	var methodPath string
	hasPath := false
	for i := range modifiers.NamedChildCount() {
		ann := modifiers.NamedChild(i)
		if ann.Kind() != "annotation" && ann.Kind() != "marker_annotation" {
			continue
		}
		annName := s.field(ann, "name")
		if dot := strings.LastIndexByte(annName, '.'); dot >= 0 {
			annName = annName[dot+1:]
		}
		switch annName {
		case "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS":
			verb = annName
		case "Path":
			if args := surfaceArguments(ann); len(args) > 0 {
				if v, ok := s.literal(args[0]); ok {
					methodPath = v
					hasPath = true
				}
			}
		}
	}
	if verb == "" {
		return
	}
	classPath := ""
	if owner := method.Parent(); owner != nil && owner.Parent() != nil {
		if mods := owner.Parent().NamedChild(0); mods != nil && mods.Kind() == "modifiers" {
			for i := range mods.NamedChildCount() {
				ann := mods.NamedChild(i)
				if ann.Kind() != "annotation" {
					continue
				}
				annName := s.field(ann, "name")
				if annName == "Path" || strings.HasSuffix(annName, ".Path") {
					if args := surfaceArguments(ann); len(args) > 0 {
						if v, ok := s.literal(args[0]); ok {
							classPath = v
						}
					}
				}
			}
		}
	}
	if !hasPath && classPath == "" {
		return
	}
	url := "/" + strings.TrimLeft(classPath, "/")
	if methodPath != "" {
		url = strings.TrimRight(url, "/") + "/" + strings.TrimLeft(methodPath, "/")
	}
	s.entry(method, "http_route", verb, url, handler)
}
