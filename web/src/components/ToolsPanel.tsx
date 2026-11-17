import { useEffect, useState } from 'react';
import { Alert, Skeleton, Tag } from 'antd';
import { ApiError, listTools, type ToolInfo } from '../api';

// ToolsPanel 工具管理视图：平台工具注册表（服务端真实能力与限制）。
// V1 工具为固定集合；V2 起接入的分析器随验收追加注册，不提供假开关。
export function ToolsPanel() {
  const [tools, setTools] = useState<ToolInfo[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    let cancelled = false;
    listTools()
      .then((list) => {
        if (!cancelled) setTools(list);
      })
      .catch((err: Error) => {
        if (!cancelled) setError(err instanceof ApiError ? err.message : '工具注册表加载失败');
      });
    return () => {
      cancelled = true;
    };
  }, []);

  return (
    <div className="ms-workpage">
      <header className="ms-workpage-head">
        <h2>工具管理</h2>
        <p>Agent 可调用的平台工具与真实限制；分析器随版本验收接入，未接入前不提供开关。</p>
      </header>
      {error && <Alert type="error" showIcon message="工具注册表加载失败" description={error} />}
      {!tools && !error && <Skeleton active paragraph={{ rows: 4 }} />}
      <ul className="ms-tools-list">
        {tools?.map((tool) => (
          <li key={tool.name} className="ms-tool-row">
            <div className="ms-tool-head">
              <span className="ms-tool-name ms-mono">{tool.name}</span>
              <Tag color={tool.status === 'available' ? 'success' : 'default'}>
                {tool.status === 'available' ? '已就绪' : tool.status}
              </Tag>
            </div>
            <p className="ms-tool-summary">{tool.summary}</p>
            <p className="ms-tool-limits">
              {Object.entries(tool.limits).map(([key, value]) => (
                <span key={key} className="ms-mono">{key}: {String(value)}</span>
              ))}
            </p>
          </li>
        ))}
      </ul>
    </div>
  );
}
