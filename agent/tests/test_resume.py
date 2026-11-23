import json
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "src"))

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
                return {"ok": False, "reason": "budget_exhausted", "error": "budget exhausted"}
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
            max_rounds=4,
            resume_state=prior,
        )
        report = agent.run()
        self.assertEqual(report["stop_reason"], "model_concluded")
        model_req = next(c for c in ch.calls if c["type"] == "model.request")
        self.assertIn("os.system(user_cmd)", model_req["materials"])
        self.assertIn("第 2 轮：发现 os.system", model_req["materials"])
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
            {"ok": False, "reason": "budget_exhausted", "error": "budget exhausted"},
        ]
        ch1 = _FakeChannel(phase1_script, files)
        ScanPipeline(
            ch1,
            {"goal": "审查 cli.py", "run_id": "run-1", "snapshot_id": "snap-1", "pipeline_mode": "verify"},
        ).run()

        cp1 = next(c for c in ch1.calls if c["type"] == "checkpoint.save")["params"]["state"]
        self.assertEqual(cp1["stage"], "worker")
        self.assertEqual(cp1["stop_reason"], "budget_exhausted")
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
            {"ok": False, "reason": "budget_exhausted", "error": "budget exhausted"},
        ]
        ch1 = _FakeChannel(phase1_script, files)
        ScanPipeline(
            ch1,
            {"goal": "审查", "run_id": "run-2", "snapshot_id": "snap-2", "pipeline_mode": "verify"},
        ).run()

        cp1 = next(c for c in ch1.calls if c["type"] == "checkpoint.save")["params"]["state"]
        self.assertEqual(cp1["stage"], "verifier")
        self.assertEqual(cp1["stop_reason"], "budget_exhausted")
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
        self.assertIn("eval(y)", verify_req["materials"])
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


if __name__ == "__main__":
    unittest.main()
