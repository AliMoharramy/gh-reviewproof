package github

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/app"
	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func TestGitHubReviewCommentViewPreservesNullableFieldsAndProvenance(t *testing.T) {
	identity := testPublicPRIdentity(t)
	budget := testBudget(t)
	started := fixedCommentClock()
	collection, err := newReviewCommentsCollection(identity, started, budget.RetainedPayloads())
	if err != nil {
		t.Fatal(err)
	}
	defer collection.Release()
	collection.state.coverage = ReviewCommentsComplete
	collection.state.captureFinishedAt = started.Add(time.Second)
	collection.state.counts = ReviewCommentCounts{RawCommentElements: 2, RetainedRecords: 2, KnownRoots: 1, KnownReplies: 1}
	path, _ := domain.NewRepoPath("src/α.go")
	sha, _ := domain.ParseSHA(testHeadSHA)
	author, _ := ports.NewAuthorLogin("review-author")
	collection.state.observations = []ReviewCommentObservation{
		{
			restID:   CommentField[string]{state: CommentFieldValid, value: "900719925474099312345"},
			nodeID:   CommentField[string]{state: CommentFieldValid, value: "opaque:Root"},
			relation: ReviewCommentRoot,
			author:   CommentField[ports.AuthorLogin]{state: CommentFieldValid, value: author},
			createdAt: CommentField[time.Time]{state: CommentFieldValid,
				value: started},
			anchor: ReviewCommentAnchor{
				originalCommit:    CommentField[domain.SHA]{state: CommentFieldValid, value: sha},
				path:              CommentField[domain.RepoPath]{state: CommentFieldValid, value: path},
				side:              CommentField[domain.Side]{state: CommentFieldValid, value: domain.SideRight},
				startSide:         CommentField[domain.Side]{state: CommentFieldMissing},
				subject:           CommentField[domain.SubjectType]{state: CommentFieldValid, value: domain.SubjectLine},
				originalLine:      CommentField[int64]{state: CommentFieldValid, value: 12},
				originalStartLine: CommentField[int64]{state: CommentFieldNull},
				normalizedRange: CommentField[domain.LineRange]{state: CommentFieldValid,
					value: domain.LineRange{Start: 12, End: 12}},
				diffHunk: CommentField[string]{state: CommentFieldValid, value: "@@ -11,2 +11,2 @@\n context\n-old\n+new"},
			},
		},
		{
			restID:             CommentField[string]{state: CommentFieldValid, value: "2"},
			nodeID:             CommentField[string]{state: CommentFieldNull},
			parentRESTID:       CommentField[string]{state: CommentFieldValid, value: "900719925474099312345"},
			relation:           ReviewCommentReply,
			author:             CommentField[ports.AuthorLogin]{state: CommentFieldMissing},
			createdAt:          CommentField[time.Time]{state: CommentFieldInvalid},
			identityConflicted: true,
		},
	}

	view := newGitHubReviewCommentsView(identity, collection)
	if !view.Retained() || view.Coverage() != ports.CollectionCoverageComplete {
		t.Fatal("view did not retain complete source coverage")
	}
	provenance := view.Provenance()
	if !provenance.ValidFor(identity) || !provenance.HeadMatchesExpected(identity) {
		t.Fatalf("provenance = %#v; want validated pinned provenance", provenance)
	}
	root, ok := view.ObservationAt(0)
	if !ok || root.RESTID.State != domain.ObservationValid || root.RESTID.Value != "900719925474099312345" ||
		root.NodeID.Value != "opaque:Root" || root.Relation != ports.ReviewCommentRelationRoot {
		t.Fatalf("root translation = %#v, %v", root, ok)
	}
	if root.Anchor.Fields.OriginalCommit.Value != sha || root.Anchor.Fields.OriginalLine.Value != 12 ||
		root.Anchor.Fields.OriginalStartLine.State != domain.ObservationNull || root.Anchor.DiffHunk.State != domain.ObservationValid {
		t.Fatalf("anchor translation lost independent observations: %#v", root.Anchor)
	}
	reply, ok := view.ObservationAt(1)
	if !ok || reply.NodeID.State != domain.ObservationNull || reply.Author.State != domain.ObservationMissing ||
		reply.CreatedAt.State != domain.ObservationInvalid || !reply.IdentityConflicted {
		t.Fatalf("reply translation lost unknown states: %#v, %v", reply, ok)
	}
	if view.Counts().RawCommentObservations != 2 || view.Counts().KnownRoots != 1 {
		t.Fatalf("counts = %#v", view.Counts())
	}
}

func TestGitHubThreadViewMapsMembershipToLogicalIDAndReleaseIsCopySafe(t *testing.T) {
	identity := testPublicPRIdentity(t)
	budget := testBudget(t)
	started := fixedCommentClock()
	collection, err := newReviewThreadsCollection(identity, started, budget.RetainedPayloads())
	if err != nil {
		t.Fatal(err)
	}
	collection.state.coverage = ThreadCollectionComplete
	collection.state.outerCoverage = ThreadEnumerationComplete
	collection.state.captureFinishedAt = started.Add(time.Second)
	collection.state.threads = []ReviewThreadObservation{
		{identityGroup: 0, nodeID: ThreadField[string]{state: ThreadFieldValid, value: "thread:exact"},
			resolved:    ThreadField[bool]{state: ThreadFieldValid, value: false},
			outdated:    ThreadField[bool]{state: ThreadFieldNull},
			path:        ThreadField[domain.RepoPath]{state: ThreadFieldValid, value: mustRepoPath(t, "src/α.go")},
			subjectType: ThreadField[string]{state: ThreadFieldUnsupported, value: "FUTURE_SUBJECT"}},
		{identityGroup: 0, nodeID: ThreadField[string]{state: ThreadFieldValid, value: "thread:exact"}},
	}
	collection.state.nestedCoverage = []ThreadEnumerationCoverage{ThreadEnumerationPartial, ThreadEnumerationPartial}
	collection.state.threadGroups = []threadConnectionState{{coverage: ThreadEnumerationPartial}}
	collection.state.comments = []ReviewThreadCommentObservation{
		{threadIndex: 0, nodeID: ThreadField[string]{state: ThreadFieldValid, value: "comment:root"},
			databaseID:    ThreadField[string]{state: ThreadFieldValid, value: "900719925474099312345"},
			replyToNodeID: ThreadField[string]{state: ThreadFieldNull}},
		{threadIndex: 1, nodeID: ThreadField[string]{state: ThreadFieldValid, value: "comment:reply"},
			replyToNodeID: ThreadField[string]{state: ThreadFieldValid, value: "comment:root"}},
	}
	collection.state.prObservations = []ThreadPRObservation{{
		page:    1,
		nodeID:  ThreadField[string]{state: ThreadFieldValid, value: "PR_node"},
		headSHA: ThreadField[domain.SHA]{state: ThreadFieldValid, value: identity.HeadSHA()},
	}}
	collection.state.counts = ThreadAcquisitionCounts{
		RawThreadElements: 2, RawCommentElements: 2, RetainedThreads: 2, RetainedComments: 2,
		KnownRoots: 1, KnownReplies: 1, IncompleteNestedConnections: 1,
	}
	view := newGitHubReviewThreadsView(identity, collection)
	root, ok := view.CommentAt(0)
	if !ok || root.ThreadID.Value != "thread:exact" || root.ReplyToNodeID.State != domain.ObservationNull {
		t.Fatalf("root comment translation = %#v, %v", root, ok)
	}
	reply, ok := view.CommentAt(1)
	if !ok || reply.ThreadID.Value != "thread:exact" || reply.ReplyToNodeID.Value != "comment:root" {
		t.Fatalf("reply comment translation = %#v, %v", reply, ok)
	}
	thread, ok := view.ThreadAt(0)
	if !ok || thread.Resolved.State != domain.ObservationValid || thread.Resolved.Value ||
		thread.Outdated.State != domain.ObservationNull || thread.SubjectType.State != domain.ObservationUnsupported ||
		thread.SubjectType.Value != "FUTURE_SUBJECT" {
		t.Fatalf("thread translation = %#v, %v", thread, ok)
	}
	if view.NestedCoverage(1) != ports.EnumerationCoveragePartial || view.Counts().RawCommentObservations != 2 {
		t.Fatalf("coverage/counts not preserved: coverage=%v counts=%#v", view.NestedCoverage(1), view.Counts())
	}
	pr, ok := view.PRObservationAt(0)
	if !ok || pr.HeadSHA.Value != identity.HeadSHA() || pr.NodeID.Value != "PR_node" {
		t.Fatalf("PR observation translation = %#v, %v", pr, ok)
	}
	copyView := *view
	view.Release()
	copyView.Release()
	if view.Retained() || copyView.Retained() || view.CommentCount() != 0 || view.Coverage() != ports.CollectionCoverageFatal {
		t.Fatal("copy-safe release left a readable collection")
	}
	if got := budget.RetainedPayloads().Used(); got != 0 {
		t.Fatalf("release left retained payload bytes: %d", got)
	}
}

func TestGitHubWrappersPreservePartialTypedErrorsAndFatalCleanup(t *testing.T) {
	partialComments := neutralReviewCommentsError(&ReviewCommentsCollectionError{
		issue: ReviewCommentIssueRateLimited, class: ErrorRateLimited, fatal: false,
	})
	collectionError, ok := ports.ReviewCollectionErrorOf(partialComments)
	if !ok || collectionError.Fatal() || collectionError.Kind() != ports.CollectionFailureRateLimited {
		t.Fatalf("partial comments error = %#v, %v", collectionError, ok)
	}
	partialThreads := neutralReviewThreadsError(&ReviewThreadsCollectionError{
		issue: ThreadIssueNestedIncomplete, class: ErrorInvalidResponse, fatal: false,
	})
	collectionError, ok = ports.ReviewCollectionErrorOf(partialThreads)
	if !ok || collectionError.Fatal() || collectionError.Kind() != ports.CollectionFailureInvalidResponse {
		t.Fatalf("partial thread error = %#v, %v", collectionError, ok)
	}

	var source *IdentitySource
	comments, commentsErr := source.ListReviewComments(context.Background(), testPublicPRIdentity(t))
	threads, threadsErr := source.ListReviewThreads(context.Background(), testPublicPRIdentity(t))
	for _, result := range []struct {
		view ports.ReviewCommentsView
		err  error
	}{{comments, commentsErr}} {
		translated, recognized := ports.ReviewCollectionErrorOf(result.err)
		if !recognized || !translated.Fatal() || result.view.Coverage() != ports.CollectionCoverageFatal {
			t.Fatalf("fatal comment wrapper result view=%v error=%v", result.view, result.err)
		}
		result.view.Release()
		if result.view.Retained() {
			t.Fatal("fatal comment evidence retained after release")
		}
	}
	threadError, recognized := ports.ReviewCollectionErrorOf(threadsErr)
	if !recognized || !threadError.Fatal() || threads.Coverage() != ports.CollectionCoverageFatal {
		t.Fatalf("fatal thread wrapper result view=%v error=%v", threads, threadsErr)
	}
	threads.Release()
	if threads.Retained() {
		t.Fatal("fatal thread evidence retained after release")
	}
}

func TestConflictedThreadMembershipKeepsObservedIDButCannotAuthorizeIt(t *testing.T) {
	identity := testPublicPRIdentity(t)
	budget := testBudget(t)
	started := fixedCommentClock()
	collection, err := newReviewThreadsCollection(identity, started, budget.RetainedPayloads())
	if err != nil {
		t.Fatal(err)
	}
	defer collection.Release()
	collection.state.coverage = ThreadCollectionPartial
	collection.state.outerCoverage = ThreadEnumerationPartial
	collection.state.captureFinishedAt = started.Add(time.Second)
	collection.state.threads = []ReviewThreadObservation{{identityGroup: 0,
		nodeID: ThreadField[string]{state: ThreadFieldValid, value: "thread:observed"}, identityConflicted: true}}
	collection.state.threadGroups = []threadConnectionState{{identityConflicted: true, coverage: ThreadEnumerationPartial}}
	collection.state.nestedCoverage = []ThreadEnumerationCoverage{ThreadEnumerationPartial}
	collection.state.comments = []ReviewThreadCommentObservation{{threadIndex: 0,
		nodeID:        ThreadField[string]{state: ThreadFieldValid, value: "comment:root"},
		replyToNodeID: ThreadField[string]{state: ThreadFieldNull}}}
	collection.state.prObservations = []ThreadPRObservation{{page: 1,
		nodeID:  ThreadField[string]{state: ThreadFieldValid, value: "PR_node"},
		headSHA: ThreadField[domain.SHA]{state: ThreadFieldValid, value: identity.HeadSHA()}}}
	collection.state.counts = ThreadAcquisitionCounts{RawThreadElements: 1, RawCommentElements: 1,
		RetainedThreads: 1, RetainedComments: 1, KnownRoots: 1, IncompleteNestedConnections: 1}
	view := newGitHubReviewThreadsView(identity, collection)
	comment, ok := view.CommentAt(0)
	if !ok || comment.ThreadID.State != domain.ObservationValid || comment.ThreadID.Value != "thread:observed" || !comment.IdentityConflicted {
		t.Fatalf("conflicted membership identity/trust = %#v; want retained observed ID and false trust", comment)
	}
	source := &IdentitySource{client: &Client{budget: budget}}
	result := app.Reconcile(context.Background(), identity, nil, nil, view, nil, source.ReconciliationAdmission())
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Identity.ThreadID.State != domain.ObservationValid ||
		result.Records()[0].Identity.ThreadID.Value != "thread:observed" || result.Records()[0].Identity.Kind != app.RecordAmbiguous ||
		result.Records()[0].Platform.AuthorReplyObserved.Known() {
		t.Fatalf("conflicted membership was discarded or authorized: %#v", result.Records())
	}
}

func TestC09PartialIdentitySurvivesNeutralWrapperWithoutProvingReply(t *testing.T) {
	identity := reviewAuthorPRIdentity(t)
	budget := testBudget(t)
	started := fixedCommentClock()
	collection, err := newReviewThreadsCollection(identity, started, budget.RetainedPayloads())
	if err != nil {
		t.Fatal(err)
	}
	defer collection.Release()
	collection.state.coverage = ThreadCollectionComplete
	collection.state.outerCoverage = ThreadEnumerationComplete
	collection.state.captureFinishedAt = started.Add(time.Second)
	collection.state.threads = []ReviewThreadObservation{{identityGroup: 0,
		nodeID:   ThreadField[string]{state: ThreadFieldValid, value: "thread:exact"},
		resolved: ThreadField[bool]{state: ThreadFieldValid, value: false},
		outdated: ThreadField[bool]{state: ThreadFieldValid, value: false}}}
	collection.state.threadGroups = []threadConnectionState{{coverage: ThreadEnumerationComplete}}
	collection.state.nestedCoverage = []ThreadEnumerationCoverage{ThreadEnumerationComplete}
	rootTime := started
	rootAuthor, _ := ports.NewAuthorLogin("root-author")
	replyAuthor, _ := ports.NewAuthorLogin("review-author")
	collection.state.comments = []ReviewThreadCommentObservation{
		{threadIndex: 0, nodeID: ThreadField[string]{state: ThreadFieldValid, value: "comment:root"},
			databaseID:    ThreadField[string]{state: ThreadFieldValid, value: "10"},
			authorLogin:   ThreadField[ports.AuthorLogin]{state: ThreadFieldValid, value: rootAuthor},
			createdAt:     ThreadField[time.Time]{state: ThreadFieldValid, value: rootTime},
			replyToNodeID: ThreadField[string]{state: ThreadFieldNull}},
		{threadIndex: 0, nodeID: ThreadField[string]{state: ThreadFieldMissing},
			databaseID:    ThreadField[string]{state: ThreadFieldValid, value: "11"},
			authorLogin:   ThreadField[ports.AuthorLogin]{state: ThreadFieldValid, value: replyAuthor},
			createdAt:     ThreadField[time.Time]{state: ThreadFieldValid, value: rootTime.Add(time.Second)},
			replyToNodeID: ThreadField[string]{state: ThreadFieldValid, value: "comment:root"}},
	}
	collection.state.prObservations = []ThreadPRObservation{{page: 1,
		nodeID:  ThreadField[string]{state: ThreadFieldValid, value: "PR_node"},
		headSHA: ThreadField[domain.SHA]{state: ThreadFieldValid, value: identity.HeadSHA()}}}
	collection.state.pinnedHead = identity.HeadSHA()
	collection.state.pinnedObservedAt = identity.ObservedAt()
	collection.state.counts = ThreadAcquisitionCounts{RawThreadElements: 1, RawCommentElements: 2,
		RetainedThreads: 1, RetainedComments: 2, KnownRoots: 1, KnownReplies: 1, CompleteNestedConnections: 1}

	view := newGitHubReviewThreadsView(identity, collection)
	defer view.Release()
	comment, ok := view.CommentAt(1)
	if !ok || comment.NodeID.State != domain.ObservationMissing || !comment.ThreadID.Known() {
		t.Fatalf("neutral wrapper did not preserve partial node identity and membership: %#v", comment)
	}
	source := &IdentitySource{client: &Client{budget: budget}}
	result := app.Reconcile(context.Background(), identity, nil, nil, view, nil, source.ReconciliationAdmission())
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Platform.AuthorReplyObserved.Known() {
		t.Fatalf("C09 partial identity survived translation but still proved a reply: %#v", result.Records())
	}
}

func TestC08CommentLimitSentinelRetainsTranslatedEvidenceThroughReconciliation(t *testing.T) {
	identity := testPublicPRIdentity(t)
	budget := testBudget(t)
	started := fixedCommentClock()
	collection, err := newReviewCommentsCollection(identity, started, budget.RetainedPayloads())
	if err != nil {
		t.Fatal(err)
	}
	defer collection.Release()
	collection.state.coverage = ReviewCommentsPartial
	collection.state.captureFinishedAt = started.Add(time.Second)
	collection.state.publicPRHead = identity.HeadSHA()
	collection.state.publicPRObservedAt = identity.ObservedAt()
	collection.state.observations = make([]ReviewCommentObservation, 2_000)
	for index := range collection.state.observations {
		id := strconv.Itoa(index + 1)
		collection.state.observations[index] = ReviewCommentObservation{
			restID:   CommentField[string]{state: CommentFieldValid, value: id},
			nodeID:   CommentField[string]{state: CommentFieldValid, value: "opaque:root:" + id},
			relation: ReviewCommentRoot,
		}
	}
	collection.state.counts = ReviewCommentCounts{RawCommentElements: 2_001, RetainedRecords: 2_000, KnownRoots: 2_000}
	view := newGitHubReviewCommentsView(identity, collection)
	defer view.Release()
	source := &IdentitySource{client: &Client{budget: budget}}
	result := app.Reconcile(context.Background(), identity, view, nil, nil, nil, source.ReconciliationAdmission())
	defer result.Release()
	if len(result.Records()) != 2_000 || result.Counts.ExaminedRESTCommentObservations != 2_001 ||
		result.Counts.RetainedRESTCommentObservations != 2_000 {
		t.Fatalf("C08 limit sentinel did not preserve exact raw/retained counts and evidence: records=%d counts=%#v",
			len(result.Records()), result.Counts)
	}
}

func TestC09ThreadLimitSentinelRetainsTranslatedThreadEvidence(t *testing.T) {
	identity := testPublicPRIdentity(t)
	budget := testBudget(t)
	started := fixedCommentClock()
	collection, err := newReviewThreadsCollection(identity, started, budget.RetainedPayloads())
	if err != nil {
		t.Fatal(err)
	}
	defer collection.Release()
	collection.state.coverage = ThreadCollectionPartial
	collection.state.outerCoverage = ThreadEnumerationPartial
	collection.state.captureFinishedAt = started.Add(time.Second)
	collection.state.threads = make([]ReviewThreadObservation, 500)
	collection.state.threadGroups = make([]threadConnectionState, 500)
	collection.state.nestedCoverage = make([]ThreadEnumerationCoverage, 500)
	for index := range collection.state.threads {
		collection.state.threads[index] = ReviewThreadObservation{identityGroup: index,
			nodeID: ThreadField[string]{state: ThreadFieldValid, value: "thread:" + strconv.Itoa(index+1)}}
		collection.state.threadGroups[index].coverage = ThreadEnumerationPartial
		collection.state.nestedCoverage[index] = ThreadEnumerationPartial
	}
	collection.state.prObservations = []ThreadPRObservation{{page: 1,
		nodeID:  ThreadField[string]{state: ThreadFieldValid, value: "PR_node"},
		headSHA: ThreadField[domain.SHA]{state: ThreadFieldValid, value: identity.HeadSHA()}}}
	collection.state.counts = ThreadAcquisitionCounts{RawThreadElements: 501, RetainedThreads: 500,
		IncompleteNestedConnections: 500}
	collection.state.pinnedHead = identity.HeadSHA()
	collection.state.pinnedObservedAt = identity.ObservedAt()
	view := newGitHubReviewThreadsView(identity, collection)
	defer view.Release()
	source := &IdentitySource{client: &Client{budget: budget}}
	result := app.Reconcile(context.Background(), identity, nil, nil, view, nil, source.ReconciliationAdmission())
	defer result.Release()
	if len(result.Records()) != 500 || result.Counts.ExaminedGraphQLThreadObservations != 501 ||
		result.Counts.RetainedGraphQLThreadObservations != 500 {
		t.Fatalf("C09 thread limit sentinel did not preserve exact raw/retained counts: records=%d counts=%#v",
			len(result.Records()), result.Counts)
	}
}

func TestC09CommentLimitSentinelRetainsTranslatedEvidenceThroughReconciliation(t *testing.T) {
	identity := testPublicPRIdentity(t)
	budget := testBudget(t)
	started := fixedCommentClock()
	collection, err := newReviewThreadsCollection(identity, started, budget.RetainedPayloads())
	if err != nil {
		t.Fatal(err)
	}
	defer collection.Release()
	collection.state.coverage = ThreadCollectionPartial
	collection.state.outerCoverage = ThreadEnumerationComplete
	collection.state.captureFinishedAt = started.Add(time.Second)
	collection.state.pinnedHead = identity.HeadSHA()
	collection.state.pinnedObservedAt = identity.ObservedAt()
	collection.state.threads = []ReviewThreadObservation{{identityGroup: 0,
		nodeID: ThreadField[string]{state: ThreadFieldValid, value: "thread:sentinel"},
	}}
	collection.state.threadGroups = []threadConnectionState{{coverage: ThreadEnumerationPartial}}
	collection.state.nestedCoverage = []ThreadEnumerationCoverage{ThreadEnumerationPartial}
	collection.state.comments = make([]ReviewThreadCommentObservation, 2_000)
	collection.state.comments[0] = ReviewThreadCommentObservation{threadIndex: 0,
		nodeID:        ThreadField[string]{state: ThreadFieldValid, value: "comment:root"},
		databaseID:    ThreadField[string]{state: ThreadFieldValid, value: "10"},
		replyToNodeID: ThreadField[string]{state: ThreadFieldNull},
	}
	for index := 1; index < len(collection.state.comments); index++ {
		collection.state.comments[index] = ReviewThreadCommentObservation{threadIndex: 0,
			nodeID:        ThreadField[string]{state: ThreadFieldValid, value: "comment:" + strconv.Itoa(index)},
			databaseID:    ThreadField[string]{state: ThreadFieldValid, value: strconv.Itoa(index + 10)},
			replyToNodeID: ThreadField[string]{state: ThreadFieldMissing},
		}
	}
	collection.state.prObservations = []ThreadPRObservation{{page: 1,
		nodeID:  ThreadField[string]{state: ThreadFieldValid, value: "PR_node"},
		headSHA: ThreadField[domain.SHA]{state: ThreadFieldValid, value: identity.HeadSHA()},
	}}
	collection.state.counts = ThreadAcquisitionCounts{RawThreadElements: 1, RawCommentElements: 2_001,
		RetainedThreads: 1, RetainedComments: 2_000, KnownRoots: 1, UnknownRelationships: 1_999,
		IncompleteNestedConnections: 1}
	view := newGitHubReviewThreadsView(identity, collection)
	defer view.Release()
	source := &IdentitySource{client: &Client{budget: budget}}
	result := app.Reconcile(context.Background(), identity, nil, nil, view, nil, source.ReconciliationAdmission())
	defer result.Release()
	if len(result.Records()) != 1 || result.Counts.ExaminedGraphQLCommentObservations != 2_001 ||
		result.Counts.RetainedGraphQLCommentObservations != 2_000 || result.HasIssue(app.IssueInputLimitExceeded) ||
		!result.HasIssue(app.IssueCombinedAdmissionDeferred) {
		t.Fatalf("C09 comment limit sentinel was lost or misclassified: records=%d counts=%#v issues=%#v",
			len(result.Records()), result.Counts, result.Issues())
	}
}

func TestReconciliationAdmissionSharesInvocationBudgetAndDetachesResults(t *testing.T) {
	identity := reviewAuthorPRIdentity(t)
	invocation := testBudget(t)
	payloadBudget := invocation.RetainedPayloads()
	started := fixedCommentClock()
	commentsCollection, err := newReviewCommentsCollection(identity, started, payloadBudget)
	if err != nil {
		t.Fatal(err)
	}
	threadsCollection, err := newReviewThreadsCollection(identity, started, payloadBudget)
	if err != nil {
		commentsCollection.Release()
		t.Fatal(err)
	}
	commentsCollection.state.coverage = ReviewCommentsComplete
	commentsCollection.state.captureFinishedAt = started.Add(time.Second)
	commentsCollection.state.publicPRHead = identity.HeadSHA()
	commentsCollection.state.publicPRObservedAt = identity.ObservedAt()
	longPath := strings.Repeat("d", 8<<10) + ".go"
	path := mustRepoPath(t, longPath)
	originalSHA, err := domain.ParseSHA("1111111111111111111111111111111111111111")
	if err != nil {
		t.Fatal(err)
	}
	rootAuthor, _ := ports.NewAuthorLogin("root-author")
	line, _ := domain.NewSingleLineRange(12)
	commentsCollection.state.observations = []ReviewCommentObservation{{
		restID:    CommentField[string]{state: CommentFieldValid, value: "10"},
		nodeID:    CommentField[string]{state: CommentFieldValid, value: "opaque:root"},
		relation:  ReviewCommentRoot,
		author:    CommentField[ports.AuthorLogin]{state: CommentFieldValid, value: rootAuthor},
		createdAt: CommentField[time.Time]{state: CommentFieldValid, value: started},
		anchor: ReviewCommentAnchor{
			originalCommit:    CommentField[domain.SHA]{state: CommentFieldValid, value: originalSHA},
			path:              CommentField[domain.RepoPath]{state: CommentFieldValid, value: path},
			side:              CommentField[domain.Side]{state: CommentFieldValid, value: domain.SideRight},
			startSide:         CommentField[domain.Side]{state: CommentFieldMissing},
			subject:           CommentField[domain.SubjectType]{state: CommentFieldValid, value: domain.SubjectLine},
			originalLine:      CommentField[int64]{state: CommentFieldValid, value: 12},
			originalStartLine: CommentField[int64]{state: CommentFieldNull},
			normalizedRange:   CommentField[domain.LineRange]{state: CommentFieldValid, value: line},
		},
	}}
	commentsCollection.state.counts = ReviewCommentCounts{
		RawCommentElements: 1_400, RetainedRecords: 1, ExactDuplicateObservations: 1_399, KnownRoots: 1,
	}

	threadsCollection.state.coverage = ThreadCollectionComplete
	threadsCollection.state.outerCoverage = ThreadEnumerationComplete
	threadsCollection.state.captureFinishedAt = started.Add(time.Second)
	threadsCollection.state.pinnedHead = identity.HeadSHA()
	threadsCollection.state.pinnedObservedAt = identity.ObservedAt()
	threadsCollection.state.threads = []ReviewThreadObservation{{identityGroup: 0,
		nodeID:            ThreadField[string]{state: ThreadFieldValid, value: "thread:1"},
		resolved:          ThreadField[bool]{state: ThreadFieldValid, value: false},
		outdated:          ThreadField[bool]{state: ThreadFieldValid, value: true},
		path:              ThreadField[domain.RepoPath]{state: ThreadFieldValid, value: path},
		subjectType:       ThreadField[string]{state: ThreadFieldValid, value: "LINE"},
		diffSide:          ThreadField[string]{state: ThreadFieldValid, value: "RIGHT"},
		startDiffSide:     ThreadField[string]{state: ThreadFieldValid, value: "RIGHT"},
		originalLine:      ThreadField[int64]{state: ThreadFieldValid, value: 12},
		originalStartLine: ThreadField[int64]{state: ThreadFieldNull},
	}}
	threadsCollection.state.threadGroups = []threadConnectionState{{coverage: ThreadEnumerationComplete}}
	threadsCollection.state.nestedCoverage = []ThreadEnumerationCoverage{ThreadEnumerationComplete}
	threadsCollection.state.comments = []ReviewThreadCommentObservation{{threadIndex: 0,
		nodeID:        ThreadField[string]{state: ThreadFieldValid, value: "opaque:root"},
		databaseID:    ThreadField[string]{state: ThreadFieldValid, value: "10"},
		authorLogin:   ThreadField[ports.AuthorLogin]{state: ThreadFieldValid, value: rootAuthor},
		createdAt:     ThreadField[time.Time]{state: ThreadFieldValid, value: started},
		replyToNodeID: ThreadField[string]{state: ThreadFieldNull},
	}}
	threadsCollection.state.prObservations = []ThreadPRObservation{{page: 1,
		nodeID:  ThreadField[string]{state: ThreadFieldValid, value: "PR_node"},
		headSHA: ThreadField[domain.SHA]{state: ThreadFieldValid, value: identity.HeadSHA()},
	}}
	threadsCollection.state.counts = ThreadAcquisitionCounts{
		RawThreadElements: 1, RawCommentElements: 1_400, RetainedThreads: 1, RetainedComments: 1,
		ExactDuplicateComments: 1_399, KnownRoots: 1, CompleteNestedConnections: 1,
	}
	restView := newGitHubReviewCommentsView(identity, commentsCollection)
	threadView := newGitHubReviewThreadsView(identity, threadsCollection)
	source := &IdentitySource{client: &Client{budget: invocation}}
	usedBeforeBlocker := payloadBudget.Used()
	competitor, err := payloadBudget.Reserve(retainedPayloadLimit - usedBeforeBlocker)
	if err != nil {
		restView.Release()
		threadView.Release()
		t.Fatal(err)
	}
	usedWithCompetitor := payloadBudget.Used()
	blocked := app.Reconcile(context.Background(), identity, restView, nil, threadView, nil, source.ReconciliationAdmission())
	if len(blocked.Records()) != 0 || !blocked.HasIssue(app.IssueResourceAdmission) ||
		blocked.Counts.RawCommentObservations != 2_800 || payloadBudget.Used() != usedWithCompetitor {
		blocked.Release()
		competitor.Release()
		restView.Release()
		threadView.Release()
		t.Fatalf("competing invocation lease was bypassed or disturbed: records=%d counts=%#v used=%d",
			len(blocked.Records()), blocked.Counts, payloadBudget.Used())
	}
	blocked.Release()
	competitor.Release()

	result := app.Reconcile(context.Background(), identity, restView, nil, threadView, nil, source.ReconciliationAdmission())
	if len(result.Records()) != 1 || result.Counts.RawCommentObservations != 2_800 ||
		!result.HasIssue(app.IssueCombinedAdmissionDeferred) || !result.Records()[0].Anchor.StructuralEligible {
		result.Release()
		restView.Release()
		threadView.Release()
		t.Fatalf("combined raw observations lost evidence or shared admission: records=%d counts=%#v issues=%#v",
			len(result.Records()), result.Counts, result.Issues())
	}
	restView.Release()
	threadView.Release()
	if got := result.Records()[0].Anchor.Path.Value.String(); got != longPath {
		result.Release()
		t.Fatalf("result path borrowed released source data: %q", got)
	}
	if got := result.Records()[0].Anchor.OriginalCommit.Value.String(); got != originalSHA.String() {
		result.Release()
		t.Fatalf("result SHA did not survive source release: %q", got)
	}
	if payloadBudget.Used() <= 0 {
		result.Release()
		t.Fatal("result lease was released before its detached records")
	}
	result.Release()
	if got := payloadBudget.Used(); got != 0 {
		t.Fatalf("source and result releases left shared invocation bytes retained: %d", got)
	}
}

func TestNeutralWrappersPreserveMissingFirstCrossSourceChronologyConflict(t *testing.T) {
	identity := reviewAuthorPRIdentity(t)
	budget := testBudget(t)
	started := fixedCommentClock()
	restCollection, err := newReviewCommentsCollection(identity, started, budget.RetainedPayloads())
	if err != nil {
		t.Fatal(err)
	}
	defer restCollection.Release()
	restCollection.state.coverage = ReviewCommentsComplete
	restCollection.state.captureFinishedAt = started.Add(time.Second)
	restCollection.state.publicPRHead = identity.HeadSHA()
	restCollection.state.publicPRObservedAt = identity.ObservedAt()
	reviewAuthor, _ := ports.NewAuthorLogin("review-author")
	rootAuthor, _ := ports.NewAuthorLogin("root-author")
	otherTime := started.Add(2 * time.Second)
	conflictingTime := started.Add(3 * time.Second)
	restCollection.state.observations = []ReviewCommentObservation{
		{restID: CommentField[string]{state: CommentFieldValid, value: "10"},
			nodeID:   CommentField[string]{state: CommentFieldValid, value: "opaque:root"},
			relation: ReviewCommentRoot, author: CommentField[ports.AuthorLogin]{state: CommentFieldValid, value: rootAuthor},
			createdAt: CommentField[time.Time]{state: CommentFieldValid, value: started}},
		{restID: CommentField[string]{state: CommentFieldValid, value: "11"},
			nodeID:       CommentField[string]{state: CommentFieldValid, value: "opaque:reply"},
			parentRESTID: CommentField[string]{state: CommentFieldValid, value: "10"}, relation: ReviewCommentReply,
			author:    CommentField[ports.AuthorLogin]{state: CommentFieldValid, value: reviewAuthor},
			createdAt: CommentField[time.Time]{state: CommentFieldValid, value: otherTime}},
	}
	restCollection.state.counts = ReviewCommentCounts{RawCommentElements: 2, RetainedRecords: 2, KnownRoots: 1, KnownReplies: 1}

	threadCollection, err := newReviewThreadsCollection(identity, started, budget.RetainedPayloads())
	if err != nil {
		t.Fatal(err)
	}
	defer threadCollection.Release()
	threadCollection.state.coverage = ThreadCollectionComplete
	threadCollection.state.outerCoverage = ThreadEnumerationComplete
	threadCollection.state.captureFinishedAt = started.Add(time.Second)
	threadCollection.state.pinnedHead = identity.HeadSHA()
	threadCollection.state.pinnedObservedAt = identity.ObservedAt()
	threadCollection.state.threads = []ReviewThreadObservation{{identityGroup: 0,
		nodeID: ThreadField[string]{state: ThreadFieldValid, value: "thread:1"}}}
	threadCollection.state.threadGroups = []threadConnectionState{{coverage: ThreadEnumerationComplete}}
	threadCollection.state.nestedCoverage = []ThreadEnumerationCoverage{ThreadEnumerationComplete}
	threadCollection.state.comments = []ReviewThreadCommentObservation{
		{threadIndex: 0, nodeID: ThreadField[string]{state: ThreadFieldValid, value: "opaque:root"},
			databaseID:    ThreadField[string]{state: ThreadFieldValid, value: "10"},
			authorLogin:   ThreadField[ports.AuthorLogin]{state: ThreadFieldValid, value: rootAuthor},
			createdAt:     ThreadField[time.Time]{state: ThreadFieldValid, value: started},
			replyToNodeID: ThreadField[string]{state: ThreadFieldNull}},
		{threadIndex: 0, nodeID: ThreadField[string]{state: ThreadFieldValid, value: "opaque:reply"},
			databaseID:    ThreadField[string]{state: ThreadFieldValid, value: "11"},
			authorLogin:   ThreadField[ports.AuthorLogin]{state: ThreadFieldValid, value: reviewAuthor},
			createdAt:     ThreadField[time.Time]{state: ThreadFieldMissing},
			replyToNodeID: ThreadField[string]{state: ThreadFieldValid, value: "opaque:root"}},
		{threadIndex: 0, nodeID: ThreadField[string]{state: ThreadFieldValid, value: "opaque:reply"},
			databaseID:    ThreadField[string]{state: ThreadFieldValid, value: "11"},
			authorLogin:   ThreadField[ports.AuthorLogin]{state: ThreadFieldValid, value: reviewAuthor},
			createdAt:     ThreadField[time.Time]{state: ThreadFieldValid, value: conflictingTime},
			replyToNodeID: ThreadField[string]{state: ThreadFieldValid, value: "opaque:root"}},
	}
	threadCollection.state.prObservations = []ThreadPRObservation{{page: 1,
		nodeID:  ThreadField[string]{state: ThreadFieldValid, value: "PR_node"},
		headSHA: ThreadField[domain.SHA]{state: ThreadFieldValid, value: identity.HeadSHA()}}}
	threadCollection.state.counts = ThreadAcquisitionCounts{RawThreadElements: 1, RawCommentElements: 3,
		RetainedThreads: 1, RetainedComments: 3, KnownRoots: 1, KnownReplies: 2, CompleteNestedConnections: 1}

	restView := newGitHubReviewCommentsView(identity, restCollection)
	threadView := newGitHubReviewThreadsView(identity, threadCollection)
	defer restView.Release()
	defer threadView.Release()
	source := &IdentitySource{client: &Client{budget: budget}}
	result := app.Reconcile(context.Background(), identity, restView, nil, threadView, nil, source.ReconciliationAdmission())
	defer result.Release()
	if len(result.Records()) != 1 || result.Records()[0].Platform.AuthorReplyObserved.Known() ||
		!result.HasIssue(app.IssueObservationConflict) {
		t.Fatalf("neutral wrapper views hid a cross-source chronology conflict: records=%#v issues=%#v",
			result.Records(), result.Issues())
	}
}

func TestNeutralWrappersPropagateNumericIdentityConflictAcrossMissingVersion(t *testing.T) {
	identity := reviewAuthorPRIdentity(t)
	budget := testBudget(t)
	started := fixedCommentClock()
	restCollection, err := newReviewCommentsCollection(identity, started, budget.RetainedPayloads())
	if err != nil {
		t.Fatal(err)
	}
	defer restCollection.Release()
	restCollection.state.coverage = ReviewCommentsComplete
	restCollection.state.captureFinishedAt = started.Add(time.Second)
	restCollection.state.publicPRHead = identity.HeadSHA()
	restCollection.state.publicPRObservedAt = identity.ObservedAt()
	reviewAuthor, _ := ports.NewAuthorLogin("review-author")
	rootAuthor, _ := ports.NewAuthorLogin("root-author")
	otherAuthor, _ := ports.NewAuthorLogin("other-author")
	replyTime := started.Add(2 * time.Second)
	restCollection.state.observations = []ReviewCommentObservation{
		{restID: CommentField[string]{state: CommentFieldValid, value: "10"},
			nodeID: CommentField[string]{state: CommentFieldValid, value: "opaque:root"}, relation: ReviewCommentRoot,
			author:    CommentField[ports.AuthorLogin]{state: CommentFieldValid, value: rootAuthor},
			createdAt: CommentField[time.Time]{state: CommentFieldValid, value: started}},
		{restID: CommentField[string]{state: CommentFieldValid, value: "11"},
			nodeID:       CommentField[string]{state: CommentFieldValid, value: "opaque:comment-c"},
			parentRESTID: CommentField[string]{state: CommentFieldValid, value: "10"}, relation: ReviewCommentReply,
			author:    CommentField[ports.AuthorLogin]{state: CommentFieldValid, value: otherAuthor},
			createdAt: CommentField[time.Time]{state: CommentFieldValid, value: replyTime}},
		{restID: CommentField[string]{state: CommentFieldMissing},
			nodeID:       CommentField[string]{state: CommentFieldValid, value: "opaque:reply-b"},
			parentRESTID: CommentField[string]{state: CommentFieldValid, value: "10"}, relation: ReviewCommentReply,
			author:    CommentField[ports.AuthorLogin]{state: CommentFieldValid, value: reviewAuthor},
			createdAt: CommentField[time.Time]{state: CommentFieldValid, value: replyTime}},
	}
	restCollection.state.counts = ReviewCommentCounts{RawCommentElements: 3, RetainedRecords: 3, KnownRoots: 1, KnownReplies: 2}

	threadCollection, err := newReviewThreadsCollection(identity, started, budget.RetainedPayloads())
	if err != nil {
		t.Fatal(err)
	}
	defer threadCollection.Release()
	threadCollection.state.coverage = ThreadCollectionComplete
	threadCollection.state.outerCoverage = ThreadEnumerationComplete
	threadCollection.state.captureFinishedAt = started.Add(time.Second)
	threadCollection.state.pinnedHead = identity.HeadSHA()
	threadCollection.state.pinnedObservedAt = identity.ObservedAt()
	threadCollection.state.threads = []ReviewThreadObservation{{identityGroup: 0,
		nodeID: ThreadField[string]{state: ThreadFieldValid, value: "thread:1"}}}
	threadCollection.state.threadGroups = []threadConnectionState{{coverage: ThreadEnumerationComplete}}
	threadCollection.state.nestedCoverage = []ThreadEnumerationCoverage{ThreadEnumerationComplete}
	threadCollection.state.comments = []ReviewThreadCommentObservation{
		{threadIndex: 0, nodeID: ThreadField[string]{state: ThreadFieldValid, value: "opaque:root"},
			databaseID:    ThreadField[string]{state: ThreadFieldValid, value: "10"},
			authorLogin:   ThreadField[ports.AuthorLogin]{state: ThreadFieldValid, value: rootAuthor},
			createdAt:     ThreadField[time.Time]{state: ThreadFieldValid, value: started},
			replyToNodeID: ThreadField[string]{state: ThreadFieldNull}},
		{threadIndex: 0, nodeID: ThreadField[string]{state: ThreadFieldValid, value: "opaque:reply-b"},
			databaseID:    ThreadField[string]{state: ThreadFieldValid, value: "11"},
			authorLogin:   ThreadField[ports.AuthorLogin]{state: ThreadFieldValid, value: reviewAuthor},
			createdAt:     ThreadField[time.Time]{state: ThreadFieldValid, value: replyTime},
			replyToNodeID: ThreadField[string]{state: ThreadFieldValid, value: "opaque:root"}},
		{threadIndex: 0, nodeID: ThreadField[string]{state: ThreadFieldValid, value: "opaque:reply-b"},
			databaseID:    ThreadField[string]{state: ThreadFieldMissing},
			authorLogin:   ThreadField[ports.AuthorLogin]{state: ThreadFieldValid, value: reviewAuthor},
			createdAt:     ThreadField[time.Time]{state: ThreadFieldValid, value: replyTime},
			replyToNodeID: ThreadField[string]{state: ThreadFieldValid, value: "opaque:root"}},
	}
	threadCollection.state.prObservations = []ThreadPRObservation{{page: 1,
		nodeID:  ThreadField[string]{state: ThreadFieldValid, value: "PR_node"},
		headSHA: ThreadField[domain.SHA]{state: ThreadFieldValid, value: identity.HeadSHA()}}}
	threadCollection.state.counts = ThreadAcquisitionCounts{RawThreadElements: 1, RawCommentElements: 3,
		RetainedThreads: 1, RetainedComments: 3, KnownRoots: 1, KnownReplies: 2, CompleteNestedConnections: 1}

	restView := newGitHubReviewCommentsView(identity, restCollection)
	threadView := newGitHubReviewThreadsView(identity, threadCollection)
	defer restView.Release()
	defer threadView.Release()
	source := &IdentitySource{client: &Client{budget: budget}}
	result := app.Reconcile(context.Background(), identity, restView, nil, threadView, nil, source.ReconciliationAdmission())
	defer result.Release()
	if len(result.Records()) != 1 || result.Counts.IdentityConflicts != 1 || !result.HasIssue(app.IssueIdentityConflict) ||
		result.Records()[0].Platform.AuthorReplyObserved.Known() {
		t.Fatalf("neutral wrappers allowed an overlapping numeric identity to retain a positive reply proof: counts=%#v records=%#v issues=%#v",
			result.Counts, result.Records(), result.Issues())
	}
}

func reviewAuthorPRIdentity(t *testing.T) ports.PRIdentity {
	t.Helper()
	target := testPublicPRIdentity(t).Target()
	repository, err := ports.NewPublicRepositoryIdentity(target)
	if err != nil {
		t.Fatal(err)
	}
	head, err := domain.ParseSHA(testHeadSHA)
	if err != nil {
		t.Fatal(err)
	}
	author, err := ports.NewAuthorLogin("review-author")
	if err != nil {
		t.Fatal(err)
	}
	observation, err := ports.NewPRObservation(target, ports.PRStateOpen, author, head, fixedCommentClock())
	if err != nil {
		t.Fatal(err)
	}
	identity, err := ports.NewPRIdentity(repository, observation)
	if err != nil {
		t.Fatal(err)
	}
	return identity
}

func mustRepoPath(t *testing.T, value string) domain.RepoPath {
	t.Helper()
	path, err := domain.NewRepoPath(value)
	if err != nil {
		t.Fatal(err)
	}
	return path
}
