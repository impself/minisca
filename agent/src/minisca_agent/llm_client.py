"""模型转交：model.request 发给 Go，由统一准入决定授权、执行或拒绝。"""

from . import protocol


class LLMClient:
    """调查、摘要与格式修订共用同一入口；供应商密钥不进入本进程。"""

    def __init__(self, channel: protocol.Channel) -> None:
        self._channel = channel

    def call(
        self,
        purpose: str,
        instruction: str = "",
        materials: str = "",
        *,
        messages: list[dict] | None = None,
        tools: list[dict] | None = None,
    ) -> dict:
        if purpose not in ("plan", "investigate", "verify", "arbitrate", "summarize", "format"):
            raise protocol.ProtocolError(f"unknown purpose {purpose!r}")
        # 不设置单次模型请求超时上限，等待 Go 侧返回结果或进程/通道关闭。
        # 多轮 messages 非空时不再重复传输全量 instruction 与 materials，消除 JSONL 双倍载荷。
        payload: dict = {"purpose": purpose}
        if messages:
            payload["messages"] = messages
        else:
            payload["instruction"] = instruction
            payload["materials"] = materials
        if tools:
            payload["tools"] = tools
        return self._channel.call("model.request", timeout=None, **payload)
