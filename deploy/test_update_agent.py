"""Offline tests. All host commands are replaced with local fakes."""
import importlib.util
import json
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("agent", Path(__file__).with_name("update-agent.py"))
agent = importlib.util.module_from_spec(spec)
spec.loader.exec_module(agent)


class UpdateAgentTest(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.dir = Path(folder.name)
        self.args = SimpleNamespace(queue=self.dir, source=self.dir, image=None,
                                    backup="backup", health="health", compose="compose.yml")
        self.before = "a" * 40
        self.after = "b" * 40
        self.request = self.dir / "request"
        discover = patch.object(agent, "discover", return_value=(self.before, self.after, "v2.0.0"))
        discover.start()
        self.addCleanup(discover.stop)

    def state(self):
        return json.loads((self.dir / "status.json").read_text())["state"]

    @patch.object(agent, "run")
    def test_approval_and_sequence(self, run):
        agent.poll(self.args)
        self.assertEqual(self.state(), "available")
        run.assert_not_called()
        self.request.write_text(self.after)
        agent.poll(self.args)
        self.assertEqual(self.state(), "current")
        steps = [call.args for call in run.call_args_list]
        self.assertEqual(steps[0], ("backup",))
        self.assertEqual(steps[1][-3:], ("merge", "--ff-only", self.after))
        self.assertTrue(steps[2][0].endswith("install.sh"))
        self.assertEqual(steps[3], ("health",))
        self.assertFalse(self.request.exists())

    @patch.object(agent, "run")
    def test_stale_and_failed_backup(self, run):
        self.request.write_text(self.before)
        with self.assertRaises(ValueError):
            agent.poll(self.args)
        run.assert_not_called()
        self.request.write_text(self.after)
        run.side_effect = OSError("backup failed")
        with self.assertRaises(OSError):
            agent.poll(self.args)
        run.assert_called_once_with("backup")

    @patch.object(agent.subprocess, "run")
    @patch.object(agent, "run")
    def test_only_backend_restarts(self, run, compose):
        self.args.image = "example/backend:stable"
        agent.discover.return_value = (self.before, self.after, "example/backend@sha256:" + "a"*64)
        self.request.write_text(self.after)
        agent.poll(self.args)
        self.assertEqual(compose.call_args.args[0][-1], "backend")
        self.assertIn("--no-deps", compose.call_args.args[0])
        self.assertIn("@sha256:", compose.call_args.kwargs["input"])
        self.assertEqual([c.args for c in run.call_args_list], [("backup",), ("health",)])


if __name__ == "__main__":
    unittest.main()
