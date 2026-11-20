import unittest

from minisca_agent.base_agent import parse_decision


class ReportDecisionTest(unittest.TestCase):
    def test_empty_object_is_not_a_report(self):
        self.assertIsNone(parse_decision('{"report": {}}'))

    def test_empty_result_lists_are_allowed(self):
        reply = '{"report":{"candidates":[],"excluded":[],"open_items":[],"coverage_note":"无候选"}}'
        self.assertEqual(parse_decision(reply)["report"]["candidates"], [])

    def test_result_lists_require_objects(self):
        reply = '{"report":{"candidates":[1],"excluded":[],"open_items":[],"coverage_note":""}}'
        self.assertIsNone(parse_decision(reply))
