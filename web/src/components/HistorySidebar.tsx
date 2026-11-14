import { useEffect, useMemo, useRef, useState } from 'react';
import { Button, Input, Popover, Segmented, Tooltip } from 'antd';
import {
  BulbOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  PlusOutlined,
  ReloadOutlined,
  SearchOutlined,
} from '@ant-design/icons';
import type { ThemePref } from '../App';
import type { ScanItem } from '../api';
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
  themePref: ThemePref;
  onThemePref: (pref: ThemePref) => void;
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

const themeOptions = [
  { label: '浅色', value: 'light' },
  { label: '深色', value: 'dark' },
  { label: '系统', value: 'system' },
];

export function HistorySidebar({
  collapsed,
  onToggle,
  items,
  selectedKey,
  onSelect,
  onNewScan,
  onSearch,
  themePref,
  onThemePref,
  listError,
  onRetryList,
  loading,
  hasMore,
  onLoadMore,
}: HistorySidebarProps) {
  const [query, setQuery] = useState('');
  // 输入防抖后触发服务端搜索；清空立即恢复全量。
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

  // 展示按创建时间倒序分组；items 来自服务端升序分页，此处整体反转。
  const grouped = useMemo(() => {
    const map = new Map<HistoryGroup, SidebarItem[]>();
    for (const item of [...items].reverse()) {
      const group = groupKeyOf(item.timestamp);
      const bucket = map.get(group) ?? [];
      bucket.push(item);
      map.set(group, bucket);
    }
    return map;
  }, [items]);

  const themePicker = (
    <Segmented
      className="ms-theme-picker"
      value={themePref}
      onChange={(value) => onThemePref(value as ThemePref)}
      options={themeOptions}
      aria-label="界面主题"
      block
    />
  );

  if (collapsed) {
    return (
      <div className="ms-sidebar ms-sidebar--collapsed">
        <Button
          type="primary"
          icon={<PlusOutlined />}
          onClick={onNewScan}
          title="新建审查"
          aria-label="新建审查"
        />
        <Button
          icon={<MenuUnfoldOutlined />}
          onClick={onToggle}
          title="展开侧栏"
          aria-label="展开侧栏"
        />
        <Popover content={themePicker} trigger="click" placement="rightBottom">
          <Button icon={<BulbOutlined />} aria-label="界面主题" title="界面主题" />
        </Popover>
      </div>
    );
  }

  return (
    <div className="ms-sidebar">
      <div className="ms-sidebar-actions">
        <Button
          type="primary"
          icon={<PlusOutlined />}
          onClick={onNewScan}
          block
          title="新建审查"
          aria-label="新建审查"
        >
          新建审查
        </Button>
        <Button
          icon={<MenuFoldOutlined />}
          onClick={onToggle}
          title="收起侧栏"
          aria-label="收起侧栏"
        />
      </div>
      <Input
        allowClear
        prefix={<SearchOutlined />}
        placeholder="搜索会话"
        aria-label="搜索会话"
        value={query}
        onChange={(event) => setQuery(event.target.value)}
        className="ms-search"
      />
      {listError && (
        <div className="ms-list-error">
          <span className="ms-list-error-text">{listError}</span>
          <Button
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
                    title={
                      <>
                        {item.label}
                        <br />
                        {status.label} · 创建于 {formatTime(item.timestamp)}
                      </>
                    }
                    trigger={['hover', 'focus']}
                    placement="right"
                  >
                    <div
                      className="ms-history-item"
                      aria-current={selected ? 'page' : undefined}
                    >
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
                          <span className="ms-history-status" style={{ color: status.color }}>
                            <i className="ms-status-dot" style={{ background: status.color }} />
                            {status.label}
                          </span>
                          <time dateTime={new Date(item.timestamp).toISOString()}>
                            {relativeTime(item.timestamp)}
                          </time>
                        </span>
                      </span>
                    </div>
                  </Tooltip>
                );
              })}
            </section>
          ))}
        {items.length === 0 && !loading && (
          <p className="ms-history-empty">
            {query ? `没有匹配“${query}”的会话` : '暂无历史会话，上传 ZIP 开始第一次审查'}
          </p>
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
            加载更多会话
          </Button>
        )}
      </nav>
      {themePicker}
    </div>
  );
}
