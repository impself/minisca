import pickle
import subprocess


def run_open(viewer, path):
    # ruleid: minisca.python.cwe78-subprocess-shell
    subprocess.call(f"{viewer} {path}", shell=True)
    # ok: minisca.python.cwe78-subprocess-shell
    subprocess.call([viewer, path], shell=False)


def query_db(conn, title, report_id):
    # ruleid: minisca.python.cwe89-sqlite-format
    conn.execute(f"INSERT INTO reports VALUES ('{title}')")
    # ruleid: minisca.python.cwe89-sqlite-format
    conn.execute("SELECT * FROM reports WHERE id = %d" % report_id)
    # ok: minisca.python.cwe89-sqlite-format
    conn.execute("SELECT * FROM reports WHERE id = ?", (report_id,))


def load_cache(fp, raw):
    # ruleid: minisca.python.cwe502-pickle-load
    data = pickle.load(fp)
    # ok: minisca.python.cwe502-pickle-load
    return data, raw
