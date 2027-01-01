#!/usr/bin/env python3
"""Exercise the built CLI's offline process contract without credentials."""

from __future__ import annotations

import os
import subprocess
import sys
from pathlib import Path


HELP = (
    b"Usage: gh-reviewproof <command>\n\n"
    b"Commands:\n  inspect   Inspect pull request review evidence\n\n"
    b"Inspect usage:\n"
    b"  gh-reviewproof inspect TARGET [--format terminal|json|markdown] [--unresolved]\n\n"
    b"Options:\n  --help    Show this help\n  --version Show version\n"
)
VERSION = b"gh-reviewproof 0.1.0-alpha (development)\n"
USAGE_DIAGNOSTIC = (
    b"invalid inspect arguments; usage: inspect TARGET [--format terminal|json|markdown] [--unresolved]\n"
)


def main() -> int:
    alpha = len(sys.argv) == 3 and sys.argv[1] == "--alpha"
    if not alpha and (len(sys.argv) != 2 or sys.argv[1] == "--alpha"):
        print("usage: check_cli_smoke.py [--alpha] PATH_TO_BUILT_EXECUTABLE", file=sys.stderr)
        return 2
    executable = Path(sys.argv[-1]).resolve(strict=True)
    if not executable.is_file():
        print("CLI smoke failed: executable path is not a regular file", file=sys.stderr)
        return 2

    # This clean environment deliberately contains no GitHub credentials or
    # inherited gh configuration. Every case exits before authentication.
    environment = {"PATH": os.defpath, "LANG": "C.UTF-8"}
    expected_version = b"gh-reviewproof 0.1.0-alpha\n" if alpha else VERSION
    cases = (
        ("help", ["--help"], 0, HELP, b""),
        ("version", ["--version"], 0, expected_version, b""),
        ("missing command", [], 2, b"", b"a command is required (use --help)\n"),
        ("unknown command", ["not-a-command"], 2, b"", b'unknown command: "not-a-command"\n'),
        ("invalid inspect arguments", ["inspect"], 2, b"", USAGE_DIAGNOSTIC),
        ("malformed target", ["inspect", "not-a-target"], 2, b"", USAGE_DIAGNOSTIC),
    )

    for name, args, expected_code, expected_stdout, expected_stderr in cases:
        try:
            result = subprocess.run(
                [str(executable), *args],
                stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                env=environment,
                timeout=5,
                check=False,
            )
        except (OSError, subprocess.TimeoutExpired):
            print(f"CLI smoke failed: {name} did not complete", file=sys.stderr)
            return 1
        if (
            result.returncode != expected_code
            or result.stdout != expected_stdout
            or result.stderr != expected_stderr
        ):
            print(
                f"CLI smoke failed: {name} exit={result.returncode} "
                f"stdout_bytes={len(result.stdout)} stderr_bytes={len(result.stderr)}",
                file=sys.stderr,
            )
            return 1
        print(f"CLI smoke passed: {name} (exit {expected_code})")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
