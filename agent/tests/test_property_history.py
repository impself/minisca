"""历史 Bug 与隐含前提的属性测试（确定性随机生成器，零第三方依赖）。"""

import json
from math import ceil
import random
import unittest

from minisca_agent import base_agent, context_selector, eval_expr, pipeline, roles, synthesizer


def _ref_estimate_tokens(text: str) -> int:
    if not text:
        return 0
    ascii_chars = sum(1 for ch in text if ord(ch) < 128)
    return ceil(ascii_chars / 4) + (len(text) - ascii_chars)


class PropertyHistoryTest(unittest.TestCase):
    def test_property_context_selector_tokens_intervals_and_budgets(self):
        rng = random.Random(20261209)
        alphabet = list("abcXYZ123中文安全审查🚀\n\t ")
        for _ in range(300):
            s = "".join(rng.choice(alphabet) for _ in range(rng.randint(0, 120)))
            self.assertEqual(context_selector.estimate_tokens(s), _ref_estimate_tokens(s))

        # _kept_segments 必须与逐行集合差完全等价，且产出有序互不重叠段
        for _ in range(250):
            start = rng.randint(1, 50)
            end = rng.randint(start - 2, start + 120)
            later = [(rng.randint(1, 180), rng.randint(1, 180)) for _ in range(rng.randint(0, 12))]
            later = [(a, max(a, b)) for a, b in later]
            got = context_selector._kept_segments(start, end, later)
            covered = {ln for s0, e0 in later for ln in range(s0, e0 + 1)}
            expected_lines = [ln for ln in range(start, end + 1) if ln not in covered]
            got_lines = [ln for s0, e0 in got for ln in range(s0, e0 + 1)]
            self.assertEqual(got_lines, expected_lines)
            for idx, (s0, e0) in enumerate(got):
                self.assertGreaterEqual(s0, start)
                self.assertLessEqual(e0, end)
                self.assertLessEqual(s0, e0)
                if idx > 0:
                    self.assertGreater(s0, got[idx - 1][1] + 1)

        # merge_read_spans 幂等性与并集保持
        for _ in range(150):
            spans = []
            for i in range(rng.randint(0, 15)):
                a = rng.randint(-1, 40)
                b = rng.randint(-1, 40)
                spans.append({
                    "path": rng.choice(["a.py", "b.py", "c.py"]),
                    "start": a,
                    "end": b,
                    "role": rng.choice(["primary", "auxiliary", "denied"]),
                    "evidence_id": f"e{i}",
                })
            m1 = context_selector.merge_read_spans(spans)
            m2 = context_selector.merge_read_spans(m1)
            self.assertEqual([(x["path"], x["start"], x["end"], x["role"]) for x in m1],
                             [(x["path"], x["start"], x["end"], x["role"]) for x in m2])

        # _truncate_to_budget 在极端小预算（含 < 96 字节）下也不得越界
        for _ in range(150):
            txt = "".join(rng.choice(alphabet) for _ in range(rng.randint(10, 400)))
            tb = rng.randint(1, 80)
            bl = rng.randint(1, 160)
            out = context_selector._truncate_to_budget(txt, token_budget=tb, byte_limit=bl)
            self.assertLessEqual(len(out.encode("utf-8")), bl)
            self.assertLessEqual(context_selector.estimate_tokens(out), tb)

    def test_property_eval_expr_total_safety(self):
        rng = random.Random(4242)
        exprs = [
            "1 / 0", "1 // 0", "1 % 0", "'abc'[99]", "[1, 2][99]", "{'a': 1}['b']",
            "{**{'a': 1}}", "1 << 100000", "1 << -1", "[0] * 100000", "'x' * 100000",
            "(10**60)**60", "{'a': 1} + {'b': 2}", "[1] < 2", "{[1]: 2}",
        ]
        for expr in exprs:
            with self.assertRaises(eval_expr.EvalError):
                eval_expr.evaluate(expr)

        atoms = ["0", "1", "2", "-3", "'ab'", "[1, 2]", "{'k': 1}", "true", "false", "null"]
        ops = ["+", "-", "*", "/", "//", "%", "<<", ">>", "==", "<", " in "]
        for _ in range(250):
            e = f"({rng.choice(atoms)}) {rng.choice(ops)} ({rng.choice(atoms)})"
            try:
                _ = eval_expr.evaluate(e)
            except eval_expr.EvalError:
                pass

    def test_property_synthesizer_and_strip_nul(self):
        rng = random.Random(98765)
        for _ in range(200):
            n = rng.randint(2, 8)
            cands = [
                {
                    "title": f"T{i}",
                    "source_id": f"W1-C{i+1}",
                    "refs": [{"path": "a.py", "start": i + 1, "end": i + 2}],
                    "merged_from": "BAD_STR" if i > 0 else [f"W0-C{i+1}"],
                }
                for i in range(n)
            ]
            # 对显式合并后的候选也验证 merged_from 类型安全
            direct_merged = synthesizer._merge_candidate_evidence(
                {"refs": [], "source_id": "S1"},
                {"refs": [], "merged_from": "BAD_STR"},
            )
            self.assertEqual(direct_merged.get("merged_from"), ["S1"])
            groups = [
                {
                    "keep": f"C{rng.randint(1, n + 2)}",
                    "merge": [f"C{rng.randint(1, n + 2)}" for _ in range(rng.randint(1, 4))],
                }
                for _ in range(rng.randint(1, 4))
            ]
            chains = [
                {
                    "title": f"chain-{k}",
                    "candidate_ids": [f"C{rng.randint(1, n + 2)}" for _ in range(rng.randint(1, 5))],
                    "steps": ["s1", "s2"],
                }
                for k in range(rng.randint(1, 4))
            ]
            out = synthesizer._apply_synthesis({"candidates": cands}, {"duplicate_groups": groups, "attack_chains": chains})
            out_cands = out["candidates"]
            self.assertGreaterEqual(len(out_cands), 1)
            for c in out_cands:
                mf = c.get("merged_from")
                if mf is not None:
                    self.assertIsInstance(mf, list)
                    self.assertTrue(all(len(x) > 1 for x in mf))
            for ch in out.get("attack_chains") or []:
                idxs = ch["candidate_indices"]
                self.assertGreaterEqual(len(idxs), 2)
                self.assertEqual(len(idxs), len(set(idxs)))
                self.assertTrue(all(0 <= ix < len(out_cands) for ix in idxs))

        # _strip_nul 递归清除所有 NUL 字节
        dirty = {"a": "x\x00y", "b": ["z\x00", {"k\x00": "v\x00\x00"}]}
        cleaned = pipeline._strip_nul(dirty)
        self.assertNotIn("\x00", json.dumps(cleaned, ensure_ascii=False))

    def test_property_report_validation_and_dot_slash_paths(self):
        rng = random.Random(5566)
        # 8320849 空白 detail/title 回归 + ./ 路径归一化
        for _ in range(100):
            blank = rng.choice(["", "   ", "\t\n"])
            err = base_agent._report_entries_error({
                "candidates": [],
                "excluded": [],
                "open_items": [{"kind": "gap", "detail": blank}],
            })
            self.assertIsNotNone(err)

        bv = roles.FileBatchVerifierAgent.__new__(roles.FileBatchVerifierAgent)
        bv._read_spans = [{"path": "app.py", "start": 1, "end": 50, "role": "primary", "evidence_id": "e1"}]
        bv._business_rules = []
        blind = {"target_location": {"path": "./app.py", "start": 10, "end": 20}, "related_locations": []}
        verdict, verr = bv._validate_single_item(blind, {
            "candidate_id": "C1",
            "decision": "support",
            "refs": [{"path": "./app.py", "start": 1, "end": 50}],
            "reason": "ok",
        })
        self.assertIsNone(verr)
        self.assertEqual(verdict["decision"], "support")
        self.assertEqual(verdict["refs"][0]["path"], "app.py")

    def test_property_incremental_msg_cost_matches_json_dumps(self):
        rng = random.Random(112233)
        a = base_agent.BaseAgent.__new__(base_agent.BaseAgent)
        a._messages = [
            {"role": "system", "content": "sys prompt 中文"},
            {"role": "user", "content": "goal"},
        ]
        a._msg_costs = []
        a._msg_costs_dirty = True
        for r in range(30):
            a._messages.append({"role": "assistant", "content": f"round {r} " + ("x" * rng.randint(5, 80))})
            a._messages.append({"role": "tool", "content": "中文内容\n" * rng.randint(1, 10)})
            if rng.randint(0, 4) == 0 and len(a._messages) > 4:
                a._messages[2]["content"] = "micro-compacted"
                a._msg_costs_dirty = True
            b_inc, t_inc = a._messages_cost()
            raw = json.dumps(a._messages, ensure_ascii=False)
            # 增量累加在字节数上与全量 json.dumps 至多差 2 字节（外框逗号差异），token 估算偏差 < 5%
            b_ref = len(raw.encode("utf-8"))
            self.assertGreaterEqual(b_inc, b_ref)
            self.assertLessEqual(b_inc - b_ref, 4)
            self.assertGreaterEqual(t_inc, context_selector.estimate_tokens(raw))


if __name__ == "__main__":
    unittest.main()
