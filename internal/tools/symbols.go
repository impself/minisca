package tools

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"unsafe"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tsgo "github.com/tree-sitter/tree-sitter-go/bindings/go"
	tsjava "github.com/tree-sitter/tree-sitter-java/bindings/go"
	tspy "github.com/tree-sitter/tree-sitter-python/bindings/go"
	tsts "github.com/tree-sitter/tree-sitter-typescript/bindings/go"

	"github.com/impself/minisca/internal/workspace"
)

const (
	// TreeSitterVersion 与 go.mod 中锁定的官方 go-tree-sitter 版本一致。
	TreeSitterVersion   = "go-tree-sitter@v0.25.0"
	DefaultSymbolsLimit = 50
	MaxSymbolsLimit     = 200
)

// SymbolsQuery 描述结构导航查询条件。
// Mode 可选 all / definitions / references / callers / callees / implementations。
type SymbolsQuery struct {
	Path   string
	Symbol string
	Mode   string
	Limit  int
}

// SymbolItem 是单条定义或调用引用位置。Start/End 为 1-based 行号。
type SymbolItem struct {
	Path       string   `json:"path"`
	Language   string   `json:"language"`
	Symbol     string   `json:"symbol"`
	Kind       string   `json:"kind"`
	Role       string   `json:"role"`
	Enclosing  string   `json:"enclosing,omitempty"`
	SuperTypes []string `json:"super_types,omitempty"`
	Start      int      `json:"start"`
	End        int      `json:"end"`
	Snippet    string   `json:"snippet"`
}

// SymbolsResult 是结构导航查询结果。结构查询不记入已读覆盖，须经 Read 取证。
type SymbolsResult struct {
	ToolVersion      string       `json:"tool_version"`
	Items            []SymbolItem `json:"items"`
	Ambiguous        bool         `json:"ambiguous"`
	Truncated        bool         `json:"truncated"`
	SkippedDenied    int          `json:"skipped_denied"`
	UnsupportedFiles int          `json:"unsupported_files"`
}

type langSpec struct {
	name string
	lang func() unsafe.Pointer
}

var symbolParserPools sync.Map // map[string]*sync.Pool

func acquireSymbolParser(spec langSpec) (*sitter.Parser, error) {
	if poolAny, ok := symbolParserPools.Load(spec.name); ok {
		if p, ok := poolAny.(*sync.Pool).Get().(*sitter.Parser); ok && p != nil {
			return p, nil
		}
	}
	p := sitter.NewParser()
	if err := p.SetLanguage(sitter.NewLanguage(spec.lang())); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

func releaseSymbolParser(lang string, p *sitter.Parser) {
	if p == nil {
		return
	}
	poolAny, _ := symbolParserPools.LoadOrStore(lang, &sync.Pool{})
	poolAny.(*sync.Pool).Put(p)
}

var symbolLanguages = map[string]langSpec{
	".go":   {name: "go", lang: tsgo.Language},
	".py":   {name: "python", lang: tspy.Language},
	".java": {name: "java", lang: tsjava.Language},
	".ts":   {name: "typescript", lang: tsts.LanguageTypescript},
	".tsx":  {name: "tsx", lang: tsts.LanguageTSX},
}

// Symbols 基于官方 tree-sitter Go 绑定提取定义与调用引用位置。
// 同名符号保留所有候选并标记 Ambiguous；禁止读取路径返回拒绝或跳过。
func (s *Service) Symbols(q SymbolsQuery) (SymbolsResult, error) {
	mode := q.Mode
	if mode == "" {
		mode = "all"
	}
	if mode != "all" && mode != "definitions" && mode != "references" &&
		mode != "callers" && mode != "callees" && mode != "implementations" {
		return SymbolsResult{}, fmt.Errorf("symbols: unsupported mode %q", mode)
	}
	limit := q.Limit
	if limit == 0 {
		limit = DefaultSymbolsLimit
	}
	if limit < 1 || limit > MaxSymbolsLimit {
		return SymbolsResult{}, fmt.Errorf("symbols: limit=%d out of [1,%d]", limit, MaxSymbolsLimit)
	}

	targets, err := s.resolveTargetFiles(q.Path)
	if err != nil {
		return SymbolsResult{}, err
	}

	if s.sharedCache != nil && s.snapshotDigest != "" && q.Symbol != "" {
		return s.symbolsFromSharedIndex(q, mode, limit, targets)
	}

	res := SymbolsResult{ToolVersion: TreeSitterVersion, Items: []SymbolItem{}}
	defCounts := map[string]int{}
	for _, entry := range targets {
		allowed, _ := s.compiledScope.readAccess(entry.Path)
		if !allowed {
			res.SkippedDenied++
			continue
		}
		spec, ok := symbolLanguages[strings.ToLower(filepath.Ext(entry.Path))]
		if !ok {
			res.UnsupportedFiles++
			continue
		}
		extracted, err := s.loadFileSymbols(entry, spec)
		if err != nil {
			if errors.Is(err, ErrNotText) {
				res.UnsupportedFiles++
				continue
			}
			return SymbolsResult{}, err
		}
		for _, item := range extracted {
			if item.Role == "definition" {
				defCounts[item.Symbol]++
			}
			if !symbolMatches(item, mode, q.Symbol) {
				continue
			}
			if len(res.Items) >= limit {
				res.Truncated = true
				continue
			}
			copied := item
			if len(item.SuperTypes) > 0 {
				copied.SuperTypes = slices.Clone(item.SuperTypes)
			}
			res.Items = append(res.Items, copied)
		}
	}
	for _, item := range res.Items {
		if defCounts[item.Symbol] >= 2 {
			res.Ambiguous = true
			break
		}
	}
	return res, nil
}

func (s *Service) loadFileSymbols(entry workspace.FileEntry, spec langSpec) ([]SymbolItem, error) {
	cacheKey := entry.Path + "\x00" + entry.SHA256
	if s.sharedCache != nil && s.snapshotDigest != "" && entry.SHA256 != "" {
		return s.sharedCache.getOrLoadFileSymbols(cacheKey, func() ([]SymbolItem, error) {
			raw, err := s.readVerifiedBytes(entry)
			if err != nil {
				return nil, err
			}
			p, err := acquireSymbolParser(spec)
			if err != nil {
				return nil, nil
			}
			defer releaseSymbolParser(spec.name, p)
			return extractFileSymbolsWithParser(p, entry.Path, spec, raw), nil
		})
	}

	raw, err := s.readVerifiedBytes(entry)
	if err != nil {
		return nil, err
	}
	s.symbolMu.RLock()
	extracted, cached := s.symbolCache[cacheKey]
	s.symbolMu.RUnlock()
	if cached {
		return extracted, nil
	}
	p, err := acquireSymbolParser(spec)
	if err != nil {
		return nil, nil
	}
	extracted = extractFileSymbolsWithParser(p, entry.Path, spec, raw)
	releaseSymbolParser(spec.name, p)
	s.symbolMu.Lock()
	if s.symbolCache == nil {
		s.symbolCache = make(map[string][]SymbolItem)
	}
	s.symbolCache[cacheKey] = extracted
	s.symbolMu.Unlock()
	return extracted, nil
}

func (s *Service) getOrBuildSymbolIndex() (*snapshotSymbolIndex, error) {
	indexKey := s.snapshotDigest + "\x00" + denyScopeKey(s.scope.DenyRead)
	return s.sharedCache.getOrLoadSymbolIndex(indexKey, func() (*snapshotSymbolIndex, error) {
		idx := &snapshotSymbolIndex{
			bySymbol:     make(map[string][]SymbolItem),
			defsBySymbol: make(map[string][]SymbolItem),
			byEnclosing:  make(map[string][]SymbolItem),
			bySuperType:  make(map[string][]SymbolItem),
			supported:    make(map[string]bool, len(s.files)),
		}
		for _, entry := range s.files {
			allowed, _ := s.compiledScope.readAccess(entry.Path)
			if !allowed {
				idx.deniedCount++
				continue
			}
			spec, ok := symbolLanguages[strings.ToLower(filepath.Ext(entry.Path))]
			if !ok {
				idx.unsupportedCount++
				continue
			}
			extracted, err := s.loadFileSymbols(entry, spec)
			if err != nil {
				if errors.Is(err, ErrNotText) {
					idx.unsupportedCount++
					continue
				}
				return nil, err
			}
			idx.supported[entry.Path] = true
			for _, item := range extracted {
				idx.bySymbol[item.Symbol] = append(idx.bySymbol[item.Symbol], item)
				if item.Role == "definition" {
					idx.defsBySymbol[item.Symbol] = append(idx.defsBySymbol[item.Symbol], item)
					seenSuper := make(map[string]struct{}, len(item.SuperTypes))
					for _, st := range item.SuperTypes {
						if _, dup := seenSuper[st]; dup {
							continue
						}
						seenSuper[st] = struct{}{}
						idx.bySuperType[st] = append(idx.bySuperType[st], item)
					}
				}
				if item.Role == "reference" && item.Enclosing != "" {
					idx.byEnclosing[item.Enclosing] = append(idx.byEnclosing[item.Enclosing], item)
				}
			}
		}
		return idx, nil
	})
}

func (s *Service) symbolsFromSharedIndex(q SymbolsQuery, mode string, limit int, targets []workspace.FileEntry) (SymbolsResult, error) {
	idx, err := s.getOrBuildSymbolIndex()
	if err != nil {
		return SymbolsResult{}, err
	}
	res := SymbolsResult{ToolVersion: TreeSitterVersion, Items: []SymbolItem{}}

	var bucket []SymbolItem
	switch mode {
	case "definitions":
		bucket = idx.defsBySymbol[q.Symbol]
	case "callees":
		bucket = idx.byEnclosing[q.Symbol]
	case "implementations":
		bucket = idx.bySuperType[q.Symbol]
	default:
		bucket = idx.bySymbol[q.Symbol]
	}

	filterPrefix := strings.TrimSuffix(q.Path, "/")
	exactTarget := ""
	if filterPrefix != "" {
		if _, isFile := s.byPath[q.Path]; isFile {
			exactTarget = q.Path
		}
	}
	pathMatches := func(p string) bool {
		if filterPrefix == "" {
			return true
		}
		if exactTarget != "" {
			return p == exactTarget
		}
		return isPrefixEntry(p, filterPrefix)
	}

	for _, item := range bucket {
		if !pathMatches(item.Path) {
			continue
		}
		// 返回前强制执行当前请求的权限过滤，杜绝跨范围泄漏。
		if allowed, _ := s.compiledScope.readAccess(item.Path); !allowed {
			continue
		}
		if !symbolMatches(item, mode, q.Symbol) {
			continue
		}
		if len(res.Items) >= limit {
			res.Truncated = true
			break
		}
		copied := item
		if len(item.SuperTypes) > 0 {
			copied.SuperTypes = slices.Clone(item.SuperTypes)
		}
		res.Items = append(res.Items, copied)
	}

	checkedAmbiguous := make(map[string]struct{})
	for _, item := range res.Items {
		if _, done := checkedAmbiguous[item.Symbol]; done {
			continue
		}
		checkedAmbiguous[item.Symbol] = struct{}{}
		defs := 0
		for _, d := range idx.defsBySymbol[item.Symbol] {
			if !pathMatches(d.Path) {
				continue
			}
			if allowed, _ := s.compiledScope.readAccess(d.Path); !allowed {
				continue
			}
			defs++
			if defs >= 2 {
				res.Ambiguous = true
				break
			}
		}
		if res.Ambiguous {
			break
		}
	}

	if q.Path == "" {
		res.SkippedDenied = idx.deniedCount
		res.UnsupportedFiles = idx.unsupportedCount
	} else {
		for _, f := range targets {
			if allowed, _ := s.compiledScope.readAccess(f.Path); !allowed {
				res.SkippedDenied++
				continue
			}
			if !idx.supported[f.Path] {
				res.UnsupportedFiles++
			}
		}
	}
	return res, nil
}

// resolveTargetFiles 把可选路径筛选解析为有序快照文件列表。
// 明确传入禁止读取的精确文件时返回 ErrReadDenied，快照外路径返回 ErrOutsideSnapshot。
func (s *Service) resolveTargetFiles(filterPath string) ([]workspace.FileEntry, error) {
	if filterPath == "" {
		return s.files, nil
	}
	if entry, ok := s.byPath[filterPath]; ok {
		if allowed, _ := s.scope.ReadAccess(entry.Path); !allowed {
			return nil, fmt.Errorf("%w: %s", ErrReadDenied, filterPath)
		}
		return []workspace.FileEntry{entry}, nil
	}
	if !s.isDirPrefix(filterPath) {
		return nil, fmt.Errorf("%w: %s", ErrOutsideSnapshot, filterPath)
	}
	entry := strings.TrimSuffix(filterPath, "/")
	dirPrefix := entry + "/"
	startIdx := sort.Search(len(s.files), func(i int) bool { return s.files[i].Path >= entry })
	var out []workspace.FileEntry
	for i := startIdx; i < len(s.files); i++ {
		f := s.files[i]
		if f.Path == entry || strings.HasPrefix(f.Path, dirPrefix) {
			out = append(out, f)
		} else if f.Path > dirPrefix {
			break
		}
	}
	return out, nil
}

func symbolMatches(item SymbolItem, mode, wantSymbol string) bool {
	switch mode {
	case "definitions":
		return item.Role == "definition" && (wantSymbol == "" || item.Symbol == wantSymbol)
	case "references", "callers":
		return item.Role == "reference" && (wantSymbol == "" || item.Symbol == wantSymbol)
	case "callees":
		return item.Role == "reference" && wantSymbol != "" && item.Enclosing == wantSymbol
	case "implementations":
		return item.Role == "definition" && wantSymbol != "" && slices.Contains(item.SuperTypes, wantSymbol)
	default:
		return wantSymbol == "" || item.Symbol == wantSymbol
	}
}

func extractFileSymbolsWithParser(parser *sitter.Parser, path string, spec langSpec, src []byte) []SymbolItem {
	tree := parser.Parse(src, nil)
	if tree == nil {
		return nil
	}
	defer tree.Close()

	lines := bytes.Split(bytes.TrimSuffix(src, []byte("\n")), []byte("\n"))
	var items []SymbolItem
	walkASTScoped(tree.RootNode(), spec.name, src, "", func(node *sitter.Node, enclosing string) {
		item, ok := classifyNode(spec.name, node, src)
		if !ok {
			return
		}
		item.Path = path
		item.Language = spec.name
		item.Enclosing = enclosing
		item.Start = int(node.StartPosition().Row) + 1
		item.End = int(node.EndPosition().Row) + 1
		if item.Start >= 1 && item.Start <= len(lines) {
			line := strings.TrimSuffix(string(lines[item.Start-1]), "\r")
			item.Snippet, _ = clipLine(line, item.Symbol)
		}
		items = append(items, item)
	})
	return items
}

func walkASTScoped(node *sitter.Node, lang string, src []byte, enclosing string, visit func(*sitter.Node, string)) {
	if node == nil {
		return
	}
	visit(node, enclosing)
	nextEnclosing := enclosing
	if fn := enclosingCallableName(lang, node, src); fn != "" {
		nextEnclosing = fn
	}
	count := node.ChildCount()
	for i := uint(0); i < count; i++ {
		walkASTScoped(node.Child(i), lang, src, nextEnclosing, visit)
	}
}

func enclosingCallableName(lang string, node *sitter.Node, src []byte) string {
	kind := node.Kind()
	switch lang {
	case "go":
		if kind == "function_declaration" || kind == "method_declaration" {
			if item, ok := fieldSymbol(node, "name", kind, "definition", src); ok {
				return item.Symbol
			}
		}
	case "python":
		if kind == "function_definition" {
			if item, ok := fieldSymbol(node, "name", kind, "definition", src); ok {
				return item.Symbol
			}
		}
	case "java":
		if kind == "method_declaration" || kind == "constructor_declaration" {
			if item, ok := fieldSymbol(node, "name", kind, "definition", src); ok {
				return item.Symbol
			}
		}
	case "typescript", "tsx":
		if kind == "function_declaration" || kind == "method_definition" {
			if item, ok := fieldSymbol(node, "name", kind, "definition", src); ok {
				return item.Symbol
			}
		}
		if kind == "variable_declarator" {
			val := node.ChildByFieldName("value")
			if val != nil && (val.Kind() == "arrow_function" || val.Kind() == "function_expression") {
				if item, ok := fieldSymbol(node, "name", kind, "definition", src); ok {
					return item.Symbol
				}
			}
		}
	}
	return ""
}

func walkAST(node *sitter.Node, visit func(*sitter.Node)) {
	if node == nil {
		return
	}
	visit(node)
	count := node.ChildCount()
	for i := uint(0); i < count; i++ {
		walkAST(node.Child(i), visit)
	}
}

func classifyNode(lang string, node *sitter.Node, src []byte) (SymbolItem, bool) {
	kind := node.Kind()
	switch lang {
	case "go":
		switch kind {
		case "function_declaration", "method_declaration", "type_spec":
			return fieldSymbol(node, "name", kind, "definition", src)
		case "call_expression":
			return callTargetSymbol(node, "function", kind, src)
		}
	case "python":
		switch kind {
		case "function_definition":
			return fieldSymbol(node, "name", kind, "definition", src)
		case "class_definition":
			item, ok := fieldSymbol(node, "name", kind, "definition", src)
			if ok {
				item.SuperTypes = extractSuperTypes(lang, node, src)
			}
			return item, ok
		case "call":
			return callTargetSymbol(node, "function", kind, src)
		}
	case "java":
		switch kind {
		case "class_declaration", "interface_declaration", "record_declaration":
			item, ok := fieldSymbol(node, "name", kind, "definition", src)
			if ok {
				item.SuperTypes = extractSuperTypes(lang, node, src)
			}
			return item, ok
		case "enum_declaration", "method_declaration", "constructor_declaration":
			return fieldSymbol(node, "name", kind, "definition", src)
		case "method_invocation":
			return fieldSymbol(node, "name", kind, "reference", src)
		case "object_creation_expression":
			return typeTargetSymbol(node, "type", kind, src)
		}
	case "typescript", "tsx":
		switch kind {
		case "class_declaration":
			item, ok := fieldSymbol(node, "name", kind, "definition", src)
			if ok {
				item.SuperTypes = extractSuperTypes(lang, node, src)
			}
			return item, ok
		case "function_declaration", "interface_declaration",
			"type_alias_declaration", "method_definition":
			return fieldSymbol(node, "name", kind, "definition", src)
		case "variable_declarator":
			val := node.ChildByFieldName("value")
			if val != nil && (val.Kind() == "arrow_function" || val.Kind() == "function_expression") {
				return fieldSymbol(node, "name", kind, "definition", src)
			}
		case "call_expression":
			return callTargetSymbol(node, "function", kind, src)
		case "new_expression":
			return callTargetSymbol(node, "constructor", kind, src)
		}
	}
	return SymbolItem{}, false
}

func extractSuperTypes(lang string, node *sitter.Node, src []byte) []string {
	var out []string
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if idx := strings.IndexByte(raw, '<'); idx > 0 {
			raw = raw[:idx]
		}
		if dot := strings.LastIndexByte(raw, '.'); dot >= 0 && dot+1 < len(raw) {
			raw = raw[dot+1:]
		}
		if raw != "" && !slices.Contains(out, raw) {
			out = append(out, raw)
		}
	}
	switch lang {
	case "java":
		for _, field := range []string{"superclass", "interfaces"} {
			sub := node.ChildByFieldName(field)
			if sub == nil {
				continue
			}
			walkAST(sub, func(n *sitter.Node) {
				if n.Kind() == "type_identifier" {
					add(n.Utf8Text(src))
				}
			})
		}
		// 部分 tree-sitter-java 版本把 superclass/interfaces 作为匿名命名子节点而非字段。
		for i := range node.NamedChildCount() {
			ch := node.NamedChild(i)
			if ch.Kind() == "superclass" || ch.Kind() == "super_interfaces" || ch.Kind() == "extends_interfaces" {
				walkAST(ch, func(n *sitter.Node) {
					if n.Kind() == "type_identifier" {
						add(n.Utf8Text(src))
					}
				})
			}
		}
	case "python":
		if supers := node.ChildByFieldName("superclasses"); supers != nil {
			for i := range supers.NamedChildCount() {
				ch := supers.NamedChild(i)
				if ch.Kind() == "identifier" || ch.Kind() == "attribute" {
					add(ch.Utf8Text(src))
				}
			}
		}
	case "typescript", "tsx":
		for i := range node.NamedChildCount() {
			ch := node.NamedChild(i)
			if ch.Kind() == "class_heritage" {
				walkAST(ch, func(n *sitter.Node) {
					if n.Kind() == "identifier" || n.Kind() == "type_identifier" {
						add(n.Utf8Text(src))
					}
				})
			}
		}
	}
	return out
}

func fieldSymbol(node *sitter.Node, field, kind, role string, src []byte) (SymbolItem, bool) {
	target := node.ChildByFieldName(field)
	if target == nil {
		return SymbolItem{}, false
	}
	name := strings.TrimSpace(target.Utf8Text(src))
	if name == "" {
		return SymbolItem{}, false
	}
	return SymbolItem{Symbol: name, Kind: kind, Role: role}, true
}

func callTargetSymbol(node *sitter.Node, field, kind string, src []byte) (SymbolItem, bool) {
	fn := node.ChildByFieldName(field)
	if fn == nil {
		return SymbolItem{}, false
	}
	switch fn.Kind() {
	case "selector_expression":
		if sub := fn.ChildByFieldName("field"); sub != nil {
			fn = sub
		}
	case "attribute":
		if sub := fn.ChildByFieldName("attribute"); sub != nil {
			fn = sub
		}
	case "member_expression":
		if sub := fn.ChildByFieldName("property"); sub != nil {
			fn = sub
		}
	}
	name := strings.TrimSpace(fn.Utf8Text(src))
	if name == "" {
		return SymbolItem{}, false
	}
	return SymbolItem{Symbol: name, Kind: kind, Role: "reference"}, true
}

func typeTargetSymbol(node *sitter.Node, field, kind string, src []byte) (SymbolItem, bool) {
	typ := node.ChildByFieldName(field)
	if typ == nil {
		return SymbolItem{}, false
	}
	if typ.Kind() == "generic_type" && typ.NamedChildCount() > 0 {
		typ = typ.NamedChild(0)
	}
	name := strings.TrimSpace(typ.Utf8Text(src))
	if name == "" {
		return SymbolItem{}, false
	}
	return SymbolItem{Symbol: name, Kind: kind, Role: "reference"}, true
}
