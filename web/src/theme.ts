import type { ThemeConfig } from 'antd';
import { theme } from 'antd';

export type ThemeMode = 'light' | 'dark';
export type ChatFontSize = 'small' | 'medium' | 'large';
export type ChatWidth = 'standard' | 'wide';

export interface DisplayPreferences {
  fontSize: ChatFontSize;
  chatWidth: ChatWidth;
}

const baseTokens = {
  colorPrimary: '#4F46E5',
  colorLink: '#4338CA',
  colorTextLightSolid: '#FFFFFF',
  fontFamily:
    '-apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif',
  fontSize: 14,
  lineHeight: 1.6,
  borderRadius: 10,
  controlHeight: 36,
};

export const layoutTokens = {
  railWidth: 52,
  sidebarWidth: 258,
  headerHeight: 58,
  composerWidth: 750,
  contentPadding: 28,
  iconSize: 36,
};

const layoutVars = {
  '--ms-rail-width': `${layoutTokens.railWidth}px`,
  '--ms-sidebar-width': `${layoutTokens.sidebarWidth}px`,
  '--ms-header-height': `${layoutTokens.headerHeight}px`,
  '--ms-content-padding': `${layoutTokens.contentPadding}px`,
  '--ms-icon-size': `${layoutTokens.iconSize}px`,
};

const fontSizes: Record<ChatFontSize, number> = { small: 13, medium: 14, large: 16 };
const chatWidths: Record<ChatWidth, number> = { standard: 750, wide: 900 };

export const lightTheme: ThemeConfig = {
  algorithm: theme.defaultAlgorithm,
  token: {
    ...baseTokens,
    colorBgLayout: '#F7F8FB',
    colorBgContainer: '#FFFFFF',
    colorBgElevated: '#FFFFFF',
    colorFillAlter: '#F3F5F9',
    colorText: '#111827',
    colorTextSecondary: '#4B5563',
    colorTextTertiary: '#8A93A3',
    colorBorderSecondary: '#E8ECF3',
    colorBorder: '#D6DCE7',
  },
  cssVar: true,
};

export const darkTheme: ThemeConfig = {
  algorithm: theme.darkAlgorithm,
  token: {
    ...baseTokens,
    colorPrimary: '#818CF8',
    colorLink: '#A5B4FC',
    colorBgLayout: '#131519',
    colorBgContainer: '#1C2027',
    colorBgElevated: '#232831',
    colorFillAlter: '#232831',
    colorText: '#EDEFF4',
    colorTextSecondary: '#ADB6C4',
    colorTextTertiary: '#828C9B',
    colorBorderSecondary: '#2C313B',
    colorBorder: '#3C434F',
  },
  cssVar: true,
};

const appVars = {
  light: {
    '--ms-app-bg': '#F7F8FB',
    '--ms-rail-bg': '#FFFFFF',
    '--ms-sidebar-bg': '#F1F3F8',
    '--ms-header-bg': 'rgba(255, 255, 255, 0.86)',
    '--ms-surface': '#FFFFFF',
    '--ms-surface-muted': '#F3F5F9',
    '--ms-composer-bg': '#FFFFFF',
    '--ms-border-soft': 'rgba(17, 24, 39, 0.075)',
    '--ms-border-strong': 'rgba(17, 24, 39, 0.13)',
    '--ms-hover-bg': 'rgba(17, 24, 39, 0.045)',
    '--ms-selection-bg': '#ECEBFE',
    '--ms-accent-soft': 'rgba(79, 70, 229, 0.09)',
    '--ms-accent-gradient': 'linear-gradient(135deg, #6366F1 0%, #4F46E5 100%)',
    '--ms-shadow-sm': '0 1px 2px rgba(17, 24, 39, 0.04)',
    '--ms-shadow-md': '0 2px 6px rgba(17, 24, 39, 0.05), 0 12px 28px rgba(17, 24, 39, 0.06)',
    '--ms-shadow-lg': '0 4px 12px rgba(17, 24, 39, 0.06), 0 24px 56px rgba(17, 24, 39, 0.12)',
    '--ms-user-message-bg': '#FFFFFF',
    '--ms-user-message-border': 'rgba(17, 24, 39, 0.07)',
    '--ms-focus-ring': '#4F46E5',
    '--ms-panel-shadow': '0 24px 64px rgba(17, 24, 39, 0.18)',
    '--ms-success-text': '#15803D',
    '--ms-warning-text': '#A16207',
    '--ms-error-text': '#DC2626',
    '--ms-code-font': '"SFMono-Regular", Consolas, "Liberation Mono", Menlo, monospace',
  },
  dark: {
    '--ms-app-bg': '#131519',
    '--ms-rail-bg': '#171A20',
    '--ms-sidebar-bg': '#101318',
    '--ms-header-bg': 'rgba(28, 32, 39, 0.86)',
    '--ms-surface': '#1C2027',
    '--ms-surface-muted': '#232831',
    '--ms-composer-bg': '#1C2027',
    '--ms-border-soft': 'rgba(255, 255, 255, 0.08)',
    '--ms-border-strong': 'rgba(255, 255, 255, 0.15)',
    '--ms-hover-bg': 'rgba(255, 255, 255, 0.055)',
    '--ms-selection-bg': '#2B2A4A',
    '--ms-accent-soft': 'rgba(129, 140, 248, 0.14)',
    '--ms-accent-gradient': 'linear-gradient(135deg, #818CF8 0%, #6366F1 100%)',
    '--ms-shadow-sm': '0 1px 2px rgba(0, 0, 0, 0.2)',
    '--ms-shadow-md': '0 2px 6px rgba(0, 0, 0, 0.18), 0 12px 28px rgba(0, 0, 0, 0.24)',
    '--ms-shadow-lg': '0 4px 12px rgba(0, 0, 0, 0.22), 0 24px 56px rgba(0, 0, 0, 0.4)',
    '--ms-user-message-bg': '#232831',
    '--ms-user-message-border': 'rgba(255, 255, 255, 0.07)',
    '--ms-focus-ring': '#A5B4FC',
    '--ms-panel-shadow': '0 24px 64px rgba(0, 0, 0, 0.52)',
    '--ms-success-text': '#86EFAC',
    '--ms-warning-text': '#FCD34D',
    '--ms-error-text': '#FCA5A5',
    '--ms-code-font': '"SFMono-Regular", Consolas, "Liberation Mono", Menlo, monospace',
  },
} as const;

export function applyAppVars(mode: ThemeMode, preferences: DisplayPreferences) {
  const values = {
    ...layoutVars,
    ...appVars[mode],
    '--ms-composer-width': `${chatWidths[preferences.chatWidth]}px`,
    '--ms-content-width': `${chatWidths[preferences.chatWidth]}px`,
    '--ms-chat-font-size': `${fontSizes[preferences.fontSize]}px`,
  };
  for (const [key, value] of Object.entries(values)) {
    document.documentElement.style.setProperty(key, value);
  }
}
