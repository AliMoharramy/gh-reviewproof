from __future__ import annotations

import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
CHECKER = ROOT / "validation" / "check_gofmt.py"


class GofmtCheckerTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary = tempfile.TemporaryDirectory(prefix="reviewproof-gofmt-")
        self.root = Path(self.temporary.name)
        subprocess.run(["git", "init", "-q"], cwd=self.root, check=True)
        subprocess.run(
            ["git", "config", "user.name", "Synthetic Test"], cwd=self.root, check=True
        )
        subprocess.run(
            ["git", "config", "user.email", "synthetic@example.invalid"],
            cwd=self.root,
            check=True,
        )

    def tearDown(self) -> None:
        self.temporary.cleanup()

    def _add(self, relative: str, content: str) -> None:
        path = self.root / relative
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8")
        subprocess.run(["git", "add", "--", relative], cwd=self.root, check=True)

    def _check(self) -> subprocess.CompletedProcess[bytes]:
        gofmt = shutil.which("gofmt")
        self.assertIsNotNone(gofmt, "Go formatter must be on PATH for this test")
        environment = {
            "PATH": f"{Path(gofmt).parent}{os.pathsep}{os.defpath}",
            "PYTHONIOENCODING": "utf-8",
        }
        return subprocess.run(
            [sys.executable, str(CHECKER), "--root", str(self.root)],
            cwd=self.root,
            env=environment,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            check=False,
        )

    def test_paths_with_spaces_and_leading_dash_are_checked(self) -> None:
        self._add("dir with spaces/formatted source.go", "package sample\n")
        self._add("-unformatted source.go", "package sample\nfunc f( ){ }\n")

        result = self._check()

        self.assertEqual(result.returncode, 1, result.stderr.decode())
        self.assertIn(b'"-unformatted source.go"', result.stderr)
        self.assertNotIn(b'"dir with spaces/formatted source.go"', result.stderr)

    def test_formatted_tracked_go_files_pass(self) -> None:
        self._add("dir with spaces/source.go", "package sample\n\nfunc f() {}\n")
        result = self._check()
        self.assertEqual(result.returncode, 0, result.stderr.decode())
        self.assertIn(b"1 tracked Go files", result.stdout)


if __name__ == "__main__":
    unittest.main()
