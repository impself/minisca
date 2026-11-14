// Package store 负责分享内容与元数据在本地磁盘上的保存。
package store

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Note 是一条分享记录。正文单独存放，元数据集中在 index.json。
type Note struct {
	ID        string    `json:"id"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
	Size      int64     `json:"size"`
}

func (n Note) Expired() bool {
	return !n.ExpiresAt.IsZero() && time.Now().After(n.ExpiresAt)
}

// Store 以一个目录为根：notes/ 保存正文，index.json 保存元数据。
type Store struct {
	dir string
}

func New(dir string) *Store {
	return &Store{dir: dir}
}

// Create 生成 8 位分享 ID 并写入正文与元数据。默认 7 天过期。
func (s *Store) Create(content string) (Note, error) {
	id, err := newID()
	if err != nil {
		return Note{}, err
	}
	if err := os.MkdirAll(filepath.Join(s.dir, "notes"), 0o755); err != nil {
		return Note{}, fmt.Errorf("create notes dir: %w", err)
	}
	note := Note{
		ID:        id,
		ExpiresAt: time.Now().Add(7 * 24 * time.Hour),
		CreatedAt: time.Now(),
		Size:      int64(len(content)),
	}
	if err := os.WriteFile(s.contentPath(id), []byte(content), 0o644); err != nil {
		return Note{}, fmt.Errorf("write content: %w", err)
	}
	if err := s.appendMeta(note); err != nil {
		_ = os.Remove(s.contentPath(id))
		return Note{}, err
	}
	return note, nil
}

// Load 读取正文与元数据；正文缺失时清理元数据并返回错误。
func (s *Store) Load(id string) (LoadedNote, error) {
	meta, ok := s.findMeta(id)
	if !ok {
		return LoadedNote{}, fmt.Errorf("note %s not found", id)
	}
	data, err := os.ReadFile(s.contentPath(id))
	if err != nil {
		return LoadedNote{}, fmt.Errorf("read content of %s: %w", id, err)
	}
	return LoadedNote{Note: meta, Content: string(data)}, nil
}

// LoadedNote 附带正文的分享记录。
type LoadedNote struct {
	Note
	Content string `json:"content"`
}

// Update 覆盖正文并刷新过期时间。
func (s *Store) Update(id, content string) error {
	if _, ok := s.findMeta(id); !ok {
		return fmt.Errorf("note %s not found", id)
	}
	if err := os.WriteFile(s.contentPath(id), []byte(content), 0o644); err != nil {
		return fmt.Errorf("write content: %w", err)
	}
	return s.touchMeta(id, int64(len(content)))
}

// Delete 移除正文与元数据；不存在时同样视为成功。
func (s *Store) Delete(id string) error {
	_ = os.Remove(s.contentPath(id))
	return s.removeMeta(id)
}

// List 返回全部元数据，最近的在前。
func (s *Store) List() ([]Note, error) {
	m := s.loadMeta()
	notes := make([]Note, 0, len(m.Notes))
	for _, id := range m.sortedIDs() {
		notes = append(notes, m.Notes[id])
	}
	return notes, nil
}

func (s *Store) contentPath(id string) string {
	return filepath.Join(s.dir, "notes", id+".txt")
}

func newID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("gen id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}
