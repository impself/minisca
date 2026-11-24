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
  colorTextLightSolid: '#FFFFFF',
  fontFamily,
  fontFamilyCode: codeFont,
  fontSize: 14,
  lineHeight: 1.5,
  borderRadius: 8,
  controlHeight: 36,
};

export const layoutTokens = {
  railWidth: 56,
  expandedRailWidth: 240,
  sidebarWidth: 304,
  headerHeight: 56,
  contentPadding: 24,
};

const layoutVars = {
  '--ms-rail-width': `${layoutTokens.railWidth}px`,
  '--ms-expanded-rail-width': `${layoutTokens.expandedRailWidth}px`,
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
    // 实心操作底用 accent-solid（白字 5.5:1 达 AA）；#7B61FF 仅作图形强调（--ms-accent）。
    colorPrimary: '#684CE9',
    colorPrimaryHover: '#5A3FD8',
    colorLink: '#684CE9',
    colorBgLayout: '#FAFAFB',
    colorBgContainer: '#FFFFFF',
    colorBgElevated: '#FFFFFF',
    colorFillAlter: '#F5F6F7',
    colorText: '#252529',
    colorTextSecondary: '#62626C',
    colorTextTertiary: '#6E6E78',
    colorBorderSecondary: '#F1F0F4',
    colorBorder: '#DCDBE3',
  },
  cssVar: true,
};

export const darkTheme: ThemeConfig = {
  algorithm: theme.darkAlgorithm,
  token: {
    ...baseTokens,
    colorPrimary: '#6E56F5',
    colorPrimaryHover: '#5E48E0',
    colorLink: '#B2A0FF',
    colorBgLayout: '#111114',
    colorBgContainer: '#141417',
    colorBgElevated: '#1C1C21',
    colorFillAlter: '#1C1C21',
    colorText: '#EDEDF0',
    colorTextSecondary: '#B1B1BA',
    colorTextTertiary: '#8E8E96',
    colorBorderSecondary: '#1F1F24',
    colorBorder: '#393940',
  },
  cssVar: true,
};

const appVars = {
  light: {
    '--ms-app-bg': '#FAFAFB',
    '--ms-rail-bg': '#F6F6F6',
    '--ms-sidebar-bg': '#FFFFFF',
    '--ms-surface': '#FFFFFF',
    '--ms-surface-muted': '#F5F6F7',
    '--ms-composer-bg': '#FFFFFF',
    '--ms-border': '#EAE9EE',
    '--ms-border-strong': '#DCDBE3',
    '--ms-hover-bg': '#F5F5F6',
    '--ms-active-bg': '#F1F1F1',
    '--ms-active-text': '#684CE9',
    '--ms-dot-grid': 'rgba(98, 98, 108, 0.14)',
    '--ms-graph-edge': '#94A3B8',
    '--ms-graph-dim': '0.28',
    '--ms-selection-bg': '#E9E5FF',
    '--ms-user-bubble-bg': '#F0EDFF',
    '--ms-user-bubble-text': '#252529',
    '--ms-code-bar-bg': '#27272A',
    '--ms-code-body-bg': '#18181B',
    '--ms-code-text': '#E4E4E7',
    '--ms-code-bar-text': '#A1A1AA',
    '--ms-code-selection-bg': '#433878',
    '--ms-focus-ring': '#7B61FF',
    '--ms-accent': '#7B61FF',
    '--ms-accent-hover': '#684CE9',
    '--ms-accent-solid': '#684CE9',
    '--ms-accent-solid-hover': '#5A3FD8',
    '--ms-accent-tint': '#F0EDFF',
    '--ms-on-tint': '#5A3FD8',
    '--ms-brand': '#7B61FF',
    '--ms-ring-soft': 'rgba(123, 97, 255, 0.18)',
    '--ms-shadow-sm': '0 1px 2px rgba(37, 37, 41, 0.04)',
    '--ms-panel-shadow': '0 8px 24px rgba(37, 37, 41, 0.08)',
    '--ms-success-text': '#15803D',
    '--ms-warning-text': '#A16207',
    '--ms-error-text': '#DC2626',
  },
  dark: {
    '--ms-app-bg': '#111114',
    '--ms-rail-bg': '#0A0A0B',
    '--ms-sidebar-bg': '#141417',
    '--ms-surface': '#141417',
    '--ms-surface-muted': '#1C1C21',
    '--ms-composer-bg': '#141417',
    '--ms-border': '#26262B',
    '--ms-border-strong': '#393940',
    '--ms-hover-bg': '#202025',
    '--ms-active-bg': '#26262C',
    '--ms-active-text': '#B2A0FF',
    '--ms-dot-grid': 'rgba(161, 161, 170, 0.10)',
    '--ms-graph-edge': '#52525B',
    '--ms-graph-dim': '0.28',
    '--ms-selection-bg': '#2E2A4D',
    '--ms-user-bubble-bg': 'rgba(160, 138, 255, 0.14)',
    '--ms-user-bubble-text': '#EDEDF0',
    '--ms-code-bar-bg': '#27272A',
    '--ms-code-body-bg': '#09090B',
    '--ms-code-text': '#E4E4E7',
    '--ms-code-bar-text': '#A1A1AA',
    '--ms-code-selection-bg': '#433878',
    '--ms-focus-ring': '#A08AFF',
    '--ms-accent': '#A08AFF',
    '--ms-accent-hover': '#B2A0FF',
    '--ms-accent-solid': '#6E56F5',
    '--ms-accent-solid-hover': '#5E48E0',
    '--ms-accent-tint': 'rgba(160, 138, 255, 0.14)',
    '--ms-on-tint': '#C9BCFF',
    '--ms-brand': '#A08AFF',
    '--ms-ring-soft': 'rgba(160, 138, 255, 0.22)',
    '--ms-shadow-sm': '0 1px 2px rgba(0, 0, 0, 0.22)',
    '--ms-panel-shadow': '0 8px 24px rgba(0, 0, 0, 0.34)',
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
