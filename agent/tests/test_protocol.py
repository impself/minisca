import io
import json
import threading
import unittest
from unittest import mock

from minisca_agent import protocol


class TestProtocolThreadSafety(unittest.TestCase):
    def test_concurrent_write_produces_valid_jsonl_lines(self) -> None:
        buf = io.StringIO()
        ch = protocol.Channel(lambda _msg: None)
        errors: list[Exception] = []

        def worker(tid: int) -> None:
            try:
                for i in range(50):
                    ch._write({"type": "progress", "tid": tid, "seq": i, "pad": "x" * 256})
            except Exception as exc:  # pragma: no cover
                errors.append(exc)

        with mock.patch("sys.stdout", buf):
            threads = [threading.Thread(target=worker, args=(i,)) for i in range(8)]
            for t in threads:
                t.start()
            for t in threads:
                t.join()

        self.assertEqual(errors, [])
        lines = [line for line in buf.getvalue().splitlines() if line]
        self.assertEqual(len(lines), 400)
        for line in lines:
            parsed = json.loads(line)
            self.assertEqual(parsed["type"], "progress")
            self.assertEqual(len(parsed["pad"]), 256)

    def test_cancel_event_stops_base_agent_immediately(self) -> None:
        from minisca_agent.base_agent import BaseAgent

        cancel_event = threading.Event()
        cancel_event.set()
        llm = mock.Mock()
        agent = BaseAgent(None, None, llm, "检查鉴权", cancel_event=cancel_event)
        report = agent.run()
        self.assertEqual(report["stop_reason"], "user_cancelled")
        llm.call.assert_not_called()

    def test_fit_checkpoint_state_trims_oversized_transcript(self) -> None:
        from minisca_agent.pipeline import fit_checkpoint_state

        big_state = {
            "goal": "g",
            "investigation": {
                "read_spans": [{"path": "a.go", "start": 1, "end": 5, "role": "primary", "evidence_id": "e1"}],
                "transcript": [f"entry-{i}: " + ("x" * 2000) for i in range(40)],
            },
            "report_draft": {"candidates": []},
        }
        fitted = fit_checkpoint_state(big_state, max_bytes=8192)
        encoded = json.dumps(fitted, ensure_ascii=False).encode("utf-8")
        self.assertLessEqual(len(encoded), 8192)
        self.assertEqual(len(fitted["investigation"]["read_spans"]), 1)
        self.assertLess(len(fitted["investigation"]["transcript"]), 40)
