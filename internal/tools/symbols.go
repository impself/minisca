package tools

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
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

// SymbolsQuery 描述结构导航查询条件。Mode 可选 all / definitions / references。
type SymbolsQuery struct {
	Path   string
	Symbol string
	Mode   string
	Limit  int
}

// SymbolItem 是单条定义或调用引用位置。Start/End 为 1-based 行号。
type SymbolItem struct {
	Path     string `json:"path"`
	Language string `json:"language"`
	Symbol   string `json:"symbol"`
	Kind     string `json:"kind"`
	Role     string `json:"role"`
	Start    int    `json:"start"`
	End      int    `json:"end"`
	Snippet  string `json:"snippet"`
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
	if mode != "all" && mode != "definitions" && mode != "references" {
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

	res := SymbolsResult{ToolVersion: TreeSitterVersion, Items: []SymbolItem{}}
	defCounts := map[string]int{}
	parsers := map[string]*sitter.Parser{}
	defer func() {
		for _, p := range parsers {
			p.Close()
		}
	}()
	for _, entry := range targets {
		allowed, _ := s.scope.ReadAccess(entry.Path)
		if !allowed {
			res.SkippedDenied++
			continue
		}
		spec, ok := symbolLanguages[strings.ToLower(filepath.Ext(entry.Path))]
		if !ok {
			res.UnsupportedFiles++
			continue
		}
		raw, err := s.readVerifiedBytes(entry)
		if err != nil {
			if errors.Is(err, ErrNotText) {
				res.UnsupportedFiles++
				continue
			}
			return SymbolsResult{}, err
		}
		cacheKey := entry.Path + "\x00" + entry.SHA256
		s.symbolMu.RLock()
		extracted, cached := s.symbolCache[cacheKey]
		s.symbolMu.RUnlock()
		if !cached {
			p := parsers[spec.name]
			if p == nil {
				p = sitter.NewParser()
				if err := p.SetLanguage(sitter.NewLanguage(spec.lang())); err != nil {
					p.Close()
					continue
				}
				parsers[spec.name] = p
			}
			extracted = extractFileSymbolsWithParser(p, entry.Path, spec, raw)
			s.symbolMu.Lock()
			if s.symbolCache == nil {
				s.symbolCache = make(map[string][]SymbolItem)
			}
			s.symbolCache[cacheKey] = extracted
			s.symbolMu.Unlock()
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
			res.Items = append(res.Items, item)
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
	prefix := strings.TrimSuffix(filterPath, "/") + "/"
	var out []workspace.FileEntry
	for _, f := range s.files {
		if strings.HasPrefix(f.Path, prefix) {
			out = append(out, f)
		}
	}
	return out, nil
}

func symbolMatches(item SymbolItem, mode, wantSymbol string) bool {
	if mode == "definitions" && item.Role != "definition" {
		return false
	}
	if mode == "references" && item.Role != "reference" {
		return false
	}
	return wantSymbol == "" || item.Symbol == wantSymbol
}

func extractFileSymbolsWithParser(parser *sitter.Parser, path string, spec langSpec, src []byte) []SymbolItem {
	tree := parser.Parse(src, nil)
	if tree == nil {
		return nil
	}
	defer tree.Close()

	lines := bytes.Split(bytes.TrimSuffix(src, []byte("\n")), []byte("\n"))
	var items []SymbolItem
	walkAST(tree.RootNode(), func(node *sitter.Node) {
		item, ok := classifyNode(spec.name, node, src)
		if !ok {
			return
		}
		item.Path = path
		item.Language = spec.name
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
		case "function_definition", "class_definition":
			return fieldSymbol(node, "name", kind, "definition", src)
		case "call":
			return callTargetSymbol(node, "function", kind, src)
		}
	case "java":
		switch kind {
		case "class_declaration", "interface_declaration", "enum_declaration",
			"record_declaration", "method_declaration", "constructor_declaration":
			return fieldSymbol(node, "name", kind, "definition", src)
		case "method_invocation":
			return fieldSymbol(node, "name", kind, "reference", src)
		case "object_creation_expression":
			return typeTargetSymbol(node, "type", kind, src)
		}
	case "typescript", "tsx":
		switch kind {
		case "function_declaration", "class_declaration", "interface_declaration",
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
