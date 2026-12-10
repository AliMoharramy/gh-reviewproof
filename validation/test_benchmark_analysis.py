"""Synthetic, offline regression tests for benchmark evidence analysis."""

from __future__ import annotations

import copy
import hashlib
import json
import os
import pathlib
import subprocess
import sys
import tempfile
import unittest

try:
    from .benchmark_analysis import AnalysisError, _gate_status, analyze, summary_json, summary_markdown
except ImportError:
    from benchmark_analysis import AnalysisError, _gate_status, analyze, summary_json, summary_markdown


ROOT = pathlib.Path(__file__).resolve().parents[1]
SCHEMA_BYTES = (ROOT / "schemas" / "report-v0.1.0.json").read_bytes()
SOURCE_SHA = "a" * 40
EXECUTABLE_SHA = "e" * 64
TIMESTAMP = "2026-11-26T00:00:00Z"
REPORT_START = "2026-11-26T00:00:01Z"
REPORT_FINISH = "2026-11-26T00:00:02Z"
LABEL_TIMESTAMP = "2026-11-25T10:00:00Z"
ORIGINAL_SHA = "b" * 40
HEAD_SHA = "c" * 40
COMMENT_SHA = "d" * 40
OLD_BLOB = "1" * 40
HEAD_BLOB = "2" * 40


def sha256(value: bytes | str) -> str:
    if isinstance(value, str):
        value = value.encode("utf-8")
    return hashlib.sha256(value).hexdigest()


def expected_observation(classification: str) -> dict[str, object]:
    facts: dict[str, object] = {
        "classification": classification,
        "file_changed": False,
        "direct_overlap": False,
        "nearest_changed_old_line_distance": None,
        "nearest_changed_old_lines": [],
        "changed_old_ranges": [],
        "insertion_boundaries": [],
        "adjacent_insertion": False,
        "patch_verification": "identical_bytes_verified",
    }
    if classification == "range_overlap_observed":
        facts.update(
            {
                "file_changed": True,
                "direct_overlap": True,
                "nearest_changed_old_line_distance": 0,
                "nearest_changed_old_lines": [[4, 4]],
                "changed_old_ranges": [[4, 4]],
                "patch_verification": "line_reconstruction_verified",
            }
        )
    elif classification == "adjacent_insertion_observed":
        facts.update(
            {
                "file_changed": True,
                "direct_overlap": False,
                "nearest_changed_old_line_distance": 1,
                "nearest_changed_old_lines": [[5, 5]],
                "changed_old_ranges": [[5, 5]],
                "insertion_boundaries": [4],
                "adjacent_insertion": True,
                "patch_verification": "line_reconstruction_verified",
            }
        )
    elif classification == "change_elsewhere_in_file":
        facts.update(
            {
                "file_changed": True,
                "direct_overlap": False,
                "nearest_changed_old_line_distance": 6,
                "nearest_changed_old_lines": [[10, 10]],
                "changed_old_ranges": [[10, 10]],
                "patch_verification": "line_reconstruction_verified",
            }
        )
    elif classification == "file_renamed":
        facts.update(
            {
                "file_changed": True,
                "direct_overlap": None,
                "nearest_changed_old_line_distance": None,
                "nearest_changed_old_lines": None,
                "changed_old_ranges": None,
                "insertion_boundaries": None,
                "adjacent_insertion": None,
                "patch_verification": "not_applicable",
            }
        )
    elif classification == "file_removed":
        facts.update(
            {
                "file_changed": True,
                "direct_overlap": None,
                "nearest_changed_old_line_distance": None,
                "nearest_changed_old_lines": None,
                "changed_old_ranges": None,
                "insertion_boundaries": None,
                "adjacent_insertion": None,
                "patch_verification": "not_applicable",
            }
        )
    known = [key for key, value in facts.items() if value is not None]
    return {"facts": facts, "known": known}


def make_case(
    case_id: str,
    *,
    cohort: str = "controlled",
    state: str = "supported",
    classification: str = "file_unchanged",
    pr_number: int = 15100,
    repository_id: str = "repo-synthetic-a",
    anchor_type: str = "line_new",
    eligible: bool = True,
    scenario_id: str | None = None,
) -> dict[str, object]:
    url = f"https://github.com/synthetic/repository/pull/{pr_number}"
    expected = expected_observation(classification)
    if state != "supported":
        facts = {key: None for key in expected["facts"]}
        known: list[str] = []
        structural_class = "unknown"
    else:
        facts = expected["facts"]
        known = expected["known"]
        structural_class = classification
    change_type = {
        "range_overlap_observed": "overlap",
        "adjacent_insertion_observed": "adjacent_insertion",
        "change_elsewhere_in_file": "elsewhere_change",
        "file_unchanged": "no_change",
        "file_renamed": "rename",
        "file_removed": "removal",
    }.get(classification, "overlap")
    assessment_evidence = [
        sha256(f"label-evidence:{case_id}:assessor-01"),
        sha256(f"label-evidence:{case_id}:assessor-02"),
    ]
    assessments = [
        {
            "assessor_id": assessor_id,
            "state": state,
            "known_fact_fields": list(known),
            "expected_facts": copy.deepcopy(facts),
            "evidence_sha256": evidence_hash,
            "assessed_at": assessed_at,
        }
        for assessor_id, evidence_hash, assessed_at in zip(
            ("assessor-01", "assessor-02"),
            assessment_evidence,
            ("2026-11-25T10:00:00Z", LABEL_TIMESTAMP),
        )
    ]
    original = ORIGINAL_SHA
    old_blob = OLD_BLOB
    head_blob = None if classification == "file_removed" else OLD_BLOB if classification == "file_unchanged" else HEAD_BLOB
    head_path_status = "absent" if classification in ("file_removed", "file_renamed") else "present"
    anchor = {
        "path": "src/synthetic.go",
        "side": "RIGHT",
        "start_side": "RIGHT",
        "subject": "LINE",
        "start": 4,
        "end": 4,
        "original_commit_sha": original,
        "comment_commit_sha": COMMENT_SHA,
    }
    return {
        "case_id": case_id,
        "cohort": cohort,
        "eligible": eligible,
        "exclusion_reason": None if eligible else "outside_sample_frame",
        "scenario_id": scenario_id or (case_id if cohort == "controlled" else None),
        "repository_id": repository_id,
        "source": {
            "reference": url,
            "original_sha": original,
            "head_sha": HEAD_SHA,
            "root_reference_sha256": sha256(f"root:{case_id}"),
            "old_blob": old_blob,
            "head_blob": head_blob,
            "anchor_evidence_sha256": sha256(f"anchor:{case_id}"),
            "head_path_status": head_path_status,
            "head_path_evidence_sha256": sha256(f"head-path:{case_id}"),
            "visibility": "synthetic",
            "visibility_evidence_sha256": sha256(f"visibility:{case_id}"),
            "observed_at": "2026-11-25T09:00:00Z",
            "anchor": anchor,
        },
        "strata": {
            "anchor_type": anchor_type,
            "structural_class": structural_class,
            "change_type": change_type,
        },
        "ground_truth": {
            "state": state,
            "known_fact_fields": known,
            "expected_facts": facts,
            "assessments": assessments,
            "provenance": {
                "method": "independent_dual_assessment",
                "assessor_ids": ["assessor-01", "assessor-02"],
                "evidence_sha256s": assessment_evidence,
                "assessed_at": LABEL_TIMESTAMP,
            },
            "disagreement": {"present": False, "codes": []},
            "adjudication": {"status": "not_required", "adjudicator_id": None, "timestamp": None, "evidence_sha256": None, "decision": None},
        },
    }


def as_file_anchor(case: dict[str, object]) -> dict[str, object]:
    anchor = case["source"]["anchor"]
    anchor.update(side=None, start_side=None, subject="FILE", start=None, end=None)
    return case


def make_report(cases: list[dict[str, object]], *, classification_override: str | None = None, partial_unknown: bool = False) -> dict[str, object]:
    first = cases[0]
    source = first["source"]
    url = source["reference"]
    records: list[dict[str, object]] = []
    for ordinal, case in enumerate(cases, start=1):
        case_source = case["source"]
        case_anchor = case_source["anchor"]
        gt = case["ground_truth"]
        if partial_unknown:
            evidence = {
                "classification": "unknown",
                "file_changed": None,
                "direct_overlap": None,
                "nearest_changed_old_line_distance": None,
                "nearest_changed_old_lines": None,
                "changed_old_ranges": None,
                "insertion_boundaries": None,
                "adjacent_insertion": None,
                "patch_verification": "unavailable",
            }
            partial_reasons = ["incomplete_comments"]
            if case_anchor["original_commit_sha"] is None:
                partial_reasons.append("missing_original_commit")
            if case_anchor["subject"] == "FILE":
                partial_reasons.extend(("unsupported_anchor_side", "unsupported_subject", "invalid_anchor_range"))
            record_coverage = {"reply_enumeration": "partial", "range_evidence": "partial", "reasons": partial_reasons}
            platform = {"resolved": False, "outdated": False, "author_reply_observed": None}
            relation = "unknown"
            compare_coverage = "unknown"
        else:
            expected_class = gt["expected_facts"]["classification"] or "file_unchanged"
            expected = expected_observation(expected_class)["facts"]
            evidence = dict(expected)
            if classification_override is not None:
                evidence = dict(expected_observation(classification_override)["facts"])
            observed_class = classification_override or expected_class
            if observed_class in ("file_renamed", "file_removed"):
                reason = "unsupported_rename" if observed_class == "file_renamed" else "file_removed"
                record_coverage = {"reply_enumeration": "complete", "range_evidence": "partial", "reasons": [reason]}
            else:
                record_coverage = {"reply_enumeration": "complete", "range_evidence": "complete", "reasons": []}
            platform = {"resolved": False, "outdated": False, "author_reply_observed": False}
            relation = "ancestor"
            compare_coverage = "not_truncated_observed"
        records.append(
            {
                "record_id": f"record-{case['case_id']}",
                "thread_id": f"thread-{case['case_id']}",
                "comment_id": str(ordinal),
                "comment_node_id": f"node-{case['case_id']}",
                "source_url": f"{url}#discussion_r{ordinal}",
                "anchor": {
                    "path": case_anchor["path"],
                    "side": case_anchor["side"],
                    "start_side": case_anchor["start_side"],
                    "subject": case_anchor["subject"],
                    "start": case_anchor["start"],
                    "end": case_anchor["end"],
                    "original_commit_sha": case_anchor["original_commit_sha"],
                    "comment_commit_sha": case_anchor["comment_commit_sha"],
                },
                "platform_state": platform,
                "coverage": record_coverage,
                "evidence": evidence,
                "provenance": {
                    "provider": "github_remote",
                    "algorithm_version": "remote-unified-v1",
                    "comparison_type": "endpoint_net_diff",
                    "rest_api_version": "2026-03-10",
                    "relation": relation,
                    "compare_file_list_coverage": compare_coverage,
                    "old_blob": case_source["old_blob"],
                    "head_blob": case_source["head_blob"],
                    "head_sha": case_source["head_sha"],
                    "observed_at": TIMESTAMP,
                    "sources": ["rest_pr", "rest_comments", "graphql_threads", "rest_compare", "rest_git_commit", "rest_git_tree", "rest_git_blob"],
                },
                "semantic_verification": "unknown",
                "requires_human_review": True,
            }
        )
    has_file_level_classification = any(
        record["evidence"]["classification"] in ("file_renamed", "file_removed") for record in records
    )
    if partial_unknown or has_file_level_classification:
        status = "partial"
        reasons = ["incomplete_comments"] if partial_unknown else []
        rest_comments = "partial" if partial_unknown else "complete"
    else:
        status = "complete"
        reasons = []
        rest_comments = "complete"
    return {
        "schema_version": "0.1.0",
        "tool_version": "0.1.0-alpha",
        "repository": "synthetic/repository",
        "pull_request": int(url.rsplit("/", 1)[1]),
        "source_url": url,
        "pr_state": "open",
        "head_sha": first["source"]["head_sha"],
        "rechecked_head_sha": first["source"]["head_sha"],
        "capture_started_at": REPORT_START,
        "capture_finished_at": REPORT_FINISH,
        "coverage": {
            "report_status": status,
            "rest_comments": rest_comments,
            "thread_enumeration": "complete",
            "head_consistency": "matched_on_recheck",
            "thread_state_atomic": False,
            "observed_thread_count": len(records),
            "observed_root_count": len(records),
            "observed_record_count": len(records),
            "selected_record_count": len(records),
            "omitted_record_count": 0,
            "unresolved_filter": False,
            "reasons": reasons,
            "warnings": [],
        },
        "records": records,
    }


def make_manifest(
    evidence_dir: pathlib.Path,
    *,
    evidence_format: str,
    stdout: bytes,
    stderr: bytes,
    process_exit_code: int,
    arguments: list[str],
    complete: bool = True,
) -> dict[str, object]:
    raw_stderr = b"synthetic-token=credential-canary\n"
    out_hash = sha256(stdout)
    err_hash = sha256(stderr)
    if evidence_format == "reviewproof-linux-evidence-1":
        manifest: dict[str, object] = {
            "format": "reviewproof-linux-evidence-1",
            "v2_semantics_reference": 2,
            "v2_compatible": False,
            "capture_id": "synthetic-capture-01",
            "source_sha": SOURCE_SHA,
            "executable_sha256": EXECUTABLE_SHA,
            "executable_file_version": "unavailable",
            "arguments": arguments,
            "process_status": "completed" if complete else "terminated_by_signal",
            "process_id": 43210,
            "process_started_at_utc": "2026-11-26T00:00:01Z",
            "process_completed_at_utc": "2026-11-26T00:00:02Z",
            "process_exit_code": process_exit_code,
            "termination_reason": None if complete else "interrupted",
            "collection_status": "complete" if complete else "interrupted",
            "collector_exit_code": 0 if complete else 1,
            "collection_started_at_utc": TIMESTAMP,
            "collection_completed_at_utc": "2026-11-26T00:00:03Z",
            "capture_finished_at_utc": "2026-11-26T00:00:03Z",
            "maximum_stdout_bytes": 8 * 1024 * 1024,
            "maximum_stderr_bytes": 32 * 1024,
            "timeout_seconds": 600.0,
            "stdout_partial_file": "stdout.partial",
            "stdout_file": "stdout.bin",
            "stderr_raw_partial_file": "stderr.raw.partial",
            "stderr_file": "stderr.txt",
            "stdout_bytes": len(stdout),
            "stderr_bytes": len(stderr),
            "sanitized_stderr_lines_omitted": 1,
            "stdout_stream_complete": complete,
            "stderr_stream_complete": complete,
            "stdout_stream_bytes": len(stdout),
            "stderr_stream_bytes": len(raw_stderr),
            "stdout_stream_sha256": out_hash,
            "stderr_stream_sha256": sha256(raw_stderr),
            "stdout_limit_exceeded": False,
            "stderr_limit_exceeded": False,
            "output_limit_terminated": False,
            "stdout_finalized": complete,
            "stderr_sanitized": complete,
            "stderr_raw_removed": complete,
            "stderr_raw_verified": complete,
            "stderr_integrity_error": None if complete else "interrupted",
            "stdout_sha256": out_hash,
            "stderr_sha256": err_hash,
            "finalization_stage": "complete" if complete else "pending",
        }
    else:
        manifest = {
            "evidence_version": 2,
            "source_sha": SOURCE_SHA,
            "executable_sha256": EXECUTABLE_SHA,
            "executable_file_version": "0.1.0-alpha",
            "process_status": "completed",
            "process_id": 43210,
            "process_started_at_utc": "2026-11-26T00:00:01Z",
            "process_completed_at_utc": "2026-11-26T00:00:02Z",
            "process_exit_code": process_exit_code,
            "collection_status": "complete" if complete else "interrupted",
            "collection_started_at_utc": TIMESTAMP,
            "collection_completed_at_utc": "2026-11-26T00:00:03Z",
            "maximum_stdout_bytes": 8 * 1024 * 1024,
            "maximum_stderr_bytes": 32 * 1024,
            "stdout_partial_file": "stdout.partial",
            "stdout_file": "stdout.bin",
            "stderr_raw_partial_file": "stderr.raw.partial",
            "stderr_file": "stderr.txt",
            "stdout_bytes": len(stdout),
            "stderr_bytes": len(stderr),
            "sanitized_stderr_lines_omitted": 1,
            "stdout_stream_complete": complete,
            "stderr_stream_complete": complete,
            "stdout_stream_bytes": len(stdout),
            "stderr_stream_bytes": len(raw_stderr),
            "stdout_limit_exceeded": False,
            "stderr_limit_exceeded": False,
            "output_limit_terminated": False,
            "stdout_finalized": complete,
            "stderr_sanitized": complete,
            "stderr_raw_removed": complete,
            "stdout_sha256": out_hash,
            "stderr_sha256": err_hash,
            "finalization_stage": "complete" if complete else "pending",
        }
    for name, data in (("stdout.bin", stdout), ("stderr.txt", stderr)):
        (evidence_dir / name).write_bytes(data)
    manifest_bytes = (json.dumps(manifest, sort_keys=True, separators=(",", ":")) + "\n").encode("utf-8")
    (evidence_dir / "manifest.json").write_bytes(manifest_bytes)
    if evidence_format == "reviewproof-linux-evidence-1":
        for path in evidence_dir.iterdir():
            path.chmod(0o600)
        evidence_dir.chmod(0o700)
    return manifest


def make_run(
    evidence_root: pathlib.Path,
    *,
    run_id: str,
    cases: list[dict[str, object]],
    evidence_format: str = "reviewproof-linux-evidence-1",
    stdout: bytes = b"",
    stderr: bytes = b"sanitized diagnostics\n",
    process_exit_code: int = 0,
    collector_exit_code: int = 0,
    complete: bool = True,
    elapsed_ms: int | None = 10,
    bindings: list[dict[str, str]] | None = None,
    wrong_output_hash: bool = False,
) -> dict[str, object]:
    directory_name = run_id
    evidence_dir = evidence_root / directory_name
    evidence_dir.mkdir(mode=0o700)
    arguments = ["inspect", cases[0]["source"]["reference"], "--format", "json"]
    manifest = make_manifest(
        evidence_dir,
        evidence_format=evidence_format,
        stdout=stdout,
        stderr=stderr,
        process_exit_code=process_exit_code,
        arguments=arguments,
        complete=complete,
    )
    if collector_exit_code != manifest.get("collector_exit_code", 0):
        manifest["collector_exit_code"] = collector_exit_code
        data = (json.dumps(manifest, sort_keys=True, separators=(",", ":")) + "\n").encode("utf-8")
        (evidence_dir / "manifest.json").write_bytes(data)
    manifest_bytes = (evidence_dir / "manifest.json").read_bytes()
    stdout_hash = sha256(stdout)
    stderr_hash = sha256(stderr)
    if wrong_output_hash:
        stdout_hash = "f" * 64
    if bindings is None:
        bindings = [
            {
                "record_id": f"record-{case['case_id']}",
                "root_reference_sha256": case["source"]["root_reference_sha256"],
                "evidence_sha256": sha256(f"binding:{case['case_id']}"),
            }
            for case in cases
        ] if stdout else []
    return {
        "run_id": run_id,
        "case_ids": [case["case_id"] for case in cases],
        "cohort": cases[0]["cohort"],
        "purpose": "primary",
        "evidence_format": evidence_format,
        "evidence_dir": directory_name,
        "collector_exit_code": collector_exit_code,
        "collector_missing_reason": None,
        "arguments": arguments,
        "invocation_started_at": TIMESTAMP,
        "invocation_finished_at": "2026-11-26T00:00:03Z",
        "elapsed_ms": elapsed_ms,
        "elapsed_missing_reason": "clock_unavailable" if elapsed_ms is None else None,
        "manifest_sha256": sha256(manifest_bytes),
        "stdout_sha256": stdout_hash if stdout else (sha256(stdout) if complete else None),
        "stderr_sha256": stderr_hash if complete else None,
        "bindings": bindings,
    }


def make_ledger(cases: list[dict[str, object]], runs: list[dict[str, object]]) -> dict[str, object]:
    sampling_rule_id = "synthetic-sampling-v1"
    sampling_rules_sha256 = sha256("synthetic fixed sample rules")
    ordered_cases = sorted(cases, key=lambda case: case["case_id"])
    selection_material = {
        "sampling_rule_id": sampling_rule_id,
        "sampling_rules_sha256": sampling_rules_sha256,
        "cases": [
            {key: case[key] for key in ("case_id", "cohort", "eligible", "exclusion_reason", "scenario_id", "repository_id", "source", "strata")}
            for case in ordered_cases
        ],
    }
    labels_material = [{"case_id": case["case_id"], "ground_truth": case["ground_truth"]} for case in ordered_cases]
    return {
        "format": "reviewproof-benchmark-ledger-1",
        "dataset_classification": "synthetic",
        "registration": {
            "registered_at": "2026-11-25T00:00:00Z",
            "labels_frozen_at": "2026-11-25T12:00:00Z",
            "results_unblinded_at": "2026-11-27T00:00:00Z",
            "selection_sha256": sha256(json.dumps(selection_material, sort_keys=True, separators=(",", ":"), ensure_ascii=False)),
            "labels_sha256": sha256(json.dumps(labels_material, sort_keys=True, separators=(",", ":"), ensure_ascii=False)),
            "sampling_rule_id": sampling_rule_id,
            "sampling_rules_sha256": sampling_rules_sha256,
        },
        "build": {
            "source_sha": SOURCE_SHA,
            "tool_version": "0.1.0-alpha",
            "executable_sha256": EXECUTABLE_SHA,
        },
        "cases": cases,
        "runs": runs,
    }


class BenchmarkAnalysisTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temp = tempfile.TemporaryDirectory()
        self.root = pathlib.Path(self.temp.name)
        self.evidence_root = self.root / "evidence"
        self.evidence_root.mkdir(mode=0o700)

    def tearDown(self) -> None:
        self.temp.cleanup()

    def analyze_ledger(self, ledger: dict[str, object]) -> dict[str, object]:
        encoded = (json.dumps(ledger, sort_keys=True, separators=(",", ":")) + "\n").encode("utf-8")
        return analyze(encoded, self.evidence_root, SCHEMA_BYTES)

    def test_correct_and_incorrect_definitive_and_false_definitive(self) -> None:
        cases = [make_case("correct"), make_case("false", pr_number=15101)]
        cases[1]["source"]["head_blob"] = HEAD_BLOB
        good_report = make_report([cases[0]])
        bad_report = make_report([cases[1]], classification_override="range_overlap_observed")
        good_run = make_run(self.evidence_root, run_id="run-good", cases=[cases[0]], stdout=json.dumps(good_report).encode())
        bad_run = make_run(self.evidence_root, run_id="run-false", cases=[cases[1]], stdout=json.dumps(bad_report).encode())
        summary = self.analyze_ledger(make_ledger(cases, [good_run, bad_run]))
        control = summary["cohorts"]["controlled"]
        self.assertEqual(control["supported_denominator"], 2)
        self.assertEqual(control["definitive_observations"], 2)
        self.assertEqual(control["correct_definitive_observations"], 1)
        self.assertEqual(control["false_definitive_count"], 1)
        self.assertEqual(control["definitive_coverage"], 1.0)
        self.assertEqual(summary["numeric_benchmark_gate"]["status"], "not_met")
        self.assertEqual(summary["provenance"]["valid_report_count"], 2)

    def test_valid_file_removed_is_assessed_with_independent_head_absence(self) -> None:
        case = as_file_anchor(make_case("verified-file-removal", classification="file_removed", anchor_type="file"))
        report = make_report([case])
        evidence = report["records"][0]["evidence"]
        self.assertEqual(evidence["classification"], "file_removed")
        self.assertIsNone(evidence["direct_overlap"])
        self.assertIsNone(evidence["nearest_changed_old_line_distance"])
        self.assertIsNone(evidence["nearest_changed_old_lines"])
        self.assertIsNone(evidence["changed_old_ranges"])
        self.assertIsNone(evidence["insertion_boundaries"])
        self.assertIsNone(evidence["adjacent_insertion"])
        self.assertEqual(evidence["patch_verification"], "not_applicable")
        self.assertEqual(case["source"]["head_path_status"], "absent")
        self.assertIsNone(case["source"]["head_blob"])
        run = make_run(self.evidence_root, run_id="verified-file-removal", cases=[case], stdout=json.dumps(report).encode(), process_exit_code=3)
        summary = self.analyze_ledger(make_ledger([case], [run]))
        cohort = summary["cohorts"]["controlled"]
        self.assertEqual(cohort["attempt_outcomes"], {"product_report_valid": 1})
        self.assertEqual(cohort["binding_issue_counts"], {})
        self.assertEqual(cohort["successfully_assessed_supported_root_count"], 1)
        self.assertEqual(cohort["correct_definitive_observations"], 1)

    def test_valid_file_removed_against_independently_present_path_is_false(self) -> None:
        case = as_file_anchor(make_case("incorrect-file-removal", classification="file_unchanged", anchor_type="file"))
        case["source"]["head_blob"] = None
        case["source"]["head_path_status"] = "present"
        report = make_report([case], classification_override="file_removed")
        run = make_run(self.evidence_root, run_id="incorrect-file-removal", cases=[case], stdout=json.dumps(report).encode(), process_exit_code=3)
        summary = self.analyze_ledger(make_ledger([case], [run]))
        cohort = summary["cohorts"]["controlled"]
        self.assertEqual(cohort["attempt_outcomes"], {"product_report_valid": 1})
        self.assertEqual(cohort["successfully_assessed_supported_root_count"], 1)
        self.assertEqual(cohort["false_definitive_count"], 1)
        self.assertEqual(cohort["correct_definitive_observations"], 0)

    def test_file_removed_is_unassessable_without_verified_head_absence(self) -> None:
        case = as_file_anchor(make_case("unverified-file-removal", classification="file_removed", anchor_type="file"))
        case["source"]["head_path_status"] = "unavailable"
        case["source"]["head_path_evidence_sha256"] = None
        report = make_report([case])
        run = make_run(self.evidence_root, run_id="unverified-file-removal", cases=[case], stdout=json.dumps(report).encode(), process_exit_code=3)
        summary = self.analyze_ledger(make_ledger([case], [run]))
        cohort = summary["cohorts"]["controlled"]
        self.assertEqual(cohort["attempt_outcomes"], {"product_report_valid": 1})
        self.assertEqual(cohort["valid_unassessable_report_attempt_count"], 1)
        self.assertEqual(cohort["successfully_assessed_supported_root_count"], 0)
        self.assertEqual(cohort["correct_definitive_observations"], 0)
        self.assertEqual(cohort["unassessed_definitive_count"], 1)

    def test_head_path_absence_cannot_be_asserted_without_retained_evidence(self) -> None:
        case = as_file_anchor(make_case("absence-without-evidence", classification="file_removed", anchor_type="file"))
        case["source"]["head_path_status"] = "absent"
        case["source"]["head_path_evidence_sha256"] = None
        report = make_report([case])
        run = make_run(self.evidence_root, run_id="absence-without-evidence", cases=[case], stdout=json.dumps(report).encode(), process_exit_code=3)
        with self.assertRaises(AnalysisError) as raised:
            self.analyze_ledger(make_ledger([case], [run]))
        self.assertEqual(raised.exception.code, "ledger_value_invalid")

    def test_valid_file_renamed_uses_blob_identities_and_unknown_ranges(self) -> None:
        case = as_file_anchor(make_case("verified-file-rename", classification="file_renamed", anchor_type="file"))
        report = make_report([case])
        evidence = report["records"][0]["evidence"]
        self.assertEqual(evidence["classification"], "file_renamed")
        self.assertIsNone(evidence["direct_overlap"])
        self.assertIsNone(evidence["nearest_changed_old_line_distance"])
        self.assertIsNone(evidence["nearest_changed_old_lines"])
        self.assertIsNone(evidence["changed_old_ranges"])
        self.assertIsNone(evidence["insertion_boundaries"])
        self.assertIsNone(evidence["adjacent_insertion"])
        self.assertEqual(evidence["patch_verification"], "not_applicable")
        self.assertEqual(case["source"]["head_path_status"], "absent")
        self.assertIsNotNone(case["source"]["head_blob"])
        run = make_run(self.evidence_root, run_id="verified-file-rename", cases=[case], stdout=json.dumps(report).encode(), process_exit_code=3)
        summary = self.analyze_ledger(make_ledger([case], [run]))
        cohort = summary["cohorts"]["controlled"]
        self.assertEqual(cohort["attempt_outcomes"], {"product_report_valid": 1})
        self.assertEqual(cohort["successfully_assessed_supported_root_count"], 1)
        self.assertEqual(cohort["correct_definitive_observations"], 1)

    def test_file_rename_without_independent_head_path_state_is_unassessed(self) -> None:
        case = as_file_anchor(make_case("unverified-file-rename", classification="file_renamed", anchor_type="file"))
        case["source"]["head_path_status"] = "unavailable"
        case["source"]["head_path_evidence_sha256"] = None
        report = make_report([case])
        self.assertEqual(report["records"][0]["evidence"]["classification"], "file_renamed")
        self.assertEqual(report["records"][0]["provenance"]["old_blob"], OLD_BLOB)
        self.assertEqual(report["records"][0]["provenance"]["head_blob"], HEAD_BLOB)
        run = make_run(
            self.evidence_root,
            run_id="unverified-file-rename",
            cases=[case],
            stdout=json.dumps(report).encode(),
            process_exit_code=3,
        )
        summary = self.analyze_ledger(make_ledger([case], [run]))
        cohort = summary["cohorts"]["controlled"]
        self.assertEqual(cohort["attempt_outcomes"], {"product_report_valid": 1})
        self.assertEqual(summary["provenance"]["valid_report_count"], 1)
        self.assertEqual(cohort["valid_unassessable_report_attempt_count"], 1)
        self.assertEqual(cohort["successfully_assessed_supported_root_count"], 0)
        self.assertEqual(cohort["correct_definitive_observations"], 0)
        self.assertEqual(cohort["unassessed_definitive_count"], 1)
        self.assertFalse(summary["numeric_benchmark_gate"]["checks"]["no_unassessed_definitive_claims"])

    def test_missing_endpoint_evidence_remains_unassessable_in_valid_partial_report(self) -> None:
        case = make_case("missing-endpoint-partial")
        case["source"]["head_blob"] = None
        case["source"]["head_path_status"] = "unavailable"
        case["source"]["head_path_evidence_sha256"] = None
        report = make_report([case], partial_unknown=True)
        run = make_run(self.evidence_root, run_id="missing-endpoint-partial", cases=[case], stdout=json.dumps(report).encode(), process_exit_code=3)
        summary = self.analyze_ledger(make_ledger([case], [run]))
        cohort = summary["cohorts"]["controlled"]
        self.assertEqual(cohort["attempt_outcomes"], {"product_report_valid": 1})
        self.assertEqual(cohort["successfully_assessed_supported_root_count"], 0)
        self.assertEqual(cohort["successfully_assessed_case_count"], 0)

    def test_heldout_supported_root_gate_ignores_unsupported_and_ambiguous_abstentions(self) -> None:
        cases = [
            make_case(
                f"mixed-heldout-{index}",
                cohort="held_out",
                state="supported" if index == 0 else "unsupported" if index % 2 else "ambiguous",
                pr_number=22500,
                scenario_id=None,
            )
            for index in range(50)
        ]
        for case in cases:
            case["source"]["visibility"] = "public"
        report = make_report(cases, partial_unknown=True)
        run = make_run(self.evidence_root, run_id="mixed-heldout", cases=cases, stdout=json.dumps(report).encode(), process_exit_code=3)
        summary = self.analyze_ledger(make_ledger(cases, [run]))
        heldout = summary["cohorts"]["held_out"]
        self.assertEqual(heldout["successfully_assessed_case_count"], 50)
        self.assertEqual(heldout["correct_abstentions"], 49)
        self.assertEqual(heldout["successfully_assessed_supported_root_count"], 1)
        self.assertFalse(summary["numeric_benchmark_gate"]["checks"]["held_out_independently_assessed_roots_at_least_50"])

    def test_controlled_scenarios_count_only_valid_scored_outcomes(self) -> None:
        supported = make_case("scenario-supported", pr_number=22601)
        abstention = make_case("scenario-abstention", state="unsupported", pr_number=22602)
        failed = make_case("scenario-failed", state="ambiguous", pr_number=22603)
        missing = make_case("scenario-missing", pr_number=22604)
        supported_report = make_report([supported])
        abstention_report = make_report([abstention], partial_unknown=True)
        supported_run = make_run(self.evidence_root, run_id="scenario-supported", cases=[supported], stdout=json.dumps(supported_report).encode())
        abstention_run = make_run(self.evidence_root, run_id="scenario-abstention", cases=[abstention], stdout=json.dumps(abstention_report).encode(), process_exit_code=3)
        failed_run = make_run(self.evidence_root, run_id="scenario-failed", cases=[failed], stdout=b"synthetic failure\n", process_exit_code=1)
        summary = self.analyze_ledger(make_ledger([supported, abstention, failed, missing], [supported_run, abstention_run, failed_run]))
        control = summary["cohorts"]["controlled"]
        self.assertEqual(control["registered_scenario_count"], 4)
        self.assertEqual(control["attempted_scenario_count"], 3)
        self.assertEqual(control["successfully_assessed_scenario_count"], 2)
        self.assertEqual(control["correct_abstentions"], 1)
        self.assertEqual(control["not_attempted_case_count"], 1)
        self.assertFalse(summary["numeric_benchmark_gate"]["checks"]["controlled_scenarios_at_least_30"])

    def test_multiple_roots_from_one_pr_keep_independent_original_commits(self) -> None:
        first = make_case("multi-root-a")
        second = make_case("multi-root-b")
        second["source"]["original_sha"] = "f" * 40
        second["source"]["anchor"]["original_commit_sha"] = "f" * 40
        self.assertEqual(first["source"]["reference"], second["source"]["reference"])
        self.assertEqual(first["source"]["head_sha"], second["source"]["head_sha"])
        self.assertNotEqual(first["source"]["original_sha"], second["source"]["original_sha"])
        report = make_report([first, second])
        run = make_run(self.evidence_root, run_id="multi-root", cases=[first, second], stdout=json.dumps(report).encode())
        summary = self.analyze_ledger(make_ledger([first, second], [run]))
        control = summary["cohorts"]["controlled"]
        self.assertEqual(control["attempt_outcomes"], {"product_report_valid": 1})
        self.assertEqual(control["successfully_assessed_case_count"], 2)
        self.assertEqual(control["correct_definitive_observations"], 2)

    def test_valid_partial_report_with_unavailable_anchor_and_provenance_is_retained(self) -> None:
        case = make_case("partial-unavailable")
        case["source"]["original_sha"] = None
        case["source"]["anchor_evidence_sha256"] = None
        case["source"]["old_blob"] = None
        case["source"]["head_blob"] = None
        case["source"]["anchor"]["original_commit_sha"] = None
        report = make_report([case], partial_unknown=True)
        report["coverage"]["head_consistency"] = "unverified"
        report["rechecked_head_sha"] = None
        report["coverage"]["reasons"].append("head_recheck_failed")
        report["records"][0]["coverage"]["reasons"].append("head_recheck_failed")
        run = make_run(
            self.evidence_root,
            run_id="partial-unavailable",
            cases=[case],
            stdout=json.dumps(report).encode(),
            process_exit_code=3,
        )
        summary = self.analyze_ledger(make_ledger([case], [run]))
        control = summary["cohorts"]["controlled"]
        self.assertEqual(control["attempt_outcomes"], {"product_report_valid": 1})
        self.assertEqual(summary["provenance"]["valid_report_count"], 1)
        self.assertEqual(control["valid_unassessable_report_attempt_count"], 1)
        self.assertEqual(control["successfully_assessed_case_count"], 0)
        self.assertEqual(control["incorrect_abstentions"], 1)
        self.assertEqual(control["cases_without_valid_observation"], 0)

    def test_file_anchor_null_line_fields_are_not_treated_as_missing_evidence(self) -> None:
        case = make_case("file-anchor", anchor_type="file")
        anchor = case["source"]["anchor"]
        anchor["side"] = None
        anchor["start_side"] = None
        anchor["subject"] = "FILE"
        anchor["start"] = None
        anchor["end"] = None
        report = make_report([case], partial_unknown=True)
        run = make_run(
            self.evidence_root,
            run_id="file-anchor",
            cases=[case],
            stdout=json.dumps(report).encode(),
            process_exit_code=3,
        )
        summary = self.analyze_ledger(make_ledger([case], [run]))
        control = summary["cohorts"]["controlled"]
        self.assertEqual(control["attempt_outcomes"], {"product_report_valid": 1})
        self.assertEqual(control["successfully_assessed_case_count"], 1)
        self.assertEqual(control["valid_unassessable_report_attempt_count"], 0)

    def test_schema_valid_but_go_invalid_report_is_rejected(self) -> None:
        case = make_case("go-invalid")
        report = make_report([case])
        report["records"][0]["evidence"]["classification"] = "range_overlap_observed"
        from jsonschema import Draft202012Validator, FormatChecker

        schema_validator = Draft202012Validator(json.loads(SCHEMA_BYTES), format_checker=FormatChecker())
        self.assertTrue(schema_validator.is_valid(report))
        run = make_run(self.evidence_root, run_id="go-invalid", cases=[case], stdout=json.dumps(report).encode())
        summary = self.analyze_ledger(make_ledger([case], [run]))
        control = summary["cohorts"]["controlled"]
        self.assertEqual(control["attempt_outcomes"], {"report_invalid": 1})
        self.assertEqual(control["attempt_failure_codes"], {"report_go_invalid": 1})
        self.assertEqual(control["invalid_report_attempt_count"], 1)
        self.assertEqual(summary["provenance"]["valid_report_count"], 0)
        self.assertFalse(summary["numeric_benchmark_gate"]["checks"]["no_invalid_reports"])

    def test_valid_but_contextually_contradictory_and_unbound_reports_are_blockers(self) -> None:
        version_case = make_case("version-mismatch")
        version_report = make_report([version_case])
        version_report["tool_version"] = "0.1.0-beta"
        version_run = make_run(self.evidence_root, run_id="version-mismatch", cases=[version_case], stdout=json.dumps(version_report).encode())
        version_summary = self.analyze_ledger(make_ledger([version_case], [version_run]))
        version_metrics = version_summary["cohorts"]["controlled"]
        self.assertEqual(version_metrics["attempt_outcomes"], {"product_report_valid": 1})
        self.assertEqual(version_metrics["known_binding_contradiction_count"], 1)
        self.assertEqual(version_metrics["binding_issue_counts"], {"report_tool_version_mismatch": 1})
        self.assertEqual(version_metrics["valid_bound_observation_case_count"], 0)
        self.assertEqual(version_metrics["successfully_assessed_case_count"], 0)
        self.assertFalse(version_summary["numeric_benchmark_gate"]["checks"]["no_known_evidence_contradictions"])

        source_case = make_case("wrong-source")
        source_report = make_report([source_case])
        source_report["source_url"] = "https://github.com/elsewhere/project/pull/18101"
        source_report["repository"] = "elsewhere/project"
        source_report["pull_request"] = 18101
        for record in source_report["records"]:
            record["source_url"] = "https://github.com/elsewhere/project/pull/18101#discussion_r1"
        source_run = make_run(self.evidence_root, run_id="wrong-source", cases=[source_case], stdout=json.dumps(source_report).encode())
        source_summary = self.analyze_ledger(make_ledger([source_case], [source_run]))
        source_metrics = source_summary["cohorts"]["controlled"]
        self.assertEqual(source_metrics["attempt_outcomes"], {"product_report_valid": 1})
        self.assertEqual(source_metrics["valid_unbound_report_attempt_count"], 1)
        self.assertEqual(source_metrics["valid_bound_observation_case_count"], 0)
        self.assertFalse(source_summary["numeric_benchmark_gate"]["checks"]["no_unbound_or_contradictory_reports"])

        provenance_case = make_case("provenance-contradiction")
        provenance_report = make_report([provenance_case], partial_unknown=True)
        provenance_report["records"][0]["provenance"]["head_blob"] = "3" * 40
        provenance_run = make_run(
            self.evidence_root,
            run_id="provenance-contradiction",
            cases=[provenance_case],
            stdout=json.dumps(provenance_report).encode(),
            process_exit_code=3,
        )
        provenance_summary = self.analyze_ledger(make_ledger([provenance_case], [provenance_run]))
        provenance_metrics = provenance_summary["cohorts"]["controlled"]
        self.assertEqual(provenance_metrics["attempt_outcomes"], {"product_report_valid": 1})
        self.assertEqual(provenance_metrics["binding_issue_counts"], {"report_provenance_mismatch": 1})
        self.assertEqual(provenance_metrics["known_binding_contradiction_count"], 1)
        self.assertFalse(provenance_summary["numeric_benchmark_gate"]["checks"]["no_known_evidence_contradictions"])

    def test_unfiltered_invocation_cannot_accept_filtered_partial_report(self) -> None:
        case = make_case("filtered-context")
        report = make_report([case], partial_unknown=True)
        report["coverage"]["observed_record_count"] = 2
        report["coverage"]["omitted_record_count"] = 1
        report["coverage"]["unresolved_filter"] = True
        run = make_run(
            self.evidence_root,
            run_id="filtered-context",
            cases=[case],
            stdout=json.dumps(report).encode(),
            process_exit_code=3,
        )
        summary = self.analyze_ledger(make_ledger([case], [run]))
        control = summary["cohorts"]["controlled"]
        self.assertEqual(control["attempt_outcomes"], {"product_report_valid": 1})
        self.assertEqual(control["binding_issue_counts"], {"report_filter_contradiction": 1})
        self.assertEqual(control["valid_bound_observation_case_count"], 0)
        self.assertFalse(summary["numeric_benchmark_gate"]["checks"]["no_known_evidence_contradictions"])

    def test_report_timestamps_are_compared_as_instants(self) -> None:
        case = make_case("timestamp-offset")
        report = make_report([case])
        report["capture_started_at"] = "2026-11-26T01:00:01+01:00"
        report["capture_finished_at"] = "2026-11-26T00:00:02Z"
        run = make_run(self.evidence_root, run_id="timestamp-offset", cases=[case], stdout=json.dumps(report).encode())
        summary = self.analyze_ledger(make_ledger([case], [run]))
        self.assertEqual(summary["cohorts"]["controlled"]["attempt_outcomes"], {"product_report_valid": 1})

    def test_repository_diversity_uses_normalized_source_identity(self) -> None:
        cases = []
        for index in range(5):
            case = make_case(f"repo-alias-{index}", cohort="held_out", pr_number=16000 + index, repository_id=f"alias-{index}")
            case["source"]["reference"] = f"https://github.com/Owner/Repository/pull/{16000 + index}"
            case["source"]["visibility"] = "public"
            cases.append(case)
        summary = self.analyze_ledger(make_ledger(cases, []))
        heldout = summary["cohorts"]["held_out"]
        self.assertEqual(heldout["distinct_repository_count"], 1)
        self.assertFalse(summary["numeric_benchmark_gate"]["checks"]["held_out_spans_five_repositories"])

    def test_numeric_readiness_predicates_fail_independently_and_synthetic_never_ready(self) -> None:
        cases: dict[str, dict[str, object]] = {}
        for index in range(30):
            case = make_case(f"gate-control-{index}", cohort="controlled", pr_number=17000 + index)
            case["source"]["visibility"] = "public"
            cases[case["case_id"]] = case
        classes = [
            "range_overlap_observed",
            "adjacent_insertion_observed",
            "change_elsewhere_in_file",
            "file_unchanged",
            "file_renamed",
            "file_removed",
        ]
        anchors = ["line_old", "line_new", "file"]
        change_types = ["overlap", "adjacent_insertion", "elsewhere_change", "no_change", "rename", "removal", "boundary"]
        for index in range(50):
            repo = index % 5
            case = make_case(
                f"gate-heldout-{index}",
                cohort="held_out",
                classification=classes[index % len(classes)],
                pr_number=18000 + index,
                repository_id="reusable-pseudonym",
                anchor_type=anchors[index % len(anchors)],
            )
            case["source"]["reference"] = f"https://github.com/org-{repo}/repository/pull/{18000 + index}"
            case["source"]["visibility"] = "public"
            case["strata"]["change_type"] = change_types[index % len(change_types)]
            cases[case["case_id"]] = case

        repeat_zero = {
            "false_definitive_count": 0,
            "unverifiable_definitive_count": 0,
            "unassessed_definitive_count": 0,
        }
        common = {
            "correct_definitive_observations": 1,
            "false_definitive_count": 0,
            "supported_unverifiable_definitive_observations": 0,
            "unverifiable_definitive_observations": 0,
            "unassessed_definitive_count": 0,
            "invalid_report_attempt_count": 0,
            "integrity_failure_attempt_count": 0,
            "valid_unbound_report_attempt_count": 0,
            "known_binding_contradiction_count": 0,
            "unlabeled_case_count": 0,
            "unresolved_label_disagreements": 0,
            "not_attempted_case_count": 0,
            "runtime_repeat_findings": dict(repeat_zero),
        }
        control = {
            **common,
            "supported_denominator": 1,
            "successfully_assessed_scenario_count": 30,
            "unsupported_case_count": 1,
            "ambiguous_case_count": 1,
            "strata": {"change_types": {"boundary": 1}},
        }
        heldout = {
            **common,
            "supported_denominator": 50,
            "successfully_assessed_case_count": 50,
            "successfully_assessed_supported_root_count": 50,
            "strata": {
                "anchor_types": {key: 1 for key in anchors},
                "change_types": {key: 1 for key in change_types[:4]},
            },
            "runtime_ms": {
                "failure_inclusive": {
                    "sample_count": 20,
                    "missing_count": 0,
                    "p95_nearest_rank": 100,
                }
            },
        }
        summaries = {"controlled": control, "held_out": heldout}
        runs = [{"cohort": "held_out", "purpose": "primary"} for _ in range(20)]
        base = _gate_status(cases, summaries, runs, "synthetic")
        self.assertEqual(base["status"], "not_met")
        self.assertEqual(
            {name for name, result in base["checks"].items() if not result},
            {"live_private_independent_evidence_required"},
        )

        def too_few_assessed_control_scenarios(inputs: tuple[dict[str, object], dict[str, object], list[dict[str, object]]]) -> None:
            inputs[1]["controlled"]["successfully_assessed_scenario_count"] = 29

        def fewer_heldout_prs(inputs: tuple[dict[str, object], dict[str, object], list[dict[str, object]]]) -> None:
            for case in inputs[0].values():
                if case["cohort"] == "held_out":
                    case["source"]["reference"] = case["source"]["reference"].rsplit("/", 1)[0] + "/1"

        def fewer_heldout_repositories(inputs: tuple[dict[str, object], dict[str, object], list[dict[str, object]]]) -> None:
            for case in inputs[0].values():
                if case["cohort"] == "held_out":
                    pr = case["source"]["reference"].rsplit("/", 1)[1]
                    case["source"]["reference"] = f"https://github.com/one/repository/pull/{pr}"

        def fewer_heldout_classes(inputs: tuple[dict[str, object], dict[str, object], list[dict[str, object]]]) -> None:
            for case in inputs[0].values():
                if case["cohort"] == "held_out":
                    case["ground_truth"]["expected_facts"]["classification"] = "file_unchanged"

        def remove_anchor_type(inputs: tuple[dict[str, object], dict[str, object], list[dict[str, object]]]) -> None:
            inputs[1]["held_out"]["strata"]["anchor_types"] = {"line_new": 1}

        def remove_change_type(inputs: tuple[dict[str, object], dict[str, object], list[dict[str, object]]]) -> None:
            inputs[1]["held_out"]["strata"]["change_types"] = {"overlap": 1, "adjacent_insertion": 1, "elsewhere_change": 1}

        mutators = {
            "live_private_independent_evidence_required": lambda inputs: None,
            "candidate_cohort_sources_are_public": lambda inputs: next(
                case for case in inputs[0].values() if case["cohort"] == "controlled"
            )["source"].update(visibility="synthetic"),
            "controlled_scenarios_at_least_30": too_few_assessed_control_scenarios,
            "held_out_public_prs_at_least_20": fewer_heldout_prs,
            "held_out_supported_roots_at_least_50": lambda inputs: inputs[1]["held_out"].update(supported_denominator=49),
            "held_out_independently_assessed_roots_at_least_50": lambda inputs: inputs[1]["held_out"].update(successfully_assessed_supported_root_count=49),
            "held_out_spans_five_repositories": fewer_heldout_repositories,
            "held_out_spans_all_anchor_types": remove_anchor_type,
            "held_out_spans_all_supported_classes": fewer_heldout_classes,
            "controlled_includes_unsupported_and_ambiguous_cases": lambda inputs: inputs[1]["controlled"].update(unsupported_case_count=0),
            "controlled_includes_boundary_cases": lambda inputs: inputs[1]["controlled"]["strata"].update(change_types={}),
            "held_out_spans_at_least_four_change_types": remove_change_type,
            "controlled_has_useful_definitives": lambda inputs: inputs[1]["controlled"].update(correct_definitive_observations=0),
            "held_out_has_useful_definitives": lambda inputs: inputs[1]["held_out"].update(correct_definitive_observations=0),
            "no_controlled_false_definitives": lambda inputs: inputs[1]["controlled"].update(false_definitive_count=1),
            "no_held_out_false_definitives": lambda inputs: inputs[1]["held_out"].update(false_definitive_count=1),
            "no_runtime_repeat_false_definitives": lambda inputs: inputs[1]["held_out"]["runtime_repeat_findings"].update(false_definitive_count=1),
            "no_unverifiable_supported_definitives": lambda inputs: inputs[1]["controlled"].update(supported_unverifiable_definitive_observations=1),
            "no_unverifiable_unsupported_or_ambiguous_definitives": lambda inputs: inputs[1]["held_out"].update(unverifiable_definitive_observations=1),
            "no_unassessed_definitive_claims": lambda inputs: inputs[1]["held_out"].update(unassessed_definitive_count=1),
            "no_invalid_reports": lambda inputs: inputs[1]["held_out"].update(invalid_report_attempt_count=1),
            "no_capture_integrity_failures": lambda inputs: inputs[1]["held_out"].update(integrity_failure_attempt_count=1),
            "no_unbound_or_contradictory_reports": lambda inputs: inputs[1]["held_out"].update(valid_unbound_report_attempt_count=1),
            "no_known_evidence_contradictions": lambda inputs: inputs[1]["held_out"].update(known_binding_contradiction_count=1),
            "no_unlabeled_eligible_cases": lambda inputs: inputs[1]["held_out"].update(unlabeled_case_count=1),
            "no_unresolved_label_disagreements": lambda inputs: inputs[1]["held_out"].update(unresolved_label_disagreements=1),
            "all_eligible_cases_attempted": lambda inputs: inputs[1]["controlled"].update(not_attempted_case_count=1),
            "at_least_20_measured_held_out_attempts": lambda inputs: inputs[2].pop(),
            "held_out_failure_inclusive_p95_at_most_15000_ms": lambda inputs: inputs[1]["held_out"]["runtime_ms"]["failure_inclusive"].update(p95_nearest_rank=15001),
        }
        for check_name, mutate in mutators.items():
            case_copy = copy.deepcopy(cases)
            summary_copy = copy.deepcopy(summaries)
            run_copy = copy.deepcopy(runs)
            inputs = (case_copy, summary_copy, run_copy)
            mutate(inputs)
            result = _gate_status(*inputs, "synthetic")
            failed = {name for name, passed in result["checks"].items() if not passed}
            self.assertEqual(failed, {"live_private_independent_evidence_required", check_name}, check_name)

    def test_all_unknown_never_counts_as_success(self) -> None:
        case = make_case("unknown-case")
        report = make_report([case], partial_unknown=True)
        run = make_run(self.evidence_root, run_id="run-unknown", cases=[case], stdout=json.dumps(report).encode(), process_exit_code=3)
        summary = self.analyze_ledger(make_ledger([case], [run]))
        cohort = summary["cohorts"]["controlled"]
        self.assertEqual(cohort["definitive_observations"], 0)
        self.assertEqual(cohort["definitive_coverage"], 0.0)
        self.assertEqual(cohort["incorrect_abstentions"], 1)
        self.assertEqual(summary["numeric_benchmark_gate"]["status"], "not_met")

    def test_unsupported_ambiguous_and_unlabeled_are_not_accuracy(self) -> None:
        cases = [
            make_case("unsupported", state="unsupported", pr_number=15101),
            make_case("ambiguous", state="ambiguous", pr_number=15102),
            make_case("unlabeled", state="unlabeled", pr_number=15103),
        ]
        runs: list[dict[str, object]] = []
        for case in cases:
            case["source"]["head_blob"] = HEAD_BLOB
            report = make_report([case], classification_override="range_overlap_observed")
            runs.append(make_run(self.evidence_root, run_id=f"run-{case['case_id']}", cases=[case], stdout=json.dumps(report).encode()))
        summary = self.analyze_ledger(make_ledger(cases, runs))
        cohort = summary["cohorts"]["controlled"]
        self.assertEqual(cohort["supported_denominator"], 0)
        self.assertEqual(cohort["unsupported_case_count"], 1)
        self.assertEqual(cohort["ambiguous_case_count"], 1)
        self.assertEqual(cohort["unlabeled_case_count"], 1)
        self.assertEqual(cohort["unverifiable_definitive_observations"], 3)
        self.assertIsNone(cohort["definitive_coverage"])

    def test_duplicate_cases_missing_ground_truth_and_registration_order_rejected(self) -> None:
        case = make_case("duplicate")
        with self.assertRaises(AnalysisError) as duplicate:
            self.analyze_ledger(make_ledger([case, copy.deepcopy(case)], []))
        self.assertEqual(duplicate.exception.code, "duplicate_case")

        missing = make_case("missing-ground-truth")
        missing["ground_truth"]["known_fact_fields"] = []
        missing["ground_truth"]["expected_facts"] = {key: None for key in missing["ground_truth"]["expected_facts"]}
        with self.assertRaises(AnalysisError) as absent:
            self.analyze_ledger(make_ledger([missing], []))
        self.assertEqual(absent.exception.code, "ground_truth_missing")

        contradictory = make_case("contradictory-ground-truth")
        contradictory["ground_truth"]["expected_facts"]["file_changed"] = True
        with self.assertRaises(AnalysisError) as contradiction:
            self.analyze_ledger(make_ledger([contradictory], []))
        self.assertEqual(contradiction.exception.code, "ground_truth_contradiction")

        ledger = make_ledger([make_case("bad-order")], [])
        ledger["registration"]["labels_frozen_at"] = "2026-11-28T00:00:00Z"
        with self.assertRaises(AnalysisError) as order:
            self.analyze_ledger(ledger)
        self.assertEqual(order.exception.code, "registration_order_invalid")

        duplicate_root = make_case("root-original")
        duplicate_root_copy = copy.deepcopy(duplicate_root)
        duplicate_root_copy["case_id"] = "root-copy"
        with self.assertRaises(AnalysisError) as root_error:
            self.analyze_ledger(make_ledger([duplicate_root, duplicate_root_copy], []))
        self.assertEqual(root_error.exception.code, "duplicate_root")

        selection_tamper_case = make_case("selection-tamper")
        selection_ledger = make_ledger([selection_tamper_case], [])
        selection_ledger["cases"][0]["scenario_id"] = "changed-after-registration"
        with self.assertRaises(AnalysisError) as selection_error:
            self.analyze_ledger(selection_ledger)
        self.assertEqual(selection_error.exception.code, "selection_hash_mismatch")

        labels_tamper_case = make_case("labels-tamper")
        labels_ledger = make_ledger([labels_tamper_case], [])
        labels_gt = labels_ledger["cases"][0]["ground_truth"]
        labels_gt["provenance"]["assessed_at"] = "2026-11-25T11:00:00Z"
        for assessment in labels_gt["assessments"]:
            assessment["assessed_at"] = "2026-11-25T11:00:00Z"
        with self.assertRaises(AnalysisError) as labels_error:
            self.analyze_ledger(labels_ledger)
        self.assertEqual(labels_error.exception.code, "labels_hash_mismatch")

        first_cohort = make_case("dev-pr", cohort="development")
        reused_pr = make_case("control-pr", cohort="controlled")
        reused_pr["source"]["reference"] = "https://github.com/SYNTHETIC/REPOSITORY/pull/15100"
        with self.assertRaises(AnalysisError) as cohort_error:
            self.analyze_ledger(make_ledger([first_cohort, reused_pr], []))
        self.assertEqual(cohort_error.exception.code, "cohort_contamination")

        late_labels = make_case("late-labels")
        late_labels["ground_truth"]["provenance"]["assessed_at"] = TIMESTAMP
        for assessment in late_labels["ground_truth"]["assessments"]:
            assessment["assessed_at"] = TIMESTAMP
        with self.assertRaises(AnalysisError) as label_time:
            self.analyze_ledger(make_ledger([late_labels], []))
        self.assertEqual(label_time.exception.code, "label_frozen_after_unblinding")

        late_run_case = make_case("late-run")
        report = make_report([late_run_case])
        late_run = make_run(self.evidence_root, run_id="late-run", cases=[late_run_case], stdout=json.dumps(report).encode())
        late_run["invocation_finished_at"] = "2026-11-28T00:00:00Z"
        with self.assertRaises(AnalysisError) as run_time:
            self.analyze_ledger(make_ledger([late_run_case], [late_run]))
        self.assertEqual(run_time.exception.code, "results_unblinded_before_run")

        early_run_case = make_case("run-before-label-freeze")
        early_run = make_run(self.evidence_root, run_id="run-before-freeze", cases=[early_run_case], stdout=b"")
        early_run["invocation_started_at"] = "2026-11-25T09:00:00Z"
        early_run["invocation_finished_at"] = "2026-11-25T09:00:03Z"
        with self.assertRaises(AnalysisError) as early_run_error:
            self.analyze_ledger(make_ledger([early_run_case], [early_run]))
        self.assertEqual(early_run_error.exception.code, "run_before_label_freeze")

    def test_independent_assessments_and_adjudication_are_retained(self) -> None:
        resolved = make_case("resolved-disagreement", pr_number=15100)
        resolved_gt = resolved["ground_truth"]
        alternative = expected_observation("change_elsewhere_in_file")
        resolved_gt["assessments"] = [
            {
                "assessor_id": "assessor-01",
                "state": "supported",
                "known_fact_fields": list(resolved_gt["known_fact_fields"]),
                "expected_facts": copy.deepcopy(resolved_gt["expected_facts"]),
                "evidence_sha256": sha256("assessor-01 evidence"),
                "assessed_at": "2026-11-25T10:00:00Z",
            },
            {
                "assessor_id": "assessor-02",
                "state": "supported",
                "known_fact_fields": list(alternative["known"]),
                "expected_facts": copy.deepcopy(alternative["facts"]),
                "evidence_sha256": sha256("assessor-02 evidence"),
                "assessed_at": "2026-11-25T10:30:00Z",
            },
        ]
        resolved_gt["provenance"]["evidence_sha256s"] = [
            sha256("assessor-01 evidence"),
            sha256("assessor-02 evidence"),
        ]
        resolved_gt["provenance"]["assessed_at"] = "2026-11-25T10:30:00Z"
        resolved_gt["disagreement"] = {"present": True, "codes": ["classification_conflict"]}
        resolved_gt["adjudication"] = {
            "status": "resolved",
            "adjudicator_id": "adjudicator-01",
            "timestamp": "2026-11-25T11:00:00Z",
            "evidence_sha256": sha256("adjudication evidence"),
            "decision": {
                "state": resolved_gt["state"],
                "known_fact_fields": list(resolved_gt["known_fact_fields"]),
                "expected_facts": copy.deepcopy(resolved_gt["expected_facts"]),
            },
        }

        unresolved = make_case("unresolved-disagreement", pr_number=15101)
        unresolved_gt = unresolved["ground_truth"]
        unresolved_alt = expected_observation("range_overlap_observed")
        unresolved_gt["assessments"] = [
            {
                "assessor_id": "assessor-01",
                "state": "supported",
                "known_fact_fields": list(unresolved_gt["known_fact_fields"]),
                "expected_facts": copy.deepcopy(unresolved_gt["expected_facts"]),
                "evidence_sha256": sha256("unresolved assessor-01 evidence"),
                "assessed_at": "2026-11-25T10:00:00Z",
            },
            {
                "assessor_id": "assessor-02",
                "state": "supported",
                "known_fact_fields": list(unresolved_alt["known"]),
                "expected_facts": copy.deepcopy(unresolved_alt["facts"]),
                "evidence_sha256": sha256("unresolved assessor-02 evidence"),
                "assessed_at": "2026-11-25T10:30:00Z",
            },
        ]
        unresolved_gt["state"] = "ambiguous"
        unresolved_gt["known_fact_fields"] = []
        unresolved_gt["expected_facts"] = {key: None for key in unresolved_gt["expected_facts"]}
        unresolved["strata"]["structural_class"] = "unknown"
        unresolved["strata"]["change_type"] = "boundary"
        unresolved_gt["provenance"]["evidence_sha256s"] = [
            sha256("unresolved assessor-01 evidence"),
            sha256("unresolved assessor-02 evidence"),
        ]
        unresolved_gt["provenance"]["assessed_at"] = "2026-11-25T10:30:00Z"
        unresolved_gt["disagreement"] = {"present": True, "codes": ["classification_conflict"]}
        unresolved_gt["adjudication"] = {
            "status": "unresolved",
            "adjudicator_id": "adjudicator-02",
            "timestamp": "2026-11-25T11:00:00Z",
            "evidence_sha256": sha256("unresolved adjudication evidence"),
            "decision": None,
        }

        summary = self.analyze_ledger(make_ledger([resolved, unresolved], []))
        controlled = summary["cohorts"]["controlled"]
        self.assertEqual(controlled["ambiguous_case_count"], 1)
        self.assertEqual(controlled["unresolved_label_disagreements"], 1)
        self.assertEqual(summary["numeric_benchmark_gate"]["status"], "not_met")

        invalid_adjudication = copy.deepcopy(resolved)
        invalid_adjudication["ground_truth"]["adjudication"]["decision"]["expected_facts"] = copy.deepcopy(alternative["facts"])
        with self.assertRaises(AnalysisError) as decision_error:
            self.analyze_ledger(make_ledger([invalid_adjudication], []))
        self.assertEqual(decision_error.exception.code, "ground_truth_contradiction")

        hidden_disagreement = copy.deepcopy(resolved)
        hidden_disagreement["ground_truth"]["assessments"][1] = copy.deepcopy(hidden_disagreement["ground_truth"]["assessments"][0])
        hidden_disagreement["ground_truth"]["assessments"][1]["assessor_id"] = "assessor-02"
        hidden_disagreement["ground_truth"]["assessments"][1]["evidence_sha256"] = sha256("assessor-02 evidence")
        hidden_disagreement["ground_truth"]["assessments"][1]["assessed_at"] = "2026-11-25T10:30:00Z"
        with self.assertRaises(AnalysisError) as disagreement_error:
            self.analyze_ledger(make_ledger([hidden_disagreement], []))
        self.assertEqual(disagreement_error.exception.code, "ground_truth_contradiction")

    def test_case_insensitive_pr_references_share_one_run_group(self) -> None:
        first = make_case("same-pr-first", pr_number=15110)
        second = make_case("same-pr-second", pr_number=15110)
        second["source"]["reference"] = "https://github.com/SYNTHETIC/REPOSITORY/pull/15110"
        report = make_report([first, second])
        run = make_run(self.evidence_root, run_id="same-pr-run", cases=[first, second], stdout=json.dumps(report).encode())
        summary = self.analyze_ledger(make_ledger([first, second], [run]))
        self.assertEqual(summary["cohorts"]["controlled"]["attempt_outcomes"], {"product_report_valid": 1})

    def test_contradictory_counts_and_duplicate_report_bindings_fail_closed(self) -> None:
        case = make_case("count-case")
        report = make_report([case])
        report["coverage"]["observed_record_count"] = 2
        run = make_run(self.evidence_root, run_id="run-count", cases=[case], stdout=json.dumps(report).encode())
        summary = self.analyze_ledger(make_ledger([case], [run]))
        self.assertEqual(summary["cohorts"]["controlled"]["attempt_outcomes"], {"report_invalid": 1})

        repeated = make_case("repeat-binding", pr_number=15101)
        report2 = make_report([repeated])
        run2 = make_run(self.evidence_root, run_id="run-bind", cases=[repeated], stdout=json.dumps(report2).encode())
        run2["bindings"].append(copy.deepcopy(run2["bindings"][0]))
        with self.assertRaises(AnalysisError) as binding:
            self.analyze_ledger(make_ledger([repeated], [run2]))
        self.assertEqual(binding.exception.code, "duplicate_report_binding")

    def test_failure_is_retained_and_collector_zero_does_not_mean_product_success(self) -> None:
        case = make_case("process-failure")
        run = make_run(
            self.evidence_root,
            run_id="run-process-failure",
            cases=[case],
            stdout=b"",
            process_exit_code=1,
            elapsed_ms=0,
        )
        summary = self.analyze_ledger(make_ledger([case], [run]))
        cohort = summary["cohorts"]["controlled"]
        self.assertEqual(cohort["attempt_outcomes"], {"captured_product_failure": 1})
        self.assertEqual(cohort["collector_exit_codes"], {"0": 1})
        self.assertEqual(cohort["product_process_exit_codes"], {"1": 1})
        self.assertEqual(cohort["cases_without_valid_observation"], 1)
        self.assertEqual(cohort["runtime_ms"]["failure_inclusive"]["median"], 0)
        self.assertEqual(cohort["runtime_ms"]["success_only"]["sample_count"], 0)

        other = make_case("collector-failure", pr_number=15101)
        report = make_report([other])
        failed_collector = make_run(
            self.evidence_root,
            run_id="run-collector-failure",
            cases=[other],
            stdout=json.dumps(report).encode(),
            collector_exit_code=1,
        )
        summary2 = self.analyze_ledger(make_ledger([other], [failed_collector]))
        cohort2 = summary2["cohorts"]["controlled"]
        self.assertEqual(cohort2["attempt_outcomes"], {"incomplete_capture": 1})
        self.assertEqual(cohort2["attempt_failure_codes"], {"capture_incomplete": 1})
        self.assertEqual(cohort2["collector_exit_codes"], {"1": 1})

    def test_runtime_median_and_nearest_rank_p95_boundaries(self) -> None:
        try:
            from .benchmark_analysis import _median, _percentile_nearest_rank
        except ImportError:
            from benchmark_analysis import _median, _percentile_nearest_rank

        values = list(range(1, 21))
        self.assertEqual(_median(values), 10.5)
        self.assertEqual(_percentile_nearest_rank(values, 0.95), 19)
        self.assertIsNone(_median([]))
        self.assertIsNone(_percentile_nearest_rank([], 0.95))

        case = make_case("runtime-repeat")
        report_bytes = json.dumps(make_report([case])).encode()
        primary = make_run(self.evidence_root, run_id="runtime-primary", cases=[case], stdout=report_bytes, elapsed_ms=10)
        repeated = make_run(self.evidence_root, run_id="runtime-repeat", cases=[case], stdout=report_bytes, elapsed_ms=30)
        repeated["purpose"] = "runtime_repeat"
        summary = self.analyze_ledger(make_ledger([case], [primary, repeated]))
        runtime = summary["cohorts"]["controlled"]["runtime_ms"]
        self.assertEqual(runtime["failure_inclusive"]["sample_count"], 2)
        self.assertEqual(runtime["failure_inclusive"]["median"], 20)
        self.assertEqual(runtime["success_only"]["sample_count"], 2)

    def test_false_definitive_in_runtime_repeat_blocks_readiness_without_primary_double_count(self) -> None:
        case = make_case("repeat-false", classification="change_elsewhere_in_file")
        case["source"]["head_blob"] = HEAD_BLOB
        primary_report = make_report([case])
        repeat_report = make_report([case], classification_override="range_overlap_observed")
        primary = make_run(self.evidence_root, run_id="repeat-primary", cases=[case], stdout=json.dumps(primary_report).encode())
        repeat = make_run(self.evidence_root, run_id="repeat-bad", cases=[case], stdout=json.dumps(repeat_report).encode())
        repeat["purpose"] = "runtime_repeat"
        summary = self.analyze_ledger(make_ledger([case], [primary, repeat]))
        control = summary["cohorts"]["controlled"]
        self.assertEqual(control["supported_denominator"], 1)
        self.assertEqual(control["correct_definitive_observations"], 1)
        self.assertEqual(control["false_definitive_count"], 0)
        self.assertEqual(control["runtime_repeat_findings"]["false_definitive_count"], 1)
        self.assertFalse(summary["numeric_benchmark_gate"]["checks"]["no_runtime_repeat_false_definitives"])

    def test_invalid_runtime_repeat_is_visible_and_blocks_readiness(self) -> None:
        case = make_case("repeat-invalid")
        report = make_report([case])
        primary = make_run(self.evidence_root, run_id="repeat-valid-primary", cases=[case], stdout=json.dumps(report).encode())
        invalid_report = make_report([case])
        invalid_report["coverage"]["thread_state_atomic"] = True
        repeat = make_run(self.evidence_root, run_id="repeat-invalid", cases=[case], stdout=json.dumps(invalid_report).encode())
        repeat["purpose"] = "runtime_repeat"
        summary = self.analyze_ledger(make_ledger([case], [primary, repeat]))
        control = summary["cohorts"]["controlled"]
        self.assertEqual(control["attempt_outcomes"]["report_invalid"], 1)
        self.assertEqual(control["invalid_report_attempt_count"], 1)
        self.assertFalse(summary["numeric_benchmark_gate"]["checks"]["no_invalid_reports"])

    def test_windows_v2_and_linux_formats_keep_distinct_contracts(self) -> None:
        linux_case = make_case("linux-format")
        linux_report = json.dumps(make_report([linux_case])).encode()
        linux_run = make_run(self.evidence_root, run_id="linux-format", cases=[linux_case], stdout=linux_report)
        windows_case = make_case("windows-format", pr_number=15101)
        windows_report = json.dumps(make_report([windows_case])).encode()
        windows_run = make_run(
            self.evidence_root,
            run_id="windows-format",
            cases=[windows_case],
            evidence_format="windows-v2",
            stdout=windows_report,
        )
        summary = self.analyze_ledger(make_ledger([linux_case, windows_case], [linux_run, windows_run]))
        self.assertEqual(
            summary["provenance"]["evidence_format_counts"],
            {"reviewproof-linux-evidence-1": 1, "windows-v2": 1},
        )
        self.assertEqual(summary["provenance"]["verified_stdout_count"], 2)
        self.assertEqual(summary["provenance"]["valid_report_count"], 2)

    def test_manifest_and_output_hash_mismatch_are_attempt_failures(self) -> None:
        case = make_case("manifest-hash")
        report = json.dumps(make_report([case])).encode()
        run = make_run(self.evidence_root, run_id="manifest-hash", cases=[case], stdout=report)
        run["manifest_sha256"] = "f" * 64
        summary = self.analyze_ledger(make_ledger([case], [run]))
        self.assertEqual(summary["cohorts"]["controlled"]["attempt_outcomes"], {"integrity_failure": 1})

        case2 = make_case("output-hash", pr_number=15101)
        report2 = json.dumps(make_report([case2])).encode()
        run2 = make_run(self.evidence_root, run_id="output-hash", cases=[case2], stdout=report2, wrong_output_hash=True)
        summary2 = self.analyze_ledger(make_ledger([case2], [run2]))
        self.assertEqual(summary2["cohorts"]["controlled"]["attempt_outcomes"], {"integrity_failure": 1})

    def test_incomplete_capture_and_missing_manifest_stay_in_attempt_accounting(self) -> None:
        case = make_case("interrupted")
        run = make_run(self.evidence_root, run_id="interrupted", cases=[case], stdout=b"partial", complete=False, collector_exit_code=1)
        summary = self.analyze_ledger(make_ledger([case], [run]))
        self.assertEqual(summary["cohorts"]["controlled"]["attempt_outcomes"], {"incomplete_capture": 1})
        self.assertEqual(summary["provenance"]["verified_stdout_count"], 0)

        missing_case = make_case("missing-manifest", pr_number=15101)
        directory = self.evidence_root / "missing-manifest"
        directory.mkdir(mode=0o700)
        # A run without a manifest is explicitly retained as a failed attempt.
        missing_run = {
            "run_id": "missing-manifest",
            "case_ids": [missing_case["case_id"]],
            "cohort": "controlled",
            "purpose": "primary",
            "evidence_format": "reviewproof-linux-evidence-1",
            "evidence_dir": "missing-manifest",
            "collector_exit_code": 1,
            "collector_missing_reason": None,
            "arguments": ["inspect", missing_case["source"]["reference"], "--format", "json"],
            "invocation_started_at": TIMESTAMP,
            "invocation_finished_at": "2026-11-26T00:00:03Z",
            "elapsed_ms": 4,
            "elapsed_missing_reason": None,
            "manifest_sha256": None,
            "stdout_sha256": None,
            "stderr_sha256": None,
            "bindings": [],
        }
        missing_summary = self.analyze_ledger(make_ledger([missing_case], [missing_run]))
        self.assertEqual(missing_summary["cohorts"]["controlled"]["attempt_outcomes"], {"missing_manifest": 1})

    def test_unknown_process_exit_and_collector_exit_mismatch_are_not_accepted(self) -> None:
        case = make_case("unknown-exit")
        report = json.dumps(make_report([case])).encode()
        run = make_run(self.evidence_root, run_id="unknown-exit", cases=[case], stdout=report, process_exit_code=4)
        summary = self.analyze_ledger(make_ledger([case], [run]))
        cohort = summary["cohorts"]["controlled"]
        self.assertEqual(cohort["attempt_outcomes"], {"integrity_failure": 1})
        self.assertEqual(cohort["attempt_failure_codes"], {"process_exit_unknown": 1})
        self.assertEqual(cohort["product_process_exit_codes"], {"4": 1})

        other = make_case("collector-mismatch", pr_number=15101)
        other_report = json.dumps(make_report([other])).encode()
        mismatch_run = make_run(self.evidence_root, run_id="collector-mismatch", cases=[other], stdout=other_report)
        mismatch_run["collector_exit_code"] = 1
        mismatch_summary = self.analyze_ledger(make_ledger([other], [mismatch_run]))
        self.assertEqual(mismatch_summary["cohorts"]["controlled"]["attempt_failure_codes"], {"collector_exit_mismatch": 1})

    def test_unsafe_and_symlink_paths_are_rejected(self) -> None:
        case = make_case("unsafe-path")
        run = make_run(self.evidence_root, run_id="unsafe-path", cases=[case], stdout=json.dumps(make_report([case])).encode())
        run["evidence_dir"] = "../outside"
        traversal_summary = self.analyze_ledger(make_ledger([case], [run]))
        self.assertEqual(traversal_summary["cohorts"]["controlled"]["attempt_outcomes"], {"integrity_failure": 1})
        self.assertEqual(traversal_summary["cohorts"]["controlled"]["attempt_failure_codes"], {"unsafe_path": 1})

        linked_case = make_case("symlink-path", pr_number=15101)
        target = self.evidence_root / "target"
        target.mkdir(mode=0o700)
        symlink = self.evidence_root / "symlink"
        symlink.symlink_to(target, target_is_directory=True)
        symlink_run = make_run(self.evidence_root, run_id="symlink-run", cases=[linked_case], stdout=json.dumps(make_report([linked_case])).encode())
        # Move the ordinary capture directory and replace it with a directory symlink.
        original_dir = self.evidence_root / "symlink-run"
        original_dir.rename(target / "capture")
        symlink_run["evidence_dir"] = "symlink/capture"
        summary = self.analyze_ledger(make_ledger([linked_case], [symlink_run]))
        self.assertEqual(summary["cohorts"]["controlled"]["attempt_outcomes"], {"integrity_failure": 1})
        self.assertEqual(summary["cohorts"]["controlled"]["attempt_failure_codes"], {"unsafe_path": 1})

    def test_privacy_safe_and_deterministic_json_and_markdown(self) -> None:
        case = make_case("private-case-id")
        report = make_report([case])
        raw = json.dumps(report).encode()
        run = make_run(self.evidence_root, run_id="private-run", cases=[case], stdout=raw, stderr=b"sanitized diagnostics\n")
        summary = self.analyze_ledger(make_ledger([case], [run]))
        json_first = summary_json(summary)
        json_second = summary_json(summary)
        markdown = summary_markdown(summary)
        self.assertEqual(json_first, json_second)
        self.assertNotIn(b"https://github.com", json_first)
        self.assertNotIn(b"src/synthetic.go", json_first)
        self.assertNotIn(b"private-case-id", json_first)
        self.assertNotIn(b"private-run", json_first)
        self.assertNotIn(b"repo-synthetic-a", json_first)
        self.assertNotIn(b"synthetic-sampling-v1", json_first)
        self.assertNotIn(b"sanitized diagnostics", json_first)
        self.assertNotIn(b"synthetic-token", json_first)
        self.assertNotIn(b"/tmp/", json_first)
        self.assertEqual(summary["dataset_classification"], "synthetic")
        self.assertFalse(summary["synthetic_data_is_product_performance"])
        self.assertEqual(markdown, summary_markdown(summary))

    def test_cli_writes_repeatable_aggregate_files_without_private_fields(self) -> None:
        case = make_case("cli-private-case")
        report = make_report([case])
        run = make_run(self.evidence_root, run_id="cli-private-run", cases=[case], stdout=json.dumps(report).encode())
        ledger_path = self.root / "private-ledger.json"
        ledger_path.write_text(json.dumps(make_ledger([case], [run])), encoding="utf-8")
        json_path = self.root / "aggregate.json"
        markdown_path = self.root / "aggregate.md"
        command = [
            sys.executable,
            "-B",
            str(ROOT / "validation" / "analyze_benchmark.py"),
            "--ledger",
            str(ledger_path),
            "--evidence-root",
            str(self.evidence_root),
            "--schema",
            str(ROOT / "schemas" / "report-v0.1.0.json"),
            "--json-out",
            str(json_path),
            "--markdown-out",
            str(markdown_path),
        ]
        clean_env = {"PATH": os.environ.get("PATH", os.defpath), "LANG": "C.UTF-8"}
        first = subprocess.run(command, env=clean_env, capture_output=True, timeout=10, check=False)
        self.assertEqual(first.returncode, 0, first.stderr.decode("utf-8", errors="replace"))
        first_json = json_path.read_bytes()
        first_markdown = markdown_path.read_bytes()
        second = subprocess.run(command, env=clean_env, capture_output=True, timeout=10, check=False)
        self.assertEqual(second.returncode, 0, second.stderr.decode("utf-8", errors="replace"))
        self.assertEqual(json_path.read_bytes(), first_json)
        self.assertEqual(markdown_path.read_bytes(), first_markdown)
        self.assertNotIn(b"cli-private-case", first_json)
        self.assertNotIn(b"cli-private-run", first_markdown)

    def test_duplicate_json_keys_are_rejected_without_raw_details(self) -> None:
        raw = b'{"format":"reviewproof-benchmark-ledger-1","format":"different"}'
        with self.assertRaises(AnalysisError) as duplicate:
            analyze(raw, self.evidence_root, SCHEMA_BYTES)
        self.assertEqual(duplicate.exception.code, "duplicate_json_key")


if __name__ == "__main__":
    unittest.main()
