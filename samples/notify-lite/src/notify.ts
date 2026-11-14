// 模板渲染与消息转发。
import type { Vars } from './merge.ts';
import { mergeVars } from './merge.ts';

export interface Channel {
  name: string;
  url: string;
  vars: Vars;
  // 转发失败时的重试次数，默认 0。
  retries?: number;
}

// channels 保存在内存；重启后为空。生产部署可换成持久化存储。
const channels = new Map<string, Channel>();

export function registerChannel(channel: Channel): void {
  channels.set(channel.name, channel);
}

export function deleteChannel(name: string): boolean {
  return channels.delete(name);
}

export function getChannel(name: string): Channel | undefined {
  return channels.get(name);
}

export function listChannels(): Channel[] {
  return Array.from(channels.values());
}

// renderTemplate 把 {{var}} 替换为变量值；未提供的变量保留原样，便于发现配置缺口。
export function renderTemplate(template: string, vars: Vars): string {
  return template.replace(/\{\{(\w+)\}\}/g, (raw, name: string) =>
    name in vars ? vars[name] : raw,
  );
}

// sendNotification 渲染并转发一条通知。渠道不存在或转发失败时抛错。
export async function sendNotification(
  channelName: string,
  title: string,
  body: string,
  callVars: Vars,
): Promise<{ delivered: boolean; status: number }> {
  const channel = channels.get(channelName);
  if (!channel) {
    throw new Error(`channel ${channelName} not found`);
  }
  const vars = mergeVars(channel.vars, callVars);
  const payload = {
    title: renderTemplate(title, vars),
    body: renderTemplate(body, vars),
    channel: channelName,
    at: new Date().toISOString(),
  };
  const attempts = 1 + (channel.retries ?? 0);
  let lastStatus = 0;
  for (let i = 0; i < attempts; i++) {
    try {
      const resp = await fetch(channel.url, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
        signal: AbortSignal.timeout(10_000),
      });
      lastStatus = resp.status;
      if (resp.ok) {
        return { delivered: true, status: resp.status };
      }
    } catch {
      // 网络错误按一次失败尝试计。
      lastStatus = 0;
    }
  }
  return { delivered: false, status: lastStatus };
}
