"""Offline loss of a CLI read response. No daemon or provider."""
import json
from pathlib import Path
import runpy
import subprocess
import unittest
from unittest.mock import patch

Stand = runpy.run_path(str(Path(__file__).with_name("run.py")))["Stand"]


def reply(exit_code, code=None):
    value = dict(version=1, ok=exit_code == 0)
    if code:
        value["error"] = dict(code=code)
    else:
        value["data"] = dict(status="done")
    return subprocess.CompletedProcess([], exit_code, json.dumps(value).encode(), b"")


class Readback(unittest.TestCase):
    def setUp(self):
        self.stand = Stand(Path.cwd(), None)

    def test_read(self):
        with patch("subprocess.run", side_effect=[reply(6, "outcome_unknown"), reply(0)]) as run:
            self.assertEqual(self.stand.status("task1"), "done")
            self.assertEqual(run.call_count, 2)
            self.assertEqual(run.call_args_list[0], run.call_args_list[1])

    def test_bound_and_no_mutation_retry(self):
        for op, failure, count in [
            ("show", reply(6, "outcome_unknown"), 2),
            ("show", reply(4, "forbidden"), 1),
            ("queue", reply(6, "outcome_unknown"), 1),
        ]:
            with self.subTest(op=op, count=count), patch("subprocess.run", return_value=failure) as run:
                with self.assertRaises(RuntimeError):
                    self.stand.cli("task", op, "site", "task1")
                self.assertEqual(run.call_count, count)
