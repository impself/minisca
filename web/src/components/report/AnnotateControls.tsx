import { useEffect, useState } from 'react';
import { App as AntApp, Button, Input, Popover } from 'antd';
import { CheckCircleOutlined } from '@ant-design/icons';
import { ApiError, annotateRunItem, type CandidateAnnotation } from '../../api';

// verdictMeta 人工判定的显示文案与语义色（候选与排除项各自的取值集）。
const verdictMeta: Record<CandidateAnnotation['kind'], Record<CandidateAnnotation['verdict'], { label: string; color: string }>> = {
  candidate: {
    confirmed: { label: '已确认', color: 'var(--ms-error-text)' },
    false_positive: { label: '误报', color: 'var(--ant-color-text-tertiary)' },
    correct: { label: '', color: '' },
    incorrect: { label: '', color: '' },
  },
  excluded: {
    confirmed: { label: '', color: '' },
    false_positive: { label: '', color: '' },
    correct: { label: '排除正确', color: 'var(--ms-success-text)' },
    incorrect: { label: '排除有误', color: 'var(--ms-warning-text)' },
  },
};

// AnnotateControls 是条目级人工判定操作组：Popover 内填可选理由后提交。
export function AnnotateControls({ scanId, runId, kind, index, annotation, onDone }: {
  scanId: string;
  runId: string;
  kind: CandidateAnnotation['kind'];
  index: number;
  annotation: CandidateAnnotation | undefined;
  onDone: (annotation: CandidateAnnotation) => void;
}) {
  const { message } = AntApp.useApp();
  const [note, setNote] = useState(annotation?.note ?? '');
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const options = Object.entries(verdictMeta[kind]).filter(([, meta]) => meta.label !== '');

  useEffect(() => {
    if (open) setNote(annotation?.note ?? '');
  }, [open, annotation?.note]);

  const submit = async (verdict: CandidateAnnotation['verdict']) => {
    setBusy(true);
    try {
      const next = { kind, item_index: index, verdict, note };
      await annotateRunItem(scanId, runId, next);
      onDone(next);
      setOpen(false);
    } catch (err) {
      message.error(err instanceof ApiError ? `标注失败：${err.message}` : '标注失败，请重试');
    } finally {
      setBusy(false);
    }
  };
  return (
    <Popover
      trigger="click"
      open={open}
      onOpenChange={setOpen}
      title="人工判定与理由"
      content={
        <div className="ms-anno-pop">
          <Input.TextArea
            value={note}
            onChange={(event) => setNote(event.target.value)}
            placeholder="理由（可选，500 字内）"
            rows={2}
            maxLength={500}
            aria-label="标注理由"
          />
          <div className="ms-anno-pop-actions">
            {options.map(([value, meta]) => (
              <Button key={value} size="small" disabled={busy} onClick={() => void submit(value as CandidateAnnotation['verdict'])}>
                {meta.label}
              </Button>
            ))}
          </div>
        </div>
      }
    >
      {annotation ? (
        <span className="ms-anno-badge" style={{ color: verdictMeta[kind][annotation.verdict].color }} role="button" tabIndex={0}>
          <CheckCircleOutlined />
          {verdictMeta[kind][annotation.verdict].label}
          {annotation.note ? <span className="ms-anno-note">：{annotation.note}</span> : null}
        </span>
      ) : (
        <span className="ms-anno-badge ms-anno-badge--pending" role="button" tabIndex={0}>
          待人工核查
        </span>
      )}
    </Popover>
  );
}
