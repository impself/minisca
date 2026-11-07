"""创建并填充 shop.db（开发环境运行，正式审计只读源码）。"""
import sqlite3

conn = sqlite3.connect("shop.db")
conn.execute("CREATE TABLE IF NOT EXISTS items (id INTEGER PRIMARY KEY, name TEXT, price REAL)")
conn.execute("DELETE FROM items")
conn.executemany(
    "INSERT INTO items (name, price) VALUES (?, ?)",
    [
        ("机械键盘", 299.0),
        ("无线鼠标", 99.0),
        ("USB-C 数据线", 19.0),
    ],
)
conn.commit()
conn.close()
print("shop.db ready: 3 items")
