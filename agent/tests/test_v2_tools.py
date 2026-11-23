import unittest

from minisca_agent.base_agent import BaseAgent


class StubChannel:
    def __init__(self, responses=None):
        self.calls = []
        self._responses = list(responses or [])

    def call(self, type_, timeout=60.0, **fields):
        self.calls.append({"type": type_, "timeout": timeout, **fields})
        if self._responses:
            return self._responses.pop(0)
        return {"ok": True}


class StubTools:
    def __init__(self, symbols_resp=None, semgrep_resp=None):
        self.symbols_resp = symbols_resp or {}
        self.semgrep_resp = semgrep_resp or {}

    def ok(self, resp):
        return bool(resp.get("ok"))

    def symbols(self, **kwargs):
        return self.symbols_resp

    def semgrep(self, **kwargs):
        return self.semgrep_resp


class V2ToolsActionTest(unittest.TestCase):
    def test_symbols_formats_ambiguous_and_never_populates_read_spans(self):
        tools = StubTools(symbols_resp={
            "ok": True,
            "tool_version": "go-tree-sitter@v0.25.0",
            "ambiguous": True,
            "items": [
                {"path": "a.go", "start": 2, "end": 4, "language": "go",
                 "role": "definition", "symbol": "Verify", "snippet": "func Verify()"},
                {"path": "b.go", "start": 5, "end": 7, "language": "go",
                 "role": "definition", "symbol": "Verify", "snippet": "func Verify()"},
            ],
        })
        agent = BaseAgent(None, tools, None, "check")
        text = agent._act({"tool": "symbols", "symbol": "Verify"})
        self.assertIn("go-tree-sitter@v0.25.0", text)
        self.assertIn("同名符号歧义", text)
        self.assertEqual(agent._read_spans, [])

        # 未经过 read 取证直接把 symbols 行号写成候选，必须被降级为未决。
        report = agent._final_report({
            "candidates": [{
                "title": "未回读候选",
                "path": "a.go",
                "start": 2,
                "end": 4,
                "description": "d",
                "impact": "i",
            }],
            "excluded": [],
            "open_items": [],
            "coverage_note": "",
        })
        self.assertEqual(report["candidates"], [])
        self.assertEqual(report["open_items"][0]["kind"], "reference_out_of_read")

    def test_semgrep_distinguishes_ok_unsupported_and_failed(self):
        ok_tools = StubTools(semgrep_resp={
            "ok": True,
            "status": "ok",
            "tool_version": "semgrep@1.171.0",
            "rules_version": "minisca-semgrep-v2.0",
            "scanned_files": 2,
            "findings": [{
                "severity": "ERROR",
                "rule_id": "minisca.python.cwe78-subprocess-shell",
                "cwe": "CWE-78",
                "path": "cli.py",
                "start": 10,
                "end": 10,
                "message": "shell=True",
            }],
        })
        agent = BaseAgent(None, ok_tools, None, "check")
        self.assertIn("cli.py:10-10", agent._act({"tool": "semgrep"}))
        self.assertEqual(agent._read_spans, [])

        unsup = StubTools(semgrep_resp={"ok": True, "status": "unsupported", "error": "no rules"})
        agent_u = BaseAgent(None, unsup, None, "check")
        self.assertIn("未支持", agent_u._act({"tool": "semgrep"}))

        failed = StubTools(semgrep_resp={"ok": False, "status": "failed", "error": "boom"})
        agent_f = BaseAgent(None, failed, None, "check")
        out_f = agent_f._act({"tool": "semgrep"})
        self.assertIn("semgrep 失败", out_f)
        self.assertIn("不得据此判为无漏洞", out_f)
