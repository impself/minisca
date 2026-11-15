"""模型转交：model.request 发给 Go，由统一准入决定授权、执行或拒绝。"""

from . import protocol


class LLMClient:
    """调查、摘要与格式修订共用同一入口；供应商密钥不进入本进程。"""

    def __init__(self, channel: protocol.Channel) -> None:
        self._channel = channel

    def call(self, purpose: str, instruction: str, materials: str) -> dict:
        if purpose not in ("investigate", "summarize", "format"):
            raise protocol.ProtocolError(f"unknown purpose {purpose!r}")
        return self._channel.call("model.request", purpose=purpose,
                                  instruction=instruction, materials=materials)

    def ok(self, response: dict) -> bool:
        return bool(response.get("ok"))
