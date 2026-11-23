import json
import sys
import tempfile
import unittest
from pathlib import Path

from minisca_eval.__main__ import main as eval_main
from minisca_eval.scorer import load_labels, render_comparison_markdown, score_report


class ScorerTest(unittest.TestCase):
    def test_isolation_from_online_agent_package(self):
        self.assertNotIn("minisca_agent", sys.modules)

    def test_three_group_comparison_and_verifier_metrics(self):
        labels = load_labels({
            "case_id": "dropnote",
            "language": "go",
            "labels": [
                {"id": "DN-1", "path": "server.go", "start": 103, "end": 115, "category": "must_report", "cross_file": True},
                {"id": "DN-2", "path": "server.go", "start": 118, "end": 125, "category": "must_report", "cross_file": False},
                {"id": "DN-P1", "path": "server.go", "start": 83, "end": 100, "category": "protected", "cross_file": True},
            ],
        })

        rules_doc = {"status": "ok", "findings": [
            {"rule_id": "cwe598", "path": "server.go", "start": 105, "end": 105},
            {"rule_id": "noise", "path": "store/meta.go", "start": 10, "end": 12},
        ]}
        single_doc = {
            "run": {"id": "r-single", "status": "completed", "report": {
                "stop_reason": "model_concluded",
                "candidates": [
                    {"title": "URL token", "location": {"path": "server.go", "start": 105, "end": 105}},
                    {"title": "false alarm", "location": {"path": "server.go", "start": 88, "end": 94}},
                ],
                "excluded": [],
                "open_items": [],
            }},
            "model_calls": [{"status": "completed", "prompt_tokens": 500, "completion_tokens": 200}],
        }
        verify_doc = {
            "run": {"id": "r-verify", "status": "completed", "report": {
                "stop_reason": "model_concluded",
                "candidates": [
                    {
                        "title": "URL token",
                        "location": {"path": "server.go", "start": 105, "end": 105},
                        "verification_review": {"status": "confirmed_both", "verifier_verdict": "support"},
                    },
                    {
                        "title": "unauth admin",
                        "location": {"path": "server.go", "start": 118, "end": 125},
                        "verification_review": {"status": "disputed", "verifier_verdict": "exclude"},
                    },
                    {
                        "title": "false alarm",
                        "location": {"path": "server.go", "start": 88, "end": 94},
                        "verification_review": {"status": "disputed", "verifier_verdict": "exclude"},
                    },
                ],
                "excluded": [{"title": "update protected", "refs": [{"path": "server.go", "start": 90, "end": 94}]}],
                "open_items": [],
            }},
            "model_calls": [
                {"status": "completed", "prompt_tokens": 400, "completion_tokens": 150},
                {"status": "unknown", "prompt_tokens": None, "completion_tokens": None},
            ],
        }

        s_rules = score_report(rules_doc, labels, group="rules", case_id="dropnote", language="go")
        s_single = score_report(single_doc, labels, group="single_agent", case_id="dropnote", language="go")
        s_verify = score_report(verify_doc, labels, group="multi_agent_verify", case_id="dropnote", language="go")

        self.assertEqual((s_rules["confirmed_tp"], s_rules["false_positives"], s_rules["effective_calls"]), (1, 1, 0))
        self.assertEqual((s_single["confirmed_tp"], s_single["false_positives"], s_single["total_tokens"]), (1, 1, 700))
        self.assertEqual(s_verify["confirmed_tp"], 2)
        self.assertEqual(s_verify["verifier_confirmed_tp"], 1)
        self.assertEqual(s_verify["verifier_corrected_fp"], 1)
        self.assertEqual(s_verify["verifier_introduced_fn"], 1)
        self.assertEqual(s_verify["correct_exclusions"], 1)
        self.assertEqual(s_verify["unknown_usage_calls"], 1)

        # 离线重复计分确定性一致；空标签分母返回“不适用”。
        empty_score = score_report(single_doc, [], group="single_agent")
        self.assertEqual(empty_score["recall"], "不适用")
        md = render_comparison_markdown([s_rules, s_single, s_verify])
        self.assertIn("multi_agent_verify", md)

    def test_cli_offline_score_determinism(self):
        with tempfile.TemporaryDirectory() as td:
            p = Path(td)
            labels = p / "labels.json"
            rep = p / "report.json"
            out_json = p / "out.json"
            out_md = p / "out.md"
            labels.write_text(json.dumps({"case_id": "c1", "language": "python", "labels": [
                {"id": "P1", "path": "cli.py", "start": 50, "end": 60, "category": "must_report"}
            ]}), encoding="utf-8")
            rep.write_text(json.dumps({"run": {"id": "r1", "report": {
                "stop_reason": "model_concluded",
                "candidates": [{"title": "cmd", "location": {"path": "cli.py", "start": 57, "end": 57}}],
                "excluded": [], "open_items": [],
            }}, "model_calls": []}), encoding="utf-8")

            rc = eval_main([
                "score", "--labels", str(labels), "--report", f"single_agent:{rep}",
                "--out-json", str(out_json), "--out-md", str(out_md),
            ])
            self.assertEqual(rc, 0)
            first = out_json.read_text(encoding="utf-8")
            eval_main(["score", "--labels", str(labels), "--report", f"single_agent:{rep}", "--out-json", str(out_json)])
            self.assertEqual(first, out_json.read_text(encoding="utf-8"))

    def test_multi_ref_dedup_anchor_and_cross_file_dual_category(self):
        labels = load_labels({
            "case_id": "logdigest",
            "language": "python",
            "labels": [
                {
                    "id": "LD-M1",
                    "category": "must_report",
                    "cross_file": True,
                    "anchor_references": [
                        {"path": "logdigest/store.py", "start": 25, "end": 30},
                        {"path": "logdigest/store.py", "start": 47, "end": 50},
                    ],
                    "references": [
                        {"path": "logdigest/render.py", "start": 35, "end": 40},
                        {"path": "logdigest/store.py", "start": 25, "end": 30},
                        {"path": "logdigest/store.py", "start": 47, "end": 50},
                    ],
                },
                {
                    "id": "LD-P1",
                    "category": "protected",
                    "cross_file": True,
                    "references": [
                        {"path": "logdigest/cli.py", "start": 10, "end": 20},
                        {"path": "logdigest/parse.py", "start": 70, "end": 85},
                    ],
                },
            ],
        })

        # 纯单文件正则命中同标签两处，只应去重计 1 次 TP、不误算 FP，且不计跨文件双端覆盖。
        rules_doc = {"status": "ok", "findings": [
            {"rule_id": "sqli-1", "path": "logdigest/store.py", "start": 26, "end": 28},
            {"rule_id": "sqli-2", "path": "logdigest/store.py", "start": 47, "end": 49},
        ]}
        s_rules = score_report(rules_doc, labels, group="rules")
        self.assertEqual(s_rules["confirmed_tp"], 1)
        self.assertEqual(s_rules["matched_candidates"], 2)
        self.assertEqual(s_rules["duplicate_tp_hits"], 1)
        self.assertEqual(s_rules["false_positives"], 0)
        self.assertEqual(s_rules["cross_file_total"], 2)
        self.assertEqual(s_rules["cross_file_hit"], 0)

        # Agent 报告通过 trace 给出跨文件链路且排除项涵盖 protected 跨文件理由，均计跨文件命中。
        agent_doc = {
            "run": {"id": "r-agent", "status": "completed", "report": {
                "stop_reason": "model_concluded",
                "candidates": [{
                    "title": "二阶 SQL 注入",
                    "location": {"path": "logdigest/store.py", "start": 25, "end": 30},
                    "trace": "logdigest/render.py:37 -> logdigest/store.py:26",
                    "refs": [{"path": "logdigest/store.py", "start": 25, "end": 30}],
                }],
                "excluded": [{
                    "title": "解析保护",
                    "reason": "cli.py:12 校验后交给 parse.py:75",
                    "refs": [
                        {"path": "logdigest/cli.py", "start": 12, "end": 18},
                        {"path": "logdigest/parse.py", "start": 72, "end": 80},
                    ],
                }],
                "open_items": [],
            }},
            "model_calls": [],
        }
        s_agent = score_report(agent_doc, labels, group="multi_agent_verify")
        self.assertEqual(s_agent["confirmed_tp"], 1)
        self.assertEqual(s_agent["correct_exclusions"], 1)
        self.assertEqual(s_agent["cross_file_hit"], 2)
        self.assertEqual(s_agent["cross_file_total"], 2)

    def test_failed_run_counted_separately_not_as_misses(self):
        # 执行失败的扫描不得计为漏报或 0% 召回率：单独统计并标不适用。
        labels = load_labels({"labels": [
            {"id": "F-1", "path": "cli.py", "start": 5, "end": 8, "category": "must_report"},
        ]})
        failed_doc = {"status": "failed", "findings": []}
        s = score_report(failed_doc, labels, group="rules")
        self.assertFalse(s["run_concluded"])
        self.assertIsNone(s["false_negatives"])
        self.assertEqual(s["recall"], "不适用（运行未完成）")

        run_doc = {"run": {"id": "r-err", "status": "failed", "report": {
            "stop_reason": "model_unavailable",
            "candidates": [], "excluded": [], "open_items": [],
        }}, "model_calls": []}
        s_run = score_report(run_doc, labels, group="single_agent")
        self.assertFalse(s_run["run_concluded"])
        self.assertIsNone(s_run["false_negatives"])
        md = render_comparison_markdown([s_run])
        self.assertIn("未完成", md)
        self.assertIn("—", md)

    def test_duplicate_hits_do_not_inflate_precision(self):
        # 同一问题提交两条候选：查准率按不同问题计 1/1，重复另行记录。
        labels = load_labels({"labels": [
            {"id": "D-1", "path": "cli.py", "start": 5, "end": 8, "category": "must_report"},
        ]})
        doc = {"run": {"id": "r-dup", "status": "completed", "report": {
            "stop_reason": "model_concluded",
            "candidates": [
                {"title": "a", "location": {"path": "cli.py", "start": 5, "end": 8}},
                {"title": "b", "location": {"path": "cli.py", "start": 6, "end": 7}},
            ],
            "excluded": [], "open_items": [],
        }}, "model_calls": []}
        s = score_report(doc, labels, group="single_agent")
        self.assertEqual((s["confirmed_tp"], s["matched_candidates"], s["duplicate_tp_hits"], s["false_positives"]), (1, 2, 1, 0))
        self.assertEqual(s["precision"], "100.0%")
        self.assertEqual(s["precision_ratio"], "1/1")

    def test_human_false_positive_overrides_position_match(self):
        # 人工把该候选标为 false_positive：位置匹配 must_report 也不得
        # 判为确认命中，正式指标以人工判定为准。
        labels = load_labels({"labels": [
            {"id": "H-1", "path": "cli.py", "start": 5, "end": 8, "category": "must_report"},
            {"id": "H-FP", "path": "cli.py", "start": 5, "end": 8, "category": "false_positive"},
        ]})
        doc = {"run": {"id": "r-hfp", "status": "completed", "report": {
            "stop_reason": "model_concluded",
            "candidates": [{"title": "命中却被人工否决", "location": {"path": "cli.py", "start": 5, "end": 8}}],
            "excluded": [], "open_items": [],
        }}, "model_calls": []}
        s = score_report(doc, labels, group="multi_agent_verify")
        self.assertEqual((s["confirmed_tp"], s["false_positives"], s["human_false_positives"]), (0, 1, 1))
        self.assertEqual(s["precision"], "0.0%")
        self.assertEqual(s["precision_ratio"], "0/1")
