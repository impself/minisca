"""Agent 进程入口：握手 → 已授权循环 → 退出。

未取得 start 授权前只应答 hello 与错误；取得后按消息类型分派。
任何协议错误都返回 error 消息；stdin 关闭即退出。
"""

import sys

from . import AGENT_VERSION, PROTOCOL_VERSION, protocol
from .dispatcher import ToolDispatcher
from .llm_client import LLMClient
from .pipeline import ScanPipeline


def main() -> int:
    sys.stderr.write(f"minisca-agent {AGENT_VERSION} protocol {PROTOCOL_VERSION}\n")
    authorized = False
    session = None
    for line in sys.stdin:
        try:
            message = protocol.read_message(line)
        except protocol.ProtocolError as exc:
            protocol.write_message({"type": "error", "code": "protocol_error", "message": str(exc)})
            continue
        if message is None:
            continue

        mtype = message["type"]
        try:
            if mtype == "hello":
                protocol.write_message(protocol.reply(message, "hello.ack",
                                                     agent_version=AGENT_VERSION,
                                                     protocol_version=PROTOCOL_VERSION))
            elif mtype == "start":
                session = start_session(message)
                authorized = True
                protocol.write_message(protocol.reply(message, "start.accepted",
                                                      agent_version=AGENT_VERSION))
            elif not authorized:
                protocol.write_message(protocol.reply(message, "error",
                                                      code="not_authorized",
                                                      message="start 授权前不接受执行消息"))
            elif mtype == "tool.request":
                protocol.write_message(session["tools"].handle(message))
            elif mtype == "model.request":
                protocol.write_message(session["llm"].handle(message))
            elif mtype == "checkpoint.save":
                protocol.write_message(session["pipeline"].save_checkpoint(message))
            elif mtype == "report.submit":
                protocol.write_message(session["pipeline"].submit_report(message))
            elif mtype == "run.finish":
                protocol.write_message(session["pipeline"].finish(message))
            elif mtype == "cancel":
                protocol.write_message(protocol.reply(message, "cancel.ack"))
                break
            elif mtype == "resume":
                protocol.write_message(protocol.reply(message, "error",
                                                      code="resume_unsupported",
                                                      message="V1 不支持恢复"))
            else:
                protocol.write_message(protocol.reply(message, "error",
                                                      code="unknown_type",
                                                      message=f"unknown message type {mtype!r}"))
        except protocol.ProtocolError as exc:
            protocol.write_message(protocol.reply(message, "error",
                                                  code="protocol_error", message=str(exc)))
    return 0


def start_session(message: dict) -> dict:
    """按 start 授权装配会话组件。身份字段缺失在此处失败。"""
    for key in ("executor_id", "scan_id", "snapshot_id"):
        if not message.get(key):
            raise protocol.ProtocolError(f"start missing {key}")
    return {
        "tools": ToolDispatcher(message),
        "llm": LLMClient(message),
        "pipeline": ScanPipeline(message),
    }


if __name__ == "__main__":
    sys.exit(main())
