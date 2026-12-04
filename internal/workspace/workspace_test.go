package workspace

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// zEntry 描述一个测试用 zip 条目；mode 为 0 表示普通文件。
type zEntry struct {
	name    string
	content string
	mode    fs.FileMode
}

func writeZip(t *testing.T, entries []zEntry) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	defer f.Close()
	w := zip.NewWriter(f)
	for _, e := range entries {
		mode := e.mode
		if mode == 0 {
			mode = 0o644
		}
		h := &zip.FileHeader{Name: e.name, Method: zip.Store}
		h.SetMode(mode)
		fw, err := w.CreateHeader(h)
		if err != nil {
			t.Fatalf("create header %q: %v", e.name, err)
		}
		if _, err := io.WriteString(fw, e.content); err != nil {
			t.Fatalf("write %q: %v", e.name, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return path
}

// smallLimits 让超限场景不必构造大文件。
func smallLimits() Limits {
	return Limits{MaxZipBytes: 1 << 20, MaxTotalBytes: 1 << 16, MaxEntries: 3, MaxFileBytes: 64}
}

// TestImportZipHappyPath 覆盖：目录条目跳过、按需建目录、清单字典序、
// 文件真实落盘且内容一致、digest 可由 manifest.json 字节复算。
func TestImportZipHappyPath(t *testing.T) {
	zipPath := writeZip(t, []zEntry{
		{name: "db/"},
		{name: "app.py", content: "print('app')"},
		{name: "db/db.py", content: "query"},
		{name: "zz_last.txt", content: "z"},
	})
	staging := filepath.Join(t.TempDir(), "staging")

	snap, err := ImportZip(zipPath, staging, smallLimits())
	if err != nil {
		t.Fatalf("ImportZip: %v", err)
	}

	wantOrder := []string{"app.py", "db/db.py", "zz_last.txt"}
	if len(snap.Files) != len(wantOrder) {
		t.Fatalf("want %d files, got %d (%+v)", len(wantOrder), len(snap.Files), snap.Files)
	}
	for i, p := range wantOrder {
		if snap.Files[i].Path != p {
			t.Errorf("files[%d] = %q, want %q (manifest must be sorted)", i, snap.Files[i].Path, p)
		}
	}

	got, err := os.ReadFile(filepath.Join(staging, "db", "db.py"))
	if err != nil || string(got) != "query" {
		t.Errorf("db/db.py content = %q err=%v, want %q", got, err, "query")
	}

	sum := sha256.Sum256(snap.JSON)
	if snap.Digest != hex.EncodeToString(sum[:]) {
		t.Errorf("digest %s does not match sha256 of manifest JSON", snap.Digest)
	}
}

// TestManifestRoundTrip 验证 ReadManifest 能无损读回 ImportZip 生成的清单
// （写侧与读侧的 JSON schema 一致，这是 manifest 布局契约的一半）。
func TestManifestRoundTrip(t *testing.T) {
	zipPath := writeZip(t, []zEntry{
		{name: "a.py", content: "x"},
		{name: "d/b.py", content: "yy"},
	})
	dir := t.TempDir()
	snap, err := ImportZip(zipPath, filepath.Join(dir, "staging"), smallLimits())
	if err != nil {
		t.Fatalf("ImportZip: %v", err)
	}
	manifestPath := filepath.Join(dir, "manifest.json") // 与 source/ 同级
	if err := os.WriteFile(manifestPath, snap.JSON, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	got, err := ReadManifest(manifestPath, snap.Digest)
	if err != nil {
		t.Fatalf("ReadManifest: %v", err)
	}
	if !reflect.DeepEqual(got, snap.Files) {
		t.Errorf("round-trip mismatch:\ngot  %+v\nwant %+v", got, snap.Files)
	}
	if err := os.WriteFile(manifestPath, append(snap.JSON, ' '), 0o600); err != nil {
		t.Fatal(err)
	}
	if entries, err := ReadManifest(manifestPath, snap.Digest); err == nil || entries != nil {
		t.Fatal("修改清单后必须拒绝返回文件记录")
	}
}

// TestImportZipDeterministic 验证同一输入两次导入得到字节级一致的清单与摘要。
func TestImportZipDeterministic(t *testing.T) {
	zipPath := writeZip(t, []zEntry{
		{name: "b.txt", content: "bb"},
		{name: "a.txt", content: "aa"},
	})
	s1, err := ImportZip(zipPath, filepath.Join(t.TempDir(), "s1"), smallLimits())
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	s2, err := ImportZip(zipPath, filepath.Join(t.TempDir(), "s2"), smallLimits())
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if s1.Digest != s2.Digest || string(s1.JSON) != string(s2.JSON) {
		t.Errorf("manifest not deterministic:\n%s\nvs\n%s", s1.JSON, s2.JSON)
	}
}

func TestImportZipErrorClassification(t *testing.T) {
	badZip := filepath.Join(t.TempDir(), "bad.zip")
	if err := os.WriteFile(badZip, []byte("invalid zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportZip(badZip, filepath.Join(t.TempDir(), "source"), smallLimits()); !errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("无效 ZIP 应标记为材料错误: %v", err)
	}
	archive := writeZip(t, []zEntry{{name: "main.go", content: "package main"}})
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("blocked"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportZip(archive, blocked, smallLimits()); err == nil || errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("文件系统错误不应标记为材料错误: %v", err)
	}
	if _, err := ImportZip(filepath.Join(t.TempDir(), "missing.zip"), blocked, smallLimits()); !errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("源文件读取错误应保留原始类型: %v", err)
	}
}

// TestImportZipRejectsBadEntries 覆盖 MVP-03 的全部拒绝类：越界、绝对路径、
// 反斜杠、精确重复、大小写重复、符号链接、非普通文件。
func TestImportZipRejectsBadEntries(t *testing.T) {
	tests := []struct {
		name    string
		entries []zEntry
		wantErr string
	}{
		{"parent traversal", []zEntry{{name: "../evil.txt", content: "x"}}, "escapes"},
		{"absolute path", []zEntry{{name: "/etc/passwd", content: "x"}}, "absolute"},
		{"backslash", []zEntry{{name: `a\..\b.txt`, content: "x"}}, "backslash"},
		{"exact duplicate", []zEntry{
			{name: "a.txt", content: "1"}, {name: "a.txt", content: "2"},
		}, "duplicate"},
		{"case duplicate", []zEntry{
			{name: "A/x.py", content: "1"}, {name: "a/x.py", content: "2"},
		}, "case folding"},
		{"file before directory", []zEntry{
			{name: "a", content: "1"}, {name: "a/b.txt", content: "2"},
		}, "file and directory conflict"},
		{"directory before file", []zEntry{
			{name: "a/b.txt", content: "1"}, {name: "a", content: "2"},
		}, "file and directory conflict"},
		{"symlink entry", []zEntry{
			{name: "app.py", content: "x"},
			{name: "lnk", content: "/etc/passwd", mode: fs.ModeSymlink | 0o777},
		}, "not a regular file"},
		{"reserved device name", []zEntry{
			{name: "app.py", content: "x"},
			{name: "config/NUL.txt", content: "x"},
		}, "reserved Windows device name"},
		{"trailing dot segment", []zEntry{
			{name: "app.py.", content: "x"},
		}, "ends with dot or space"},
		{"trailing space segment", []zEntry{
			{name: "app.py ", content: "x"},
		}, "ends with dot or space"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			zipPath := writeZip(t, tt.entries)
			_, err := ImportZip(zipPath, filepath.Join(t.TempDir(), "staging"), smallLimits())
			if !errors.Is(err, ErrInvalidArchive) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("want error containing %q, got %v", tt.wantErr, err)
			}
		})
	}
}

func TestImportZipCorruptDeflate(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "corrupt.zip")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	entry, err := writer.CreateRaw(&zip.FileHeader{Name: "main.go", Method: zip.Deflate, CompressedSize64: 1, UncompressedSize64: 1})
	if err != nil {
		t.Fatal(err)
	}
	// Deflate 的块类型 3 为无效编码，由标准解码器报告损坏。
	if _, err := entry.Write([]byte{0x07}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportZip(archive, filepath.Join(t.TempDir(), "source"), smallLimits()); !errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("损坏 Deflate 应标记为材料错误: %v", err)
	}
}

// TestImportZipLimits 覆盖三类可触发路径：单文件声明超限、总量声明超限、
// 条目数超限、zip 本体超限、空 zip 拒绝。
// 说明：extractOne 内的写入期字节计数是纵深防御——archive/zip 校验声明值
// 与数据的一致性，诚实 zip 总会被声明预检先拦下，该路径正常不可达，
// 因此不为它构造专门用例。
func TestImportZipLimits(t *testing.T) {
	t.Run("single file over declared limit", func(t *testing.T) {
		zipPath := writeZip(t, []zEntry{{name: "big.bin", content: strings.Repeat("x", 100)}})
		_, err := ImportZip(zipPath, filepath.Join(t.TempDir(), "staging"), smallLimits())
		if err == nil || !strings.Contains(err.Error(), "declares") {
			t.Fatalf("want declared-size error, got %v", err)
		}
	})

	t.Run("declared total over limit", func(t *testing.T) {
		zipPath := writeZip(t, []zEntry{
			{name: "a.bin", content: strings.Repeat("x", 60)},
			{name: "b.bin", content: strings.Repeat("y", 60)},
		})
		lim := smallLimits()
		lim.MaxTotalBytes = 100 // 单文件各 60 ≤ 64，总和 120 > 100
		_, err := ImportZip(zipPath, filepath.Join(t.TempDir(), "staging"), lim)
		if err == nil || !strings.Contains(err.Error(), "total would exceed") {
			t.Fatalf("want total-limit error, got %v", err)
		}
	})

	t.Run("entry count over limit", func(t *testing.T) {
		zipPath := writeZip(t, []zEntry{
			{name: "a.txt", content: "1"}, {name: "b.txt", content: "2"},
			{name: "c.txt", content: "3"}, {name: "d.txt", content: "4"},
		})
		_, err := ImportZip(zipPath, filepath.Join(t.TempDir(), "staging"), smallLimits())
		if err == nil || !strings.Contains(err.Error(), "entries") {
			t.Fatalf("want entry-count error, got %v", err)
		}
	})

	t.Run("zip file itself over limit", func(t *testing.T) {
		zipPath := writeZip(t, []zEntry{{name: "a.txt", content: "x"}})
		lim := smallLimits()
		lim.MaxZipBytes = 4 // zip 文件本体必然大于 4 字节
		_, err := ImportZip(zipPath, filepath.Join(t.TempDir(), "staging"), lim)
		if err == nil || !strings.Contains(err.Error(), "exceeds limit") {
			t.Fatalf("want zip-size error, got %v", err)
		}
	})

	t.Run("empty zip rejected", func(t *testing.T) {
		zipPath := writeZip(t, nil)
		_, err := ImportZip(zipPath, filepath.Join(t.TempDir(), "staging"), smallLimits())
		if err == nil || !strings.Contains(err.Error(), "no file entries") {
			t.Fatalf("want empty-zip error, got %v", err)
		}
	})

	t.Run("excessive directory entries rejected", func(t *testing.T) {
		var entries []zEntry
		for i := range 20 {
			entries = append(entries, zEntry{name: "dir" + string(rune('a'+i)) + "/"})
		}
		entries = append(entries, zEntry{name: "a.txt", content: "ok"})
		zipPath := writeZip(t, entries)
		_, err := ImportZip(zipPath, filepath.Join(t.TempDir(), "staging"), smallLimits())
		if !errors.Is(err, ErrInvalidArchive) {
			t.Fatalf("want ErrInvalidArchive for excessive dir entries, got %v", err)
		}
	})
}
