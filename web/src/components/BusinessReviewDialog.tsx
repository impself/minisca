import { useId, useRef, useState, type ComponentRef } from 'react';
import { Alert, Flex, Input, Modal, Typography } from 'antd';
import { ApiError, startRun } from '../api';

export function BusinessReviewDialog({ scanId, open, blocked, onClose, onStarted }: {
  scanId: string;
  open: boolean;
  blocked: boolean;
  onClose: () => void;
  onStarted: (runId: string) => void;
}) {
  const rulesId = useId();
  const focusId = useId();
  const rulesInput = useRef<ComponentRef<typeof Input.TextArea>>(null);
  const pendingRequest = useRef<{ signature: string; key: string } | null>(null);
  const [draft, setDraft] = useState('');
  const [focus, setFocus] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const rules = draft.split(/\r?\n/).filter((line) => line.trim());
  const length = Array.from(rules.join('')).length;
  const invalid = rules.some((rule) => rule.includes('\0'));

  const submit = async () => {
    if (submitting || blocked || !rules.length || length > 4000 || invalid) return;
    const requestedFocus = focus.trim();
    const signature = JSON.stringify([rules, requestedFocus]);
    if (pendingRequest.current?.signature !== signature) {
      pendingRequest.current = { signature, key: crypto.randomUUID() };
    }
    setSubmitting(true);
    setError(null);
    try {
      const runId = await startRun(scanId, requestedFocus, pendingRequest.current.key, [], undefined, false, rules);
      pendingRequest.current = null;
      setDraft('');
      setFocus('');
      onStarted(runId);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '暂未收到提交结果。保留当前内容再次提交会核对同一个请求。');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Modal
      title="按业务规则续审"
      open={open}
      okText="发起业务续审"
      cancelText="取消"
      confirmLoading={submitting}
      okButtonProps={{ disabled: blocked || !rules.length || length > 4000 || invalid }}
      cancelButtonProps={{ disabled: submitting }}
      closable={!submitting}
      keyboard={!submitting}
      maskClosable={false}
      afterOpenChange={(visible) => { if (visible) rulesInput.current?.focus(); }}
      onOk={() => void submit()}
      onCancel={onClose}
    >
      <Flex vertical gap="middle">
        <Typography.Text type="secondary">沿用本会话的源码快照与读取范围，单独保存本次规则和报告。</Typography.Text>
        <Typography.Text type="secondary">
          本次不设模型调用次数和 Token 总量上限，用量仍会记录。
        </Typography.Text>
        <Flex vertical gap="small">
          <label htmlFor={rulesId}>业务规则</label>
          <Input.TextArea
            id={rulesId}
            ref={rulesInput}
            aria-describedby={`${rulesId}-help`}
            aria-invalid={length > 4000 || invalid}
            autoSize={{ minRows: 4, maxRows: 8 }}
            placeholder="例如：只有订单负责人可以确认订单；管理员可处理指定例外。"
            value={draft}
            disabled={submitting}
            onChange={(event) => { setDraft(event.target.value); setError(null); }}
          />
          <Typography.Text id={`${rulesId}-help`} type={length > 4000 || invalid ? 'danger' : 'secondary'}>
            {invalid ? '规则不能包含空字符。' : `每行一条，写明适用条件和允许的例外。已填写 ${rules.length} 条，${length} / 4,000 字符。`}
          </Typography.Text>
        </Flex>
        <Flex vertical gap="small">
          <label htmlFor={focusId}>审查重点（可选）</label>
          <Input
            id={focusId}
            value={focus}
            disabled={submitting}
            onChange={(event) => { setFocus(event.target.value); setError(null); }}
          />
        </Flex>
        {blocked && <Alert type="info" showIcon message="请等待当前审查结束后再提交。" />}
        {error && <Alert type="error" showIcon message={error} />}
      </Flex>
    </Modal>
  );
}
