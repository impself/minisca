import unittest

from minisca_agent.context_selector import estimate_tokens, merge_read_spans, select_materials


class ContextSelectorTest(unittest.TestCase):
    def test_child_handoff_includes_its_focus_files(self):
        handoff = {"work_id": "I1/S1", "open_question": "核对订单状态"}
        for path in ("orders/approve.py", "orders/cancel.py"):
            with self.subTest(path=path):
                result = select_materials(
                    "检查订单流程", 1, [], [],
                    handoff={**handoff, "scope": {"focus_files": [path]}},
                )
                self.assertIn(f"优先读取文件：{path}", result["materials"])
                self.assertIn(handoff["open_question"], result["materials"])
                self.assertEqual(result["sent_refs"], [])

    def test_merge_read_spans_combines_overlapping_and_adjacent_ranges(self):
        spans = [
            {"path": "a.go", "start": 10, "end": 20, "role": "primary", "evidence_id": "e1"},
            {"path": "a.go", "start": 18, "end": 30, "role": "primary", "evidence_id": "e2"},
            {"path": "a.go", "start": 31, "end": 40, "role": "primary", "evidence_id": "e3"},
            {"path": "a.go", "start": 60, "end": 70, "role": "auxiliary", "evidence_id": "e4"},
            {"path": "secret.go", "start": 1, "end": 10, "role": "denied", "evidence_id": "bad"},
        ]
        merged = merge_read_spans(spans)
        self.assertEqual(len(merged), 2)
        self.assertEqual(merged[0]["path"], "a.go")
        self.assertEqual((merged[0]["start"], merged[0]["end"]), (10, 40))
        self.assertEqual(merged[0]["evidence_ids"], ["e1", "e2", "e3"])
        self.assertEqual((merged[1]["start"], merged[1]["end"]), (60, 70))

    def test_select_materials_keeps_unread_lines_out_of_the_read_inventory(self):
        result = select_materials(
            "核对源码声明",
            current_round=2,
            read_spans=[
                {"path": "main.go", "start": 1, "end": 2, "role": "primary", "evidence_id": "e1"},
                {"path": "main.go", "start": 4, "end": 5, "role": "primary", "evidence_id": "e2"},
                {"path": "main.go", "start": 6, "end": 7, "role": "primary", "evidence_id": "e3"},
            ],
            log_entries=[],
        )
        self.assertIn("main.go:1-2; main.go:4-7", result["materials"])

    def test_select_materials_prioritizes_definitions_and_records_omitted_refs(self):
        long_other = "semgrep（semgrep@1.171.0, minisca-semgrep-v2.0）:\n" + ("hit\n" * 600)
        def_entry = "symbols（go-tree-sitter@v0.25.0）:\nserver.go:1-10 [go/definition] Handler"
        read_entry = "read server.go 1-10 [primary]（共 10 行，evidence e1）:\n     1\tfunc Handler() {}"

        res = select_materials(
            "检查鉴权",
            current_round=2,
            read_spans=[{"path": "server.go", "start": 1, "end": 10, "role": "primary", "evidence_id": "e1"}],
            log_entries=[long_other, def_entry, read_entry],
            handoff={"work_id": "W1", "open_question": "核查 Handler 鉴权"},
            max_context_tokens=5600,
            system_tokens=1200,
            output_reserve_tokens=2000,
            verifier_reserve_tokens=2000,
        )
        self.assertLessEqual(res["estimated_tokens"], 5600)
        self.assertIn("func Handler()", res["materials"])
        self.assertIn("definition] Handler", res["materials"])
        self.assertEqual(len(res["omitted_refs"]), 1)
        self.assertEqual(res["omitted_refs"][0]["group"], "other")
        self.assertIn("已省略 1 条", res["materials"])

    def test_select_materials_dedups_superseded_reads_and_records_spans(self):
        # 同文件后读完全覆盖早读：早读不再重复发送，路径与行区间进省略清单。
        older = "read a.go 1-50 [primary]（共 120 行，evidence e-old）:\n" + \
            "\n".join(f"{i:>6}\tcode line" for i in range(1, 51))
        newer = "read a.go 1-120 [primary]（共 120 行，evidence e-new）:\n" + \
            "\n".join(f"{i:>6}\tcode line" for i in range(1, 121))
        res = select_materials(
            "检查注入",
            current_round=2,
            read_spans=[{"path": "a.go", "start": 1, "end": 120, "role": "primary", "evidence_id": "e-new"}],
            log_entries=[older, newer],
        )
        self.assertEqual(res["materials"].count("read a.go"), 1)
        self.assertEqual(res["sent_refs"], [{
            "path": "a.go", "start": 1, "end": 120,
            "evidence_id": "e-new", "group": "call_or_evidence",
        }])
        superseded = [o for o in res["omitted_refs"] if o["reason"] == "superseded_by_later_read"]
        self.assertEqual(len(superseded), 1)
        self.assertEqual((superseded[0]["path"], superseded[0]["start"], superseded[0]["end"]), ("a.go", 1, 50))

    def test_select_materials_clips_partially_overlapping_reads(self):
        # 1-3 与 2-4 交叠：重复行只随后读发送一次，前读保留未交叠行并注明。
        r1 = "read a.go 1-3 [primary]（共 10 行，evidence e1）:\n" + \
            "\n".join(f"{i:>6}\tL{i}" for i in range(1, 4))
        r2 = "read a.go 2-4 [primary]（共 10 行，evidence e2）:\n" + \
            "\n".join(f"{i:>6}\tL{i}" for i in range(2, 5))
        res = select_materials(
            "检查注入",
            current_round=2,
            read_spans=[{"path": "a.go", "start": 1, "end": 3, "role": "primary", "evidence_id": "e1"},
                        {"path": "a.go", "start": 2, "end": 4, "role": "primary", "evidence_id": "e2"}],
            log_entries=[r1, r2],
        )
        self.assertEqual(res["materials"].count("\tL2"), 1)
        self.assertEqual(res["materials"].count("\tL3"), 1)
        self.assertEqual(res["materials"].count("\tL4"), 1)
        self.assertIn("\tL1", res["materials"])
        self.assertIn("交叠的 2 行已省略", res["materials"])
        self.assertEqual(res["sent_refs"], [
            {"path": "a.go", "start": 1, "end": 1, "evidence_id": "e1", "group": "call_or_evidence"},
            {"path": "a.go", "start": 2, "end": 4, "evidence_id": "e2", "group": "call_or_evidence"},
        ])

    def test_select_materials_final_result_respects_budget_even_when_head_overflows(self):
        # 预留把预算压到下限（256）且头部材料天然超限时，最终结果仍有界：
        # 头部先压缩可再生的区间清单，仍超限则硬截断。
        long_goal = "逐行审查所有入口的注入风险。" * 80
        big_read = "read a.go 1-120 [primary]（共 120 行，evidence e1）:\n" + \
            "\n".join(f"{i:>6}\t Vulnerable(source) // pass" for i in range(1, 121))
        res = select_materials(
            long_goal,
            current_round=4,
            read_spans=[{"path": "a.go", "start": 1, "end": 120, "role": "primary", "evidence_id": "e1"}],
            log_entries=[big_read],
            max_context_tokens=1024,  # 1024 - 5200 预留 → 预算触底 256
        )
        self.assertLessEqual(res["estimated_tokens"], res["token_budget"])
        self.assertGreater(len(res["materials"]), 0)
        self.assertTrue(all(o["reason"] != "superseded_by_later_read" for o in res["omitted_refs"]))

    def test_select_materials_supports_paths_with_spaces_and_dedups_before_budget(self):
        early_unique = "read src/other file.py 1-10 [primary]（共 10 行，evidence e0）:\n" + \
            "\n".join(f"{i:>6}\tunique_line_{i}" for i in range(1, 11))
        older_dup = "read src/my app.py 1-40 [primary]（共 40 行，evidence e1）:\n" + \
            "\n".join(f"{i:>6}\tdup_line_{i} = 'abcdef'" for i in range(1, 41))
        newer_dup = "read src/my app.py 1-40 [primary]（共 40 行，evidence e2）:\n" + \
            "\n".join(f"{i:>6}\tdup_line_{i} = 'abcdef'" for i in range(1, 41))
        res = select_materials(
            "检查注入",
            current_round=2,
            read_spans=[
                {"path": "src/other file.py", "start": 1, "end": 10, "role": "primary", "evidence_id": "e0"},
                {"path": "src/my app.py", "start": 1, "end": 40, "role": "primary", "evidence_id": "e2"},
            ],
            log_entries=[early_unique, older_dup, newer_dup],
            max_context_tokens=5900,  # token_budget = 700，放得下 newer_dup + early_unique，放不下两份 dup
        )
        self.assertIn("unique_line_1", res["materials"])
        self.assertEqual(res["materials"].count("read src/my app.py"), 1)
        sent_paths = [r["path"] for r in res["sent_refs"]]
        self.assertIn("src/my app.py", sent_paths)
        self.assertIn("src/other file.py", sent_paths)
        superseded = [o for o in res["omitted_refs"] if o["reason"] == "superseded_by_later_read"]
        self.assertEqual(len(superseded), 1)
        self.assertEqual(superseded[0]["path"], "src/my app.py")
