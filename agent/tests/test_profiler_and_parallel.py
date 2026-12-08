import json
import threading
import unittest

from fakes import FakeChannel, request_prompt_text
from minisca_agent.pipeline import ScanPipeline


class ThreadSafeRoutingChannel(FakeChannel):
    """按 role/work_id 线程安全路由模型回复，用于真实测试多 Worker 与多 Verifier 并发执行。"""

    def __init__(self, router_fn, file_lines):
        super().__init__([], file_lines)
        self._router = router_fn
        self._lock = threading.Lock()
        self._round_by_key: dict[str, int] = {}

    def call(self, type_, timeout=60.0, **fields):
        with self._lock:
            self.calls.append({"type": type_, **fields})
            if type_ == "model.request":
                purpose = fields.get("purpose", "")
                materials = request_prompt_text(fields)
                key = f"{purpose}:{materials[:80]}"
                step = self._round_by_key.get(key, 0) + 1
                self._round_by_key[key] = step
                return self._router(purpose, materials, step)
        return super().call(type_, timeout=timeout, **fields)


class ProfilerAndParallelTest(unittest.TestCase):
    def test_business_profiler_runs_injects_context_and_parallel_workers_merge_reports(self):
        files = {
            "README.md": ["# ShopApp", "Online store with user orders and admin refunds"],
            "orders.py": ["def get_order(order_id):", "    return db.query(f'SELECT * FROM orders WHERE id={order_id}')"],
            "refund.py": ["def refund(order_id, amount):", "    return bank.transfer(amount)"],
        }
        worker_rounds: dict[str, int] = {}
        verifier_rounds: dict[str, int] = {}
        lock = threading.Lock()

        def router(purpose: str, materials: str, _step: int) -> dict:
            with lock:
                if "当前角色：profiler" in materials:
                    n = worker_rounds.get("profiler", 0) + 1
                    worker_rounds["profiler"] = n
                    if n == 1:
                        return {"ok": True, "content": json.dumps({"actions": [{"tool": "read", "path": "README.md", "start": 1, "end": 2}], "note": "读 README"})}
                    return {"ok": True, "content": "", "tool_calls": [{
                        "id": "bp1", "type": "function",
                        "function": {
                            "name": "submit_business_profile",
                            "arguments": json.dumps({
                                "summary": "电商订单与退款服务",
                                "domain": "电商与支付 / Python",
                                "roles": [
                                    {"name": "普通用户", "permissions": "查看订单", "basis": "source", "refs": [{"path": "README.md", "start": 1, "end": 2}]},
                                    {"name": "管理员", "permissions": "执行退款", "basis": "source", "refs": [{"path": "unread.py", "start": 1, "end": 2}]},
                                ],
                                "core_flows": [{"name": "订单查询与退款", "assets": "订单数据、资金", "entrypoints": ["/orders", "/refund"], "basis": "source", "refs": [{"path": "README.md", "start": 1, "end": 2}]}],
                                "trust_boundaries": [{"boundary": "HTTP -> 业务服务", "detail": "外部输入进入查询与退款", "basis": "source"}],
                                "security_assumptions": [{"kind": "unknown", "detail": "网关层鉴权未在源码中体现"}],
                                "audit_priorities": ["订单 SQL 注入与 IDOR", "退款接口权限与金额校验"],
                            }),
                        },
                    }]}
                if purpose == "plan":
                    # 断言业务画像简报已自动注入给 Planner。
                    self.assertIn("自动业务背景画像", materials)
                    self.assertIn("电商与支付", materials)
                    return {"ok": True, "content": json.dumps({"plan": {"work_items": [
                        {"work_id": "W1", "open_question": "查 orders.py", "target_paths": ["orders.py"]},
                        {"work_id": "W2", "open_question": "查 refund.py", "target_paths": ["refund.py"]},
                    ]}})}
                if purpose == "investigate":
                    wid = "W1" if "work_id=W1" in materials else "W2"
                    target = "orders.py" if wid == "W1" else "refund.py"
                    n = worker_rounds.get(wid, 0) + 1
                    worker_rounds[wid] = n
                    if n == 1:
                        return {"ok": True, "content": json.dumps({"actions": [{"tool": "read", "path": target, "start": 1, "end": 2}], "note": f"读 {target}"})}
                    return {"ok": True, "content": json.dumps({"report": {
                        "candidates": [{"title": f"Issue in {target}", "cwe": "CWE-89" if wid == "W1" else "CWE-862", "path": target, "start": 1, "end": 2, "description": "desc", "impact": "high"}],
                        "excluded": [], "open_items": [], "coverage_note": f"checked {target}",
                    }})}
                if purpose == "verify":
                    target = "orders.py" if "orders.py" in materials else "refund.py"
                    n = verifier_rounds.get(target, 0) + 1
                    verifier_rounds[target] = n
                    if n == 1:
                        return {"ok": True, "content": json.dumps({"actions": [{"tool": "read", "path": target, "start": 1, "end": 2}], "note": f"复核 {target}"})}
                    return {"ok": True, "content": json.dumps({"verdict": {"decision": "support", "path": target, "start": 1, "end": 2, "reason": "confirmed"}})}
            return {"ok": False, "reason": "unexpected"}

        ch = ThreadSafeRoutingChannel(router, files)
        pipe = ScanPipeline(ch, {
            "goal": "结合业务全面审计",
            "run_id": "run-par",
            "snapshot_id": "snap-par",
            "pipeline_mode": "arbitrate",
            "enable_business_profile": True,
            "parallel_workers": 2,
        })
        pipe.run()

        submits = [c for c in ch.calls if c["type"] == "report.submit"]
        report = submits[0]["report"]
        # 1. 验证业务画像已挂载，未读文件引用被剥离并自动降级为 inferred。
        bp = report["business_profile"]
        self.assertEqual(bp["domain"], "电商与支付 / Python")
        self.assertEqual(bp["roles"][0]["basis"], "source")
        self.assertEqual(bp["roles"][0]["refs"][0]["evidence_id"], "ev-README.md-1-2")
        self.assertEqual(bp["roles"][1]["basis"], "inferred")
        self.assertEqual(bp["roles"][1]["refs"], [])

        # 2. 验证 2 路并行 Worker 的报告均被合并且均完成独立双确认。
        self.assertEqual(len(report["candidates"]), 2)
        paths = {c["location"]["path"] for c in report["candidates"]}
        self.assertEqual(paths, {"orders.py", "refund.py"})
        for c in report["candidates"]:
            self.assertEqual(c["verification_review"]["status"], "confirmed_both")

    def test_submit_report_normalization_and_pinpoint_errors(self):
        from minisca_agent.base_agent import _normalize_submit_report, _report_entries_error

        raw = {
            "candidates": [{
                "title": "BOLA",
                "location": {"path": "users.py", "start": 10},
                "description": "missing owner check",
                "impact": "account takeover",
                "refs": None,
                "rule_ids": None,
            }],
            "excluded": None,
            "open_items": None,
        }
        norm = _normalize_submit_report(raw)
        self.assertIsNone(_report_entries_error(norm))
        self.assertEqual(norm["candidates"][0]["path"], "users.py")
        self.assertEqual(norm["candidates"][0]["end"], 10)
        self.assertEqual(norm["excluded"], [])

        broken = _normalize_submit_report({
            "candidates": [{"title": "T", "path": "a.py", "start": 1, "end": 0, "description": "d"}],
        })
        err = _report_entries_error(broken)
        self.assertIsNotNone(err)
        self.assertIn("candidates[0]", err)
        self.assertIn("impact", err)

    def test_merge_worker_reports_preserves_overlapping_distinct_issues_and_dedups_exact(self):
        from minisca_agent.pipeline import _merge_worker_reports

        merged = _merge_worker_reports([
            ("W1", {
                "stop_reason": "model_concluded",
                "candidates": [
                    {
                        "title": "硬编码密钥",
                        "cwe": "CWE-798",
                        "location": {"path": "models/user_model.py", "start": 30, "end": 53},
                        "description": "SECRET_KEY hardcoded",
                        "impact": "high",
                        "refs": [{"path": "models/user_model.py", "start": 30, "end": 53, "evidence_id": "ev1"}],
                    },
                    {
                        "title": "JWT 错误处理绕过",
                        "cwe": "CWE-285",
                        "location": {"path": "models/user_model.py", "start": 45, "end": 53},
                        "description": "returns dict instead of None",
                        "impact": "high",
                        "refs": [{"path": "models/user_model.py", "start": 45, "end": 53, "evidence_id": "ev2"}],
                    },
                ],
                "excluded": [],
                "open_items": [],
                "coverage": {"files_read": ["models/user_model.py"], "note": "w1"},
            }, {}),
            ("W2", {
                "stop_reason": "format_error",
                "candidates": [{
                    "title": "硬编码密钥",
                    "cwe": "CWE-798",
                    "location": {"path": "models/user_model.py", "start": 30, "end": 53},
                    "description": "SECRET_KEY hardcoded with full cross-file chain",
                    "impact": "high",
                    "refs": [{"path": "config.py", "start": 13, "end": 13, "evidence_id": "ev3"}],
                }],
                "excluded": [],
                "open_items": [{"kind": "investigation_stopped", "detail": "w2 format err"}],
                "coverage": {"files_read": ["config.py"], "note": "w2"},
            }, {}),
        ])
        self.assertEqual(merged["stop_reason"], "model_concluded")
        # 两个行号重叠但不同问题必须各自保留；完全重复项（同位置+同标题）才合并引用并保留来源编号。
        self.assertEqual(len(merged["candidates"]), 2)
        titles = [c["title"] for c in merged["candidates"]]
        self.assertEqual(titles, ["硬编码密钥", "JWT 错误处理绕过"])
        self.assertEqual(len(merged["candidates"][0]["refs"]), 2)
        self.assertEqual(merged["candidates"][0]["merged_from"], ["W1-C1", "W2-C1"])
        self.assertEqual(merged["candidates"][1]["source_id"], "W1-C2")

    def test_profiler_adaptive_max_rounds_and_forced_final_submit(self):
        from minisca_agent.profiler import _profiler_max_rounds, run_business_profiler
        from minisca_agent.dispatcher import ToolDispatcher
        from minisca_agent.llm_client import LLMClient

        self.assertEqual(_profiler_max_rounds(0), 8)
        self.assertEqual(_profiler_max_rounds(30), 8)
        self.assertEqual(_profiler_max_rounds(31), 12)
        self.assertEqual(_profiler_max_rounds(150), 12)
        self.assertEqual(_profiler_max_rounds(151), 15)

        call_count = [0]

        def router(_purpose, _materials, _step):
            call_count[0] += 1
            if call_count[0] < 8:
                return {"ok": True, "content": "", "tool_calls": [{
                    "id": f"c{call_count[0]}",
                    "function": {"name": "read", "arguments": json.dumps({"path": "app.py", "start": 1, "end": 1})},
                }]}
            return {"ok": True, "content": "", "tool_calls": [{
                "id": "c_final",
                "function": {"name": "submit_business_profile", "arguments": json.dumps({
                    "summary": "测试业务应用",
                    "domain": "Web / Python",
                })},
            }]}

        ch = ThreadSafeRoutingChannel(router, {"app.py": ["print('ok')"]})
        profile, snap = run_business_profiler(ch, ToolDispatcher(ch), LLMClient(ch), goal="摸底")
        self.assertIsNotNone(profile)
        self.assertEqual(profile["summary"], "测试业务应用")
        self.assertEqual(snap["rounds_used"], 8)
        model_calls = [c for c in ch.calls if c["type"] == "model.request"]
        # 保护供应商 Prompt Cache：最后一轮工具定义前缀必须与首轮保持完全一致，通过硬收口提示收尾。
        self.assertEqual(model_calls[-1]["tools"], model_calls[0]["tools"])
        self.assertIn("submit_business_profile", request_prompt_text(model_calls[-1]))


if __name__ == "__main__":
    unittest.main()
