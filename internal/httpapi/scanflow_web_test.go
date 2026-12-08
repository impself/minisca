package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/workerhost"
	"github.com/redis/go-redis/v9"
)

// TestWebScanFlowFullMultiRoleParallelPipeline 验证 W7 工程契约：
// Web 端 POST /api/scans 与 POST /api/scans/:id/runs 在 ScanFlow 模式下原子入队，
// 由双 Worker 消费 Redis/Asynq 驱动真实 Python 执行 plan -> 并行 investigate(I1, I2) ->
// 物理盲复核 verify(I1/V-C1, I2/V-C1) -> Go finalize，生成完整 v2 报告、stage_timings 与节点证据账本。
// 注：本测试使用本地确定性 HTTP 响应验证编排与隔离契约，不作为模型审查质量证明。
func TestWebScanFlowFullMultiRoleParallelPipeline(t *testing.T) {
	redisAddr := strings.TrimSpace(os.Getenv("MINISCA_TEST_REDIS_ADDR"))
	if redisAddr == "" {
		t.Skip("设置 MINISCA_TEST_REDIS_ADDR 后执行依赖真实 Redis 的 ScanFlow Web 集成测试")
	}
	pyPath, err := filepath.Abs(filepath.Join("..", "..", app.DefaultPythonPath()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pyPath); err != nil {
		t.Skipf("未找到固定 Python 解释器 %s: %v", pyPath, err)
	}

	// 清空独立逻辑库 0 供 httpapi ScanFlow 测试使用（scanflow 包用 1–14，app 包用 15）。
	const testRedisDB = 0
	rc := redis.NewClient(&redis.Options{Addr: redisAddr, DB: testRedisDB})
	defer rc.Close()
	if err := rc.FlushDB(t.Context()).Err(); err != nil {
		t.Fatalf("flush redis db %d: %v", testRedisDB, err)
	}
	redisOpt := asynq.RedisClientOpt{Addr: redisAddr, DB: testRedisDB}

	// 本地确定性 OpenAI 兼容服务端：按阶段 instruction/materials 返回合法协议 JSON，
	// 同时断言 Verifier 请求中严禁出现 Worker 的私有标题/描述/PoC。
	var mu sync.Mutex
	var verifierLeakErr error
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(raw, &req)
		sysPrompt := ""
		userPrompt := ""
		for _, m := range req.Messages {
			if m.Role == "system" {
				sysPrompt += m.Content
			} else {
				userPrompt += m.Content
			}
		}

		var reply string
		switch {
		case strings.Contains(sysPrompt, "Planner"):
			reply = `{"plan":{"work_items":[{"work_id":"W1","open_question":"检查 alpha.go","target_paths":["alpha.go"]},{"work_id":"W2","open_question":"检查 beta.go","target_paths":["beta.go"]}]},"note":"拆分两个并行调查"}`
		case strings.Contains(sysPrompt, "Skeptic Verifier"):
			for _, forbidden := range []string{"WORKER_SECRET_TITLE_A", "WORKER_SECRET_DESC_A", "WORKER_SECRET_POC_A", "WORKER_SECRET_TITLE_B"} {
				if strings.Contains(userPrompt, forbidden) {
					mu.Lock()
					verifierLeakErr = fmt.Errorf("verifier prompt leaked worker claim %q", forbidden)
					mu.Unlock()
				}
			}
			target := "alpha.go"
			decision := "support"
			reason := "独立确认 alpha.go 缺少校验"
			if strings.Contains(userPrompt, "独立复核目标位置：beta.go") {
				target = "beta.go"
				decision = "exclude"
				reason := "独立确认 beta.go 已有只读保护"
				_ = reason
			}
			if !strings.Contains(userPrompt, "read "+target) {
				reply = fmt.Sprintf(`{"actions":[{"tool":"read","path":"%s","start":1,"end":10}],"note":"独立复核读取 %s"}`, target, target)
			} else {
				if target == "beta.go" {
					reason = "独立确认 beta.go 已有只读保护"
				}
				reply = fmt.Sprintf(`{"verdict":{"decision":"%s","path":"%s","start":1,"end":6,"reason":"%s"}}`, decision, target, reason)
			}
		default:
			// Worker investigate
			target := "alpha.go"
			title := "WORKER_SECRET_TITLE_A"
			desc := "WORKER_SECRET_DESC_A"
			poc := "WORKER_SECRET_POC_A"
			if strings.Contains(userPrompt, "检查 beta.go") {
				target = "beta.go"
				title = "WORKER_SECRET_TITLE_B"
				desc = "WORKER_SECRET_DESC_B"
				poc = "WORKER_SECRET_POC_B"
			}
			if !strings.Contains(userPrompt, "read "+target) {
				reply = fmt.Sprintf(`{"actions":[{"tool":"read","path":"%s","start":1,"end":10}],"note":"读取 %s"}`, target, target)
			} else {
				reply = fmt.Sprintf(`{"report":{"candidates":[{"title":"%s","path":"%s","start":1,"end":6,"description":"%s","poc":"%s","impact":"越权读写"}],"excluded":[],"open_items":[],"coverage_note":"已核对 %s"}}`, title, target, desc, poc, target)
			}
		}

		w.Header().Set("Content-Type", "text/event-stream")
		chunk, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{"delta": map[string]any{"content": reply}}},
		})
		usageChunk, _ := json.Marshal(map[string]any{
			"choices": []any{},
			"usage":   map[string]any{"prompt_tokens": 120, "completion_tokens": 45},
		})
		fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", chunk, usageChunk)
	}))
	defer llmSrv.Close()

	r, svc := newTestRouter(t)
	llmCfg := config.LLMConfig{BaseURL: llmSrv.URL, APIKey: "local-test-key", Model: "scanflow-test-model", Timeout: 30}
	svc.LLMConfig = llmCfg
	svc.LLM = llm.New(llmCfg)
	svc.ModelName = llmCfg.Model
	svc.SetAutoRun(true)
	svc.SetScanFlowMode(true)

	// 启动 Dispatcher + 双并行 Worker（worker-1 / worker-2）。
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dispatcher := scanflow.NewDispatcher(svc.Store.Pool(), redisOpt)
	defer func() { _ = dispatcher.Close() }()
	app.StartScanFlowDispatcher(ctx, dispatcher)

	hostCfg := workerhost.Config{
		PythonPath:   pyPath,
		WorkDir:      t.TempDir(),
		StartTimeout: 30 * time.Second,
	}
	workerErrs := make(chan error, 2)
	for _, id := range []string{"worker-1", "worker-2"} {
		go func(owner string) {
			workerErrs <- scanflow.RunWorker(ctx, svc.Store.Pool(), redisOpt, owner, func(ctx context.Context, lease scanflow.Lease) (scanflow.Execution, error) {
				return svc.ExecuteScanFlowWork(ctx, lease, hostCfg)
			})
		}(id)
	}
	defer func() {
		cancel()
		for range 2 {
			if err := <-workerErrs; err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("worker exit error: %v", err)
			}
		}
	}()

	// 1. 通过真实 Web 入口 POST /api/scans 上传双文件 Go 快照。
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	for name, content := range map[string]string{
		"alpha.go": "package main\nimport \"net/http\"\nfunc alphaHandler(w http.ResponseWriter, r *http.Request) {\n\t_, _ = w.Write([]byte(r.URL.Query().Get(\"q\")))\n}\nfunc registerAlpha() { http.HandleFunc(\"/alpha\", alphaHandler) }\n",
		"beta.go":  "package main\nimport \"net/http\"\nfunc betaHandler(w http.ResponseWriter, r *http.Request) {\n\t_, _ = w.Write([]byte(\"ok\"))\n}\nfunc registerBeta() { http.HandleFunc(\"/beta\", betaHandler) }\n",
	} {
		fw, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write([]byte(content))
	}
	_ = zw.Close()

	var formBuf bytes.Buffer
	mw := multipart.NewWriter(&formBuf)
	part, _ := mw.CreateFormFile("archive", "dual.zip")
	_, _ = part.Write(zipBuf.Bytes())
	_ = mw.WriteField("prompt", "排查 alpha.go 与 beta.go 的接口安全")
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/scans", &formBuf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Idempotency-Key", "w7-web-upload-1")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/scans = %d: %s", rec.Code, rec.Body.String())
	}
	var uploadResp struct {
		ScanID string `json:"scan_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &uploadResp); err != nil {
		t.Fatal(err)
	}

	// 2. 等待双 Worker 完成整条 4 阶段 DAG。
	var runID string
	var finalDetail struct {
		Runs []struct {
			ID        string `json:"id"`
			Status    string `json:"status"`
			WorkItems []struct {
				ID            string `json:"id"`
				Kind          string `json:"kind"`
				WorkKey       string `json:"work_key"`
				Status        string `json:"status"`
				EvidenceCount int    `json:"evidence_count"`
				CallCount     int    `json:"call_count"`
				TotalTokens   int64  `json:"total_tokens"`
			} `json:"work_items"`
			WorkEdges    []any `json:"work_edges"`
			StageTimings []struct {
				Stage       string `json:"stage"`
				ItemCount   int    `json:"item_count"`
				KnownCount  int    `json:"known_count"`
				DurationMS  *int64 `json:"duration_ms"`
				CallCount   int    `json:"call_count"`
				TotalTokens int64  `json:"total_tokens"`
			} `json:"stage_timings"`
		} `json:"runs"`
	}
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		getRec := httptest.NewRecorder()
		r.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/api/scans/"+uploadResp.ScanID, nil))
		if getRec.Code == http.StatusOK {
			_ = json.Unmarshal(getRec.Body.Bytes(), &finalDetail)
			if len(finalDetail.Runs) > 0 {
				runID = finalDetail.Runs[0].ID
				if finalDetail.Runs[0].Status == "completed" {
					break
				}
				if finalDetail.Runs[0].Status == "failed" {
					t.Fatalf("ScanFlow Web run failed: %s", getRec.Body.String())
				}
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	if len(finalDetail.Runs) == 0 || finalDetail.Runs[0].Status != "completed" {
		t.Fatalf("timeout waiting for Web ScanFlow completion, got %+v", finalDetail)
	}

	mu.Lock()
	leakErr := verifierLeakErr
	mu.Unlock()
	if leakErr != nil {
		t.Fatal(leakErr)
	}

	run := finalDetail.Runs[0]
	// 应有 6 个工作项：plan + I1 + I2 + I1/V-C1 + I2/V-C1 + finalize。
	if len(run.WorkItems) != 6 {
		t.Fatalf("expected 6 work items (plan, I1, I2, 2x verify, finalize), got %d: %+v", len(run.WorkItems), run.WorkItems)
	}
	for _, w := range run.WorkItems {
		if w.Status != "succeeded" {
			t.Fatalf("work item %s not succeeded: %+v", w.WorkKey, w)
		}
		if w.Kind != "finalize" && w.CallCount == 0 {
			t.Fatalf("work item %s (%s) missing attributed model calls: %+v", w.WorkKey, w.Kind, w)
		}
		if (w.Kind == "investigate" || w.Kind == "verify") && w.EvidenceCount == 0 {
			t.Fatalf("work item %s (%s) missing attributed source evidence: %+v", w.WorkKey, w.Kind, w)
		}
	}
	if len(run.StageTimings) != 4 {
		t.Fatalf("expected 4 stage_timings (plan/investigate/verify/finalize), got %+v", run.StageTimings)
	}
	for _, st := range run.StageTimings {
		if st.DurationMS == nil || st.KnownCount != st.ItemCount {
			t.Fatalf("incomplete stage timing: %+v", st)
		}
	}

	// 3. 核对单工作项只读详情接口（证据 + 模型账本归属）。
	for _, w := range run.WorkItems {
		if w.Kind != "investigate" && w.Kind != "verify" {
			continue
		}
		wRec := httptest.NewRecorder()
		r.ServeHTTP(wRec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/scans/%s/runs/%s/work-items/%s", uploadResp.ScanID, runID, w.ID), nil))
		if wRec.Code != http.StatusOK {
			t.Fatalf("GET work item %s = %d: %s", w.WorkKey, wRec.Code, wRec.Body.String())
		}
		var detail struct {
			Evidence   []any `json:"evidence"`
			ModelCalls []any `json:"model_calls"`
		}
		_ = json.Unmarshal(wRec.Body.Bytes(), &detail)
		if len(detail.Evidence) == 0 || len(detail.ModelCalls) == 0 {
			t.Fatalf("work item %s inspector missing evidence or calls: %s", w.WorkKey, wRec.Body.String())
		}
	}

	// 4. 核对持久化 v2 报告包含 confirmed_both + disputed + attack_surface + coverage.files。
	repRec := httptest.NewRecorder()
	r.ServeHTTP(repRec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/scans/%s/runs/%s/report", uploadResp.ScanID, runID), nil))
	if repRec.Code != http.StatusOK {
		t.Fatalf("GET report = %d: %s", repRec.Code, repRec.Body.String())
	}
	var reportEnv struct {
		Report struct {
			StopReason string `json:"stop_reason"`
			Candidates []struct {
				Title              string `json:"title"`
				VerificationReview struct {
					Status          string `json:"status"`
					VerifierVerdict string `json:"verifier_verdict"`
					WorkID          string `json:"work_id"`
					VerifierRefs    []any  `json:"verifier_refs"`
				} `json:"verification_review"`
			} `json:"candidates"`
			AttackSurface *struct {
				Entrypoints []any `json:"entrypoints"`
			} `json:"attack_surface"`
			Coverage struct {
				Files []any `json:"files"`
			} `json:"coverage"`
		} `json:"report"`
	}
	if err := json.Unmarshal(repRec.Body.Bytes(), &reportEnv); err != nil {
		t.Fatal(err)
	}
	if reportEnv.Report.StopReason != "model_concluded" || len(reportEnv.Report.Candidates) != 2 {
		t.Fatalf("unexpected report: %s", repRec.Body.String())
	}
	var sawConfirmed, sawDisputed bool
	for _, c := range reportEnv.Report.Candidates {
		if c.VerificationReview.Status == "confirmed_both" && len(c.VerificationReview.VerifierRefs) > 0 {
			sawConfirmed = true
		}
		if c.VerificationReview.Status == "disputed" && c.VerificationReview.VerifierVerdict == "exclude" {
			sawDisputed = true
		}
	}
	if !sawConfirmed || !sawDisputed {
		t.Fatalf("expected both confirmed_both and disputed verdicts, got %s", repRec.Body.String())
	}
	if reportEnv.Report.AttackSurface == nil || len(reportEnv.Report.AttackSurface.Entrypoints) < 2 {
		t.Fatalf("missing attack_surface in ScanFlow finalized report: %s", repRec.Body.String())
	}
	if len(reportEnv.Report.Coverage.Files) != 2 {
		t.Fatalf("expected 2 files in DB-rebuilt coverage, got %d", len(reportEnv.Report.Coverage.Files))
	}

	// 5. 验证 Web 续审入口 POST /api/scans/:id/runs 在 ScanFlow 模式下同样走队列并保持幂等。
	fuReq := httptest.NewRequest(http.MethodPost, "/api/scans/"+uploadResp.ScanID+"/runs", strings.NewReader(`{"focus":"重点复核 alpha.go"}`))
	fuReq.Header.Set("Content-Type", "application/json")
	fuReq.Header.Set("Idempotency-Key", "w7-web-followup-1")
	fuRec := httptest.NewRecorder()
	r.ServeHTTP(fuRec, fuReq)
	if fuRec.Code != http.StatusAccepted {
		t.Fatalf("POST follow-up = %d: %s", fuRec.Code, fuRec.Body.String())
	}
	var fuResp struct {
		RunID  string `json:"run_id"`
		Reused bool   `json:"reused"`
	}
	_ = json.Unmarshal(fuRec.Body.Bytes(), &fuResp)
	if fuResp.RunID == "" || fuResp.Reused {
		t.Fatalf("unexpected follow-up response: %s", fuRec.Body.String())
	}
	// 同键同内容重试应复用原运行。
	fuReq2 := httptest.NewRequest(http.MethodPost, "/api/scans/"+uploadResp.ScanID+"/runs", strings.NewReader(`{"focus":"重点复核 alpha.go"}`))
	fuReq2.Header.Set("Content-Type", "application/json")
	fuReq2.Header.Set("Idempotency-Key", "w7-web-followup-1")
	fuRec2 := httptest.NewRecorder()
	r.ServeHTTP(fuRec2, fuReq2)
	if fuRec2.Code != http.StatusAccepted {
		t.Fatalf("POST follow-up retry = %d: %s", fuRec2.Code, fuRec2.Body.String())
	}
	var fuResp2 struct {
		RunID  string `json:"run_id"`
		Reused bool   `json:"reused"`
	}
	_ = json.Unmarshal(fuRec2.Body.Bytes(), &fuResp2)
	if fuResp2.RunID != fuResp.RunID || !fuResp2.Reused {
		t.Fatalf("expected idempotent reuse of %s, got %s", fuResp.RunID, fuRec2.Body.String())
	}
	// 等待续审完成，确保双运行均可正常结束。
	deadline2 := time.Now().Add(45 * time.Second)
	var fuDone bool
	for time.Now().Before(deadline2) {
		runObj, err := svc.Store.GetRun(t.Context(), uploadResp.ScanID, fuResp.RunID)
		if err == nil && runObj.Status == "completed" {
			fuDone = true
			break
		}
		if err == nil && runObj.Status == "failed" {
			t.Fatalf("follow-up ScanFlow run failed")
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !fuDone {
		t.Fatalf("timeout waiting for follow-up ScanFlow run %s", fuResp.RunID)
	}
}
