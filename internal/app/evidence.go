package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/impself/minisca/internal/store"
)

// ErrEvidenceUnavailable 表示证据不可查：编号不存在或与该会话快照不匹配。
var ErrEvidenceUnavailable = errors.New("evidence unavailable")

// ErrEvidenceDrift 表示快照内容与取证登记时的摘要不一致。
var ErrEvidenceDrift = errors.New("evidence snapshot drift")

// EvidenceDetail 按 evidence_id 返回已登记读取区间的原文与行号。证据必须
// 属于该会话的快照（跨快照按不可查处理，不泄露其他快照的存在性）；路径
// 由 os.Root 约束在快照目录内，宿主绝对路径无法表达；文件摘要与登记值
// 不一致返回漂移错误。切行语义与 tools.readLines 相同，保证行号对齐。
func (s *Service) EvidenceDetail(ctx context.Context, taskID, runID, evidenceID string) (store.Evidence, []string, int, error) {
	details, err := s.TaskDetails(ctx, taskID)
	if err != nil {
		return store.Evidence{}, nil, 0, err
	}
	if details.Task.ImportStatus != "ready" || details.Task.SourcePath == nil || details.Task.SourceDigest == nil {
		// 导入中/失败的会话没有快照，证据一律按不可查处理（404）。
		return store.Evidence{}, nil, 0, ErrEvidenceUnavailable
	}
	ev, err := s.Store.GetEvidence(ctx, taskID, runID, evidenceID)
	if err != nil {
		return store.Evidence{}, nil, 0, err
	}
	if ev.SnapshotDigest != *details.Task.SourceDigest {
		return store.Evidence{}, nil, 0, ErrEvidenceUnavailable
	}
	root, err := os.OpenRoot(filepath.FromSlash(*details.Task.SourcePath))
	if err != nil {
		return store.Evidence{}, nil, 0, err
	}
	defer root.Close()
	f, err := root.Open(ev.Path)
	if err != nil {
		return store.Evidence{}, nil, 0, fmt.Errorf("%w: %s", ErrEvidenceDrift, ev.Path)
	}
	defer f.Close()
	raw, err := io.ReadAll(f)
	if err != nil {
		return store.Evidence{}, nil, 0, err
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != ev.ContentSHA256 {
		return store.Evidence{}, nil, 0, fmt.Errorf("%w: %s", ErrEvidenceDrift, ev.Path)
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return store.Evidence{}, nil, 0, fmt.Errorf("%w: %s 不是文本", ErrEvidenceDrift, ev.Path)
	}
	text := strings.TrimSuffix(string(raw), "\n")
	var all []string
	if text != "" {
		all = strings.Split(text, "\n")
		for i, line := range all {
			all[i] = strings.TrimSuffix(line, "\r")
		}
	}
	if ev.StartLine < 1 || ev.EndLine > len(all) {
		return store.Evidence{}, nil, 0, fmt.Errorf("%w: %s 行区间失效", ErrEvidenceDrift, ev.Path)
	}
	lines := make([]string, 0, ev.EndLine-ev.StartLine+1)
	for i := ev.StartLine; i <= ev.EndLine; i++ {
		lines = append(lines, fmt.Sprintf("%d: %s", i, all[i-1]))
	}
	return ev, lines, len(all), nil
}
