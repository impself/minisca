export function formatTime(value: string | number): string {
  return new Date(value).toLocaleString('zh-CN', {
    year: 'numeric', month: '2-digit', day: '2-digit',
    hour: '2-digit', minute: '2-digit', second: '2-digit',
    hour12: false, timeZoneName: 'longOffset',
  });
}

export function formatClock(date: Date): string {
  return date.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false });
}

// relativeTime 生成侧栏条目使用的短时间：1 小时内“N 分钟前”，
// 今天显示时刻，更早显示“月/日 时刻”。
export function relativeTime(value: string | number): string {
  const date = new Date(value);
  const diffMs = Date.now() - date.getTime();
  if (diffMs < 60_000) return '刚刚';
  if (diffMs < 3_600_000) return `${Math.floor(diffMs / 60_000)} 分钟前`;
  const time = formatClock(date);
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

// shortTime 生成用于列表与状态条的简洁时间文本，去掉冗长时区后缀。
export function shortTime(value: string | number): string {
  const date = new Date(value);
  return date.toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  });
}

// formatInt 按中文环境输出千分位整数文本。
export function formatInt(n: number): string {
  return n.toLocaleString('zh-CN');
}

// formatRanges 把已读行区间列表格式化为「s-e、s-e」串。
export function formatRanges(ranges: [number, number][]): string {
  return ranges.map(([s, e]) => `${s}-${e}`).join('、');
}

// clipText 按字符（而非 UTF-16 码元）截断文本，超出部分以省略号结尾。
export function clipText(text: string, max: number): string {
  const chars = [...text];
  return chars.length > max ? `${chars.slice(0, max - 1).join('')}…` : text;
}

// formatDurationMs 把毫秒耗时格式化为简明文本，调用方只在起止时间完整时传入。
export function formatDurationMs(ms: number): string {
  if (ms < 1000) return `${ms} ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(ms < 10_000 ? 2 : 1)} s`;
  const totalSec = Math.round(ms / 1000);
  const mins = Math.floor(totalSec / 60);
  const secs = totalSec % 60;
  return secs > 0 ? `${mins}m ${secs}s` : `${mins}m`;
}

// traceNodes 把模型的自由文本 trace（"A → B → C"）按箭头切成链路步骤；
// 没有箭头的整段作为单步骤。步骤是文字描述，不映射为代码位置。
export function traceNodes(trace: string): string[] {
  return trace.split('→').map((part) => part.trim()).filter(Boolean);
}
