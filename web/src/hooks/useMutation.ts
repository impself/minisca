import { useState } from 'react';
import { App as AntApp } from 'antd';
import { ApiError } from '../api';

// useMutation 收敛「置 pending → 调接口 → 成功提示 → 后续动作 → 失败提示 →
// 清 pending」的样板。pendingKey 存本次操作的身份（行编号等），不传 key
// 的调用用 pendingKey !== null 当布尔 pending。success/failure 逐字由调用方
// 给出；onSuccess 在成功提示之后执行，返回 Promise 时会被等待。
export function useMutation(): {
  pendingKey: string | null;
  run: (options: {
    key?: string;
    action: () => Promise<unknown>;
    success: string;
    failure: string;
    onSuccess?: () => void | Promise<void>;
  }) => Promise<void>;
} {
  const { message } = AntApp.useApp();
  const [pendingKey, setPendingKey] = useState<string | null>(null);

  const run = async ({ key, action, success, failure, onSuccess }: {
    key?: string;
    action: () => Promise<unknown>;
    success: string;
    failure: string;
    onSuccess?: () => void | Promise<void>;
  }) => {
    setPendingKey(key ?? '');
    try {
      await action();
      message.success(success);
      await onSuccess?.();
    } catch (err) {
      message.error(err instanceof ApiError ? err.message : failure);
    } finally {
      setPendingKey(null);
    }
  };

  return { pendingKey, run };
}
