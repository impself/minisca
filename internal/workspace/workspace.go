// Package workspace 负责 ZIP 源码导入、路径安全检查与源码快照清单。
// 全部文件工具共用这里的路径规则；导入产物是只读快照，审计不得修改。
package workspace

import (
	"archive/zip"
	"compress/flate"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

var ErrInvalidArchive = errors.New("invalid archive")

// Limits 是导入与解压的边界。声明值（zip header）只做
// 快速预检；实际字节数在写入时逐条计数，超限立即失败——header 可以撒谎。
type Limits struct {
	MaxZipBytes   int64 // ZIP 文件本身的大小
	MaxTotalBytes int64 // 全部条目解压后的总字节数
	MaxEntries    int64 // 文件条目数量上限（目录条目不计）
	MaxFileBytes  int64 // 单个条目解压后的大小
}

// DefaultLimits 返回导入时允许的文件数量和字节数。
func DefaultLimits() Limits {
	return Limits{
		MaxZipBytes:   100 << 20, // 100 MiB
		MaxTotalBytes: 400 << 20, // 400 MiB
		MaxEntries:    1000,
		MaxFileBytes:  50 << 20, // 50 MiB
	}
}

// FileEntry 是清单中的一条文件记录；Files 按路径字典序固定排列，
// source_digest 由清单序列化字节计算，规则不可变。
type FileEntry struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// Snapshot 是一次成功导入的产物：文件清单、确定性序列化的 manifest JSON
// 与其 SHA-256（即 tasks.source_digest）。
type Snapshot struct {
	Files  []FileEntry
	JSON   []byte
	Digest string
}

type manifestFile struct {
	Files []FileEntry `json:"files"`
}

// ReadManifest 核对任务记录的摘要，再解析同一份清单内容。
func ReadManifest(path, expectedDigest string) ([]FileEntry, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) != expectedDigest {
		return nil, fmt.Errorf("manifest digest mismatch: %s", path)
	}
	var m manifestFile
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("parse manifest %s: %w", path, err)
	}
	return m.Files, nil
}

// ImportZip 校验并解压 zipPath 到 stagingDir，返回快照清单。
// stagingDir 必须是专用暂存目录：任何错误发生时由调用方整体删除，
// 不产生部分可见的正式快照。至少要求一个文件条目。
func ImportZip(zipPath, stagingDir string, lim Limits) (*Snapshot, error) {
	fi, err := os.Stat(zipPath)
	if err != nil {
		return nil, fmt.Errorf("stat zip: %w", err)
	}
	if fi.Size() > lim.MaxZipBytes {
		return nil, fmt.Errorf("%w: zip file %d bytes exceeds limit %d", ErrInvalidArchive, fi.Size(), lim.MaxZipBytes)
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		if errors.Is(err, zip.ErrFormat) || errors.Is(err, zip.ErrInsecurePath) {
			return nil, fmt.Errorf("%w: open zip: %w", ErrInvalidArchive, err)
		}
		return nil, fmt.Errorf("open zip: %w", err)
	}
	defer zr.Close()

	if err := os.MkdirAll(stagingDir, 0o755); err != nil {
		return nil, fmt.Errorf("create staging dir: %w", err)
	}

	var (
		files       []FileEntry
		total       int64
		seen        = map[string]bool{} // 精确路径查重
		seenFold    = map[string]bool{} // 大小写折叠查重：Windows 解压同名覆盖
		directories = map[string]bool{}
		createdDirs = map[string]bool{}
	)
	if int64(len(zr.File)) > lim.MaxEntries*4 {
		return nil, fmt.Errorf("%w: zip has too many total entries (%d)", ErrInvalidArchive, len(zr.File))
	}
	for _, zf := range zr.File {
		if strings.HasSuffix(zf.Name, "/") {
			continue // 目录条目：按需创建目录，不落盘、不计数
		}
		if int64(len(files)+1) > lim.MaxEntries {
			return nil, fmt.Errorf("%w: zip has more than %d file entries", ErrInvalidArchive, lim.MaxEntries)
		}

		rel, err := SafeRelPath(zf.Name)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidArchive, err)
		}
		fold := strings.ToLower(rel)
		if err := checkEntryConflict(rel, fold, seen, seenFold, directories); err != nil {
			return nil, err
		}
		seen[rel] = true
		seenFold[fold] = true

		// 符号链接与其他非常规文件是路径逃逸与设备访问的后门，一律拒绝。
		if !zf.FileInfo().Mode().IsRegular() {
			return nil, fmt.Errorf("%w: zip entry %q is not a regular file (mode %v)", ErrInvalidArchive, rel, zf.FileInfo().Mode())
		}
		// 声明大小预检（无符号比较防 uint64→int64 溢出绕过）：只为快速失败，不代表信任。
		if zf.UncompressedSize64 > uint64(lim.MaxFileBytes) {
			return nil, fmt.Errorf("%w: zip entry %q declares %d bytes, exceeds limit %d", ErrInvalidArchive, rel, zf.UncompressedSize64, lim.MaxFileBytes)
		}
		if total >= lim.MaxTotalBytes || zf.UncompressedSize64 > uint64(lim.MaxTotalBytes-total) {
			return nil, fmt.Errorf("%w: zip total would exceed limit %d at entry %q", ErrInvalidArchive, lim.MaxTotalBytes, rel)
		}

		entry, err := extractOne(zf, stagingDir, rel, lim, &total, createdDirs)
		if err != nil {
			return nil, err
		}
		files = append(files, entry)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%w: zip contains no file entries", ErrInvalidArchive)
	}

	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })

	jsonBytes, err := json.MarshalIndent(manifestFile{Files: files}, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal manifest: %w", err)
	}
	jsonBytes = append(jsonBytes, '\n')
	sum := sha256.Sum256(jsonBytes)
	return &Snapshot{
		Files:  files,
		JSON:   jsonBytes,
		Digest: hex.EncodeToString(sum[:]),
	}, nil
}

// checkEntryConflict 拒绝重复条目与文件/目录冲突，并把各级父目录登记为已占用。
func checkEntryConflict(rel, fold string, seen, seenFold, directories map[string]bool) error {
	if seen[rel] {
		return fmt.Errorf("%w: duplicate zip entry %q", ErrInvalidArchive, rel)
	}
	if seenFold[fold] {
		return fmt.Errorf("%w: duplicate zip entry after case folding %q", ErrInvalidArchive, rel)
	}
	if directories[fold] {
		return fmt.Errorf("%w: file and directory conflict at %q", ErrInvalidArchive, rel)
	}
	for parent := path.Dir(fold); parent != "."; parent = path.Dir(parent) {
		if seenFold[parent] {
			return fmt.Errorf("%w: file and directory conflict at %q", ErrInvalidArchive, parent)
		}
		directories[parent] = true
	}
	return nil
}

// extractOne 解压单个条目到 stagingDir/rel，同时计算 SHA-256。
// archive/zip 在读到 EOF 时校验 CRC32，损坏条目在此报错。
//
// 写入期的字节计数是纵深防御：archive/zip 自身会校验本地 header 与中央
// 目录声明值的一致性，诚实的 zip 在进入本函数前已被声明预检拦截；
// 这里的计数防御的是"预检与写入之间规则被绕过"的可能，正常不可达。
func extractOne(zf *zip.File, stagingDir, rel string, lim Limits, total *int64, createdDirs map[string]bool) (FileEntry, error) {
	rc, err := zf.Open()
	if err != nil {
		if errors.Is(err, zip.ErrAlgorithm) || errors.Is(err, zip.ErrFormat) {
			return FileEntry{}, fmt.Errorf("%w: open zip entry %q: %w", ErrInvalidArchive, rel, err)
		}
		return FileEntry{}, fmt.Errorf("open zip entry %q: %w", rel, err)
	}
	defer rc.Close()

	dst := filepath.Join(stagingDir, filepath.FromSlash(rel))
	parentDir := filepath.Dir(dst)
	if !createdDirs[parentDir] {
		if err := os.MkdirAll(parentDir, 0o755); err != nil {
			return FileEntry{}, fmt.Errorf("create dir for %q: %w", rel, err)
		}
		createdDirs[parentDir] = true
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return FileEntry{}, fmt.Errorf("create file %q: %w", rel, err)
	}
	defer f.Close()

	// LimitReader(max+1)：能读出 max+1 字节即证明超限，避免只用 EOF 判断。
	hasher := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, hasher), io.LimitReader(rc, lim.MaxFileBytes+1))
	if err != nil {
		_, corruptDeflate := errors.AsType[flate.CorruptInputError](err)
		if errors.Is(err, zip.ErrChecksum) || errors.Is(err, io.ErrUnexpectedEOF) || corruptDeflate {
			return FileEntry{}, fmt.Errorf("%w: extract %q: %w", ErrInvalidArchive, rel, err)
		}
		return FileEntry{}, fmt.Errorf("extract %q: %w", rel, err)
	}
	if n > lim.MaxFileBytes {
		return FileEntry{}, fmt.Errorf("%w: zip entry %q expanded to %d bytes, exceeds limit %d", ErrInvalidArchive, rel, n, lim.MaxFileBytes)
	}
	*total += n
	if *total > lim.MaxTotalBytes {
		return FileEntry{}, fmt.Errorf("%w: zip total %d bytes exceeds limit %d", ErrInvalidArchive, *total, lim.MaxTotalBytes)
	}
	return FileEntry{
		Path:   rel,
		Bytes:  n,
		SHA256: hex.EncodeToString(hasher.Sum(nil)),
	}, nil
}

// windowsReserved 是 Windows 保留设备名（含 CON.txt 这类变体）：
// OpenFile 打开它们会"成功"但内容消失，导入将出现"manifest 声称有文件、
// 磁盘上没有"的静默不一致，必须在路径层拒绝。
var windowsReserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// SafeRelPath 把 zip 条目名约束为安全的相对路径并统一为 `/` 分隔。
// 拒绝：绝对路径、父目录越界、反斜杠与盘符（Windows 语义）、空段与 `.`/`..` 段、
// Windows 保留设备名、结尾点或空格的段（会被文件系统剥掉，导致清单与实际文件名不符）。
// 规则有意从严：语料是用户自己打包的源码，合法 ZIP 不需要这些写法。
func SafeRelPath(name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("empty zip entry name")
	}
	if strings.ContainsAny(name, `\:`) {
		return "", fmt.Errorf("zip entry %q contains backslash or colon", name)
	}
	if strings.HasPrefix(name, "/") {
		return "", fmt.Errorf("zip entry %q is absolute", name)
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" {
			return "", fmt.Errorf("zip entry %q has empty path segment", name)
		}
		if seg == "." || seg == ".." {
			return "", fmt.Errorf("zip entry %q escapes or dots around", name)
		}
		base := seg
		if i := strings.IndexByte(base, '.'); i >= 0 {
			base = base[:i]
		}
		if windowsReserved[strings.ToUpper(base)] {
			return "", fmt.Errorf("zip entry %q uses a reserved Windows device name", name)
		}
		if strings.TrimRight(seg, ". ") != seg {
			return "", fmt.Errorf("zip entry segment %q ends with dot or space (stripped by filesystem)", seg)
		}
	}
	if name != filepath.ToSlash(filepath.Clean(filepath.FromSlash(name))) {
		return "", fmt.Errorf("zip entry %q is not clean", name)
	}
	return name, nil
}
