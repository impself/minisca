import { useEffect, useMemo, useRef, useState } from 'react';
import { Button, Input, Tooltip } from 'antd';
import type { InputRef } from 'antd';
import {
  BulbOutlined,
  FolderOpenOutlined,
  MenuFoldOutlined,
  MessageOutlined,
  PlusOutlined,
  ReloadOutlined,
  SearchOutlined,
  SettingOutlined,
} from '@ant-design/icons';
import type { ThemePref } from '../App';
import type { ScanItem } from '../api';
import type { ThemeMode } from '../theme';
import type { SidebarStyle } from './SettingsPanel';
import { formatTime, groupKeyOf, groupLabels, relativeTime, type HistoryGroup } from '../format';

export interface SidebarItem {
  key: string;
  label: string;
  timestamp: number;
  status: ScanItem['import_status'];
}

interface HistorySidebarProps {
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

export function HistorySidebar({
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
  sidebarStyle,
  listError,
  onRetryList,
  loading,
  hasMore,
  onLoadMore,
}: HistorySidebarProps) {
  const [query, setQuery] = useState('');
  const searchRef = useRef<InputRef>(null);
  const timer = useRef<number>(0);

  useEffect(() => {
    window.clearTimeout(timer.current);
    if (query === '') {
      onSearch('');
      return;
    }
    timer.current = window.setTimeout(() => onSearch(query), 300);
    return () => window.clearTimeout(timer.current);
  }, [query, onSearch]);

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

  const openSearch = () => {
    if (collapsed) onToggle();
    window.setTimeout(() => searchRef.current?.focus(), 220);
  };

  // 按当前实际显示模式翻转，跟随系统时也能切换到相反主题。
  const cycleTheme = () => {
    onThemePref(mode === 'light' ? 'dark' : 'light');
  };

  return (
    <div className="ms-navigation">
      <aside className="ms-workspace-rail" aria-label="工作区工具栏">
        <Tooltip title="MiniSCA 新审查" placement="right">
          <button type="button" className="ms-rail-logo" onClick={onNewScan} aria-label="MiniSCA 新审查">
            M
          </button>
        </Tooltip>
        <div className="ms-rail-actions">
          <Tooltip title="新建审查" placement="right">
            <Button type="text" icon={<PlusOutlined />} onClick={onNewScan} aria-label="新建审查" />
          </Tooltip>
          <Tooltip title="搜索会话" placement="right">
            <Button type="text" icon={<SearchOutlined />} onClick={openSearch} aria-label="搜索会话" />
          </Tooltip>
          <Tooltip title="会话列表" placement="right">
            <Button
              type="text"
              className="ms-rail-active"
              icon={<MessageOutlined />}
              onClick={onToggle}
              aria-label={collapsed ? '展开会话列表' : '收起会话列表'}
            />
          </Tooltip>
        </div>
        <div className="ms-rail-bottom">
          <Tooltip title={`主题：${mode === 'light' ? '浅色' : '深色'}${themePref === 'system' ? '（跟随系统）' : ''}`} placement="right">
            <Button type="text" icon={<BulbOutlined />} onClick={cycleTheme} aria-label="切换浅色深色主题" />
          </Tooltip>
          <Tooltip title="设置" placement="right">
            <Button type="text" icon={<SettingOutlined />} onClick={onOpenSettings} aria-label="打开设置" />
          </Tooltip>
          <Tooltip title="工作区设置" placement="right">
            <button type="button" className="ms-rail-avatar" onClick={onOpenSettings} aria-label="打开工作区设置">M</button>
          </Tooltip>
        </div>
      </aside>

      {!collapsed && (
        <div className={`ms-sidebar ${sidebarStyle === 'compact' ? 'ms-sidebar--compact' : ''}`}>
          <div className="ms-sidebar-top">
            <Button type="primary" icon={<MessageOutlined />} onClick={onNewScan} className="ms-new-chat">
              新建审查
            </Button>
            <Tooltip title="收起会话栏">
              <Button type="text" icon={<MenuFoldOutlined />} onClick={onToggle} aria-label="收起会话栏" />
            </Tooltip>
          </div>
          <div className="ms-search-row">
            <Input
              ref={searchRef}
              allowClear
              prefix={<SearchOutlined />}
              placeholder="搜索会话"
              aria-label="搜索会话"
              value={query}
              onChange={(event) => setQuery(event.target.value)}
              className="ms-search"
            />
          </div>
          <div className="ms-sidebar-section-title">
            <span><FolderOpenOutlined /> 审查会话</span>
            <span className="ms-sidebar-count">{items.length}</span>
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
                      >
                        <div className="ms-history-item" aria-current={selected ? 'page' : undefined}>
                          <span
                            className="ms-history-trigger"
                            role="button"
                            tabIndex={0}
                            aria-label={`${item.label}，${status.label}，创建于 ${formatTime(item.timestamp)}`}
                            onKeyDown={(event) => {
                              if (event.key === 'Enter' || event.key === ' ') {
                                event.preventDefault();
                                onSelect(item.key);
                              }
                            }}
                            onClick={() => onSelect(item.key)}
                          >
                            <span className="ms-history-title">{item.label}</span>
                            <span className="ms-history-meta">
                              <span className="ms-history-status" style={{ color: status.color }} title={status.label}>
                                <i className="ms-status-dot" style={{ background: status.color }} />
                                <span className="ms-history-status-text">{status.label}</span>
                              </span>
                              <time dateTime={new Date(item.timestamp).toISOString()}>{relativeTime(item.timestamp)}</time>
                            </span>
                          </span>
                        </div>
                      </Tooltip>
                    );
                  })}
                </section>
              ))}
            {items.length === 0 && !loading && (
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
          <button type="button" className="ms-sidebar-account" onClick={onOpenSettings}>
            <span className="ms-sidebar-avatar">M</span>
            <span><strong>本地工作区</strong><small>设置与界面偏好</small></span>
            <SettingOutlined />
          </button>
          <div className="ms-sidebar-footer">MiniSCA · 源码证据优先</div>
        </div>
      )}
    </div>
  );
}
