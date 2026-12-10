package report

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/app"
	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func TestBuildInputFailureExposesAllowlistedDiagnosticAndPreservesSentinel(t *testing.T) {
	_, err := Build(nil, "0.1.0-test", false)
	if !errors.Is(err, ErrBuildNotReportable) {
		t.Fatalf("Build(nil) error = %v, want ErrBuildNotReportable compatibility", err)
	}
	info, ok := DiagnosticFromError(err)
	if !ok || info.Stage != DiagnosticStageReportInput || info.InvariantID != DiagnosticIDReportInputNotReportable ||
		FormatDiagnostic(info) != "diagnostic stage=report_input invariant=report_input_not_reportable\n" {
		t.Fatalf("report input diagnostic = %#v, ok=%v formatted=%q", info, ok, FormatDiagnostic(info))
	}
}

func TestFormatDiagnosticPreservesOrdinalBoundsAndFiltersClassAndReason(t *testing.T) {
	info := DiagnosticInfo{
		Stage: DiagnosticStageReportValidation, InvariantID: DiagnosticIDRecordDefinitiveReasonIncompatible,
		RecordOrdinal: 1000000, Class: Classification("class-canary"), Reason: Reason("reason-canary"),
	}
	got := FormatDiagnostic(info)
	want := "diagnostic stage=report_validation invariant=record_definitive_reason_incompatible record=overflow\n"
	if got != want || strings.Contains(got, "canary") {
		t.Fatalf("diagnostic did not mark overflow or filter fields: got=%q want=%q", got, want)
	}
	info.RecordOrdinal = -5
	if got := FormatDiagnostic(info); !strings.Contains(got, "record=invalid\n") {
		t.Fatalf("diagnostic did not mark invalid ordinal: %q", got)
	}
}

func TestBuildDiagnosticPreservesRecordMappingStageWithoutExposingCause(t *testing.T) {
	cause := errors.New("private-path-and-comment-canary")
	err := withBuildDiagnostic(cause, DiagnosticInfo{
		Stage: DiagnosticStageRecordMapping, InvariantID: DiagnosticIDRecordMappingFailed, RecordOrdinal: 12,
	})
	info, ok := DiagnosticFromError(err)
	if !ok || info.Stage != DiagnosticStageRecordMapping || info.InvariantID != DiagnosticIDRecordMappingFailed ||
		info.RecordOrdinal != 12 || !errors.Is(err, cause) || strings.Contains(FormatDiagnostic(info), "canary") {
		t.Fatalf("record mapping diagnostic failed to preserve safe stage and cause: info=%#v ok=%v err=%v formatted=%q",
			info, ok, err, FormatDiagnostic(info))
	}
}

func TestMapCollectionIssuesScopesNestedFailuresToMatchingThread(t *testing.T) {
	records := []builtRecord{
		{record: Record{ThreadID: Some("THREAD_A"), Coverage: RecordCoverage{Reasons: []Reason{}}}},
		{record: Record{ThreadID: Some("THREAD_B"), Coverage: RecordCoverage{Reasons: []Reason{}}}},
	}
	global := newReasonSet()
	issues := []app.CollectionIssueSummary{{
		Source: "graphql", Code: "rate_limited", Impact: ports.CollectionIssueRecordLimitation,
		Scope: ports.CollectionIssueScopeNested, Count: 1, ThreadID: domain.KnownObservation("THREAD_B"),
	}}
	if err := mapCollectionIssues(records, issues, global); err != nil {
		t.Fatal(err)
	}
	if len(global.values()) != 0 {
		t.Fatalf("record scoped issue became global: %v", global.values())
	}
	if len(records[0].record.Coverage.Reasons) != 0 {
		t.Fatalf("unrelated thread received issue reason: %v", records[0].record.Coverage.Reasons)
	}
	if got := records[1].record.Coverage.Reasons; len(got) != 1 || got[0] != ReasonIncompleteThreads {
		t.Fatalf("matched thread reasons = %v, want incomplete_threads independent of structural evidence", got)
	}
	if !reflect.DeepEqual(records[1].deferredReasons, []Reason{ReasonRateLimited}) {
		t.Fatalf("selected report reasons = %v, want rate_limited", records[1].deferredReasons)
	}
}

func TestMapCollectionIssuesScopesFieldFailuresBySource(t *testing.T) {
	cases := []struct {
		name     string
		source   string
		local    Reason
		deferred Reason
	}{
		{name: "REST field", source: "rest", local: ReasonIncompleteComments, deferred: ReasonInvalidResponse},
		{name: "GraphQL field", source: "graphql", local: ReasonIncompleteThreads, deferred: ReasonPermissionDenied},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			records := []builtRecord{{record: Record{
				ThreadID: Some("THREAD_A"), Coverage: RecordCoverage{Reasons: []Reason{}},
			}}}
			global := newReasonSet()
			issues := []app.CollectionIssueSummary{{
				Source: test.source, Code: string(test.deferred), Impact: ports.CollectionIssueRecordLimitation,
				Scope: ports.CollectionIssueScopeField, Count: 1, ThreadID: domain.KnownObservation("THREAD_A"),
			}}
			if err := mapCollectionIssues(records, issues, global); err != nil {
				t.Fatal(err)
			}
			if len(global.values()) != 0 || !reflect.DeepEqual(records[0].record.Coverage.Reasons, []Reason{test.local}) ||
				!reflect.DeepEqual(records[0].deferredReasons, []Reason{test.deferred}) {
				t.Fatalf("field scope source=%s local=%v deferred=%v global=%v", test.source,
					records[0].record.Coverage.Reasons, records[0].deferredReasons, global.values())
			}
		})
	}
}

func TestMapCollectionIssuesPromotesUnmatchedNestedFailureToGlobal(t *testing.T) {
	records := []builtRecord{{record: Record{ThreadID: Some("THREAD_A"), Coverage: RecordCoverage{Reasons: []Reason{}}}}}
	global := newReasonSet()
	issues := []app.CollectionIssueSummary{{
		Source: "graphql", Code: "permission_denied", Impact: ports.CollectionIssueRecordLimitation,
		Scope: ports.CollectionIssueScopeNested, Count: 1, ThreadID: domain.KnownObservation("THREAD_MISSING"),
	}}
	if err := mapCollectionIssues(records, issues, global); err != nil {
		t.Fatal(err)
	}
	if got := global.values(); len(got) != 1 || got[0] != ReasonPermissionDenied {
		t.Fatalf("unmatched nested issue global reasons = %v, want permission_denied", got)
	}
}

func TestMapCollectionIssuesPromotesDuplicateThreadMatchesToGlobal(t *testing.T) {
	records := []builtRecord{
		{record: Record{ThreadID: Some("THREAD_DUP"), Coverage: RecordCoverage{Reasons: []Reason{}}}},
		{record: Record{ThreadID: Some("THREAD_DUP"), Coverage: RecordCoverage{Reasons: []Reason{}}}},
	}
	global := newReasonSet()
	issues := []app.CollectionIssueSummary{{
		Source: "graphql", Code: "rate_limited", Impact: ports.CollectionIssueRecordLimitation,
		Scope: ports.CollectionIssueScopeNested, Count: 1, ThreadID: domain.KnownObservation("THREAD_DUP"),
	}}
	if err := mapCollectionIssues(records, issues, global); err != nil {
		t.Fatal(err)
	}
	if len(records[0].record.Coverage.Reasons) != 0 || len(records[1].record.Coverage.Reasons) != 0 ||
		!global.has(ReasonRateLimited) {
		t.Fatalf("ambiguous thread scope was assigned to records: local=(%v,%v) global=%v",
			records[0].record.Coverage.Reasons, records[1].record.Coverage.Reasons, global.values())
	}
}

func TestSortBuiltRecordsOrdersNullKeysBeforeKnownKeys(t *testing.T) {
	records := []builtRecord{
		{record: Record{RecordID: "known-path"}, pathKnown: true, path: "a", canonical: []byte("0")},
		{record: Record{RecordID: "missing-path-z"}, canonical: []byte("z")},
		{record: Record{RecordID: "missing-path-a"}, canonical: []byte("a")},
		{record: Record{RecordID: "start-null-z"}, pathKnown: true, path: "a", canonical: []byte("z")},
		{record: Record{RecordID: "start-null-a"}, pathKnown: true, path: "a", canonical: []byte("a")},
		{record: Record{RecordID: "comment-null"}, pathKnown: true, path: "a", startKnown: true, start: 2, canonical: []byte("a")},
		{record: Record{RecordID: "graph-known"}, pathKnown: true, path: "a", startKnown: true, start: 2, graphKnown: true, graphID: "g", canonical: []byte("b")},
		{record: Record{RecordID: "comment-known"}, pathKnown: true, path: "a", startKnown: true, start: 2, commentKnown: true, commentID: "10", canonical: []byte("c")},
	}
	sortBuiltRecords(records)
	want := []string{
		"missing-path-a", "missing-path-z", "known-path", "start-null-a", "start-null-z", "comment-null", "graph-known", "comment-known",
	}
	got := make([]string, len(records))
	for index := range records {
		got[index] = records[index].record.RecordID
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("null-key ordering = %v, want %v", got, want)
	}
}

func TestMapIdentityObservationsPreservesNullAndConflictStates(t *testing.T) {
	largeID := "900719925474099312345678901234567890123456789"
	comment, reasons, err := mapCommentID(domain.KnownObservation(largeID))
	if err != nil || !comment.Known || comment.Value != largeID || len(reasons) != 0 {
		t.Fatalf("large numeric identity = (%#v,%v,%v)", comment, reasons, err)
	}
	missing, _, err := mapCommentID(domain.MissingObservation[string]())
	if err != nil || missing.Known {
		t.Fatalf("missing numeric identity = (%#v,%v), want null", missing, err)
	}
	thread, _, err := mapOpaqueObservation(domain.KnownObservation("THREAD_opaque"))
	if err != nil || !thread.Known || thread.Value != "THREAD_opaque" {
		t.Fatalf("opaque thread identity = (%#v,%v)", thread, err)
	}
	conflictedNode, reasons, err := mapCommentNodeID(
		domain.KnownObservation("REST_NODE"), domain.KnownObservation("GRAPHQL_NODE"))
	if err != nil || conflictedNode.Known || len(reasons) != 1 || reasons[0] != ReasonIdentityConflict {
		t.Fatalf("conflicted node identity = (%#v,%v,%v)", conflictedNode, reasons, err)
	}
	if _, _, err := mapCommentID(domain.KnownObservation("0")); err == nil {
		t.Fatal("zero numeric comment identity was accepted")
	}
}

func TestReconciliationDeferralPreservesOriginAndRequiresIndependentEvidence(t *testing.T) {
	for _, test := range []struct {
		name                 string
		code                 app.IssueCode
		wantReason           Reason
		parentUnknownTrusted bool
		evidenceIndependent  bool
		wantDeferred         bool
	}{
		{name: "parent unknown with independent evidence", code: app.IssueParentUnknown,
			wantReason: ReasonUnmatchedComment, parentUnknownTrusted: true, evidenceIndependent: true, wantDeferred: true},
		{name: "parent unknown without independent evidence", code: app.IssueParentUnknown,
			wantReason: ReasonUnmatchedComment, evidenceIndependent: true},
		{name: "root parent conflict remains structural", code: app.IssueParentConflict,
			wantReason: ReasonIdentityConflict, evidenceIndependent: true},
		{name: "root identity conflict remains structural", code: app.IssueIdentityConflict,
			wantReason: ReasonIdentityConflict, evidenceIndependent: true},
		{name: "anchor conflict remains structural", code: app.IssueAnchorConflict,
			wantReason: ReasonIdentityConflict, evidenceIndependent: true},
		{name: "author or chronology observation conflict", code: app.IssueObservationConflict,
			wantReason: ReasonIdentityConflict, evidenceIndependent: true, wantDeferred: true},
		{name: "observation conflict without independent evidence", code: app.IssueObservationConflict,
			wantReason: ReasonIdentityConflict},
		{name: "reply identity conflict", code: app.IssueReplyIdentityConflict,
			wantReason: ReasonIdentityConflict, evidenceIndependent: true, wantDeferred: true},
		{name: "unavailable reply identity with independent evidence", code: app.IssueReplyIdentityEvidenceUnknown,
			wantReason: ReasonIdentityConflict, evidenceIndependent: true, wantDeferred: true},
		{name: "unavailable reply identity without independent evidence", code: app.IssueReplyIdentityEvidenceUnknown,
			wantReason: ReasonIdentityConflict},
		{name: "unavailable root identity remains structural", code: app.IssueIdentityEvidenceUnknown,
			wantReason: ReasonIdentityConflict, evidenceIndependent: true},
		{name: "reply parent conflict", code: app.IssueReplyParentConflict,
			wantReason: ReasonIdentityConflict, evidenceIndependent: true, wantDeferred: true},
		{name: "parent cycle", code: app.IssueParentCycle,
			wantReason: ReasonIdentityConflict, evidenceIndependent: true},
		{name: "cross-thread parent", code: app.IssueCrossThreadParent,
			wantReason: ReasonUnmatchedComment, evidenceIndependent: true},
		{name: "unmatched root remains record identity issue", code: app.IssueUnmatchedRESTRoot,
			wantReason: ReasonUnmatchedComment, evidenceIndependent: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			reason, ok := reconciliationIssueReason(test.code)
			if !ok || reason != test.wantReason {
				t.Fatalf("issue mapping = (%q,%v), want (%q,true)", reason, ok, test.wantReason)
			}
			if got := shouldDeferReconciliationIssue(test.code, test.parentUnknownTrusted, test.evidenceIndependent); got != test.wantDeferred {
				t.Fatalf("origin/evidence deferral = %v, want %v", got, test.wantDeferred)
			}
			if shouldDeferReconciliationIssue(test.code, false, false) {
				t.Fatal("an ineligible record deferred a reconciliation reason")
			}
		})
	}
}

func TestUnmaterializedReconciliationDoesNotTreatDuplicateRecordIssueCountsAsGlobal(t *testing.T) {
	reasons := newReasonSet()
	if err := addUnmaterializedReconciliationReasons(reasons,
		[]app.Issue{{Code: app.IssueParentUnknown, Count: 2}}, app.Counts{}); err != nil {
		t.Fatal(err)
	}
	if len(reasons.values()) != 0 {
		t.Fatalf("multiple parent observations on one materialized record became global: %v", reasons.values())
	}
}

func TestUnmaterializedReconciliationUsesExplicitGlobalCountsAlongsideLocalIssue(t *testing.T) {
	reasons := newReasonSet()
	counts := app.Counts{UnaccountedLogicalObservations: 1, UnmaterializedConflictObservations: 2}
	if err := addUnmaterializedReconciliationReasons(reasons,
		[]app.Issue{{Code: app.IssueParentUnknown, Count: 2}, {Code: app.IssueIdentityConflict, Count: 3}}, counts); err != nil {
		t.Fatal(err)
	}
	want := []Reason{ReasonIdentityConflict, ReasonUnmatchedComment}
	if !reflect.DeepEqual(reasons.values(), want) {
		t.Fatalf("global reasons = %v, want explicit unmaterialized counts %v", reasons.values(), want)
	}
}

func TestAssignRecordIDsKeepsDuplicateLogicalObservationsUniqueAndStable(t *testing.T) {
	newRecords := func() []builtRecord {
		return []builtRecord{
			{record: Record{ThreadID: Some("THREAD_same"), Coverage: RecordCoverage{Reasons: []Reason{}}}},
			{record: Record{ThreadID: Some("THREAD_same"), Coverage: RecordCoverage{Reasons: []Reason{}}}},
			{record: Record{ThreadID: Some("THREAD_other"), Coverage: RecordCoverage{Reasons: []Reason{}}}},
		}
	}
	first := newRecords()
	if err := assignRecordIDs(first); err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]struct{}, len(first))
	for _, record := range first {
		if record.record.RecordID == "" {
			t.Fatal("empty record ID")
		}
		if _, ok := seen[record.record.RecordID]; ok {
			t.Fatalf("duplicate record ID %q", record.record.RecordID)
		}
		seen[record.record.RecordID] = struct{}{}
	}
	second := newRecords()
	second[0], second[1] = second[1], second[0]
	if err := assignRecordIDs(second); err != nil {
		t.Fatal(err)
	}
	firstIDs := []string{first[0].record.RecordID, first[1].record.RecordID, first[2].record.RecordID}
	secondIDs := []string{second[0].record.RecordID, second[1].record.RecordID, second[2].record.RecordID}
	if firstIDs[0] != secondIDs[0] || firstIDs[1] != secondIDs[1] || firstIDs[2] != secondIDs[2] {
		t.Fatalf("record IDs changed with equivalent source order: %v vs %v", firstIDs, secondIDs)
	}
}

func TestMapEvidencePreservesDomainClassificationMatrix(t *testing.T) {
	for _, test := range []struct {
		name        string
		input       func(*testing.T) domain.CorrelationInput
		class       Classification
		patch       PatchVerification
		fileChanged Nullable[bool]
		direct      Nullable[bool]
		adjacent    Nullable[bool]
		arraysKnown bool
	}{
		{
			name: "range overlap", input: func(t *testing.T) domain.CorrelationInput {
				input := reportEvidenceInput(t)
				input.HeadFile.LineCount = domain.KnownObservation[int64](35)
				input.Patch = reportEvidencePatch(t, domain.PatchLineReconstructionVerified,
					[]domain.LineRange{{Start: 23, End: 27}}, nil)
				return input
			}, class: ClassificationRangeOverlap, patch: PatchLineReconstructionVerified,
			fileChanged: Some(true), direct: Some(true), adjacent: Some(false), arraysKnown: true,
		},
		{
			name: "adjacent insertion", input: func(t *testing.T) domain.CorrelationInput {
				input := reportEvidenceInput(t)
				input.HeadFile.LineCount = domain.KnownObservation[int64](41)
				input.Patch = reportEvidencePatch(t, domain.PatchLineReconstructionVerified, nil, []int{25})
				return input
			}, class: ClassificationAdjacentInsert, patch: PatchLineReconstructionVerified,
			fileChanged: Some(true), direct: Some(false), adjacent: Some(true), arraysKnown: true,
		},
		{
			name: "change elsewhere", input: func(t *testing.T) domain.CorrelationInput {
				input := reportEvidenceInput(t)
				input.HeadFile.LineCount = domain.KnownObservation[int64](37)
				input.Patch = reportEvidencePatch(t, domain.PatchLineReconstructionVerified,
					[]domain.LineRange{{Start: 1, End: 3}}, nil)
				return input
			}, class: ClassificationChangeElsewhere, patch: PatchLineReconstructionVerified,
			fileChanged: Some(true), direct: Some(false), adjacent: Some(false), arraysKnown: true,
		},
		{
			name: "identical bytes", input: func(t *testing.T) domain.CorrelationInput {
				input := reportEvidenceInput(t)
				original := input.Relationship.OriginalCommit.Value
				input.Relationship = domain.CommitRelationship{
					Kind: domain.CommitRelationIdentical, OriginalCommit: domain.KnownObservation(original),
					HeadCommit: domain.KnownObservation(original),
				}
				input.HeadFile.Commit = domain.KnownObservation(original)
				input.HeadFile.Blob = input.OriginalFile.Blob
				input.Patch = reportEvidencePatch(t, domain.PatchIdenticalBytesVerified, nil, nil)
				return input
			}, class: ClassificationFileUnchanged, patch: PatchIdenticalBytesVerified,
			fileChanged: Some(false), direct: Some(false), adjacent: Some(false), arraysKnown: true,
		},
		{
			name: "confirmed removal", input: func(t *testing.T) domain.CorrelationInput {
				input := reportEvidenceInput(t)
				input.HeadFile = domain.ImmutableFileObservation{
					Commit: input.Relationship.HeadCommit, Path: input.Anchor.Path,
					Identity: domain.EndpointIdentityPathAbsent, Text: domain.EndpointTextUnknown,
				}
				input.ComparisonFile = domain.FileComparisonObservation{
					Status: domain.KnownObservation(domain.ComparisonFileChangeRemoved), OriginalPath: input.Anchor.Path,
				}
				input.Patch, _ = domain.NewPatchResult(domain.PatchNotApplicable, nil, domain.ReasonFileRemoved)
				return input
			}, class: ClassificationFileRemoved, patch: PatchNotApplicable,
			fileChanged: Some(true), arraysKnown: false,
		},
		{
			name: "confirmed rename", input: func(t *testing.T) domain.CorrelationInput {
				input := reportEvidenceInput(t)
				input.HeadFile = domain.ImmutableFileObservation{
					Commit: input.Relationship.HeadCommit, Path: input.Anchor.Path,
					Identity: domain.EndpointIdentityPathAbsent, Text: domain.EndpointTextUnknown,
				}
				destination, err := domain.NewRepoPath("src/renamed.go")
				if err != nil {
					t.Fatal(err)
				}
				input.ComparisonFile = domain.FileComparisonObservation{
					Status: domain.KnownObservation(domain.ComparisonFileChangeRenamed), OriginalPath: input.Anchor.Path,
					DestinationPath: domain.KnownObservation(destination),
				}
				input.DestinationFile = domain.ImmutableFileObservation{
					Commit: input.Relationship.HeadCommit, Path: domain.KnownObservation(destination),
					Identity: domain.EndpointIdentityRegularFile, Text: domain.EndpointTextUnsupported,
					Blob: input.OriginalFile.Blob,
				}
				input.Patch, _ = domain.NewPatchResult(domain.PatchNotApplicable, nil, domain.ReasonUnsupportedRename)
				return input
			}, class: ClassificationFileRenamed, patch: PatchNotApplicable,
			fileChanged: Some(true), arraysKnown: false,
		},
		{
			name: "independent file change with unknown range", input: func(t *testing.T) domain.CorrelationInput {
				input := reportEvidenceInput(t)
				input.Anchor.Side = domain.KnownObservation(domain.SideLeft)
				input.Anchor.StartSide = domain.KnownObservation(domain.SideLeft)
				input.Patch = reportEvidencePatch(t, domain.PatchLineReconstructionVerified,
					[]domain.LineRange{{Start: 23, End: 27}}, nil)
				return input
			}, class: ClassificationUnknown, patch: PatchLineReconstructionVerified,
			fileChanged: Some(true), arraysKnown: false,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := domain.Correlate(test.input(t))
			mapped, err := mapEvidence(got)
			if err != nil {
				t.Fatal(err)
			}
			if mapped.Classification != test.class || mapped.PatchVerification != test.patch ||
				mapped.FileChanged != test.fileChanged || mapped.DirectOverlap != test.direct || mapped.AdjacentInsertion != test.adjacent {
				t.Fatalf("mapped evidence = %#v", mapped)
			}
			if mapped.NearestChangedOldLines.Known != test.arraysKnown || mapped.ChangedOldRanges.Known != test.arraysKnown ||
				mapped.InsertionBoundaries.Known != test.arraysKnown {
				t.Fatalf("nullable evidence arrays = nearest:%t changed:%t boundaries:%t, want known=%t",
					mapped.NearestChangedOldLines.Known, mapped.ChangedOldRanges.Known,
					mapped.InsertionBoundaries.Known, test.arraysKnown)
			}
			if test.arraysKnown && (mapped.NearestChangedOldLines.Value == nil || mapped.ChangedOldRanges.Value == nil ||
				mapped.InsertionBoundaries.Value == nil) {
				t.Fatal("known evidence arrays must be non-nil, including known-empty arrays")
			}
		})
	}
}

func TestMapEvidenceHandlesComparisonTruncationAtSelectedEvidenceScope(t *testing.T) {
	complete := reportEvidenceInput(t)
	complete.ComparisonFiles = domain.ComparisonFileListPotentiallyTruncated
	complete.HeadFile.LineCount = domain.KnownObservation[int64](35)
	complete.Patch = reportEvidencePatch(t, domain.PatchLineReconstructionVerified,
		[]domain.LineRange{{Start: 23, End: 27}}, nil)
	completeMapped, err := mapEvidence(domain.Correlate(complete))
	if err != nil {
		t.Fatal(err)
	}
	if completeMapped.Classification != ClassificationRangeOverlap || completeMapped.ChangedOldRanges.Known == false {
		t.Fatalf("complete selected evidence was weakened by truncated listing: %#v", completeMapped)
	}

	missing := reportEvidenceInput(t)
	missing.HeadFile = domain.ImmutableFileObservation{
		Commit: missing.Relationship.HeadCommit, Path: missing.Anchor.Path,
		Identity: domain.EndpointIdentityPathAbsent, Text: domain.EndpointTextUnknown,
	}
	missing.ComparisonFiles = domain.ComparisonFileListPotentiallyTruncated
	missingMapped, err := mapEvidence(domain.Correlate(missing))
	if err != nil {
		t.Fatal(err)
	}
	if missingMapped.Classification != ClassificationUnknown {
		t.Fatalf("missing selected evidence classification = %q, want unknown", missingMapped.Classification)
	}
}

func TestMapProvenanceUsesConservativeRelationAndVerifiedBlobs(t *testing.T) {
	head, err := domain.ParseSHA(strings.Repeat("b", 40))
	if err != nil {
		t.Fatal(err)
	}
	oldBlob, err := domain.ParseSHA(strings.Repeat("c", 40))
	if err != nil {
		t.Fatal(err)
	}
	headBlob, err := domain.ParseSHA(strings.Repeat("d", 40))
	if err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 12, 3, 10, 0, 3, 0, time.UTC)

	identical := app.ComparisonSummary{
		Relationship:     domain.CommitRelationship{Kind: domain.CommitRelationIdentical},
		FileListCoverage: domain.ComparisonFileListUnknown,
	}
	provenance, err := mapProvenance(app.LogicalReviewRecord{}, identical,
		app.FileEvidenceSummary{}, app.FileEvidenceSummary{}, app.FileEvidenceSummary{}, head, domain.Evidence{}, when)
	if err != nil {
		t.Fatal(err)
	}
	if provenance.Relation != RelationIdentical || provenance.CompareFileListCoverage != CompareNotApplicable ||
		provenance.OldBlob.Known || provenance.HeadBlob.Known || len(provenance.Sources) != 1 ||
		provenance.Sources[0] != SourceRESTPR {
		t.Fatalf("identical commits without a comparison call produced provenance %#v", provenance)
	}

	input := reportEvidenceInput(t)
	input.HeadFile = domain.ImmutableFileObservation{
		Commit: input.Relationship.HeadCommit, Path: input.Anchor.Path,
		Identity: domain.EndpointIdentityPathAbsent, Text: domain.EndpointTextUnknown,
	}
	destinationPath, err := domain.NewRepoPath("src/renamed.go")
	if err != nil {
		t.Fatal(err)
	}
	input.ComparisonFile = domain.FileComparisonObservation{
		Status: domain.KnownObservation(domain.ComparisonFileChangeRenamed), OriginalPath: input.Anchor.Path,
		DestinationPath: domain.KnownObservation(destinationPath),
	}
	input.DestinationFile = domain.ImmutableFileObservation{
		Commit: input.Relationship.HeadCommit, Path: domain.KnownObservation(destinationPath),
		Identity: domain.EndpointIdentityRegularFile, Text: domain.EndpointTextUnsupported,
		Blob: domain.KnownObservation(headBlob),
	}
	input.Patch, _ = domain.NewPatchResult(domain.PatchNotApplicable, nil, domain.ReasonUnsupportedRename)
	evidence := domain.Correlate(input)
	originalFile := app.FileEvidenceSummary{
		Observation: domain.ImmutableFileObservation{Blob: domain.KnownObservation(oldBlob)},
		Provenance: ports.BlobProvenance{
			Provider: ports.BlobProviderGitHub, CommitSource: ports.BlobEndpointGitCommit,
			TreeSource: ports.BlobEndpointGitTree, ContentSource: ports.BlobEndpointGitBlob,
		},
	}
	destinationFile := app.FileEvidenceSummary{
		Observation: domain.ImmutableFileObservation{Blob: domain.KnownObservation(headBlob)},
		Provenance: ports.BlobProvenance{Provider: ports.BlobProviderGitHub,
			ContentSource: ports.BlobEndpointRepositoryContents},
	}
	comparison := app.ComparisonSummary{
		Relationship:     domain.CommitRelationship{Kind: domain.CommitRelationAncestor},
		FileListCoverage: domain.ComparisonFileListNotTruncated,
		SelectedMetadata: app.ComparisonMetadataSummary{BlobSHA: domain.KnownObservation(oldBlob)},
	}
	provenance, err = mapProvenance(app.LogicalReviewRecord{}, comparison, originalFile,
		app.FileEvidenceSummary{}, destinationFile, head, evidence, when)
	if err != nil {
		t.Fatal(err)
	}
	if !provenance.OldBlob.Known || provenance.OldBlob.Value != oldBlob.String() ||
		!provenance.HeadBlob.Known || provenance.HeadBlob.Value != headBlob.String() {
		t.Fatalf("rename provenance did not use independently verified old/destination blobs: %#v", provenance)
	}
	if !hasProvenanceSource(provenance.Sources, SourceRESTCompare) || !hasProvenanceSource(provenance.Sources, SourceRESTGitCommit) ||
		!hasProvenanceSource(provenance.Sources, SourceRESTGitTree) || !hasProvenanceSource(provenance.Sources, SourceRESTGitBlob) ||
		!hasProvenanceSource(provenance.Sources, SourceRESTContents) {
		t.Fatalf("acquisition source attribution omitted observed endpoints: %v", provenance.Sources)
	}
}

func TestMapProvenanceDoesNotClaimCompareSourceFromUnadmittedFailure(t *testing.T) {
	head, err := domain.ParseSHA(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	comparison := app.ComparisonSummary{
		AcquisitionError: ports.ComparisonFailureTransientTransport,
		FileListCoverage: domain.ComparisonFileListUnknown,
	}
	got, err := mapProvenance(app.LogicalReviewRecord{}, comparison,
		app.FileEvidenceSummary{}, app.FileEvidenceSummary{}, app.FileEvidenceSummary{}, head, domain.Evidence{},
		time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Sources) != 1 || got.Sources[0] != SourceRESTPR {
		t.Fatalf("failed comparison without response evidence claimed sources %v", got.Sources)
	}
}

func TestBlobFailureReasonsDistinguishUnsupportedObjectFromText(t *testing.T) {
	if got := blobFailureReasons(ports.BlobFailureUnsupportedObjectType); len(got) != 1 || got[0] != ReasonUnsupportedFileType {
		t.Fatalf("unsupported object type reason = %v, want unsupported_file_type", got)
	}
	if got := blobFailureReasons(ports.BlobFailureUnsupportedTextEncoding); len(got) != 1 || got[0] != ReasonBinaryOrUnsupportedEncoding {
		t.Fatalf("unsupported text encoding reason = %v, want binary_or_unsupported_encoding", got)
	}
}

func hasProvenanceSource(sources []Source, expected Source) bool {
	for _, source := range sources {
		if source == expected {
			return true
		}
	}
	return false
}

func reportEvidenceInput(t *testing.T) domain.CorrelationInput {
	t.Helper()
	originalCommit, err := domain.ParseSHA(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	headCommit, err := domain.ParseSHA(strings.Repeat("b", 40))
	if err != nil {
		t.Fatal(err)
	}
	oldBlob, err := domain.ParseSHA(strings.Repeat("c", 40))
	if err != nil {
		t.Fatal(err)
	}
	headBlob, err := domain.ParseSHA(strings.Repeat("d", 40))
	if err != nil {
		t.Fatal(err)
	}
	path, err := domain.NewRepoPath("src/feature.go")
	if err != nil {
		t.Fatal(err)
	}
	anchorRange, err := domain.NewLineRange(20, 25)
	if err != nil {
		t.Fatal(err)
	}
	return domain.CorrelationInput{
		Anchor: domain.ReconciledAnchor{
			OriginalCommit: domain.KnownObservation(originalCommit), CommentCommit: domain.KnownObservation(originalCommit),
			Path: domain.KnownObservation(path), Side: domain.KnownObservation(domain.SideRight),
			StartSide: domain.KnownObservation(domain.SideRight), Subject: domain.KnownObservation(domain.SubjectLine),
			Range: domain.KnownObservation(anchorRange), StructuralEligible: true,
			ProvenanceConsistent: true, IdentityTrusted: true,
		},
		Relationship: domain.CommitRelationship{
			Kind: domain.CommitRelationAncestor, OriginalCommit: domain.KnownObservation(originalCommit),
			HeadCommit: domain.KnownObservation(headCommit),
		},
		OriginalFile: domain.ImmutableFileObservation{
			Commit: domain.KnownObservation(originalCommit), Path: domain.KnownObservation(path),
			Identity: domain.EndpointIdentityRegularFile, Text: domain.EndpointTextSupported,
			Blob: domain.KnownObservation(oldBlob), LineCount: domain.KnownObservation[int64](40),
		},
		HeadFile: domain.ImmutableFileObservation{
			Commit: domain.KnownObservation(headCommit), Path: domain.KnownObservation(path),
			Identity: domain.EndpointIdentityRegularFile, Text: domain.EndpointTextSupported,
			Blob: domain.KnownObservation(headBlob), LineCount: domain.KnownObservation[int64](40),
		},
		ComparisonFiles: domain.ComparisonFileListNotTruncated,
	}
}

func reportEvidencePatch(t *testing.T, verification domain.PatchVerification,
	removed []domain.LineRange, insertions []int) domain.PatchResult {
	t.Helper()
	facts, err := domain.NewVerifiedPatch(verification, removed, insertions)
	if err != nil {
		t.Fatal(err)
	}
	result, err := domain.NewPatchResult(verification, &facts, domain.ReasonNone)
	if err != nil {
		t.Fatal(err)
	}
	return result
}
