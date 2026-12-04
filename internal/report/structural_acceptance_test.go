package report

import (
	"reflect"
	"strings"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/app"
	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func TestBuildMapsConfirmedRenameFromCoordinatorAndStrictRoundTrip(t *testing.T) {
	original, head, oldPath := structuralTestIdentity(t)
	destination := structuralTestPath(t, "src/new.go")
	oldContent, destinationContent := []byte("old name\n"), []byte("new name\n")
	fixture := &buildTestStructuralFixture{
		original: original, headSHA: head, path: oldPath,
		fileListCoverage:  ports.ComparisonFileListNotTruncatedObserved,
		comparisonRowsSet: true,
		comparisonRows: []ports.ComparisonFileObservation{structuralComparisonRow(
			destination, domain.KnownObservation(oldPath), ports.ComparisonFileStatusRenamed,
			domain.MissingObservation[string](), domain.KnownObservation(testGitBlobSHA(destinationContent)))},
		fileVersionsSet: true,
		fileVersions: []buildTestFileVersionFixture{
			newBuildTestRegularVersionFixture(original, oldPath, oldContent),
			newBuildTestAbsentVersionFixture(head, oldPath),
			newBuildTestRegularVersionFixture(head, destination, destinationContent),
		},
	}
	execution := buildTestExecutionWithOptions(t, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(false), line: 2, anchorPath: &oldPath, evidence: fixture,
	}}, buildTestFinalOptions{})
	defer execution.finalized.Release()
	if !execution.finalized.Reportable() || execution.finalized.Outcome() == app.AttemptFatal {
		t.Fatalf("confirmed rename fixture was not reportable: outcome=%v diagnostics=%#v",
			execution.finalized.Outcome(), execution.finalized.Diagnostics())
	}
	reportValue, encoded := buildAndRoundTripStructuralReport(t, execution.finalized)
	if reportValue.Coverage.ReportStatus != ReportPartial || len(reportValue.Records) != 1 {
		t.Fatalf("rename report status/records = %q/%d", reportValue.Coverage.ReportStatus, len(reportValue.Records))
	}
	record := reportValue.Records[0]
	if record.Evidence.Classification != ClassificationFileRenamed || record.Evidence.FileChanged != Some(true) ||
		record.Evidence.DirectOverlap.Known || record.Evidence.NearestChangedOldLineDistance.Known ||
		record.Evidence.NearestChangedOldLines.Known || record.Evidence.ChangedOldRanges.Known ||
		record.Evidence.InsertionBoundaries.Known || record.Evidence.AdjacentInsertion.Known ||
		record.Evidence.PatchVerification != PatchNotApplicable || record.Coverage.RangeEvidence != CoveragePartial ||
		!containsReason(record.Coverage.Reasons, ReasonUnsupportedRename) ||
		!record.Provenance.OldBlob.Known || !record.Provenance.HeadBlob.Known ||
		record.Provenance.OldBlob.Value != testGitBlobSHA(oldContent).String() ||
		record.Provenance.HeadBlob.Value != testGitBlobSHA(destinationContent).String() ||
		record.Provenance.Relation != RelationAncestor ||
		containsReason(record.Coverage.Reasons, ReasonFileRemoved) ||
		!hasProvenanceSource(record.Provenance.Sources, SourceRESTCompare) ||
		!hasProvenanceSource(record.Provenance.Sources, SourceRESTGitCommit) ||
		!hasProvenanceSource(record.Provenance.Sources, SourceRESTGitTree) ||
		!hasProvenanceSource(record.Provenance.Sources, SourceRESTGitBlob) {
		t.Fatalf("confirmed rename evidence, reasons, or provenance = %#v", record)
	}
	if len(encoded) == 0 {
		t.Fatal("rename report did not produce JSON")
	}
}

func TestBuildMapsConfirmedRemovalOnlyFromVerifiedTreeAbsence(t *testing.T) {
	original, head, path := structuralTestIdentity(t)
	oldContent := []byte("removed file\n")
	fixture := &buildTestStructuralFixture{
		original: original, headSHA: head, path: path,
		fileListCoverage:  ports.ComparisonFileListNotTruncatedObserved,
		comparisonRowsSet: true,
		comparisonRows: []ports.ComparisonFileObservation{structuralComparisonRow(
			path, domain.MissingObservation[domain.RepoPath](), ports.ComparisonFileStatusRemoved,
			domain.MissingObservation[string](), domain.MissingObservation[domain.SHA]())},
		fileVersionsSet: true,
		fileVersions: []buildTestFileVersionFixture{
			newBuildTestRegularVersionFixture(original, path, oldContent),
			newBuildTestAbsentVersionFixture(head, path),
		},
	}
	execution := buildTestExecutionWithOptions(t, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(false), line: 2, anchorPath: &path, evidence: fixture,
	}}, buildTestFinalOptions{})
	defer execution.finalized.Release()
	reportValue, _ := buildAndRoundTripStructuralReport(t, execution.finalized)
	record := reportValue.Records[0]
	if reportValue.Coverage.ReportStatus != ReportPartial || record.Evidence.Classification != ClassificationFileRemoved ||
		record.Evidence.FileChanged != Some(true) || record.Evidence.DirectOverlap.Known ||
		record.Evidence.NearestChangedOldLineDistance.Known || record.Evidence.NearestChangedOldLines.Known ||
		record.Evidence.ChangedOldRanges.Known || record.Evidence.InsertionBoundaries.Known ||
		record.Evidence.AdjacentInsertion.Known || record.Evidence.PatchVerification != PatchNotApplicable ||
		record.Coverage.RangeEvidence != CoveragePartial || !containsReason(record.Coverage.Reasons, ReasonFileRemoved) ||
		!record.Provenance.OldBlob.Known || record.Provenance.OldBlob.Value != testGitBlobSHA(oldContent).String() ||
		record.Provenance.HeadBlob.Known || record.Provenance.Relation != RelationAncestor ||
		!hasProvenanceSource(record.Provenance.Sources, SourceRESTCompare) ||
		!hasProvenanceSource(record.Provenance.Sources, SourceRESTGitTree) {
		t.Fatalf("confirmed removal evidence, reasons, or provenance = %#v", record)
	}

	for _, test := range []struct {
		name    string
		failure ports.BlobFailureKind
	}{
		{name: "generic unavailable response", failure: ports.BlobFailureSource},
		{name: "path absent without retained immutable-tree evidence", failure: ports.BlobFailurePathAbsent},
	} {
		t.Run(test.name, func(t *testing.T) {
			unverified := *fixture
			unverified.fileVersions = []buildTestFileVersionFixture{
				newBuildTestRegularVersionFixture(original, path, oldContent),
				{commit: head, path: path, withoutVersion: true, failure: test.failure},
			}
			unverified.comparison = nil
			result := buildTestFinalizedResult(t, []buildTestRow{{
				commentID: "43", resolved: domain.KnownObservation(false), line: 2, anchorPath: &path, evidence: &unverified,
			}})
			defer result.Release()
			got, err := Build(result, "0.1.0-test", false)
			if err != nil {
				t.Fatal(err)
			}
			if got.Records[0].Evidence.Classification == ClassificationFileRemoved ||
				containsReason(got.Records[0].Coverage.Reasons, ReasonFileRemoved) {
				t.Fatalf("unverified absence was reported as removal: %#v", got.Records[0])
			}
			assertBuildReportRoundTrip(t, got)
		})
	}
}

func TestBuildStructuralUnknownMatrixThroughCoordinator(t *testing.T) {
	original, head, path := structuralTestIdentity(t)
	headContent := []byte("before\nnew\nafter\n")
	oldContent := []byte("before\nold\nafter\n")
	patchBytes := "@@ -2 +2 @@\n-old\n+new\n"
	otherBase := structuralTestSHA(t, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	regular := func() *buildTestStructuralFixture {
		return structuralModifiedFixture(original, head, path, oldContent, headContent, patchBytes)
	}
	unsupportedSideRow := structuralTestRow(path, 2)
	unsupportedSideRow.anchorOverride = structuralAnchorOverride(original, head, path, 2,
		domain.UnsupportedObservation[domain.Side](), domain.UnsupportedObservation[domain.Side](),
		domain.KnownObservation(domain.SubjectLine), domain.KnownObservation(structuralTestRange(t, 2)))
	unsupportedSideRow.threadAnchor = &buildTestThreadAnchorFixture{
		path: domain.KnownObservation(path), subjectType: domain.KnownObservation("LINE"),
		diffSide: domain.KnownObservation("CENTER"), startDiffSide: domain.KnownObservation("CENTER"),
		originalLine: domain.KnownObservation[int64](2), originalStartLine: domain.KnownObservation[int64](2),
	}
	unsupportedSubjectRow := structuralTestRow(path, 2)
	unsupportedSubjectRow.anchorOverride = structuralAnchorOverride(original, head, path, 2,
		domain.KnownObservation(domain.SideRight), domain.KnownObservation(domain.SideRight),
		domain.UnsupportedObservation[domain.SubjectType](), domain.KnownObservation(structuralTestRange(t, 2)))
	unsupportedSubjectRow.threadAnchor = &buildTestThreadAnchorFixture{
		path: domain.KnownObservation(path), subjectType: domain.KnownObservation("COMMENT"),
		diffSide: domain.KnownObservation("RIGHT"), startDiffSide: domain.KnownObservation("RIGHT"),
		originalLine: domain.KnownObservation[int64](2), originalStartLine: domain.KnownObservation[int64](2),
	}
	invalidRangeRow := structuralTestRow(path, 2)
	invalidRangeRow.anchorOverride = structuralAnchorOverride(original, head, path, 2,
		domain.KnownObservation(domain.SideRight), domain.KnownObservation(domain.SideRight),
		domain.KnownObservation(domain.SubjectLine), domain.InvalidObservation[domain.LineRange]())

	missingPatch := regular()
	missingPatch.comparisonRowsSet = true
	missingPatch.comparisonRows = []ports.ComparisonFileObservation{structuralComparisonRow(
		path, domain.MissingObservation[domain.RepoPath](), ports.ComparisonFileStatusModified,
		domain.MissingObservation[string](), domain.KnownObservation(testGitBlobSHA(headContent)))}
	patchMismatch := structuralModifiedFixture(original, head, path, oldContent, headContent,
		"@@ -2 +2 @@\n-old\n+wrong\n")
	patchMismatch.changes = 2
	patchMismatch.additions = 1
	patchMismatch.deletions = 1
	diverged := regular()
	diverged.comparison = &buildTestComparisonMetadata{
		returnedBase: domain.KnownObservation(original), mergeBase: domain.KnownObservation(original),
		status: domain.KnownObservation(ports.ComparisonStatusDiverged), ahead: domain.KnownObservation[int64](1),
		behind: domain.KnownObservation[int64](1), relationship: ports.VerifiedRelationshipUnknown,
		filePresence: domain.KnownObservation(ports.ComparisonFilesPresent),
	}
	unverifiedAncestry := regular()
	unverifiedAncestry.comparison = &buildTestComparisonMetadata{
		returnedBase: domain.KnownObservation(original), mergeBase: domain.KnownObservation(otherBase),
		status: domain.KnownObservation(ports.ComparisonStatusAhead), ahead: domain.KnownObservation[int64](1),
		behind: domain.KnownObservation[int64](0), relationship: ports.VerifiedRelationshipUnknown,
		filePresence: domain.KnownObservation(ports.ComparisonFilesPresent),
	}
	unsupportedObject := regular()
	unsupportedObject.fileVersionsSet = true
	objectVersion := newBuildTestRegularVersionFixture(head, path, headContent)
	objectVersion.identityState = ports.FileIdentityUnsupportedObject
	objectVersion.contentState = ports.FileContentUnavailable
	objectVersion.observations.expectedBlob = domain.MissingObservation[domain.SHA]()
	objectVersion.observations.returnedBlob = domain.MissingObservation[domain.SHA]()
	objectVersion.observations.verifiedBlob = domain.MissingObservation[domain.SHA]()
	objectVersion.observations.reportedSize = domain.MissingObservation[int64]()
	objectVersion.observations.decodedSize = domain.MissingObservation[int64]()
	objectVersion.observations.lineCount = domain.MissingObservation[int64]()
	objectVersion.observations.trailingNewline = domain.MissingObservation[bool]()
	objectVersion.observations.terminal = domain.KnownObservation(ports.FileTreeEntry{
		PathSegment: "main.go", Mode: ports.GitFileModeSymlink, Type: ports.GitObjectTypeBlob,
		ObjectSHA: testGitBlobSHA(headContent),
	})
	unsupportedObject.fileVersions = []buildTestFileVersionFixture{
		newBuildTestRegularVersionFixture(original, path, oldContent), objectVersion,
	}
	unsupportedText := regular()
	unsupportedText.fileVersionsSet = true
	textVersion := newBuildTestRegularVersionFixture(head, path, headContent)
	textVersion.contentState = ports.FileContentVerifiedUnsupportedText
	unsupportedText.fileVersions = []buildTestFileVersionFixture{
		newBuildTestRegularVersionFixture(original, path, oldContent), textVersion,
	}
	missingOriginal := regular()
	missingOriginal.fileVersionsSet = true
	missingOriginal.fileVersions = []buildTestFileVersionFixture{
		{commit: original, path: path, withoutVersion: true, failure: ports.BlobFailurePathAbsent},
		newBuildTestRegularVersionFixture(head, path, headContent),
	}
	unavailableOriginal := regular()
	unavailableOriginal.fileVersionsSet = true
	unavailableOriginal.fileVersions = []buildTestFileVersionFixture{
		{commit: original, path: path, withoutVersion: true, failure: ports.BlobFailureTransport},
		newBuildTestRegularVersionFixture(head, path, headContent),
	}
	unavailableHead := regular()
	unavailableHead.fileVersionsSet = true
	unavailableHead.fileVersions = []buildTestFileVersionFixture{
		newBuildTestRegularVersionFixture(original, path, oldContent),
		{commit: head, path: path, withoutVersion: true, failure: ports.BlobFailureTransport},
	}
	fileAdmission := regular()
	fileAdmissionOptions := buildTestFinalOptions{admissionLimit: 1 << 20, rejectAdmissionSizes: []int64{533}}
	patchAdmission := regular()
	patchAdmissionOptions := buildTestFinalOptions{admissionLimit: 1 << 20, rejectAdmissionSizes: []int64{5504}}

	cases := []struct {
		name          string
		row           buildTestRow
		fixture       *buildTestStructuralFixture
		options       buildTestFinalOptions
		wantClass     Classification
		wantPatch     PatchVerification
		wantChanged   Nullable[bool]
		wantReason    Reason
		wantRange     CoverageState
		wantRelation  Relation
		wantOldBlob   bool
		wantHeadBlob  bool
		wantNoRemoval bool
	}{
		{name: "missing original commit", row: structuralTestRow(path, 2), wantClass: ClassificationUnknown,
			wantPatch: PatchUnavailable, wantReason: ReasonMissingOriginalCommit, wantRange: CoverageUnknown,
			wantRelation: RelationUnknown},
		{name: "unsupported anchor side", row: unsupportedSideRow, fixture: regular(), wantClass: ClassificationUnknown,
			wantPatch: PatchUnavailable, wantReason: ReasonUnsupportedAnchorSide, wantRange: CoverageUnknown,
			wantRelation: RelationAncestor},
		{name: "unsupported anchor subject", row: unsupportedSubjectRow, fixture: regular(), wantClass: ClassificationUnknown,
			wantPatch: PatchUnavailable, wantReason: ReasonUnsupportedSubject, wantRange: CoverageUnknown,
			wantRelation: RelationAncestor},
		{name: "invalid anchor range", row: invalidRangeRow, fixture: regular(), wantClass: ClassificationUnknown,
			wantPatch: PatchUnavailable, wantReason: ReasonInvalidAnchorRange, wantRange: CoverageUnknown,
			wantRelation: RelationAncestor},
		{name: "diverged comparison", row: structuralTestRow(path, 2), fixture: diverged, wantClass: ClassificationUnknown,
			wantPatch: PatchUnavailable, wantChanged: Null[bool](), wantReason: ReasonBaselineUnavailable, wantRange: CoverageUnknown,
			wantRelation: RelationUnknown},
		{name: "unverified ancestry", row: structuralTestRow(path, 2), fixture: unverifiedAncestry, wantClass: ClassificationUnknown,
			wantPatch: PatchUnavailable, wantChanged: Null[bool](), wantReason: ReasonBaselineUnavailable, wantRange: CoverageUnknown,
			wantRelation: RelationUnknown},
		{name: "missing patch", row: structuralTestRow(path, 2), fixture: missingPatch, wantClass: ClassificationUnknown,
			wantPatch: PatchUnavailable, wantChanged: Some(true), wantReason: ReasonPatchMissing, wantRange: CoveragePartial,
			wantRelation: RelationAncestor, wantOldBlob: true, wantHeadBlob: true},
		{name: "patch replay mismatch", row: structuralTestRow(path, 2), fixture: patchMismatch, wantClass: ClassificationUnknown,
			wantPatch: PatchFailed, wantChanged: Some(true), wantReason: ReasonPatchMismatch, wantRange: CoveragePartial,
			wantRelation: RelationAncestor, wantOldBlob: true, wantHeadBlob: true},
		{name: "unsupported file object", row: structuralTestRow(path, 2), fixture: unsupportedObject, wantClass: ClassificationUnknown,
			wantPatch: PatchUnavailable, wantChanged: Null[bool](), wantReason: ReasonUnsupportedFileType, wantRange: CoverageUnknown,
			wantRelation: RelationAncestor, wantOldBlob: true, wantNoRemoval: true},
		{name: "unsupported text encoding", row: structuralTestRow(path, 2), fixture: unsupportedText, wantClass: ClassificationUnknown,
			wantPatch: PatchUnavailable, wantChanged: Some(true), wantReason: ReasonBinaryOrUnsupportedEncoding, wantRange: CoveragePartial,
			wantRelation: RelationAncestor, wantOldBlob: true, wantHeadBlob: true},
		{name: "missing original endpoint is not absence", row: structuralTestRow(path, 2), fixture: missingOriginal,
			wantClass: ClassificationUnknown, wantPatch: PatchUnavailable, wantChanged: Null[bool](), wantReason: ReasonBaselineUnavailable,
			wantRange: CoverageUnknown, wantRelation: RelationAncestor, wantHeadBlob: true, wantNoRemoval: true},
		{name: "unavailable original endpoint", row: structuralTestRow(path, 2), fixture: unavailableOriginal,
			wantClass: ClassificationUnknown, wantPatch: PatchUnavailable, wantChanged: Null[bool](), wantReason: ReasonBaselineUnavailable,
			wantRange: CoverageUnknown, wantRelation: RelationAncestor, wantHeadBlob: true, wantNoRemoval: true},
		{name: "unavailable head endpoint", row: structuralTestRow(path, 2), fixture: unavailableHead,
			wantClass: ClassificationUnknown, wantPatch: PatchUnavailable, wantChanged: Null[bool](), wantReason: ReasonBaselineUnavailable,
			wantRange: CoverageUnknown, wantRelation: RelationAncestor, wantOldBlob: true, wantNoRemoval: true},
		{name: "file evidence admission refused", row: structuralTestRow(path, 2), fixture: fileAdmission,
			options: fileAdmissionOptions, wantClass: ClassificationUnknown, wantPatch: PatchUnavailable,
			wantChanged: Some(true), wantReason: ReasonLimitExceeded, wantRange: CoveragePartial,
			wantRelation: RelationAncestor, wantOldBlob: true, wantHeadBlob: true},
		{name: "patch evidence admission refused", row: structuralTestRow(path, 2), fixture: patchAdmission,
			options: patchAdmissionOptions, wantClass: ClassificationUnknown, wantPatch: PatchUnavailable,
			wantChanged: Some(true), wantReason: ReasonLimitExceeded, wantRange: CoveragePartial,
			wantRelation: RelationAncestor, wantOldBlob: true, wantHeadBlob: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			row := test.row
			if test.fixture != nil {
				row.evidence = test.fixture
				if row.anchorPath == nil {
					row.anchorPath = &test.fixture.path
				}
			}
			execution := buildTestExecutionWithOptions(t, []buildTestRow{row}, test.options)
			defer execution.finalized.Release()
			if !execution.finalized.Reportable() || execution.finalized.Outcome() == app.AttemptFatal {
				t.Fatalf("structural fixture is not reportable: outcome=%v diagnostics=%#v",
					execution.finalized.Outcome(), execution.finalized.Diagnostics())
			}
			got, _ := buildAndRoundTripStructuralReport(t, execution.finalized)
			if len(got.Records) != 1 {
				t.Fatalf("record count = %d, want 1", len(got.Records))
			}
			record := got.Records[0]
			if record.Evidence.Classification != test.wantClass || record.Evidence.PatchVerification != test.wantPatch ||
				record.Evidence.FileChanged != test.wantChanged || record.Coverage.RangeEvidence != test.wantRange ||
				record.Provenance.Relation != test.wantRelation ||
				record.Provenance.OldBlob.Known != test.wantOldBlob || record.Provenance.HeadBlob.Known != test.wantHeadBlob {
				t.Fatalf("classification=%s patch=%s changed=%#v range=%s relation=%s blobs=(%t,%t) reasons=%v",
					record.Evidence.Classification, record.Evidence.PatchVerification, record.Evidence.FileChanged,
					record.Coverage.RangeEvidence, record.Provenance.Relation, record.Provenance.OldBlob.Known,
					record.Provenance.HeadBlob.Known, record.Coverage.Reasons)
			}
			if test.wantReason != "" && !containsReason(record.Coverage.Reasons, test.wantReason) {
				t.Fatalf("record reasons %v do not include %q", record.Coverage.Reasons, test.wantReason)
			}
			if test.wantNoRemoval && (record.Evidence.Classification == ClassificationFileRemoved ||
				containsReason(record.Coverage.Reasons, ReasonFileRemoved)) {
				t.Fatalf("unverified endpoint was reported as removal: %#v", record)
			}
			if record.Evidence.DirectOverlap.Known || record.Evidence.NearestChangedOldLineDistance.Known ||
				record.Evidence.NearestChangedOldLines.Known || record.Evidence.ChangedOldRanges.Known ||
				record.Evidence.InsertionBoundaries.Known || record.Evidence.AdjacentInsertion.Known {
				t.Fatalf("unknown structural case manufactured range facts: %#v", record.Evidence)
			}
		})
	}
}

func TestBuildUnresolvedFilterScopesStructuralLimitationsAndSharedEvidenceGroups(t *testing.T) {
	original, head, path := structuralTestIdentity(t)
	oldContent := []byte("before\nold\nafter\n")
	headContent := []byte("before\nnew\nafter\n")
	patchText := "@@ -2 +2 @@\n-old\n+new\n"
	resourceFixture := structuralModifiedFixture(original, head, path, oldContent, headContent, patchText)
	resourceOptions := buildTestFinalOptions{admissionLimit: 1 << 20, rejectAdmissionSizes: []int64{5504}}

	selectedExecution := buildTestExecutionWithOptions(t, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(false), line: 2, anchorPath: &path, evidence: resourceFixture,
	}}, resourceOptions)
	selectedReport, _ := buildAndRoundTripStructuralReport(t, selectedExecution.finalized)
	if selectedReport.Coverage.ReportStatus != ReportPartial || selectedReport.Coverage.SelectedRecordCount != 1 ||
		len(selectedReport.Records) != 1 || !containsReason(selectedReport.Records[0].Coverage.Reasons, ReasonLimitExceeded) ||
		selectedReport.Records[0].Evidence.Classification != ClassificationUnknown {
		t.Fatalf("selected resource-limited report lost its record scope: coverage=%#v records=%#v",
			selectedReport.Coverage, selectedReport.Records)
	}
	selectedExecution.finalized.Release()
	assertBuildTestExecutionReleased(t, selectedExecution)

	omittedExecution := buildTestExecutionWithOptions(t, []buildTestRow{{
		commentID: "43", resolved: domain.KnownObservation(true), line: 2, anchorPath: &path, evidence: resourceFixture,
	}}, resourceOptions)
	unfiltered, _ := buildAndRoundTripStructuralReportWithFilter(t, omittedExecution.finalized, false)
	filtered, _ := buildAndRoundTripStructuralReportWithFilter(t, omittedExecution.finalized, true)
	if unfiltered.Coverage.ReportStatus != ReportPartial || len(unfiltered.Records) != 1 ||
		!containsReason(unfiltered.Records[0].Coverage.Reasons, ReasonLimitExceeded) {
		t.Fatalf("unfiltered resolved structural limitation was lost: coverage=%#v records=%#v",
			unfiltered.Coverage, unfiltered.Records)
	}
	if filtered.Coverage.ReportStatus != ReportComplete || len(filtered.Records) != 0 ||
		filtered.Coverage.ObservedRecordCount != 1 || filtered.Coverage.SelectedRecordCount != 0 ||
		filtered.Coverage.OmittedRecordCount != 1 || len(filtered.Coverage.Reasons) != 0 {
		t.Fatalf("omitted record-local structural limitation contaminated filtered report: %#v", filtered.Coverage)
	}
	omittedExecution.finalized.Release()
	assertBuildTestExecutionReleased(t, omittedExecution)

	sharedFixture := structuralModifiedFixture(original, head, path, oldContent, headContent, patchText)
	sharedRows := []buildTestRow{
		{commentID: "44", resolved: domain.KnownObservation(false), line: 2, anchorPath: &path, evidence: sharedFixture},
		{commentID: "45", resolved: domain.KnownObservation(true), line: 2, anchorPath: &path, evidence: sharedFixture},
	}
	sharedExecution := buildTestExecutionWithOptions(t, sharedRows, buildTestFinalOptions{})
	allRows, _ := buildAndRoundTripStructuralReportWithFilter(t, sharedExecution.finalized, false)
	selectedRows, _ := buildAndRoundTripStructuralReportWithFilter(t, sharedExecution.finalized, true)
	if allRows.Coverage.ReportStatus != ReportComplete || len(allRows.Records) != 2 ||
		allRows.Coverage.ObservedRecordCount != 2 || allRows.Coverage.SelectedRecordCount != 2 ||
		allRows.Coverage.OmittedRecordCount != 0 {
		t.Fatalf("unfiltered shared-group counts = %#v", allRows.Coverage)
	}
	if selectedRows.Coverage.ReportStatus != ReportComplete || len(selectedRows.Records) != 1 ||
		selectedRows.Coverage.ObservedRecordCount != 2 || selectedRows.Coverage.SelectedRecordCount != 1 ||
		selectedRows.Coverage.OmittedRecordCount != 1 || selectedRows.Records[0].Evidence.Classification != ClassificationRangeOverlap {
		t.Fatalf("filtered shared-group counts/evidence = %#v records=%#v", selectedRows.Coverage, selectedRows.Records)
	}
	if allRows.Records[0].RecordID != selectedRows.Records[0].RecordID ||
		allRows.Records[0].Evidence.Classification != selectedRows.Records[0].Evidence.Classification {
		t.Fatalf("filter changed the retained record's immutable evidence or identity")
	}
	sharedExecution.finalized.Release()
	assertBuildTestExecutionReleased(t, sharedExecution)
}

func buildAndRoundTripStructuralReport(t *testing.T, finalized *app.FinalizedResult) (Report, []byte) {
	t.Helper()
	return buildAndRoundTripStructuralReportWithFilter(t, finalized, false)
}

func buildAndRoundTripStructuralReportWithFilter(t *testing.T, finalized *app.FinalizedResult,
	unresolved bool) (Report, []byte) {
	t.Helper()
	got, err := Build(finalized, "0.1.0-test", unresolved)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(encoded)
	if err != nil || !reflect.DeepEqual(decoded, got) {
		t.Fatalf("strict report round trip failed: %v", err)
	}
	return got, encoded
}

func assertBuildReportRoundTrip(t testing.TB, value Report) {
	t.Helper()
	encoded, err := Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(encoded)
	if err != nil || !reflect.DeepEqual(decoded, value) {
		t.Fatalf("report failed strict round trip: %v", err)
	}
}

func structuralTestIdentity(t *testing.T) (domain.SHA, domain.SHA, domain.RepoPath) {
	t.Helper()
	return structuralTestSHA(t, strings.Repeat("a", 40)),
		structuralTestSHA(t, "0123456789abcdef0123456789abcdef01234567"), structuralTestPath(t, "src/main.go")
}

func structuralTestSHA(t *testing.T, value string) domain.SHA {
	t.Helper()
	result, err := domain.ParseSHA(value)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func structuralTestPath(t *testing.T, value string) domain.RepoPath {
	t.Helper()
	result, err := domain.NewRepoPath(value)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func structuralTestRange(t *testing.T, line int) domain.LineRange {
	t.Helper()
	result, err := domain.NewLineRange(line, line)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func structuralTestRow(path domain.RepoPath, line int64) buildTestRow {
	return buildTestRow{commentID: "42", resolved: domain.KnownObservation(false), line: line, anchorPath: &path}
}

func structuralAnchorOverride(original, head domain.SHA, path domain.RepoPath, line int64,
	side, startSide domain.Observation[domain.Side], subject domain.Observation[domain.SubjectType],
	rangeObservation domain.Observation[domain.LineRange]) *ports.ReviewCommentAnchor {
	return &ports.ReviewCommentAnchor{Fields: domain.AnchorObservation{
		OriginalCommit: domain.KnownObservation(original), CommentCommit: domain.KnownObservation(head),
		Path: domain.KnownObservation(path), Side: side, StartSide: startSide, Subject: subject,
		OriginalLine: domain.KnownObservation(line), OriginalStartLine: domain.KnownObservation(line), Range: rangeObservation,
	}, OriginalLine: domain.KnownObservation(line), OriginalStartLine: domain.KnownObservation(line),
		DiffHunk: domain.MissingObservation[string]()}
}

func structuralComparisonRow(filename domain.RepoPath, previous domain.Observation[domain.RepoPath],
	status ports.ComparisonFileStatus, patchObservation domain.Observation[string], blob domain.Observation[domain.SHA],
) ports.ComparisonFileObservation {
	return ports.ComparisonFileObservation{
		Filename: domain.KnownObservation(filename), PreviousFilename: previous,
		Status: domain.KnownObservation(status), Additions: domain.KnownObservation[int64](1),
		Deletions: domain.KnownObservation[int64](1), Changes: domain.KnownObservation[int64](2),
		Patch: patchObservation, BlobSHA: blob,
	}
}

func structuralModifiedFixture(original, head domain.SHA, path domain.RepoPath,
	oldContent, headContent []byte, patchText string,
) *buildTestStructuralFixture {
	return &buildTestStructuralFixture{
		original: original, headSHA: head, path: path, old: append([]byte(nil), oldContent...),
		head: append([]byte(nil), headContent...), patch: patchText, additions: 1, deletions: 1, changes: 2,
		status:            ports.ComparisonFileStatusModified,
		fileListCoverage:  ports.ComparisonFileListNotTruncatedObserved,
		comparisonRowsSet: true,
		comparisonRows: []ports.ComparisonFileObservation{structuralComparisonRow(
			path, domain.MissingObservation[domain.RepoPath](), ports.ComparisonFileStatusModified,
			domain.KnownObservation(patchText), domain.KnownObservation(testGitBlobSHA(headContent)))},
	}
}

func newBuildTestAbsentVersionFixture(commit domain.SHA, path domain.RepoPath) buildTestFileVersionFixture {
	tree := structuralTestSHAForFixture("cccccccccccccccccccccccccccccccccccccccc")
	return buildTestFileVersionFixture{
		commit: commit, path: path, identityState: ports.FileIdentityPathAbsent,
		contentState: ports.FileContentUnavailable, failure: ports.BlobFailurePathAbsent,
		observations: buildTestFileVersionObservations{
			returnedCommit: domain.KnownObservation(commit), rootTree: domain.KnownObservation(tree),
			terminal:     domain.MissingObservation[ports.FileTreeEntry](),
			expectedBlob: domain.MissingObservation[domain.SHA](), returnedBlob: domain.MissingObservation[domain.SHA](),
			verifiedBlob: domain.MissingObservation[domain.SHA](), reportedSize: domain.MissingObservation[int64](),
			decodedSize: domain.MissingObservation[int64](), lineCount: domain.MissingObservation[int64](),
			trailingNewline: domain.MissingObservation[bool](),
		},
	}
}

func structuralTestSHAForFixture(value string) domain.SHA {
	parsed, _ := domain.ParseSHA(value)
	return parsed
}
