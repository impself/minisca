import json
import tempfile
import unittest
from pathlib import Path

from minisca_eval.__main__ import main
from minisca_eval.owasp import load_owasp_expected, render_owasp_markdown, score_owasp


class OwaspScorerTest(unittest.TestCase):
    def test_owasp_scoring_youden_cwe_matching_and_verifier_filter(self):
        csv_text = "\n".join([
            "# test name, category, real vulnerability, cwe",
            "BenchmarkTest00001,sqli,true,89",
            "BenchmarkTest00002,sqli,false,89",
            "BenchmarkTest00003,xss,true,79",
            "BenchmarkTest00004,pathtraver,false,22",
        ])
        report = {
            "run": {
                "status": "completed",
                "report": {
                    "stop_reason": "model_concluded",
                    "candidates": [
                        {
                            "title": "SQL Injection",
                            "cwe": "CWE-89",
                            "location": {"path": "src/BenchmarkTest00001.java", "start": 40, "end": 50},
                            "verification_review": {"status": "confirmed_both", "verifier_verdict": "support"},
                        },
                        {
                            "title": "False positive SQLi",
                            "cwe": "CWE-89",
                            "location": {"path": "src/BenchmarkTest00002.java", "start": 30, "end": 35},
                            "verification_review": {"status": "disputed", "verifier_verdict": "exclude"},
                        },
                        {
                            "title": "Wrong CWE on XSS case",
                            "cwe": "CWE-22",
                            "location": {"path": "src/BenchmarkTest00003.java", "start": 20, "end": 25},
                            "verification_review": {"status": "confirmed_both", "verifier_verdict": "support"},
                        },
                    ],
                    "excluded": [],
                    "open_items": [],
                },
            },
            "model_calls": [{"status": "completed", "prompt_tokens": 1000, "completion_tokens": 200}],
        }
        with tempfile.TemporaryDirectory() as tmp:
            csv_path = Path(tmp) / "expected.csv"
            rep_path = Path(tmp) / "report.json"
            out_json = Path(tmp) / "out.json"
            csv_path.write_text(csv_text, encoding="utf-8")
            rep_path.write_text(json.dumps(report), encoding="utf-8")

            cases = load_owasp_expected(csv_path)
            self.assertEqual(len(cases), 4)

            # 原始候选：TP=1 (00001), FN=1 (00003 CWE 不匹配), FP=1 (00002), TN=1 (00004) => TPR=0.5, FPR=0.5, Youden=0.0
            raw = score_owasp(cases, [report], group="raw", match_cwe=True)
            self.assertEqual((raw["overall"]["tp"], raw["overall"]["fn"], raw["overall"]["fp"], raw["overall"]["tn"]), (1, 1, 1, 1))
            self.assertAlmostEqual(raw["overall"]["youden"], 0.0)
            self.assertEqual(raw["total_tokens"], 1200)

            # 过滤 Verifier exclude 后：00002 误报被消除 => TP=1, FN=1, FP=0, TN=2 => TPR=0.5, FPR=0.0, Youden=0.5
            filtered = score_owasp(cases, [report], group="verified", match_cwe=True, drop_verifier_excluded=True)
            self.assertEqual((filtered["overall"]["tp"], filtered["overall"]["fp"], filtered["overall"]["tn"]), (1, 0, 2))
            self.assertAlmostEqual(filtered["overall"]["youden"], 0.5)
            self.assertIn("Youden", render_owasp_markdown(filtered))

            # 仲裁确认（arbitrated_confirmed）在 only_confirmed_both 与 drop_verifier_excluded 口径下均被认可。
            arb_report = json.loads(json.dumps(report))
            arb_report["run"]["report"]["candidates"][0]["verification_review"] = {
                "status": "arbitrated_confirmed",
                "verifier_verdict": "exclude",
                "arbiter_verdict": "uphold",
            }
            arb_scored = score_owasp(cases, [arb_report], group="arb", match_cwe=True, only_confirmed_both=True)
            self.assertEqual(arb_scored["overall"]["tp"], 1)
            self.assertEqual(arb_scored["overall"]["fp"], 0)

            # CLI 入口端到端验证
            rc = main([
                "owasp-score",
                "--expected", str(csv_path),
                "--report", str(rep_path),
                "--drop-verifier-excluded",
                "--out-json", str(out_json),
            ])
            self.assertEqual(rc, 0)
            saved = json.loads(out_json.read_text(encoding="utf-8"))
            self.assertEqual(saved["overall"]["fp"], 0)
            self.assertEqual(len(saved["fn_cases"]), 1)
            self.assertEqual(saved["fn_cases"][0]["test_name"], "BenchmarkTest00003")


if __name__ == "__main__":
    unittest.main()
