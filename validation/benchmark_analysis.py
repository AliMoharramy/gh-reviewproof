#!/usr/bin/env python3
"""Validate private benchmark evidence and emit aggregate-only results.

This module intentionally keeps private case data out of its summary model.
It validates collector artifacts before it ever reads an accepted report and
uses strict, bounded JSON/file handling because all evidence is untrusted.
"""

from __future__ import annotations

import atexit
import datetime as dt
import hashlib
import json
import math
import os
import pathlib
import re
import shutil
import stat
import subprocess
import tempfile
from collections import Counter, defaultdict
from dataclasses import dataclass
from typing import Any, Iterable


FORMAT = "reviewproof-benchmark-ledger-1"
SUMMARY_FORMAT = "reviewproof-benchmark-summary-1"
LINUX_FORMAT = "reviewproof-linux-evidence-1"
WINDOWS_FORMAT = "windows-v2"
MAX_LEDGER_BYTES = 16 * 1024 * 1024
MAX_MANIFEST_BYTES = 65_536
MAX_STDOUT_BYTES = 8 * 1024 * 1024
MAX_STDERR_BYTES = 32 * 1024
MAX_CASES = 100_000
MAX_RUNS = 100_000
MAX_JSON_DEPTH = 80
SHA1_RE = re.compile(r"^(?:[0-9a-f]{40}|[0-9a-f]{64})$")
SHA256_RE = re.compile(r"^[0-9a-f]{64}$")
SAFE_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$")
PUBLIC_PR_RE = re.compile(
    r"^https://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/pull/([1-9][0-9]*)$"
)

COHORTS = ("development", "smoke", "controlled", "held_out")
LABEL_STATES = ("supported", "unsupported", "ambiguous", "unlabeled")
STRUCTURAL_CLASSES = (
    "range_overlap_observed",
    "adjacent_insertion_observed",
    "change_elsewhere_in_file",
    "file_unchanged",
    "file_renamed",
    "file_removed",
    "unknown",
)
ANCHOR_TYPES = ("line_old", "line_new", "file")
CHANGE_TYPES = (
    "overlap",
    "adjacent_insertion",
    "elsewhere_change",
    "no_change",
    "rename",
    "removal",
    "boundary",
    "unsupported_encoding",
)
EXPECTED_FACT_FIELDS = (
    "classification",
    "file_changed",
    "direct_overlap",
    "nearest_changed_old_line_distance",
    "nearest_changed_old_lines",
    "changed_old_ranges",
    "insertion_boundaries",
    "adjacent_insertion",
    "patch_verification",
)
CLASSIFICATION_ONLY = "classification"
METRIC_FACT_FIELDS = EXPECTED_FACT_FIELDS

_WINDOWS_COMMON = frozenset(
    {
        "evidence_version",
        "source_sha",
        "executable_sha256",
        "executable_file_version",
        "process_status",
        "process_id",
        "process_started_at_utc",
        "process_completed_at_utc",
        "process_exit_code",
        "collection_status",
        "collection_started_at_utc",
        "collection_completed_at_utc",
        "maximum_stdout_bytes",
        "maximum_stderr_bytes",
        "stdout_partial_file",
        "stdout_file",
        "stderr_raw_partial_file",
        "stderr_file",
        "stdout_bytes",
        "stderr_bytes",
        "sanitized_stderr_lines_omitted",
    }
)
_WINDOWS_V2 = frozenset(
    {
        "stdout_stream_complete",
        "stderr_stream_complete",
        "stdout_stream_bytes",
        "stderr_stream_bytes",
        "stdout_limit_exceeded",
        "stderr_limit_exceeded",
        "output_limit_terminated",
        "stdout_finalized",
        "stderr_sanitized",
        "stderr_raw_removed",
        "stdout_sha256",
        "stderr_sha256",
        "finalization_stage",
    }
)
_WINDOWS_V2_WITH_LIFECYCLE_FAILURE = _WINDOWS_V2 | {"collector_lifecycle_failed"}
_LINUX_MANIFEST_FIELDS = frozenset(
    {
        "format",
        "v2_semantics_reference",
        "v2_compatible",
        "capture_id",
        "source_sha",
        "executable_sha256",
        "executable_file_version",
        "arguments",
        "process_status",
        "process_id",
        "process_started_at_utc",
        "process_completed_at_utc",
        "process_exit_code",
        "termination_reason",
        "collection_status",
        "collector_exit_code",
        "collection_started_at_utc",
        "collection_completed_at_utc",
        "capture_finished_at_utc",
        "maximum_stdout_bytes",
        "maximum_stderr_bytes",
        "timeout_seconds",
        "stdout_partial_file",
        "stdout_file",
        "stderr_raw_partial_file",
        "stderr_file",
        "stdout_bytes",
        "stderr_bytes",
        "sanitized_stderr_lines_omitted",
        "stdout_stream_complete",
        "stderr_stream_complete",
        "stdout_stream_bytes",
        "stderr_stream_bytes",
        "stdout_stream_sha256",
        "stderr_stream_sha256",
        "stdout_limit_exceeded",
        "stderr_limit_exceeded",
        "output_limit_terminated",
        "stdout_finalized",
        "stderr_sanitized",
        "stderr_raw_removed",
        "stderr_raw_verified",
        "stderr_integrity_error",
        "stdout_sha256",
        "stderr_sha256",
        "finalization_stage",
    }
)
_ALLOWED_EXIT_CODES = frozenset((0, 1, 2, 3))


class AnalysisError(Exception):
    """An expected failure represented by a fixed, non-sensitive code."""

    def __init__(self, code: str):
        super().__init__(code)
        self.code = code


@dataclass(frozen=True)
class CapturedRun:
    run_id: str
    case_ids: tuple[str, ...]
    cohort: str
    purpose: str
    status: str
    process_exit_code: int | None
    elapsed_ms: int | None
    report: dict[str, Any] | None
    output_sha256: str | None
    failure_code: str | None
    manifest_sha256: str | None = None
    binding_status: str = "unavailable"
    binding_failure_codes: tuple[str, ...] = ()
    bound_record_ids: tuple[str, ...] = ()
    assessable_record_ids: tuple[str, ...] = ()


def _fail(code: str) -> None:
    raise AnalysisError(code)


def _is_mapping(value: Any) -> bool:
    return isinstance(value, dict)


def _keys(
    value: Any,
    expected: Iterable[str],
    code: str = "ledger_shape_invalid",
    *,
    optional: Iterable[str] = (),
) -> None:
    required_keys = set(expected)
    allowed_keys = required_keys | set(optional)
    if not _is_mapping(value) or not required_keys.issubset(value) or not set(value).issubset(allowed_keys):
        _fail(code)


def _string(value: Any, *, max_length: int = 4096, pattern: re.Pattern[str] | None = None) -> str:
    if not isinstance(value, str) or not value or len(value) > max_length:
        _fail("ledger_value_invalid")
    if pattern is not None and not pattern.fullmatch(value):
        _fail("ledger_value_invalid")
    return value


def _public_pr_key(value: Any) -> tuple[str, str, int]:
    reference = _string(value, max_length=512)
    match = PUBLIC_PR_RE.fullmatch(reference)
    if match is None or int(match.group(3)) > 2**31 - 1:
        _fail("source_reference_invalid")
    owner, repository, number = match.groups()
    return owner.casefold(), repository.casefold(), int(number)


def _hash(value: Any, *, sha256: bool = True) -> str:
    pattern = SHA256_RE if sha256 else SHA1_RE
    return _string(value, max_length=64, pattern=pattern)


def _integer(value: Any, *, minimum: int = 0, maximum: int = 2**63 - 1) -> int:
    if isinstance(value, bool) or not isinstance(value, int) or value < minimum or value > maximum:
        _fail("ledger_value_invalid")
    return value


def _timestamp(value: Any) -> dt.datetime:
    if not isinstance(value, str) or len(value) > 40:
        _fail("timestamp_invalid")
    try:
        parsed = dt.datetime.fromisoformat(value.replace("Z", "+00:00"))
    except ValueError:
        _fail("timestamp_invalid")
    if parsed.tzinfo is None or parsed.utcoffset() != dt.timedelta(0):
        _fail("timestamp_invalid")
    return parsed.astimezone(dt.timezone.utc)


def _report_timestamp(value: Any) -> dt.datetime:
    """Parse an RFC3339 report time and compare its instant, regardless of offset."""
    if not isinstance(value, str) or len(value) > 40:
        _fail("report_timestamp_invalid")
    try:
        parsed = dt.datetime.fromisoformat(value.replace("Z", "+00:00"))
    except ValueError:
        _fail("report_timestamp_invalid")
    if parsed.tzinfo is None:
        _fail("report_timestamp_invalid")
    return parsed.astimezone(dt.timezone.utc)


def _pairs_no_duplicates(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    result: dict[str, Any] = {}
    for key, value in pairs:
        if key in result:
            _fail("duplicate_json_key")
        result[key] = value
    return result


def _reject_constant(_value: str) -> None:
    _fail("nonstandard_json_number")


def _canonical_sha256(value: Any) -> str:
    encoded = json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(",", ":"), allow_nan=False).encode("utf-8")
    return hashlib.sha256(encoded).hexdigest()


def _depth(value: Any, depth: int = 0) -> None:
    if depth > MAX_JSON_DEPTH:
        _fail("json_too_deep")
    if isinstance(value, dict):
        for key, child in value.items():
            if not isinstance(key, str):
                _fail("json_invalid")
            _depth(child, depth + 1)
    elif isinstance(value, list):
        for child in value:
            _depth(child, depth + 1)


def strict_json(data: bytes, code: str = "json_invalid") -> Any:
    try:
        text = data.decode("utf-8", errors="strict")
        parsed = json.loads(
            text,
            object_pairs_hook=_pairs_no_duplicates,
            parse_constant=_reject_constant,
        )
    except AnalysisError:
        raise
    except (UnicodeDecodeError, json.JSONDecodeError, RecursionError):
        _fail(code)
    _depth(parsed)
    return parsed


def _check_path_components(path: pathlib.Path, *, allow_missing_leaf: bool = False) -> None:
    if not path.is_absolute() or ".." in path.parts:
        _fail("unsafe_path")
    current = pathlib.Path(path.anchor)
    for index, part in enumerate(path.parts[1:]):
        current = current / part
        try:
            info = current.lstat()
        except FileNotFoundError:
            if allow_missing_leaf and index == len(path.parts[1:]) - 1:
                continue
            _fail("path_unavailable")
        except OSError:
            _fail("path_unavailable")
        if stat.S_ISLNK(info.st_mode):
            _fail("unsafe_path")


def _safe_root(raw: str | os.PathLike[str]) -> pathlib.Path:
    try:
        path = pathlib.Path(raw).absolute()
    except (TypeError, OSError):
        _fail("path_unavailable")
    _check_path_components(path)
    try:
        info = path.lstat()
    except OSError:
        _fail("path_unavailable")
    if not stat.S_ISDIR(info.st_mode):
        _fail("path_unavailable")
    return path


def _safe_read(path: pathlib.Path, limit: int, *, require_private: bool = False) -> bytes:
    _check_path_components(path)
    try:
        before = path.lstat()
        if not stat.S_ISREG(before.st_mode) or before.st_size > limit:
            _fail("evidence_file_invalid")
        if before.st_nlink != 1:
            _fail("evidence_file_invalid")
        if require_private and stat.S_IMODE(before.st_mode) & 0o077:
            _fail("evidence_file_invalid")
        nofollow = getattr(os, "O_NOFOLLOW", 0)
        descriptor = os.open(path, os.O_RDONLY | nofollow)
    except AnalysisError:
        raise
    except OSError:
        _fail("evidence_file_invalid")
    try:
        opened = os.fstat(descriptor)
        if not stat.S_ISREG(opened.st_mode) or opened.st_ino != before.st_ino or opened.st_dev != before.st_dev:
            _fail("evidence_file_invalid")
        chunks: list[bytes] = []
        remaining = limit + 1
        while remaining:
            chunk = os.read(descriptor, min(65_536, remaining))
            if not chunk:
                break
            chunks.append(chunk)
            remaining -= len(chunk)
        data = b"".join(chunks)
        if len(data) > limit or len(data) != opened.st_size:
            _fail("evidence_file_invalid")
        after = os.fstat(descriptor)
        if (opened.st_size, opened.st_mtime_ns, opened.st_ino) != (
            after.st_size,
            after.st_mtime_ns,
            after.st_ino,
        ):
            _fail("evidence_file_changed")
        return data
    finally:
        os.close(descriptor)


def _relative_evidence_dir(root: pathlib.Path, relative: Any) -> pathlib.Path:
    if not isinstance(relative, str) or not relative or len(relative) > 512 or "\x00" in relative:
        _fail("unsafe_path")
    candidate = pathlib.PurePosixPath(relative)
    if (
        candidate.is_absolute()
        or str(candidate) != relative
        or not candidate.parts
        or any(part in ("", ".", "..") for part in candidate.parts)
    ):
        _fail("unsafe_path")
    if "\\" in relative or ":" in relative:
        _fail("unsafe_path")
    path = root.joinpath(*candidate.parts)
    try:
        _check_path_components(path)
        if not stat.S_ISDIR(path.lstat().st_mode):
            _fail("unsafe_path")
    except AnalysisError:
        raise
    except OSError:
        _fail("unsafe_path")
    return path


def _validate_report_schema(report_bytes: bytes, validator: Any) -> dict[str, Any]:
    report = strict_json(report_bytes, "report_json_invalid")
    try:
        if not validator.is_valid(report):
            _fail("report_schema_invalid")
    except AnalysisError:
        raise
    except Exception:
        _fail("schema_validation_unavailable")
    if not _is_mapping(report):
        _fail("report_schema_invalid")
    _validate_report_go(report_bytes)
    return report


_REPORTCHECK_BINARY: pathlib.Path | None = None
_REPORTCHECK_TEMP: tempfile.TemporaryDirectory[str] | None = None


def _remove_reportcheck_temp() -> None:
    global _REPORTCHECK_TEMP
    if _REPORTCHECK_TEMP is not None:
        _REPORTCHECK_TEMP.cleanup()
        _REPORTCHECK_TEMP = None


def _reportcheck_binary() -> pathlib.Path:
    global _REPORTCHECK_BINARY, _REPORTCHECK_TEMP
    if _REPORTCHECK_BINARY is not None:
        return _REPORTCHECK_BINARY
    go = shutil.which("go")
    if go is None:
        _fail("authoritative_validation_unavailable")
    root = pathlib.Path(__file__).resolve().parents[1]
    _REPORTCHECK_TEMP = tempfile.TemporaryDirectory(prefix="reviewproof-reportcheck-")
    temporary_root = pathlib.Path(_REPORTCHECK_TEMP.name)
    binary = temporary_root / ("reportcheck.exe" if os.name == "nt" else "reportcheck")
    environment = os.environ.copy()
    environment.update({
        "GOTOOLCHAIN": "local",
        "GOPROXY": "off",
        "GOSUMDB": "off",
        "GOCACHE": str(temporary_root / "go-cache"),
    })
    try:
        built = subprocess.run(
            [go, "build", "-trimpath", "-buildvcs=false", "-o", str(binary), "./validation/reportcheck"],
            cwd=root,
            env=environment,
            stdin=subprocess.DEVNULL,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            timeout=120,
            check=False,
        )
    except (OSError, subprocess.TimeoutExpired):
        _remove_reportcheck_temp()
        _fail("authoritative_validation_unavailable")
    if built.returncode != 0 or not binary.is_file():
        _remove_reportcheck_temp()
        _fail("authoritative_validation_unavailable")
    _REPORTCHECK_BINARY = binary
    atexit.register(_remove_reportcheck_temp)
    return binary


def _validate_report_go(report_bytes: bytes) -> None:
    binary = _reportcheck_binary()
    try:
        result = subprocess.run(
            [str(binary)],
            input=report_bytes,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            timeout=15,
            check=False,
        )
    except (OSError, subprocess.TimeoutExpired):
        _fail("authoritative_validation_unavailable")
    if result.returncode != 0:
        _fail("report_go_invalid")


def _case_shape(case: Any, labels_frozen_at: dt.datetime) -> None:
    _keys(
        case,
        (
            "case_id",
            "cohort",
            "eligible",
            "exclusion_reason",
            "scenario_id",
            "repository_id",
            "source",
            "strata",
            "ground_truth",
        ),
    )
    _string(case["case_id"], pattern=SAFE_ID_RE)
    if case["cohort"] not in COHORTS:
        _fail("ledger_value_invalid")
    if not isinstance(case["eligible"], bool):
        _fail("ledger_value_invalid")
    if case["eligible"]:
        if case["exclusion_reason"] is not None:
            _fail("ledger_contradiction")
    else:
        _string(case["exclusion_reason"], max_length=80, pattern=SAFE_ID_RE)
    if case["scenario_id"] is not None:
        _string(case["scenario_id"], pattern=SAFE_ID_RE)
    elif case["cohort"] == "controlled" and case["eligible"]:
        _fail("ledger_value_invalid")
    _string(case["repository_id"], pattern=SAFE_ID_RE)

    source = case["source"]
    _keys(
        source,
        (
            "reference",
            "original_sha",
            "head_sha",
            "root_reference_sha256",
            "old_blob",
            "head_blob",
            "anchor_evidence_sha256",
            "visibility",
            "visibility_evidence_sha256",
            "observed_at",
            "anchor",
        ),
        optional=("head_path_status", "head_path_evidence_sha256"),
    )
    _public_pr_key(source["reference"])
    if source["original_sha"] is not None:
        _hash(source["original_sha"], sha256=False)
    _hash(source["head_sha"], sha256=False)
    _hash(source["root_reference_sha256"])
    if source["old_blob"] is not None:
        _hash(source["old_blob"], sha256=False)
    if source["head_blob"] is not None:
        _hash(source["head_blob"], sha256=False)
    if source["anchor_evidence_sha256"] is not None:
        _hash(source["anchor_evidence_sha256"])
    head_path_status = source.get("head_path_status", "unavailable")
    head_path_evidence = source.get("head_path_evidence_sha256")
    if head_path_status not in ("present", "absent", "unavailable"):
        _fail("ledger_value_invalid")
    if head_path_status == "unavailable":
        if head_path_evidence is not None:
            _fail("ledger_contradiction")
    else:
        _hash(head_path_evidence)
    if source["visibility"] not in ("public", "synthetic"):
        _fail("source_visibility_invalid")
    _hash(source["visibility_evidence_sha256"])
    if _timestamp(source["observed_at"]) > labels_frozen_at:
        _fail("source_frozen_after_unblinding")
    anchor = source["anchor"]
    _keys(anchor, ("path", "side", "start_side", "subject", "start", "end", "original_commit_sha", "comment_commit_sha"))
    if anchor["path"] is not None:
        _string(anchor["path"], max_length=1024)
    elif head_path_status != "unavailable":
        _fail("ledger_contradiction")
    for key in ("side", "start_side"):
        if anchor[key] not in (None, "LEFT", "RIGHT"):
            _fail("ledger_value_invalid")
    if anchor["subject"] not in (None, "LINE", "FILE"):
        _fail("ledger_value_invalid")
    if anchor["original_commit_sha"] is not None:
        _hash(anchor["original_commit_sha"], sha256=False)
    if anchor["comment_commit_sha"] is not None:
        _hash(anchor["comment_commit_sha"], sha256=False)
    if (
        anchor["original_commit_sha"] is not None
        and source["original_sha"] is not None
        and anchor["original_commit_sha"] != source["original_sha"]
    ):
        _fail("ledger_contradiction")
    for key in ("start", "end"):
        if anchor[key] is not None:
            _integer(anchor[key], minimum=1, maximum=2**31 - 1)
    if (anchor["start"] is None) != (anchor["end"] is None):
        _fail("ledger_contradiction")
    if anchor["start"] is not None and anchor["end"] < anchor["start"]:
        _fail("ledger_contradiction")

    strata = case["strata"]
    _keys(strata, ("anchor_type", "structural_class", "change_type"))
    if strata["anchor_type"] not in ANCHOR_TYPES:
        _fail("ledger_value_invalid")
    if strata["structural_class"] not in STRUCTURAL_CLASSES:
        _fail("ledger_value_invalid")
    if strata["change_type"] not in CHANGE_TYPES:
        _fail("ledger_value_invalid")

    _ground_truth_shape(case["ground_truth"], strata, labels_frozen_at)
    ground_truth = case["ground_truth"]
    expected_class = ground_truth["expected_facts"]["classification"]
    if (
        ground_truth["state"] == "supported"
        and expected_class in ("file_renamed", "file_removed")
        and head_path_status == "present"
    ):
        _fail("ledger_contradiction")


def _ground_truth_shape(ground_truth: Any, strata: dict[str, Any], labels_frozen_at: dt.datetime) -> None:
    _keys(
        ground_truth,
        (
            "state",
            "known_fact_fields",
            "expected_facts",
            "assessments",
            "provenance",
            "disagreement",
            "adjudication",
        ),
    )
    state = ground_truth["state"]
    if state not in LABEL_STATES:
        _fail("ledger_value_invalid")
    known = ground_truth["known_fact_fields"]
    if not isinstance(known, list) or len(known) != len(set(known)):
        _fail("ground_truth_invalid")
    if any(field not in EXPECTED_FACT_FIELDS for field in known):
        _fail("ground_truth_invalid")
    facts = ground_truth["expected_facts"]
    _keys(facts, EXPECTED_FACT_FIELDS, "ground_truth_invalid")
    for field in EXPECTED_FACT_FIELDS:
        _validate_fact_value(field, facts[field])
        if field not in known and facts[field] is not None:
            _fail("ground_truth_invalid")
    if state == "supported":
        if "classification" not in known or facts["classification"] in (None, "unknown"):
            _fail("ground_truth_missing")
        if strata["structural_class"] != facts["classification"]:
            _fail("ground_truth_contradiction")
        _validate_label_consistency(facts, set(known), strata["change_type"])
        if len(known) < 1:
            _fail("ground_truth_missing")
    elif known or any(value is not None for value in facts.values()):
        _fail("ground_truth_contradiction")
    provenance_time, assessor_ids, provenance_evidence = _provenance_shape(ground_truth["provenance"])
    if provenance_time > labels_frozen_at:
        _fail("label_frozen_after_unblinding")
    assessments = ground_truth["assessments"]
    if not isinstance(assessments, list) or not 2 <= len(assessments) <= 16:
        _fail("ground_truth_invalid")
    assessment_ids: list[str] = []
    assessment_evidence: list[str] = []
    assessment_times: list[dt.datetime] = []
    assessment_labels: list[dict[str, Any]] = []
    for assessment in assessments:
        _keys(assessment, ("assessor_id", "state", "known_fact_fields", "expected_facts", "evidence_sha256", "assessed_at"), "ground_truth_invalid")
        assessor_id = _string(assessment["assessor_id"], pattern=SAFE_ID_RE)
        assessment_ids.append(assessor_id)
        assessment_evidence.append(_hash(assessment["evidence_sha256"]))
        assessment_time = _timestamp(assessment["assessed_at"])
        assessment_times.append(assessment_time)
        if assessment_time > labels_frozen_at:
            _fail("label_frozen_after_unblinding")
        assessment_state = assessment["state"]
        assessment_known = assessment["known_fact_fields"]
        assessment_facts = assessment["expected_facts"]
        if assessment_state not in LABEL_STATES or not isinstance(assessment_known, list) or len(assessment_known) != len(set(assessment_known)):
            _fail("ground_truth_invalid")
        if any(field not in EXPECTED_FACT_FIELDS for field in assessment_known):
            _fail("ground_truth_invalid")
        _keys(assessment_facts, EXPECTED_FACT_FIELDS, "ground_truth_invalid")
        for field in EXPECTED_FACT_FIELDS:
            _validate_fact_value(field, assessment_facts[field])
            if field not in assessment_known and assessment_facts[field] is not None:
                _fail("ground_truth_invalid")
        if assessment_state == "supported":
            if "classification" not in assessment_known or assessment_facts["classification"] in (None, "unknown"):
                _fail("ground_truth_missing")
            _validate_label_consistency(assessment_facts, set(assessment_known), "boundary")
        elif assessment_known or any(value is not None for value in assessment_facts.values()):
            _fail("ground_truth_contradiction")
        assessment_labels.append(_label_payload(assessment_state, assessment_known, assessment_facts))
    if len(set(assessment_ids)) != len(assessment_ids) or assessment_ids != assessor_ids:
        _fail("ground_truth_invalid")
    if len(set(assessment_evidence)) != len(assessment_evidence) or assessment_evidence != provenance_evidence:
        _fail("ground_truth_invalid")
    if provenance_time != max(assessment_times):
        _fail("ground_truth_invalid")
    disagreement = ground_truth["disagreement"]
    _keys(disagreement, ("present", "codes"))
    if not isinstance(disagreement["present"], bool) or not isinstance(disagreement["codes"], list):
        _fail("ground_truth_invalid")
    if any(not isinstance(code, str) or not SAFE_ID_RE.fullmatch(code) for code in disagreement["codes"]):
        _fail("ground_truth_invalid")
    if len(set(disagreement["codes"])) != len(disagreement["codes"]):
        _fail("ground_truth_invalid")
    if disagreement["present"] != bool(disagreement["codes"]):
        _fail("ground_truth_contradiction")
    adjudication = ground_truth["adjudication"]
    _keys(adjudication, ("status", "adjudicator_id", "timestamp", "evidence_sha256", "decision"))
    if adjudication["status"] not in ("not_required", "resolved", "unresolved"):
        _fail("ground_truth_invalid")
    final_label = _label_payload(state, known, facts)
    assessment_disagrees = any(label != assessment_labels[0] for label in assessment_labels[1:])
    if assessment_disagrees != disagreement["present"]:
        _fail("ground_truth_contradiction")
    if not disagreement["present"]:
        if adjudication != {"status": "not_required", "adjudicator_id": None, "timestamp": None, "evidence_sha256": None, "decision": None}:
            _fail("ground_truth_contradiction")
        if any(label != final_label for label in assessment_labels):
            _fail("ground_truth_contradiction")
    elif adjudication["status"] == "not_required":
        _fail("ground_truth_contradiction")
    if adjudication["status"] in ("resolved", "unresolved"):
        _string(adjudication["adjudicator_id"], pattern=SAFE_ID_RE)
        adjudicated_at = _timestamp(adjudication["timestamp"])
        if adjudicated_at > labels_frozen_at:
            _fail("label_frozen_after_unblinding")
        if adjudicated_at < max(assessment_times):
            _fail("ground_truth_invalid")
        _hash(adjudication["evidence_sha256"])
        if adjudication["status"] == "resolved":
            decision = adjudication["decision"]
            _keys(decision, ("state", "known_fact_fields", "expected_facts"), "ground_truth_invalid")
            decision_payload = _label_payload(decision["state"], decision["known_fact_fields"], decision["expected_facts"])
            if decision_payload != final_label:
                _fail("ground_truth_contradiction")
        else:
            if adjudication["decision"] is not None or state != "ambiguous" or known or any(value is not None for value in facts.values()):
                _fail("ground_truth_contradiction")
    elif any(adjudication[key] is not None for key in ("adjudicator_id", "timestamp", "evidence_sha256", "decision")):
        _fail("ground_truth_contradiction")


def _validate_label_consistency(facts: dict[str, Any], known: set[str], change_type: str) -> None:
    classification = facts["classification"]
    expected_change_type = {
        "range_overlap_observed": "overlap",
        "adjacent_insertion_observed": "adjacent_insertion",
        "change_elsewhere_in_file": "elsewhere_change",
        "file_unchanged": "no_change",
        "file_renamed": "rename",
        "file_removed": "removal",
    }.get(classification)
    if change_type != "boundary" and change_type != expected_change_type:
        _fail("ground_truth_contradiction")
    required = {
        "range_overlap_observed": {"file_changed": True, "direct_overlap": True, "adjacent_insertion": False},
        "adjacent_insertion_observed": {"file_changed": True, "direct_overlap": False, "adjacent_insertion": True},
        "change_elsewhere_in_file": {"file_changed": True, "direct_overlap": False, "adjacent_insertion": False},
        "file_unchanged": {"file_changed": False, "direct_overlap": False, "adjacent_insertion": False},
        "file_renamed": {"file_changed": True},
        "file_removed": {"file_changed": True},
    }[classification]
    for field, expected in required.items():
        if field in known and facts[field] != expected:
            _fail("ground_truth_contradiction")
    if classification == "file_unchanged":
        for field in ("nearest_changed_old_lines", "changed_old_ranges", "insertion_boundaries"):
            if field in known and facts[field] != []:
                _fail("ground_truth_contradiction")
        if "nearest_changed_old_line_distance" in known and facts["nearest_changed_old_line_distance"] is not None:
            _fail("ground_truth_contradiction")
    if classification in ("file_renamed", "file_removed"):
        for field in (
            "direct_overlap",
            "nearest_changed_old_line_distance",
            "nearest_changed_old_lines",
            "changed_old_ranges",
            "insertion_boundaries",
            "adjacent_insertion",
        ):
            if field in known and facts[field] is not None:
                _fail("ground_truth_contradiction")


def _validate_fact_value(field: str, value: Any) -> None:
    if value is None:
        return
    if field == "classification":
        if value not in STRUCTURAL_CLASSES:
            _fail("ground_truth_invalid")
    elif field in ("file_changed", "direct_overlap", "adjacent_insertion"):
        if not isinstance(value, bool):
            _fail("ground_truth_invalid")
    elif field == "nearest_changed_old_line_distance":
        _integer(value, maximum=2**31 - 1)
    elif field in ("nearest_changed_old_lines", "changed_old_ranges"):
        if not isinstance(value, list):
            _fail("ground_truth_invalid")
        for pair in value:
            if not isinstance(pair, list) or len(pair) != 2:
                _fail("ground_truth_invalid")
            _integer(pair[0], minimum=1, maximum=2**31 - 1)
            _integer(pair[1], minimum=1, maximum=2**31 - 1)
            if pair[1] < pair[0]:
                _fail("ground_truth_invalid")
    elif field == "insertion_boundaries":
        if not isinstance(value, list):
            _fail("ground_truth_invalid")
        for boundary in value:
            _integer(boundary, maximum=2**31 - 1)
    elif field == "patch_verification":
        if value not in (
            "line_reconstruction_verified",
            "identical_bytes_verified",
            "failed",
            "unavailable",
            "not_applicable",
        ):
            _fail("ground_truth_invalid")


def _label_payload(state: Any, known: Any, facts: Any) -> dict[str, Any]:
    if not isinstance(known, list) or not _is_mapping(facts):
        _fail("ground_truth_invalid")
    return {"state": state, "known_fact_fields": list(known), "expected_facts": facts}


def _provenance_shape(provenance: Any) -> tuple[dt.datetime, list[str], list[str]]:
    _keys(provenance, ("method", "assessor_ids", "evidence_sha256s", "assessed_at"))
    if provenance["method"] not in (
        "independent_blob_reconstruction",
        "independent_git_object_review",
        "independent_dual_assessment",
    ):
        _fail("ground_truth_invalid")
    assessors = provenance["assessor_ids"]
    if not isinstance(assessors, list) or len(assessors) < 2 or len(set(assessors)) != len(assessors):
        _fail("ground_truth_invalid")
    for assessor in assessors:
        _string(assessor, pattern=SAFE_ID_RE)
    evidence = provenance["evidence_sha256s"]
    if not isinstance(evidence, list) or not evidence:
        _fail("ground_truth_invalid")
    for digest in evidence:
        _hash(digest)
    if len(set(evidence)) != len(evidence):
        _fail("ground_truth_invalid")
    return _timestamp(provenance["assessed_at"]), assessors, evidence


def _validate_ledger(ledger: Any) -> tuple[dict[str, Any], dict[str, dict[str, Any]], list[dict[str, Any]]]:
    _keys(ledger, ("format", "dataset_classification", "registration", "build", "cases", "runs"))
    if ledger["format"] != FORMAT or ledger["dataset_classification"] not in ("synthetic", "live_private"):
        _fail("ledger_format_invalid")
    registration = ledger["registration"]
    _keys(registration, ("registered_at", "labels_frozen_at", "results_unblinded_at", "selection_sha256", "labels_sha256", "sampling_rule_id", "sampling_rules_sha256"))
    registered = _timestamp(registration["registered_at"])
    frozen = _timestamp(registration["labels_frozen_at"])
    unblinded = _timestamp(registration["results_unblinded_at"])
    if not (registered <= frozen <= unblinded):
        _fail("registration_order_invalid")
    _hash(registration["selection_sha256"])
    _hash(registration["labels_sha256"])
    _string(registration["sampling_rule_id"], pattern=SAFE_ID_RE)
    _hash(registration["sampling_rules_sha256"])

    build = ledger["build"]
    _keys(build, ("source_sha", "tool_version", "executable_sha256"))
    _hash(build["source_sha"], sha256=False)
    _string(build["tool_version"], max_length=80, pattern=re.compile(r"^[A-Za-z0-9.+_-]{1,80}$"))
    _hash(build["executable_sha256"])

    cases = ledger["cases"]
    runs = ledger["runs"]
    if not isinstance(cases, list) or not isinstance(runs, list) or len(cases) > MAX_CASES or len(runs) > MAX_RUNS:
        _fail("ledger_size_invalid")
    case_by_id: dict[str, dict[str, Any]] = {}
    pr_cohort: dict[tuple[str, str, int], str] = {}
    root_hashes: set[str] = set()
    for case in cases:
        _case_shape(case, frozen)
        case_id = case["case_id"]
        if case_id in case_by_id:
            _fail("duplicate_case")
        case_by_id[case_id] = case
        source = case["source"]
        if ledger["dataset_classification"] == "live_private" and case["cohort"] == "held_out" and source["visibility"] != "public":
            _fail("held_out_source_not_public")
        root_hash = source["root_reference_sha256"]
        if root_hash in root_hashes:
            _fail("duplicate_root")
        root_hashes.add(root_hash)
        pr_key = _public_pr_key(source["reference"])
        previous_cohort = pr_cohort.setdefault(pr_key, case["cohort"])
        if previous_cohort != case["cohort"]:
            _fail("cohort_contamination")

    ordered_cases = sorted(cases, key=lambda case: case["case_id"])
    selection_material = {
        "sampling_rule_id": registration["sampling_rule_id"],
        "sampling_rules_sha256": registration["sampling_rules_sha256"],
        "cases": [
            {key: case[key] for key in ("case_id", "cohort", "eligible", "exclusion_reason", "scenario_id", "repository_id", "source", "strata")}
            for case in ordered_cases
        ],
    }
    labels_material = [{"case_id": case["case_id"], "ground_truth": case["ground_truth"]} for case in ordered_cases]
    if _canonical_sha256(selection_material) != registration["selection_sha256"]:
        _fail("selection_hash_mismatch")
    if _canonical_sha256(labels_material) != registration["labels_sha256"]:
        _fail("labels_hash_mismatch")

    run_ids: set[str] = set()
    evidence_dirs: set[str] = set()
    cases_by_pr_and_cohort: dict[tuple[tuple[str, str, int], str], set[str]] = defaultdict(set)
    primary_runs_by_pr_and_cohort: dict[tuple[tuple[str, str, int], str], tuple[str, set[str]]] = {}
    for case_id, case in case_by_id.items():
        cases_by_pr_and_cohort[(_public_pr_key(case["source"]["reference"]), case["cohort"])].add(case_id)
    for run in runs:
        _run_shape(run, frozen, unblinded)
        run_id = run["run_id"]
        if run_id in run_ids:
            _fail("duplicate_run")
        run_ids.add(run_id)
        evidence_dir = run["evidence_dir"]
        if evidence_dir in evidence_dirs:
            _fail("duplicate_evidence_directory")
        evidence_dirs.add(evidence_dir)
        case_ids = run["case_ids"]
        if any(case_id not in case_by_id for case_id in case_ids):
            _fail("run_case_unknown")
        linked = [case_by_id[case_id] for case_id in case_ids]
        if not linked:
            _fail("run_case_unknown")
        if any(case["cohort"] != run["cohort"] for case in linked):
            _fail("run_cohort_mismatch")
        if any(_public_pr_key(case["source"]["reference"]) != _public_pr_key(run["arguments"][1]) for case in linked):
            _fail("run_source_mismatch")
        if any(case["source"]["head_sha"] != linked[0]["source"]["head_sha"] for case in linked):
            _fail("run_head_mismatch")
        group_key = (_public_pr_key(linked[0]["source"]["reference"]), run["cohort"])
        linked_ids = set(case_ids)
        if linked_ids != cases_by_pr_and_cohort[group_key]:
            _fail("run_case_frame_mismatch")
        if run["purpose"] == "primary":
            if group_key in primary_runs_by_pr_and_cohort:
                _fail("duplicate_primary_run")
            primary_runs_by_pr_and_cohort[group_key] = (run_id, linked_ids)
        else:
            primary = primary_runs_by_pr_and_cohort.get(group_key)
            if primary is None:
                _fail("runtime_repeat_without_primary")
            if primary[1] != linked_ids:
                _fail("runtime_repeat_mismatch")
    return build, case_by_id, runs


def _run_shape(run: Any, labels_frozen_at: dt.datetime, results_unblinded_at: dt.datetime) -> None:
    _keys(
        run,
        (
            "run_id",
            "case_ids",
            "cohort",
            "purpose",
            "evidence_format",
            "evidence_dir",
            "collector_exit_code",
            "collector_missing_reason",
            "arguments",
            "invocation_started_at",
            "invocation_finished_at",
            "elapsed_ms",
            "elapsed_missing_reason",
            "manifest_sha256",
            "stdout_sha256",
            "stderr_sha256",
            "bindings",
        ),
    )
    _string(run["run_id"], pattern=SAFE_ID_RE)
    if not isinstance(run["case_ids"], list) or not run["case_ids"] or len(set(run["case_ids"])) != len(run["case_ids"]):
        _fail("ledger_value_invalid")
    for case_id in run["case_ids"]:
        _string(case_id, pattern=SAFE_ID_RE)
    if run["cohort"] not in COHORTS or run["purpose"] not in ("primary", "runtime_repeat"):
        _fail("ledger_value_invalid")
    if run["evidence_format"] not in (LINUX_FORMAT, WINDOWS_FORMAT):
        _fail("evidence_format_invalid")
    _string(run["evidence_dir"], max_length=512)
    if run["collector_exit_code"] is None:
        if run["collector_missing_reason"] not in ("not_started", "unknown"):
            _fail("ledger_contradiction")
    else:
        _integer(run["collector_exit_code"], maximum=255)
        if run["collector_missing_reason"] is not None:
            _fail("ledger_contradiction")
    args = run["arguments"]
    if not isinstance(args, list) or len(args) != 4 or args[0] != "inspect" or args[2:] != ["--format", "json"]:
        _fail("arguments_invalid")
    argument_match = PUBLIC_PR_RE.fullmatch(args[1]) if isinstance(args[1], str) else None
    if argument_match is None or int(argument_match.group(3)) > 2**31 - 1:
        _fail("arguments_invalid")
    for value in args:
        _string(value, max_length=1024)
    start = _timestamp(run["invocation_started_at"])
    finish = _timestamp(run["invocation_finished_at"])
    if start < labels_frozen_at:
        _fail("run_before_label_freeze")
    if finish < start:
        _fail("timestamp_order_invalid")
    if finish > results_unblinded_at:
        _fail("results_unblinded_before_run")
    if run["elapsed_ms"] is None:
        if run["elapsed_missing_reason"] not in ("clock_unavailable", "interrupted_before_finish"):
            _fail("ledger_contradiction")
    else:
        _integer(run["elapsed_ms"], maximum=86_400_000)
        if run["elapsed_missing_reason"] is not None:
            _fail("ledger_contradiction")
    for key in ("manifest_sha256", "stdout_sha256", "stderr_sha256"):
        if run[key] is not None:
            _hash(run[key])
    bindings = run["bindings"]
    if not isinstance(bindings, list) or len(bindings) > 100_000:
        _fail("ledger_value_invalid")
    seen_records: set[str] = set()
    seen_roots: set[str] = set()
    for binding in bindings:
        _keys(binding, ("record_id", "root_reference_sha256", "evidence_sha256"))
        record_id = _string(binding["record_id"], max_length=512)
        root_id = _hash(binding["root_reference_sha256"])
        _hash(binding["evidence_sha256"])
        if record_id in seen_records or root_id in seen_roots:
            _fail("duplicate_report_binding")
        seen_records.add(record_id)
        seen_roots.add(root_id)


def _manifest_times(manifest: dict[str, Any], names: tuple[str, ...]) -> None:
    parsed: dict[str, dt.datetime] = {}
    for name in names:
        parsed[name] = _timestamp(manifest.get(name))
    for first, second in zip(names, names[1:]):
        if parsed[second] < parsed[first]:
            _fail("manifest_timestamp_order_invalid")


def _check_manifest_identity(manifest: dict[str, Any], run: dict[str, Any], build: dict[str, Any]) -> None:
    if manifest.get("source_sha") != build["source_sha"] or manifest.get("executable_sha256") != build["executable_sha256"]:
        _fail("build_identity_mismatch")


def _validate_attempt_process_times(manifest: dict[str, Any], run: dict[str, Any]) -> tuple[dt.datetime, dt.datetime]:
    process_started = _timestamp(manifest.get("process_started_at_utc"))
    process_finished = _timestamp(manifest.get("process_completed_at_utc"))
    invocation_started = _timestamp(run["invocation_started_at"])
    invocation_finished = _timestamp(run["invocation_finished_at"])
    if not (invocation_started <= process_started <= process_finished <= invocation_finished):
        _fail("process_timestamp_mismatch")
    return process_started, process_finished


def _verify_file(directory: pathlib.Path, name: str, max_size: int, expected_size: Any, expected_hash: Any, *, private: bool) -> bytes:
    if pathlib.PurePosixPath(name).name != name or name in ("", ".", ".."):
        _fail("manifest_file_name_invalid")
    data = _safe_read(directory / name, max_size, require_private=private)
    if expected_size != len(data) or not isinstance(expected_hash, str) or not SHA256_RE.fullmatch(expected_hash):
        _fail("evidence_file_integrity_failed")
    if hashlib.sha256(data).hexdigest() != expected_hash:
        _fail("evidence_hash_mismatch")
    return data


def _validate_linux_capture(
    manifest: dict[str, Any], directory: pathlib.Path, run: dict[str, Any], build: dict[str, Any]
) -> tuple[bool, int | None, bytes | None, str | None]:
    if set(manifest) != _LINUX_MANIFEST_FIELDS:
        return False, None, None, "manifest_shape_invalid"
    if manifest.get("format") != LINUX_FORMAT or manifest.get("v2_compatible") is not False or manifest.get("v2_semantics_reference") != 2:
        return False, None, None, "manifest_format_invalid"
    try:
        _check_manifest_identity(manifest, run, build)
        if manifest.get("arguments") != run["arguments"]:
            _fail("manifest_arguments_mismatch")
        if manifest.get("collector_exit_code") != run["collector_exit_code"]:
            _fail("collector_exit_mismatch")
        process_exit = manifest.get("process_exit_code")
        if isinstance(process_exit, bool) or not isinstance(process_exit, int) or process_exit not in _ALLOWED_EXIT_CODES:
            _fail("process_exit_unknown")
        _manifest_times(
            manifest,
            (
                "collection_started_at_utc",
                "process_started_at_utc",
                "process_completed_at_utc",
                "collection_completed_at_utc",
                "capture_finished_at_utc",
            ),
        )
        for size_field, max_field, absolute_max in (
            ("stdout_stream_bytes", "maximum_stdout_bytes", MAX_STDOUT_BYTES),
            ("stderr_stream_bytes", "maximum_stderr_bytes", MAX_STDERR_BYTES),
            ("stdout_bytes", "maximum_stdout_bytes", MAX_STDOUT_BYTES),
            ("stderr_bytes", "maximum_stderr_bytes", MAX_STDERR_BYTES),
        ):
            _integer(manifest.get(size_field), maximum=absolute_max)
            _integer(manifest.get(max_field), minimum=1, maximum=absolute_max)
            if manifest[size_field] > manifest[max_field]:
                _fail("manifest_size_invalid")
        is_complete = (
            manifest.get("collection_status") == "complete"
            and manifest.get("collector_exit_code") == 0
            and manifest.get("process_status") == "completed"
            and process_exit in _ALLOWED_EXIT_CODES
            and manifest.get("termination_reason") is None
            and manifest.get("stdout_stream_complete") is True
            and manifest.get("stderr_stream_complete") is True
            and manifest.get("stdout_limit_exceeded") is False
            and manifest.get("stderr_limit_exceeded") is False
            and manifest.get("output_limit_terminated") is False
            and manifest.get("stdout_finalized") is True
            and manifest.get("stderr_sanitized") is True
            and manifest.get("stderr_raw_removed") is True
            and manifest.get("stderr_raw_verified") is True
            and manifest.get("stderr_integrity_error") is None
            and manifest.get("finalization_stage") == "complete"
            and manifest.get("stdout_partial_file") == "stdout.partial"
            and manifest.get("stdout_file") == "stdout.bin"
            and manifest.get("stderr_raw_partial_file") == "stderr.raw.partial"
            and manifest.get("stderr_file") == "stderr.txt"
        )
        if not is_complete:
            return False, process_exit, None, "capture_incomplete"
        if run["collector_exit_code"] != 0:
            _fail("collector_exit_failed")
        if run["manifest_sha256"] is None:
            _fail("manifest_hash_missing")
        stdout = _verify_file(directory, "stdout.bin", MAX_STDOUT_BYTES, manifest["stdout_bytes"], manifest["stdout_sha256"], private=True)
        if manifest["stdout_bytes"] != manifest["stdout_stream_bytes"] or manifest["stdout_sha256"] != manifest["stdout_stream_sha256"]:
            _fail("stdout_stream_integrity_failed")
        if run["stdout_sha256"] != manifest["stdout_sha256"]:
            _fail("output_hash_mismatch")
        if not isinstance(manifest.get("stderr_stream_sha256"), str) or not SHA256_RE.fullmatch(manifest["stderr_stream_sha256"]):
            _fail("stderr_stream_integrity_failed")
        if manifest.get("stderr_raw_verified") is not True:
            _fail("stderr_stream_integrity_failed")
        _verify_file(directory, "stderr.txt", MAX_STDERR_BYTES, manifest["stderr_bytes"], manifest["stderr_sha256"], private=True)
        if run["stderr_sha256"] != manifest["stderr_sha256"]:
            _fail("output_hash_mismatch")
        for partial in ("stdout.partial", "stderr.raw.partial"):
            if os.path.lexists(directory / partial):
                _fail("capture_partial_file_present")
        directory_info = directory.lstat()
        if stat.S_IMODE(directory_info.st_mode) & 0o077:
            _fail("evidence_permissions_invalid")
        return True, process_exit, stdout, None
    except AnalysisError as error:
        return False, manifest.get("process_exit_code") if isinstance(manifest.get("process_exit_code"), int) else None, None, error.code
    except (TypeError, ValueError, KeyError, OSError, OverflowError):
        return False, None, None, "manifest_invalid"


def _validate_windows_capture(
    manifest: dict[str, Any], directory: pathlib.Path, run: dict[str, Any], build: dict[str, Any]
) -> tuple[bool, int | None, bytes | None, str | None]:
    try:
        version = manifest.get("evidence_version")
        fields = set(manifest)
        if version != 2 or fields not in (
            _WINDOWS_COMMON | _WINDOWS_V2,
            _WINDOWS_COMMON | _WINDOWS_V2_WITH_LIFECYCLE_FAILURE,
        ):
            _fail("manifest_shape_invalid")
        if manifest.get("stdout_partial_file") != "stdout.partial" or manifest.get("stdout_file") != "stdout.bin":
            _fail("manifest_file_name_invalid")
        if manifest.get("stderr_raw_partial_file") != "stderr.raw.partial" or manifest.get("stderr_file") != "stderr.txt":
            _fail("manifest_file_name_invalid")
        _check_manifest_identity(manifest, run, build)
        process_exit = manifest.get("process_exit_code")
        if "collector_lifecycle_failed" in manifest:
            if not isinstance(manifest["collector_lifecycle_failed"], bool):
                _fail("manifest_type_invalid")
            if manifest["collector_lifecycle_failed"]:
                reported_exit = process_exit if isinstance(process_exit, int) and not isinstance(process_exit, bool) else None
                return False, reported_exit, None, "collector_lifecycle_failed"
        if isinstance(process_exit, bool) or not isinstance(process_exit, int) or process_exit not in _ALLOWED_EXIT_CODES:
            _fail("process_exit_unknown")
        _manifest_times(
            manifest,
            (
                "collection_started_at_utc",
                "process_started_at_utc",
                "process_completed_at_utc",
                "collection_completed_at_utc",
            ),
        )
        for size_field, maximum_field, absolute_max in (
            ("stdout_bytes", "maximum_stdout_bytes", MAX_STDOUT_BYTES),
            ("stderr_bytes", "maximum_stderr_bytes", MAX_STDERR_BYTES),
            ("stdout_stream_bytes", "maximum_stdout_bytes", MAX_STDOUT_BYTES),
            ("stderr_stream_bytes", "maximum_stderr_bytes", MAX_STDERR_BYTES),
        ):
            _integer(manifest.get(size_field), maximum=absolute_max)
            _integer(manifest.get(maximum_field), minimum=1, maximum=absolute_max)
            if manifest[size_field] > manifest[maximum_field]:
                _fail("manifest_size_invalid")
        complete = (
            manifest.get("collection_status") == "complete"
            and manifest.get("process_status") == "completed"
            and manifest.get("stdout_stream_complete") is True
            and manifest.get("stderr_stream_complete") is True
            and manifest.get("stdout_limit_exceeded") is False
            and manifest.get("stderr_limit_exceeded") is False
            and manifest.get("output_limit_terminated") is False
            and manifest.get("stdout_finalized") is True
            and manifest.get("stderr_sanitized") is True
            and manifest.get("stderr_raw_removed") is True
            and manifest.get("finalization_stage") == "complete"
        )
        if not complete:
            return False, process_exit, None, "capture_incomplete"
        if run["collector_exit_code"] != 0:
            _fail("collector_exit_failed")
        if run["manifest_sha256"] is None:
            _fail("manifest_hash_missing")
        stdout = _verify_file(directory, "stdout.bin", MAX_STDOUT_BYTES, manifest["stdout_bytes"], manifest["stdout_sha256"], private=False)
        if manifest["stdout_bytes"] != manifest["stdout_stream_bytes"]:
            _fail("stdout_stream_integrity_failed")
        _verify_file(directory, "stderr.txt", MAX_STDERR_BYTES, manifest["stderr_bytes"], manifest["stderr_sha256"], private=False)
        if not SHA256_RE.fullmatch(str(manifest.get("stdout_sha256", ""))) or not SHA256_RE.fullmatch(str(manifest.get("stderr_sha256", ""))):
            _fail("manifest_hash_invalid")
        if run["stdout_sha256"] != manifest["stdout_sha256"] or run["stderr_sha256"] != manifest["stderr_sha256"]:
            _fail("output_hash_mismatch")
        if manifest.get("sanitized_stderr_lines_omitted", -1) < 0:
            _fail("manifest_size_invalid")
        for partial in ("stdout.partial", "stderr.raw.partial"):
            if os.path.lexists(directory / partial):
                _fail("capture_partial_file_present")
        return True, process_exit, stdout, None
    except AnalysisError as error:
        return False, manifest.get("process_exit_code") if isinstance(manifest.get("process_exit_code"), int) else None, None, error.code
    except (TypeError, ValueError, KeyError, OSError, OverflowError):
        return False, None, None, "manifest_invalid"


def _report_cross_checks(
    report: dict[str, Any], build: dict[str, Any], run: dict[str, Any], cases: dict[str, dict[str, Any]]
) -> tuple[tuple[str, ...], tuple[str, ...], tuple[str, ...]]:
    """Return bound records, independently assessable records, and fixed issue codes.

    Schema and Go decoding establish whether this is a valid product report. These
    checks separately establish whether its observations can be tied to the
    registered invocation and immutable per-root evidence.
    """
    args = run["arguments"]
    match = PUBLIC_PR_RE.fullmatch(args[1])
    if match is None:
        _fail("arguments_invalid")
    owner, repository, number = match.groups()
    expected_repository = f"{owner}/{repository}"
    issues: set[str] = set()
    if report.get("source_url") != args[1] or report.get("repository") != expected_repository or report.get("pull_request") != int(number):
        return (), (), ("unbound", "report_source_mismatch")
    if report.get("tool_version") != build["tool_version"]:
        issues.add("report_tool_version_mismatch")
    if _report_timestamp(report["capture_finished_at"]) < _report_timestamp(report["capture_started_at"]):
        issues.add("report_timestamp_order_invalid")
    records = report.get("records")
    if not isinstance(records, list):
        _fail("report_schema_invalid")
    coverage = report["coverage"]
    if coverage["selected_record_count"] != len(records) or (
        coverage["selected_record_count"] + coverage["omitted_record_count"] != coverage["observed_record_count"]
    ):
        issues.add("report_counts_contradict")
    if coverage["unresolved_filter"] or coverage["omitted_record_count"] != 0:
        issues.add("report_filter_contradiction")
    hard_context_issues = {
        "report_tool_version_mismatch",
        "report_filter_contradiction",
        "report_counts_contradict",
        "report_timestamp_order_invalid",
    }
    if issues & hard_context_issues:
        return (), (), ("contradictory", *sorted(issues))
    recheck_verified = (
        coverage["head_consistency"] == "matched_on_recheck"
        and report.get("rechecked_head_sha") == report.get("head_sha")
    )
    if not recheck_verified:
        issues.add("report_head_unverified")
    record_ids: set[str] = set()
    for record in records:
        if record["record_id"] in record_ids:
            issues.add("report_duplicate_record")
        record_ids.add(record["record_id"])
    binding_by_id: dict[str, dict[str, Any]] = {}
    for binding in run["bindings"]:
        binding_by_id[binding["record_id"]] = binding
    if record_ids != set(binding_by_id):
        issues.add("report_binding_mismatch")
    case_ids = set(run["case_ids"])
    case_by_root = {
        cases[case_id]["source"]["root_reference_sha256"]: cases[case_id]
        for case_id in case_ids
    }
    bound: set[str] = set()
    assessable: set[str] = set()
    for record in records:
        binding = binding_by_id.get(record["record_id"])
        if binding is None:
            continue
        case = case_by_root.get(binding["root_reference_sha256"])
        if case is None:
            issues.add("report_binding_mismatch")
            continue
        if record["source_url"].split("#", 1)[0] != args[1]:
            issues.add("report_record_source_mismatch")
            continue
        bound.add(record["record_id"])
        source = case["source"]
        record_class = record["evidence"]["classification"]
        ground_truth = case["ground_truth"]
        expected_class = (
            ground_truth["expected_facts"]["classification"]
            if ground_truth["state"] == "supported"
            else None
        )
        source_head_path_status = source.get("head_path_status", "unavailable")
        source_head_path_evidence = source.get("head_path_evidence_sha256")
        head_path_state_verified = (
            source_head_path_status in ("present", "absent")
            and source_head_path_evidence is not None
        )
        file_level_context = record_class in ("file_renamed", "file_removed") or expected_class in (
            "file_renamed",
            "file_removed",
        )
        removed_observation_assessable = (
            source["old_blob"] is not None
            and head_path_state_verified
            and (
                (record_class == "file_removed" and source_head_path_status == "present")
                or (
                    source_head_path_status == "absent"
                    and ground_truth["state"] == "supported"
                    and expected_class == "file_removed"
                )
            )
        )
        if report["head_sha"] != source["head_sha"]:
            issues.add("report_head_mismatch")
            continue
        record_assessable = recheck_verified
        if file_level_context and not head_path_state_verified:
            record_assessable = False
            issues.add("root_head_path_unavailable")
        anchor = record["anchor"]
        expected_anchor = source["anchor"]
        file_anchor_without_line_range = (
            case["strata"]["anchor_type"] == "file"
            and expected_anchor["subject"] == "FILE"
        )
        for key in ("path", "side", "start_side", "subject", "start", "end", "original_commit_sha", "comment_commit_sha"):
            expected_value = expected_anchor[key]
            observed_value = anchor[key]
            if file_anchor_without_line_range and key in ("side", "start_side", "start", "end") and expected_value is None:
                if observed_value is not None:
                    record_assessable = False
                    issues.add("report_anchor_mismatch")
                continue
            if expected_value is None:
                record_assessable = False
                issues.add("root_anchor_unavailable")
            elif observed_value is None:
                record_assessable = False
                issues.add("report_anchor_unavailable")
            elif observed_value != expected_value:
                record_assessable = False
                issues.add("report_anchor_mismatch")
        provenance = record["provenance"]
        if provenance["head_sha"] != source["head_sha"]:
            record_assessable = False
            issues.add("report_provenance_mismatch")
        for key in ("old_blob", "head_blob"):
            expected_value = source[key]
            observed_value = provenance[key]
            if expected_value is None:
                # Removal uses explicit path evidence plus an independently
                # assessed removal label; a null blob alone is never enough.
                if key == "head_blob" and observed_value is None and removed_observation_assessable:
                    continue
                record_assessable = False
                issues.add("root_provenance_unavailable")
            elif observed_value is None:
                record_assessable = False
                issues.add(
                    "report_provenance_mismatch"
                    if key == "head_blob" and record_class == "file_removed"
                    else "report_provenance_unavailable"
                )
            elif observed_value != expected_value:
                record_assessable = False
                issues.add("report_provenance_mismatch")
        anchor = source["anchor"]
        required_anchor_fields = {"path", "subject", "original_commit_sha", "comment_commit_sha"}
        if case["strata"]["anchor_type"] in ("line_old", "line_new"):
            required_anchor_fields.update(("side", "start_side", "start", "end"))
        if (
            source["original_sha"] is None
            or source["anchor_evidence_sha256"] is None
            or any(anchor[key] is None for key in required_anchor_fields)
            or source["old_blob"] is None
            or (source["head_blob"] is None and not removed_observation_assessable)
        ):
            record_assessable = False
            issues.add("root_immutable_evidence_unavailable")
        if record_assessable:
            assessable.add(record["record_id"])
    if record_ids != set(binding_by_id) or any(root not in case_by_root for root in (item["root_reference_sha256"] for item in run["bindings"])):
        issues.add("report_binding_mismatch")
    if any(code in issues for code in ("report_tool_version_mismatch", "report_filter_contradiction", "report_head_mismatch", "report_anchor_mismatch", "report_provenance_mismatch", "report_timestamp_order_invalid", "report_counts_contradict")):
        status = "contradictory"
    elif any(code in issues for code in ("report_source_mismatch", "report_binding_mismatch", "report_record_source_mismatch", "report_duplicate_record")):
        status = "unbound"
    elif issues:
        status = "incomplete"
    else:
        status = "bound"
    return tuple(sorted(bound)), tuple(sorted(assessable)), (status, *sorted(issues))


def _ingest_run(
    run: dict[str, Any], build: dict[str, Any], cases: dict[str, dict[str, Any]], evidence_root: pathlib.Path,
    report_validator: Any,
) -> CapturedRun:
    initial = {
        "run_id": run["run_id"],
        "case_ids": tuple(run["case_ids"]),
        "cohort": run["cohort"],
        "purpose": run["purpose"],
        "elapsed_ms": run["elapsed_ms"],
    }
    process_exit: int | None = None
    verified_manifest_sha: str | None = None
    try:
        directory = _relative_evidence_dir(evidence_root, run["evidence_dir"])
        manifest_path = directory / "manifest.json"
        if not os.path.lexists(manifest_path):
            return CapturedRun(**initial, status="missing_manifest", process_exit_code=None, report=None, output_sha256=None, failure_code="manifest_missing")
        manifest_bytes = _safe_read(manifest_path, MAX_MANIFEST_BYTES, require_private=run["evidence_format"] == LINUX_FORMAT)
        actual_manifest_sha = hashlib.sha256(manifest_bytes).hexdigest()
        if run["manifest_sha256"] != actual_manifest_sha:
            return CapturedRun(**initial, status="integrity_failure", process_exit_code=None, report=None, output_sha256=None, failure_code="manifest_hash_mismatch")
        verified_manifest_sha = actual_manifest_sha
        manifest = strict_json(manifest_bytes, "manifest_json_invalid")
        if not _is_mapping(manifest):
            _fail("manifest_json_invalid")
        if run["collector_exit_code"] is None:
            _fail("collector_exit_missing")
        if run["evidence_format"] == LINUX_FORMAT:
            complete, process_exit, stdout, failure = _validate_linux_capture(manifest, directory, run, build)
        else:
            complete, process_exit, stdout, failure = _validate_windows_capture(manifest, directory, run, build)
        if not complete or stdout is None:
            return CapturedRun(**initial, status="incomplete_capture" if failure == "capture_incomplete" else "integrity_failure", process_exit_code=process_exit, report=None, output_sha256=None, failure_code=failure or "capture_incomplete", manifest_sha256=verified_manifest_sha)
        process_started, process_finished = _validate_attempt_process_times(manifest, run)
        if process_exit not in (0, 3):
            return CapturedRun(**initial, status="captured_product_failure", process_exit_code=process_exit, report=None, output_sha256=hashlib.sha256(stdout).hexdigest(), failure_code="product_exit_not_report", manifest_sha256=verified_manifest_sha)
        report = _validate_report_schema(stdout, report_validator)
        expected_status = "complete" if process_exit == 0 else "partial"
        if report["coverage"]["report_status"] != expected_status:
            _fail("process_report_status_mismatch")
        report_started = _report_timestamp(report["capture_started_at"])
        report_finished = _report_timestamp(report["capture_finished_at"])
        if not (process_started <= report_started <= report_finished <= process_finished):
            _fail("report_timestamp_mismatch")
        bound_ids, assessable_ids, binding_result = _report_cross_checks(report, build, run, cases)
        binding_status, *binding_codes = binding_result
        return CapturedRun(
            **initial,
            status="product_report_valid",
            process_exit_code=process_exit,
            report=report,
            output_sha256=hashlib.sha256(stdout).hexdigest(),
            failure_code=None,
            manifest_sha256=verified_manifest_sha,
            binding_status=binding_status,
            binding_failure_codes=tuple(binding_codes),
            bound_record_ids=bound_ids,
            assessable_record_ids=assessable_ids,
        )
    except AnalysisError as error:
        status = "integrity_failure" if error.code.startswith(("evidence_", "manifest_", "stdout_", "stderr_", "collector_", "build_", "process_exit_", "process_timestamp_", "output_hash_", "path_", "unsafe_path", "authoritative_validation_")) else "report_invalid"
        return CapturedRun(**initial, status=status, process_exit_code=process_exit, report=None, output_sha256=None, failure_code=error.code, manifest_sha256=verified_manifest_sha)
    except (TypeError, ValueError, KeyError, OSError, OverflowError):
        return CapturedRun(**initial, status="integrity_failure", process_exit_code=process_exit, report=None, output_sha256=None, failure_code="evidence_invalid", manifest_sha256=verified_manifest_sha)


def _percentile_nearest_rank(values: list[int], percentile: float) -> int | None:
    if not values:
        return None
    if not (0 < percentile <= 1):
        _fail("metric_configuration_invalid")
    ordered = sorted(values)
    rank = max(1, math.ceil(percentile * len(ordered)))
    return ordered[rank - 1]


def _median(values: list[int]) -> int | float | None:
    if not values:
        return None
    ordered = sorted(values)
    middle = len(ordered) // 2
    if len(ordered) % 2:
        return ordered[middle]
    return (ordered[middle - 1] + ordered[middle]) / 2


def _claims(record: dict[str, Any]) -> dict[str, Any]:
    evidence = record["evidence"]
    claims: dict[str, Any] = {}
    for field in METRIC_FACT_FIELDS:
        value = evidence[field]
        if field == "classification":
            if value != "unknown":
                claims[field] = value
        elif field == "patch_verification":
            if value not in ("unavailable", "not_applicable"):
                claims[field] = value
        elif value is not None:
            claims[field] = value
    return claims


def _score_observation(case: dict[str, Any], record: dict[str, Any]) -> tuple[str, int, int]:
    claims = _claims(record)
    if not claims:
        return "abstention", 0, 0
    ground_truth = case["ground_truth"]
    if ground_truth["state"] != "supported":
        return "unverifiable", 0, 0
    expected = ground_truth["expected_facts"]
    known = set(ground_truth["known_fact_fields"])
    compared = 0
    mismatch = 0
    unknown_claims = 0
    for field, value in claims.items():
        if field not in known:
            unknown_claims += 1
        else:
            compared += 1
            if expected[field] != value:
                mismatch += 1
    if mismatch:
        return "incorrect_definitive", compared, mismatch
    if compared > 0 and unknown_claims == 0:
        return "correct_definitive", compared, 0
    return "unverifiable", compared, 0


def _cohort_metrics(
    cohort: str,
    cases: dict[str, dict[str, Any]],
    runs: list[dict[str, Any]],
    captured_runs: dict[str, CapturedRun],
) -> dict[str, Any]:
    runs_by_id = {run["run_id"]: run for run in runs}
    members = {case_id: case for case_id, case in cases.items() if case["cohort"] == cohort}
    eligible = {case_id: case for case_id, case in members.items() if case["eligible"]}
    primary_run_for_case: dict[str, CapturedRun] = {}
    for run in runs:
        if run["cohort"] == cohort and run["purpose"] == "primary":
            for case_id in run["case_ids"]:
                if case_id in eligible:
                    primary_run_for_case[case_id] = captured_runs[run["run_id"]]

    candidate_record_by_case: dict[str, dict[str, Any]] = {}
    for captured in captured_runs.values():
        if captured.cohort != cohort or captured.purpose != "primary" or captured.status != "product_report_valid":
            continue
        for (case_id, _record_id), record in _case_bindings(captured, runs_by_id[captured.run_id], cases).items():
            if case_id in eligible:
                candidate_record_by_case[case_id] = record

    state_counts = Counter(case["ground_truth"]["state"] for case in eligible.values())
    observations = Counter()
    class_observed = Counter()
    class_denominators = Counter()
    strata = {"repositories": Counter(), "anchor_types": Counter(), "structural_classes": Counter(), "change_types": Counter()}
    unresolved_disagreements = 0
    successful_assessments: set[str] = set()
    successfully_assessed_supported_roots: set[str] = set()
    independently_scored_case_ids: set[str] = set()
    bound_observations: set[str] = set()
    unassessed_valid_observations = 0
    unbound_observations = 0

    for case_id, case in eligible.items():
        gt = case["ground_truth"]
        if gt["state"] == "supported":
            class_denominators[gt["expected_facts"]["classification"]] += 1
        if gt["disagreement"]["present"] and gt["adjudication"]["status"] != "resolved":
            unresolved_disagreements += 1
        strata["repositories"][_public_pr_key(case["source"]["reference"])[:2]] += 1
        strata["anchor_types"][case["strata"]["anchor_type"]] += 1
        strata["structural_classes"][case["strata"]["structural_class"]] += 1
        strata["change_types"][case["strata"]["change_type"]] += 1

        captured = primary_run_for_case.get(case_id)
        if captured is None or captured.status != "product_report_valid" or captured.report is None:
            observations["no_valid_observation"] += 1
            continue
        record = candidate_record_by_case.get(case_id)
        if record is None:
            observations["unreported_case"] += 1
            continue
        record_id = record["__record_id"]
        if record_id not in captured.bound_record_ids:
            unbound_observations += 1
            continue
        bound_observations.add(case_id)
        assessable = record_id in captured.assessable_record_ids
        claims = _claims(record)
        if assessable:
            successful_assessments.add(case_id)
            if gt["state"] == "supported":
                successfully_assessed_supported_roots.add(case["source"]["root_reference_sha256"])
        elif claims:
            unassessed_valid_observations += 1

        outcome = _score_observation(case, record)[0] if assessable or not claims else "unverifiable"
        if outcome == "correct_definitive":
            observations["correct_definitive"] += 1
            independently_scored_case_ids.add(case_id)
        elif outcome == "incorrect_definitive":
            observations["incorrect_definitive"] += 1
            independently_scored_case_ids.add(case_id)
        elif outcome == "unverifiable":
            observations["unverifiable_definitive"] += 1
            if gt["state"] == "supported":
                observations["supported_unverifiable_definitive"] += 1
        elif gt["state"] == "supported":
            observations["incorrect_abstention"] += 1
            independently_scored_case_ids.add(case_id)
        elif gt["state"] in ("unsupported", "ambiguous"):
            observations["correct_abstention"] += 1
            independently_scored_case_ids.add(case_id)
        else:
            observations["unlabeled_abstention"] += 1

        classification = record["evidence"]["classification"]
        if assessable and gt["state"] == "supported" and classification != "unknown":
            class_observed[gt["expected_facts"]["classification"]] += int(
                classification == gt["expected_facts"]["classification"]
            )

    supported_denominator = state_counts["supported"]
    definitive = observations["correct_definitive"] + observations["incorrect_definitive"] + observations["unverifiable_definitive"]
    covered_supported = 0
    for case_id, case in eligible.items():
        if case["ground_truth"]["state"] != "supported":
            continue
        record = candidate_record_by_case.get(case_id)
        captured = primary_run_for_case.get(case_id)
        if (
            record is not None
            and captured is not None
            and record["__record_id"] in captured.bound_record_ids
            and record["__record_id"] in captured.assessable_record_ids
            and _claims(record)
        ):
            covered_supported += 1
    coverage = covered_supported / supported_denominator if supported_denominator else None

    class_agreement: dict[str, Any] = {}
    for structural_class in STRUCTURAL_CLASSES[:-1]:
        denominator = class_denominators[structural_class]
        numerator = class_observed[structural_class]
        class_agreement[structural_class] = {
            "agreements": numerator,
            "supported_roots": denominator,
            "rate": numerator / denominator if denominator else None,
        }

    cohort_runs = [run for run in runs if run["cohort"] == cohort]
    attempt_counts = Counter(captured_runs[run["run_id"]].status for run in cohort_runs)
    process_exit_counts = Counter(
        str(captured_runs[run["run_id"]].process_exit_code)
        if captured_runs[run["run_id"]].process_exit_code is not None
        else "unknown"
        for run in cohort_runs
    )
    collector_exit_counts = Counter(
        str(run["collector_exit_code"]) if run["collector_exit_code"] is not None else "unknown"
        for run in cohort_runs
    )
    failure_codes = Counter(
        captured_runs[run["run_id"]].failure_code
        for run in cohort_runs
        if captured_runs[run["run_id"]].failure_code is not None
    )
    measured = [run["elapsed_ms"] for run in cohort_runs if run["elapsed_ms"] is not None]
    success = [
        run["elapsed_ms"] for run in cohort_runs
        if run["elapsed_ms"] is not None
        and captured_runs[run["run_id"]].status == "product_report_valid"
        and captured_runs[run["run_id"]].binding_status == "bound"
    ]
    invalid_report_count = sum(captured_runs[run["run_id"]].status == "report_invalid" for run in cohort_runs)
    integrity_failure_count = sum(
        captured_runs[run["run_id"]].status in ("integrity_failure", "incomplete_capture", "missing_manifest")
        for run in cohort_runs
    )
    valid_unbound_report_count = sum(
        captured_runs[run["run_id"]].status == "product_report_valid"
        and captured_runs[run["run_id"]].binding_status in ("unbound", "contradictory")
        for run in cohort_runs
    )
    valid_unassessable_report_count = sum(
        captured_runs[run["run_id"]].status == "product_report_valid"
        and captured_runs[run["run_id"]].binding_status == "incomplete"
        for run in cohort_runs
    )
    contradiction_count = sum(
        captured_runs[run["run_id"]].binding_status == "contradictory" for run in cohort_runs
    )
    binding_issue_counts = Counter(
        code
        for run in cohort_runs
        for code in captured_runs[run["run_id"]].binding_failure_codes
    )

    repeat_counts = Counter()
    repeat_false_definitive = 0
    repeat_unassessed_definitive = 0
    repeat_unverifiable_definitive = 0
    for run in cohort_runs:
        if run["purpose"] != "runtime_repeat":
            continue
        captured = captured_runs[run["run_id"]]
        if captured.status != "product_report_valid":
            continue
        for (case_id, record_id), record in _case_bindings(captured, run, cases).items():
            if case_id not in eligible or record_id not in captured.bound_record_ids:
                continue
            case = eligible[case_id]
            claims = _claims(record)
            if not claims:
                state = case["ground_truth"]["state"]
                repeat_counts["incorrect_abstentions" if state == "supported" else "correct_abstentions" if state in ("unsupported", "ambiguous") else "unlabeled_abstentions"] += 1
                continue
            if record_id not in captured.assessable_record_ids:
                repeat_unassessed_definitive += 1
                repeat_unverifiable_definitive += 1
                repeat_counts["unassessed_definitive"] += 1
                continue
            outcome = _score_observation(case, record)[0]
            if outcome == "incorrect_definitive":
                repeat_false_definitive += 1
                repeat_counts["incorrect_definitive"] += 1
            elif outcome == "correct_definitive":
                repeat_counts["correct_definitive"] += 1
            elif outcome == "unverifiable":
                repeat_unverifiable_definitive += 1
                repeat_counts["unverifiable_definitive"] += 1

    scenario_cases: dict[str, set[str]] = defaultdict(set)
    attempted_scenarios: set[str] = set()
    for case_id, case in eligible.items():
        scenario_id = case["scenario_id"]
        if scenario_id is None:
            continue
        scenario_cases[scenario_id].add(case_id)
        if case_id in primary_run_for_case:
            attempted_scenarios.add(scenario_id)
    scenario_count = len(scenario_cases)
    successfully_assessed_scenarios = sum(
        scenario_case_ids.issubset(independently_scored_case_ids)
        for scenario_case_ids in scenario_cases.values()
    )
    distinct_pr_count = len({
        _public_pr_key(case["source"]["reference"])
        for case in eligible.values()
        if case["source"]["visibility"] == "public"
    })
    return {
        "eligible_case_count": len(eligible),
        "excluded_case_count": len(members) - len(eligible),
        "distinct_scenario_count": scenario_count,
        "registered_scenario_count": scenario_count,
        "attempted_scenario_count": len(attempted_scenarios),
        "successfully_assessed_scenario_count": successfully_assessed_scenarios,
        "distinct_public_pr_count": distinct_pr_count,
        "distinct_repository_count": len(strata["repositories"]),
        "distinct_root_count": len({case["source"]["root_reference_sha256"] for case in eligible.values()}),
        "boundary_case_count": strata["change_types"]["boundary"],
        "supported_denominator": supported_denominator,
        "unsupported_case_count": state_counts["unsupported"],
        "ambiguous_case_count": state_counts["ambiguous"],
        "unlabeled_case_count": state_counts["unlabeled"],
        "not_attempted_case_count": len(eligible) - len(set(primary_run_for_case)),
        "attempted_case_count": len(primary_run_for_case),
        "successfully_assessed_case_count": len(successful_assessments),
        "successfully_assessed_supported_root_count": len(successfully_assessed_supported_roots),
        "valid_bound_observation_case_count": len(bound_observations),
        "insufficient_assessment_case_count": len(eligible) - len(successful_assessments),
        "unassessed_valid_observation_count": unassessed_valid_observations,
        "unbound_observation_case_count": unbound_observations,
        "unassessed_definitive_count": unassessed_valid_observations,
        "definitive_observations": definitive,
        "correct_definitive_observations": observations["correct_definitive"],
        "incorrect_definitive_observations": observations["incorrect_definitive"],
        "false_definitive_count": observations["incorrect_definitive"],
        "unverifiable_definitive_observations": observations["unverifiable_definitive"],
        "supported_unverifiable_definitive_observations": observations["supported_unverifiable_definitive"],
        "definitive_coverage": coverage,
        "abstentions": observations["correct_abstention"] + observations["incorrect_abstention"] + observations["unlabeled_abstention"],
        "correct_abstentions": observations["correct_abstention"],
        "incorrect_abstentions": observations["incorrect_abstention"],
        "unlabeled_abstentions": observations["unlabeled_abstention"],
        "unreported_cases": observations["unreported_case"],
        "cases_without_valid_observation": observations["no_valid_observation"],
        "per_class_agreement": class_agreement,
        "strata": {
            "repositories": {"distinct_count": len(strata["repositories"]), "eligible_case_count": sum(strata["repositories"].values())},
            "anchor_types": dict(sorted(strata["anchor_types"].items())),
            "structural_classes": dict(sorted(strata["structural_classes"].items())),
            "change_types": dict(sorted(strata["change_types"].items())),
        },
        "unresolved_label_disagreements": unresolved_disagreements,
        "attempt_outcomes": {key: attempt_counts[key] for key in sorted(attempt_counts)},
        "attempt_failure_codes": {key: failure_codes[key] for key in sorted(failure_codes)},
        "invalid_report_attempt_count": invalid_report_count,
        "integrity_failure_attempt_count": integrity_failure_count,
        "valid_unbound_report_attempt_count": valid_unbound_report_count,
        "valid_unassessable_report_attempt_count": valid_unassessable_report_count,
        "known_binding_contradiction_count": contradiction_count,
        "binding_issue_counts": dict(sorted(binding_issue_counts.items())),
        "runtime_repeat_findings": {
            "valid_definitive_observations": repeat_counts["correct_definitive"] + repeat_counts["incorrect_definitive"],
            "correct_definitive_observations": repeat_counts["correct_definitive"],
            "false_definitive_count": repeat_false_definitive,
            "unverifiable_definitive_count": repeat_unverifiable_definitive,
            "unassessed_definitive_count": repeat_unassessed_definitive,
            "correct_abstentions": repeat_counts["correct_abstentions"],
            "incorrect_abstentions": repeat_counts["incorrect_abstentions"],
            "unlabeled_abstentions": repeat_counts["unlabeled_abstentions"],
            "outcomes": {key: repeat_counts[key] for key in sorted(repeat_counts)},
        },
        "collector_exit_codes": {key: collector_exit_counts[key] for key in sorted(collector_exit_counts)},
        "product_process_exit_codes": {key: process_exit_counts[key] for key in sorted(process_exit_counts)},
        "runtime_ms": {
            "failure_inclusive": {
                "sample_count": len(measured),
                "missing_count": len(cohort_runs) - len(measured),
                "median": _median(measured),
                "p95_nearest_rank": _percentile_nearest_rank(measured, 0.95),
                "samples_sorted": sorted(measured),
            },
            "success_only": {
                "sample_count": len(success),
                "missing_count": sum(
                    1 for run in cohort_runs
                    if captured_runs[run["run_id"]].status == "product_report_valid"
                    and captured_runs[run["run_id"]].binding_status == "bound"
                    and run["elapsed_ms"] is None
                ),
                "median": _median(success),
                "p95_nearest_rank": _percentile_nearest_rank(success, 0.95),
                "samples_sorted": sorted(success),
            },
        },
    }


def _case_bindings(captured: CapturedRun, run: dict[str, Any], cases: dict[str, dict[str, Any]]) -> dict[tuple[str, str], dict[str, Any]]:
    if captured.report is None:
        return {}
    record_by_id = {record["record_id"]: record for record in captured.report["records"]}
    case_by_root = {cases[case_id]["source"]["root_reference_sha256"]: cases[case_id] for case_id in run["case_ids"]}
    result: dict[tuple[str, str], dict[str, Any]] = {}
    for binding in run["bindings"]:
        case = case_by_root.get(binding["root_reference_sha256"])
        source_record = record_by_id.get(binding["record_id"])
        if case is None or source_record is None:
            continue
        record = dict(source_record)
        record["__record_id"] = binding["record_id"]
        result[(case["case_id"], binding["record_id"])] = record
    return result


def _gate_status(
    cases: dict[str, dict[str, Any]], cohort_summaries: dict[str, dict[str, Any]], runs: list[dict[str, Any]],
    dataset_classification: str,
) -> dict[str, Any]:
    control = cohort_summaries["controlled"]
    heldout = cohort_summaries["held_out"]
    heldout_prs = {
        _public_pr_key(case["source"]["reference"])
        for case in cases.values()
        if case["cohort"] == "held_out" and case["eligible"] and case["source"]["visibility"] == "public"
    }
    heldout_classes = {
        case["ground_truth"]["expected_facts"]["classification"]
        for case in cases.values()
        if case["cohort"] == "held_out" and case["eligible"] and case["ground_truth"]["state"] == "supported"
    }
    heldout_repositories = {
        _public_pr_key(case["source"]["reference"])[:2]
        for case in cases.values()
        if case["cohort"] == "held_out" and case["eligible"] and case["source"]["visibility"] == "public"
    }
    heldout_runs = [run for run in runs if run["cohort"] == "held_out" and run["purpose"] == "primary"]
    heldout_runtime = heldout["runtime_ms"]["failure_inclusive"]
    candidate_sources_public = all(
        case["source"]["visibility"] == "public"
        for case in cases.values()
        if case["cohort"] in ("controlled", "held_out") and case["eligible"]
    )
    checks = {
        "live_private_independent_evidence_required": dataset_classification == "live_private",
        "candidate_cohort_sources_are_public": candidate_sources_public,
        "controlled_scenarios_at_least_30": control["successfully_assessed_scenario_count"] >= 30,
        "held_out_public_prs_at_least_20": len(heldout_prs) >= 20,
        "held_out_supported_roots_at_least_50": heldout["supported_denominator"] >= 50,
        "held_out_independently_assessed_roots_at_least_50": heldout["successfully_assessed_supported_root_count"] >= 50,
        "held_out_spans_five_repositories": len(heldout_repositories) >= 5,
        "held_out_spans_all_anchor_types": all(anchor in heldout["strata"]["anchor_types"] for anchor in ANCHOR_TYPES),
        "held_out_spans_all_supported_classes": all(name in heldout_classes for name in STRUCTURAL_CLASSES[:-1]),
        "controlled_includes_unsupported_and_ambiguous_cases": control["unsupported_case_count"] > 0 and control["ambiguous_case_count"] > 0,
        "controlled_includes_boundary_cases": control["strata"]["change_types"].get("boundary", 0) > 0,
        "held_out_spans_at_least_four_change_types": len(heldout["strata"]["change_types"]) >= 4,
        "controlled_has_useful_definitives": control["supported_denominator"] > 0 and control["correct_definitive_observations"] > 0,
        "held_out_has_useful_definitives": heldout["supported_denominator"] > 0 and heldout["correct_definitive_observations"] > 0,
        "no_controlled_false_definitives": control["false_definitive_count"] == 0,
        "no_held_out_false_definitives": heldout["false_definitive_count"] == 0,
        "no_runtime_repeat_false_definitives": control["runtime_repeat_findings"]["false_definitive_count"] == 0 and heldout["runtime_repeat_findings"]["false_definitive_count"] == 0,
        "no_unverifiable_supported_definitives": control["supported_unverifiable_definitive_observations"] == 0 and heldout["supported_unverifiable_definitive_observations"] == 0,
        "no_unverifiable_unsupported_or_ambiguous_definitives": control["unverifiable_definitive_observations"] == 0 and heldout["unverifiable_definitive_observations"] == 0 and control["runtime_repeat_findings"]["unverifiable_definitive_count"] == 0 and heldout["runtime_repeat_findings"]["unverifiable_definitive_count"] == 0,
        "no_unassessed_definitive_claims": control["unassessed_definitive_count"] == 0 and heldout["unassessed_definitive_count"] == 0 and control["runtime_repeat_findings"]["unassessed_definitive_count"] == 0 and heldout["runtime_repeat_findings"]["unassessed_definitive_count"] == 0,
        "no_invalid_reports": control["invalid_report_attempt_count"] == 0 and heldout["invalid_report_attempt_count"] == 0,
        "no_capture_integrity_failures": control["integrity_failure_attempt_count"] == 0 and heldout["integrity_failure_attempt_count"] == 0,
        "no_unbound_or_contradictory_reports": control["valid_unbound_report_attempt_count"] == 0 and heldout["valid_unbound_report_attempt_count"] == 0,
        "no_known_evidence_contradictions": control["known_binding_contradiction_count"] == 0 and heldout["known_binding_contradiction_count"] == 0,
        "no_unlabeled_eligible_cases": control["unlabeled_case_count"] == 0 and heldout["unlabeled_case_count"] == 0,
        "no_unresolved_label_disagreements": control["unresolved_label_disagreements"] == 0 and heldout["unresolved_label_disagreements"] == 0,
        "all_eligible_cases_attempted": control["not_attempted_case_count"] == 0 and heldout["not_attempted_case_count"] == 0,
        "at_least_20_measured_held_out_attempts": len(heldout_runs) >= 20 and heldout_runtime["missing_count"] == 0 and heldout_runtime["sample_count"] >= 20,
        "held_out_failure_inclusive_p95_at_most_15000_ms": heldout_runtime["p95_nearest_rank"] is not None and heldout_runtime["p95_nearest_rank"] <= 15_000,
    }
    # Runtime repeats are evaluated independently and remain outside unique-root
    # accuracy counts. Failed runs remain in the failure-inclusive p95.
    return {"status": "candidate_ready" if all(checks.values()) else "not_met", "checks": checks}


def analyze(
    ledger_bytes: bytes,
    evidence_root_raw: str | os.PathLike[str],
    schema_bytes: bytes,
) -> dict[str, Any]:
    """Validate the ledger and captures, returning a privacy-safe summary."""
    if len(ledger_bytes) > MAX_LEDGER_BYTES:
        _fail("ledger_too_large")
    ledger = strict_json(ledger_bytes, "ledger_json_invalid")
    schema = strict_json(schema_bytes, "schema_json_invalid")
    if not _is_mapping(schema):
        _fail("schema_invalid")
    try:
        from jsonschema import Draft202012Validator, FormatChecker
    except ImportError:
        _fail("schema_validation_unavailable")
    try:
        Draft202012Validator.check_schema(schema)
        report_validator = Draft202012Validator(schema, format_checker=FormatChecker())
    except Exception:
        _fail("schema_invalid")
    try:
        build, cases, runs = _validate_ledger(ledger)
    except AnalysisError:
        raise
    except (TypeError, ValueError, KeyError, OSError, OverflowError):
        _fail("ledger_invalid")
    evidence_root = _safe_root(evidence_root_raw)
    captured_runs: dict[str, CapturedRun] = {}
    for run in runs:
        captured_runs[run["run_id"]] = _ingest_run(run, build, cases, evidence_root, report_validator)
    cohorts = {cohort: _cohort_metrics(cohort, cases, runs, captured_runs) for cohort in ("controlled", "held_out")}
    recorded_manifest_hashes = sorted(run["manifest_sha256"] for run in runs if run["manifest_sha256"] is not None)
    verified_manifest_hashes = sorted({captured.manifest_sha256 for captured in captured_runs.values() if captured.manifest_sha256 is not None})
    verified_output_hashes = [captured.output_sha256 for captured in captured_runs.values() if captured.output_sha256 is not None]
    verified_output_hash_set = sorted(set(verified_output_hashes))
    manifest_hash_set = hashlib.sha256("\n".join(verified_manifest_hashes).encode("ascii")).hexdigest()
    output_hash_set = hashlib.sha256("\n".join(verified_output_hash_set).encode("ascii")).hexdigest()
    schema_hash = hashlib.sha256(schema_bytes).hexdigest()
    summary = {
        "format": SUMMARY_FORMAT,
        "dataset_classification": ledger["dataset_classification"],
        "synthetic_data_is_product_performance": False,
        "provenance": {
            "protocol_version": FORMAT,
            "sampling_rule_id_sha256": hashlib.sha256(ledger["registration"]["sampling_rule_id"].encode("utf-8")).hexdigest(),
            "sampling_rules_sha256": ledger["registration"]["sampling_rules_sha256"],
            "ledger_sha256": hashlib.sha256(ledger_bytes).hexdigest(),
            "schema_sha256": schema_hash,
            "source_sha": build["source_sha"],
            "tool_version": build["tool_version"],
            "executable_sha256": build["executable_sha256"],
            "evidence_format_counts": dict(sorted(Counter(run["evidence_format"] for run in runs).items())),
            "ledger_recorded_manifest_count": len(recorded_manifest_hashes),
            "ledger_recorded_manifest_hash_set_sha256": hashlib.sha256("\n".join(sorted(set(recorded_manifest_hashes))).encode("ascii")).hexdigest(),
            "verified_evidence_manifest_count": len(verified_manifest_hashes),
            "evidence_manifest_hash_set_sha256": manifest_hash_set,
            "verified_stdout_count": len(verified_output_hashes),
            "valid_report_count": sum(captured.status == "product_report_valid" for captured in captured_runs.values()),
            "bound_report_count": sum(
                captured.status == "product_report_valid" and captured.binding_status == "bound"
                for captured in captured_runs.values()
            ),
            "unassessable_report_count": sum(
                captured.status == "product_report_valid" and captured.binding_status == "incomplete"
                for captured in captured_runs.values()
            ),
            "unbound_or_contradictory_report_count": sum(
                captured.status == "product_report_valid" and captured.binding_status in ("unbound", "contradictory")
                for captured in captured_runs.values()
            ),
            "validated_output_hash_set_sha256": output_hash_set,
        },
        "cohorts": cohorts,
        "numeric_benchmark_gate": _gate_status(cases, cohorts, runs, ledger["dataset_classification"]),
    }
    return summary


def summary_json(summary: dict[str, Any]) -> bytes:
    return (json.dumps(summary, ensure_ascii=False, sort_keys=True, indent=2, allow_nan=False) + "\n").encode("utf-8")


def summary_markdown(summary: dict[str, Any]) -> bytes:
    lines = [
        "# ReviewProof benchmark analysis",
        "",
        f"Dataset classification: **{summary['dataset_classification']}**.",
        "",
        "Synthetic observations are infrastructure checks and are not product performance evidence.",
        "",
        f"Numeric benchmark gate: **{summary['numeric_benchmark_gate']['status']}**.",
        "",
        "| Cohort | Eligible | Registered / attempted / assessed scenarios | Public PRs | Supported roots | Correct definitive | False definitive | Definitive coverage | Failed or missing observations |",
        "| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |",
    ]
    for cohort in ("controlled", "held_out"):
        item = summary["cohorts"][cohort]
        coverage = "not measured" if item["definitive_coverage"] is None else f"{item['definitive_coverage']:.4f}"
        no_observation = item["cases_without_valid_observation"] + item["unreported_cases"]
        lines.append(
            f"| {cohort} | {item['eligible_case_count']} | "
            f"{item['registered_scenario_count']} / {item['attempted_scenario_count']} / {item['successfully_assessed_scenario_count']} | "
            f"{item['distinct_public_pr_count']} | {item['supported_denominator']} | "
            f"{item['correct_definitive_observations']} | {item['false_definitive_count']} | {coverage} | {no_observation} |"
        )
    lines.extend(("", "## Numeric gate checks", "", "| Check | Result |", "| --- | --- |"))
    for name, result in summary["numeric_benchmark_gate"]["checks"].items():
        lines.append(f"| {name} | {'met' if result else 'not met'} |")
    lines.extend(("", "## Provenance", "", f"- Source SHA: `{summary['provenance']['source_sha']}`"))
    lines.append(f"- Executable SHA-256: `{summary['provenance']['executable_sha256']}`")
    lines.append(f"- Schema SHA-256: `{summary['provenance']['schema_sha256']}`")
    lines.append(f"- Evidence formats: `{json.dumps(summary['provenance']['evidence_format_counts'], sort_keys=True)}`")
    return ("\n".join(lines) + "\n").encode("utf-8")


def atomic_write(path: str | os.PathLike[str], data: bytes) -> None:
    target = pathlib.Path(path).absolute()
    if target.name in ("", ".", ".."):
        _fail("output_path_invalid")
    _check_path_components(target.parent)
    _check_path_components(target, allow_missing_leaf=True)
    try:
        if os.path.lexists(target) and not stat.S_ISREG(target.lstat().st_mode):
            _fail("output_path_invalid")
        flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL
        temporary = target.parent / f".{target.name}.{os.getpid()}.{os.urandom(8).hex()}.tmp"
        descriptor = os.open(temporary, flags, 0o600)
        try:
            with os.fdopen(descriptor, "wb", closefd=False) as output:
                output.write(data)
                output.flush()
                os.fsync(descriptor)
        finally:
            os.close(descriptor)
        os.replace(temporary, target)
    except AnalysisError:
        raise
    except OSError:
        _fail("output_write_failed")
