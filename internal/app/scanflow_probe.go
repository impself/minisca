package app

import (
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workerhost"
	"github.com/jackc/pgx/v5"
)

const probeModel = "source-probe"
const sourceReviewModel = "source-review"
const probeLimit = 4

type SourceReviewTarget struct {
	Path  string `json:"path"`
	Start int    `json:"start,omitzero"`
	End   int    `json:"end,omitzero"`
}

type probeRead struct {
	Path       string            `json:"path"`
	SHA256     string            `json:"sha256"`
	EvidenceID string            `json:"evidence_id,omitempty"`
	Assessment *sourceAssessment `json:"model_assessment,omitempty"`
}

type probeReview struct {
	Status     string            `json:"status"`
	WorkID     string            `json:"work_id"`
	EvidenceID string            `json:"evidence_id"`
	Assessment *sourceAssessment `json:"model_assessment,omitempty"`
}

type probeCheck struct {
	Path               string      `json:"path"`
	VerificationReview probeReview `json:"verification_review"`
}

type probeReport struct {
	Kind           string       `json:"kind"`
	SnapshotDigest string       `json:"snapshot_digest"`
	Checks         []probeCheck `json:"checks"`
}

// StartSourceProbe 在同一事务创建诊断运行、计划项及派发事件。
// 探针不调用模型，不输出漏洞候选。
func (s *Service) StartSourceProbe(ctx context.Context, taskID string) (string, error) {
	return s.startSourceCheck(ctx, taskID, probeModel, "源码读取诊断", []byte(`{}`))
}

func (s *Service) startSourceCheck(ctx context.Context, taskID, kind, goal string, payload []byte) (string, error) {
	tx, err := s.Store.Pool().Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)

	run := scanflow.Run{ScanID: taskID, Generation: 1}
	err = tx.QueryRow(ctx,
		`INSERT INTO review_runs (task_id, snapshot_digest, model, status, composed_goal)
		 SELECT id, source_digest, $2, 'running', $3
		 FROM tasks WHERE id = $1::uuid AND import_status = 'ready' FOR SHARE
		 RETURNING id::text`, taskID, kind, goal).Scan(&run.RunID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("任务 %s 的源码尚未就绪", taskID)
	}
	if err != nil {
		return "", fmt.Errorf("创建源码读取诊断: %w", err)
	}
	if err := scanflow.EnqueuePlan(ctx, tx, run, payload); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return run.RunID, nil
}

func (s *Service) ExecuteSourceCheck(ctx context.Context, lease scanflow.Lease, config workerhost.Config) (scanflow.Execution, error) {
	run, err := s.Store.GetRun(ctx, lease.Run.ScanID, lease.Run.RunID)
	if err != nil {
		return scanflow.Execution{}, err
	}
	if run.Model != probeModel && run.Model != sourceReviewModel {
		return scanflow.Execution{Failure: errors.New("worker does not support this run type")}, nil
	}
	if run.Model == sourceReviewModel && s.ForceGatewayLLM && s.LLM == nil {
		return scanflow.Execution{Failure: errors.New("worker is running in isolated no-llm mode and rejects model review runs")}, nil
	}

	switch lease.Kind {
	case "plan":
		return scanflow.Execution{
			Result: []byte(`{"investigations":1}`),
			Next: func(ctx context.Context, tx pgx.Tx) error {
				return scanflow.ExpandPlan(ctx, tx, lease.Run, []scanflow.Item{{Key: "I1", Payload: lease.Payload}})
			},
		}, nil
	case "investigate", "verify":
		return s.executeProbeRead(ctx, lease, config, run.Model)
	case "finalize":
		return s.finalizeSourceProbe(ctx, lease, run.Model)
	default:
		return scanflow.Execution{Failure: fmt.Errorf("unknown source probe stage %s", lease.Kind)}, nil
	}
}

func (s *Service) executeProbeRead(ctx context.Context, lease scanflow.Lease, config workerhost.Config, kind string) (scanflow.Execution, error) {
	details, err := s.TaskDetails(ctx, lease.Run.ScanID)
	if err != nil {
		return scanflow.Execution{}, err
	}
	if details.Task.SourceDigest == nil || *details.Task.SourceDigest != lease.SnapshotDigest {
		return scanflow.Execution{Failure: errors.New("source probe snapshot changed")}, nil
	}
	// 各次复核独立记录数据库证据，不并发写入同一个任务覆盖率文件。
	source, err := openSourceTools(details, tools.Scope{}, "")
	if err != nil {
		return scanflow.Execution{Failure: err}, nil
	}
	defer source.Close()
	if lease.Kind == "investigate" {
		if kind == sourceReviewModel {
			return investigateSourceReview(lease, source)
		}
		return investigateSourceProbe(lease, source, details)
	}

	var target SourceReviewTarget
	if err := json.Unmarshal(lease.Payload, &target); err != nil || target.Path == "" {
		return scanflow.Execution{Failure: errors.New("invalid source probe path")}, nil
	}
	read, err := s.verifySourceProbe(ctx, lease, source, config, target, kind)
	if err != nil {
		return scanflow.Execution{Failure: err}, nil
	}
	result, err := json.Marshal(read)
	if err != nil {
		return scanflow.Execution{}, err
	}
	return scanflow.Execution{Result: result, Next: func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ReleaseFinalize(ctx, tx, lease.Run)
	}}, nil
}

func investigateSourceProbe(lease scanflow.Lease, source *tools.Service, details TaskDetails) (scanflow.Execution, error) {
	scope := tools.Scope{Analyze: details.Task.AnalyzePaths, DenyRead: details.Task.DenyReadPaths}
	reads := make([]probeRead, 0, probeLimit)
	verifies := make([][]byte, 0, probeLimit)
	for _, file := range details.Files {
		if allowed, role := scope.ReadAccess(file.Path); !allowed || role != tools.RolePrimary || file.Bytes == 0 {
			continue
		}
		read, err := source.Read(file.Path, 1, 1)
		if errors.Is(err, tools.ErrNotText) || errors.Is(err, tools.ErrLineTooLong) || errors.Is(err, tools.ErrLineRange) {
			continue
		}
		if err != nil {
			return scanflow.Execution{Failure: err}, nil
		}
		payload, err := json.Marshal(SourceReviewTarget{Path: read.Path})
		if err != nil {
			return scanflow.Execution{}, err
		}
		verifies = append(verifies, payload)
		reads = append(reads, probeRead{Path: read.Path, SHA256: read.SHA256})
		if len(verifies) == probeLimit {
			break
		}
	}
	return expandSourceChecks(lease, reads, verifies)
}

func (s *Service) verifySourceProbe(ctx context.Context, lease scanflow.Lease, source *tools.Service, config workerhost.Config, target SourceReviewTarget, kind string) (probeRead, error) {
	mode := "source_probe"
	var modelInput atomic.Pointer[reviewMaterial]
	var review *sourceReviewGateway
	if kind == sourceReviewModel {
		mode = "source_review"
		review = s.newSourceReviewGateway(lease)
		config.RequestTimeout = 0
	} else {
		target.Start, target.End = 1, 1
	}
	config.SourceProbePath = target.Path
	params, err := json.Marshal(target)
	if err != nil {
		return probeRead{}, err
	}
	workID, err := json.Marshal(lease.WorkKey)
	if err != nil {
		return probeRead{}, err
	}
	executorID := newExecutorID()
	host, err := workerhost.Start(ctx, config, executorID, lease.Run.ScanID, lease.SnapshotDigest, mode, "", lease.Run.RunID,
		func(msg map[string]jsonv1.RawMessage) map[string]any {
			if rawString(msg, "type") == "model.request" && review != nil {
				return review.request(ctx, executorID, msg, modelInput.Load())
			}
			if rawString(msg, "type") != "tool.request" || rawString(msg, "tool") != "read" {
				return failResult("source check only permits its designated requests")
			}
			msg["params"] = params
			msg["role"] = []byte(`"verifier"`)
			msg["work_id"] = workID
			reply := s.handleToolRequest(ctx, source, lease.SnapshotDigest, lease.Run.RunID, nil, msg)
			if review != nil && reply["ok"] == true {
				modelInput.Store(&reviewMaterial{
					Path: reply["path"].(string), Start: reply["start"].(int), End: reply["end"].(int),
					Lines: reply["lines"].([]string),
				})
			}
			return reply
		})
	if err != nil {
		return probeRead{}, err
	}
	defer host.Close()

	var timeoutCh <-chan time.Time
	if config.RequestTimeout > 0 {
		timer := time.NewTimer(config.RequestTimeout)
		defer timer.Stop()
		timeoutCh = timer.C
	}
	select {
	case event := <-host.Events:
		if rawString(event, "type") != "source_probe.result" || string(event["ok"]) != "true" {
			return probeRead{}, fmt.Errorf("source probe read failed: %s", rawString(event, "error"))
		}
		read := probeRead{Path: rawString(event, "path"), SHA256: rawString(event, "sha256"), EvidenceID: rawString(event, "evidence_id")}
		if read.Path != target.Path || read.SHA256 == "" || read.EvidenceID == "" {
			return probeRead{}, errors.New("source probe result does not match its target")
		}
		if review != nil {
			input := modelInput.Load()
			if input == nil {
				return probeRead{}, errors.New("model review has no verified source")
			}
			assessment, err := decodeSourceAssessment(event["model_assessment"], input.Start, input.End)
			if err != nil {
				return probeRead{}, err
			}
			read.Assessment = &assessment
		}
		return read, nil
	case <-ctx.Done():
		return probeRead{}, ctx.Err()
	case <-timeoutCh:
		return probeRead{}, errors.New("source probe result timed out")
	}
}

func (s *Service) finalizeSourceProbe(ctx context.Context, lease scanflow.Lease, kind string) (scanflow.Execution, error) {
	rows, err := s.Store.Pool().Query(ctx,
		`SELECT w.kind, w.work_key, w.result
		 FROM work_deps d JOIN work_items w ON w.id = d.upstream_id
		 WHERE d.downstream_id = $1::uuid ORDER BY w.kind, w.work_key`, lease.WorkID)
	if err != nil {
		return scanflow.Execution{}, err
	}
	defer rows.Close()
	expected := make(map[string]probeRead)
	report := probeReport{Kind: kind, SnapshotDigest: lease.SnapshotDigest, Checks: make([]probeCheck, 0, probeLimit)}
	for rows.Next() {
		var kind, key string
		var data []byte
		if err := rows.Scan(&kind, &key, &data); err != nil {
			return scanflow.Execution{}, err
		}
		switch kind {
		case "investigate":
			var reads []probeRead
			if err := json.Unmarshal(data, &reads); err != nil {
				return scanflow.Execution{Failure: err}, nil
			}
			for i, read := range reads {
				expected[fmt.Sprintf("%s/V-C%d", key, i+1)] = read
			}
		case "verify":
			var read probeRead
			if err := json.Unmarshal(data, &read); err != nil {
				return scanflow.Execution{Failure: err}, nil
			}
			status := "source_changed"
			if want := expected[key]; read.Path == want.Path && read.SHA256 == want.SHA256 {
				status = "source_read"
			}
			report.Checks = append(report.Checks, probeCheck{
				Path: read.Path, VerificationReview: probeReview{Status: status, WorkID: key, EvidenceID: read.EvidenceID, Assessment: read.Assessment},
			})
		}
	}
	if err := rows.Err(); err != nil {
		return scanflow.Execution{}, err
	}
	result, err := json.Marshal(report)
	if err != nil {
		return scanflow.Execution{}, err
	}
	return scanflow.Execution{Result: result, Next: func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.FinishRunReportTx(ctx, tx, lease.Run.RunID, "completed", result, nil)
		return err
	}}, nil
}
