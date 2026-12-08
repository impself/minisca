package tools

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/impself/minisca/internal/workspace"
)

// 单次读取与单行检索的上限：与 Agent 工具协议共用同一组边界。
const (
	MaxReadLines    = 1000
	ReadMaxBytes    = 128000
	SearchLineWidth = 200 // 命中片段单行最长字符数，超出截断标示
)

// 工具层哨兵错误：CLI 与 HTTP 层据此给出稳定提示，不回传文件内容。
var (
	ErrOutsideSnapshot = errors.New("path outside snapshot")
	ErrReadDenied      = errors.New("read denied by scope")
	ErrNotFile         = errors.New("path is a directory")
	ErrLineRange       = errors.New("line range outside file")
	ErrContentChanged  = errors.New("content differs from snapshot")
	ErrNotText         = errors.New("not UTF-8 source")
	ErrLineTooLong     = errors.New("line exceeds per-read byte limit")
	ErrCoverageState   = errors.New("coverage record unusable")
)

// Service 面向一份固定快照提供查询；files 必须是清单的字典序副本。
// coveragePath 非空时读取记录跨进程持久化到该文件（加载并集，读取后写回）。
type Service struct {
	root           *os.Root
	files          []workspace.FileEntry
	byPath         map[string]workspace.FileEntry
	scope          Scope
	cov            *Coverage
	covPath        string
	covWriteMu     sync.Mutex
	symbolMu       sync.RWMutex
	symbolCache    map[string][]SymbolItem
	sharedCache    *SharedCache
	snapshotDigest string
}

// WithSharedCache 绑定进程级只读共享缓存与不可变快照摘要，供跨阶段并发 Worker 复用解析结果。
// 返回自身便于链式装配；cache 为 nil 或 snapshotDigest 为空时保持直读行为。
func (s *Service) WithSharedCache(cache *SharedCache, snapshotDigest string) *Service {
	s.sharedCache = cache
	s.snapshotDigest = strings.TrimSpace(snapshotDigest)
	return s
}

// NewService 装配查询服务。范围条目必须能在快照清单中定位（精确文件
// 或目录前缀），覆盖记录损坏时返回错误——不静默清空既有读取依据。
func NewService(root *os.Root, files []workspace.FileEntry, scope Scope, coveragePath string) (*Service, error) {
	byPath := make(map[string]workspace.FileEntry, len(files))
	paths := make([]string, len(files))
	for i, f := range files {
		byPath[f.Path] = f
		paths[i] = f.Path
	}
	if err := scope.Validate(paths); err != nil {
		return nil, err
	}
	cov := NewCoverage(paths, scope)
	if coveragePath != "" {
		loaded, err := LoadCoverage(coveragePath)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrCoverageState, coveragePath, err)
		}
		cov.mergeLoaded(loaded)
	}
	return &Service{root: root, files: files, byPath: byPath, scope: scope, cov: cov, covPath: coveragePath}, nil
}

func (s *Service) Close() error { return s.root.Close() }

// saveCoverage 把当前覆盖原子写回磁盘。覆盖记录是累加的审计材料，保存
// 失败随读取错误返回，由调用方决定暴露方式，不得静默丢弃。
func (s *Service) saveCoverage() error {
	if s.covPath == "" {
		return nil
	}
	s.covWriteMu.Lock()
	defer s.covWriteMu.Unlock()
	data, err := s.cov.MarshalCoverage()
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.covPath)
	tmp, err := os.CreateTemp(dir, ".coverage-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, s.covPath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// Coverage 返回本次服务的覆盖记录；读取动作实时写入。
func (s *Service) Coverage() *Coverage { return s.cov }

// FreshCoverage 返回一份从空开始的覆盖记录（含全部清单文件的角色），
// 供调用方单独跟踪单次运行的读取，不与任务级累积记录混用。
func (s *Service) FreshCoverage() *Coverage {
	paths := make([]string, len(s.files))
	for i, f := range s.files {
		paths[i] = f.Path
	}
	return NewCoverage(paths, s.scope)
}

// TreeResult 是分页目录；Next 为继续查询的 offset，0 表示没有更多。
type TreeResult struct {
	Files []workspace.FileEntry
	Next  int
	Total int
}

// Tree 按 prefix 过滤返回一页文件清单。prefix 为空表示整个快照；
// 目录前缀匹配其下所有文件。
func (s *Service) Tree(prefix string, offset, limit int) (TreeResult, error) {
	if limit < 1 || offset < 0 {
		return TreeResult{}, fmt.Errorf("tree: limit=%d offset=%d", limit, offset)
	}
	prefix = strings.TrimSuffix(prefix, "/")
	var matched []workspace.FileEntry
	for _, f := range s.files {
		if prefix == "" || isPrefixEntry(f.Path, prefix) {
			matched = append(matched, f)
		}
	}
	if offset >= len(matched) {
		return TreeResult{Files: []workspace.FileEntry{}, Total: len(matched)}, nil
	}
	end := min(offset+limit, len(matched))
	page := append([]workspace.FileEntry{}, matched[offset:end]...)
	next := 0
	if end < len(matched) {
		next = end
	}
	return TreeResult{Files: page, Next: next, Total: len(matched)}, nil
}

// SearchHit 是一处文本命中；Snippet 超过单行宽度时截断并标示。
type SearchHit struct {
	Path      string   `json:"path"`
	Line      int      `json:"line"`
	Snippet   string   `json:"snippet"`
	Truncated bool     `json:"truncated"`
	Before    []string `json:"before,omitempty"`
	After     []string `json:"after,omitempty"`
}

// SearchOptions 控制增强检索：支持正则、忽略大小写、路径前缀过滤与上下文行预览。
type SearchOptions struct {
	Needle          string
	FromPath        string
	FromLine        int
	Limit           int
	PathPrefix      string
	Regex           bool
	CaseInsensitive bool
	ContextLines    int
}

// SearchResult 是一页命中；NextPath/NextLine 是继续查询的游标（从该行
// 起**包含**继续，保证溢出行在下一页重新被发现），HasMore 为 false 表示
// 检索完毕。
type SearchResult struct {
	Hits          []SearchHit
	NextPath      string
	NextLine      int
	HasMore       bool
	SkippedNonUTF int // 非 UTF-8 文件跳过数（不进入结果）
	SkippedDenied int // 读取范围拒绝的文件数（内容不进入结果）
}

// Search 在快照内逐文件逐行检索子串（大小写敏感），从 fromPath:fromLine
// 行起（含）继续。命中不改变覆盖记录——检索只用于定位，原文须经 Read 取得。
func (s *Service) Search(needle, fromPath string, fromLine, limit int) (SearchResult, error) {
	return s.SearchWithOptions(SearchOptions{
		Needle:   needle,
		FromPath: fromPath,
		FromLine: fromLine,
		Limit:    limit,
	})
}

// SearchWithOptions 支持字面/正则检索、大小写选项、目录前缀过滤及前后上下文预览。
func (s *Service) SearchWithOptions(opts SearchOptions) (SearchResult, error) {
	if opts.Needle == "" || opts.Limit < 1 {
		return SearchResult{}, fmt.Errorf("search: empty needle or limit=%d", opts.Limit)
	}
	var re *regexp.Regexp
	if opts.Regex {
		expr := opts.Needle
		if opts.CaseInsensitive {
			expr = "(?i)" + expr
		}
		var err error
		re, err = regexp.Compile(expr)
		if err != nil {
			return SearchResult{}, fmt.Errorf("search: invalid regex: %w", err)
		}
	}
	lowerNeedle := ""
	if !opts.Regex && opts.CaseInsensitive {
		lowerNeedle = strings.ToLower(opts.Needle)
	}
	prefix := strings.TrimSuffix(opts.PathPrefix, "/")
	ctxLines := min(max(opts.ContextLines, 0), 5)

	res := SearchResult{Hits: []SearchHit{}}
	started := opts.FromPath == ""
	for _, f := range s.files {
		if prefix != "" && !isPrefixEntry(f.Path, prefix) {
			continue
		}
		if !started {
			if f.Path < opts.FromPath {
				continue
			}
			started = true
		}
		allowed, _ := s.scope.ReadAccess(f.Path)
		if !allowed {
			res.SkippedDenied++
			continue
		}
		lines, err := s.readLines(f)
		if err != nil {
			if errors.Is(err, ErrNotText) {
				res.SkippedNonUTF++
				continue
			}
			return SearchResult{}, err
		}
		firstLine := 1
		if f.Path == opts.FromPath {
			// 游标行从 1 计数；缺省 0 或误填负数都从首行开始。
			firstLine = max(opts.FromLine, 1)
		}
		for i := firstLine; i <= len(lines); i++ {
			line := lines[i-1]
			matchAnchor := opts.Needle
			if re != nil {
				loc := re.FindStringIndex(line)
				if loc == nil {
					continue
				}
				matchAnchor = line[loc[0]:loc[1]]
			} else if opts.CaseInsensitive {
				if !strings.Contains(strings.ToLower(line), lowerNeedle) {
					continue
				}
			} else if !strings.Contains(line, opts.Needle) {
				continue
			}
			if len(res.Hits) >= opts.Limit {
				// 游标指向溢出行自身：续读包含该行，避免丢失。
				res.NextPath, res.NextLine, res.HasMore = f.Path, i, true
				return res, nil
			}
			snippet, trunc := clipLine(line, matchAnchor)
			hit := SearchHit{Path: f.Path, Line: i, Snippet: snippet, Truncated: trunc}
			if ctxLines > 0 {
				for b := max(1, i-ctxLines); b < i; b++ {
					s, _ := clipLine(lines[b-1], "")
					hit.Before = append(hit.Before, fmt.Sprintf("%d: %s", b, s))
				}
				for a := i + 1; a <= min(len(lines), i+ctxLines); a++ {
					s, _ := clipLine(lines[a-1], "")
					hit.After = append(hit.After, fmt.Sprintf("%d: %s", a, s))
				}
			}
			res.Hits = append(res.Hits, hit)
		}
	}
	return res, nil
}

// clipLine 截取命中附近片段：定位首个命中，保留前后文不超过单行宽度。
func clipLine(line, needle string) (string, bool) {
	runes := []rune(line)
	if len(runes) <= SearchLineWidth {
		return strings.TrimSpace(line), false
	}
	at := strings.Index(line, needle)
	if at < 0 {
		at = 0
	}
	center := utf8.RuneCountInString(line[:at]) + len([]rune(needle))/2
	lo := max(0, center-SearchLineWidth/2)
	hi := min(len(runes), lo+SearchLineWidth)
	lo = max(0, hi-SearchLineWidth)
	return strings.TrimSpace(string(runes[lo:hi])), true
}

// ReadResult 是一次原文读取。Lines 带行号前缀（"12: code"）；达到行数
// 或字节上限时截断并给出继续位置。
type ReadResult struct {
	Path         string
	Start, End   int
	TotalLines   int
	SHA256       string
	Lines        []string
	Bytes        int
	Truncated    bool
	ContinueLine int
	Role         Role
}

// Read 返回 [start, end] 闭区间的原文。校验顺序：快照内（目录路径与
// 快照外均拒绝）→ 范围允许 → 行区间有效 → 内容与快照一致且为 UTF-8
// 文本。成功读取写入覆盖记录。
func (s *Service) Read(path string, start, end int) (ReadResult, error) {
	entry, ok := s.byPath[path]
	if !ok {
		if s.isDirPrefix(path) {
			return ReadResult{}, fmt.Errorf("%w: %s", ErrNotFile, path)
		}
		return ReadResult{}, fmt.Errorf("%w: %s", ErrOutsideSnapshot, path)
	}
	allowed, role := s.scope.ReadAccess(path)
	if !allowed {
		// 拒绝原因不含文件内容。
		return ReadResult{}, fmt.Errorf("%w: %s", ErrReadDenied, path)
	}
	lines, err := s.readLines(entry)
	if err != nil {
		return ReadResult{}, err
	}
	total := len(lines)
	if start < 1 || end < start {
		return ReadResult{}, fmt.Errorf("%w: %s lines 1-%d, want %d-%d",
			ErrLineRange, path, total, start, end)
	}
	// end 超出文件末行时钳制到末行：请求“读到第 N 行”而文件更短，
	// 按实际长度返回（实测：显式拒绝会浪费模型一整轮调用）。
	if end > total {
		end = total
	}
	// start 越过末行时钳制后 end < start：倒置区间会破坏覆盖记录的
	// 有序不变量，按非法区间拒绝。
	if end < start {
		return ReadResult{}, fmt.Errorf("%w: %s lines 1-%d, want %d-%d",
			ErrLineRange, path, total, start, end)
	}

	out := ReadResult{
		Path: path, Start: start, End: start - 1,
		TotalLines: total, SHA256: entry.SHA256, Role: role,
	}
	for i := start; i <= end && len(out.Lines) < MaxReadLines; i++ {
		numbered := fmt.Sprintf("%d: %s", i, lines[i-1])
		if out.Bytes+len(numbered) > ReadMaxBytes {
			if len(out.Lines) == 0 {
				return ReadResult{}, fmt.Errorf("%w: %s:%d exceeds %d bytes per read",
					ErrLineTooLong, path, i, ReadMaxBytes)
			}
			break
		}
		out.Lines = append(out.Lines, numbered)
		out.Bytes += len(numbered)
		out.End = i
	}
	if out.End < end {
		out.Truncated = true
		out.ContinueLine = out.End + 1
	}
	s.cov.Record(path, out.Start, out.End, total)
	return out, s.saveCoverage()
}

// LineCount 返回文件总行数（供默认 end-line 钳制到实际末行）。
// 显式指定的越行区间仍由 Read 拒绝。
func (s *Service) LineCount(path string) (int, error) {
	entry, ok := s.byPath[path]
	if !ok {
		return 0, fmt.Errorf("%w: %s", ErrOutsideSnapshot, path)
	}
	if allowed, _ := s.scope.ReadAccess(path); !allowed {
		return 0, fmt.Errorf("%w: %s", ErrReadDenied, path)
	}
	lines, err := s.readLines(entry)
	if err != nil {
		return 0, err
	}
	return len(lines), nil
}

// isDirPrefix 判断路径是否应按"目录式引用"报错：自身是已知文件（如
// small.go/），或是快照内某文件的目录前缀。
func (s *Service) isDirPrefix(path string) bool {
	trimmed := strings.TrimSuffix(path, "/")
	if _, isFile := s.byPath[trimmed]; isFile {
		return true
	}
	prefix := trimmed + "/"
	for _, f := range s.files {
		if strings.HasPrefix(f.Path, prefix) {
			return true
		}
	}
	return false
}

// readVerifiedBytes 读取并校验快照文件原始字节与 UTF-8 有效性。
// 启用 SharedCache 时按 (snapshotDigest, path, sha256) 复用已校验字节，调用方不得修改返回切片。
func (s *Service) readVerifiedBytes(entry workspace.FileEntry) ([]byte, error) {
	if s.sharedCache != nil && s.snapshotDigest != "" && entry.SHA256 != "" {
		cf, err := s.loadCachedFile(entry)
		if err != nil {
			return nil, err
		}
		return cf.raw, nil
	}
	return s.readVerifiedBytesUncached(entry)
}

func (s *Service) readVerifiedBytesUncached(entry workspace.FileEntry) ([]byte, error) {
	f, err := s.root.Open(entry.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != entry.SHA256 {
		return nil, fmt.Errorf("%w: %s", ErrContentChanged, entry.Path)
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return nil, fmt.Errorf("%w: %s", ErrNotText, entry.Path)
	}
	return raw, nil
}

func (s *Service) loadCachedFile(entry workspace.FileEntry) (cachedFile, error) {
	key := s.snapshotDigest + "\x00" + entry.Path + "\x00" + entry.SHA256
	return s.sharedCache.getOrLoadFile(key, func() (cachedFile, error) {
		raw, err := s.readVerifiedBytesUncached(entry)
		if err != nil {
			return cachedFile{}, err
		}
		return cachedFile{raw: raw, lines: splitLines(raw)}, nil
	})
}

// readLines 校验内容摘要与文本有效性后按行拆分；\r\n 归一为无 \r 文本。
// 单文件解压上限 50 MiB，经 os.Root 打开后整读即可。
func (s *Service) readLines(entry workspace.FileEntry) ([]string, error) {
	if s.sharedCache != nil && s.snapshotDigest != "" && entry.SHA256 != "" {
		cf, err := s.loadCachedFile(entry)
		if err != nil {
			return nil, err
		}
		return cf.lines, nil
	}
	raw, err := s.readVerifiedBytesUncached(entry)
	if err != nil {
		return nil, err
	}
	return splitLines(raw), nil
}
