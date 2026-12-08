// Package tools 提供快照源码的正式查询：分页目录、文本检索、分段原文、
// 读取范围判定与覆盖汇总。CLI 与后续 WorkerHost 使用同一实现。
package tools

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// ErrInvalidScope 由本包定义，供工具层返回。
var ErrInvalidScope = errors.New("invalid scope entry")

// Role 是文件相对当前审查范围的角色。
type Role int

const (
	RolePrimary   Role = iota // 分析对象之内
	RoleAuxiliary             // 分析对象之外，作为辅助证据读取
	RoleDenied                // 用户明确禁止读取
)

func (r Role) String() string {
	switch r {
	case RolePrimary:
		return "primary"
	case RoleAuxiliary:
		return "auxiliary"
	default:
		return "denied"
	}
}

// Scope 描述一次审查的读取边界。零值即默认：整个快照都是分析对象，
// 所有文件均可读取。条目可以是精确文件路径或目录前缀（以 / 结尾与否
// 均可，匹配时按前缀目录语义处理）。
type Scope struct {
	// Focus 是审查重点，只影响调查顺序，不改变任何边界。
	Focus string
	// Analyze 限定分析对象；为空表示整个快照。范围外的读取仍允许
	// （核对调用方与保护措施），覆盖记录按辅助取证区分。
	Analyze []string
	// DenyRead 明确禁止读取的路径或目录，优先级最高，不可被其他规则放开。
	DenyRead []string
}

type pathMatcher struct {
	exact map[string]struct{}
}

func compilePathMatcher(entries []string) pathMatcher {
	if len(entries) == 0 {
		return pathMatcher{}
	}
	exact := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		entry = strings.TrimSuffix(entry, "/")
		if entry != "" {
			exact[entry] = struct{}{}
		}
	}
	return pathMatcher{exact: exact}
}

func (m pathMatcher) matches(path string) bool {
	if len(m.exact) == 0 {
		return false
	}
	if _, ok := m.exact[path]; ok {
		return true
	}
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			if _, ok := m.exact[path[:i]]; ok {
				return true
			}
		}
	}
	return false
}

type compiledScope struct {
	deny       pathMatcher
	analyze    pathMatcher
	hasAnalyze bool
}

func (s Scope) compile() compiledScope {
	return compiledScope{
		deny:       compilePathMatcher(s.DenyRead),
		analyze:    compilePathMatcher(s.Analyze),
		hasAnalyze: len(s.Analyze) > 0,
	}
}

func (cs compiledScope) readAccess(path string) (allowed bool, role Role) {
	if cs.deny.matches(path) {
		return false, RoleDenied
	}
	if !cs.hasAnalyze || cs.analyze.matches(path) {
		return true, RolePrimary
	}
	return true, RoleAuxiliary
}

// ReadAccess 判定路径的读取权限与角色。deny 优先于一切；analyze 为空时
// 全部文件都是分析对象。
func (s Scope) ReadAccess(path string) (allowed bool, role Role) {
	if matches(path, s.DenyRead) {
		return false, RoleDenied
	}
	if len(s.Analyze) == 0 || matches(path, s.Analyze) {
		return true, RolePrimary
	}
	return true, RoleAuxiliary
}

// isPrefixEntry 判断路径是否命中单个范围条目：精确相等或位于该条目目录之下。
// entry 须已去掉尾随 "/"。
func isPrefixEntry(path, entry string) bool {
	return path == entry || strings.HasPrefix(path, entry+"/")
}

// matches 判断路径是否命中任一条目：条目是目录前缀时匹配其下所有文件。
func matches(path string, entries []string) bool {
	for _, entry := range entries {
		entry = strings.TrimSuffix(entry, "/")
		if entry == "" {
			continue
		}
		if isPrefixEntry(path, entry) {
			return true
		}
	}
	return false
}

// Validate 校验范围条目都能在快照清单中定位：精确文件路径，或至少命中
// 一个文件的目录前缀。不存在的路径、带 ./ 或绝对路径等非规范形式一律
// 无效——静默忽略会让用户以为限制了实际没有生效。
func (s Scope) Validate(paths []string) error {
	sorted := paths
	if !slices.IsSorted(paths) {
		sorted = slices.Clone(paths)
		slices.Sort(sorted)
	}
	pathSet := make(map[string]struct{}, len(sorted))
	for _, p := range sorted {
		pathSet[p] = struct{}{}
	}
	hasMatch := func(entry string) bool {
		entry = strings.TrimSuffix(entry, "/")
		if _, ok := pathSet[entry]; ok {
			return true
		}
		pref := entry + "/"
		idx := sort.SearchStrings(sorted, pref)
		return idx < len(sorted) && strings.HasPrefix(sorted[idx], pref)
	}

	var invalid []string
	check := func(entries []string, kind string) {
		for _, entry := range entries {
			if entry == "" {
				invalid = append(invalid, kind+": 空条目")
				continue
			}
			if pathIsDirty(entry) {
				invalid = append(invalid, kind+": "+entry+"（非规范相对路径）")
				continue
			}
			if !hasMatch(entry) {
				invalid = append(invalid, kind+": "+entry+"（快照内不存在）")
			}
		}
	}
	check(s.Analyze, "analyze")
	check(s.DenyRead, "deny-read")
	if len(invalid) > 0 {
		return fmt.Errorf("%w: %s", ErrInvalidScope, strings.Join(invalid, "; "))
	}
	return nil
}

// pathIsDirty 拒绝非规范形式：绝对路径、反斜杠、./ 前缀、内部 . / .. 段。
// 尾随 "/" 是 Scope 允许的目录前缀写法，先去掉再检查。
func pathIsDirty(entry string) bool {
	entry = strings.TrimSuffix(entry, "/")
	if entry == "" || strings.HasPrefix(entry, "/") || strings.Contains(entry, "\\") {
		return true
	}
	for _, seg := range strings.Split(entry, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return true
		}
	}
	return false
}
