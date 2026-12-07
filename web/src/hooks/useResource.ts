import { useEffect, useRef, useState } from 'react';
import { ApiError } from '../api';

// useResource 收敛「effect 里请求 → cancelled 标志 → 404 分支 → reload」的
// 样板：loading 在每次加载前置于 true，已到达的 data 不因 reload 清空；
// error 存展示文本（Error.message，非 Error 值用 errText 兜底）；
// notFound 标记 ApiError 404。
export function useResource<T>(load: () => Promise<T>, deps: unknown[], errText = '加载失败'): {
  data: T | null;
  error: string | null;
  notFound: boolean;
  loading: boolean;
  reload: () => Promise<void>;
} {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notFound, setNotFound] = useState(false);
  const [loading, setLoading] = useState(false);
  const loadRef = useRef(load);
  loadRef.current = load;
  const errTextRef = useRef(errText);
  errTextRef.current = errText;

  const apply = (result: T) => {
    setData(result);
    setError(null);
    setNotFound(false);
  };

  const applyError = (err: unknown) => {
    setNotFound(err instanceof ApiError && err.status === 404);
    setError(err instanceof Error ? err.message : errTextRef.current);
  };

  // reload 不带 cancelled 保护：与组件原先手工调用 load 的行为一致，
  // 且返回 Promise 供「保存后等刷新完成再清 pending」的调用方 await。
  const reload = () => {
    setLoading(true);
    return loadRef.current().then(apply, applyError).finally(() => setLoading(false));
  };

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    loadRef.current()
      .then((result) => {
        if (!cancelled) apply(result);
      })
      .catch((err: unknown) => {
        if (!cancelled) applyError(err);
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps]);

  return { data, error, notFound, loading, reload };
}
