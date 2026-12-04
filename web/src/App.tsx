import { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { App as AntApp, Layout } from 'antd';
import { XProvider } from '@ant-design/x';
import zhCN from 'antd/locale/zh_CN';
import { listScans, getScan, deleteScan, startRun, listProjects, setScanProject, ApiError, type Project, type ScanDetail, type ScanItem } from './api';
import { followUpQueueStorageKey, readFollowUpQueues, writeFollowUpQueues, type QueuedFollowUp } from './followUpQueue';
import { promptTemplatesStorageKey, readPromptTemplates } from './promptTemplates';
import {
  listAgentSessions,
  getAgentSession,
  deleteAgentSession,
  setAgentSessionProject,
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
import type { Scope } from './components/ScopeSelector';
import { ScanHeader } from './components/ScanHeader';
import { ChatWorkspace, type CarriedDraft } from './components/ChatWorkspace';
import { MsLoader } from './components/MsLoader';
import type { ReportTab } from './components/ReportSwitcher';
import type { SendKey, SettingsSection, SidebarStyle } from './components/SettingsPanel';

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
  }, [selectScan]);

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
        if (!cancelled) {
          setDetail(data);
          setDetailError(null);
        }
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

  // 跨会话待发送续审队列：按 scanId 持久化到 localStorage，切走或离开页面后
  // 仍在后台监控队列所属扫描的运行状态；服务端确认受理并拿到 run_id 后才从队列移除。
  const [queuedByScan, setQueuedByScan] = useState<Record<string, QueuedFollowUp[]>>(readFollowUpQueues);
  const [dispatchingQueueIds, setDispatchingQueueIds] = useState<Record<string, string>>({});
  const queuedByScanRef = useRef(queuedByScan);
  queuedByScanRef.current = queuedByScan;
  const dispatchingScansRef = useRef(new Set<string>());
  const retryAtRef = useRef(new Map<string, number>());

  const updateScanQueue = useCallback((scanId: string, updater: (prev: QueuedFollowUp[]) => QueuedFollowUp[]) => {
    setQueuedByScan((map) => {
      const current = map[scanId] ?? [];
      const nextList = updater(current);
      const nextMap = { ...map };
      if (nextList.length === 0) delete nextMap[scanId];
      else nextMap[scanId] = nextList;
      writeFollowUpQueues(nextMap);
      return nextMap;
    });
  }, []);

  const enqueueFollowUp = useCallback((scanId: string, item: Omit<QueuedFollowUp, 'id' | 'idempotencyKey'>) => {
    const entry: QueuedFollowUp = {
      id: crypto.randomUUID(),
      idempotencyKey: crypto.randomUUID(),
      ...item,
    };
    retryAtRef.current.delete(scanId);
    updateScanQueue(scanId, (prev) => [...prev, entry]);
  }, [updateScanQueue]);

  const removeQueuedFollowUp = useCallback((scanId: string, itemId: string) => {
    updateScanQueue(scanId, (prev) => {
      if (dispatchingScansRef.current.has(scanId) && prev[0]?.id === itemId) return prev;
      return prev.filter((item) => item.id !== itemId);
    });
  }, [updateScanQueue]);

  const clearQueuedFollowUps = useCallback((scanId: string) => {
    updateScanQueue(scanId, (prev) => (
      dispatchingScansRef.current.has(scanId) && prev[0] ? [prev[0]] : []
    ));
  }, [updateScanQueue]);

  const retryQueuedFollowUp = useCallback((scanId: string, itemId: string) => {
    retryAtRef.current.delete(scanId);
    updateScanQueue(scanId, (prev) => prev.map((item) => (
      item.id === itemId
        ? { ...item, error: undefined, idempotencyKey: crypto.randomUUID() }
        : item
    )));
  }, [updateScanQueue]);

  // 通用会话与审查会话同属统一列表：首屏一并加载，搜索与分页由操作触发。
  const refreshAgentSessions = useCallback(async (offset = 0, query = agentSearchQuery) => {
    setAgentListLoading(true);
    try {
      const result = await listAgentSessions(offset, query);
      setAgentSessions((current) => offset === 0 ? result.sessions : [...(current ?? []), ...result.sessions]);
      setAgentTotal(result.total);
      setAgentListError(null);
    } catch (err) {
      setAgentListError(err instanceof ApiError ? err.message : '通用会话列表加载失败');
    } finally {
      setAgentListLoading(false);
    }
  }, [agentSearchQuery]);

  useEffect(() => {
    void refreshAgentSessions();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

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
          setAgentError(err instanceof ApiError ? err.message : '通用会话加载失败');
        }
      });
    return () => {
      cancelled = true;
    };
  }, [selectedAgentId, agentDetailTick]);

  const refreshAgentDetail = useCallback(() => setAgentDetailTick((tick) => tick + 1), []);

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

  const tryDispatchScanQueue = useCallback(async (scan: ScanDetail) => {
    const scanId = scan.id;
    if (scan.import_status !== 'ready') return;
    if (scan.runs.some((run) => run.status === 'running' || run.status === 'paused')) return;
    if (dispatchingScansRef.current.has(scanId)) return;
    if ((retryAtRef.current.get(scanId) ?? 0) > Date.now()) return;

    const list = queuedByScanRef.current[scanId] ?? [];
    const head = list[0];
    if (!head || head.error) return;

    const dispatch = async () => {
      const latestMap = readFollowUpQueues();
      const latestHead = (latestMap[scanId] ?? [])[0];
      if (!latestHead || latestHead.id !== head.id || latestHead.error) {
        setQueuedByScan(latestMap);
        return;
      }
      dispatchingScansRef.current.add(scanId);
      setDispatchingQueueIds((prev) => ({ ...prev, [scanId]: latestHead.id }));
      try {
        // 服务端确认受理（202 + run_id）后才从本地队列移除，避免请求未到达时丢失。
        await startRun(scanId, latestHead.focus, latestHead.idempotencyKey, latestHead.skillIds, latestHead.carryContext);
        retryAtRef.current.delete(scanId);
        updateScanQueue(scanId, (prev) => prev.filter((item) => item.id !== latestHead.id));
        void refreshScans();
        if (prevSelected.current === scanId) {
          setSelectedRunId(null);
          refreshDetail();
        }
      } catch (err) {
        if (err instanceof ApiError && err.status === 404) {
          updateScanQueue(scanId, () => []);
        } else if (err instanceof ApiError && err.code === 'run_in_progress') {
          retryAtRef.current.set(scanId, Date.now() + 2000);
        } else if (err instanceof ApiError && err.status >= 400 && err.status < 500) {
          // 服务端明确拒绝（如已删技能导致 invalid_skills、参数超限或提交键冲突）：
          // 保留条目并写入错误原因，暂停自动重试，交由用户填回编辑或手动重试。
          const reason = err.message || `续审提交被拒绝（HTTP ${err.status}）`;
          updateScanQueue(scanId, (prev) => prev.map((item) => (
            item.id === latestHead.id ? { ...item, error: reason } : item
          )));
        } else {
          retryAtRef.current.set(scanId, Date.now() + 5000);
        }
      } finally {
        dispatchingScansRef.current.delete(scanId);
        setDispatchingQueueIds((prev) => {
          if (!(scanId in prev)) return prev;
          const next = { ...prev };
          delete next[scanId];
          return next;
        });
      }
    };

    if (typeof navigator !== 'undefined' && navigator.locks) {
      await navigator.locks.request(
        `minisca-dispatch-${scanId}`,
        { ifAvailable: true },
        async (lock) => {
          if (!lock) return;
          await dispatch();
        },
      );
      return;
    }
    await dispatch();
  }, [refreshDetail, refreshScans, updateScanQueue]);

  useEffect(() => {
    if (!detail) return;
    if ((queuedByScan[detail.id]?.length ?? 0) === 0) return;
    void tryDispatchScanQueue(detail);
  }, [detail, queuedByScan, tryDispatchScanQueue]);

  const queuedScanIds = useMemo(
    () => Object.keys(queuedByScan).filter((id) => (queuedByScan[id]?.length ?? 0) > 0),
    [queuedByScan],
  );

  useEffect(() => {
    if (queuedScanIds.length === 0) return;
    let disposed = false;

    const checkBackground = async () => {
      for (const scanId of queuedScanIds) {
        if (disposed) break;
        if (dispatchingScansRef.current.has(scanId)) continue;
        if ((retryAtRef.current.get(scanId) ?? 0) > Date.now()) continue;
        if (queuedByScanRef.current[scanId]?.[0]?.error) continue;
        // 当前页面正在展示并订阅该会话 SSE 时，运行中阶段无需重复轮询详情。
        if (
          view === 'chat' &&
          !selectedAgentId &&
          prevSelected.current === scanId &&
          detail?.id === scanId &&
          detail.runs.some((run) => run.status === 'running' || run.status === 'paused')
        ) {
          continue;
        }
        try {
          const scan = await getScan(scanId);
          if (!disposed) await tryDispatchScanQueue(scan);
        } catch (err) {
          if (err instanceof ApiError && err.status === 404) {
            updateScanQueue(scanId, () => []);
          }
        }
      }
    };

    void checkBackground();
    const timer = window.setInterval(() => {
      void checkBackground();
    }, 2500);
    return () => {
      disposed = true;
      window.clearInterval(timer);
    };
  }, [queuedScanIds, view, selectedAgentId, detail, tryDispatchScanQueue, updateScanQueue]);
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
