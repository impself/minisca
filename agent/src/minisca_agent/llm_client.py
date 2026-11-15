"""模型转交：model.request 发给 Go，由统一准入决定授权或拒绝。"""

from . import protocol


class LLMClient:
    def __init__(self, start_message: dict) -> None:
        self._identity = start_message

    def handle(self, request: dict) -> dict:
        purpose = request.get("purpose")
        if purpose not in ("investigate", "summarize", "format"):
            return protocol.reply(request, "model.result",
                                  ok=False, error=f"unknown purpose {purpose!r}")
        # 供应商发送由 Go 登记、计费与执行；本进程不接触密钥。
        return protocol.reply(request, "model.result", ok=True, purpose=purpose)
