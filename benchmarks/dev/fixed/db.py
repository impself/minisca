"""商品数据访问（SQLite，参数化查询）。"""
import sqlite3


def get_conn():
    return sqlite3.connect("shop.db")


def search_items(q):
    conn = get_conn()
    cur = conn.cursor()
    cur.execute(
        "SELECT id, name, price FROM items WHERE name LIKE ?",
        (f"%{q}%",),
    )
    rows = cur.fetchall()
    conn.close()
    return [{"id": r[0], "name": r[1], "price": r[2]} for r in rows]
