import type { ReactNode } from 'react';
import { Button, Tooltip } from 'antd';
import { FullscreenExitOutlined, FullscreenOutlined } from '@ant-design/icons';
import { CopyButton } from '../CopyButton';

// 报告画布顶部信息条：目标与运行编号在无报告与有报告两个分支逐字相同；
// 左侧附加徽标与右侧状态区由调用方传入，全屏按钮两分支共用。
export function ReportTopbar({ goal, runId, main, status, maximized, onToggleMaximize }: {
  goal: string;
  runId: string;
  main?: ReactNode;
  status: ReactNode;
  maximized?: boolean;
  onToggleMaximize?: () => void;
}) {
  return (
    <div className="ms-report-topbar">
      <div className="ms-report-topbar-main">
        <span className="ms-report-goal" title={goal || undefined}>{goal || '全面安全审查'}</span>
        <span className="ms-report-id ms-mono" title={`运行编号 ${runId}`}>
          #{runId.slice(0, 8)}<CopyButton text={runId} label="复制运行编号" />
        </span>
        {main}
      </div>
      <div className="ms-report-topbar-status">
        {status}
        {onToggleMaximize && (
          <Tooltip title={maximized ? '恢复双栏' : '全屏查看'}>
            <Button
              type="text"
              size="small"
              icon={maximized ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
              onClick={onToggleMaximize}
              aria-label={maximized ? '恢复双栏' : '全屏查看'}
            />
          </Tooltip>
        )}
      </div>
    </div>
  );
}
