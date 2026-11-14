import unittest

from logdigest.parse import parse_line
from logdigest.render import render_report
from logdigest.stats import top_paths


class ParseLineTest(unittest.TestCase):
    def test_combined_line(self):
        entry = parse_line(
            '127.0.0.1 - frank [10/Oct/2023:13:55:36] "GET /api HTTP/1.0" 200 2326'
        )
        self.assertIsNotNone(entry)
        self.assertEqual(entry.path, "/api")
        self.assertEqual(entry.status, 200)

    def test_dirty_line_returns_none(self):
        self.assertIsNone(parse_line("not a log line at all"))

    def test_dash_size(self):
        entry = parse_line('1.2.3.4 - - [x] "GET / HTTP/1.1" 304 -')
        self.assertIsNotNone(entry)
        self.assertEqual(entry.size, 0)


class StatsTest(unittest.TestCase):
    def test_top_paths_merge_query(self):
        entries = [
            parse_line('1.1.1.1 - - [x] "GET /a?u=1 HTTP/1.1" 200 1'),
            parse_line('1.1.1.1 - - [x] "GET /a?u=2 HTTP/1.1" 200 1'),
        ]
        self.assertEqual(top_paths(entries, 5), [("/a", 2)])


class RenderTest(unittest.TestCase):
    def test_report_contains_title_and_total(self):
        entries = [parse_line('1.1.1.1 - - [x] "GET /a HTTP/1.1" 200 1')]
        out = render_report(entries, 0, 5, "周报")
        self.assertIn("# 周报", out)
        self.assertIn("总请求数: 1", out)


if __name__ == "__main__":
    unittest.main()
