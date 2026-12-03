package app

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/patch"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const r1OldBlob = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const r1NewBlob = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
const r1Tree = "cccccccccccccccccccccccccccccccccccccccc"

type inspectR1ContentStateVersion struct {
	*inspectFileVersion
	state     ports.FileContentState
	copyCalls *atomic.Int32
}

func (version *inspectR1ContentStateVersion) ContentState() ports.FileContentState {
	return version.state
}

func (version *inspectR1ContentStateVersion) ContentCopy() ([]byte, bool) {
	if version.copyCalls != nil {
		version.copyCalls.Add(1)
	}
	return version.inspectFileVersion.ContentCopy()
}

type inspectR1AbsentVersion struct {
	*inspectFileVersion
}

func (version *inspectR1AbsentVersion) IdentityState() ports.FileIdentityState {
	return ports.FileIdentityPathAbsent
}

func (version *inspectR1AbsentVersion) TerminalEntry() domain.Observation[ports.FileTreeEntry] {
	return domain.MissingObservation[ports.FileTreeEntry]()
}

func (version *inspectR1AbsentVersion) ExpectedBlobSHA() domain.Observation[domain.SHA] {
	return domain.MissingObservation[domain.SHA]()
}

func (version *inspectR1AbsentVersion) ReturnedBlobSHA() domain.Observation[domain.SHA] {
	return domain.MissingObservation[domain.SHA]()
}

func (version *inspectR1AbsentVersion) VerifiedBlobSHA() domain.Observation[domain.SHA] {
	return domain.MissingObservation[domain.SHA]()
}

func (version *inspectR1AbsentVersion) ReportedSize() domain.Observation[int64] {
	return domain.MissingObservation[int64]()
}

func (version *inspectR1AbsentVersion) DecodedSize() domain.Observation[int64] {
	return domain.MissingObservation[int64]()
}

func (version *inspectR1AbsentVersion) ContentState() ports.FileContentState {
	return ports.FileContentUnavailable
}

func (version *inspectR1AbsentVersion) LineCount() domain.Observation[int64] {
	return domain.MissingObservation[int64]()
}

func (version *inspectR1AbsentVersion) TrailingNewline() domain.Observation[bool] {
	return domain.MissingObservation[bool]()
}

func (version *inspectR1AbsentVersion) Limitations() []ports.BlobFailureKind {
	return []ports.BlobFailureKind{ports.BlobFailurePathAbsent}
}

func inspectR1Version(repository ports.PublicRepositoryIdentity, commit domain.SHA, path domain.RepoPath,
	content []byte, blob, tree domain.SHA, lineCount int64, onCopy func()) *inspectFileVersion {
	return &inspectFileVersion{repository: repository, commit: commit, path: path,
		content: content, blobSHA: blob, rootTree: tree, lineCount: lineCount, onContentCopy: onCopy}
}

func runInspectR1(t *testing.T, identity ports.PRIdentity, rest *fakeCommentsView, threads *fakeThreadsView,
	compare func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error),
	readFile func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error),
	admission *inspectAdmission) (*AttemptResult, *Inspector) {
	t.Helper()
	budget := &inspectBudget{deadline: time.Now().Add(time.Minute)}
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) { return rest, nil }),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) { return threads, nil }),
		inspectComparisonSourceFunc(compare), inspectBlobSourceFunc(readFile), admission, budget)
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	return inspector.Inspect(context.Background(), identity.Target()), inspector
}

func setInspectR1Original(rest *fakeCommentsView, original domain.SHA) {
	rest.items[0].Anchor.Fields.OriginalCommit = domain.KnownObservation(original)
}

func inspectR1EmptyComparison(identity ports.PRIdentity, original domain.SHA, path domain.RepoPath,
	coverage ports.ComparisonFileListCoverage) *inspectComparisonView {
	view := inspectComparisonViewFor(identity, original, path, "")
	view.files = nil
	view.counts = ports.ComparisonFileCounts{}
	view.coverage = coverage
	return view
}

func inspectR1Comparison(identity ports.PRIdentity, original domain.SHA, path domain.RepoPath,
	change ports.ComparisonFileStatus, destination domain.Observation[domain.RepoPath], patchText string) *inspectComparisonView {
	view := inspectComparisonViewFor(identity, original, path, patchText)
	previous := domain.MissingObservation[domain.RepoPath]()
	filename := domain.KnownObservation(path)
	if change == ports.ComparisonFileStatusRenamed {
		previous = domain.KnownObservation(path)
		filename = destination
	}
	additions, deletions, changes := int64(1), int64(1), int64(2)
	if change == ports.ComparisonFileStatusRenamed || change == ports.ComparisonFileStatusRemoved {
		additions, deletions, changes = 0, 0, 0
	}
	newBlob, _ := domain.ParseSHA(r1NewBlob)
	view.files = []ports.ComparisonFileObservation{{
		Filename: filename, PreviousFilename: previous, Status: domain.KnownObservation(change),
		Additions: domain.KnownObservation(additions), Deletions: domain.KnownObservation(deletions),
		Changes: domain.KnownObservation(changes), Patch: domain.KnownObservation(patchText),
		BlobSHA: domain.KnownObservation(newBlob),
	}}
	view.counts = ports.ComparisonFileCounts{Examined: 1, Retained: 1}
	return view
}

func r1Anchor(original domain.SHA, path domain.RepoPath) domain.ReconciledAnchor {
	return domain.ReconciledAnchor{
		OriginalCommit: domain.KnownObservation(original), Path: domain.KnownObservation(path),
		Side: domain.KnownObservation(domain.SideRight), Subject: domain.KnownObservation(domain.SubjectLine),
		Range:              domain.KnownObservation(domain.LineRange{Start: 1, End: 1}),
		StructuralEligible: true, IdentityTrusted: true, ProvenanceConsistent: true,
	}
}

func runDirectInspectR1(t *testing.T, identity ports.PRIdentity, anchor domain.ReconciledAnchor,
	comparison *inspectComparisonView,
	readFile func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error),
) (*AttemptResult, *Inspector, *inspectAdmission, *atomic.Int32) {
	t.Helper()
	admission := &inspectAdmission{limit: 32 << 20}
	compareCalls := &atomic.Int32{}
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) { return nil, nil }),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) { return nil, nil }),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			compareCalls.Add(1)
			return comparison, nil
		}), inspectBlobSourceFunc(readFile), admission, &inspectBudget{deadline: time.Now().Add(time.Minute)})
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	result := newDirectInspectAttempt(t, identity, 1, admission)
	result.records[0].review.Anchor = anchor
	provider, cancelProvider := context.WithDeadline(context.Background(), time.Now().Add(time.Minute))
	defer cancelProvider()
	local, cancelLocal := context.WithDeadline(provider, time.Now().Add(50*time.Second))
	defer cancelLocal()
	inspector.acquireStructuralEvidence(provider, local, result)
	if result.Status != AttemptFatal {
		inspector.markIncompleteRecords(result)
	}
	return result, inspector, admission, compareCalls
}

func TestInspectR1IdenticalByteVerificationMatrix(t *testing.T) {
	tests := []struct {
		name               string
		sameCommit         bool
		absentRow          bool
		truncated          bool
		unsupportedText    bool
		empty              bool
		missingPatch       bool
		malformedPatch     bool
		mismatchedPatch    bool
		contradictoryRow   bool
		largeSelectedPatch bool
		wantFailure        patch.VerificationFailure
		wantVerification   domain.PatchVerification
		wantClass          domain.EvidenceClassification
		wantCoverage       domain.CoverageState
		wantStatus         AttemptOutcome
		wantCompareCalls   int32
		wantBlobCalls      int32
		wantReplayCalls    uint64
		wantCopyCalls      int32
	}{
		{name: "same commit", sameCommit: true, wantVerification: domain.PatchIdenticalBytesVerified, wantClass: domain.EvidenceFileUnchanged,
			wantCoverage: domain.CoverageComplete, wantStatus: AttemptComplete, wantBlobCalls: 1, wantReplayCalls: 1, wantCopyCalls: 1},
		{name: "different ancestor commits with identical bytes and absent row", absentRow: true,
			wantVerification: domain.PatchIdenticalBytesVerified,
			wantClass:        domain.EvidenceFileUnchanged, wantCoverage: domain.CoverageComplete, wantStatus: AttemptComplete,
			wantCompareCalls: 1, wantBlobCalls: 2, wantReplayCalls: 1, wantCopyCalls: 2},
		{name: "truncated comparison with selected complete evidence", truncated: true,
			wantVerification: domain.PatchLineReconstructionVerified, wantClass: domain.EvidenceRangeOverlap,
			wantCoverage: domain.CoverageComplete, wantStatus: AttemptComplete,
			wantCompareCalls: 1, wantBlobCalls: 2, wantReplayCalls: 1, wantCopyCalls: 2},
		{name: "equal unsupported binary", sameCommit: true, unsupportedText: true,
			wantFailure: patch.VerifyFailureUnsupportedEncoding, wantVerification: domain.PatchUnavailable,
			wantClass: domain.EvidenceUnknown, wantCoverage: domain.CoveragePartial, wantStatus: AttemptPartial,
			wantBlobCalls: 1, wantReplayCalls: 1},
		{name: "differing endpoints without selected patch", missingPatch: true,
			wantFailure: patch.VerifyFailurePatchMissing, wantVerification: domain.PatchUnavailable,
			wantClass: domain.EvidenceUnknown, wantCoverage: domain.CoveragePartial, wantStatus: AttemptPartial,
			wantCompareCalls: 1, wantBlobCalls: 2, wantReplayCalls: 1, wantCopyCalls: 2},
		{name: "differing endpoints with malformed patch", malformedPatch: true,
			wantFailure: patch.VerifyFailurePatchUnsupported, wantVerification: domain.PatchUnavailable,
			wantClass: domain.EvidenceUnknown, wantCoverage: domain.CoveragePartial, wantStatus: AttemptPartial,
			wantCompareCalls: 1, wantBlobCalls: 2, wantReplayCalls: 1, wantCopyCalls: 2},
		{name: "differing endpoints with failed patch replay", mismatchedPatch: true,
			wantFailure: patch.VerifyFailurePatchMismatch, wantVerification: domain.PatchFailed,
			wantClass: domain.EvidenceUnknown, wantCoverage: domain.CoveragePartial, wantStatus: AttemptPartial,
			wantCompareCalls: 1, wantBlobCalls: 2, wantReplayCalls: 1, wantCopyCalls: 2},
		{name: "contradictory modified row", contradictoryRow: true,
			wantVerification: domain.PatchIdenticalBytesVerified, wantClass: domain.EvidenceUnknown, wantCoverage: domain.CoveragePartial, wantStatus: AttemptPartial,
			wantCompareCalls: 1, wantBlobCalls: 2, wantReplayCalls: 1, wantCopyCalls: 2},
		{name: "identical endpoints with oversized unused selected patch", contradictoryRow: true, largeSelectedPatch: true,
			wantVerification: domain.PatchIdenticalBytesVerified, wantClass: domain.EvidenceUnknown,
			wantCoverage: domain.CoveragePartial, wantStatus: AttemptPartial,
			wantCompareCalls: 1, wantBlobCalls: 2, wantReplayCalls: 1, wantCopyCalls: 2},
		{name: "verified empty file compatibility", sameCommit: true, empty: true,
			wantVerification: domain.PatchIdenticalBytesVerified, wantClass: domain.EvidenceUnknown,
			wantCoverage: domain.CoveragePartial, wantStatus: AttemptPartial,
			wantBlobCalls: 1, wantReplayCalls: 1, wantCopyCalls: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			identity := testIdentity(t, true)
			rest, threads, original, path := inspectAnchoredCollections(identity)
			if test.sameCommit {
				original = identity.HeadSHA()
				setInspectR1Original(rest, original)
			}
			oldContent, newContent := []byte("old\n"), []byte("new\n")
			oldBlob, newBlob := mustSHAForInspectTest(t, r1OldBlob), mustSHAForInspectTest(t, r1NewBlob)
			lineCount := int64(1)
			if test.empty {
				oldContent, newContent = []byte{}, []byte{}
				oldBlob = mustSHAForInspectTest(t, "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391")
				newBlob = oldBlob
				lineCount = 0
			} else if test.sameCommit || test.absentRow || test.contradictoryRow || test.unsupportedText {
				oldContent, newContent = []byte("same\n"), []byte("same\n")
				oldBlob, newBlob = mustSHAForInspectTest(t, r1OldBlob), mustSHAForInspectTest(t, r1OldBlob)
			}
			copyCalls := atomic.Int32{}
			var compareCalls, blobCalls atomic.Int32
			admissionLimit := int64(32 << 20)
			if test.largeSelectedPatch {
				admissionLimit = 4 << 20
			}
			admission := &inspectAdmission{limit: admissionLimit}
			compare := func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
				compareCalls.Add(1)
				if test.absentRow {
					return inspectR1EmptyComparison(identity, original, path, ports.ComparisonFileListNotTruncatedObserved), nil
				}
				view := inspectComparisonViewFor(identity, original, path, "@@ -1 +1 @@\n-old\n+new\n")
				if test.largeSelectedPatch {
					view.files[0].Patch = domain.KnownObservation(strings.Repeat("x", patch.MaxPatchBytes))
				}
				if test.truncated {
					view.coverage = ports.ComparisonFileListPotentiallyTruncated
				}
				if test.missingPatch {
					view.files[0].Patch = domain.MissingObservation[string]()
				}
				if test.malformedPatch {
					view.files[0].Patch = domain.KnownObservation("this is not a unified diff")
				}
				if test.mismatchedPatch {
					view.files[0].Patch = domain.KnownObservation("@@ -1 +1 @@\n-absent\n+new\n")
				}
				return view, nil
			}
			readFile := func(ctx context.Context, repository ports.PublicRepositoryIdentity,
				commit domain.SHA, requestedPath domain.RepoPath) (ports.FileVersion, error) {
				blobCalls.Add(1)
				content, blob := oldContent, oldBlob
				if commit == identity.HeadSHA() && !test.sameCommit {
					content, blob = newContent, newBlob
				}
				version := inspectR1Version(repository, commit, requestedPath, content, blob,
					mustSHAForInspectTest(t, r1Tree), lineCount, func() { copyCalls.Add(1) })
				if test.unsupportedText {
					return &inspectR1ContentStateVersion{inspectFileVersion: version,
						state: ports.FileContentVerifiedUnsupportedText, copyCalls: &copyCalls}, nil
				}
				return version, nil
			}
			result, inspector := runInspectR1(t, identity, rest, threads, compare, readFile, admission)
			defer result.Release()
			record, ok := result.RecordAt(0)
			if !ok {
				t.Fatalf("record missing: status=%v diagnostics=%#v", result.Status, result.Diagnostics())
			}
			if result.Status != test.wantStatus || record.Evidence().Classification() != test.wantClass ||
				record.Evidence().RangeCoverage() != test.wantCoverage || record.PatchFailure() != test.wantFailure ||
				test.wantVerification != domain.PatchUnknown && record.PatchVerification() != test.wantVerification ||
				compareCalls.Load() != test.wantCompareCalls || blobCalls.Load() != test.wantBlobCalls ||
				inspector.replayCalls.Load() != test.wantReplayCalls || copyCalls.Load() != test.wantCopyCalls {
				t.Fatalf("status=%v evidence=(%v,%v,%v) failure=%q calls=(compare %d, blob %d, copy %d, replay %d) diagnostics=%#v",
					result.Status, record.Evidence().Classification(), record.Evidence().RangeCoverage(), record.PatchVerification(), record.PatchFailure(),
					compareCalls.Load(), blobCalls.Load(), copyCalls.Load(), inspector.replayCalls.Load(), result.Diagnostics())
			}
			collections := result.CollectionSummary()
			if collections.RESTCoverage != ports.CollectionCoverageComplete ||
				collections.GraphQLCoverage != ports.CollectionCoverageComplete ||
				!ports.SameIdentityAttempt(collections.RESTProvenance.Identity, identity) ||
				!ports.SameIdentityAttempt(collections.GraphQLProvenance.Identity, identity) {
				t.Fatalf("complete input provenance was lost: %#v", collections)
			}
			if test.truncated && !hasInspectDiagnostic(result.Diagnostics(), InspectIssueComparisonTruncated) {
				t.Fatal("comparison truncation warning was not preserved")
			}
			if test.wantClass == domain.EvidenceFileUnchanged &&
				(!record.FileContentEqual().Known() || !record.FileContentEqual().Value ||
					record.PatchVerification() != domain.PatchIdenticalBytesVerified) {
				t.Fatalf("byte equality did not produce independent verified facts: equal=%#v patch=%v",
					record.FileContentEqual(), record.PatchVerification())
			}
			if test.wantVerification == domain.PatchIdenticalBytesVerified &&
				(!record.OriginalFile().Observation.Blob.Known() || !record.HeadFile().Observation.Blob.Known() ||
					!record.FileContentEqual().Known() || !record.FileContentEqual().Value) {
				t.Fatalf("verified blob identity was not retained separately from byte equality: original=%#v head=%#v equal=%#v",
					record.OriginalFile().Observation.Blob, record.HeadFile().Observation.Blob, record.FileContentEqual())
			}
			if test.unsupportedText && record.FileContentEqual().Known() {
				t.Fatalf("unsupported bytes were compared as text: %#v", record.FileContentEqual())
			}
			if (test.missingPatch || test.malformedPatch || test.mismatchedPatch) &&
				(!record.Evidence().FileChanged().Known() || !record.Evidence().FileChanged().Value) {
				t.Fatalf("patch failure erased the independently verified file change: %#v", record.Evidence())
			}
			if admission.Used() == 0 {
				t.Fatal("attempt-owned evidence was not retained until Release")
			}
			if test.largeSelectedPatch {
				conservativeWorkspace, ok := estimatePatchReplayBytes(patch.MaxPatchBytes)
				if !ok || conservativeWorkspace <= admission.limit || admission.Peak() >= conservativeWorkspace {
					t.Fatalf("identical endpoint path did not stay below unused patch replay workspace: workspace=%d peak=%d limit=%d",
						conservativeWorkspace, admission.Peak(), admission.limit)
				}
				comparison := record.Comparison()
				if !comparison.SelectedFile.Status.Known() ||
					comparison.SelectedFile.Status.Value != domain.ComparisonFileChangeModified ||
					comparison.SelectedMetadata.PatchState != patch.PatchSelected ||
					comparison.SelectedMetadata.PatchSize != patch.MaxPatchBytes ||
					!comparison.SelectedMetadata.Additions.Known() || comparison.SelectedMetadata.Additions.Value != 1 ||
					!comparison.SelectedMetadata.Deletions.Known() || comparison.SelectedMetadata.Deletions.Value != 1 ||
					!comparison.SelectedMetadata.Changes.Known() || comparison.SelectedMetadata.Changes.Value != 2 {
					t.Fatalf("identical-byte verification altered contradictory comparison metadata: %#v", comparison)
				}
				if hasInspectDiagnostic(result.Diagnostics(), InspectIssueResourceAdmission) {
					t.Fatal("bounded identical-byte path reported an unnecessary replay resource refusal")
				}
				result.Release()
				if admission.Used() != 0 {
					t.Fatalf("release left %d bytes admitted after identical-byte verification", admission.Used())
				}
			}
		})
	}
}

func TestInspectR1InvalidAnchorCoordinatesStillVerifyIdenticalEndpoints(t *testing.T) {
	identity := testIdentity(t, true)
	path := mustRepoPath("src/main.go")
	anchor := r1Anchor(identity.HeadSHA(), path)
	anchor.StructuralEligible = false
	anchor.Range = domain.InvalidObservation[domain.LineRange]()
	var reads, copies atomic.Int32
	result, inspector, _, compares := runDirectInspectR1(t, identity, anchor, nil,
		func(_ context.Context, repository ports.PublicRepositoryIdentity, commit domain.SHA,
			requestedPath domain.RepoPath) (ports.FileVersion, error) {
			reads.Add(1)
			return inspectR1Version(repository, commit, requestedPath, []byte("same\n"),
				mustSHAForInspectTest(t, r1OldBlob), mustSHAForInspectTest(t, r1Tree), 1,
				func() { copies.Add(1) }), nil
		})
	defer result.Release()
	record, ok := result.RecordAt(0)
	if !ok || result.Status != AttemptPartial || record.PatchFailure() != "" ||
		record.PatchVerification() != domain.PatchIdenticalBytesVerified || !record.PatchResult().HasVerifiedFacts() ||
		!record.FileContentEqual().Known() || !record.FileContentEqual().Value ||
		record.Evidence().Classification() != domain.EvidenceUnknown || inspector.replayCalls.Load() != 1 ||
		reads.Load() != 1 || copies.Load() != 1 || compares.Load() != 0 {
		t.Fatalf("status=%v evidence=%v patch=%v contentEqual=%#v replay=%d reads=%d copies=%d comparisons=%d",
			result.Status, record.Evidence().Classification(), record.PatchVerification(), record.FileContentEqual(),
			inspector.replayCalls.Load(), reads.Load(), copies.Load(), compares.Load())
	}
}

func TestInspectR1UnsupportedAnchorStillGetsConfirmedFileLevelEvidence(t *testing.T) {
	identity := testIdentity(t, true)
	original := mustSHAForInspectTest(t, "1111111111111111111111111111111111111111")
	oldPath := mustRepoPath("src/old.go")
	destination := mustRepoPath("src/new.go")
	for _, test := range []struct {
		name      string
		change    ports.ComparisonFileStatus
		anchor    domain.ReconciledAnchor
		want      domain.EvidenceClassification
		wantReads int32
	}{
		{name: "left rename", change: ports.ComparisonFileStatusRenamed,
			anchor: func() domain.ReconciledAnchor {
				a := r1Anchor(original, oldPath)
				a.StructuralEligible = false
				a.Side = domain.KnownObservation(domain.SideLeft)
				return a
			}(),
			want: domain.EvidenceFileRenamed, wantReads: 3},
		{name: "file subject rename", change: ports.ComparisonFileStatusRenamed,
			anchor: func() domain.ReconciledAnchor {
				a := r1Anchor(original, oldPath)
				a.StructuralEligible = false
				a.Subject = domain.KnownObservation(domain.SubjectFile)
				return a
			}(),
			want: domain.EvidenceFileRenamed, wantReads: 3},
		{name: "unsupported range removal", change: ports.ComparisonFileStatusRemoved,
			anchor: func() domain.ReconciledAnchor {
				a := r1Anchor(original, oldPath)
				a.StructuralEligible = false
				a.Range = domain.UnsupportedObservation[domain.LineRange]()
				return a
			}(),
			want: domain.EvidenceFileRemoved, wantReads: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			var copies, reads atomic.Int32
			view := inspectR1Comparison(identity, original, oldPath, test.change,
				domain.KnownObservation(destination), "")
			result, inspector, admission, compareCalls := runDirectInspectR1(t, identity, test.anchor, view,
				func(_ context.Context, repository ports.PublicRepositoryIdentity, commit domain.SHA,
					path domain.RepoPath) (ports.FileVersion, error) {
					reads.Add(1)
					switch {
					case path == oldPath && commit == original:
						return inspectR1Version(repository, commit, path, []byte("old\n"),
							mustSHAForInspectTest(t, r1OldBlob), mustSHAForInspectTest(t, r1Tree), 1,
							func() { copies.Add(1) }), nil
					case path == oldPath && commit == identity.HeadSHA():
						base := inspectR1Version(repository, commit, path, nil, mustSHAForInspectTest(t, r1OldBlob),
							mustSHAForInspectTest(t, r1Tree), 0, nil)
						return &inspectR1AbsentVersion{inspectFileVersion: base}, ports.NewBlobError(ports.BlobFailurePathAbsent)
					case path == destination && commit == identity.HeadSHA():
						return inspectR1Version(repository, commit, path, []byte("new\n"),
							mustSHAForInspectTest(t, r1NewBlob), mustSHAForInspectTest(t, r1Tree), 1,
							func() { copies.Add(1) }), nil
					default:
						t.Fatalf("unexpected C12 request: commit=%s path=%s", commit, path)
						return nil, nil
					}
				})
			defer result.Release()
			record, ok := result.RecordAt(0)
			if !ok || record.Evidence().Classification() != test.want || record.Evidence().RangeCoverage() != domain.CoveragePartial ||
				!record.Evidence().FileChanged().Known() || !record.Evidence().FileChanged().Value ||
				record.FileContentEqual().Known() || inspector.replayCalls.Load() != 0 || compareCalls.Load() != 1 || reads.Load() != test.wantReads || copies.Load() != 0 ||
				admission.Used() == 0 {
				t.Fatalf("range=%#v evidence=%v status=%v replay=%d reads=%d copies=%d admitted=%d",
					test.anchor.Range, record.Evidence().Classification(), result.Status, inspector.replayCalls.Load(),
					reads.Load(), copies.Load(), admission.Used())
			}
		})
	}
}

func TestInspectR1UntrustedIdentityAndUnverifiedRenameStayUnknown(t *testing.T) {
	identity := testIdentity(t, true)
	original := mustSHAForInspectTest(t, "1111111111111111111111111111111111111111")
	path := mustRepoPath("src/old.go")
	for _, test := range []struct {
		name         string
		mutate       func(*domain.ReconciledAnchor)
		comparison   *inspectComparisonView
		wantReads    int32
		wantCompares int32
	}{
		{name: "missing original commit", mutate: func(anchor *domain.ReconciledAnchor) {
			anchor.OriginalCommit = domain.MissingObservation[domain.SHA]()
		}},
		{name: "conflicted path", mutate: func(anchor *domain.ReconciledAnchor) {
			anchor.Path = domain.ConflictedObservation[domain.RepoPath]()
		}},
		{name: "untrusted root identity", mutate: func(anchor *domain.ReconciledAnchor) {
			anchor.IdentityTrusted = false
		}},
		{name: "diverged provider status", mutate: func(anchor *domain.ReconciledAnchor) {},
			comparison: func() *inspectComparisonView {
				view := inspectR1EmptyComparison(identity, original, path, ports.ComparisonFileListNotTruncatedObserved)
				view.status = domain.KnownObservation(ports.ComparisonStatusDiverged)
				view.ahead = domain.KnownObservation[int64](1)
				view.behind = domain.KnownObservation[int64](1)
				view.relationship = ports.VerifiedRelationshipUnknown
				return view
			}(), wantCompares: 1},
		{name: "rename without destination evidence", mutate: func(anchor *domain.ReconciledAnchor) {},
			comparison: func() *inspectComparisonView {
				view := inspectR1Comparison(identity, original, path, ports.ComparisonFileStatusRenamed,
					domain.MissingObservation[domain.RepoPath](), "")
				view.files[0].Filename = domain.MissingObservation[domain.RepoPath]()
				view.files[0].Additions = domain.KnownObservation[int64](0)
				view.files[0].Deletions = domain.KnownObservation[int64](0)
				view.files[0].Changes = domain.KnownObservation[int64](0)
				return view
			}(), wantCompares: 1, wantReads: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			anchor := r1Anchor(original, path)
			test.mutate(&anchor)
			var reads atomic.Int32
			result, inspector, _, compares := runDirectInspectR1(t, identity, anchor, test.comparison,
				func(_ context.Context, repository ports.PublicRepositoryIdentity, commit domain.SHA,
					requestedPath domain.RepoPath) (ports.FileVersion, error) {
					reads.Add(1)
					return inspectR1Version(repository, commit, requestedPath, []byte("old\n"),
						mustSHAForInspectTest(t, r1OldBlob), mustSHAForInspectTest(t, r1Tree), 1, nil), nil
				})
			defer result.Release()
			record, ok := result.RecordAt(0)
			wantReplay := uint64(0)
			if test.name == "rename without destination evidence" {
				wantReplay = 1
			}
			if !ok || record.Evidence().Classification() != domain.EvidenceUnknown ||
				inspector.replayCalls.Load() != wantReplay || reads.Load() != test.wantReads || compares.Load() != test.wantCompares {
				t.Fatalf("evidence=%v replay=%d reads=%d want reads=%d compares fixture=%d want=%d",
					record.Evidence().Classification(), inspector.replayCalls.Load(), reads.Load(), test.wantReads,
					compares.Load(), test.wantCompares)
			}
		})
	}
}

func TestInspectR1BorrowedRecordLifetimeAndFormattingPrivacy(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads, original, path := inspectAnchoredCollections(identity)
	oldBlob, newBlob := mustSHAForInspectTest(t, r1OldBlob), mustSHAForInspectTest(t, r1NewBlob)
	copyCount := atomic.Int32{}
	view := inspectComparisonViewFor(identity, original, path, "@@ -1 +1 @@\n-old\n+new\n")
	result, _ := runInspectR1(t, identity, rest, threads,
		func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			return view, nil
		},
		func(_ context.Context, repository ports.PublicRepositoryIdentity, commit domain.SHA, requestedPath domain.RepoPath) (ports.FileVersion, error) {
			content, blob := []byte("old\n"), oldBlob
			if commit == identity.HeadSHA() {
				content, blob = []byte("new\n"), newBlob
			}
			return inspectR1Version(repository, commit, requestedPath, content, blob,
				mustSHAForInspectTest(t, r1Tree), 1, func() { copyCount.Add(1) }), nil
		}, &inspectAdmission{limit: 16 << 20})
	defer result.Release()
	handle, ok := result.RecordAt(0)
	if !ok {
		t.Fatal("record handle unavailable")
	}
	review := handle.Review()
	issueCount, anchorIssueCount := len(review.Limitations), len(review.Anchor.Limitations)
	review.Limitations = append(review.Limitations, IssueCode(999))
	review.Anchor.Limitations = append(review.Anchor.Limitations, domain.ReasonUnsupportedSubject)
	comparison := handle.Comparison()
	comparisonIssueCount := len(comparison.Issues)
	comparison.Issues = append(comparison.Issues, ComparisonIssueSummary{Code: "mutation", Count: 9})
	if got := handle.Review(); len(got.Anchor.Limitations) != anchorIssueCount || len(got.Limitations) != issueCount ||
		len(handle.Comparison().Issues) != comparisonIssueCount {
		t.Fatal("detached list accessors exposed mutations to retained attempt data")
	}
	var output strings.Builder
	marker := "PRIVATE_AUTHOR_MARKER"
	selection := comparisonSelection{patchBytes: []byte("PATCH_BYTES_MARKER")}
	snapshot := fileSnapshot{content: []byte("SOURCE_BYTES_MARKER")}
	data := attemptRecordData{review: LogicalReviewRecord{Identity: RecordIdentity{
		RESTID: domain.KnownObservation(marker)}}}
	providerError := errorsNewR1("PROVIDER_ERROR_MARKER")
	dependencies := InspectDependencies{PRSource: inspectPRSourceFunc(func(context.Context, domain.Target) (ports.PRIdentity, error) {
		return ports.PRIdentity{}, providerError
	})}
	for _, value := range []any{result, *result, handle, selection, snapshot, &snapshot, data, &data, dependencies} {
		output.WriteString(fmt.Sprintf("%v %+v %#v", value, value, value))
	}
	formatted := output.String()
	for _, secret := range []string{marker, "PATCH_BYTES_MARKER", "SOURCE_BYTES_MARKER", "PROVIDER_ERROR_MARKER"} {
		if strings.Contains(formatted, secret) {
			t.Fatalf("default formatting leaked %q: %s", secret, formatted)
		}
	}
	oldHandle := handle
	result.ClearStructuralEvidence()
	if oldHandle.Review().Identity.Kind != RecordIdentityUnknown || oldHandle.Evidence().Classification() != domain.EvidenceUnknown {
		t.Fatal("borrowed record handle remained valid after structural invalidation")
	}
	newHandle, ok := result.RecordAt(0)
	if !ok || newHandle.Review().Anchor.Path.Value != path || newHandle.PatchResult().HasVerifiedFacts() {
		t.Fatal("structural invalidation did not retain the logical record and clear structural facts")
	}
	result.Release()
	result.Release()
	if result.Retained() {
		t.Fatal("repeated release left the attempt retained")
	}
}

func TestInspectR1FatalDiagnosticsOmitProviderErrorText(t *testing.T) {
	identity := testIdentity(t, true)
	const privateMarker = "PRIVATE_PROVIDER_ERROR_MARKER"
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) { return nil, nil }),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) { return nil, nil }),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			return nil, nil
		}),
		inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			return nil, nil
		}),
		&inspectAdmission{limit: 1 << 20}, &inspectBudget{deadline: time.Now().Add(time.Minute)})
	dependencies.PRSource = inspectPRSourceFunc(func(context.Context, domain.Target) (ports.PRIdentity, error) {
		return ports.PRIdentity{}, fmt.Errorf("%s", privateMarker)
	})
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	result := inspector.Inspect(context.Background(), identity.Target())
	defer result.Release()
	formatted := fmt.Sprintf("%v %+v %#v", result.Diagnostics(), result, result)
	if strings.Contains(formatted, privateMarker) || !hasInspectDiagnostic(result.Diagnostics(), InspectIssueFatalAcquisition) {
		t.Fatalf("fatal diagnostics leaked provider error text: %s", formatted)
	}
}

func TestInspectR1RejectsInvalidOrUnverifiedInitialVisibility(t *testing.T) {
	for _, test := range []struct {
		name    string
		failure ports.AcquisitionFailureKind
	}{
		{name: "invalid identity"},
		{name: "private visibility", failure: ports.FailurePrivateRepository},
		{name: "unknown visibility", failure: ports.FailureUnknownVisibility},
	} {
		t.Run(test.name, func(t *testing.T) {
			identity := testIdentity(t, true)
			var contentCalls atomic.Int32
			dependencies := inspectTestDependencies(identity,
				inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) {
					contentCalls.Add(1)
					return nil, nil
				}),
				inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) {
					contentCalls.Add(1)
					return nil, nil
				}),
				inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
					contentCalls.Add(1)
					return nil, nil
				}),
				inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
					contentCalls.Add(1)
					return nil, nil
				}), &inspectAdmission{limit: 1 << 20}, &inspectBudget{deadline: time.Now().Add(time.Minute)})
			dependencies.PRSource = inspectPRSourceFunc(func(context.Context, domain.Target) (ports.PRIdentity, error) {
				if test.failure != "" {
					return ports.PRIdentity{}, ports.NewAcquisitionError(test.failure)
				}
				return ports.PRIdentity{}, nil
			})
			inspector, err := NewInspector(dependencies)
			if err != nil {
				t.Fatal(err)
			}
			result := inspector.Inspect(context.Background(), identity.Target())
			defer result.Release()
			if result.Status != AttemptFatal || result.Identity().Valid() || result.RecordCount() != 0 || contentCalls.Load() != 0 ||
				!hasInspectDiagnostic(result.Diagnostics(), InspectIssueInvalidPublicIdentity) {
				t.Fatalf("unverified identity status=%v content calls=%d diagnostics=%#v",
					result.Status, contentCalls.Load(), result.Diagnostics())
			}
		})
	}
}

func errorsNewR1(message string) error { return fmt.Errorf("%s", message) }

func TestInspectR1FatalSanitizesCollectionAndComparisonRejections(t *testing.T) {
	for _, mode := range []string{"GraphQL collection", "comparison identity"} {
		t.Run(mode, func(t *testing.T) {
			identity := testIdentity(t, true)
			rest, threads, original, path := inspectAnchoredCollections(identity)
			admission := &inspectAdmission{limit: 16 << 20}
			budget := &inspectBudget{deadline: time.Now().Add(time.Minute), requests: 7}
			var comparisonView *inspectComparisonView
			dependencies := inspectTestDependencies(identity,
				inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) {
					return rest, nil
				}),
				inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) {
					if mode == "GraphQL collection" {
						return threads, ports.NewReviewCollectionError(ports.CollectionFailureAuthenticationRejected, "", true)
					}
					return threads, nil
				}),
				inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
					if mode == "GraphQL collection" {
						t.Fatal("comparison ran after fatal GraphQL acquisition")
					}
					comparisonView = inspectComparisonViewFor(identity, original, path, "@@ -1 +1 @@\n-old\n+new\n")
					comparisonView.head = mustSHAForInspectTest(t, "2222222222222222222222222222222222222222")
					return comparisonView, nil
				}),
				inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
					t.Fatal("blob acquisition ran after fatal response")
					return nil, nil
				}), admission, budget)
			inspector, err := NewInspector(dependencies)
			if err != nil {
				t.Fatal(err)
			}
			result := inspector.Inspect(context.Background(), identity.Target())
			defer result.Release()
			start, finish := result.CaptureInterval()
			requestStart, requestEnd := result.RequestCounts()
			if result.Status != AttemptFatal || result.Finalization != FinalizationPending || result.Identity().Valid() ||
				result.Target().Valid() || result.PinnedHead().Valid() || result.RecordCount() != 0 ||
				result.ReconciliationCounts().LogicalReviewRecords != 0 || result.ReconciliationIssues() != nil ||
				!reflect.DeepEqual(result.CollectionSummary(), ReviewCollectionSummary{}) || result.InvocationBudget() != nil ||
				requestStart != 7 || requestEnd != 7 || start.IsZero() || finish.IsZero() ||
				!hasInspectDiagnostic(result.Diagnostics(), InspectIssueFatalAcquisition) || !result.Retained() ||
				admission.Used() != 0 || rest.Retained() || threads.Retained() ||
				comparisonView != nil && comparisonView.Retained() {
				t.Fatalf("fatal response leaked evidence or resource: status=%v requests=(%d,%d) interval=(%v,%v) admission=%d diagnostics=%#v",
					result.Status, requestStart, requestEnd, start, finish, admission.Used(), result.Diagnostics())
			}
		})
	}
}

type inspectR1AdmissionGate struct {
	mu       sync.Mutex
	calls    int
	rejectAt int
	releases int
	requests []int64
}

func (gate *inspectR1AdmissionGate) Reserve(bytes int64) (ports.ReconciliationLease, error) {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	gate.calls++
	gate.requests = append(gate.requests, bytes)
	if gate.calls == gate.rejectAt {
		return nil, ports.ErrReconciliationAdmission
	}
	return &inspectR1NoopLease{gate: gate}, nil
}

type inspectR1NoopLease struct{ gate *inspectR1AdmissionGate }

func (lease *inspectR1NoopLease) Grow(int64) error { return nil }
func (lease *inspectR1NoopLease) Size() int64      { return 0 }
func (lease *inspectR1NoopLease) Release() {
	if lease == nil || lease.gate == nil {
		return
	}
	lease.gate.mu.Lock()
	lease.gate.releases++
	lease.gate.mu.Unlock()
}

func TestInspectR1AdmissionRefusalPrecedesVerifierAllocation(t *testing.T) {
	identity := testIdentity(t, true)
	original := mustSHAForInspectTest(t, "1111111111111111111111111111111111111111")
	path := mustRepoPath("src/main.go")
	for _, rejectAt := range []int{1, 2} {
		t.Run(fmt.Sprintf("reservation %d", rejectAt), func(t *testing.T) {
			gate := &inspectR1AdmissionGate{rejectAt: rejectAt}
			dependencies := inspectTestDependencies(identity,
				inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) { return nil, nil }),
				inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) { return nil, nil }),
				inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
					return nil, nil
				}),
				inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
					return nil, nil
				}),
				gate, &inspectBudget{deadline: time.Now().Add(time.Minute)})
			inspector, err := NewInspector(dependencies)
			if err != nil {
				t.Fatal(err)
			}
			cache := newInspectCache(gate)
			defer cache.Release()
			group := evidenceGroup{key: evidenceGroupKey{repository: canonicalRepositoryKey(identity.Target()),
				original: original, head: identity.HeadSHA(), path: path}, path: path,
				selected: comparisonSelection{patchState: patch.PatchSelected,
					patchBytes: []byte("@@ -1 +1 @@\n-old\n+new\n"), patchSize: len("@@ -1 +1 @@\n-old\n+new\n"),
					additions: domain.KnownObservation[int64](1), deletions: domain.KnownObservation[int64](1)}}
			old := &fileSnapshot{content: []byte("old\n"), contentAvailable: true}
			head := &fileSnapshot{content: []byte("new\n"), contentAvailable: true}
			verified, failure, limited := inspector.verifyPatch(cache, nil, context.Background(), group, old, head, false)
			gate.mu.Lock()
			calls, releases := gate.calls, gate.releases
			requests := append([]int64(nil), gate.requests...)
			gate.mu.Unlock()
			workspace, workspaceOK := estimatePatchReplayBytes(group.selected.patchSize)
			if calls != rejectAt || releases != rejectAt-1 || !workspaceOK || len(requests) == 0 || requests[0] != workspace ||
				inspector.replayCalls.Load() != 0 ||
				verified.HasVerifiedFacts() || failure != patch.VerifyFailureResourceLimit || !limited {
				t.Fatalf("admission gate=%d calls=%d requests=%v wantWorkspace=%d releases=%d replay=%d facts=%t failure=%q limited=%t",
					rejectAt, calls, requests, workspace, releases, inspector.replayCalls.Load(), verified.HasVerifiedFacts(), failure, limited)
			}
		})
	}
}

func TestInspectR1ResourceLimitedCorrelationRemainsExplicit(t *testing.T) {
	identity := testIdentity(t, true)
	admittedRecords, ok := inspectRecordAllocationBytes(1)
	if !ok {
		t.Fatal("could not estimate one retained record")
	}
	admission := &inspectAdmission{limit: admittedRecords}
	result := newDirectInspectAttempt(t, identity, 1, admission)
	defer result.Release()
	result.records[0].review.Anchor = r1Anchor(mustSHAForInspectTest(t, "1111111111111111111111111111111111111111"), mustRepoPath("src/main.go"))
	inspector := &Inspector{}
	inspector.correlateUnavailableRecord(context.Background(), result, 0, ComparisonSummary{})
	inspector.markIncompleteRecords(result)
	record, available := result.RecordAt(0)
	if !available || result.Status != AttemptPartial || !record.ResourceLimited() ||
		record.Evidence().Classification() != domain.EvidenceUnknown ||
		record.PatchFailure() != patch.VerifyFailureResourceLimit ||
		!hasInspectDiagnostic(result.Diagnostics(), InspectIssueResourceAdmission) {
		t.Fatalf("resource refusal lost record or cause: status=%v available=%t limited=%t evidence=%v failure=%q diagnostics=%#v",
			result.Status, available, record.ResourceLimited(), record.Evidence().Classification(), record.PatchFailure(), result.Diagnostics())
	}
}

type inspectR1CancelGrowLease struct {
	inner    ports.ReconciliationLease
	cancel   context.CancelFunc
	cancelAt int32
	calls    atomic.Int32
}

func (lease *inspectR1CancelGrowLease) Grow(bytes int64) error {
	if lease.calls.Add(1) == lease.cancelAt {
		lease.cancel()
	}
	return lease.inner.Grow(bytes)
}
func (lease *inspectR1CancelGrowLease) Release() { lease.inner.Release() }
func (lease *inspectR1CancelGrowLease) Size() int64 {
	return lease.inner.Size()
}

func TestInspectR1CancellationDuringMultiAnchorCorrelation(t *testing.T) {
	identity := testIdentity(t, true)
	original := mustSHAForInspectTest(t, "1111111111111111111111111111111111111111")
	path := mustRepoPath("src/main.go")
	admission := &inspectAdmission{limit: 16 << 20}
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) { return nil, nil }),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) { return nil, nil }),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			t.Fatal("direct evidence-group fixture unexpectedly requested comparison")
			return nil, nil
		}),
		inspectBlobSourceFunc(func(_ context.Context, repository ports.PublicRepositoryIdentity, commit domain.SHA,
			requestedPath domain.RepoPath) (ports.FileVersion, error) {
			content, blob := []byte("old\n"), mustSHAForInspectTest(t, r1OldBlob)
			if commit == identity.HeadSHA() {
				content, blob = []byte("new\n"), mustSHAForInspectTest(t, r1NewBlob)
			}
			return inspectR1Version(repository, commit, requestedPath, content, blob,
				mustSHAForInspectTest(t, r1Tree), 1, nil), nil
		}), admission, &inspectBudget{deadline: time.Now().Add(time.Minute)})
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	result := newDirectInspectAttempt(t, identity, 3, admission)
	defer result.Release()
	anchors := make([]domain.ReconciledAnchor, 3)
	indices := []int{0, 1, 2}
	for index := range result.records {
		anchors[index] = r1Anchor(original, path)
		result.records[index].review.Anchor = anchors[index]
	}
	provider, cancelProvider := context.WithDeadline(context.Background(), time.Now().Add(time.Minute))
	defer cancelProvider()
	local, cancelLocal := context.WithDeadline(provider, time.Now().Add(50*time.Second))
	defer cancelLocal()
	result.resultLease = &inspectR1CancelGrowLease{inner: result.resultLease, cancel: cancelLocal, cancelAt: 2}
	selectedFile := domain.FileComparisonObservation{Status: domain.KnownObservation(domain.ComparisonFileChangeModified),
		OriginalPath: domain.KnownObservation(path), DestinationPath: domain.KnownObservation(path)}
	group := evidenceGroup{key: evidenceGroupKey{repository: canonicalRepositoryKey(identity.Target()), original: original,
		head: identity.HeadSHA(), path: path}, comparisonKey: comparisonKey{repository: canonicalRepositoryKey(identity.Target()),
		original: original, head: identity.HeadSHA()}, path: path, indices: indices, anchors: anchors, lineEligible: true,
		comparison: ComparisonSummary{RequestedOriginal: original, RequestedHead: identity.HeadSHA(),
			Relationship: domain.CommitRelationship{Kind: domain.CommitRelationAncestor,
				OriginalCommit: domain.KnownObservation(original), HeadCommit: domain.KnownObservation(identity.HeadSHA())},
			SelectedFile: selectedFile, FileListCoverage: domain.ComparisonFileListNotTruncated},
		selected: comparisonSelection{file: selectedFile, additions: domain.KnownObservation[int64](1),
			deletions: domain.KnownObservation[int64](1), changes: domain.KnownObservation[int64](2),
			patchState: patch.PatchSelected, patchBytes: []byte("@@ -1 +1 @@\n-old\n+new\n"),
			patchSize: len("@@ -1 +1 @@\n-old\n+new\n")}}
	contentRequired := requiredContentKeys([]evidenceGroup{group})
	groupResult := inspector.readEvidenceGroup(result.cache, result.resultLease, provider, local,
		mustPublicRepository(identity), group, contentRequired)
	inspector.applyEvidenceGroupResult(result, groupResult)
	inspector.markIncompleteRecords(result)
	first, firstOK := result.RecordAt(0)
	second, secondOK := result.RecordAt(1)
	third, thirdOK := result.RecordAt(2)
	if !firstOK || !secondOK || !thirdOK || local.Err() != context.Canceled ||
		first.PatchVerification() != domain.PatchLineReconstructionVerified ||
		first.PatchFailure() == patch.VerifyFailureCanceled ||
		second.Evidence().Classification() != domain.EvidenceUnknown || third.Evidence().Classification() != domain.EvidenceUnknown ||
		second.PatchFailure() != patch.VerifyFailureCanceled || third.PatchFailure() != patch.VerifyFailureCanceled ||
		result.Status != AttemptPartial || !hasInspectDiagnostic(result.Diagnostics(), InspectIssueCanceled) {
		t.Fatalf("multi-anchor cancellation status=%v first=(%v,%v) second=(%v,%q) third=(%v,%q) issue=%#v",
			result.Status, first.Evidence().Classification(), first.PatchVerification(), second.Evidence().Classification(),
			second.PatchFailure(), third.Evidence().Classification(), third.PatchFailure(), result.Diagnostics())
	}
}

func TestInspectR1DenseVerifiedFactsAreAdmittedPerAnchor(t *testing.T) {
	const anchorCount = 32
	const factCount = 64
	identity := testIdentity(t, true)
	rest, threads, original, path := inspectAnchoredCollectionsN(identity, anchorCount)
	var patchText, oldContent, headContent strings.Builder
	fmt.Fprintf(&patchText, "@@ -1,%d +1,%d @@\n", factCount*2+1, factCount*2+1)
	for index := 0; index < factCount; index++ {
		contextLine := fmt.Sprintf("context-%d", index)
		oldLine := fmt.Sprintf("old-%d", index)
		newLine := fmt.Sprintf("new-%d", index)
		fmt.Fprintf(&patchText, " %s\n-%s\n+%s\n", contextLine, oldLine, newLine)
		fmt.Fprintf(&oldContent, "%s\n%s\n", contextLine, oldLine)
		fmt.Fprintf(&headContent, "%s\n%s\n", contextLine, newLine)
	}
	patchText.WriteString(" context-end\n")
	oldContent.WriteString("context-end\n")
	headContent.WriteString("context-end\n")
	for index := 0; index < anchorCount; index++ {
		line := int64(index*2 + 2)
		rest.items[index].Anchor.Fields.OriginalLine = domain.KnownObservation(line)
		rest.items[index].Anchor.Fields.Range = domain.KnownObservation(domain.LineRange{Start: int(line), End: int(line)})
		threads.threads[index].OriginalLine = domain.KnownObservation(line)
	}
	view := inspectComparisonViewFor(identity, original, path, patchText.String())
	view.files[0].Additions = domain.KnownObservation[int64](factCount)
	view.files[0].Deletions = domain.KnownObservation[int64](factCount)
	view.files[0].Changes = domain.KnownObservation[int64](factCount * 2)
	view.counts = ports.ComparisonFileCounts{Examined: 1, Retained: 1}
	oldBlob, newBlob := mustSHAForInspectTest(t, r1OldBlob), mustSHAForInspectTest(t, r1NewBlob)
	admission := &inspectAdmission{limit: 64 << 20}
	result, _ := runInspectR1(t, identity, rest, threads,
		func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			return view, nil
		}, func(_ context.Context, repository ports.PublicRepositoryIdentity, commit domain.SHA,
			requestedPath domain.RepoPath) (ports.FileVersion, error) {
			content, blob := []byte(oldContent.String()), oldBlob
			if commit == identity.HeadSHA() {
				content, blob = []byte(headContent.String()), newBlob
			}
			return inspectR1Version(repository, commit, requestedPath, content, blob,
				mustSHAForInspectTest(t, r1Tree), factCount*2+1, nil), nil
		}, admission)
	defer result.Release()
	if result.RecordCount() != anchorCount {
		t.Fatalf("record count=%d, want %d", result.RecordCount(), anchorCount)
	}
	for index := range anchorCount {
		record, ok := result.RecordAt(index)
		if !ok || record.PatchVerification() != domain.PatchLineReconstructionVerified || record.ResourceLimited() {
			t.Fatalf("anchor %d failed verified-fact retention: ok=%t patch=%v limited=%t diagnostics=%#v",
				index, ok, record.PatchVerification(), record.ResourceLimited(), result.Diagnostics())
		}
	}
	minimumCorrelationBytes := int64(anchorCount) * (inspectEvidenceBaseBytes + factCount*64 + factCount*32)
	if admission.Peak() < minimumCorrelationBytes {
		t.Fatalf("dense per-anchor evidence was under-admitted: peak=%d want at least=%d", admission.Peak(), minimumCorrelationBytes)
	}
}

func TestInspectR1FatalSanitizationAndAdmissionCleanup(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads, original, path := inspectAnchoredCollections(identity)
	admission := &inspectAdmission{limit: 16 << 20}
	budget := &inspectBudget{deadline: time.Now().Add(time.Minute)}
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) { return rest, nil }),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) { return threads, nil }),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			return inspectComparisonViewFor(identity, original, path, "@@ -1 +1 @@\n-old\n+new\n"), nil
		}),
		inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			return nil, ports.NewBlobError(ports.BlobFailureUnsafeDestination)
		}), admission, budget)
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	result := inspector.Inspect(context.Background(), identity.Target())
	defer result.Release()
	if result.Status != AttemptFatal || result.Identity().Valid() || result.Target().Valid() || result.PinnedHead().Valid() ||
		result.RecordCount() != 0 || result.ReconciliationCounts().LogicalReviewRecords != 0 ||
		result.ReconciliationIssues() != nil || !reflect.DeepEqual(result.CollectionSummary(), ReviewCollectionSummary{}) ||
		result.InvocationBudget() != nil || !hasInspectDiagnostic(result.Diagnostics(), InspectIssueFatalAcquisition) ||
		!result.Retained() || admission.Used() != 0 || rest.Retained() || threads.Retained() {
		t.Fatalf("fatal result leaked data or leases: status=%v records=%d identity=%t admission=%d diagnostics=%#v",
			result.Status, result.RecordCount(), result.Identity().Valid(), admission.Used(), result.Diagnostics())
	}
	result.Release()
	if admission.Used() != 0 {
		t.Fatalf("idempotent release changed admission balance: %d", admission.Used())
	}
}

func TestInspectR1MetadataOnlyFileReadSkipsContentCopy(t *testing.T) {
	identity := testIdentity(t, true)
	original := mustSHAForInspectTest(t, "1111111111111111111111111111111111111111")
	path := mustRepoPath("src/old.go")
	anchor := r1Anchor(original, path)
	anchor.StructuralEligible = false
	anchor.Side = domain.KnownObservation(domain.SideLeft)
	view := inspectR1Comparison(identity, original, path, ports.ComparisonFileStatusModified,
		domain.MissingObservation[domain.RepoPath](), "")
	var copies atomic.Int32
	result, inspector, _, _ := runDirectInspectR1(t, identity, anchor, view,
		func(_ context.Context, repository ports.PublicRepositoryIdentity, commit domain.SHA,
			requestedPath domain.RepoPath) (ports.FileVersion, error) {
			return inspectR1Version(repository, commit, requestedPath, []byte("content\n"),
				mustSHAForInspectTest(t, r1OldBlob), mustSHAForInspectTest(t, r1Tree), 1,
				func() { copies.Add(1) }), nil
		})
	defer result.Release()
	record, ok := result.RecordAt(0)
	if !ok || record.Evidence().Classification() != domain.EvidenceUnknown || copies.Load() != 0 ||
		inspector.replayCalls.Load() != 0 {
		t.Fatalf("unsupported range read copied content or replayed a patch: evidence=%v copies=%d replay=%d",
			record.Evidence().Classification(), copies.Load(), inspector.replayCalls.Load())
	}
}

type inspectR1CancelOnFileAt struct {
	*inspectComparisonView
	cancel context.CancelFunc
}

func (view *inspectR1CancelOnFileAt) FileAt(index int) (ports.ComparisonFileObservation, bool) {
	row, ok := view.inspectComparisonView.FileAt(index)
	view.cancel()
	return row, ok
}

func TestInspectR1CancellationMakesUnstartedWorkExplicit(t *testing.T) {
	identity := testIdentity(t, true)
	original := mustSHAForInspectTest(t, "1111111111111111111111111111111111111111")
	path := mustRepoPath("src/main.go")
	for _, test := range []struct {
		name         string
		cancelInFile bool
		wantCompare  int32
	}{
		{name: "comparison not started"},
		{name: "file group not started", cancelInFile: true, wantCompare: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			admission := &inspectAdmission{limit: 16 << 20}
			var compareCalls, blobCalls atomic.Int32
			budget := &inspectBudget{deadline: time.Now().Add(time.Minute)}
			dependencies := inspectTestDependencies(identity,
				inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) { return nil, nil }),
				inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) { return nil, nil }),
				inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
					compareCalls.Add(1)
					view := inspectComparisonViewFor(identity, original, path, "@@ -1 +1 @@\n-old\n+new\n")
					if test.cancelInFile {
						return nil, fmt.Errorf("comparison wrapper set after local context creation")
					}
					return view, nil
				}),
				inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
					blobCalls.Add(1)
					return nil, nil
				}), admission, budget)
			inspector, err := NewInspector(dependencies)
			if err != nil {
				t.Fatal(err)
			}
			result := newDirectInspectAttempt(t, identity, 1, admission)
			result.records[0].review.Anchor = r1Anchor(original, path)
			provider, cancelProvider := context.WithDeadline(context.Background(), time.Now().Add(time.Minute))
			defer cancelProvider()
			local, cancelLocal := context.WithCancel(provider)
			defer cancelLocal()
			if test.cancelInFile {
				view := inspectComparisonViewFor(identity, original, path, "@@ -1 +1 @@\n-old\n+new\n")
				cancelingView := &inspectR1CancelOnFileAt{inspectComparisonView: view, cancel: cancelLocal}
				dependencies.Comparisons = inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
					compareCalls.Add(1)
					return cancelingView, nil
				})
				inspector, err = NewInspector(dependencies)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				cancelLocal()
			}
			inspector.acquireStructuralEvidence(provider, local, result)
			inspector.markIncompleteRecords(result)
			defer result.Release()
			record, ok := result.RecordAt(0)
			if !ok || result.Status != AttemptPartial || record.Evidence().Classification() != domain.EvidenceUnknown ||
				record.PatchFailure() != patch.VerifyFailureCanceled || compareCalls.Load() != test.wantCompare || blobCalls.Load() != 0 ||
				!hasInspectDiagnostic(result.Diagnostics(), InspectIssueCanceled) {
				t.Fatalf("status=%v evidence=%v patch failure=%q compare=%d blob=%d diagnostics=%#v",
					result.Status, record.Evidence().Classification(), record.PatchFailure(), compareCalls.Load(), blobCalls.Load(), result.Diagnostics())
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var calls atomic.Int32
	unstarted := runBounded(ctx, 4, func(int) { calls.Add(1) })
	if len(unstarted) != 4 || calls.Load() != 0 {
		t.Fatalf("unstarted tasks=%v callbacks=%d", unstarted, calls.Load())
	}
}

func TestInspectR1ConcurrentBorrowedReadersAndClear(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads, original, path := inspectAnchoredCollections(identity)
	oldBlob, newBlob := mustSHAForInspectTest(t, r1OldBlob), mustSHAForInspectTest(t, r1NewBlob)
	result, _ := runInspectR1(t, identity, rest, threads,
		func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			return inspectComparisonViewFor(identity, original, path, "@@ -1 +1 @@\n-old\n+new\n"), nil
		}, func(_ context.Context, repository ports.PublicRepositoryIdentity, commit domain.SHA, requestedPath domain.RepoPath) (ports.FileVersion, error) {
			content, blob := []byte("old\n"), oldBlob
			if commit == identity.HeadSHA() {
				content, blob = []byte("new\n"), newBlob
			}
			return inspectR1Version(repository, commit, requestedPath, content, blob,
				mustSHAForInspectTest(t, r1Tree), 1, nil), nil
		}, &inspectAdmission{limit: 16 << 20})
	defer result.Release()
	handle, ok := result.RecordAt(0)
	if !ok {
		t.Fatal("record handle unavailable")
	}
	var wait sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for range 100 {
				_ = handle.Review()
				_ = handle.Comparison()
				_ = handle.OriginalFile()
				_ = handle.Evidence().Classification()
			}
		}()
	}
	result.ClearStructuralEvidence()
	wait.Wait()
	if handle.Review().Identity.Kind != RecordIdentityUnknown {
		t.Fatal("stale handle exposed a record after clear")
	}
	result.Release()
}
