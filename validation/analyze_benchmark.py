#!/usr/bin/env python3
"""Command line interface for private ReviewProof benchmark analysis."""

from __future__ import annotations

import argparse
import os
import pathlib
import sys

from benchmark_analysis import (
    AnalysisError,
    MAX_LEDGER_BYTES,
    _safe_read,
    analyze,
    atomic_write,
    summary_json,
    summary_markdown,
)


ROOT = pathlib.Path(__file__).resolve().parents[1]
DEFAULT_SCHEMA = ROOT / "schemas" / "report-v0.1.0.json"


class Parser(argparse.ArgumentParser):
    def error(self, _message: str) -> None:
        self.print_usage(sys.stderr)
        self.exit(2, "analyze_benchmark.py: invalid arguments\n")


def build_parser() -> argparse.ArgumentParser:
    parser = Parser(description=__doc__)
    parser.add_argument("--ledger", required=True, help="private JSON benchmark ledger")
    parser.add_argument("--evidence-root", required=True, help="root containing private run evidence directories")
    parser.add_argument("--schema", default=str(DEFAULT_SCHEMA), help="independent report JSON Schema")
    parser.add_argument("--json-out", required=True, help="aggregate JSON output path")
    parser.add_argument("--markdown-out", required=True, help="aggregate Markdown output path")
    return parser


def main(argv: list[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    try:
        ledger_bytes = _safe_read(pathlib.Path(args.ledger).absolute(), MAX_LEDGER_BYTES)
        schema_bytes = _safe_read(pathlib.Path(args.schema).absolute(), 2 * 1024 * 1024)
        json_target = pathlib.Path(args.json_out).absolute()
        markdown_target = pathlib.Path(args.markdown_out).absolute()
        if json_target == markdown_target:
            raise AnalysisError("output_path_collision")
        summary = analyze(ledger_bytes, args.evidence_root, schema_bytes)
        atomic_write(json_target, summary_json(summary))
        atomic_write(markdown_target, summary_markdown(summary))
        print("benchmark analysis complete; aggregate outputs written")
        return 0
    except AnalysisError as error:
        print(f"benchmark analysis failed: {error.code}", file=sys.stderr)
        return 1
    except Exception:
        print("benchmark analysis failed: input or output unavailable", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
