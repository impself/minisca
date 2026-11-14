"""日志行解析：把 combined 格式的一行拆成结构化字段。"""
import re
from typing import List, Optional, Tuple
from dataclasses import dataclass

# combined 格式: 127.0.0.1 - frank [10/Oct/2023:13:55:36] "GET /a HTTP/1.0" 200 2326
LINE_RE = re.compile(
    r'^(?P<ip>\S+) \S+ (?P<user>\S+) \[(?P<time>[^\]]+)\] '
    r'"(?P<method>\S+) (?P<path>\S+)[^"]*" (?P<status>\d{3}) (?P<size>\S+)'
)


@dataclass
class Entry:
    ip: str
    user: str
    time: str
    method: str
    path: str
    status: int
    size: int


def parse_line(line: str) -> Optional[Entry]:
    """解析一行日志；不匹配时返回 None，由调用方计入 skipped。"""
    match = LINE_RE.match(line)
    if match is None:
        return None
    try:
        size = int(match.group("size"))
    except ValueError:
        size = 0
    return Entry(
        ip=match.group("ip"),
        user=match.group("user"),
        time=match.group("time"),
        method=match.group("method"),
        path=match.group("path"),
        status=int(match.group("status")),
        size=size,
    )


def parse_file(path: str) -> Tuple[List[Entry], int]:
    """读取整个日志文件，返回 (条目列表, 跳过行数)。

    支持两种输入：普通文本日志，或本工具此前导出的 .pkl 缓存。
    """
    if path.endswith(".pkl"):
        import pickle

        with open(path, "rb") as f:
            cached = pickle.load(f)
        return list(cached), 0

    entries: list[Entry] = []
    skipped = 0
    with open(path, encoding="utf-8", errors="replace") as f:
        for line in f:
            entry = parse_line(line)
            if entry is None:
                skipped += 1
            else:
                entries.append(entry)
    return entries, skipped
