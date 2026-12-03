package app

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/patch"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

type inspectPRSourceFunc func(context.Context, domain.Target) (ports.PRIdentity, error)

func (source inspectPRSourceFunc) GetPR(ctx context.Context, target domain.Target) (ports.PRIdentity, error) {
	return source(ctx, target)
}

type inspectCommentsSourceFunc func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error)

func (source inspectCommentsSourceFunc) ListReviewComments(ctx context.Context, identity ports.PRIdentity) (ports.ReviewCommentsView, error) {
	return source(ctx, identity)
}

type inspectAdmissionCommentsSourceFunc func(context.Context, ports.PRIdentity,
	ports.ReviewCommentAdmission) (ports.ReviewCommentsView, error)

func (source inspectAdmissionCommentsSourceFunc) ListReviewComments(ctx context.Context,
	identity ports.PRIdentity) (ports.ReviewCommentsView, error) {
	return source(ctx, identity, nil)
}

func (source inspectAdmissionCommentsSourceFunc) ListReviewCommentsWithAdmission(ctx context.Context,
	identity ports.PRIdentity, admission ports.ReviewCommentAdmission) (ports.ReviewCommentsView, error) {
	return source(ctx, identity, admission)
}

type inspectAdmissionThreadsSourceFunc func(context.Context, ports.PRIdentity,
	ports.ReviewCommentAdmission) (ports.ReviewThreadsView, error)

func (source inspectAdmissionThreadsSourceFunc) ListReviewThreads(ctx context.Context,
	identity ports.PRIdentity) (ports.ReviewThreadsView, error) {
	return source(ctx, identity, nil)
}

func (source inspectAdmissionThreadsSourceFunc) ListReviewThreadsWithAdmission(ctx context.Context,
	identity ports.PRIdentity, admission ports.ReviewCommentAdmission) (ports.ReviewThreadsView, error) {
	return source(ctx, identity, admission)
}

func (source inspectAdmissionThreadsSourceFunc) ListReviewThreadsWithAdmissions(ctx context.Context,
	identity ports.PRIdentity, _ ports.ReviewThreadAdmission, admission ports.ReviewCommentAdmission,
) (ports.ReviewThreadsView, error) {
	return source(ctx, identity, admission)
}

type inspectInvocationThreadsSourceFunc func(context.Context, ports.PRIdentity, ports.ReviewThreadAdmission,
	ports.ReviewCommentAdmission) (ports.ReviewThreadsView, error)

func (source inspectInvocationThreadsSourceFunc) ListReviewThreads(ctx context.Context,
	identity ports.PRIdentity) (ports.ReviewThreadsView, error) {
	return source(ctx, identity, nil, nil)
}

func (source inspectInvocationThreadsSourceFunc) ListReviewThreadsWithAdmission(ctx context.Context,
	identity ports.PRIdentity, comment ports.ReviewCommentAdmission) (ports.ReviewThreadsView, error) {
	return source(ctx, identity, nil, comment)
}

func (source inspectInvocationThreadsSourceFunc) ListReviewThreadsWithAdmissions(ctx context.Context,
	identity ports.PRIdentity, thread ports.ReviewThreadAdmission, comment ports.ReviewCommentAdmission,
) (ports.ReviewThreadsView, error) {
	return source(ctx, identity, thread, comment)
}

type inspectLegacyOnlyThreadsSource struct{}

func (inspectLegacyOnlyThreadsSource) ListReviewThreads(context.Context,
	ports.PRIdentity) (ports.ReviewThreadsView, error) {
	return nil, nil
}

type inspectLegacyOnlyCommentsSource struct{ calls *int }

func (source inspectLegacyOnlyCommentsSource) ListReviewComments(context.Context,
	ports.PRIdentity) (ports.ReviewCommentsView, error) {
	if source.calls != nil {
		*source.calls++
	}
	return nil, nil
}

func (source inspectCommentsSourceFunc) ListReviewCommentsWithAdmission(ctx context.Context, identity ports.PRIdentity,
	_ ports.ReviewCommentAdmission) (ports.ReviewCommentsView, error) {
	return source(ctx, identity)
}

type inspectThreadsSourceFunc func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error)

func (source inspectThreadsSourceFunc) ListReviewThreads(ctx context.Context, identity ports.PRIdentity) (ports.ReviewThreadsView, error) {
	return source(ctx, identity)
}

func (source inspectThreadsSourceFunc) ListReviewThreadsWithAdmission(ctx context.Context, identity ports.PRIdentity,
	_ ports.ReviewCommentAdmission) (ports.ReviewThreadsView, error) {
	return source(ctx, identity)
}

func (source inspectThreadsSourceFunc) ListReviewThreadsWithAdmissions(ctx context.Context, identity ports.PRIdentity,
	_ ports.ReviewThreadAdmission, _ ports.ReviewCommentAdmission,
) (ports.ReviewThreadsView, error) {
	return source(ctx, identity)
}

type inspectComparisonSourceFunc func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error)

func (source inspectComparisonSourceFunc) Compare(ctx context.Context, repository ports.PublicRepositoryIdentity, original, head domain.SHA) (ports.ComparisonView, error) {
	return source(ctx, repository, original, head)
}

type inspectBlobSourceFunc func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error)

func (source inspectBlobSourceFunc) ReadFile(ctx context.Context, repository ports.PublicRepositoryIdentity, commit domain.SHA, path domain.RepoPath) (ports.FileVersion, error) {
	return source(ctx, repository, commit, path)
}

type inspectCacheBlobSource struct {
	inspectBlobSourceFunc
	supported bool
}

func (source inspectCacheBlobSource) SupportsImmutableTreeCache() bool { return source.supported }

type inspectComparisonView struct {
	ports.ComparisonView
	repository   ports.PublicRepositoryIdentity
	original     domain.SHA
	head         domain.SHA
	base         domain.Observation[domain.SHA]
	mergeBase    domain.Observation[domain.SHA]
	status       domain.Observation[ports.ComparisonProviderStatus]
	ahead        domain.Observation[int64]
	behind       domain.Observation[int64]
	relationship ports.VerifiedRelationship
	presence     domain.Observation[ports.ComparisonFileListPresence]
	coverage     ports.ComparisonFileListCoverage
	counts       ports.ComparisonFileCounts
	files        []ports.ComparisonFileObservation
	released     atomic.Bool
}

func (view *inspectComparisonView) Retained() bool { return view != nil && !view.released.Load() }
func (view *inspectComparisonView) Repository() ports.PublicRepositoryIdentity {
	return view.repository
}
func (view *inspectComparisonView) RequestedOriginal() domain.SHA                { return view.original }
func (view *inspectComparisonView) RequestedHead() domain.SHA                    { return view.head }
func (view *inspectComparisonView) ReturnedBase() domain.Observation[domain.SHA] { return view.base }
func (view *inspectComparisonView) MergeBase() domain.Observation[domain.SHA]    { return view.mergeBase }
func (view *inspectComparisonView) ProviderStatus() domain.Observation[ports.ComparisonProviderStatus] {
	return view.status
}
func (view *inspectComparisonView) AheadBy() domain.Observation[int64]  { return view.ahead }
func (view *inspectComparisonView) BehindBy() domain.Observation[int64] { return view.behind }
func (view *inspectComparisonView) Relationship() ports.VerifiedRelationship {
	return view.relationship
}
func (view *inspectComparisonView) FileListObservation() domain.Observation[ports.ComparisonFileListPresence] {
	return view.presence
}
func (view *inspectComparisonView) FileListCoverage() ports.ComparisonFileListCoverage {
	return view.coverage
}
func (view *inspectComparisonView) Counts() ports.ComparisonFileCounts { return view.counts }
func (view *inspectComparisonView) Issues() []ports.ComparisonIssue    { return nil }
func (view *inspectComparisonView) FileCount() int                     { return len(view.files) }
func (view *inspectComparisonView) FileAt(index int) (ports.ComparisonFileObservation, bool) {
	if !view.Retained() || index < 0 || index >= len(view.files) {
		return ports.ComparisonFileObservation{}, false
	}
	return view.files[index], true
}
func (view *inspectComparisonView) Release() { view.released.Store(true) }

type inspectFileVersion struct {
	ports.FileVersion
	repository    ports.PublicRepositoryIdentity
	commit        domain.SHA
	path          domain.RepoPath
	content       []byte
	blobSHA       domain.SHA
	rootTree      domain.SHA
	lineCount     int64
	onContentCopy func()
	released      atomic.Bool
}

func (version *inspectFileVersion) Retained() bool { return version != nil && !version.released.Load() }
func (version *inspectFileVersion) Repository() ports.PublicRepositoryIdentity {
	return version.repository
}
func (version *inspectFileVersion) RequestedCommit() domain.SHA    { return version.commit }
func (version *inspectFileVersion) RequestedPath() domain.RepoPath { return version.path }
func (version *inspectFileVersion) IdentityState() ports.FileIdentityState {
	return ports.FileIdentityRegularFile
}
func (version *inspectFileVersion) ReturnedCommitSHA() domain.Observation[domain.SHA] {
	return domain.KnownObservation(version.commit)
}
func (version *inspectFileVersion) RootTreeSHA() domain.Observation[domain.SHA] {
	return domain.KnownObservation(version.rootTree)
}
func (version *inspectFileVersion) TraversalCount() int {
	return strings.Count(version.path.String(), "/") + 1
}
func (version *inspectFileVersion) TerminalEntry() domain.Observation[ports.FileTreeEntry] {
	segments := strings.Split(version.path.String(), "/")
	return domain.KnownObservation(ports.FileTreeEntry{PathSegment: segments[len(segments)-1],
		Mode: ports.GitFileModeRegular, Type: ports.GitObjectTypeBlob, ObjectSHA: version.blobSHA})
}
func (version *inspectFileVersion) ExpectedBlobSHA() domain.Observation[domain.SHA] {
	return domain.KnownObservation(version.blobSHA)
}
func (version *inspectFileVersion) ReturnedBlobSHA() domain.Observation[domain.SHA] {
	return domain.KnownObservation(version.blobSHA)
}
func (version *inspectFileVersion) VerifiedBlobSHA() domain.Observation[domain.SHA] {
	return domain.KnownObservation(version.blobSHA)
}
func (version *inspectFileVersion) ReportedSize() domain.Observation[int64] {
	return domain.KnownObservation(int64(len(version.content)))
}
func (version *inspectFileVersion) DecodedSize() domain.Observation[int64] {
	return domain.KnownObservation(int64(len(version.content)))
}
func (version *inspectFileVersion) ContentState() ports.FileContentState {
	return ports.FileContentVerifiedSupportedText
}
func (version *inspectFileVersion) LineCount() domain.Observation[int64] {
	return domain.KnownObservation[int64](version.lineCount)
}
func (version *inspectFileVersion) TrailingNewline() domain.Observation[bool] {
	return domain.KnownObservation(len(version.content) > 0 && version.content[len(version.content)-1] == '\n')
}
func (version *inspectFileVersion) Limitations() []ports.BlobFailureKind { return nil }
func (version *inspectFileVersion) Provenance() ports.BlobProvenance {
	return ports.BlobProvenance{Provider: ports.BlobProviderGitHub, CommitSource: ports.BlobEndpointGitCommit,
		TreeSource: ports.BlobEndpointGitTree, ContentSource: ports.BlobEndpointGitBlob}
}
func (version *inspectFileVersion) ContentCopy() ([]byte, bool) {
	if !version.Retained() {
		return nil, false
	}
	if version.onContentCopy != nil {
		version.onContentCopy()
	}
	copyContent := make([]byte, len(version.content))
	copy(copyContent, version.content)
	return copyContent, true
}
func (version *inspectFileVersion) Release() { version.released.Store(true) }

func inspectComparisonViewFor(identity ports.PRIdentity, original domain.SHA, path domain.RepoPath,
	patchText string) *inspectComparisonView {
	headBlob, _ := domain.ParseSHA("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	return &inspectComparisonView{
		repository: mustPublicRepository(identity), original: original, head: identity.HeadSHA(),
		base: domain.KnownObservation(original), mergeBase: domain.KnownObservation(original),
		status: domain.KnownObservation(ports.ComparisonStatusAhead), ahead: domain.KnownObservation[int64](1),
		behind: domain.KnownObservation[int64](0), relationship: ports.VerifiedRelationshipAncestor,
		presence: domain.KnownObservation(ports.ComparisonFilesPresent),
		coverage: ports.ComparisonFileListNotTruncatedObserved,
		counts:   ports.ComparisonFileCounts{Examined: 1, Retained: 1},
		files: []ports.ComparisonFileObservation{{
			Filename: domain.KnownObservation(path), PreviousFilename: domain.MissingObservation[domain.RepoPath](),
			Status:    domain.KnownObservation(ports.ComparisonFileStatusModified),
			Additions: domain.KnownObservation[int64](1), Deletions: domain.KnownObservation[int64](1),
			Changes: domain.KnownObservation[int64](2), Patch: domain.KnownObservation(patchText),
			BlobSHA: domain.KnownObservation(headBlob),
		}},
	}
}

func mustPublicRepository(identity ports.PRIdentity) ports.PublicRepositoryIdentity {
	repository, _ := ports.NewPublicRepositoryIdentity(identity.Target())
	return repository
}

type inspectClock struct{ now time.Time }

func (clock inspectClock) Now() time.Time { return clock.now }

type inspectBudget struct {
	mu               sync.Mutex
	deadline         time.Time
	requests         int
	started          bool
	commentAdmission ports.ReviewCommentAdmission
	threadAdmission  ports.ReviewThreadAdmission
}

func (budget *inspectBudget) Deadline() time.Time { return budget.deadline }

func (budget *inspectBudget) ReviewCommentAdmission() ports.ReviewCommentAdmission {
	if budget == nil {
		return nil
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if budget.commentAdmission == nil {
		budget.commentAdmission = ports.NewReviewCommentAdmission()
	}
	return budget.commentAdmission
}

func (budget *inspectBudget) ReviewThreadAdmission() ports.ReviewThreadAdmission {
	if budget == nil {
		return nil
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if budget.threadAdmission == nil {
		budget.threadAdmission = ports.NewReviewThreadAdmission()
	}
	return budget.threadAdmission
}

func (budget *inspectBudget) RequestCount() int {
	budget.mu.Lock()
	defer budget.mu.Unlock()
	return budget.requests
}

func (budget *inspectBudget) RestartFits(context.Context, int, time.Duration) bool { return false }

func (budget *inspectBudget) BeginNextAttempt(context.Context, int, time.Duration) error {
	return errors.New("restart is not implemented by the C16 fake")
}

type inspectAdmission struct {
	mu    sync.Mutex
	limit int64
	used  int64
	peak  int64
}

func (admission *inspectAdmission) Reserve(bytes int64) (ports.ReconciliationLease, error) {
	if bytes < 0 {
		return nil, ports.ErrReconciliationAdmission
	}
	admission.mu.Lock()
	defer admission.mu.Unlock()
	if bytes > admission.limit-admission.used {
		return nil, ports.ErrReconciliationAdmission
	}
	admission.used += bytes
	if admission.used > admission.peak {
		admission.peak = admission.used
	}
	return &inspectLease{admission: admission, size: bytes}, nil
}

func (admission *inspectAdmission) Used() int64 {
	if admission == nil {
		return 0
	}
	admission.mu.Lock()
	defer admission.mu.Unlock()
	return admission.used
}

func (admission *inspectAdmission) Peak() int64 {
	if admission == nil {
		return 0
	}
	admission.mu.Lock()
	defer admission.mu.Unlock()
	return admission.peak
}

type inspectLease struct {
	mu        sync.Mutex
	admission *inspectAdmission
	size      int64
	released  bool
}

func (lease *inspectLease) Grow(bytes int64) error {
	if lease == nil || bytes < 0 {
		return ports.ErrReconciliationAdmission
	}
	lease.mu.Lock()
	defer lease.mu.Unlock()
	if lease.released {
		return ports.ErrReconciliationAdmission
	}
	lease.admission.mu.Lock()
	defer lease.admission.mu.Unlock()
	if bytes > lease.admission.limit-lease.admission.used {
		return ports.ErrReconciliationAdmission
	}
	lease.admission.used += bytes
	lease.size += bytes
	if lease.admission.used > lease.admission.peak {
		lease.admission.peak = lease.admission.used
	}
	return nil
}

func (lease *inspectLease) Release() {
	if lease == nil {
		return
	}
	lease.mu.Lock()
	defer lease.mu.Unlock()
	if lease.released {
		return
	}
	lease.admission.mu.Lock()
	lease.admission.used -= lease.size
	lease.admission.mu.Unlock()
	lease.released = true
}

func (lease *inspectLease) Size() int64 {
	if lease == nil {
		return 0
	}
	lease.mu.Lock()
	defer lease.mu.Unlock()
	return lease.size
}

func inspectTestDependencies(identity ports.PRIdentity,
	comments ports.ReviewCommentsSource,
	threads ports.ReviewThreadsSource,
	comparisons ports.ComparisonSource,
	blobs ports.BlobSource,
	admission ports.ReconciliationAdmission,
	budget *inspectBudget,
) InspectDependencies {
	return InspectDependencies{
		PRSource: inspectPRSourceFunc(func(_ context.Context, target domain.Target) (ports.PRIdentity, error) {
			if !identity.Valid() || !target.SameRepository(identity.Target()) || target.PRNumber() != identity.Target().PRNumber() {
				return ports.PRIdentity{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
			}
			return identity, nil
		}),
		ReviewComments: comments, ReviewThreads: threads,
		Comparisons: comparisons, Blobs: blobs,
		Admission: admission, Invocation: budget,
		Clock: inspectClock{now: time.Now()},
	}
}

func TestInspectorRequiresSharedAdmissionAndNeverFallsBackToLegacySource(t *testing.T) {
	identity := testIdentity(t, true)
	budget := &inspectBudget{deadline: time.Now().Add(time.Minute)}
	legacyCalls := 0
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) {
			t.Fatal("legacy function source unexpectedly used")
			return nil, nil
		}),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) {
			return nil, nil
		}),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			return nil, nil
		}), inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			return nil, nil
		}), &inspectAdmission{limit: 32 << 20}, budget)
	dependencies.ReviewComments = inspectLegacyOnlyCommentsSource{calls: &legacyCalls}
	if _, err := NewInspector(dependencies); !errors.Is(err, ErrInspectDependencies) {
		t.Fatalf("NewInspector() error = %v, want shared-admission configuration failure", err)
	}
	if legacyCalls != 0 {
		t.Fatalf("legacy collection calls=%d, want no fallback", legacyCalls)
	}
	dependencies = inspectTestDependencies(identity,
		inspectAdmissionCommentsSourceFunc(func(context.Context, ports.PRIdentity,
			ports.ReviewCommentAdmission) (ports.ReviewCommentsView, error) {
			return nil, nil
		}),
		inspectLegacyOnlyThreadsSource{},
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity,
			domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			return nil, nil
		}),
		inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA,
			domain.RepoPath) (ports.FileVersion, error) {
			return nil, nil
		}),
		&inspectAdmission{limit: 32 << 20}, budget)
	if _, err := NewInspector(dependencies); !errors.Is(err, ErrInspectDependencies) {
		t.Fatalf("NewInspector() accepted legacy thread source without shared thread admission: %v", err)
	}
}

func TestInspectorSharesAndRetainsInvocationQuotaAcrossAttempts(t *testing.T) {
	identity := testIdentity(t, true)
	budget := &inspectBudget{deadline: time.Now().Add(time.Minute)}
	var restQuota, graphQuota ports.ReviewCommentAdmission
	comments := inspectAdmissionCommentsSourceFunc(func(_ context.Context, _ ports.PRIdentity,
		admission ports.ReviewCommentAdmission) (ports.ReviewCommentsView, error) {
		restQuota = admission
		if admission.Admit() != ports.ReviewCommentAdmissionAdmitted {
			t.Error("REST fake was refused before shared quota exhaustion")
		}
		return nil, nil
	})
	threads := inspectAdmissionThreadsSourceFunc(func(_ context.Context, _ ports.PRIdentity,
		admission ports.ReviewCommentAdmission) (ports.ReviewThreadsView, error) {
		graphQuota = admission
		return nil, nil
	})
	dependencies := inspectTestDependencies(identity, comments, threads,
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			return nil, nil
		}), inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			return nil, nil
		}), &inspectAdmission{limit: 32 << 20}, budget)
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		result := inspector.Inspect(context.Background(), identity.Target())
		result.Release()
		if budget.ReviewCommentAdmission().Admitted() != uint64(attempt+1) {
			t.Fatalf("attempt %d reset or refunded quota; admitted=%d", attempt+1, budget.ReviewCommentAdmission().Admitted())
		}
	}
	if restQuota == nil || restQuota != graphQuota || restQuota != budget.ReviewCommentAdmission() {
		t.Fatal("REST, GraphQL and invocation owner did not share the same quota instance")
	}
	secondBudget := &inspectBudget{deadline: time.Now().Add(time.Minute)}
	if secondBudget.ReviewCommentAdmission() == restQuota || secondBudget.ReviewCommentAdmission().Admitted() != 0 {
		t.Fatal("independent invocation did not start with a fresh quota")
	}
}

func TestInspectRejectsInvalidTargetBeforeAnyProviderCall(t *testing.T) {
	identity := testIdentity(t, true)
	contentCalls, prCalls := 0, 0
	budget := &inspectBudget{deadline: time.Now().Add(time.Minute)}
	admission := &inspectAdmission{limit: 32 << 20}
	deps := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) {
			contentCalls++
			return nil, nil
		}),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) {
			contentCalls++
			return nil, nil
		}),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			contentCalls++
			return nil, nil
		}),
		inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			contentCalls++
			return nil, nil
		}), admission, budget)
	deps.PRSource = inspectPRSourceFunc(func(context.Context, domain.Target) (ports.PRIdentity, error) {
		prCalls++
		return identity, nil
	})
	inspector, err := NewInspector(deps)
	if err != nil {
		t.Fatal(err)
	}
	result := inspector.Inspect(context.Background(), domain.Target{})
	defer result.Release()
	if result.Status != AttemptFatal || prCalls != 0 || contentCalls != 0 || budget.RequestCount() != 0 {
		t.Fatalf("invalid target outcome=%v PR calls=%d content calls=%d requests=%d", result.Status, prCalls, contentCalls, budget.RequestCount())
	}
}

func TestInspectRequiresMatchingPublicIdentityBeforeCollections(t *testing.T) {
	identity := testIdentity(t, true)
	otherTarget, err := domain.NewTarget("different", "repo", 17)
	if err != nil {
		t.Fatal(err)
	}
	contentCalls := 0
	deps := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) {
			contentCalls++
			return nil, nil
		}),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) {
			contentCalls++
			return nil, nil
		}),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			contentCalls++
			return nil, nil
		}),
		inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			contentCalls++
			return nil, nil
		}), &inspectAdmission{limit: 32 << 20},
		&inspectBudget{deadline: time.Now().Add(time.Minute)})
	deps.PRSource = inspectPRSourceFunc(func(context.Context, domain.Target) (ports.PRIdentity, error) { return identity, nil })
	inspector, err := NewInspector(deps)
	if err != nil {
		t.Fatal(err)
	}
	result := inspector.Inspect(context.Background(), otherTarget)
	defer result.Release()
	if result.Status != AttemptFatal || contentCalls != 0 {
		t.Fatalf("mismatched identity outcome=%v content calls=%d", result.Status, contentCalls)
	}
}

func TestInspectOnePinnedAttemptLeavesFinalizationPending(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	commentsCalls, threadsCalls := 0, 0
	comments := inspectCommentsSourceFunc(func(_ context.Context, got ports.PRIdentity) (ports.ReviewCommentsView, error) {
		commentsCalls++
		if !ports.SameIdentityAttempt(identity, got) {
			t.Fatal("REST collection received a different pinned identity")
		}
		return nil, nil
	})
	threads := inspectThreadsSourceFunc(func(_ context.Context, got ports.PRIdentity) (ports.ReviewThreadsView, error) {
		threadsCalls++
		if !ports.SameIdentityAttempt(identity, got) {
			t.Fatal("GraphQL collection received a different pinned identity")
		}
		return nil, nil
	})
	budget := &inspectBudget{deadline: time.Now().Add(time.Minute)}
	inspector, err := NewInspector(inspectTestDependencies(identity, comments, threads,
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			t.Fatal("no comparison should be needed without reconciled anchors")
			return nil, nil
		}),
		inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			t.Fatal("no file should be read without reconciled anchors")
			return nil, nil
		}),
		&inspectAdmission{limit: 32 << 20}, budget))
	if err != nil {
		t.Fatal(err)
	}
	result := inspector.Inspect(context.Background(), target)
	defer result.Release()
	if result.Status != AttemptComplete || result.Finalization != FinalizationPending || result.RecordCount() != 0 ||
		result.PinnedHead() != identity.HeadSHA() || result.Identity() != identity || commentsCalls != 1 || threadsCalls != 1 {
		t.Fatalf("status=%v finalization=%v head=%v comments=%d threads=%d", result.Status, result.Finalization,
			result.PinnedHead(), commentsCalls, threadsCalls)
	}
	if hasInspectDiagnostic(result.Diagnostics(), InspectIssueEvidenceIncomplete) {
		t.Fatalf("empty complete attempt reported evidence incompleteness: %#v", result.Diagnostics())
	}
}

func inspectAnchoredCollections(identity ports.PRIdentity) (*fakeCommentsView, *fakeThreadsView, domain.SHA, domain.RepoPath) {
	rest, threads := completeViews(identity)
	original, _ := domain.ParseSHA("1111111111111111111111111111111111111111")
	path, _ := domain.NewRepoPath("src/main.go")
	comment := restRoot("10", "opaque:root", "root-author", 1)
	comment.Anchor.Fields.OriginalCommit = domain.KnownObservation(original)
	comment.Anchor.Fields.Path = domain.KnownObservation(path)
	comment.Anchor.Fields.OriginalLine = domain.KnownObservation[int64](1)
	comment.Anchor.Fields.Range = domain.KnownObservation(domain.LineRange{Start: 1, End: 1})
	rest.items = []ports.ReviewCommentObservation{comment}
	rootThread := thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))
	rootThread.OriginalLine = domain.KnownObservation[int64](1)
	rootThread.OriginalStartLine = domain.NullObservation[int64]()
	threads.threads = []ports.ReviewThreadObservation{rootThread}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 1)}
	return rest, threads, original, path
}

func inspectAnchoredCollectionsN(identity ports.PRIdentity, count int) (*fakeCommentsView, *fakeThreadsView,
	domain.SHA, domain.RepoPath) {
	rest, threads := completeViews(identity)
	original, _ := domain.ParseSHA("1111111111111111111111111111111111111111")
	path, _ := domain.NewRepoPath("src/main.go")
	rest.items = make([]ports.ReviewCommentObservation, 0, count)
	threads.threads = make([]ports.ReviewThreadObservation, 0, count)
	threads.nested = make([]ports.EnumerationCoverage, 0, count)
	threads.comments = make([]ports.ReviewThreadCommentObservation, 0, count)
	for index := 0; index < count; index++ {
		suffix := strconv.Itoa(index)
		line := int64(index + 1)
		comment := restRoot(strconv.Itoa(index+10), "opaque:root:"+suffix, "root-author", index+1)
		comment.Anchor.Fields.OriginalCommit = domain.KnownObservation(original)
		comment.Anchor.Fields.Path = domain.KnownObservation(path)
		comment.Anchor.Fields.OriginalLine = domain.KnownObservation(line)
		comment.Anchor.Fields.Range = domain.KnownObservation(domain.LineRange{Start: int(line), End: int(line)})
		rest.items = append(rest.items, comment)
		threadValue := thread("thread:"+suffix, domain.KnownObservation(false), domain.KnownObservation(false))
		threadValue.OriginalLine = domain.KnownObservation(line)
		threads.threads = append(threads.threads, threadValue)
		threads.nested = append(threads.nested, ports.EnumerationCoverageComplete)
		graphqlComment := graphqlRoot("thread:"+suffix, "opaque:root:"+suffix, "root-author", index+1)
		graphqlComment.DatabaseID = domain.KnownObservation(strconv.Itoa(index + 10))
		threads.comments = append(threads.comments, graphqlComment)
	}
	return rest, threads, original, path
}

func TestInspectReplaysVerifiedPatchAndReleasesAllOwnedViews(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads, original, path := inspectAnchoredCollections(identity)
	oldBlob, _ := domain.ParseSHA("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	headBlob, _ := domain.ParseSHA("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	rootTree, _ := domain.ParseSHA("cccccccccccccccccccccccccccccccccccccccc")
	patchText := "@@ -1 +1 @@\n-old\n+new\n"
	compareCalls, blobCalls := atomic.Int32{}, atomic.Int32{}
	budget := &inspectBudget{deadline: time.Now().Add(time.Minute)}
	admission := &inspectAdmission{limit: 32 << 20}
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) { return rest, nil }),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) { return threads, nil }),
		inspectComparisonSourceFunc(func(ctx context.Context, repository ports.PublicRepositoryIdentity,
			gotOriginal, gotHead domain.SHA) (ports.ComparisonView, error) {
			compareCalls.Add(1)
			if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(budget.deadline) {
				t.Errorf("comparison received shortened or absent deadline: %v, %t", deadline, ok)
			}
			if !repository.Valid() || gotOriginal != original || gotHead != identity.HeadSHA() {
				t.Errorf("comparison received wrong immutable identity pair")
			}
			return inspectComparisonViewFor(identity, original, path, patchText), nil
		}),
		inspectBlobSourceFunc(func(ctx context.Context, repository ports.PublicRepositoryIdentity,
			commit domain.SHA, requestedPath domain.RepoPath) (ports.FileVersion, error) {
			blobCalls.Add(1)
			if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(budget.deadline) {
				t.Errorf("blob source received shortened or absent deadline: %v, %t", deadline, ok)
			}
			if !repository.Valid() || requestedPath != path {
				t.Errorf("blob source received wrong repository path")
			}
			content, blob := []byte("old\n"), oldBlob
			if commit == identity.HeadSHA() {
				content, blob = []byte("new\n"), headBlob
			} else if commit != original {
				t.Errorf("blob source received an unrequested commit")
			}
			return &inspectFileVersion{repository: repository, commit: commit, path: requestedPath,
				content: content, blobSHA: blob, rootTree: rootTree, lineCount: 1,
				onContentCopy: func() {
					if admission.Used() <= 0 {
						t.Error("content was copied before retention admission")
					}
				},
			}, nil
		}), admission, budget)
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	result := inspector.Inspect(context.Background(), identity.Target())
	if result.Status != AttemptComplete || result.Finalization != FinalizationPending || result.RecordCount() != 1 {
		t.Fatalf("attempt status=%v finalization=%v records=%d diagnostics=%v", result.Status,
			result.Finalization, result.RecordCount(), result.Diagnostics())
	}
	record, ok := result.RecordAt(0)
	if !ok || !record.PatchResult().HasVerifiedFacts() ||
		record.PatchVerification() != domain.PatchLineReconstructionVerified ||
		record.Evidence().PatchVerification() != domain.PatchLineReconstructionVerified ||
		!record.FileContentEqual().Known() || record.FileContentEqual().Value ||
		record.Comparison().Relationship.Kind != domain.CommitRelationAncestor {
		t.Fatalf("record did not preserve verified immutable evidence: %#v", record)
	}
	comparison := record.Comparison()
	if comparison.SelectedMetadata.PatchState != patch.PatchSelected || comparison.SelectedMetadata.PatchSize != len(patchText) ||
		!comparison.SelectedMetadata.Additions.Known() || comparison.SelectedMetadata.Additions.Value != 1 ||
		!comparison.SelectedMetadata.Deletions.Known() || comparison.SelectedMetadata.Deletions.Value != 1 ||
		!comparison.SelectedMetadata.Changes.Known() || comparison.SelectedMetadata.Changes.Value != 2 ||
		!comparison.SelectedMetadata.BlobSHA.Known() || comparison.SelectedMetadata.BlobSHA.Value.String() != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("selected comparison metadata was not preserved: %#v", comparison.SelectedMetadata)
	}
	if !record.HeadFile().TerminalEntry.Known() || !record.HeadFile().TrailingNewline.Known() ||
		!record.HeadFile().TrailingNewline.Value || record.HeadFile().TerminalEntry.Value.ObjectSHA != headBlob {
		t.Fatalf("verified C12 file metadata was not preserved: %#v", record.HeadFile())
	}
	if compareCalls.Load() != 1 || blobCalls.Load() != 2 || rest.Retained() || threads.Retained() {
		t.Fatalf("calls compare=%d blobs=%d, views retained REST=%t GraphQL=%t",
			compareCalls.Load(), blobCalls.Load(), rest.Retained(), threads.Retained())
	}
	result.Release()
	result.Release()
	if result.Retained() || admission.Used() != 0 {
		t.Fatalf("release retained=%t admission used=%d", result.Retained(), admission.Used())
	}
}

func TestInspectReportsTreeCacheUnavailableOnlyForUncachedProviders(t *testing.T) {
	for _, supported := range []bool{false, true} {
		name := "uncached provider"
		if supported {
			name = "immutable tree cache provider"
		}
		t.Run(name, func(t *testing.T) {
			identity := testIdentity(t, true)
			rest, threads := completeViews(identity)
			original, _ := domain.ParseSHA("1111111111111111111111111111111111111111")
			firstPath, _ := domain.NewRepoPath("src/one.go")
			secondPath, _ := domain.NewRepoPath("src/two.go")
			paths := []domain.RepoPath{firstPath, secondPath}
			for index, path := range paths {
				comment := restRoot(strconv.Itoa(index+1), "opaque:tree-cache:"+strconv.Itoa(index), "review-author", index+1)
				comment.Anchor.Fields.OriginalCommit = domain.KnownObservation(original)
				comment.Anchor.Fields.Path = domain.KnownObservation(path)
				comment.Anchor.Fields.OriginalLine = domain.KnownObservation[int64](1)
				comment.Anchor.Fields.Range = domain.KnownObservation(domain.LineRange{Start: 1, End: 1})
				rest.items = append(rest.items, comment)
			}
			var blobCalls atomic.Int32
			blob := inspectCacheBlobSource{supported: supported, inspectBlobSourceFunc: func(context.Context,
				ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
				blobCalls.Add(1)
				return nil, ports.NewBlobError(ports.BlobFailureResourceLimit)
			}}
			budget := &inspectBudget{deadline: time.Now().Add(time.Minute)}
			dependencies := inspectTestDependencies(identity,
				inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) {
					return rest, nil
				}),
				inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) {
					return threads, nil
				}),
				inspectComparisonSourceFunc(func(_ context.Context, _ ports.PublicRepositoryIdentity,
					gotOriginal, _ domain.SHA) (ports.ComparisonView, error) {
					return inspectComparisonViewForPaths(identity, gotOriginal, paths), nil
				}), blob, &inspectAdmission{limit: 32 << 20}, budget)
			inspector, err := NewInspector(dependencies)
			if err != nil {
				t.Fatal(err)
			}
			result := inspector.Inspect(context.Background(), identity.Target())
			defer result.Release()
			if result.RecordCount() != 2 || blobCalls.Load() != 4 {
				t.Fatalf("inspect did not evaluate repeated tree paths: records=%d blobCalls=%d", result.RecordCount(), blobCalls.Load())
			}
			if got := hasInspectDiagnostic(result.Diagnostics(), InspectIssueTreeCacheUnavailable); got == supported {
				t.Fatalf("tree cache diagnostic present=%t for provider capability=%t; diagnostics=%#v",
					got, supported, result.Diagnostics())
			}
		})
	}
}

func TestInspectPreservesVerifiedEmptyContentAvailability(t *testing.T) {
	identity := testIdentity(t, true)
	path, _ := domain.NewRepoPath("empty.txt")
	emptyBlob, _ := domain.ParseSHA("e69de29bb2d1d6434b8b29ae775ad8c2e48c5391")
	commit := identity.HeadSHA()
	rootTree, _ := domain.ParseSHA("cccccccccccccccccccccccccccccccccccccccc")
	admission := &inspectAdmission{limit: 1 << 20}
	var copySawReservation atomic.Bool
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) { return nil, nil }),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) { return nil, nil }),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			return nil, nil
		}),
		inspectBlobSourceFunc(func(_ context.Context, repository ports.PublicRepositoryIdentity, gotCommit domain.SHA,
			gotPath domain.RepoPath) (ports.FileVersion, error) {
			return &inspectFileVersion{repository: repository, commit: gotCommit, path: gotPath,
				content: []byte{}, blobSHA: emptyBlob, rootTree: rootTree, lineCount: 0,
				onContentCopy: func() { copySawReservation.Store(admission.Used() > 0) },
			}, nil
		}), admission, &inspectBudget{deadline: time.Now().Add(time.Minute)})
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	repository := mustPublicRepository(identity)
	snapshot, cacheable := inspector.readFileSnapshot(context.Background(), repository,
		fileKey{repository: canonicalRepositoryKey(identity.Target()), commit: commit, path: path.String()}, true)
	if !cacheable || snapshot == nil || !snapshot.contentAvailable || len(snapshot.content) != 0 || !copySawReservation.Load() {
		t.Fatalf("empty verified content availability=%t size=%d cacheable=%t admitted-before-copy=%t",
			snapshot != nil && snapshot.contentAvailable, len(snapshot.content), cacheable, copySawReservation.Load())
	}
	snapshot.Release()
	if admission.Used() != 0 {
		t.Fatalf("file snapshot release left %d bytes admitted", admission.Used())
	}
}

func TestInspectCacheUsesOneProducerAndCanceledWaitersDetach(t *testing.T) {
	cache := newInspectCache(&inspectAdmission{limit: 1 << 20})
	admission := cache.admission.(*inspectAdmission)
	key := fileKey{repository: "owner/repo", commit: testHeadSHA(t), path: "src/main.go"}
	started, finishLoad := make(chan struct{}), make(chan struct{})
	var loadCalls atomic.Int32
	loader := func(context.Context) (*fileSnapshot, bool) {
		if loadCalls.Add(1) == 1 {
			close(started)
		}
		<-finishLoad
		lease, err := admission.Reserve(512)
		if err != nil {
			return nil, false
		}
		return &fileSnapshot{content: []byte("synthetic"), contentAvailable: true, lease: lease}, true
	}
	producerResult := make(chan *fileSnapshot, 1)
	producerDone := make(chan struct{})
	go func() {
		snapshot, release, ok := cache.file(context.Background(), key, loader)
		if release != nil {
			release()
		}
		if !ok {
			producerResult <- nil
		} else {
			producerResult <- snapshot
		}
		close(producerDone)
	}()
	<-started
	waiterContext, cancelWaiter := context.WithCancel(context.Background())
	waiterDone := make(chan bool, 1)
	go func() {
		_, release, ok := cache.file(waiterContext, key, loader)
		if release != nil {
			release()
		}
		waiterDone <- ok
	}()
	sharedResult := make(chan *fileSnapshot, 1)
	sharedDone := make(chan struct{})
	go func() {
		snapshot, release, ok := cache.file(context.Background(), key, loader)
		if release != nil {
			release()
		}
		if !ok {
			sharedResult <- nil
		} else {
			sharedResult <- snapshot
		}
		close(sharedDone)
	}()
	waitForInspectReaders(t, cache, key, 3)
	cancelWaiter()
	if <-waiterDone {
		t.Fatal("canceled waiter received file evidence")
	}
	close(finishLoad)
	<-producerDone
	snapshot := <-producerResult
	<-sharedDone
	shared := <-sharedResult
	if snapshot == nil || shared != snapshot || loadCalls.Load() != 1 {
		t.Fatalf("producer snapshot=%v loader calls=%d", snapshot, loadCalls.Load())
	}
	cache.Release()
	if admission.Used() != 0 {
		t.Fatalf("cache release left %d bytes admitted", admission.Used())
	}
}

func TestInspectCacheDoesNotCarryFailedSnapshotsAcrossReaders(t *testing.T) {
	admission := &inspectAdmission{limit: 1 << 20}
	cache := newInspectCache(admission)
	key := fileKey{repository: "owner/repo", commit: testHeadSHA(t), path: "src/main.go"}
	var loads atomic.Int32
	loader := func(context.Context) (*fileSnapshot, bool) {
		loads.Add(1)
		lease, err := admission.Reserve(512)
		if err != nil {
			return nil, false
		}
		return &fileSnapshot{summary: FileEvidenceSummary{Failure: ports.BlobFailureRateLimited}, lease: lease}, false
	}
	for attempt := 0; attempt < 2; attempt++ {
		snapshot, release, ok := cache.file(context.Background(), key, loader)
		if !ok || snapshot == nil || snapshot.summary.Failure != ports.BlobFailureRateLimited {
			t.Fatalf("failed snapshot attempt %d was not shared with its producer", attempt)
		}
		release()
		if admission.Used() != 0 {
			t.Fatalf("failed snapshot attempt %d retained %d admitted bytes", attempt, admission.Used())
		}
	}
	if loads.Load() != 2 || cache.stats().FileHits != 0 {
		t.Fatalf("failed snapshot reused across attempts: loads=%d stats=%#v", loads.Load(), cache.stats())
	}
	cache.Release()
}

func TestInspectCacheFileKeysUseRepositoryCommitAndExactPath(t *testing.T) {
	admission := &inspectAdmission{limit: 1 << 20}
	cache := newInspectCache(admission)
	commit := testHeadSHA(t)
	otherCommit, _ := domain.ParseSHA("2222222222222222222222222222222222222222")
	keys := []fileKey{
		{repository: "owner/repo", commit: commit, path: "src/main.go"},
		{repository: "other/repo", commit: commit, path: "src/main.go"},
		{repository: "owner/repo", commit: otherCommit, path: "src/main.go"},
		{repository: "owner/repo", commit: commit, path: "Src/main.go"},
	}
	var loads atomic.Int32
	loader := func(context.Context) (*fileSnapshot, bool) {
		loads.Add(1)
		lease, err := admission.Reserve(128)
		if err != nil {
			return nil, false
		}
		return &fileSnapshot{lease: lease}, true
	}
	for _, key := range keys {
		snapshot, release, ok := cache.file(context.Background(), key, loader)
		if !ok || snapshot == nil {
			t.Fatalf("cache rejected distinct key %#v", key)
		}
		release()
	}
	if _, _, ok := cache.file(context.Background(), keys[0], loader); !ok {
		t.Fatal("same exact immutable file key did not hit cache")
	}
	if loads.Load() != int32(len(keys)) || cache.stats().FileHits != 1 || cache.stats().FileMisses != uint64(len(keys)) {
		t.Fatalf("cache key isolation loads=%d stats=%#v", loads.Load(), cache.stats())
	}
	cache.Release()
	if admission.Used() != 0 {
		t.Fatalf("cache release left %d admitted bytes", admission.Used())
	}
}

func TestInspectWorkerPoolNeverExceedsTwoWorkers(t *testing.T) {
	var active, maximum atomic.Int32
	entered, release := make(chan struct{}, 10), make(chan struct{})
	var workers sync.WaitGroup
	workers.Add(1)
	go func() {
		defer workers.Done()
		runBounded(context.Background(), 10, func(int) {
			current := active.Add(1)
			for old := maximum.Load(); current > old && !maximum.CompareAndSwap(old, current); old = maximum.Load() {
			}
			entered <- struct{}{}
			<-release
			active.Add(-1)
		})
	}()
	<-entered
	<-entered
	close(release)
	workers.Wait()
	if maximum.Load() > MaximumInspectFileWorkers {
		t.Fatalf("worker pool reached %d concurrent workers", maximum.Load())
	}
}

func TestInspectComparisonPairCapPreservesEveryLogicalRecord(t *testing.T) {
	identity := testIdentity(t, true)
	const recordCount = MaximumInspectComparisonPairs + 1
	admission := &inspectAdmission{limit: 32 << 20}
	pathsByOriginal := make(map[domain.SHA]domain.RepoPath, recordCount)
	originals := make([]domain.SHA, recordCount)
	paths := make([]domain.RepoPath, recordCount)
	for index := 0; index < recordCount; index++ {
		original, err := domain.ParseSHA(fmt.Sprintf("%040x", index+1))
		if err != nil {
			t.Fatal(err)
		}
		path, err := domain.NewRepoPath(fmt.Sprintf("files/%03d.txt", index))
		if err != nil {
			t.Fatal(err)
		}
		originals[index], paths[index] = original, path
		pathsByOriginal[original] = path
	}
	var comparisonCalls, blobCalls atomic.Int32
	oldBlob, _ := domain.ParseSHA("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	rootTree, _ := domain.ParseSHA("cccccccccccccccccccccccccccccccccccccccc")
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) { return nil, nil }),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) { return nil, nil }),
		inspectComparisonSourceFunc(func(_ context.Context, _ ports.PublicRepositoryIdentity, original, _ domain.SHA) (ports.ComparisonView, error) {
			comparisonCalls.Add(1)
			view := inspectComparisonViewFor(identity, original, pathsByOriginal[original], "")
			view.files[0].Patch = domain.MissingObservation[string]()
			return view, nil
		}),
		inspectBlobSourceFunc(func(_ context.Context, repository ports.PublicRepositoryIdentity, commit domain.SHA,
			path domain.RepoPath) (ports.FileVersion, error) {
			blobCalls.Add(1)
			blob := oldBlob
			if commit == identity.HeadSHA() {
				blob, _ = domain.ParseSHA("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
			}
			return &inspectFileVersion{repository: repository, commit: commit, path: path,
				content: []byte("line\n"), blobSHA: blob, rootTree: rootTree, lineCount: 1}, nil
		}), admission, &inspectBudget{deadline: time.Now().Add(time.Minute)})
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	result := newDirectInspectAttempt(t, identity, recordCount, admission)
	defer result.Release()
	for index := range result.records {
		result.records[index].review.Anchor = domain.ReconciledAnchor{StructuralEligible: true, IdentityTrusted: true, ProvenanceConsistent: true,
			OriginalCommit: domain.KnownObservation(originals[index]), Path: domain.KnownObservation(paths[index])}
	}
	providerContext, cancelProvider := context.WithDeadline(context.Background(), time.Now().Add(time.Minute))
	defer cancelProvider()
	localContext, cancelLocal := context.WithDeadline(providerContext, time.Now().Add(50*time.Second))
	defer cancelLocal()
	inspector.acquireStructuralEvidence(providerContext, localContext, result)
	if result.RecordCount() != recordCount || comparisonCalls.Load() != MaximumInspectComparisonPairs || blobCalls.Load() != MaximumInspectComparisonPairs*2 {
		t.Fatalf("records=%d compare calls=%d blob calls=%d", result.RecordCount(), comparisonCalls.Load(), blobCalls.Load())
	}
	if !hasInspectDiagnostic(result.Diagnostics(), InspectIssueComparisonPairLimit) {
		t.Fatalf("comparison pair limit diagnostic missing: %#v", result.Diagnostics())
	}
	omitted, ok := result.RecordAt(recordCount - 1)
	if !ok || omitted.Comparison().RequestedOriginal != originals[recordCount-1] || !omitted.ResourceLimited() {
		t.Fatalf("omitted logical record was dropped or substituted: %#v", omitted)
	}
	result.Release()
	if admission.Used() != 0 {
		t.Fatalf("pair-cap cleanup left %d admitted bytes", admission.Used())
	}
}

func TestInspectFileGroupCapPreservesEveryLogicalRecord(t *testing.T) {
	identity := testIdentity(t, true)
	const recordCount = MaximumInspectFileGroups + 1
	admission := &inspectAdmission{limit: 32 << 20}
	original, _ := domain.ParseSHA("1111111111111111111111111111111111111111")
	paths := make([]domain.RepoPath, recordCount)
	for index := range paths {
		path, err := domain.NewRepoPath(fmt.Sprintf("files/%03d.txt", index))
		if err != nil {
			t.Fatal(err)
		}
		paths[index] = path
	}
	var comparisonCalls, blobCalls atomic.Int32
	oldBlob, _ := domain.ParseSHA("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	headBlob, _ := domain.ParseSHA("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	rootTree, _ := domain.ParseSHA("cccccccccccccccccccccccccccccccccccccccc")
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) { return nil, nil }),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) { return nil, nil }),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			comparisonCalls.Add(1)
			return inspectComparisonViewForPaths(identity, original, paths), nil
		}),
		inspectBlobSourceFunc(func(_ context.Context, repository ports.PublicRepositoryIdentity, commit domain.SHA,
			path domain.RepoPath) (ports.FileVersion, error) {
			blobCalls.Add(1)
			blob := oldBlob
			if commit == identity.HeadSHA() {
				blob = headBlob
			}
			return &inspectFileVersion{repository: repository, commit: commit, path: path,
				content: []byte("line\n"), blobSHA: blob, rootTree: rootTree, lineCount: 1}, nil
		}), admission, &inspectBudget{deadline: time.Now().Add(time.Minute)})
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	result := newDirectInspectAttempt(t, identity, recordCount, admission)
	defer result.Release()
	for index := range result.records {
		result.records[index].review.Anchor = domain.ReconciledAnchor{StructuralEligible: true, IdentityTrusted: true, ProvenanceConsistent: true,
			OriginalCommit: domain.KnownObservation(original), Path: domain.KnownObservation(paths[index])}
	}
	providerContext, cancelProvider := context.WithDeadline(context.Background(), time.Now().Add(time.Minute))
	defer cancelProvider()
	localContext, cancelLocal := context.WithDeadline(providerContext, time.Now().Add(50*time.Second))
	defer cancelLocal()
	inspector.acquireStructuralEvidence(providerContext, localContext, result)
	if result.RecordCount() != recordCount || comparisonCalls.Load() != 1 || blobCalls.Load() != MaximumInspectFileGroups*2 {
		t.Fatalf("records=%d compare calls=%d blob calls=%d", result.RecordCount(), comparisonCalls.Load(), blobCalls.Load())
	}
	if !hasInspectDiagnostic(result.Diagnostics(), InspectIssueFileGroupLimit) {
		t.Fatalf("file group limit diagnostic missing: %#v", result.Diagnostics())
	}
	omitted, ok := result.RecordAt(recordCount - 1)
	if !ok || omitted.Review().Anchor.Path.Value != paths[recordCount-1] || !omitted.ResourceLimited() ||
		omitted.Comparison().Relationship.Kind != domain.CommitRelationUnknown {
		t.Fatalf("omitted logical record was dropped or assigned structural evidence: %#v", omitted)
	}
	result.Release()
	if admission.Used() != 0 {
		t.Fatalf("group-cap cleanup left %d admitted bytes", admission.Used())
	}
}

func TestInspectFatalBlobCancelsSiblingWorker(t *testing.T) {
	identity := testIdentity(t, true)
	originals := []domain.SHA{
		mustSHAForInspectTest(t, "1111111111111111111111111111111111111111"),
		mustSHAForInspectTest(t, "2222222222222222222222222222222222222222"),
	}
	paths := []domain.RepoPath{mustRepoPath("a/file.go"), mustRepoPath("b/file.go")}
	pathsByOriginal := map[domain.SHA]domain.RepoPath{originals[0]: paths[0], originals[1]: paths[1]}
	admission := &inspectAdmission{limit: 32 << 20}
	var blobCalls atomic.Int32
	siblingStarted, siblingCanceled, releaseFatal := make(chan struct{}), make(chan struct{}), make(chan struct{})
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) { return nil, nil }),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) { return nil, nil }),
		inspectComparisonSourceFunc(func(_ context.Context, _ ports.PublicRepositoryIdentity,
			original, _ domain.SHA) (ports.ComparisonView, error) {
			view := inspectComparisonViewFor(identity, original, pathsByOriginal[original], "")
			view.files[0].Patch = domain.MissingObservation[string]()
			return view, nil
		}),
		inspectBlobSourceFunc(func(ctx context.Context, _ ports.PublicRepositoryIdentity, _ domain.SHA,
			path domain.RepoPath) (ports.FileVersion, error) {
			blobCalls.Add(1)
			if path == paths[0] {
				<-releaseFatal
				return nil, ports.NewBlobError(ports.BlobFailureUnsafeDestination)
			}
			close(siblingStarted)
			<-ctx.Done()
			close(siblingCanceled)
			return nil, ports.NewBlobError(ports.BlobFailureCanceled)
		}), admission, &inspectBudget{deadline: time.Now().Add(time.Minute)})
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	result := newDirectInspectAttempt(t, identity, len(paths), admission)
	for index := range result.records {
		result.records[index].review.Anchor = domain.ReconciledAnchor{StructuralEligible: true, IdentityTrusted: true, ProvenanceConsistent: true,
			OriginalCommit: domain.KnownObservation(originals[index]), Path: domain.KnownObservation(paths[index])}
	}
	providerContext, cancelProvider := context.WithDeadline(context.Background(), time.Now().Add(time.Minute))
	defer cancelProvider()
	localContext, cancelLocal := context.WithDeadline(providerContext, time.Now().Add(50*time.Second))
	defer cancelLocal()
	workDone := make(chan struct{})
	go func() {
		inspector.acquireStructuralEvidence(providerContext, localContext, result)
		close(workDone)
	}()
	select {
	case <-siblingStarted:
	case <-time.After(time.Second):
		cancelProvider()
		close(releaseFatal)
		<-workDone
		t.Fatalf("sibling file worker did not start: status=%v diagnostics=%#v blob calls=%d records=%d",
			result.Status, result.Diagnostics(), blobCalls.Load(), result.RecordCount())
	}
	close(releaseFatal)
	select {
	case <-siblingCanceled:
	case <-time.After(time.Second):
		cancelProvider()
		<-workDone
		t.Fatal("fatal acquisition did not cancel its sibling provider call")
	}
	<-workDone
	if result.Status != AttemptFatal || blobCalls.Load() != 2 || result.Identity().Valid() || result.Target().Valid() ||
		result.PinnedHead().Valid() || result.RecordCount() != 0 || result.InvocationBudget() != nil ||
		result.ReconciliationCounts().LogicalReviewRecords != 0 || result.ReconciliationIssues() != nil ||
		!reflect.DeepEqual(result.CollectionSummary(), ReviewCollectionSummary{}) || !result.Retained() {
		t.Fatalf("fatal status=%v blob calls=%d", result.Status, blobCalls.Load())
	}
	if !hasInspectDiagnostic(result.Diagnostics(), InspectIssueFatalAcquisition) {
		t.Fatalf("fatal diagnostic was discarded: %#v", result.Diagnostics())
	}
	result.Release()
	if admission.Used() != 0 {
		t.Fatalf("fatal cancellation cleanup left %d admitted bytes", admission.Used())
	}
}

func TestInspectComparisonRejectsAmbiguousRenameDestination(t *testing.T) {
	identity := testIdentity(t, true)
	original := mustSHAForInspectTest(t, "1111111111111111111111111111111111111111")
	oldPath, _ := domain.NewRepoPath("src/old.go")
	destination, _ := domain.NewRepoPath("src/new.go")
	view := inspectComparisonViewFor(identity, original, oldPath, "")
	view.files = []ports.ComparisonFileObservation{
		{Filename: domain.KnownObservation(destination), PreviousFilename: domain.KnownObservation(oldPath),
			Status:    domain.KnownObservation(ports.ComparisonFileStatusRenamed),
			Additions: domain.KnownObservation[int64](0), Deletions: domain.KnownObservation[int64](0),
			Changes: domain.KnownObservation[int64](0), Patch: domain.MissingObservation[string]()},
		{Filename: domain.KnownObservation(destination), PreviousFilename: domain.MissingObservation[domain.RepoPath](),
			Status:    domain.KnownObservation(ports.ComparisonFileStatusAdded),
			Additions: domain.KnownObservation[int64](1), Deletions: domain.KnownObservation[int64](0),
			Changes: domain.KnownObservation[int64](1), Patch: domain.MissingObservation[string]()},
	}
	view.counts = ports.ComparisonFileCounts{Examined: 2, Retained: 2}
	admission := &inspectAdmission{limit: 1 << 20}
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) { return nil, nil }),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) { return nil, nil }),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			return view, nil
		}),
		inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			return nil, nil
		}), admission, &inspectBudget{deadline: time.Now().Add(time.Minute)})
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	repository := mustPublicRepository(identity)
	providerContext, cancelProvider := context.WithDeadline(context.Background(), time.Now().Add(time.Minute))
	defer cancelProvider()
	localContext, cancelLocal := context.WithDeadline(providerContext, time.Now().Add(50*time.Second))
	defer cancelLocal()
	response := inspector.readComparison(providerContext, localContext, repository,
		comparisonTask{key: comparisonKey{repository: canonicalRepositoryKey(identity.Target()),
			original: original, head: identity.HeadSHA()}, paths: []domain.RepoPath{oldPath}})
	if response.entry.lease != nil {
		defer response.entry.lease.Release()
	}
	selection := response.entry.selected[oldPath.String()]
	if !response.valid || selection.file.Status.State != domain.ObservationConflicted ||
		selection.file.DestinationPath.State != domain.ObservationConflicted || selection.patchState != patch.PatchConflicted ||
		view.Retained() {
		t.Fatalf("ambiguous destination was selected or view was retained: valid=%t selection=%#v retained=%t",
			response.valid, selection, view.Retained())
	}
}

func mustSHAForInspectTest(t *testing.T, value string) domain.SHA {
	t.Helper()
	sha, err := domain.ParseSHA(value)
	if err != nil {
		t.Fatal(err)
	}
	return sha
}

func inspectComparisonViewForPaths(identity ports.PRIdentity, original domain.SHA,
	paths []domain.RepoPath) *inspectComparisonView {
	headBlob, _ := domain.ParseSHA("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	view := inspectComparisonViewFor(identity, original, paths[0], "")
	view.counts = ports.ComparisonFileCounts{Examined: int64(len(paths)), Retained: int64(len(paths))}
	view.files = make([]ports.ComparisonFileObservation, len(paths))
	for index, path := range paths {
		view.files[index] = ports.ComparisonFileObservation{
			Filename: domain.KnownObservation(path), PreviousFilename: domain.MissingObservation[domain.RepoPath](),
			Status:    domain.KnownObservation(ports.ComparisonFileStatusModified),
			Additions: domain.KnownObservation[int64](1), Deletions: domain.KnownObservation[int64](1),
			Changes: domain.KnownObservation[int64](2), Patch: domain.MissingObservation[string](),
			BlobSHA: domain.KnownObservation(headBlob),
		}
	}
	return view
}

func newDirectInspectAttempt(t testing.TB, identity ports.PRIdentity, count int,
	admission *inspectAdmission) *AttemptResult {
	t.Helper()
	result := &AttemptResult{mu: &sync.RWMutex{}, Status: AttemptComplete, Finalization: FinalizationPending,
		identity: identity, cache: newInspectCache(admission), release: &attemptReleaseState{}}
	result.records = make([]attemptRecordData, count)
	bytes, ok := inspectRecordAllocationBytes(count)
	if !ok || !result.reserveResultBytes(bytes) {
		t.Fatal("could not reserve direct attempt records")
	}
	return result
}

func TestInspectProviderContextKeepsBudgetDeadlineForFinalizationReserve(t *testing.T) {
	identity := testIdentity(t, true)
	budget := &inspectBudget{deadline: time.Now().Add(time.Minute)}
	deadlineChecks := atomic.Int32{}
	checkDeadline := func(ctx context.Context) {
		deadline, ok := ctx.Deadline()
		if !ok || !deadline.Equal(budget.deadline) {
			t.Errorf("provider got deadline %v (present %t), want full invocation deadline %v", deadline, ok, budget.deadline)
		}
		deadlineChecks.Add(1)
	}
	rest, threads := completeViews(identity)
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(ctx context.Context, _ ports.PRIdentity) (ports.ReviewCommentsView, error) {
			checkDeadline(ctx)
			return rest, nil
		}),
		inspectThreadsSourceFunc(func(ctx context.Context, _ ports.PRIdentity) (ports.ReviewThreadsView, error) {
			checkDeadline(ctx)
			return threads, nil
		}),
		inspectComparisonSourceFunc(func(ctx context.Context, _ ports.PublicRepositoryIdentity, _, _ domain.SHA) (ports.ComparisonView, error) {
			checkDeadline(ctx)
			return nil, nil
		}),
		inspectBlobSourceFunc(func(ctx context.Context, _ ports.PublicRepositoryIdentity, _ domain.SHA, _ domain.RepoPath) (ports.FileVersion, error) {
			checkDeadline(ctx)
			return nil, nil
		}), &inspectAdmission{limit: 32 << 20}, budget)
	dependencies.PRSource = inspectPRSourceFunc(func(ctx context.Context, target domain.Target) (ports.PRIdentity, error) {
		checkDeadline(ctx)
		return identity, nil
	})
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	result := inspector.Inspect(context.Background(), identity.Target())
	defer result.Release()
	if result.Finalization != FinalizationPending || deadlineChecks.Load() != 3 || result.Status != AttemptComplete {
		t.Fatalf("finalization=%v provider deadline checks=%d status=%v", result.Finalization, deadlineChecks.Load(), result.Status)
	}
}

func TestInspectDoesNotStartOrdinaryWorkInsideFinalizationReserve(t *testing.T) {
	identity := testIdentity(t, true)
	calls := atomic.Int32{}
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) {
			calls.Add(1)
			return nil, nil
		}),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) {
			calls.Add(1)
			return nil, nil
		}),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			calls.Add(1)
			return nil, nil
		}),
		inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			calls.Add(1)
			return nil, nil
		}), &inspectAdmission{limit: 32 << 20}, &inspectBudget{deadline: time.Now().Add(5 * time.Second)})
	dependencies.PRSource = inspectPRSourceFunc(func(context.Context, domain.Target) (ports.PRIdentity, error) {
		calls.Add(1)
		return identity, nil
	})
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	result := inspector.Inspect(context.Background(), identity.Target())
	defer result.Release()
	if result.Status != AttemptFatal || calls.Load() != 0 || !hasInspectDiagnostic(result.Diagnostics(), InspectIssueDeadline) ||
		result.Identity().Valid() || result.RecordCount() != 0 {
		t.Fatalf("short invocation status=%v provider calls=%d diagnostics=%#v", result.Status, calls.Load(), result.Diagnostics())
	}
}

func TestInspectPreservesPartialCollectionSummaryAndReleasesViews(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	graphqlCalls := atomic.Int32{}
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) {
			return rest, ports.NewReviewCollectionError(ports.CollectionFailureRateLimited, "", false)
		}),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) {
			graphqlCalls.Add(1)
			return threads, nil
		}),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			t.Fatal("comparison should not run without reconciled anchors")
			return nil, nil
		}),
		inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			t.Fatal("blob acquisition should not run without reconciled anchors")
			return nil, nil
		}), &inspectAdmission{limit: 32 << 20}, &inspectBudget{deadline: time.Now().Add(time.Minute)})
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	result := inspector.Inspect(context.Background(), identity.Target())
	defer result.Release()
	collections := result.CollectionSummary()
	if result.Status != AttemptPartial || graphqlCalls.Load() != 1 || collections.RESTCoverage != ports.CollectionCoverageComplete ||
		collections.GraphQLCoverage != ports.CollectionCoverageComplete || !ports.SameIdentityAttempt(collections.RESTProvenance.Identity, identity) ||
		!ports.SameIdentityAttempt(collections.GraphQLProvenance.Identity, identity) || rest.Retained() || threads.Retained() {
		t.Fatalf("partial attempt status=%v graphql calls=%d summary=%#v retained REST=%t GraphQL=%t",
			result.Status, graphqlCalls.Load(), collections, rest.Retained(), threads.Retained())
	}
	if !hasInspectDiagnostic(result.Diagnostics(), InspectIssueCollectionIncomplete) {
		t.Fatalf("partial collection diagnostic missing: %#v", result.Diagnostics())
	}
}

func TestInspectStopsAfterFatalCollectionRejection(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	graphqlCalls, contentCalls := atomic.Int32{}, atomic.Int32{}
	admission := &inspectAdmission{limit: 32 << 20}
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) {
			return rest, ports.NewReviewCollectionError(ports.CollectionFailureAuthenticationRejected, "", true)
		}),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) {
			graphqlCalls.Add(1)
			return threads, nil
		}),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			contentCalls.Add(1)
			return nil, nil
		}),
		inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			contentCalls.Add(1)
			return nil, nil
		}), admission, &inspectBudget{deadline: time.Now().Add(time.Minute)})
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	result := inspector.Inspect(context.Background(), identity.Target())
	defer result.Release()
	if result.Status != AttemptFatal || graphqlCalls.Load() != 0 || contentCalls.Load() != 0 || rest.Retained() ||
		result.Identity().Valid() || result.Target().Valid() || result.PinnedHead().Valid() || result.RecordCount() != 0 ||
		result.InvocationBudget() != nil || result.ReconciliationCounts().LogicalReviewRecords != 0 ||
		result.ReconciliationIssues() != nil || !reflect.DeepEqual(result.CollectionSummary(), ReviewCollectionSummary{}) ||
		!hasInspectDiagnostic(result.Diagnostics(), InspectIssueFatalAcquisition) || !result.Retained() || admission.Used() != 0 {
		t.Fatalf("fatal status=%v graphql calls=%d content calls=%d retained REST=%t",
			result.Status, graphqlCalls.Load(), contentCalls.Load(), rest.Retained())
	}
}

func testHeadSHA(t *testing.T) domain.SHA {
	t.Helper()
	sha, err := domain.ParseSHA("0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		t.Fatal(err)
	}
	return sha
}

func waitForInspectReaders(t *testing.T, cache *inspectCache, key fileKey, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cache.mu.Lock()
		flight := cache.inflight[key]
		readers := 0
		if flight != nil {
			readers = flight.readers
		}
		cache.mu.Unlock()
		if readers == want {
			return
		}
		runtime.Gosched()
	}
	t.Fatalf("file flight did not reach %d readers", want)
}

func hasInspectDiagnostic(diagnostics []InspectDiagnostic, want InspectDiagnosticCode) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.Code == want {
			return true
		}
	}
	return false
}
