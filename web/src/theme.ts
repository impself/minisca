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

// 纸墨取证：暖白纸面、墨黑文字与结构、单一朱红标记。
// 朱红只标「当前正在核对的取证对象」，主操作与结构一律用墨色。
const INK = '#161513';
const PAPER = '#F4F1EA';
const VERMILION = '#C2331F';
// 朱红作文字时用更深的调子，保证在纸面与淡底上达到 4.5:1。
const VERMILION_TEXT = '#A8321A';
// 深色下朱红提亮，避免在近黑底上发暗。
const VERMILION_DARK = '#E8563A';

const baseTokens = {
  fontFamily,
  fontFamilyCode: codeFont,
  fontSize: 14,
  fontSizeSM: 12,
  lineHeight: 1.5,
  borderRadius: 6,
  borderRadiusSM: 4,
  borderRadiusLG: 8,
  controlHeight: 32,
  controlHeightSM: 26,
  controlHeightLG: 38,
  motionDurationFast: '0.12s',
  motionDurationMid: '0.16s',
  motionDurationSlow: '0.2s',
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
  '--ms-radius-sm': '4px',
  '--ms-radius-md': '6px',
  '--ms-radius-lg': '10px',
  '--ms-ease': 'cubic-bezier(0.2, 0.7, 0.2, 1)',
};

const fontSizes: Record<ChatFontSize, number> = { small: 14, medium: 15, large: 16 };
// 标准 768px（Tailwind max-w-3xl）、宽屏 896px（max-w-4xl）。
const chatWidths: Record<ChatWidth, number> = { standard: 768, wide: 896 };

export const lightTheme: ThemeConfig = {
  algorithm: theme.defaultAlgorithm,
  token: {
    ...baseTokens,
    colorPrimary: INK,
    colorPrimaryHover: '#3A3731',
    colorPrimaryActive: '#000000',
    colorPrimaryBg: '#EDEAE2',
    colorPrimaryBgHover: '#E4E0D6',
    colorPrimaryBorder: '#D5CFC1',
    colorPrimaryBorderHover: '#BDB6A6',
    colorPrimaryText: INK,
    colorPrimaryTextHover: '#3A3731',
    colorPrimaryTextActive: '#000000',
    colorTextLightSolid: '#FBF9F4',
    colorLink: INK,
    colorLinkHover: '#3A3731',
    colorSuccess: '#4A4740',
    colorWarning: '#8F6100',
    colorError: '#A91D2E',
    colorInfo: '#2C4C7E',
    colorBgLayout: PAPER,
    colorBgContainer: '#FDFCFA',
    colorBgElevated: '#FDFCFA',
    colorBgSpotlight: INK,
    colorFillAlter: '#F1EEE6',
    colorFillSecondary: '#EFECE4',
    colorFillTertiary: '#E7E3D9',
    colorFillQuaternary: '#DDD8CC',
    colorText: INK,
    colorTextSecondary: '#4A4740',
    colorTextTertiary: '#6B665D',
    colorTextQuaternary: '#A9A498',
    colorBorder: '#D9D3C6',
    colorBorderSecondary: '#E6E1D6',
    boxShadow: '0 1px 2px rgba(22, 21, 19, 0.05)',
    boxShadowSecondary: '0 12px 32px rgba(22, 21, 19, 0.12)',
  },
  components: {
    Button: { fontWeight: 500, primaryShadow: 'none', defaultShadow: 'none', dangerShadow: 'none' },
    Tabs: { inkBarColor: VERMILION, itemColor: '#6B665D', itemHoverColor: INK, itemSelectedColor: INK, titleFontSize: 13 },
    Table: { headerBg: '#F1EEE6', headerColor: '#6B665D', rowHoverBg: '#F6F3EC', borderColor: '#E6E1D6' },
    Segmented: { trackBg: '#E7E3D9', itemSelectedBg: '#FDFCFA', itemSelectedColor: INK, itemColor: '#4A4740' },
    Input: { activeBorderColor: INK, hoverBorderColor: '#BDB6A6' },
    Select: { optionSelectedBg: '#EFECE4' },
    Modal: { contentBg: '#FDFCFA', headerBg: '#FDFCFA' },
    Tooltip: { colorBgSpotlight: INK, colorTextLightSolid: PAPER },
    Collapse: { headerBg: 'transparent', contentBg: 'transparent' },
  },
  cssVar: true,
};

export const darkTheme: ThemeConfig = {
  algorithm: theme.darkAlgorithm,
  token: {
    ...baseTokens,
    colorPrimary: '#ECE8DF',
    colorPrimaryHover: '#DAD5C9',
    colorPrimaryActive: '#C8C2B4',
    colorPrimaryBg: 'rgba(236, 232, 223, 0.12)',
    colorPrimaryBgHover: 'rgba(236, 232, 223, 0.18)',
    colorPrimaryBorder: 'rgba(236, 232, 223, 0.28)',
    colorPrimaryBorderHover: 'rgba(236, 232, 223, 0.4)',
    colorPrimaryText: '#ECE8DF',
    colorPrimaryTextHover: '#DAD5C9',
    colorPrimaryTextActive: '#C8C2B4',
    colorTextLightSolid: INK,
    colorLink: '#ECE8DF',
    colorLinkHover: '#DAD5C9',
    colorSuccess: '#A9A397',
    colorWarning: '#E0A93B',
    colorError: '#E8606E',
    colorInfo: '#8FB0DC',
    colorBgLayout: '#0E0D0B',
    colorBgContainer: '#151412',
    colorBgElevated: '#1B1916',
    colorBgSpotlight: '#23211D',
    colorFillAlter: '#191714',
    colorFillSecondary: '#1B1916',
    colorFillTertiary: '#23211D',
    colorFillQuaternary: '#2C2924',
    colorText: '#ECE8DF',
    colorTextSecondary: '#A9A397',
    colorTextTertiary: '#7A756A',
    colorTextQuaternary: '#4E4A42',
    colorBorder: '#33302A',
    colorBorderSecondary: '#24221E',
    boxShadow: '0 1px 2px rgba(0, 0, 0, 0.5)',
    boxShadowSecondary: '0 16px 40px rgba(0, 0, 0, 0.6)',
  },
  components: {
    Button: { fontWeight: 500, primaryShadow: 'none', defaultShadow: 'none', dangerShadow: 'none' },
    Tabs: { inkBarColor: VERMILION_DARK, itemColor: '#7A756A', itemHoverColor: '#ECE8DF', itemSelectedColor: '#ECE8DF', titleFontSize: 13 },
    Table: { headerBg: '#191714', headerColor: '#7A756A', rowHoverBg: '#1B1916', borderColor: '#24221E' },
    Segmented: { trackBg: '#191714', itemSelectedBg: '#2C2924', itemSelectedColor: '#ECE8DF', itemColor: '#A9A397' },
    Input: { activeBorderColor: '#ECE8DF', hoverBorderColor: '#4E4A42' },
    Select: { optionSelectedBg: 'rgba(236, 232, 223, 0.1)' },
    Modal: { contentBg: '#151412', headerBg: '#151412' },
    Tooltip: { colorBgSpotlight: '#23211D', colorTextLightSolid: '#ECE8DF' },
    Collapse: { headerBg: 'transparent', contentBg: 'transparent' },
  },
  cssVar: true,
};

const appVars = {
  light: {
    '--ms-app-bg': PAPER,
    '--ms-rail-bg': '#ECE8DF',
    '--ms-sidebar-bg': '#F8F6F0',
    '--ms-surface': '#FDFCFA',
    '--ms-surface-2': '#F1EEE6',
    '--ms-surface-3': '#E7E3D9',
    '--ms-surface-muted': '#EFECE4',
    '--ms-composer-bg': '#FDFCFA',
    '--ms-border': '#E2DDD2',
    '--ms-border-strong': '#CBC4B5',
    '--ms-hairline': '#E9E5DB',
    '--ms-hover-bg': '#F0EDE5',
    '--ms-active-bg': '#E7E3D9',
    '--ms-active-text': VERMILION_TEXT,
    '--ms-text': INK,
    '--ms-text-2': '#4A4740',
    '--ms-text-3': '#6B665D',
    '--ms-text-4': '#A9A498',
    '--ms-signal': VERMILION,
    '--ms-accent': '#BF3A1C',
    '--ms-accent-hover': VERMILION_TEXT,
    '--ms-accent-solid': INK,
    '--ms-accent-solid-hover': '#3A3731',
    '--ms-on-solid': '#FBF9F4',
    '--ms-accent-tint': 'rgba(194, 51, 31, 0.08)',
    '--ms-on-tint': VERMILION_TEXT,
    '--ms-focus-ring': '#BF3A1C',
    '--ms-ring-soft': 'rgba(191, 58, 28, 0.16)',
    '--ms-dot-grid': 'rgba(22, 21, 19, 0.07)',
    '--ms-graph-edge': '#B9B2A3',
    '--ms-graph-dim': '0.3',
    '--ms-selection-bg': 'rgba(194, 51, 31, 0.16)',
    '--ms-selection-text': INK,
    '--ms-user-bubble-bg': '#EDE9DF',
    '--ms-user-bubble-text': INK,
    '--ms-code-bar-bg': '#1C1A17',
    '--ms-code-body-bg': '#121110',
    '--ms-code-text': '#E6E2D8',
    '--ms-code-bar-text': '#8A857A',
    '--ms-code-selection-bg': '#5A2418',
    '--ms-shadow-sm': '0 1px 2px rgba(22, 21, 19, 0.05)',
    '--ms-panel-shadow': '0 12px 32px rgba(22, 21, 19, 0.12)',
    '--ms-backdrop': 'rgba(22, 21, 19, 0.32)',
    '--ms-success-text': '#4A4740',
    '--ms-warning-text': '#8F6100',
    '--ms-error-text': '#A91D2E',
    '--ms-info-text': '#2C4C7E',
  },
  dark: {
    '--ms-app-bg': '#0E0D0B',
    '--ms-rail-bg': '#0A0908',
    '--ms-sidebar-bg': '#11100E',
    '--ms-surface': '#151412',
    '--ms-surface-2': '#1B1916',
    '--ms-surface-3': '#23211D',
    '--ms-surface-muted': '#191714',
    '--ms-composer-bg': '#151412',
    '--ms-border': 'rgba(244, 241, 234, 0.09)',
    '--ms-border-strong': 'rgba(244, 241, 234, 0.18)',
    '--ms-hairline': 'rgba(244, 241, 234, 0.06)',
    '--ms-hover-bg': 'rgba(244, 241, 234, 0.05)',
    '--ms-active-bg': 'rgba(244, 241, 234, 0.09)',
    '--ms-active-text': VERMILION_DARK,
    '--ms-text': '#ECE8DF',
    '--ms-text-2': '#A9A397',
    '--ms-text-3': '#7A756A',
    '--ms-text-4': '#4E4A42',
    '--ms-signal': '#D9432B',
    '--ms-accent': VERMILION_DARK,
    '--ms-accent-hover': '#F0705A',
    '--ms-accent-solid': '#ECE8DF',
    '--ms-accent-solid-hover': '#DAD5C9',
    '--ms-on-solid': INK,
    '--ms-accent-tint': 'rgba(217, 67, 43, 0.14)',
    '--ms-on-tint': '#F0705A',
    '--ms-focus-ring': VERMILION_DARK,
    '--ms-ring-soft': 'rgba(232, 86, 58, 0.22)',
    '--ms-dot-grid': 'rgba(244, 241, 234, 0.06)',
    '--ms-graph-edge': '#3B3730',
    '--ms-graph-dim': '0.28',
    '--ms-selection-bg': 'rgba(217, 67, 43, 0.32)',
    '--ms-selection-text': '#ECE8DF',
    '--ms-user-bubble-bg': '#1B1916',
    '--ms-user-bubble-text': '#ECE8DF',
    '--ms-code-bar-bg': '#191714',
    '--ms-code-body-bg': '#0B0A09',
    '--ms-code-text': '#E6E2D8',
    '--ms-code-bar-text': '#7A756A',
    '--ms-code-selection-bg': '#5A2418',
    '--ms-shadow-sm': '0 1px 2px rgba(0, 0, 0, 0.5)',
    '--ms-panel-shadow': '0 16px 40px rgba(0, 0, 0, 0.6)',
    '--ms-backdrop': 'rgba(0, 0, 0, 0.62)',
    '--ms-success-text': '#A9A397',
    '--ms-warning-text': '#E0A93B',
    '--ms-error-text': '#E8606E',
    '--ms-info-text': '#8FB0DC',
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
