import { useCallback, useEffect, useState, type RefObject } from 'react';
import { ApiError } from '../api';

interface SelectedDetailOptions<T> {
  selectedId: string | null;
  prevSelected: RefObject<string | null>;
  load: (id: string) => Promise<T>;
  loadErrorMessage: string;
  /** load 成功后是否同时清除旧错误：扫描详情会清，通用会话保留旧错误直到下次加载成功。 */
  clearErrorOnSuccess: boolean;
}

export function useSelectedDetail<T>({
  selectedId,
  prevSelected,
  load,
  loadErrorMessage,
  clearErrorOnSuccess,
}: SelectedDetailOptions<T>) {
  const [detail, setDetail] = useState<T | null>(null);
  const [detailError, setDetailError] = useState<string | null>(null);
  const [detailTick, setDetailTick] = useState(0);
  // 会话切换时清空旧详情；SSE 触发的重取（detailTick 递增）保留当前内容，
  // 避免刷新闪烁与订阅重建。
  useEffect(() => {
    const idChanged = prevSelected.current !== selectedId;
    prevSelected.current = selectedId;
    if (!selectedId) {
      setDetail(null);
      setDetailError(null);
      return;
    }
    if (idChanged) {
      setDetail(null);
      setDetailError(null);
    }
    let cancelled = false;
    load(selectedId)
      .then((data) => {
        if (!cancelled) {
          setDetail(data);
          if (clearErrorOnSuccess) setDetailError(null);
        }
      })
      .catch((err) => {
        if (!cancelled) {
          setDetailError(err instanceof ApiError ? err.message : loadErrorMessage);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [selectedId, detailTick]);
  // SSE 终态事件到达后由工作台触发一次详情重取。
  const refresh = useCallback(() => setDetailTick((tick) => tick + 1), []);
  return { detail, detailError, refresh };
}
