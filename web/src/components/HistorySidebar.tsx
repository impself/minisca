import { Button, Segmented, Typography } from 'antd';
import { MenuFoldOutlined, MenuUnfoldOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import { Conversations } from '@ant-design/x';
import type { ThemePref } from '../App';

export interface SidebarItem {
  key: string;
  label: string;
  timestamp: number;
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
}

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
}: HistorySidebarProps) {
  // Conversations 条目默认不可键盘聚焦；在标签上包一层可聚焦元素，
  // 满足"所有操作可通过键盘完成"（DESIGN.md 第 10 节）。
  const conversations = items.map((item) => ({
    key: item.key,
    timestamp: item.timestamp,
    label: (
      <span
        role="button"
        tabIndex={0}
        onKeyDown={(event) => {
          if (event.key === 'Enter' || event.key === ' ') {
            event.preventDefault();
            onSelect(item.key);
          }
        }}
        style={{ outline: 'none' }}
      >
        {item.label}
      </span>
    ),
  }));
  return (
    <div
      style={{
        display: 'flex',
        flexDirection: 'column',
        height: '100%',
        padding: collapsed ? 8 : 12,
        gap: 8,
      }}
    >
      <div style={{ display: 'flex', gap: 8 }}>
        <Button
          type="primary"
          icon={<PlusOutlined />}
          onClick={onNewScan}
          block={!collapsed}
          title="新建审查"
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
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <Typography.Text type="danger" ellipsis style={{ flex: 1 }}>
            {listError}
          </Typography.Text>
          <Button size="small" icon={<ReloadOutlined />} onClick={onRetryList} title="重试加载会话列表" />
        </div>
      )}
      <nav aria-label="历史会话列表" style={{ flex: 1, minHeight: 0, overflow: 'auto' }}>
        <Conversations
          items={conversations}
          activeKey={selectedKey}
          onActiveChange={onSelect}
          style={{ width: '100%' }}
        />
      </nav>
      {!collapsed && (
        <Segmented
          value={themePref}
          onChange={(value) => onThemePref(value as ThemePref)}
          options={[
            { label: '浅色', value: 'light' },
            { label: '深色', value: 'dark' },
            { label: '系统', value: 'system' },
          ]}
          aria-label="界面主题"
        />
      )}
    </div>
  );
}
