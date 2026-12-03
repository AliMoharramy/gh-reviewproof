package github

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func TestBlobAdapterReusesCommitAndTreeIndexesAcrossTwentyFiles(t *testing.T) {
	const fileCount = 20
	entries := make([]blobTestTreeEntry, 0, fileCount)
	for index := 0; index < fileCount; index++ {
		entries = append(entries, blobTestTreeEntry{
			path: fmt.Sprintf("file-%02d.txt", index), mode: "100644", typeName: "blob", sha: blobTestHelloSHA,
		})
	}
	commitCalls, treeCalls, contentCalls := 0, 0, 0
	var mu sync.Mutex
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case request.URL.Path == "/repos/Owner/Repo_Name/git/commits/"+blobTestCommitSHA:
			commitCalls++
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case request.URL.Path == "/repos/Owner/Repo_Name/git/trees/"+blobTestRootSHA:
			treeCalls++
			return blobResponse(request, blobTreeJSON(blobTestRootSHA, entries, false))
		case strings.HasPrefix(request.URL.Path, "/repos/Owner/Repo_Name/contents/"):
			contentCalls++
			path := strings.TrimPrefix(request.URL.Path, "/repos/Owner/Repo_Name/contents/")
			return blobResponse(request, blobContentsJSON(path, blobTestHelloSHA, []byte("hello")))
		default:
			return nil, fmt.Errorf("unexpected cache test operation %q", request.URL.Path)
		}
	})
	if !adapter.SupportsImmutableTreeCache() {
		t.Fatal("adapter did not report its active immutable tree cache")
	}
	peakRetained := int64(0)
	for index := 0; index < fileCount; index++ {
		path := fmt.Sprintf("file-%02d.txt", index)
		view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, path))
		if err != nil || view == nil {
			t.Fatalf("ReadFile(%q) = %v, %v", path, view, err)
		}
		if view.ReturnedCommitSHA() != domain.KnownObservation(blobTestSHA(t, blobTestCommitSHA)) ||
			view.RootTreeSHA() != domain.KnownObservation(blobTestSHA(t, blobTestRootSHA)) || view.TraversalCount() != 1 {
			view.Release()
			t.Fatalf("cached acquisition lost commit/root/traversal provenance for %q", path)
		}
		traversal, ok := view.TraversalAt(0)
		if !ok || traversal.RequestedTreeSHA != blobTestSHA(t, blobTestRootSHA) ||
			traversal.ReturnedTreeSHA != domain.KnownObservation(blobTestSHA(t, blobTestRootSHA)) ||
			traversal.Truncated != domain.KnownObservation(false) || traversal.PathSegment != path ||
			traversal.EntryCount != domain.KnownObservation[int64](fileCount) || !traversal.Entry.Known() ||
			traversal.Entry.Value.PathSegment != path || traversal.Entry.Value.ObjectSHA != blobTestSHA(t, blobTestHelloSHA) {
			view.Release()
			t.Fatalf("cached traversal provenance for %q = %+v, %t", path, traversal, ok)
		}
		if view.Provenance() != (ports.BlobProvenance{
			Provider: ports.BlobProviderGitHub, CommitSource: ports.BlobEndpointGitCommit,
			TreeSource: ports.BlobEndpointGitTree, ContentSource: ports.BlobEndpointRepositoryContents,
		}) {
			view.Release()
			t.Fatalf("cached provenance endpoints = %+v", view.Provenance())
		}
		if used := budget.RetainedPayloads().Used(); used > peakRetained {
			peakRetained = used
		}
		view.Release()
	}
	repeated, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "file-00.txt"))
	if err != nil || repeated == nil || repeated.VerifiedBlobSHA() != domain.KnownObservation(blobTestSHA(t, blobTestHelloSHA)) {
		t.Fatalf("repeated same-file read = %v, %v", repeated, err)
	}
	repeated.Release()
	stats := adapter.cache.statsSnapshot()
	peakRetained = max(peakRetained, budget.RetainedPayloads().PeakUsed())
	mu.Lock()
	gotCommitCalls, gotTreeCalls, gotContentCalls := commitCalls, treeCalls, contentCalls
	mu.Unlock()
	t.Logf("twenty-file operations commit=%d tree=%d contents=%d cache=%+v peak_admitted_retained_bytes=%d",
		gotCommitCalls, gotTreeCalls, gotContentCalls, stats, peakRetained)
	if gotCommitCalls != 1 || gotTreeCalls != 1 || gotContentCalls != fileCount+1 || budget.RequestCount() != fileCount+3 ||
		stats.commitMisses != 1 || stats.commitHits != fileCount || stats.treeMisses != 1 || stats.treeHits != fileCount ||
		stats.producerCount != 2 || stats.activeProducers != 0 || stats.maximumActiveProducers != 1 {
		budget.Release()
		t.Fatalf("operation/cache counts commit=%d tree=%d contents=%d budget=%d stats=%+v",
			gotCommitCalls, gotTreeCalls, gotContentCalls, budget.RequestCount(), stats)
	}
	if budget.RetainedPayloads().Used() == 0 {
		t.Fatal("successful immutable entries were not retained until invocation end")
	}
	budget.Release()
	budget.Release()
	if budget.RetainedPayloads().Used() != 0 || adapter.SupportsImmutableTreeCache() {
		t.Fatalf("invocation release left cache bytes/support active: used=%d supported=%t",
			budget.RetainedPayloads().Used(), adapter.SupportsImmutableTreeCache())
	}
}

func TestBlobAdapterKeepsCachesIsolatedAcrossInvocationBudgets(t *testing.T) {
	var mu sync.Mutex
	commitCalls, treeCalls, contentCalls := 0, 0, 0
	transport := func(request *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			commitCalls++
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			treeCalls++
			return blobResponse(request, blobTreeJSON(blobTestRootSHA,
				[]blobTestTreeEntry{{path: "one.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA}}, false))
		case "/repos/Owner/Repo_Name/contents/one.txt":
			contentCalls++
			return blobResponse(request, blobContentsJSON("one.txt", blobTestHelloSHA, []byte("hello")))
		default:
			return nil, fmt.Errorf("unexpected isolation test operation %q", request.URL.Path)
		}
	}
	for index := 0; index < 2; index++ {
		budget := testBudget(t)
		adapter := blobTestAdapter(t, budget, transport)
		view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "one.txt"))
		if err != nil || view == nil {
			t.Fatalf("invocation %d ReadFile = %v, %v", index, view, err)
		}
		view.Release()
		budget.Release()
	}
	if commitCalls != 2 || treeCalls != 2 || contentCalls != 2 {
		t.Fatalf("fresh invocation reused prior cache: commit=%d tree=%d contents=%d", commitCalls, treeCalls, contentCalls)
	}
}

func TestBlobAdapterReusesSharedSubtreeAcrossDifferentCommits(t *testing.T) {
	const secondCommitSHA = "2222222222222222222222222222222222222222"
	var mu sync.Mutex
	commitCalls, rootCalls, childCalls, contentCalls := 0, 0, 0, 0
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			commitCalls++
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/commits/" + secondCommitSHA:
			commitCalls++
			return blobResponse(request, blobCommitJSON(secondCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			rootCalls++
			return blobResponse(request, blobTreeJSON(blobTestRootSHA,
				[]blobTestTreeEntry{{path: "nested", mode: "040000", typeName: "tree", sha: blobTestChildSHA}}, false))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestChildSHA:
			childCalls++
			return blobResponse(request, blobTreeJSON(blobTestChildSHA,
				[]blobTestTreeEntry{{path: "file.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA}}, false))
		case "/repos/Owner/Repo_Name/contents/nested/file.txt":
			contentCalls++
			return blobResponse(request, blobContentsJSON("nested/file.txt", blobTestHelloSHA, []byte("hello")))
		default:
			return nil, fmt.Errorf("unexpected shared subtree operation %q", request.URL.Path)
		}
	})
	for _, commit := range []string{blobTestCommitSHA, secondCommitSHA} {
		view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, commit), blobTestPath(t, "nested/file.txt"))
		if err != nil || view == nil || view.TraversalCount() != 2 {
			t.Fatalf("shared subtree ReadFile(%s) = %v, %v", commit, view, err)
		}
		for index := 0; index < view.TraversalCount(); index++ {
			traversal, ok := view.TraversalAt(index)
			if !ok || !traversal.ReturnedTreeSHA.Known() || traversal.RequestedTreeSHA != traversal.ReturnedTreeSHA.Value {
				view.Release()
				t.Fatalf("shared subtree traversal lost exact SHA provenance: %+v", traversal)
			}
		}
		view.Release()
	}
	stats := adapter.cache.statsSnapshot()
	mu.Lock()
	defer mu.Unlock()
	t.Logf("shared-subtree operations commit=%d root_tree=%d child_tree=%d contents=%d cache=%+v peak_admitted_retained_bytes=%d",
		commitCalls, rootCalls, childCalls, contentCalls, stats, budget.RetainedPayloads().PeakUsed())
	if commitCalls != 2 || rootCalls != 1 || childCalls != 1 || contentCalls != 2 ||
		stats.commitMisses != 2 || stats.commitHits != 0 || stats.treeMisses != 2 || stats.treeHits != 2 {
		budget.Release()
		t.Fatalf("shared subtree was not reused: commit=%d root=%d child=%d contents=%d stats=%+v",
			commitCalls, rootCalls, childCalls, contentCalls, stats)
	}
	budget.Release()
}

func TestInvocationReleaseWaitsForSharedTreePayloadCleanup(t *testing.T) {
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("unexpected lifecycle test request %q", request.URL.Path)
	})
	repositoryKey, ok := immutableRepository(blobTestRepository(t))
	if !ok {
		t.Fatal("test repository did not produce an immutable cache key")
	}
	treeSHA := blobTestSHA(t, blobTestRootSHA)
	shaKey, ok := immutableSHA(treeSHA)
	if !ok {
		t.Fatal("test tree SHA did not produce an immutable cache key")
	}
	treeKey := immutableTreeKey{repository: repositoryKey, tree: shaKey}
	producer := adapter.cache.acquireTree(context.Background(), treeKey, treeSHA, "file.txt")
	if producer.flight == nil {
		t.Fatal("tree producer flight was not created")
	}
	waiterResult := make(chan immutableTreeLookup, 1)
	go func() {
		waiterResult <- adapter.cache.acquireTree(context.Background(), treeKey, treeSHA, "file.txt")
	}()
	waitForCacheStat(t, adapter.cache, func(stats immutableCacheStats) bool { return stats.treeWaits == 1 })
	adapter.cache.dropTreeCandidate(producer.flight)
	payloadData := []byte("{}")
	payloadLease, err := budget.RetainedPayloads().Reserve(int64(len(payloadData)))
	if err != nil {
		t.Fatal(err)
	}
	payload := &Payload{state: &payloadState{data: payloadData, lease: payloadLease}}
	if !adapter.cache.completeTree(producer.flight, nil, 0, payload, "") {
		t.Fatal("tree response was not retained for the registered waiter")
	}
	waiter := <-waiterResult
	if waiter.failure != "" || waiter.sharedTree != payload || waiter.flight != producer.flight {
		t.Fatalf("tree waiter did not receive shared payload: %+v", waiter)
	}

	payload.state.mu.RLock()
	payloadLocked := true
	defer func() {
		if payloadLocked {
			payload.state.mu.RUnlock()
		}
	}()
	waiterFinished := make(chan struct{})
	go func() {
		adapter.cache.finishTreeWait(waiter.flight)
		close(waiterFinished)
	}()
	waitForFlightTreeWaiters(t, adapter.cache, producer.flight, 0)

	releaseFinished := make(chan struct{})
	go func() {
		budget.Release()
		close(releaseFinished)
	}()
	waitForCacheReleaseStarted(t, adapter.cache)
	select {
	case <-releaseFinished:
		t.Fatal("invocation release returned before the shared payload lease was released")
	case <-time.After(100 * time.Millisecond):
	}
	payload.state.mu.RUnlock()
	payloadLocked = false
	select {
	case <-waiterFinished:
	case <-time.After(5 * time.Second):
		t.Fatal("shared tree waiter cleanup did not finish")
	}
	select {
	case <-releaseFinished:
	case <-time.After(5 * time.Second):
		t.Fatal("invocation release did not finish after shared payload cleanup")
	}
	if payload.Bytes() != nil || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("release left shared payload bytes: payload=%q retained=%d",
			payload.Bytes(), budget.RetainedPayloads().Used())
	}
}

func waitForFlightTreeWaiters(t *testing.T, cache *immutableObjectCache, flight *immutableCacheFlight, count int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cache.mu.Lock()
		got := flight.treeWaiters
		cache.mu.Unlock()
		if got == count {
			return
		}
		time.Sleep(time.Millisecond)
	}
	cache.mu.Lock()
	got := flight.treeWaiters
	cache.mu.Unlock()
	t.Fatalf("tree flight waiters = %d, want %d", got, count)
}

func waitForCacheReleaseStarted(t *testing.T, cache *immutableObjectCache) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cache.mu.Lock()
		started := cache.releaseStarted
		cache.mu.Unlock()
		if started {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("invocation cache release did not start")
}

func TestBlobAdapterReusesOneTreeSHAForDifferentPathsAndRepositoriesStayIsolated(t *testing.T) {
	otherTarget, err := domain.NewTarget("OtherOwner", "Other_Repo", 17)
	if err != nil {
		t.Fatal(err)
	}
	otherRepository, err := ports.NewPublicRepositoryIdentity(otherTarget)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	commitCalls, rootCalls, childCalls, contentCalls := 0, 0, 0, 0
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA,
			"/repos/OtherOwner/Other_Repo/git/commits/" + blobTestCommitSHA:
			commitCalls++
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			rootCalls++
			return blobResponse(request, blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{
				{path: "first", mode: "040000", typeName: "tree", sha: blobTestChildSHA},
				{path: "second", mode: "040000", typeName: "tree", sha: blobTestChildSHA},
			}, false))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestChildSHA:
			childCalls++
			return blobResponse(request, blobTreeJSON(blobTestChildSHA, []blobTestTreeEntry{
				{path: "one.go", mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
				{path: "two.go", mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
			}, false))
		case "/repos/Owner/Repo_Name/contents/first/one.go", "/repos/Owner/Repo_Name/contents/second/two.go",
			"/repos/OtherOwner/Other_Repo/contents/first/one.go",
			"/repos/OtherOwner/Other_Repo/git/trees/" + blobTestRootSHA,
			"/repos/OtherOwner/Other_Repo/git/trees/" + blobTestChildSHA:
			if strings.Contains(request.URL.Path, "/contents/") {
				contentCalls++
				path := strings.TrimPrefix(request.URL.Path, "/repos/Owner/Repo_Name/contents/")
				path = strings.TrimPrefix(path, "/repos/OtherOwner/Other_Repo/contents/")
				return blobResponse(request, blobContentsJSON(path, blobTestHelloSHA, []byte("hello")))
			}
			if strings.HasSuffix(request.URL.Path, "/"+blobTestRootSHA) {
				rootCalls++
				return blobResponse(request, blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{
					{path: "first", mode: "040000", typeName: "tree", sha: blobTestChildSHA},
					{path: "second", mode: "040000", typeName: "tree", sha: blobTestChildSHA},
				}, false))
			}
			childCalls++
			return blobResponse(request, blobTreeJSON(blobTestChildSHA, []blobTestTreeEntry{
				{path: "one.go", mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
				{path: "two.go", mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
			}, false))
		default:
			return nil, fmt.Errorf("unexpected tree/repository key operation %q", request.URL.Path)
		}
	})
	for _, item := range []struct {
		repository ports.PublicRepositoryIdentity
		path       string
	}{
		{repository: blobTestRepository(t), path: "first/one.go"},
		{repository: blobTestRepository(t), path: "second/two.go"},
		{repository: otherRepository, path: "first/one.go"},
	} {
		view, readErr := adapter.ReadFile(context.Background(), item.repository, blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, item.path))
		if view == nil || view.IdentityState() != ports.FileIdentityRegularFile || readErr != nil {
			t.Fatalf("ReadFile(%s/%s) = %v, %v", item.repository.Target().Repository(), item.path, view, readErr)
		}
		view.Release()
	}
	mu.Lock()
	defer mu.Unlock()
	if commitCalls != 2 || rootCalls != 2 || childCalls != 2 || contentCalls != 3 || budget.RequestCount() != 9 {
		budget.Release()
		t.Fatalf("repository/path scoped operations commit=%d root=%d child=%d contents=%d requests=%d",
			commitCalls, rootCalls, childCalls, contentCalls, budget.RequestCount())
	}
	stats := adapter.cache.statsSnapshot()
	if stats.commitMisses != 2 || stats.commitHits != 1 || stats.treeMisses != 4 || stats.treeHits != 2 {
		budget.Release()
		t.Fatalf("repository/path scoped cache stats = %+v", stats)
	}
	budget.Release()
}

func TestBlobAdapterCachesConfirmedAbsenceButNotIncompleteTrees(t *testing.T) {
	t.Run("complete cached tree confirms absence", func(t *testing.T) {
		commitCalls, treeCalls, contentCalls := 0, 0, 0
		budget := testBudget(t)
		adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
			switch request.URL.Path {
			case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
				commitCalls++
				return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
			case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
				treeCalls++
				return blobResponse(request, blobTreeJSON(blobTestRootSHA, nil, false))
			case "/repos/Owner/Repo_Name/contents/missing.txt":
				contentCalls++
				return blobResponse(request, blobContentsJSON("missing.txt", blobTestHelloSHA, []byte("hello")))
			default:
				return nil, fmt.Errorf("unexpected absence operation %q", request.URL.Path)
			}
		})
		for attempt := 0; attempt < 2; attempt++ {
			view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "missing.txt"))
			if view == nil || view.IdentityState() != ports.FileIdentityPathAbsent ||
				view.TerminalEntry().State != domain.ObservationMissing {
				t.Fatalf("complete cached absence attempt %d = view %v, err %v", attempt, view, err)
			}
			requireBlobFailure(t, err, ports.BlobFailurePathAbsent)
			view.Release()
		}
		if commitCalls != 1 || treeCalls != 1 || contentCalls != 0 || budget.RequestCount() != 2 {
			t.Fatalf("confirmed absence operation counts commit=%d tree=%d contents=%d requests=%d",
				commitCalls, treeCalls, contentCalls, budget.RequestCount())
		}
		budget.Release()
	})

	t.Run("truncated tree remains unknown and is retried", func(t *testing.T) {
		commitCalls, treeCalls := 0, 0
		budget := testBudget(t)
		adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
			switch request.URL.Path {
			case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
				commitCalls++
				return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
			case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
				treeCalls++
				return blobResponse(request, blobTreeJSON(blobTestRootSHA, nil, treeCalls == 1))
			default:
				return nil, fmt.Errorf("unexpected incomplete tree operation %q", request.URL.Path)
			}
		})
		for attempt := 0; attempt < 2; attempt++ {
			view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "missing.txt"))
			if view == nil {
				t.Fatalf("incomplete tree attempt %d returned no partial view: %v", attempt, err)
			}
			if attempt == 0 {
				requireBlobFailure(t, err, ports.BlobFailureTreeTruncated)
				if view.IdentityState() == ports.FileIdentityPathAbsent || view.TerminalEntry().State == domain.ObservationMissing {
					view.Release()
					t.Fatal("truncated tree established path absence")
				}
			} else {
				requireBlobFailure(t, err, ports.BlobFailurePathAbsent)
				if view.IdentityState() != ports.FileIdentityPathAbsent || view.TerminalEntry().State != domain.ObservationMissing {
					view.Release()
					t.Fatal("complete retry did not establish exact path absence")
				}
			}
			view.Release()
		}
		if commitCalls != 1 || treeCalls != 2 || budget.RequestCount() != 3 {
			t.Fatalf("truncated tree was cached: commit=%d tree=%d requests=%d", commitCalls, treeCalls, budget.RequestCount())
		}
		budget.Release()
	})
}

func TestBlobAdapterDoesNotCacheInvalidTreeResponses(t *testing.T) {
	invalidTrees := []struct {
		name string
		body func() []byte
		want ports.BlobFailureKind
	}{
		{name: "returned SHA mismatch", body: func() []byte {
			return blobTreeJSON(blobTestChildSHA, []blobTestTreeEntry{{path: "file.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA}}, false)
		}, want: ports.BlobFailureTreeIdentityConflict},
		{name: "duplicate names", body: func() []byte {
			return blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{
				{path: "file.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
				{path: "file.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
			}, false)
		}, want: ports.BlobFailureConflictingObservation},
		{name: "invalid nonselected entry", body: func() []byte {
			return blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{
				{path: "requested.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
				{path: "invalid/segment", mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
			}, false)
		}, want: ports.BlobFailureInvalidMetadata},
		{name: "truncated metadata", body: func() []byte {
			return blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: "requested.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA}}, true)
		}, want: ports.BlobFailureTreeTruncated},
	}
	for _, test := range invalidTrees {
		t.Run(test.name, func(t *testing.T) {
			treeCalls, contentCalls := 0, 0
			budget := testBudget(t)
			adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
				switch request.URL.Path {
				case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
					return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
				case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
					treeCalls++
					if treeCalls == 1 {
						return blobResponse(request, test.body())
					}
					return blobResponse(request, blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{
						{path: "requested.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
					}, false))
				case "/repos/Owner/Repo_Name/contents/requested.txt":
					contentCalls++
					return blobResponse(request, blobContentsJSON("requested.txt", blobTestHelloSHA, []byte("hello")))
				default:
					return nil, fmt.Errorf("unexpected invalid tree operation %q", request.URL.Path)
				}
			})
			for attempt := 0; attempt < 2; attempt++ {
				view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "requested.txt"))
				if view == nil {
					t.Fatalf("attempt %d returned no view: %v", attempt, err)
				}
				if attempt == 0 {
					requireBlobFailure(t, err, test.want)
				} else if err != nil || view.IdentityState() != ports.FileIdentityRegularFile {
					view.Release()
					t.Fatalf("valid retry after %s failed: state=%v err=%v", test.name, view.IdentityState(), err)
				}
				view.Release()
			}
			if treeCalls != 2 || contentCalls != 1 || budget.RequestCount() != 4 {
				t.Fatalf("invalid tree was retained: tree=%d contents=%d requests=%d", treeCalls, contentCalls, budget.RequestCount())
			}
			budget.Release()
		})
	}
}

func TestBlobAdapterRetriesTransientCommitFailureWithoutPoisoningCache(t *testing.T) {
	commitCalls, treeCalls, contentCalls := 0, 0, 0
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			commitCalls++
			if commitCalls <= 3 {
				return nil, io.ErrUnexpectedEOF
			}
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			treeCalls++
			return blobResponse(request, blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{
				{path: "file.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
			}, false))
		case "/repos/Owner/Repo_Name/contents/file.txt":
			contentCalls++
			return blobResponse(request, blobContentsJSON("file.txt", blobTestHelloSHA, []byte("hello")))
		default:
			return nil, fmt.Errorf("unexpected transient test operation %q", request.URL.Path)
		}
	})
	first, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "file.txt"))
	if first == nil {
		t.Fatal("failed commit acquisition did not return partial view")
	}
	requireBlobFailure(t, err, ports.BlobFailureTransport)
	first.Release()
	second, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "file.txt"))
	if err != nil || second == nil || second.IdentityState() != ports.FileIdentityRegularFile {
		t.Fatalf("successful retry after transient commit failure = %v, %v", second, err)
	}
	second.Release()
	if commitCalls != 4 || treeCalls != 1 || contentCalls != 1 || budget.RequestCount() != 6 {
		t.Fatalf("transient commit result poisoned cache: commit=%d tree=%d contents=%d requests=%d",
			commitCalls, treeCalls, contentCalls, budget.RequestCount())
	}
	budget.Release()
}

func TestBlobAdapterDoesNotCacheMismatchedCommitIdentity(t *testing.T) {
	const mismatchedCommitSHA = "3333333333333333333333333333333333333333"
	commitCalls, treeCalls, contentCalls := 0, 0, 0
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			commitCalls++
			if commitCalls == 1 {
				return blobResponse(request, blobCommitJSON(mismatchedCommitSHA, blobTestRootSHA))
			}
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			treeCalls++
			return blobResponse(request, blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{
				{path: "file.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
			}, false))
		case "/repos/Owner/Repo_Name/contents/file.txt":
			contentCalls++
			return blobResponse(request, blobContentsJSON("file.txt", blobTestHelloSHA, []byte("hello")))
		default:
			return nil, fmt.Errorf("unexpected mismatched commit operation %q", request.URL.Path)
		}
	})
	first, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "file.txt"))
	if first == nil {
		t.Fatal("mismatched commit response did not retain bounded partial evidence")
	}
	requireBlobFailure(t, err, ports.BlobFailureCommitIdentityConflict)
	first.Release()
	second, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "file.txt"))
	if second == nil || err != nil || second.IdentityState() != ports.FileIdentityRegularFile {
		t.Fatalf("valid retry after mismatched commit = %v, %v", second, err)
	}
	second.Release()
	if commitCalls != 2 || treeCalls != 1 || contentCalls != 1 || budget.RequestCount() != 4 {
		t.Fatalf("mismatched commit was retained: commit=%d tree=%d contents=%d requests=%d",
			commitCalls, treeCalls, contentCalls, budget.RequestCount())
	}
	budget.Release()
}

func TestBlobAdapterSingleProducerSharesCommitAndTreeLookups(t *testing.T) {
	commitStarted, releaseCommit := make(chan struct{}), make(chan struct{})
	treeStarted, releaseTree := make(chan struct{}), make(chan struct{})
	var commitOnce, treeOnce sync.Once
	var mu sync.Mutex
	commitCalls, treeCalls, contentCalls := 0, 0, 0
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
		mu.Lock()
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			commitCalls++
			mu.Unlock()
			commitOnce.Do(func() { close(commitStarted) })
			select {
			case <-releaseCommit:
				return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
			case <-request.Context().Done():
				return nil, request.Context().Err()
			}
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			treeCalls++
			mu.Unlock()
			treeOnce.Do(func() { close(treeStarted) })
			select {
			case <-releaseTree:
				return blobResponse(request, blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{
					{path: "one.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
				}, false))
			case <-request.Context().Done():
				return nil, request.Context().Err()
			}
		case "/repos/Owner/Repo_Name/contents/one.txt":
			contentCalls++
			mu.Unlock()
			return blobResponse(request, blobContentsJSON("one.txt", blobTestHelloSHA, []byte("hello")))
		default:
			mu.Unlock()
			return nil, fmt.Errorf("unexpected singleflight operation %q", request.URL.Path)
		}
	})
	type readResult struct {
		view ports.FileVersion
		err  error
	}
	results := make(chan readResult, 2)
	read := func() {
		view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "one.txt"))
		results <- readResult{view: view, err: err}
	}
	go read()
	select {
	case <-commitStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("first commit producer did not start")
	}
	go read()
	waitForCacheStat(t, adapter.cache, func(stats immutableCacheStats) bool { return stats.commitWaits >= 1 })
	close(releaseCommit)
	select {
	case <-treeStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("first tree producer did not start")
	}
	waitForCacheStat(t, adapter.cache, func(stats immutableCacheStats) bool { return stats.treeWaits >= 1 })
	close(releaseTree)
	for index := 0; index < 2; index++ {
		select {
		case result := <-results:
			if result.view == nil || result.err != nil || result.view.IdentityState() != ports.FileIdentityRegularFile {
				t.Fatalf("concurrent ReadFile result = %v, %v", result.view, result.err)
			}
			result.view.Release()
		case <-time.After(5 * time.Second):
			t.Fatal("concurrent cache consumer did not finish")
		}
	}
	stats := adapter.cache.statsSnapshot()
	mu.Lock()
	gotCommit, gotTree, gotContents := commitCalls, treeCalls, contentCalls
	mu.Unlock()
	t.Logf("two-worker operations commit=%d tree=%d contents=%d requests=%d cache=%+v peak_admitted_retained_bytes=%d",
		gotCommit, gotTree, gotContents, budget.RequestCount(), stats, budget.RetainedPayloads().PeakUsed())
	if gotCommit != 1 || gotTree != 1 || gotContents != 2 || stats.commitWaits == 0 || stats.treeWaits == 0 ||
		stats.maximumActiveProducers > maximumImmutableCacheFlights || budget.RequestCount() != 4 {
		budget.Release()
		t.Fatalf("singleflight operations commit=%d tree=%d contents=%d requests=%d stats=%+v",
			gotCommit, gotTree, gotContents, budget.RequestCount(), stats)
	}
	budget.Release()
}

func TestBlobAdapterSharesMemoryRefusalBeforeTreeIndexRetention(t *testing.T) {
	const entryCount = 35_000
	entries := make([]blobTestTreeEntry, entryCount)
	for index := range entries {
		entries[index] = blobTestTreeEntry{
			path: fmt.Sprintf("entry-%05d.txt", index), mode: "100644", typeName: "blob", sha: blobTestHelloSHA,
		}
	}
	treeBody := blobTreeJSON(blobTestRootSHA, entries, false)
	treeStarted, releaseTree := make(chan struct{}), make(chan struct{})
	var treeOnce sync.Once
	var mu sync.Mutex
	commitCalls, treeCalls, contentCalls := 0, 0, 0
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			mu.Lock()
			commitCalls++
			mu.Unlock()
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			mu.Lock()
			treeCalls++
			mu.Unlock()
			treeOnce.Do(func() { close(treeStarted) })
			select {
			case <-releaseTree:
				return blobResponse(request, treeBody)
			case <-request.Context().Done():
				return nil, request.Context().Err()
			}
		case "/repos/Owner/Repo_Name/contents/entry-34999.txt":
			mu.Lock()
			contentCalls++
			mu.Unlock()
			return blobResponse(request, blobContentsJSON("entry-34999.txt", blobTestHelloSHA, []byte("hello")))
		default:
			return nil, fmt.Errorf("unexpected cache-admission operation %q", request.URL.Path)
		}
	})
	// Leave enough shared budget for the bounded uncached parser's two-payload
	// workspace, while making the larger retained tree index reservation fail.
	fillerBytes := retainedPayloadLimit - int64(len(treeBody))*3 - int64(len(treeBody))/5 - (1 << 20)
	filler, err := budget.RetainedPayloads().Reserve(fillerBytes)
	if err != nil {
		t.Fatalf("reserve synthetic cache pressure: %v", err)
	}
	defer filler.Release()

	repository := blobTestRepository(t)
	commit := blobTestSHA(t, blobTestCommitSHA)
	path := blobTestPath(t, "entry-34999.txt")
	type readResult struct {
		view ports.FileVersion
		err  error
	}
	results := make(chan readResult, 2)
	read := func() {
		view, readErr := adapter.ReadFile(context.Background(), repository, commit, path)
		results <- readResult{view: view, err: readErr}
	}
	go read()
	select {
	case <-treeStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("tree producer did not start under cache pressure")
	}
	go read()
	waitForCacheStat(t, adapter.cache, func(stats immutableCacheStats) bool { return stats.treeWaits >= 1 })
	close(releaseTree)
	for index := 0; index < 2; index++ {
		select {
		case result := <-results:
			if result.view == nil {
				t.Fatalf("cache-pressure ReadFile[%d] = %v, %v; stats=%+v used=%d filler=%d tree_payload=%d",
					index, result.view, result.err, adapter.cache.statsSnapshot(), budget.RetainedPayloads().Used(), filler.Size(), len(treeBody))
			}
			requireBlobFailure(t, result.err, ports.BlobFailureResourceLimit)
			result.view.Release()
		case <-time.After(10 * time.Second):
			t.Fatal("cache-pressure concurrent consumer did not finish")
		}
	}
	mu.Lock()
	gotCommit, gotTree, gotContents := commitCalls, treeCalls, contentCalls
	mu.Unlock()
	t.Logf("memory-refusal operations commit=%d tree=%d contents=%d requests=%d cache=%+v peak_admitted_retained_bytes=%d",
		gotCommit, gotTree, gotContents, budget.RequestCount(), adapter.cache.statsSnapshot(), budget.RetainedPayloads().PeakUsed())
	if gotCommit != 1 || gotTree != 1 || gotContents != 0 || budget.RequestCount() != 2 {
		t.Fatalf("cache-pressure failure was not shared: commit=%d tree=%d contents=%d requests=%d",
			gotCommit, gotTree, gotContents, budget.RequestCount())
	}
	adapter.cache.mu.Lock()
	retainedTrees, activeTreeFlights := len(adapter.cache.trees), len(adapter.cache.treeFlights)
	adapter.cache.mu.Unlock()
	if retainedTrees != 0 || activeTreeFlights != 0 {
		t.Fatalf("memory-refused tree was retained: cached=%d flights=%d", retainedTrees, activeTreeFlights)
	}

	filler.Release()
	third, err := adapter.ReadFile(context.Background(), repository, commit, path)
	if third == nil || err != nil {
		t.Fatalf("retry after cache admission refusal = %v, %v", third, err)
	}
	third.Release()
	mu.Lock()
	gotTree, gotContents = treeCalls, contentCalls
	mu.Unlock()
	if gotTree != 2 || gotContents != 1 || budget.RequestCount() != 4 {
		t.Fatalf("refused tree index was retained: tree=%d contents=%d requests=%d",
			gotTree, gotContents, budget.RequestCount())
	}
}

func TestBlobAdapterSharesUncachedTreePayloadWithConcurrentWaiter(t *testing.T) {
	const path = "one.txt"
	treeBody := blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{
		path: path, mode: "100644", typeName: "blob", sha: blobTestHelloSHA,
	}}, false)
	treeStarted, releaseTree := make(chan struct{}), make(chan struct{})
	var treeOnce sync.Once
	var mu sync.Mutex
	commitCalls, treeCalls, contentCalls := 0, 0, 0
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			mu.Lock()
			commitCalls++
			mu.Unlock()
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			mu.Lock()
			treeCalls++
			mu.Unlock()
			first := false
			treeOnce.Do(func() {
				first = true
				close(treeStarted)
			})
			if first {
				select {
				case <-releaseTree:
				case <-request.Context().Done():
					return nil, request.Context().Err()
				}
			}
			return blobResponse(request, treeBody)
		case "/repos/Owner/Repo_Name/contents/" + path:
			mu.Lock()
			contentCalls++
			mu.Unlock()
			return blobResponse(request, blobContentsJSON(path, blobTestHelloSHA, []byte("hello")))
		default:
			return nil, fmt.Errorf("unexpected uncached-tree operation %q", request.URL.Path)
		}
	})
	repository := blobTestRepository(t)
	commit := blobTestSHA(t, blobTestCommitSHA)
	repoPath := blobTestPath(t, path)
	type readResult struct {
		view ports.FileVersion
		err  error
	}
	results := make(chan readResult, 2)
	read := func() {
		view, err := adapter.ReadFile(context.Background(), repository, commit, repoPath)
		results <- readResult{view: view, err: err}
	}
	go read()
	select {
	case <-treeStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("tree producer did not start")
	}
	go read()
	waitForCacheStat(t, adapter.cache, func(stats immutableCacheStats) bool { return stats.treeWaits >= 1 })

	adapter.cache.mu.Lock()
	var flight *immutableCacheFlight
	for _, candidate := range adapter.cache.treeFlights {
		flight = candidate
		break
	}
	adapter.cache.mu.Unlock()
	if flight == nil {
		t.Fatal("tree producer flight was missing")
	}
	// Simulate refusal of the tree-index retention reservation. The response
	// still has enough independent payload budget for validated non-caching decode.
	adapter.cache.dropTreeCandidate(flight)
	close(releaseTree)
	for index := 0; index < 2; index++ {
		select {
		case result := <-results:
			if result.view == nil || result.err != nil || result.view.IdentityState() != ports.FileIdentityRegularFile {
				t.Fatalf("uncached shared ReadFile[%d] = %v, %v", index, result.view, result.err)
			}
			traversal, ok := result.view.TraversalAt(0)
			if !ok || !traversal.Entry.Known() || traversal.Entry.Value.PathSegment != path {
				result.view.Release()
				t.Fatalf("shared uncached traversal = %+v", traversal)
			}
			result.view.Release()
		case <-time.After(5 * time.Second):
			t.Fatal("uncached shared waiter did not finish")
		}
	}
	mu.Lock()
	gotCommit, gotTree, gotContents := commitCalls, treeCalls, contentCalls
	mu.Unlock()
	t.Logf("uncached shared-response operations commit=%d tree=%d contents=%d requests=%d cache=%+v peak_admitted_retained_bytes=%d",
		gotCommit, gotTree, gotContents, budget.RequestCount(), adapter.cache.statsSnapshot(), budget.RetainedPayloads().PeakUsed())
	if gotCommit != 1 || gotTree != 1 || gotContents != 2 || budget.RequestCount() != 4 {
		t.Fatalf("uncached tree response was not shared: commit=%d tree=%d contents=%d requests=%d stats=%+v",
			gotCommit, gotTree, gotContents, budget.RequestCount(), adapter.cache.statsSnapshot())
	}
	adapter.cache.mu.Lock()
	retainedTrees := len(adapter.cache.trees)
	adapter.cache.mu.Unlock()
	if retainedTrees != 0 {
		t.Fatalf("non-cached tree response entered completed cache: %d", retainedTrees)
	}

	third, err := adapter.ReadFile(context.Background(), repository, commit, repoPath)
	if err != nil || third == nil {
		t.Fatalf("read after uncached shared result = %v, %v", third, err)
	}
	third.Release()
	mu.Lock()
	gotTree, gotContents = treeCalls, contentCalls
	mu.Unlock()
	if gotTree != 2 || gotContents != 3 || budget.RequestCount() != 6 {
		t.Fatalf("uncached tree result was retained: tree=%d contents=%d requests=%d",
			gotTree, gotContents, budget.RequestCount())
	}
}

func TestBlobAdapterCanceledSharedTreeReaderDoesNotWaitForDecodePermit(t *testing.T) {
	const path = "one.txt"
	treeBody := blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{
		path: path, mode: "100644", typeName: "blob", sha: blobTestHelloSHA,
	}}, false)
	treeStarted, releaseTree := make(chan struct{}), make(chan struct{})
	var treeOnce sync.Once
	var mu sync.Mutex
	commitCalls, treeCalls, contentCalls := 0, 0, 0
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			mu.Lock()
			commitCalls++
			mu.Unlock()
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			mu.Lock()
			treeCalls++
			mu.Unlock()
			first := false
			treeOnce.Do(func() {
				first = true
				close(treeStarted)
			})
			if first {
				select {
				case <-releaseTree:
				case <-request.Context().Done():
					return nil, request.Context().Err()
				}
			}
			return blobResponse(request, treeBody)
		case "/repos/Owner/Repo_Name/contents/" + path:
			mu.Lock()
			contentCalls++
			mu.Unlock()
			return blobResponse(request, blobContentsJSON(path, blobTestHelloSHA, []byte("hello")))
		default:
			return nil, fmt.Errorf("unexpected canceled-reader operation %q", request.URL.Path)
		}
	})
	repository := blobTestRepository(t)
	commit := blobTestSHA(t, blobTestCommitSHA)
	repoPath := blobTestPath(t, path)
	type readResult struct {
		view ports.FileVersion
		err  error
	}
	producerResult := make(chan readResult, 1)
	go func() {
		view, err := adapter.ReadFile(context.Background(), repository, commit, repoPath)
		producerResult <- readResult{view: view, err: err}
	}()
	select {
	case <-treeStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("tree producer did not start")
	}
	adapter.cache.mu.Lock()
	var flight *immutableCacheFlight
	for _, candidate := range adapter.cache.treeFlights {
		flight = candidate
		break
	}
	adapter.cache.mu.Unlock()
	if flight == nil || flight.treeReadPermit == nil {
		t.Fatal("tree flight did not provide its bounded decode permit")
	}
	flight.treeReadPermit <- struct{}{}
	waiterContext, cancelWaiter := context.WithCancel(context.Background())
	waitingOnPermit := make(chan struct{})
	signaled := &sharedTreePermitWaitContext{
		Context: waiterContext,
		waiting: waitingOnPermit,
		payloadReady: func() bool {
			adapter.cache.mu.Lock()
			defer adapter.cache.mu.Unlock()
			return flight.treePayload != nil
		},
	}
	waiterResult := make(chan readResult, 1)
	go func() {
		view, err := adapter.ReadFile(signaled, repository, commit, repoPath)
		waiterResult <- readResult{view: view, err: err}
	}()
	waitForCacheStat(t, adapter.cache, func(stats immutableCacheStats) bool { return stats.treeWaits == 1 })
	adapter.cache.dropTreeCandidate(flight)
	close(releaseTree)
	select {
	case <-waitingOnPermit:
	case <-time.After(5 * time.Second):
		t.Fatal("shared tree reader did not wait for its decode permit")
	}
	cancelWaiter()
	select {
	case result := <-waiterResult:
		if result.view == nil {
			t.Fatal("canceled shared-tree reader did not preserve its bounded view")
		}
		requireBlobFailure(t, result.err, ports.BlobFailureCanceled)
		result.view.Release()
	case <-time.After(5 * time.Second):
		t.Fatal("canceled shared-tree reader remained blocked behind another decode")
	}
	select {
	case result := <-producerResult:
		if result.view == nil || result.err != nil || result.view.IdentityState() != ports.FileIdentityRegularFile {
			t.Fatalf("shared-tree producer was canceled with its waiter: %v, %v", result.view, result.err)
		}
		result.view.Release()
	case <-time.After(5 * time.Second):
		t.Fatal("shared-tree producer did not finish after waiter cancellation")
	}
	mu.Lock()
	gotCommit, gotTree, gotContents := commitCalls, treeCalls, contentCalls
	mu.Unlock()
	if gotCommit != 1 || gotTree != 1 || gotContents != 1 || budget.RequestCount() != 3 {
		t.Fatalf("canceled shared reader changed producer operations: commit=%d tree=%d contents=%d requests=%d",
			gotCommit, gotTree, gotContents, budget.RequestCount())
	}
}

type sharedTreePermitWaitContext struct {
	context.Context
	once         sync.Once
	waiting      chan struct{}
	payloadReady func() bool
}

func (ctx *sharedTreePermitWaitContext) Done() <-chan struct{} {
	if ctx.payloadReady != nil && ctx.payloadReady() {
		ctx.once.Do(func() { close(ctx.waiting) })
	}
	return ctx.Context.Done()
}

func TestBlobAdapterCanceledCacheWaiterDoesNotCancelProducer(t *testing.T) {
	commitStarted, releaseCommit := make(chan struct{}), make(chan struct{})
	var startOnce sync.Once
	var mu sync.Mutex
	commitCalls, treeCalls, contentCalls := 0, 0, 0
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
		mu.Lock()
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			commitCalls++
			mu.Unlock()
			startOnce.Do(func() { close(commitStarted) })
			select {
			case <-releaseCommit:
				return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
			case <-request.Context().Done():
				return nil, request.Context().Err()
			}
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			treeCalls++
			mu.Unlock()
			return blobResponse(request, blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{
				{path: "one.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
			}, false))
		case "/repos/Owner/Repo_Name/contents/one.txt":
			contentCalls++
			mu.Unlock()
			return blobResponse(request, blobContentsJSON("one.txt", blobTestHelloSHA, []byte("hello")))
		default:
			mu.Unlock()
			return nil, fmt.Errorf("unexpected canceled-waiter operation %q", request.URL.Path)
		}
	})
	type readResult struct {
		view ports.FileVersion
		err  error
	}
	producer := make(chan readResult, 1)
	go func() {
		view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "one.txt"))
		producer <- readResult{view: view, err: err}
	}()
	select {
	case <-commitStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("commit producer did not start")
	}
	waiterContext, cancelWaiter := context.WithCancel(context.Background())
	waiter := make(chan readResult, 1)
	go func() {
		view, err := adapter.ReadFile(waiterContext, blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "one.txt"))
		waiter <- readResult{view: view, err: err}
	}()
	waitForCacheStat(t, adapter.cache, func(stats immutableCacheStats) bool { return stats.commitWaits >= 1 })
	cancelWaiter()
	waiterResult := <-waiter
	if waiterResult.view == nil {
		t.Fatalf("canceled waiter lost its bounded view: %v", waiterResult.err)
	}
	requireBlobFailure(t, waiterResult.err, ports.BlobFailureCanceled)
	waiterResult.view.Release()
	close(releaseCommit)
	producerResult := <-producer
	if producerResult.view == nil || producerResult.err != nil || producerResult.view.IdentityState() != ports.FileIdentityRegularFile {
		t.Fatalf("waiter cancellation invalidated producer: %v, %v", producerResult.view, producerResult.err)
	}
	producerResult.view.Release()
	mu.Lock()
	defer mu.Unlock()
	if commitCalls != 1 || treeCalls != 1 || contentCalls != 1 || budget.RequestCount() != 3 {
		budget.Release()
		t.Fatalf("canceled waiter changed producer operations: commit=%d tree=%d contents=%d requests=%d",
			commitCalls, treeCalls, contentCalls, budget.RequestCount())
	}
	budget.Release()
}

func TestBlobAdapterCanceledProducerIsNotCachedAndCanRetry(t *testing.T) {
	commitStarted := make(chan struct{})
	var startOnce sync.Once
	var mu sync.Mutex
	commitCalls, treeCalls, contentCalls := 0, 0, 0
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
		mu.Lock()
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			commitCalls++
			current := commitCalls
			mu.Unlock()
			if current == 1 {
				startOnce.Do(func() { close(commitStarted) })
				<-request.Context().Done()
				return nil, request.Context().Err()
			}
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			treeCalls++
			mu.Unlock()
			return blobResponse(request, blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{
				{path: "one.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
			}, false))
		case "/repos/Owner/Repo_Name/contents/one.txt":
			contentCalls++
			mu.Unlock()
			return blobResponse(request, blobContentsJSON("one.txt", blobTestHelloSHA, []byte("hello")))
		default:
			mu.Unlock()
			return nil, fmt.Errorf("unexpected canceled-producer operation %q", request.URL.Path)
		}
	})
	producerContext, cancelProducer := context.WithCancel(context.Background())
	type readResult struct {
		view ports.FileVersion
		err  error
	}
	producer := make(chan readResult, 1)
	go func() {
		view, err := adapter.ReadFile(producerContext, blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "one.txt"))
		producer <- readResult{view: view, err: err}
	}()
	select {
	case <-commitStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled producer did not start")
	}
	waiter := make(chan readResult, 1)
	go func() {
		view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "one.txt"))
		waiter <- readResult{view: view, err: err}
	}()
	waitForCacheStat(t, adapter.cache, func(stats immutableCacheStats) bool { return stats.commitWaits >= 1 })
	cancelProducer()
	first := <-producer
	second := <-waiter
	if first.view == nil || second.view == nil {
		t.Fatalf("canceled producer/waiter lost partial view: first=%v second=%v", first.err, second.err)
	}
	requireBlobFailure(t, first.err, ports.BlobFailureCanceled)
	requireBlobFailure(t, second.err, ports.BlobFailureCanceled)
	first.view.Release()
	second.view.Release()
	retry, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "one.txt"))
	if err != nil || retry == nil || retry.IdentityState() != ports.FileIdentityRegularFile {
		t.Fatalf("retry after canceled producer = %v, %v", retry, err)
	}
	retry.Release()
	mu.Lock()
	defer mu.Unlock()
	if commitCalls != 2 || treeCalls != 1 || contentCalls != 1 || budget.RequestCount() != 4 {
		budget.Release()
		t.Fatalf("canceled producer poisoned retry: commit=%d tree=%d contents=%d requests=%d",
			commitCalls, treeCalls, contentCalls, budget.RequestCount())
	}
	budget.Release()
}

func waitForCacheStat(t *testing.T, cache *immutableObjectCache, condition func(immutableCacheStats) bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if condition(cache.statsSnapshot()) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("cache condition not reached: stats=%+v", cache.statsSnapshot())
}

func TestBlobAdapterCacheSurvivesAttemptRestartAndLeavesFinalizationCapacity(t *testing.T) {
	commitCalls, treeCalls, contentCalls := 0, 0, 0
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			commitCalls++
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			treeCalls++
			return blobResponse(request, blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{
				{path: "one.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
				{path: "two.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
			}, false))
		case "/repos/Owner/Repo_Name/contents/one.txt", "/repos/Owner/Repo_Name/contents/two.txt":
			contentCalls++
			path := strings.TrimPrefix(request.URL.Path, "/repos/Owner/Repo_Name/contents/")
			return blobResponse(request, blobContentsJSON(path, blobTestHelloSHA, []byte("hello")))
		default:
			return nil, fmt.Errorf("unexpected attempt cache operation %q", request.URL.Path)
		}
	})
	first, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "one.txt"))
	if err != nil || first == nil {
		t.Fatalf("first attempt read = %v, %v", first, err)
	}
	first.Release()
	if !budget.RestartFits(context.Background(), 3, 0) {
		t.Fatal("budget unexpectedly rejected the bounded simulated restart")
	}
	if err := budget.BeginNextAttempt(context.Background(), 3, 0); err != nil {
		t.Fatalf("BeginNextAttempt() = %v", err)
	}
	second, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "two.txt"))
	if err != nil || second == nil {
		t.Fatalf("second attempt read = %v, %v", second, err)
	}
	second.Release()
	for _, operation := range []Operation{OperationRepository, OperationPullRequest} {
		admission, err := budget.admit(context.Background(), operation, true, false)
		if err != nil {
			t.Fatalf("finalization reservation %v unavailable after cache use: %v", operation, err)
		}
		admission.release()
	}
	stats := adapter.cache.statsSnapshot()
	if commitCalls != 1 || treeCalls != 1 || contentCalls != 2 || stats.commitHits != 1 || stats.treeHits != 1 || budget.RequestCount() != 6 {
		budget.Release()
		t.Fatalf("restart/final reserve counts commit=%d tree=%d contents=%d requests=%d stats=%+v",
			commitCalls, treeCalls, contentCalls, budget.RequestCount(), stats)
	}
	budget.Release()
}

func TestBlobAdapterCachesDenseCompleteTreeWithinSharedBudget(t *testing.T) {
	const entryCount = 35_000
	entries := make([]blobTestTreeEntry, entryCount)
	for index := range entries {
		entries[index] = blobTestTreeEntry{
			path: fmt.Sprintf("entry-%05d.txt", index), mode: "100644", typeName: "blob", sha: blobTestHelloSHA,
		}
	}
	treeBody := blobTreeJSON(blobTestRootSHA, entries, false)
	commitCalls, treeCalls, contentCalls := 0, 0, 0
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			commitCalls++
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			treeCalls++
			return blobResponse(request, treeBody)
		case "/repos/Owner/Repo_Name/contents/entry-34999.txt", "/repos/Owner/Repo_Name/contents/entry-34998.txt":
			contentCalls++
			path := strings.TrimPrefix(request.URL.Path, "/repos/Owner/Repo_Name/contents/")
			return blobResponse(request, blobContentsJSON(path, blobTestHelloSHA, []byte("hello")))
		default:
			return nil, fmt.Errorf("unexpected dense-tree operation %q", request.URL.Path)
		}
	})
	for _, path := range []string{"entry-34999.txt", "entry-34998.txt"} {
		view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, path))
		if err != nil || view == nil || view.TraversalCount() != 1 {
			t.Fatalf("dense tree ReadFile(%q) = %v, %v", path, view, err)
		}
		traversal, ok := view.TraversalAt(0)
		if !ok || traversal.EntryCount != domain.KnownObservation[int64](entryCount) ||
			!traversal.Entry.Known() || traversal.Entry.Value.PathSegment != path {
			view.Release()
			t.Fatalf("dense cached tree did not preserve whole index: %+v", traversal)
		}
		view.Release()
	}
	stats := adapter.cache.statsSnapshot()
	peak := budget.RetainedPayloads().PeakUsed()
	t.Logf("dense-tree operations commit=%d tree=%d contents=%d cache=%+v peak_admitted_retained_bytes=%d payload_bytes=%d",
		commitCalls, treeCalls, contentCalls, stats, peak, len(treeBody))
	if commitCalls != 1 || treeCalls != 1 || contentCalls != 2 || stats.treeHits != 1 ||
		peak < retainedPayloadLimit*7/10 || peak >= retainedPayloadLimit || budget.RequestCount() != 4 {
		budget.Release()
		t.Fatalf("dense tree was not bounded/reused: commit=%d tree=%d contents=%d requests=%d stats=%+v peak=%d",
			commitCalls, treeCalls, contentCalls, budget.RequestCount(), stats, peak)
	}
	budget.Release()
	if budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("dense invocation cleanup left %d bytes", budget.RetainedPayloads().Used())
	}
}

func TestInvocationReleaseCancelsCacheProducersAndWakesWaiters(t *testing.T) {
	commitStarted := make(chan struct{})
	var startOnce sync.Once
	var mu sync.Mutex
	requestCalls := 0
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
		mu.Lock()
		requestCalls++
		mu.Unlock()
		if request.URL.Path == "/repos/Owner/Repo_Name/git/commits/"+blobTestCommitSHA {
			startOnce.Do(func() { close(commitStarted) })
			<-request.Context().Done()
			return nil, request.Context().Err()
		}
		return nil, fmt.Errorf("closed invocation issued additional request %q", request.URL.Path)
	})
	type readResult struct {
		view ports.FileVersion
		err  error
	}
	producer := make(chan readResult, 1)
	go func() {
		view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "file.txt"))
		producer <- readResult{view: view, err: err}
	}()
	select {
	case <-commitStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("invocation producer did not start")
	}
	waiter := make(chan readResult, 1)
	go func() {
		view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "file.txt"))
		waiter <- readResult{view: view, err: err}
	}()
	waitForCacheStat(t, adapter.cache, func(stats immutableCacheStats) bool { return stats.commitWaits >= 1 })
	released := make(chan struct{})
	go func() {
		budget.Release()
		close(released)
	}()
	var producerResult, waiterResult readResult
	select {
	case producerResult = <-producer:
	case <-time.After(5 * time.Second):
		t.Fatal("invocation release did not cancel its producer")
	}
	select {
	case waiterResult = <-waiter:
	case <-time.After(5 * time.Second):
		t.Fatal("invocation release did not wake its waiter")
	}
	select {
	case <-released:
	case <-time.After(5 * time.Second):
		t.Fatal("invocation release did not join the cache producer")
	}
	if producerResult.view == nil || waiterResult.view == nil || adapter.SupportsImmutableTreeCache() {
		t.Fatalf("closed invocation state producer=%v waiter=%v cache=%t",
			producerResult.err, waiterResult.err, adapter.SupportsImmutableTreeCache())
	}
	requireBlobFailure(t, producerResult.err, ports.BlobFailureCanceled)
	requireBlobFailure(t, waiterResult.err, ports.BlobFailureResourceLimit)
	producerResult.view.Release()
	waiterResult.view.Release()
	mu.Lock()
	gotRequests := requestCalls
	mu.Unlock()
	if gotRequests != 1 || budget.RequestCount() != 1 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("invocation close leaked or issued work: transport=%d count=%d retained=%d",
			gotRequests, budget.RequestCount(), budget.RetainedPayloads().Used())
	}
	t.Logf("invocation cleanup transport_attempts=%d request_count=%d retained_after_release=%d",
		gotRequests, budget.RequestCount(), budget.RetainedPayloads().Used())
	afterRelease, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "file.txt"))
	if err == nil || afterRelease == nil {
		t.Fatalf("released adapter remained usable: view=%v err=%v", afterRelease, err)
	}
	requireBlobFailure(t, err, ports.BlobFailureResourceLimit)
	afterRelease.Release()
	mu.Lock()
	defer mu.Unlock()
	if requestCalls != 1 {
		t.Fatalf("released adapter performed %d HTTP requests", requestCalls)
	}
	budget.Release()
}
