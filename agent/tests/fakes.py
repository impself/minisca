"""测试共享的假 Channel：模型回复按脚本回放，工具请求按内置文件表应答。"""


class FakeChannel:
    def __init__(self, llm_script, file_lines):
        self.llm_script = list(llm_script)
        self.file_lines = file_lines
        self.calls = []
        self.replies = []

    def call(self, type_, timeout=60.0, **fields):
        self.calls.append({"type": type_, **fields})
        if type_ == "model.request":
            if not self.llm_script:
                return {"ok": False, "reason": "no_grant", "error": "no script left"}
            return self.llm_script.pop(0)
        if type_ == "tool.request":
            tool = fields.get("tool")
            params = fields.get("params") or {}
            if tool == "tree":
                return {"ok": True, "files": [{"path": p} for p in sorted(self.file_lines)], "total": len(self.file_lines)}
            if tool == "attack_surface":
                return {"ok": True, "entrypoints": [], "complete": True, "incomplete_reasons": []}
            if tool == "read":
                path = params["path"]
                lines = self.file_lines[path]
                start = max(1, int(params["start"]))
                end = min(len(lines), int(params["end"]))
                return {
                    "ok": True,
                    "path": path,
                    "start": start,
                    "end": end,
                    "total_lines": len(lines),
                    "role": "primary",
                    "evidence_id": f"ev-{path}-{start}-{end}",
                    "lines": [f"{i}: {lines[i - 1]}" for i in range(start, end + 1)],
                }
            if tool == "symbols":
                return {"ok": True, "tool_version": "go-tree-sitter@v0.25.0", "items": []}
            if tool == "semgrep":
                return {"ok": True, "status": "ok", "tool_version": "semgrep@1.171.0",
                        "rules_version": "minisca-semgrep-v2.0", "scanned_files": 1, "findings": []}
        if type_ == "checkpoint.save":
            return {"ok": True, "checkpoint_id": "cp-v2"}
        return {"ok": True}

    def reply(self, request, type_, **fields):
        self.replies.append({"type": type_, "request_id": request.get("request_id"), **fields})


def request_prompt_text(req: dict) -> str:
    """提取 model.request 实际发送给模型的用户/上下文文本（兼容 messages 与 legacy materials）。"""
    messages = req.get("messages")
    if isinstance(messages, list) and messages:
        return "\n".join(str(m.get("content") or "") for m in messages if m.get("role") != "system")
    return str(req.get("materials") or "")
