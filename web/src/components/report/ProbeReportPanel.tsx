import { useState } from 'react';
import { App as AntApp, Button } from 'antd';
import { ApiError, getEvidence, type ProbeReportBody } from '../../api';
import type { CodeInspectionTarget } from './types';

const probeStatusLabels: Record<string, string> = {
  source_read: '源码核对一致',
  source_changed: '源码摘要不一致',
};

const probeDecisionLabels: Record<string, string> = {
  needs_review: '需进一步复核',
  no_issue_in_range: '区间内未见问题',
  insufficient: '上下文不足',
};

export function ProbeReportPanel({
  probe,
  scanId,
  runId,
  onInspect,
}: {
  probe: ProbeReportBody;
  scanId: string;
  runId: string;
  onInspect: (target: CodeInspectionTarget) => void;
}) {
  const { message } = AntApp.useApp();
  const [loadingId, setLoadingId] = useState<string | null>(null);

  const openEvidence = async (evidenceId: string) => {
    setLoadingId(evidenceId);
    try {
      const detail = await getEvidence(scanId, runId, evidenceId);
      onInspect({
        path: detail.path,
        start: detail.start,
        end: detail.end,
        evidenceId,
        evidenceDetail: detail,
        reference: {
          path: detail.path,
          start: detail.start,
          end: detail.end,
          evidence_id: evidenceId,
        },
      });
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : '证据读取失败');
    } finally {
      setLoadingId(null);
    }
  };

  return (
    <div className="ms-detail-panel">
      <p className="ms-chat-meta">
        {probe.kind === 'source-review' ? '指定区间独立复核' : '无模型源码读取诊断'}
        {' · '}共 {probe.checks.length} 项
      </p>
      <table className="ms-detail-table">
        <thead>
          <tr><th>工作项</th><th>文件</th><th>核对状态</th><th>复核结论</th><th>证据</th></tr>
        </thead>
        <tbody>
          {probe.checks.map((item) => {
            const rev = item.verification_review;
            const assess = rev.model_assessment;
            const assessText = assess
              ? assess.reason === 'prior_result_unavailable'
                ? '原模型回复不可用'
                : `${probeDecisionLabels[assess.decision] ?? assess.decision}${assess.line > 0 ? ` · 第 ${assess.line} 行` : ''}`
              : '—';
            return (
              <tr key={`${rev.work_id}:${item.path}`}>
                <td className="ms-mono">{rev.work_id || '—'}</td>
                <td className="ms-mono ms-detail-ellipsis" title={item.path}>{item.path}</td>
                <td>{probeStatusLabels[rev.status] ?? rev.status}</td>
                <td>{assessText}</td>
                <td>
                  {rev.evidence_id ? (
                    <Button
                      type="link"
                      size="small"
                      loading={loadingId === rev.evidence_id}
                      onClick={() => void openEvidence(rev.evidence_id)}
                    >
                      查看证据
                    </Button>
                  ) : '—'}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
