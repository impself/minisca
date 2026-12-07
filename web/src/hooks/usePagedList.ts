import { useCallback, useEffect, useState } from 'react';
import { ApiError } from '../api';

interface PagedListOptions<T> {
  fetcher: (offset: number, query: string) => Promise<{ items: T[]; total: number }>;
  errorMessage: string;
}

export function usePagedList<T>({ fetcher, errorMessage }: PagedListOptions<T>) {
  const [items, setItems] = useState<T[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [total, setTotal] = useState(0);
  // 当前搜索条件由页面统一保存：分页、重试与提交后的列表刷新保持同一条件。
  const [searchQuery, setSearchQuery] = useState('');
  const refresh = useCallback(async (offset = 0, query = searchQuery) => {
    setLoading(true);
    try {
      const result = await fetcher(offset, query);
      setItems((current) => offset === 0 ? result.items : [...(current ?? []), ...result.items]);
      setTotal(result.total);
      setError(null);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : errorMessage);
    } finally {
      setLoading(false);
    }
  }, [searchQuery]);

  useEffect(() => {
    // 仅首屏加载；搜索、分页、重试和提交后的刷新由对应操作触发，
    // 避免 searchQuery 变化时重复请求。
    void refresh();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  return { items, error, loading, total, refresh, setSearchQuery };
}
