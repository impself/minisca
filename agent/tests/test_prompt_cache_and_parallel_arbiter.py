"""1A 与 1C 测试：Prompt Cache 前缀保护、增量 JSONL 载荷去重、末轮温和拦截与受控并发仲裁。"""

import json
import threading
import time
import unittest

from fakes import FakeChannel, request_prompt_text
from minisca_agent import harness
from minisca_agent.base_agent import BaseAgent, parse_decision
from minisca_agent.dispatcher import ToolDispatcher
from minisca_agent.llm_client import LLMClient
from minisca_agent.roles import run_arbiter_for_disputed


class PromptCacheAndPayloadTest(unittest.TestCase):
    def test_second_round_skips_select_materials_and_omits_redundant_payload(self):
        """第 2 轮起已有增量 _messages 时跳过 select_materials()，JSONL model.request 不再双倍传输 materials/instruction。"""
        big_lines = [f"    line_{j} = user_input + '{'A' * 60}'  # padding {j}" for j in range(1, 59)]
        files = {
            f"mod_{i}.py": [f"def handler_{i}(user_input):", *big_lines, "    return eval(user_input)"]
            for i in range(1, 5)
        }
        script = [
            {"ok": True, "content": "", "tool_calls": [{
                "id": f"c{i}", "type": "function",
                "function": {"name": "read", "arguments": json.dumps({"path": f"mod_{i}.py", "start": 1, "end": 60})},
            }]}
            for i in range(1, 5)
        ] + [
            {"ok": True, "content": "", "tool_calls": [{
                "id": "c_final", "type": "function",
                "function": {"name": "submit_report", "arguments": json.dumps({
                    "candidates": [{
                        "title": "Eval 注入",
                        "cwe": "CWE-94",
                        "path": "mod_1.py",
                        "start": 1,
                        "end": 60,
                        "description": "eval 执行用户输入",
                        "impact": "rce",
                    }],
                    "excluded": [],
                    "open_items": [],
                    "coverage_note": "checked 4 files",
                })},
            }]}
        ]

        ch = FakeChannel(script, files)
        agent = BaseAgent(ch, ToolDispatcher(ch), LLMClient(ch), "查代码注入")

        select_calls = 0
        orig_select = agent._select_materials

        def counted_select():
            nonlocal select_calls
            select_calls += 1
            return orig_select()

        agent._select_materials = counted_select  # type: ignore[method-assign]
        report = agent.run()

        self.assertEqual(report["stop_reason"], "model_concluded")
        self.assertEqual(len(report["candidates"]), 1)
        # 5 轮调查仅第 1 轮调用 1 次 _select_materials()
        self.assertEqual(select_calls, 1)

        model_reqs = [c for c in ch.calls if c["type"] == "model.request"]
        self.assertEqual(len(model_reqs), 5)
        for req in model_reqs:
            self.assertIn("messages", req)
            self.assertNotIn("materials", req)
            self.assertNotIn("instruction", req)

        # 量化对比：新协议总 JSONL 字节数显著低于旧协议（同时附带 instruction + materials）
        new_bytes = sum(len(json.dumps(req, ensure_ascii=False).encode("utf-8")) for req in model_reqs)
        legacy_extra = sum(
            len(json.dumps({
                "instruction": agent._instruction,
                "materials": request_prompt_text(req),
            }, ensure_ascii=False).encode("utf-8"))
            for req in model_reqs
        )
        self.assertLess(new_bytes, new_bytes + legacy_extra)
        self.assertGreater(legacy_extra / (new_bytes + legacy_extra), 0.30)

    def test_legacy_single_turn_without_messages_keeps_instruction_and_materials(self):
        ch = FakeChannel([{"ok": True, "content": "摘要内容"}], {})
        llm = LLMClient(ch)
        resp = llm.call("summarize", instruction="请压缩摘要", materials="历史调查记录")
        self.assertTrue(resp["ok"])
        req = ch.calls[0]
        self.assertEqual(req["instruction"], "请压缩摘要")
        self.assertEqual(req["materials"], "历史调查记录")
        self.assertNotIn("messages", req)

    def test_final_round_preserves_tools_prefix_and_gently_intercepts_non_finish_tool(self):
        """末轮保持 tools 前缀不变以保护 Prompt Cache，并温和拦截末轮非提交工具调用（不执行读盘）后完成收口。"""
        files = {"app.py": ["import os", "os.system(cmd)"]}
        script = [
            # 第 1 轮：正常读文件
            {"ok": True, "content": "", "tool_calls": [{
                "id": "c1", "type": "function",
                "function": {"name": "read", "arguments": json.dumps({"path": "app.py", "start": 1, "end": 2})},
            }]},
            # 第 2 轮（已达 max_rounds=2）：模型仍尝试调 read，应被温和拦截且不执行磁盘 read
            {"ok": True, "content": "", "tool_calls": [{
                "id": "c2", "type": "function",
                "function": {"name": "read", "arguments": json.dumps({"path": "app.py", "start": 1, "end": 1})},
            }]},
            # 补交轮：收到拦截提示后调用 submit_report 收口
            {"ok": True, "content": "", "tool_calls": [{
                "id": "c3", "type": "function",
                "function": {"name": "submit_report", "arguments": json.dumps({
                    "candidates": [{
                        "title": "命令注入", "path": "app.py", "start": 1, "end": 2,
                        "description": "os.system 执行外部输入", "impact": "rce",
                    }],
                    "excluded": [], "open_items": [], "coverage_note": "done",
                })},
            }]},
        ]
        ch = FakeChannel(script, files)
        agent = BaseAgent(ch, ToolDispatcher(ch), LLMClient(ch), "查命令注入")
        outcome = harness.run_agent_loop(
            agent,
            harness.LoopConfig(
                finish_tool="submit_report",
                finish_json_key="report",
                validate_finish=agent._validate_worker_report,
                parse_json_decision=parse_decision,
                max_rounds=2,
                hard_nudge="（系统：最后一轮请立即调用 submit_report 提交结论。）",
            ),
        )
        self.assertEqual(outcome.status, "concluded")
        model_reqs = [c for c in ch.calls if c["type"] == "model.request"]
        self.assertEqual(len(model_reqs), 3)
        # 所有轮次 tools 定义完全一致，确保 Prompt Cache 前缀不失效
        self.assertEqual(model_reqs[0]["tools"], model_reqs[1]["tools"])
        self.assertEqual(model_reqs[0]["tools"], model_reqs[2]["tools"])
        # 第 2 轮的 read 被拦截，总共只发生第 1 轮那 1 次真实 tool.request(read)
        read_calls = [c for c in ch.calls if c["type"] == "tool.request" and c.get("tool") == "read"]
        self.assertEqual(len(read_calls), 1)
        self.assertIn("不再执行调查工具", request_prompt_text(model_reqs[2]))

    def test_final_round_duplicate_finish_tool_validation_error_matches_all_call_ids_and_recovers(self):
        """末轮模型发出多个 finish_tool 且校验失败时：所有 tool_call_id 均须有 1:1 应答，并获得唯一 1 次补交机会完成收口。"""
        files = {"app.py": ["import os", "os.system(cmd)"]}
        bad_payload = {"candidates": "not-a-list"}
        good_payload = {
            "candidates": [{
                "title": "命令注入", "path": "app.py", "start": 1, "end": 2,
                "description": "os.system 执行外部输入", "impact": "rce",
            }],
            "excluded": [], "open_items": [], "coverage_note": "done",
        }
        script = [
            # 第 1 轮：读文件
            {"ok": True, "content": "", "tool_calls": [{
                "id": "c1", "type": "function",
                "function": {"name": "read", "arguments": json.dumps({"path": "app.py", "start": 1, "end": 2})},
            }]},
            # 第 2 轮（max_rounds=2 末轮）：重复发 2 个无效 submit_report
            {"ok": True, "content": "", "tool_calls": [
                {"id": "c2_a", "type": "function", "function": {"name": "submit_report", "arguments": json.dumps(bad_payload)}},
                {"id": "c2_b", "type": "function", "function": {"name": "submit_report", "arguments": json.dumps(bad_payload)}},
            ]},
            # 补交轮：修正后提交
            {"ok": True, "content": "", "tool_calls": [{
                "id": "c3", "type": "function",
                "function": {"name": "submit_report", "arguments": json.dumps(good_payload)},
            }]},
        ]
        ch = FakeChannel(script, files)
        agent = BaseAgent(ch, ToolDispatcher(ch), LLMClient(ch), "查命令注入")

        def strict_validate(raw):
            if not isinstance(raw.get("candidates"), list):
                return None, "candidates 必须是列表"
            return agent._validate_worker_report(raw)

        outcome = harness.run_agent_loop(
            agent,
            harness.LoopConfig(
                finish_tool="submit_report",
                finish_json_key="report",
                validate_finish=strict_validate,
                parse_json_decision=parse_decision,
                max_rounds=2,
            ),
        )
        self.assertEqual(outcome.status, "concluded")
        model_reqs = [c for c in ch.calls if c["type"] == "model.request"]
        self.assertEqual(len(model_reqs), 3)
        # 检查补交轮消息中 c2_a 与 c2_b 均有对应 role="tool" 应答，满足供应商严格 tool_call_id 匹配要求
        tool_msg_ids = [
            m.get("tool_call_id")
            for m in model_reqs[2]["messages"]
            if m.get("role") == "tool"
        ]
        self.assertIn("c2_a", tool_msg_ids)
        self.assertIn("c2_b", tool_msg_ids)


class ParallelArbiterTest(unittest.TestCase):
    def test_parallel_arbiter_speedup_and_deterministic_order(self):
        """4 条争议候选并发仲裁显著快于串行，且结果顺序与证据归属完全确定性一致。"""
        files = {
            f"f{i}.py": [f"def fn_{i}(x):", f"    return sink_{i}(x)"]
            for i in range(1, 5)
        }

        class DelayedArbiterChannel(FakeChannel):
            def __init__(self, delay_sec: float):
                super().__init__([], files)
                self._delay = delay_sec
                self._lock = threading.Lock()
                self._steps: dict[str, int] = {}

            def call(self, type_, timeout=60.0, **fields):
                if type_ == "model.request":
                    time.sleep(self._delay)
                    prompt = request_prompt_text(fields)
                    target = next(p for p in files if p in prompt)
                    with self._lock:
                        self.calls.append({"type": type_, **fields})
                        step = self._steps.get(target, 0) + 1
                        self._steps[target] = step
                    if step == 1:
                        return {"ok": True, "content": "", "tool_calls": [{
                            "id": f"r-{target}", "type": "function",
                            "function": {"name": "read", "arguments": json.dumps({"path": target, "start": 1, "end": 2})},
                        }]}
                    decision = "reject" if target == "f2.py" else ("uncertain" if target == "f4.py" else "uphold")
                    return {"ok": True, "content": "", "tool_calls": [{
                        "id": f"a-{target}", "type": "function",
                        "function": {"name": "submit_arbitration", "arguments": json.dumps({
                            "decision": decision, "path": target, "start": 1, "end": 2,
                            "reason": f"arbiter decision for {target}: {decision}",
                        })},
                    }]}
                with self._lock:
                    return super().call(type_, timeout=timeout, **fields)

        def make_report() -> dict:
            return {
                "stop_reason": "model_concluded",
                "candidates": [
                    {
                        "title": f"Cand {i}",
                        "location": {"path": f"f{i}.py", "start": 1, "end": 2},
                        "description": f"desc {i}",
                        "refs": [{"path": f"f{i}.py", "start": 1, "end": 2, "evidence_id": f"ev-w-{i}"}],
                        "verification_review": {"status": "disputed", "verifier_verdict": "exclude", "reason": "dissent"},
                    }
                    for i in range(1, 5)
                ],
                "excluded": [],
                "open_items": [],
            }

        # 串行基线（每条 2 轮 × 0.03s ≈ 0.24s）
        ch_seq = DelayedArbiterChannel(delay_sec=0.03)
        t0 = time.perf_counter()
        rep_seq, snaps_seq = run_arbiter_for_disputed(
            ch_seq, ToolDispatcher(ch_seq), LLMClient(ch_seq), make_report(),
            snapshot_id="s1", goal="仲裁", scope={}, parallel_workers=1,
        )
        seq_elapsed = time.perf_counter() - t0

        # 4 路并发（4 条并行 ≈ 0.06s）
        ch_par = DelayedArbiterChannel(delay_sec=0.03)
        t1 = time.perf_counter()
        rep_par, snaps_par = run_arbiter_for_disputed(
            ch_par, ToolDispatcher(ch_par), LLMClient(ch_par), make_report(),
            snapshot_id="s1", goal="仲裁", scope={}, parallel_workers=4,
        )
        par_elapsed = time.perf_counter() - t1

        self.assertLess(par_elapsed, seq_elapsed * 0.65, f"并发耗时 {par_elapsed:.3f}s 应显著快于串行 {seq_elapsed:.3f}s")
        self.assertEqual([c["title"] for c in rep_par["candidates"]], ["Cand 1", "Cand 3", "Cand 4"])
        self.assertEqual([e["title"] for e in rep_par["excluded"]], ["Cand 2"])
        self.assertEqual(rep_par["candidates"], rep_seq["candidates"])
        self.assertEqual(rep_par["excluded"], rep_seq["excluded"])
        self.assertEqual([s["work_id"] for s in snaps_par], ["A-C1", "A-C2", "A-C3", "A-C4"])
        self.assertEqual([s["work_id"] for s in snaps_seq], ["A-C1", "A-C2", "A-C3", "A-C4"])


if __name__ == "__main__":
    unittest.main()
