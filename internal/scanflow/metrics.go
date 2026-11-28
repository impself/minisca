package scanflow

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
)

var (
	workKinds      = []string{"plan", "investigate", "verify", "finalize"}
	workOutcomes   = []string{"succeeded", "failed"}
	durationBounds = []float64{0.1, 0.5, 1, 5, 15, 30, 60, 120, 300, 600, 1200}

	queueDepthDesc = prometheus.NewDesc("minisca_queue_depth",
		"Current ready work items in active runs.", []string{"kind"}, nil)
	inflightWorksDesc = prometheus.NewDesc("minisca_inflight_works",
		"Current work items with a valid lease in active runs.", []string{"kind"}, nil)
	leaseReclaimsDesc = prometheus.NewDesc("minisca_lease_reclaims_total",
		"Total successful claims of work items with an expired lease.", []string{"kind"}, nil)
	effectConflictsDesc = prometheus.NewDesc("minisca_effect_conflicts_total",
		"Total rejected work effect submissions with a conflicting identity or digest.", []string{"kind"}, nil)
	workDurationDesc = prometheus.NewDesc("minisca_work_duration_seconds",
		"Seconds from claim to recording a successful or failed attempt.", []string{"kind", "outcome"}, nil)
)

func recordWorkCounter(ctx context.Context, tx pgx.Tx, name, kind string) error {
	_, err := tx.Exec(ctx, `INSERT INTO scanflow_work_counters (name, kind, total) VALUES ($1, $2, 1)
		ON CONFLICT (name, kind) DO UPDATE SET total = scanflow_work_counters.total + 1`, name, kind)
	if err != nil {
		return fmt.Errorf("record %s metric: %w", name, err)
	}
	return nil
}

func commitWorkDuration(ctx context.Context, tx pgx.Tx, kind, outcome string, claimedAt time.Time) error {
	// 统计与结果一同提交；使用数据库时钟计算耗时，避免不同 Worker 的时钟误差。
	_, err := tx.Exec(ctx, `WITH observation AS (
		SELECT GREATEST(0, EXTRACT(EPOCH FROM clock_timestamp() - $3::timestamptz))::double precision AS seconds
	)
	INSERT INTO scanflow_work_duration_buckets (kind, outcome, upper_bound_seconds, total, seconds_sum)
	SELECT $1, $2, COALESCE((SELECT min(bound) FROM unnest($4::double precision[]) AS bound WHERE bound >= seconds), 0), 1, seconds
	FROM observation
	ON CONFLICT (kind, outcome, upper_bound_seconds) DO UPDATE SET
		total = scanflow_work_duration_buckets.total + 1,
		seconds_sum = scanflow_work_duration_buckets.seconds_sum + EXCLUDED.seconds_sum`, kind, outcome, claimedAt, durationBounds)
	if err != nil {
		return fmt.Errorf("record work duration: %w", err)
	}
	return tx.Commit(ctx)
}

type workMetricTotals struct {
	Kind      string
	Ready     int64
	Inflight  int64
	Reclaims  int64
	Conflicts int64
}

type workDurationBucket struct {
	Kind    string
	Outcome string
	Bound   float64
	Total   int64
	Sum     float64
}

// GatherMetrics 读取所有 Worker 共用的统计，返回仅包含 ScanFlow 指标的采集结果。
func GatherMetrics(ctx context.Context, pool *pgxpool.Pool) (*prometheus.Registry, error) {
	rows, err := pool.Query(ctx, `WITH live AS (
		SELECT w.kind, count(*) FILTER (WHERE w.status = 'ready') AS ready,
		       count(*) FILTER (WHERE w.status = 'running' AND w.lease_until > now()) AS inflight
		FROM work_items w JOIN review_runs r ON r.id = w.run_id AND r.generation = w.generation
		WHERE r.status = 'running' AND r.control_state = 'active' AND w.status IN ('ready', 'running')
		GROUP BY w.kind
	)
	SELECT kinds.kind, COALESCE(l.ready, 0), COALESCE(l.inflight, 0), COALESCE(reclaims.total, 0), COALESCE(conflicts.total, 0)
	FROM unnest($1::text[]) AS kinds(kind)
	LEFT JOIN live l ON l.kind = kinds.kind
	LEFT JOIN scanflow_work_counters reclaims ON reclaims.kind = kinds.kind AND reclaims.name = 'lease_reclaims'
	LEFT JOIN scanflow_work_counters conflicts ON conflicts.kind = kinds.kind AND conflicts.name = 'effect_conflicts'`, workKinds)
	if err != nil {
		return nil, fmt.Errorf("query work metric totals: %w", err)
	}
	totals, err := pgx.CollectRows(rows, pgx.RowToStructByPos[workMetricTotals])
	if err != nil {
		return nil, fmt.Errorf("read work metric totals: %w", err)
	}
	rows, err = pool.Query(ctx, `SELECT kind, outcome, upper_bound_seconds, total, seconds_sum FROM scanflow_work_duration_buckets`)
	if err != nil {
		return nil, fmt.Errorf("query work duration buckets: %w", err)
	}
	buckets, err := pgx.CollectRows(rows, pgx.RowToStructByPos[workDurationBucket])
	if err != nil {
		return nil, fmt.Errorf("read work duration buckets: %w", err)
	}

	metrics := make(metricSnapshot, 0, len(workKinds)*(4+len(workOutcomes)))
	for _, total := range totals {
		metrics = append(metrics,
			prometheus.MustNewConstMetric(queueDepthDesc, prometheus.GaugeValue, float64(total.Ready), total.Kind),
			prometheus.MustNewConstMetric(inflightWorksDesc, prometheus.GaugeValue, float64(total.Inflight), total.Kind),
			prometheus.MustNewConstMetric(leaseReclaimsDesc, prometheus.CounterValue, float64(total.Reclaims), total.Kind),
			prometheus.MustNewConstMetric(effectConflictsDesc, prometheus.CounterValue, float64(total.Conflicts), total.Kind),
		)
	}
	metrics = appendDurationMetrics(metrics, buckets)
	registry := prometheus.NewRegistry()
	registry.MustRegister(metrics)
	return registry, nil
}

func appendDurationMetrics(metrics metricSnapshot, buckets []workDurationBucket) metricSnapshot {
	type series struct {
		kind, outcome string
	}
	groups := make(map[series][]workDurationBucket)
	for _, bucket := range buckets {
		key := series{bucket.Kind, bucket.Outcome}
		groups[key] = append(groups[key], bucket)
	}
	for _, kind := range workKinds {
		for _, outcome := range workOutcomes {
			cumulative := make(map[float64]uint64, len(durationBounds))
			var total uint64
			var sum float64
			for _, bucket := range groups[series{kind, outcome}] {
				count := uint64(bucket.Total)
				total += count
				sum += bucket.Sum
				if bucket.Bound != 0 {
					cumulative[bucket.Bound] = count
				}
			}
			// Prometheus 的每个有限区间包含所有更短的观测，+Inf 由客户端按总数提供。
			var count uint64
			for _, bound := range durationBounds {
				count += cumulative[bound]
				cumulative[bound] = count
			}
			metrics = append(metrics, prometheus.MustNewConstHistogram(workDurationDesc, total, sum, cumulative, kind, outcome))
		}
	}
	return metrics
}

type metricSnapshot []prometheus.Metric

func (m metricSnapshot) Describe(ch chan<- *prometheus.Desc) {
	for _, metric := range m {
		ch <- metric.Desc()
	}
}

func (m metricSnapshot) Collect(ch chan<- prometheus.Metric) {
	for _, metric := range m {
		ch <- metric
	}
}
