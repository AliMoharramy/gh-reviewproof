from __future__ import annotations

import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import call, patch


ROOT = Path(__file__).resolve().parents[1]
CHECKER = ROOT / "validation" / "check_gofmt.py"


class GofmtCheckerTests(unittest.TestCase):
    def setUp(self) -> None:
        self.git = shutil.which("git")
        if self.git is None:
            self.fail("Git executable must be on PATH for this test")
        self.temporary = tempfile.TemporaryDirectory(prefix="reviewproof-gofmt-")
        self.root = Path(self.temporary.name)
        subprocess.run([self.git, "init", "-q"], cwd=self.root, check=True)
        subprocess.run(
            [self.git, "config", "core.autocrlf", "false"],
            cwd=self.root,
            check=True,
        )
        subprocess.run(
            [self.git, "config", "user.name", "Synthetic Test"],
            cwd=self.root,
            check=True,
        )
        subprocess.run(
            [self.git, "config", "user.email", "synthetic@example.invalid"],
            cwd=self.root,
            check=True,
        )

    def tearDown(self) -> None:
        self.temporary.cleanup()

    def _add(self, relative: str, content: str) -> None:
        path = self.root / relative
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8", newline="\n")
        subprocess.run([self.git, "add", "--", relative], cwd=self.root, check=True)

    def _check(self) -> subprocess.CompletedProcess[bytes]:
        git = shutil.which("git")
        if git is None:
            self.fail("Git executable must be on PATH for this test")
        gofmt = shutil.which("gofmt")
        if gofmt is None:
            self.fail("Go formatter must be on PATH for this test")
        environment = {
            "PATH": os.pathsep.join(
                (str(Path(git).parent), str(Path(gofmt).parent), os.defpath)
            ),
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

    def test_check_resolves_git_and_gofmt_from_separate_directories(self) -> None:
        git = self.root / "Git install" / "git"
        gofmt = self.root / "Go install" / "gofmt"
        with (
            patch(
                "validation.test_check_gofmt.shutil.which",
                side_effect=lambda name: {
                    "git": str(git),
                    "gofmt": str(gofmt),
                }[name],
            ) as which,
            patch("validation.test_check_gofmt.subprocess.run") as run,
        ):
            run.return_value = subprocess.CompletedProcess(
                args=[], returncode=0, stdout=b"", stderr=b""
            )
            self._check()

        self.assertEqual(which.call_args_list, [call("git"), call("gofmt")])
        environment = run.call_args.kwargs["env"]
        self.assertEqual(
            environment["PATH"],
            os.pathsep.join((str(git.parent), str(gofmt.parent), os.defpath)),
        )
        self.assertEqual(set(environment), {"PATH", "PYTHONIOENCODING"})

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
