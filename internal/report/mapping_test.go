package report

import (
	"strings"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/app"
	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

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
	if got := records[1].record.Coverage.Reasons; len(got) != 1 || got[0] != ReasonRateLimited {
		t.Fatalf("matched thread reasons = %v, want rate_limited", got)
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
