import json
import unittest

from minisca_agent.base_agent import BaseAgent, parse_decision
from minisca_agent.roles import VerifierAgent, build_blind_verifier_input, compare_verdicts


RULES = [{"id": "R1", "text": "已关闭订单应显示为归档。"}]
TARGET = {"path": "handler.go", "start": 3, "end": 5}
STEP = {"path": "rules.go", "start": 3, "end": 5}


class BusinessEvidenceTest(unittest.TestCase):
    def test_report_uses_registered_trace_evidence(self):
        agent = BaseAgent(None, None, None, "检查订单显示", business_rules=RULES, resume_state={
            "read_spans": [
                {**TARGET, "role": "primary", "evidence_id": "worker-target"},
                {**STEP, "role": "auxiliary", "evidence_id": "worker-step"},
            ],
        })
        candidate = {
            **TARGET, "title": "归档显示", "description": "显示原状态", "impact": "订单列表显示",
            "rule_ids": ["R1"],
            "trace_steps": [{**STEP, "description": "显示函数返回原状态", "evidence_id": "model-value"}],
        }
        excluded = {**STEP, "title": "列出状态", "reason": "规则只限制归档显示", "rule_ids": ["R1"]}
        proposal = {"candidates": [candidate], "excluded": [excluded], "open_items": [], "coverage_note": "已读取两个文件"}
        parsed = parse_decision(json.dumps({"report": proposal}))
        self.assertIsNotNone(parsed)
        report = agent._final_report(parsed["report"])
        self.assertEqual(report["open_items"], [])
        self.assertEqual(report["excluded"][0]["rule_ids"], ["R1"])
        finding = report["candidates"][0]
        self.assertEqual(finding["rule_ids"], ["R1"])
        reference = {**STEP, "evidence_id": "worker-step"}
        self.assertEqual(finding["trace_steps"], [{**reference, "description": "显示函数返回原状态"}])
        self.assertIn(reference, finding["refs"])

        for fields, detail in (
            ({"rule_ids": []}, "有效业务规则编号"),
            ({"rule_ids": ["R9"]}, "有效业务规则编号"),
            ({"trace_steps": [{**STEP, "end": 6, "description": "核对状态"}]}, "缺少已读源码凭证"),
        ):
            with self.subTest(fields=fields):
                report = agent._final_report({**proposal, "candidates": [{**candidate, **fields}]})
                self.assertEqual(report["candidates"], [])
                self.assertIn(detail, report["open_items"][0]["detail"])
                self.assertEqual(report["open_items"][0].get("rule_ids"), None if "rule_ids" in fields else ["R1"])
        report = agent._final_report({**proposal, "excluded": [{**excluded, "rule_ids": ["R9"]}]})
        self.assertEqual(report["excluded"], [])
        self.assertIn("有效业务规则编号", report["open_items"][0]["detail"])
        malformed = {**candidate, "trace_steps": [{**STEP, "description": ""}]}
        self.assertIsNone(parse_decision(json.dumps({"report": {**proposal, "candidates": [malformed]}})))

    def test_open_items_keep_only_explicit_business_rules(self):
        agent = BaseAgent(None, None, None, "检查订单显示", business_rules=RULES)
        proposal = {"candidates": [], "excluded": [], "coverage_note": "缺少部署材料", "open_items": [
            {"kind": "open", "detail": "缺少归档策略", "rule_ids": ["R1"]},
            {"kind": "open", "detail": "缺少历史订单样本", "rule_ids": ["R9"]},
            {"kind": "open", "detail": "报告正文提到 R1"},
        ]}
        parsed = parse_decision(json.dumps({"report": proposal}))
        self.assertIsNotNone(parsed)
        report = agent._final_report(parsed["report"])
        self.assertEqual(report["open_items"], [
            {"kind": "open", "detail": "缺少归档策略", "rule_ids": ["R1"]},
            {"kind": "open", "detail": "缺少历史订单样本"},
            {"kind": "open", "detail": "报告正文提到 R1"},
        ])
        proposal["open_items"][0]["rule_ids"] = "R1"
        self.assertIsNone(parse_decision(json.dumps({"report": proposal})))

    def test_verifier_gets_locations_and_needs_its_own_cross_file_reads(self):
        blind = build_blind_verifier_input({
            "location": TARGET, "description": "调查者结论", "rule_ids": ["R1"],
            "refs": [{**TARGET, "evidence_id": "worker-target"}, {**STEP, "evidence_id": "worker-step"}],
            "trace_steps": [{**STEP, "description": "调查者判断", "evidence_id": "worker-step"}],
        }, snapshot_id="snapshot", goal="检查订单显示", work_id="V-C1", business_rules=RULES)
        self.assertEqual(blind["related_locations"], [STEP])
        for private in ("调查者结论", "调查者判断", "worker-step"):
            self.assertNotIn(private, json.dumps(blind, ensure_ascii=False))

        target_read = {**TARGET, "role": "primary", "evidence_id": "verifier-target"}
        step_read = {**STEP, "role": "auxiliary", "evidence_id": "verifier-step"}
        verdict = {**TARGET, "decision": "support", "reason": "规则与源码行为不同"}
        verifier = VerifierAgent(None, None, None, blind, resume_state={"read_spans": [target_read]})
        self.assertIn("rules.go:3-5", verifier._goal)
        incomplete = verifier._validate_verdict(verdict)
        self.assertEqual(incomplete["decision"], "insufficient")
        self.assertIn("rules.go:3-5", incomplete["reason"])
        self.assertEqual(compare_verdicts("candidate", incomplete)["status"], "disputed")

        verifier = VerifierAgent(None, None, None, blind, resume_state={"read_spans": [target_read, step_read]})
        complete = verifier._validate_verdict(verdict)
        self.assertEqual(compare_verdicts("candidate", complete)["status"], "confirmed_both")
        self.assertEqual([ref["evidence_id"] for ref in complete["refs"]], ["verifier-target", "verifier-step"])
