import { useState } from 'react';
import { Alert, Button } from 'antd';
import { PauseCircleOutlined } from '@ant-design/icons';
import { ApiError, controlScanFlow, cancelRun, pauseRun, resumeRun, stopPausedRun, type ScanRun } from '../api';

// isScanFlowRun 判断运行是否为 ScanFlow 运行：有工作项即按代次控制。
export function isScanFlowRun(run: ScanRun): boolean {
  return run.work_items.length > 0;
}

export type RunControlAction = 'pause' | 'resume' | 'stop' | 'cancel';

// controlRun 按运行形态分发控制请求：ScanFlow 运行经控制接口按当前代次
// 操作，本地运行分别调用暂停、恢复、结束与取消接口。
export async function controlRun(run: ScanRun, action: RunControlAction, scanId: string): Promise<void> {
  if (action === 'stop') {
    await stopPausedRun(scanId, run.id);
    return;
  }
  if (isScanFlowRun(run)) {
    await controlScanFlow(scanId, { run_id: run.id, generation: run.generation, action });
    return;
  }
  if (action === 'pause') await pauseRun(scanId, run.id);
  else if (action === 'resume') await resumeRun(scanId, run.id);
  else await cancelRun(scanId, run.id);
}

// PauseRunBanner 是暂停运行的确认条：ScanFlow 运行经控制接口按代次恢复或取消，
// 本地运行按预算或检查点继续或结束。
export function PauseRunBanner({
  scanId,
  run,
  onUpdated,
}: {
  scanId: string;
  run: ScanRun;
  onUpdated: () => void;
}) {
  const isScanFlow = isScanFlowRun(run);
  const [busy, setBusy] = useState<'continue' | 'stop' | 'cancel' | null>(null);
  const [err, setErr] = useState<string | null>(null);

  const handleScanFlowAction = async (action: 'resume' | 'cancel') => {
    setErr(null);
    setBusy(action === 'resume' ? 'continue' : 'cancel');
    try {
      await controlRun(run, action, scanId);
      onUpdated();
    } catch (error) {
      setErr(error instanceof ApiError ? error.message : '操作失败，请刷新后重试');
      onUpdated();
    } finally {
      setBusy(null);
    }
  };

  if (isScanFlow) {
    const doneCount = run.work_items.filter((item) => item.status === 'succeeded').length;
    return (
      <div className="ms-pause-banner" role="region" aria-label="任务暂停控制">
        <div className="ms-pause-banner-head">
          <span className="ms-pause-banner-title">
            <PauseCircleOutlined />
            已暂停（第 {run.generation} 代），已提交的工作项结果已保留
          </span>
          <span className="ms-pause-banner-meta ms-mono">
            已完成 {doneCount}/{run.work_items.length} 项
            {(run.used_calls ?? 0) > 0 ? ` · 调用 ${run.used_calls} 次` : ''}
          </span>
        </div>
        <div className="ms-pause-banner-controls">
          <div className="ms-pause-banner-actions">
            <Button
              type="primary"
              size="small"
              loading={busy === 'continue'}
              disabled={busy !== null && busy !== 'continue'}
              onClick={() => void handleScanFlowAction('resume')}
            >
              继续执行（第 {run.generation + 1} 代）
            </Button>
            <Button
              size="small"
              danger
              loading={busy === 'cancel'}
              disabled={busy !== null && busy !== 'cancel'}
              onClick={() => void handleScanFlowAction('cancel')}
            >
              取消运行
            </Button>
          </div>
        </div>
        {err && <Alert type="error" showIcon message={err} />}
      </div>
    );
  }

  const handleResume = async () => {
    setErr(null);
    setBusy('continue');
    try {
      await controlRun(run, 'resume', scanId);
      onUpdated();
    } catch (error) {
      setErr(error instanceof ApiError ? error.message : '恢复审查失败，请重试');
    } finally {
      setBusy(null);
    }
  };

  const handleStop = async () => {
    setErr(null);
    setBusy('stop');
    try {
      await controlRun(run, 'stop', scanId);
      onUpdated();
    } catch (error) {
      setErr(error instanceof ApiError ? error.message : '结束审查失败，请重试');
    } finally {
      setBusy(null);
    }
  };

  return (
    <div className="ms-pause-banner" role="region" aria-label="审查暂停确认">
      <div className="ms-pause-banner-head">
        <span className="ms-pause-banner-title">
          <PauseCircleOutlined />
          已暂停，审查进度已保存到检查点
        </span>
        <span className="ms-pause-banner-meta ms-mono">
          已调用 {run.used_calls ?? 0} 次 · {(run.used_tokens ?? 0).toLocaleString()} Token
        </span>
      </div>
      <div className="ms-pause-banner-controls">
        <div className="ms-pause-banner-actions">
          <Button
            type="primary"
            size="small"
            loading={busy === 'continue'}
            disabled={busy !== null && busy !== 'continue'}
            onClick={() => void handleResume()}
          >
            从断点继续审查
          </Button>
          <Button
            size="small"
            danger
            loading={busy === 'stop'}
            disabled={busy !== null && busy !== 'stop'}
            onClick={() => void handleStop()}
          >
            就此结束
          </Button>
        </div>
      </div>
      {err && <Alert type="error" showIcon message={err} />}
    </div>
  );
}
