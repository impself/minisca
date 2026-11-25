import { useEffect, useState } from 'react';
import { App as AntApp, Dropdown, Tooltip, type MenuProps } from 'antd';
import { RobotOutlined } from '@ant-design/icons';
import { activateModelProfile, ApiError, listModelProfiles, type ModelProfile } from '../api';

// ModelSwitcher 是输入区的生效模型快捷切换器。生效配置是全局的：新审查默认
// 使用它，进行中审查的下一次模型请求也会立即改用切换后的模型。
export function ModelSwitcher() {
  const { message } = AntApp.useApp();
  const [profiles, setProfiles] = useState<ModelProfile[]>([]);
  const [switching, setSwitching] = useState(false);

  // 挂载时读取一次，切换成功后重读，保持与「模型与用量」页面上的操作一致。
  const load = async () => {
    try {
      setProfiles(await listModelProfiles());
    } catch {
      // 读取失败只影响快捷切换，模型仍可在「模型与用量」页面管理。
    }
  };

  useEffect(() => {
    void load();
  }, []);

  const active = profiles.find((profile) => profile.enabled && profile.is_active);

  const switchTo: NonNullable<MenuProps['onClick']> = async ({ key }) => {
    const profile = profiles.find((item) => item.id === key);
    if (switching || !profile || !profile.enabled || profile.is_active) return;
    setSwitching(true);
    try {
      await activateModelProfile(profile.id);
      await load();
      message.success(`已切换生效模型：${profile.name}`);
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : '切换模型失败，请重试');
    } finally {
      setSwitching(false);
    }
  };

  // 已停用的配置只展示不可选：激活接口会顺带把它重新启用。
  const items: MenuProps['items'] = profiles.map((profile) => ({
    key: profile.id,
    label: `${profile.name} · ${profile.model}${profile.is_active ? '（当前）' : ''}${profile.enabled ? '' : '（已停用）'}`,
    disabled: !profile.enabled || profile.is_active || switching,
  }));

  return (
    <Dropdown
      trigger={['click']}
      menu={{ items, selectedKeys: active ? [active.id] : [], onClick: (info) => void switchTo(info) }}
    >
      <Tooltip title="全局生效模型；切换后进行中的审查从下一次模型请求起改用新模型" placement="top">
        <button
          type="button"
          className="ms-tool-pill ms-tool-pill--text"
          aria-label={active ? `切换生效模型，当前为 ${active.name}` : '切换生效模型，当前为服务端默认模型'}
          disabled={switching}
        >
          <RobotOutlined />
          <span className="ms-tool-pill-label ms-model-switch-name">{active ? active.name : '服务端默认模型'}</span>
        </button>
      </Tooltip>
    </Dropdown>
  );
}
