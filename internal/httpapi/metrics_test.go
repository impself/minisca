package httpapi

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/workerhost"
	"github.com/jackc/pgx/v5/pgxpool"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

func TestScanFlowMetrics(t *testing.T) {
	router, svc := newTestRouter(t)
	ctx := t.Context()
	pool := svc.Store.Pool()
	otherPool, err := pgxpool.NewWithConfig(ctx, pool.Config())
	if err != nil {
		t.Fatal(err)
	}
	defer otherPool.Close()
	firstWorker, secondWorker := scanflow.New(pool), scanflow.New(otherPool)

	scrape := func() map[string]*dto.MetricFamily {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
			t.Fatalf("指标请求失败：HTTP %d %s", w.Code, w.Body.String())
		}
		parser := expfmt.NewTextParser(model.LegacyValidation)
		families, err := parser.TextToMetricFamilies(w.Body)
		if err != nil {
			t.Fatal(err)
		}
		return families
	}
	expectPlan := func(families map[string]*dto.MetricFamily, ready, inflight, reclaims, conflicts float64) {
		t.Helper()
		for _, check := range []struct {
			name string
			kind dto.MetricType
			want float64
		}{
			{"minisca_queue_depth", dto.MetricType_GAUGE, ready},
			{"minisca_inflight_works", dto.MetricType_GAUGE, inflight},
			{"minisca_lease_reclaims_total", dto.MetricType_COUNTER, reclaims},
			{"minisca_effect_conflicts_total", dto.MetricType_COUNTER, conflicts},
		} {
			family := families[check.name]
			if family == nil || family.GetType() != check.kind {
				t.Fatalf("%s 缺失或类型错误：%v", check.name, family)
			}
			metric := findWorkMetric(t, family, "plan", "")
			got := metric.GetGauge().GetValue() + metric.GetCounter().GetValue()
			if got != check.want {
				t.Fatalf("%s{kind=plan} = %v，期望 %v", check.name, got, check.want)
			}
		}
	}
	expectPlan(scrape(), 0, 0, 0, 0)

	archive := writeSourceZip(t, "main.go", "package main\nfunc main() {}\n")
	imported, err := svc.ImportTask(ctx, archive, app.ScanInput{Goal: "观察源码读取诊断的执行指标"})
	if err != nil {
		t.Fatal(err)
	}
	runID, err := svc.StartSourceProbe(ctx, imported.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	expectPlan(scrape(), 1, 0, 0, 0)
	var planID string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM work_items WHERE run_id = $1::uuid AND kind = 'plan'`, runID).Scan(&planID); err != nil {
		t.Fatal(err)
	}
	claim := func(flow *scanflow.Service, owner string) scanflow.Lease {
		t.Helper()
		lease, err := flow.Claim(ctx, planID, 1, owner, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return lease
	}
	lease := claim(firstWorker, "metrics-1")
	expectPlan(scrape(), 0, 1, 0, 0)
	if err := firstWorker.Fail(ctx, lease, "测试计划执行失败后安排重试", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	expectPlan(scrape(), 1, 0, 0, 0)
	claim(firstWorker, "metrics-1")
	if _, err := pool.Exec(ctx, `UPDATE work_items SET lease_until = clock_timestamp() - interval '1 second'
		WHERE id = $1::uuid`, planID); err != nil {
		t.Fatal(err)
	}
	expectPlan(scrape(), 0, 0, 0, 0)

	lease = claim(secondWorker, "metrics-2")
	expectPlan(scrape(), 0, 1, 1, 0)
	result, err := svc.ExecuteSourceCheck(ctx, lease, workerhost.Config{})
	if err != nil || result.Failure != nil {
		t.Fatalf("计划执行失败：%v, %v", err, result.Failure)
	}
	effect := "work:" + planID
	if _, replayed, err := secondWorker.CommitEffect(ctx, lease, effect, result.Result, result.Next); err != nil || replayed {
		t.Fatalf("首次提交应生效：%t, %v", replayed, err)
	}
	if _, replayed, err := firstWorker.CommitEffect(ctx, lease, effect, result.Result, result.Next); err != nil || !replayed {
		t.Fatalf("同一结果应允许重放：%t, %v", replayed, err)
	}
	if _, _, err := firstWorker.CommitEffect(ctx, lease, effect, []byte(`{}`), nil); !errors.Is(err, scanflow.ErrEffectConflict) {
		t.Fatalf("不同摘要应返回冲突：%v", err)
	}

	families := scrape()
	expectPlan(families, 0, 0, 1, 1)
	verifyWorkMetricLabels(t, families)
	if got := findWorkMetric(t, families["minisca_queue_depth"], "investigate", "").GetGauge().GetValue(); got != 1 {
		t.Fatalf("后续调查项应进入待领取队列，实际 %v", got)
	}
	duration := families["minisca_work_duration_seconds"]
	for _, outcome := range []string{"succeeded", "failed"} {
		histogram := findWorkMetric(t, duration, "plan", outcome).GetHistogram()
		if histogram.GetSampleCount() != 1 || histogram.GetSampleSum() <= 0 || len(histogram.GetBucket()) < 2 {
			t.Fatalf("应记录一次 %s 的执行耗时：%v", outcome, histogram)
		}
		for _, bucket := range histogram.GetBucket() {
			var want uint64
			if histogram.GetSampleSum() <= bucket.GetUpperBound() {
				want = 1
			}
			if bucket.GetCumulativeCount() != want {
				t.Fatalf("%s 的直方图分组 %v，期望累积值 %d", outcome, bucket, want)
			}
		}
		t.Logf("plan %s：count=%d sum=%g 秒", outcome, histogram.GetSampleCount(), histogram.GetSampleSum())
	}
	if _, err := svc.Store.ControlScanFlow(ctx, imported.Task.ID, runID, "pause", 1); err != nil {
		t.Fatal(err)
	}
	if got := findWorkMetric(t, scrape()["minisca_queue_depth"], "investigate", "").GetGauge().GetValue(); got != 0 {
		t.Fatalf("已暂停的调查项不应计入队列，实际 %v", got)
	}
	pool.Close()
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "pool") {
		t.Fatalf("采集失败应返回 503 且隐藏数据库错误：%d %s", w.Code, w.Body.String())
	}
}

func findWorkMetric(t *testing.T, family *dto.MetricFamily, kind, outcome string) *dto.Metric {
	t.Helper()
	for _, metric := range family.GetMetric() {
		var gotKind, gotOutcome string
		for _, label := range metric.GetLabel() {
			switch label.GetName() {
			case "kind":
				gotKind = label.GetValue()
			case "outcome":
				gotOutcome = label.GetValue()
			}
		}
		if gotKind == kind && gotOutcome == outcome {
			return metric
		}
	}
	t.Fatalf("%s 缺少 kind=%s outcome=%s", family.GetName(), kind, outcome)
	return nil
}

func verifyWorkMetricLabels(t *testing.T, families map[string]*dto.MetricFamily) {
	t.Helper()
	if len(families) != 5 {
		t.Fatalf("应输出规定的五组指标，实际 %d 组", len(families))
	}
	for name, family := range families {
		count, labels := 4, 1
		if name == "minisca_work_duration_seconds" {
			if family.GetType() != dto.MetricType_HISTOGRAM {
				t.Fatalf("%s 应为直方图", name)
			}
			count, labels = 8, 2
		}
		if len(family.GetMetric()) != count {
			t.Fatalf("%s 应有 %d 个序列，实际 %d 个", name, count, len(family.GetMetric()))
		}
		for _, metric := range family.GetMetric() {
			if len(metric.GetLabel()) != labels {
				t.Fatalf("%s 标签数量错误：%v", name, metric.GetLabel())
			}
			for _, label := range metric.GetLabel() {
				switch label.GetName() {
				case "kind":
					if slices.Contains([]string{"plan", "investigate", "verify", "finalize"}, label.GetValue()) {
						continue
					}
				case "outcome":
					if labels == 2 && slices.Contains([]string{"succeeded", "failed"}, label.GetValue()) {
						continue
					}
				}
				t.Fatalf("%s 出现不允许的标签：%v", name, label)
			}
		}
	}
}
