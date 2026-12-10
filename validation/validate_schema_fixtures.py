#!/usr/bin/env python3
"""Validate contract, C18, and F02 JSON using Draft 2020-12 and formats."""

from __future__ import annotations

import copy
import json
import sys
from pathlib import Path

from jsonschema import Draft202012Validator, FormatChecker
from jsonschema.exceptions import FormatError


ROOT = Path(__file__).resolve().parents[1]


def load_json(path: Path) -> object:
    with path.open("r", encoding="utf-8") as source:
        return json.load(source)


def expect_valid(
    validator: Draft202012Validator, path: Path, document: object
) -> None:
    errors = sorted(
        validator.iter_errors(document),
        key=lambda error: tuple(str(item) for item in error.absolute_path),
    )
    if errors:
        error = errors[0]
        location = "/" + "/".join(str(item) for item in error.absolute_path)
        raise ValueError(f"{path.relative_to(ROOT)} rejected at {location or '/'}")


def expect_invalid(
    validator: Draft202012Validator, path: Path, document: object
) -> None:
    if validator.is_valid(document):
        raise ValueError(f"{path.relative_to(ROOT)} unexpectedly accepted")


def check_format_canaries(checker: FormatChecker) -> None:
    for format_name, valid, invalid in (
        ("date-time", "2026-12-10T12:00:00Z", "2026-02-30T12:00:00Z"),
        ("uri", "https://github.com/example/repo/pull/1", "http://[invalid"),
    ):
        checker.check(valid, format_name)
        try:
            checker.check(invalid, format_name)
        except FormatError:
            continue
        raise ValueError(f"Draft 2020-12 format checker accepted invalid {format_name} canary")


def main() -> int:
    schema_path = ROOT / "schemas" / "report-v0.1.0.json"
    schema = load_json(schema_path)
    Draft202012Validator.check_schema(schema)
    checker = FormatChecker()
    check_format_canaries(checker)
    validator = Draft202012Validator(schema, format_checker=checker)

    contract_root = ROOT / "testdata" / "contracts"
    contract_valid = ("complete.json", "partial.json")
    contract_invalid = ("invalid-missing-recheck.json", "invalid-semantic.json")
    for name in contract_valid:
        path = contract_root / name
        expect_valid(validator, path, load_json(path))
    for name in contract_invalid:
        path = contract_root / name
        expect_invalid(validator, path, load_json(path))

    c18_paths = sorted((ROOT / "internal" / "report" / "testdata" / "c18").glob("*.json"))
    if len(c18_paths) != 6:
        raise ValueError(f"expected six C18 JSON goldens, found {len(c18_paths)}")
    for path in c18_paths:
        expect_valid(validator, path, load_json(path))

    f02_paths = sorted((ROOT / "internal" / "cli" / "testdata" / "f02").glob("*.json"))
    if len(f02_paths) != 3:
        raise ValueError(f"expected three F02 reports, found {len(f02_paths)}")
    f02_documents = [(path, load_json(path)) for path in f02_paths]
    for path, document in f02_documents:
        expect_valid(validator, path, document)

    # Prove the validator rejects a schema violation independently of fixture
    # labels. The normative schema and all accepted report bytes stay unchanged.
    canary_path, canary_document = f02_documents[0]
    invalid_schema_document = copy.deepcopy(canary_document)
    if not isinstance(invalid_schema_document, dict):
        raise ValueError(f"{canary_path.relative_to(ROOT)} is not a JSON object")
    invalid_schema_document["semantic_verdict"] = "synthetic invalid canary"
    expect_invalid(validator, canary_path, invalid_schema_document)

    print(
        "schema validation passed: Draft 2020-12, explicit URI/date-time formats, "
        "2 valid + 2 invalid contract fixtures, 6 C18 goldens, 3 F02 reports, "
        "and negative schema/format canaries"
    )
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except Exception as error:
        print(f"schema validation failed: {error}", file=sys.stderr)
        raise SystemExit(1)
