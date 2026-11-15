"""调查流水线：组织输入、循环与报告输出。V1 单 Agent；S20 充实无额度路径。"""

from . import protocol
from .dispatcher import ToolDispatcher
from .llm_client import LLMClient


class ScanPipeline:
    """组装阶段：check 模式跑工具探针；run 模式跑调查循环（S20）。"""

    def __init__(self, channel: protocol.Channel, start_message: dict) -> None:
        self._channel = channel
        self._start = start_message
        self._tools = ToolDispatcher(channel)
        self._llm = LLMClient(channel)
        self._finished = False

    # -- check 模式（S15）：三个工具各发起一次真实请求并回传摘要 --

    def run_check_probes(self) -> dict:
        protocol.log("check probes starting")
        results = {}
        tree = self._tools.tree(limit=5)
        results["tree"] = {"ok": self._tools.ok(tree),
                           "count": len((tree.get("files") or []))}
        search = self._tools.search("needle")
        results["search"] = {"ok": self._tools.ok(search),
                             "count": len((search.get("hits") or []))}
        first_file = ""
        for item in (tree.get("files") or []):
            first_file = item.get("path", "")
            break
        if first_file:
            read = self._tools.read(first_file, 1, 3)
            results["read"] = {"ok": self._tools.ok(read),
                               "evidence_id": read.get("evidence_id", ""),
                               "lines": len((read.get("lines") or []))}
        else:
            results["read"] = {"ok": False, "error": "no file in tree"}
        protocol.log("check probes done")
        return results

    # -- 控制消息处理（Go 下发） --

    def handle_message(self, message: dict) -> None:
        mtype = message.get("type")
        if mtype == "start":
            # start.accepted 已由主流程处理；check 模式在这里发起探针。
            if message.get("mode") == "check":
                self._run_check(message)
            return
        if mtype == "cancel":
            self._channel.reply(message, "cancel.ack")
            return
        if mtype == "resume":
            self._channel.reply(message, "error", code="resume_unsupported",
                                message="V1 不支持恢复")
            return
        self._channel.reply(message, "error", code="unknown_type",
                            message=f"unknown message type {mtype!r}")

    def _run_check(self, message: dict) -> None:
        try:
            results = self.run_check_probes()
            self._channel.reply(message, "check.result", ok=True, probes=results)
        except protocol.ProtocolError as exc:
            self._channel.reply(message, "check.result", ok=False, error=str(exc))
        finally:
            self._finished = True

    def done(self) -> bool:
        return self._finished

    # -- run 模式占位（S20 实现）：检查点与报告 --

    def save_checkpoint(self, request: dict) -> None:
        self._channel.reply(request, "error", code="not_ready", message="S19 交付")

    def submit_report(self, request: dict) -> None:
        self._channel.reply(request, "error", code="not_ready", message="S20 交付")

    def finish(self, request: dict) -> None:
        self._channel.reply(request, "error", code="not_ready", message="S20 交付")
