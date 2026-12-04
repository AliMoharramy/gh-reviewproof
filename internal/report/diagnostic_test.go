package report_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/report"
)

func TestFormatDiagnosticPreservesRecordOrdinalBounds(t *testing.T) {
	tests := []struct {
		name    string
		ordinal int
		want    string
	}{
		{name: "ordinary", ordinal: 17, want: "record=17"},
		{name: "overflow", ordinal: 1000, want: "record=overflow"},
		{name: "invalid", ordinal: 0, want: "record=invalid"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := report.FormatDiagnostic(report.DiagnosticInfo{
				Stage: report.DiagnosticStageReportValidation, InvariantID: "record_coverage_state_invalid",
				RecordOrdinal: test.ordinal, Class: report.ClassificationRangeOverlap,
				Reason: report.ReasonMissingOriginalCommit,
			})
			if !strings.Contains(got, test.want) {
				t.Fatalf("FormatDiagnostic() = %q, want %q", got, test.want)
			}
			if test.ordinal == 1000 && strings.Contains(got, "record=999") {
				t.Fatalf("FormatDiagnostic() substituted a different record: %q", got)
			}
		})
	}
}

func TestFormatDiagnosticAllowsRecordValidationInvariantIDs(t *testing.T) {
	ids := []string{
		"record_coverage_state_invalid",
		"record_coverage_reasons_invalid",
		"record_forbidden_visibility_reason",
		"record_incomplete_replies_without_limitation",
		"record_incomplete_range_without_reason",
		"record_unknown_classification_without_reason",
		"record_missing_unsupported_anchor_reason",
		"record_definitive_without_complete_range_coverage",
		"record_definitive_reason_incompatible",
		"record_rename_removal_coverage_inconsistent",
		"record_missing_rename_removal_reason",
		"record_comparison_truncation_reason_invalid",
		"record_head_consistency_reason_missing",
	}
	for _, id := range ids {
		t.Run(id, func(t *testing.T) {
			got := report.FormatDiagnostic(report.DiagnosticInfo{
				Stage: report.DiagnosticStageReportValidation, InvariantID: id, RecordOrdinal: 12,
				Class: report.ClassificationUnknown, Reason: report.ReasonMissingOriginalCommit,
			})
			want := fmt.Sprintf("diagnostic stage=report_validation invariant=%s record=12 class=unknown", id)
			if diagnosticReasonIsSupportedByTest(id) {
				want += " reason=missing_original_commit"
			}
			want += "\n"
			if got != want {
				t.Fatalf("FormatDiagnostic() = %q, want %q", got, want)
			}
		})
	}
}

func TestFormatDiagnosticDropsUntrustedClassAndReason(t *testing.T) {
	got := report.FormatDiagnostic(report.DiagnosticInfo{
		Stage: report.DiagnosticStageReportValidation, InvariantID: "record_coverage_state_invalid",
		RecordOrdinal: 42, Class: report.Classification("attacker-value"), Reason: report.Reason("secret-value"),
	})
	want := "diagnostic stage=report_validation invariant=record_coverage_state_invalid record=42\n"
	if got != want {
		t.Fatalf("FormatDiagnostic() = %q, want %q", got, want)
	}
}

func TestRecordValidationBranchesCarryTypedDiagnostics(t *testing.T) {
	tests := []struct {
		name   string
		id     string
		class  string
		reason string
		mutate func(*testing.T, map[string]any)
	}{
		{
			name: "coverage state invalid", id: "record_coverage_state_invalid", class: "unknown",
			mutate: func(t *testing.T, doc map[string]any) {
				recordCoverage(doc)["reply_enumeration"] = "invalid"
			},
		},
		{
			name: "coverage reasons invalid", id: "record_coverage_reasons_invalid", class: "unknown",
			mutate: func(t *testing.T, doc map[string]any) {
				recordCoverage(doc)["reasons"] = []any{"not_a_reason"}
			},
		},
		{
			name: "forbidden visibility reason", id: "record_forbidden_visibility_reason", class: "unknown", reason: "unknown_visibility",
			mutate: func(t *testing.T, doc map[string]any) {
				recordCoverage(doc)["reasons"] = []any{"unknown_visibility"}
			},
		},
		{
			name: "incomplete replies without limitation", id: "record_incomplete_replies_without_limitation", class: "unknown",
			mutate: func(t *testing.T, doc map[string]any) {
				recordCoverage(doc)["reply_enumeration"] = "partial"
				recordCoverage(doc)["range_evidence"] = "complete"
				recordCoverage(doc)["reasons"] = []any{}
				recordObject(t, doc)["platform_state"].(map[string]any)["author_reply_observed"] = nil
			},
		},
		{
			name: "incomplete range without reason", id: "record_incomplete_range_without_reason", class: "unknown",
			mutate: func(t *testing.T, doc map[string]any) {
				recordCoverage(doc)["range_evidence"] = "partial"
				recordCoverage(doc)["reasons"] = []any{}
			},
		},
		{
			name: "unknown classification without reason", id: "record_unknown_classification_without_reason", class: "unknown",
			mutate: func(t *testing.T, doc map[string]any) {
				recordCoverage(doc)["range_evidence"] = "complete"
				recordCoverage(doc)["reasons"] = []any{}
			},
		},
		{
			name: "missing unsupported anchor reason", id: "record_missing_unsupported_anchor_reason", class: "unknown", reason: "unsupported_anchor_side",
			mutate: func(t *testing.T, doc map[string]any) {
				anchor := recordObject(t, doc)["anchor"].(map[string]any)
				anchor["side"] = "LEFT"
				anchor["start_side"] = "LEFT"
				recordCoverage(doc)["reasons"] = []any{"missing_original_commit"}
			},
		},
		{
			name: "definitive without complete range", id: "record_definitive_without_complete_range_coverage", class: "change_elsewhere_in_file",
			mutate: func(t *testing.T, doc map[string]any) {
				recordCoverage(doc)["range_evidence"] = "partial"
				appendReason(t, recordCoverage(doc), "patch_missing")
			},
		},
		{
			name: "incompatible definitive reason", id: "record_definitive_reason_incompatible", class: "change_elsewhere_in_file", reason: "baseline_unavailable",
			mutate: func(t *testing.T, doc map[string]any) {
				appendReason(t, recordCoverage(doc), "baseline_unavailable")
			},
		},
		{
			name: "rename removal inconsistency", id: "record_rename_removal_coverage_inconsistent", class: "file_renamed",
			mutate: func(t *testing.T, doc map[string]any) {
				provenance(doc)["relation"] = "unknown"
			},
		},
		{
			name: "missing rename removal reason", id: "record_missing_rename_removal_reason", class: "file_renamed", reason: "unsupported_rename",
			mutate: func(t *testing.T, doc map[string]any) {
				recordCoverage(doc)["reasons"] = []any{"baseline_unavailable"}
			},
		},
		{
			name: "invalid comparison truncation reason", id: "record_comparison_truncation_reason_invalid", class: "unknown", reason: "comparison_truncated",
			mutate: func(t *testing.T, doc map[string]any) {
				provenance(doc)["compare_file_list_coverage"] = "not_truncated_observed"
			},
		},
		{
			name: "missing head consistency reason", id: "record_head_consistency_reason_missing", class: "unknown", reason: "head_recheck_failed",
			mutate: func(t *testing.T, doc map[string]any) {
				globalCoverage(doc)["head_consistency"] = "unverified"
				doc["rechecked_head_sha"] = nil
				globalCoverage(doc)["reasons"] = []any{"head_recheck_failed"}
				recordCoverage(doc)["reasons"] = []any{"baseline_unavailable", "identity_conflict", "missing_original_commit"}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var doc map[string]any
			switch test.id {
			case "record_rename_removal_coverage_inconsistent", "record_missing_rename_removal_reason":
				doc = renameDocument(t)
			case "record_definitive_without_complete_range_coverage", "record_definitive_reason_incompatible":
				doc = baseChangedDocument(t)
			case "record_comparison_truncation_reason_invalid":
				doc = missingTruncationDocument(t)
			default:
				doc = partialDocument(t)
			}
			test.mutate(t, doc)
			_, err := report.Decode(encodeDocument(t, doc))
			if err == nil {
				t.Fatal("Decode() succeeded; want record validation failure")
			}
			info, ok := report.DiagnosticFromError(err)
			if !ok {
				t.Fatalf("DiagnosticFromError(%v) did not find typed diagnostic", err)
			}
			if info.Stage != report.DiagnosticStageReportValidation || info.InvariantID != test.id || info.RecordOrdinal != 1 {
				t.Fatalf("DiagnosticFromError() = %+v, want report_validation/%s record=1", info, test.id)
			}
			if test.class != "" && string(info.Class) != test.class {
				t.Fatalf("diagnostic class = %q, want %q", info.Class, test.class)
			}
			if test.reason != "" && string(info.Reason) != test.reason {
				t.Fatalf("diagnostic reason = %q, want %q", info.Reason, test.reason)
			}
			formatted := report.FormatDiagnostic(info)
			if !strings.Contains(formatted, "invariant="+test.id+" record=1") {
				t.Fatalf("FormatDiagnostic() = %q, want invariant and ordinal", formatted)
			}
		})
	}
}

func diagnosticReasonIsSupportedByTest(id string) bool {
	switch id {
	case "record_coverage_reasons_invalid", "record_forbidden_visibility_reason",
		"record_missing_unsupported_anchor_reason", "record_definitive_reason_incompatible",
		"record_rename_removal_coverage_inconsistent", "record_missing_rename_removal_reason",
		"record_comparison_truncation_reason_invalid", "record_head_consistency_reason_missing":
		return true
	default:
		return false
	}
}
