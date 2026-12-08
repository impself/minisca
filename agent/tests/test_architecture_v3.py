import json
import unittest

from fakes import FakeChannel
from minisca_agent.base_agent import BaseAgent
from minisca_agent.blackboard import DiscoveryBoard
from minisca_agent.dispatcher import ToolDispatcher
from minisca_agent.llm_client import LLMClient
from minisca_agent.roles import VerifierAgent, _packets_from_plan, build_blind_verifier_input
from minisca_agent.synthesizer import run_synthesizer


class ArchitectureV3Tests(unittest.TestCase):
    def test_session_read_dedup_cache_and_micro_compaction(self):
        files = {"app.py": [f"line {i}" for i in range(1, 21)]}
        script = [
            # Round 1: read app.py 1-10
            {"ok": True, "content": "", "tool_calls": [{
                "id": "r1",
                "function": {"name": "read", "arguments": json.dumps({"path": "app.py", "start": 1, "end": 10})},
            }]},
            # Round 2: repeat overlapping subset 2-8 -> should hit session read cache without tool.request!
            {"ok": True, "content": "", "tool_calls": [{
                "id": "r2",
                "function": {"name": "read", "arguments": json.dumps({"path": "app.py", "start": 2, "end": 8})},
            }]},
            # Round 3: conclude
            {"ok": True, "content": "", "tool_calls": [{
                "id": "r3",
                "function": {"name": "submit_report", "arguments": json.dumps({
                    "candidates": [], "excluded": [], "open_items": [], "coverage_note": "done",
                })},
            }]},
        ]
        ch = FakeChannel(script, files)
        agent = BaseAgent(ch, ToolDispatcher(ch), LLMClient(ch), "测试读缓存")
        rep = agent.run()
        self.assertEqual(rep["stop_reason"], "model_concluded")
        read_calls = [c for c in ch.calls if c["type"] == "tool.request" and c.get("tool") == "read"]
        self.assertEqual(len(read_calls), 1)
        self.assertTrue(any("会话读缓存命中" in line for line in agent._log))

        # 验证微压缩只折叠早期冗长导航输出，不碰 read 源码。
        agent._messages = [
            {"role": "system", "content": "sys"},
            {"role": "user", "content": "init"},
        ]
        agent._messages.append({"role": "tool", "tool_call_id": "t1", "content": "search 'x'（50 处）:\n" + ("a" * 2000)})
        agent._messages.append({"role": "tool", "tool_call_id": "t2", "content": "read app.py 1-10 [primary]:\n" + ("b" * 2000)})
        for i in range(10):
            agent._messages.append({"role": "user", "content": f"turn {i}"})
        self.assertTrue(agent._micro_compact_messages())
        self.assertIn("已微压缩", agent._messages[2]["content"])
        self.assertEqual(len(agent._messages[3]["content"]), len("read app.py 1-10 [primary]:\n") + 2000)

    def test_verifier_zero_cold_start_preload_concludes_in_one_round(self):
        files = {
            "users.py": ["def update_pwd(u, p):", "    db.set_pwd(u, p)", "    return 'ok'"],
            "auth.py": ["def check_token(t):", "    return {'sub': 'alice'}"],
        }
        # 因为零冷启动预载已把 users.py 与 auth.py 源码喂给首轮，Verifier 第 1 轮即可直接 submit_verdict！
        script = [{
            "ok": True,
            "content": "",
            "tool_calls": [{
                "id": "v1",
                "function": {"name": "submit_verdict", "arguments": json.dumps({
                    "decision": "support",
                    "path": "users.py",
                    "start": 1,
                    "end": 3,
                    "reason": "未比对 token sub，存在 BOLA",
                })},
            }],
        }]
        ch = FakeChannel(script, files)
        blind = build_blind_verifier_input(
            {
                "location": {"path": "users.py", "start": 1, "end": 3},
                "refs": [{"path": "auth.py", "start": 1, "end": 2}],
            },
            snapshot_id="s1",
            goal="独立复核",
            work_id="V-C1",
        )
        verifier = VerifierAgent(ch, ToolDispatcher(ch), LLMClient(ch), blind, preload_targets=True)
        verdict, stop = verifier.verify()
        self.assertEqual(stop, "model_concluded")
        self.assertEqual(verdict["decision"], "support")
        self.assertEqual(verifier._round, 1)
        model_calls = [c for c in ch.calls if c["type"] == "model.request"]
        self.assertEqual(len(model_calls), 1)
        read_calls = [c for c in ch.calls if c["type"] == "tool.request" and c.get("tool") == "read"]
        self.assertEqual(len(read_calls), 2)
        self.assertTrue(all(c.get("role") == "verifier" for c in read_calls))

    def test_hypothesis_ledger_pre_submit_self_check(self):
        files = {"app.py": ["def run(x):", "    return eval(x)"]}
        script = [
            # Round 1: track open hypothesis + read
            {"ok": True, "content": "", "tool_calls": [
                {"id": "h1", "function": {"name": "track_hypothesis", "arguments": json.dumps({
                    "id": "H1", "title": "eval 注入", "status": "open", "source": "x", "sink": "eval(x)",
                })}},
                {"id": "r1", "function": {"name": "read", "arguments": json.dumps({"path": "app.py", "start": 1, "end": 2})}},
            ]},
            # Round 2: tries to submit while H1 is still open -> gentle self-check intercepts once!
            {"ok": True, "content": "", "tool_calls": [{
                "id": "s1",
                "function": {"name": "submit_report", "arguments": json.dumps({
                    "candidates": [], "excluded": [], "open_items": [], "coverage_note": "early",
                })},
            }]},
            # Round 3: closes H1 as confirmed and submits candidate
            {"ok": True, "content": "", "tool_calls": [{
                "id": "h2", "function": {"name": "track_hypothesis", "arguments": json.dumps({
                    "id": "H1", "title": "eval 注入", "status": "confirmed",
                })},
            }]},
            {"ok": True, "content": "", "tool_calls": [{
                "id": "s2",
                "function": {"name": "submit_report", "arguments": json.dumps({
                    "candidates": [{
                        "title": "eval 注入", "path": "app.py", "start": 1, "end": 2,
                        "description": "eval(x)", "impact": "RCE",
                    }],
                    "excluded": [], "open_items": [], "coverage_note": "done",
                })},
            }]},
        ]
        ch = FakeChannel(script, files)
        agent = BaseAgent(ch, ToolDispatcher(ch), LLMClient(ch), "假设驱动测试")
        rep = agent.run()
        self.assertEqual(rep["stop_reason"], "model_concluded")
        self.assertEqual(len(rep["candidates"]), 1)
        self.assertEqual(agent._hypotheses["H1"]["status"], "confirmed")
        self.assertTrue(any("未闭环假设" in line for line in agent._log))

    def test_blackboard_disjoint_ownership_and_synthesizer_reduce(self):
        # 1. Shared DiscoveryBoard drains only sibling facts once
        board = DiscoveryBoard()
        ok, _ = board.post("W1", "config.py:13 硬编码 SECRET_KEY='random'", "config.py:13")
        self.assertTrue(ok)
        self.assertEqual(board.drain_new("W1"), [])
        w2_facts = board.drain_new("W2")
        self.assertEqual(len(w2_facts), 1)
        self.assertIn("SECRET_KEY", w2_facts[0]["fact"])
        self.assertEqual(board.drain_new("W2"), [])

        # 2. Planner focus_files is a division-of-labor hint (shared files stay visible to both)
        packets = _packets_from_plan(
            [
                {"work_id": "W1", "open_question": "查用户", "target_paths": ["users.py", "config.py"]},
                {"work_id": "W2", "open_question": "查图书", "target_paths": ["books.py", "config.py"]},
            ],
            run_id="r1", snapshot_id="s1", goal="审计", scope={},
        )
        self.assertEqual(packets[0].scope["focus_files"], ["users.py", "config.py"])
        self.assertEqual(packets[1].scope["focus_files"], ["books.py", "config.py"])

        # 3. Synthesizer merges cross-file duplicate root cause & remaps attack chains
        base_report = {
            "format_version": "2",
            "stop_reason": "model_concluded",
            "candidates": [
                {
                    "title": "JWT 硬编码弱密钥",
                    "location": {"path": "config.py", "start": 13, "end": 13},
                    "refs": [{"path": "config.py", "start": 13, "end": 13, "evidence_id": "ev-1"}],
                    "verification_review": {"status": "confirmed_both"},
                },
                {
                    "title": "JWT 密钥配置缺陷（重复视角）",
                    "location": {"path": "models/user_model.py", "start": 37, "end": 41},
                    "refs": [{"path": "models/user_model.py", "start": 37, "end": 41, "evidence_id": "ev-2"}],
                    "verification_review": {"status": "confirmed_both"},
                },
                {
                    "title": "匿名图书目录枚举",
                    "location": {"path": "api_views/books.py", "start": 12, "end": 14},
                    "refs": [{"path": "api_views/books.py", "start": 12, "end": 14, "evidence_id": "ev-3"}],
                    "verification_review": {"status": "confirmed_both"},
                },
                {
                    "title": "BOLA 越权读图书机密",
                    "location": {"path": "api_views/books.py", "start": 45, "end": 60},
                    "refs": [{"path": "api_views/books.py", "start": 45, "end": 60, "evidence_id": "ev-4"}],
                    "verification_review": {"status": "confirmed_both"},
                },
            ],
            "excluded": [],
            "open_items": [],
            "coverage": {"files_read": [], "note": ""},
        }
        synth_script = [{
            "ok": True,
            "content": "",
            "tool_calls": [{
                "id": "syn1",
                "function": {"name": "submit_synthesis", "arguments": json.dumps({
                    "duplicate_groups": [{"keep": "C1", "merge": ["C2"], "reason": "同一硬编码 SECRET_KEY 根因"}],
                    "attack_chains": [{
                        "title": "匿名枚举 + BOLA 窃取全库私有图书机密",
                        "severity": "critical",
                        "candidate_ids": ["C3", "C4"],
                        "steps": ["匿名调用 GET /books/v1 获取全部书名", "凭普通用户 JWT 调用 GET /books/v1/{title} 读取他人 secret_content"],
                        "business_impact": "全部用户私有图书机密完全泄露",
                    }],
                })},
            }],
        }]
        ch = FakeChannel(synth_script, {})
        reduced, snap = run_synthesizer(ch, ToolDispatcher(ch), LLMClient(ch), base_report)
        self.assertIsNotNone(snap)
        self.assertEqual(len(reduced["candidates"]), 3)
        self.assertEqual(len(reduced["candidates"][0]["refs"]), 2)
        self.assertEqual(len(reduced["attack_chains"]), 1)
        # C3 -> new index 1, C4 -> new index 2 (after C2 merged into C1)
        self.assertEqual(reduced["attack_chains"][0]["candidate_indices"], [1, 2])

    def test_batch_verifier_same_span_mixed_outcome_and_swapped_ref_rejection(self):
        from minisca_agent.roles import FileBatchVerifierAgent

        files = {
            "orders.py": [
                "def pay_order(order_id, user, idempotency_key):",
                "    if db.seen_key(idempotency_key): return 'dup'",
                "    order = db.get_order(order_id)  # no owner check!",
                "    db.charge(order)",
                "    return 'paid'",
                "def delete_order(order_id, user):",
                "    db.delete(order_id)",
            ],
        }
        # 用例 A：同一段代码提出两个问题（C1 缺少归属校验成立，C2 重复扣款已有幂等键保护）→ 批量盲审分别给 support 与 exclude。
        mixed_script = [{
            "ok": True,
            "content": "",
            "tool_calls": [{
                "id": "b1",
                "function": {"name": "submit_batch_verdicts", "arguments": json.dumps({
                    "verdicts": [
                        {"candidate_id": "C1", "decision": "support", "path": "orders.py", "start": 1, "end": 5, "reason": "未校验 order.owner == user"},
                        {"candidate_id": "C2", "decision": "exclude", "path": "orders.py", "start": 1, "end": 5, "reason": "第 2 行已通过 idempotency_key 防重入扣款"},
                    ],
                })},
            }],
        }]
        ch1 = FakeChannel(mixed_script, files)
        items_mixed = [
            ("C1", build_blind_verifier_input({"location": {"path": "orders.py", "start": 3, "end": 4}}, snapshot_id="s1", goal="订单审查", work_id="VB-1")),
            ("C2", build_blind_verifier_input({"location": {"path": "orders.py", "start": 2, "end": 4}}, snapshot_id="s1", goal="订单审查", work_id="VB-1")),
        ]
        bv1 = FileBatchVerifierAgent(ch1, ToolDispatcher(ch1), LLMClient(ch1), file_path="orders.py", items=items_mixed, work_id="VB-1", goal="订单审查", preload_targets=True)
        res1, st1 = bv1.verify_batch()
        self.assertEqual(st1, "model_concluded")
        self.assertEqual(res1["C1"]["decision"], "support")
        self.assertEqual(res1["C2"]["decision"], "exclude")
        self.assertEqual(res1["C1"]["refs"][0]["path"], "orders.py")

        # 用例 B：两个不重叠候选（1-4 与 6-7）互换主引用 → 第 1 轮必须打回更正；若终轮仍未覆盖则降级为 insufficient，绝不自动补齐！
        swapped_script = [
            {"ok": True, "content": "", "tool_calls": [{
                "id": "s1",
                "function": {"name": "submit_batch_verdicts", "arguments": json.dumps({
                    "verdicts": [
                        {"candidate_id": "C1", "decision": "support", "refs": [{"path": "orders.py", "start": 6, "end": 7}], "reason": "错引 C2 位置"},
                        {"candidate_id": "C2", "decision": "support", "refs": [{"path": "orders.py", "start": 1, "end": 4}], "reason": "错引 C1 位置"},
                    ],
                })},
            }]},
            # 第 2 轮先读文件再继续尝试（使会话走到第 4 轮终轮降级路径，同时验证第 1 轮确实被打回）
            {"ok": True, "content": "", "tool_calls": [{
                "id": "r2",
                "function": {"name": "read_file", "arguments": json.dumps({"path": "orders.py", "start": 1, "end": 7})},
            }]},
            {"ok": True, "content": "", "tool_calls": [{
                "id": "s3",
                "function": {"name": "submit_batch_verdicts", "arguments": json.dumps({
                    "verdicts": [
                        {"candidate_id": "C1", "decision": "support", "refs": [{"path": "orders.py", "start": 6, "end": 7}], "reason": "仍错引"},
                        {"candidate_id": "C2", "decision": "support", "refs": [{"path": "orders.py", "start": 1, "end": 4}], "reason": "仍错引"},
                    ],
                })},
            }]},
            {"ok": True, "content": "", "tool_calls": [{
                "id": "s4",
                "function": {"name": "submit_batch_verdicts", "arguments": json.dumps({
                    "verdicts": [
                        {"candidate_id": "C1", "decision": "support", "refs": [{"path": "orders.py", "start": 6, "end": 7}], "reason": "终轮仍错引"},
                        {"candidate_id": "C2", "decision": "support", "refs": [{"path": "orders.py", "start": 1, "end": 4}], "reason": "终轮仍错引"},
                    ],
                })},
            }]},
        ]
        ch2 = FakeChannel(swapped_script, files)
        items_disjoint = [
            ("C1", build_blind_verifier_input({"location": {"path": "orders.py", "start": 1, "end": 4}}, snapshot_id="s1", goal="审查", work_id="VB-2")),
            ("C2", build_blind_verifier_input({"location": {"path": "orders.py", "start": 6, "end": 7}}, snapshot_id="s1", goal="审查", work_id="VB-2")),
        ]
        bv2 = FileBatchVerifierAgent(ch2, ToolDispatcher(ch2), LLMClient(ch2), file_path="orders.py", items=items_disjoint, work_id="VB-2", goal="审查", preload_targets=True)
        res2, st2 = bv2.verify_batch()
        self.assertEqual(st2, "model_concluded")
        self.assertEqual(res2["C1"]["decision"], "insufficient")
        self.assertEqual(res2["C2"]["decision"], "insufficient")
        self.assertIn("未覆盖本候选目标位置", res2["C1"]["reason"])

    def test_dynamic_work_queue_allows_distinct_questions_on_same_file(self):
        from minisca_agent.work_queue import DynamicWorkQueue

        q = DynamicWorkQueue(
            [{"work_id": "W1", "open_question": "初查订单入口", "scope": {"focus_files": ["orders.py"]}}],
            max_total=5,
            max_depth=1,
        )
        ok1, _ = q.spawn("W1", 0, title="检查订单归属权限", target_paths=["orders.py"], open_question="是否校验 order.owner")
        ok2, _ = q.spawn("W1", 0, title="检查重复扣款竞态", target_paths=["orders.py"], open_question="是否允许并发重复扣款")
        ok_dup, _ = q.spawn("W1", 0, title="检查订单归属权限", target_paths=["orders.py"], open_question="重复问题")
        ok_depth, _ = q.spawn("S1", 1, title="二级派生", target_paths=["other.py"], open_question="超深")
        self.assertTrue(ok1)
        self.assertTrue(ok2)
        self.assertFalse(ok_dup)
        self.assertFalse(ok_depth)
        self.assertEqual(q.spawned_count(), 2)

    def test_dynamic_subtask_spawn_and_merge_into_final_report(self):
        """单进程并行池与 stage_investigate 均支持 Worker 动态派生子任务并将结果合并入报告。"""
        from minisca_agent.pipeline import ScanPipeline

        files = {
            "orders.py": [
                "def cancel_order(user, order):",
                "    db.delete(order)  # missing owner check",
                "def charge_order(user, order):",
                "    db.charge(order)  # missing idempotency lock",
            ],
        }
        # 1) 单进程并行池：W1 调查 cancel_order 同时派生 S1 调查同一文件的重复扣款问题 -> S1 被执行并合入最终报告
        script = [
            # W1 Round 1: read + spawn_subtask
            {"ok": True, "content": "", "tool_calls": [
                {"id": "w1-r1", "function": {"name": "read", "arguments": json.dumps({"path": "orders.py", "start": 1, "end": 4})}},
                {"id": "w1-sp", "function": {"name": "spawn_subtask", "arguments": json.dumps({
                    "title": "核查重复扣款竞态",
                    "target_paths": ["orders.py"],
                    "open_question": "charge_order 是否允许并发重复扣款",
                })}},
            ]},
            # W1 Round 2: submit_report (cancel_order IDOR)
            {"ok": True, "content": "", "tool_calls": [{
                "id": "w1-sub",
                "function": {"name": "submit_report", "arguments": json.dumps({
                    "candidates": [{
                        "title": "取消订单缺少属主校验",
                        "severity": "high",
                        "location": {"path": "orders.py", "start": 1, "end": 2},
                        "description": "cancel_order 直接删除订单未校验 user 归属",
                        "poc": "未运行验证",
                        "impact": "水平越权删除他人订单",
                        "refs": [{"path": "orders.py", "start": 1, "end": 2}],
                    }],
                    "excluded": [],
                    "open_items": [],
                    "coverage_note": "W1 done",
                })},
            }]},
            # S1 Round 1: read orders.py
            {"ok": True, "content": "", "tool_calls": [{
                "id": "s1-r1", "function": {"name": "read", "arguments": json.dumps({"path": "orders.py", "start": 3, "end": 4})},
            }]},
            # S1 Round 2: submit_report (charge_order 重复扣款)
            {"ok": True, "content": "", "tool_calls": [{
                "id": "s1-sub",
                "function": {"name": "submit_report", "arguments": json.dumps({
                    "candidates": [{
                        "title": "扣款缺少幂等锁导致重复扣款",
                        "severity": "high",
                        "location": {"path": "orders.py", "start": 3, "end": 4},
                        "description": "charge_order 未做幂等校验或状态锁直接扣款",
                        "poc": "未运行验证",
                        "impact": "并发请求造成重复扣款",
                        "refs": [{"path": "orders.py", "start": 3, "end": 4}],
                    }],
                    "excluded": [],
                    "open_items": [],
                    "coverage_note": "S1 done",
                })},
            }]},
        ]
        ch = FakeChannel(script, files)
        pipe = ScanPipeline(ch, {"goal": "审查订单模块", "snapshot_id": "snap-1", "run_id": "run-1"})
        merged, snap = pipe._run_workers_parallel(
            "审查订单模块",
            [{"work_id": "W1", "open_question": "查 cancel_order", "scope": {"focus_files": ["orders.py"]}}],
            max_workers=1,
        )
        self.assertEqual(snap["spawned_subtasks"], 1)
        self.assertEqual(len(merged["candidates"]), 2)
        work_ids = {c.get("source_work_id") for c in merged["candidates"]}
        self.assertEqual(work_ids, {"W1", "S1"})

        # 2) stage_investigate（供 Go ScanFlow 消费）：Worker 派生子任务被收集进 spawned_subtasks
        stage_script = [
            {"ok": True, "content": "", "tool_calls": [
                {"id": "st-r1", "function": {"name": "read", "arguments": json.dumps({"path": "orders.py", "start": 1, "end": 4})}},
                {"id": "st-sp", "function": {"name": "spawn_subtask", "arguments": json.dumps({
                    "title": "核查重复扣款竞态",
                    "target_paths": ["orders.py"],
                    "open_question": "charge_order 是否允许并发重复扣款",
                })}},
            ]},
            {"ok": True, "content": "", "tool_calls": [{
                "id": "st-sub",
                "function": {"name": "submit_report", "arguments": json.dumps({
                    "candidates": [], "excluded": [], "open_items": [], "coverage_note": "stage done",
                })},
            }]},
        ]
        ch_stage = FakeChannel(stage_script, files)
        agent_stage = BaseAgent(
            ch_stage, ToolDispatcher(ch_stage), LLMClient(ch_stage), "审查订单模块",
            work_id="I1", allow_stage_spawn=True, task_depth=0,
        )
        agent_stage.run()
        spawned = agent_stage.spawned_subtasks()
        self.assertEqual(len(spawned), 1)
        self.assertEqual(spawned[0]["title"], "核查重复扣款竞态")
        self.assertEqual(spawned[0]["depth"], 1)
        self.assertEqual(spawned[0]["parent_work_id"], "I1")

    def test_evidence_gap_critic_requests_unread_file_and_accepts_open_item(self):
        """候选提及未读关联文件时 Critic 打回要求补证；写明快照外缺失配置进入 open_items 后即放行。"""
        files = {
            "OrderController.java": [
                "public class OrderController {",
                "    public Order getOrder(Long id) { return repo.findById(id); }",
                "}",
            ],
        }
        script = [
            {"ok": True, "content": "", "tool_calls": [{
                "id": "r1", "function": {"name": "read", "arguments": json.dumps({"path": "OrderController.java", "start": 1, "end": 3})},
            }]},
            # 第 1 次提交：提及未读的 SecurityConfig.java 且未写入 open_items -> Critic 必须打回
            {"ok": True, "content": "", "tool_calls": [{
                "id": "sub1", "function": {"name": "submit_report", "arguments": json.dumps({
                    "candidates": [{
                        "title": "缺少权限控制",
                        "severity": "high",
                        "location": {"path": "OrderController.java", "start": 2, "end": 2},
                        "description": "推测 SecurityConfig.java 未配置拦截规则导致越权",
                        "poc": "未运行验证",
                        "impact": "越权访问",
                        "refs": [{"path": "OrderController.java", "start": 2, "end": 2}],
                    }],
                    "excluded": [],
                    "open_items": [],
                    "coverage_note": "尝试提交",
                })},
            }]},
            # 第 2 次提交：明确把缺失的 SecurityConfig.java 写入 open_items -> Critic 放行
            {"ok": True, "content": "", "tool_calls": [{
                "id": "sub2", "function": {"name": "submit_report", "arguments": json.dumps({
                    "candidates": [],
                    "excluded": [],
                    "open_items": [{
                        "kind": "missing_config",
                        "detail": "快照内不包含 SecurityConfig.java，无法确认全局鉴权拦截是否覆盖 getOrder",
                    }],
                    "coverage_note": "因缺少 SecurityConfig.java 结论保留为证据不足",
                })},
            }]},
        ]
        ch = FakeChannel(script, files)
        agent = BaseAgent(ch, ToolDispatcher(ch), LLMClient(ch), "审查权限控制")
        report = agent.run()
        self.assertEqual(report["stop_reason"], "model_concluded")
        self.assertEqual(len(report["candidates"]), 0)
        self.assertEqual(len(report["open_items"]), 1)
        self.assertIn("SecurityConfig.java", report["open_items"][0]["detail"])
        # 确认第 1 次提交确实触发了 Critic 打回，发起了第 3 轮模型调用
        model_reqs = [c for c in ch.calls if c.get("type") == "model.request"]
        self.assertEqual(len(model_reqs), 3)
        last_msgs = model_reqs[-1].get("messages") or []
        self.assertTrue(any("SecurityConfig.java" in str(m.get("content", "")) and "证据缺口自检未通过" in str(m.get("content", "")) for m in last_msgs))

    def test_l3_compaction_retains_early_protection_past_20_rounds(self):
        """22 轮长程会话：第 1 轮读到文件后半段保护条件，中途触发 L3 摘要后第 22 轮仍能凭原始引用找回并阻止误报。"""
        # 构造 >2200 字符的 orders.py，保护条件放在文件后半段（避开旧版 1200 字符截断！）
        padding = [f"# filler comment line {i:02d} " + ("x" * 50) for i in range(1, 35)]
        orders_lines = padding + [
            "@PreAuthorize(\"hasRole('ADMIN')\")",
            "def cancel_order(current_user, order):",
            "    if order.owner_id != current_user.id:",
            "        raise PermissionError('forbidden')",
            "    return db.delete(order)",
        ]
        files = {
            "orders.py": orders_lines,
            **{f"mod_{i}.py": [f"def helper_{i}(): return {i}  # " + ("y" * 240) for _ in range(12)] for i in range(1, 22)},
        }
        script = []
        # Round 1: 读取 orders.py 整文件（含第 35-39 行保护条件）
        script.append({"ok": True, "content": "", "tool_calls": [{
            "id": "r1", "function": {"name": "read", "arguments": json.dumps({"path": "orders.py", "start": 1, "end": 40})},
        }]})
        # Rounds 2..21: 连续读 20 个不同模块，使消息体迅速超过 max_context_tokens 触发 L3 压缩；
        # 每次 summarize 请求故意返回一段丢失保护细节的极简摘要，检验系统是否靠不可压缩锚点账本保住保护原文！
        def _responder(req_idx, purpose):
            return None

        # 为了在 FakeChannel 线性脚本中精准响应中途自动插入的 summarize 调用，
        # 我们设置 max_context_tokens=1800 并让 FakeChannel 自动按 purpose="summarize" 返回极简摘要。
        class SummarizeAwareChannel(FakeChannel):
            def __init__(self, responses, files_map):
                super().__init__(responses, files_map)
                self.summarize_calls = 0

            def call(self, type_, timeout=60.0, **fields):
                if type_ == "model.request" and fields.get("purpose") == "summarize":
                    self.summarize_calls += 1
                    self.calls.append({"type": type_, **fields})
                    return {"ok": True, "content": "常规摘要：已浏览若干业务模块文件。", "tool_calls": []}
                return super().call(type_, timeout=timeout, **fields)

        for i in range(1, 21):
            script.append({"ok": True, "content": "", "tool_calls": [{
                "id": f"m{i}", "function": {"name": "read", "arguments": json.dumps({"path": f"mod_{i}.py", "start": 1, "end": 12})},
            }]})
        # Round 22: 终轮提交，将 cancel_order 写入 excluded（引用第 35-38 行原始保护）
        script.append({"ok": True, "content": "", "tool_calls": [{
            "id": "sub22", "function": {"name": "submit_report", "arguments": json.dumps({
                "candidates": [],
                "excluded": [{
                    "title": "cancel_order 越权取消已受保护",
                    "path": "orders.py",
                    "start": 35,
                    "end": 38,
                    "reason": "orders.py:35-38 同时具备 @PreAuthorize 与 owner_id 校验，阻止越权误报",
                }],
                "open_items": [],
                "coverage_note": "22 轮长程调查完成，早期保护条件已保留",
            })},
        }]})

        ch = SummarizeAwareChannel(script, files)
        agent = BaseAgent(
            ch, ToolDispatcher(ch), LLMClient(ch), "长程订单审计",
            max_context_tokens=12000,
        )
        report = agent.run()
        self.assertEqual(report["stop_reason"], "model_concluded")
        self.assertGreaterEqual(ch.summarize_calls, 1, "应至少触发一次 L3 摘要压缩")
        self.assertGreaterEqual(agent._round, 22)
        # 核心断言：第 22 轮发给模型的消息中，即便 summarize 模型本身丢了细节，
        # 不可压缩证据与保护锚点账本仍完整保留第 35-38 行保护原文与原始 evidence_id！
        investigate_reqs = [c for c in ch.calls if c.get("type") == "model.request" and c.get("purpose") != "summarize"]
        last_prompt_blob = json.dumps(investigate_reqs[-1].get("messages") or [], ensure_ascii=False)
        self.assertIn("orders.py:L35", last_prompt_blob)
        self.assertIn("@PreAuthorize", last_prompt_blob)
        self.assertIn("order.owner_id != current_user.id", last_prompt_blob)
        self.assertIn("ev-orders.py-1-39", last_prompt_blob)
        # 且最终报告成功保留 excluded 凭证，未产生误报
        self.assertEqual(len(report["candidates"]), 0)
        self.assertEqual(len(report["excluded"]), 1)
        self.assertEqual(report["excluded"][0]["refs"][0]["evidence_id"], "ev-orders.py-1-39")

    def test_synthesizer_empty_attack_chains_and_missing_config_skips_arbiter(self):
        """无源码因果链路时 attack_chains=[] 合法；缺快照外配置判 insufficient 时不浪费 Arbiter 调用。"""
        from minisca_agent.roles import run_arbiter_for_disputed

        files = {"a.py": ["x = 1"]}
        synth_script = [
            {"ok": True, "content": "", "tool_calls": [{
                "id": "sy1",
                "function": {"name": "submit_synthesis", "arguments": json.dumps({
                    "merge_groups": [],
                    "attack_chains": [],
                    "executive_summary": "两个独立缺陷无源码级因果串联关系，attack_chains 为空。",
                })},
            }]},
        ]
        ch = FakeChannel(synth_script, files)
        report = {
            "stop_reason": "model_concluded",
            "candidates": [
                {
                    "title": "独立缺陷 A",
                    "location": {"path": "a.py", "start": 1, "end": 1},
                    "description": "A",
                    "verification_review": {
                        "status": "disputed",
                        "verifier_verdict": "insufficient",
                        "reason": "Nginx 反向代理与部署配置不在快照内，源码本身不足以定论",
                    },
                },
                {
                    "title": "独立缺陷 B",
                    "location": {"path": "a.py", "start": 1, "end": 1},
                    "description": "B",
                    "verification_review": {"status": "confirmed_both", "verifier_verdict": "support"},
                },
            ],
            "excluded": [],
            "open_items": [],
        }
        updated, _ = run_synthesizer(ch, ToolDispatcher(ch), LLMClient(ch), report, goal="汇总")
        self.assertEqual(updated["attack_chains"], [])

        # 对因缺少快照外部署配置而判 insufficient 的 disputed 项，Arbiter 必须 0 次模型调用
        ch_arb = FakeChannel([], files)
        arb_rep, arb_snaps = run_arbiter_for_disputed(
            ch_arb, ToolDispatcher(ch_arb), LLMClient(ch_arb), report,
            snapshot_id="s1", goal="审查", scope={},
        )
        self.assertEqual(len([c for c in ch_arb.calls if c.get("type") == "model.request"]), 0)
        self.assertEqual(len(arb_snaps), 0)
        self.assertEqual(arb_rep["candidates"][0]["verification_review"].get("arbiter_verdict"), "skipped_missing_external_config")

    def test_stage_synthesize_mode_returns_reduced_report(self):
        """ScanFlow finalize 调用 stage_synthesize 返回归约后的候选与 attack_chains。"""
        from minisca_agent.pipeline import ScanPipeline

        files = {"a.py": ["x = 1"]}
        script = [
            {"ok": True, "content": "", "tool_calls": [{
                "id": "sy-st",
                "function": {"name": "submit_synthesis", "arguments": json.dumps({
                    "duplicate_groups": [{"keep": "C1", "merge": ["C2"], "reason": "同根因重复"}],
                    "attack_chains": [],
                    "executive_summary": "合并重复并保留空攻击链",
                })},
            }]},
        ]
        ch = FakeChannel(script, files)
        start_msg = {
            "type": "start",
            "request_id": "req-synth",
            "mode": "stage_synthesize",
            "goal": "汇总",
            "stage_payload": {
                "goal": "汇总",
                "report": {
                    "stop_reason": "model_concluded",
                    "candidates": [
                        {"title": "硬编码密钥", "location": {"path": "a.py", "start": 1, "end": 1}, "description": "详细描述", "refs": [{"path": "a.py", "start": 1, "end": 1, "evidence_id": "e1"}]},
                        {"title": "硬编码密钥重复", "location": {"path": "a.py", "start": 1, "end": 1}, "description": "短", "refs": [{"path": "a.py", "start": 1, "end": 1, "evidence_id": "e2"}]},
                    ],
                    "excluded": [],
                    "open_items": [],
                },
            },
        }
        pipe = ScanPipeline(ch, start_msg)
        pipe.handle_message(start_msg)
        self.assertEqual(len(ch.replies), 1)
        rep = ch.replies[0]
        self.assertTrue(rep["ok"])
        self.assertEqual(rep["stage"], "synthesize")
        self.assertEqual(len(rep["report"]["candidates"]), 1)
        self.assertEqual(rep["report"]["attack_chains"], [])


if __name__ == "__main__":
    unittest.main()
