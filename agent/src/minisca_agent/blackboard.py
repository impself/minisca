"""线程安全共享发现黑板（DiscoveryBoard）：供并行 Worker 互通全局架构与安全事实，减少重复探索。"""

import threading


class DiscoveryBoard:
    """轻量只增共享黑板，按 work_id 维护已读游标，避免向同一 Worker 重复推送同一事实。"""

    def __init__(self, max_entries: int = 40) -> None:
        self._lock = threading.Lock()
        self._max_entries = max(1, int(max_entries))
        self._entries: list[dict] = []
        self._seen_keys: set[str] = set()
        self._cursor_by_worker: dict[str, int] = {}

    def post(self, work_id: str, fact: str, ref: str = "") -> tuple[bool, str]:
        clean_fact = " ".join(str(fact or "").split()).strip()[:240]
        clean_ref = str(ref or "").strip()[:120]
        if not clean_fact:
            return False, "fact 不能为空"
        dedup_key = f"{clean_ref}|{clean_fact.lower()}"
        with self._lock:
            if dedup_key in self._seen_keys:
                return False, "相同事实已在共享黑板中记录"
            if len(self._entries) >= self._max_entries:
                return False, "共享黑板已满（已记录足够全局事实）"
            self._seen_keys.add(dedup_key)
            self._entries.append({
                "id": len(self._entries) + 1,
                "work_id": str(work_id or ""),
                "fact": clean_fact,
                "ref": clean_ref,
            })
            return True, f"已发布共享事实 #{len(self._entries)}"

    def drain_new(self, work_id: str) -> list[dict]:
        """返回自上次读取以来其他并行 Worker 新发布的事实。"""
        wid = str(work_id or "")
        with self._lock:
            cursor = self._cursor_by_worker.get(wid, 0)
            fresh = [
                dict(e) for e in self._entries[cursor:]
                if e["work_id"] != wid
            ]
            self._cursor_by_worker[wid] = len(self._entries)
            return fresh

    def snapshot(self) -> list[dict]:
        with self._lock:
            return [dict(e) for e in self._entries]
