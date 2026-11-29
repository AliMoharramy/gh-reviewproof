package app

import (
	"context"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

type fakeCommentsView struct {
	retained   bool
	provenance ports.ReviewCollectionProvenance
	coverage   ports.CollectionCoverage
	counts     ports.ReviewCommentCounts
	issues     []ports.CollectionIssue
	items      []ports.ReviewCommentObservation
}

func (view *fakeCommentsView) Retained() bool                               { return view != nil && view.retained }
func (view *fakeCommentsView) Provenance() ports.ReviewCollectionProvenance { return view.provenance }
func (view *fakeCommentsView) Coverage() ports.CollectionCoverage           { return view.coverage }
func (view *fakeCommentsView) Counts() ports.ReviewCommentCounts            { return view.counts }
func (view *fakeCommentsView) Issues() []ports.CollectionIssue {
	return append([]ports.CollectionIssue(nil), view.issues...)
}
func (view *fakeCommentsView) ObservationCount() int { return len(view.items) }
func (view *fakeCommentsView) ObservationAt(index int) (ports.ReviewCommentObservation, bool) {
	if !view.Retained() || index < 0 || index >= len(view.items) {
		return ports.ReviewCommentObservation{}, false
	}
	return view.items[index], true
}
func (view *fakeCommentsView) Release() { view.retained = false }

type fakeThreadsView struct {
	retained       bool
	provenance     ports.ReviewCollectionProvenance
	coverage       ports.CollectionCoverage
	outerCoverage  ports.EnumerationCoverage
	counts         ports.ReviewThreadCounts
	issues         []ports.CollectionIssue
	threads        []ports.ReviewThreadObservation
	nested         []ports.EnumerationCoverage
	comments       []ports.ReviewThreadCommentObservation
	prObservations []ports.PullRequestThreadObservation
}

func (view *fakeThreadsView) Retained() bool                               { return view != nil && view.retained }
func (view *fakeThreadsView) Provenance() ports.ReviewCollectionProvenance { return view.provenance }
func (view *fakeThreadsView) Coverage() ports.CollectionCoverage           { return view.coverage }
func (view *fakeThreadsView) OuterCoverage() ports.EnumerationCoverage     { return view.outerCoverage }
func (view *fakeThreadsView) Counts() ports.ReviewThreadCounts             { return view.counts }
func (view *fakeThreadsView) Issues() []ports.CollectionIssue {
	return append([]ports.CollectionIssue(nil), view.issues...)
}
func (view *fakeThreadsView) ThreadCount() int { return len(view.threads) }
func (view *fakeThreadsView) ThreadAt(index int) (ports.ReviewThreadObservation, bool) {
	if !view.Retained() || index < 0 || index >= len(view.threads) {
		return ports.ReviewThreadObservation{}, false
	}
	return view.threads[index], true
}
func (view *fakeThreadsView) NestedCoverage(index int) ports.EnumerationCoverage {
	if !view.Retained() || index < 0 || index >= len(view.nested) {
		return ports.EnumerationCoverageUnknown
	}
	return view.nested[index]
}
func (view *fakeThreadsView) CommentCount() int { return len(view.comments) }
func (view *fakeThreadsView) CommentAt(index int) (ports.ReviewThreadCommentObservation, bool) {
	if !view.Retained() || index < 0 || index >= len(view.comments) {
		return ports.ReviewThreadCommentObservation{}, false
	}
	return view.comments[index], true
}
func (view *fakeThreadsView) PRObservationCount() int { return len(view.prObservations) }
func (view *fakeThreadsView) PRObservationAt(index int) (ports.PullRequestThreadObservation, bool) {
	if !view.Retained() || index < 0 || index >= len(view.prObservations) {
		return ports.PullRequestThreadObservation{}, false
	}
	return view.prObservations[index], true
}
func (view *fakeThreadsView) Release() { view.retained = false }

type fakeAdmission struct {
	fail     bool
	reserved int64
	lease    *fakeLease
}

func (admission *fakeAdmission) Reserve(bytes int64) (ports.ReconciliationLease, error) {
	if admission.fail {
		return nil, ports.ErrReconciliationAdmission
	}
	if bytes < 0 {
		return nil, ports.ErrReconciliationAdmission
	}
	admission.reserved = bytes
	admission.lease = &fakeLease{size: bytes}
	return admission.lease, nil
}

type fakeLease struct {
	size     int64
	released bool
}

func (lease *fakeLease) Grow(bytes int64) error {
	if bytes < 0 {
		return ports.ErrReconciliationAdmission
	}
	lease.size += bytes
	return nil
}
func (lease *fakeLease) Release()    { lease.released = true }
func (lease *fakeLease) Size() int64 { return lease.size }

func TestReconcileJoinsOnlyExactNodeIDsAndKeepsPlatformFalse(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(true))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	admission := &fakeAdmission{}

	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, admission)
	defer result.Release()
	if result.Status != OutcomeComplete || len(result.Records) != 1 || result.Records[0].Identity.Kind != RecordMatched {
		t.Fatalf("result = %#v", result)
	}
	record := result.Records[0]
	if value, known := record.Platform.Resolved.Value(); !known || value {
		t.Fatalf("resolved = %v, %v; want known false", value, known)
	}
	if value, known := record.Platform.Outdated.Value(); !known || !value {
		t.Fatalf("outdated = %v, %v; want known true", value, known)
	}
	if record.Anchor.Path.State != domain.ObservationValid || record.Anchor.Path.Value.String() != "src/main.go" {
		t.Fatalf("anchor = %#v", record.Anchor)
	}
	if result.Counts.LogicalReviewRecords != 1 || result.Counts.RawCommentObservations != 2 {
		t.Fatalf("counts = %#v", result.Counts)
	}
}

func TestReconcileDoesNotJoinOnNumericIdentityAloneAndPreservesOrphans(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:rest", "root-author", 10)}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:graphql", domain.KnownObservation(true), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:graphql", "opaque:graphql", "root-author", 10)}
	threads.comments[0].DatabaseID = domain.KnownObservation("10")

	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if result.Status != OutcomePartial || len(result.Records) != 2 {
		t.Fatalf("status=%v records=%d; want two unmatched orphans", result.Status, len(result.Records))
	}
	for _, record := range result.Records {
		if record.Identity.Kind == RecordMatched {
			t.Fatal("numeric ID alone created a cross-source match")
		}
	}
	if result.Counts.UnmatchedRESTRoots != 1 || result.Counts.UnmatchedGraphQLThreads != 1 {
		t.Fatalf("orphan counts = %#v", result.Counts)
	}
}

func TestReconcileUsesExactNodeIdentityWhenNumericCorroborationIsMissing(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	root := restRoot("10", "opaque:root", "root-author", 10)
	root.RESTID = domain.MissingObservation[string]()
	rest.items = []ports.ReviewCommentObservation{root}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	graphRoot := graphqlRoot("thread:1", "opaque:root", "root-author", 10)
	graphRoot.DatabaseID = domain.MissingObservation[string]()
	threads.comments = []ports.ReviewThreadCommentObservation{graphRoot}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if result.Status != OutcomeComplete || len(result.Records) != 1 || result.Records[0].Identity.Kind != RecordMatched {
		t.Fatalf("node-ID match without optional numeric corroboration = %#v", result)
	}
	if result.Records[0].Identity.RESTID.Known() {
		t.Fatal("missing REST numeric ID was fabricated")
	}
}

func TestReconcileCoalescesCompatibleRESTRootRowsWithMissingNumericID(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	known := restRoot("10", "opaque:root", "root-author", 10)
	partial := restRoot("10", "opaque:root", "root-author", 10)
	partial.RESTID = domain.MissingObservation[string]()
	rest.items = []ports.ReviewCommentObservation{known, partial}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}

	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if result.Counts.ObservedRESTRoots != 1 || result.Counts.LogicalReviewRecords != 1 || len(result.Records) != 1 ||
		result.Records[0].Identity.Kind != RecordMatched || result.Records[0].Identity.RESTID.Value != "10" {
		t.Fatalf("compatible root versions did not reconcile: %#v", result)
	}
}

func TestReconcileRetainsConflictedRESTRootNodeIdentity(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	left := restRoot("10", "opaque:left-root", "root-author", 10)
	right := restRoot("10", "opaque:right-root", "root-author", 10)
	rest.items = []ports.ReviewCommentObservation{left, right}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:left-root", "root-author", 10)}

	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records) != 2 || !result.HasIssue(IssueIdentityConflict) {
		t.Fatalf("conflicting roots were joined or dropped: %#v", result)
	}
	for _, record := range result.Records {
		if record.Identity.Kind == RecordMatched {
			t.Fatal("conflicting REST root identity was matched")
		}
		if record.Identity.RESTID.Known() && record.Identity.RESTNodeID.State != domain.ObservationConflicted {
			t.Fatalf("conflicted REST node ID was selected arbitrarily: %#v", record.Identity)
		}
	}
}

func TestReconcileAcceptsCompatibleDuplicateGraphRootVersions(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	root := graphqlRoot("thread:1", "opaque:root", "root-author", 10)
	partial := root
	partial.Author = domain.MissingObservation[ports.AuthorLogin]()
	threads.comments = []ports.ReviewThreadCommentObservation{root, partial}

	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records) != 1 || result.Records[0].Identity.Kind != RecordMatched || result.Counts.IdentityConflicts != 0 {
		t.Fatalf("compatible duplicate GraphQL root versions were rejected: %#v", result)
	}
}

func TestMissingGraphQLRootRelationCannotHideConflictingRootChronology(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	root := graphqlRoot("thread:1", "opaque:root", "root-author", 10)
	partial := root
	partial.ReplyToNodeID = domain.MissingObservation[string]()
	partial.CreatedAt = domain.KnownObservation(time.Date(2026, 11, 28, 10, 0, 12, 0, time.UTC))
	reply := graphqlReply("thread:1", "opaque:reply", "opaque:root", "review-author", 11)
	threads.comments = []ports.ReviewThreadCommentObservation{root, partial, reply}

	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records) != 1 || !result.HasIssue(IssueObservationConflict) ||
		result.Records[0].Platform.AuthorReplyObserved.Known() {
		t.Fatalf("conflicting root chronology supported an author-reply conclusion: %#v", result)
	}
}

func TestAuthorReplyTrueSurvivesPartialUnrelatedCoverage(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.coverage = ports.CollectionCoveragePartial
	rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
	threads.coverage = ports.CollectionCoveragePartial
	threads.outerCoverage = ports.EnumerationCoveragePartial
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoveragePartial}
	threads.comments = []ports.ReviewThreadCommentObservation{
		graphqlRoot("thread:1", "opaque:root", "root-author", 10),
		graphqlReply("thread:1", "opaque:reply", "opaque:root", "review-author", 11),
	}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records) != 1 {
		t.Fatalf("records = %d", len(result.Records))
	}
	if value, known := result.Records[0].Platform.AuthorReplyObserved.Value(); !known || !value {
		t.Fatalf("author reply = %v, %v; want true on positive evidence", value, known)
	}
}

func TestAuthorReplyFalseRequiresCompleteMatchingNestedEnumeration(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if value, known := result.Records[0].Platform.AuthorReplyObserved.Value(); !known || value {
		t.Fatalf("author reply = %v, %v; want known false", value, known)
	}
	threads.nested[0] = ports.EnumerationCoveragePartial
	result = Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if result.Records[0].Platform.AuthorReplyObserved.Known() {
		t.Fatal("partial nested enumeration produced a negative author-reply observation")
	}
}

func TestAnchorConflictDoesNotEraseIndependentPlatformFacts(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(true))}
	otherPath, _ := domain.NewRepoPath("src/other.go")
	threads.threads[0].Path = domain.KnownObservation(otherPath)
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records) != 1 || result.Records[0].Anchor.StructuralEligible {
		t.Fatalf("anchor unexpectedly eligible: %#v", result.Records)
	}
	if value, known := result.Records[0].Platform.Resolved.Value(); !known || value {
		t.Fatalf("known false resolved lost on anchor conflict: %v, %v", value, known)
	}
}

func TestProvenanceMismatchPreventsCrossSourceJoin(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	other := testIdentity(t, true)
	otherTarget, _ := domain.NewTarget("elsewhere", "repo", 17)
	repository, _ := ports.NewPublicRepositoryIdentity(otherTarget)
	pr, _ := ports.NewPRObservation(otherTarget, ports.PRStateOpen, other.Author(), other.HeadSHA(), other.ObservedAt())
	threads.provenance.Identity, _ = ports.NewPRIdentity(repository, pr)
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records) != 1 || result.Status != OutcomePartial || result.Records[0].Identity.Kind != RecordRESTOnly {
		t.Fatalf("incompatible provenance was mixed: status=%v records=%d", result.Status, len(result.Records))
	}
}

func TestCombinedRawAccountingCountsBothSourcesWithoutDroppingEvidence(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.counts.RawCommentObservations = 1400
	threads.counts.RawCommentObservations = 1400
	rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if result.Counts.RawCommentObservations != 2800 || len(result.Records) != 1 {
		t.Fatalf("raw accounting/evidence = %#v records=%d", result.Counts, len(result.Records))
	}
	if !result.HasIssue(IssueCombinedAdmissionDeferred) {
		t.Fatal("exceeding the proposed shared cap was not recorded as deferred admission")
	}
}

func TestAdmissionFailurePreservesSourceConflictAccounting(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.counts.ConflictedObservations = 1
	rest.counts.RawCommentObservations = 3
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{fail: true})
	defer result.Release()
	if result.Status != OutcomePartial || len(result.Records) != 0 || result.Counts.IdentityConflicts < 1 ||
		!result.HasIssue(IssueResourceAdmission) {
		t.Fatalf("admission failure erased conflict accounting: %#v", result)
	}
}

func TestReconcileOutputOrderingIsStable(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{
		restRoot("20", "opaque:z", "root-author", 20),
		restRoot("10", "opaque:a", "root-author", 10),
	}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records) != 2 || result.Records[0].Identity.RESTID.Value != "10" || result.Records[1].Identity.RESTID.Value != "20" {
		t.Fatalf("records are not sorted by stable source identity: %#v", result.Records)
	}
}

func TestReconcileCancellationCannotProduceCompleteCoverage(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := Reconcile(ctx, identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if result.Status == OutcomeComplete || !result.HasIssue(IssueCanceled) {
		t.Fatalf("canceled result = %#v", result)
	}
}

func TestReconcileCountsCompatibleDuplicatesWithoutDroppingRawObservations(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	root := restRoot("10", "opaque:root", "root-author", 10)
	rest.items = []ports.ReviewCommentObservation{root, root}
	rest.counts.RawCommentObservations = 2
	rest.counts.RetainedObservations = 2
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records) != 1 || result.Counts.RawCommentObservations != 3 ||
		result.Counts.ExactDuplicates != 1 || result.Counts.LogicalReviewRecords != 1 {
		t.Fatalf("duplicate accounting = %#v records=%d", result.Counts, len(result.Records))
	}
}

func TestReconcileDoesNotPromoteUnknownRESTRelationshipToRoot(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	unknown := restRoot("10", "opaque:maybe-root", "root-author", 10)
	unknown.Relation = ports.ReviewCommentRelationUnknown
	rest.items = []ports.ReviewCommentObservation{unknown}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records) != 0 || !result.HasIssue(IssueParentUnknown) || result.Counts.UnaccountedLogicalObservations == 0 {
		t.Fatalf("unknown REST relationship promoted or unaccounted: %#v", result)
	}
}

func TestReconcileKeepsPlatformUnknownForConflictingThreadObservations(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	threads.threads = []ports.ReviewThreadObservation{
		thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false)),
		thread("thread:1", domain.KnownObservation(true), domain.KnownObservation(false)),
	}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete, ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if value, known := result.Records[0].Platform.Resolved.Value(); known {
		t.Fatalf("conflicted thread identity produced resolved=%v", value)
	}
}

func TestGitHubLoginComparisonUsesASCIIOnlyCaseFolding(t *testing.T) {
	if !sameGitHubLogin("Review-Author", "review-author") {
		t.Fatal("ASCII case variation should be the same GitHub login")
	}
	if sameGitHubLogin("reviewK", "reviewK") {
		t.Fatal("Unicode case folding must not equate distinct login bytes")
	}
}

func TestReconcileValidatesCyclesAndCrossThreadParents(t *testing.T) {
	t.Run("cycle", func(t *testing.T) {
		identity := testIdentity(t, true)
		rest, threads := completeViews(identity)
		rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
		threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
		threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
		a := graphqlReply("thread:1", "opaque:a", "opaque:b", "review-author", 11)
		b := graphqlReply("thread:1", "opaque:b", "opaque:a", "review-author", 12)
		b.DatabaseID = domain.KnownObservation("12")
		threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10), a, b}
		result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
		defer result.Release()
		if !result.HasIssue(IssueParentCycle) || result.Records[0].Platform.AuthorReplyObserved.Known() {
			t.Fatalf("cycle was not kept ambiguous: %#v", result)
		}
	})
	t.Run("cross-thread", func(t *testing.T) {
		identity := testIdentity(t, true)
		rest, threads := completeViews(identity)
		rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
		threads.threads = []ports.ReviewThreadObservation{
			thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false)),
			thread("thread:2", domain.KnownObservation(false), domain.KnownObservation(false)),
		}
		threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete, ports.EnumerationCoverageComplete}
		threads.comments = []ports.ReviewThreadCommentObservation{
			graphqlRoot("thread:1", "opaque:root", "root-author", 10),
			graphqlReply("thread:2", "opaque:other", "opaque:root", "review-author", 11),
		}
		result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
		defer result.Release()
		if !result.HasIssue(IssueCrossThreadParent) || result.Counts.UnmatchedGraphQLThreads != 1 {
			t.Fatalf("cross-thread parent was not preserved as an orphan: %#v", result)
		}
	})
}

func TestReconcileRejectsRESTRootThatGraphQLReportsAsReply(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:shared", "root-author", 10)}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{
		graphqlRoot("thread:1", "opaque:actual-root", "root-author", 10),
		graphqlReply("thread:1", "opaque:shared", "opaque:actual-root", "review-author", 11),
	}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records) != 2 || !result.HasIssue(IssueParentConflict) ||
		result.Records[0].Identity.Kind == RecordMatched || result.Records[1].Identity.Kind == RecordMatched {
		t.Fatalf("root/reply contradiction was joined or lost: %#v", result)
	}
}

func TestOutOfContractInputsFailClosedWithExplicitCounts(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = make([]ports.ReviewCommentObservation, MaximumRESTCommentObservations+1)
	rest.counts.RawCommentObservations = int64(len(rest.items))
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if result.Status != OutcomePartial || len(result.Records) != 0 || !result.HasIssue(IssueInputLimitExceeded) {
		t.Fatalf("out-of-contract input result = %#v", result)
	}
}

func TestTypedFatalSourceCannotReturnContentRecords(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
	fatal := ports.NewReviewCollectionError(ports.CollectionFailureAuthenticationRejected, "authentication_rejected", true)
	result := Reconcile(context.Background(), identity, rest, fatal, threads, nil, &fakeAdmission{})
	defer result.Release()
	if result.Status != OutcomeFatal || len(result.Records) != 0 {
		t.Fatalf("fatal acquisition produced content: %#v", result)
	}
}

func completeViews(identity ports.PRIdentity) (*fakeCommentsView, *fakeThreadsView) {
	started := identity.ObservedAt().Add(time.Second)
	provenance := ports.ReviewCollectionProvenance{
		Identity: identity, PinnedHead: domain.KnownObservation(identity.HeadSHA()),
		PinnedObservedAt: identity.ObservedAt(), CaptureStartedAt: started, CaptureFinishedAt: started.Add(time.Second),
	}
	return &fakeCommentsView{retained: true, provenance: provenance, coverage: ports.CollectionCoverageComplete,
			counts: ports.ReviewCommentCounts{RawCommentObservations: 1, RetainedObservations: 1}},
		&fakeThreadsView{retained: true, provenance: provenance, coverage: ports.CollectionCoverageComplete,
			outerCoverage: ports.EnumerationCoverageComplete,
			counts: ports.ReviewThreadCounts{RawThreadObservations: 1, RawCommentObservations: 1,
				RetainedThreadObservations: 1, RetainedCommentObservations: 1}}
}

func testIdentity(t *testing.T, knownAuthor bool) ports.PRIdentity {
	t.Helper()
	target, err := domain.NewTarget("owner", "repo", 17)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := ports.NewPublicRepositoryIdentity(target)
	if err != nil {
		t.Fatal(err)
	}
	head, _ := domain.ParseSHA("0123456789abcdef0123456789abcdef01234567")
	author := ports.UnknownAuthorLogin()
	if knownAuthor {
		author, err = ports.NewAuthorLogin("review-author")
		if err != nil {
			t.Fatal(err)
		}
	}
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	observation, err := ports.NewPRObservation(target, ports.PRStateOpen, author, head, at)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := ports.NewPRIdentity(repository, observation)
	if err != nil {
		t.Fatal(err)
	}
	return identity
}

func restRoot(id, nodeID, author string, second int) ports.ReviewCommentObservation {
	path, _ := domain.NewRepoPath("src/main.go")
	sha, _ := domain.ParseSHA("1111111111111111111111111111111111111111")
	at := time.Date(2026, 11, 28, 10, 0, second, 0, time.UTC)
	login, _ := ports.NewAuthorLogin(author)
	line, _ := domain.NewSingleLineRange(12)
	return ports.ReviewCommentObservation{
		RESTID: domain.KnownObservation(id), NodeID: domain.KnownObservation(nodeID),
		Relation: ports.ReviewCommentRelationRoot, Author: domain.KnownObservation(login), CreatedAt: domain.KnownObservation(at),
		Anchor: ports.ReviewCommentAnchor{Fields: domain.AnchorObservation{
			OriginalCommit: domain.KnownObservation(sha), Path: domain.KnownObservation(path),
			Side: domain.KnownObservation(domain.SideRight), StartSide: domain.MissingObservation[domain.Side](),
			Subject: domain.KnownObservation(domain.SubjectLine), Range: domain.KnownObservation(line),
			OriginalLine: domain.KnownObservation[int64](12), OriginalStartLine: domain.NullObservation[int64](),
		}},
	}
}

func thread(id string, resolved, outdated domain.Observation[bool]) ports.ReviewThreadObservation {
	path, _ := domain.NewRepoPath("src/main.go")
	return ports.ReviewThreadObservation{
		NodeID: domain.KnownObservation(id), Resolved: resolved, Outdated: outdated,
		Path: domain.KnownObservation(path), SubjectType: domain.KnownObservation("LINE"),
		DiffSide: domain.KnownObservation("RIGHT"), StartDiffSide: domain.KnownObservation("RIGHT"),
		OriginalLine: domain.KnownObservation[int64](12), OriginalStartLine: domain.NullObservation[int64](),
	}
}

func graphqlRoot(threadID, nodeID, author string, second int) ports.ReviewThreadCommentObservation {
	login, _ := ports.NewAuthorLogin(author)
	at := time.Date(2026, 11, 28, 10, 0, second, 0, time.UTC)
	return ports.ReviewThreadCommentObservation{
		ThreadID: domain.KnownObservation(threadID), NodeID: domain.KnownObservation(nodeID),
		DatabaseID: domain.KnownObservation("10"), Author: domain.KnownObservation(login),
		CreatedAt: domain.KnownObservation(at), ReplyToNodeID: domain.NullObservation[string](),
	}
}

func graphqlReply(threadID, nodeID, parentNodeID, author string, second int) ports.ReviewThreadCommentObservation {
	login, _ := ports.NewAuthorLogin(author)
	at := time.Date(2026, 11, 28, 10, 0, second, 0, time.UTC)
	return ports.ReviewThreadCommentObservation{
		ThreadID: domain.KnownObservation(threadID), NodeID: domain.KnownObservation(nodeID),
		DatabaseID: domain.KnownObservation("11"), Author: domain.KnownObservation(login),
		CreatedAt: domain.KnownObservation(at), ReplyToNodeID: domain.KnownObservation(parentNodeID),
	}
}

var _ ports.ReviewCommentsView = (*fakeCommentsView)(nil)
var _ ports.ReviewThreadsView = (*fakeThreadsView)(nil)
var _ ports.ReconciliationAdmission = (*fakeAdmission)(nil)
var _ ports.ReconciliationLease = (*fakeLease)(nil)
