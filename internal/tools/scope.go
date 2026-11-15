// Package tools 提供快照源码的正式查询：分页目录、文本检索、分段原文、
// 读取范围判定与覆盖汇总。CLI 与后续 WorkerHost 使用同一实现。
package tools

import "strings"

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

// matches 判断路径是否命中任一条目：条目是目录前缀时匹配其下所有文件。
func matches(path string, entries []string) bool {
	for _, entry := range entries {
		entry = strings.TrimSuffix(entry, "/")
		if entry == "" {
			continue
		}
		if path == entry || strings.HasPrefix(path, entry+"/") {
			return true
		}
	}
	return false
}
