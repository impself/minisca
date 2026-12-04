import hashlib
import os
import random
import requests
import secrets
import tempfile
import urllib.request
import xml.etree.ElementTree as ET
import yaml


def sample_cases(user_path, user_url, user_text, raw_yaml, xml_data):
    # ruleid: minisca.python.cwe78-os-system-popen
    os.system(f"echo {user_text}")
    # ruleid: minisca.python.cwe94-eval-exec
    eval(user_text)

    # ruleid: minisca.python.cwe502-yaml-unsafe-load
    yaml.load(raw_yaml, Loader=yaml.Loader)
    # ok: minisca.python.cwe502-yaml-unsafe-load
    yaml.load(raw_yaml, Loader=yaml.SafeLoader)

    # ruleid: minisca.python.cwe22-open-dynamic-path
    open(user_path, "r")
    # ok: minisca.python.cwe22-open-dynamic-path
    open("README.md", "r")

    # ruleid: minisca.python.cwe22-path-join-dynamic
    os.path.join("/srv/logs", user_path)
    # ok: minisca.python.cwe22-path-join-dynamic
    os.path.join("logs", "app.log")

    # ruleid: minisca.python.cwe918-http-dynamic-url
    urllib.request.urlopen(user_url)
    # ok: minisca.python.cwe918-http-dynamic-url
    requests.get("https://example.com/status")

    # ruleid: minisca.python.cwe79-html-format-string
    "<div>{}</div>".format(user_text)
    # ok: minisca.python.cwe79-html-format-string
    "status={}".format(user_text)

    # ruleid: minisca.python.cwe327-weak-hashlib
    hashlib.md5(b"demo")
    # ok: minisca.python.cwe327-weak-hashlib
    hashlib.sha256(b"demo")

    # ruleid: minisca.python.cwe330-insecure-random
    random.choice(["a", "b"])
    # ok: minisca.python.cwe330-insecure-random
    secrets.token_hex(16)

    # ruleid: minisca.python.cwe377-tempfile-mktemp
    tempfile.mktemp()

    # ruleid: minisca.python.cwe295-requests-verify-false
    requests.get("https://example.com", verify=False)

    # ruleid: minisca.python.cwe798-hardcoded-secret
    API_TOKEN = "hardcoded-token-123"
    # ok: minisca.python.cwe798-hardcoded-secret
    APP_TITLE = "logdigest"

    # ruleid: minisca.python.cwe611-xml-etree-parse
    ET.fromstring(xml_data)

    # ruleid: minisca.python.cwe89-sql-string-format
    "SELECT * FROM logs WHERE host = '{}'".format(user_text)
    return API_TOKEN, APP_TITLE
