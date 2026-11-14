"""汇总统计：路径、状态码与来源分布。"""
from collections import Counter

from .parse import Entry


def top_paths(entries: list[Entry], n: int) -> list[tuple[str, int]]:
    """按出现次数取前 n 个路径；查询串合并为同一路径。"""
    counter = Counter(strip_query(e.path) for e in entries)
    return counter.most_common(n)


def status_distribution(entries: list[Entry]) -> dict[int, int]:
    counter = Counter(e.status for e in entries)
    return dict(sorted(counter.items()))


def top_sources(entries: list[Entry], n: int) -> list[tuple[str, int]]:
    counter = Counter(e.ip for e in entries)
    return counter.most_common(n)


def strip_query(path: str) -> str:
    return path.split("?", 1)[0]
