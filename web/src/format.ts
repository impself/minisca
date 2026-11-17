export function formatTime(value: string | number): string {
  return new Date(value).toLocaleString('zh-CN', {
    year: 'numeric', month: '2-digit', day: '2-digit',
    hour: '2-digit', minute: '2-digit', second: '2-digit',
    hour12: false, timeZoneName: 'longOffset',
  });
}

// runStatusView 映射后端运行状态：store 只写入 running，终态只有
// completed/failed（中断恢复同样归档为 failed）。未知值原样展示、不上色。
export interface RunStatusView {
  label: string;
  color?: string;
}

export function runStatusView(status: string): RunStatusView {
  switch (status) {
    case 'running':
      return { label: '审查进行中', color: 'var(--ms-warning-text)' };
    case 'completed':
      return { label: '审查完成', color: 'var(--ms-success-text)' };
    case 'failed':
      return { label: '审查失败', color: 'var(--ms-error-text)' };
    default:
      return { label: status };
  }
}

// relativeTime 生成侧栏条目使用的短时间：1 小时内“N 分钟前”，
// 今天显示时刻，更早显示“月/日 时刻”。
export function relativeTime(value: string | number): string {
  const date = new Date(value);
  const diffMs = Date.now() - date.getTime();
  if (diffMs < 60_000) return '刚刚';
  if (diffMs < 3_600_000) return `${Math.floor(diffMs / 60_000)} 分钟前`;
  const time = date.toLocaleTimeString('zh-CN', {
    hour: '2-digit', minute: '2-digit', hour12: false,
  });
  const now = new Date();
  const sameYear = date.getFullYear() === now.getFullYear();
  const md = `${String(date.getMonth() + 1).padStart(2, '0')}/${String(date.getDate()).padStart(2, '0')}`;
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  if (date.getTime() >= today) return time;
  if (sameYear) return `${md} ${time}`;
  return `${date.getFullYear()}/${md} ${time}`;
}

// groupKeyOf 返回会话的时间分组：today / yesterday / week / earlier。
export type HistoryGroup = 'today' | 'yesterday' | 'week' | 'earlier';

export function groupKeyOf(value: string | number): HistoryGroup {
  const date = new Date(value);
  const now = new Date();
  const startOf = (d: Date, offsetDays: number) =>
    new Date(d.getFullYear(), d.getMonth(), d.getDate() - offsetDays).getTime();
  if (date.getTime() >= startOf(now, 0)) return 'today';
  if (date.getTime() >= startOf(now, 1)) return 'yesterday';
  if (date.getTime() >= startOf(now, 7)) return 'week';
  return 'earlier';
}

export const groupLabels: Record<HistoryGroup, string> = {
  today: '今天',
  yesterday: '昨天',
  week: '近 7 天',
  earlier: '更早',
};

// stopReasonLabels 报告停止原因的中文标签（清单顶栏与图谱视图共用）。
export const stopReasonLabels: Record<string, string> = {
  model_concluded: '模型给出结论',
  rounds_exhausted: '调查轮次用尽',
  model_unavailable: '模型不可用',
  format_error: '回复格式错误',
};

// traceNodes 把模型的自由文本 trace（"A → B → C"）按箭头切成链路步骤；
// 没有箭头的整段作为单步骤。步骤是文字描述，不映射为代码位置。
export function traceNodes(trace: string): string[] {
  return trace.split('→').map((part) => part.trim()).filter(Boolean);
}
