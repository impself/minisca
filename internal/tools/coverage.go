package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"sync"
)

// fileCoverage 是单文件的读取状态。
type fileCoverage struct {
	role       Role
	ranges     [][2]int // 有序且互不重叠的 [start, end] 行区间
	totalLines int      // 0 表示尚未读取、总行数未知
}

// Coverage 汇总本次审查中每个文件的实际读取区间。进程内实现，
// 随任务目录持久化；并发安全。
type Coverage struct {
	mu    sync.RWMutex
	files map[string]*fileCoverage
	order []string // 报告输出的稳定顺序
}

type coverageJournalEntry struct {
	Path       string `json:"p"`
	Start      int    `json:"s"`
	End        int    `json:"e"`
	TotalLines int    `json:"t"`
}

func NewCoverage(paths []string, scope Scope) *Coverage {
	cs := scope.compile()
	c := &Coverage{
		files: make(map[string]*fileCoverage, len(paths)),
		order: make([]string, len(paths)),
	}
	for i, path := range paths {
		_, role := cs.readAccess(path)
		c.files[path] = &fileCoverage{role: role}
		c.order[i] = path
	}
	return c
}

// Record 记录一次成功读取；totalLines 为该文件总行数（首次读取时提供）。
func (c *Coverage) Record(path string, start, end, totalLines int) {
	if start < 1 || end < start {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	f, ok := c.files[path]
	if !ok {
		return
	}
	if totalLines > f.totalLines {
		f.totalLines = totalLines
	}
	f.ranges = insertRange(f.ranges, start, end)
}

// coverageFile 是覆盖持久化的单文件结构；角色由加载时的 Scope 重算，
// 不落盘。区间为有序且互不重叠的 [start, end]。
type coverageFile struct {
	Ranges     [][2]int `json:"ranges"`
	TotalLines int      `json:"total_lines"`
}

type coverageData struct {
	Files map[string]coverageFile `json:"files"`
}

func coverageJournalPath(path string) string {
	return path + ".journal"
}

// LoadCoverage 从磁盘读取既有覆盖（含未压缩的追加日志）。文件不存在是正常初始状态（空数据）；
// 已有记录但不可读或损坏时返回错误——读取记录是累加的审计材料，
// 调用方必须停止并保留现场，不允许静默当作空记录后写回覆盖。
func LoadCoverage(path string) (coverageData, error) {
	data := coverageData{Files: map[string]coverageFile{}}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return data, err
		}
	} else {
		if err := json.Unmarshal(raw, &data); err != nil {
			return coverageData{Files: map[string]coverageFile{}}, err
		}
		if data.Files == nil {
			data.Files = map[string]coverageFile{}
		}
	}

	jRaw, jErr := os.ReadFile(coverageJournalPath(path))
	if jErr != nil {
		if errors.Is(jErr, os.ErrNotExist) {
			return data, nil
		}
		return coverageData{Files: map[string]coverageFile{}}, jErr
	}
	for _, line := range bytes.Split(jRaw, []byte{'\n'}) {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		var rec coverageJournalEntry
		if err := json.Unmarshal(trimmed, &rec); err != nil {
			return coverageData{Files: map[string]coverageFile{}}, err
		}
		if rec.Path == "" || rec.Start < 1 || rec.End < rec.Start {
			continue
		}
		cf := data.Files[rec.Path]
		if rec.TotalLines > cf.TotalLines {
			cf.TotalLines = rec.TotalLines
		}
		cf.Ranges = insertRange(cf.Ranges, rec.Start, rec.End)
		data.Files[rec.Path] = cf
	}
	return data, nil
}

// FileReport 是覆盖查询中一个文件的展示行。
type FileReport struct {
	Path       string
	Role       Role
	Ranges     [][2]int
	ReadLines  int
	TotalLines int // 0 表示未读取、未知
	Partial    bool
}

// MarshalCoverage 输出当前覆盖的持久化形式（仅包含已读取或已知总行数的条目，避免大仓库空占位膨胀）。
func (c *Coverage) MarshalCoverage() ([]byte, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	data := coverageData{Files: make(map[string]coverageFile)}
	for path, f := range c.files {
		if len(f.ranges) == 0 && f.totalLines == 0 {
			continue
		}
		rangesCopy := append([][2]int(nil), f.ranges...)
		data.Files[path] = coverageFile{Ranges: rangesCopy, TotalLines: f.totalLines}
	}
	return json.Marshal(data)
}

// mergeLoaded 把磁盘上的既有区间并入当前覆盖（取并集，行数以更大值为准）。
func (c *Coverage) mergeLoaded(loaded coverageData) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for path, stored := range loaded.Files {
		f, ok := c.files[path]
		if !ok {
			continue // 快照外的历史记录不进入本次覆盖
		}
		if stored.TotalLines > f.totalLines {
			f.totalLines = stored.TotalLines
		}
		for _, r := range stored.Ranges {
			if r[0] < 1 || r[1] < r[0] {
				continue
			}
			f.ranges = insertRange(f.ranges, r[0], r[1])
		}
	}
}

// Report 按清单顺序返回全部文件的覆盖状态。
func (c *Coverage) Report() []FileReport {
	c.mu.RLock()
	defer c.mu.RUnlock()
	reports := make([]FileReport, 0, len(c.order))
	for _, path := range c.order {
		f := c.files[path]
		read := 0
		for _, r := range f.ranges {
			read += r[1] - r[0] + 1
		}
		partial := read > 0 && (f.totalLines == 0 || read < f.totalLines)
		rangesCopy := append([][2]int(nil), f.ranges...)
		reports = append(reports, FileReport{
			Path:       path,
			Role:       f.role,
			Ranges:     rangesCopy,
			ReadLines:  read,
			TotalLines: f.totalLines,
			Partial:    partial,
		})
	}
	return reports
}

// Contains 判断行区间 [start, end] 是否整体落在已读区间内（引用核验：
// 未读或非法区间均无效）。
func (c *Coverage) Contains(path string, start, end int) bool {
	if start < 1 || end < start {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	f, ok := c.files[path]
	if !ok {
		return false
	}
	remaining := end - start + 1
	for _, r := range f.ranges {
		if r[0] > end {
			break
		}
		if r[1] < start {
			continue
		}
		overlap := min(r[1], end) - max(r[0], start) + 1
		remaining -= overlap
		if remaining <= 0 {
			return true
		}
	}
	return remaining <= 0
}

// insertRange 把新区间合并进有序互不重叠的区间列表。
func insertRange(ranges [][2]int, start, end int) [][2]int {
	if start < 1 || end < start {
		return ranges
	}
	i := sort.Search(len(ranges), func(i int) bool { return ranges[i][1] >= start-1 })
	j := sort.Search(len(ranges), func(i int) bool { return ranges[i][0] > end+1 })
	lo, hi := start, end
	if i < j {
		lo = min(lo, ranges[i][0])
		hi = max(hi, ranges[j-1][1])
	}
	merged := append(ranges[:i:i], [2]int{lo, hi})
	return append(merged, ranges[j:]...)
}
