import { useCallback, useEffect, useMemo, useState } from 'react';
import { App as AntApp, ConfigProvider, Layout, Spin, Typography } from 'antd';
import { listScans, getScan, ApiError, type ScanDetail, type ScanItem } from './api';
import { applyAppVars, darkTheme, lightTheme, type ThemeMode } from './theme';
import { HistorySidebar } from './components/HistorySidebar';
import { WelcomeScreen } from './components/WelcomeScreen';
import { ScanHeader } from './components/ScanHeader';
import { ScanOverview } from './components/ScanOverview';

export type ThemePref = 'system' | ThemeMode;

function resolveTheme(pref: ThemePref, systemDark: boolean): ThemeMode {
  if (pref === 'system') return systemDark ? 'dark' : 'light';
  return pref;
}

export default function App() {
  const [scans, setScans] = useState<ScanItem[] | null>(null);
  const [listError, setListError] = useState<string | null>(null);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [detail, setDetail] = useState<ScanDetail | null>(null);
  const [detailError, setDetailError] = useState<string | null>(null);
  const [collapsed, setCollapsed] = useState(false);
  const [themePref, setThemePref] = useState<ThemePref>(() => {
    const saved = localStorage.getItem('ms-theme');
    return saved === 'light' || saved === 'dark' ? saved : 'system';
  });
  const [systemDark, setSystemDark] = useState(
    () => window.matchMedia('(prefers-color-scheme: dark)').matches,
  );

  useEffect(() => {
    const media = window.matchMedia('(prefers-color-scheme: dark)');
    const onChange = (event: MediaQueryListEvent) => setSystemDark(event.matches);
    media.addEventListener('change', onChange);
    return () => media.removeEventListener('change', onChange);
  }, []);

  const mode = resolveTheme(themePref, systemDark);
  useEffect(() => {
    applyAppVars(mode);
    localStorage.setItem('ms-theme', themePref);
  }, [mode, themePref]);

  const refreshScans = useCallback(async () => {
    try {
      const result = await listScans();
      setScans(result.scans);
      setListError(null);
    } catch (err) {
      setListError(err instanceof ApiError ? err.message : '会话列表加载失败');
    }
  }, []);

  useEffect(() => {
    void refreshScans();
  }, [refreshScans]);

  useEffect(() => {
    if (!selectedId) {
      setDetail(null);
      setDetailError(null);
      return;
    }
    let cancelled = false;
    setDetail(null);
    setDetailError(null);
    getScan(selectedId)
      .then((data) => {
        if (!cancelled) setDetail(data);
      })
      .catch((err) => {
        if (!cancelled) {
          setDetailError(err instanceof ApiError ? err.message : '会话详情加载失败');
        }
      });
    return () => {
      cancelled = true;
    };
  }, [selectedId]);

  const conversationItems = useMemo(
    () =>
      (scans ?? []).map((scan) => ({
        key: scan.id,
        label: scan.goal || '未命名审查',
        timestamp: new Date(scan.created_at).getTime(),
      })),
    [scans],
  );

  return (
    <ConfigProvider theme={mode === 'dark' ? darkTheme : lightTheme}>
      <AntApp>
        <Layout style={{ height: '100dvh' }}>
          <Layout.Sider
            collapsed={collapsed}
            collapsible
            trigger={null}
            width={256}
            collapsedWidth={64}
            style={{ background: 'var(--ms-sidebar-bg)', overflow: 'auto' }}
          >
            <HistorySidebar
              collapsed={collapsed}
              onToggle={() => setCollapsed((value) => !value)}
              items={conversationItems}
              selectedKey={selectedId ?? undefined}
              onSelect={setSelectedId}
              onNewScan={() => setSelectedId(null)}
              themePref={themePref}
              onThemePref={setThemePref}
              listError={listError}
              onRetryList={refreshScans}
            />
          </Layout.Sider>
          <Layout style={{ minWidth: 0 }}>
            <Layout.Header
              style={{
                height: 56,
                lineHeight: '56px',
                padding: '0 24px',
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'space-between',
                background: 'var(--ant-color-bg-container, #FFFFFF)',
                borderBottom: '1px solid rgba(128, 128, 128, 0.2)',
                flex: 'none',
              }}
            >
              {selectedId && detail ? (
                <ScanHeader scan={detail} />
              ) : (
                <Typography.Text strong style={{ fontSize: 16 }}>
                  {selectedId ? '正在打开会话…' : '新建审查'}
                </Typography.Text>
              )}
            </Layout.Header>
            <Layout.Content style={{ overflow: 'auto', padding: 24, display: 'flex', justifyContent: 'center' }}>
              <div style={{ width: '100%', maxWidth: 840, minWidth: 0 }}>
                {!selectedId && <WelcomeScreen />}
                {selectedId && detailError && (
                  <Typography.Text type="danger">{detailError}</Typography.Text>
                )}
                {selectedId && !detail && !detailError && (
                  <div style={{ textAlign: 'center', padding: 48 }} aria-busy="true">
                    <Spin />
                  </div>
                )}
                {selectedId && detail && <ScanOverview scan={detail} />}
              </div>
            </Layout.Content>
          </Layout>
        </Layout>
      </AntApp>
    </ConfigProvider>
  );
}
