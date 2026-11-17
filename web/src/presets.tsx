import { useSyncExternalStore, type ReactNode } from 'react';
import {
  AuditOutlined,
  BugOutlined,
  KeyOutlined,
  LockOutlined,
  StarOutlined,
} from '@ant-design/icons';

// 审查预设：仅为用户可见的默认需求文本，选择即填入主输入框；
// 预置四项，支持新建、编辑与删除（浏览器本地保存）。预设不改变读取
// 权限与调查行为，也不与服务端状态耦合。

export type PresetIconKey = 'audit' | 'auth' | 'inject' | 'secret' | 'custom';

export interface ReviewPreset {
  iconKey: PresetIconKey;
  title: string;
  description: string;
  prompt: string;
}

const STORAGE_KEY = 'minisca.presets.v1';

const iconMap: Record<PresetIconKey, ReactNode> = {
  audit: <AuditOutlined />,
  auth: <KeyOutlined />,
  inject: <BugOutlined />,
  secret: <LockOutlined />,
  custom: <StarOutlined />,
};

export function presetIcon(key: PresetIconKey): ReactNode {
  return iconMap[key] ?? iconMap.custom;
}

export const defaultPresets: ReviewPreset[] = [
  {
    iconKey: 'audit',
    title: '全面审计',
    description: '全量通读源码，覆盖鉴权、注入、敏感信息与错误处理',
    prompt: '请进行全面审计：通读全部源码，逐项核对鉴权与访问控制、输入校验与注入、敏感信息处理、错误处理与日志，输出候选、已有保护与未决项。',
  },
  {
    iconKey: 'auth',
    title: '鉴权专项',
    description: '登录流程、令牌校验、权限绕过与会话失效',
    prompt: '请重点核对鉴权与会话管理：登录流程、令牌校验、权限绕过风险以及会话失效路径，并给出对应文件与代码位置。',
  },
  {
    iconKey: 'inject',
    title: '注入排查',
    description: '参数校验、SQL / 命令注入与输出编码',
    prompt: '请排查输入校验与注入风险：外部参数校验、SQL 与命令注入、路径穿越以及输出编码，并标注可复现的代码位置。',
  },
  {
    iconKey: 'secret',
    title: '敏感信息',
    description: '硬编码密钥、日志泄露与敏感数据保存',
    prompt: '请审阅敏感信息处理：硬编码密钥与凭据、日志中的敏感字段、敏感数据保存与传输保护，逐条列出证据。',
  },
];

function parsePreset(value: unknown): ReviewPreset | null {
  if (typeof value !== 'object' || value === null) return null;
  const item = value as Record<string, unknown>;
  if (typeof item.title !== 'string' || item.title === ''
    || typeof item.prompt !== 'string' || item.prompt === ''
    || (item.description !== undefined && typeof item.description !== 'string')
    || typeof item.iconKey !== 'string' || !Object.hasOwn(iconMap, item.iconKey)) return null;
  return {
    iconKey: item.iconKey as PresetIconKey,
    title: item.title,
    description: item.description ?? '',
    prompt: item.prompt,
  };
}

function readPresets(): ReviewPreset[] {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) return defaultPresets;
    const parsed = JSON.parse(raw);
    if (Array.isArray(parsed)) {
      const presets = parsed.map(parsePreset);
      if (presets.every((item) => item !== null)) return presets;
    }
    return defaultPresets;
  } catch {
    return defaultPresets;
  }
}

let cache: ReviewPreset[] | null = null;
const listeners = new Set<() => void>();

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

function snapshot(): ReviewPreset[] {
  if (cache === null) cache = readPresets();
  return cache;
}

export function usePresets(): ReviewPreset[] {
  return useSyncExternalStore(subscribe, snapshot);
}

export function updatePresets(next: ReviewPreset[]): void {
  cache = next;
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(next));
  } catch {
    // 保存失败只影响持久化，当前会话仍使用内存值。
  }
  listeners.forEach((notify) => notify());
}

export function resetPresets(): void {
  updatePresets(defaultPresets);
}
