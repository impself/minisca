import { useEffect, useState } from 'react';
import { App as AntApp, Alert, Button, Collapse, Drawer, Empty, Skeleton, Tooltip } from 'antd';
import {
  CheckCircleOutlined,
  DownloadOutlined,
  ExclamationCircleOutlined,
  FileTextOutlined,
  MinusCircleOutlined,
  QuestionCircleOutlined,
  RightOutlined,
} from '@ant-design/icons';
import { CopyButton } from './ChatWorkspace';
import { getEvidence, getReport, type EvidenceDetail, type ReportCandidate, type ReportRef, type RunReport } from '../api';

const stopReasonLabels: Record<string, string> = {
  model_concluded: '模型给出结论',
  rounds_exhausted: '调查轮次用尽',
  model_unavailable: '模型不可用',
  format_error: '回复格式错误',
};

// traceNodes 把模型的自由文本 trace（"A → B → C"）按箭头切成链路节点；
// 没有箭头的整段作为单节点。
function traceNodes(trace: string): string[] {
  return trace.split('→').map((part) => part.trim()).filter(Boolean);
}

// RefLink 是候选位置的引用链接：有 evidence_id 时点击经证据接口回查
// 原文（S29），否则展示为不可回查的纯文本。
function RefLink({ scanId, ref: item, onOpen }: { scanId: string; ref: ReportRef; onOpen: (detail: EvidenceDetail) => void }) {
  const { message } = AntApp.useApp();
  const [loading, setLoading] = useState(false);
  if (!item.evidence_id) {
    return (
      <code className="ms-ref-plain ms-mono">
        {item.path}:{item.start}-{item.end}
      </code>
    );
  }
  return (
    <Tooltip title="查看快照原文">
      <button
        type="button"
        className="ms-ref-link ms-mono"
        disabled={loading}
        onClick={async () => {
          setLoading(true);
          try {
            onOpen(await getEvidence(scanId, item.evidence_id!));
          } catch {
            message.error('证据回查失败');
          } finally {
            setLoading(false);
          }
        }}
      >
        {item.path}:{item.start}-{item.end} <RightOutlined />
      </button>
    </Tooltip>
  );
}

function CandidateCard({ scanId, item, onOpenRef }: { scanId: string; item: ReportCandidate; onOpenRef: (d: EvidenceDetail) => void }) {
  const primary = item.refs?.[0];
  return (
    <li className="ms-candidate">
      <div className="ms-candidate-head">
        <ExclamationCircleOutlined style={{ color: 'var(--ms-error-text)' }} />
        <strong>{item.title}</strong>
      </div>
      {primary && (
        <div className="ms-candidate-refs">
          {item.refs!.map((ref, i) => (
            <RefLink key={i} scanId={scanId} ref={ref} onOpen={onOpenRef} />
          ))}
        </div>
      )}
      {item.description && <p className="ms-candidate-text">{item.description}</p>}
      {item.poc && (
        <p className="ms-candidate-text">
          <span className="ms-field-key">PoC／验证</span>
          {item.poc}
        </p>
      )}
      <p className="ms-candidate-text">
        <span className="ms-field-key">验证状态</span>
        {item.verification || '未运行验证'}
      </p>
      {item.impact && (
        <p className="ms-candidate-text">
          <span className="ms-field-key">影响范围</span>
          {item.impact}
        </p>
      )}
      {item.trace && (
        <ol className="ms-trace">
          {traceNodes(item.trace).map((node, i) => (
            <li key={i} className="ms-trace-node ms-mono">
              {node}
            </li>
          ))}
        </ol>
      )}
    </li>
  );
}

// EvidencePanel 是引用点击后的源码详情（S29）：展示快照原文与行号。
export function EvidencePanel({ detail, onClose }: { detail: EvidenceDetail | null; onClose: () => void }) {
  return (
    <Drawer
      open={detail !== null}
      onClose={onClose}
      placement="right"
      width={560}
      headerStyle={{ display: 'none' }}
      bodyStyle={{ padding: 16 }}
      destroyOnClose
    >
      {detail && (
        <div className="ms-evidence">
          <div className="ms-code-bar">
            <span className="ms-mono">{detail.path}</span>
            <span className="ms-mono">
              {detail.start}-{detail.end} / {detail.total_lines} 行
            </span>
          </div>
          <pre className="ms-mono ms-evidence-code">{detail.lines.join('\n')}</pre>
          <p className="ms-chat-meta">
            摘要 <span className="ms-mono">{detail.sha256.slice(0, 16)}…</span>
            ；原文与取证登记一致，由证据接口回查。
          </p>
        </div>
      )}
    </Drawer>
  );
}

// ReportView 渲染一次运行的持久原始报告（S27）：候选、排除、未决、
// 覆盖、调用数与停止原因；提供 JSON 与 Markdown 下载（S30）。
export function ReportView({ scanId, runId, onOpenRef }: { scanId: string; runId: string; onOpenRef: (d: EvidenceDetail) => void }) {
  const [report, setReport] = useState<RunReport | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    getReport(scanId, runId)
      .then((data) => {
        if (!cancelled) setReport(data);
      })
      .catch((err: Error) => {
        if (!cancelled) setError(err.message);
      });
    return () => {
      cancelled = true;
    };
  }, [scanId, runId]);

  if (error) {
    return <Alert type="warning" showIcon message="报告暂不可读" description={error} />;
  }
  if (!report) {
    return <Skeleton active paragraph={{ rows: 4 }} />;
  }
  const rep = report.run.report;
  if (!rep) {
    return (
      <Empty
        description={report.run.status === 'running' ? '审查进行中，报告尚未保存' : '该运行没有已保存的报告'}
      />
    );
  }
  const calls = report.model_calls.length;
  const tokens = report.model_calls.reduce(
    (sum, call) => sum + (call.prompt_tokens ?? 0) + (call.completion_tokens ?? 0),
    0,
  );
  const downloadBase = `/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/report`;
  return (
    <div className="ms-report">
      <div className="ms-report-meta">
        <span className="ms-mono">{report.run.model}</span>
        <span className="ms-mono">{calls} 次调用 · {tokens} tok</span>
        <span className="ms-run-status">{stopReasonLabels[rep.stop_reason] ?? rep.stop_reason}</span>
        <a href={`${downloadBase}.json`} download>
          <Button type="text" size="small" icon={<DownloadOutlined />}>JSON</Button>
        </a>
        <a href={`${downloadBase}.md`} download>
          <Button type="text" size="small" icon={<FileTextOutlined />}>Markdown</Button>
        </a>
      </div>

      {rep.candidates.length > 0 ? (
        <ul className="ms-candidate-list">
          {rep.candidates.map((item, i) => (
            <CandidateCard key={i} scanId={scanId} item={item} onOpenRef={onOpenRef} />
          ))}
        </ul>
      ) : (
        <p className="ms-chat-meta">本次运行没有产出候选。</p>
      )}

      {rep.excluded.length > 0 && (
        <Collapse
          size="small"
          items={[{
            key: 'excluded',
            label: `已排除（${rep.excluded.length}）`,
            children: (
              <ul className="ms-excluded-list">
                {rep.excluded.map((item, i) => (
                  <li key={i}>
                    <MinusCircleOutlined style={{ color: 'var(--ms-success-text)' }} />
                    <strong>{item.title}</strong>
                    <span>{item.reason}</span>
                  </li>
                ))}
              </ul>
            ),
          }]}
        />
      )}

      {rep.open_items.length > 0 && (
        <ul className="ms-open-list">
          {rep.open_items.map((item, i) => (
            <li key={i}>
              <QuestionCircleOutlined style={{ color: 'var(--ms-warning-text)' }} />
              <span className="ms-field-key">{item.kind}</span>
              {item.detail}
            </li>
          ))}
        </ul>
      )}

      <div className="ms-coverage">
        <div className="ms-code-bar">
          <span className="ms-mono">coverage</span>
          <CopyButton
            text={(rep.coverage.files_read ?? []).join('\n')}
            label="复制已读文件"
          />
        </div>
        <pre className="ms-mono ms-coverage-body">
          {(rep.coverage.files_read ?? []).join('\n') || '（无已读文件记录）'}
          {rep.coverage.note ? `\n${rep.coverage.note}` : ''}
        </pre>
      </div>
      <p className="ms-chat-meta">
        <CheckCircleOutlined /> 候选引用均已通过读取校验；查看操作不产生新的模型调用。
      </p>
    </div>
  );
}
