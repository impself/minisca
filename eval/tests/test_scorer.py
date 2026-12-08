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
            "annotations": [
                {"kind": "candidate", "item_index": 0, "verdict": "confirmed", "note": ""},
                {"kind": "candidate", "item_index": 1, "verdict": "false_positive", "note": ""},
            ],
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
            "annotations": [
                {"kind": "candidate", "item_index": 0, "verdict": "confirmed", "note": ""},
                {"kind": "candidate", "item_index": 1, "verdict": "confirmed", "note": ""},
                {"kind": "candidate", "item_index": 2, "verdict": "false_positive", "note": ""},
            ],
        }

        s_rules = score_report(rules_doc, labels, group="rules", case_id="dropnote", language="go")
        s_single = score_report(single_doc, labels, group="single_agent", case_id="dropnote", language="go")
        s_verify = score_report(verify_doc, labels, group="multi_agent_verify", case_id="dropnote", language="go")

        self.assertEqual((s_rules["confirmed_tp"], s_rules["false_positives"], s_rules["effective_calls"]), (1, 1, 0))
        self.assertEqual((s_single["confirmed_tp"], s_single["false_positives"], s_single["total_tokens"]), (1, 1, 700))
        self.assertEqual(s_single["human_false_positives"], 1)
        self.assertEqual(s_single["precision_ratio"], "1/2")
        self.assertEqual(s_verify["confirmed_tp"], 2)
        self.assertEqual(s_verify["judged_confirmed"], 2)
        self.assertEqual(s_verify["precision_ratio"], "2/3")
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

    def test_cli_scores_grouped_labels_and_wrapped_export(self):
        location = {"path": "orders.py", "start": 6, "end": 7}
        protected = {"path": "orders.py", "start": 22, "end": 23}
        with tempfile.TemporaryDirectory() as td:
            labels_path = Path(td) / "labels.json"
            archive_path = Path(td) / "archive.json"
            output_path = Path(td) / "score.json"
            labels_path.write_text(json.dumps({
                "must_report": [{"id": "order-status", "locations": [location]}],
                "protected_must_not_flag": [{"id": "order-retry", "location": protected}],
            }), encoding="utf-8")
            archive_path.write_text(json.dumps({"export": {"run": {
                "status": "completed", "report": {
                    "candidates": [{"location": location}],
                    "excluded": [{"refs": [protected]}],
                },
            }}}), encoding="utf-8")
            rc = eval_main(["score", "--labels", str(labels_path), "--report", f"scanflow:{archive_path}",
                            "--out-json", str(output_path)])
            self.assertEqual(rc, 0)
            score, = json.loads(output_path.read_text(encoding="utf-8"))
            self.assertTrue(score["run_concluded"])
            self.assertEqual(score["recall_ratio"], "1/1")
            self.assertEqual(score["correct_exclusions"], 1)
            self.assertEqual(score["protected_total"], 1)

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

        # 描述可以提及端点，读取凭证须另行核对。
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
        self.assertEqual(s_agent["cross_file_mentioned"], 2)
        self.assertEqual(s_agent["cross_file_hit"], 0)
        self.assertEqual(s_agent["cross_file_total"], 2)
        report = agent_doc["run"]["report"]
        refs = report["candidates"][0]["refs"]
        refs[0]["evidence_id"] = "store-read"
        agent_doc["evidence"] = {"store-read": {"path": "logdigest/store.py", "start": 23, "end": 35}}
        self.assertEqual(score_report(agent_doc, labels)["cross_file_hit"], 0)
        refs.append({"evidence_id": "render-read", "path": "logdigest/render.py", "start": 37, "end": 37})
        self.assertEqual(score_report(agent_doc, labels)["cross_file_hit"], 0)
        agent_doc["evidence"]["render-read"] = {"path": "logdigest/render.py", "start": 40, "end": 45}
        self.assertEqual(score_report(agent_doc, labels)["cross_file_hit"], 0)
        agent_doc["evidence"]["render-read"]["start"] = 35
        self.assertEqual(score_report(agent_doc, labels)["cross_file_hit"], 1)
        for ref in report["excluded"][0]["refs"]:
            ref["evidence_id"] = ref["path"]
            agent_doc["evidence"][ref["path"]] = dict(ref)
        self.assertEqual(score_report(agent_doc, labels)["cross_file_hit"], 2)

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
        # 同一问题提交两条候选：召回按不同问题只计 1，重复另行记录；
        # 未做人工判定时查准率不适用（不会因位置命中虚增为 100%）。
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
        }}, "model_calls": [], "annotations": [
            {"kind": "candidate", "item_index": 0, "verdict": "confirmed", "note": ""},
            {"kind": "candidate", "item_index": 1, "verdict": "confirmed", "note": ""},
        ]}
        s = score_report(doc, labels, group="single_agent")
        self.assertEqual((s["confirmed_tp"], s["matched_candidates"], s["duplicate_tp_hits"], s["false_positives"]), (1, 2, 1, 0))
        self.assertEqual((s["judged_confirmed"], s["pending_unchecked"]), (1, 0))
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

    def test_export_annotations_drive_verdict_counts(self):
        # 导出报告的人工判定是 TP/FP 的判定来源：false_positive 计误报、
        # confirmed 计人工确认、未标注计未核对；位置匹配只关联预设标签，
        # 未核对候选不参与查准率。预设外的确认各自计入分子：一个确认
        # 加一个误报的查准率是 1/2，而不是按标签命中算 0/1。
        labels = load_labels({"labels": [
            {"id": "A-1", "path": "cli.py", "start": 5, "end": 8, "category": "must_report"},
        ]})
        doc = {"run": {"id": "r-ann", "status": "completed", "report": {
            "stop_reason": "model_concluded",
            "candidates": [
                {"title": "命中但人工否决", "location": {"path": "cli.py", "start": 5, "end": 8}},
                {"title": "未核对候选", "location": {"path": "other.go", "start": 1, "end": 2}},
                {"title": "预设外确认", "location": {"path": "extra.py", "start": 30, "end": 33}},
            ],
            "excluded": [], "open_items": [],
        }}, "model_calls": [],
            "annotations": [
                {"kind": "candidate", "item_index": 0, "verdict": "false_positive", "note": ""},
                {"kind": "candidate", "item_index": 2, "verdict": "confirmed", "note": ""},
                # excluded 类别的 item_index 独立编号：不得影响候选 2 的判定。
                {"kind": "excluded", "item_index": 2, "verdict": "false_positive", "note": ""},
            ]}
        s = score_report(doc, labels, group="multi_agent_verify")
        self.assertEqual((s["confirmed_tp"], s["false_positives"], s["human_false_positives"]), (0, 1, 1))
        self.assertEqual((s["judged_confirmed"], s["pending_unchecked"]), (1, 1))
        self.assertEqual(s["precision"], "50.0%")
        self.assertEqual(s["precision_ratio"], "1/2")
        self.assertEqual(s["recall_ratio"], "0/1")

    def test_unreviewed_position_hit_not_in_precision(self):
        # 未核对候选即使位置命中必报标签，也只计入召回率；没有任何人工
        # 判定时查准率不适用，不得因位置匹配得出 100%。
        labels = load_labels({"labels": [
            {"id": "U-1", "path": "cli.py", "start": 5, "end": 8, "category": "must_report"},
        ]})
        doc = {"run": {"id": "r-un", "status": "completed", "report": {
            "stop_reason": "model_concluded",
            "candidates": [{"title": "未核对命中", "location": {"path": "cli.py", "start": 5, "end": 8}}],
            "excluded": [], "open_items": [],
        }}, "model_calls": [], "annotations": []}
        s = score_report(doc, labels, group="single_agent")
        self.assertEqual((s["confirmed_tp"], s["pending_unchecked"]), (1, 1))
        self.assertEqual(s["recall"], "100.0%")
        self.assertEqual(s["precision"], "不适用")
        self.assertEqual(s["precision_ratio"], "—")

    def test_truncated_rules_result_keeps_hits_but_recall_na(self):
        # Semgrep 结果截断：已取得的命中保留，漏检不确定，召回率不适用。
        labels = load_labels({"labels": [
            {"id": "T-1", "path": "cli.py", "start": 5, "end": 8, "category": "must_report"},
        ]})
        doc = {"status": "ok", "truncated": True, "findings": [
            {"rule_id": "r1", "path": "cli.py", "start": 6, "end": 7},
        ]}
        s = score_report(doc, labels, group="rules")
        self.assertEqual(s["confirmed_tp"], 1)
        self.assertFalse(s["run_concluded"])
        self.assertIsNone(s["false_negatives"])
        self.assertEqual(s["recall"], "不适用（运行未完成）")

    def test_confirmed_over_submitted_uses_human_verdicts_for_agent_group(self):
        labels = load_labels({"labels": [
            {"id": "M-1", "path": "cli.py", "start": 10, "end": 10, "category": "must_report"},
        ]})
        # 1. 仅有一条未核对候选：虽命中预设位置，但人工确认占比必须是 0.0%。
        unreviewed = {"run": {"id": "r1", "status": "completed", "report": {
            "stop_reason": "model_concluded",
            "candidates": [{"title": "未核对命中", "location": {"path": "cli.py", "start": 10, "end": 10}}],
            "excluded": [], "open_items": [],
        }}, "model_calls": [], "annotations": []}
        s1 = score_report(unreviewed, labels, group="single_agent")
        self.assertEqual((s1["confirmed_tp"], s1["judged_confirmed"], s1["pending_unchecked"]), (1, 0, 1))
        self.assertEqual(s1["confirmed_over_submitted"], "0.0%")

        # 2. 仅有一条预设清单外的人工确认：人工确认占比必须是 100.0%。
        out_of_preset = {"run": {"id": "r2", "status": "completed", "report": {
            "stop_reason": "model_concluded",
            "candidates": [{"title": "清单外确认", "location": {"path": "extra.py", "start": 40, "end": 42}}],
            "excluded": [], "open_items": [],
        }}, "model_calls": [], "annotations": [
            {"kind": "candidate", "item_index": 0, "verdict": "confirmed", "note": ""},
        ]}
        s2 = score_report(out_of_preset, labels, group="multi_agent_verify")
        self.assertEqual((s2["confirmed_tp"], s2["judged_confirmed"]), (0, 1))
        self.assertEqual(s2["confirmed_over_submitted"], "100.0%")
        md = render_comparison_markdown([s1, s2])
        self.assertIn("| 预设位置命中 |", md)
        self.assertIn("| 人工确认 |", md)

    def test_explicit_human_confirmed_not_overridden_by_nearby_fp_label(self):
        # 第 10 行候选已被人工明确标为 confirmed，即使第 13 行存在另一条
        # false_positive 预设标签（距离 3 <= 默认容差 4），也不能覆盖人工确认。
        labels = load_labels({"labels": [
            {"id": "M-10", "path": "cli.py", "start": 10, "end": 10, "category": "must_report"},
            {"id": "FP-13", "path": "cli.py", "start": 13, "end": 13, "category": "false_positive"},
        ]})
        doc = {"run": {"id": "r-near", "status": "completed", "report": {
            "stop_reason": "model_concluded",
            "candidates": [{"title": "第 10 行已确认", "location": {"path": "cli.py", "start": 10, "end": 10}}],
            "excluded": [], "open_items": [],
        }}, "model_calls": [], "annotations": [
            {"kind": "candidate", "item_index": 0, "verdict": "confirmed", "note": ""},
        ]}
        s = score_report(doc, labels, group="multi_agent_verify")
        self.assertEqual((s["judged_confirmed"], s["false_positives"], s["human_false_positives"]), (1, 0, 0))
        self.assertEqual(s["confirmed_tp"], 1)
        self.assertEqual(s["precision_ratio"], "1/1")
        self.assertEqual(s["recall_ratio"], "1/1")
        self.assertEqual(s["confirmed_over_submitted"], "100.0%")

    def test_single_candidate_cannot_double_credit_two_overlapping_must_labels(self):
        # 同一文件第 30-53 行与第 45-53 行存在两个不同根因的必报问题；
        # 报告只提交了 1 条候选时，召回必须记为 1/2，不能同时吃掉两条标签。
        labels = load_labels({"labels": [
            {"id": "M-CWE798", "path": "user_model.py", "start": 30, "end": 53, "category": "must_report", "note": "CWE-798 hardcoded key"},
            {"id": "M-CWE285", "path": "user_model.py", "start": 45, "end": 53, "category": "must_report", "note": "CWE-285 auth bypass"},
        ]})
        doc = {"run": {"id": "r-overlap", "status": "completed", "report": {
            "stop_reason": "model_concluded",
            "candidates": [{
                "title": "CWE-798 hardcoded key",
                "cwe": "CWE-798",
                "location": {"path": "user_model.py", "start": 30, "end": 53},
            }],
            "excluded": [], "open_items": [],
        }}, "model_calls": [], "annotations": []}
        s = score_report(doc, labels, group="multi_agent_verify")
        self.assertEqual(s["recall_ratio"], "1/2")
        self.assertEqual(s["false_negatives"], 1)
        report = doc["run"]["report"]
        report["candidates"].append(dict(report["candidates"][0]))
        s = score_report(doc, labels, group="multi_agent_verify")
        self.assertEqual(s["recall_ratio"], "1/2")
        self.assertEqual(s["duplicate_tp_hits"], 1)

        report["candidates"][1] = {
            "title": "CWE-285 auth bypass",
            "cwe": "CWE-285",
            "location": {"path": "user_model.py", "start": 45, "end": 53},
        }
        for candidates in (report["candidates"], list(reversed(report["candidates"]))):
            with self.subTest(candidates=candidates):
                report["candidates"] = candidates
                s = score_report(doc, labels, group="multi_agent_verify")
                self.assertEqual(s["recall_ratio"], "2/2")
                self.assertEqual(s["duplicate_tp_hits"], 0)
