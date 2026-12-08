import json
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "src"))

from fakes import request_prompt_text  # noqa: E402
from minisca_agent.base_agent import BaseAgent  # noqa: E402
from minisca_agent.dispatcher import ToolDispatcher  # noqa: E402
from minisca_agent.llm_client import LLMClient  # noqa: E402
from minisca_agent.pipeline import ScanPipeline  # noqa: E402


class _FakeChannel:
    def __init__(self, llm_script: list[dict], files: dict[str, list[str]]) -> None:
        self.llm_script = list(llm_script)
        self.files = files
        self.calls: list[dict] = []

    def call(self, type_: str, **fields) -> dict:
        self.calls.append({"type": type_, **fields})
        if type_ == "model.request":
            if not self.llm_script:
                return {"ok": False, "reason": "user_paused", "error": "user paused"}
            return self.llm_script.pop(0)
        if type_ == "tool.request":
            tool = fields.get("tool")
            params = fields.get("params") or {}
            if tool == "tree":
                return {
                    "ok": True,
                    "files": [{"path": p, "lines": len(lines)} for p, lines in self.files.items()],
                }
            if tool == "read":
                path = params["path"]
                start = int(params.get("start") or 1)
                end = int(params.get("end") or len(self.files[path]))
                lines = self.files[path][start - 1 : end]
                return {
                    "ok": True,
                    "role": "primary",
                    "evidence_id": f"ev-{path}-{start}-{end}",
                    "path": path,
                    "start": start,
                    "end": end,
                    "total_lines": len(self.files[path]),
                    "lines": lines,
                }
            if tool == "search":
                return {"ok": True, "hits": []}
        if type_ == "checkpoint.save":
            return {"checkpoint_id": "cp-resumed-1"}
        if type_ == "report.submit":
            return {"type": "report.accepted"}
        if type_ == "round.report":
            return {"type": "round.ack"}
        if type_ == "run.finish":
            return {"type": "run.finish.ack"}
        return {"ok": True}


class ResumeCheckpointTests(unittest.TestCase):
    def test_base_agent_resumes_read_spans_and_rounds(self) -> None:
        file_lines = {"app.py": ["import os", "os.system(user_cmd)"]}
        prior = {
            "rounds_used": 3,
            "read_spans": [
                {
                    "evidence_id": "ev-app.py-1-2",
                    "path": "app.py",
                    "start": 1,
                    "end": 2,
                    "role": "primary",
                }
            ],
            "autochecker": {"tentative_verdict": "suspect_cwe78"},
            "transcript": [
                "read app.py 1-2 [primary]（共 2 行，evidence ev-app.py-1-2）:\n     1\timport os\n     2\tos.system(user_cmd)",
                "—— 第 2 轮：发现 os.system",
            ],
        }
        ch = _FakeChannel(
            [
                {
                    "ok": True,
                    "content": json.dumps(
                        {
                            "report": {
                                "candidates": [
                                    {
                                        "title": "命令注入",
                                        "path": "app.py",
                                        "start": 1,
                                        "end": 2,
                                        "description": "os.system 执行用户输入",
                                        "impact": "rce",
                                    }
                                ],
                                "excluded": [],
                                "open_items": [],
                                "coverage_note": "done",
                            }
                        }
                    ),
                }
            ],
            file_lines,
        )
        agent = BaseAgent(
            ch,
            ToolDispatcher(ch),
            LLMClient(ch),
            "查命令注入",
            resume_state=prior,
        )
        report = agent.run()
        self.assertEqual(report["stop_reason"], "model_concluded")
        model_req = next(c for c in ch.calls if c["type"] == "model.request")
        prompt_text = request_prompt_text(model_req)
        self.assertIn("os.system(user_cmd)", prompt_text)
        self.assertIn("第 2 轮：发现 os.system", prompt_text)
        round_evt = next(c for c in ch.calls if c["type"] == "round.report")
        self.assertEqual(round_evt["round"], 3)
        self.assertEqual([c for c in ch.calls if c.get("tool") == "read"], [])

    def test_pipeline_verify_resumes_from_worker_stage_without_planner(self) -> None:
        files = {"cli.py": ["import subprocess", "subprocess.call(cmd, shell=True)"]}
        phase1_script = [
            # 1. Planner
            {
                "ok": True,
                "content": json.dumps(
                    {"plan": {"work_items": [{"work_id": "W1", "open_question": "查命令注入", "target_paths": ["cli.py"]}]}}
                ),
            },
            # 2. Worker round 1: read
            {
                "ok": True,
                "content": json.dumps(
                    {
                        "actions": [{"tool": "read", "path": "cli.py", "start": 1, "end": 2}],
                        "note": "读取 cli.py",
                    }
                ),
            },
            # 3. Worker round 2: budget exhausted
            {"ok": False, "reason": "user_paused", "error": "user paused"},
        ]
        ch1 = _FakeChannel(phase1_script, files)
        ScanPipeline(
            ch1,
            {"goal": "审查 cli.py", "run_id": "run-1", "snapshot_id": "snap-1", "pipeline_mode": "verify"},
        ).run()

        cp1 = next(c for c in ch1.calls if c["type"] == "checkpoint.save")["params"]["state"]
        self.assertEqual(cp1["stage"], "worker")
        self.assertEqual(cp1["stop_reason"], "user_paused")
        self.assertTrue(cp1["investigation"]["read_spans"])

        phase2_script = [
            # Resumed Worker concludes directly using saved read_spans
            {
                "ok": True,
                "content": json.dumps(
                    {
                        "report": {
                            "candidates": [
                                {
                                    "title": "命令注入",
                                    "path": "cli.py",
                                    "start": 1,
                                    "end": 2,
                                    "description": "shell=True",
                                    "impact": "rce",
                                }
                            ],
                            "excluded": [],
                            "open_items": [],
                            "coverage_note": "done",
                        }
                    }
                ),
            },
            # Verifier read + affirm
            {"ok": True, "content": json.dumps({"actions": [{"tool": "read", "path": "cli.py", "start": 1, "end": 2}]})},
            {
                "ok": True,
                "content": json.dumps(
                    {"verdict": {"decision": "support", "path": "cli.py", "start": 1, "end": 2, "reason": "confirmed"}}
                ),
            },
        ]
        ch2 = _FakeChannel(phase2_script, files)
        ScanPipeline(
            ch2,
            {
                "goal": "审查 cli.py",
                "run_id": "run-1",
                "snapshot_id": "snap-1",
                "pipeline_mode": "verify",
                "resume_checkpoint": cp1,
            },
        ).run()

        purposes = [c["purpose"] for c in ch2.calls if c["type"] == "model.request"]
        self.assertNotIn("plan", purposes)
        self.assertEqual(purposes, ["investigate", "verify", "verify"])
        cp2 = next(c for c in ch2.calls if c["type"] == "checkpoint.save")["params"]["state"]
        self.assertEqual(cp2["stage"], "done")
        submit = next(c for c in ch2.calls if c["type"] == "report.submit")["report"]
        self.assertEqual(submit["stop_reason"], "model_concluded")
        self.assertEqual(submit["candidates"][0]["verification_review"]["status"], "confirmed_both")

    def test_pipeline_user_pause_resumes_from_worker_stage(self) -> None:
        files = {"cli.py": ["import subprocess", "subprocess.call(cmd, shell=True)"]}
        report = {
            "report": {
                "candidates": [
                    {
                        "title": "命令注入",
                        "path": "cli.py",
                        "start": 1,
                        "end": 2,
                        "description": "shell=True",
                        "impact": "rce",
                    }
                ],
                "excluded": [],
                "open_items": [],
                "coverage_note": "done",
            }
        }
        phase1_script = [
            {"ok": True, "content": json.dumps(
                {"plan": {"work_items": [{"work_id": "W1", "open_question": "查命令注入", "target_paths": ["cli.py"]}]}})},
            {"ok": True, "content": json.dumps(
                {"actions": [{"tool": "read", "path": "cli.py", "start": 1, "end": 2}], "note": "读取 cli.py"})},
            # 用户暂停：当前轮次的工具执行完后，下一次模型请求被 Go 拒绝。
            {"ok": False, "reason": "user_paused", "error": "用户请求暂停，本次模型请求未发送"},
        ]
        ch1 = _FakeChannel(phase1_script, files)
        ScanPipeline(
            ch1,
            {"goal": "审查 cli.py", "run_id": "run-1", "snapshot_id": "snap-1", "pipeline_mode": "verify"},
        ).run()

        cp1 = next(c for c in ch1.calls if c["type"] == "checkpoint.save")["params"]["state"]
        self.assertEqual(cp1["stage"], "worker")
        self.assertEqual(cp1["stop_reason"], "user_paused")
        self.assertTrue(cp1["investigation"]["read_spans"])
        paused = next(c for c in ch1.calls if c["type"] == "report.submit")["report"]
        self.assertEqual(paused["stop_reason"], "user_paused")

        # 恢复后沿用已读区间直接续跑：不重新规划，调查员直接给出结论。
        phase2_script = [
            {"ok": True, "content": json.dumps(report)},
            {"ok": True, "content": json.dumps({"actions": [{"tool": "read", "path": "cli.py", "start": 1, "end": 2}]})},
            {"ok": True, "content": json.dumps(
                {"verdict": {"decision": "support", "path": "cli.py", "start": 1, "end": 2, "reason": "confirmed"}})},
        ]
        ch2 = _FakeChannel(phase2_script, files)
        ScanPipeline(
            ch2,
            {
                "goal": "审查 cli.py",
                "run_id": "run-1",
                "snapshot_id": "snap-1",
                "pipeline_mode": "verify",
                "resume_checkpoint": cp1,
            },
        ).run()
        purposes = [c["purpose"] for c in ch2.calls if c["type"] == "model.request"]
        self.assertNotIn("plan", purposes)
        submit = next(c for c in ch2.calls if c["type"] == "report.submit")["report"]
        self.assertEqual(submit["stop_reason"], "model_concluded")

    def test_pipeline_verify_resumes_mid_verifier_only_unverified(self) -> None:
        files = {
            "a.py": ["exec(x)"],
            "b.py": ["eval(y)"],
        }
        phase1_script = [
            # Planner
            {
                "ok": True,
                "content": json.dumps(
                    {
                        "plan": {
                            "work_items": [
                                {"work_id": "W1", "open_question": "查代码执行", "target_paths": ["a.py", "b.py"]}
                            ]
                        }
                    }
                ),
            },
            # Worker reads both and submits two candidates
            {
                "ok": True,
                "content": json.dumps(
                    {
                        "actions": [
                            {"tool": "read", "path": "a.py", "start": 1, "end": 1},
                            {"tool": "read", "path": "b.py", "start": 1, "end": 1},
                        ],
                        "note": "读取两处文件",
                    }
                ),
            },
            {
                "ok": True,
                "content": json.dumps(
                    {
                        "report": {
                            "candidates": [
                                {"title": "C1", "path": "a.py", "start": 1, "end": 1, "description": "exec", "impact": "rce"},
                                {"title": "C2", "path": "b.py", "start": 1, "end": 1, "description": "eval", "impact": "rce"},
                            ],
                            "excluded": [],
                            "open_items": [],
                            "coverage_note": "done",
                        }
                    }
                ),
            },
            # Verifier 1 confirms C1
            {"ok": True, "content": json.dumps({"actions": [{"tool": "read", "path": "a.py", "start": 1, "end": 1}]})},
            {"ok": True, "content": json.dumps({"verdict": {"decision": "support", "path": "a.py", "start": 1, "end": 1, "reason": "ok"}})},
            # Verifier 2 已取证 b.py，下一次模型请求因预算被拒
            {"ok": True, "content": json.dumps({"actions": [{"tool": "read", "path": "b.py", "start": 1, "end": 1}]})},
            {"ok": False, "reason": "user_paused", "error": "user paused"},
        ]
        ch1 = _FakeChannel(phase1_script, files)
        ScanPipeline(
            ch1,
            {"goal": "审查", "run_id": "run-2", "snapshot_id": "snap-2", "pipeline_mode": "verify"},
        ).run()

        cp1 = next(c for c in ch1.calls if c["type"] == "checkpoint.save")["params"]["state"]
        self.assertEqual(cp1["stage"], "verifier")
        self.assertEqual(cp1["stop_reason"], "user_paused")
        self.assertEqual(cp1["report_draft"]["candidates"][0]["verification_review"]["status"], "confirmed_both")
        self.assertEqual(cp1["report_draft"]["candidates"][1]["verification_review"]["status"], "unverified")
        vc2_state = next(v for v in cp1["verifier_snapshots"] if v.get("work_id") == "V-C2")
        self.assertTrue(vc2_state["read_spans"])

        phase2_script = [
            # 恢复后 V-C2 凭已恢复的取证直接出结论，不再重新读取。
            {"ok": True, "content": json.dumps({"verdict": {"decision": "support", "path": "b.py", "start": 1, "end": 1, "reason": "ok"}})},
        ]
        ch2 = _FakeChannel(phase2_script, files)
        ScanPipeline(
            ch2,
            {
                "goal": "审查",
                "run_id": "run-2",
                "snapshot_id": "snap-2",
                "pipeline_mode": "verify",
                "resume_checkpoint": cp1,
            },
        ).run()

        purposes = [c["purpose"] for c in ch2.calls if c["type"] == "model.request"]
        self.assertEqual(purposes, ["verify"])
        reads = [(c["role"], c["work_id"]) for c in ch2.calls if c.get("tool") == "read"]
        self.assertEqual(reads, [])
        verify_req = next(c for c in ch2.calls if c["type"] == "model.request")
        self.assertIn("eval(y)", request_prompt_text(verify_req))
        submit = next(c for c in ch2.calls if c["type"] == "report.submit")["report"]
        self.assertEqual(submit["stop_reason"], "model_concluded")
        self.assertEqual(submit["candidates"][0]["verification_review"]["work_id"], "V-C1")
        self.assertEqual(submit["candidates"][1]["verification_review"]["status"], "confirmed_both")
        self.assertEqual(submit["candidates"][1]["verification_review"]["work_id"], "V-C2")
        self.assertTrue(submit["candidates"][1]["verification_review"]["verifier_refs"])
        self.assertEqual(
            [item for item in submit.get("open_items") or [] if item.get("kind") == "verification_stopped"],
            [],
        )


    def test_pipeline_verify_resumes_planner_stage(self):
        files = {"a.py": ["import os", "os.system(user_cmd)"]}
        phase1_script = [
            # Planner round 1: probe by reading source
            {"ok": True, "content": json.dumps(
                {"actions": [{"tool": "read", "path": "a.py", "start": 1, "end": 2}], "note": "规划探测"}
            )},
            # Planner round 2: budget exhausted before plan
            {"ok": False, "reason": "user_paused", "error": "user paused"},
        ]
        ch1 = _FakeChannel(phase1_script, files)
        ScanPipeline(
            ch1,
            {"goal": "查命令注入", "run_id": "run-3", "snapshot_id": "snap-3", "pipeline_mode": "verify"},
        ).run()

        cp1 = next(c for c in ch1.calls if c["type"] == "checkpoint.save")["params"]["state"]
        self.assertEqual(cp1["stage"], "planner")
        self.assertEqual(cp1["stop_reason"], "user_paused")
        self.assertTrue(cp1["planner"]["read_spans"])

        # 规划上限是 2 轮且第 1 轮已完成：恢复后只剩 1 轮（重做被拒的那轮）。
        # 两条回复都要求继续探测：若恢复后仍拿到完整 2 轮，就会发出两次 plan
        # 请求——规划请求数是区分「轮次上限是否被放宽」的唯一判据。
        probe = json.dumps({"actions": [{"tool": "search", "needle": "system"}]})
        plan_reply = json.dumps({"plan": {"work_items": [{"work_id": "W1", "open_question": "查命令注入"}]}})
        ch2 = _FakeChannel([{"ok": True, "content": probe}, {"ok": True, "content": plan_reply}], files)
        ScanPipeline(
            ch2,
            {
                "goal": "查命令注入",
                "run_id": "run-3",
                "snapshot_id": "snap-3",
                "pipeline_mode": "verify",
                "resume_checkpoint": cp1,
            },
        ).run()

        self.assertEqual([c.get("purpose") for c in ch2.calls if c["type"] == "model.request"].count("plan"), 2)
        plan_rounds = [
            (c["round"], c["status"]) for c in ch2.calls
            if c["type"] == "round.report" and c.get("role") == "planner"
        ]
        self.assertEqual(plan_rounds, [(2, "ok"), (3, "concluded")])
        # 材料沿用已保存的快照布局与第 1 轮取证：不重读文件树，也不重复布局。
        plan_req = next(c for c in ch2.calls if c.get("purpose") == "plan")
        plan_text = request_prompt_text(plan_req)
        self.assertIn("os.system(user_cmd)", plan_text)
        self.assertIn("规划探测", plan_text)
        self.assertEqual(plan_text.count("快照布局："), 1)
        self.assertEqual([c.get("tool") for c in ch2.calls if c.get("tool") == "tree"], [])
        cp2 = next(c for c in ch2.calls if c["type"] == "checkpoint.save")["params"]["state"]
        self.assertEqual(cp2["handoffs"][0]["work_id"], "W1")

    def test_pipeline_verify_planner_resumes_when_none_done(self):
        # 第 1 轮规划请求即暂停：恢复后从第 1 轮继续且不受固定轮次上限限制。
        files = {"a.py": ["import os", "os.system(user_cmd)"]}
        ch1 = _FakeChannel([{"ok": False, "reason": "user_paused", "error": "user paused"}], files)
        ScanPipeline(
            ch1,
            {"goal": "查命令注入", "run_id": "run-4", "snapshot_id": "snap-4", "pipeline_mode": "verify"},
        ).run()
        cp1 = next(c for c in ch1.calls if c["type"] == "checkpoint.save")["params"]["state"]
        self.assertEqual(cp1["stage"], "planner")

        ch2 = _FakeChannel([
            {"ok": True, "content": json.dumps({"actions": [{"tool": "read", "path": "a.py", "start": 1, "end": 2}]})},
            {"ok": True, "content": json.dumps({"plan": {"work_items": [{"work_id": "W1", "open_question": "查命令注入"}]}})},
        ], files)
        ScanPipeline(
            ch2,
            {"goal": "查命令注入", "run_id": "run-4", "snapshot_id": "snap-4",
             "pipeline_mode": "verify", "resume_checkpoint": cp1},
        ).run()
        plan_reqs = [c for c in ch2.calls if c.get("purpose") == "plan"]
        self.assertEqual(len(plan_reqs), 2)
        cp2 = next(c for c in ch2.calls if c["type"] == "checkpoint.save")["params"]["state"]
        self.assertEqual(cp2["handoffs"][0]["work_id"], "W1")


if __name__ == "__main__":
    unittest.main()
