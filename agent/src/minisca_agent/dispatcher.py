"""工具转交：把 tool.request 原样转给 Go，把 tool.result 提供给循环。"""

from . import protocol


class ToolDispatcher:
    def __init__(self, start_message: dict) -> None:
        self._identity = start_message

    def handle(self, request: dict) -> dict:
        # 工具执行由 Go 完成；这里只校验请求形态并转交结果。Go 校验
        # 权限、路径与范围后返回真实片段。
        tool = request.get("tool")
        if tool not in ("tree", "search", "read"):
            return protocol.reply(request, "tool.result",
                                  ok=False, error=f"unknown tool {tool!r}")
        params = request.get("params")
        if not isinstance(params, dict):
            return protocol.reply(request, "tool.result",
                                  ok=False, error="params must be an object")
        return protocol.reply(request, "tool.result", ok=True, tool=tool, params=params)
