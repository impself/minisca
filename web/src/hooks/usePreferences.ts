import { useEffect, useState } from 'react';
import { applyAppVars, type ChatFontSize, type ChatWidth, type ThemeMode } from '../theme';
import type { SendKey, SidebarStyle } from '../components/SettingsPanel';
import type { ThemePref } from '../App';

function resolveTheme(pref: ThemePref, systemDark: boolean): ThemeMode {
  if (pref === 'system') return systemDark ? 'dark' : 'light';
  return pref;
}

export function usePreferences() {
  const [themePref, setThemePref] = useState<ThemePref>(() => {
    const saved = localStorage.getItem('ms-theme');
    // 设计方向是纸墨取证：未保存偏好时默认浅色纸面，仍可在设置里改为深色或跟随系统。
    return saved === 'light' || saved === 'dark' || saved === 'system' ? saved : 'light';
  });
  const [systemDark, setSystemDark] = useState(
    () => window.matchMedia('(prefers-color-scheme: dark)').matches,
  );
  const [fontSize, setFontSize] = useState<ChatFontSize>(() => {
    const saved = localStorage.getItem('ms-font-size');
    return saved === 'small' || saved === 'large' ? saved : 'medium';
  });
  const [chatWidth, setChatWidth] = useState<ChatWidth>(
    () => localStorage.getItem('ms-chat-width') === 'wide' ? 'wide' : 'standard',
  );
  const [sidebarStyle, setSidebarStyle] = useState<SidebarStyle>(
    () => localStorage.getItem('ms-sidebar-style') === 'compact' ? 'compact' : 'default',
  );
  const [sendKey, setSendKey] = useState<SendKey>(
    () => localStorage.getItem('ms-send-key') === 'enter' ? 'enter' : 'ctrlEnter',
  );

  useEffect(() => {
    const media = window.matchMedia('(prefers-color-scheme: dark)');
    const onChange = (event: MediaQueryListEvent) => setSystemDark(event.matches);
    media.addEventListener('change', onChange);
    return () => media.removeEventListener('change', onChange);
  }, []);

  const mode = resolveTheme(themePref, systemDark);
  useEffect(() => {
    applyAppVars(mode, { fontSize, chatWidth });
    localStorage.setItem('ms-theme', themePref);
    localStorage.setItem('ms-font-size', fontSize);
    localStorage.setItem('ms-chat-width', chatWidth);
    localStorage.setItem('ms-sidebar-style', sidebarStyle);
    localStorage.setItem('ms-send-key', sendKey);
  }, [mode, themePref, fontSize, chatWidth, sidebarStyle, sendKey]);

  return {
    mode,
    themePref,
    setThemePref,
    fontSize,
    setFontSize,
    chatWidth,
    setChatWidth,
    sidebarStyle,
    setSidebarStyle,
    sendKey,
    setSendKey,
  };
}
