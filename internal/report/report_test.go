package report_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/report"
)

func TestContractFixtures(t *testing.T) {
	tests := []struct {
		name    string
		wantErr bool
	}{
		{name: "complete.json"},
		{name: "partial.json"},
		{name: "invalid-semantic.json", wantErr: true},
		{name: "invalid-missing-recheck.json", wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := report.Decode(readFixture(t, test.name))
			if (err != nil) != test.wantErr {
				t.Fatalf("Decode() error = %v, wantErr %t", err, test.wantErr)
			}
		})
	}
}

func TestNullableValuesAndKnownEmptyArraysRoundTrip(t *testing.T) {
	complete, err := report.Decode(readFixture(t, "complete.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !complete.Records[0].Evidence.ChangedOldRanges.Known || complete.Records[0].Evidence.ChangedOldRanges.Value == nil {
		t.Fatal("JSON [] must be a known, non-nil empty interval collection")
	}
	if len(complete.Records[0].Evidence.ChangedOldRanges.Value) != 0 {
		t.Fatalf("unchanged fixture ranges = %v, want empty", complete.Records[0].Evidence.ChangedOldRanges.Value)
	}

	partialDoc := fixtureDocument(t, "partial.json")
	state := recordObject(t, partialDoc)["platform_state"].(map[string]any)
	state["resolved"] = nil
	state["outdated"] = false
	state["author_reply_observed"] = true
	largeID := "900719925474099312345678901234567890123456789"
	setRecord(partialDoc, "comment_id", largeID)
	recordObject(t, partialDoc)["source_url"] = "https://github.com/example/synthetic/pull/1#discussion_r" + largeID
	partial, err := report.Decode(encodeDocument(t, partialDoc))
	if err != nil {
		t.Fatal(err)
	}
	gotState := partial.Records[0].PlatformState
	if gotState.Resolved.Known || !gotState.Outdated.Known || gotState.Outdated.Value || !gotState.AuthorReplyObserved.Known || !gotState.AuthorReplyObserved.Value {
		t.Fatalf("nullable platform state lost null/false/true: %+v", gotState)
	}
	if partial.Records[0].Evidence.ChangedOldRanges.Known || partial.Records[0].Evidence.InsertionBoundaries.Known {
		t.Fatal("JSON null range collections became known-empty collections")
	}
	if partial.RecheckedHeadSHA.Known || partial.RecheckedHeadSHA.Value != "" {
		t.Fatalf("rechecked head null representation = %+v, want present nullable value", partial.RecheckedHeadSHA)
	}
	if partial.Records[0].CommentID.Value != "900719925474099312345678901234567890123456789" {
		t.Fatalf("large decimal ID changed: %q", partial.Records[0].CommentID.Value)
	}

	encoded, err := report.Marshal(partial)
	if err != nil {
		t.Fatal(err)
	}
	decodedAgain, err := report.Decode(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(partial, decodedAgain) {
		t.Fatalf("nullable round trip changed DTO\nfirst:  %#v\nsecond: %#v", partial, decodedAgain)
	}
}

func TestDecodeAcceptsPositiveContractCases(t *testing.T) {
	tests := []struct {
		name string
		doc  func(*testing.T) map[string]any
	}{
		{name: "complete unchanged report", doc: completeDocument},
		{name: "partial unknown evidence", doc: partialDocument},
		{name: "schema-allowed root PR fragment", doc: func(t *testing.T) map[string]any {
			doc := completeDocument(t)
			doc["source_url"] = "https://github.com/example/synthetic/pull/1#discussion_r999"
			return doc
		}},
		{name: "PR-only fallback when comment identity is unknown", doc: func(t *testing.T) map[string]any {
			doc := completeDocument(t)
			rec := recordObject(t, doc)
			rec["comment_id"] = nil
			rec["source_url"] = "https://github.com/example/synthetic/pull/1"
			return doc
		}},
		{name: "portable PR number upper bound", doc: func(t *testing.T) map[string]any {
			doc := completeDocument(t)
			doc["pull_request"] = json.Number("2147483647")
			doc["source_url"] = "https://github.com/example/synthetic/pull/2147483647"
			recordObject(t, doc)["source_url"] = "https://github.com/example/synthetic/pull/2147483647#discussion_r1"
			return doc
		}},
		{name: "valid overlap classification", doc: overlapDocument},
		{name: "valid adjacent insertion classification", doc: adjacentInsertionDocument},
		{name: "valid change elsewhere", doc: baseChangedDocument},
		{name: "ancestor with independently verified identical bytes", doc: identicalBytesAcrossAncestorDocument},
		{name: "verified EOF-only file change with no line edits", doc: eofOnlyChangedDocument},
		{name: "independent file change with unavailable patch", doc: knownFileChangedWithoutPatchDocument},
		{name: "historical provenance retained after head invalidation", doc: headInvalidatedDocument},
		{name: "valid tied nearest intervals", doc: tiedNearestDocument},
		{name: "valid unsupported anchor retained as partial", doc: unsupportedAnchorDocument},
		{name: "valid rename file-level case", doc: renameDocument},
		{name: "valid removal file-level case", doc: removalDocument},
		{name: "valid unresolved filter keeps false and null", doc: unresolvedDocument},
		{name: "valid zero selected records", doc: zeroSelectedDocument},
		{name: "zero selected preserves global collection limitations", doc: zeroSelectedWithIncompleteCollectionsDocument},
		{name: "complete report with comparison warning", doc: truncatedWarningDocument},
		{name: "partial selected evidence with truncation limitation", doc: missingTruncationDocument},
		{name: "tool version is independent of schema version", doc: independentToolVersionDocument},
		{name: "exact integral JSON number spellings", doc: integralNumberSpellingDocument},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := report.Decode(encodeDocument(t, test.doc(t))); err != nil {
				t.Fatalf("Decode() rejected valid report: %v", err)
			}
		})
	}
}

func TestDecodeRejectsContractViolations(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{name: "unsupported schema version", mutate: func(doc map[string]any) { doc["schema_version"] = "0.2.0" }},
		{name: "missing required nullable field", mutate: func(doc map[string]any) { delete(doc, "rechecked_head_sha") }},
		{name: "missing required false field", mutate: func(doc map[string]any) { delete(globalCoverage(doc), "thread_state_atomic") }},
		{name: "null required false field", mutate: func(doc map[string]any) { globalCoverage(doc)["thread_state_atomic"] = nil }},
		{name: "missing required zero field", mutate: func(doc map[string]any) { delete(globalCoverage(doc), "selected_record_count") }},
		{name: "wrong field type", mutate: func(doc map[string]any) { doc["pull_request"] = "1" }},
		{name: "unknown top-level property", mutate: func(doc map[string]any) { doc["diagnostic"] = "not in schema" }},
		{name: "unknown nested property", mutate: func(doc map[string]any) { globalCoverage(doc)["extra"] = true }},
		{name: "incorrect interval tuple length", mutate: func(doc map[string]any) { evidence(doc)["changed_old_ranges"] = []any{[]any{json.Number("1")}} }},
		{name: "uppercase SHA is not canonical", mutate: func(doc map[string]any) { doc["head_sha"] = strings.Repeat("A", 40) }},
		{name: "invalid decimal comment ID", mutate: func(doc map[string]any) { setRecord(doc, "comment_id", "01") }},
		{name: "invalid source URL", mutate: func(doc map[string]any) { doc["source_url"] = "https://github.com/example/synthetic/pull/1?x=1" }},
		{name: "malformed URI escape", mutate: func(doc map[string]any) { doc["source_url"] = "https://github.com/example/synthetic/pull/1%zz" }},
		{name: "source URL repository mismatch", mutate: func(doc map[string]any) { doc["source_url"] = "https://github.com/other/repo/pull/1" }},
		{name: "invalid repository target with matching URL", mutate: func(doc map[string]any) {
			doc["repository"] = "_example/synthetic"
			doc["source_url"] = "https://github.com/_example/synthetic/pull/1"
			recordObject(t, doc)["source_url"] = "https://github.com/_example/synthetic/pull/1#discussion_r1"
		}},
		{name: "oversized portable PR identity in source URL", mutate: func(doc map[string]any) {
			doc["source_url"] = "https://github.com/example/synthetic/pull/2147483648"
		}},
		{name: "record URL pull request mismatch", mutate: func(doc map[string]any) {
			recordObject(t, doc)["source_url"] = "https://github.com/example/synthetic/pull/2"
		}},
		{name: "record discussion fragment differs from comment ID", mutate: func(doc map[string]any) {
			setRecord(doc, "comment_id", "2")
		}},
		{name: "invalid timestamp", mutate: func(doc map[string]any) { doc["capture_started_at"] = "yesterday" }},
		{name: "capture finish before start", mutate: func(doc map[string]any) { doc["capture_finished_at"] = "2026-11-25T23:59:59Z" }},
		{name: "invalid state enum", mutate: func(doc map[string]any) { doc["pr_state"] = "draft" }},
		{name: "invalid provenance constant", mutate: func(doc map[string]any) { provenance(doc)["rest_api_version"] = "2022-11-28" }},
		{name: "invalid reason vocabulary", mutate: func(doc map[string]any) { globalCoverage(doc)["reasons"] = []any{"invented_reason"} }},
		{name: "duplicate global reasons", mutate: func(doc map[string]any) {
			globalCoverage(doc)["reasons"] = []any{"head_recheck_failed", "head_recheck_failed"}
		}},
		{name: "duplicate warning", mutate: func(doc map[string]any) {
			globalCoverage(doc)["warnings"] = []any{"comparison_truncated", "comparison_truncated"}
		}},
		{name: "negative count", mutate: func(doc map[string]any) { globalCoverage(doc)["observed_record_count"] = json.Number("-1") }},
		{name: "count arithmetic mismatch", mutate: func(doc map[string]any) { globalCoverage(doc)["omitted_record_count"] = json.Number("1") }},
		{name: "count arithmetic overflow boundary", mutate: func(doc map[string]any) {
			globalCoverage(doc)["selected_record_count"] = json.Number("9223372036854775807")
			globalCoverage(doc)["omitted_record_count"] = json.Number("1")
		}},
		{name: "pull request integer overflow", mutate: func(doc map[string]any) { doc["pull_request"] = json.Number("2147483648") }},
		{name: "fractional pull request number", mutate: func(doc map[string]any) { doc["pull_request"] = json.Number("1.5") }},
		{name: "count outside signed integer range", mutate: func(doc map[string]any) {
			globalCoverage(doc)["observed_record_count"] = json.Number("9223372036854775808")
		}},
		{name: "duplicate record IDs", mutate: func(doc map[string]any) { duplicateRecord(t, doc) }},
		{name: "omitted records without filter", mutate: func(doc map[string]any) {
			globalCoverage(doc)["selected_record_count"] = json.Number("0")
			globalCoverage(doc)["omitted_record_count"] = json.Number("1")
			doc["records"] = []any{}
		}},
		{name: "resolved true selected under unresolved filter", mutate: func(doc map[string]any) {
			globalCoverage(doc)["unresolved_filter"] = true
			recordObject(t, doc)["platform_state"].(map[string]any)["resolved"] = true
		}},
		{name: "complete status with incomplete collection", mutate: func(doc map[string]any) {
			globalCoverage(doc)["rest_comments"] = "partial"
			globalCoverage(doc)["reasons"] = []any{"incomplete_comments"}
		}},
		{name: "matched head with changed recheck", mutate: func(doc map[string]any) { doc["rechecked_head_sha"] = strings.Repeat("c", 40) }},
		{name: "changed head with equal recheck", mutate: func(doc map[string]any) {
			globalCoverage(doc)["report_status"] = "partial"
			globalCoverage(doc)["head_consistency"] = "changed"
			globalCoverage(doc)["reasons"] = []any{"head_changed"}
		}},
		{name: "unverified head with non-null recheck", mutate: func(doc map[string]any) {
			globalCoverage(doc)["report_status"] = "partial"
			globalCoverage(doc)["head_consistency"] = "unverified"
			globalCoverage(doc)["reasons"] = []any{"head_recheck_failed"}
			doc["rechecked_head_sha"] = strings.Repeat("a", 40)
			rec := recordObject(t, doc)
			rec["evidence"] = map[string]any{"classification": "unknown", "file_changed": nil, "direct_overlap": nil, "nearest_changed_old_line_distance": nil, "nearest_changed_old_lines": nil, "changed_old_ranges": nil, "insertion_boundaries": nil, "adjacent_insertion": nil, "patch_verification": "unavailable"}
			rec["coverage"].(map[string]any)["range_evidence"] = "unknown"
			rec["coverage"].(map[string]any)["reasons"] = []any{"head_recheck_failed"}
		}},
		{name: "head inconsistency retains definitive verdict", mutate: func(doc map[string]any) {
			globalCoverage(doc)["report_status"] = "partial"
			globalCoverage(doc)["head_consistency"] = "changed"
			globalCoverage(doc)["reasons"] = []any{"head_changed"}
			doc["rechecked_head_sha"] = strings.Repeat("c", 40)
		}},
		{name: "record provenance head mismatch", mutate: func(doc map[string]any) { provenance(doc)["head_sha"] = strings.Repeat("c", 40) }},
		{name: "invalid anchor with definitive evidence", mutate: func(doc map[string]any) { recordObject(t, doc)["anchor"].(map[string]any)["side"] = "LEFT" }},
		{name: "invalid anchor with definitive range verdict", mutate: func(doc map[string]any) {
			copyInto(doc, overlapDocument(t))
			recordObject(t, doc)["anchor"].(map[string]any)["side"] = "LEFT"
		}},
		{name: "unverified patch with definitive range", mutate: func(doc map[string]any) {
			e := evidence(doc)
			e["classification"] = "range_overlap_observed"
			e["file_changed"] = true
			e["direct_overlap"] = true
			e["nearest_changed_old_line_distance"] = json.Number("0")
			e["nearest_changed_old_lines"] = []any{[]any{json.Number("1"), json.Number("1")}}
			e["changed_old_ranges"] = []any{[]any{json.Number("1"), json.Number("1")}}
			e["patch_verification"] = "unavailable"
		}},
		{name: "unknown classification without record reason", mutate: func(doc map[string]any) {
			partial := partialDocument(t)
			copyInto(doc, partial)
			recordCoverage(doc)["reasons"] = []any{}
		}},
		{name: "unknown classification with known ranges", mutate: func(doc map[string]any) {
			partial := partialDocument(t)
			copyInto(doc, partial)
			evidence(doc)["changed_old_ranges"] = []any{}
		}},
		{name: "unsorted removed intervals", mutate: func(doc map[string]any) {
			changed := baseChangedDocument(t)
			copyInto(doc, changed)
			evidence(doc)["changed_old_ranges"] = []any{interval(6, 6), interval(5, 5)}
		}},
		{name: "overlapping removed intervals", mutate: func(doc map[string]any) {
			changed := baseChangedDocument(t)
			copyInto(doc, changed)
			evidence(doc)["changed_old_ranges"] = []any{interval(5, 7), interval(7, 9)}
		}},
		{name: "adjacent removed intervals are not coalesced", mutate: func(doc map[string]any) {
			changed := baseChangedDocument(t)
			copyInto(doc, changed)
			evidence(doc)["changed_old_ranges"] = []any{interval(5, 5), interval(6, 6)}
		}},
		{name: "negative insertion boundary", mutate: func(doc map[string]any) {
			changed := baseChangedDocument(t)
			copyInto(doc, changed)
			evidence(doc)["insertion_boundaries"] = []any{json.Number("-1")}
		}},
		{name: "duplicate insertion boundaries", mutate: func(doc map[string]any) {
			changed := baseChangedDocument(t)
			copyInto(doc, changed)
			evidence(doc)["insertion_boundaries"] = []any{json.Number("0"), json.Number("0")}
		}},
		{name: "unsorted insertion boundaries", mutate: func(doc map[string]any) {
			changed := baseChangedDocument(t)
			copyInto(doc, changed)
			evidence(doc)["insertion_boundaries"] = []any{json.Number("3"), json.Number("1")}
		}},
		{name: "insertion boundary conflicts with removed interval", mutate: func(doc map[string]any) {
			changed := baseChangedDocument(t)
			copyInto(doc, changed)
			evidence(doc)["changed_old_ranges"] = []any{interval(2, 4)}
			evidence(doc)["nearest_changed_old_lines"] = []any{interval(2, 4)}
			evidence(doc)["nearest_changed_old_line_distance"] = json.Number("1")
			evidence(doc)["insertion_boundaries"] = []any{json.Number("1")}
		}},
		{name: "incorrect direct overlap", mutate: func(doc map[string]any) {
			changed := baseChangedDocument(t)
			copyInto(doc, changed)
			evidence(doc)["changed_old_ranges"] = []any{interval(1, 1)}
			evidence(doc)["nearest_changed_old_lines"] = []any{interval(1, 1)}
			evidence(doc)["nearest_changed_old_line_distance"] = json.Number("0")
			evidence(doc)["direct_overlap"] = false
		}},
		{name: "incorrect nearest distance", mutate: func(doc map[string]any) {
			changed := baseChangedDocument(t)
			copyInto(doc, changed)
			evidence(doc)["nearest_changed_old_line_distance"] = json.Number("3")
		}},
		{name: "incomplete nearest distance ties", mutate: func(doc map[string]any) {
			copyInto(doc, tiedNearestDocument(t))
			evidence(doc)["nearest_changed_old_lines"] = []any{interval(10, 19)}
		}},
		{name: "incorrect adjacent insertion assertion", mutate: func(doc map[string]any) {
			changed := baseChangedDocument(t)
			copyInto(doc, changed)
			evidence(doc)["insertion_boundaries"] = []any{json.Number("2")}
			evidence(doc)["adjacent_insertion"] = true
			evidence(doc)["classification"] = "adjacent_insertion_observed"
		}},
		{name: "classification contradicts structural facts", mutate: func(doc map[string]any) { evidence(doc)["classification"] = "change_elsewhere_in_file" }},
		{name: "unchanged classification with changed file", mutate: func(doc map[string]any) { evidence(doc)["file_changed"] = true }},
		{name: "identical bytes with different blob identities", mutate: func(doc map[string]any) { provenance(doc)["head_blob"] = strings.Repeat("c", 40) }},
		{name: "identical bytes with file changed", mutate: func(doc map[string]any) { evidence(doc)["file_changed"] = true }},
		{name: "verified range missing old blob identity", mutate: func(doc map[string]any) { provenance(doc)["old_blob"] = nil }},
		{name: "verified range missing head blob identity", mutate: func(doc map[string]any) { provenance(doc)["head_blob"] = nil }},
		{name: "verified range missing immutable endpoint provenance", mutate: func(doc map[string]any) {
			copyInto(doc, overlapDocument(t))
			removeProvenanceSource(doc, "rest_contents")
		}},
		{name: "line reconstruction missing compare source", mutate: func(doc map[string]any) {
			provenance(doc)["relation"] = "identical"
			provenance(doc)["compare_file_list_coverage"] = "not_applicable"
			removeProvenanceSource(doc, "rest_compare")
			evidence(doc)["patch_verification"] = "line_reconstruction_verified"
		}},
		{name: "ancestor relation missing compare source", mutate: func(doc map[string]any) {
			copyInto(doc, baseChangedDocument(t))
			removeProvenanceSource(doc, "rest_compare")
		}},
		{name: "ancestor relation with contradictory compare coverage", mutate: func(doc map[string]any) {
			copyInto(doc, baseChangedDocument(t))
			provenance(doc)["compare_file_list_coverage"] = "not_applicable"
		}},
		{name: "unknown range file-change assertion missing blob identity", mutate: func(doc map[string]any) {
			copyInto(doc, knownFileChangedWithoutPatchDocument(t))
			provenance(doc)["old_blob"] = nil
		}},
		{name: "unknown range file-change assertion missing immutable source", mutate: func(doc map[string]any) {
			copyInto(doc, knownFileChangedWithoutPatchDocument(t))
			removeProvenanceSource(doc, "rest_git_tree")
		}},
		{name: "definitive range with structural limitation", mutate: func(doc map[string]any) {
			globalCoverage(doc)["report_status"] = "partial"
			recordCoverage(doc)["reasons"] = []any{"patch_missing"}
		}},
		{name: "truncated comparison missing warning", mutate: func(doc map[string]any) { provenance(doc)["compare_file_list_coverage"] = "potentially_truncated" }},
		{name: "truncation reason without missing selected evidence", mutate: func(doc map[string]any) {
			globalCoverage(doc)["report_status"] = "partial"
			globalCoverage(doc)["reasons"] = []any{"comparison_truncated"}
			globalCoverage(doc)["warnings"] = []any{"comparison_truncated"}
			provenance(doc)["compare_file_list_coverage"] = "potentially_truncated"
		}},
		{name: "head inconsistency retains verified patch state", mutate: func(doc map[string]any) {
			partial := partialDocument(t)
			copyInto(doc, partial)
			evidence(doc)["patch_verification"] = "line_reconstruction_verified"
		}},
		{name: "unapproved semantic claim", mutate: func(doc map[string]any) { recordObject(t, doc)["semantic_verification"] = "fixed" }},
		{name: "human review disabled", mutate: func(doc map[string]any) { recordObject(t, doc)["requires_human_review"] = false }},
		{name: "thread state claims atomicity", mutate: func(doc map[string]any) { globalCoverage(doc)["thread_state_atomic"] = true }},
		{name: "invalid definitive repository path", mutate: func(doc map[string]any) { recordObject(t, doc)["anchor"].(map[string]any)["path"] = "../escape.go" }},
		{name: "malformed known blob identity", mutate: func(doc map[string]any) { provenance(doc)["old_blob"] = "short" }},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			doc := fixtureDocument(t, "complete.json")
			if test.mutate != nil {
				test.mutate(doc)
			}
			if _, err := report.Decode(encodeDocument(t, doc)); err == nil {
				t.Fatal("Decode() accepted invalid report")
			}
		})
	}
}

func TestDecodeRejectsAmbiguousRawJSON(t *testing.T) {
	fixture := string(readFixture(t, "complete.json"))
	duplicate := strings.Replace(fixture, `"schema_version": "0.1.0",`, `"schema_version": "0.1.0", "schema_version": "0.1.0",`, 1)
	badSurrogate := strings.Replace(fixture, "\"tool_version\": \"0.1.0-alpha\",", "\"tool_version\": \"\\uD800\",", 1)
	tests := []struct {
		name string
		data []byte
	}{
		{name: "duplicate object key", data: []byte(duplicate)},
		{name: "unpaired Unicode surrogate escape", data: []byte(badSurrogate)},
		{name: "trailing JSON value", data: []byte(fixture + `{}`)},
		{name: "non-object report", data: []byte(`null`)},
		{name: "truncated JSON", data: []byte(`{"schema_version":`)},
		{name: "invalid UTF-8", data: append([]byte(fixture), 0xff)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := report.Decode(test.data); err == nil {
				t.Fatal("Decode() accepted ambiguous or malformed JSON")
			}
		})
	}
}

func TestDecodeDoesNotPanicOnMalformedInputs(t *testing.T) {
	inputs := [][]byte{nil, {}, []byte("{"), []byte("[]"), []byte(`{"records": [[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[0]]]]]]]]]]]]]]]]]]]]]]]]]]]]]]]]}`)}
	for i, input := range inputs {
		t.Run(fmt.Sprintf("input_%d", i), func(t *testing.T) {
			defer func() {
				if recovered := recover(); recovered != nil {
					t.Fatalf("Decode() panicked: %v", recovered)
				}
			}()
			if _, err := report.Decode(input); err == nil {
				t.Fatal("Decode() accepted malformed input")
			}
		})
	}
}

func TestValidateAndMarshalRejectMutatedDTO(t *testing.T) {
	decoded, err := report.Decode(readFixture(t, "complete.json"))
	if err != nil {
		t.Fatal(err)
	}
	decoded.Coverage.ThreadStateAtomic = true
	if err := decoded.Validate(); err == nil {
		t.Fatal("Validate() accepted thread_state_atomic=true")
	}
	if _, err := report.Marshal(decoded); err == nil {
		t.Fatal("Marshal() serialized an invalid report")
	}
}

func TestUnknownVisibilityFailsClosedAcrossEntryPoints(t *testing.T) {
	tests := []struct {
		name       string
		baseline   func(*testing.T) map[string]any
		mutateJSON func(map[string]any)
		mutateDTO  func(*report.Report)
	}{
		{
			name:     "global reason with zero selected records",
			baseline: zeroSelectedWithIncompleteCollectionsDocument,
			mutateJSON: func(doc map[string]any) {
				globalCoverage(doc)["reasons"] = []any{"incomplete_comments", "incomplete_threads", "unknown_visibility"}
			},
			mutateDTO: func(dto *report.Report) {
				dto.Coverage.Reasons = append(dto.Coverage.Reasons, report.ReasonUnknownVisibility)
			},
		},
		{
			name:     "record reason",
			baseline: partialDocument,
			mutateJSON: func(doc map[string]any) {
				appendReason(t, recordCoverage(doc), "unknown_visibility")
			},
			mutateDTO: func(dto *report.Report) {
				dto.Records[0].Coverage.Reasons = append(dto.Records[0].Coverage.Reasons, report.ReasonUnknownVisibility)
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			validDocument := test.baseline(t)
			dto, err := report.Decode(encodeDocument(t, validDocument))
			if err != nil {
				t.Fatalf("baseline Decode() failed: %v", err)
			}
			invalidDocument := cloneJSONValue(t, validDocument).(map[string]any)
			test.mutateJSON(invalidDocument)
			if _, err := report.Decode(encodeDocument(t, invalidDocument)); err == nil {
				t.Fatal("Decode() accepted unknown_visibility")
			}
			test.mutateDTO(&dto)
			if err := dto.Validate(); err == nil {
				t.Fatal("Validate() accepted unknown_visibility")
			}
			if _, err := report.Marshal(dto); err == nil {
				t.Fatal("Marshal() serialized unknown_visibility")
			}
		})
	}
}

func TestReplyObservationsRemainIndependentFromRangeEvidence(t *testing.T) {
	positive := []struct {
		name string
		doc  func(*testing.T) map[string]any
	}{
		{name: "missing author with null reply and verified unchanged range", doc: func(t *testing.T) map[string]any {
			return replyObservationDocument(t, report.CoverageComplete, []any{"missing_author"}, nil, true)
		}},
		{name: "partial reply enumeration with confirmed true", doc: func(t *testing.T) map[string]any {
			return replyObservationDocument(t, report.CoveragePartial, []any{"incomplete_threads"}, true, true)
		}},
		{name: "partial reply enumeration with unknown reply", doc: func(t *testing.T) map[string]any {
			return replyObservationDocument(t, report.CoveragePartial, []any{"incomplete_threads"}, nil, true)
		}},
		{name: "complete record inside incomplete global thread collection", doc: func(t *testing.T) map[string]any {
			doc := completeDocument(t)
			coverage := globalCoverage(doc)
			coverage["report_status"] = "partial"
			coverage["thread_enumeration"] = "partial"
			coverage["reasons"] = []any{"incomplete_threads"}
			return doc
		}},
	}
	for _, test := range positive {
		t.Run(test.name, func(t *testing.T) {
			if _, err := report.Decode(encodeDocument(t, test.doc(t))); err != nil {
				t.Fatalf("Decode() rejected independent observations: %v", err)
			}
		})
	}

	negative := []struct {
		name string
		doc  func(*testing.T) map[string]any
	}{
		{name: "known false reply with partial enumeration", doc: func(t *testing.T) map[string]any {
			return replyObservationDocument(t, report.CoveragePartial, []any{"incomplete_threads"}, false, true)
		}},
		{name: "missing author with known true reply", doc: func(t *testing.T) map[string]any {
			return replyObservationDocument(t, report.CoverageComplete, []any{"missing_author"}, true, true)
		}},
		{name: "missing author with known false reply", doc: func(t *testing.T) map[string]any {
			return replyObservationDocument(t, report.CoverageComplete, []any{"missing_author"}, false, true)
		}},
		{name: "complete status with incomplete required reply observations", doc: func(t *testing.T) map[string]any {
			return replyObservationDocument(t, report.CoveragePartial, []any{"incomplete_threads"}, true, false)
		}},
		{name: "complete status with missing author observation", doc: func(t *testing.T) map[string]any {
			return replyObservationDocument(t, report.CoverageComplete, []any{"missing_author"}, nil, false)
		}},
		{name: "definitive range with structural limitation", doc: func(t *testing.T) map[string]any {
			doc := completeDocument(t)
			globalCoverage(doc)["report_status"] = "partial"
			recordCoverage(doc)["reasons"] = []any{"patch_missing"}
			return doc
		}},
	}
	for _, test := range negative {
		t.Run(test.name, func(t *testing.T) {
			if _, err := report.Decode(encodeDocument(t, test.doc(t))); err == nil {
				t.Fatal("Decode() accepted contradictory reply or structural coverage")
			}
		})
	}
}

func TestGlobalMissingAuthorRequiresUnknownAuthorReplyObservations(t *testing.T) {
	valid := []struct {
		name string
		doc  func(*testing.T) map[string]any
	}{
		{name: "null reply preserves verified structural evidence", doc: func(t *testing.T) map[string]any {
			doc := completeDocument(t)
			global := globalCoverage(doc)
			global["report_status"] = "partial"
			appendReason(t, global, "missing_author")
			recordObject(t, doc)["platform_state"].(map[string]any)["author_reply_observed"] = nil
			return doc
		}},
		{name: "zero selected records", doc: func(t *testing.T) map[string]any {
			doc := zeroSelectedDocument(t)
			global := globalCoverage(doc)
			global["report_status"] = "partial"
			appendReason(t, global, "missing_author")
			return doc
		}},
	}
	for _, test := range valid {
		t.Run(test.name, func(t *testing.T) {
			assertValidReportDocument(t, test.doc(t))
		})
	}

	invalid := []struct {
		name string
		doc  func(*testing.T) map[string]any
	}{
		{name: "global missing author with known false", doc: func(t *testing.T) map[string]any {
			doc := completeDocument(t)
			global := globalCoverage(doc)
			global["report_status"] = "partial"
			appendReason(t, global, "missing_author")
			return doc
		}},
		{name: "global missing author with known true", doc: func(t *testing.T) map[string]any {
			doc := completeDocument(t)
			global := globalCoverage(doc)
			global["report_status"] = "partial"
			appendReason(t, global, "missing_author")
			recordObject(t, doc)["platform_state"].(map[string]any)["author_reply_observed"] = true
			return doc
		}},
		{name: "one known reply among multiple records", doc: func(t *testing.T) map[string]any {
			doc := unresolvedDocument(t)
			global := globalCoverage(doc)
			appendReason(t, global, "missing_author")
			recordObject(t, doc)["platform_state"].(map[string]any)["author_reply_observed"] = nil
			return doc
		}},
	}
	for _, test := range invalid {
		t.Run(test.name, func(t *testing.T) {
			assertInvalidReportDocument(t, test.doc(t), "author_reply_observed")
		})
	}
}

func TestFileIdentityPrerequisites(t *testing.T) {
	valid := []struct {
		name string
		doc  func(*testing.T) map[string]any
	}{
		{name: "known file change has immutable endpoint identity", doc: knownFileChangedWithoutPatchDocument},
		{name: "file rename keeps facts with unsupported line anchor", doc: func(t *testing.T) map[string]any {
			doc := renameDocument(t)
			anchor := recordObject(t, doc)["anchor"].(map[string]any)
			anchor["side"] = "LEFT"
			anchor["start_side"] = "LEFT"
			anchor["subject"] = "FILE"
			anchor["start"] = nil
			anchor["end"] = nil
			return doc
		}},
		{name: "fully unknown structural evidence with missing path", doc: func(t *testing.T) map[string]any {
			return fullyUnknownEvidenceWithPath(t, nil)
		}},
		{name: "fully unknown structural evidence with invalid path", doc: func(t *testing.T) map[string]any {
			return fullyUnknownEvidenceWithPath(t, "../escape.go")
		}},
		{name: "head invalidation retains historical provenance", doc: headInvalidatedDocument},
	}
	for _, test := range valid {
		t.Run(test.name, func(t *testing.T) {
			assertValidReportDocument(t, test.doc(t))
		})
	}

	invalid := []struct {
		name string
		doc  func(*testing.T) map[string]any
		want string
	}{
		{name: "rename with missing path", doc: func(t *testing.T) map[string]any {
			doc := renameDocument(t)
			recordObject(t, doc)["anchor"].(map[string]any)["path"] = nil
			return doc
		}, want: "anchor.path"},
		{name: "rename with invalid path", doc: func(t *testing.T) map[string]any {
			doc := renameDocument(t)
			recordObject(t, doc)["anchor"].(map[string]any)["path"] = "../escape.go"
			return doc
		}, want: "anchor.path"},
		{name: "removal with missing path", doc: func(t *testing.T) map[string]any {
			doc := removalDocument(t)
			recordObject(t, doc)["anchor"].(map[string]any)["path"] = nil
			return doc
		}, want: "anchor.path"},
		{name: "removal with invalid path", doc: func(t *testing.T) map[string]any {
			doc := removalDocument(t)
			recordObject(t, doc)["anchor"].(map[string]any)["path"] = "../escape.go"
			return doc
		}, want: "anchor.path"},
		{name: "known file change with missing path", doc: func(t *testing.T) map[string]any {
			return knownFileChangedWithInvalidPath(t, nil)
		}, want: "anchor.path"},
		{name: "known file change with invalid path", doc: func(t *testing.T) map[string]any {
			return knownFileChangedWithInvalidPath(t, "../escape.go")
		}, want: "anchor.path"},
		{name: "verified patch with unknown relation and null file change", doc: func(t *testing.T) map[string]any {
			doc := knownFileChangedWithoutPatchDocument(t)
			evidence(doc)["file_changed"] = nil
			evidence(doc)["patch_verification"] = "line_reconstruction_verified"
			provenance(doc)["relation"] = "unknown"
			return doc
		}, want: "provenance.relation"},
	}
	for _, test := range invalid {
		t.Run(test.name, func(t *testing.T) {
			assertInvalidReportDocument(t, test.doc(t), test.want)
		})
	}
}

func TestVerifiedEvidenceRequiresConsistentImmutableProvenance(t *testing.T) {
	positive := []struct {
		name string
		doc  func(*testing.T) map[string]any
	}{
		{name: "verified overlap with compare and immutable endpoints", doc: overlapDocument},
		{name: "verified insertion with compare and immutable endpoints", doc: adjacentInsertionDocument},
		{name: "distinct ancestor commits with identical bytes", doc: identicalBytesAcrossAncestorDocument},
		{name: "independent file change with missing patch", doc: knownFileChangedWithoutPatchDocument},
		{name: "head invalidation keeps historical provenance", doc: headInvalidatedDocument},
		{name: "EOF-only changed file remains representable without line edits", doc: eofOnlyChangedDocument},
	}
	for _, test := range positive {
		t.Run(test.name, func(t *testing.T) {
			if _, err := report.Decode(encodeDocument(t, test.doc(t))); err != nil {
				t.Fatalf("Decode() rejected consistent evidence: %v", err)
			}
		})
	}
}

func TestStrictRFC3339DateTimeFormat(t *testing.T) {
	invalid := []string{
		"2026-11-26T00:00:00+24:00",
		"2026-11-26T00:00:00+00:60",
		"2026-11-26T1:00:00Z",
		"2026-11-26T00:00:00,1Z",
		"2026-11-26T00:00:00.1234567890Z",
		"2016-12-31T23:59:60Z",
		"2026-02-30T00:00:00Z",
	}
	for _, value := range invalid {
		t.Run(value, func(t *testing.T) {
			doc := completeDocument(t)
			doc["capture_started_at"] = value
			doc["capture_finished_at"] = value
			if _, err := report.Decode(encodeDocument(t, doc)); err == nil {
				t.Fatalf("Decode() accepted invalid date-time %q", value)
			}
			dto, err := report.Decode(readFixture(t, "complete.json"))
			if err != nil {
				t.Fatal(err)
			}
			dto.CaptureStartedAt = value
			dto.CaptureFinishedAt = value
			if err := dto.Validate(); err == nil {
				t.Fatalf("Validate() accepted invalid date-time %q", value)
			}
			if _, err := report.Marshal(dto); err == nil {
				t.Fatalf("Marshal() serialized invalid date-time %q", value)
			}
		})
	}

	valid := []string{
		"2026-11-26T00:00:00Z",
		"2026-11-26T00:00:00+05:30",
		"2026-11-26T00:00:00.123456789-04:00",
		"2026-11-26t00:00:00.5z",
	}
	for _, value := range valid {
		t.Run(value, func(t *testing.T) {
			doc := completeDocument(t)
			doc["capture_started_at"] = value
			doc["capture_finished_at"] = value
			if _, err := report.Decode(encodeDocument(t, doc)); err != nil {
				t.Fatalf("Decode() rejected supported RFC 3339 date-time %q: %v", value, err)
			}
		})
	}
}

func TestRemediationInvariantsAreSharedByValidateAndMarshal(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*report.Report)
	}{
		{name: "global visibility failure", mutate: func(dto *report.Report) {
			dto.Coverage.Reasons = []report.Reason{report.ReasonUnknownVisibility}
		}},
		{name: "known false reply with partial enumeration", mutate: func(dto *report.Report) {
			dto.Coverage.ReportStatus = report.ReportPartial
			dto.Records[0].Coverage.ReplyEnumeration = report.CoveragePartial
			dto.Records[0].Coverage.Reasons = []report.Reason{report.ReasonIncompleteThreads}
		}},
		{name: "verified evidence without old blob", mutate: func(dto *report.Report) {
			dto.Records[0].Provenance.OldBlob = report.Null[string]()
		}},
		{name: "invalid repository target", mutate: func(dto *report.Report) {
			dto.Repository = "_example/synthetic"
			dto.SourceURL = "https://github.com/_example/synthetic/pull/1"
			dto.Records[0].SourceURL = "https://github.com/_example/synthetic/pull/1#discussion_r1"
		}},
		{name: "invalid timezone offset", mutate: func(dto *report.Report) {
			dto.CaptureStartedAt = "2026-11-26T00:00:00+24:00"
		}},
		{name: "mismatched comment fragment", mutate: func(dto *report.Report) {
			dto.Records[0].CommentID = report.Some("2")
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dto, err := report.Decode(readFixture(t, "complete.json"))
			if err != nil {
				t.Fatal(err)
			}
			test.mutate(&dto)
			if err := dto.Validate(); err == nil {
				t.Fatal("Validate() accepted invalid remediation case")
			}
			if _, err := report.Marshal(dto); err == nil {
				t.Fatal("Marshal() serialized invalid remediation case")
			}
		})
	}
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", "contracts", name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func fixtureDocument(t *testing.T, name string) map[string]any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(readFixture(t, name)))
	decoder.UseNumber()
	var doc map[string]any
	if err := decoder.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func encodeDocument(t *testing.T, doc map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func assertValidReportDocument(t *testing.T, doc map[string]any) {
	t.Helper()
	data := encodeDocument(t, doc)
	if _, err := report.Decode(data); err != nil {
		t.Fatalf("Decode() rejected valid report: %v", err)
	}
	dto := decodeDTOWithoutValidation(t, data)
	if err := dto.Validate(); err != nil {
		t.Fatalf("Validate() rejected valid report: %v", err)
	}
	if _, err := report.Marshal(dto); err != nil {
		t.Fatalf("Marshal() rejected valid report: %v", err)
	}
}

func assertInvalidReportDocument(t *testing.T, doc map[string]any, wantErrorPath string) {
	t.Helper()
	data := encodeDocument(t, doc)
	if _, err := report.Decode(data); err == nil || !strings.Contains(err.Error(), wantErrorPath) {
		t.Fatalf("Decode() error = %v, want error containing %q", err, wantErrorPath)
	}
	dto := decodeDTOWithoutValidation(t, data)
	if err := dto.Validate(); err == nil || !strings.Contains(err.Error(), wantErrorPath) {
		t.Fatalf("Validate() error = %v, want error containing %q", err, wantErrorPath)
	}
	if _, err := report.Marshal(dto); err == nil || !strings.Contains(err.Error(), wantErrorPath) {
		t.Fatalf("Marshal() error = %v, want error containing %q", err, wantErrorPath)
	}
}

func decodeDTOWithoutValidation(t *testing.T, data []byte) report.Report {
	t.Helper()
	var dto report.Report
	if err := json.Unmarshal(data, &dto); err != nil {
		t.Fatalf("json.Unmarshal() failed to decode DTO: %v", err)
	}
	return dto
}

func completeDocument(t *testing.T) map[string]any {
	t.Helper()
	return fixtureDocument(t, "complete.json")
}

func partialDocument(t *testing.T) map[string]any {
	t.Helper()
	return fixtureDocument(t, "partial.json")
}

func baseChangedDocument(t *testing.T) map[string]any {
	t.Helper()
	doc := completeDocument(t)
	setChangedSnapshot(doc)
	e := evidence(doc)
	e["classification"] = "change_elsewhere_in_file"
	e["file_changed"] = true
	e["direct_overlap"] = false
	e["nearest_changed_old_line_distance"] = json.Number("4")
	e["nearest_changed_old_lines"] = []any{interval(5, 5)}
	e["changed_old_ranges"] = []any{interval(5, 5)}
	e["insertion_boundaries"] = []any{}
	e["adjacent_insertion"] = false
	e["patch_verification"] = "line_reconstruction_verified"
	return doc
}

func overlapDocument(t *testing.T) map[string]any {
	t.Helper()
	doc := baseChangedDocument(t)
	e := evidence(doc)
	e["classification"] = "range_overlap_observed"
	e["direct_overlap"] = true
	e["nearest_changed_old_line_distance"] = json.Number("0")
	e["nearest_changed_old_lines"] = []any{interval(1, 2)}
	e["changed_old_ranges"] = []any{interval(1, 2)}
	return doc
}

func adjacentInsertionDocument(t *testing.T) map[string]any {
	t.Helper()
	doc := baseChangedDocument(t)
	e := evidence(doc)
	e["classification"] = "adjacent_insertion_observed"
	e["direct_overlap"] = false
	e["nearest_changed_old_line_distance"] = nil
	e["nearest_changed_old_lines"] = []any{}
	e["changed_old_ranges"] = []any{}
	e["insertion_boundaries"] = []any{json.Number("0")}
	e["adjacent_insertion"] = true
	return doc
}

func tiedNearestDocument(t *testing.T) map[string]any {
	t.Helper()
	doc := baseChangedDocument(t)
	anchor := recordObject(t, doc)["anchor"].(map[string]any)
	anchor["start"] = json.Number("20")
	anchor["end"] = json.Number("25")
	e := evidence(doc)
	e["classification"] = "change_elsewhere_in_file"
	e["direct_overlap"] = false
	e["nearest_changed_old_line_distance"] = json.Number("1")
	e["nearest_changed_old_lines"] = []any{interval(10, 19), interval(26, 30)}
	e["changed_old_ranges"] = []any{interval(10, 19), interval(26, 30)}
	e["insertion_boundaries"] = []any{}
	e["adjacent_insertion"] = false
	return doc
}

func unsupportedAnchorDocument(t *testing.T) map[string]any {
	t.Helper()
	doc := partialDocument(t)
	anchor := recordObject(t, doc)["anchor"].(map[string]any)
	anchor["side"] = "LEFT"
	anchor["start_side"] = "LEFT"
	appendReason(t, recordCoverage(doc), "unsupported_anchor_side")
	return doc
}

func renameDocument(t *testing.T) map[string]any {
	t.Helper()
	return fileLevelDocument(t, "file_renamed", "unsupported_rename")
}

func removalDocument(t *testing.T) map[string]any {
	t.Helper()
	return fileLevelDocument(t, "file_removed", "file_removed")
}

func fileLevelDocument(t *testing.T, classification, reason string) map[string]any {
	t.Helper()
	doc := baseChangedDocument(t)
	prov := provenance(doc)
	prov["sources"] = []any{"rest_pr", "rest_comments", "graphql_threads", "rest_compare", "rest_contents", "rest_git_commit", "rest_git_tree"}
	prov["old_blob"] = strings.Repeat("b", 40)
	if classification == "file_removed" {
		prov["head_blob"] = nil
	} else {
		prov["head_blob"] = strings.Repeat("b", 40)
	}
	globalCoverage(doc)["report_status"] = "partial"
	e := evidence(doc)
	e["classification"] = classification
	e["file_changed"] = true
	e["direct_overlap"] = nil
	e["nearest_changed_old_line_distance"] = nil
	e["nearest_changed_old_lines"] = nil
	e["changed_old_ranges"] = nil
	e["insertion_boundaries"] = nil
	e["adjacent_insertion"] = nil
	e["patch_verification"] = "not_applicable"
	rc := recordCoverage(doc)
	rc["range_evidence"] = "partial"
	appendReason(t, rc, reason)
	return doc
}

func unresolvedDocument(t *testing.T) map[string]any {
	t.Helper()
	doc := completeDocument(t)
	first := recordObject(t, doc)
	second := cloneJSONValue(t, first).(map[string]any)
	second["record_id"] = "synthetic-2"
	second["thread_id"] = "synthetic-thread-2"
	second["comment_id"] = "2"
	second["comment_node_id"] = "synthetic-node-2"
	second["source_url"] = "https://github.com/example/synthetic/pull/1#discussion_r2"
	second["platform_state"].(map[string]any)["resolved"] = nil
	doc["records"] = append(doc["records"].([]any), second)
	globalCoverage(doc)["unresolved_filter"] = true
	globalCoverage(doc)["report_status"] = "partial"
	globalCoverage(doc)["thread_enumeration"] = "partial"
	globalCoverage(doc)["reasons"] = []any{"incomplete_threads"}
	globalCoverage(doc)["observed_record_count"] = json.Number("2")
	globalCoverage(doc)["selected_record_count"] = json.Number("2")
	return doc
}

func zeroSelectedDocument(t *testing.T) map[string]any {
	t.Helper()
	doc := completeDocument(t)
	doc["records"] = []any{}
	globalCoverage(doc)["unresolved_filter"] = true
	globalCoverage(doc)["selected_record_count"] = json.Number("0")
	globalCoverage(doc)["omitted_record_count"] = json.Number("1")
	return doc
}

func zeroSelectedWithIncompleteCollectionsDocument(t *testing.T) map[string]any {
	t.Helper()
	doc := completeDocument(t)
	doc["records"] = []any{}
	coverage := globalCoverage(doc)
	coverage["report_status"] = "partial"
	coverage["rest_comments"] = "partial"
	coverage["thread_enumeration"] = "partial"
	coverage["observed_record_count"] = json.Number("0")
	coverage["selected_record_count"] = json.Number("0")
	coverage["omitted_record_count"] = json.Number("0")
	coverage["reasons"] = []any{"incomplete_comments", "incomplete_threads"}
	return doc
}

func truncatedWarningDocument(t *testing.T) map[string]any {
	t.Helper()
	doc := baseChangedDocument(t)
	e := evidence(doc)
	e["classification"] = "file_unchanged"
	e["file_changed"] = false
	e["direct_overlap"] = false
	e["nearest_changed_old_line_distance"] = nil
	e["nearest_changed_old_lines"] = []any{}
	e["changed_old_ranges"] = []any{}
	e["insertion_boundaries"] = []any{}
	e["adjacent_insertion"] = false
	e["patch_verification"] = "identical_bytes_verified"
	provenance(doc)["old_blob"] = strings.Repeat("b", 40)
	provenance(doc)["head_blob"] = strings.Repeat("b", 40)
	provenance(doc)["compare_file_list_coverage"] = "potentially_truncated"
	globalCoverage(doc)["warnings"] = []any{"comparison_truncated"}
	return doc
}

func missingTruncationDocument(t *testing.T) map[string]any {
	t.Helper()
	doc := baseChangedDocument(t)
	globalCoverage(doc)["report_status"] = "partial"
	globalCoverage(doc)["reasons"] = []any{"comparison_truncated"}
	globalCoverage(doc)["warnings"] = []any{"comparison_truncated"}
	e := evidence(doc)
	e["classification"] = "unknown"
	e["direct_overlap"] = nil
	e["nearest_changed_old_line_distance"] = nil
	e["nearest_changed_old_lines"] = nil
	e["changed_old_ranges"] = nil
	e["insertion_boundaries"] = nil
	e["adjacent_insertion"] = nil
	e["patch_verification"] = "unavailable"
	recordCoverage(doc)["range_evidence"] = "partial"
	appendReason(t, recordCoverage(doc), "comparison_truncated")
	provenance(doc)["compare_file_list_coverage"] = "potentially_truncated"
	return doc
}

func independentToolVersionDocument(t *testing.T) map[string]any {
	t.Helper()
	doc := completeDocument(t)
	doc["tool_version"] = "9.8.7-dev"
	return doc
}

func integralNumberSpellingDocument(t *testing.T) map[string]any {
	t.Helper()
	doc := completeDocument(t)
	doc["pull_request"] = json.Number("1.0")
	coverage := globalCoverage(doc)
	coverage["observed_thread_count"] = json.Number("1e0")
	coverage["observed_record_count"] = json.Number("1.0")
	anchor := recordObject(t, doc)["anchor"].(map[string]any)
	anchor["start"] = json.Number("1.0")
	anchor["end"] = json.Number("1e0")
	return doc
}

func setChangedSnapshot(doc map[string]any) {
	head := strings.Repeat("c", 40)
	doc["head_sha"] = head
	doc["rechecked_head_sha"] = head
	record := doc["records"].([]any)[0].(map[string]any)
	provenance := record["provenance"].(map[string]any)
	provenance["head_sha"] = head
	provenance["relation"] = "ancestor"
	provenance["compare_file_list_coverage"] = "not_truncated_observed"
	provenance["old_blob"] = strings.Repeat("b", 40)
	provenance["head_blob"] = strings.Repeat("c", 40)
	provenance["sources"] = append(provenance["sources"].([]any), "rest_compare")
}

func replyObservationDocument(t *testing.T, replyCoverage report.CoverageState, reasons []any, observation any, partial bool) map[string]any {
	t.Helper()
	doc := completeDocument(t)
	if partial {
		globalCoverage(doc)["report_status"] = "partial"
	}
	state := recordObject(t, doc)["platform_state"].(map[string]any)
	state["author_reply_observed"] = observation
	coverage := recordCoverage(doc)
	coverage["reply_enumeration"] = string(replyCoverage)
	coverage["reasons"] = reasons
	return doc
}

func identicalBytesAcrossAncestorDocument(t *testing.T) map[string]any {
	t.Helper()
	doc := baseChangedDocument(t)
	e := evidence(doc)
	e["classification"] = "file_unchanged"
	e["file_changed"] = false
	e["direct_overlap"] = false
	e["nearest_changed_old_line_distance"] = nil
	e["nearest_changed_old_lines"] = []any{}
	e["changed_old_ranges"] = []any{}
	e["insertion_boundaries"] = []any{}
	e["adjacent_insertion"] = false
	e["patch_verification"] = "identical_bytes_verified"
	provenance(doc)["head_blob"] = strings.Repeat("b", 40)
	return doc
}

func eofOnlyChangedDocument(t *testing.T) map[string]any {
	t.Helper()
	// TDD preserves trailing-newline state separately from line ranges and
	// classifies a verified changed file with no overlap or adjacent insertion
	// using its existing change-elsewhere precedence.
	doc := baseChangedDocument(t)
	e := evidence(doc)
	e["classification"] = "change_elsewhere_in_file"
	e["file_changed"] = true
	e["direct_overlap"] = false
	e["nearest_changed_old_line_distance"] = nil
	e["nearest_changed_old_lines"] = []any{}
	e["changed_old_ranges"] = []any{}
	e["insertion_boundaries"] = []any{}
	e["adjacent_insertion"] = false
	return doc
}

func knownFileChangedWithoutPatchDocument(t *testing.T) map[string]any {
	t.Helper()
	doc := baseChangedDocument(t)
	globalCoverage(doc)["report_status"] = "partial"
	coverage := recordCoverage(doc)
	coverage["range_evidence"] = "partial"
	coverage["reasons"] = []any{"patch_missing"}
	e := evidence(doc)
	e["classification"] = "unknown"
	e["direct_overlap"] = nil
	e["nearest_changed_old_line_distance"] = nil
	e["nearest_changed_old_lines"] = nil
	e["changed_old_ranges"] = nil
	e["insertion_boundaries"] = nil
	e["adjacent_insertion"] = nil
	e["patch_verification"] = "unavailable"
	return doc
}

func knownFileChangedWithInvalidPath(t *testing.T, path any) map[string]any {
	t.Helper()
	doc := knownFileChangedWithoutPatchDocument(t)
	recordObject(t, doc)["anchor"].(map[string]any)["path"] = path
	appendReason(t, recordCoverage(doc), "invalid_response")
	return doc
}

func fullyUnknownEvidenceWithPath(t *testing.T, path any) map[string]any {
	t.Helper()
	doc := completeDocument(t)
	globalCoverage(doc)["report_status"] = "partial"
	recordObject(t, doc)["anchor"].(map[string]any)["path"] = path
	recordCoverage(doc)["range_evidence"] = "unknown"
	recordCoverage(doc)["reasons"] = []any{"invalid_response"}
	e := evidence(doc)
	e["classification"] = "unknown"
	e["file_changed"] = nil
	e["direct_overlap"] = nil
	e["nearest_changed_old_line_distance"] = nil
	e["nearest_changed_old_lines"] = nil
	e["changed_old_ranges"] = nil
	e["insertion_boundaries"] = nil
	e["adjacent_insertion"] = nil
	e["patch_verification"] = "unavailable"
	return doc
}

func headInvalidatedDocument(t *testing.T) map[string]any {
	t.Helper()
	doc := baseChangedDocument(t)
	global := globalCoverage(doc)
	global["report_status"] = "partial"
	global["head_consistency"] = "changed"
	global["reasons"] = []any{"head_changed"}
	doc["rechecked_head_sha"] = strings.Repeat("d", 40)
	coverage := recordCoverage(doc)
	coverage["range_evidence"] = "unknown"
	coverage["reasons"] = []any{"head_changed"}
	e := evidence(doc)
	e["classification"] = "unknown"
	e["file_changed"] = nil
	e["direct_overlap"] = nil
	e["nearest_changed_old_line_distance"] = nil
	e["nearest_changed_old_lines"] = nil
	e["changed_old_ranges"] = nil
	e["insertion_boundaries"] = nil
	e["adjacent_insertion"] = nil
	e["patch_verification"] = "unavailable"
	return doc
}

func removeProvenanceSource(doc map[string]any, source string) {
	values := provenance(doc)["sources"].([]any)
	filtered := make([]any, 0, len(values))
	for _, value := range values {
		if value != source {
			filtered = append(filtered, value)
		}
	}
	provenance(doc)["sources"] = filtered
}

func duplicateRecord(t *testing.T, doc map[string]any) {
	t.Helper()
	first := recordObject(t, doc)
	second := cloneJSONValue(t, first)
	doc["records"] = append(doc["records"].([]any), second)
	globalCoverage(doc)["observed_record_count"] = json.Number("2")
	globalCoverage(doc)["selected_record_count"] = json.Number("2")
}

func cloneJSONValue(t *testing.T, value any) any {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var clone any
	if err := decoder.Decode(&clone); err != nil {
		t.Fatal(err)
	}
	return clone
}

func copyInto(target, source map[string]any) {
	for key := range target {
		delete(target, key)
	}
	for key, value := range source {
		target[key] = value
	}
}

func interval(start, end int64) []any {
	return []any{json.Number(fmt.Sprint(start)), json.Number(fmt.Sprint(end))}
}

func appendReason(t *testing.T, coverage map[string]any, reason string) {
	t.Helper()
	reasons := coverage["reasons"].([]any)
	coverage["reasons"] = append(reasons, reason)
}

func globalCoverage(doc map[string]any) map[string]any {
	return doc["coverage"].(map[string]any)
}

func recordObject(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	return doc["records"].([]any)[0].(map[string]any)
}

func recordCoverage(doc map[string]any) map[string]any {
	return doc["records"].([]any)[0].(map[string]any)["coverage"].(map[string]any)
}

func evidence(doc map[string]any) map[string]any {
	return doc["records"].([]any)[0].(map[string]any)["evidence"].(map[string]any)
}

func provenance(doc map[string]any) map[string]any {
	return doc["records"].([]any)[0].(map[string]any)["provenance"].(map[string]any)
}

func setRecord(doc map[string]any, key string, value any) {
	doc["records"].([]any)[0].(map[string]any)[key] = value
}
