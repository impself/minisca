import type { ThemeConfig } from 'antd';
import { theme } from 'antd';

// 设计值集中维护（DESIGN.md 第 8 节）。Ant Design 支持的值放 token，
// 应用专用变量映射为 --ms- 前缀的 CSS 自定义属性，由自定义区域使用。
const baseTokens = {
  colorPrimary: '#2563EB',
  colorLink: '#1D4ED8',
  colorTextLightSolid: '#FFFFFF',
  fontFamily:
    '-apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif',
  fontSize: 14,
  lineHeight: 1.5,
  borderRadius: 8,
  controlHeight: 36,
};

export const layoutTokens = {
  sidebarWidth: 256,
  collapsedWidth: 50,
  headerHeight: 56,
  // 主聊天输入容器宽度基准取自 TypingMind 工作台（750px）。
  composerWidth: 750,
  contentWidth: 840,
  contentPadding: 24,
  iconSize: 36,
  welcomeTitleSize: 32,
};

const layoutVars = {
  '--ms-header-height': `${layoutTokens.headerHeight}px`,
  '--ms-content-width': `${layoutTokens.contentWidth}px`,
  '--ms-content-padding': `${layoutTokens.contentPadding}px`,
  '--ms-icon-size': `${layoutTokens.iconSize}px`,
  '--ms-welcome-title-size': `${layoutTokens.welcomeTitleSize}px`,
  '--ms-composer-width': `${layoutTokens.composerWidth}px`,
};

export const lightTheme: ThemeConfig = {
  algorithm: theme.defaultAlgorithm,
  token: {
    ...baseTokens,
    colorBgLayout: '#F8FAFC',
    colorBgContainer: '#FFFFFF',
    colorBgElevated: '#FFFFFF',
    colorFillAlter: '#F1F5F9',
    colorText: '#0F172A',
    colorTextSecondary: '#475569',
    colorTextTertiary: '#52627A',
    colorBorderSecondary: '#CBD5E1',
    colorBorder: '#64748B',
  },
  cssVar: true,
};

export const darkTheme: ThemeConfig = {
  algorithm: theme.darkAlgorithm,
  token: {
    ...baseTokens,
    colorLink: '#93C5FD',
    // 深色基准取自 TypingMind 工作台实测：页面 rgb(27,29,33)、
    // 侧栏 rgb(3,9,22)、输入容器 rgb(2,6,23)。
    colorBgLayout: '#1B1D21',
    colorBgContainer: '#1B1D21',
    colorBgElevated: '#24262B',
    colorFillAlter: '#24262B',
    colorText: '#ECECEC',
    colorTextSecondary: '#A3A8B3',
    colorTextTertiary: '#8B909B',
    colorBorderSecondary: '#3A3D44',
    colorBorder: '#5A5E66',
  },
  cssVar: true,
};

// MiniSCA 专用变量：主题切换时写入 :root，侧栏、焦点等自定义区域读取。
const appVars = {
  light: {
    '--ms-sidebar-bg': '#F1F5F9',
    '--ms-composer-bg': '#FFFFFF',
    '--ms-focus-ring': '#2563EB',
    '--ms-selection-bg': '#DBEAFE',
    '--ms-success-text': '#166534',
    '--ms-warning-text': '#92400E',
    '--ms-error-text': '#B91C1C',
    '--ms-code-font': '"SFMono-Regular", Consolas, "Liberation Mono", Menlo, monospace',
  },
  dark: {
    '--ms-sidebar-bg': '#030916',
    '--ms-composer-bg': '#020617',
    '--ms-focus-ring': '#60A5FA',
    '--ms-selection-bg': '#1E3A5F',
    '--ms-success-text': '#86EFAC',
    '--ms-warning-text': '#FCD34D',
    '--ms-error-text': '#FCA5A5',
    '--ms-code-font': '"SFMono-Regular", Consolas, "Liberation Mono", Menlo, monospace',
  },
} as const;

export type ThemeMode = 'light' | 'dark';

export function applyAppVars(mode: ThemeMode) {
  for (const [key, value] of Object.entries({ ...layoutVars, ...appVars[mode] })) {
    document.documentElement.style.setProperty(key, value);
  }
}
