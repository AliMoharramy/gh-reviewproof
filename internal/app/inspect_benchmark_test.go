package app

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/patch"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

// BenchmarkInspectSynthetic100AnchorsOneFileGroup reports local orchestration
// cost for 100 matched anchors sharing one compare pair, two verified text
// endpoints, and one replayed patch. It does not measure live HTTP or NFR-06.
func BenchmarkInspectSynthetic100AnchorsOneFileGroup(benchmark *testing.B) {
	identity := benchmarkInspectIdentity(benchmark)
	original, _ := domain.ParseSHA("1111111111111111111111111111111111111111")
	path, _ := domain.NewRepoPath("src/main.go")
	oldBlob, _ := domain.ParseSHA("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	headBlob, _ := domain.ParseSHA("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	rootTree, _ := domain.ParseSHA("cccccccccccccccccccccccccccccccccccccccc")
	patchText := "@@ -1 +1 @@\n-old\n+new\n"
	var comparisonCalls, blobCalls, fileHits, fileMisses, fileWaits, replayCalls, peakAdmission atomic.Uint64
	var patchHits, patchMisses atomic.Uint64
	benchmark.ReportAllocs()
	benchmark.ResetTimer()
	for index := 0; index < benchmark.N; index++ {
		rest, threads, _, _ := inspectAnchoredCollectionsN(identity, 100)
		budget := &inspectBudget{deadline: time.Now().Add(time.Minute)}
		admission := &inspectAdmission{limit: 32 << 20}
		dependencies := inspectTestDependencies(identity,
			inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) {
				return rest, nil
			}),
			inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) {
				return threads, nil
			}),
			inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
				comparisonCalls.Add(1)
				return inspectComparisonViewFor(identity, original, path, patchText), nil
			}),
			inspectBlobSourceFunc(func(_ context.Context, repository ports.PublicRepositoryIdentity,
				commit domain.SHA, requestedPath domain.RepoPath) (ports.FileVersion, error) {
				blobCalls.Add(1)
				content, blob := []byte("old\n"), oldBlob
				if commit == identity.HeadSHA() {
					content, blob = []byte("new\n"), headBlob
				}
				return &inspectFileVersion{repository: repository, commit: commit, path: requestedPath,
					content: content, blobSHA: blob, rootTree: rootTree, lineCount: 1}, nil
			}), admission, budget)
		inspector, err := NewInspector(dependencies)
		if err != nil {
			benchmark.Fatal(err)
		}
		result := inspector.Inspect(context.Background(), identity.Target())
		if result.Status != AttemptComplete {
			diagnostics := result.Diagnostics()
			result.Release()
			benchmark.Fatalf("synthetic inspection status = %v, diagnostics = %#v", result.Status, diagnostics)
		}
		stats := result.cache.stats()
		fileHits.Add(stats.FileHits)
		fileMisses.Add(stats.FileMisses)
		fileWaits.Add(stats.FileWaits)
		patchHits.Add(stats.PatchHits)
		patchMisses.Add(stats.PatchMisses)
		replayCalls.Add(inspector.replayCalls.Load())
		peakAdmission.Add(uint64(admission.Peak()))
		result.Release()
	}
	denominator := float64(benchmark.N)
	benchmark.ReportMetric(float64(comparisonCalls.Load())/denominator, "compare_calls/op")
	benchmark.ReportMetric(float64(blobCalls.Load())/denominator, "blob_calls/op")
	benchmark.ReportMetric(float64(fileHits.Load())/denominator, "file_cache_hits/op")
	benchmark.ReportMetric(float64(fileMisses.Load())/denominator, "file_cache_misses/op")
	benchmark.ReportMetric(float64(fileWaits.Load())/denominator, "file_cache_waits/op")
	benchmark.ReportMetric(float64(patchHits.Load())/denominator, "patch_cache_hits/op")
	benchmark.ReportMetric(float64(patchMisses.Load())/denominator, "patch_cache_misses/op")
	benchmark.ReportMetric(float64(replayCalls.Load())/denominator, "patch_replays/op")
	benchmark.ReportMetric(float64(peakAdmission.Load())/denominator, "peak_admitted_B/op")
	benchmark.ReportMetric(0, "modeled_http_attempts/op")
}

// BenchmarkInspectSynthetic50PairsTwoWorkers exercises the maximum distinct
// comparison-pair admission and the fixed two-worker immutable file phase.
// Provider calls are synthetic and do not model HTTP attempts or NFR-06.
func BenchmarkInspectSynthetic50PairsTwoWorkers(benchmark *testing.B) {
	identity := benchmarkInspectIdentity(benchmark)
	const count = MaximumInspectComparisonPairs
	originals := make([]domain.SHA, count)
	paths := make([]domain.RepoPath, count)
	pathsByOriginal := make(map[domain.SHA]domain.RepoPath, count)
	for index := 0; index < count; index++ {
		original, err := domain.ParseSHA(fmt.Sprintf("%040x", index+1))
		if err != nil {
			benchmark.Fatal(err)
		}
		path, err := domain.NewRepoPath(fmt.Sprintf("bench/%03d.go", index))
		if err != nil {
			benchmark.Fatal(err)
		}
		originals[index], paths[index] = original, path
		pathsByOriginal[original] = path
	}
	oldBlob, _ := domain.ParseSHA("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	headBlob, _ := domain.ParseSHA("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	rootTree, _ := domain.ParseSHA("cccccccccccccccccccccccccccccccccccccccc")
	var comparisonCalls, blobCalls, fileMisses, peakAdmission, peakWorkers atomic.Uint64
	benchmark.ReportAllocs()
	benchmark.ResetTimer()
	for iteration := 0; iteration < benchmark.N; iteration++ {
		admission := &inspectAdmission{limit: 32 << 20}
		var active, iterationPeak atomic.Int32
		dependencies := inspectTestDependencies(identity,
			inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) { return nil, nil }),
			inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) { return nil, nil }),
			inspectComparisonSourceFunc(func(_ context.Context, _ ports.PublicRepositoryIdentity,
				original, _ domain.SHA) (ports.ComparisonView, error) {
				comparisonCalls.Add(1)
				view := inspectComparisonViewFor(identity, original, pathsByOriginal[original], "")
				view.files[0].Patch = domain.MissingObservation[string]()
				return view, nil
			}),
			inspectBlobSourceFunc(func(_ context.Context, repository ports.PublicRepositoryIdentity,
				commit domain.SHA, path domain.RepoPath) (ports.FileVersion, error) {
				blobCalls.Add(1)
				current := active.Add(1)
				for old := iterationPeak.Load(); current > old && !iterationPeak.CompareAndSwap(old, current); old = iterationPeak.Load() {
				}
				runtime.Gosched()
				active.Add(-1)
				blob := oldBlob
				if commit == identity.HeadSHA() {
					blob = headBlob
				}
				return &inspectFileVersion{repository: repository, commit: commit, path: path,
					content: []byte("line\n"), blobSHA: blob, rootTree: rootTree, lineCount: 1}, nil
			}), admission, &inspectBudget{deadline: time.Now().Add(time.Minute)})
		inspector, err := NewInspector(dependencies)
		if err != nil {
			benchmark.Fatal(err)
		}
		result := newDirectInspectAttempt(benchmark, identity, count, admission)
		for index := range result.records {
			result.records[index].review.Anchor = domain.ReconciledAnchor{StructuralEligible: true, IdentityTrusted: true, ProvenanceConsistent: true,
				OriginalCommit: domain.KnownObservation(originals[index]), Path: domain.KnownObservation(paths[index])}
		}
		providerContext, cancelProvider := context.WithDeadline(context.Background(), time.Now().Add(time.Minute))
		localContext, cancelLocal := context.WithDeadline(providerContext, time.Now().Add(50*time.Second))
		inspector.acquireStructuralEvidence(providerContext, localContext, result)
		cancelLocal()
		cancelProvider()
		if result.Status == AttemptFatal || result.RecordCount() != count {
			diagnostics := result.Diagnostics()
			result.Release()
			benchmark.Fatalf("synthetic 50-pair attempt failed: status=%v diagnostics=%#v", result.Status, diagnostics)
		}
		stats := result.cache.stats()
		fileMisses.Add(stats.FileMisses)
		peakAdmission.Add(uint64(admission.Peak()))
		for old := peakWorkers.Load(); uint64(iterationPeak.Load()) > old && !peakWorkers.CompareAndSwap(old, uint64(iterationPeak.Load())); old = peakWorkers.Load() {
		}
		result.Release()
	}
	denominator := float64(benchmark.N)
	benchmark.ReportMetric(float64(comparisonCalls.Load())/denominator, "compare_calls/op")
	benchmark.ReportMetric(float64(blobCalls.Load())/denominator, "blob_calls/op")
	benchmark.ReportMetric(float64(fileMisses.Load())/denominator, "file_cache_misses/op")
	benchmark.ReportMetric(float64(peakAdmission.Load())/denominator, "peak_admitted_B/op")
	benchmark.ReportMetric(float64(peakWorkers.Load()), "max_active_file_workers")
	benchmark.ReportMetric(0, "modeled_http_attempts/op")
}

// BenchmarkInspectSyntheticDensePatch exercises a dense synthetic patch
// with many separate removed ranges and pure insertion boundaries shared by
// 100 anchors. It reports diagnostic local costs only; no live performance
// target is implied.
func BenchmarkInspectSyntheticDensePatch(benchmark *testing.B) {
	identity := benchmarkInspectIdentity(benchmark)
	const intervals = 100
	const lineWidth = 1000
	oldContent, headContent, patchText := syntheticDensePatch(intervals, lineWidth)
	if len(patchText) > patch.MaxPatchBytes || len(oldContent) > patch.MaxEndpointBytes || len(headContent) > patch.MaxEndpointBytes {
		benchmark.Fatalf("synthetic dense fixture exceeds accepted input caps: patch=%d old=%d head=%d",
			len(patchText), len(oldContent), len(headContent))
	}
	original, _ := domain.ParseSHA("1111111111111111111111111111111111111111")
	path, _ := domain.NewRepoPath("dense/large.go")
	oldBlob, _ := domain.ParseSHA("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	headBlob, _ := domain.ParseSHA("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	rootTree, _ := domain.ParseSHA("cccccccccccccccccccccccccccccccccccccccc")
	var comparisonCalls, blobCalls, replayCalls, fileMisses, peakAdmission, removedRanges, insertionBoundaries atomic.Uint64
	benchmark.ReportAllocs()
	benchmark.ResetTimer()
	for iteration := 0; iteration < benchmark.N; iteration++ {
		rest, threads, _, _ := inspectAnchoredCollectionsN(identity, 100)
		for index := range rest.items {
			rest.items[index].Anchor.Fields.OriginalCommit = domain.KnownObservation(original)
			rest.items[index].Anchor.Fields.Path = domain.KnownObservation(path)
			threads.threads[index].Path = domain.KnownObservation(path)
		}
		admission := &inspectAdmission{limit: 32 << 20}
		dependencies := inspectTestDependencies(identity,
			inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) {
				return rest, nil
			}),
			inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) {
				return threads, nil
			}),
			inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity,
				domain.SHA, domain.SHA) (ports.ComparisonView, error) {
				comparisonCalls.Add(1)
				view := inspectComparisonViewFor(identity, original, path, patchText)
				view.files[0].Additions = domain.KnownObservation[int64](int64(2 * intervals))
				view.files[0].Deletions = domain.KnownObservation[int64](int64(intervals))
				view.files[0].Changes = domain.KnownObservation[int64](int64(3 * intervals))
				view.counts = ports.ComparisonFileCounts{Examined: 1, Retained: 1}
				return view, nil
			}),
			inspectBlobSourceFunc(func(_ context.Context, repository ports.PublicRepositoryIdentity,
				commit domain.SHA, requestedPath domain.RepoPath) (ports.FileVersion, error) {
				blobCalls.Add(1)
				content, blob, lines := oldContent, oldBlob, int64(3*intervals)
				if commit == identity.HeadSHA() {
					content, blob, lines = headContent, headBlob, int64(4*intervals)
				}
				return &inspectFileVersion{repository: repository, commit: commit, path: requestedPath,
					content: content, blobSHA: blob, rootTree: rootTree, lineCount: lines}, nil
			}), admission, &inspectBudget{deadline: time.Now().Add(time.Minute)})
		inspector, err := NewInspector(dependencies)
		if err != nil {
			benchmark.Fatal(err)
		}
		result := inspector.Inspect(context.Background(), identity.Target())
		if result.Status != AttemptComplete {
			diagnostics := result.Diagnostics()
			result.Release()
			benchmark.Fatalf("synthetic dense inspection failed: diagnostics=%#v", diagnostics)
		}
		record, ok := result.RecordAt(0)
		if !ok {
			result.Release()
			benchmark.Fatal("dense synthetic record was unavailable")
		}
		removed, removedKnown := record.PatchResult().RemovedOldLineIntervals()
		insertions, insertionsKnown := record.PatchResult().PureInsertionBoundaries()
		if !removedKnown || !insertionsKnown || len(removed) != intervals || len(insertions) != intervals {
			result.Release()
			benchmark.Fatalf("dense patch facts removed=%d/%t insertions=%d/%t", len(removed), removedKnown,
				len(insertions), insertionsKnown)
		}
		stats := result.cache.stats()
		fileMisses.Add(stats.FileMisses)
		replayCalls.Add(inspector.replayCalls.Load())
		peakAdmission.Add(uint64(admission.Peak()))
		removedRanges.Add(uint64(len(removed)))
		insertionBoundaries.Add(uint64(len(insertions)))
		result.Release()
	}
	denominator := float64(benchmark.N)
	benchmark.ReportMetric(float64(len(patchText)), "patch_bytes")
	benchmark.ReportMetric(float64(comparisonCalls.Load())/denominator, "compare_calls/op")
	benchmark.ReportMetric(float64(blobCalls.Load())/denominator, "blob_calls/op")
	benchmark.ReportMetric(float64(fileMisses.Load())/denominator, "file_cache_misses/op")
	benchmark.ReportMetric(float64(replayCalls.Load())/denominator, "patch_replays/op")
	benchmark.ReportMetric(float64(removedRanges.Load())/denominator, "removed_ranges/op")
	benchmark.ReportMetric(float64(insertionBoundaries.Load())/denominator, "insertion_boundaries/op")
	benchmark.ReportMetric(float64(peakAdmission.Load())/denominator, "peak_admitted_B/op")
	benchmark.ReportMetric(0, "modeled_http_attempts/op")
}

func syntheticDensePatch(intervals, lineWidth int) ([]byte, []byte, string) {
	var oldContent, headContent, serialized strings.Builder
	oldLine := strings.Repeat("o", lineWidth)
	newLine := strings.Repeat("n", lineWidth)
	insertedLine := strings.Repeat("i", lineWidth)
	for index := 0; index < intervals; index++ {
		oldStart := 3*index + 1
		newStart := 4*index + 1
		oldContent.WriteString(oldLine)
		oldContent.WriteString("\nkeep\nkeep\n")
		headContent.WriteString(newLine)
		headContent.WriteString("\nkeep\n")
		headContent.WriteString(insertedLine)
		headContent.WriteString("\nkeep\n")
		fmt.Fprintf(&serialized, "@@ -%d +%d @@\n-%s\n+%s\n", oldStart, newStart, oldLine, newLine)
		fmt.Fprintf(&serialized, "@@ -%d,0 +%d @@\n+%s\n", oldStart+1, newStart+2, insertedLine)
	}
	return []byte(oldContent.String()), []byte(headContent.String()), serialized.String()
}

// BenchmarkInspectSyntheticNearLimitPatchAdmission confirms that a patch
// near the 2 MiB input cap is rejected before replay when the C14 workspace
// estimate does not fit the shared 32 MiB invocation budget.
func BenchmarkInspectSyntheticNearLimitPatchAdmission(benchmark *testing.B) {
	identity := benchmarkInspectIdentity(benchmark)
	original, _ := domain.ParseSHA("1111111111111111111111111111111111111111")
	path, _ := domain.NewRepoPath("large/near-limit.go")
	lineWidth := patch.MaxEndpointBytes - 128
	oldLine, headLine := strings.Repeat("o", lineWidth), strings.Repeat("n", lineWidth)
	oldContent, headContent := []byte(oldLine+"\n"), []byte(headLine+"\n")
	patchText := fmt.Sprintf("@@ -1 +1 @@\n-%s\n+%s\n", oldLine, headLine)
	if len(patchText) > patch.MaxPatchBytes || len(oldContent) > patch.MaxEndpointBytes || len(headContent) > patch.MaxEndpointBytes {
		benchmark.Fatalf("near-limit fixture exceeds accepted input caps: patch=%d old=%d head=%d",
			len(patchText), len(oldContent), len(headContent))
	}
	oldBlob, _ := domain.ParseSHA("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	headBlob, _ := domain.ParseSHA("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	rootTree, _ := domain.ParseSHA("cccccccccccccccccccccccccccccccccccccccc")
	var comparisonCalls, blobCalls, replayCalls, peakAdmission atomic.Uint64
	benchmark.ReportAllocs()
	benchmark.SetBytes(int64(len(patchText)))
	benchmark.ResetTimer()
	for iteration := 0; iteration < benchmark.N; iteration++ {
		rest, threads, _, _ := inspectAnchoredCollections(identity)
		rest.items[0].Anchor.Fields.OriginalCommit = domain.KnownObservation(original)
		rest.items[0].Anchor.Fields.Path = domain.KnownObservation(path)
		threads.threads[0].Path = domain.KnownObservation(path)
		admission := &inspectAdmission{limit: 32 << 20}
		dependencies := inspectTestDependencies(identity,
			inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) {
				return rest, nil
			}),
			inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) {
				return threads, nil
			}),
			inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity,
				domain.SHA, domain.SHA) (ports.ComparisonView, error) {
				comparisonCalls.Add(1)
				view := inspectComparisonViewFor(identity, original, path, patchText)
				view.files[0].Additions = domain.KnownObservation[int64](1)
				view.files[0].Deletions = domain.KnownObservation[int64](1)
				view.files[0].Changes = domain.KnownObservation[int64](2)
				return view, nil
			}),
			inspectBlobSourceFunc(func(_ context.Context, repository ports.PublicRepositoryIdentity,
				commit domain.SHA, requestedPath domain.RepoPath) (ports.FileVersion, error) {
				blob, content := oldBlob, oldContent
				if commit == identity.HeadSHA() {
					blob, content = headBlob, headContent
				}
				blobCalls.Add(1)
				return &inspectFileVersion{repository: repository, commit: commit, path: requestedPath,
					content: content, blobSHA: blob, rootTree: rootTree, lineCount: 1}, nil
			}), admission, &inspectBudget{deadline: time.Now().Add(time.Minute)})
		inspector, err := NewInspector(dependencies)
		if err != nil {
			benchmark.Fatal(err)
		}
		result := inspector.Inspect(context.Background(), identity.Target())
		record, ok := result.RecordAt(0)
		if result.Status != AttemptPartial || !ok || record.PatchFailure() != patch.VerifyFailureResourceLimit ||
			inspector.replayCalls.Load() != 0 || !hasInspectDiagnostic(result.Diagnostics(), InspectIssueResourceAdmission) {
			diagnostics := result.Diagnostics()
			result.Release()
			benchmark.Fatalf("near-limit admission did not abstain before replay: status=%v diagnostics=%#v", result.Status, diagnostics)
		}
		peakAdmission.Add(uint64(admission.Peak()))
		replayCalls.Add(inspector.replayCalls.Load())
		result.Release()
	}
	denominator := float64(benchmark.N)
	benchmark.ReportMetric(float64(len(patchText)), "patch_bytes")
	benchmark.ReportMetric(float64(comparisonCalls.Load())/denominator, "compare_calls/op")
	benchmark.ReportMetric(float64(blobCalls.Load())/denominator, "blob_calls/op")
	benchmark.ReportMetric(float64(replayCalls.Load())/denominator, "patch_replays/op")
	benchmark.ReportMetric(float64(peakAdmission.Load())/denominator, "peak_admitted_B/op")
	benchmark.ReportMetric(0, "modeled_http_attempts/op")
}

func benchmarkInspectIdentity(benchmark *testing.B) ports.PRIdentity {
	benchmark.Helper()
	target, err := domain.NewTarget("owner", "repo", 17)
	if err != nil {
		benchmark.Fatal(err)
	}
	repository, err := ports.NewPublicRepositoryIdentity(target)
	if err != nil {
		benchmark.Fatal(err)
	}
	head, err := domain.ParseSHA("0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		benchmark.Fatal(err)
	}
	author, err := ports.NewAuthorLogin("review-author")
	if err != nil {
		benchmark.Fatal(err)
	}
	observation, err := ports.NewPRObservation(target, ports.PRStateOpen, author, head,
		time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	if err != nil {
		benchmark.Fatal(err)
	}
	identity, err := ports.NewPRIdentity(repository, observation)
	if err != nil {
		benchmark.Fatal(err)
	}
	return identity
}
