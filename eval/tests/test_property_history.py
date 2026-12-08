"""离线评测器属性测试：覆盖计分顺序无关性与畸形行号容错。"""

import random
import unittest

from minisca_eval import scorer


class EvalPropertyHistoryTest(unittest.TestCase):
    def test_property_scorer_order_independence_and_malformed_lines(self):
        rng = random.Random(2026)
        labels = scorer.load_labels({
            "case_id": "prop",
            "language": "py",
            "labels": [
                {"id": "L1", "path": "a.py", "start": 10, "end": 12, "category": "must_report", "cross_file": False},
                {"id": "L2", "path": "b.py", "start": 25, "end": 28, "category": "must_report", "cross_file": False},
                {"id": "L3", "path": "c.py", "start": 40, "end": 42, "category": "protected", "cross_file": False},
            ],
        })
        cands_base = [
            {"title": "C1", "location": {"path": "./a.py", "start": 10, "end": 12}, "refs": []},
            {"title": "C2", "location": {"path": "b.py", "start": "not-an-int", "end": 28}, "refs": [{"path": "b.py", "start": 25, "end": 28}]},
        ]
        excl_base = [
            {"title": "E1", "reason": "ok", "refs": [{"path": "c.py", "start": 40, "end": 42}]},
        ]
        baseline = scorer.score_report(
            {"stop_reason": "model_concluded", "candidates": list(cands_base), "excluded": excl_base, "open_items": []},
            labels,
            group="g", case_id="c", language="py",
        )
        for _ in range(50):
            shuffled = list(cands_base)
            rng.shuffle(shuffled)
            got = scorer.score_report(
                {"stop_reason": "model_concluded", "candidates": shuffled, "excluded": excl_base, "open_items": []},
                labels,
                group="g", case_id="c", language="py",
            )
            self.assertEqual(got["confirmed_tp"], baseline["confirmed_tp"])
            self.assertEqual(got["false_positives"], baseline["false_positives"])
            self.assertEqual(got["false_negatives"], baseline["false_negatives"])
            self.assertEqual(got["correct_exclusions"], baseline["correct_exclusions"])


if __name__ == "__main__":
    unittest.main()
