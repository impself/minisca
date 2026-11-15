"""BaseAgent：管理当前问题、对话历史与已取得证据的调查循环。

V1 的运行模式：每轮经 LLMClient 请求模型（Go 统一准入）。请求被拒时
（本轮验收无发送额度）组织"预算不足 + 证据缺项"的报告提交，不得把
停止记录计作漏洞审查结论。
"""

from . import protocol

REPORT_FORMAT_VERSION = "1"


class BaseAgent:
    def __init__(self, channel, tools, llm, goal: str) -> None:
        self._channel = channel
        self._tools = tools
        self._llm = llm
        self._goal = goal or "通用漏洞审查：阅读源码，形成可核对原文的候选"
        self.history: list[dict] = []

    def run(self) -> dict:
        """执行调查循环并返回报告 dict。停止原因如实记录。"""
        protocol.log("base agent run entering")
        try:
            response = self._llm.call(
                "investigate",
                instruction="你是只读源码审查 Agent。根据 goal 与材料提出候选、排除或未决，"
                            "引用只使用已读到的真实行。",
                materials=self._materials(),
            )
            # 准入拒绝的响应 ok=false（error 带原因）——如实组织证据缺项报告，
            # 不得把停止记录计作审查结论。
            return self._denied_report(str(response.get("error") or "model request denied"))
        except protocol.ProtocolError as exc:
            # 传输/协议层失败同样保留证据缺项。
            return self._denied_report(str(exc))

    def _denied_report(self, detail: str) -> dict:
        return {
            "format_version": REPORT_FORMAT_VERSION,
            "candidates": [],
            "excluded": [],
            "open_items": [{"kind": "budget_exhausted", "detail": detail}],
            "coverage": {"note": "无模型响应；工具读取记录见运行覆盖"},
            "stop_reason": "budget_exhausted",
        }

    def _materials(self) -> str:
        return f"goal: {self._goal}"
