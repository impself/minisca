import json
import unittest

from fakes import FakeChannel
from minisca_agent import cwe_playbooks
from minisca_agent.pipeline import ScanPipeline


class P1ArbiterAndPlaybooksTest(unittest.TestCase):
    def test_cwe_playbooks_cover_all_11_owasp_categories_and_aliases(self):
        for alias, expected in [
            ("sqli", "CWE-89"),
            ("xss", "CWE-79"),
            ("cmdi", "CWE-78"),
            ("pathtraver", "CWE-22"),
            ("ldapi", "CWE-90"),
            ("xpathi", "CWE-643"),
            ("trustbound", "CWE-501"),
            ("crypto", "CWE-327"),
            ("hash", "CWE-328"),
            ("weakrand", "CWE-330"),
            ("securecookie", "CWE-614"),
        ]:
            self.assertEqual(cwe_playbooks.normalize_cwe(alias), expected)
            guide = cwe_playbooks.lookup(alias)
            self.assertIn(expected, guide)
            self.assertIn("有效防护", guide)

        inferred = cwe_playbooks.infer_playbook_for_candidate({"cwe": "CWE-614", "title": "Cookie"})
        self.assertIn("setSecure(true)", inferred)

    def test_arbitrate_pipeline_upholds_real_bug_and_rejects_false_positive(self):
        files = {
            "RealSqli.java": [
                "void doPost(HttpServletRequest req) {",
                "  String p = req.getParameter(\"id\");",
                "  stmt.executeQuery(\"SELECT * FROM t WHERE id=\" + p);",
                "}",
            ],
            "SafeCookie.java": [
                "void doPost(HttpServletResponse resp) {",
                "  Cookie c = new Cookie(\"sid\", \"1\");",
                "  c.setSecure(true);",
                "  resp.addCookie(c);",
                "}",
            ],
        }
        llm_script = [
            # 1. Planner
            {"ok": True, "content": json.dumps({"plan": {"work_items": [
                {"work_id": "W1", "open_question": "审计 RealSqli 与 SafeCookie", "target_paths": ["RealSqli.java", "SafeCookie.java"]},
            ]}})},
            # 2. Worker reads both files and consults cwe_guide
            {"ok": True, "content": json.dumps({"actions": [
                {"tool": "read", "path": "RealSqli.java", "start": 1, "end": 4},
                {"tool": "read", "path": "SafeCookie.java", "start": 1, "end": 5},
                {"tool": "cwe_guide", "cwe": "CWE-614"},
            ], "note": "读取目标并核对 CWE-614"})},
            # 3. Worker submits 2 candidates (1 real, 1 FP)
            {"ok": True, "content": json.dumps({"report": {
                "candidates": [
                    {"title": "SQLi", "cwe": "CWE-89", "path": "RealSqli.java", "start": 2, "end": 3, "description": "concat", "impact": "db"},
                    {"title": "Insecure Cookie", "cwe": "CWE-614", "path": "SafeCookie.java", "start": 2, "end": 4, "description": "cookie", "impact": "leak"},
                ],
                "excluded": [], "open_items": [], "coverage_note": "done",
            }})},
            # 4-5. Verifier for C1: insufficient (triggers disputed -> Arbiter)
            {"ok": True, "content": json.dumps({"actions": [{"tool": "read", "path": "RealSqli.java", "start": 1, "end": 4}], "note": "v1"})},
            {"ok": True, "content": json.dumps({"verdict": {"decision": "insufficient", "path": "RealSqli.java", "start": 2, "end": 3, "reason": "不确定 stmt 类型"}})},
            # 6-7. Verifier for C2: exclude (triggers disputed -> Arbiter)
            {"ok": True, "content": json.dumps({"actions": [{"tool": "read", "path": "SafeCookie.java", "start": 1, "end": 5}], "note": "v2"})},
            {"ok": True, "content": json.dumps({"verdict": {"decision": "exclude", "path": "SafeCookie.java", "start": 2, "end": 4, "reason": "已调用 setSecure(true)"}})},
            # 8-9. Arbiter for C1: reads target and upholds via native submit_arbitration
            {"ok": True, "content": "", "tool_calls": [{"id": "a1", "type": "function", "function": {"name": "read", "arguments": json.dumps({"path": "RealSqli.java", "start": 1, "end": 4})}}]},
            {"ok": True, "content": "", "tool_calls": [{"id": "a2", "type": "function", "function": {"name": "submit_arbitration", "arguments": json.dumps({
                "decision": "uphold", "path": "RealSqli.java", "start": 2, "end": 3, "reason": "直接拼接进 executeQuery 且无参数绑定",
            })}}]},
            # 10-11. Arbiter for C2: reads target and rejects (moves FP to excluded!)
            {"ok": True, "content": "", "tool_calls": [{"id": "a3", "type": "function", "function": {"name": "read", "arguments": json.dumps({"path": "SafeCookie.java", "start": 1, "end": 5})}}]},
            {"ok": True, "content": "", "tool_calls": [{"id": "a4", "type": "function", "function": {"name": "submit_arbitration", "arguments": json.dumps({
                "decision": "reject", "path": "SafeCookie.java", "start": 2, "end": 4, "reason": "第 3 行已明确调用 setSecure(true)",
            })}}]},
        ]
        ch = FakeChannel(llm_script, files)
        pipe = ScanPipeline(ch, {
            "goal": "OWASP 仲裁测试",
            "run_id": "run-arb",
            "snapshot_id": "snap-arb",
            "pipeline_mode": "arbitrate",
        })
        pipe.run()

        submits = [c for c in ch.calls if c["type"] == "report.submit"]
        report = submits[0]["report"]
        # C2 被仲裁 reject 后移入 excluded，candidates 只剩 C1 且升级为 arbitrated_confirmed。
        self.assertEqual(len(report["candidates"]), 1)
        self.assertEqual(report["candidates"][0]["title"], "SQLi")
        vr = report["candidates"][0]["verification_review"]
        self.assertEqual(vr["status"], "arbitrated_confirmed")
        self.assertEqual(vr["arbiter_work_id"], "A-C1")
        self.assertEqual(vr["arbiter_refs"][0]["evidence_id"], "ev-RealSqli.java-1-4")

        self.assertEqual(len(report["excluded"]), 1)
        self.assertEqual(report["excluded"][0]["title"], "Insecure Cookie")
        self.assertIn("争议仲裁排除", report["excluded"][0]["reason"])

        # 确认 Arbiter 的读取请求带有 role="arbiter" 归属。
        arb_reads = [c for c in ch.calls if c["type"] == "tool.request" and c.get("role") == "arbiter"]
        self.assertEqual({c["work_id"] for c in arb_reads}, {"A-C1", "A-C2"})

    def test_stage_arbitrate_requires_independent_target_read(self):
        files = {
            "Target.java": ["line1", "line2"],
            "Other.java": ["other1", "other2"],
        }
        ch = FakeChannel([
            {"ok": True, "content": json.dumps({"actions": [{"tool": "read", "path": "Other.java", "start": 1, "end": 2}], "note": "误读其他文件"})},
            {"ok": True, "content": json.dumps({"arbitration": {"decision": "uphold", "path": "Other.java", "start": 1, "end": 2, "reason": "未读目标就支持"}})},
        ], files)
        start = {
            "type": "start",
            "request_id": "req-arb",
            "mode": "stage_arbitrate",
            "run_id": "r1",
            "snapshot_id": "s1",
            "goal": "仲裁",
            "stage_payload": {
                "work_id": "finalize/A-1",
                "snapshot_id": "s1",
                "goal": "仲裁",
                "target_location": {"path": "Target.java", "start": 1, "end": 2},
                "worker_claim": {"title": "SQLi", "cwe": "CWE-89", "description": "concat"},
                "verifier_dissent": {"verdict": "exclude", "reason": "safe"},
            },
        }
        pipe = ScanPipeline(ch, start)
        pipe.handle_message(start)
        self.assertTrue(pipe.done())
        reply = ch.replies[0]
        self.assertTrue(reply["ok"])
        self.assertEqual(reply["stage"], "arbitrate")
        self.assertEqual(reply["arbitration"]["decision"], "uncertain")
        self.assertIn("未独立读取目标位置", reply["arbitration"]["reason"])


if __name__ == "__main__":
    unittest.main()
