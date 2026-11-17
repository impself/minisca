import { useState } from 'react';
import { App as AntApp, Button } from 'antd';
import { CheckOutlined, CopyOutlined } from '@ant-design/icons';

// CopyButton 复制一段文本到剪贴板，短暂显示已复制状态。
export function CopyButton({ text, label, showLabel = false }: { text: string; label: string; showLabel?: boolean }) {
  const { message } = AntApp.useApp();
  const [copied, setCopied] = useState(false);

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      message.error('复制失败，请手动选择文本');
    }
  };

  return (
    <Button
      type="text"
      size="small"
      icon={copied ? <CheckOutlined /> : <CopyOutlined />}
      aria-label={copied ? '已复制' : label}
      title={copied ? '已复制' : label}
      onClick={() => void copy()}
    >
      {showLabel && (copied ? '已复制' : label)}
    </Button>
  );
}
