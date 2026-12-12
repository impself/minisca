import json
import tempfile
import unittest
from pathlib import Path

from minisca_eval.__main__ import main


class GitPairTest(unittest.TestCase):
    def test_anonymous_packet_checks_version_and_model(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            base = {
                "run": {
                    "id": "run-incremental", "snapshot_digest": "same-source", "model": "example-model",
                    "status": "completed", "started_at": "2026-12-13T01:00:00Z", "finished_at": "2026-12-13T01:00:04Z",
                    "report": {"stop_reason": "model_concluded", "excluded": [], "open_items": [], "candidates": [{
                        "title": "核对规则", "cwe": "CWE-840", "location": {"path": "rules.go", "start": 6, "end": 12},
                        "refs": [{"path": "rules.go", "start": 6, "end": 12, "evidence_id": "internal-number"}],
                    }]},
                },
                "model_calls": [{"status": "completed", "purpose": "investigate", "model_name": "example-model", "prompt_tokens": 50, "completion_tokens": 12}],
            }
            incremental, full = root / "incremental.json", root / "full.json"
            incremental.write_text(json.dumps(base), encoding="utf-8")
            base["run"]["id"] = "run-full"
            base["model_calls"].append({"status": "completed", "purpose": "plan", "model_name": "example-model", "prompt_tokens": 25, "completion_tokens": 5})
            full.write_text(json.dumps(base), encoding="utf-8")
            out = root / "packet"
            args = ["git-pair", "--incremental", str(incremental), "--full", str(full), "--out", str(out)]
            self.assertEqual(main(args), 0)
            raw = (out / "review.json").read_text(encoding="utf-8")
            self.assertNotIn("run-incremental", raw)
            self.assertNotIn("internal-number", raw)
            doc = json.loads(raw)
            self.assertEqual(doc["reports"]["A"]["candidates"][0]["cwe"], "CWE-840")
            self.assertEqual(doc["reports"]["B"]["candidates"][0]["refs"][0]["start"], 6)
            metrics = json.loads((out / "metrics.json").read_text(encoding="utf-8"))
            self.assertEqual(metrics["incremental"]["review_seconds"], 4)
            self.assertEqual(metrics["full"]["prompt_tokens"], 75)
            with self.assertRaisesRegex(ValueError, "新目录"):
                main(args)
            args[-1] = str(root / "other-packet")

            base["run"]["snapshot_digest"] = "different-source"
            full.write_text(json.dumps(base), encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "同一源码快照"):
                main(args)
            base["run"]["snapshot_digest"] = "same-source"
            base["model_calls"][0]["model_profile_id"] = "other-profile"
            full.write_text(json.dumps(base), encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "模型或配置不同"):
                main(args)
