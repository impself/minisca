import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { App as AntApp, Layout } from 'antd';
import { XProvider } from '@ant-design/x';
import zhCN from 'antd/locale/zh_CN';
import { listScans, getScan, ApiError, type ScanDetail, type ScanItem } from './api';
import {
  listAgentSessions,
  getAgentSession,
  AgentApiError,
  type AgentDetail,
  type AgentSession,
} from './agentApi';
import {
  applyAppVars,
  darkTheme,
  lightTheme,
  layoutTokens,
  type ChatFontSize,
  type ChatWidth,
  type ThemeMode,
} from './theme';
import { HistorySidebar, type SidebarItem } from './components/HistorySidebar';
import { ScanHeader } from './components/ScanHeader';
import { ChatWorkspace } from './components/ChatWorkspace';
import { AgentWorkspace } from './components/AgentWorkspace';
import { CodeManager } from './components/CodeManager';
import { TasksView } from './components/TasksView';
import { SkillManager } from './components/SkillManager';
import { ToolsPanel } from './components/ToolsPanel';
import { ProjectManager } from './components/ProjectManager';
import { ModelManager } from './components/ModelManager';
import { SettingsPanel, type SendKey, type SidebarStyle } from './components/SettingsPanel';

export type ThemePref = 'system' | ThemeMode;

// 平台视图：通用对话、审查（聊天工作台）、任务总览，以及系统侧的配置页面。
export type WorkspaceView = 'agent' | 'chat' | 'tasks' | 'code' | 'skills' | 'tools' | 'projects' | 'models';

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
  const [detailTick, setDetailTick] = useState(0);
  const [agentSessions, setAgentSessions] = useState<AgentSession[] | null>(null);
  const [agentListError, setAgentListError] = useState<string | null>(null);
  const [agentListLoading, setAgentListLoading] = useState(false);
  const [agentTotal, setAgentTotal] = useState(0);
  const [agentSearchQuery, setAgentSearchQuery] = useState('');
  const [selectedAgentId, setSelectedAgentId] = useState<string | null>(
    () => new URLSearchParams(location.search).get('agent'),
  );
  const [agentDetail, setAgentDetail] = useState<AgentDetail | null>(null);
  const [agentError, setAgentError] = useState<string | null>(null);
  const [agentDetailTick, setAgentDetailTick] = useState(0);
  const [narrow, setNarrow] = useState(() => matchMedia('(max-width: 1000px)').matches);
  const [collapsed, setCollapsed] = useState(narrow);
  const [railExpanded, setRailExpanded] = useState(false);
  const [view, setView] = useState<WorkspaceView>(() =>
    new URLSearchParams(location.search).has('agent') ? 'agent' : 'chat',
  );
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [newChatId, setNewChatId] = useState(0);
  const [newAgentId, setNewAgentId] = useState(0);
  const [themePref, setThemePref] = useState<ThemePref>(() => {
    const saved = localStorage.getItem('ms-theme');
    return saved === 'light' || saved === 'dark' ? saved : 'system';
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
    const narrow = window.matchMedia('(max-width: 1000px)');
    const onResize = (event: MediaQueryListEvent) => {
      setNarrow(event.matches);
      setCollapsed(event.matches);
      if (event.matches) setRailExpanded(false);
    };
    const onNavigate = () => {
      const params = new URLSearchParams(location.search);
      setSelectedId(params.get('scan'));
      setSelectedAgentId(params.get('agent'));
    };
    narrow.addEventListener('change', onResize);
    window.addEventListener('popstate', onNavigate);
    return () => {
      narrow.removeEventListener('change', onResize);
      window.removeEventListener('popstate', onNavigate);
    };
  }, []);

  const selectScan = useCallback((id: string | null) => {
    const url = new URL(location.href);
    if (url.searchParams.get('scan') !== id || url.searchParams.has('agent')) {
      if (id) url.searchParams.set('scan', id);
      else url.searchParams.delete('scan');
      url.searchParams.delete('agent');
      history.pushState(null, '', url);
    }
    setSelectedId(id);
    setSelectedAgentId(null);
  }, []);

  const selectAgent = useCallback((id: string | null) => {
    const url = new URL(location.href);
    if (url.searchParams.get('agent') !== id || url.searchParams.has('scan')) {
      if (id) url.searchParams.set('agent', id);
      else url.searchParams.delete('agent');
      url.searchParams.delete('scan');
      history.pushState(null, '', url);
    }
    setSelectedAgentId(id);
    setSelectedId(null);
  }, []);

  const startNewScan = useCallback(() => {
    setNewChatId((value) => value + 1);
    selectScan(null);
  }, [selectScan]);

  const startNewAgent = useCallback(() => {
    setNewAgentId((value) => value + 1);
    selectAgent(null);
  }, [selectAgent]);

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

  // 当前搜索条件由页面统一保存：分页、重试与提交后的列表刷新保持同一条件。
  const [searchQuery, setSearchQuery] = useState('');
  const refreshScans = useCallback(async (offset = 0, query = searchQuery) => {
    setListLoading(true);
    try {
      const result = await listScans(offset, query);
      setScans((current) => offset === 0 ? result.scans : [...(current ?? []), ...result.scans]);
      setTotal(result.total);
      setListError(null);
    } catch (err) {
      setListError(err instanceof ApiError ? err.message : '会话列表加载失败');
    } finally {
      setListLoading(false);
    }
  }, [searchQuery]);

  useEffect(() => {
    // 仅首屏加载；搜索、分页、重试和提交后的刷新由对应操作触发，
    // 避免 searchQuery 变化时重复请求。
    void refreshScans();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // 会话切换时清空旧详情；SSE 触发的重取（detailTick）保留当前内容，
  // 避免刷新闪烁与订阅重建。
  const prevSelected = useRef(selectedId);
  useEffect(() => {
    const idChanged = prevSelected.current !== selectedId;
    prevSelected.current = selectedId;
    if (!selectedId) {
      setDetail(null);
      setDetailError(null);
      return;
    }
    if (idChanged) {
      setDetail(null);
      setDetailError(null);
    }
    let cancelled = false;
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
  }, [selectedId, detailTick]);

  // SSE 终态事件到达后由工作台触发一次详情重取。
  const refreshDetail = useCallback(() => setDetailTick((tick) => tick + 1), []);

  const handleSearch = useCallback(
    (query: string) => {
      setSearchQuery(query);
      void refreshScans(0, query);
    },
    [refreshScans],
  );

  const refreshAgentSessions = useCallback(async (offset = 0, query = agentSearchQuery) => {
    setAgentListLoading(true);
    try {
      const result = await listAgentSessions(offset, query);
      setAgentSessions((current) => offset === 0 ? result.sessions : [...(current ?? []), ...result.sessions]);
      setAgentTotal(result.total);
      setAgentListError(null);
    } catch (err) {
      setAgentListError(err instanceof AgentApiError ? err.message : '通用会话列表加载失败');
    } finally {
      setAgentListLoading(false);
    }
  }, [agentSearchQuery]);

  useEffect(() => {
    if (view === 'agent') void refreshAgentSessions();
    // 仅在进入视图时加载；搜索与分页由对应操作触发。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view]);

  const prevAgentSelected = useRef(selectedAgentId);
  useEffect(() => {
    const idChanged = prevAgentSelected.current !== selectedAgentId;
    prevAgentSelected.current = selectedAgentId;
    if (!selectedAgentId) {
      setAgentDetail(null);
      setAgentError(null);
      return;
    }
    if (idChanged) {
      setAgentDetail(null);
      setAgentError(null);
    }
    let cancelled = false;
    getAgentSession(selectedAgentId)
      .then((data) => {
        if (!cancelled) setAgentDetail(data);
      })
      .catch((err) => {
        if (!cancelled) {
          setAgentError(err instanceof AgentApiError ? err.message : '通用会话加载失败');
        }
      });
    return () => {
      cancelled = true;
    };
  }, [selectedAgentId, agentDetailTick]);

  const refreshAgentDetail = useCallback(() => setAgentDetailTick((tick) => tick + 1), []);

  const handleAgentSearch = useCallback(
    (query: string) => {
      setAgentSearchQuery(query);
      void refreshAgentSessions(0, query);
    },
    [refreshAgentSessions],
  );

  const conversationItems = useMemo(() => {
    // 无需求原文时按创建日期命名；同日多条依次编号，避免成排同名条目。
    const perDay = new Map<string, number>();
    return (scans ?? []).map((scan) => {
      const created = new Date(scan.created_at);
      const dayKey = `${created.getFullYear()}-${created.getMonth()}-${created.getDate()}`;
      const seq = (perDay.get(dayKey) ?? 0) + 1;
      perDay.set(dayKey, seq);
      const dayLabel = `${created.getMonth() + 1}/${created.getDate()} 的审查`;
      return {
        key: scan.id,
        label: scan.goal || (seq > 1 ? `${dayLabel} ·${seq}` : dayLabel),
        timestamp: created.getTime(),
        status: scan.import_status,
        kind: 'scan' as const,
      };
    });
  }, [scans]);

  const agentItems = useMemo<SidebarItem[]>(() => (agentSessions ?? []).map((session) => ({
    key: session.id,
    label: session.title || '未命名对话',
    timestamp: new Date(session.updated_at).getTime(),
    kind: 'agent',
  })), [agentSessions]);

  const isAgentView = view === 'agent';
  const sidebarItems = isAgentView ? agentItems : conversationItems;
  const sidebarTotal = isAgentView ? agentTotal : total;
  const hasHistory = view === 'chat' || isAgentView;
  const historyCollapsed = collapsed || !hasHistory;
  const railWidth = railExpanded ? layoutTokens.expandedRailWidth : layoutTokens.railWidth;
  const siderWidth = railWidth + (historyCollapsed ? 0 : layoutTokens.sidebarWidth);
  const toggleHistory = () => setCollapsed((value) => !value);

  return (
    <XProvider locale={zhCN} theme={mode === 'dark' ? darkTheme : lightTheme}>
      <AntApp>
        <Layout hasSider className={`ms-shell${railExpanded ? ' ms-shell--rail-expanded' : ''}${narrow && !historyCollapsed ? ' ms-shell--history-open' : ''}`}>
          {narrow && !historyCollapsed && (
            <button type="button" className="ms-history-backdrop" aria-label="关闭会话栏" onClick={toggleHistory} tabIndex={-1} />
          )}
          <Layout.Sider
            collapsed={false}
            trigger={null}
            width={siderWidth}
            className="ms-sider"
          >
            <HistorySidebar
              view={view}
              onViewChange={setView}
              collapsed={historyCollapsed}
              railExpanded={railExpanded}
              onToggleRail={() => setRailExpanded((value) => !value)}
              onToggle={toggleHistory}
              items={sidebarItems}
              selectedKey={(isAgentView ? selectedAgentId : selectedId) ?? undefined}
              onSelect={(id) => {
                (isAgentView ? selectAgent : selectScan)(id);
                if (narrow) setCollapsed(true);
              }}
              onNewScan={startNewScan}
              onNewAgent={startNewAgent}
              onSearch={isAgentView ? handleAgentSearch : handleSearch}
              mode={mode}
              themePref={themePref}
              onThemePref={setThemePref}
              onOpenSettings={() => setSettingsOpen(true)}
              searchShortcutEnabled={!settingsOpen}
              sidebarStyle={sidebarStyle}
              listError={isAgentView ? agentListError : listError}
              onRetryList={() => void (isAgentView ? refreshAgentSessions(0) : refreshScans(0))}
              loading={isAgentView ? agentListLoading : listLoading}
              hasMore={(isAgentView ? agentSessions?.length ?? 0 : scans?.length ?? 0) < sidebarTotal}
              onLoadMore={() => void (isAgentView
                ? refreshAgentSessions(agentSessions?.length ?? 0)
                : refreshScans(scans?.length ?? 0))}
            />
          </Layout.Sider>
          <Layout className="ms-workspace">
            <Layout.Header className={`ms-header${view === 'chat' ? '' : ' ms-header--hidden'}`}>
              {view === 'chat' ? (
                <ScanHeader
                  scan={detail}
                  loading={Boolean(selectedId && !detail && !detailError)}
                  sidebarCollapsed={collapsed}
                  onToggleSidebar={() => setCollapsed((value) => !value)}
                  onOpenSettings={() => setSettingsOpen(true)}
                />
              ) : <span />}
            </Layout.Header>
            <Layout.Content className="ms-content">
              {view === 'chat' && (
                <ChatWorkspace
                  key={`${selectedId ?? 'new'}-${newChatId}`}
                  detail={selectedId ? detail : null}
                  detailError={selectedId ? detailError : null}
                  loading={Boolean(selectedId && !detail && !detailError)}
                  sendKey={sendKey}
                  onSubmitted={(scanId) => {
                    void refreshScans();
                    selectScan(scanId);
                  }}
                  onNewScan={() => {
                    setView('chat');
                    startNewScan();
                  }}
                  onRefreshDetail={refreshDetail}
                />
              )}
              {view === 'agent' && (
                <AgentWorkspace
                  key={`${selectedAgentId ?? 'new'}-${newAgentId}`}
                  detail={selectedAgentId ? agentDetail : null}
                  detailError={selectedAgentId ? agentError : null}
                  loading={Boolean(selectedAgentId && !agentDetail && !agentError)}
                  sendKey={sendKey}
                  onRefresh={refreshAgentDetail}
                  onNew={startNewAgent}
                  onSubmitted={(id) => {
                    void refreshAgentSessions();
                    selectAgent(id);
                  }}
                />
              )}
              {view === 'tasks' && (
                <TasksView
                  onOpenScan={(scanId) => {
                    setView('chat');
                    void refreshScans();
                    selectScan(scanId);
                  }}
                />
              )}
              {view === 'code' && <CodeManager />}
              {view === 'skills' && <SkillManager />}
              {view === 'tools' && <ToolsPanel />}
              {view === 'projects' && <ProjectManager />}
              {view === 'models' && <ModelManager />}
            </Layout.Content>
          </Layout>
        </Layout>
        <SettingsPanel
          open={settingsOpen}
          onClose={() => setSettingsOpen(false)}
          themePref={themePref}
          onThemePref={setThemePref}
          sidebarStyle={sidebarStyle}
          onSidebarStyle={setSidebarStyle}
          fontSize={fontSize}
          onFontSize={setFontSize}
          chatWidth={chatWidth}
          onChatWidth={setChatWidth}
          sendKey={sendKey}
          onSendKey={setSendKey}
        />
      </AntApp>
    </XProvider>
  );
}
