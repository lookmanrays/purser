import unittest
from unittest.mock import Mock, patch

import ready


class OpenBuildDependenciesTest(unittest.TestCase):
    def test_waits_until_frozen_dependency_build_has_merged(self):
        briefs = {
            "P2-04": {
                "builder": "codex",
                "reviewer": "codex-2",
                "depends_on": ["P2-04b", "P2-04c"],
            },
            "P2-04b": {"status": "done", "depends_on": []},
            "P2-04c": {"status": "ready", "depends_on": []},
        }
        build = {
            "state": "open",
            "number": 120,
            "merged_at": None,
            "head": {"ref": "build/P2-04", "sha": "a" * 40},
        }
        dependency = {
            "state": "closed",
            "merged_at": "2026-12-28T01:00:00Z",
            "head": {"ref": "build/P2-04c"},
        }
        tags = {"P2-04c": "b" * 40}
        head_time = "2026-12-27T01:00:00Z"
        verdicts = Mock()
        with patch.multiple(
            ready,
            hold=Mock(return_value=None),
            has_contradiction=Mock(return_value=False),
            head_time=Mock(return_value=head_time),
            verdicts=verdicts,
            workflow_state=Mock(return_value={"CI": "success"}),
        ):
            for verdict, step in (("REQUEST CHANGES", "fix build"), ("APPROVE", "merge")):
                with self.subTest(verdict=verdict):
                    verdicts.return_value = {"codex-2": (head_time, verdict)}
                    rows, _ = ready.assess("example/project", briefs, [build], tags)
                    self.assertEqual("blocked", rows[0]["step"])
                    self.assertEqual("waiting for P2-04c", rows[0]["detail"])
                    self.assertEqual(120, rows[0]["pr"])
                    self.assertEqual(build["head"]["sha"], rows[0]["sha"])

                    rows, _ = ready.assess("example/project", briefs, [build, dependency], tags)
                    self.assertEqual(step, rows[0]["step"])
