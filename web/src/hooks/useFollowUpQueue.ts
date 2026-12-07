import { useCallback, useEffect, useMemo, useRef, useState, type RefObject } from 'react';
import { ApiError, getScan, startRun, type ScanDetail } from '../api';
import { readFollowUpQueues, writeFollowUpQueues, type QueuedFollowUp } from '../followUpQueue';
import type { WorkspaceView } from '../App';

interface FollowUpQueueOptions {
  view: WorkspaceView;
  selectedAgentId: string | null;
  detail: ScanDetail | null;
  prevSelected: RefObject<string | null>;
  refreshScans: (offset?: number, query?: string) => Promise<void>;
  refreshDetail: () => void;
  setSelectedRunId: (runId: string | null) => void;
}

// 跨会话待发送续审队列：按 scanId 持久化到 localStorage，切走或离开页面后
// 仍在后台监控队列所属扫描的运行状态；服务端确认受理并拿到 run_id 后才从队列移除。
export function useFollowUpQueue({
  view,
  selectedAgentId,
  detail,
  prevSelected,
  refreshScans,
  refreshDetail,
  setSelectedRunId,
}: FollowUpQueueOptions) {
  const [queuedByScan, setQueuedByScan] = useState<Record<string, QueuedFollowUp[]>>(readFollowUpQueues);
  const [dispatchingQueueIds, setDispatchingQueueIds] = useState<Record<string, string>>({});
  const queuedByScanRef = useRef(queuedByScan);
  queuedByScanRef.current = queuedByScan;
  const dispatchingScansRef = useRef(new Set<string>());
  const retryAtRef = useRef(new Map<string, number>());

  const updateScanQueue = useCallback((scanId: string, updater: (prev: QueuedFollowUp[]) => QueuedFollowUp[]) => {
    setQueuedByScan((map) => {
      const current = map[scanId] ?? [];
      const nextList = updater(current);
      const nextMap = { ...map };
      if (nextList.length === 0) delete nextMap[scanId];
      else nextMap[scanId] = nextList;
      writeFollowUpQueues(nextMap);
      return nextMap;
    });
  }, []);

  const enqueueFollowUp = useCallback((scanId: string, item: Omit<QueuedFollowUp, 'id' | 'idempotencyKey'>) => {
    const entry: QueuedFollowUp = {
      id: crypto.randomUUID(),
      idempotencyKey: crypto.randomUUID(),
      ...item,
    };
    retryAtRef.current.delete(scanId);
    updateScanQueue(scanId, (prev) => [...prev, entry]);
  }, [updateScanQueue]);

  const removeQueuedFollowUp = useCallback((scanId: string, itemId: string) => {
    updateScanQueue(scanId, (prev) => {
      if (dispatchingScansRef.current.has(scanId) && prev[0]?.id === itemId) return prev;
      return prev.filter((item) => item.id !== itemId);
    });
  }, [updateScanQueue]);

  const clearQueuedFollowUps = useCallback((scanId: string) => {
    updateScanQueue(scanId, (prev) => (
      dispatchingScansRef.current.has(scanId) && prev[0] ? [prev[0]] : []
    ));
  }, [updateScanQueue]);

  const retryQueuedFollowUp = useCallback((scanId: string, itemId: string) => {
    retryAtRef.current.delete(scanId);
    updateScanQueue(scanId, (prev) => prev.map((item) => (
      item.id === itemId
        ? { ...item, error: undefined, idempotencyKey: crypto.randomUUID() }
        : item
    )));
  }, [updateScanQueue]);

  const tryDispatchScanQueue = useCallback(async (scan: ScanDetail) => {
    const scanId = scan.id;
    if (scan.import_status !== 'ready') return;
    if (scan.runs.some((run) => run.status === 'running' || run.status === 'paused')) return;
    if (dispatchingScansRef.current.has(scanId)) return;
    if ((retryAtRef.current.get(scanId) ?? 0) > Date.now()) return;

    const list = queuedByScanRef.current[scanId] ?? [];
    const head = list[0];
    if (!head || head.error) return;

    const dispatch = async () => {
      const latestMap = readFollowUpQueues();
      const latestHead = (latestMap[scanId] ?? [])[0];
      if (!latestHead || latestHead.id !== head.id || latestHead.error) {
        setQueuedByScan(latestMap);
        return;
      }
      dispatchingScansRef.current.add(scanId);
      setDispatchingQueueIds((prev) => ({ ...prev, [scanId]: latestHead.id }));
      try {
        // 服务端确认受理（202 + run_id）后才从本地队列移除，避免请求未到达时丢失。
        await startRun(scanId, latestHead.focus, latestHead.idempotencyKey, latestHead.skillIds, latestHead.carryContext);
        retryAtRef.current.delete(scanId);
        updateScanQueue(scanId, (prev) => prev.filter((item) => item.id !== latestHead.id));
        void refreshScans();
        if (prevSelected.current === scanId) {
          setSelectedRunId(null);
          refreshDetail();
        }
      } catch (err) {
        if (err instanceof ApiError && err.status === 404) {
          updateScanQueue(scanId, () => []);
        } else if (err instanceof ApiError && err.code === 'run_in_progress') {
          retryAtRef.current.set(scanId, Date.now() + 2000);
        } else if (err instanceof ApiError && err.status >= 400 && err.status < 500) {
          // 服务端明确拒绝（如已删技能导致 invalid_skills、参数超限或提交键冲突）：
          // 保留条目并写入错误原因，暂停自动重试，交由用户填回编辑或手动重试。
          const reason = err.message || `续审提交被拒绝（HTTP ${err.status}）`;
          updateScanQueue(scanId, (prev) => prev.map((item) => (
            item.id === latestHead.id ? { ...item, error: reason } : item
          )));
        } else {
          retryAtRef.current.set(scanId, Date.now() + 5000);
        }
      } finally {
        dispatchingScansRef.current.delete(scanId);
        setDispatchingQueueIds((prev) => {
          if (!(scanId in prev)) return prev;
          const next = { ...prev };
          delete next[scanId];
          return next;
        });
      }
    };

    if (typeof navigator !== 'undefined' && navigator.locks) {
      await navigator.locks.request(
        `minisca-dispatch-${scanId}`,
        { ifAvailable: true },
        async (lock) => {
          if (!lock) return;
          await dispatch();
        },
      );
      return;
    }
    await dispatch();
  }, [refreshDetail, refreshScans, updateScanQueue]);

  useEffect(() => {
    if (!detail) return;
    if ((queuedByScan[detail.id]?.length ?? 0) === 0) return;
    void tryDispatchScanQueue(detail);
  }, [detail, queuedByScan, tryDispatchScanQueue]);

  const queuedScanIds = useMemo(
    () => Object.keys(queuedByScan).filter((id) => (queuedByScan[id]?.length ?? 0) > 0),
    [queuedByScan],
  );

  useEffect(() => {
    if (queuedScanIds.length === 0) return;
    let disposed = false;

    const checkBackground = async () => {
      for (const scanId of queuedScanIds) {
        if (disposed) break;
        if (dispatchingScansRef.current.has(scanId)) continue;
        if ((retryAtRef.current.get(scanId) ?? 0) > Date.now()) continue;
        if (queuedByScanRef.current[scanId]?.[0]?.error) continue;
        // 当前页面正在展示并订阅该会话 SSE 时，运行中阶段无需重复轮询详情。
        if (
          view === 'chat' &&
          !selectedAgentId &&
          prevSelected.current === scanId &&
          detail?.id === scanId &&
          detail.runs.some((run) => run.status === 'running' || run.status === 'paused')
        ) {
          continue;
        }
        try {
          const scan = await getScan(scanId);
          if (!disposed) await tryDispatchScanQueue(scan);
        } catch (err) {
          if (err instanceof ApiError && err.status === 404) {
            updateScanQueue(scanId, () => []);
          }
        }
      }
    };

    void checkBackground();
    const timer = window.setInterval(() => {
      void checkBackground();
    }, 2500);
    return () => {
      disposed = true;
      window.clearInterval(timer);
    };
  }, [queuedScanIds, view, selectedAgentId, detail, tryDispatchScanQueue, updateScanQueue]);

  return {
    queuedByScan,
    dispatchingQueueIds,
    setQueuedByScan,
    updateScanQueue,
    enqueueFollowUp,
    removeQueuedFollowUp,
    clearQueuedFollowUps,
    retryQueuedFollowUp,
  };
}
