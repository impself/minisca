"""线程安全动态工作队列（DynamicWorkQueue）：支持并行 Worker 在发现跨模块高危线索时按上限派生子任务。"""

from collections import deque
import threading


class DynamicWorkQueue:
    """有界、去重、支持优雅终结的多线程动态任务队列。"""

    def __init__(
        self,
        initial_items: list[dict],
        *,
        max_total: int = 12,
        max_depth: int = 1,
    ) -> None:
        self._cond = threading.Condition()
        self._max_total = max(len(initial_items), int(max_total))
        self._max_depth = max(0, int(max_depth))
        self._pending: deque[dict] = deque()
        self._active = 0
        self._total_enqueued = 0
        self._spawn_seq = 0
        self._seen_keys: set[str] = set()
        self._results: list[tuple[str, dict, dict]] = []
        for idx, item in enumerate(initial_items):
            entry = dict(item)
            entry.setdefault("work_id", f"W{idx + 1}")
            entry["_depth"] = 0
            self._pending.append(entry)
            self._total_enqueued += 1
            scope = entry.get("scope") or {}
            paths = sorted(str(p) for p in (scope.get("focus_files") or scope.get("owned_files") or []) if p)
            q_norm = " ".join(str(entry.get("open_question") or "").split()).strip().lower()[:120]
            if q_norm:
                self._seen_keys.add(f"{'|'.join(paths)}::{q_norm}")

    def spawn(
        self,
        parent_wid: str,
        parent_depth: int,
        *,
        title: str,
        target_paths: list[str],
        open_question: str,
        base_scope: dict | None = None,
    ) -> tuple[bool, str]:
        clean_title = " ".join(str(title or "").split()).strip()[:120]
        clean_q = str(open_question or "").strip()[:360] or clean_title
        paths = sorted({str(p).strip() for p in (target_paths or []) if isinstance(p, str) and p.strip()})
        if not clean_title and not paths:
            return False, "spawn_subtask 至少需要 title 或 target_paths"
        # 按「目标路径集合 + 归一化问题主题」联合去重，允许针对同一文件的两个不同问题分别派生。
        topic = (clean_title or clean_q).lower()[:120]
        dedup_key = f"{'|'.join(paths)}::{topic}"
        with self._cond:
            if parent_depth >= self._max_depth:
                return False, f"已达最大派生深度（{self._max_depth}），请直接在当前工作项中完成或写入 open_items"
            if self._total_enqueued >= self._max_total:
                return False, f"动态工作队列已达总任务上限（{self._max_total}），请将剩余线索记入 open_items"
            if dedup_key in self._seen_keys:
                return False, "相同目标路径与问题主题已由现有工作项覆盖，无需重复派生"
            self._seen_keys.add(dedup_key)
            self._spawn_seq += 1
            self._total_enqueued += 1
            wid = f"S{self._spawn_seq}"
            item_scope = dict(base_scope) if isinstance(base_scope, dict) else {}
            if paths:
                item_scope["focus_files"] = paths
            self._pending.append({
                "work_id": wid,
                "parent_work_id": str(parent_wid or ""),
                "open_question": f"[由 {parent_wid} 动态派生：{clean_title}] {clean_q}",
                "scope": item_scope,
                "_depth": parent_depth + 1,
            })
            self._cond.notify_all()
            return True, f"已向动态工作队列派生子任务 {wid}（目标：{', '.join(paths) or clean_title}）"

    def claim(self) -> dict | None:
        """领取下一个待执行任务；当队列为空且无活跃执行者时返回 None 表示全部结束。"""
        with self._cond:
            while not self._pending and self._active > 0:
                self._cond.wait(timeout=0.5)
            if not self._pending:
                return None
            item = self._pending.popleft()
            self._active += 1
            return item

    def complete(self, wid: str, report: dict, snapshot: dict) -> None:
        with self._cond:
            self._results.append((wid, report, snapshot))
            self._active = max(0, self._active - 1)
            self._cond.notify_all()

    def results(self) -> list[tuple[str, dict, dict]]:
        with self._cond:
            return list(self._results)

    def spawned_count(self) -> int:
        with self._cond:
            return self._spawn_seq
