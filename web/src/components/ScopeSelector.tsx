import { useMemo } from 'react';
import { Select, type SelectProps } from 'antd';
import { AppstoreOutlined, UserOutlined } from '@ant-design/icons';

export type Scope = 'personal' | string; // 'personal' 或项目 ID

interface ScopeSelectorProps {
  value: Scope;
  onChange: (scope: Scope) => void;
  projects: Array<{ id: string; name: string }>;
  loading?: boolean;
}

export function ScopeSelector({ value, onChange, projects, loading = false }: ScopeSelectorProps) {
  const options: SelectProps['options'] = useMemo(() => [
    {
      label: '个人会话',
      value: 'personal',
      icon: <UserOutlined />,
    },
    {
      label: '项目会话',
      options: projects.map((project) => ({
        label: project.name,
        value: project.id,
        icon: <AppstoreOutlined />,
      })),
    },
  ], [projects]);

  return (
    <Select
      value={value}
      onChange={onChange}
      options={options}
      loading={loading}
      className="ms-scope-selector"
      popupClassName="ms-scope-selector-popup"
    />
  );
}
