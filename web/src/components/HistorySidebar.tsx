import { Button, Popover, Segmented, Spin, Tooltip, Typography } from 'antd';
import { BulbOutlined, DownOutlined, FileSearchOutlined, MenuFoldOutlined, MenuUnfoldOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import { Conversations } from '@ant-design/x';
import type { ThemePref } from '../App';
import type { ScanItem } from '../api';
import { formatTime } from '../format';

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
  themePref,
  onThemePref,
  listError,
  onRetryList,
  loading,
  hasMore,
  onLoadMore,
}: HistorySidebarProps) {
  // Conversations 在当前版本没有键盘激活处理，标签负责该操作。
  const conversations = items.map((item) => ({
    key: item.key,
    timestamp: item.timestamp,
    'aria-current': item.key === selectedKey ? 'page' as const : undefined,
    label: (
      <Tooltip
        title={<>{item.label}<br />{statuses[item.status].label} · 创建于 {formatTime(item.timestamp)}</>}
        trigger={['hover', 'focus']}
        placement="right"
      >
      <span
        className="ms-history-trigger"
        role="button"
        tabIndex={0}
        aria-label={`${item.label}，${statuses[item.status].label}，创建于 ${formatTime(item.timestamp)}`}
        onKeyDown={(event) => {
          if (event.key === 'Enter' || event.key === ' ') {
            event.preventDefault();
            onSelect(item.key);
          }
        }}
      >
        {collapsed ? <FileSearchOutlined /> : (
          <>
            <span className="ms-history-title">{item.label}</span>
            <span className="ms-history-meta">
              <span style={{ color: statuses[item.status].color }}>{statuses[item.status].label}</span>
              <time dateTime={new Date(item.timestamp).toISOString()}>
                创建 {new Date(item.timestamp).toLocaleString('zh-CN', {
                  month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false,
                })}
              </time>
            </span>
          </>
        )}
      </span>
      </Tooltip>
    ),
  }));
  const themePicker = (
    <Segmented
      className="ms-theme-picker"
      value={themePref}
      onChange={(value) => onThemePref(value as ThemePref)}
      options={themeOptions}
      aria-label="界面主题"
    />
  );
  return (
    <div className={`ms-sidebar${collapsed ? ' ms-sidebar--collapsed' : ''}`}>
      <div className="ms-sidebar-actions">
        <Button
          type="primary"
          icon={<PlusOutlined />}
          onClick={onNewScan}
          block={!collapsed}
          title="新建审查"
          aria-label="新建审查"
        >
          {!collapsed && '新建审查'}
        </Button>
        <Button
          icon={collapsed ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
          onClick={onToggle}
          title={collapsed ? '展开侧栏' : '收起侧栏'}
          aria-label={collapsed ? '展开侧栏' : '收起侧栏'}
        />
      </div>
      {listError && (
        <div className="ms-list-error">
          {!collapsed && <Typography.Text type="danger" ellipsis style={{ flex: 1, minWidth: 0 }}>
            {listError}
          </Typography.Text>}
          <Button icon={<ReloadOutlined />} onClick={onRetryList} title={listError} aria-label="重试加载会话列表" loading={loading} disabled={loading} />
        </div>
      )}
      <nav aria-label="历史会话列表" className="ms-history-nav" aria-busy={loading}>
        {loading && items.length === 0 && <Spin size="small" />}
        <Conversations
          className="ms-history"
          classNames={{ item: 'ms-history-item' }}
          items={conversations}
          activeKey={selectedKey}
          onActiveChange={onSelect}
        />
        {hasMore && (
          <Button
            type="text" icon={<DownOutlined />} onClick={onLoadMore}
            loading={loading} disabled={loading} aria-label="加载更多会话"
            className="ms-load-more"
          >
            {!collapsed && '加载更多会话'}
          </Button>
        )}
      </nav>
      {collapsed ? (
        <Popover content={themePicker} trigger="click" placement="rightBottom">
          <Button icon={<BulbOutlined />} aria-label="界面主题" title="界面主题" />
        </Popover>
      ) : themePicker}
    </div>
  );
}
