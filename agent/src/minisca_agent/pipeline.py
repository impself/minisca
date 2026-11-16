"""调查流水线：组织输入、循环与报告输出。V1 单 Agent；S20 充实无额度路径。"""

import os
import threading

from . import protocol
from .base_agent import BaseAgent
from .dispatcher import ToolDispatcher
from .llm_client import LLMClient


class ScanPipeline:
    """组装阶段：check 模式跑工具与环境探针；run 模式跑调查循环（S20）。"""

    def __init__(self, channel: protocol.Channel, start_message: dict) -> None:
        self._channel = channel
        self._start = start_message
        self._tools = ToolDispatcher(channel)
        self._llm = LLMClient(channel)
        self._finished = False

    # -- check 模式（S15/S16）：工具探针与环境自检 --

    def run_check_probes(self) -> dict:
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
            read = self._tools.read(first_file, 1, 1)
            results["read"] = {"ok": self._tools.ok(read),
                               "evidence_id": read.get("evidence_id", ""),
                               "lines": len((read.get("lines") or []))}
        else:
            results["read"] = {"ok": False, "error": "no file in tree"}
        results["env"] = env_probe()
        return results

    # -- 控制消息处理（Go 下发） --

    def handle_message(self, message: dict) -> None:
        mtype = message.get("type")
        if mtype == "start":
            if message.get("mode") == "check":
                self._run_check(message)
            elif message.get("mode") == "run":
                threading.Thread(target=self.run, daemon=True).start()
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

    # -- run 模式（S20）：无额度运行 → 报告提交 → 结束申请 --

    def run(self) -> None:
        protocol.log("run loop starting")
        agent = BaseAgent(self._channel, self._tools, self._llm,
                          self._start.get("goal", ""))
        try:
            report = agent.run()
            protocol.log("report ready, saving checkpoint")
            # S19：把实际调查状态（用户目标、调查过程、报告草稿）经
            # checkpoint.save 提交，Go 校验身份后保存确认。
            saved = self._channel.call(
                "checkpoint.save",
                params={
                    "version": "1",
                    "state": {
                        "goal": self._start.get("goal", ""),
                        "investigation": agent.snapshot(),
                        "report_draft": report,
                        "stop_reason": report.get("stop_reason", ""),
                    },
                },
            )
            protocol.log(f"checkpoint saved: {saved.get('checkpoint_id', '')}")
            self._channel.call("report.submit", report=report)
            protocol.log("report accepted")
            self._channel.call("run.finish", status="completed")
        except protocol.ProtocolError as exc:
            # 结束申请失败也要如实上报，不能静默退出。
            protocol.log(f"run aborted: {exc}")
        finally:
            self._finished = True

    def save_checkpoint(self, request: dict) -> None:
        self._channel.reply(request, "error", code="not_ready", message="S19 检查点探针在 check 模式")

    def submit_report(self, request: dict) -> None:
        self._channel.reply(request, "error", code="not_ready",
                            message="报告提交由 run 循环发起")

    def finish(self, request: dict) -> None:
        self._channel.reply(request, "error", code="not_ready",
                            message="结束申请由 run 循环发起")


def env_probe() -> dict:
    """S16 环境变量自检：密钥、数据库凭据类变量不得进入本进程。"""
    forbidden_prefixes = ("MINISCA_API", "MINISCA_PG", "PGPASSWORD", "AWS_", "OPENAI_", "ANTHROPIC_")
    leaked = [key for key in os.environ if key.upper().startswith(forbidden_prefixes)]
    return {"ok": not leaked, "leaked": leaked}
