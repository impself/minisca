import json
import unittest

from minisca_agent.pipeline import ScanPipeline


class StageFakeChannel:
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
        return {"ok": True}

    def reply(self, request, type_, **fields):
        self.replies.append({"type": type_, "request_id": request.get("request_id"), **fields})


class StageModesTest(unittest.TestCase):
    def test_stage_plan_investigate_verify(self):
        files = {
            "a.py": ["def run(x):", "    eval(x)"],
            "b.py": ["def ok():", "    return 1"],
        }
        # 1. stage_plan
        plan_ch = StageFakeChannel(
            [{"ok": True, "content": json.dumps({
                "plan": {"work_items": [
                    {"work_id": "W1", "open_question": "检查 eval", "target_paths": ["a.py"]},
                    {"work_id": "W2", "open_question": "检查 b.py", "target_paths": ["b.py"]},
                ]},
            })}],
            files,
        )
        plan_start = {"type": "start", "request_id": "req-p", "mode": "stage_plan", "run_id": "r1", "snapshot_id": "s1", "goal": "查安全"}
        p = ScanPipeline(plan_ch, plan_start)
        p.handle_message(plan_start)
        self.assertTrue(p.done())
        self.assertEqual(len(plan_ch.replies), 1)
        plan_res = plan_ch.replies[0]
        self.assertEqual(plan_res["type"], "stage.result")
        self.assertTrue(plan_res["ok"])
        self.assertEqual(plan_res["stage"], "plan")
        self.assertEqual(len(plan_res["handoffs"]), 2)

        # 2. stage_investigate
        inv_ch = StageFakeChannel(
            [
                {"ok": True, "content": json.dumps({"actions": [{"tool": "read", "path": "a.py", "start": 1, "end": 2}], "note": "读 a.py"})},
                {"ok": True, "content": json.dumps({"report": {"candidates": [{"title": "eval 注入", "path": "a.py", "start": 1, "end": 2, "description": "直接 eval", "impact": "rce"}], "excluded": [], "open_items": [], "coverage_note": "done"}})},
            ],
            files,
        )
        inv_start = {
            "type": "start", "request_id": "req-i", "mode": "stage_investigate",
            "run_id": "r1", "snapshot_id": "s1", "goal": "查安全",
            "stage_payload": plan_res["handoffs"][0],
        }
        inv = ScanPipeline(inv_ch, inv_start)
        inv.handle_message(inv_start)
        self.assertTrue(inv.done())
        inv_res = inv_ch.replies[0]
        self.assertTrue(inv_res["ok"])
        self.assertEqual(inv_res["stage"], "investigate")
        self.assertEqual(len(inv_res["report"]["candidates"]), 1, msg=str(inv_res))

        # 3. stage_verify (blind input)
        ver_ch = StageFakeChannel(
            [
                {"ok": True, "content": json.dumps({"actions": [{"tool": "read", "path": "a.py", "start": 1, "end": 2}], "note": "独立核查"})},
                {"ok": True, "content": json.dumps({"verdict": {"decision": "support", "path": "a.py", "start": 1, "end": 2, "reason": "确认无校验 eval"}})},
            ],
            files,
        )
        ver_start = {
            "type": "start", "request_id": "req-v", "mode": "stage_verify",
            "run_id": "r1", "snapshot_id": "s1", "goal": "查安全",
            "stage_payload": {
                "work_id": "I1/V-C1",
                "snapshot_id": "s1",
                "goal": "查安全",
                "target_location": {"path": "a.py", "start": 1, "end": 2},
                "related_locations": [],
                "open_question": "请独立核查 a.py:1-2",
            },
        }
        ver = ScanPipeline(ver_ch, ver_start)
        ver.handle_message(ver_start)
        self.assertTrue(ver.done())
        ver_res = ver_ch.replies[0]
        self.assertTrue(ver_res["ok"])
        self.assertEqual(ver_res["stage"], "verify")
        self.assertEqual(ver_res["verdict"]["decision"], "support")
        self.assertEqual(len(ver_res["verdict"]["refs"]), 1)


if __name__ == "__main__":
    unittest.main()
