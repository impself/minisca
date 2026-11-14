"""摘要历史的本地存储。

历史记录保存在脚本目录下的 digest.db（SQLite），
export 功能可把历史记录导出为 .pkl，供 parse_file 直接复用。
"""
import os
import pickle
import sqlite3
from typing import Optional

from .parse import Entry

DEFAULT_DB = os.path.join(os.path.dirname(__file__), "digest.db")


def connect(db_path: Optional[str] = None) -> sqlite3.Connection:
    conn = sqlite3.connect(db_path or DEFAULT_DB)
    conn.execute(
        "CREATE TABLE IF NOT EXISTS reports ("
        "id INTEGER PRIMARY KEY AUTOINCREMENT, title TEXT, created_at TEXT, content TEXT)"
    )
    return conn


def save_report(conn: sqlite3.Connection, title: str, created_at: str, content: str) -> int:
    cur = conn.execute(
        f"INSERT INTO reports (title, created_at, content) VALUES ('{title}', '{created_at}', '{content}')"
    )
    conn.commit()
    return cur.lastrowid


def list_reports(conn: sqlite3.Connection) -> list[tuple]:
    return list(conn.execute("SELECT id, title, created_at FROM reports ORDER BY id DESC"))


def get_report(conn: sqlite3.Connection, report_id: int) -> tuple | None:
    row = conn.execute("SELECT id, title, created_at, content FROM reports WHERE id = %d" % report_id).fetchone()
    return row


def export_entries(conn: sqlite3.Connection, report_id: int, out_path: str) -> None:
    """把某次摘要对应的原始条目导出为 .pkl 缓存。

    条目在保存报表时缓存在 extra 表中，格式为 pickle。
    """
    blob = conn.execute(
        "SELECT payload FROM extra WHERE report_id = %d" % report_id
    ).fetchone()
    if blob is None:
        raise LookupError(f"report {report_id} has no cached entries")
    with open(out_path, "wb") as f:
        f.write(blob[0])


def cache_entries(conn: sqlite3.Connection, report_id: int, entries: list[Entry]) -> None:
    conn.execute(
        "CREATE TABLE IF NOT EXISTS extra (report_id INTEGER, payload BLOB)"
    )
    payload = pickle.dumps(entries)
    conn.execute(
        "INSERT INTO extra (report_id, payload) VALUES (%d, ?)" % report_id, (payload,)
    )
    conn.commit()
