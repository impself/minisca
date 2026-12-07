export const roundStatusLabels: Record<string, string> = {
  ok: '进行中',
  denied: '已中止',
  format_error: '输出异常',
  concluded: '已完成',
  rounds_exhausted: '已达轮次上限',
};

export const roundRoleLabels: Record<string, string> = {
  planner: '规划',
  worker: '调查',
  verifier: '独立复核',
};

export const roundErrorLabels: Record<string, string> = {
  send_failed: '网络发送异常，本次调用结果未知',
  budget_exhausted: '已达到本次运行的调用或 Token 预算上限',
  user_paused: '已请求暂停，本次模型请求未发送',
  model_unavailable: '模型服务暂不可用',
  no_grant: '当前模式未授权调用模型',
};

export interface RoundAction {
  tool: string;
  path?: string;
  start?: number;
  end?: number;
  query?: string;
  prefix?: string;
  symbol?: string;
}

export function formatRoundAction(act: RoundAction): string {
  if (act.tool === 'symbols') {
    return act.symbol ? `查符号 ${act.symbol}` : (act.path ? `查符号 ${act.path}` : '结构导航');
  }
  if (act.tool === 'semgrep') {
    return act.path ? `Semgrep 扫描 ${act.path}` : 'Semgrep 扫描';
  }
  if (act.tool === 'tree') {
    return act.prefix ? `浏览目录 ${act.prefix}` : '浏览目录';
  }
  if (act.tool === 'search') {
    return act.query ? `搜索 "${act.query}"` : '搜索源码';
  }
  if (act.path) {
    return `${act.tool} ${act.path}`;
  }
  return act.tool;
}

export function parseRoundActions(payload: Record<string, unknown>): RoundAction[] {
  if (!Array.isArray(payload.actions)) return [];
  const actions: RoundAction[] = [];
  for (const item of payload.actions) {
    if (typeof item !== 'object' || item === null) continue;
    const act = item as Record<string, unknown>;
    if (typeof act.tool !== 'string') continue;
    actions.push({
      tool: act.tool,
      path: typeof act.path === 'string' ? act.path : undefined,
      start: typeof act.start === 'number' ? act.start : undefined,
      end: typeof act.end === 'number' ? act.end : undefined,
      query: typeof act.query === 'string' ? act.query : (typeof act.needle === 'string' ? act.needle : undefined),
      prefix: typeof act.prefix === 'string' ? act.prefix : undefined,
      symbol: typeof act.symbol === 'string' ? act.symbol : undefined,
    });
  }
  return actions;
}
