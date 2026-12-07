import type { ThemeConfig } from 'antd';
import { theme } from 'antd';

export type ThemeMode = 'light' | 'dark';
export type ChatFontSize = 'small' | 'medium' | 'large';
export type ChatWidth = 'standard' | 'wide';

interface DisplayPreferences {
  fontSize: ChatFontSize;
  chatWidth: ChatWidth;
}

// 界面文字用 Geist，中文回落到系统字体；数据、编号、路径与代码统一用 Geist Mono。
const fontFamily =
  '"Geist Variable", "PingFang SC", "HarmonyOS Sans SC", "Microsoft YaHei UI", "Microsoft YaHei", system-ui, sans-serif';
const codeFont =
  '"Geist Mono Variable", "JetBrains Mono", "SFMono-Regular", Consolas, "Liberation Mono", Menlo, monospace';

// 单一信号色：取证标记的荧光黄绿。两种主题下实心控件都是「信号底 + 墨字」。
const SIGNAL = '#C9F73C';

const baseTokens = {
  fontFamily,
  fontFamilyCode: codeFont,
  fontSize: 14,
  fontSizeSM: 12,
  lineHeight: 1.5,
  borderRadius: 6,
  borderRadiusSM: 4,
  borderRadiusLG: 10,
  controlHeight: 32,
  controlHeightSM: 26,
  controlHeightLG: 38,
  motionDurationFast: '0.12s',
  motionDurationMid: '0.16s',
  motionDurationSlow: '0.22s',
  motionEaseOut: 'cubic-bezier(0.2, 0.7, 0.2, 1)',
  wireframe: false,
};

export const layoutTokens = {
  railWidth: 52,
  expandedRailWidth: 232,
  sidebarWidth: 296,
  headerHeight: 52,
  contentPadding: 24,
};

const layoutVars = {
  '--ms-rail-width': `${layoutTokens.railWidth}px`,
  '--ms-expanded-rail-width': `${layoutTokens.expandedRailWidth}px`,
  '--ms-sidebar-width': `${layoutTokens.sidebarWidth}px`,
  '--ms-header-height': `${layoutTokens.headerHeight}px`,
  '--ms-content-padding': `${layoutTokens.contentPadding}px`,
  '--ms-font-sans': fontFamily,
  '--ms-code-font': codeFont,
  '--ms-radius-sm': '6px',
  '--ms-radius-md': '10px',
  '--ms-radius-lg': '14px',
  '--ms-ease': 'cubic-bezier(0.2, 0.7, 0.2, 1)',
};

const fontSizes: Record<ChatFontSize, number> = { small: 14, medium: 15, large: 16 };
// 标准 768px（Tailwind max-w-3xl）、宽屏 896px（max-w-4xl）。
const chatWidths: Record<ChatWidth, number> = { standard: 768, wide: 896 };

export const lightTheme: ThemeConfig = {
  algorithm: theme.defaultAlgorithm,
  token: {
    ...baseTokens,
    colorPrimary: SIGNAL,
    colorPrimaryHover: '#BCEB2B',
    colorPrimaryActive: '#A9D620',
    colorPrimaryBg: '#F1F9D2',
    colorPrimaryBgHover: '#E8F6B8',
    colorPrimaryBorder: '#D3EE7A',
    colorPrimaryBorderHover: '#C2E650',
    colorPrimaryText: '#4C6B00',
    colorPrimaryTextHover: '#3A5400',
    colorPrimaryTextActive: '#334A00',
    colorTextLightSolid: '#14151A',
    colorLink: '#4C6B00',
    colorLinkHover: '#3A5400',
    colorSuccess: '#4C6B00',
    colorWarning: '#8A5A00',
    colorError: '#C2372B',
    colorInfo: '#2B5FB8',
    colorBgLayout: '#F2F2EE',
    colorBgContainer: '#FFFFFF',
    colorBgElevated: '#FFFFFF',
    colorBgSpotlight: '#14151A',
    colorFillAlter: '#F6F6F2',
    colorFillSecondary: '#F1F1EC',
    colorFillTertiary: '#ECECE7',
    colorFillQuaternary: '#E6E6E0',
    colorText: '#14151A',
    colorTextSecondary: '#545861',
    colorTextTertiary: '#7A7E87',
    colorTextQuaternary: '#A3A7AE',
    colorBorder: '#CBCBC3',
    colorBorderSecondary: '#E1E1DB',
    boxShadow: '0 1px 2px rgba(20, 21, 26, 0.05)',
    boxShadowSecondary: '0 12px 32px rgba(20, 21, 26, 0.12)',
  },
  components: {
    Button: { fontWeight: 500, primaryShadow: 'none', defaultShadow: 'none', dangerShadow: 'none' },
    Tabs: { inkBarColor: '#14151A', itemColor: '#7A7E87', itemHoverColor: '#14151A', itemSelectedColor: '#14151A', titleFontSize: 13 },
    Table: { headerBg: '#F6F6F2', headerColor: '#7A7E87', rowHoverBg: '#F6F6F2', borderColor: '#E1E1DB' },
    Segmented: { trackBg: '#ECECE7', itemSelectedBg: '#FFFFFF', itemSelectedColor: '#14151A', itemColor: '#545861' },
    Input: { activeBorderColor: '#14151A', hoverBorderColor: '#A3A7AE' },
    Select: { optionSelectedBg: '#F1F9D2' },
    Modal: { contentBg: '#FFFFFF', headerBg: '#FFFFFF' },
    Tooltip: { colorBgSpotlight: '#14151A', colorTextLightSolid: '#F2F2EE' },
    Collapse: { headerBg: 'transparent', contentBg: 'transparent' },
  },
  cssVar: true,
};

export const darkTheme: ThemeConfig = {
  algorithm: theme.darkAlgorithm,
  token: {
    ...baseTokens,
    colorPrimary: SIGNAL,
    colorPrimaryHover: '#D8FB6A',
    colorPrimaryActive: '#B4E02A',
    colorPrimaryBg: 'rgba(201, 247, 60, 0.12)',
    colorPrimaryBgHover: 'rgba(201, 247, 60, 0.18)',
    colorPrimaryBorder: 'rgba(201, 247, 60, 0.34)',
    colorPrimaryBorderHover: 'rgba(201, 247, 60, 0.5)',
    colorPrimaryText: SIGNAL,
    colorPrimaryTextHover: '#D8FB6A',
    colorPrimaryTextActive: '#B4E02A',
    colorTextLightSolid: '#0A0B0D',
    colorLink: SIGNAL,
    colorLinkHover: '#D8FB6A',
    colorSuccess: SIGNAL,
    colorWarning: '#F5B544',
    colorError: '#FF6A5C',
    colorInfo: '#7FB2FF',
    colorBgLayout: '#090A0C',
    colorBgContainer: '#111317',
    colorBgElevated: '#16181D',
    colorBgSpotlight: '#1E2127',
    colorFillAlter: '#15171B',
    colorFillSecondary: '#16181D',
    colorFillTertiary: '#1E2127',
    colorFillQuaternary: '#262930',
    colorText: '#ECEEF1',
    colorTextSecondary: '#A4A9B2',
    colorTextTertiary: '#70757F',
    colorTextQuaternary: '#4B5059',
    colorBorder: '#2A2D34',
    colorBorderSecondary: '#1B1D22',
    boxShadow: '0 1px 2px rgba(0, 0, 0, 0.4)',
    boxShadowSecondary: '0 16px 40px rgba(0, 0, 0, 0.5)',
  },
  components: {
    Button: { fontWeight: 500, primaryShadow: 'none', defaultShadow: 'none', dangerShadow: 'none' },
    Tabs: { inkBarColor: SIGNAL, itemColor: '#70757F', itemHoverColor: '#ECEEF1', itemSelectedColor: '#ECEEF1', titleFontSize: 13 },
    Table: { headerBg: '#15171B', headerColor: '#70757F', rowHoverBg: '#16181D', borderColor: '#1B1D22' },
    Segmented: { trackBg: '#15171B', itemSelectedBg: '#262930', itemSelectedColor: '#ECEEF1', itemColor: '#A4A9B2' },
    Input: { activeBorderColor: SIGNAL, hoverBorderColor: '#4B5059' },
    Select: { optionSelectedBg: 'rgba(201, 247, 60, 0.12)' },
    Modal: { contentBg: '#111317', headerBg: '#111317' },
    Tooltip: { colorBgSpotlight: '#1E2127', colorTextLightSolid: '#ECEEF1' },
    Collapse: { headerBg: 'transparent', contentBg: 'transparent' },
  },
  cssVar: true,
};

const appVars = {
  light: {
    '--ms-app-bg': '#F2F2EE',
    '--ms-rail-bg': '#E8E8E3',
    '--ms-sidebar-bg': '#F7F7F4',
    '--ms-surface': '#FFFFFF',
    '--ms-surface-2': '#F6F6F2',
    '--ms-surface-3': '#ECECE7',
    '--ms-surface-muted': '#F1F1EC',
    '--ms-composer-bg': '#FFFFFF',
    '--ms-border': '#E1E1DB',
    '--ms-border-strong': '#CBCBC3',
    '--ms-hairline': '#EBEBE6',
    '--ms-hover-bg': '#EFEFEA',
    '--ms-active-bg': '#E6E6E0',
    '--ms-active-text': '#14151A',
    '--ms-text': '#14151A',
    '--ms-text-2': '#545861',
    '--ms-text-3': '#7A7E87',
    '--ms-text-4': '#A3A7AE',
    '--ms-signal': SIGNAL,
    '--ms-accent': '#4C6B00',
    '--ms-accent-hover': '#3A5400',
    '--ms-accent-solid': SIGNAL,
    '--ms-accent-solid-hover': '#BCEB2B',
    '--ms-on-solid': '#14151A',
    '--ms-accent-tint': '#EFF8C9',
    '--ms-on-tint': '#3A5400',
    '--ms-focus-ring': '#14151A',
    '--ms-ring-soft': 'rgba(20, 21, 26, 0.12)',
    '--ms-dot-grid': 'rgba(20, 21, 26, 0.09)',
    '--ms-graph-edge': '#B9BCC2',
    '--ms-graph-dim': '0.28',
    '--ms-selection-bg': '#D9F98A',
    '--ms-selection-text': '#14151A',
    '--ms-user-bubble-bg': '#F1F1EC',
    '--ms-user-bubble-text': '#14151A',
    '--ms-code-bar-bg': '#14161A',
    '--ms-code-body-bg': '#0B0C0F',
    '--ms-code-text': '#DDE1E7',
    '--ms-code-bar-text': '#8B9099',
    '--ms-code-selection-bg': '#3E4A12',
    '--ms-shadow-sm': '0 1px 2px rgba(20, 21, 26, 0.05)',
    '--ms-panel-shadow': '0 12px 32px rgba(20, 21, 26, 0.12)',
    '--ms-backdrop': 'rgba(20, 21, 26, 0.32)',
    '--ms-success-text': '#4C6B00',
    '--ms-warning-text': '#8A5A00',
    '--ms-error-text': '#C2372B',
    '--ms-info-text': '#2B5FB8',
  },
  dark: {
    '--ms-app-bg': '#090A0C',
    '--ms-rail-bg': '#060708',
    '--ms-sidebar-bg': '#0C0D10',
    '--ms-surface': '#111317',
    '--ms-surface-2': '#16181D',
    '--ms-surface-3': '#1E2127',
    '--ms-surface-muted': '#15171B',
    '--ms-composer-bg': '#0E1013',
    '--ms-border': 'rgba(255, 255, 255, 0.08)',
    '--ms-border-strong': 'rgba(255, 255, 255, 0.15)',
    '--ms-hairline': 'rgba(255, 255, 255, 0.05)',
    '--ms-hover-bg': 'rgba(255, 255, 255, 0.05)',
    '--ms-active-bg': 'rgba(255, 255, 255, 0.08)',
    '--ms-active-text': SIGNAL,
    '--ms-text': '#ECEEF1',
    '--ms-text-2': '#A4A9B2',
    '--ms-text-3': '#70757F',
    '--ms-text-4': '#4B5059',
    '--ms-signal': SIGNAL,
    '--ms-accent': SIGNAL,
    '--ms-accent-hover': '#D8FB6A',
    '--ms-accent-solid': SIGNAL,
    '--ms-accent-solid-hover': '#D8FB6A',
    '--ms-on-solid': '#0A0B0D',
    '--ms-accent-tint': 'rgba(201, 247, 60, 0.12)',
    '--ms-on-tint': SIGNAL,
    '--ms-focus-ring': SIGNAL,
    '--ms-ring-soft': 'rgba(201, 247, 60, 0.2)',
    '--ms-dot-grid': 'rgba(255, 255, 255, 0.07)',
    '--ms-graph-edge': '#3A3F49',
    '--ms-graph-dim': '0.26',
    '--ms-selection-bg': SIGNAL,
    '--ms-selection-text': '#0A0B0D',
    '--ms-user-bubble-bg': '#16181D',
    '--ms-user-bubble-text': '#ECEEF1',
    '--ms-code-bar-bg': '#0E1013',
    '--ms-code-body-bg': '#0A0B0E',
    '--ms-code-text': '#DDE1E7',
    '--ms-code-bar-text': '#70757F',
    '--ms-code-selection-bg': '#3E4A12',
    '--ms-shadow-sm': '0 1px 2px rgba(0, 0, 0, 0.4)',
    '--ms-panel-shadow': '0 16px 40px rgba(0, 0, 0, 0.5)',
    '--ms-backdrop': 'rgba(0, 0, 0, 0.6)',
    '--ms-success-text': SIGNAL,
    '--ms-warning-text': '#F5B544',
    '--ms-error-text': '#FF6A5C',
    '--ms-info-text': '#7FB2FF',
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
