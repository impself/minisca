import { Welcome } from '@ant-design/x';
import { Space, Typography } from 'antd';
import { FileZipOutlined, ProfileOutlined, SafetyOutlined } from '@ant-design/icons';

// 空会话欢迎区域（DESIGN.md 5.1）。发送区域随 S07 交付；当前仅说明流程。
export function WelcomeScreen() {
  return (
    <div className="ms-welcome-area">
      <Welcome
        variant="borderless"
        className="ms-welcome"
        classNames={{ title: 'ms-welcome-title', description: 'ms-welcome-description' }}
        icon={<SafetyOutlined />}
        title="审查源码，逐条核对证据"
        description="上传一个 ZIP，可填写希望重点检查的内容。"
      />
      <Space direction="vertical" size={12} className="ms-welcome-steps">
        <Typography.Text type="secondary">
          <FileZipOutlined style={{ marginRight: 8 }} />
          提交源码：选择一个 ZIP 压缩包
        </Typography.Text>
        <Typography.Text type="secondary">
          <ProfileOutlined style={{ marginRight: 8 }} />
          查看审查记录：Agent 按问题阅读源码并保存执行过程
        </Typography.Text>
        <Typography.Text type="secondary">
          <SafetyOutlined style={{ marginRight: 8 }} />
          核对报告与原文：逐条打开引用核对结论
        </Typography.Text>
      </Space>
      <div className="ms-scope-note">
        <Typography.Paragraph type="secondary">
          分析对象与可读取范围均为整个快照；可在需求中提出限制。发送功能随后续开发开放。
        </Typography.Paragraph>
      </div>
    </div>
  );
}
