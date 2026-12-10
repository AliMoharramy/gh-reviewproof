package app

import (
	"context"
	"reflect"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

type fakeCommentsView struct {
	retained   bool
	countsSet  bool
	provenance ports.ReviewCollectionProvenance
	coverage   ports.CollectionCoverage
	counts     ports.ReviewCommentCounts
	issues     []ports.CollectionIssue
	items      []ports.ReviewCommentObservation
	reads      int
	failedRead int
	onRead     func(reads, index int)
}

func (view *fakeCommentsView) Retained() bool                               { return view != nil && view.retained }
func (view *fakeCommentsView) Provenance() ports.ReviewCollectionProvenance { return view.provenance }
func (view *fakeCommentsView) Coverage() ports.CollectionCoverage           { return view.coverage }
func (view *fakeCommentsView) Counts() ports.ReviewCommentCounts {
	if view.countsSet {
		return view.counts
	}
	counts := view.counts
	counts.RawCommentObservations = int64(len(view.items))
	counts.RetainedObservations = int64(len(view.items))
	for _, item := range view.items {
		switch item.Relation {
		case ports.ReviewCommentRelationRoot:
			counts.KnownRoots++
		case ports.ReviewCommentRelationReply:
			counts.KnownReplies++
		default:
			counts.UnknownRelationships++
		}
	}
	return counts
}
func (view *fakeCommentsView) Issues() []ports.CollectionIssue {
	return append([]ports.CollectionIssue(nil), view.issues...)
}
func (view *fakeCommentsView) ObservationCount() int { return len(view.items) }
func (view *fakeCommentsView) ObservationAt(index int) (ports.ReviewCommentObservation, bool) {
	view.reads++
	if view.onRead != nil {
		view.onRead(view.reads, index)
	}
	if !view.Retained() || index < 0 || index >= len(view.items) || view.failedRead == view.reads {
		return ports.ReviewCommentObservation{}, false
	}
	return view.items[index], true
}
func (view *fakeCommentsView) Release() { view.retained = false }

type fakeThreadsView struct {
	retained       bool
	countsSet      bool
	provenance     ports.ReviewCollectionProvenance
	coverage       ports.CollectionCoverage
	outerCoverage  ports.EnumerationCoverage
	counts         ports.ReviewThreadCounts
	issues         []ports.CollectionIssue
	threads        []ports.ReviewThreadObservation
	nested         []ports.EnumerationCoverage
	comments       []ports.ReviewThreadCommentObservation
	prObservations []ports.PullRequestThreadObservation
	threadCount    int
	countOverride  bool
	nestedCalls    int
	commentReads   int
	onCommentRead  func(reads, index int)
}

func (view *fakeThreadsView) Retained() bool                               { return view != nil && view.retained }
func (view *fakeThreadsView) Provenance() ports.ReviewCollectionProvenance { return view.provenance }
func (view *fakeThreadsView) Coverage() ports.CollectionCoverage           { return view.coverage }
func (view *fakeThreadsView) OuterCoverage() ports.EnumerationCoverage     { return view.outerCoverage }
func (view *fakeThreadsView) Counts() ports.ReviewThreadCounts {
	if view.countsSet {
		return view.counts
	}
	counts := view.counts
	rawThreads := int64(view.ThreadCount())
	counts.RawThreadObservations = rawThreads
	counts.ThreadAdmissionTracked = true
	counts.AdmittedThreadObservations = rawThreads
	counts.NormalizedThreadObservations = rawThreads
	counts.UsableThreadObservations = 0
	for index := 0; index < view.ThreadCount(); index++ {
		thread, ok := view.ThreadAt(index)
		if ok && thread.NodeID.Known() {
			counts.UsableThreadObservations++
		}
	}
	counts.RawCommentObservations = int64(len(view.comments))
	counts.RetainedThreadObservations = int64(view.ThreadCount())
	counts.RetainedCommentObservations = int64(len(view.comments))
	return counts
}
func (view *fakeThreadsView) Issues() []ports.CollectionIssue {
	return append([]ports.CollectionIssue(nil), view.issues...)
}
func (view *fakeThreadsView) ThreadCount() int {
	if view.countOverride {
		return view.threadCount
	}
	return len(view.threads)
}
func (view *fakeThreadsView) ThreadAt(index int) (ports.ReviewThreadObservation, bool) {
	if !view.Retained() || index < 0 || index >= len(view.threads) {
		return ports.ReviewThreadObservation{}, false
	}
	return view.threads[index], true
}
func (view *fakeThreadsView) NestedCoverage(index int) ports.EnumerationCoverage {
	view.nestedCalls++
	if !view.Retained() || index < 0 || index >= len(view.nested) {
		return ports.EnumerationCoverageUnknown
	}
	return view.nested[index]
}
func (view *fakeThreadsView) CommentCount() int { return len(view.comments) }
func (view *fakeThreadsView) CommentAt(index int) (ports.ReviewThreadCommentObservation, bool) {
	view.commentReads++
	if view.onCommentRead != nil {
		view.onCommentRead(view.commentReads, index)
	}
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
	if result.Status != OutcomeComplete || len(result.Records()) != 1 || result.Records()[0].Identity.Kind != RecordMatched {
		t.Fatalf("result = %#v", result)
	}
	record := result.Records()[0]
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
	if result.Status != OutcomePartial || len(result.Records()) != 2 {
		t.Fatalf("status=%v records=%d; want two unmatched orphans", result.Status, len(result.Records()))
	}
	for _, record := range result.Records() {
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
	if result.Status != OutcomeComplete || len(result.Records()) != 1 || result.Records()[0].Identity.Kind != RecordMatched {
		t.Fatalf("node-ID match without optional numeric corroboration = %#v", result)
	}
	if result.Records()[0].Identity.RESTID.Known() {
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
	rest.countsSet = true
	rest.counts = ports.ReviewCommentCounts{RawCommentObservations: 2, RetainedObservations: 2, KnownRoots: 2}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}

	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if result.Counts.ObservedRESTRoots != 2 || result.Counts.RepresentedRESTRootGroups != 1 ||
		result.Counts.LogicalReviewRecords != 1 || len(result.Records()) != 1 ||
		result.Records()[0].Identity.Kind != RecordMatched || result.Records()[0].Identity.RESTID.Value != "10" {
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
	if len(result.Records()) != 2 || !result.HasIssue(IssueIdentityConflict) {
		t.Fatalf("conflicting roots were joined or dropped: %#v", result)
	}
	for _, record := range result.Records() {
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
	if len(result.Records()) != 1 || result.Records()[0].Identity.Kind != RecordMatched || result.Counts.IdentityConflicts != 0 {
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
	if len(result.Records()) != 1 || !result.HasIssue(IssueObservationConflict) ||
		result.Records()[0].Platform.AuthorReplyObserved.Known() {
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
	if len(result.Records()) != 1 {
		t.Fatalf("records = %d", len(result.Records()))
	}
	if value, known := result.Records()[0].Platform.AuthorReplyObserved.Value(); !known || !value {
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
	if value, known := result.Records()[0].Platform.AuthorReplyObserved.Value(); !known || value {
		t.Fatalf("author reply = %v, %v; want known false", value, known)
	}
	threads.nested[0] = ports.EnumerationCoveragePartial
	result = Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if result.Records()[0].Platform.AuthorReplyObserved.Known() {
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
	if len(result.Records()) != 1 || result.Records()[0].Anchor.StructuralEligible {
		t.Fatalf("anchor unexpectedly eligible: %#v", result.Records())
	}
	if value, known := result.Records()[0].Platform.Resolved.Value(); !known || value {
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
	if len(result.Records()) != 1 || result.Status != OutcomePartial || result.Records()[0].Identity.Kind != RecordRESTOnly {
		t.Fatalf("incompatible provenance was mixed: status=%v records=%d", result.Status, len(result.Records()))
	}
}

func TestCombinedRawAccountingCountsBothSourcesWithoutDroppingEvidence(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.counts.RawCommentObservations = 1400
	rest.countsSet = true
	threads.counts.RawCommentObservations = 1400
	threads.countsSet = true
	rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if result.Counts.RawCommentObservations != 2800 || len(result.Records()) != 1 {
		t.Fatalf("raw accounting/evidence = %#v records=%d", result.Counts, len(result.Records()))
	}
	if !result.HasIssue(IssueCombinedAdmissionDeferred) {
		t.Fatal("exceeding the proposed shared cap was not recorded as deferred admission")
	}
}

func TestSharedAdmissionExcludesOverflowWitnessButStillReportsViolation(t *testing.T) {
	identity := testIdentity(t, true)
	t.Run("legitimate witness at the combined limit", func(t *testing.T) {
		rest, threads := completeViews(identity)
		rest.counts = ports.ReviewCommentCounts{
			AdmissionTracked: true, RawCommentObservations: 1_200, AdmittedCommentObservations: 1_200,
			NormalizedObservations: 1_200, RetainedObservations: 1,
		}
		rest.countsSet = true
		threads.counts = ports.ReviewThreadCounts{
			AdmissionTracked: true, RawThreadObservations: 1, RawCommentObservations: 801,
			AdmittedCommentObservations: 800, NormalizedObservations: 800, OverflowWitnesses: 1,
			AdmissionRefusals: 1, RetainedThreadObservations: 1, RetainedCommentObservations: 1,
		}
		threads.countsSet = true
		threads.coverage = ports.CollectionCoveragePartial
		result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
		defer result.Release()
		if !result.Counts.SharedAdmissionTracked || result.Counts.RawCommentObservations != 2_001 ||
			result.Counts.AdmittedCommentObservations != 2_000 || result.Counts.CommentOverflowWitnesses != 1 ||
			result.HasIssue(IssueCombinedAdmissionDeferred) {
			t.Fatalf("overflow witness was charged as admitted work: counts=%#v issues=%#v", result.Counts, result.Issues())
		}
	})

	t.Run("actual combined admission violation remains visible", func(t *testing.T) {
		rest, threads := completeViews(identity)
		rest.counts = ports.ReviewCommentCounts{
			AdmissionTracked: true, RawCommentObservations: 1_200, AdmittedCommentObservations: 1_200,
			NormalizedObservations: 1_200, RetainedObservations: 1,
		}
		rest.countsSet = true
		threads.counts = ports.ReviewThreadCounts{
			AdmissionTracked: true, RawThreadObservations: 1, RawCommentObservations: 1_200,
			AdmittedCommentObservations: 1_200, NormalizedObservations: 1_200,
			RetainedThreadObservations: 1, RetainedCommentObservations: 1,
		}
		threads.countsSet = true
		result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
		defer result.Release()
		if !result.HasIssue(IssueCombinedAdmissionDeferred) || result.Counts.AdmittedCommentObservations != 2_400 {
			t.Fatalf("actual combined admission violation was hidden: counts=%#v issues=%#v", result.Counts, result.Issues())
		}
	})
}

func TestReconcileReportsSeparateThreadAdmissionCounters(t *testing.T) {
	identity := testIdentity(t, true)
	for _, test := range []struct {
		name            string
		witnesses       int64
		wantSourceIssue bool
	}{
		{name: "one truthful overflow witness", witnesses: 1},
		{name: "raw and admitted counts do not reconcile", witnesses: 0, wantSourceIssue: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			rest, threads := completeViews(identity)
			rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
			threads.threads = []ports.ReviewThreadObservation{thread("thread:1",
				domain.KnownObservation(false), domain.KnownObservation(false))}
			threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
			threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
			threads.coverage = ports.CollectionCoveragePartial
			threads.outerCoverage = ports.EnumerationCoveragePartial
			threads.counts = ports.ReviewThreadCounts{
				ThreadAdmissionTracked: true, RawThreadObservations: 2, AdmittedThreadObservations: 1,
				NormalizedThreadObservations: 1, UsableThreadObservations: 1,
				ThreadOverflowWitnesses: test.witnesses, ThreadAdmissionRefusals: test.witnesses,
				AdmissionTracked: true, RawCommentObservations: 1, AdmittedCommentObservations: 1,
				NormalizedObservations: 1, RetainedThreadObservations: 1, RetainedCommentObservations: 1,
			}
			threads.countsSet = true
			result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
			defer result.Release()
			counts := result.Counts
			if counts.SharedThreadAdmissionTracked != true || counts.SourceReportedRawGraphQLThreadObservations != 2 ||
				counts.SourceReportedAdmittedGraphQLThreadObservations != 1 ||
				counts.SourceReportedGraphQLThreadOverflowWitnesses != test.witnesses ||
				counts.AdmittedGraphQLThreadObservations != 1 || counts.GraphQLThreadOverflowWitnesses != test.witnesses {
				t.Fatalf("thread-specific source counters were conflated or dropped: %+v", counts)
			}
			if test.wantSourceIssue {
				if !result.HasIssue(IssueSourceCountInconsistent) || !result.HasIssue(IssueInputLimitExceeded) {
					t.Fatalf("inconsistent thread admission counts escaped validation: issues=%v", result.Issues())
				}
			} else if result.HasIssue(IssueSourceCountInconsistent) || !result.HasIssue(IssueCollectionIncomplete) {
				t.Fatalf("truthful thread witness was rejected or marked complete: issues=%v", result.Issues())
			}
		})
	}
}

func TestAdmissionFailurePreservesSourceConflictAccounting(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.counts.ConflictedObservations = 1
	rest.counts.RawCommentObservations = 3
	rest.countsSet = true
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{fail: true})
	defer result.Release()
	if result.Status != OutcomePartial || len(result.Records()) != 0 || result.Counts.SourceReportedConflicts != 1 ||
		result.Counts.UnmaterializedConflictObservations < 1 ||
		result.Counts.UnaccountedLogicalObservations != int64(rest.ObservationCount()+threads.CommentCount()+threads.ThreadCount()) ||
		!result.HasIssue(IssueResourceAdmission) {
		t.Fatalf("admission failure erased conflict accounting: %#v", result)
	}
}

func TestCountersSeparateRawRowsIdentitiesReferencesAndLogicalRecords(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{
		restRoot("10", "opaque:root", "root-author", 10),
		restReply("11", "opaque:reply", "10", "review-author", 11),
	}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{
		graphqlRoot("thread:1", "opaque:root", "root-author", 10),
		graphqlReply("thread:1", "opaque:reply", "opaque:root", "review-author", 11),
	}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	counts := result.Counts
	if counts.ExaminedRESTCommentObservations != 2 || counts.ExaminedGraphQLCommentObservations != 2 ||
		counts.RetainedRESTCommentObservations != 2 || counts.RetainedGraphQLCommentObservations != 2 ||
		counts.RawCommentObservations != 4 || counts.DistinctValidatedIdentities != 5 ||
		counts.ParentIdentityReferences != 2 || counts.SourceExactDuplicates != 0 || counts.SourceReportedConflicts != 0 ||
		counts.ExactDuplicates != 0 || counts.IdentityConflicts != 0 || counts.ObservedRESTRoots != 1 ||
		counts.RepresentedRESTRootGroups != 1 || counts.ObservedGraphQLLogicalThreads != 1 ||
		counts.RepresentedGraphQLThreadGroups != 1 || counts.LogicalReviewRecords != 1 {
		t.Fatalf("counter categories overlapped or lost observations: %#v", counts)
	}
}

func TestInconsistentSourceCountsRetainEvidenceAndBlockKnownFalse(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
	rest.countsSet = true
	rest.counts = ports.ReviewCommentCounts{RawCommentObservations: 0, RetainedObservations: 1, KnownRoots: 1}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if !result.HasIssue(IssueSourceCountInconsistent) || len(result.Records()) != 1 ||
		result.Records()[0].Platform.AuthorReplyObserved.Known() {
		t.Fatalf("count inconsistency discarded evidence or authorized a negative: %#v", result)
	}
}

func TestCancellationDuringCollisionProcessingIsBoundedAndAccounted(t *testing.T) {
	identity := testIdentity(t, true)
	rest, _ := completeViews(identity)
	const observations = 40
	for index := 0; index < observations; index++ {
		rest.items = append(rest.items, restRoot("10", "opaque:root:"+strconv.Itoa(index), "root-author", index+10))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rest.onRead = func(reads, _ int) {
		if reads == 2*observations+5 {
			cancel()
		}
	}
	result := Reconcile(ctx, identity, rest, nil, nil, nil, &fakeAdmission{})
	defer result.Release()
	if !result.HasIssue(IssueCanceled) || result.Status == OutcomeComplete || len(result.Records()) != 0 ||
		result.Counts.UnaccountedLogicalObservations < observations {
		t.Fatalf("collision cancellation was not bounded or accounted: status=%v counts=%#v issues=%#v",
			result.Status, result.Counts, result.Issues())
	}
}

func TestExpiredInvocationDeadlineRemainsDistinct(t *testing.T) {
	identity := testIdentity(t, true)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	result := Reconcile(ctx, identity, nil, nil, nil, nil, &fakeAdmission{})
	defer result.Release()
	if !result.HasIssue(IssueDeadline) || result.HasIssue(IssueCanceled) || result.Status == OutcomeComplete {
		t.Fatalf("expired deadline was conflated with cancellation: status=%v issues=%#v", result.Status, result.Issues())
	}
}

func TestCancellationDuringParentChainTraversalIsBoundedAndAccounted(t *testing.T) {
	identity := testIdentity(t, true)
	_, threads := completeViews(identity)
	const replies = 100
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = append(threads.comments, graphqlRoot("thread:1", "opaque:root", "root-author", 10))
	for index := 1; index <= replies; index++ {
		reply := graphqlReply("thread:1", "opaque:node:"+strconv.Itoa(index), "opaque:node:"+strconv.Itoa(index-1), "review-author", index+10)
		reply.DatabaseID = domain.KnownObservation(strconv.Itoa(index + 10))
		threads.comments = append(threads.comments, reply)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	readsBeforeRelationships := 3 * len(threads.comments)
	threads.onCommentRead = func(reads, _ int) {
		if reads == readsBeforeRelationships+4 {
			cancel()
		}
	}
	result := Reconcile(ctx, identity, nil, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if !result.HasIssue(IssueCanceled) || result.Status == OutcomeComplete || len(result.Records()) != 0 ||
		result.Counts.UnaccountedLogicalObservations == 0 {
		t.Fatalf("parent traversal cancellation was not bounded or accounted: status=%v counts=%#v issues=%#v",
			result.Status, result.Counts, result.Issues())
	}
}

func TestCancellationDuringRecordMaterializationPreservesEarlierRecords(t *testing.T) {
	identity := testIdentity(t, true)
	rest, _ := completeViews(identity)
	const roots = 10
	for index := 0; index < roots; index++ {
		id := strconv.Itoa(index + 1)
		rest.items = append(rest.items, restRoot(id, "opaque:root:"+id, "root-author", index+10))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rest.onRead = func(reads, _ int) {
		if reads == 3*roots+8 {
			cancel()
		}
	}
	result := Reconcile(ctx, identity, rest, nil, nil, nil, &fakeAdmission{})
	defer result.Release()
	if !result.HasIssue(IssueCanceled) || result.Status == OutcomeComplete || len(result.Records()) != 1 ||
		result.Counts.UnaccountedLogicalObservations < roots-1 {
		t.Fatalf("materialization cancellation lost earlier work or coverage: status=%v records=%d counts=%#v issues=%#v",
			result.Status, len(result.Records()), result.Counts, result.Issues())
	}
}

func TestResultReleaseClearsBorrowedDataThroughCopies(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	admission := &fakeAdmission{}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, admission)
	if len(result.Records()) != 1 || !result.Retained() {
		t.Fatalf("result was not retained as expected: %#v", result)
	}
	borrowed := result.Records()
	resultCopy := result
	resultCopy.Release()
	if result.Retained() || resultCopy.Retained() || len(result.Records()) != 0 || len(resultCopy.Issues()) != 0 ||
		borrowed[0].Identity.Kind != RecordIdentityUnknown || admission.lease == nil || !admission.lease.released {
		t.Fatalf("copy release did not clear borrowed data and release admission: result=%#v copy=%#v lease=%#v",
			result, resultCopy, admission.lease)
	}
	result.Release()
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
	if len(result.Records()) != 2 || result.Records()[0].Identity.RESTID.Value != "10" || result.Records()[1].Identity.RESTID.Value != "20" {
		t.Fatalf("records are not sorted by stable source identity: %#v", result.Records())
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
	rest.countsSet = true
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Counts.RawCommentObservations != 3 ||
		result.Counts.ExactDuplicates != 1 || result.Counts.LogicalReviewRecords != 1 {
		t.Fatalf("duplicate accounting = %#v records=%d", result.Counts, len(result.Records()))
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
	if len(result.Records()) != 0 || !result.HasIssue(IssueParentUnknown) || result.Counts.UnaccountedLogicalObservations == 0 {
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
	if value, known := result.Records()[0].Platform.Resolved.Value(); known {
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
		if !result.HasIssue(IssueParentCycle) || result.Records()[0].Platform.AuthorReplyObserved.Known() {
			t.Fatalf("cycle was not kept ambiguous: %#v", result)
		}
	})
	t.Run("self-reference", func(t *testing.T) {
		identity := testIdentity(t, true)
		rest, threads := completeViews(identity)
		rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
		threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
		threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
		self := graphqlReply("thread:1", "opaque:self", "opaque:self", "review-author", 11)
		self.DatabaseID = domain.KnownObservation("11")
		threads.comments = []ports.ReviewThreadCommentObservation{
			graphqlRoot("thread:1", "opaque:root", "root-author", 10), self,
		}
		result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
		defer result.Release()
		if !result.HasIssue(IssueParentCycle) || result.Records()[0].Platform.AuthorReplyObserved.Known() {
			t.Fatalf("self-reference was not treated as a cycle: %#v", result)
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
	if len(result.Records()) != 2 || !result.HasIssue(IssueParentConflict) ||
		result.Records()[0].Identity.Kind == RecordMatched || result.Records()[1].Identity.Kind == RecordMatched {
		t.Fatalf("root/reply contradiction was joined or lost: %#v", result)
	}
}

func TestOutOfContractInputsFailClosedWithExplicitCounts(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = make([]ports.ReviewCommentObservation, MaximumRESTCommentObservations+1)
	rest.counts.RawCommentObservations = int64(len(rest.items))
	rest.countsSet = true
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if result.Status != OutcomePartial || len(result.Records()) != 0 || !result.HasIssue(IssueInputLimitExceeded) {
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
	if result.Status != OutcomeFatal || len(result.Records()) != 0 {
		t.Fatalf("fatal acquisition produced content: %#v", result)
	}
}

func TestGraphQLUnavailableReplyIdentityCannotProveAuthorReply(t *testing.T) {
	states := map[string]struct {
		nodeID           domain.Observation[string]
		identityConflict bool
	}{
		"missing":     {nodeID: domain.MissingObservation[string]()},
		"null":        {nodeID: domain.NullObservation[string]()},
		"invalid":     {nodeID: domain.InvalidObservation[string]()},
		"limited":     {nodeID: domain.LimitedObservation[string]()},
		"error":       {nodeID: domain.ErrorAffectedObservation[string]()},
		"unsupported": {nodeID: domain.UnsupportedObservation[string]()},
		"conflicted":  {nodeID: domain.ConflictedObservation[string](), identityConflict: true},
	}
	for name, testCase := range states {
		t.Run(name, func(t *testing.T) {
			identity := testIdentity(t, true)
			rest, threads := completeViews(identity)
			rest.items = nil
			threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
			threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
			reply := graphqlReply("thread:1", "opaque:reply", "opaque:root", "review-author", 11)
			reply.NodeID = testCase.nodeID
			threads.comments = []ports.ReviewThreadCommentObservation{
				graphqlRoot("thread:1", "opaque:root", "root-author", 10), reply,
			}
			result := Reconcile(context.Background(), identity, nil, nil, threads, nil, &fakeAdmission{})
			defer result.Release()
			if len(result.Records()) != 1 || result.Records()[0].Platform.AuthorReplyObserved.Known() ||
				!containsIssueCode(result.Records()[0].Limitations, IssueAuthorReplyUnknown) {
				t.Fatalf("unavailable reply identity produced a definitive author reply: %#v", result.Records())
			}
			if testCase.identityConflict {
				if !containsIssueCode(result.Records()[0].Limitations, IssueReplyIdentityConflict) ||
					!containsIssueCode(result.Records()[0].Limitations, IssueReplyParentConflict) {
					t.Fatalf("explicit identity contradiction was not reported as a conflict: %#v", result.Records()[0].Limitations)
				}
			} else if result.HasIssue(IssueIdentityConflict) || result.HasIssue(IssueReplyIdentityConflict) ||
				result.HasIssue(IssueParentConflict) || result.HasIssue(IssueReplyParentConflict) ||
				!containsIssueCode(result.Records()[0].Limitations, IssueReplyIdentityEvidenceUnknown) ||
				containsIssueCode(result.Records()[0].Limitations, IssueIdentityEvidenceUnknown) ||
				!containsIssueCode(result.Records()[0].Limitations, IssueParentUnknown) {
				t.Fatalf("unavailable identity was fabricated as a contradiction: %#v issues=%#v",
					result.Records()[0].Limitations, result.Issues())
			}
		})
	}
}

func TestRESTReplyProofRejectsConflictedIntermediateParent(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	threads.threads, threads.comments = nil, nil
	threads.nested = nil
	root := restRoot("10", "opaque:root", "root-author", 10)
	firstParent := restReply("11", "opaque:parent", "10", "other-author", 11)
	conflictingParent := restReply("11", "opaque:parent-conflict", "10", "other-author", 11)
	child := restReply("12", "opaque:child", "11", "review-author", 12)
	rest.items = []ports.ReviewCommentObservation{root, firstParent, conflictingParent, child}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Platform.AuthorReplyObserved.Known() {
		t.Fatalf("reply through conflicted parent established a definitive result: %#v", result.Records())
	}
}

func TestGraphQLMultiHopAuthorReplyRequiresEveryParentEdge(t *testing.T) {
	t.Run("valid chain", func(t *testing.T) {
		identity := testIdentity(t, true)
		_, threads := completeViews(identity)
		threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
		threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
		parent := graphqlReply("thread:1", "opaque:parent", "opaque:root", "other-author", 11)
		parent.DatabaseID = domain.KnownObservation("11")
		child := graphqlReply("thread:1", "opaque:child", "opaque:parent", "review-author", 12)
		child.DatabaseID = domain.KnownObservation("12")
		threads.comments = []ports.ReviewThreadCommentObservation{
			graphqlRoot("thread:1", "opaque:root", "root-author", 10), parent, child,
		}
		result := Reconcile(context.Background(), identity, nil, nil, threads, nil, &fakeAdmission{})
		defer result.Release()
		if len(result.Records()) != 1 {
			t.Fatalf("records = %d", len(result.Records()))
		}
		if value, known := result.Records()[0].Platform.AuthorReplyObserved.Value(); !known || !value {
			t.Fatalf("valid multi-hop reply = %v, %v; want true", value, known)
		}
	})
	t.Run("identity-conflicted intermediate", func(t *testing.T) {
		identity := testIdentity(t, true)
		_, threads := completeViews(identity)
		threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
		threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
		parent := graphqlReply("thread:1", "opaque:parent", "opaque:root", "other-author", 11)
		parent.IdentityConflicted = true
		parent.DatabaseID = domain.KnownObservation("11")
		child := graphqlReply("thread:1", "opaque:child", "opaque:parent", "review-author", 12)
		child.DatabaseID = domain.KnownObservation("12")
		threads.comments = []ports.ReviewThreadCommentObservation{
			graphqlRoot("thread:1", "opaque:root", "root-author", 10), parent, child,
		}
		result := Reconcile(context.Background(), identity, nil, nil, threads, nil, &fakeAdmission{})
		defer result.Release()
		if len(result.Records()) != 1 || result.Records()[0].Platform.AuthorReplyObserved.Known() {
			t.Fatalf("reply through identity-conflicted parent became definitive: %#v", result.Records())
		}
	})
	t.Run("relationship-conflicted intermediate", func(t *testing.T) {
		identity := testIdentity(t, true)
		_, threads := completeViews(identity)
		threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
		threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
		parent := graphqlReply("thread:1", "opaque:parent", "opaque:root", "other-author", 11)
		parent.DatabaseID = domain.KnownObservation("11")
		conflictingParent := parent
		conflictingParent.ReplyToNodeID = domain.KnownObservation("opaque:other-parent")
		conflictingParent.DatabaseID = domain.KnownObservation("12")
		child := graphqlReply("thread:1", "opaque:child", "opaque:parent", "review-author", 12)
		child.DatabaseID = domain.KnownObservation("13")
		threads.comments = []ports.ReviewThreadCommentObservation{
			graphqlRoot("thread:1", "opaque:root", "root-author", 10), parent, conflictingParent, child,
		}
		result := Reconcile(context.Background(), identity, nil, nil, threads, nil, &fakeAdmission{})
		defer result.Release()
		if len(result.Records()) != 1 || result.Records()[0].Platform.AuthorReplyObserved.Known() || !result.HasIssue(IssueReplyParentConflict) {
			t.Fatalf("reply through relationship-conflicted parent became definitive: records=%#v issues=%#v",
				result.Records(), result.Issues())
		}
	})
	t.Run("unrelated broken branch", func(t *testing.T) {
		identity := testIdentity(t, true)
		_, threads := completeViews(identity)
		threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
		threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoveragePartial}
		positive := graphqlReply("thread:1", "opaque:positive", "opaque:root", "review-author", 11)
		positive.DatabaseID = domain.KnownObservation("11")
		unrelated := graphqlReply("thread:1", "opaque:unrelated", "opaque:missing-parent", "other-author", 12)
		unrelated.DatabaseID = domain.KnownObservation("12")
		threads.comments = []ports.ReviewThreadCommentObservation{
			graphqlRoot("thread:1", "opaque:root", "root-author", 10), positive, unrelated,
		}
		result := Reconcile(context.Background(), identity, nil, nil, threads, nil, &fakeAdmission{})
		defer result.Release()
		if len(result.Records()) != 1 {
			t.Fatalf("records = %d", len(result.Records()))
		}
		if value, known := result.Records()[0].Platform.AuthorReplyObserved.Value(); !known || !value {
			t.Fatalf("unrelated broken branch suppressed independent positive: %v, %v", value, known)
		}
	})
}

func TestRESTInvalidReplyIdentityCannotProveAuthorReply(t *testing.T) {
	identity := testIdentity(t, true)
	root := restRoot("10", "opaque:root", "root-author", 10)
	reply := restReply("11", "opaque:reply", "10", "review-author", 11)
	reply.RESTID = domain.InvalidObservation[string]()
	comments, _ := completeViews(identity)
	comments.items = []ports.ReviewCommentObservation{root, reply}
	result := Reconcile(context.Background(), identity, comments, nil, nil, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Platform.AuthorReplyObserved.Known() ||
		!result.Records()[0].Anchor.StructuralEligible {
		t.Fatalf("REST reply without trusted identity became definitive: %#v", result.Records())
	}
}

func TestCrossSourceParentDisagreementBlocksAuthorReplyProof(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{
		restRoot("10", "opaque:root", "root-author", 10),
		restReply("11", "opaque:reply", "10", "review-author", 11),
	}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	graphReply := graphqlReply("thread:1", "opaque:reply", "opaque:other-parent", "review-author", 11)
	threads.comments = []ports.ReviewThreadCommentObservation{
		graphqlRoot("thread:1", "opaque:root", "root-author", 10), graphReply,
	}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Platform.AuthorReplyObserved.Known() || !result.HasIssue(IssueReplyParentConflict) {
		t.Fatalf("cross-source parent disagreement did not remain unknown: records=%#v issues=%#v",
			result.Records(), result.Issues())
	}
}

func TestRESTVersionConflictSummaryIsOrderInvariant(t *testing.T) {
	permutations := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for _, permutation := range permutations {
		t.Run(strconv.Itoa(permutation[0])+strconv.Itoa(permutation[1])+strconv.Itoa(permutation[2]), func(t *testing.T) {
			identity := testIdentity(t, true)
			missing := restRoot("10", "opaque:root", "root-author", 10)
			missing.Author = domain.MissingObservation[ports.AuthorLogin]()
			prAuthor, _ := ports.NewAuthorLogin("review-author")
			otherAuthor, _ := ports.NewAuthorLogin("other-author")
			versions := []ports.ReviewCommentObservation{missing, missing, missing}
			versions[1].Author = domain.KnownObservation(prAuthor)
			versions[2].Author = domain.KnownObservation(otherAuthor)
			comments, _ := completeViews(identity)
			comments.items = []ports.ReviewCommentObservation{versions[permutation[0]], versions[permutation[1]], versions[permutation[2]]}
			result := Reconcile(context.Background(), identity, comments, nil, nil, nil, &fakeAdmission{})
			defer result.Release()
			if len(result.Records()) != 1 || !containsIssueCode(result.Records()[0].Limitations, IssueObservationConflict) {
				t.Fatalf("author contradiction depended on version order: %#v", result.Records())
			}
		})
	}
}

func TestRESTChronologyConflictSummaryIsOrderInvariant(t *testing.T) {
	permutations := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for _, permutation := range permutations {
		t.Run(strconv.Itoa(permutation[0])+strconv.Itoa(permutation[1])+strconv.Itoa(permutation[2]), func(t *testing.T) {
			identity := testIdentity(t, true)
			missing := restRoot("10", "opaque:root", "root-author", 10)
			missing.CreatedAt = domain.MissingObservation[time.Time]()
			baseTime := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
			firstTime, secondTime := missing, missing
			firstTime.CreatedAt = domain.KnownObservation(baseTime.Add(time.Second))
			secondTime.CreatedAt = domain.KnownObservation(baseTime.Add(2 * time.Second))
			versions := []ports.ReviewCommentObservation{missing, firstTime, secondTime}
			comments, _ := completeViews(identity)
			comments.items = []ports.ReviewCommentObservation{versions[permutation[0]], versions[permutation[1]], versions[permutation[2]]}
			result := Reconcile(context.Background(), identity, comments, nil, nil, nil, &fakeAdmission{})
			defer result.Release()
			if len(result.Records()) != 1 || !containsIssueCode(result.Records()[0].Limitations, IssueObservationConflict) {
				t.Fatalf("chronology contradiction depended on version order: %#v", result.Records())
			}
		})
	}
}

func TestRESTReplyParentConflictSummaryIsOrderInvariant(t *testing.T) {
	permutations := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for _, permutation := range permutations {
		t.Run(strconv.Itoa(permutation[0])+strconv.Itoa(permutation[1])+strconv.Itoa(permutation[2]), func(t *testing.T) {
			identity := testIdentity(t, true)
			root := restRoot("10", "opaque:root", "root-author", 10)
			missing := restReply("11", "opaque:reply", "10", "other-author", 11)
			missing.ParentRESTID = domain.MissingObservation[string]()
			parentA, parentB := missing, missing
			parentA.ParentRESTID = domain.KnownObservation("10")
			parentB.ParentRESTID = domain.KnownObservation("12")
			versions := []ports.ReviewCommentObservation{missing, parentA, parentB}
			comments, _ := completeViews(identity)
			comments.items = []ports.ReviewCommentObservation{root, versions[permutation[0]], versions[permutation[1]], versions[permutation[2]]}
			result := Reconcile(context.Background(), identity, comments, nil, nil, nil, &fakeAdmission{})
			defer result.Release()
			if len(result.Records()) == 0 || !result.HasIssue(IssueParentConflict) {
				t.Fatalf("parent contradiction depended on version order: issues=%#v records=%#v", result.Issues(), result.Records())
			}
		})
	}
}

func TestGraphQLPRHeadMismatchDoesNotBecomeIdentityConflict(t *testing.T) {
	identity := testIdentity(t, true)
	_, threads := completeViews(identity)
	otherHead, _ := domain.ParseSHA("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	threads.provenance.PinnedHead = domain.KnownObservation(otherHead)
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(true))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, nil, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 {
		t.Fatalf("records = %d", len(result.Records()))
	}
	resolved, resolvedKnown := result.Records()[0].Platform.Resolved.Value()
	outdated, outdatedKnown := result.Records()[0].Platform.Outdated.Value()
	if len(result.Records()) != 1 || !result.HasIssue(IssueHeadInconsistent) || result.HasIssue(IssueGraphQLPRIdentityConflict) ||
		!resolvedKnown || resolved || !outdatedKnown || !outdated {
		t.Fatalf("head-only mismatch was conflated with PR identity or erased independent facts: %#v", result)
	}
	if result.Records()[0].Platform.AuthorReplyObserved.Known() || result.Records()[0].Anchor.StructuralEligible {
		t.Fatalf("head mismatch authorized reply/anchor proof: %#v", result.Records()[0])
	}
}

func TestConflictingGraphQLPRNodeVersionsInvalidateOnlyGraphQLProvenance(t *testing.T) {
	identity := testIdentity(t, true)
	_, threads := completeViews(identity)
	first := threads.prObservations[0]
	second := first
	second.Page = 2
	second.NodeID = domain.KnownObservation("PR_other")
	threads.prObservations = []ports.PullRequestThreadObservation{first, second}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(true))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, nil, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || !result.HasIssue(IssueGraphQLPRIdentityConflict) ||
		result.Records()[0].Platform.Resolved.Known() || result.Records()[0].Platform.Outdated.Known() ||
		result.Records()[0].Platform.AuthorReplyObserved.Known() ||
		!containsIssueCode(result.Records()[0].Limitations, IssueGraphQLPRIdentityConflict) {
		t.Fatalf("conflicting GraphQL PR provenance authorized source facts: records=%#v issues=%#v",
			result.Records(), result.Issues())
	}
}

func TestConflictedReplyGroupDoesNotSuppressIndependentThreadProof(t *testing.T) {
	identity := testIdentity(t, true)
	_, threads := completeViews(identity)
	threads.threads = []ports.ReviewThreadObservation{
		thread("thread:conflicted", domain.KnownObservation(false), domain.KnownObservation(false)),
		thread("thread:valid", domain.KnownObservation(false), domain.KnownObservation(false)),
	}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete, ports.EnumerationCoverageComplete}
	conflictedA := graphqlReply("thread:conflicted", "opaque:shared-parent", "opaque:root:conflicted", "other-author", 11)
	conflictedA.DatabaseID = domain.KnownObservation("11")
	conflictedB := conflictedA
	conflictedB.ReplyToNodeID = domain.KnownObservation("opaque:unrelated")
	conflictedB.DatabaseID = domain.KnownObservation("12")
	validReply := graphqlReply("thread:valid", "opaque:valid-reply", "opaque:root:valid", "review-author", 11)
	validReply.DatabaseID = domain.KnownObservation("21")
	validRoot := graphqlRoot("thread:valid", "opaque:root:valid", "root-author", 10)
	validRoot.DatabaseID = domain.KnownObservation("20")
	threads.comments = []ports.ReviewThreadCommentObservation{
		graphqlRoot("thread:conflicted", "opaque:root:conflicted", "root-author", 10), conflictedA, conflictedB,
		validRoot, validReply,
	}
	result := Reconcile(context.Background(), identity, nil, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 2 {
		t.Fatalf("unrelated GraphQL thread group was dropped: %#v", result.Records())
	}
	var validFound, conflictedFound bool
	for _, record := range result.Records() {
		switch record.Identity.ThreadID.Value {
		case "thread:valid":
			validFound = true
			if value, known := record.Platform.AuthorReplyObserved.Value(); !known || !value {
				t.Fatalf("unrelated valid thread lost its positive proof: %v, %v", value, known)
			}
		case "thread:conflicted":
			conflictedFound = true
			if record.Platform.AuthorReplyObserved.Known() ||
				!containsIssueCode(record.Limitations, IssueReplyIdentityConflict) ||
				!containsIssueCode(record.Limitations, IssueReplyParentConflict) {
				t.Fatalf("conflicted thread lacked its local limitation: %#v", record)
			}
		}
	}
	if !validFound || !conflictedFound {
		t.Fatalf("missing expected per-thread records: %#v", result.Records())
	}
}

func TestSameHeadDifferentAttemptProvenanceCannotMixViews(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
	otherAt := identity.ObservedAt().Add(time.Second)
	observation, err := ports.NewPRObservation(identity.Target(), ports.PRStateOpen, identity.Author(), identity.HeadSHA(), otherAt)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := ports.NewPublicRepositoryIdentity(identity.Target())
	if err != nil {
		t.Fatal(err)
	}
	otherAttempt, err := ports.NewPRIdentity(repository, observation)
	if err != nil {
		t.Fatal(err)
	}
	threads.provenance.Identity = otherAttempt
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Identity.Kind != RecordRESTOnly || !result.HasIssue(IssueProvenanceMismatch) {
		t.Fatalf("same-head views from distinct attempts were mixed: %#v", result)
	}
}

func TestOpposingExplicitAnchorStartSidesRemainConflicted(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	root := restRoot("10", "opaque:root", "root-author", 10)
	root.Anchor.Fields.StartSide = domain.KnownObservation(domain.SideLeft)
	rest.items = []ports.ReviewCommentObservation{root}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Anchor.StartSide.State != domain.ObservationConflicted || result.Records()[0].Anchor.StructuralEligible {
		t.Fatalf("opposing explicit start sides were normalized: %#v", result.Records())
	}
}

func TestExplicitLeftStartSideIsNotNormalizedThroughGraphNull(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	root := restRoot("10", "opaque:root", "root-author", 10)
	root.Anchor.Fields.StartSide = domain.KnownObservation(domain.SideLeft)
	rest.items = []ports.ReviewCommentObservation{root}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.threads[0].StartDiffSide = domain.NullObservation[string]()
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Anchor.StructuralEligible ||
		!result.Records()[0].Anchor.StartSide.Known() || result.Records()[0].Anchor.StartSide.Value != domain.SideLeft {
		t.Fatalf("explicit LEFT start side was replaced by null/RIGHT normalization: %#v", result.Records())
	}
}

func TestExplicitLeftStartSideIsNotNormalizedThroughGraphMissing(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	root := restRoot("10", "opaque:root", "root-author", 10)
	root.Anchor.Fields.StartSide = domain.KnownObservation(domain.SideLeft)
	rest.items = []ports.ReviewCommentObservation{root}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.threads[0].StartDiffSide = domain.MissingObservation[string]()
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Anchor.StructuralEligible ||
		!result.Records()[0].Anchor.StartSide.Known() || result.Records()[0].Anchor.StartSide.Value != domain.SideLeft {
		t.Fatalf("explicit LEFT start side was replaced by missing/RIGHT normalization: %#v", result.Records())
	}
}

func TestInvalidStartSideStatesRemainUntrusted(t *testing.T) {
	states := map[string]domain.Observation[string]{
		"invalid": domain.InvalidObservation[string](),
		"limited": domain.LimitedObservation[string](),
		"error":   domain.ErrorAffectedObservation[string](),
	}
	for name, state := range states {
		t.Run(name, func(t *testing.T) {
			identity := testIdentity(t, true)
			rest, threads := completeViews(identity)
			root := restRoot("10", "opaque:root", "root-author", 10)
			root.Anchor.Fields.StartSide = domain.NullObservation[domain.Side]()
			rest.items = []ports.ReviewCommentObservation{root}
			threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
			threads.threads[0].StartDiffSide = state
			threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
			threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
			result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
			defer result.Release()
			if len(result.Records()) != 1 || result.Records()[0].Anchor.StructuralEligible ||
				result.Records()[0].Anchor.StartSide.State != state.State {
				t.Fatalf("untrusted start side became eligible or changed state: %#v", result.Records())
			}
		})
	}
}

func TestRESTHunkConflictRemainsStickyAcrossAValidRepeat(t *testing.T) {
	permutations := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for _, permutation := range permutations {
		t.Run(strconv.Itoa(permutation[0])+strconv.Itoa(permutation[1])+strconv.Itoa(permutation[2]), func(t *testing.T) {
			identity := testIdentity(t, true)
			rest, threads := completeViews(identity)
			threads.threads, threads.comments, threads.nested = nil, nil, nil
			first := restRoot("10", "opaque:root", "root-author", 10)
			first.Anchor.DiffHunk = domain.KnownObservation("@@ -10,1 +12,1 @@\n-old\n+new")
			conflict := first
			conflict.Anchor.DiffHunk = domain.KnownObservation("@@ -11,1 +12,1 @@\n-old\n+new")
			third := first
			third.CreatedAt = domain.KnownObservation(first.CreatedAt.Value.Add(time.Second))
			versions := []ports.ReviewCommentObservation{first, conflict, third}
			rest.items = []ports.ReviewCommentObservation{versions[permutation[0]], versions[permutation[1]], versions[permutation[2]]}
			result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
			defer result.Release()
			if len(result.Records()) != 1 || result.Records()[0].Anchor.Hunk == domain.HunkSupportsAnchor {
				t.Fatalf("hunk conflict was erased by version order: %#v", result.Records())
			}
		})
	}
}

func TestGraphQLAnchorCannotCompleteAnInsufficientRESTAnchor(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	root := restRoot("10", "opaque:root", "root-author", 10)
	root.Anchor.Fields.Path = domain.MissingObservation[domain.RepoPath]()
	root.Anchor.Fields.Side = domain.MissingObservation[domain.Side]()
	root.Anchor.Fields.StartSide = domain.MissingObservation[domain.Side]()
	root.Anchor.Fields.Subject = domain.MissingObservation[domain.SubjectType]()
	root.Anchor.Fields.Range = domain.MissingObservation[domain.LineRange]()
	root.Anchor.Fields.OriginalLine = domain.MissingObservation[int64]()
	root.Anchor.OriginalLine = domain.UnknownObservation[int64]()
	root.Anchor.OriginalStartLine = domain.UnknownObservation[int64]()
	rest.items = []ports.ReviewCommentObservation{root}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Anchor.StructuralEligible {
		t.Fatalf("GraphQL fields completed an insufficient REST anchor: %#v", result.Records())
	}
}

func TestComplementaryRESTAnchorVersionsCannotManufactureEligibility(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	first := restRoot("10", "opaque:root", "root-author", 10)
	second := restRoot("10", "opaque:root", "root-author", 10)
	first.Anchor.Fields.OriginalCommit = domain.MissingObservation[domain.SHA]()
	second.Anchor.Fields.Path = domain.MissingObservation[domain.RepoPath]()
	rest.items = []ports.ReviewCommentObservation{first, second}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Anchor.StructuralEligible ||
		!result.Records()[0].Anchor.OriginalCommit.Known() || !result.Records()[0].Anchor.Path.Known() {
		t.Fatalf("complementary partial REST versions fabricated eligibility: %#v", result.Records())
	}
}

func TestAnchorRawCoordinatesMustAgreeWithNormalizedRange(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	root := restRoot("10", "opaque:root", "root-author", 10)
	root.Anchor.Fields.OriginalLine = domain.KnownObservation[int64](13)
	rest.items = []ports.ReviewCommentObservation{root}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Anchor.StructuralEligible ||
		result.Records()[0].Anchor.OriginalLine.State != domain.ObservationConflicted {
		t.Fatalf("raw original line contradicted its range without limiting eligibility: %#v", result.Records())
	}
}

func TestUnavailableGraphQLPRIdentityCannotAuthorizeSourceFacts(t *testing.T) {
	states := []struct {
		name  string
		value domain.Observation[string]
	}{
		{name: "missing", value: domain.MissingObservation[string]()},
		{name: "null", value: domain.NullObservation[string]()},
		{name: "unknown", value: domain.UnknownObservation[string]()},
		{name: "invalid", value: domain.InvalidObservation[string]()},
		{name: "limited", value: domain.LimitedObservation[string]()},
		{name: "error affected", value: domain.ErrorAffectedObservation[string]()},
		{name: "unsupported", value: domain.UnsupportedObservation[string]()},
		{name: "malformed value", value: domain.KnownObservation("bad\x00id")},
	}
	for _, testCase := range states {
		t.Run(testCase.name, func(t *testing.T) {
			identity := testIdentity(t, true)
			_, threads := completeViews(identity)
			threads.prObservations[0].NodeID = testCase.value
			threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
			threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
			threads.comments = []ports.ReviewThreadCommentObservation{
				graphqlRoot("thread:1", "opaque:root", "root-author", 10),
				graphqlReply("thread:1", "opaque:reply", "opaque:root", "review-author", 11),
			}
			result := Reconcile(context.Background(), identity, nil, nil, threads, nil, &fakeAdmission{})
			defer result.Release()
			if len(result.Records()) != 1 || result.Records()[0].Platform.AuthorReplyObserved.Known() ||
				result.Records()[0].Platform.Resolved.Known() || result.HasIssue(IssueGraphQLPRIdentityConflict) ||
				!result.HasIssue(IssueProvenanceMissing) {
				t.Fatalf("unavailable GraphQL PR identity was fabricated as a conflict or authorized source facts: %#v issues=%#v",
					result.Records(), result.Issues())
			}
		})
	}
}

func TestUnavailableGraphQLPRHeadIsMissingProvenanceNotMismatch(t *testing.T) {
	identity := testIdentity(t, true)
	_, threads := completeViews(identity)
	threads.prObservations[0].HeadSHA = domain.MissingObservation[domain.SHA]()
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, nil, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.HasIssue(IssueHeadInconsistent) || !result.HasIssue(IssueProvenanceMissing) ||
		!containsIssueCode(result.Records()[0].Limitations, IssueProvenanceMissing) ||
		result.Records()[0].Platform.AuthorReplyObserved.Known() {
		t.Fatalf("unavailable GraphQL PR head was fabricated as a mismatch or authorized source facts: records=%#v issues=%#v",
			result.Records(), result.Issues())
	}
}

func TestRESTKnownAuthorConflictIsDetectedAfterUnavailableFirstVersion(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	threads.threads, threads.comments, threads.nested = nil, nil, nil
	missing := restRoot("10", "opaque:root", "root-author", 10)
	missing.Author = domain.MissingObservation[ports.AuthorLogin]()
	prAuthor, _ := ports.NewAuthorLogin("review-author")
	otherAuthor, _ := ports.NewAuthorLogin("other-author")
	firstKnown, secondKnown := missing, missing
	firstKnown.Author = domain.KnownObservation(prAuthor)
	secondKnown.Author = domain.KnownObservation(otherAuthor)
	rest.items = []ports.ReviewCommentObservation{missing, firstKnown, secondKnown}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || !result.HasIssue(IssueObservationConflict) ||
		!containsIssueCode(result.Records()[0].Limitations, IssueObservationConflict) {
		t.Fatalf("later known author contradiction was not preserved: %#v", result)
	}
}

func TestMissingGraphQLPRObservationCannotAuthorizePositiveReply(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = nil
	threads.prObservations = nil
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{
		graphqlRoot("thread:1", "opaque:root", "root-author", 10),
		graphqlReply("thread:1", "opaque:reply", "opaque:root", "review-author", 11),
	}
	result := Reconcile(context.Background(), identity, nil, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Platform.AuthorReplyObserved.Known() {
		t.Fatalf("GraphQL evidence without PR provenance produced a definitive reply: %#v", result.Records())
	}
}

func TestMissingRootChronologyCannotProduceKnownFalse(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	root := restRoot("10", "opaque:root", "root-author", 10)
	root.CreatedAt = domain.MissingObservation[time.Time]()
	rest.items = []ports.ReviewCommentObservation{root}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	graphRoot := graphqlRoot("thread:1", "opaque:root", "root-author", 10)
	graphRoot.CreatedAt = domain.MissingObservation[time.Time]()
	threads.comments = []ports.ReviewThreadCommentObservation{graphRoot}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Platform.AuthorReplyObserved.Known() {
		t.Fatalf("missing root chronology produced a known reply result: %#v", result.Records())
	}
}

func TestSourceCoverageGapBlocksKnownFalseEvenWhenCoverageEnumsSayComplete(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
	rest.issues = []ports.CollectionIssue{{Code: "synthetic_coverage_gap", Impact: ports.CollectionIssueCoverageGap,
		Scope: ports.CollectionIssueScopeNested, Count: 1}}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Platform.AuthorReplyObserved.Known() || !result.HasIssue(IssueCollectionIncomplete) {
		t.Fatalf("source issue gap was ignored while deriving a negative reply proof: records=%#v issues=%#v",
			result.Records(), result.Issues())
	}
}

func TestFailedRetainedRowAccessCannotProduceKnownFalse(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{
		restRoot("10", "opaque:root", "root-author", 10),
		restReply("11", "opaque:reply", "10", "other-author", 11),
	}
	rest.failedRead = 4 // two estimation reads precede the second indexing read
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Platform.AuthorReplyObserved.Known() ||
		result.Counts.UnaccountedLogicalObservations == 0 || !result.HasIssue(IssueUnidentifiedObservation) {
		t.Fatalf("failed retained row access produced a negative reply proof or lost accounting: counts=%#v issues=%#v",
			result.Counts, result.Issues())
	}
}

func TestLimitPlusOneRawCommentSentinelPreservesRetainedRoots(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	threads.counts = ports.ReviewThreadCounts{}
	roots := make([]ports.ReviewCommentObservation, MaximumRESTCommentObservations)
	for index := range roots {
		id := strconv.Itoa(index + 1)
		roots[index] = restRoot(id, "opaque:root:"+id, "root-author", 10)
	}
	rest.coverage = ports.CollectionCoveragePartial
	rest.counts = ports.ReviewCommentCounts{RawCommentObservations: MaximumRESTCommentObservations + 1,
		RetainedObservations: MaximumRESTCommentObservations, KnownRoots: MaximumRESTCommentObservations}
	rest.countsSet = true
	rest.items = roots
	admission := &fakeAdmission{}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, admission)
	defer result.Release()
	if len(result.Records()) != MaximumRESTCommentObservations || cap(result.Records()) != MaximumRESTCommentObservations ||
		result.Counts.ExaminedRESTCommentObservations != MaximumRESTCommentObservations+1 ||
		!result.HasIssue(IssueCollectionIncomplete) || admission.reserved <
		int64(MaximumRESTCommentObservations)*int64(unsafe.Sizeof(LogicalReviewRecord{})) {
		t.Fatalf("valid limit-plus-one source sentinel discarded retained roots: records=%d counts=%#v issues=%#v",
			len(result.Records()), result.Counts, result.Issues())
	}
}

func TestOutOfContractThreadCountStopsBeforeNestedCoverageScan(t *testing.T) {
	identity := testIdentity(t, true)
	_, threads := completeViews(identity)
	threads.countOverride = true
	threads.threadCount = MaximumGraphQLThreadObservations + 1
	result := Reconcile(context.Background(), identity, nil, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if threads.nestedCalls != 0 || !result.HasIssue(IssueInputLimitExceeded) {
		t.Fatalf("out-of-contract thread count was scanned before validation: nested calls=%d issues=%#v",
			threads.nestedCalls, result.Issues())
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
				RetainedThreadObservations: 1, RetainedCommentObservations: 1},
			prObservations: []ports.PullRequestThreadObservation{{Page: 1, NodeID: domain.KnownObservation("PR_node"),
				HeadSHA: domain.KnownObservation(identity.HeadSHA())}}}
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

func restReply(id, nodeID, parentID, author string, second int) ports.ReviewCommentObservation {
	comment := restRoot(id, nodeID, author, second)
	comment.Relation = ports.ReviewCommentRelationReply
	comment.ParentRESTID = domain.KnownObservation(parentID)
	return comment
}

func containsIssueCode(issues []IssueCode, want IssueCode) bool {
	for _, issue := range issues {
		if issue == want {
			return true
		}
	}
	return false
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

func TestCrossSourceMissingFirstGraphVersionCannotHideContradiction(t *testing.T) {
	permutations := [][2]int{{0, 1}, {1, 0}}
	cases := []struct {
		name  string
		issue IssueCode
		setup func(*fakeCommentsView, *fakeThreadsView)
	}{
		{
			name:  "author",
			issue: IssueObservationConflict,
			setup: func(rest *fakeCommentsView, threads *fakeThreadsView) {
				rest.items = []ports.ReviewCommentObservation{
					restRoot("10", "opaque:root", "root-author", 10),
					restReply("11", "opaque:reply", "10", "other-author", 11),
				}
				missing := graphqlReply("thread:1", "opaque:reply", "opaque:root", "review-author", 12)
				missing.Author = domain.MissingObservation[ports.AuthorLogin]()
				known := graphqlReply("thread:1", "opaque:reply", "opaque:root", "review-author", 12)
				threads.comments = []ports.ReviewThreadCommentObservation{
					graphqlRoot("thread:1", "opaque:root", "root-author", 10), missing, known,
				}
			},
		},
		{
			name:  "chronology",
			issue: IssueObservationConflict,
			setup: func(rest *fakeCommentsView, threads *fakeThreadsView) {
				rest.items = []ports.ReviewCommentObservation{
					restRoot("10", "opaque:root", "root-author", 10),
					restReply("11", "opaque:reply", "10", "review-author", 11),
				}
				missing := graphqlReply("thread:1", "opaque:reply", "opaque:root", "review-author", 12)
				missing.CreatedAt = domain.MissingObservation[time.Time]()
				known := graphqlReply("thread:1", "opaque:reply", "opaque:root", "review-author", 13)
				threads.comments = []ports.ReviewThreadCommentObservation{
					graphqlRoot("thread:1", "opaque:root", "root-author", 10), missing, known,
				}
			},
		},
		{
			name:  "parent",
			issue: IssueReplyParentConflict,
			setup: func(rest *fakeCommentsView, threads *fakeThreadsView) {
				rest.items = []ports.ReviewCommentObservation{
					restRoot("12", "opaque:other-parent", "root-author", 9),
					restReply("11", "opaque:reply", "12", "review-author", 11),
				}
				missing := graphqlReply("thread:1", "opaque:reply", "opaque:root", "review-author", 12)
				missing.ReplyToNodeID = domain.MissingObservation[string]()
				known := graphqlReply("thread:1", "opaque:reply", "opaque:root", "review-author", 12)
				threads.comments = []ports.ReviewThreadCommentObservation{
					graphqlRoot("thread:1", "opaque:root", "root-author", 10), missing, known,
				}
			},
		},
		{
			name:  "numeric identity",
			issue: IssueIdentityConflict,
			setup: func(rest *fakeCommentsView, threads *fakeThreadsView) {
				rest.items = []ports.ReviewCommentObservation{
					restRoot("10", "opaque:root", "root-author", 10),
					restReply("11", "opaque:reply", "10", "review-author", 11),
				}
				missing := graphqlReply("thread:1", "opaque:reply", "opaque:root", "review-author", 12)
				missing.DatabaseID = domain.MissingObservation[string]()
				known := graphqlReply("thread:1", "opaque:reply", "opaque:root", "review-author", 12)
				known.DatabaseID = domain.KnownObservation("12")
				threads.comments = []ports.ReviewThreadCommentObservation{
					graphqlRoot("thread:1", "opaque:root", "root-author", 10), missing, known,
				}
			},
		},
	}

	for _, testCase := range cases {
		for _, permutation := range permutations {
			t.Run(testCase.name+"/"+strconv.Itoa(permutation[0])+strconv.Itoa(permutation[1]), func(t *testing.T) {
				identity := testIdentity(t, true)
				rest, threads := completeViews(identity)
				threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
				threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
				testCase.setup(rest, threads)
				first, second := threads.comments[1], threads.comments[2]
				threads.comments[1], threads.comments[2] =
					[]ports.ReviewThreadCommentObservation{first, second}[permutation[0]],
					[]ports.ReviewThreadCommentObservation{first, second}[permutation[1]]
				result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
				defer result.Release()
				var threadRecord *LogicalReviewRecord
				for index := range result.Records() {
					if result.Records()[index].Identity.ThreadID.Known() && result.Records()[index].Identity.ThreadID.Value == "thread:1" {
						threadRecord = &result.Records()[index]
						break
					}
				}
				if threadRecord == nil || threadRecord.Platform.AuthorReplyObserved.Known() || !result.HasIssue(testCase.issue) {
					t.Fatalf("cross-source %s contradiction did not block the affected positive proof: record=%#v issues=%#v",
						testCase.name, threadRecord, result.Issues())
				}
			})
		}
	}
}

func TestRetainedCountGreaterThanAccessibleRowsBlocksKnownFalse(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
	rest.countsSet = true
	rest.counts = ports.ReviewCommentCounts{RawCommentObservations: 2, RetainedObservations: 2, KnownRoots: 1}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{graphqlRoot("thread:1", "opaque:root", "root-author", 10)}
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Platform.AuthorReplyObserved.Known() ||
		!result.HasIssue(IssueSourceCountInconsistent) {
		t.Fatalf("reported retained rows unavailable in the view authorized a negative proof: counts=%#v records=%#v issues=%#v",
			result.Counts, result.Records(), result.Issues())
	}
}

func TestRetainedCountMismatchPreservesReportedAndAccessibleCounts(t *testing.T) {
	cases := []struct {
		name       string
		reported   int64
		accessible int
	}{
		{name: "reported greater", reported: 2, accessible: 1},
		{name: "accessible greater", reported: 0, accessible: 1},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			identity := testIdentity(t, true)
			rest, threads := completeViews(identity)
			for index := 0; index < testCase.accessible; index++ {
				rest.items = append(rest.items, restRoot(strconv.Itoa(index+10), "opaque:root:"+strconv.Itoa(index), "root-author", index+10))
			}
			rest.countsSet = true
			rest.counts = ports.ReviewCommentCounts{RawCommentObservations: 2,
				RetainedObservations: testCase.reported, KnownRoots: int64(testCase.accessible)}
			result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
			defer result.Release()
			if !result.HasIssue(IssueSourceCountInconsistent) || len(result.Records()) != testCase.accessible {
				t.Fatalf("retained-count discrepancy discarded evidence or went unreported: counts=%#v records=%d issues=%#v",
					result.Counts, len(result.Records()), result.Issues())
			}
			assertCountField(t, result.Counts, "SourceReportedRetainedRESTCommentObservations", testCase.reported)
			assertCountField(t, result.Counts, "SourceReportedRawRESTCommentObservations", 2)
			assertCountField(t, result.Counts, "AccessibleRESTCommentObservations", int64(testCase.accessible))
			assertCountField(t, result.Counts, "RetainedRESTCommentObservations", int64(testCase.accessible))
			assertCountField(t, result.Counts, "UnexplainedRetainedCountDiscrepancies", absCountDelta(testCase.reported, int64(testCase.accessible)))
		})
	}
}

func TestRetainedCountMismatchDoesNotSuppressIndependentPositiveProof(t *testing.T) {
	identity := testIdentity(t, true)
	_, threads := completeViews(identity)
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	threads.comments = []ports.ReviewThreadCommentObservation{
		graphqlRoot("thread:1", "opaque:root", "root-author", 10),
		graphqlReply("thread:1", "opaque:reply", "opaque:root", "review-author", 11),
	}
	threads.countsSet = true
	threads.counts = ports.ReviewThreadCounts{RawThreadObservations: 1, RawCommentObservations: 2,
		RetainedThreadObservations: 1, RetainedCommentObservations: 1}
	result := Reconcile(context.Background(), identity, nil, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || !result.HasIssue(IssueSourceCountInconsistent) {
		t.Fatalf("count mismatch discarded the independently acquired record: counts=%#v records=%#v issues=%#v",
			result.Counts, result.Records(), result.Issues())
	}
	assertCountField(t, result.Counts, "SourceReportedRawGraphQLCommentObservations", 2)
	assertCountField(t, result.Counts, "SourceReportedRetainedGraphQLCommentObservations", 1)
	assertCountField(t, result.Counts, "AccessibleGraphQLCommentObservations", 2)
	assertCountField(t, result.Counts, "SourceReportedRawGraphQLThreadObservations", 1)
	assertCountField(t, result.Counts, "SourceReportedRetainedGraphQLThreadObservations", 1)
	assertCountField(t, result.Counts, "AccessibleGraphQLThreadObservations", 1)
	assertCountField(t, result.Counts, "UnexplainedRetainedCountDiscrepancies", 1)
	if value, known := result.Records()[0].Platform.AuthorReplyObserved.Value(); !known || !value {
		t.Fatalf("independently valid positive reply proof was suppressed by an unrelated count discrepancy: %v, %v",
			value, known)
	}
}

func TestRESTPositiveReplySurvivesUnrelatedCountDiscrepancy(t *testing.T) {
	identity := testIdentity(t, true)
	rest, _ := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{
		restRoot("10", "opaque:root", "root-author", 10),
		restReply("11", "opaque:reply", "10", "review-author", 11),
	}
	rest.countsSet = true
	rest.counts = ports.ReviewCommentCounts{RawCommentObservations: 3, RetainedObservations: 3, KnownRoots: 1, KnownReplies: 1}
	result := Reconcile(context.Background(), identity, rest, nil, nil, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || !result.HasIssue(IssueSourceCountInconsistent) {
		t.Fatalf("count discrepancy discarded acquired REST evidence or went unreported: counts=%#v records=%#v issues=%#v",
			result.Counts, result.Records(), result.Issues())
	}
	if value, known := result.Records()[0].Platform.AuthorReplyObserved.Value(); !known || !value {
		t.Fatalf("independently valid REST positive proof was suppressed by an unrelated count discrepancy: %v, %v",
			value, known)
	}
}

func TestRESTPositiveReplySurvivesUnrelatedBrokenBranch(t *testing.T) {
	identity := testIdentity(t, true)
	rest, _ := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{
		restRoot("10", "opaque:root", "root-author", 10),
		restReply("11", "opaque:reply", "10", "review-author", 11),
		restReply("12", "opaque:unrelated", "99", "other-author", 12),
	}
	result := Reconcile(context.Background(), identity, rest, nil, nil, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || !result.HasIssue(IssueParentUnknown) {
		t.Fatalf("unrelated REST relationship gap was discarded or unreported: records=%#v issues=%#v",
			result.Records(), result.Issues())
	}
	if value, known := result.Records()[0].Platform.AuthorReplyObserved.Value(); !known || !value {
		t.Fatalf("unrelated REST relationship gap suppressed an independent positive proof: %v, %v",
			value, known)
	}
}

func TestOptionalGraphNumericIdentityAvailabilityDoesNotCreateConflict(t *testing.T) {
	unavailable := []struct {
		name  string
		value domain.Observation[string]
	}{
		{name: "missing", value: domain.MissingObservation[string]()},
		{name: "unknown", value: domain.UnknownObservation[string]()},
		{name: "null", value: domain.NullObservation[string]()},
		{name: "invalid", value: domain.InvalidObservation[string]()},
		{name: "limited", value: domain.LimitedObservation[string]()},
		{name: "error affected", value: domain.ErrorAffectedObservation[string]()},
		{name: "unsupported", value: domain.UnsupportedObservation[string]()},
	}
	for _, testCase := range unavailable {
		t.Run(testCase.name, func(t *testing.T) {
			identity := testIdentity(t, true)
			rest, threads := completeViews(identity)
			rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
			threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
			threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
			root := graphqlRoot("thread:1", "opaque:root", "root-author", 10)
			root.DatabaseID = testCase.value
			threads.comments = []ports.ReviewThreadCommentObservation{
				root, graphqlReply("thread:1", "opaque:reply", "opaque:root", "review-author", 11),
			}
			result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
			defer result.Release()
			if len(result.Records()) != 1 || result.HasIssue(IssueIdentityConflict) {
				t.Fatalf("unavailable optional numeric corroboration became an identity contradiction: counts=%#v records=%#v issues=%#v",
					result.Counts, result.Records(), result.Issues())
			}
			if value, known := result.Records()[0].Platform.AuthorReplyObserved.Value(); !known || !value {
				t.Fatalf("exact node identity and valid chronology failed to preserve a positive reply proof: %v, %v issues=%#v",
					value, known, result.Issues())
			}
		})
	}
}

func TestOptionalGraphNumericIdentityPreservesExactOutcomeAcrossOrderings(t *testing.T) {
	unavailable := []domain.Observation[string]{
		domain.MissingObservation[string](), domain.UnknownObservation[string](), domain.NullObservation[string](),
		domain.InvalidObservation[string](), domain.LimitedObservation[string](),
		domain.ErrorAffectedObservation[string](), domain.UnsupportedObservation[string](),
	}
	for stateIndex, state := range unavailable {
		for _, unavailableFirst := range []bool{false, true} {
			t.Run(strconv.Itoa(stateIndex)+"/unavailable-first="+strconv.FormatBool(unavailableFirst), func(t *testing.T) {
				identity := testIdentity(t, true)
				rest, threads := completeViews(identity)
				rest.items = []ports.ReviewCommentObservation{restRoot("10", "opaque:root", "root-author", 10)}
				threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
				threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
				known := graphqlRoot("thread:1", "opaque:root", "root-author", 10)
				unavailableRoot := known
				unavailableRoot.DatabaseID = state
				versions := []ports.ReviewThreadCommentObservation{known, unavailableRoot}
				if unavailableFirst {
					versions[0], versions[1] = versions[1], versions[0]
				}
				threads.comments = append(versions,
					graphqlReply("thread:1", "opaque:reply", "opaque:root", "review-author", 11))
				result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
				defer result.Release()
				if len(result.Records()) != 1 || result.Records()[0].Identity.Kind != RecordMatched ||
					result.HasIssue(IssueIdentityConflict) || result.HasIssue(IssueParentConflict) {
					t.Fatalf("optional numeric availability altered root matching or fabricated a conflict: records=%#v issues=%#v",
						result.Records(), result.Issues())
				}
				if value, known := result.Records()[0].Platform.AuthorReplyObserved.Value(); !known || !value {
					t.Fatalf("optional numeric availability changed a valid positive proof: %v, %v issues=%#v",
						value, known, result.Issues())
				}
			})
		}
	}
}

func TestOptionalNumericCorroborationComparisonIsOrderInvariant(t *testing.T) {
	unavailable := []domain.Observation[string]{
		domain.MissingObservation[string](), domain.UnknownObservation[string](), domain.NullObservation[string](),
		domain.InvalidObservation[string](), domain.LimitedObservation[string](),
		domain.ErrorAffectedObservation[string](), domain.UnsupportedObservation[string](),
	}
	known := domain.KnownObservation("10")
	for index, value := range unavailable {
		if conflictingObservation(known, value, func(left, right string) bool {
			return domain.CanonicalDecimalIdentity(left) == domain.CanonicalDecimalIdentity(right)
		}) || conflictingObservation(value, known, func(left, right string) bool {
			return domain.CanonicalDecimalIdentity(left) == domain.CanonicalDecimalIdentity(right)
		}) {
			t.Fatalf("unavailable numeric corroboration at state index %d became a contradiction in one ordering", index)
		}
	}
}

func TestCrossSourceConflictDoesNotSuppressIndependentPositiveInSameThread(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{
		restRoot("10", "opaque:root", "root-author", 10),
		restReply("11", "opaque:reply:conflicted", "10", "other-author", 11),
	}
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	missingAuthor := graphqlReply("thread:1", "opaque:reply:conflicted", "opaque:root", "review-author", 12)
	missingAuthor.Author = domain.MissingObservation[ports.AuthorLogin]()
	threads.comments = []ports.ReviewThreadCommentObservation{
		graphqlRoot("thread:1", "opaque:root", "root-author", 10),
		missingAuthor,
		graphqlReply("thread:1", "opaque:reply:conflicted", "opaque:root", "review-author", 12),
		graphqlReply("thread:1", "opaque:reply:independent", "opaque:root", "review-author", 13),
	}
	threads.comments[3].DatabaseID = domain.KnownObservation("13")
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || !result.HasIssue(IssueObservationConflict) {
		t.Fatalf("the relevant contradiction was not preserved: records=%#v issues=%#v", result.Records(), result.Issues())
	}
	if value, known := result.Records()[0].Platform.AuthorReplyObserved.Value(); !known || !value {
		t.Fatalf("a clean independently valid positive proof was suppressed by another reply conflict: %v, %v record=%#v issues=%#v",
			value, known, result.Records()[0], result.Issues())
	}
}

func TestUnavailableRequiredIdentityIsUnknownRatherThanConflict(t *testing.T) {
	identity := testIdentity(t, true)
	_, threads := completeViews(identity)
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	root := graphqlRoot("thread:1", "opaque:root", "root-author", 10)
	root.NodeID = domain.MissingObservation[string]()
	threads.comments = []ports.ReviewThreadCommentObservation{root}
	result := Reconcile(context.Background(), identity, nil, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if result.HasIssue(IssueIdentityConflict) || !result.HasIssue(IssueIdentityEvidenceUnknown) ||
		len(result.Records()) != 1 || result.Records()[0].Platform.AuthorReplyObserved.Known() {
		t.Fatalf("unavailable required identity was mislabeled or authorized a proof: counts=%#v records=%#v issues=%#v",
			result.Counts, result.Records(), result.Issues())
	}
}

func TestDuplicateHeavyIdentityGroupHasLinearObservationReads(t *testing.T) {
	identity := testIdentity(t, true)
	_, threads := completeViews(identity)
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	const duplicates = MaximumGraphQLCommentObservations
	root := graphqlRoot("thread:1", "opaque:root", "root-author", 10)
	threads.comments = make([]ports.ReviewThreadCommentObservation, duplicates)
	for index := range threads.comments {
		threads.comments[index] = root
	}
	result := Reconcile(context.Background(), identity, nil, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Counts.ExactDuplicates != duplicates-1 {
		t.Fatalf("duplicate identity group lost or multiplied evidence: counts=%#v records=%d", result.Counts, len(result.Records()))
	}
	if threads.commentReads > duplicates*4 {
		t.Fatalf("duplicate-heavy grouping performed superlinear source reads: reads=%d observations=%d",
			threads.commentReads, duplicates)
	}
}

func TestJoinRootsChecksCancellationBeforeCompletingJoin(t *testing.T) {
	ctx := &cancelAfterErrChecks{cancelAt: 4}
	result := Result{Status: OutcomeComplete}
	root := &restRootGroup{key: "rest:10", id: "10", nodeID: "opaque:root"}
	graph := []graphEntry{{threadID: "thread:1", nodeID: "opaque:root", nodeValid: true}}
	group := &graphThreadGroup{id: "thread:1", rootKnown: true, rootNodeID: "opaque:root", rootIndex: 0}
	matchedREST, matchedThreads, complete := joinRoots(ctx, &result, nil, []*restRootGroup{root}, graph,
		map[string][]int{"opaque:root": {0}}, nil, map[string]*graphThreadGroup{"thread:1": group}, true)
	if complete || len(matchedREST) != 0 || len(matchedThreads) != 0 {
		t.Fatalf("cancelled join returned partial matches: complete=%v REST=%#v GraphQL=%#v", complete, matchedREST, matchedThreads)
	}
}

func TestNumericToNodeConflictInvalidatesOverlappingIdentityVersions(t *testing.T) {
	permutations := [][3]int{
		{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0},
	}
	for restOrderIndex, restOrder := range permutations {
		for graphOrderIndex, graphOrder := range permutations {
			t.Run(strconv.Itoa(restOrderIndex)+"/"+strconv.Itoa(graphOrderIndex), func(t *testing.T) {
				identity := testIdentity(t, true)
				rest, threads := completeViews(identity)
				rootREST := restRoot("10", "opaque:root", "root-author", 10)
				commentC := restReply("11", "opaque:comment-c", "10", "other-author", 11)
				nodeOnlyB := restReply("", "opaque:reply-b", "10", "review-author", 12)
				nodeOnlyB.RESTID = domain.MissingObservation[string]()
				restRows := []ports.ReviewCommentObservation{rootREST, commentC, nodeOnlyB}
				for _, index := range restOrder {
					rest.items = append(rest.items, restRows[index])
				}

				threads.threads = []ports.ReviewThreadObservation{
					thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false)),
				}
				threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
				rootGraph := graphqlRoot("thread:1", "opaque:root", "root-author", 10)
				replyBKnownNumeric := graphqlReply("thread:1", "opaque:reply-b", "opaque:root", "review-author", 12)
				replyBUnavailableNumeric := replyBKnownNumeric
				replyBUnavailableNumeric.DatabaseID = domain.MissingObservation[string]()
				graphRows := []ports.ReviewThreadCommentObservation{rootGraph, replyBKnownNumeric, replyBUnavailableNumeric}
				for _, index := range graphOrder {
					threads.comments = append(threads.comments, graphRows[index])
				}

				result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
				defer result.Release()
				if len(result.Records()) != 1 || result.Counts.IdentityConflicts != 1 || !result.HasIssue(IssueIdentityConflict) ||
					result.Records()[0].Platform.AuthorReplyObserved.Known() {
					t.Fatalf("numeric-to-node conflict failed to invalidate every overlapping identity version: records=%#v counts=%#v issues=%#v",
						result.Records(), result.Counts, result.Issues())
				}
			})
		}
	}
}

func TestNumericIdentityConflictPreservesIndependentSameThreadReply(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{
		restRoot("10", "opaque:root", "root-author", 10),
		restReply("11", "opaque:comment-c", "10", "other-author", 11),
		restReply("", "opaque:reply-b", "10", "review-author", 12),
	}
	// The overlapping exact identity is conflicted through its known numeric
	// corroboration, while the unrelated GraphQL reply remains independently valid.
	rest.items[2].RESTID = domain.MissingObservation[string]()
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	knownNumeric := graphqlReply("thread:1", "opaque:reply-b", "opaque:root", "review-author", 12)
	missingNumeric := knownNumeric
	missingNumeric.DatabaseID = domain.MissingObservation[string]()
	threads.comments = []ports.ReviewThreadCommentObservation{
		graphqlRoot("thread:1", "opaque:root", "root-author", 10),
		knownNumeric,
		missingNumeric,
		graphqlReply("thread:1", "opaque:reply-independent", "opaque:root", "review-author", 13),
	}
	threads.comments[3].DatabaseID = domain.KnownObservation("12")
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Counts.IdentityConflicts != 1 || !result.HasIssue(IssueIdentityConflict) {
		t.Fatalf("conflict accounting changed or independent thread evidence was lost: counts=%#v records=%#v issues=%#v",
			result.Counts, result.Records(), result.Issues())
	}
	if value, known := result.Records()[0].Platform.AuthorReplyObserved.Value(); !known || !value {
		t.Fatalf("the unaffected reply in the conflicted thread did not retain its positive proof: value=%v known=%v issues=%#v",
			value, known, result.Issues())
	}
}

func TestConflictedIntermediateIdentityBlocksDescendantReplyProof(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	rest.items = []ports.ReviewCommentObservation{
		restRoot("10", "opaque:root", "root-author", 10),
		restReply("11", "opaque:comment-c", "10", "other-author", 11),
		restReply("", "opaque:reply-b", "10", "review-author", 12),
	}
	rest.items[2].RESTID = domain.MissingObservation[string]()
	threads.threads = []ports.ReviewThreadObservation{thread("thread:1", domain.KnownObservation(false), domain.KnownObservation(false))}
	threads.nested = []ports.EnumerationCoverage{ports.EnumerationCoverageComplete}
	knownNumeric := graphqlReply("thread:1", "opaque:reply-b", "opaque:root", "review-author", 12)
	missingNumeric := knownNumeric
	missingNumeric.DatabaseID = domain.MissingObservation[string]()
	threads.comments = []ports.ReviewThreadCommentObservation{
		graphqlRoot("thread:1", "opaque:root", "root-author", 10),
		knownNumeric,
		missingNumeric,
		graphqlReply("thread:1", "opaque:reply-child", "opaque:reply-b", "review-author", 13),
	}
	threads.comments[3].DatabaseID = domain.KnownObservation("12")
	result := Reconcile(context.Background(), identity, rest, nil, threads, nil, &fakeAdmission{})
	defer result.Release()
	if len(result.Records()) != 1 || result.Counts.IdentityConflicts != 1 || !result.HasIssue(IssueIdentityConflict) ||
		result.Records()[0].Platform.AuthorReplyObserved.Known() {
		t.Fatalf("descendant reply bypassed a conflicted intermediate identity: counts=%#v records=%#v issues=%#v",
			result.Counts, result.Records(), result.Issues())
	}
}

func TestOverlappingNumericConflictsPropagateOncePerExactIdentityGroup(t *testing.T) {
	const groupSize = 128
	entriesREST := make([]restEntry, groupSize)
	entriesGraph := make([]graphEntry, groupSize)
	restByID, restByNode := make(map[string][]int, groupSize), make(map[string][]int, groupSize)
	graphByNode, graphByDatabase := map[string][]int{"opaque:shared-graph": make([]int, 0, groupSize)},
		make(map[string][]int, groupSize)
	for index := 0; index < groupSize; index++ {
		numericID := strconv.Itoa(index + 1)
		restNodeID := "opaque:rest-" + numericID
		entriesREST[index] = restEntry{index: index, restID: numericID, nodeID: restNodeID,
			validRESTID: true, validNodeID: true, relation: ports.ReviewCommentRelationRoot,
			restIDObservation: domain.KnownObservation(numericID)}
		entriesGraph[index] = graphEntry{index: index, threadIndex: 0, threadID: "thread:1",
			nodeID: "opaque:shared-graph", databaseID: numericID, nodeValid: true,
			threadValid: true, databaseValid: true, parentObservation: domain.UnknownObservation[string]()}
		restByID[numericID] = []int{index}
		restByNode[restNodeID] = []int{index}
		graphByNode["opaque:shared-graph"] = append(graphByNode["opaque:shared-graph"], index)
		graphByDatabase[numericID] = []int{index}
	}
	result := Result{Status: OutcomeComplete}
	ctx := &cancelAfterErrChecks{cancelAt: 1 << 30}
	if !detectCrossSourceIdentityConflicts(ctx, &result, entriesREST, restByID, restByNode,
		entriesGraph, graphByNode, graphByDatabase, map[string]*graphThreadGroup{"thread:1": {id: "thread:1"}}) {
		t.Fatal("identity conflict propagation did not complete")
	}
	if ctx.checks > 48*groupSize {
		t.Fatalf("overlapping duplicate-heavy groups repeated exact-node fanout: context checkpoints=%d group size=%d",
			ctx.checks, groupSize)
	}
	for index, entry := range entriesGraph {
		if !entry.identityConflict || !entry.identityBad {
			t.Fatalf("conflict %d was not propagated to its exact identity group: %#v", index, entry)
		}
	}
	if result.Counts.IdentityConflicts != groupSize {
		t.Fatalf("overlapping numeric conflict units were counted more or less than once: got=%d want=%d",
			result.Counts.IdentityConflicts, groupSize)
	}
}

func TestCancellationDuringNumericIdentityPropagationStopsBoundedly(t *testing.T) {
	const groupSize = 32
	restEntries := make([]restEntry, groupSize)
	graphEntries := make([]graphEntry, groupSize)
	indices := make([]int, groupSize)
	for index := 0; index < groupSize; index++ {
		indices[index] = index
		restEntries[index] = restEntry{index: index, nodeID: "opaque:shared", validNodeID: true}
		graphEntries[index] = graphEntry{index: index, threadID: "thread:1", nodeID: "opaque:shared", nodeValid: true}
	}
	ctx := &cancelAfterErrChecks{cancelAt: 12}
	complete := propagateNumericIdentityConflicts(ctx, restEntries,
		map[string][]int{"opaque:shared": indices}, graphEntries,
		map[string][]int{"opaque:shared": indices},
		map[string]*graphThreadGroup{"thread:1": {id: "thread:1"}}, map[string]struct{}{"opaque:shared": {}})
	if complete || ctx.checks != ctx.cancelAt {
		t.Fatalf("identity propagation did not stop at cancellation: complete=%v checkpoints=%d", complete, ctx.checks)
	}
}

type cancelAfterErrChecks struct {
	checks   int
	cancelAt int
}

func (*cancelAfterErrChecks) Deadline() (time.Time, bool) { return time.Time{}, false }
func (*cancelAfterErrChecks) Done() <-chan struct{}       { return nil }
func (ctx *cancelAfterErrChecks) Err() error {
	ctx.checks++
	if ctx.checks >= ctx.cancelAt {
		return context.Canceled
	}
	return nil
}
func (*cancelAfterErrChecks) Value(any) any { return nil }

func assertCountField(t *testing.T, counts Counts, name string, want int64) {
	t.Helper()
	field := reflect.ValueOf(counts).FieldByName(name)
	if !field.IsValid() || field.Kind() != reflect.Int64 || field.Int() != want {
		t.Fatalf("count %s = %v; want %d", name, field, want)
	}
}

func absCountDelta(left, right int64) int64 {
	if left > right {
		return left - right
	}
	return right - left
}

var _ ports.ReviewCommentsView = (*fakeCommentsView)(nil)
var _ ports.ReviewThreadsView = (*fakeThreadsView)(nil)
var _ ports.ReconciliationAdmission = (*fakeAdmission)(nil)
var _ ports.ReconciliationLease = (*fakeLease)(nil)
