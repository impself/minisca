import json
import unittest

from minisca_agent.dispatcher import ToolDispatcher
from minisca_agent.llm_client import LLMClient
from minisca_agent.pipeline import ScanPipeline
from minisca_agent.roles import (
    VerifierAgent,
    build_blind_verifier_input,
    compare_verdicts,
    run_planner,
)


class FakeChannel:
    def __init__(self, llm_script, file_lines):
        self.llm_script = list(llm_script)
        self.file_lines = file_lines
        self.calls = []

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


class V2PipelineAndRolesTest(unittest.TestCase):
    def test_blind_verifier_input_strips_worker_claims(self):
        cand = {
            "title": "SECRET_WORKER_TITLE_命令注入",
            "location": {"path": "cli.py", "start": 10, "end": 12},
            "description": "SECRET_WORKER_DESC",
            "poc": "SECRET_WORKER_POC",
            "impact": "SECRET_WORKER_IMPACT",
            "trace": "SECRET_WORKER_TRACE",
        }
        blind = build_blind_verifier_input(cand, snapshot_id="snap-1", goal="检查 CLI", work_id="V-C1")
        serialized = json.dumps(blind, ensure_ascii=False)
        for forbidden in ("SECRET_WORKER_TITLE", "SECRET_WORKER_DESC", "SECRET_WORKER_POC", "SECRET_WORKER_IMPACT", "candidate"):
            self.assertNotIn(forbidden, serialized)
        self.assertEqual(blind["target_location"], {"path": "cli.py", "start": 10, "end": 12})

    def test_compare_verdicts_matrix(self):
        self.assertEqual(compare_verdicts("candidate", {"decision": "support", "reason": "ok", "refs": []})["status"], "confirmed_both")
        self.assertEqual(compare_verdicts("candidate", {"decision": "exclude", "reason": "safe", "refs": []})["status"], "disputed")
        self.assertEqual(compare_verdicts("candidate", {"decision": "insufficient", "reason": "need more", "refs": []})["status"], "disputed")
        self.assertEqual(compare_verdicts("candidate", None)["status"], "unverified")

    def test_planner_worker_verifier_flow_and_isolation(self):
        file_lines = {"cli.py": ["import subprocess", "subprocess.call(cmd, shell=True)"]}
        llm_script = [
            # 1. Planner
            {"ok": True, "content": json.dumps({"plan": {"work_items": [{"work_id": "W1", "open_question": "查命令注入", "target_paths": ["cli.py"]}]}})},
            # 2. Worker round 1: read
            {"ok": True, "content": json.dumps({"actions": [{"tool": "read", "path": "cli.py", "start": 1, "end": 2}], "note": "读取 cli.py", "tentative_verdict": "suspect_cwe78"})},
            # 3. Worker round 2: submit candidate
            {"ok": True, "content": json.dumps({"report": {"candidates": [{"title": "WORKER_SECRET_TITLE", "path": "cli.py", "start": 1, "end": 2, "description": "WORKER_SECRET_DESC", "impact": "rce"}], "excluded": [], "open_items": [], "coverage_note": "done"}})},
            # 4. Verifier round 1: independent read
            {"ok": True, "content": json.dumps({"actions": [{"tool": "read", "path": "cli.py", "start": 1, "end": 2}], "note": "独立复核 cli.py"})},
            # 5. Verifier round 2: verdict exclude (disputed!)
            {"ok": True, "content": json.dumps({"verdict": {"decision": "exclude", "path": "cli.py", "start": 1, "end": 2, "reason": "仅常量演示，暂无外部入参"}})},
        ]
        ch = FakeChannel(llm_script, file_lines)
        pipe = ScanPipeline(ch, {
            "goal": "审查 cli.py",
            "run_id": "run-1",
            "snapshot_id": "snap-1",
            "pipeline_mode": "verify",
        })
        pipe.run()

        model_reqs = [c for c in ch.calls if c["type"] == "model.request"]
        self.assertEqual([m["purpose"] for m in model_reqs], ["plan", "investigate", "investigate", "verify", "verify"])
        for vr in model_reqs[3:]:
            self.assertNotIn("WORKER_SECRET_TITLE", vr["materials"])
            self.assertNotIn("WORKER_SECRET_DESC", vr["materials"])

        cp_calls = [c for c in ch.calls if c["type"] == "checkpoint.save"]
        self.assertEqual(cp_calls[0]["params"]["version"], "2")

        submits = [c for c in ch.calls if c["type"] == "report.submit"]
        cand = submits[0]["report"]["candidates"][0]
        self.assertEqual(cand["verification_review"]["status"], "disputed")
        self.assertEqual(cand["verification_review"]["verifier_verdict"], "exclude")
        self.assertEqual(cand["verification_review"]["verifier_refs"][0]["evidence_id"], "ev-cli.py-1-2")
        self.assertEqual(cand["verification_review"]["work_id"], "V-C1")
        # 读取归属：worker 会话声明 worker/W1，verifier 会话声明 verifier/V-C1。
        reads = [c for c in ch.calls if c["type"] == "tool.request" and c.get("tool") == "read"]
        self.assertEqual({(c["role"], c["work_id"]) for c in reads}, {("worker", "W1"), ("verifier", "V-C1")})

    def test_prior_findings_reach_planner_and_worker_only(self):
        file_lines = {"cli.py": ["import subprocess", "subprocess.call(cmd, shell=True)"]}
        llm_script = [
            {"ok": True, "content": json.dumps({"plan": {"work_items": [{"work_id": "W1", "open_question": "查命令注入", "target_paths": ["cli.py"]}]}})},
            {"ok": True, "content": json.dumps({"actions": [{"tool": "read", "path": "cli.py", "start": 1, "end": 2}], "note": "读取 cli.py"})},
            {"ok": True, "content": json.dumps({"report": {"candidates": [{"title": "命令注入", "path": "cli.py", "start": 1, "end": 2, "description": "shell=True", "impact": "rce"}], "excluded": [], "open_items": [], "coverage_note": "done"}})},
            {"ok": True, "content": json.dumps({"actions": [{"tool": "read", "path": "cli.py", "start": 1, "end": 2}], "note": "独立复核 cli.py"})},
            {"ok": True, "content": json.dumps({"verdict": {"decision": "support", "path": "cli.py", "start": 1, "end": 2, "reason": "confirmed"}})},
        ]
        ch = FakeChannel(llm_script, file_lines)
        pipe = ScanPipeline(ch, {
            "goal": "审查 cli.py",
            "run_id": "run-1",
            "snapshot_id": "snap-1",
            "pipeline_mode": "verify",
            "prior_findings": "[上一轮审查线索]\n已发现候选（共 1 项）：\n1. 「PRIOR_TITLE_命令注入」 cli.py:1-2 ｜ 未完成独立复核\n",
        })
        pipe.run()

        # 上一轮结论只引导规划与调查；独立复核仍只拿到原始目标。
        model_reqs = [c for c in ch.calls if c["type"] == "model.request"]
        self.assertEqual([m["purpose"] for m in model_reqs], ["plan", "investigate", "investigate", "verify", "verify"])
        for req in model_reqs[:3]:
            self.assertIn("PRIOR_TITLE_命令注入", req["materials"])
        for req in model_reqs[3:]:
            self.assertNotIn("PRIOR_TITLE", req["materials"])
            self.assertNotIn("上一轮审查线索", req["materials"])
            self.assertIn("审查目标：审查 cli.py", req["materials"])

    def test_no_grant_stops_after_single_model_request(self):
        ch = FakeChannel([{"ok": False, "reason": "no_grant", "error": "no key"}], {"a.go": ["package a"]})
        pipe = ScanPipeline(ch, {"goal": "check", "run_id": "r1", "snapshot_id": "s1"})
        pipe.run()
        model_reqs = [c for c in ch.calls if c["type"] == "model.request"]
        self.assertEqual(len(model_reqs), 1)
        submits = [c for c in ch.calls if c["type"] == "report.submit"]
        self.assertEqual(submits[0]["report"]["stop_reason"], "model_unavailable")

    def test_planner_invalid_work_items_gets_format_correction(self):
        file_lines = {"cli.py": ["import subprocess", "subprocess.call(cmd, shell=True)"]}
        llm_script = [
            # work_items 是对象（非数组）：走格式修正轮次，不得崩溃或误记 concluded。
            {"ok": True, "content": json.dumps({"plan": {"work_items": {"W1": "查注入"}}})},
            # target_paths 是字符串：不得被逐字符拆成伪路径。
            {"ok": True, "content": json.dumps({"plan": {"work_items": [
                {"work_id": "W1", "open_question": "查命令注入", "target_paths": "cli.py"}]}})},
        ]
        ch = FakeChannel(llm_script, file_lines)
        packets, early, _ = run_planner(ch, ToolDispatcher(ch), LLMClient(ch),
                                        run_id="r1", snapshot_id="s1", goal="审查 cli.py", scope={})
        self.assertIsNone(early)
        self.assertEqual(packets[0].work_id, "W1")
        self.assertIn("查命令注入", packets[0].open_question)
        self.assertNotIn("重点关注", packets[0].open_question)
        statuses = [c.get("status") for c in ch.calls if c["type"] == "round.report"]
        self.assertIn("format_error", statuses)
        self.assertIn("concluded", statuses)

    def test_planner_unfixable_plan_records_rounds_exhausted_and_falls_back(self):
        file_lines = {"cli.py": ["x = 1"]}
        llm_script = [
            {"ok": True, "content": json.dumps({"plan": {"work_items": "still-not-a-list"}})},
            {"ok": True, "content": "完全不是 JSON"},
        ]
        ch = FakeChannel(llm_script, file_lines)
        packets, early, _ = run_planner(ch, ToolDispatcher(ch), LLMClient(ch),
                                        run_id="r1", snapshot_id="s1", goal="全量审查目标", scope={})
        self.assertIsNone(early)
        self.assertEqual(len(packets), 1)
        self.assertEqual(packets[0].work_id, "W1")
        self.assertEqual(packets[0].open_question, "全量审查目标")
        statuses = [c.get("status") for c in ch.calls if c["type"] == "round.report"]
        self.assertIn("rounds_exhausted", statuses)

    def test_verifier_affirm_requires_independent_target_read(self):
        # Verifier 只读了 two.go 就 support one.go 的目标：不得计为双方独立确认。
        file_lines = {"one.go": ["package one", "func A() {}"],
                      "two.go": ["package two", "func B() {}"]}
        llm_script = [
            {"ok": True, "content": json.dumps({"actions": [
                {"tool": "read", "path": "two.go", "start": 1, "end": 2}], "note": "只读关联文件"})},
            {"ok": True, "content": json.dumps({"verdict": {
                "decision": "support", "path": "two.go", "start": 1, "end": 2, "reason": "看似可触发"}})},
        ]
        ch = FakeChannel(llm_script, file_lines)
        blind = build_blind_verifier_input(
            {"location": {"path": "one.go", "start": 1, "end": 2}},
            snapshot_id="s1", goal="审查", work_id="V-C1")
        verifier = VerifierAgent(ch, ToolDispatcher(ch), LLMClient(ch), blind)
        result, stop = verifier.verify()
        self.assertEqual(stop, "model_concluded")
        self.assertEqual(result["decision"], "insufficient")
        self.assertIn("未读取目标位置", result["reason"])
        self.assertEqual(compare_verdicts("candidate", result)["status"], "disputed")

    def test_verifier_support_appends_target_evidence_ref(self):
        # 引用区间不含目标时，refs 补一条覆盖目标的独立读取证据。
        file_lines = {"one.go": ["package one", "func A() {}"],
                      "two.go": ["package two", "func B() {}"]}
        llm_script = [
            {"ok": True, "content": json.dumps({"actions": [
                {"tool": "read", "path": "one.go", "start": 1, "end": 2}], "note": "读目标"})},
            {"ok": True, "content": json.dumps({"actions": [
                {"tool": "read", "path": "two.go", "start": 1, "end": 2}], "note": "读保护逻辑"})},
            {"ok": True, "content": json.dumps({"verdict": {
                "decision": "support", "path": "two.go", "start": 1, "end": 2, "reason": "目标可触发且无保护"}})},
        ]
        ch = FakeChannel(llm_script, file_lines)
        blind = build_blind_verifier_input(
            {"location": {"path": "one.go", "start": 1, "end": 2}},
            snapshot_id="s1", goal="审查", work_id="V-C1")
        verifier = VerifierAgent(ch, ToolDispatcher(ch), LLMClient(ch), blind)
        result, stop = verifier.verify()
        self.assertEqual(stop, "model_concluded")
        self.assertEqual(result["decision"], "support")
        refs = {(r["path"], r["evidence_id"]) for r in result["refs"]}
        self.assertEqual(refs, {("two.go", "ev-two.go-1-2"), ("one.go", "ev-one.go-1-2")})
        review = compare_verdicts("candidate", result)
        self.assertEqual(review["status"], "confirmed_both")
        self.assertEqual(len(review["verifier_refs"]), 2)
        # 复核会话的读取声明 verifier 归属，供 Go 侧核对独立取证来源。
        reads = [c for c in ch.calls if c["type"] == "tool.request" and c.get("tool") == "read"]
        self.assertEqual(len(reads), 2)
        for read in reads:
            self.assertEqual((read["role"], read["work_id"]), ("verifier", "V-C1"))

    def test_verifier_budget_exhausted_records_run_level_stop(self):
        file_lines = {"cli.py": ["import subprocess", "subprocess.call(cmd, shell=True)"]}
        llm_script = [
            {"ok": True, "content": json.dumps({"plan": {"work_items": [
                {"work_id": "W1", "open_question": "查命令注入"}]}})},
            {"ok": True, "content": json.dumps({"actions": [
                {"tool": "read", "path": "cli.py", "start": 1, "end": 2}], "note": "读取"})},
            {"ok": True, "content": json.dumps({"report": {
                "candidates": [{"title": "命令注入", "path": "cli.py", "start": 1, "end": 2,
                                "description": "shell=True", "impact": "rce"}],
                "excluded": [], "open_items": [], "coverage_note": "done"}})},
            {"ok": False, "reason": "budget_exhausted", "error": "run model budget exhausted"},
        ]
        ch = FakeChannel(llm_script, file_lines)
        pipe = ScanPipeline(ch, {"goal": "审查 cli.py", "run_id": "r1", "snapshot_id": "s1",
                                 "pipeline_mode": "verify"})
        pipe.run()
        submits = [c for c in ch.calls if c["type"] == "report.submit"]
        report = submits[0]["report"]
        self.assertEqual(report["stop_reason"], "budget_exhausted")
        self.assertEqual(report["candidates"][0]["verification_review"]["status"], "unverified")
        self.assertIn("budget_exhausted", report["candidates"][0]["verification_review"]["reason"])
        kinds = [item["kind"] for item in report["open_items"]]
        self.assertIn("verification_stopped", kinds)
