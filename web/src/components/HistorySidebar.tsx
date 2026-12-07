import { useEffect, useMemo, useRef, useState } from 'react';
import { App as AntApp, Button, Dropdown, Input, Segmented, Tooltip } from 'antd';
import type { InputRef, MenuProps } from 'antd';
import {
  AppstoreOutlined,
  BugOutlined,
  BulbOutlined,
  CaretRightOutlined,
  CodeOutlined,
  DeleteOutlined,
  EllipsisOutlined,
  FileZipOutlined,
  FolderOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  MessageOutlined,
  MoonOutlined,
  PlusOutlined,
  PushpinFilled,
  PushpinOutlined,
  ReloadOutlined,
  RobotOutlined,
  SafetyCertificateOutlined,
  SearchOutlined,
  SettingOutlined,
  SunOutlined,
  ThunderboltOutlined,
  UnorderedListOutlined,
  UserOutlined,
} from '@ant-design/icons';
import type { WorkspaceView } from '../App';
import type { ReactNode } from 'react';
import type { ThemePref } from '../App';
import type { Project, ScanItem } from '../api';
import type { ThemeMode } from '../theme';
import type { SidebarStyle } from './SettingsPanel';
import { formatTime, groupKeyOf, groupLabels, type HistoryGroup } from '../format';
import { agentSessionView, importStatusView, runStatusViewMap, type StatusView } from '../status';
import { StatusDot } from './StatusChip';

export interface SidebarItem {
  key: string;
  label: string;
  timestamp: number;
  kind: 'scan' | 'agent';
  status?: ScanItem['import_status'];
  projectId?: string;
  running?: boolean;
  paused?: boolean;
  pendingVerdicts?: number;
}

interface HistorySidebarProps {
  view: WorkspaceView;
  onViewChange: (view: WorkspaceView) => void;
  collapsed: boolean;
  railExpanded: boolean;
  onToggleRail: () => void;
  onToggle: () => void;
  items: SidebarItem[];
  selectedKey?: string;
  onSelect: (item: SidebarItem) => void;
  onNewSession: () => void;
  projects: Project[];
  /** 移动会话归属；projectId 为 null 表示移出项目回到个人。失败时 reject，由本组件提示。 */
  onMoveToProject: (item: SidebarItem, projectId: string | null) => Promise<void>;
  /** 删除会话（审查会话或通用会话）。失败时 reject，由本组件提示。 */
  onDeleteSession?: (item: SidebarItem) => Promise<void>;
  onSearch: (query: string) => void;
  mode: ThemeMode;
  themePref: ThemePref;
  onThemePref: (pref: ThemePref) => void;
  onOpenSettings: () => void;
  /** false 时不注册全局快捷键（如设置窗口打开期间，避免焦点穿透到背景页面）。 */
  searchShortcutEnabled: boolean;
  sidebarStyle: SidebarStyle;
  listError: string | null;
  onRetryList: () => void;
  loading: boolean;
  hasMore: boolean;
  onLoadMore: () => void;
}

type KindFilter = 'all' | 'scan' | 'agent';
type StatusFilter = 'all' | 'pending' | 'running';

const groupOrder: HistoryGroup[] = ['today', 'yesterday', 'week', 'earlier'];
const isMac = /Mac|iPhone|iPad/.test(navigator.platform);
const GROUP_PREVIEW = 6;
const PINNED_STORAGE_KEY = 'ms-sb-pinned-sessions';

function sidebarTime(timestamp: number) {
  const date = new Date(timestamp);
  const today = date.toDateString() === new Date().toDateString();
  if (today) {
    return date.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false });
  }
  return `${date.getMonth() + 1}/${date.getDate()}`;
}

function rowStatusView(item: SidebarItem): StatusView {
  if (item.kind === 'agent') return agentSessionView;
  if (item.running) return runStatusViewMap.running;
  if (item.paused) return runStatusViewMap.paused;
  return importStatusView[item.status ?? 'ready'];
}

function emptyHistoryText(query: string, kindFilter: KindFilter, statusFilter: StatusFilter): string {
  if (query) return `没有匹配“${query}”的会话`;
  if (statusFilter === 'pending') return '当前没有待审核漏洞的审查';
  if (statusFilter === 'running') return '当前没有进行中的审查';
  if (kindFilter === 'scan') return '还没有源码审查会话';
  if (kindFilter === 'agent') return '还没有通用对话';
  return '还没有会话';
}

const viewGroups: Array<{ label: string; items: Array<{ key: WorkspaceView; label: string; icon: ReactNode }> }> = [
  {
    label: '工作台',
    items: [
      { key: 'chat', label: '代码审查', icon: <SafetyCertificateOutlined /> },
      { key: 'findings', label: '漏洞台账', icon: <BugOutlined /> },
      { key: 'tasks', label: '审查记录', icon: <UnorderedListOutlined /> },
    ],
  },
  {
    label: '配置',
    items: [
      { key: 'code', label: '代码包', icon: <CodeOutlined /> },
      { key: 'skills', label: '审查技能', icon: <ThunderboltOutlined /> },
      { key: 'prompts', label: '提示词模板', icon: <BulbOutlined /> },
      { key: 'projects', label: '项目', icon: <AppstoreOutlined /> },
      { key: 'models', label: '模型与用量', icon: <RobotOutlined /> },
    ],
  },
];

export function HistorySidebar({
  view,
  onViewChange,
  collapsed,
  railExpanded,
  onToggleRail,
  onToggle,
  items,
  selectedKey,
  onSelect,
  onNewSession,
  projects,
  onMoveToProject,
  onDeleteSession,
  onSearch,
  mode,
  themePref,
  onThemePref,
  onOpenSettings,
  searchShortcutEnabled,
  sidebarStyle,
  listError,
  onRetryList,
  loading,
  hasMore,
  onLoadMore,
}: HistorySidebarProps) {
  const newLabel = '新建审查';
  const { message, modal } = AntApp.useApp();
  const [query, setQuery] = useState('');
  const [kindFilter, setKindFilter] = useState<KindFilter>('all');
  const [statusFilter, setStatusFilter] = useState<StatusFilter>('all');
  const [pinnedKeys, setPinnedKeys] = useState<string[]>(() => {
    try {
      const saved = JSON.parse(localStorage.getItem(PINNED_STORAGE_KEY) ?? '[]');
      return Array.isArray(saved) ? saved.filter((id): id is string => typeof id === 'string') : [];
    } catch {
      return [];
    }
  });
  const togglePin = (key: string) => {
    setPinnedKeys((current) => {
      const next = current.includes(key)
        ? current.filter((item) => item !== key)
        : [key, ...current];
      localStorage.setItem(PINNED_STORAGE_KEY, JSON.stringify(next));
      return next;
    });
  };
  const pinnedSet = useMemo(() => new Set(pinnedKeys), [pinnedKeys]);
  const [focusSearch, setFocusSearch] = useState(false);
  const searchRef = useRef<InputRef>(null);
  const timer = useRef<number>(0);
  const collapsedRef = useRef(collapsed);
  collapsedRef.current = collapsed;
  const toggleRef = useRef(onToggle);
  toggleRef.current = onToggle;

  const mounted = useRef(false);
  useEffect(() => {
    window.clearTimeout(timer.current);
    if (!mounted.current) {
      mounted.current = true;
      return;
    }
    if (query === '') {
      onSearch('');
      return;
    }
    timer.current = window.setTimeout(() => onSearch(query), 300);
    return () => window.clearTimeout(timer.current);
  }, [query, onSearch]);

  useEffect(() => {
    if (!searchShortcutEnabled) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key.toLowerCase() !== 'k' || !(event.ctrlKey || event.metaKey)) return;
      event.preventDefault();
      if (collapsedRef.current) toggleRef.current();
      setFocusSearch(true);
    };
    document.addEventListener('keydown', onKeyDown);
    return () => document.removeEventListener('keydown', onKeyDown);
  }, [searchShortcutEnabled]);

  useEffect(() => {
    if (focusSearch && !collapsed) {
      searchRef.current?.focus({ cursor: 'all' });
      setFocusSearch(false);
    }
  }, [focusSearch, collapsed]);

  const counts = useMemo(() => {
    let scan = 0;
    let agent = 0;
    let pending = 0;
    let running = 0;
    for (const item of items) {
      if (item.kind === 'scan') {
        scan++;
        if ((item.pendingVerdicts ?? 0) > 0) pending++;
        if (item.running || item.paused || item.status === 'importing') running++;
      } else {
        agent++;
      }
    }
    return { total: items.length, scan, agent, pending, running };
  }, [items]);

  const filteredItems = useMemo(() => {
    let list = kindFilter === 'all' ? items : items.filter((item) => item.kind === kindFilter);
    if (kindFilter !== 'agent' && statusFilter !== 'all') {
      list = list.filter((item) => {
        if (item.kind !== 'scan') return false;
        if (statusFilter === 'pending') return (item.pendingVerdicts ?? 0) > 0;
        return Boolean(item.running || item.paused || item.status === 'importing');
      });
    }
    return list;
  }, [items, kindFilter, statusFilter]);

  const grouped = useMemo(() => {
    const map = new Map<HistoryGroup, SidebarItem[]>();
    for (const item of filteredItems) {
      const group = groupKeyOf(item.timestamp);
      const bucket = map.get(group) ?? [];
      bucket.push(item);
      map.set(group, bucket);
    }
    return map;
  }, [filteredItems]);

  const pinnedItems = useMemo(() => {
    const byKey = new Map(filteredItems.map((item) => [item.key, item]));
    return pinnedKeys.map((key) => byKey.get(key)).filter((item): item is SidebarItem => Boolean(item));
  }, [filteredItems, pinnedKeys]);

  const scopeGroups = useMemo(() => {
    const personal: SidebarItem[] = [];
    const byProject = new Map<string, SidebarItem[]>();
    for (const item of filteredItems) {
      if (pinnedSet.has(item.key)) continue;
      if (!item.projectId) {
        personal.push(item);
        continue;
      }
      const bucket = byProject.get(item.projectId) ?? [];
      bucket.push(item);
      byProject.set(item.projectId, bucket);
    }
    const order = [
      ...projects.map((project) => ({ id: project.id, label: project.name, isProject: true })),
      ...[...byProject.keys()]
        .filter((id) => !projects.some((project) => project.id === id))
        .map((id) => ({ id, label: `项目 ${id.slice(0, 8)}`, isProject: true })),
    ];
    const groups: Array<{ id: string; label: string; isProject: boolean; items: SidebarItem[] }> = [];
    if (personal.length > 0) groups.push({ id: 'personal', label: '个人会话', isProject: false, items: personal });
    for (const project of order) {
      const bucket = byProject.get(project.id);
      if (bucket && bucket.length > 0) {
        groups.push({ id: project.id, label: project.label, isProject: true, items: bucket });
      }
    }
    return groups;
  }, [filteredItems, projects, pinnedSet]);

  const [collapsedGroups, setCollapsedGroups] = useState<Set<string>>(() => {
    try {
      const saved = JSON.parse(localStorage.getItem('ms-sb-collapsed-groups') ?? '[]');
      return new Set(Array.isArray(saved) ? saved.filter((id): id is string => typeof id === 'string') : []);
    } catch {
      return new Set<string>();
    }
  });
  const [expandedGroups, setExpandedGroups] = useState<Set<string>>(() => new Set());
  const toggleGroup = (id: string) => {
    setCollapsedGroups((current) => {
      const next = new Set(current);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      localStorage.setItem('ms-sb-collapsed-groups', JSON.stringify([...next]));
      return next;
    });
  };
  const showMore = (id: string) => {
    setExpandedGroups((current) => new Set(current).add(id));
  };

  const [menuOpenKey, setMenuOpenKey] = useState<string | null>(null);
  const itemMenu = (item: SidebarItem): MenuProps['items'] => {
    const isPinned = pinnedSet.has(item.key);
    const projectEntries: NonNullable<MenuProps['items']> = [
      ...projects.map((project) => ({
        key: project.id,
        label: `移动到 ${project.name}`,
        disabled: project.id === item.projectId,
      })),
      ...(item.projectId ? [{ key: '__none', label: '移出项目', danger: false }] : []),
    ];
    const entries: NonNullable<MenuProps['items']> = [
      { key: '__pin', label: isPinned ? '取消置顶' : '置顶会话', icon: <PushpinOutlined /> },
    ];
    if (projectEntries.length > 0) {
      entries.push({ type: 'divider' }, ...projectEntries);
    }
    if (onDeleteSession) {
      entries.push({ type: 'divider' });
      entries.push({
        key: '__delete',
        label: '删除会话',
        icon: <DeleteOutlined />,
        danger: true,
        disabled: item.kind === 'scan' && (item.status === 'importing' || item.running),
      });
    }
    return entries;
  };
  const onItemMenuClick = (item: SidebarItem, info: { key: string; domEvent?: { stopPropagation?: () => void } }) => {
    info.domEvent?.stopPropagation?.();
    setMenuOpenKey(null);
    if (info.key === '__pin') {
      togglePin(item.key);
      return;
    }
    if (info.key === '__delete') {
      if (!onDeleteSession) return;
      modal.confirm({
        title: '确认删除该会话？',
        content: item.kind === 'scan'
          ? `将永久删除「${item.label}」及其快照、运行报告与事件记录，此操作不可撤销。`
          : `将永久删除「${item.label}」及其全部对话消息，此操作不可撤销。`,
        okText: '删除',
        okType: 'danger',
        cancelText: '取消',
        onOk: async () => {
          try {
            await onDeleteSession(item);
            message.success('会话已删除');
          } catch (err) {
            message.error(err instanceof Error && err.message ? err.message : '删除会话失败，请重试');
          }
        },
      });
      return;
    }
    void onMoveToProject(item, info.key === '__none' ? null : info.key)
      .catch((err: unknown) => {
        message.error(err instanceof Error && err.message ? err.message : '移动会话失败，请重试');
      });
  };

  const renderRow = (item: SidebarItem) => {
    const isPinned = pinnedSet.has(item.key);
    const status = rowStatusView(item);
    const pendingCount = item.kind === 'scan' ? (item.pendingVerdicts ?? 0) : 0;
    const selected = item.key === selectedKey;
    const menuItems = itemMenu(item);
    return (
      <Dropdown
        key={item.key}
        trigger={['contextMenu']}
        open={menuOpenKey === item.key}
        onOpenChange={(open) => setMenuOpenKey(open ? item.key : null)}
        menu={{ items: menuItems, onClick: (info) => onItemMenuClick(item, info) }}
      >
        <div className={`ms-history-item${selected ? ' ms-history-item--selected' : ''}`}>
          <button
            type="button"
            className="ms-history-select"
            aria-current={selected ? 'page' : undefined}
            aria-label={`${item.label}，${status.label}，创建于 ${formatTime(item.timestamp)}`}
            onKeyDown={(event) => {
              if (event.key === 'ContextMenu' || (event.shiftKey && event.key === 'F10')) {
                event.preventDefault();
                setMenuOpenKey(item.key);
              }
            }}
            onClick={() => onSelect(item)}
          >
            <span className={`ms-history-kind-badge ms-history-kind-badge--${item.kind}`} aria-hidden="true">
              {item.kind === 'agent' ? <MessageOutlined /> : <FileZipOutlined />}
            </span>
            <span className="ms-history-body">
              <span className="ms-history-title-row">
                <span className="ms-history-title" title={item.label}>{item.label}</span>
                {isPinned && <PushpinFilled className="ms-history-pin-icon" aria-label="已置顶" />}
              </span>
              <span className="ms-history-meta">
                <StatusDot view={status} loading={item.kind !== 'agent' && (item.running || item.status === 'importing')} />
                {pendingCount > 0 && (
                  <span className="ms-history-pending-badge ms-mono" title="待人工审核漏洞数">
                    {pendingCount} 待审
                  </span>
                )}
                <span className="ms-history-meta-sep">·</span>
                <time
                  dateTime={new Date(item.timestamp).toISOString()}
                  className="ms-history-time-inline"
                  title={`创建于 ${formatTime(item.timestamp)}`}
                >
                  {sidebarTime(item.timestamp)}
                </time>
              </span>
            </span>
          </button>
          <Dropdown
            trigger={['click']}
            menu={{ items: menuItems, onClick: (info) => onItemMenuClick(item, info) }}
            placement="bottomRight"
          >
            <button
              type="button"
              className="ms-history-more"
              aria-label="会话操作"
              title="移动或删除会话"
              onClick={(event) => event.stopPropagation()}
            >
              <EllipsisOutlined />
            </button>
          </Dropdown>
        </div>
      </Dropdown>
    );
  };

  return (
    <div className="ms-navigation">
      <aside id="workspace-rail" className="ms-workspace-rail" aria-label="工作区工具栏">
        <div className="ms-rail-top">
          <Tooltip title={railExpanded ? undefined : 'MiniSCA'} placement="right">
            <button
              type="button"
              className="ms-rail-brand"
              onClick={() => {
                onViewChange('chat');
                onNewSession();
              }}
              aria-label="MiniSCA 首页"
            >
              <span className="ms-rail-brand-mark"><SafetyCertificateOutlined /></span>
              {railExpanded && (
                <span className="ms-rail-brand-text">
                  <strong>MiniSCA</strong>
                  <small>代码审查</small>
                </span>
              )}
            </button>
          </Tooltip>
        </div>

        <div className="ms-rail-actions">
          {view === 'chat' && (
            <Tooltip title={railExpanded ? undefined : (collapsed ? '展开会话栏' : '收起会话栏')} placement="right">
              <Button
                type="text"
                icon={collapsed ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
                onClick={onToggle}
                aria-label={collapsed ? '展开会话栏' : '收起会话栏'}
                aria-expanded={!collapsed}
                aria-controls="workspace-history"
              >
                {railExpanded && (collapsed ? '展开会话栏' : '收起会话栏')}
              </Button>
            </Tooltip>
          )}
          {viewGroups.map((group) => (
            <div className="ms-rail-group" key={group.label}>
              <span className="ms-rail-group-label">{group.label}</span>
              {group.items.map((item) => (
                <Tooltip key={item.key} title={railExpanded ? undefined : item.label} placement="right">
                  <Button
                    type="text"
                    className="ms-rail-active"
                    icon={item.icon}
                    onClick={() => onViewChange(item.key)}
                    aria-label={item.label}
                    aria-pressed={view === item.key}
                  >
                    {railExpanded && item.label}
                  </Button>
                </Tooltip>
              ))}
            </div>
          ))}
        </div>

        <div className="ms-rail-bottom">
          <Tooltip title={railExpanded ? undefined : '展开导航'} placement="right">
            <Button
              type="text"
              className="ms-rail-toggle"
              icon={railExpanded ? <MenuFoldOutlined /> : <MenuUnfoldOutlined />}
              onClick={onToggleRail}
              aria-label={railExpanded ? '收起导航' : '展开导航'}
              aria-expanded={railExpanded}
              aria-controls="workspace-rail"
            >
              {railExpanded && '收起导航'}
            </Button>
          </Tooltip>
          <Tooltip title={`主题：${mode === 'light' ? '浅色' : '深色'}${themePref === 'system' ? '（跟随系统）' : ''}`} placement="right">
            <Button
              type="text"
              icon={mode === 'light' ? <MoonOutlined /> : <SunOutlined />}
              onClick={() => onThemePref(mode === 'light' ? 'dark' : 'light')}
              aria-label="切换浅色深色主题"
            >
              {railExpanded && (mode === 'light' ? '深色模式' : '浅色模式')}
            </Button>
          </Tooltip>
          <Tooltip title={railExpanded ? undefined : '设置'} placement="right">
            <Button type="text" icon={<SettingOutlined />} onClick={onOpenSettings} aria-label="打开设置">
              {railExpanded && '设置'}
            </Button>
          </Tooltip>
        </div>
      </aside>

      <div
        id="workspace-history"
        inert={collapsed}
        aria-hidden={collapsed}
        className={`ms-sidebar${collapsed ? ' ms-sidebar--closed' : ''}${sidebarStyle === 'compact' ? ' ms-sidebar--compact' : ''}`}
      >
        <div className="ms-sidebar-top">
          <Button type="primary" icon={<PlusOutlined />} onClick={onNewSession} className="ms-new-chat">
            {newLabel}
          </Button>
          <Tooltip title="收起会话栏">
            <Button type="text" icon={<MenuFoldOutlined />} onClick={onToggle} aria-label="收起会话栏" />
          </Tooltip>
        </div>

        <Input
          ref={searchRef}
          allowClear
          prefix={<SearchOutlined />}
          suffix={query ? null : <kbd className="ms-search-kbd">{isMac ? '⌘K' : 'Ctrl K'}</kbd>}
          placeholder="搜索审查记录…"
          aria-label="搜索审查记录"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          className="ms-search"
        />

        <div className="ms-sidebar-filter">
          <Segmented
            size="small"
            block
            value={kindFilter}
            onChange={(val) => {
              const next = val as KindFilter;
              setKindFilter(next);
              if (next === 'agent') setStatusFilter('all');
            }}
            options={[
              { label: `全部 ${counts.total}`, value: 'all' },
              { label: `审查 ${counts.scan}`, value: 'scan' },
              { label: `对话 ${counts.agent}`, value: 'agent' },
            ]}
          />
          {kindFilter !== 'agent' && (
            <div className="ms-sidebar-status-filters" role="group" aria-label="状态快捷筛选">
              <button
                type="button"
                className={`ms-status-filter-pill${statusFilter === 'pending' ? ' is-active' : ''}`}
                aria-pressed={statusFilter === 'pending'}
                onClick={() => setStatusFilter((s) => (s === 'pending' ? 'all' : 'pending'))}
              >
                <span>待审核</span>
                <span className="ms-mono">{counts.pending}</span>
              </button>
              <button
                type="button"
                className={`ms-status-filter-pill${statusFilter === 'running' ? ' is-active' : ''}`}
                aria-pressed={statusFilter === 'running'}
                onClick={() => setStatusFilter((s) => (s === 'running' ? 'all' : 'running'))}
              >
                <span>进行中</span>
                <span className="ms-mono">{counts.running}</span>
              </button>
            </div>
          )}
        </div>

        {listError && (
          <div className="ms-list-error">
            <span className="ms-list-error-text">{listError}</span>
            <Button
              type="text"
              size="small"
              icon={<ReloadOutlined />}
              onClick={onRetryList}
              title="重试加载会话列表"
              aria-label="重试加载会话列表"
              loading={loading}
              disabled={loading}
            />
          </div>
        )}

        <nav aria-label="历史会话列表" className="ms-history-nav" aria-busy={loading}>
          {query.trim() !== ''
            ? groupOrder
              .filter((group) => grouped.has(group))
              .map((group) => (
                <section key={group} className="ms-history-group">
                  <h3 className="ms-history-group-title">{groupLabels[group]}</h3>
                  {grouped.get(group)!.map(renderRow)}
                </section>
              ))
            : (
              <>
                {pinnedItems.length > 0 && (() => {
                  const isCollapsed = collapsedGroups.has('__pinned');
                  const containsSelected = pinnedItems.some((item) => item.key === selectedKey);
                  return (
                    <section key="__pinned" className="ms-history-group">
                      <button
                        type="button"
                        className="ms-scope-head"
                        onClick={() => toggleGroup('__pinned')}
                        aria-expanded={!isCollapsed}
                      >
                        <CaretRightOutlined className={`ms-scope-caret${isCollapsed ? '' : ' ms-scope-caret--open'}`} />
                        <span className="ms-scope-icon" aria-hidden="true"><PushpinOutlined /></span>
                        <span className="ms-scope-name">已置顶</span>
                        <span className="ms-scope-count ms-mono">{pinnedItems.length}</span>
                        {isCollapsed && containsSelected && <i className="ms-scope-hint" aria-label="当前会话在此组" />}
                      </button>
                      {!isCollapsed && pinnedItems.map(renderRow)}
                    </section>
                  );
                })()}
                {scopeGroups.map((group) => {
                  const isCollapsed = collapsedGroups.has(group.id);
                  const containsSelected = group.items.some((item) => item.key === selectedKey);
                  const previewCount = expandedGroups.has(group.id) ? group.items.length : GROUP_PREVIEW;
                  const hidden = group.items.length - previewCount;
                  return (
                    <section key={group.id} className="ms-history-group">
                      <button
                        type="button"
                        className="ms-scope-head"
                        onClick={() => toggleGroup(group.id)}
                        aria-expanded={!isCollapsed}
                      >
                        <CaretRightOutlined className={`ms-scope-caret${isCollapsed ? '' : ' ms-scope-caret--open'}`} />
                        <span className="ms-scope-icon" aria-hidden="true">
                          {group.isProject ? <FolderOutlined /> : <UserOutlined />}
                        </span>
                        <span className="ms-scope-name">{group.label}</span>
                        <span className="ms-scope-count ms-mono">{group.items.length}</span>
                        {isCollapsed && containsSelected && <i className="ms-scope-hint" aria-label="当前会话在此组" />}
                      </button>
                      {!isCollapsed && (
                        <>
                          {group.items.slice(0, previewCount).map(renderRow)}
                          {hidden > 0 && (
                            <Button
                              type="text"
                              size="small"
                              className="ms-scope-more"
                              onClick={() => showMore(group.id)}
                              aria-label={`再显示该组 ${hidden} 条会话`}
                            >
                              再显示 {hidden} 条
                            </Button>
                          )}
                        </>
                      )}
                    </section>
                  );
                })}
              </>
            )}

          {filteredItems.length === 0 && !loading && !listError && (
            <div className="ms-history-empty">
              {kindFilter === 'scan' ? <FileZipOutlined /> : <MessageOutlined />}
              <p>
                {emptyHistoryText(query, kindFilter, statusFilter)}
              </p>
              <span>上传 ZIP 代码包开始审查，或直接输入问题对话。</span>
            </div>
          )}

          {hasMore && (
            <Button
              type="text"
              onClick={onLoadMore}
              loading={loading}
              disabled={loading}
              aria-label="加载更多会话"
              className="ms-load-more"
              block
            >
              加载更多
            </Button>
          )}
        </nav>

        <div className="ms-sidebar-footer">
          <span>审查 {counts.scan} · 对话 {counts.agent}</span>
          <span className="ms-mono">共 {counts.total}</span>
        </div>
      </div>
    </div>
  );
}
