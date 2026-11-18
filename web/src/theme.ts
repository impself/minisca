import type { ThemeConfig } from 'antd';
import { theme } from 'antd';

export type ThemeMode = 'light' | 'dark';
export type ChatFontSize = 'small' | 'medium' | 'large';
export type ChatWidth = 'standard' | 'wide';

export interface DisplayPreferences {
  fontSize: ChatFontSize;
  chatWidth: ChatWidth;
}

const fontFamily =
  'Inter, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif';
const codeFont = '"JetBrains Mono", "SFMono-Regular", Consolas, "Liberation Mono", Menlo, monospace';

const baseTokens = {
  colorPrimary: '#2563EB',
  colorTextLightSolid: '#FFFFFF',
  fontFamily,
  fontFamilyCode: codeFont,
  fontSize: 14,
  lineHeight: 1.5,
  borderRadius: 8,
  controlHeight: 36,
};

export const layoutTokens = {
  railWidth: 64,
  sidebarWidth: 272,
  headerHeight: 54,
  contentPadding: 24,
};

const layoutVars = {
  '--ms-rail-width': `${layoutTokens.railWidth}px`,
  '--ms-sidebar-width': `${layoutTokens.sidebarWidth}px`,
  '--ms-header-height': `${layoutTokens.headerHeight}px`,
  '--ms-content-padding': `${layoutTokens.contentPadding}px`,
  '--ms-code-font': codeFont,
};

const fontSizes: Record<ChatFontSize, number> = { small: 14, medium: 15, large: 16 };
// 标准 768px（Tailwind max-w-3xl）、宽屏 896px（max-w-4xl）。
const chatWidths: Record<ChatWidth, number> = { standard: 768, wide: 896 };

export const lightTheme: ThemeConfig = {
  algorithm: theme.defaultAlgorithm,
  token: {
    ...baseTokens,
    colorLink: '#1D4ED8',
    colorBgLayout: '#FFFFFF',
    colorBgContainer: '#FFFFFF',
    colorBgElevated: '#FFFFFF',
    colorFillAlter: '#F1F5F9',
    colorText: '#0F172A',
    colorTextSecondary: '#475569',
    colorTextTertiary: '#64748B',
    colorBorderSecondary: '#E2E8F0',
    colorBorder: '#CBD5E1',
  },
  cssVar: true,
};

export const darkTheme: ThemeConfig = {
  algorithm: theme.darkAlgorithm,
  token: {
    ...baseTokens,
    colorLink: '#93C5FD',
    colorBgLayout: '#18181B',
    colorBgContainer: '#18181B',
    colorBgElevated: '#27272A',
    colorFillAlter: '#27272A',
    colorText: '#F4F4F5',
    colorTextSecondary: '#A1A1AA',
    colorTextTertiary: '#8B8B94',
    colorBorderSecondary: '#27272A',
    colorBorder: '#3F3F46',
  },
  cssVar: true,
};

const appVars = {
  light: {
    '--ms-app-bg': '#FFFFFF',
    '--ms-rail-bg': '#FFFFFF',
    '--ms-sidebar-bg': '#F8FAFC',
    '--ms-surface': '#FFFFFF',
    '--ms-surface-muted': '#F1F5F9',
    '--ms-composer-bg': '#FFFFFF',
    '--ms-border': '#E2E8F0',
    '--ms-border-strong': '#CBD5E1',
    '--ms-hover-bg': '#F1F5F9',
    '--ms-active-bg': '#EFF6FF',
    '--ms-active-text': '#2563EB',
    '--ms-dot-grid': 'rgba(100, 116, 139, 0.14)',
    '--ms-graph-edge': '#94A3B8',
    '--ms-graph-dim': '0.28',
    '--ms-selection-bg': '#E2EAF8',
    '--ms-user-message-bg': '#F1F5F9',
    '--ms-user-bubble-bg': '#111827',
    '--ms-user-bubble-text': '#F4F4F5',
    '--ms-code-bar-bg': '#27272A',
    '--ms-code-body-bg': '#18181B',
    '--ms-code-text': '#E4E4E7',
    '--ms-code-bar-text': '#A1A1AA',
    '--ms-focus-ring': '#2563EB',
    '--ms-accent': '#2563EB',
    '--ms-brand': '#2563EB',
    '--ms-ring-soft': 'rgba(37, 99, 235, 0.2)',
    '--ms-shadow-sm': '0 1px 2px rgba(15, 23, 42, 0.06)',
    '--ms-panel-shadow': '0 8px 24px rgba(15, 23, 42, 0.12)',
    '--ms-success-text': '#15803D',
    '--ms-warning-text': '#A16207',
    '--ms-error-text': '#DC2626',
  },
  dark: {
    '--ms-app-bg': '#18181B',
    '--ms-rail-bg': '#09090B',
    '--ms-sidebar-bg': '#121214',
    '--ms-surface': '#1B1B1F',
    '--ms-surface-muted': '#27272A',
    '--ms-composer-bg': '#1F1F23',
    '--ms-border': '#27272A',
    '--ms-border-strong': '#3F3F46',
    '--ms-hover-bg': '#27272A',
    '--ms-active-bg': '#27272A',
    '--ms-active-text': '#FFFFFF',
    '--ms-dot-grid': 'rgba(161, 161, 170, 0.10)',
    '--ms-graph-edge': '#52525B',
    '--ms-graph-dim': '0.28',
    '--ms-selection-bg': '#1E3A5F',
    '--ms-user-message-bg': 'rgba(39, 39, 42, 0.8)',
    '--ms-user-bubble-bg': '#E4E4E7',
    '--ms-user-bubble-text': '#18181B',
    '--ms-code-bar-bg': '#27272A',
    '--ms-code-body-bg': '#09090B',
    '--ms-code-text': '#E4E4E7',
    '--ms-code-bar-text': '#A1A1AA',
    '--ms-focus-ring': '#60A5FA',
    '--ms-accent': '#60A5FA',
    '--ms-brand': '#2563EB',
    '--ms-ring-soft': 'rgba(59, 130, 246, 0.25)',
    '--ms-shadow-sm': '0 1px 2px rgba(0, 0, 0, 0.3)',
    '--ms-panel-shadow': '0 8px 24px rgba(0, 0, 0, 0.28)',
    '--ms-success-text': '#86EFAC',
    '--ms-warning-text': '#FCD34D',
    '--ms-error-text': '#FCA5A5',
  },
} as const;

export function applyAppVars(mode: ThemeMode, preferences: DisplayPreferences) {
  const values = {
    ...layoutVars,
    ...appVars[mode],
    '--ms-content-width': `${chatWidths[preferences.chatWidth]}px`,
    '--ms-chat-font-size': `${fontSizes[preferences.fontSize]}px`,
  };
  for (const [key, value] of Object.entries(values)) {
    document.documentElement.style.setProperty(key, value);
  }
}
