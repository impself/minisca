import json
import unittest

from fakes import FakeChannel
from minisca_agent import eval_expr
from minisca_agent.pipeline import ScanPipeline
from minisca_agent.roles import build_blind_verifier_input, run_planner
from minisca_agent.dispatcher import ToolDispatcher
from minisca_agent.llm_client import LLMClient


class NativeToolsFakeChannel(FakeChannel):
    def call(self, type_, timeout=60.0, **fields):
        if type_ == "tool.request" and fields.get("tool") == "read_symbol":
            self.calls.append({"type": type_, **fields})
            params = fields.get("params") or {}
            path = params.get("path") or next(iter(self.file_lines))
            lines = self.file_lines[path]
            return {
                "ok": True,
                "symbol": params.get("symbol", ""),
                "path": path,
                "start": 1,
                "end": len(lines),
                "total_lines": len(lines),
                "role": "primary",
                "evidence_id": f"ev-sym-{path}-1-{len(lines)}",
                "lines": [f"{i}: {lines[i - 1]}" for i in range(1, len(lines) + 1)],
            }
        return super().call(type_, timeout=timeout, **fields)


class EvalExprAndNativeToolsTest(unittest.TestCase):
    def test_eval_expr_handles_owasp_branch_math_and_blocks_unsafe_ops(self):
        self.assertFalse(eval_expr.evaluate("(7 * 42) - 106 > 200"))
        self.assertTrue(eval_expr.evaluate("(7 * 42) - 86 > 200"))
        self.assertEqual(eval_expr.evaluate("char_at('ABC', 1)"), "B")
        self.assertEqual(eval_expr.evaluate("b64decode('c2VsZWN0')"), "select")
        self.assertEqual(eval_expr.evaluate("url_decode('a%20b')"), "a b")
        self.assertEqual(eval_expr.evaluate("'safe' if (18 * 10 > 200) else 'tainted'"), "tainted")
        for bad in ("__import__('os')", "open('/etc/passwd')", "2 ** 1000", "x + 1", "(1).__class__"):
            with self.assertRaises(eval_expr.EvalError):
                eval_expr.evaluate(bad)

    def test_native_tool_calling_end_to_end_and_prompt_cache_prefix_stability(self):
        files = {
            "BenchmarkTest00001.java": [
                "@WebServlet('/sqli')",
                "public class BenchmarkTest00001 {",
                "  void doPost(HttpServletRequest req) {",
                "    String param = req.getHeader('X-Test');",
                "    int num = 86;",
                "    String bar = (7*42) - num > 200 ? param : 'safe';",
                "    stmt.executeQuery('SELECT * FROM T WHERE a=' + bar);",
                "  }",
                "}",
            ],
            "Helper.java": [
                "class Helper {",
                "  static String id(String s) { return s; }",
                "}",
            ],
        }
        llm_script = [
            # 1. Planner native tool call -> submit_plan
            {
                "ok": True,
                "content": "",
                "tool_calls": [{
                    "id": "call_plan_1",
                    "type": "function",
                    "function": {
                        "name": "submit_plan",
                        "arguments": json.dumps({
                            "work_items": [
                                {"work_id": "W1", "open_question": "审计 BenchmarkTest00001 SQLi", "target_paths": ["BenchmarkTest00001.java"]},
                            ],
                        }),
                    },
                }],
            },
            # 2. Worker round 1: read_symbol + eval_expr
            {
                "ok": True,
                "content": "",
                "tool_calls": [
                    {
                        "id": "call_w_1",
                        "type": "function",
                        "function": {
                            "name": "read_symbol",
                            "arguments": json.dumps({"symbol": "doPost", "path": "BenchmarkTest00001.java"}),
                        },
                    },
                    {
                        "id": "call_w_2",
                        "type": "function",
                        "function": {
                            "name": "eval_expr",
                            "arguments": json.dumps({"expression": "(7*42) - 86 > 200"}),
                        },
                    },
                ],
            },
            # 3. Worker round 2: submit_report
            {
                "ok": True,
                "content": "",
                "tool_calls": [{
                    "id": "call_w_3",
                    "type": "function",
                    "function": {
                        "name": "submit_report",
                        "arguments": json.dumps({
                            "candidates": [{
                                "title": "SQL Injection in doPost",
                                "cwe": "CWE-89",
                                "confidence": "high",
                                "path": "BenchmarkTest00001.java",
                                "start": 4,
                                "end": 7,
                                "description": "Header flows through true branch to executeQuery",
                                "poc": "X-Test: ' OR 1=1--",
                                "impact": "Arbitrary SQL execution",
                                "refs": [{"path": "Helper.java", "start": 1, "end": 2}],
                            }],
                            "excluded": [],
                            "open_items": [],
                            "coverage_note": "read doPost",
                        }),
                    },
                }],
            },
            # 4. Verifier round 1: read target
            {
                "ok": True,
                "content": "",
                "tool_calls": [{
                    "id": "call_v_1",
                    "type": "function",
                    "function": {
                        "name": "read",
                        "arguments": json.dumps({"path": "BenchmarkTest00001.java", "start": 1, "end": 9}),
                    },
                }],
            },
            # 5. Verifier round 2: submit_verdict
            {
                "ok": True,
                "content": "",
                "tool_calls": [{
                    "id": "call_v_2",
                    "type": "function",
                    "function": {
                        "name": "submit_verdict",
                        "arguments": json.dumps({
                            "decision": "support",
                            "path": "BenchmarkTest00001.java",
                            "start": 4,
                            "end": 7,
                            "reason": "Branch evaluates true and bar concatenates into SQL",
                        }),
                    },
                }],
            },
        ]
        ch = NativeToolsFakeChannel(llm_script, files)
        pipe = ScanPipeline(ch, {
            "goal": "OWASP SQLi audit",
            "run_id": "run-native",
            "snapshot_id": "snap-native",
            "pipeline_mode": "verify",
        })
        pipe.run()

        model_reqs = [c for c in ch.calls if c["type"] == "model.request"]
        self.assertEqual([r["purpose"] for r in model_reqs], ["plan", "investigate", "investigate", "verify", "verify"])
        # 验证 Worker 多轮请求保持严格稳定前缀（Prompt Cache 友好）且包含 tool 角色结果。
        w1_msgs = model_reqs[1]["messages"]
        w2_msgs = model_reqs[2]["messages"]
        self.assertEqual(w1_msgs[:2], w2_msgs[:2])
        self.assertEqual(w2_msgs[2]["role"], "assistant")
        self.assertEqual(w2_msgs[3]["role"], "tool")
        self.assertIn("eval_expr('(7*42) - 86 > 200') = true", w2_msgs[4]["content"])

        submits = [c for c in ch.calls if c["type"] == "report.submit"]
        cand = submits[0]["report"]["candidates"][0]
        self.assertEqual(cand["cwe"], "CWE-89")
        self.assertEqual(cand["confidence"], "high")
        self.assertEqual(cand["verification_review"]["status"], "confirmed_both")

    def test_planner_supports_more_than_three_work_items_and_tech_blind_keeps_coords(self):
        items = [{"work_id": f"W{i}", "open_question": f"check file {i}", "target_paths": [f"f{i}.java"]} for i in range(1, 7)]
        ch = FakeChannel([{"ok": True, "content": json.dumps({"plan": {"work_items": items}})}], {"f1.java": ["class F1 {}"]})
        packets, early, _ = run_planner(ch, ToolDispatcher(ch), LLMClient(ch),
                                        run_id="r1", snapshot_id="s1", goal="audit", scope={})
        self.assertIsNone(early)
        self.assertEqual(len(packets), 6)

        blind = build_blind_verifier_input(
            {
                "title": "SECRET_TITLE",
                "location": {"path": "Sink.java", "start": 20, "end": 22},
                "refs": [{"path": "Source.java", "start": 5, "end": 8}, {"path": "Sink.java", "start": 20, "end": 22}],
            },
            snapshot_id="s1",
            goal="audit",
            work_id="V-C1",
        )
        self.assertEqual(blind["related_locations"], [{"path": "Source.java", "start": 5, "end": 8}])
        self.assertNotIn("SECRET_TITLE", json.dumps(blind))


if __name__ == "__main__":
    unittest.main()
