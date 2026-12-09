import { useState } from 'react';
import { App as AntApp, Tooltip } from 'antd';
import { RightOutlined } from '@ant-design/icons';
import { ApiError, getEvidence, type ReportRef } from '../../api';
import type { CodeInspectionTarget } from './types';

// RefLink 是候选与排除项位置的引用链接：有 evidence_id 时点击经证据接口
// 回查原文；无 evidence_id 时仍支持通过只读快照浏览查看对应文件位置。
export function RefLink({
  scanId,
  runId,
  ref: item,
  active = false,
  onInspectTarget,
}: {
  scanId: string;
  runId: string;
  ref: ReportRef;
  active?: boolean;
  onInspectTarget: (target: CodeInspectionTarget) => void;
}) {
  const { message } = AntApp.useApp();
  const [loading, setLoading] = useState(false);

  if (!item.evidence_id) {
    return (
      <Tooltip title="没有关联证据，点击查看代码包里的这个位置">
        <button
          type="button"
          className={`ms-ref-link ms-ref-link--unverified ms-mono${active ? ' ms-ref-link--active' : ''}`}
          onClick={() => onInspectTarget({ path: item.path, start: item.start, end: item.end, reference: item })}
        >
          {item.path}:{item.start}-{item.end} <RightOutlined />
        </button>
      </Tooltip>
    );
  }

  return (
    <Tooltip title="点击查看这段源码">
      <button
        type="button"
        className={`ms-ref-link ms-mono${active ? ' ms-ref-link--active' : ''}`}
        disabled={loading}
        onClick={async () => {
          setLoading(true);
          try {
            const detail = await getEvidence(scanId, runId, item.evidence_id!);
            onInspectTarget({
              path: detail.path,
              start: item.start,
              end: item.end,
              evidenceId: item.evidence_id,
              evidenceDetail: detail,
              reference: item,
            });
          } catch (err) {
            // 历史报告可能没有本次运行的取证关联（取证关联机制之前完成，
            // 且检查点无读取记录可证明）：降级为打开只读快照对应位置。
            if (err instanceof ApiError && err.status === 404) {
              message.warning('没有找到这次审查的读取记录，已打开代码包对应位置');
              onInspectTarget({ path: item.path, start: item.start, end: item.end, reference: item });
              return;
            }
            message.error(err instanceof ApiError ? `打开源码失败：${err.message}` : '打开源码失败，请重试');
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
