import { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { App as AntApp, Layout } from 'antd';
import { XProvider } from '@ant-design/x';
import zhCN from 'antd/locale/zh_CN';
import { listScans, getScan, deleteScan, listProjects, setScanProject, type Project, type ScanDetail, type ScanItem } from './api';
import {
  listAgentSessions,
  getAgentSession,
  deleteAgentSession,
  setAgentSessionProject,
  type AgentDetail,
  type AgentSession,
} from './agentApi';
import { followUpQueueStorageKey, readFollowUpQueues } from './followUpQueue';
import { promptTemplatesStorageKey, readPromptTemplates } from './promptTemplates';
import { darkTheme, lightTheme, layoutTokens, type ThemeMode } from './theme';
import { usePreferences } from './hooks/usePreferences';
import { usePagedList } from './hooks/usePagedList';
import { useSelectedDetail } from './hooks/useSelectedDetail';
import { useFollowUpQueue } from './hooks/useFollowUpQueue';
import { HistorySidebar, type SidebarItem } from './components/HistorySidebar';
import type { Scope } from './components/ScopeSelector';
import { ScanHeader } from './components/ScanHeader';
import { ChatWorkspace, type CarriedDraft } from './components/ChatWorkspace';
import { MsLoader } from './components/MsLoader';
import type { ReportTab } from './components/ReportSwitcher';
import type { SettingsSection } from './components/SettingsPanel';

const AgentWorkspace = lazy(() => import('./components/AgentWorkspace').then((m) => ({ default: m.AgentWorkspace })));
const CodeManager = lazy(() => import('./components/CodeManager').then((m) => ({ default: m.CodeManager })));
const FindingsView = lazy(() => import('./components/FindingsView').then((m) => ({ default: m.FindingsView })));
const TasksView = lazy(() => import('./components/TasksView').then((m) => ({ default: m.TasksView })));
const SkillManager = lazy(() => import('./components/SkillManager').then((m) => ({ default: m.SkillManager })));
const PromptTemplateManager = lazy(() => import('./components/PromptTemplateManager').then((m) => ({ default: m.PromptTemplateManager })));
const ProjectManager = lazy(() => import('./components/ProjectManager').then((m) => ({ default: m.ProjectManager })));
const ModelManager = lazy(() => import('./components/ModelManager').then((m) => ({ default: m.ModelManager })));
const SettingsPanel = lazy(() => import('./components/SettingsPanel').then((m) => ({ default: m.SettingsPanel })));

export type ThemePref = 'system' | ThemeMode;

export type WorkspaceView = 'chat' | 'findings' | 'tasks' | 'code' | 'skills' | 'prompts' | 'projects' | 'models';

export default function App() {
  const [selectedId, setSelectedId] = useState<string | null>(
    () => new URLSearchParams(location.search).get('scan'),
  );
  const [selectedAgentId, setSelectedAgentId] = useState<string | null>(
    () => new URLSearchParams(location.search).get('agent'),
  );
  // 项目与范围：范围选择决定新会话归属，项目列表供侧栏分组与移动会话使用。
  const [projects, setProjects] = useState<Project[]>([]);
  const [scope, setScope] = useState<Scope>('personal');

  useEffect(() => {
    let cancelled = false;
    listProjects()
      .then((result) => {
        if (!cancelled) setProjects(result.projects);
      })
      .catch(() => {
        // 项目列表加载失败不阻塞会话功能；侧栏按「个人会话」展示，移动菜单为空。
      });
    return () => {
      cancelled = true;
    };
  }, []);
  const [narrow, setNarrow] = useState(() => matchMedia('(max-width: 1000px)').matches);
  const [collapsed, setCollapsed] = useState(narrow);
  const [railExpanded, setRailExpanded] = useState(false);
  const [view, setView] = useState<WorkspaceView>('chat');
  const [promptTemplates, setPromptTemplates] = useState(readPromptTemplates);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [settingsSection, setSettingsSection] = useState<SettingsSection>('appearance');
  const openSettings = useCallback((section: SettingsSection = 'appearance') => {
    setSettingsSection(section);
    setSettingsOpen(true);
  }, []);
  const [newChatId, setNewChatId] = useState(0);
  const newAgentId = 0;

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
    const onStorage = (event: StorageEvent) => {
      if (event.key === followUpQueueStorageKey) {
        setQueuedByScan(readFollowUpQueues());
      } else if (event.key === promptTemplatesStorageKey) {
        setPromptTemplates(readPromptTemplates());
      }
    };
    narrow.addEventListener('change', onResize);
    window.addEventListener('popstate', onNavigate);
    window.addEventListener('storage', onStorage);
    return () => {
      narrow.removeEventListener('change', onResize);
      window.removeEventListener('popstate', onNavigate);
      window.removeEventListener('storage', onStorage);
    };
  }, []);

  const [selectedRunId, setSelectedRunId] = useState<string | null>(null);
  const [canvasOpen, setCanvasOpen] = useState(true);
  const [canvasTab, setCanvasTab] = useState<ReportTab>('list');
  const [canvasFocusSignal, setCanvasFocusSignal] = useState(0);
  const [carriedDraft, setCarriedDraft] = useState<CarriedDraft | null>(null);

  const selectScan = useCallback((id: string | null, runId?: string | null) => {
    const url = new URL(location.href);
    if (url.searchParams.get('scan') !== id || url.searchParams.has('agent')) {
      if (id) url.searchParams.set('scan', id);
      else url.searchParams.delete('scan');
      url.searchParams.delete('agent');
      history.pushState(null, '', url);
    }
    setSelectedId(id);
    setSelectedAgentId(null);
    setSelectedRunId(runId ?? null);
    setCanvasTab('list');
    setCanvasOpen(true);
    if (id && window.innerWidth < 1360) {
      setCollapsed(true);
    }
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

  // 合一工作台的「新建」：清空两类会话选中，回到统一欢迎态。
  const startNewSession = useCallback(() => {
    setNewChatId((value) => value + 1);
    selectScan(null);
    setView('chat');
  }, [selectScan]);

  const { mode, themePref, setThemePref, fontSize, setFontSize, chatWidth, setChatWidth, sidebarStyle, setSidebarStyle, sendKey, setSendKey } = usePreferences();

  // 通用会话与审查会话同属统一列表：首屏一并加载，搜索与分页由操作触发。
  const {
    items: scans,
    error: listError,
    loading: listLoading,
    total,
    refresh: refreshScans,
    setSearchQuery,
  } = usePagedList<ScanItem>({
    fetcher: (offset, query) => listScans(offset, query).then((result) => ({ items: result.scans, total: result.total })),
    errorMessage: '会话列表加载失败',
  });

  const prevSelected = useRef(selectedId);
  const { detail, detailError, refresh: refreshDetail } = useSelectedDetail<ScanDetail>({
    selectedId,
    prevSelected,
    load: getScan,
    loadErrorMessage: '会话详情加载失败',
    clearErrorOnSuccess: true,
  });

  const {
    queuedByScan,
    dispatchingQueueIds,
    setQueuedByScan,
    updateScanQueue,
    enqueueFollowUp,
    removeQueuedFollowUp,
    clearQueuedFollowUps,
    retryQueuedFollowUp,
  } = useFollowUpQueue({
    view,
    selectedAgentId,
    detail,
    prevSelected,
    refreshScans,
    refreshDetail,
    setSelectedRunId,
  });

  const {
    items: agentSessions,
    error: agentListError,
    loading: agentListLoading,
    total: agentTotal,
    refresh: refreshAgentSessions,
    setSearchQuery: setAgentSearchQuery,
  } = usePagedList<AgentSession>({
    fetcher: (offset, query) => listAgentSessions(offset, query).then((result) => ({ items: result.sessions, total: result.total })),
    errorMessage: '通用会话列表加载失败',
  });

  const prevAgentSelected = useRef(selectedAgentId);
  const { detail: agentDetail, detailError: agentError, refresh: refreshAgentDetail } = useSelectedDetail<AgentDetail>({
    selectedId: selectedAgentId,
    prevSelected: prevAgentSelected,
    load: getAgentSession,
    loadErrorMessage: '通用会话加载失败',
    clearErrorOnSuccess: false,
  });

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
        projectId: scan.project_id,
        running: scan.running,
        paused: scan.paused,
        pendingVerdicts: scan.pending_verdicts,
      };
    });
  }, [scans]);

  const agentItems = useMemo<SidebarItem[]>(() => (agentSessions ?? []).map((session) => ({
    key: session.id,
    label: session.title || '未命名对话',
    timestamp: new Date(session.updated_at).getTime(),
    kind: 'agent',
    projectId: session.project_id ?? undefined,
  })), [agentSessions]);

  // 统一会话列表：审查会话与通用对话混排，按时间倒序；侧栏范围分组按
  // projectId 归组，与 kind 无关。行内图标由 kind 区分（LoopForge 式合一工作台）。
  const sidebarItems = useMemo(
    () => [...conversationItems, ...agentItems].sort((a, b) => b.timestamp - a.timestamp),
    [conversationItems, agentItems],
  );
  // 会话归属移动：成功后刷新对应列表；目标为 null 表示移出项目回到个人。
  // 失败向上抛给侧栏，由界面层向用户说明原因。
  const moveToProject = useCallback(async (item: SidebarItem, projectId: string | null) => {
    if (item.kind === 'agent') {
      await setAgentSessionProject(item.key, projectId ?? '');
      void refreshAgentSessions(0);
    } else {
      await setScanProject(item.key, projectId ?? '');
      void refreshScans(0);
    }
  }, [refreshAgentSessions, refreshScans]);

  // 删除会话：成功后从当前列表刷新；若恰好正在查看该会话则退回欢迎态。
  const deleteSession = useCallback(async (item: SidebarItem) => {
    if (item.kind === 'agent') {
      await deleteAgentSession(item.key);
      if (selectedAgentId === item.key) selectScan(null);
      void refreshAgentSessions(0);
    } else {
      await deleteScan(item.key);
      updateScanQueue(item.key, () => []);
      if (selectedId === item.key) selectScan(null);
      void refreshScans(0);
    }
  }, [refreshAgentSessions, refreshScans, selectScan, selectedAgentId, selectedId, updateScanQueue]);
  // 搜索与分页对两类会话同时生效：任一列表还有更多即显示「加载更多」。
  const unifiedSearch = useCallback((query: string) => {
    setSearchQuery(query);
    setAgentSearchQuery(query);
    void refreshScans(0, query);
    void refreshAgentSessions(0, query);
  }, [refreshScans, refreshAgentSessions]);
  const hasMoreSessions = (scans?.length ?? 0) < total || (agentSessions?.length ?? 0) < agentTotal;
  const loadMoreSessions = useCallback(() => {
    void refreshScans(scans?.length ?? 0);
    void refreshAgentSessions(agentSessions?.length ?? 0);
  }, [refreshScans, refreshAgentSessions, scans, agentSessions]);
  const listBusy = listLoading || agentListLoading;
  const readyScans = useMemo(
    () => (scans ?? []).filter((item) => item.import_status === 'ready'),
    [scans],
  );
  const openScanFromView = useCallback((scanId: string, runId?: string) => {
    setView('chat');
    void refreshScans();
    selectScan(scanId, runId ?? null);
  }, [refreshScans, selectScan]);
  const hasHistory = view === 'chat';
  const historyCollapsed = collapsed || !hasHistory;
  const railWidth = railExpanded ? layoutTokens.expandedRailWidth : layoutTokens.railWidth;
  const siderWidth = railWidth + (historyCollapsed ? 0 : layoutTokens.sidebarWidth);
  const toggleHistory = () => setCollapsed((value) => !value);

  return (
    <XProvider locale={zhCN} theme={mode === 'dark' ? darkTheme : lightTheme} autoInsertSpaceInButton={false}>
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
              selectedKey={(selectedAgentId ?? selectedId) ?? undefined}
              onSelect={(item) => {
                (item.kind === 'agent' ? selectAgent : selectScan)(item.key);
                if (narrow) setCollapsed(true);
              }}
              onNewSession={startNewSession}
              projects={projects}
              onMoveToProject={moveToProject}
              onDeleteSession={deleteSession}
              onSearch={unifiedSearch}
              mode={mode}
              themePref={themePref}
              onThemePref={setThemePref}
              onOpenSettings={() => openSettings('appearance')}
              searchShortcutEnabled={!settingsOpen}
              sidebarStyle={sidebarStyle}
              listError={listError ?? agentListError}
              onRetryList={() => {
                void refreshScans(0);
                void refreshAgentSessions(0);
              }}
              loading={listBusy}
              hasMore={hasMoreSessions}
              onLoadMore={loadMoreSessions}
            />
          </Layout.Sider>
          <Layout className="ms-workspace">
            <Layout.Header className={`ms-header${view === 'chat' ? '' : ' ms-header--hidden'}`}>
              {view === 'chat' ? (
                <ScanHeader
                  scan={detail}
                  agentSession={selectedAgentId ? agentDetail?.session ?? null : null}
                  loading={Boolean((selectedId || selectedAgentId) && !detail && !detailError && !agentDetail && !agentError)}
                  sidebarCollapsed={collapsed}
                  onToggleSidebar={() => setCollapsed((value) => !value)}
                  onOpenSettings={() => setSettingsOpen(true)}
                  selectedRunId={selectedRunId}
                  onSelectRun={(runId) => {
                    setSelectedRunId(runId);
                    setCanvasOpen(true);
                  }}
                  canvasOpen={canvasOpen}
                  onToggleCanvas={() => setCanvasOpen((open) => !open)}
                  onOpenSnapshotFiles={() => {
                    setCanvasOpen(true);
                    setCanvasTab('code');
                    setCanvasFocusSignal((n) => n + 1);
                  }}
                  onRescanSubmitted={(scanId) => {
                    void refreshScans();
                    selectScan(scanId);
                  }}
                />
              ) : <span />}
            </Layout.Header>
            <Layout.Content className="ms-content">
              <Suspense fallback={<div style={{ padding: 32, display: 'flex', justifyContent: 'center' }}><MsLoader kind="ring" label="页面模块加载中" /></div>}>
                {view === 'chat' && selectedAgentId && (
                  <AgentWorkspace
                    key={`agent-${selectedAgentId}-${newAgentId}`}
                    detail={agentDetail}
                    detailError={agentError}
                    loading={Boolean(!agentDetail && !agentError)}
                    sendKey={sendKey}
                    promptTemplates={promptTemplates}
                    projects={projects}
                    onRefresh={refreshAgentDetail}
                    onNew={startNewSession}
                  />
                )}
                {view === 'chat' && !selectedAgentId && (
                  <ChatWorkspace
                    key={`${selectedId ?? 'new'}-${newChatId}`}
                    detail={selectedId ? detail : null}
                    detailError={selectedId ? detailError : null}
                    loading={Boolean(selectedId && !detail && !detailError)}
                    sendKey={sendKey}
                    promptTemplates={promptTemplates}
                    scope={scope}
                    onScopeChange={setScope}
                    projects={projects}
                    readyScans={readyScans}
                    onSelectScan={selectScan}
                    selectedRunId={selectedRunId}
                    onSelectRunId={setSelectedRunId}
                    canvasOpen={canvasOpen}
                    onCanvasOpenChange={setCanvasOpen}
                    canvasTab={canvasTab}
                    onCanvasTabChange={setCanvasTab}
                    canvasFocusSignal={canvasFocusSignal}
                    carriedDraft={carriedDraft}
                    onConsumeCarriedDraft={() => setCarriedDraft(null)}
                    onSubmitted={(scanId, carry) => {
                      if (carry) {
                        setCarriedDraft({ scanId, prompt: carry.prompt, skillIds: carry.skillIds });
                      }
                      void refreshScans();
                      selectScan(scanId);
                    }}
                    onAgentSubmitted={(id) => {
                      void refreshAgentSessions();
                      selectAgent(id);
                    }}
                    onNewScan={startNewSession}
                    onRefreshDetail={refreshDetail}
                    onRefreshScans={() => void refreshScans(0)}
                    onOpenTools={() => openSettings('tools')}
                    queuedFollowUps={selectedId ? (queuedByScan[selectedId] ?? []) : []}
                    dispatchingQueueId={selectedId ? dispatchingQueueIds[selectedId] : undefined}
                    onEnqueueFollowUp={enqueueFollowUp}
                    onRemoveQueuedFollowUp={removeQueuedFollowUp}
                    onRetryQueuedFollowUp={retryQueuedFollowUp}
                    onClearQueuedFollowUps={clearQueuedFollowUps}
                  />
                )}
                {view === 'findings' && (
                  <FindingsView projects={projects} onOpenScan={openScanFromView} />
                )}
                {view === 'tasks' && (
                  <TasksView
                    onOpenScan={openScanFromView}
                    onDeletedScan={(scanId) => {
                      updateScanQueue(scanId, () => []);
                      if (selectedId === scanId) selectScan(null);
                      void refreshScans(0);
                    }}
                  />
                )}
                {view === 'code' && <CodeManager />}
                {view === 'skills' && <SkillManager />}
                {view === 'prompts' && (
                  <PromptTemplateManager templates={promptTemplates} onChange={(templates) => {
                    localStorage.setItem(promptTemplatesStorageKey, JSON.stringify(templates));
                    setPromptTemplates(templates);
                  }} />
                )}
                {view === 'projects' && <ProjectManager />}
                {view === 'models' && <ModelManager onOpenScan={openScanFromView} />}
              </Suspense>
            </Layout.Content>
          </Layout>
        </Layout>
        {settingsOpen && (
          <Suspense fallback={null}>
            <SettingsPanel
              open={settingsOpen}
              onClose={() => setSettingsOpen(false)}
              initialSection={settingsSection}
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
          </Suspense>
        )}
      </AntApp>
    </XProvider>
  );
}
