import { useEffect, useState } from 'react';
import { Button, Modal, Select } from 'antd';
import {
  BgColorsOutlined,
  CloseOutlined,
  MacCommandOutlined,
  InfoCircleOutlined,
  SettingOutlined,
  ToolOutlined,
} from '@ant-design/icons';
import type { ThemePref } from '../App';
import type { ChatFontSize, ChatWidth } from '../theme';
import { ToolsPanel } from './ToolsPanel';

export type SidebarStyle = 'default' | 'compact';
export type SendKey = 'enter' | 'ctrlEnter';
export type SettingsSection = 'general' | 'appearance' | 'keyboard' | 'tools';

interface SettingsPanelProps {
  open: boolean;
  onClose: () => void;
  initialSection?: SettingsSection;
  themePref: ThemePref;
  onThemePref: (value: ThemePref) => void;
  sidebarStyle: SidebarStyle;
  onSidebarStyle: (value: SidebarStyle) => void;
  fontSize: ChatFontSize;
  onFontSize: (value: ChatFontSize) => void;
  chatWidth: ChatWidth;
  onChatWidth: (value: ChatWidth) => void;
  sendKey: SendKey;
  onSendKey: (value: SendKey) => void;
}

const sections = [
  { key: 'general' as const, label: '通用', icon: <InfoCircleOutlined /> },
  { key: 'appearance' as const, label: '外观', icon: <BgColorsOutlined /> },
  { key: 'keyboard' as const, label: '键盘快捷键', icon: <MacCommandOutlined /> },
  { key: 'tools' as const, label: '分析能力', icon: <ToolOutlined /> },
];

const sectionCopy: Record<SettingsSection, { title: string; description: string }> = {
  general: { title: '通用', description: '工作区与默认范围' },
  appearance: { title: '外观', description: '界面主题、字号与布局' },
  keyboard: { title: '键盘快捷键', description: '消息发送快捷键' },
  tools: { title: '分析能力', description: '当前已启用的代码阅读与静态分析能力' },
};

export function SettingsPanel(props: SettingsPanelProps) {
  const [active, setActive] = useState<SettingsSection>(props.initialSection ?? 'appearance');
  const copy = sectionCopy[active];

  useEffect(() => {
    if (props.open && props.initialSection) {
      setActive(props.initialSection);
    }
  }, [props.open, props.initialSection]);

  // 面板声明了 Esc 关闭，显式监听以确保焦点不在对话框内时同样生效。
  useEffect(() => {
    if (!props.open) return;
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') props.onClose();
    };
    document.addEventListener('keydown', handleKeyDown);
    return () => document.removeEventListener('keydown', handleKeyDown);
  }, [props.open, props.onClose]);

  return (
    <Modal
      open={props.open}
      onCancel={props.onClose}
      footer={null}
      closable={false}
      centered
      width={880}
      // 对话框可访问名称：title 用 sr-only（裁剪隐藏，保留在可访问树），
      // antd 自动关联为 aria-labelledby；header 高度清零且不用 display:none，
      // 避免 display 把标题移出可访问树。
      title={<span className="ms-sr-only">设置</span>}
      className="ms-settings-modal"
      styles={{
        body: { padding: 0 },
        header: { height: 0, margin: 0, padding: 0, overflow: 'hidden' },
      }}
      destroyOnHidden={false}
    >
      <div className="ms-settings-layout">
        <aside className="ms-settings-nav" aria-label="设置分类">
          <div className="ms-settings-brand">
            <SettingOutlined />
            <span>设置</span>
          </div>
          <p className="ms-settings-nav-label">偏好设置</p>
          {sections.map((section) => (
            <button
              key={section.key}
              type="button"
              className="ms-settings-nav-item"
              aria-current={active === section.key ? 'page' : undefined}
              onClick={() => setActive(section.key)}
            >
              {section.icon}
              <span>{section.label}</span>
            </button>
          ))}
          <div className="ms-settings-nav-note">
            <span className="ms-settings-avatar">M</span>
            <span>MiniSCA 工作区</span>
          </div>
        </aside>
        <section className="ms-settings-content">
          <header className="ms-settings-header">
            <div>
              <h2>{copy.title}</h2>
              <p>{copy.description}</p>
            </div>
            <Button
              type="text"
              icon={<CloseOutlined />}
              onClick={props.onClose}
              aria-label="关闭设置"
              title="关闭设置"
            />
          </header>

          {active === 'appearance' && (
            <div className="ms-settings-fields">
              <div className="ms-setting-row">
                <span><strong>应用主题</strong><small>跟随系统或固定使用浅色、深色</small></span>
                <Select
                  value={props.themePref}
                  onChange={props.onThemePref}
                  options={[
                    { value: 'light', label: '浅色' },
                    { value: 'dark', label: '深色' },
                    { value: 'system', label: '跟随系统' },
                  ]}
                  aria-label="应用主题"
                />
              </div>
              <div className="ms-setting-row">
                <span><strong>侧栏样式</strong><small>调整会话条目的信息密度</small></span>
                <Select
                  value={props.sidebarStyle}
                  onChange={props.onSidebarStyle}
                  options={[
                    { value: 'default', label: '默认' },
                    { value: 'compact', label: '紧凑' },
                  ]}
                  aria-label="侧栏样式"
                />
              </div>
              <div className="ms-setting-row">
                <span><strong>会话字号</strong><small>同时调整消息和输入文字</small></span>
                <Select
                  value={props.fontSize}
                  onChange={props.onFontSize}
                  options={[
                    { value: 'small', label: '小' },
                    { value: 'medium', label: '标准' },
                    { value: 'large', label: '大' },
                  ]}
                  aria-label="会话字号"
                />
              </div>
              <div className="ms-setting-row">
                <span><strong>聊天内容宽度</strong><small>消息与输入区始终保持同宽</small></span>
                <Select
                  value={props.chatWidth}
                  onChange={props.onChatWidth}
                  options={[
                    { value: 'standard', label: '标准 · 768 px' },
                    { value: 'wide', label: '宽屏 · 896 px' },
                  ]}
                  aria-label="聊天内容宽度"
                />
              </div>
            </div>
          )}

          {active === 'general' && (
            <div className="ms-settings-fields">
              <div className="ms-setting-row">
                <span><strong>工作区</strong><small>当前桌面工作区</small></span>
                <span className="ms-setting-value">MiniSCA · 本地</span>
              </div>
              <div className="ms-setting-row">
                <span><strong>数据与隐私</strong><small>界面偏好仅保存在当前浏览器</small></span>
                <span className="ms-setting-value">审查会话由服务端保存</span>
              </div>
              <div className="ms-setting-row">
                <span><strong>默认审查范围</strong><small>可在提交需求中提出读取限制</small></span>
                <span className="ms-setting-value">整个代码包</span>
              </div>
              <div className="ms-settings-callout">
                模型接入在「模型与用量」页面维护。
              </div>
            </div>
          )}

          {active === 'keyboard' && (
            <div className="ms-settings-fields">
              <div className="ms-setting-row">
                <span><strong>发送消息</strong><small>选择输入框的主要发送快捷键</small></span>
                <Select
                  value={props.sendKey}
                  onChange={props.onSendKey}
                  options={[
                    { value: 'enter', label: 'Enter' },
                    { value: 'ctrlEnter', label: 'Ctrl / ⌘ + Enter' },
                  ]}
                  aria-label="发送消息快捷键"
                />
              </div>
              <div className="ms-shortcut-list">
                <div><span>换行</span><kbd>{props.sendKey === 'enter' ? 'Shift + Enter' : 'Enter'}</kbd></div>
                <div><span>关闭设置</span><kbd>Esc</kbd></div>
                <div><span>选择 ZIP</span><kbd>Tab + Enter</kbd></div>
              </div>
            </div>
          )}

          {active === 'tools' && <ToolsPanel embedded />}
        </section>
      </div>
    </Modal>
  );
}
