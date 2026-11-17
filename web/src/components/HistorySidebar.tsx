import { useEffect, useMemo, useRef, useState } from 'react';
import { Button, Input, Tooltip } from 'antd';
import type { InputRef } from 'antd';
import {
  CodeOutlined,
  FileZipOutlined,
  MenuFoldOutlined,
  MessageOutlined,
  MoonOutlined,
  PlusOutlined,
  ReloadOutlined,
  SearchOutlined,
  SettingOutlined,
  SunOutlined,
  ThunderboltOutlined,
  ToolOutlined,
} from '@ant-design/icons';
import type { WorkspaceView } from '../App';
import type { ReactNode } from 'react';
import type { ThemePref } from '../App';
import type { ScanItem } from '../api';
import type { ThemeMode } from '../theme';
import type { SidebarStyle } from './SettingsPanel';
import { formatTime, groupKeyOf, groupLabels, type HistoryGroup } from '../format';

export interface SidebarItem {
  key: string;
  label: string;
  timestamp: number;
  status: ScanItem['import_status'];
}

interface HistorySidebarProps {
  view: WorkspaceView;
  onViewChange: (view: WorkspaceView) => void;
  collapsed: boolean;
  onToggle: () => void;
  items: SidebarItem[];
  selectedKey?: string;
  onSelect: (id: string) => void;
  onNewScan: () => void;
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

const statuses = {
  importing: { label: '导入中', color: 'var(--ms-warning-text)' },
  ready: { label: '源码已导入', color: 'var(--ms-success-text)' },
  failed: { label: '导入失败', color: 'var(--ms-error-text)' },
};

const groupOrder: HistoryGroup[] = ['today', 'yesterday', 'week', 'earlier'];
const isMac = /Mac|iPhone|iPad/.test(navigator.platform);

// 列表宽度有限，用短时间标签把空间让给会话标题；完整时间保留在 title 与辅助说明中。
function sidebarTime(timestamp: number) {
  const date = new Date(timestamp);
  const today = date.toDateString() === new Date().toDateString();
  if (today) {
    return date.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false });
  }
  return `${date.getMonth() + 1}/${date.getDate()}`;
}

// 视图导航：审查（聊天工作台）之外的平台页面入口。
const viewNav: Array<{ key: WorkspaceView; label: string; icon: ReactNode }> = [
  { key: 'chat', label: '审查工作台', icon: <MessageOutlined /> },
  { key: 'code', label: '代码管理', icon: <CodeOutlined /> },
  { key: 'skills', label: '技能管理', icon: <ThunderboltOutlined /> },
  { key: 'tools', label: '工具管理', icon: <ToolOutlined /> },
];

export function HistorySidebar({
  view,
  onViewChange,
  collapsed,
  onToggle,
  items,
  selectedKey,
  onSelect,
  onNewScan,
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
  const [query, setQuery] = useState('');
  const [focusSearch, setFocusSearch] = useState(false);
  const searchRef = useRef<InputRef>(null);
  const timer = useRef<number>(0);
  const collapsedRef = useRef(collapsed);
  collapsedRef.current = collapsed;
  const toggleRef = useRef(onToggle);
  toggleRef.current = onToggle;

  // 首屏列表由 App 统一拉取；这里只响应用户输入的变化，空查询清空时
  // 才触发一次刷新，避免挂载时重复请求。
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

  // Ctrl/⌘ + K：会话栏收起时先展开，渲染后再聚焦搜索框。
  // 设置窗口打开期间不注册——全局监听会把焦点移到背景页面。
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

  // 服务端已按创建时间倒序返回（最新会话在第一页），直接分组保持页内顺序。
  const grouped = useMemo(() => {
    const map = new Map<HistoryGroup, SidebarItem[]>();
    for (const item of items) {
      const group = groupKeyOf(item.timestamp);
      const bucket = map.get(group) ?? [];
      bucket.push(item);
      map.set(group, bucket);
    }
    return map;
  }, [items]);

  return (
    <div className="ms-navigation">
      <aside className="ms-workspace-rail" aria-label="工作区工具栏">
        <Tooltip title="MiniSCA" placement="right">
          <button type="button" className="ms-rail-logo" onClick={onNewScan} aria-label="MiniSCA 新审查">
            M
          </button>
        </Tooltip>
        <div className="ms-rail-actions">
          <Tooltip title="新建审查" placement="right">
            <Button type="text" icon={<PlusOutlined />} onClick={onNewScan} aria-label="新建审查" />
          </Tooltip>
          {viewNav.map((item) => (
            <Tooltip key={item.key} title={item.label} placement="right">
              <Button
                type="text"
                className="ms-rail-active"
                icon={item.icon}
                onClick={() => onViewChange(item.key)}
                aria-label={item.label}
                aria-pressed={view === item.key}
              />
            </Tooltip>
          ))}
        </div>
        <div className="ms-rail-bottom">
          {/* 按当前实际显示模式翻转，跟随系统时也能切换到相反主题。 */}
          <Tooltip title={`主题：${mode === 'light' ? '浅色' : '深色'}${themePref === 'system' ? '（跟随系统）' : ''}`} placement="right">
            <Button
              type="text"
              icon={mode === 'light' ? <MoonOutlined /> : <SunOutlined />}
              onClick={() => onThemePref(mode === 'light' ? 'dark' : 'light')}
              aria-label="切换浅色深色主题"
            />
          </Tooltip>
          <Tooltip title="设置" placement="right">
            <Button type="text" icon={<SettingOutlined />} onClick={onOpenSettings} aria-label="打开设置" />
          </Tooltip>
          <Tooltip title="本地工作区" placement="right">
            <button type="button" className="ms-rail-avatar" onClick={onOpenSettings} aria-label="本地工作区设置">
              M
            </button>
          </Tooltip>
        </div>
      </aside>

      {!collapsed && (
        <div className={`ms-sidebar ${sidebarStyle === 'compact' ? 'ms-sidebar--compact' : ''}`}>
          <div className="ms-sidebar-top">
            <Button type="primary" icon={<PlusOutlined />} onClick={onNewScan} className="ms-new-chat">
              新建审查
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
            placeholder="按需求搜索会话"
            aria-label="按需求搜索会话"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            className="ms-search"
          />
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
            {groupOrder
              .filter((group) => grouped.has(group))
              .map((group) => (
                <section key={group} className="ms-history-group">
                  <h3 className="ms-history-group-title">{groupLabels[group]}</h3>
                  {grouped.get(group)!.map((item) => {
                    const status = statuses[item.status];
                    const selected = item.key === selectedKey;
                    return (
                      <Tooltip
                        key={item.key}
                        title={<>{item.label}<br />{status.label} · 创建于 {formatTime(item.timestamp)}</>}
                        trigger={['hover', 'focus']}
                        placement="right"
                        mouseEnterDelay={0.6}
                      >
                        <div
                          className="ms-history-item"
                          role="button"
                          tabIndex={0}
                          aria-current={selected ? 'page' : undefined}
                          aria-label={`${item.label}，${status.label}，创建于 ${formatTime(item.timestamp)}`}
                          onKeyDown={(event) => {
                            if (event.key === 'Enter' || event.key === ' ') {
                              event.preventDefault();
                              onSelect(item.key);
                            }
                          }}
                          onClick={() => onSelect(item.key)}
                        >
                          <FileZipOutlined className="ms-history-icon" />
                          <span className="ms-history-body">
                            <span className="ms-history-title">{item.label}</span>
                            <span className="ms-history-meta">
                              <span className="ms-history-status" style={{ color: status.color }}>
                                <i className="ms-status-dot" style={{ background: status.color }} />
                                {status.label}
                              </span>
                            </span>
                          </span>
                          <time
                            dateTime={new Date(item.timestamp).toISOString()}
                            className="ms-history-time"
                            aria-label={`创建于 ${formatTime(item.timestamp)}`}
                          >
                            {sidebarTime(item.timestamp)}
                          </time>
                        </div>
                      </Tooltip>
                    );
                  })}
                </section>
              ))}
            {items.length === 0 && !loading && !listError && (
              <div className="ms-history-empty">
                <MessageOutlined />
                <p>{query ? `没有匹配“${query}”的会话` : '还没有审查会话'}</p>
                <span>上传 ZIP，开始第一次源码审查。</span>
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
            <span>已加载会话</span>
            <span className="ms-mono">{items.length}</span>
          </div>
        </div>
      )}
    </div>
  );
}
