import { useEffect, useMemo, useState } from 'react';
import { Alert, App as AntApp, Button, Skeleton } from 'antd';
import { CloseOutlined } from '@ant-design/icons';
import {
  ApiError,
  getEvidence,
  getWorkItemDetail,
  type RunControlState,
  type WorkEdge,
  type WorkItem,
  type WorkItemDetail,
  type WorkItemVerdictRef,
} from '../api';
import { formatClock, formatTime } from '../format';
import {
  modelCallPurposeLabels,
  modelCallStatusView,
  statusOf,
  workItemKindLabels,
} from '../status';
import { CopyButton } from './CopyButton';
import { AgentWorkResult } from './AgentWorkResults';
import type { CodeInspectionTarget } from './ReportView';
import { StatusChip } from './StatusChip';
import { effectiveWorkStatus, formatWorkDuration } from './workItemView';
import './WorkItemDag.css';

const evidenceRoleLabels: Record<string, string> = {
  profiler: '业务分析',
  planner: '规划',
  worker: '调查',
  investigator: '调查',
  verifier: '独立复核',
  arbiter: '争议仲裁',
  synthesizer: '归约研判',
};

export function WorkItemInspector({
  scanId,
  runId,
  item,
  workItems,
  workEdges,
  controlState,
  onSelectWorkItem,
  onInspectTarget,
}: {
  scanId?: string;
  runId?: string;
  item: WorkItem;
  workItems: WorkItem[];
  workEdges: WorkEdge[];
  controlState?: RunControlState;
  onSelectWorkItem: (workId: string | null) => void;
  onInspectTarget?: (target: CodeInspectionTarget) => void;
}) {
  const { message } = AntApp.useApp();
  const [detail, setDetail] = useState<WorkItemDetail | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [reloadTick, setReloadTick] = useState(0);
  const [openingEvidenceId, setOpeningEvidenceId] = useState<string | null>(null);

  useEffect(() => {
    if (!scanId || !runId) {
      setDetail(null);
      setLoading(false);
      setError(null);
      return;
    }
    let cancelled = false;
    setDetail(null);
    setLoading(true);
    setError(null);
    getWorkItemDetail(scanId, runId, item.id)
      .then((res) => {
        if (!cancelled) setDetail(res);
      })
      .catch((err: Error) => {
        if (!cancelled) {
          setError(err instanceof ApiError ? err.message : '工作项详情读取失败');
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [scanId, runId, item.id, item.updated_at, reloadTick]);

  const current = detail?.work_item ?? item;
  const { view: statusView } = effectiveWorkStatus(current, controlState);
  const durationText = formatWorkDuration(current, controlState);

  const byId = useMemo(() => new Map(workItems.map((w) => [w.id, w])), [workItems]);
  const upstreamItems = useMemo(
    () => workEdges
      .filter((e) => e.downstream_id === item.id)
      .map((e) => byId.get(e.upstream_id))
      .filter((w): w is WorkItem => w !== undefined),
    [workEdges, item.id, byId],
  );
  const downstreamItems = useMemo(
    () => workEdges
      .filter((e) => e.upstream_id === item.id)
      .map((e) => byId.get(e.downstream_id))
      .filter((w): w is WorkItem => w !== undefined),
    [workEdges, item.id, byId],
  );

  const unknownTokenCalls = detail
    ? detail.model_calls.filter((c) => c.prompt_tokens === null || c.completion_tokens === null).length
    : 0;

  const openEvidence = async (evidenceId: string, range?: { start: number; end: number }) => {
    if (!scanId || !runId || !onInspectTarget) return;
    setOpeningEvidenceId(evidenceId);
    try {
      const ev = await getEvidence(scanId, runId, evidenceId);
      const start = range?.start ?? ev.start;
      const end = range?.end ?? ev.end;
      onInspectTarget({
        path: ev.path,
        start,
        end,
        evidenceId,
        evidenceDetail: ev,
        reference: {
          path: ev.path,
          start,
          end,
          evidence_id: evidenceId,
        },
      });
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : '源码证据读取失败');
    } finally {
      setOpeningEvidenceId(null);
    }
  };

  const inspectVerdictRef = (ref: WorkItemVerdictRef) => {
    if (!onInspectTarget) return;
    if (ref.evidence_id && scanId && runId) {
      void openEvidence(ref.evidence_id, { start: ref.start, end: ref.end });
      return;
    }
    onInspectTarget({
      path: ref.path,
      start: ref.start,
      end: ref.end,
      reference: ref,
    });
  };

  return (
    <section className="ms-dag-inspector" aria-label="当前节点检视器" aria-busy={loading}>
      <div className="ms-dag-inspector-head">
        <div className="ms-dag-inspector-title">
          <span className="ms-timeline-section-title">当前节点检视器</span>
          <span className="ms-badge">{workItemKindLabels[current.kind]}</span>
          <span className="ms-mono ms-dag-inspector-key">{current.work_key}</span>
          <StatusChip view={statusView} />
          <span className="ms-badge ms-mono">第 {current.generation} 代</span>
        </div>
        <Button
          type="text"
          size="small"
          icon={<CloseOutlined />}
          onClick={() => onSelectWorkItem(null)}
          aria-label="关闭节点检视器"
        />
      </div>

      <dl className="ms-meta-list ms-dag-inspector-meta">
        <div>
          <dt>执行方</dt>
          <dd className="ms-mono">{current.owner_id ?? '未分配'}</dd>
        </div>
        <div>
          <dt>耗时</dt>
          <dd className="ms-mono">{durationText}</dd>
        </div>
        <div>
          <dt>开始时间</dt>
          <dd className="ms-mono">{current.started_at ? formatTime(current.started_at) : '未知'}</dd>
        </div>
        <div>
          <dt>结束时间</dt>
          <dd className="ms-mono">
            {current.finished_at
              ? formatTime(current.finished_at)
              : current.status === 'running'
                ? (controlState === 'paused' ? '暂停挂起' : '执行中')
                : '未知'}
          </dd>
        </div>
        <div>
          <dt>尝试次数</dt>
          <dd className="ms-mono">
            {current.attempt > 0
              ? `${current.attempt}${current.max_attempts > 0 ? ` / ${current.max_attempts}` : ''}`
              : '未领取'}
          </dd>
        </div>
        <div>
          <dt>已知 Token</dt>
          <dd className="ms-mono">
            {current.total_tokens.toLocaleString('zh-CN')}
            {unknownTokenCalls > 0 ? `（含 ${unknownTokenCalls} 次用量未知）` : ''}
          </dd>
        </div>
        <div>
          <dt>节点编号</dt>
          <dd className="ms-mono">
            {current.id.slice(0, 8)}
            <CopyButton text={current.id} label="复制工作项编号" />
          </dd>
        </div>
        {(upstreamItems.length > 0 || downstreamItems.length > 0) && (
          <div>
            <dt>依赖关联</dt>
            <dd className="ms-dag-dep-links">
              {upstreamItems.length > 0 && (
                <span className="ms-dag-dep-group">
                  前置：
                  {upstreamItems.map((u) => (
                    <Button
                      key={u.id}
                      type="link"
                      size="small"
                      className="ms-mono ms-dag-dep-btn"
                      onClick={() => onSelectWorkItem(u.id)}
                    >
                      {u.work_key}
                    </Button>
                  ))}
                </span>
              )}
              {downstreamItems.length > 0 && (
                <span className="ms-dag-dep-group">
                  后续：
                  {downstreamItems.map((d) => (
                    <Button
                      key={d.id}
                      type="link"
                      size="small"
                      className="ms-mono ms-dag-dep-btn"
                      onClick={() => onSelectWorkItem(d.id)}
                    >
                      {d.work_key}
                    </Button>
                  ))}
                </span>
              )}
            </dd>
          </div>
        )}
      </dl>

      {loading && <Skeleton active title={false} paragraph={{ rows: 3 }} />}
      {error && (
        <Alert
          type="warning"
          showIcon
          message="工作项详情暂不可读"
          description={error}
          action={
            <Button size="small" onClick={() => setReloadTick((n) => n + 1)}>
              重试
            </Button>
          }
        />
      )}

      {detail && (
        <div className="ms-dag-inspector-sections">
          <AgentWorkResult
            activity={detail.activity}
            kind={current.kind}
            openingEvidenceId={openingEvidenceId}
            onInspectRef={onInspectTarget ? inspectVerdictRef : undefined}
          />
          <div className="ms-dag-inspector-block">
            <div className="ms-dag-inspector-subhead">
              <span>读取证据</span>
              <span className="ms-mono">{detail.evidence.length} 条</span>
            </div>
            {detail.evidence.length === 0 ? (
              <p className="ms-chat-meta">本节点未记录源码读取凭证。</p>
            ) : (
              <ul className="ms-dag-evidence-list" aria-label="节点读取证据">
                {detail.evidence.map((ev) => {
                  const loc = `${ev.path}:${ev.start}${ev.end === ev.start ? '' : `–${ev.end}`}`;
                  return (
                    <li key={ev.evidence_id} className="ms-dag-evidence-row">
                      {onInspectTarget && scanId && runId ? (
                        <Button
                          type="link"
                          size="small"
                          className="ms-mono ms-dag-evidence-link"
                          loading={openingEvidenceId === ev.evidence_id}
                          onClick={() => void openEvidence(ev.evidence_id)}
                          aria-label={`查看证据 ${loc}`}
                        >
                          {loc}
                        </Button>
                      ) : (
                        <span className="ms-mono">{loc}</span>
                      )}
                      <span className="ms-dag-evidence-meta">
                        {ev.role && <span>{evidenceRoleLabels[ev.role] ?? ev.role}</span>}
                        {ev.content_sha256 && (
                          <span className="ms-mono" title={`SHA256 ${ev.content_sha256}`}>
                            {ev.content_sha256.slice(0, 12)}
                          </span>
                        )}
                      </span>
                    </li>
                  );
                })}
              </ul>
            )}
          </div>

          <div className="ms-dag-inspector-block">
            <div className="ms-dag-inspector-subhead">
              <span>关联模型调用</span>
              <span className="ms-mono">{detail.model_calls.length} 次</span>
            </div>
            {detail.model_calls.length === 0 ? (
              <p className="ms-chat-meta">本节点未记录模型调用。</p>
            ) : (
              <div className="ms-dag-calls-wrap">
                <table className="ms-detail-table">
                  <thead>
                    <tr>
                      <th>调用编号</th>
                      <th>阶段</th>
                      <th>模型</th>
                      <th>状态</th>
                      <th>输入 Token</th>
                      <th>输出 Token</th>
                      <th>时间</th>
                    </tr>
                  </thead>
                  <tbody>
                    {detail.model_calls.map((call) => (
                      <tr key={call.call_id}>
                        <td className="ms-mono" title={call.call_id}>{call.call_id.slice(0, 8)}</td>
                        <td>{call.purpose ? (modelCallPurposeLabels[call.purpose] ?? call.purpose) : '—'}</td>
                        <td className="ms-mono">{call.model_name || '—'}</td>
                        <td><StatusChip view={statusOf(modelCallStatusView, call.status)} /></td>
                        <td className="ms-mono">
                          {call.prompt_tokens !== null ? call.prompt_tokens.toLocaleString('zh-CN') : '未知'}
                        </td>
                        <td className="ms-mono">
                          {call.completion_tokens !== null ? call.completion_tokens.toLocaleString('zh-CN') : '未知'}
                        </td>
                        <td className="ms-mono" title={formatTime(call.created_at)}>
                          {formatClock(new Date(call.created_at))}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        </div>
      )}
    </section>
  );
}
