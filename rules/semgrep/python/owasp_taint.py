import html
import os
import requests


def sqli_bad(request, cur):
    name = request.args.get("name")
    # ruleid: minisca.python.taint.cwe89-sqli
    cur.execute(f"SELECT * FROM users WHERE name = '{name}'")


def cmdi_bad(request):
    host = request.args.get("host")
    # ruleid: minisca.python.taint.cwe78-cmdi
    os.system("ping -c 1 " + host)


def path_bad(request):
    fname = request.args.get("file")
    # ruleid: minisca.python.taint.cwe22-pathtraver
    return open("/data/" + fname)


def xss_bad(request):
    value = request.args.get("q")
    # ruleid: minisca.python.taint.cwe79-xss
    return Markup(value)


def xss_safe(request):
    val = html.escape(request.args.get("q"))
    # ok: minisca.python.taint.cwe79-xss
    return Markup(val)


def ssrf_bad(request):
    url = request.args.get("url")
    # ruleid: minisca.python.taint.cwe918-ssrf
    return requests.get(url)


def cookie_bad(resp):
    # ruleid: minisca.python.owasp.cwe614-insecure-cookie
    resp.set_cookie("sid", "abc", secure=False)
