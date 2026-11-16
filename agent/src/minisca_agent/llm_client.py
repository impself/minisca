"""模型转交：model.request 发给 Go，由统一准入决定授权、执行或拒绝。"""

from . import protocol


class LLMClient:
    """调查、摘要与格式修订共用同一入口；供应商密钥不进入本进程。"""

    def __init__(self, channel: protocol.Channel) -> None:
        self._channel = channel

    def call(self, purpose: str, instruction: str, materials: str) -> dict:
        if purpose not in ("investigate", "summarize", "format"):
            raise protocol.ProtocolError(f"unknown purpose {purpose!r}")
        # 真实发送时 Go 侧行上行等待（最长 300s）后才可能超时回错；
        # 这里等得略宽，让 Go 的超时先发生，避免请求悬空到本侧超时。
        return self._channel.call("model.request", timeout=360.0,
                                  purpose=purpose,
                                  instruction=instruction, materials=materials)

    def ok(self, response: dict) -> bool:
        return bool(response.get("ok"))
