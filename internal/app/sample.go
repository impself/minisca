package app

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrUnknownSample 表示请求的一键导入样例不在公开白名单内。
var ErrUnknownSample = errors.New("unknown sample")

// sampleNames 是允许一键导入的公开样例（samples/ 下目录名）。notify-lite
// 含 node_modules，体积与文件数不适合演示，不提供。
var sampleNames = map[string]bool{"dropnote": true, "logdigest": true, "tokenvault": true}

// ImportSample 把 samples/<name> 打包为 ZIP 后走正常导入流程（含快照
// 校验与自动执行）。同一演示样例使用固定幂等键：同内容重复请求返回原
// 任务；换重点或换预算属于不同提交内容，返回 ErrIdempotencyConflict 并
// 带回已有任务，由调用方引导用户打开该会话后按新额度明确提交续审。
func (s *Service) ImportSample(ctx context.Context, name, goal string, maxCalls, maxTokens int) (ImportResult, error) {
	if !sampleNames[name] {
		return ImportResult{}, fmt.Errorf("%w: %q", ErrUnknownSample, name)
	}
	path, err := os.CreateTemp("", "minisca-sample-*.zip")
	if err != nil {
		return ImportResult{}, err
	}
	defer os.Remove(path.Name())
	if err := zipDir(filepath.Join("samples", name), path.Name()); err != nil {
		return ImportResult{}, err
	}
	return s.ImportTask(ctx, path.Name(), ScanInput{
		Goal: goal, Key: "demo:" + name, MaxCalls: maxCalls, MaxTokens: maxTokens,
	})
}

// zipDir 把目录内容打包为 ZIP；条目名使用正斜杠相对路径，交给导入
// 流程做既有的路径与解压校验。
func zipDir(dir, dstPath string) error {
	dst, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	defer dst.Close()
	w := zip.NewWriter(dst)
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(rel)
		header.Method = zip.Deflate
		entry, err := w.CreateHeader(header)
		if err != nil {
			return err
		}
		src, err := os.Open(path)
		if err != nil {
			return err
		}
		_, err = io.Copy(entry, src)
		src.Close()
		return err
	})
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	return err
}

// ContentDigest 以压缩包字节、需求原文、选用技能、读取范围与预算上限
// 计算提交内容摘要（上传与样例导入共用同一口径）。goal 采用 8 字节
// 大端长度前缀、预算采用 16 字节大端数值，保证不同组合不会拼出相同
// 序列。
func contentDigest(zipPath string, input ScanInput) (string, error) {
	f, err := os.Open(zipPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(input.Goal)))
	h.Write(size[:])
	h.Write([]byte(input.Goal))
	if len(input.SkillIDs)+len(input.Scope.Analyze)+len(input.Scope.DenyRead) > 0 {
		if err := json.NewEncoder(h).Encode([][]string{input.SkillIDs, input.Scope.Analyze, input.Scope.DenyRead}); err != nil {
			return "", err
		}
	}
	var budget [16]byte
	binary.BigEndian.PutUint64(budget[:8], uint64(input.MaxCalls))
	binary.BigEndian.PutUint64(budget[8:], uint64(input.MaxTokens))
	h.Write(budget[:])
	return hex.EncodeToString(h.Sum(nil)), nil
}
