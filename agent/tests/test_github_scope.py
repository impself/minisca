import unittest

from minisca_agent.base_agent import BaseAgent


class GitHubScopeTest(unittest.TestCase):
    def test_auxiliary_candidate_requires_changed_source_evidence_for_expansion(self):
        agent = BaseAgent(
            None, None, None, "检查变更", allow_stage_spawn=True,
            handoff={"change_scoped": True, "scope": {"focus_files": ["changed.go"]}},
        )
        agent._read_spans.extend([
            {"path": "changed.go", "start": 1, "end": 5, "evidence_id": "change-read", "role": "primary"},
            {"path": "related.go", "start": 8, "end": 15, "evidence_id": "related-read", "role": "auxiliary"},
        ])
        candidate = {
            "title": "关联写入需核对", "path": "related.go", "start": 9, "end": 11,
            "description": "关联写入行为待确认", "impact": "更新访问范围",
        }
        candidates, pending = agent._collect_candidates([candidate])
        self.assertEqual(candidates, [])
        self.assertEqual(len(pending), 1)
        self.assertEqual(agent.spawned_subtasks(), [])

        candidate["refs"] = [{"path": "changed.go", "start": 3, "end": 4}]
        candidates, pending = agent._collect_candidates([candidate])
        self.assertEqual(candidates, [])
        self.assertEqual(len(pending), 1)
        subtask, = agent.spawned_subtasks()
        self.assertEqual(subtask["target_paths"], ["related.go"])
        self.assertEqual({ref["evidence_id"] for ref in subtask["basis_refs"]}, {"change-read", "related-read"})

        agent._collect_candidates([candidate])
        self.assertEqual(len(agent.spawned_subtasks()), 1)
