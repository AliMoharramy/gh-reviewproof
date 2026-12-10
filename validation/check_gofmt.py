#!/usr/bin/env python3
"""Check every tracked Go file without shell splitting or path interpolation."""

from __future__ import annotations

import argparse
import json
import os
import subprocess
import sys
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--root",
        type=Path,
        default=Path(__file__).resolve().parents[1],
        help="checkout to inspect (defaults to this script's repository)",
    )
    root = parser.parse_args().root.resolve()
    try:
        listing = subprocess.run(
            ["git", "ls-files", "-z", "--", "*.go"],
            cwd=root,
            check=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
        )
    except (OSError, subprocess.CalledProcessError):
        print("gofmt check failed: could not list tracked Go files", file=sys.stderr)
        return 2

    paths = [os.fsdecode(value) for value in listing.stdout.split(b"\0") if value]
    failures: list[tuple[str, str]] = []
    for relative in paths:
        source = root / relative
        try:
            content = source.read_bytes()
            result = subprocess.run(
                ["gofmt", "-d"],
                input=content,
                stdout=subprocess.PIPE,
                stderr=subprocess.DEVNULL,
                check=False,
            )
        except OSError:
            failures.append((relative, "could not run gofmt"))
            continue
        if result.returncode != 0:
            failures.append((relative, "gofmt failed"))
        elif result.stdout:
            failures.append((relative, "not gofmt-formatted"))

    if failures:
        for path, reason in failures:
            print(f"{reason}: {json.dumps(path, ensure_ascii=True)}", file=sys.stderr)
        return 1
    print(f"gofmt check passed for {len(paths)} tracked Go files")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
