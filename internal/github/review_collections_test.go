package github

import (
	"context"
	"testing"
	"time"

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

func mustRepoPath(t *testing.T, value string) domain.RepoPath {
	t.Helper()
	path, err := domain.NewRepoPath(value)
	if err != nil {
		t.Fatal(err)
	}
	return path
}
