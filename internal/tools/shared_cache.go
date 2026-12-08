package tools

import (
	"container/list"
	"context"
	"slices"
	"strings"
	"sync"
)

const (
	defaultMaxFileCacheBytes  = 64 << 20 // 64 MiB：全进程共享已校验文件文本上限
	defaultMaxSingleFileBytes = 4 << 20  // 4 MiB：超大单文件不入缓存，避免驱逐热文件
	defaultMaxSymbolFiles     = 4096
	defaultMaxSymbolIndexes   = 16
	defaultMaxSurfaceFiles    = 4096
	defaultMaxSemgrepEntries  = 64
)

// SharedCacheConfig 控制进程级快照只读缓存的内存边界。零值使用默认上限。
type SharedCacheConfig struct {
	MaxFileBytes       int64
	MaxSingleFileBytes int64
	MaxSymbolFiles     int
	MaxSymbolIndexes   int
	MaxSurfaceFiles    int
	MaxSemgrepEntries  int
}

type cachedFile struct {
	raw   []byte
	lines []string
}

type cachedFileSurface struct {
	entries        []AttackSurfaceEntry
	notes          []AttackSurfaceNote
	hasParseError  bool
	hintsTruncated bool
}

// snapshotSymbolIndex 是面向单一 (snapshotDigest, denyScope) 的全快照符号倒排索引。
// 所有切片均按快照文件字典序与文件内出现顺序排列，查询时只需检查目标桶并再次校验 Scope。
type snapshotSymbolIndex struct {
	bySymbol         map[string][]SymbolItem
	defsBySymbol     map[string][]SymbolItem
	byEnclosing      map[string][]SymbolItem
	bySuperType      map[string][]SymbolItem
	supported        map[string]bool
	unsupportedCount int
	deniedCount      int
}

// SharedCache 在同一进程内跨阶段、跨并发 Worker 共享不可变快照的只读解析结果：
// 已校验文件文本/行切片、单文件 Tree-sitter 符号表、快照级符号倒排索引、
// 单文件攻击面条目及 Semgrep 扫描结果。所有分区均受容量上限约束并通过
// singleflight 合并并发冷启动计算。
type SharedCache struct {
	maxSingleFileBytes int64

	files      *boundedLRU[cachedFile]
	fileFlight flightGroup[cachedFile]

	fileSymbols   *boundedLRU[[]SymbolItem]
	symFileFlight flightGroup[[]SymbolItem]

	symbolIndexes  *boundedLRU[*snapshotSymbolIndex]
	symIndexFlight flightGroup[*snapshotSymbolIndex]

	fileSurface   *boundedLRU[cachedFileSurface]
	surfaceFlight flightGroup[cachedFileSurface]

	semgrep       *boundedLRU[SemgrepResult]
	semgrepFlight flightGroup[SemgrepResult]
}

// NewSharedCache 创建有界进程级快照共享只读缓存。
func NewSharedCache(cfg SharedCacheConfig) *SharedCache {
	if cfg.MaxFileBytes <= 0 {
		cfg.MaxFileBytes = defaultMaxFileCacheBytes
	}
	if cfg.MaxSingleFileBytes <= 0 {
		cfg.MaxSingleFileBytes = defaultMaxSingleFileBytes
	}
	if cfg.MaxSymbolFiles <= 0 {
		cfg.MaxSymbolFiles = defaultMaxSymbolFiles
	}
	if cfg.MaxSymbolIndexes <= 0 {
		cfg.MaxSymbolIndexes = defaultMaxSymbolIndexes
	}
	if cfg.MaxSurfaceFiles <= 0 {
		cfg.MaxSurfaceFiles = defaultMaxSurfaceFiles
	}
	if cfg.MaxSemgrepEntries <= 0 {
		cfg.MaxSemgrepEntries = defaultMaxSemgrepEntries
	}
	return &SharedCache{
		maxSingleFileBytes: cfg.MaxSingleFileBytes,
		files:              newBoundedLRU[cachedFile](0, cfg.MaxFileBytes),
		fileSymbols:        newBoundedLRU[[]SymbolItem](cfg.MaxSymbolFiles, 0),
		symbolIndexes:      newBoundedLRU[*snapshotSymbolIndex](cfg.MaxSymbolIndexes, 0),
		fileSurface:        newBoundedLRU[cachedFileSurface](cfg.MaxSurfaceFiles, 0),
		semgrep:            newBoundedLRU[SemgrepResult](cfg.MaxSemgrepEntries, 0),
	}
}

func (c *SharedCache) getOrLoadFile(key string, load func() (cachedFile, error)) (cachedFile, error) {
	if v, ok := c.files.Get(key); ok {
		return v, nil
	}
	return c.fileFlight.Do(key, func() (cachedFile, error) {
		if v, ok := c.files.Get(key); ok {
			return v, nil
		}
		v, err := load()
		if err != nil {
			return cachedFile{}, err
		}
		size := estimateCachedFileBytes(v)
		if int64(len(v.raw)) <= c.maxSingleFileBytes {
			c.files.Put(key, v, size)
		}
		return v, nil
	})
}

func (c *SharedCache) getOrLoadFileSymbols(key string, load func() ([]SymbolItem, error)) ([]SymbolItem, error) {
	if v, ok := c.fileSymbols.Get(key); ok {
		return v, nil
	}
	return c.symFileFlight.Do(key, func() ([]SymbolItem, error) {
		if v, ok := c.fileSymbols.Get(key); ok {
			return v, nil
		}
		v, err := load()
		if err != nil {
			return nil, err
		}
		c.fileSymbols.Put(key, v, 0)
		return v, nil
	})
}

func (c *SharedCache) getOrLoadSymbolIndex(key string, load func() (*snapshotSymbolIndex, error)) (*snapshotSymbolIndex, error) {
	if v, ok := c.symbolIndexes.Get(key); ok {
		return v, nil
	}
	return c.symIndexFlight.Do(key, func() (*snapshotSymbolIndex, error) {
		if v, ok := c.symbolIndexes.Get(key); ok {
			return v, nil
		}
		v, err := load()
		if err != nil {
			return nil, err
		}
		c.symbolIndexes.Put(key, v, 0)
		return v, nil
	})
}

func (c *SharedCache) getOrLoadFileSurface(key string, load func() (cachedFileSurface, error)) (cachedFileSurface, error) {
	if v, ok := c.fileSurface.Get(key); ok {
		return v, nil
	}
	return c.surfaceFlight.Do(key, func() (cachedFileSurface, error) {
		if v, ok := c.fileSurface.Get(key); ok {
			return v, nil
		}
		v, err := load()
		if err != nil {
			return cachedFileSurface{}, err
		}
		c.fileSurface.Put(key, v, 0)
		return v, nil
	})
}

func (c *SharedCache) getOrLoadSemgrep(ctx context.Context, key string, load func() (SemgrepResult, error)) (SemgrepResult, error) {
	if v, ok := c.semgrep.Get(key); ok {
		return v, nil
	}
	return c.semgrepFlight.DoContext(ctx, key, func() (SemgrepResult, error) {
		if v, ok := c.semgrep.Get(key); ok {
			return v, nil
		}
		v, err := load()
		if err != nil {
			return SemgrepResult{}, err
		}
		// 仅缓存确定性结果；超时或临时进程失败不缓存，允许后续重试。
		if v.Status == "ok" || v.Status == "partial" || v.Status == "unsupported" {
			c.semgrep.Put(key, v, 0)
		}
		return v, nil
	})
}

// denyScopeKey 将 DenyRead 规则规范化为顺序无关的稳定缓存键片段，
// 确保不同禁读边界物理隔离，绝不跨范围复用受限路径内容。
func denyScopeKey(denyRead []string) string {
	if len(denyRead) == 0 {
		return ""
	}
	norm := make([]string, 0, len(denyRead))
	for _, p := range denyRead {
		cleaned := strings.TrimSuffix(strings.TrimSpace(p), "/")
		if cleaned != "" {
			norm = append(norm, cleaned)
		}
	}
	slices.Sort(norm)
	norm = slices.Compact(norm)
	return strings.Join(norm, "|")
}

func estimateCachedFileBytes(f cachedFile) int64 {
	// raw 字节 + lines 文本（与 raw 同量级）+ 每个切片头 16 字节。
	return int64(len(f.raw))*2 + int64(len(f.lines))*16 + 64
}

// splitLines 将已验证的 UTF-8 文本按行切分并去除 \r，与 readLines 原行为一致。
func splitLines(raw []byte) []string {
	text := strings.TrimSuffix(string(raw), "\n")
	if text == "" {
		return []string{}
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSuffix(line, "\r")
	}
	return lines
}

// boundedLRU 是线程安全的有界 LRU 缓存，支持按条数或字节数上限淘汰最久未用项。
type boundedLRU[V any] struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int64
	curBytes   int64
	ll         *list.List
	items      map[string]*list.Element
}

type lruEntry[V any] struct {
	key  string
	val  V
	size int64
}

func newBoundedLRU[V any](maxEntries int, maxBytes int64) *boundedLRU[V] {
	return &boundedLRU[V]{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		ll:         list.New(),
		items:      make(map[string]*list.Element),
	}
}

func (c *boundedLRU[V]) Get(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		c.ll.MoveToFront(elem)
		return elem.Value.(*lruEntry[V]).val, true
	}
	var zero V
	return zero, false
}

func (c *boundedLRU[V]) Put(key string, val V, size int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		ent := elem.Value.(*lruEntry[V])
		c.curBytes += size - ent.size
		ent.val = val
		ent.size = size
		c.ll.MoveToFront(elem)
	} else {
		ent := &lruEntry[V]{key: key, val: val, size: size}
		elem := c.ll.PushFront(ent)
		c.items[key] = elem
		c.curBytes += size
	}
	for (c.maxEntries > 0 && c.ll.Len() > c.maxEntries) ||
		(c.maxBytes > 0 && c.curBytes > c.maxBytes && c.ll.Len() > 1) {
		back := c.ll.Back()
		if back == nil {
			break
		}
		ent := back.Value.(*lruEntry[V])
		delete(c.items, ent.key)
		c.ll.Remove(back)
		c.curBytes -= ent.size
	}
}

// flightGroup 合并同 key 的并发计算请求（类型安全的轻量 singleflight）。
type flightGroup[T any] struct {
	mu    sync.Mutex
	calls map[string]*flightCall[T]
}

type flightCall[T any] struct {
	done     chan struct{}
	val      T
	err      error
	panicked bool
	panicVal any
}

func (g *flightGroup[T]) Do(key string, fn func() (T, error)) (T, error) {
	return g.DoContext(context.Background(), key, fn)
}

// DoContext 合并同 key 的并发加载，并允许单个等待者在 ctx 取消时立即返回，
// 不阻塞等待也不中断正在为其他并发调用方服务的后台加载任务。
func (g *flightGroup[T]) DoContext(ctx context.Context, key string, fn func() (T, error)) (T, error) {
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, err
	}
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*flightCall[T])
	}
	call, shared := g.calls[key]
	if !shared {
		call = &flightCall[T]{done: make(chan struct{})}
		g.calls[key] = call
		go func() {
			defer func() {
				if r := recover(); r != nil {
					call.panicked = true
					call.panicVal = r
				}
				g.mu.Lock()
				delete(g.calls, key)
				g.mu.Unlock()
				close(call.done)
			}()
			call.val, call.err = fn()
		}()
	}
	g.mu.Unlock()

	select {
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	case <-call.done:
		if call.panicked {
			panic(call.panicVal)
		}
		return call.val, call.err
	}
}
