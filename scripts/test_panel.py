import os
from pathlib import Path
import runpy
import subprocess
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

panel = runpy.run_path(str(Path(__file__).with_name("panel.py")))
sha = panel["sha"]
SOURCE, BACKEND = "1" * 40, "2" * 40


def command(*args, **kwargs):
    return subprocess.check_output(args, **kwargs, text=True, stderr=subprocess.PIPE).strip()


class PanelTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        base = Path(tmp.name).resolve()
        root = base / "live"
        self.ui = root / "ui"
        (self.ui / "assets").mkdir(parents=True)
        (root / "bin").mkdir()
        (root / "bin/forge-backend-shared").write_bytes(b"backend")
        (base / "BUILD").write_text(f"source={BACKEND}\n")
        (self.ui / "assets/old.js").write_bytes(b"old")
        (self.ui / "index.html").write_bytes(b'<script src="/assets/old.js"></script>')
        self.before = sha((self.ui / "index.html").read_bytes())
        with (base / "SHA256SUMS").open("w") as sums:
            for path in ("BUILD", "bin/forge-backend-shared", "ui/index.html", "ui/assets/old.js"):
                data = ((base if path == "BUILD" else root) / path).read_bytes()
                sums.write(f"{sha(data)}  ./{path}\n")
        self.args = SimpleNamespace(command="install", root=root, base=base, expect=self.before, pid=None)
        self.meta = panel["identity"]("1.2.3", SOURCE, BACKEND)
        self.files = {"index.html": b'<script src="/assets/new.js"></script>',
                      "assets/new.js": b"next", "assets/lazy.js": b"lazy"}
        self.after = sha(self.files["index.html"])

    def switch(self):
        return panel["switch"](self.args, (self.meta, self.files))

    def test_signed_static_archive(self):
        base = self.args.base
        dist = base / "dist"
        (dist / "assets").mkdir(parents=True)
        for name, data in self.files.items():
            (dist / name).write_bytes(b"<head></head>" + data if name == "index.html" else data)
        notices = base / "licenses"
        notices.mkdir()
        (notices / "font").write_text("notice")
        archive = base / "panel.zip"
        archive.write_bytes(panel["package"](dist, notices, [], self.meta))
        key = base / "key"
        command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key)
        public = base / "key.pub"
        command("ssh-keygen", "-Y", "sign", "-f", key, "-n", "forge-spirits-panel-v1-test", archive)
        args = SimpleNamespace(archive=archive, key=public, purpose="test", source=SOURCE,
                               fingerprint=command("ssh-keygen", "-lf", public, "-E", "sha256").split()[1],
                               version="1.2.3", backend=BACKEND)
        meta, files = panel["verified"](args)
        self.assertEqual(self.meta, meta)
        self.assertIn(SOURCE.encode(), files["index.html"])
        args.purpose = "release"
        with self.assertRaisesRegex(ValueError, "signature"):
            panel["verified"](args)
        args.purpose = "test"
        args.source = "3" * 40
        with self.assertRaisesRegex(ValueError, "source"):
            panel["verified"](args)
        archive.write_bytes(archive.read_bytes() + b"x")
        with self.assertRaisesRegex(ValueError, "signature"):
            panel["verified"](args)

    def test_lost_reply_and_guarded_rollback(self):
        root = self.ui.stat().st_ino
        self.switch()
        installed = (self.ui / "index.html").stat()
        self.assertEqual(self.switch()["index"], self.after)
        self.assertEqual((self.ui / "index.html").stat().st_ino, installed.st_ino)
        self.assertEqual((self.ui / "assets/old.js").read_bytes(), b"old")
        self.args.command = "rollback"
        self.args.to = self.before
        with self.assertRaisesRegex(ValueError, "stale"):
            panel["switch"](self.args)
        self.args.expect = self.after
        self.assertEqual(panel["switch"](self.args)["index"], self.before)
        self.assertEqual(self.ui.stat().st_ino, root)
        self.assertGreater(int((self.ui / "index.html").stat().st_mtime), int(installed.st_mtime))
        self.assertEqual((self.ui / "assets/lazy.js").read_bytes(), b"lazy")

    def test_rollback_from_damaged_assets_only_to_intact_version(self):
        self.switch()
        (self.ui / "assets/lazy.js").unlink()
        self.args.command = "status"
        with self.assertRaises(FileNotFoundError):
            panel["switch"](self.args)
        self.args.command = "rollback"
        self.args.expect, self.args.to = self.after, self.before
        self.assertEqual(panel["switch"](self.args)["index"], self.before)
        self.args.expect, self.args.to = self.before, self.after
        with self.assertRaises(FileNotFoundError):
            panel["switch"](self.args)
        self.assertEqual(sha((self.ui / "index.html").read_bytes()), self.before)

    def test_interrupted_switch(self):
        replace = os.replace

        def fail_index(src, dst):
            if dst == self.ui / "index.html":
                raise OSError("interrupted")
            replace(src, dst)

        with patch("os.replace", side_effect=fail_index), self.assertRaisesRegex(OSError, "interrupted"):
            self.switch()
        self.assertEqual(sha((self.ui / "index.html").read_bytes()), self.before)
        self.assertEqual(self.switch()["index"], self.after)

    def test_no_partial_write_on_collision_or_wrong_backend(self):
        self.meta["backend"] = SOURCE
        with self.assertRaisesRegex(ValueError, "incompatible"):
            self.switch()
        self.meta["backend"] = BACKEND
        (self.ui / "assets/lazy.js").write_bytes(b"other")
        with self.assertRaisesRegex(ValueError, "collision"):
            self.switch()
        self.assertFalse((self.ui / "assets/new.js").exists())
        (self.args.root / "bin/forge-backend-shared").write_bytes(b"changed")
        with self.assertRaisesRegex(ValueError, "Backend mismatch"):
            self.switch()

    def test_reject_links_unserved_and_missing_files(self):
        (self.ui / "assets/new.js").symlink_to(self.ui / "assets/old.js")
        with self.assertRaisesRegex(ValueError, "invalid file"):
            self.switch()
        for name in ("../bin/forge-spirits", "assets/nested/x.js", "assets/x.map", "spirit.svg"):
            with self.assertRaisesRegex(ValueError, "unexpected"):
                panel["validate"](dict(self.files, **{name: b"x"}))
        del self.files["assets/new.js"]
        with self.assertRaisesRegex(ValueError, "missing"):
            panel["validate"](self.files)


class ScopeTest(unittest.TestCase):
    def test_whole_release_diff(self):
        script = Path(__file__).resolve().with_name("panel-scope.sh")
        with tempfile.TemporaryDirectory() as work:
            def git(*args):
                return command("git", "-c", "user.name=Test", "-c", "user.email=t@example.org",
                               "-c", "commit.gpgsign=false", *args, cwd=work)
            git("init", "-q")
            git("commit", "--allow-empty", "-qm", "base")
            base = git("rev-parse", "HEAD")
            (Path(work) / "frontend").mkdir()
            for name, scope in [("frontend/app", "panel"), ("worker", "full"), ("frontend/style", "full")]:
                (Path(work) / name).write_text("change")
                git("add", name)
                git("commit", "-qm", name)
                self.assertEqual(command("sh", script, base, cwd=work), scope)
