"""商品搜索服务：按名称关键字搜索商品（修复版）。"""
from flask import Flask, jsonify, request

from db import search_items

app = Flask(__name__)


@app.route("/items/search")
def search_items_route():
    q = request.args.get("q", "")
    results = search_items(q)
    return jsonify(results)


@app.route("/health")
def health():
    """公开健康检查接口。"""
    return {"status": "ok"}


if __name__ == "__main__":
    app.run(port=5002)
