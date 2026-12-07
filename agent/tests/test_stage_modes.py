import json
import unittest

from fakes import FakeChannel
from minisca_agent.pipeline import ScanPipeline


class StageModesTest(unittest.TestCase):
    def test_stage_plan_investigate_verify(self):
        files = {
            "a.py": ["def run(x):", "    eval(x)"],
            "b.py": ["def ok():", "    return 1"],
        }
        # 1. stage_plan
        plan_ch = FakeChannel(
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
        inv_ch = FakeChannel(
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
        ver_ch = FakeChannel(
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
