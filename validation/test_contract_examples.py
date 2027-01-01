"""Generate reproducible report-v0.1.0 examples from invented facts, offline.

Run with --write to replace only the four contract snapshots. Normal discovery
compares bytes. No GitHub data, product classifiers or stored examples are inputs.
"""
from __future__ import annotations

import json
import sys
import unittest
from pathlib import Path

OUT = Path(__file__).resolve().parents[1] / "testdata" / "contracts"
PR = "https://github.com/example/synthetic/pull/1"
HEAD = "a" * 40
BLOB = "b" * 40
TIME = "2026-11-26T00:00:00Z"


def example(*, rechecked: bool) -> dict:
    # Two observations of the same hypothetical review. Loss of the final
    # recheck invalidates the conclusion even when endpoint blobs agree.
    reasons = [] if rechecked else ["head_recheck_failed"]
    record = dict(
        record_id="counter-record", thread_id="counter-thread",
        comment_id="1", comment_node_id="counter-comment", source_url=PR + "#discussion_r1",
        anchor=dict(
            path="counter/value.go", subject="LINE", side="RIGHT", start_side="RIGHT",
            start=1, end=1, original_commit_sha=HEAD, comment_commit_sha=HEAD,
        ),
        platform_state=dict(author_reply_observed=False, outdated=False, resolved=False),
        coverage=dict(
            reasons=reasons, reply_enumeration="complete",
            range_evidence="complete" if rechecked else "unknown",
        ),
        evidence=dict(
            classification="file_unchanged" if rechecked else "unknown",
            patch_verification="identical_bytes_verified" if rechecked else "unavailable",
            file_changed=False if rechecked else None,
            adjacent_insertion=False if rechecked else None,
            direct_overlap=False if rechecked else None,
            changed_old_ranges=[] if rechecked else None,
            insertion_boundaries=[] if rechecked else None,
            nearest_changed_old_lines=[] if rechecked else None,
            nearest_changed_old_line_distance=None,
        ),
        provenance=dict(
            observed_at=TIME, head_sha=HEAD, old_blob=BLOB, head_blob=BLOB,
            relation="identical", comparison_type="endpoint_net_diff",
            compare_file_list_coverage="not_applicable", algorithm_version="remote-unified-v1",
            provider="github_remote", rest_api_version="2026-03-10",
            sources=["rest_pr", "rest_comments", "graphql_threads", "rest_contents",
                     "rest_git_commit", "rest_git_tree"],
        ),
        requires_human_review=True, semantic_verification="unknown",
    )
    return dict(
        schema_version="0.1.0", tool_version="0.1.0-alpha",
        source_url=PR, repository="example/synthetic", pull_request=1, pr_state="open",
        head_sha=HEAD, rechecked_head_sha=HEAD if rechecked else None,
        capture_started_at=TIME, capture_finished_at=TIME, records=[record],
        coverage=dict(
            report_status="complete" if rechecked else "partial",
            head_consistency="matched_on_recheck" if rechecked else "unverified",
            reasons=reasons, warnings=[], thread_state_atomic=False,
            thread_enumeration="complete", rest_comments="complete", unresolved_filter=False,
            observed_thread_count=1, observed_root_count=1, observed_record_count=1,
            selected_record_count=1, omitted_record_count=0,
        ),
    )


def examples():
    yield "complete.json", example(rechecked=True)
    yield "partial.json", example(rechecked=False)
    missing = example(rechecked=True)
    del missing["rechecked_head_sha"]
    yield "invalid-missing-recheck.json", missing
    verdict = example(rechecked=True)
    verdict["records"][0]["semantic_verification"] = "fixed"
    yield "invalid-semantic.json", verdict


def encode(value):
    return (json.dumps(value, indent=2) + "\n").encode("utf-8")


class ContractExamples(unittest.TestCase):
    def test_generated_examples_match(self):
        for name, value in examples():
            with self.subTest(name=name):
                self.assertEqual((OUT / name).read_bytes(), encode(value))


if __name__ == "__main__":
    if sys.argv[1:] == ["--write"]:
        for filename, document in examples():
            (OUT / filename).write_bytes(encode(document))
    else:
        unittest.main()
