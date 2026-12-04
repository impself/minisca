import { useMemo, useState } from 'react';
import { Alert, Button, Select, Skeleton } from 'antd';
import {
  ApiError,
  getReport,
  type CandidateAnnotation,
  type RunReport,
  type ScanRun,
} from '../api';
import { formatTime } from '../format';
import './RunCompare.css';

type Bucket = 'new' | 'persisting' | 'resolved' | 'notReviewed';

interface ComparedCandidate {
  title: string;
  location: string;
  index: number;
}

const bucketLabels: Record<Bucket, string> = {
  new: '新增',
  persisting: '仍存在',
  resolved: '已解决',
  notReviewed: '未复查',
};

const bucketTones: Record<Bucket, string> = {
  new: 'error',
  persisting: 'warn',
  resolved: 'ok',
  notReviewed: 'muted',
};

function annotated(annotations: CandidateAnnotation[], index: number): boolean {
  return annotations.some((item) => item.kind === 'candidate' && item.item_index === index && item.verdict);
}

function toCompared(report: RunReport): ComparedCandidate[] {
  return (report.run.report?.candidates ?? []).map((candidate, index) => ({
    title: candidate.title,
    location: `${candidate.location.path}:${candidate.location.start}-${candidate.location.end}`,
    index,
  }));
}

function compareReports(base: RunReport, current: RunReport): Record<Bucket, ComparedCandidate[]> {
  const baseItems = toCompared(base);
  const currentItems = toCompared(current);
  const currentKeys = new Set(currentItems.map((item) => item.location));
  const baseByKey = new Map(baseItems.map((item) => [item.location, item]));
  const buckets: Record<Bucket, ComparedCandidate[]> = {
    new: currentItems.filter((item) => !baseByKey.has(item.location)),
    persisting: currentItems.filter((item) => baseByKey.has(item.location)),
    resolved: [],
    notReviewed: [],
  };
  for (const item of baseItems) {
    if (currentKeys.has(item.location)) continue;
    const target = annotated(base.annotations, item.index) ? 'resolved' : 'notReviewed';
    buckets[target].push(item);
  }
  return buckets;
}

// RunComparePanel 用两次已保存报告做增量对比。四桶保留空项，
// "未复查"与"已解决"分开，避免把缺少人工判定的候选当成已修复。
export function RunComparePanel({ scanId, runId, runs }: {
  scanId: string;
  runId: string;
  runs: ScanRun[];
}) {
  const candidates = runs.filter((run) => run.id !== runId);
  const [baseline, setBaseline] = useState<string | undefined>(() => candidates[0]?.id);
  const [current, setCurrent] = useState<string | undefined>(() => runId);
  const [loaded, setLoaded] = useState<{ base: RunReport; current: RunReport } | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const buckets = useMemo(
    () => loaded ? compareReports(loaded.base, loaded.current) : null,
    [loaded],
  );

  const load = async () => {
    if (!baseline || !current || loading) return;
    setLoading(true);
    setError(null);
    try {
      const [base, next] = await Promise.all([
        getReport(scanId, baseline),
        getReport(scanId, current),
      ]);
      setLoaded({ base, current: next });
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '报告对比失败');
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="ms-detail-panel">
      <div className="ms-report-compare-controls">
        <Select
          value={baseline}
          onChange={setBaseline}
          placeholder="选择基线运行"
          aria-label="选择基线运行"
          className="ms-report-compare-select"
          options={runs.map((run) => ({ value: run.id, label: `${run.id.slice(0, 8)} · ${formatTime(run.started_at)}` }))}
        />
        <span className="ms-chat-meta">对比</span>
        <Select
          value={current}
          onChange={setCurrent}
          placeholder="选择当前运行"
          aria-label="选择当前运行"
          className="ms-report-compare-select"
          options={runs.map((run) => ({ value: run.id, label: `${run.id.slice(0, 8)} · ${formatTime(run.started_at)}` }))}
        />
        <Button type="primary" onClick={() => void load()} loading={loading} disabled={!baseline || !current}>
          对比
        </Button>
      </div>
      {candidates.length === 0 && (
        <p className="ms-chat-meta">本会话只有一次审查；使用“补充分析”发起再次审查后即可对比。</p>
      )}
      {error && <Alert type="error" showIcon message="对比失败" description={error} />}
      {loading && !loaded && <Skeleton active paragraph={{ rows: 6 }} />}
      {buckets && (
        <div className="ms-report-compare-grid">
          {(Object.keys(bucketLabels) as Bucket[]).map((key) => (
            <section className="ms-report-compare-bucket" key={key}>
              <h4>
                <span className={`ms-chip ms-chip--${bucketTones[key]}`}>{bucketLabels[key]}</span>
                <span className="ms-mono">{buckets[key].length}</span>
              </h4>
              {buckets[key].length === 0 ? (
                <p className="ms-chat-meta">无</p>
              ) : (
                <ul>
                  {buckets[key].map((item) => (
                    <li key={`${key}-${item.location}-${item.index}`}>
                      <span title={item.title}>{item.title}</span>
                      <code className="ms-mono">{item.location}</code>
                    </li>
                  ))}
                </ul>
              )}
            </section>
          ))}
        </div>
      )}
    </div>
  );
}
