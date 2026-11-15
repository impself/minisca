"""工具转交：调查循环通过这里向 Go 请求目录、检索与原文。"""

from . import protocol


class ToolDispatcher:
    """把工具调用转成 tool.request 并等待 Go 的 tool.result。"""

    def __init__(self, channel: protocol.Channel) -> None:
        self._channel = channel

    def tree(self, prefix: str = "", offset: int = 0, limit: int = 20) -> dict:
        return self._channel.call("tool.request", tool="tree",
                                  params={"prefix": prefix, "offset": offset, "limit": limit})

    def search(self, needle: str, from_path: str = "", from_line: int = 1, limit: int = 20) -> dict:
        return self._channel.call("tool.request", tool="search",
                                  params={"needle": needle, "from_path": from_path,
                                          "from_line": from_line, "limit": limit})

    def read(self, path: str, start: int, end: int) -> dict:
        return self._channel.call("tool.request", tool="read",
                                  params={"path": path, "start": start, "end": end})

    def ok(self, response: dict) -> bool:
        return bool(response.get("ok"))
