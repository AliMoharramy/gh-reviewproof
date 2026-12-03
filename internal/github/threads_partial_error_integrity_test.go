package github

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func TestCollectReviewThreadsPartialDecodeAppliesLocalizedGraphQLErrors(t *testing.T) {
	comments := testCommentsConnection([]string{
		testThreadComment("partial-root", "1", "null"),
	}, false, "null")
	comments = strings.Replace(comments, `"pageInfo":{"hasNextPage":false,"endCursor":null}`, `"pageInfo":[]`, 1)
	threadNodeJSON := testThreadNode("partial-thread", comments)
	body := testOuterThreadPage([]string{threadNodeJSON}, false, "null", "PR_node", testHeadSHA,
		`,"errors":[{"message":"private field detail","path":["repository","pullRequest","reviewThreads","nodes",0,"isResolved"]}]`)
	queue := &threadPageQueue{bodies: [][]byte{body}}
	source, budget := queuedThreadSource(t, queue)
	threadAdmission := budget.ReviewThreadAdmission()
	commentAdmission := budget.ReviewCommentAdmission()
	collection, err := source.CollectReviewThreadsWithAdmissions(context.Background(), testPublicPRIdentity(t),
		threadAdmission, commentAdmission)
	if collection == nil || err == nil {
		t.Fatalf("collection=%v error=%v", collection, err)
	}
	defer collection.Release()

	if collection.Coverage() != ThreadCollectionPartial || collection.OuterCoverage() != ThreadEnumerationPartial {
		t.Fatalf("coverage=%q outer=%q issues=%v", collection.Coverage(), collection.OuterCoverage(), collection.Issues())
	}
	if collection.ThreadCount() != 1 || collection.CommentCount() != 1 || collection.PRObservationCount() != 1 {
		t.Fatalf("safely localized partial page lost independent evidence: threads=%d comments=%d PR=%d",
			collection.ThreadCount(), collection.CommentCount(), collection.PRObservationCount())
	}
	thread, threadOK := collection.ThreadAt(0)
	comment, commentOK := collection.CommentAt(0)
	if !threadOK || thread.IsResolved().State() != ThreadFieldError ||
		thread.IsOutdated().State() != ThreadFieldValid || !commentOK ||
		comment.AuthorLogin().State() != ThreadFieldValid {
		t.Fatalf("affected field stayed known or independent fields were lost: thread=%q/%q commentAuthor=%q",
			thread.IsResolved().State(), thread.IsOutdated().State(), comment.AuthorLogin().State())
	}
	counts := collection.Counts()
	if counts.RawThreadElements != 1 || counts.AdmittedThreadElements != 1 ||
		counts.NormalizedThreadElements != 1 || counts.UsableThreadElements != 1 ||
		counts.ThreadOverflowWitnesses != 0 || counts.ThreadAdmissionRefusals != 0 ||
		counts.RawCommentElements != 1 || counts.AdmittedCommentElements != 1 || counts.NormalizedCommentElements != 1 ||
		counts.RetainedThreads != 1 || counts.RetainedComments != 1 ||
		threadAdmission.Admitted() != 1 || commentAdmission.Admitted() != 1 {
		t.Fatalf("partial decode lost truthful counters or refunded admission: counts=%+v thread=%d comment=%d",
			counts, threadAdmission.Admitted(), commentAdmission.Admitted())
	}
	if !collectionHasThreadIssue(collection, ThreadIssuePartialGraphQLErrors) ||
		collectionHasThreadIssue(collection, ThreadIssueUnlocalizableGraphQLError) {
		t.Fatalf("localized GraphQL error diagnostics are incorrect: %v", collection.Issues())
	}
	var collectionError *ReviewThreadsCollectionError
	if !errors.As(err, &collectionError) || collectionError.FailureClass() != ErrorInvalidResponse {
		t.Fatalf("partial decode did not return a typed invalid-response error: %v", err)
	}
	if strings.Contains(err.Error(), "private field detail") || queue.requestCount() != 1 || budget.RequestCount() != 1 {
		t.Fatalf("raw message leaked or request continued: error=%v transport=%d budget=%d",
			err, queue.requestCount(), budget.RequestCount())
	}
	collection.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("partial decode cleanup left %d retained payload bytes", used)
	}
	budget.Release()
}

func TestCollectReviewThreadsPartialDecodeLocalizesThreadAndCommentFields(t *testing.T) {
	cases := []struct {
		name         string
		errorPath    string
		comments     []string
		commentIndex int
		threadState  func(ReviewThreadObservation) ThreadFieldState
		commentState func(ReviewThreadCommentObservation) ThreadFieldState
	}{
		{
			name:      "outdated field",
			errorPath: ` ["repository","pullRequest","reviewThreads","nodes",0,"isOutdated"]`,
			comments:  []string{testThreadComment("field-root", "1", "null")},
			threadState: func(thread ReviewThreadObservation) ThreadFieldState {
				return thread.IsOutdated().State()
			},
		},
		{
			name:      "original line field",
			errorPath: ` ["repository","pullRequest","reviewThreads","nodes",0,"originalLine"]`,
			comments:  []string{testThreadComment("line-root", "1", "null")},
			threadState: func(thread ReviewThreadObservation) ThreadFieldState {
				return thread.OriginalLine().State()
			},
		},
		{
			name:      "thread path field",
			errorPath: ` ["repository","pullRequest","reviewThreads","nodes",0,"path"]`,
			comments:  []string{testThreadComment("path-root", "1", "null")},
			threadState: func(thread ReviewThreadObservation) ThreadFieldState {
				return thread.Path().State()
			},
		},
		{
			name:         "comment author field",
			errorPath:    ` ["repository","pullRequest","reviewThreads","nodes",0,"comments","nodes",0,"author","login"]`,
			comments:     []string{testThreadComment("author-root", "1", "null")},
			commentIndex: 0,
			commentState: func(comment ReviewThreadCommentObservation) ThreadFieldState {
				return comment.AuthorLogin().State()
			},
		},
		{
			name:      "comment reply relationship",
			errorPath: ` ["repository","pullRequest","reviewThreads","nodes",0,"comments","nodes",1,"replyTo","id"]`,
			comments: []string{
				testThreadComment("reply-root", "1", "null"),
				testThreadComment("reply-child", "2", `{"id":"reply-root"}`),
			},
			commentIndex: 1,
			commentState: func(comment ReviewThreadCommentObservation) ThreadFieldState {
				return comment.ReplyToNodeID().State()
			},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			body := partialDecodeErrorPage("localized-"+strings.ReplaceAll(test.name, " ", "-"), test.comments,
				test.errorPath)
			queue := &threadPageQueue{bodies: [][]byte{body}}
			source, budget := queuedThreadSource(t, queue)
			threadAdmission, commentAdmission := budget.ReviewThreadAdmission(), budget.ReviewCommentAdmission()
			collection, err := source.CollectReviewThreadsWithAdmissions(context.Background(), testPublicPRIdentity(t),
				threadAdmission, commentAdmission)
			if collection == nil || err == nil {
				t.Fatalf("collection=%v error=%v", collection, err)
			}
			defer collection.Release()
			thread, ok := collection.ThreadAt(0)
			threadState := ThreadFieldMissing
			if ok && test.threadState != nil {
				threadState = test.threadState(thread)
			}
			if !ok || test.threadState != nil && threadState != ThreadFieldError {
				t.Fatalf("thread field was not localized: ok=%t state=%v", ok, threadState)
			}
			if test.commentState != nil {
				comment, commentOK := collection.CommentAt(test.commentIndex)
				if !commentOK || test.commentState(comment) != ThreadFieldError {
					t.Fatalf("comment field was not localized: ok=%t state=%v", commentOK, test.commentState(comment))
				}
			}
			counts := collection.Counts()
			if collection.Coverage() != ThreadCollectionPartial || collection.ThreadCount() != 1 ||
				counts.RawThreadElements != 1 || counts.AdmittedThreadElements != 1 ||
				counts.NormalizedThreadElements != 1 || counts.RetainedThreads != 1 ||
				counts.RawCommentElements != int64(len(test.comments)) ||
				counts.AdmittedCommentElements != int64(len(test.comments)) ||
				counts.NormalizedCommentElements != int64(len(test.comments)) ||
				counts.RetainedComments != int64(len(test.comments)) ||
				threadAdmission.Admitted() != 1 || commentAdmission.Admitted() != uint64(len(test.comments)) {
				t.Fatalf("partial localized accounting is inconsistent: counts=%+v thread=%d comment=%d",
					counts, threadAdmission.Admitted(), commentAdmission.Admitted())
			}
			assertLocalizedPartialDecodeError(t, collection, err, queue, budget)
			collection.Release()
			if used := budget.RetainedPayloads().Used(); used != 0 {
				t.Fatalf("localized partial decode left %d retained bytes", used)
			}
			budget.Release()
		})
	}
}

func TestCollectReviewThreadsPartialDecodeInvalidatesPRIdentityError(t *testing.T) {
	comments := []string{testThreadComment("identity-root", "1", "null")}
	body := partialDecodeErrorPage("identity-error", comments,
		`["repository","pullRequest","id"]`)
	queue := &threadPageQueue{bodies: [][]byte{body}}
	source, budget := queuedThreadSource(t, queue)
	threadAdmission, commentAdmission := budget.ReviewThreadAdmission(), budget.ReviewCommentAdmission()
	collection, err := source.CollectReviewThreadsWithAdmissions(context.Background(), testPublicPRIdentity(t),
		threadAdmission, commentAdmission)
	if collection == nil || err == nil {
		t.Fatalf("collection=%v error=%v", collection, err)
	}
	defer collection.Release()
	prObservation, prOK := collection.PRObservationAt(0)
	counts := collection.Counts()
	if !prOK || prObservation.NodeID().State() != ThreadFieldError ||
		collection.ThreadCount() != 0 || collection.CommentCount() != 0 ||
		counts.RawThreadElements != 1 || counts.AdmittedThreadElements != 1 ||
		counts.NormalizedThreadElements != 1 || counts.RawCommentElements != 1 ||
		counts.AdmittedCommentElements != 1 || threadAdmission.Admitted() != 1 || commentAdmission.Admitted() != 1 {
		t.Fatalf("PR identity error left known or retained evidence: PR=%q threads=%d comments=%d counts=%+v",
			prObservation.NodeID().State(), collection.ThreadCount(), collection.CommentCount(), counts)
	}
	if collection.Coverage() != ThreadCollectionPartial || queue.requestCount() != 1 || budget.RequestCount() != 1 ||
		strings.Contains(err.Error(), "private field detail") {
		t.Fatalf("PR identity error was not partial, bounded and sanitized: coverage=%q requests=%d/%d err=%v",
			collection.Coverage(), queue.requestCount(), budget.RequestCount(), err)
	}
	var collectionError *ReviewThreadsCollectionError
	if !errors.As(err, &collectionError) || collectionError.FailureClass() != ErrorInvalidResponse ||
		!collectionHasThreadIssue(collection, ThreadIssuePartialGraphQLErrors) {
		t.Fatalf("PR identity error diagnostics are not typed: issues=%v err=%v", collection.Issues(), err)
	}
	collection.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("PR identity error cleanup left %d retained bytes", used)
	}
	budget.Release()
}

func TestCollectReviewThreadsPartialDecodeDiscardsUnlocalizablePageButKeepsEarlierPage(t *testing.T) {
	first := testOuterThreadPage([]string{testThreadNode("valid-earlier-thread",
		testCommentsConnection(nil, false, "null"))}, true, `"outer-next"`, "PR_node", testHeadSHA, "")
	second := partialDecodeErrorPage("unlocalizable-thread", []string{
		testThreadComment("discarded-root", "2", "null"),
	}, `["repository","pullRequest","reviewThreads","nodes",9,"isResolved"]`)
	queue := &threadPageQueue{bodies: [][]byte{first, second}}
	source, budget := queuedThreadSource(t, queue)
	threadAdmission, commentAdmission := budget.ReviewThreadAdmission(), budget.ReviewCommentAdmission()
	collection, err := source.CollectReviewThreadsWithAdmissions(context.Background(), testPublicPRIdentity(t),
		threadAdmission, commentAdmission)
	if collection == nil || err == nil {
		t.Fatalf("collection=%v error=%v", collection, err)
	}
	defer collection.Release()
	thread, ok := collection.ThreadAt(0)
	threadID, idValid := thread.NodeID().Value()
	counts := collection.Counts()
	if !ok || !idValid || threadID != "valid-earlier-thread" || collection.ThreadCount() != 1 ||
		collection.CommentCount() != 0 || collection.PRObservationCount() != 1 ||
		counts.RawThreadElements != 2 || counts.AdmittedThreadElements != 2 ||
		counts.NormalizedThreadElements != 2 || counts.RetainedThreads != 1 ||
		counts.RawCommentElements != 1 || counts.AdmittedCommentElements != 1 || counts.RetainedComments != 0 ||
		threadAdmission.Admitted() != 2 || commentAdmission.Admitted() != 1 {
		t.Fatalf("unlocalizable page contaminated prior evidence or lost counters: counts=%+v threads=%d comments=%d PR=%d",
			counts, collection.ThreadCount(), collection.CommentCount(), collection.PRObservationCount())
	}
	if collection.Coverage() != ThreadCollectionPartial ||
		!collectionHasThreadIssue(collection, ThreadIssueUnlocalizableGraphQLError) ||
		queue.requestCount() != 2 || budget.RequestCount() != 2 || strings.Contains(err.Error(), "private field detail") {
		t.Fatalf("unlocalizable page did not fail closed: coverage=%q issues=%v requests=%d/%d err=%v",
			collection.Coverage(), collection.Issues(), queue.requestCount(), budget.RequestCount(), err)
	}
	var collectionError *ReviewThreadsCollectionError
	if !errors.As(err, &collectionError) || collectionError.FailureClass() != ErrorInvalidResponse {
		t.Fatalf("unlocalizable page did not return a typed invalid-response error: %v", err)
	}
	collection.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("unlocalizable page cleanup left %d retained bytes", used)
	}
	budget.Release()
}

func TestCollectReviewThreadsPartialDecodeLocalizedLaterPageKeepsEarlierEvidence(t *testing.T) {
	first := testOuterThreadPage([]string{testThreadNode("prior-valid-thread",
		testCommentsConnection([]string{testThreadComment("prior-root", "1", "null")}, false, "null"))},
		true, `"outer-next"`, "PR_node", testHeadSHA, "")
	second := partialDecodeErrorPage("later-affected-thread", []string{
		testThreadComment("later-root", "2", "null"),
	}, ` ["repository","pullRequest","reviewThreads","nodes",0,"isOutdated"]`)
	queue := &threadPageQueue{bodies: [][]byte{first, second}}
	source, budget := queuedThreadSource(t, queue)
	threadAdmission, commentAdmission := budget.ReviewThreadAdmission(), budget.ReviewCommentAdmission()
	collection, err := source.CollectReviewThreadsWithAdmissions(context.Background(), testPublicPRIdentity(t),
		threadAdmission, commentAdmission)
	if collection == nil || err == nil {
		t.Fatalf("collection=%v error=%v", collection, err)
	}
	defer collection.Release()
	prior, priorOK := collection.ThreadAt(0)
	later, laterOK := collection.ThreadAt(1)
	counts := collection.Counts()
	if !priorOK || !laterOK || prior.IsOutdated().State() != ThreadFieldValid ||
		later.IsOutdated().State() != ThreadFieldError || collection.ThreadCount() != 2 ||
		collection.CommentCount() != 2 || collection.PRObservationCount() != 2 ||
		counts.RawThreadElements != 2 || counts.AdmittedThreadElements != 2 ||
		counts.NormalizedThreadElements != 2 || counts.RetainedThreads != 2 ||
		counts.RawCommentElements != 2 || counts.AdmittedCommentElements != 2 ||
		counts.NormalizedCommentElements != 2 || counts.RetainedComments != 2 ||
		threadAdmission.Admitted() != 2 || commentAdmission.Admitted() != 2 {
		t.Fatalf("later affected page lost or contaminated prior evidence: counts=%+v prior=%q later=%q threads=%d comments=%d",
			counts, prior.IsOutdated().State(), later.IsOutdated().State(), collection.ThreadCount(), collection.CommentCount())
	}
	if collection.Coverage() != ThreadCollectionPartial ||
		!collectionHasThreadIssue(collection, ThreadIssuePartialGraphQLErrors) ||
		collectionHasThreadIssue(collection, ThreadIssueUnlocalizableGraphQLError) ||
		queue.requestCount() != 2 || budget.RequestCount() != 2 || strings.Contains(err.Error(), "private field detail") {
		t.Fatalf("later localized page did not preserve partial coverage: coverage=%q issues=%v requests=%d/%d err=%v",
			collection.Coverage(), collection.Issues(), queue.requestCount(), budget.RequestCount(), err)
	}
	var collectionError *ReviewThreadsCollectionError
	if !errors.As(err, &collectionError) || collectionError.FailureClass() != ErrorInvalidResponse {
		t.Fatalf("later localized page did not return a typed partial error: %v", err)
	}
	collection.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("later localized page cleanup left %d retained bytes", used)
	}
	budget.Release()
}

func TestCollectReviewThreadsPartialDecodeWithoutGraphQLErrorsKeepsValidEvidence(t *testing.T) {
	comments := []string{testThreadComment("no-error-root", "1", "null")}
	connection := malformedCommentsConnection(comments)
	body := testOuterThreadPage([]string{testThreadNode("no-error-thread", connection)}, false, "null",
		"PR_node", testHeadSHA, "")
	queue := &threadPageQueue{bodies: [][]byte{body}}
	source, budget := queuedThreadSource(t, queue)
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil || err == nil {
		t.Fatalf("collection=%v error=%v", collection, err)
	}
	defer collection.Release()
	thread, threadOK := collection.ThreadAt(0)
	_, commentOK := collection.CommentAt(0)
	counts := collection.Counts()
	if !threadOK || thread.IsResolved().State() != ThreadFieldValid || !commentOK ||
		collection.Coverage() != ThreadCollectionPartial || collection.ThreadCount() != 1 ||
		collection.CommentCount() != 1 || counts.RawThreadElements != 1 || counts.AdmittedThreadElements != 1 ||
		counts.NormalizedThreadElements != 1 || counts.RetainedThreads != 1 ||
		counts.RawCommentElements != 1 || counts.AdmittedCommentElements != 1 || counts.RetainedComments != 1 ||
		collectionHasThreadIssue(collection, ThreadIssuePartialGraphQLErrors) ||
		queue.requestCount() != 1 || budget.RequestCount() != 1 {
		t.Fatalf("error-free partial evidence was not preserved: counts=%+v threads=%d comments=%d issues=%v",
			counts, collection.ThreadCount(), collection.CommentCount(), collection.Issues())
	}
	collection.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("error-free partial cleanup left %d retained bytes", used)
	}
	budget.Release()
}

func TestCollectReviewThreadsPartialDecodeTargetAccessErrorRemainsFatal(t *testing.T) {
	for _, code := range []string{"FORBIDDEN", "NOT_FOUND"} {
		t.Run(code, func(t *testing.T) {
			comments := malformedCommentsConnection([]string{testThreadComment("forbidden-root", "1", "null")})
			thread := testThreadNode("forbidden-thread", comments)
			body := testOuterThreadPage([]string{thread}, false, "null", "PR_node", testHeadSHA,
				`,"errors":[{"message":"private access detail","path":["repository","pullRequest"],"extensions":{"code":"`+code+`"}}]`)
			queue := &threadPageQueue{bodies: [][]byte{body}}
			source, budget := queuedThreadSource(t, queue)
			threadAdmission, commentAdmission := budget.ReviewThreadAdmission(), budget.ReviewCommentAdmission()
			collection, err := source.CollectReviewThreadsWithAdmissions(context.Background(), testPublicPRIdentity(t),
				threadAdmission, commentAdmission)
			if collection == nil || err == nil {
				t.Fatalf("collection=%v error=%v", collection, err)
			}
			defer collection.Release()
			var collectionError *ReviewThreadsCollectionError
			counts := collection.Counts()
			wantFailure := ErrorPermissionDenied
			if code == "NOT_FOUND" {
				wantFailure = ErrorNotFoundOrHidden
			}
			if collection.Coverage() != ThreadCollectionFatal || !errors.As(err, &collectionError) ||
				collectionError.FailureClass() != wantFailure || collection.ThreadCount() != 0 ||
				collection.CommentCount() != 0 || counts.RawThreadElements != 1 || counts.AdmittedThreadElements != 1 ||
				counts.NormalizedThreadElements != 1 || counts.RawCommentElements != 1 || counts.AdmittedCommentElements != 1 ||
				threadAdmission.Admitted() != 1 || commentAdmission.Admitted() != 1 || queue.requestCount() != 1 ||
				budget.RequestCount() != 1 || strings.Contains(err.Error(), "private access detail") {
				t.Fatalf("target-level forbidden response was not fatal and bounded: counts=%+v coverage=%q error=%v",
					counts, collection.Coverage(), err)
			}
			collection.Release()
			if used := budget.RetainedPayloads().Used(); used != 0 {
				t.Fatalf("forbidden partial page cleanup left %d retained bytes", used)
			}
			budget.Release()
		})
	}
}

func TestCollectReviewThreadsPartialDecodeCommentExhaustionKeepsLocalizedEvidence(t *testing.T) {
	comments := []string{
		testThreadComment("admitted-root", "1", "null"),
		testThreadComment("refused-comment", "2", "null"),
	}
	body := partialDecodeErrorPage("comment-exhaustion-thread", comments,
		`["repository","pullRequest","reviewThreads","nodes",0,"isResolved"]`)
	queue := &threadPageQueue{bodies: [][]byte{body}}
	source, budget := queuedThreadSource(t, queue)
	threadAdmission, commentAdmission := budget.ReviewThreadAdmission(), budget.ReviewCommentAdmission()
	for range ports.MaximumReviewCommentObservations - 1 {
		if commentAdmission.Admit() != ports.ReviewCommentAdmissionAdmitted {
			t.Fatal("could not seed one remaining comment admission")
		}
	}
	collection, err := source.CollectReviewThreadsWithAdmissions(context.Background(), testPublicPRIdentity(t),
		threadAdmission, commentAdmission)
	if collection == nil || err == nil {
		t.Fatalf("collection=%v error=%v", collection, err)
	}
	defer collection.Release()
	thread, threadOK := collection.ThreadAt(0)
	counts := collection.Counts()
	if !threadOK || thread.IsResolved().State() != ThreadFieldError || collection.ThreadCount() != 1 ||
		collection.CommentCount() != 1 || counts.RawThreadElements != 1 || counts.AdmittedThreadElements != 1 ||
		counts.NormalizedThreadElements != 1 || counts.RetainedThreads != 1 ||
		counts.RawCommentElements != 2 || counts.AdmittedCommentElements != 1 ||
		counts.NormalizedCommentElements != 1 || counts.OverflowWitnesses != 1 || counts.AdmissionRefusals != 1 ||
		counts.RetainedComments != 1 || counts.ThreadOverflowWitnesses != 0 ||
		threadAdmission.Admitted() != 1 || commentAdmission.Admitted() != ports.MaximumReviewCommentObservations {
		t.Fatalf("combined comment exhaustion/decode error lost evidence or counters: counts=%+v thread=%d comment=%d",
			counts, threadAdmission.Admitted(), commentAdmission.Admitted())
	}
	if collection.Coverage() != ThreadCollectionPartial ||
		!collectionHasThreadIssue(collection, ThreadIssuePartialGraphQLErrors) ||
		!collectionHasThreadIssue(collection, ThreadIssueResourceLimit) ||
		queue.requestCount() != 1 || budget.RequestCount() != 1 || strings.Contains(err.Error(), "private field detail") {
		t.Fatalf("combined exhaustion/decode result is not bounded and partial: coverage=%q issues=%v calls=%d err=%v",
			collection.Coverage(), collection.Issues(), queue.requestCount(), err)
	}
	var collectionError *ReviewThreadsCollectionError
	if !errors.As(err, &collectionError) || collectionError.FailureClass() != ErrorResourceLimit {
		t.Fatalf("comment exhaustion/decode did not return a typed resource-limit error: %v", err)
	}
	collection.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("comment exhaustion cleanup left %d retained bytes", used)
	}
	budget.Release()
}

func TestCollectReviewThreadsPartialDecodeThreadExhaustionFailsClosed(t *testing.T) {
	body := testOuterThreadPage([]string{testThreadNode("thread-exhaustion", testCommentsConnection([]string{
		testThreadComment("thread-exhaustion-root", "1", "null"),
	}, false, "null"))}, false, "null", "PR_node", testHeadSHA,
		`,"errors":[{"message":"private field detail","path":["repository","pullRequest","reviewThreads","nodes",0,"isResolved"]}]`)
	outerPageInfo := `"pageInfo":{"hasNextPage":false,"endCursor":null}`
	outerPageInfoStart := strings.LastIndex(string(body), outerPageInfo)
	if outerPageInfoStart < 0 {
		t.Fatal("could not find outer pageInfo fixture")
	}
	body = []byte(string(body[:outerPageInfoStart]) + `"pageInfo":[]` +
		string(body[outerPageInfoStart+len(outerPageInfo):]))
	queue := &threadPageQueue{bodies: [][]byte{body}}
	source, budget := queuedThreadSource(t, queue)
	threadAdmission, commentAdmission := budget.ReviewThreadAdmission(), budget.ReviewCommentAdmission()
	for range ports.MaximumReviewThreadObservations {
		if threadAdmission.Admit() != ports.ReviewThreadAdmissionAdmitted {
			t.Fatal("could not seed one remaining thread admission")
		}
	}
	collection, err := source.CollectReviewThreadsWithAdmissions(context.Background(), testPublicPRIdentity(t),
		threadAdmission, commentAdmission)
	if collection == nil || err == nil {
		t.Fatalf("collection=%v error=%v", collection, err)
	}
	defer collection.Release()
	counts := collection.Counts()
	if collection.ThreadCount() != 0 || collection.CommentCount() != 0 ||
		counts.RawThreadElements != 1 || counts.AdmittedThreadElements != 0 ||
		counts.NormalizedThreadElements != 0 || counts.ThreadOverflowWitnesses != 1 ||
		counts.ThreadAdmissionRefusals != 1 || counts.RawCommentElements != 0 ||
		counts.AdmittedCommentElements != 0 || threadAdmission.Admitted() != ports.MaximumReviewThreadObservations ||
		commentAdmission.Admitted() != 0 {
		t.Fatalf("thread exhaustion altered partial decode accounting: counts=%+v thread=%d comment=%d",
			counts, threadAdmission.Admitted(), commentAdmission.Admitted())
	}
	if collection.Coverage() != ThreadCollectionPartial ||
		!collectionHasThreadIssue(collection, ThreadIssuePartialGraphQLErrors) ||
		!collectionHasThreadIssue(collection, ThreadIssueUnlocalizableGraphQLError) ||
		queue.requestCount() != 1 || budget.RequestCount() != 1 || strings.Contains(err.Error(), "private field detail") {
		t.Fatalf("thread exhaustion/decode result did not fail closed: coverage=%q issues=%v requests=%d/%d err=%v",
			collection.Coverage(), collection.Issues(), queue.requestCount(), budget.RequestCount(), err)
	}
	var collectionError *ReviewThreadsCollectionError
	if !errors.As(err, &collectionError) || collectionError.FailureClass() != ErrorInvalidResponse {
		t.Fatalf("thread exhaustion/decode did not return a typed invalid-response error: %v", err)
	}
	collection.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("thread exhaustion cleanup left %d retained bytes", used)
	}
	budget.Release()
}

func TestCollectReviewThreadsPartialDecodeCancellationKeepsAdmissionMonotonic(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	threadAdmission := &cancelAfterReviewThreadAdmission{inner: ports.NewReviewThreadAdmission(), cancel: cancel}
	commentAdmission := ports.NewReviewCommentAdmission()
	body := partialDecodeErrorPage("canceled-thread", []string{
		testThreadComment("canceled-comment", "1", "null"),
	}, `["repository","pullRequest","reviewThreads","nodes",0,"isResolved"]`)
	queue := &threadPageQueue{bodies: [][]byte{body}}
	source, budget := queuedThreadSource(t, queue)
	collection, err := source.CollectReviewThreadsWithAdmissions(ctx, testPublicPRIdentity(t),
		threadAdmission, commentAdmission)
	if collection == nil || err == nil {
		t.Fatalf("collection=%v error=%v", collection, err)
	}
	defer collection.Release()
	counts := collection.Counts()
	var collectionError *ReviewThreadsCollectionError
	if collection.Coverage() != ThreadCollectionPartial || !errors.As(err, &collectionError) ||
		collectionError.FailureClass() != ErrorCanceled || collection.ThreadCount() != 0 ||
		collection.CommentCount() != 0 || counts.RawThreadElements != 1 || counts.AdmittedThreadElements != 1 ||
		counts.NormalizedThreadElements != 0 || counts.RawCommentElements != 0 || counts.AdmittedCommentElements != 0 ||
		threadAdmission.Admitted() != 1 || commentAdmission.Admitted() != 0 ||
		queue.requestCount() != 1 || budget.RequestCount() != 1 {
		t.Fatalf("cancellation after admission refunded or retained unsafe data: counts=%+v thread=%d comment=%d err=%v",
			counts, threadAdmission.Admitted(), commentAdmission.Admitted(), err)
	}
	collection.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("canceled partial decode cleanup left %d retained bytes", used)
	}
	budget.Release()
}

func partialDecodeErrorPage(threadID string, comments []string, errorPath string) []byte {
	return testOuterThreadPage([]string{testThreadNode(threadID, malformedCommentsConnection(comments))}, false, "null",
		"PR_node", testHeadSHA, `,"errors":[{"message":"private field detail","path":`+strings.TrimSpace(errorPath)+`}]`)
}

func malformedCommentsConnection(comments []string) string {
	connection := testCommentsConnection(comments, false, "null")
	return strings.Replace(connection, `"pageInfo":{"hasNextPage":false,"endCursor":null}`, `"pageInfo":[]`, 1)
}

func assertLocalizedPartialDecodeError(t *testing.T, collection *ReviewThreadsCollection, err error,
	queue *threadPageQueue, budget *InvocationBudget,
) {
	t.Helper()
	var collectionError *ReviewThreadsCollectionError
	if !errors.As(err, &collectionError) || collectionError.FailureClass() != ErrorInvalidResponse ||
		!collectionHasThreadIssue(collection, ThreadIssuePartialGraphQLErrors) ||
		collectionHasThreadIssue(collection, ThreadIssueUnlocalizableGraphQLError) ||
		strings.Contains(err.Error(), "private field detail") || queue.requestCount() != 1 || budget.RequestCount() != 1 {
		t.Fatalf("localized partial GraphQL error result is invalid: issues=%v calls=%d/%d err=%v",
			collection.Issues(), queue.requestCount(), budget.RequestCount(), err)
	}
}
