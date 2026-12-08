"""工具转交：调查循环通过这里向 Go 请求目录、检索与原文。"""

from . import protocol


class ToolDispatcher:
    """把工具调用转成 tool.request 并等待 Go 的 tool.result。"""

    def __init__(self, channel: protocol.Channel) -> None:
        self._channel = channel

    def tree(self, prefix: str = "", offset: int = 0, limit: int = 20) -> dict:
        return self._channel.call("tool.request", tool="tree",
                                  params={"prefix": prefix, "offset": offset, "limit": limit})

    def search(
        self,
        needle: str,
        from_path: str = "",
        from_line: int = 1,
        limit: int = 20,
        *,
        path: str = "",
        regex: bool = False,
        case_insensitive: bool = False,
        context_lines: int = 0,
    ) -> dict:
        params: dict = {
            "needle": needle,
            "from_path": from_path,
            "from_line": from_line,
            "limit": limit,
        }
        if path:
            params["path"] = path
        if regex:
            params["regex"] = True
        if case_insensitive:
            params["case_insensitive"] = True
        if context_lines > 0:
            params["context_lines"] = int(context_lines)
        return self._channel.call("tool.request", tool="search", params=params)

    def read(self, path: str, start: int, end: int, *, role: str = "", work_id: str = "") -> dict:
        # role/work_id 声明读取归属（planner/worker/verifier 及其工作项），
        # 供 Go 侧「双方独立确认」核对取证来自独立复核会话。
        return self._channel.call("tool.request", tool="read",
                                  params={"path": path, "start": start, "end": end},
                                  role=role, work_id=work_id)

    def read_symbol(
        self,
        symbol: str,
        path: str = "",
        *,
        include_relations: bool = True,
        role: str = "",
        work_id: str = "",
    ) -> dict:
        params: dict = {"symbol": symbol, "include_relations": bool(include_relations)}
        if path:
            params["path"] = path
        return self._channel.call("tool.request", tool="read_symbol",
                                  params=params, role=role, work_id=work_id)

    def symbols(self, path: str = "", symbol: str = "", mode: str = "all", limit: int = 50) -> dict:
        return self._channel.call("tool.request", tool="symbols",
                                  params={"path": path, "symbol": symbol,
                                          "mode": mode, "limit": limit})

    def semgrep(self, path: str = "", limit: int = 50) -> dict:
        return self._channel.call("tool.request", timeout=90.0, tool="semgrep",
                                  params={"path": path, "limit": limit})

    def attack_surface(self, path: str = "", limit: int = 0) -> dict:
        return self._channel.call("tool.request", tool="attack_surface",
                                  params={"path": path, "limit": limit})

    def skill_read(self, skill_id: str, path: str, start: int = 1, end: int = 120) -> dict:
        return self._channel.call("tool.request", tool="skill_read",
                                  params={"skill_id": skill_id, "path": path,
                                          "start": start, "end": end})

    def ok(self, response: dict) -> bool:
        return bool(response.get("ok"))
