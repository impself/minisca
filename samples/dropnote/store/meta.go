package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// metaFile 是全部分享元数据的集合，整体读写。
type metaFile struct {
	Notes map[string]Note `json:"notes"`
}

// metaMu 保护 index.json 的读改写；进程内互斥已满足单实例部署。
var metaMu sync.Mutex

func (s *Store) metaPath() string {
	return filepath.Join(s.dir, "index.json")
}

func (s *Store) loadMeta() metaFile {
	metaMu.Lock()
	defer metaMu.Unlock()
	m := metaFile{Notes: map[string]Note{}}
	data, err := os.ReadFile(s.metaPath())
	if err != nil {
		return m
	}
	// 损坏的 index 不阻塞服务，按空数据处理。
	_ = json.Unmarshal(data, &m)
	if m.Notes == nil {
		m.Notes = map[string]Note{}
	}
	return m
}

func (s *Store) saveMeta(m metaFile) error {
	metaMu.Lock()
	defer metaMu.Unlock()
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.metaPath(), data, 0o644)
}

func (s *Store) appendMeta(note Note) error {
	m := s.loadMeta()
	m.Notes[note.ID] = note
	return s.saveMeta(m)
}

func (s *Store) findMeta(id string) (Note, bool) {
	m := s.loadMeta()
	note, ok := m.Notes[id]
	return note, ok
}

func (s *Store) touchMeta(id string, size int64) error {
	m := s.loadMeta()
	note, ok := m.Notes[id]
	if !ok {
		return os.ErrNotExist
	}
	note.Size = size
	note.ExpiresAt = time.Now().Add(7 * 24 * time.Hour)
	m.Notes[id] = note
	return s.saveMeta(m)
}

func (s *Store) removeMeta(id string) error {
	m := s.loadMeta()
	delete(m.Notes, id)
	return s.saveMeta(m)
}

// sortedIDs 按创建时间倒序返回编号，List 的稳定输出依赖它。
func (m metaFile) sortedIDs() []string {
	ids := make([]string, 0, len(m.Notes))
	for id := range m.Notes {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := m.Notes[ids[i]], m.Notes[ids[j]]
		if a.CreatedAt.Equal(b.CreatedAt) {
			return ids[i] < ids[j]
		}
		return a.CreatedAt.After(b.CreatedAt)
	})
	return ids
}
