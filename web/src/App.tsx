import { useCallback, useEffect, useMemo, useState } from 'react';
import { App as AntApp, Layout, Spin, Typography } from 'antd';
import { XProvider } from '@ant-design/x';
import zhCN from 'antd/locale/zh_CN';
import { listScans, getScan, ApiError, type ScanDetail, type ScanItem } from './api';
import { applyAppVars, darkTheme, lightTheme, layoutTokens, type ThemeMode } from './theme';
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
  const [listLoading, setListLoading] = useState(false);
  const [total, setTotal] = useState(0);
  const [selectedId, setSelectedId] = useState<string | null>(
    () => new URLSearchParams(location.search).get('scan'),
  );
  const [detail, setDetail] = useState<ScanDetail | null>(null);
  const [detailError, setDetailError] = useState<string | null>(null);
  const [collapsed, setCollapsed] = useState(() => matchMedia('(max-width: 1279px)').matches);
  const [themePref, setThemePref] = useState<ThemePref>(() => {
    const saved = localStorage.getItem('ms-theme');
    return saved === 'light' || saved === 'dark' ? saved : 'system';
  });
  const [systemDark, setSystemDark] = useState(
    () => window.matchMedia('(prefers-color-scheme: dark)').matches,
  );

  useEffect(() => {
    const narrow = window.matchMedia('(max-width: 1279px)');
    const onResize = (event: MediaQueryListEvent) => setCollapsed(event.matches);
    const onNavigate = () => setSelectedId(new URLSearchParams(location.search).get('scan'));
    narrow.addEventListener('change', onResize);
    window.addEventListener('popstate', onNavigate);
    return () => {
      narrow.removeEventListener('change', onResize);
      window.removeEventListener('popstate', onNavigate);
    };
  }, []);

  const selectScan = useCallback((id: string | null) => {
    const url = new URL(location.href);
    if (url.searchParams.get('scan') === id) return;
    if (id) url.searchParams.set('scan', id);
    else url.searchParams.delete('scan');
    history.pushState(null, '', url);
    setSelectedId(id);
  }, []);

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

  const refreshScans = useCallback(async (offset = 0) => {
    setListLoading(true);
    try {
      const result = await listScans(offset);
      setScans((current) => offset === 0 ? result.scans : [...(current ?? []), ...result.scans]);
      setTotal(result.total);
      setListError(null);
    } catch (err) {
      setListError(err instanceof ApiError ? err.message : '会话列表加载失败');
    } finally {
      setListLoading(false);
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
        status: scan.import_status,
      })),
    [scans],
  );

  return (
    <XProvider locale={zhCN} theme={mode === 'dark' ? darkTheme : lightTheme}>
      <AntApp>
        <Layout className="ms-shell">
          <Layout.Sider
            collapsed={collapsed}
            collapsible
            trigger={null}
            width={layoutTokens.sidebarWidth}
            collapsedWidth={layoutTokens.collapsedWidth}
            className="ms-sider"
          >
            <HistorySidebar
              collapsed={collapsed}
              onToggle={() => setCollapsed((value) => !value)}
              items={conversationItems}
              selectedKey={selectedId ?? undefined}
              onSelect={selectScan}
              onNewScan={() => selectScan(null)}
              themePref={themePref}
              onThemePref={setThemePref}
              listError={listError}
              onRetryList={() => void refreshScans(scans?.length ?? 0)}
              loading={listLoading}
              hasMore={(scans?.length ?? 0) < total}
              onLoadMore={() => void refreshScans(scans?.length ?? 0)}
            />
          </Layout.Sider>
          <Layout className="ms-workspace">
            <Layout.Header className="ms-header">
              {selectedId && detail ? (
                <ScanHeader scan={detail} />
              ) : (
                <div className="ms-brand-header">
                  <Typography.Text strong>MiniSCA</Typography.Text>
                  <Typography.Text type="secondary">
                    {selectedId ? '正在打开会话…' : '新建审查'}
                  </Typography.Text>
                </div>
              )}
            </Layout.Header>
            <Layout.Content className="ms-content">
              <div className="ms-reading-column">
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
    </XProvider>
  );
}
