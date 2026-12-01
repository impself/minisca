import unittest

from minisca_agent.base_agent import BaseAgent, parse_decision


class ReportDecisionTest(unittest.TestCase):
    def test_cross_file_refs_use_read_credentials(self):
        spans = [
            {"path": "entry.py", "start": 2, "end": 7, "role": "primary", "evidence_id": "entry-read"},
            {"path": "format.py", "start": 9, "end": 12, "role": "auxiliary", "evidence_id": "format-read"},
        ]
        agent = BaseAgent(None, None, None, "check", resume_state={"read_spans": spans})
        item = {"title": "格式处理", "path": "entry.py", "start": 3, "end": 4, "description": "调用格式转换",
                "impact": "输出格式", "reason": "已检查", "refs": [
                    {"path": "format.py", "start": 10, "end": 11, "evidence_id": "untrusted"},
                    {"path": "not-read.py", "start": 1, "end": 4},
                    {"path": "format.py", "start": 1, "end": 8},
                ]}
        result = agent._final_report({"candidates": [item], "excluded": [item]})
        for group in ("candidates", "excluded"):
            self.assertEqual([ref["evidence_id"] for ref in result[group][0]["refs"]], ["entry-read", "format-read"])

    def test_empty_object_is_not_a_report(self):
        self.assertIsNone(parse_decision('{"report": {}}'))

    def test_empty_result_lists_are_allowed(self):
        reply = '{"report":{"candidates":[],"excluded":[],"open_items":[],"coverage_note":"无候选"}}'
        self.assertEqual(parse_decision(reply)["report"]["candidates"], [])

    def test_result_lists_require_objects(self):
        reply = '{"report":{"candidates":[1],"excluded":[],"open_items":[],"coverage_note":""}}'
        self.assertIsNone(parse_decision(reply))

    def test_empty_open_item_is_rejected(self):
        reply = '{"report":{"candidates":[],"excluded":[],"open_items":[{}],"coverage_note":""}}'
        self.assertIsNone(parse_decision(reply))

    def test_candidate_requires_fields_and_ordered_lines(self):
        base = '{"report":{"candidates":[%s],"excluded":[],"open_items":[],"coverage_note":""}}'
        complete = ('{"title":"t","path":"a.go","start":1,"end":2,'
                    '"description":"d","impact":"i"}')
        self.assertIsNotNone(parse_decision(base % complete))
        for broken in [
            '{"path":"a.go","start":1,"end":2,"description":"d","impact":"i"}',
            '{"title":"t","path":"","start":1,"end":2,"description":"d","impact":"i"}',
            '{"title":"t","path":"a.go","start":2,"end":1,"description":"d","impact":"i"}',
            '{"title":"t","path":"a.go","start":0,"end":2,"description":"d","impact":"i"}',
            '{"title":"t","path":"a.go","start":1,"end":2,"impact":"i"}',
            '{"title":"t","path":"a.go","start":1,"end":2,"description":"d"}',
            '{"title":"t","path":"a.go","start":"1","end":2,"description":"d","impact":"i"}',
        ]:
            with self.subTest(entry=broken):
                self.assertIsNone(parse_decision(base % broken))

    def test_excluded_requires_reason(self):
        base = '{"report":{"candidates":[],"excluded":[%s],"open_items":[],"coverage_note":""}}'
        ok = '{"title":"t","path":"a.go","start":1,"end":1,"reason":"r"}'
        self.assertIsNotNone(parse_decision(base % ok))
        self.assertIsNone(parse_decision(base % '{"title":"t","path":"a.go","start":1,"end":1}'))

    def test_open_item_requires_detail_or_note(self):
        base = '{"report":{"candidates":[],"excluded":[],"open_items":[%s],"coverage_note":""}}'
        self.assertIsNotNone(parse_decision(base % '{"kind":"open","detail":"d"}'))
        self.assertIsNotNone(parse_decision(base % '{"kind":"open","note":"n"}'))
        self.assertIsNone(parse_decision(base % '{"kind":"open"}'))
        self.assertIsNone(parse_decision(base % '{"kind":"open","detail":"  "}'))

    def test_blank_detail_falls_back_to_note_in_assembly(self):
        # 校验允许空白 detail + 有效 note；组装必须取 note，不得存入空白条目。
        agent = BaseAgent(None, None, None, "goal")
        report = agent._final_report({
            "open_items": [{"kind": "open", "detail": "   ", "note": "需要更多证据"}],
        })
        self.assertEqual(report["open_items"][0]["detail"], "需要更多证据")
        self.assertEqual(report["stop_reason"], "model_concluded")
