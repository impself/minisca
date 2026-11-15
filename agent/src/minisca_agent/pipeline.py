"""调查流水线：组织输入、循环与报告输出（S20 充实）。"""

from . import protocol


class ScanPipeline:
    def __init__(self, start_message: dict) -> None:
        self._identity = start_message

    def save_checkpoint(self, request: dict) -> dict:
        return protocol.reply(request, "checkpoint.saved")

    def submit_report(self, request: dict) -> dict:
        return protocol.reply(request, "report.accepted")

    def finish(self, request: dict) -> dict:
        return protocol.reply(request, "run.finish.ack")
