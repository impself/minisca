package tools

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/impself/minisca/internal/workspace"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

const (
	AttackSurfaceVersion      = "attack_surface@1"
	DefaultAttackSurfaceLimit = 200
	MaxAttackSurfaceLimit     = 500
	maxAttackSurfaceHints     = 8
)

type AttackSurfaceQuery struct {
	Path  string `json:"path"`
	Limit int    `json:"limit"`
	// AnalyzeOnly 只分析 Scope.Analyze 内的文件。请求体同时来自 Python 的工具参数，
	// 这个开关决定读取范围，不能由模型设置。
	AnalyzeOnly bool `json:"-"`
}

type AttackSurfaceEntry struct {
	ID            string   `json:"id"`
	Kind          string   `json:"kind"`
	Method        string   `json:"method"`
	Route         string   `json:"route"`
	HandlerSymbol string   `json:"handler_symbol"`
	Path          string   `json:"path"`
	Start         int      `json:"start"`
	End           int      `json:"end"`
	Role          string   `json:"role"`
	AuthHints     []string `json:"auth_hints"`
	ParamHints    []string `json:"param_hints"`
}

type AttackSurfaceNote struct {
	Path   string `json:"path"`
	Start  int    `json:"start"`
	End    int    `json:"end"`
	Reason string `json:"reason"`
}

type AttackSurfaceResult struct {
	ToolVersion       string               `json:"tool_version"`
	Entrypoints       []AttackSurfaceEntry `json:"entrypoints"`
	Complete          bool                 `json:"complete"`
	IncompleteReasons []string             `json:"incomplete_reasons"`
	DynamicNotes      []AttackSurfaceNote  `json:"dynamic_notes"`
	Truncated         bool                 `json:"truncated"`
	SkippedDenied     int                  `json:"skipped_denied"`
	UnsupportedFiles  int                  `json:"unsupported_files"`
}

// AttackSurface 只读结构导航。结果不登记读取证据，调用者仍需回读源码。
func (s *Service) AttackSurface(ctx context.Context, q AttackSurfaceQuery) (AttackSurfaceResult, error) {
	limit := q.Limit
	if limit == 0 {
		limit = DefaultAttackSurfaceLimit
	}
	if limit < 1 || limit > MaxAttackSurfaceLimit {
		return AttackSurfaceResult{}, fmt.Errorf("attack_surface: limit=%d out of [1,%d]", limit, MaxAttackSurfaceLimit)
	}
	files, err := s.resolveTargetFiles(q.Path)
	if err != nil {
		return AttackSurfaceResult{}, err
	}
	result := AttackSurfaceResult{
		ToolVersion: AttackSurfaceVersion, Entrypoints: []AttackSurfaceEntry{},
		IncompleteReasons: []string{}, DynamicNotes: []AttackSurfaceNote{},
	}
	parsers := make(map[string]*sitter.Parser)
	defer func() {
		for _, parser := range parsers {
			parser.Close()
		}
	}()
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return AttackSurfaceResult{}, err
		}
		if q.AnalyzeOnly && len(s.scope.Analyze) > 0 && !matches(file.Path, s.scope.Analyze) {
			continue
		}
		allowed, role := s.scope.ReadAccess(file.Path)
		if !allowed {
			result.SkippedDenied++
			result.addReason("denied_files")
			continue
		}
		ext := strings.ToLower(filepath.Ext(file.Path))
		spec, supported := symbolLanguages[ext]
		if !supported {
			switch ext {
			case ".js", ".jsx", ".mjs", ".cjs", ".kt", ".kts", ".rb", ".php", ".cs", ".rs", ".c", ".cc", ".cpp", ".swift", ".scala", ".vue", ".svelte":
				result.UnsupportedFiles++
				result.addReason("unsupported_files")
			}
			continue
		}
		if s.sharedCache != nil && s.snapshotDigest != "" && file.SHA256 != "" {
			fs, ferr := s.loadFileSurface(file, spec)
			if errors.Is(ferr, ErrNotText) {
				result.UnsupportedFiles++
				result.addReason("unsupported_files")
				continue
			}
			if ferr != nil {
				return AttackSurfaceResult{}, ferr
			}
			appendCachedFileSurface(&result, fs, role.String(), limit)
			continue
		}
		raw, err := s.readVerifiedBytes(file)
		if errors.Is(err, ErrNotText) {
			result.UnsupportedFiles++
			result.addReason("unsupported_files")
			continue
		}
		if err != nil {
			return AttackSurfaceResult{}, err
		}
		parser := parsers[spec.name]
		if parser == nil {
			parser = sitter.NewParser()
			if err := parser.SetLanguage(sitter.NewLanguage(spec.lang())); err != nil {
				parser.Close()
				return AttackSurfaceResult{}, fmt.Errorf("attack_surface: %s: %w", spec.name, err)
			}
			parsers[spec.name] = parser
		}
		source := surfaceSource{raw: raw, path: file.Path, role: role.String(), limit: limit, result: &result}
		source.scan(parser, spec.name)
	}
	slices.Sort(result.IncompleteReasons)
	result.Complete = len(result.IncompleteReasons) == 0
	return result, nil
}

func (s *Service) loadFileSurface(file workspace.FileEntry, spec langSpec) (cachedFileSurface, error) {
	key := file.Path + "\x00" + file.SHA256
	return s.sharedCache.getOrLoadFileSurface(key, func() (cachedFileSurface, error) {
		raw, err := s.readVerifiedBytes(file)
		if err != nil {
			return cachedFileSurface{}, err
		}
		parser := sitter.NewParser()
		defer parser.Close()
		if err := parser.SetLanguage(sitter.NewLanguage(spec.lang())); err != nil {
			return cachedFileSurface{}, fmt.Errorf("attack_surface: %s: %w", spec.name, err)
		}
		localRes := AttackSurfaceResult{
			Entrypoints:       []AttackSurfaceEntry{},
			IncompleteReasons: []string{},
			DynamicNotes:      []AttackSurfaceNote{},
		}
		// 单文件缓存不按单次 limit 提前截断，确保不同 limit 的调用方均可复用。
		source := surfaceSource{raw: raw, path: file.Path, role: "", limit: 0, result: &localRes}
		source.scan(parser, spec.name)
		return cachedFileSurface{
			entries:        localRes.Entrypoints,
			notes:          localRes.DynamicNotes,
			hasParseError:  slices.Contains(localRes.IncompleteReasons, "parse_error"),
			hintsTruncated: localRes.Truncated,
		}, nil
	})
}

func appendCachedFileSurface(result *AttackSurfaceResult, fs cachedFileSurface, role string, limit int) {
	if fs.hasParseError {
		result.addReason("parse_error")
	}
	if fs.hintsTruncated {
		result.markTruncated()
	}
	for _, ep := range fs.entries {
		if len(result.Entrypoints) >= limit {
			result.markTruncated()
			break
		}
		copied := ep
		copied.ID = fmt.Sprintf("EP-%02d", len(result.Entrypoints)+1)
		copied.Role = role
		copied.AuthHints = slices.Clone(ep.AuthHints)
		copied.ParamHints = slices.Clone(ep.ParamHints)
		result.Entrypoints = append(result.Entrypoints, copied)
	}
	for _, note := range fs.notes {
		result.addReason("dynamic_registration")
		if len(result.DynamicNotes) >= limit {
			result.markTruncated()
			continue
		}
		result.DynamicNotes = append(result.DynamicNotes, note)
	}
}

func (r *AttackSurfaceResult) addReason(reason string) {
	if !slices.Contains(r.IncompleteReasons, reason) {
		r.IncompleteReasons = append(r.IncompleteReasons, reason)
	}
}

func (r *AttackSurfaceResult) markTruncated() {
	r.Truncated = true
	r.addReason("truncated")
}

type surfaceSource struct {
	raw           []byte
	path          string
	role          string
	limit         int
	result        *AttackSurfaceResult
	imports       map[string]string
	bindings      map[string]string
	goPackageMain bool
}

func (s *surfaceSource) scan(parser *sitter.Parser, language string) {
	tree := parser.Parse(s.raw, nil)
	if tree == nil {
		s.result.addReason("parse_error")
		return
	}
	defer tree.Close()
	root := tree.RootNode()
	if root.HasError() {
		s.result.addReason("parse_error")
	}
	s.imports = make(map[string]string)
	s.bindings = make(map[string]string)
	walkAST(root, func(n *sitter.Node) { s.indexImport(language, n) })
	walkAST(root, func(n *sitter.Node) { s.indexBinding(language, n) })
	walkAST(root, func(n *sitter.Node) {
		if n.HasError() {
			return
		}
		switch language {
		case "go":
			s.goEntry(n)
		case "python":
			s.pythonEntry(n)
		case "java":
			s.javaEntry(n)
		case "typescript", "tsx":
			s.typeScriptEntry(n)
		}
	})
}

func (s *surfaceSource) entry(n *sitter.Node, kind, method, route, handler string, hints ...string) {
	if s.limit > 0 && len(s.result.Entrypoints) == s.limit {
		s.result.markTruncated()
		return
	}
	auth := []string{}
	for _, hint := range hints {
		lower := strings.ToLower(hint)
		if hint != "" && !slices.Contains(auth, hint) &&
			(strings.Contains(lower, "auth") || strings.Contains(lower, "token") ||
				strings.Contains(lower, "admin") || strings.Contains(lower, "permission") || strings.Contains(lower, "session")) {
			if len(auth) == maxAttackSurfaceHints {
				s.result.markTruncated()
				break
			}
			auth = append(auth, hint)
		}
	}
	params := surfaceRouteParams(route)
	if len(params) > maxAttackSurfaceHints {
		params = params[:maxAttackSurfaceHints]
		s.result.markTruncated()
	}
	start, end := surfaceLines(n)
	s.result.Entrypoints = append(s.result.Entrypoints, AttackSurfaceEntry{
		ID: fmt.Sprintf("EP-%02d", len(s.result.Entrypoints)+1), Kind: kind, Method: method,
		Route: route, HandlerSymbol: handler, Path: s.path, Start: start, End: end,
		Role: s.role, AuthHints: auth, ParamHints: params,
	})
}

func (s *surfaceSource) note(n *sitter.Node, reason string) {
	s.result.addReason("dynamic_registration")
	if s.limit > 0 && len(s.result.DynamicNotes) == s.limit {
		s.result.markTruncated()
		return
	}
	start, end := surfaceLines(n)
	s.result.DynamicNotes = append(s.result.DynamicNotes, AttackSurfaceNote{
		Path: s.path, Start: start, End: end, Reason: reason,
	})
}

func surfaceLines(n *sitter.Node) (int, int) {
	start, end := int(n.StartPosition().Row)+1, int(n.EndPosition().Row)+1
	if end > start && n.EndPosition().Column == 0 {
		end--
	}
	return start, end
}

func (s *surfaceSource) text(n *sitter.Node) string {
	if n == nil || n.EndByte()-n.StartByte() > 512 {
		return ""
	}
	return n.Utf8Text(s.raw)
}

func (s *surfaceSource) field(n *sitter.Node, field string) string {
	return s.text(n.ChildByFieldName(field))
}

func (s *surfaceSource) literal(n *sitter.Node) (string, bool) {
	if n == nil {
		return "", false
	}
	raw := s.text(n)
	if len(raw) < 2 || strings.ContainsAny(raw, "\r\n\x00") {
		return "", false
	}
	switch n.Kind() {
	case "interpreted_string_literal", "raw_string_literal":
		value, err := strconv.Unquote(raw)
		return value, err == nil && !strings.ContainsAny(value, "\r\n\x00")
	case "string", "string_literal", "template_string":
		quote := raw[0]
		if (quote == '\'' || quote == '"' || quote == '`') && raw[len(raw)-1] == quote &&
			!strings.ContainsAny(raw[1:len(raw)-1], "\\") && !strings.Contains(raw, "${") &&
			!strings.HasPrefix(raw, "\"\"\"") && !strings.HasPrefix(raw, "'''") {
			return raw[1 : len(raw)-1], true
		}
	}
	return "", false
}

// literalOrNote 解析字面量；失败时按给定原因记录 dynamic note 并返回 false，
// 调用方据此停止当前候选的处理。
func (s *surfaceSource) literalOrNote(n *sitter.Node, reason string) (string, bool) {
	value, ok := s.literal(n)
	if !ok {
		s.note(n, reason)
		return "", false
	}
	return value, true
}

func (s *surfaceSource) handler(n *sitter.Node) string {
	if n == nil {
		return ""
	}
	switch n.Kind() {
	case "identifier", "property_identifier", "selector_expression", "member_expression", "attribute":
		if n.EndByte()-n.StartByte() <= 120 {
			return s.text(n)
		}
	case "object_creation_expression":
		return s.field(n, "type")
	case "func_literal", "function_expression", "arrow_function", "lambda":
		return ""
	case "call", "call_expression":
		return s.handler(n.ChildByFieldName("function"))
	}
	return ""
}

func (s *surfaceSource) handlers(args []*sitter.Node) []string {
	var hints []string
	for _, arg := range args {
		if name := s.handler(arg); name != "" {
			hints = append(hints, name)
		}
	}
	return hints
}

// surfaceChildren 返回节点的全部具名子节点，过滤各语言形态的注释节点。
func surfaceChildren(n *sitter.Node) []*sitter.Node {
	var out []*sitter.Node
	for i := range n.NamedChildCount() {
		child := n.NamedChild(i)
		if child.Kind() != "comment" && child.Kind() != "line_comment" && child.Kind() != "block_comment" {
			out = append(out, child)
		}
	}
	return out
}

func surfaceArguments(n *sitter.Node) []*sitter.Node {
	args := n.ChildByFieldName("arguments")
	if args == nil {
		return nil
	}
	return surfaceChildren(args)
}

func surfaceHTTPMethod(name string) string {
	switch method := strings.ToUpper(name); method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "CONNECT", "TRACE":
		return method
	case "ALL", "ANY", "*":
		return "ANY"
	}
	return ""
}

var surfaceRouteParam = regexp.MustCompile(`[:{\[<](?:[.:]+|[a-zA-Z_]\w*:)?([a-zA-Z_]\w*)`)

func surfaceRouteParams(route string) []string {
	params := []string{}
	for _, match := range surfaceRouteParam.FindAllStringSubmatch(route, -1) {
		if !slices.Contains(params, match[1]) {
			params = append(params, match[1])
		}
	}
	return params
}
