"""Agent 进程入口：hello → start 授权 → 按模式执行 → 退出。

工具与模型请求一律转交 Go；本进程不访问数据库、不持有供应商密钥。
"""

import sys
import threading

from . import AGENT_VERSION, PROTOCOL_VERSION, protocol
from .pipeline import ScanPipeline


def main() -> int:
    protocol.log(f"minisca-agent {AGENT_VERSION} protocol {PROTOCOL_VERSION}")
    pipeline_holder = []

    def on_start(message):
        for key in ("executor_id", "scan_id", "snapshot_id"):
            if not message.get(key):
                channel.reply(message, "error", code="protocol_error",
                              message=f"start missing {key}")
                return
        channel.bind_identity(message)
        channel.reply(message, "start.accepted", agent_version=AGENT_VERSION)
        pipeline = ScanPipeline(channel, message)
        pipeline_holder.append(pipeline)
        # 探针与调查循环都会阻塞等待应答；必须在 serve 线程之外执行，
        # 否则应答分派与执行体互相等待（死锁）。
        if message.get("mode") in (
            "check",
            "run",
            "source_probe",
            "source_review",
            "stage_plan",
            "stage_investigate",
            "stage_verify",
        ):
            threading.Thread(target=pipeline.handle_message,
                             args=(message,), daemon=True).start()

    def on_message(message):
        mtype = message.get("type")
        if mtype == "hello":
            channel.reply(message, "hello.ack", agent_version=AGENT_VERSION,
                          protocol_version=PROTOCOL_VERSION)
            return
        if mtype == "start":
            on_start(message)
            return
        pipeline = pipeline_holder[0] if pipeline_holder else None
        if pipeline is None:
            channel.reply(message, "error", code="not_authorized",
                          message="start 授权前不接受执行消息")
            return
        pipeline.handle_message(message)

    channel = protocol.Channel(on_message)
    reader = threading.Thread(target=channel.serve, daemon=True)
    reader.start()

    # check 模式的探针线程结束时整个进程随之退出；run 模式由 run.finish
    # 或 cancel 决定。stdin 关闭同样结束。
    while reader.is_alive():
        reader.join(timeout=0.5)
        if pipeline_holder and pipeline_holder[0].done():
            break
    return 0


if __name__ == "__main__":
    sys.exit(main())
