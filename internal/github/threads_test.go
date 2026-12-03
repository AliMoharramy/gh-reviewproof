package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func TestCollectReviewThreadsPaginatesOuterAndNestedConnections(t *testing.T) {
	var calls []string
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		var envelope struct {
			Query     string                     `json:"query"`
			Variables map[string]json.RawMessage `json:"variables"`
		}
		if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		cursor := "nil"
		if raw := envelope.Variables["cursor"]; string(raw) != "null" {
			if err := json.Unmarshal(raw, &cursor); err != nil {
				t.Fatalf("decode cursor: %v", err)
			}
		}
		switch {
		case envelope.Query == reviewThreadsQuery && cursor == "nil":
			calls = append(calls, "outer:nil")
			return successResponse(request, []byte(`{"data":{"repository":{"pullRequest":{"id":"PR_node","headRefOid":"`+testHeadSHA+`","reviewThreads":{"nodes":[{"id":"thread-A","isResolved":false,"isOutdated":true,"path":"src/a.go","subjectType":"LINE","diffSide":"RIGHT","startDiffSide":"RIGHT","originalLine":9,"originalStartLine":8,"comments":{"nodes":[{"id":"comment-root","databaseId":9007199254740993,"author":{"login":"reviewer"},"createdAt":"2026-11-27T10:00:00Z","replyTo":null}],"pageInfo":{"hasNextPage":true,"endCursor":"nested-A-1"}}}],"pageInfo":{"hasNextPage":true,"endCursor":"outer-1"}}}}}}`)), nil
		case envelope.Query == threadCommentsQuery:
			var threadID string
			if err := json.Unmarshal(envelope.Variables["threadID"], &threadID); err != nil {
				t.Fatalf("decode threadID: %v", err)
			}
			calls = append(calls, "nested:"+threadID+":"+cursor)
			if threadID != "thread-A" || cursor != "nested-A-1" {
				t.Fatalf("unexpected nested request thread=%q cursor=%q", threadID, cursor)
			}
			return successResponse(request, []byte(`{"data":{"node":{"id":"thread-A","isResolved":false,"isOutdated":true,"path":"src/a.go","subjectType":"LINE","diffSide":"RIGHT","startDiffSide":"RIGHT","originalLine":9,"originalStartLine":8,"comments":{"nodes":[{"id":"comment-reply","databaseId":9007199254740994,"author":{"login":"github-actions[bot]"},"createdAt":"2026-11-27T10:01:00Z","replyTo":{"id":"comment-root"}}],"pageInfo":{"hasNextPage":false,"endCursor":null}}}}}`)), nil
		case envelope.Query == reviewThreadsQuery && cursor == "outer-1":
			calls = append(calls, "outer:outer-1")
			return successResponse(request, []byte(`{"data":{"repository":{"pullRequest":{"id":"PR_node","headRefOid":"`+testHeadSHA+`","reviewThreads":{"nodes":[{"id":"thread-B","isResolved":false,"isOutdated":false,"path":"README.md","subjectType":"FILE","diffSide":null,"startDiffSide":null,"originalLine":null,"originalStartLine":null,"comments":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":null}}}],"pageInfo":{"hasNextPage":false,"endCursor":null}}}}}}`)), nil
		default:
			t.Fatalf("unexpected query/cursor query=%q cursor=%q", envelope.Query, cursor)
			return nil, nil
		}
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err != nil || collection.Coverage() != ThreadCollectionComplete || collection.OuterCoverage() != ThreadEnumerationComplete {
		t.Fatalf("coverage=%q outer=%q counts=%+v issues=%v err=%v", collection.Coverage(), collection.OuterCoverage(), collection.Counts(), collection.Issues(), err)
	}
	if collection.ThreadCount() != 2 || collection.CommentCount() != 2 {
		t.Fatalf("threads=%d comments=%d counts=%+v", collection.ThreadCount(), collection.CommentCount(), collection.Counts())
	}
	if got := strings.Join(calls, ","); got != "outer:nil,nested:thread-A:nested-A-1,outer:outer-1" {
		t.Fatalf("request sequence=%q", got)
	}
	first, ok := collection.ThreadAt(0)
	if !ok || collection.NestedCoverage(0) != ThreadEnumerationComplete {
		t.Fatalf("first thread or nested coverage unavailable: ok=%t nested=%q", ok, collection.NestedCoverage(0))
	}
	if id, valid := first.NodeID().Value(); !valid || id != "thread-A" {
		t.Fatalf("thread id=%q valid=%t", id, valid)
	}
	if resolved, known := first.IsResolved().Value(); !known || resolved {
		t.Fatalf("resolved=%t known=%t", resolved, known)
	}
	root, ok := collection.CommentAt(0)
	if !ok || root.ReplyToNodeID().State() != ThreadFieldNull {
		t.Fatalf("root replyTo state=%q ok=%t", root.ReplyToNodeID().State(), ok)
	}
	if id, valid := root.DatabaseID().Value(); !valid || id != "9007199254740993" {
		t.Fatalf("databaseId=%q valid=%t", id, valid)
	}
	reply, ok := collection.CommentAt(1)
	if !ok {
		t.Fatal("reply comment unavailable")
	}
	if parent, valid := reply.ReplyToNodeID().Value(); !valid || parent != "comment-root" {
		t.Fatalf("reply parent=%q valid=%t", parent, valid)
	}
	if got := collection.Counts(); got.OuterPagesRequested != 2 || got.OuterPagesDecoded != 2 || got.NestedPagesRequested != 1 || got.NestedPagesDecoded != 1 {
		t.Fatalf("page counters=%+v", got)
	}
	if head, observedAt, valid := collection.PinnedPRObservation(); !valid || head.String() != testHeadSHA || !observedAt.Equal(testPublicPRIdentity(t).ObservedAt()) {
		t.Fatalf("pinned provenance head=%q observedAt=%s valid=%t", head.String(), observedAt, valid)
	}
}

func TestCollectReviewThreadsHTTP200FieldErrorKeepsIndependentObservations(t *testing.T) {
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return successResponse(request, []byte(`{"data":{"repository":{"pullRequest":{"id":"PR_node","headRefOid":"`+testHeadSHA+`","reviewThreads":{"nodes":[{"id":"thread-A","isResolved":false,"isOutdated":true,"path":"src/a.go","subjectType":"LINE","diffSide":"RIGHT","startDiffSide":null,"originalLine":7,"originalStartLine":null,"comments":{"nodes":[{"id":"comment-root","databaseId":null,"author":{"login":"reviewer"},"createdAt":"2026-11-27T10:00:00Z","replyTo":null}],"pageInfo":{"hasNextPage":false,"endCursor":null}}}],"pageInfo":{"hasNextPage":false,"endCursor":null}}}}},"errors":[{"message":"secret upstream detail","path":["repository","pullRequest","reviewThreads","nodes",0,"isResolved"]}]}`)), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || collection.Coverage() != ThreadCollectionPartial || collection.OuterCoverage() != ThreadEnumerationComplete {
		t.Fatalf("coverage=%q outer=%q err=%v", collection.Coverage(), collection.OuterCoverage(), err)
	}
	thread, ok := collection.ThreadAt(0)
	if !ok || thread.IsResolved().State() != ThreadFieldError {
		t.Fatalf("isResolved state=%q ok=%t", thread.IsResolved().State(), ok)
	}
	if outdated, known := thread.IsOutdated().Value(); !known || !outdated {
		t.Fatalf("independent outdated=%t known=%t", outdated, known)
	}
	if collection.CommentCount() != 1 || !collectionHasThreadIssue(collection, ThreadIssuePartialGraphQLErrors) {
		t.Fatalf("comments=%d issues=%v", collection.CommentCount(), collection.Issues())
	}
	if strings.Contains(err.Error(), "secret upstream detail") {
		t.Fatal("raw GraphQL message escaped into error")
	}
}

func TestCollectReviewThreadsLocalizesMultipleIndependentErrors(t *testing.T) {
	comment := testThreadComment("comment-A", "1", "null")
	body := testOuterThreadPage([]string{
		testThreadNode("thread-A", testCommentsConnection([]string{comment}, false, "null")),
	}, false, "null", "PR_node", testHeadSHA,
		`,"errors":[{"message":"flag canary","path":["repository","pullRequest","reviewThreads","nodes",0,"isResolved"]},{"message":"author canary","path":["repository","pullRequest","reviewThreads","nodes",0,"comments","nodes",0,"author"]}]`)
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return successResponse(request, body), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	thread, _ := collection.ThreadAt(0)
	commentObservation, _ := collection.CommentAt(0)
	if err == nil || collection.OuterCoverage() != ThreadEnumerationComplete || thread.IsResolved().State() != ThreadFieldError ||
		thread.IsOutdated().State() != ThreadFieldValid || commentObservation.AuthorLogin().State() != ThreadFieldError ||
		commentObservation.CreatedAt().State() != ThreadFieldValid {
		t.Fatalf("outer=%q thread resolved=%q outdated=%q author=%q created=%q issues=%v err=%v", collection.OuterCoverage(), thread.IsResolved().State(), thread.IsOutdated().State(), commentObservation.AuthorLogin().State(), commentObservation.CreatedAt().State(), collection.Issues(), err)
	}
	for _, canary := range []string{"flag canary", "author canary"} {
		if strings.Contains(err.Error(), canary) {
			t.Fatalf("GraphQL message leaked: %q", canary)
		}
	}
}

func TestCollectReviewThreadsNestedPageInfoErrorLeavesNestedCoveragePartial(t *testing.T) {
	var nestedCalls int
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		var envelope struct {
			Query     string                     `json:"query"`
			Variables map[string]json.RawMessage `json:"variables"`
		}
		if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.Query == reviewThreadsQuery {
			return successResponse(request, []byte(`{"data":{"repository":{"pullRequest":{"id":"PR_node","headRefOid":"`+testHeadSHA+`","reviewThreads":{"nodes":[{"id":"thread-A","isResolved":false,"isOutdated":false,"path":"src/a.go","subjectType":"LINE","diffSide":"RIGHT","startDiffSide":null,"originalLine":5,"originalStartLine":null,"comments":{"nodes":[{"id":"comment-root","databaseId":1,"author":{"login":"reviewer"},"createdAt":"2026-11-27T10:00:00Z","replyTo":null}],"pageInfo":{"hasNextPage":true,"endCursor":"nested-1"}}}],"pageInfo":{"hasNextPage":false,"endCursor":null}}}}}}`)), nil
		}
		nestedCalls++
		return successResponse(request, []byte(`{"data":{"node":{"id":"thread-A","isResolved":false,"isOutdated":false,"path":"src/a.go","subjectType":"LINE","diffSide":"RIGHT","startDiffSide":null,"originalLine":5,"originalStartLine":null,"comments":{"nodes":[{"id":"comment-reply","databaseId":2,"author":{"login":"reviewer"},"createdAt":"2026-11-27T10:01:00Z","replyTo":{"id":"comment-root"}}],"pageInfo":{"hasNextPage":false,"endCursor":null}}}},"errors":[{"message":"do not expose","path":["node","comments","pageInfo","hasNextPage"]}]}`)), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || collection.Coverage() != ThreadCollectionPartial || collection.OuterCoverage() != ThreadEnumerationComplete {
		t.Fatalf("coverage=%q outer=%q err=%v", collection.Coverage(), collection.OuterCoverage(), err)
	}
	if nestedCalls != 1 || collection.NestedCoverage(0) != ThreadEnumerationPartial || collection.CommentCount() != 2 {
		t.Fatalf("nestedCalls=%d nested=%q comments=%d counts=%+v", nestedCalls, collection.NestedCoverage(0), collection.CommentCount(), collection.Counts())
	}
	if !collectionHasThreadIssue(collection, ThreadIssueNestedIncomplete) {
		t.Fatalf("issues=%v, want nested-incomplete", collection.Issues())
	}
}

func TestCollectReviewThreadsRejectsNestedNodeIdentityMismatch(t *testing.T) {
	var nestedCalls int
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		var envelope struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.Query == reviewThreadsQuery {
			return successResponse(request, []byte(`{"data":{"repository":{"pullRequest":{"id":"PR_node","headRefOid":"`+testHeadSHA+`","reviewThreads":{"nodes":[{"id":"thread-A","isResolved":false,"isOutdated":false,"path":"src/a.go","subjectType":"LINE","diffSide":"RIGHT","startDiffSide":null,"originalLine":5,"originalStartLine":null,"comments":{"nodes":[{"id":"root","databaseId":1,"author":{"login":"reviewer"},"createdAt":"2026-11-27T10:00:00Z","replyTo":null}],"pageInfo":{"hasNextPage":true,"endCursor":"next"}}}],"pageInfo":{"hasNextPage":false,"endCursor":null}}}}}}`)), nil
		}
		nestedCalls++
		return successResponse(request, []byte(`{"data":{"node":{"id":"another-thread","comments":{"nodes":[{"id":"forged","databaseId":2,"author":{"login":"reviewer"},"createdAt":"2026-11-27T10:01:00Z","replyTo":null}],"pageInfo":{"hasNextPage":false,"endCursor":null}}}}}`)), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || collection.Coverage() != ThreadCollectionPartial || collection.CommentCount() != 1 || nestedCalls != 1 {
		t.Fatalf("coverage=%q comments=%d nestedCalls=%d err=%v", collection.Coverage(), collection.CommentCount(), nestedCalls, err)
	}
	if !collectionHasThreadIssue(collection, ThreadIssueNestedIdentityMismatch) {
		t.Fatalf("issues=%v, want nested identity mismatch", collection.Issues())
	}
}

func TestCollectReviewThreadsMissingAndNullFlagsRemainUnknown(t *testing.T) {
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return successResponse(request, []byte(`{"data":{"repository":{"pullRequest":{"id":"PR_node","headRefOid":"`+testHeadSHA+`","reviewThreads":{"nodes":[{"id":"thread-A","isResolved":null,"path":"src/a.go","comments":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":null}}}],"pageInfo":{"hasNextPage":false,"endCursor":null}}}}}}`)), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || collection.Coverage() != ThreadCollectionPartial {
		t.Fatalf("coverage=%q err=%v", collection.Coverage(), err)
	}
	thread, ok := collection.ThreadAt(0)
	if !ok || thread.IsResolved().State() != ThreadFieldNull || thread.IsOutdated().State() != ThreadFieldMissing {
		t.Fatalf("resolved=%q outdated=%q ok=%t", thread.IsResolved().State(), thread.IsOutdated().State(), ok)
	}
}

func TestDecodeGraphQLEnvelopePresenceAndStrictShape(t *testing.T) {
	tests := []struct {
		name       string
		body       []byte
		wantData   ThreadFieldState
		wantErrors graphqlErrorsState
		wantClass  ErrorClass
		wantErr    bool
	}{
		{name: "absent errors", body: []byte(`{"data":{}}`), wantData: ThreadFieldValid, wantErrors: graphqlErrorsAbsent},
		{name: "empty errors", body: []byte(`{"data":{},"errors":[]}`), wantData: ThreadFieldValid, wantErrors: graphqlErrorsEmpty},
		{name: "missing data", body: []byte(`{"errors":[]}`), wantData: ThreadFieldMissing, wantErrors: graphqlErrorsEmpty},
		{name: "null data access denied", body: []byte(`{"data":null,"errors":[{"message":"private canary","extensions":{"code":"FORBIDDEN"}}]}`), wantData: ThreadFieldNull, wantErrors: graphqlErrorsPresent, wantClass: ErrorPermissionDenied},
		{name: "null errors", body: []byte(`{"data":{},"errors":null}`), wantData: ThreadFieldValid, wantErrors: graphqlErrorsMalformed},
		{name: "duplicate data", body: []byte(`{"data":{},"data":{}}`), wantErr: true},
		{name: "case alias", body: []byte(`{"Data":{}}`), wantErr: true},
		{name: "unicode alias", body: []byte(`{"d\u0061\u0442a":{}}`), wantErr: true},
		{name: "invalid surrogate", body: []byte(`{"data":{},"other":"\ud800"}`), wantErr: true},
		{name: "trailing document", body: []byte(`{"data":{}} {}`), wantErr: true},
		{name: "wrong top level", body: []byte(`[]`), wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := decodeGraphQLEnvelope(test.body, nil)
			if (err != nil) != test.wantErr {
				t.Fatalf("decode error=%v, wantErr=%t", err, test.wantErr)
			}
			if test.wantErr {
				return
			}
			if got.dataState != test.wantData || got.errorsState != test.wantErrors || got.accessClass != test.wantClass {
				t.Fatalf("data=%q errors=%d access=%q", got.dataState, got.errorsState, got.accessClass)
			}
		})
	}
}

func TestDecodeGraphQLEnvelopePreservesEarlierAccessErrorWhenLaterErrorIsMalformed(t *testing.T) {
	body := []byte(`{"data":{"repository":{"pullRequest":123}},"errors":[{"path":["repository","pullRequest"],"extensions":{"code":"FORBIDDEN"}},null]}`)
	envelope, err := decodeGraphQLEnvelope(body, nil)
	if err != nil {
		t.Fatal(err)
	}
	if envelope.errorsState != graphqlErrorsMalformed || envelope.errorCount != 2 ||
		graphqlOperationAccessClass(envelope, "repository", "pullRequest") != ErrorPermissionDenied {
		t.Fatalf("errors=%d state=%d access=%q", envelope.errorCount, envelope.errorsState,
			graphqlOperationAccessClass(envelope, "repository", "pullRequest"))
	}
}

func TestGraphQLConflictingStructuredAccessCodesAreNotOverwritten(t *testing.T) {
	body := []byte(`{"data":null,"errors":[{"path":["repository","pullRequest"],"type":"FORBIDDEN","extensions":{"code":"NOT_FOUND"}}]}`)
	envelope, err := decodeGraphQLEnvelope(body, nil)
	if err != nil {
		t.Fatal(err)
	}
	if envelope.errorCount != 1 || !envelope.errors[0].codeConflict ||
		graphqlOperationAccessClass(envelope, "repository", "pullRequest") != "" {
		t.Fatalf("count=%d conflict=%t access=%q", envelope.errorCount, envelope.errors[0].codeConflict,
			graphqlOperationAccessClass(envelope, "repository", "pullRequest"))
	}
}

func TestCollectReviewThreadsTargetDenialPrecedesMalformedPageData(t *testing.T) {
	tests := []struct {
		name  string
		outer bool
	}{
		{name: "outer target", outer: true},
		{name: "nested node target", outer: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			budget := testBudget(t)
			requests := 0
			client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
				requests++
				if test.outer {
					return successResponse(request, []byte(`{"data":{"repository":{"pullRequest":123}},"errors":[{"path":["repository","pullRequest"],"extensions":{"code":"FORBIDDEN"}}]}`)), nil
				}
				if requests == 1 {
					return successResponse(request, testOuterThreadPage([]string{
						testThreadNode("thread-A", testCommentsConnection([]string{
							testThreadComment("comment-root", "1", "null"),
						}, true, `"nested"`)),
					}, false, "null", "PR_node", testHeadSHA, "")), nil
				}
				return successResponse(request, []byte(`{"data":{"node":123},"errors":[{"path":["node"],"extensions":{"code":"FORBIDDEN"}}]}`)), nil
			})
			source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
			if err != nil {
				t.Fatal(err)
			}
			collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
			if collection == nil {
				t.Fatal("collection is nil")
			}
			defer collection.Release()
			wantRequests := 1
			if !test.outer {
				wantRequests = 2
			}
			if err == nil || requests != wantRequests || collection.Coverage() != ThreadCollectionFatal ||
				!collectionHasThreadIssue(collection, ThreadIssuePermissionDenied) || collection.ThreadCount() != 0 ||
				collection.CommentCount() != 0 || budget.RetainedPayloads().Used() != 0 {
				t.Fatalf("requests=%d coverage=%q threads=%d comments=%d bytes=%d issues=%v err=%v", requests,
					collection.Coverage(), collection.ThreadCount(), collection.CommentCount(), budget.RetainedPayloads().Used(), collection.Issues(), err)
			}
		})
	}
}

func TestCollectReviewThreadsLocalizedForbiddenFieldPreservesUnrelatedEvidence(t *testing.T) {
	requests := 0
	body := testOuterThreadPage([]string{
		testThreadNode("thread-affected", testCommentsConnection(nil, false, "null")),
		testThreadNode("thread-sibling", testCommentsConnection(nil, false, "null")),
	}, false, "null", "PR_node", testHeadSHA,
		`,"errors":[{"path":["repository","pullRequest","reviewThreads","nodes",0,"isResolved"],"extensions":{"code":"FORBIDDEN"}}]`)
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requests++
		return successResponse(request, body), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || requests != 1 || collection.Coverage() != ThreadCollectionPartial || collection.ThreadCount() != 2 ||
		!collectionHasThreadIssue(collection, ThreadIssuePartialGraphQLErrors) {
		t.Fatalf("requests=%d coverage=%q threads=%d issues=%v err=%v", requests,
			collection.Coverage(), collection.ThreadCount(), collection.Issues(), err)
	}
	affected, _ := collection.ThreadAt(0)
	sibling, _ := collection.ThreadAt(1)
	if affected.IsResolved().State() != ThreadFieldError || sibling.IsResolved().State() != ThreadFieldValid {
		t.Fatalf("localized error affected=%q sibling=%q", affected.IsResolved().State(), sibling.IsResolved().State())
	}
}

func TestCollectReviewThreadsFatalAccessAnd401SurviveFullIssueBuffer(t *testing.T) {
	for _, denial := range []bool{false, true} {
		t.Run(map[bool]string{false: "transport 401", true: "GraphQL denial"}[denial], func(t *testing.T) {
			budget := testBudget(t)
			unrelated, err := budget.RetainedPayloads().Reserve(97)
			if err != nil {
				t.Fatal(err)
			}
			defer unrelated.Release()
			nodes := make([]string, 0, maxGraphQLPageNodes)
			for index := 0; index < maxGraphQLPageNodes; index++ {
				nodes = append(nodes, testThreadNode(fmt.Sprintf("thread-%d", index), testCommentsConnection([]string{
					testThreadComment("", fmt.Sprint(index+1), "null"),
				}, false, "null")))
			}
			requests := 0
			client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
				requests++
				if requests == 1 {
					return successResponse(request, testOuterThreadPage(nodes, true, `"outer-next"`, "PR_node", testHeadSHA, "")), nil
				}
				if !denial {
					return &http.Response{StatusCode: http.StatusUnauthorized, Header: make(http.Header),
						Body: io.NopCloser(strings.NewReader("synthetic auth failure")), Request: request}, nil
				}
				return successResponse(request, []byte(`{"data":{"repository":{"pullRequest":123}},"errors":[{"path":["repository","pullRequest"],"extensions":{"code":"FORBIDDEN"}},null]}`)), nil
			})
			source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
			if err != nil {
				t.Fatal(err)
			}
			collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
			if collection == nil {
				t.Fatal("collection is nil")
			}
			defer collection.Release()
			wantIssue := ThreadIssueAuthenticationRejected
			if denial {
				wantIssue = ThreadIssuePermissionDenied
			}
			if err == nil || requests != 2 || collection.Coverage() != ThreadCollectionFatal ||
				collection.ThreadCount() != 0 || collection.CommentCount() != 0 || collection.PRObservationCount() != 0 ||
				!collectionHasThreadIssue(collection, wantIssue) || collection.state.issueCount != maxThreadIssues ||
				budget.RetainedPayloads().Used() != unrelated.Size() {
				t.Fatalf("requests=%d coverage=%q threads=%d comments=%d PRs=%d issues=%v bytes=%d unrelated=%d err=%v", requests,
					collection.Coverage(), collection.ThreadCount(), collection.CommentCount(), collection.PRObservationCount(),
					collection.Issues(), budget.RetainedPayloads().Used(), unrelated.Size(), err)
			}
			reviewErr, ok := err.(*ReviewThreadsCollectionError)
			if !ok || reviewErr.issue != wantIssue || !reviewErr.Fatal() {
				t.Fatalf("fatal error classification=%#v, want %q", err, wantIssue)
			}
		})
	}
}

func TestCollectReviewThreadsUnlocalizableGraphQLErrorDiscardsCurrentResponse(t *testing.T) {
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return successResponse(request, testOuterThreadPage(
			[]string{testThreadNode("thread-canary", testCommentsConnection(nil, false, "null"))},
			false, "null", "PR_node", testHeadSHA,
			` ,"errors":[{"message":"upstream canary"}]`)), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || collection.Coverage() != ThreadCollectionPartial || collection.ThreadCount() != 0 ||
		!collectionHasThreadIssue(collection, ThreadIssueUnlocalizableGraphQLError) {
		t.Fatalf("coverage=%q threads=%d issues=%v err=%v", collection.Coverage(), collection.ThreadCount(), collection.Issues(), err)
	}
	if strings.Contains(err.Error(), "upstream canary") {
		t.Fatal("raw GraphQL message escaped into the diagnostic")
	}
}

func TestCollectReviewThreadsRejectsMissingAndRepeatedOuterCursors(t *testing.T) {
	tests := []struct {
		name         string
		secondPage   bool
		wantRequests int
		wantIssue    ThreadIssueKind
	}{
		{name: "missing cursor", wantRequests: 1, wantIssue: ThreadIssueMissingCursor},
		{name: "repeated cursor", secondPage: true, wantRequests: 2, wantIssue: ThreadIssueRepeatedCursor},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				requests++
				if requests == 1 {
					cursor := `"outer-cursor"`
					if !test.secondPage {
						cursor = "null"
					}
					return successResponse(request, testOuterThreadPage(nil, true, cursor, "PR_node", testHeadSHA, "")), nil
				}
				return successResponse(request, testOuterThreadPage(nil, true, `"outer-cursor"`, "PR_node", testHeadSHA, "")), nil
			})
			source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
			if err != nil {
				t.Fatal(err)
			}
			collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
			if collection == nil {
				t.Fatal("collection is nil")
			}
			defer collection.Release()
			if err == nil || requests != test.wantRequests || collection.OuterCoverage() != ThreadEnumerationPartial ||
				!collectionHasThreadIssue(collection, test.wantIssue) {
				t.Fatalf("requests=%d outer=%q issues=%v err=%v", requests, collection.OuterCoverage(), collection.Issues(), err)
			}
		})
	}
}

func TestCollectReviewThreadsRejectsUnknownOuterPageInfoAndOversizedCursor(t *testing.T) {
	tests := []struct {
		name      string
		pageInfo  string
		wantIssue ThreadIssueKind
	}{
		{name: "missing has next", pageInfo: `{"endCursor":null}`, wantIssue: ThreadIssueOuterIncomplete},
		{name: "null has next", pageInfo: `{"hasNextPage":null,"endCursor":null}`, wantIssue: ThreadIssueOuterIncomplete},
		{name: "malformed has next", pageInfo: `{"hasNextPage":"false","endCursor":null}`, wantIssue: ThreadIssueOuterIncomplete},
		{name: "oversized cursor", pageInfo: `{"hasNextPage":true,"endCursor":` + testJSONString(strings.Repeat("c", maxGraphQLCursorBytes+1)) + `}`, wantIssue: ThreadIssueInvalidCursor},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				requests++
				body := []byte(`{"data":{"repository":{"pullRequest":{"id":"PR_node","headRefOid":"` + testHeadSHA +
					`","reviewThreads":{"nodes":[],"pageInfo":` + test.pageInfo + `}}}}}`)
				return successResponse(request, body), nil
			})
			source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
			if err != nil {
				t.Fatal(err)
			}
			collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
			if collection == nil {
				t.Fatal("collection is nil")
			}
			defer collection.Release()
			if err == nil || requests != 1 || collection.Coverage() != ThreadCollectionPartial ||
				collection.OuterCoverage() != ThreadEnumerationPartial || !collectionHasThreadIssue(collection, test.wantIssue) {
				t.Fatalf("requests=%d coverage=%q outer=%q issues=%v err=%v", requests, collection.Coverage(), collection.OuterCoverage(), collection.Issues(), err)
			}
		})
	}
}

func TestCollectReviewThreadsNestedCursorsArePerConnection(t *testing.T) {
	var nestedThreads []string
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		var envelope struct {
			Query     string                     `json:"query"`
			Variables map[string]json.RawMessage `json:"variables"`
		}
		if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.Query == reviewThreadsQuery {
			return successResponse(request, testOuterThreadPage([]string{
				testThreadNode("thread-A", testCommentsConnection(nil, true, `"shared-cursor"`)),
				testThreadNode("thread-B", testCommentsConnection(nil, true, `"shared-cursor"`)),
			}, false, "null", "PR_node", testHeadSHA, "")), nil
		}
		var threadID string
		if err := json.Unmarshal(envelope.Variables["threadID"], &threadID); err != nil {
			t.Fatal(err)
		}
		var cursor string
		if err := json.Unmarshal(envelope.Variables["cursor"], &cursor); err != nil {
			t.Fatal(err)
		}
		if cursor != "shared-cursor" {
			t.Fatalf("nested cursor=%q", cursor)
		}
		nestedThreads = append(nestedThreads, threadID)
		return successResponse(request, testNestedThreadPage(threadID, nil, false, "null")), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err != nil || collection.Coverage() != ThreadCollectionComplete || collection.ThreadCount() != 2 ||
		collection.Counts().NestedPagesRequested != 2 || strings.Join(nestedThreads, ",") != "thread-A,thread-B" {
		t.Fatalf("coverage=%q threads=%d nested=%v counts=%+v err=%v", collection.Coverage(), collection.ThreadCount(), nestedThreads, collection.Counts(), err)
	}
}

func TestCollectReviewThreadsDeduplicatesExactThreadAndCommentObservations(t *testing.T) {
	requests := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requests++
		nodes := []string{testThreadNode("thread-A", testCommentsConnection([]string{
			testThreadComment("comment-A", "1", "null"),
		}, false, "null"))}
		hasNext := requests == 1
		cursor := "null"
		if hasNext {
			cursor = `"outer"`
		}
		return successResponse(request, testOuterThreadPage(nodes, hasNext, cursor, "PR_node", testHeadSHA, "")), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	counts := collection.Counts()
	if err != nil || collection.Coverage() != ThreadCollectionComplete || collection.ThreadCount() != 1 || collection.CommentCount() != 1 ||
		counts.RawThreadElements != 2 || counts.RawCommentElements != 2 || counts.ExactDuplicateThreads != 1 || counts.ExactDuplicateComments != 1 {
		t.Fatalf("coverage=%q threads=%d comments=%d counts=%+v err=%v", collection.Coverage(), collection.ThreadCount(), collection.CommentCount(), counts, err)
	}
}

func TestCollectReviewThreadsThreadObservationConflictIsNotDeduplicated(t *testing.T) {
	requests := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requests++
		resolved := "false"
		hasNext := requests == 1
		cursor := "null"
		if hasNext {
			resolved = "true"
			cursor = `"outer"`
		}
		node := strings.Replace(testThreadNode("thread-A", testCommentsConnection(nil, false, "null")), `"isResolved":false`, `"isResolved":`+resolved, 1)
		return successResponse(request, testOuterThreadPage([]string{node}, hasNext, cursor, "PR_node", testHeadSHA, "")), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	left, leftOK := collection.ThreadAt(0)
	right, rightOK := collection.ThreadAt(1)
	if err == nil || collection.ThreadCount() != 2 || !leftOK || !rightOK || !left.IdentityConflicted() || !right.IdentityConflicted() ||
		collection.Counts().ConflictedThreads != 2 || !collectionHasThreadIssue(collection, ThreadIssueThreadIdentityConflict) {
		t.Fatalf("threads=%d conflicts=%d issues=%v err=%v", collection.ThreadCount(), collection.Counts().ConflictedThreads, collection.Issues(), err)
	}
}

func TestCollectReviewThreadsCommentIdentityAcrossThreadsConflicts(t *testing.T) {
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		shared := testThreadComment("comment-shared", "7", "null")
		return successResponse(request, testOuterThreadPage([]string{
			testThreadNode("thread-A", testCommentsConnection([]string{shared}, false, "null")),
			testThreadNode("thread-B", testCommentsConnection([]string{shared}, false, "null")),
		}, false, "null", "PR_node", testHeadSHA, "")), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	first, _ := collection.CommentAt(0)
	second, _ := collection.CommentAt(1)
	if err == nil || collection.CommentCount() != 2 || first.ThreadIndex() == second.ThreadIndex() ||
		!first.IdentityConflicted() || !second.IdentityConflicted() || collection.Counts().ConflictedComments != 2 {
		t.Fatalf("comments=%d first=%+v second=%+v counts=%+v issues=%v err=%v", collection.CommentCount(), first, second, collection.Counts(), collection.Issues(), err)
	}
}

func TestCollectReviewThreadsContinuesAfterRecoverableNestedFailure(t *testing.T) {
	var nestedThreads []string
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		var envelope struct {
			Query     string                     `json:"query"`
			Variables map[string]json.RawMessage `json:"variables"`
		}
		if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.Query == reviewThreadsQuery {
			return successResponse(request, testOuterThreadPage([]string{
				testThreadNode("thread-A", testCommentsConnection(nil, true, `"cursor-A"`)),
				testThreadNode("thread-B", testCommentsConnection(nil, true, `"cursor-B"`)),
			}, false, "null", "PR_node", testHeadSHA, "")), nil
		}
		var threadID string
		if err := json.Unmarshal(envelope.Variables["threadID"], &threadID); err != nil {
			t.Fatal(err)
		}
		nestedThreads = append(nestedThreads, threadID)
		if threadID == "thread-A" {
			return successResponse(request, []byte(`{malformed`)), nil
		}
		return successResponse(request, testNestedThreadPage(threadID, []string{
			testThreadComment("reply-B", "2", `{"id":"root-B"}`),
		}, false, "null")), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || collection.Coverage() != ThreadCollectionPartial || collection.NestedCoverage(0) != ThreadEnumerationPartial ||
		collection.NestedCoverage(1) != ThreadEnumerationComplete || collection.CommentCount() != 1 ||
		strings.Join(nestedThreads, ",") != "thread-A,thread-B" {
		t.Fatalf("coverage=%q nested=%q/%q comments=%d calls=%v issues=%v err=%v", collection.Coverage(), collection.NestedCoverage(0), collection.NestedCoverage(1), collection.CommentCount(), nestedThreads, collection.Issues(), err)
	}
}

func TestCollectReviewThreadsPreservesPRAndCommentIdentityConflicts(t *testing.T) {
	requestNumber := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requestNumber++
		if requestNumber == 1 {
			return successResponse(request, testOuterThreadPage([]string{
				testThreadNode("thread-A", testCommentsConnection([]string{
					testThreadComment("comment-A", "1", "null"),
				}, true, `"nested"`)),
			}, true, `"outer"`, "PR_node", testHeadSHA, "")), nil
		}
		if requestNumber == 2 {
			return successResponse(request, testNestedThreadPage("thread-A", []string{
				testThreadComment("comment-A", "2", "null"),
			}, false, "null")), nil
		}
		return successResponse(request, testOuterThreadPage([]string{
			testThreadNode("thread-A", testCommentsConnection([]string{
				testThreadComment("comment-A", "1", "null"),
			}, false, "null")),
		}, false, "null", "PR_other", testOwnerSHA, "")), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || collection.Coverage() != ThreadCollectionPartial || collection.Counts().ConflictedComments != 2 ||
		collection.CommentCount() != 2 || collection.PRObservationCount() != 2 ||
		!collectionHasThreadIssue(collection, ThreadIssueCommentIdentityConflict) ||
		!collectionHasThreadIssue(collection, ThreadIssuePullRequestIDConflict) ||
		!collectionHasThreadIssue(collection, ThreadIssueHeadConflict) {
		t.Fatalf("coverage=%q counts=%+v comments=%d PR observations=%d issues=%v err=%v", collection.Coverage(), collection.Counts(), collection.CommentCount(), collection.PRObservationCount(), collection.Issues(), err)
	}
	left, _ := collection.CommentAt(0)
	right, _ := collection.CommentAt(1)
	if !left.IdentityConflicted() || !right.IdentityConflicted() {
		t.Fatalf("comment conflicts left=%t right=%t", left.IdentityConflicted(), right.IdentityConflicted())
	}
	for index := 0; index < collection.PRObservationCount(); index++ {
		observation, _ := collection.PRObservationAt(index)
		if !observation.IdentityConflict() || !observation.HeadConflict() {
			t.Fatalf("PR observation %d conflicts id=%t head=%t", index, observation.IdentityConflict(), observation.HeadConflict())
		}
	}
}

func TestCollectReviewThreadsRejectsUnadmittedPRNodeIdentity(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func([]byte) []byte
		wantState ThreadFieldState
		wantIssue ThreadIssueKind
	}{
		{
			name: "missing id",
			mutate: func(body []byte) []byte {
				return []byte(strings.Replace(string(body), `"id":"PR_node",`, "", 1))
			},
			wantState: ThreadFieldMissing,
			wantIssue: ThreadIssuePullRequestIDUnavailable,
		},
		{
			name: "malformed id",
			mutate: func(body []byte) []byte {
				return []byte(strings.Replace(string(body), `"id":"PR_node"`, `"id":123`, 1))
			},
			wantState: ThreadFieldInvalid,
			wantIssue: ThreadIssueInvalidPullRequestID,
		},
		{
			name: "error affected id",
			mutate: func(body []byte) []byte {
				return append(body[:len(body)-1], []byte(`,"errors":[{"path":["repository","pullRequest","id"]}]}`)...)
			},
			wantState: ThreadFieldError,
			wantIssue: ThreadIssuePullRequestIDUnavailable,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			body := testOuterThreadPage([]string{
				testThreadNode("thread-unadmitted", testCommentsConnection([]string{
					testThreadComment("comment-unadmitted", "1", "null"),
				}, false, "null")),
			}, true, `"outer-next"`, "PR_node", testHeadSHA, "")
			body = test.mutate(body)
			client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				requests++
				return successResponse(request, body), nil
			})
			source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
			if err != nil {
				t.Fatal(err)
			}
			collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
			if collection == nil {
				t.Fatal("collection is nil")
			}
			defer collection.Release()
			observation, ok := collection.PRObservationAt(0)
			if err == nil || requests != 1 || collection.Coverage() != ThreadCollectionPartial ||
				collection.ThreadCount() != 0 || collection.CommentCount() != 0 || collection.OuterCoverage() != ThreadEnumerationPartial ||
				!ok || observation.NodeID().State() != test.wantState || !collectionHasThreadIssue(collection, test.wantIssue) {
				t.Fatalf("requests=%d coverage=%q outer=%q threads=%d comments=%d pr=%+v issues=%v err=%v", requests,
					collection.Coverage(), collection.OuterCoverage(), collection.ThreadCount(), collection.CommentCount(), observation,
					collection.Issues(), err)
			}
		})
	}
}

func TestCollectReviewThreadsPRProvenanceReservationFailureStopsAcquisition(t *testing.T) {
	budget := testBudget(t)
	identity := testPublicPRIdentity(t)
	probe, err := newReviewThreadsCollection(identity, fixedCommentClock(), budget.RetainedPayloads())
	if err != nil {
		t.Fatal(err)
	}
	baseBytes := probe.state.lease.Size()
	probeRetention := threadRetention{}
	if !reserveThreadSlice(probe.state, &probe.state.prObservations, 1, &probeRetention.prBytes) {
		t.Fatal("could not measure PR observation slice reservation")
	}
	prSliceBytes := probe.state.lease.Size() - baseBytes
	probe.Release()
	if budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("probe lease was not released: used=%d", budget.RetainedPayloads().Used())
	}

	body := testOuterThreadPage([]string{`{"id":"thread-unadmitted"}`}, true, `"outer-cursor"`, "PR_node", testHeadSHA, "")
	pageBytes, ok := threadPageEvidenceReservationSize(len(body), true)
	if !ok {
		t.Fatal("could not compute pending page reservation")
	}
	prStringBytes := int64(len("PR_node") + len(testHeadSHA))
	if int64(len(body)) >= prSliceBytes+prStringBytes {
		t.Fatalf("fixture body=%d can cover PR admission=%d; reduce fixture size", len(body), prSliceBytes+prStringBytes)
	}
	var competitor *PayloadLease
	requests := 0
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requests++
		if requests != 1 {
			t.Fatalf("unexpected additional acquisition request %d", requests)
		}
		used := budget.RetainedPayloads().Used()
		remaining := retainedPayloadLimit - used - int64(len(body)) - pageBytes
		if remaining <= 0 {
			t.Fatalf("test did not leave room for payload/page reservation: remaining=%d", remaining)
		}
		var reserveErr error
		competitor, reserveErr = budget.RetainedPayloads().Reserve(remaining)
		if reserveErr != nil {
			t.Fatalf("reserve competing lease: %v", reserveErr)
		}
		return successResponse(request, body), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, collectErr := source.CollectReviewThreads(context.Background(), identity)
	if collection == nil {
		t.Fatal("collection is nil")
	}
	if competitor == nil {
		collection.Release()
		t.Fatal("competing lease was not established")
	}
	defer competitor.Release()
	if collectErr == nil || requests != 1 || collection.Coverage() != ThreadCollectionPartial ||
		collection.OuterCoverage() != ThreadEnumerationPartial || collection.Counts().RawThreadElements != 0 ||
		collection.ThreadCount() != 0 || collection.CommentCount() != 0 || collection.PRObservationCount() != 0 {
		counts := collection.Counts()
		coverage, outerCoverage := collection.Coverage(), collection.OuterCoverage()
		threadCount, commentCount, prCount := collection.ThreadCount(), collection.CommentCount(), collection.PRObservationCount()
		issues := collection.Issues()
		collection.Release()
		t.Fatalf("requests=%d coverage=%q outer=%q counts=%+v threads=%d comments=%d PRs=%d issues=%v err=%v", requests,
			coverage, outerCoverage, counts, threadCount, commentCount, prCount, issues, collectErr)
	}
	resourceIssue := false
	for _, issue := range collection.Issues() {
		if issue.Kind() == ThreadIssueResourceLimit && issue.Scope() == ThreadIssueScopePR &&
			issue.FailureClass() == ErrorResourceLimit {
			resourceIssue = true
			break
		}
	}
	if !resourceIssue {
		collection.Release()
		t.Fatalf("missing typed PR provenance resource issue: %v", collection.Issues())
	}
	collection.Release()
	if budget.RetainedPayloads().Used() != competitor.Size() {
		t.Fatalf("collection release changed competing lease: used=%d competitor=%d", budget.RetainedPayloads().Used(), competitor.Size())
	}
	competitor.Release()
	if budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("retained bytes after all releases=%d", budget.RetainedPayloads().Used())
	}
}

func TestCollectReviewThreadsPRNodeConflictQuarantinesCurrentPage(t *testing.T) {
	requests := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requests++
		if requests == 1 {
			return successResponse(request, testOuterThreadPage([]string{
				testThreadNode("thread-first", testCommentsConnection([]string{
					testThreadComment("comment-first", "1", "null"),
				}, false, "null")),
			}, true, `"outer-next"`, "PR_node", testHeadSHA, "")), nil
		}
		if requests == 2 {
			return successResponse(request, testOuterThreadPage([]string{
				testThreadNode("thread-untrusted", testCommentsConnection([]string{
					testThreadComment("comment-untrusted", "2", "null"),
				}, false, "null")),
			}, true, `"must-not-request"`, "PR_other", testOwnerSHA, "")), nil
		}
		t.Fatalf("unexpected request %d", requests)
		return nil, nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || requests != 2 || collection.Coverage() != ThreadCollectionPartial ||
		collection.OuterCoverage() != ThreadEnumerationPartial || collection.ThreadCount() != 1 || collection.CommentCount() != 1 ||
		collection.PRObservationCount() != 2 || !collectionHasThreadIssue(collection, ThreadIssuePullRequestIDConflict) {
		t.Fatalf("requests=%d coverage=%q outer=%q threads=%d comments=%d PRs=%d issues=%v err=%v", requests,
			collection.Coverage(), collection.OuterCoverage(), collection.ThreadCount(), collection.CommentCount(),
			collection.PRObservationCount(), collection.Issues(), err)
	}
	thread, _ := collection.ThreadAt(0)
	comment, _ := collection.CommentAt(0)
	if id, ok := thread.NodeID().Value(); !ok || id != "thread-first" {
		t.Fatalf("retained thread id=%q valid=%t", id, ok)
	}
	if id, ok := comment.NodeID().Value(); !ok || id != "comment-first" {
		t.Fatalf("retained comment id=%q valid=%t", id, ok)
	}
	for index := 0; index < collection.PRObservationCount(); index++ {
		observation, _ := collection.PRObservationAt(index)
		if !observation.IdentityConflict() {
			t.Fatalf("PR observation %d was not marked conflicted", index)
		}
	}
}

func TestCollectReviewThreadsHeadMismatchPreservesSourceObservations(t *testing.T) {
	requests := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requests++
		return successResponse(request, testOuterThreadPage([]string{
			testThreadNode("thread-A", testCommentsConnection([]string{
				testThreadComment("comment-A", "1", "null"),
			}, false, "null")),
		}, false, "null", "PR_node", testOwnerSHA, "")), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || requests != 1 || collection.ThreadCount() != 1 || collection.CommentCount() != 1 ||
		collection.Coverage() != ThreadCollectionPartial || !collectionHasThreadIssue(collection, ThreadIssueHeadMismatch) {
		t.Fatalf("requests=%d coverage=%q threads=%d comments=%d issues=%v err=%v", requests,
			collection.Coverage(), collection.ThreadCount(), collection.CommentCount(), collection.Issues(), err)
	}
	prObservation, ok := collection.PRObservationAt(0)
	if !ok || !prObservation.HeadConflict() {
		t.Fatalf("head observation missing conflict: %+v", prObservation)
	}
	if head, valid := prObservation.HeadSHA().Value(); !valid || head.String() != testOwnerSHA {
		t.Fatalf("GraphQL head=%q valid=%t", head.String(), valid)
	}
}

func TestCollectReviewThreadsFatalGraphQLAccessReleasesEvidence(t *testing.T) {
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		return successResponse(request, []byte(`{"data":null,"errors":[{"message":"private canary","extensions":{"code":"FORBIDDEN"}}]}`)), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	if err == nil || collection.Coverage() != ThreadCollectionFatal || collection.ThreadCount() != 0 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("coverage=%q threads=%d retainedBytes=%d err=%v", collection.Coverage(), collection.ThreadCount(), budget.RetainedPayloads().Used(), err)
	}
	if strings.Contains(err.Error(), "private canary") || fmt.Sprintf("%#v", collection) != "ReviewThreadsCollection(<retained evidence>)" {
		t.Fatalf("diagnostic exposed upstream data: err=%v collection=%#v", err, collection)
	}
	collection.Release()
}

func TestCollectReviewThreadsFatalNestedAccessClearsEarlierObservations(t *testing.T) {
	requests := 0
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requests++
		if requests == 1 {
			return successResponse(request, testOuterThreadPage([]string{
				testThreadNode("thread-A", testCommentsConnection([]string{
					testThreadComment("comment-root", "1", "null"),
				}, true, `"next"`)),
			}, false, "null", "PR_node", testHeadSHA, "")), nil
		}
		return successResponse(request, []byte(`{"data":{"node":null},"errors":[{"message":"private nested canary","path":["node"],"extensions":{"code":"FORBIDDEN"}}]}`)), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	if err == nil || requests != 2 || collection.Coverage() != ThreadCollectionFatal || collection.ThreadCount() != 0 ||
		collection.CommentCount() != 0 || budget.RetainedPayloads().Used() != 0 || !collectionHasThreadIssue(collection, ThreadIssuePermissionDenied) {
		t.Fatalf("requests=%d coverage=%q threads=%d comments=%d bytes=%d issues=%v err=%v", requests, collection.Coverage(), collection.ThreadCount(), collection.CommentCount(), budget.RetainedPayloads().Used(), collection.Issues(), err)
	}
}

func TestCollectReviewThreadsNestedRepeatedCursorPreservesObservedPage(t *testing.T) {
	nestedCalls := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		var envelope struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.Query == reviewThreadsQuery {
			return successResponse(request, testOuterThreadPage([]string{
				testThreadNode("thread-A", testCommentsConnection(nil, true, `"repeat"`)),
			}, false, "null", "PR_node", testHeadSHA, "")), nil
		}
		nestedCalls++
		return successResponse(request, testNestedThreadPage("thread-A", []string{
			testThreadComment("comment-A", "1", "null"),
		}, true, `"repeat"`)), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || nestedCalls != 1 || collection.CommentCount() != 1 ||
		collection.NestedCoverage(0) != ThreadEnumerationPartial || !collectionHasThreadIssue(collection, ThreadIssueRepeatedCursor) {
		t.Fatalf("calls=%d comments=%d nested=%q issues=%v err=%v", nestedCalls, collection.CommentCount(), collection.NestedCoverage(0), collection.Issues(), err)
	}
}

func TestReplyToObjectWithNullIDDoesNotEstablishRoot(t *testing.T) {
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return successResponse(request, testOuterThreadPage([]string{
			testThreadNode("thread-A", testCommentsConnection([]string{
				testThreadComment("comment-A", "1", `{"id":null}`),
			}, false, "null")),
		}, false, "null", "PR_node", testHeadSHA, "")), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	comment, ok := collection.CommentAt(0)
	if !ok || comment.ReplyToNodeID().State() != ThreadFieldInvalid || collection.Counts().KnownRoots != 0 ||
		collection.Counts().UnknownRelationships != 1 || err == nil {
		t.Fatalf("ok=%t replyState=%q counts=%+v err=%v", ok, comment.ReplyToNodeID().State(), collection.Counts(), err)
	}
}

func TestGraphQLDatabaseIDUsesExactBoundedDecimalParsing(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		wantState ThreadFieldState
		wantValue string
	}{
		{name: "uint64 maximum", raw: `18446744073709551615`, wantState: ThreadFieldValid, wantValue: "18446744073709551615"},
		{name: "uint64 overflow", raw: `18446744073709551616`, wantState: ThreadFieldInvalid},
		{name: "fraction", raw: `1.5`, wantState: ThreadFieldInvalid},
		{name: "negative", raw: `-1`, wantState: ThreadFieldInvalid},
		{name: "exponent", raw: `1e3`, wantState: ThreadFieldInvalid},
		{name: "quoted string", raw: `"123"`, wantState: ThreadFieldInvalid},
		{name: "null", raw: `null`, wantState: ThreadFieldNull},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			inputState := ThreadFieldValid
			if test.wantState == ThreadFieldNull {
				inputState = ThreadFieldNull
			}
			field := decodeGraphQLDatabaseID(graphqlJSONField{state: inputState, raw: []byte(test.raw)})
			if field.State() != test.wantState {
				t.Fatalf("state=%q, want %q", field.State(), test.wantState)
			}
			if value, known := field.Value(); known != (test.wantState == ThreadFieldValid) || known && value != test.wantValue {
				t.Fatalf("value=%q known=%t", value, known)
			}
		})
	}
}

func TestCollectReviewThreadsPreservesUnicodeAndUnsupportedAnchorObservations(t *testing.T) {
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		node := `{"id":"thread-A","isResolved":false,"isOutdated":false,"path":"src/雪-�.go","subjectType":"FUTURE_KIND","diffSide":"CENTER","startDiffSide":false,"originalLine":null,"originalStartLine":null,"comments":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":null}}}`
		return successResponse(request, testOuterThreadPage([]string{node}, false, "null", "PR_node", testHeadSHA, "")), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	thread, ok := collection.ThreadAt(0)
	path, pathValid := thread.Path().Value()
	subject, subjectObserved := thread.SubjectType().ObservedValue()
	side, sideObserved := thread.DiffSide().ObservedValue()
	if err == nil || collection.Coverage() != ThreadCollectionPartial || !ok || !pathValid || path.String() != "src/雪-�.go" ||
		!subjectObserved || subject != "FUTURE_KIND" || !sideObserved || side != "CENTER" ||
		thread.StartDiffSide().State() != ThreadFieldInvalid || thread.OriginalLine().State() != ThreadFieldNull {
		t.Fatalf("coverage=%q path=%q subject=%q/%t side=%q/%t startSide=%q originalLine=%q err=%v", collection.Coverage(), path.String(), subject, subjectObserved, side, sideObserved, thread.StartDiffSide().State(), thread.OriginalLine().State(), err)
	}
}

func TestCollectReviewThreadsExactThreadCapMayComplete(t *testing.T) {
	requests := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requests++
		var envelope struct {
			Variables map[string]json.RawMessage `json:"variables"`
		}
		if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
			t.Fatal(err)
		}
		wantCursor := ""
		if requests > 1 {
			wantCursor = fmt.Sprintf("outer-%d", requests)
		}
		var cursor string
		if string(envelope.Variables["cursor"]) != "null" {
			if err := json.Unmarshal(envelope.Variables["cursor"], &cursor); err != nil {
				t.Fatal(err)
			}
		}
		if cursor != wantCursor {
			t.Fatalf("request %d cursor=%q, want %q", requests, cursor, wantCursor)
		}
		nodes := make([]string, 50)
		for index := range nodes {
			nodes[index] = testThreadNode(fmt.Sprintf("thread-%03d", (requests-1)*50+index), testCommentsConnection(nil, false, "null"))
		}
		hasNext := requests < 10
		cursorJSON := "null"
		if hasNext {
			cursorJSON = testJSONString(fmt.Sprintf("outer-%d", requests+1))
		}
		return successResponse(request, testOuterThreadPage(nodes, hasNext, cursorJSON, "PR_node", testHeadSHA, "")), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err != nil || requests != 10 || collection.Coverage() != ThreadCollectionComplete ||
		collection.OuterCoverage() != ThreadEnumerationComplete || collection.Counts().RawThreadElements != reviewThreadAcquisitionLimit {
		t.Fatalf("requests=%d coverage=%q outer=%q counts=%+v err=%v", requests, collection.Coverage(), collection.OuterCoverage(), collection.Counts(), err)
	}
}

func TestCollectReviewThreadsDoesNotRequestPastThreadCap(t *testing.T) {
	requests := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requests++
		nodes := make([]string, 50)
		for index := range nodes {
			nodes[index] = testThreadNode(fmt.Sprintf("thread-%03d", (requests-1)*50+index), testCommentsConnection(nil, false, "null"))
		}
		return successResponse(request, testOuterThreadPage(nodes, true,
			testJSONString(fmt.Sprintf("outer-%d", requests+1)), "PR_node", testHeadSHA, "")), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || requests != 10 || collection.Coverage() != ThreadCollectionPartial ||
		collection.OuterCoverage() != ThreadEnumerationPartial || collection.Counts().RawThreadElements != reviewThreadAcquisitionLimit ||
		!collectionHasThreadIssue(collection, ThreadIssueResourceLimit) {
		t.Fatalf("requests=%d coverage=%q outer=%q counts=%+v issues=%v err=%v", requests, collection.Coverage(), collection.OuterCoverage(), collection.Counts(), collection.Issues(), err)
	}
}

func TestCollectReviewThreadsExactCommentCapMayComplete(t *testing.T) {
	nodes := make([]string, 50)
	nextID := 1
	for index := range nodes {
		comments := make([]string, 40)
		for commentIndex := range comments {
			comments[commentIndex] = testThreadComment(fmt.Sprintf("comment-%04d", nextID), fmt.Sprint(nextID), "null")
			nextID++
		}
		nodes[index] = testThreadNode(fmt.Sprintf("thread-%02d", index), testCommentsConnection(comments, false, "null"))
	}
	body := testOuterThreadPage(nodes, false, "null", "PR_node", testHeadSHA, "")
	requests := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requests++
		return successResponse(request, body), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err != nil || requests != 1 || collection.Coverage() != ThreadCollectionComplete ||
		collection.Counts().RawCommentElements != threadCommentAcquisitionLimit || collection.CommentCount() != int(threadCommentAcquisitionLimit) {
		t.Fatalf("requests=%d coverage=%q counts=%+v comments=%d err=%v", requests, collection.Coverage(), collection.Counts(), collection.CommentCount(), err)
	}
}

func TestCollectReviewThreadsLimitPlusOneStopsAtCommentCap(t *testing.T) {
	nodes := make([]string, 50)
	nextID := 1
	for index := range nodes {
		count := 40
		if index == len(nodes)-1 {
			count++
		}
		comments := make([]string, count)
		for commentIndex := range comments {
			comments[commentIndex] = testThreadComment(fmt.Sprintf("comment-%04d", nextID), fmt.Sprint(nextID), "null")
			nextID++
		}
		nodes[index] = testThreadNode(fmt.Sprintf("thread-%02d", index), testCommentsConnection(comments, false, "null"))
	}
	requests := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requests++
		return successResponse(request, testOuterThreadPage(nodes, false, "null", "PR_node", testHeadSHA, "")), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || requests != 1 || collection.Coverage() != ThreadCollectionPartial ||
		collection.Counts().RawCommentElements != threadCommentAcquisitionLimit+1 ||
		collection.CommentCount() != int(threadCommentAcquisitionLimit) || !collectionHasThreadIssue(collection, ThreadIssueResourceLimit) {
		t.Fatalf("requests=%d coverage=%q counts=%+v comments=%d issues=%v err=%v", requests, collection.Coverage(), collection.Counts(), collection.CommentCount(), collection.Issues(), err)
	}
}

func TestReviewThreadsCollectionReleaseIsIdempotent(t *testing.T) {
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		return successResponse(request, testOuterThreadPage([]string{
			testThreadNode("thread-A", testCommentsConnection([]string{testThreadComment("comment-A", "1", "null")}, false, "null")),
		}, false, "null", "PR_node", testHeadSHA, "")), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if err != nil {
		t.Fatal(err)
	}
	if budget.RetainedPayloads().Used() == 0 {
		t.Fatal("collection did not retain budgeted evidence")
	}
	collection.Release()
	collection.Release()
	if budget.RetainedPayloads().Used() != 0 || collection.ThreadCount() != 0 || collection.CommentCount() != 0 || collection.Counts().RetainedThreads != 0 {
		t.Fatalf("released collection retained data or bytes: threads=%d comments=%d counts=%+v bytes=%d", collection.ThreadCount(), collection.CommentCount(), collection.Counts(), budget.RetainedPayloads().Used())
	}
}

func TestCollectReviewThreadsCancellationBeforeRequestDoesNotCallTransport(t *testing.T) {
	requests := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requests++
		return successResponse(request, testOuterThreadPage(nil, false, "null", "PR_node", testHeadSHA, "")), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	collection, err := source.CollectReviewThreads(ctx, testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || requests != 0 || collection.Coverage() != ThreadCollectionPartial ||
		collection.OuterCoverage() != ThreadEnumerationPartial || !collectionHasThreadIssue(collection, ThreadIssueCanceled) {
		t.Fatalf("requests=%d coverage=%q outer=%q issues=%v err=%v", requests, collection.Coverage(), collection.OuterCoverage(), collection.Issues(), err)
	}
}

func TestCollectReviewThreadsCancellationAtOuterContinuationPreservesEarlierPage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	requests := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requests++
		if requests == 1 {
			return successResponse(request, testOuterThreadPage([]string{
				testThreadNode("thread-A", testCommentsConnection(nil, false, "null")),
			}, true, `"outer-next"`, "PR_node", testHeadSHA, "")), nil
		}
		cancel()
		return nil, context.Canceled
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(ctx, testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || requests != 2 || collection.Coverage() != ThreadCollectionPartial || collection.ThreadCount() != 1 ||
		!collectionHasThreadIssue(collection, ThreadIssueCanceled) {
		t.Fatalf("requests=%d coverage=%q threads=%d issues=%v err=%v", requests, collection.Coverage(), collection.ThreadCount(), collection.Issues(), err)
	}
}

func TestCollectReviewThreadsCancellationDuringNestedRequestPreservesInitialComments(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	requests := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requests++
		var envelope struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.Query == reviewThreadsQuery {
			return successResponse(request, testOuterThreadPage([]string{
				testThreadNode("thread-A", testCommentsConnection([]string{
					testThreadComment("comment-root", "1", "null"),
				}, true, `"nested-next"`)),
			}, false, "null", "PR_node", testHeadSHA, "")), nil
		}
		cancel()
		return nil, context.Canceled
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(ctx, testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || requests != 2 || collection.Coverage() != ThreadCollectionPartial || collection.ThreadCount() != 1 ||
		collection.CommentCount() != 1 || collection.NestedCoverage(0) != ThreadEnumerationPartial ||
		!collectionHasThreadIssue(collection, ThreadIssueCanceled) {
		t.Fatalf("requests=%d coverage=%q threads=%d comments=%d nested=%q issues=%v err=%v", requests, collection.Coverage(), collection.ThreadCount(), collection.CommentCount(), collection.NestedCoverage(0), collection.Issues(), err)
	}
}

func TestCollectReviewThreadsRetainedBudgetFailurePreservesUnrelatedLease(t *testing.T) {
	budget := testBudget(t)
	blocker, err := budget.RetainedPayloads().Reserve(retainedPayloadLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Release()
	requests := 0
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requests++
		return successResponse(request, testOuterThreadPage(nil, false, "null", "PR_node", testHeadSHA, "")), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || requests != 0 || collection.Coverage() != ThreadCollectionPartial ||
		!collectionHasThreadIssue(collection, ThreadIssueResourceLimit) || budget.RetainedPayloads().Used() != retainedPayloadLimit {
		t.Fatalf("requests=%d coverage=%q issues=%v bytes=%d err=%v", requests, collection.Coverage(), collection.Issues(), budget.RetainedPayloads().Used(), err)
	}
}

func TestCollectReviewThreadsEmbeddedConnectionErrorsInvalidateAffectedState(t *testing.T) {
	tests := []struct {
		name           string
		connectionPath string
		wantComments   int
	}{
		{
			name:           "hasNextPage",
			connectionPath: `"repository","pullRequest","reviewThreads","nodes",0,"comments","pageInfo","hasNextPage"`,
			wantComments:   1,
		},
		{
			name:           "endCursor",
			connectionPath: `"repository","pullRequest","reviewThreads","nodes",0,"comments","pageInfo","endCursor"`,
			wantComments:   1,
		},
		{
			name:           "comments ancestor",
			connectionPath: `"repository","pullRequest","reviewThreads","nodes",0,"comments"`,
			wantComments:   0,
		},
		{
			name:           "nodes list",
			connectionPath: `"repository","pullRequest","reviewThreads","nodes",0,"comments","nodes"`,
			wantComments:   0,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			body := testOuterThreadPage([]string{
				testThreadNode("thread-A", testCommentsConnection([]string{testThreadComment("comment-A", "1", "null")}, true, `"nested-cursor"`)),
			}, false, "null", "PR_node", testHeadSHA,
				`,"errors":[{"path":[`+test.connectionPath+`]}]`)
			client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				requests++
				if requests == 1 {
					return successResponse(request, body), nil
				}
				return successResponse(request, testNestedThreadPage("thread-A", nil, false, "null")), nil
			})
			source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
			if err != nil {
				t.Fatal(err)
			}
			collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
			if collection == nil {
				t.Fatal("collection is nil")
			}
			defer collection.Release()
			if err == nil || requests != 1 || collection.OuterCoverage() != ThreadEnumerationComplete ||
				collection.NestedCoverage(0) != ThreadEnumerationPartial || collection.CommentCount() != test.wantComments {
				t.Fatalf("requests=%d outer=%q nested=%q comments=%d issues=%v err=%v", requests,
					collection.OuterCoverage(), collection.NestedCoverage(0), collection.CommentCount(), collection.Issues(), err)
			}
			if test.wantComments == 1 {
				comment, ok := collection.CommentAt(0)
				if !ok || comment.NodeID().State() != ThreadFieldValid || comment.ReplyToNodeID().State() != ThreadFieldNull {
					t.Fatalf("independent comment evidence lost: ok=%t id=%q reply=%q", ok, comment.NodeID().State(), comment.ReplyToNodeID().State())
				}
			}
		})
	}
}

func TestCollectReviewThreadsNestedWholeCommentErrorsInvalidateOnlyThatComment(t *testing.T) {
	tests := []struct {
		name   string
		errors string
	}{
		{
			name:   "whole node before field",
			errors: `[{"path":["node","comments","nodes",0]},{"path":["node","comments","nodes",0,"author","login"]}]`,
		},
		{
			name:   "field before whole node",
			errors: `[{"path":["node","comments","nodes",0,"author","login"]},{"path":["node","comments","nodes",0]}]`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				requests++
				if requests == 1 {
					body := testOuterThreadPage([]string{
						testThreadNode("thread-A", testCommentsConnection([]string{testThreadComment("comment-root", "1", "null")}, true, `"nested-cursor"`)),
					}, false, "null", "PR_node", testHeadSHA, "")
					return successResponse(request, body), nil
				}
				body := testNestedThreadPage("thread-A", []string{
					testThreadComment("comment-affected", "2", "null"),
					testThreadComment("comment-sibling", "3", `{"id":"comment-root"}`),
				}, false, "null")
				body = append(body[:len(body)-1], []byte(`,"errors":`+test.errors+`}`)...)
				return successResponse(request, body), nil
			})
			source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
			if err != nil {
				t.Fatal(err)
			}
			collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
			if collection == nil {
				t.Fatal("collection is nil")
			}
			defer collection.Release()
			if err == nil || requests != 2 || collection.NestedCoverage(0) != ThreadEnumerationPartial || collection.CommentCount() != 3 {
				t.Fatalf("requests=%d nested=%q comments=%d issues=%v err=%v", requests, collection.NestedCoverage(0), collection.CommentCount(), collection.Issues(), err)
			}
			affected, _ := collection.CommentAt(1)
			if affected.NodeID().State() != ThreadFieldError || affected.AuthorLogin().State() != ThreadFieldError ||
				affected.CreatedAt().State() != ThreadFieldError || affected.ReplyToNodeID().State() != ThreadFieldError {
				t.Fatalf("whole-comment error preserved evidence: id=%q author=%q created=%q reply=%q", affected.NodeID().State(), affected.AuthorLogin().State(), affected.CreatedAt().State(), affected.ReplyToNodeID().State())
			}
			sibling, _ := collection.CommentAt(2)
			if id, ok := sibling.NodeID().Value(); !ok || id != "comment-sibling" || sibling.AuthorLogin().State() != ThreadFieldValid || sibling.ReplyToNodeID().State() != ThreadFieldValid {
				t.Fatalf("unaffected sibling lost evidence: id=%q author=%q reply=%q", sibling.NodeID().State(), sibling.AuthorLogin().State(), sibling.ReplyToNodeID().State())
			}
		})
	}
}

func TestCollectReviewThreadsIndexedThreadErrorPreservesUnrelatedSibling(t *testing.T) {
	requests := 0
	body := testOuterThreadPage([]string{
		testThreadNode("thread-affected", testCommentsConnection([]string{testThreadComment("comment-hidden", "1", "null")}, true, `"must-not-fetch"`)),
		testThreadNode("thread-sibling", testCommentsConnection([]string{testThreadComment("comment-sibling", "2", "null")}, false, "null")),
	}, false, "null", "PR_node", testHeadSHA,
		`,"errors":[{"path":["repository","pullRequest","reviewThreads","nodes",0]}]`)
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requests++
		return successResponse(request, body), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || requests != 1 || collection.OuterCoverage() != ThreadEnumerationPartial ||
		collection.ThreadCount() != 2 || collection.CommentCount() != 1 ||
		collection.NestedCoverage(0) != ThreadEnumerationPartial || collection.NestedCoverage(1) != ThreadEnumerationComplete {
		t.Fatalf("requests=%d outer=%q threads=%d comments=%d nested=[%q,%q] issues=%v err=%v", requests,
			collection.OuterCoverage(), collection.ThreadCount(), collection.CommentCount(), collection.NestedCoverage(0),
			collection.NestedCoverage(1), collection.Issues(), err)
	}
	affected, _ := collection.ThreadAt(0)
	if affected.NodeID().State() != ThreadFieldError {
		t.Fatalf("affected thread id state=%q", affected.NodeID().State())
	}
	sibling, _ := collection.ThreadAt(1)
	if id, ok := sibling.NodeID().Value(); !ok || id != "thread-sibling" {
		t.Fatalf("sibling thread id=%q state=%q", id, sibling.NodeID().State())
	}
	comment, _ := collection.CommentAt(0)
	if id, ok := comment.NodeID().Value(); !ok || id != "comment-sibling" {
		t.Fatalf("sibling comment id=%q state=%q", id, comment.NodeID().State())
	}
}

func TestCollectReviewThreadsRepeatedLogicalThreadCannotUpgradePartialCoverage(t *testing.T) {
	requests := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requests++
		switch requests {
		case 1:
			return successResponse(request, testOuterThreadPage([]string{
				testThreadNode("thread-A", testCommentsConnection([]string{testThreadComment("comment-root", "1", "null")}, true, `"thread-cursor"`)),
			}, true, `"outer-next"`, "PR_node", testHeadSHA, "")), nil
		case 2:
			return successResponse(request, []byte(`[]`)), nil
		case 3:
			return successResponse(request, testOuterThreadPage([]string{
				testThreadNode("thread-A", testCommentsConnection([]string{testThreadComment("comment-root", "1", "null")}, false, "null")),
			}, false, "null", "PR_node", testHeadSHA, "")), nil
		default:
			t.Fatalf("unexpected request %d", requests)
			return nil, nil
		}
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || requests != 3 || collection.OuterCoverage() != ThreadEnumerationComplete ||
		collection.NestedCoverage(0) != ThreadEnumerationPartial || collection.ThreadCount() != 1 ||
		collection.CommentCount() != 1 || collection.Counts().NestedPagesRequested != 1 {
		t.Fatalf("requests=%d outer=%q nested=%q threads=%d comments=%d counts=%+v issues=%v err=%v", requests,
			collection.OuterCoverage(), collection.NestedCoverage(0), collection.ThreadCount(), collection.CommentCount(),
			collection.Counts(), collection.Issues(), err)
	}
}

func TestCollectReviewThreadsRepeatedEmbeddedConnectionMustBeConsistent(t *testing.T) {
	t.Run("benign exact repeat stays complete", func(t *testing.T) {
		requests := 0
		client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
			requests++
			page := testOuterThreadPage([]string{
				testThreadNode("thread-A", testCommentsConnection([]string{testThreadComment("comment-A", "1", "null")}, false, "null")),
			}, requests == 1, `"outer-next"`, "PR_node", testHeadSHA, "")
			return successResponse(request, page), nil
		})
		source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
		if err != nil {
			t.Fatal(err)
		}
		collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
		if collection == nil {
			t.Fatal("collection is nil")
		}
		defer collection.Release()
		counts := collection.Counts()
		if err != nil || requests != 2 || collection.Coverage() != ThreadCollectionComplete ||
			collection.NestedCoverage(0) != ThreadEnumerationComplete || collection.ThreadCount() != 1 ||
			collection.CommentCount() != 1 || counts.ExactDuplicateThreads != 1 || counts.ExactDuplicateComments != 1 {
			t.Fatalf("requests=%d coverage=%q nested=%q counts=%+v issues=%v err=%v", requests,
				collection.Coverage(), collection.NestedCoverage(0), counts, collection.Issues(), err)
		}
	})

	t.Run("different embedded comments leave nested coverage partial", func(t *testing.T) {
		requests := 0
		client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
			requests++
			commentID := "comment-first"
			if requests == 2 {
				commentID = "comment-second"
			}
			return successResponse(request, testOuterThreadPage([]string{
				testThreadNode("thread-A", testCommentsConnection([]string{testThreadComment(commentID, "1", "null")}, false, "null")),
			}, requests == 1, `"outer-next"`, "PR_node", testHeadSHA, "")), nil
		})
		source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
		if err != nil {
			t.Fatal(err)
		}
		collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
		if collection == nil {
			t.Fatal("collection is nil")
		}
		defer collection.Release()
		if err == nil || requests != 2 || collection.OuterCoverage() != ThreadEnumerationComplete ||
			collection.NestedCoverage(0) != ThreadEnumerationPartial || collection.ThreadCount() != 1 || collection.CommentCount() != 2 {
			t.Fatalf("requests=%d outer=%q nested=%q threads=%d comments=%d issues=%v err=%v", requests,
				collection.OuterCoverage(), collection.NestedCoverage(0), collection.ThreadCount(), collection.CommentCount(),
				collection.Issues(), err)
		}
	})
}

func TestCollectReviewThreadsConflictedThreadRepeatCannotAuthorizeNestedRequest(t *testing.T) {
	requests := 0
	var requestSequence []string
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requests++
		var envelope struct {
			Query     string                     `json:"query"`
			Variables map[string]json.RawMessage `json:"variables"`
		}
		if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
			t.Fatal(err)
		}
		cursor := "null"
		if raw := envelope.Variables["cursor"]; string(raw) != "null" {
			if err := json.Unmarshal(raw, &cursor); err != nil {
				t.Fatal(err)
			}
		}
		requestSequence = append(requestSequence, string(envelope.Query)+":"+cursor)
		if envelope.Query == threadCommentsQuery {
			return successResponse(request, testNestedThreadPage("thread-A", nil, false, "null")), nil
		}
		switch cursor {
		case "null":
			return successResponse(request, testOuterThreadPage([]string{
				testThreadNode("thread-A", testCommentsConnection([]string{testThreadComment("comment-v1", "1", "null")}, false, "null")),
			}, true, `"outer-2"`, "PR_node", testHeadSHA, "")), nil
		case "outer-2":
			node := testThreadNode("thread-A", testCommentsConnection([]string{testThreadComment("comment-v2", "2", "null")}, true, `"nested-cursor"`))
			node = strings.Replace(node, `"isResolved":false`, `"isResolved":true`, 1)
			return successResponse(request, testOuterThreadPage([]string{node}, true, `"outer-3"`, "PR_node", testHeadSHA, "")), nil
		case "outer-3":
			node := testThreadNode("thread-A", testCommentsConnection([]string{testThreadComment("comment-v2", "2", "null")}, true, `"nested-cursor"`))
			node = strings.Replace(node, `"isResolved":false`, `"isResolved":true`, 1)
			return successResponse(request, testOuterThreadPage([]string{node}, false, "null", "PR_node", testHeadSHA, "")), nil
		default:
			t.Fatalf("unexpected query/cursor %q/%q", envelope.Query, cursor)
			return nil, nil
		}
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || requests != 3 || len(requestSequence) != 3 || collection.ThreadCount() != 2 ||
		collection.Counts().NestedPagesRequested != 0 || collection.NestedCoverage(0) != ThreadEnumerationPartial ||
		collection.NestedCoverage(1) != ThreadEnumerationPartial {
		t.Fatalf("requests=%d sequence=%v threads=%d counts=%+v nested=[%q,%q] issues=%v err=%v", requests,
			requestSequence, collection.ThreadCount(), collection.Counts(), collection.NestedCoverage(0),
			collection.NestedCoverage(1), collection.Issues(), err)
	}
	first, _ := collection.ThreadAt(0)
	second, _ := collection.ThreadAt(1)
	if !first.IdentityConflicted() || !second.IdentityConflicted() {
		t.Fatalf("conflict flags first=%t second=%t", first.IdentityConflicted(), second.IdentityConflicted())
	}
}

func TestCollectReviewThreadsLogicalIdentityGroupIsStickyAcrossObservations(t *testing.T) {
	t.Run("missing then known path does not restart failed cursor", func(t *testing.T) {
		budget := testBudget(t)
		unrelated, err := budget.RetainedPayloads().Reserve(19)
		if err != nil {
			t.Fatal(err)
		}
		requests := 0
		var sequence []string
		client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
			requests++
			var envelope struct {
				Query     string                     `json:"query"`
				Variables map[string]json.RawMessage `json:"variables"`
			}
			if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
				t.Fatal(err)
			}
			cursor := "null"
			if raw := envelope.Variables["cursor"]; string(raw) != "null" {
				if err := json.Unmarshal(raw, &cursor); err != nil {
					t.Fatal(err)
				}
			}
			if envelope.Query == reviewThreadsQuery {
				sequence = append(sequence, "outer:"+cursor)
				node := testThreadNode("thread-A", testCommentsConnection([]string{
					testThreadComment("comment-root", "1", "null"),
				}, true, `"thread-cursor"`))
				if cursor == "null" {
					node = strings.Replace(node, `"path":"src/test.go",`, "", 1)
				}
				return successResponse(request, testOuterThreadPage([]string{node}, cursor == "null", `"outer-next"`,
					"PR_node", testHeadSHA, "")), nil
			}
			sequence = append(sequence, "nested:"+cursor)
			if cursor != "thread-cursor" {
				t.Fatalf("nested cursor=%q", cursor)
			}
			// A syntactically valid but wrong-shaped envelope is a recoverable
			// nested failure. The later metadata enrichment must not retry C1.
			return successResponse(request, []byte(`[]`)), nil
		})
		source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
		if err != nil {
			t.Fatal(err)
		}
		collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
		if collection == nil {
			t.Fatal("collection is nil")
		}
		defer collection.Release()
		if err == nil || requests != 3 || strings.Join(sequence, ",") != "outer:null,nested:thread-cursor,outer:outer-next" ||
			collection.ThreadCount() != 2 || collection.NestedCoverage(0) != ThreadEnumerationPartial ||
			collection.NestedCoverage(1) != ThreadEnumerationPartial || collection.Counts().NestedPagesRequested != 1 {
			t.Fatalf("requests=%d sequence=%v threads=%d nested=[%q,%q] counts=%+v issues=%v err=%v", requests,
				sequence, collection.ThreadCount(), collection.NestedCoverage(0), collection.NestedCoverage(1),
				collection.Counts(), collection.Issues(), err)
		}
		first, _ := collection.ThreadAt(0)
		second, _ := collection.ThreadAt(1)
		if first.Path().State() != ThreadFieldMissing || second.Path().State() != ThreadFieldValid {
			t.Fatalf("retained path states=[%q,%q]", first.Path().State(), second.Path().State())
		}
		collection.Release()
		if used := budget.RetainedPayloads().Used(); used != 19 {
			t.Fatalf("owned lease release left %d bytes, want unrelated 19-byte lease", used)
		}
		unrelated.Release()
		if used := budget.RetainedPayloads().Used(); used != 0 {
			t.Fatalf("unrelated lease release left %d bytes", used)
		}
	})

	t.Run("error-affected metadata followed by valid metadata shares unresolved group state", func(t *testing.T) {
		budget := testBudget(t)
		unrelated, err := budget.RetainedPayloads().Reserve(13)
		if err != nil {
			t.Fatal(err)
		}
		defer unrelated.Release()
		requests := 0
		var sequence []string
		client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
			requests++
			var envelope struct {
				Query     string                     `json:"query"`
				Variables map[string]json.RawMessage `json:"variables"`
			}
			if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
				t.Fatal(err)
			}
			cursor := "null"
			if raw := envelope.Variables["cursor"]; string(raw) != "null" {
				if err := json.Unmarshal(raw, &cursor); err != nil {
					t.Fatal(err)
				}
			}
			if envelope.Query == threadCommentsQuery {
				sequence = append(sequence, "nested:"+cursor)
				return successResponse(request, []byte(`[]`)), nil
			}
			sequence = append(sequence, "outer:"+cursor)
			node := testThreadNode("thread-A", testCommentsConnection([]string{
				testThreadComment("comment-root", "1", "null"),
			}, true, `"thread-cursor"`))
			extra := ""
			if cursor == "null" {
				extra = `,"errors":[{"path":["repository","pullRequest","reviewThreads","nodes",0,"path"],"extensions":{"code":"FIELD_UNAVAILABLE"}}]`
			}
			return successResponse(request, testOuterThreadPage([]string{node}, cursor == "null", `"outer-next"`,
				"PR_node", testHeadSHA, extra)), nil
		})
		source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
		if err != nil {
			t.Fatal(err)
		}
		collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
		if collection == nil {
			t.Fatal("collection is nil")
		}
		defer collection.Release()
		if err == nil || requests != 3 || strings.Join(sequence, ",") != "outer:null,nested:thread-cursor,outer:outer-next" ||
			collection.ThreadCount() != 2 || collection.Counts().NestedPagesRequested != 1 ||
			collection.Counts().NestedPagesDecoded != 0 || collection.Counts().ConflictedThreads != 0 ||
			collection.NestedCoverage(0) != ThreadEnumerationPartial || collection.NestedCoverage(1) != ThreadEnumerationPartial {
			t.Fatalf("requests=%d sequence=%v threads=%d counts=%+v nested=[%q,%q] issues=%v err=%v", requests,
				sequence, collection.ThreadCount(), collection.Counts(), collection.NestedCoverage(0),
				collection.NestedCoverage(1), collection.Issues(), err)
		}
		first, _ := collection.ThreadAt(0)
		second, _ := collection.ThreadAt(1)
		if first.Path().State() != ThreadFieldError || second.Path().State() != ThreadFieldValid {
			t.Fatalf("retained path states=[%q,%q]", first.Path().State(), second.Path().State())
		}
		collection.Release()
		if used := budget.RetainedPayloads().Used(); used != 13 {
			t.Fatalf("owned lease release left %d bytes, want unrelated 13-byte lease", used)
		}
		unrelated.Release()
		if used := budget.RetainedPayloads().Used(); used != 0 {
			t.Fatalf("unrelated lease release left %d bytes", used)
		}
	})

	t.Run("recoverable nested gap stays partial after compatible terminal observation", func(t *testing.T) {
		budget := testBudget(t)
		unrelated, err := budget.RetainedPayloads().Reserve(17)
		if err != nil {
			t.Fatal(err)
		}
		defer unrelated.Release()
		requests := 0
		var sequence []string
		client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
			requests++
			var envelope struct {
				Query     string                     `json:"query"`
				Variables map[string]json.RawMessage `json:"variables"`
			}
			if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
				t.Fatal(err)
			}
			cursor := "null"
			if raw := envelope.Variables["cursor"]; string(raw) != "null" {
				if err := json.Unmarshal(raw, &cursor); err != nil {
					t.Fatal(err)
				}
			}
			if envelope.Query == threadCommentsQuery {
				sequence = append(sequence, "nested:"+cursor)
				return successResponse(request, []byte(`[]`)), nil
			}
			sequence = append(sequence, "outer:"+cursor)
			var node string
			if cursor == "null" {
				node = testThreadNode("thread-A", testCommentsConnection([]string{
					testThreadComment("comment-root", "1", "null"),
				}, true, `"thread-cursor"`))
			} else {
				node = testThreadNode("thread-A", testCommentsConnection([]string{
					testThreadComment("comment-root", "1", "null"),
				}, false, "null"))
				// Missing isResolved is compatible with the earlier known value,
				// while the terminal connection shape is a distinct observation.
				node = strings.Replace(node, `"isResolved":false,`, "", 1)
			}
			return successResponse(request, testOuterThreadPage([]string{node}, cursor == "null", `"outer-next"`,
				"PR_node", testHeadSHA, "")), nil
		})
		source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
		if err != nil {
			t.Fatal(err)
		}
		collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
		if collection == nil {
			t.Fatal("collection is nil")
		}
		defer collection.Release()
		if err == nil || requests != 3 || strings.Join(sequence, ",") != "outer:null,nested:thread-cursor,outer:outer-next" ||
			collection.ThreadCount() != 2 || collection.CommentCount() != 1 || collection.Counts().NestedPagesRequested != 1 ||
			collection.Counts().NestedPagesDecoded != 0 || collection.Counts().ExactDuplicateComments != 1 ||
			collection.Counts().ConflictedThreads != 0 || collection.Counts().CompleteNestedConnections != 0 ||
			collection.Counts().IncompleteNestedConnections != 1 || collection.NestedCoverage(0) != ThreadEnumerationPartial ||
			collection.NestedCoverage(1) != ThreadEnumerationPartial || !collectionHasThreadIssue(collection, ThreadIssueNestedIncomplete) {
			t.Fatalf("requests=%d sequence=%v threads=%d comments=%d counts=%+v nested=[%q,%q] issues=%v err=%v", requests,
				sequence, collection.ThreadCount(), collection.CommentCount(), collection.Counts(), collection.NestedCoverage(0),
				collection.NestedCoverage(1), collection.Issues(), err)
		}
		first, _ := collection.ThreadAt(0)
		second, _ := collection.ThreadAt(1)
		if first.IsResolved().State() != ThreadFieldValid || second.IsResolved().State() != ThreadFieldMissing {
			t.Fatalf("retained resolved states=[%q,%q]", first.IsResolved().State(), second.IsResolved().State())
		}
		collection.Release()
		if used := budget.RetainedPayloads().Used(); used != 17 {
			t.Fatalf("owned lease release left %d bytes, want unrelated 17-byte lease", used)
		}
		unrelated.Release()
		if used := budget.RetainedPayloads().Used(); used != 0 {
			t.Fatalf("unrelated lease release left %d bytes", used)
		}
	})

	t.Run("false true then missing flag cannot escape conflict", func(t *testing.T) {
		requests := 0
		client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
			requests++
			var envelope struct {
				Query     string                     `json:"query"`
				Variables map[string]json.RawMessage `json:"variables"`
			}
			if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
				t.Fatal(err)
			}
			if envelope.Query != reviewThreadsQuery {
				return successResponse(request, []byte(`[]`)), nil
			}
			cursor := "null"
			if raw := envelope.Variables["cursor"]; string(raw) != "null" {
				if err := json.Unmarshal(raw, &cursor); err != nil {
					t.Fatal(err)
				}
			}
			var node string
			switch cursor {
			case "null":
				node = testThreadNode("thread-A", testCommentsConnection(nil, false, "null"))
			case "outer-2":
				node = strings.Replace(testThreadNode("thread-A", testCommentsConnection(nil, true, `"forbidden-cursor"`)),
					`"isResolved":false,`, `"isResolved":true,`, 1)
			case "outer-3":
				node = strings.Replace(testThreadNode("thread-A", testCommentsConnection(nil, true, `"forbidden-cursor"`)),
					`"isResolved":false,`, "", 1)
			default:
				t.Fatalf("unexpected outer cursor %q", cursor)
			}
			return successResponse(request, testOuterThreadPage([]string{node}, cursor != "outer-3", `"outer-`+map[bool]string{true: "2", false: "3"}[cursor == "null"]+`"`, "PR_node", testHeadSHA, "")), nil
		})
		source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
		if err != nil {
			t.Fatal(err)
		}
		collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
		if collection == nil {
			t.Fatal("collection is nil")
		}
		if err == nil || requests != 3 || collection.ThreadCount() != 3 || collection.Counts().NestedPagesRequested != 0 ||
			collection.Counts().ConflictedThreads != 3 {
			t.Fatalf("requests=%d threads=%d counts=%+v issues=%v err=%v", requests, collection.ThreadCount(),
				collection.Counts(), collection.Issues(), err)
		}
		for index := 0; index < collection.ThreadCount(); index++ {
			thread, _ := collection.ThreadAt(index)
			if !thread.IdentityConflicted() || collection.NestedCoverage(index) != ThreadEnumerationPartial {
				t.Fatalf("thread %d conflict=%t nested=%q", index, thread.IdentityConflicted(), collection.NestedCoverage(index))
			}
		}
	})

	t.Run("nested enrichment and repeated outer observation share connection state", func(t *testing.T) {
		requests := 0
		var sequence []string
		client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
			requests++
			var envelope struct {
				Query     string                     `json:"query"`
				Variables map[string]json.RawMessage `json:"variables"`
			}
			if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
				t.Fatal(err)
			}
			cursor := "null"
			if raw := envelope.Variables["cursor"]; string(raw) != "null" {
				if err := json.Unmarshal(raw, &cursor); err != nil {
					t.Fatal(err)
				}
			}
			if envelope.Query == threadCommentsQuery {
				sequence = append(sequence, "nested:"+cursor)
				return successResponse(request, testNestedThreadPage("thread-A", []string{
					testThreadComment("comment-reply", "2", `{"id":"comment-root"}`),
				}, false, "null")), nil
			}
			sequence = append(sequence, "outer:"+cursor)
			node := testThreadNode("thread-A", testCommentsConnection([]string{
				testThreadComment("comment-root", "1", "null"),
			}, true, `"thread-cursor"`))
			node = strings.Replace(node, `"path":"src/test.go",`, "", 1)
			return successResponse(request, testOuterThreadPage([]string{node}, cursor == "null", `"outer-next"`,
				"PR_node", testHeadSHA, "")), nil
		})
		source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
		if err != nil {
			t.Fatal(err)
		}
		collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
		if collection == nil {
			t.Fatal("collection is nil")
		}
		if err == nil || requests != 3 || strings.Join(sequence, ",") != "outer:null,nested:thread-cursor,outer:outer-next" ||
			collection.ThreadCount() != 2 || collection.CommentCount() != 2 || collection.NestedCoverage(0) != ThreadEnumerationComplete ||
			collection.Counts().NestedPagesRequested != 1 || collection.Counts().ExactDuplicateComments != 1 {
			t.Fatalf("requests=%d sequence=%v threads=%d comments=%d counts=%+v nested=%q issues=%v err=%v", requests,
				sequence, collection.ThreadCount(), collection.CommentCount(), collection.Counts(), collection.NestedCoverage(0),
				collection.Issues(), err)
		}
		first, _ := collection.ThreadAt(0)
		second, _ := collection.ThreadAt(1)
		if first.Path().State() != ThreadFieldValid || second.Path().State() != ThreadFieldMissing {
			t.Fatalf("nested enrichment/repeated outer path states=[%q,%q]", first.Path().State(), second.Path().State())
		}
	})

	t.Run("same comment across retained rows of one identity is not cross-thread conflict", func(t *testing.T) {
		requests := 0
		client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
			requests++
			var envelope struct {
				Variables map[string]json.RawMessage `json:"variables"`
			}
			if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
				t.Fatal(err)
			}
			cursor := "null"
			if raw := envelope.Variables["cursor"]; string(raw) != "null" {
				if err := json.Unmarshal(raw, &cursor); err != nil {
					t.Fatal(err)
				}
			}
			node := testThreadNode("thread-A", testCommentsConnection([]string{
				testThreadComment("comment-shared", "7", "null"),
			}, false, "null"))
			if cursor == "outer-next" {
				node = strings.Replace(node, `"path":"src/test.go",`, "", 1)
			}
			return successResponse(request, testOuterThreadPage([]string{node}, cursor == "null", `"outer-next"`,
				"PR_node", testHeadSHA, "")), nil
		})
		source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
		if err != nil {
			t.Fatal(err)
		}
		collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
		if collection == nil {
			t.Fatal("collection is nil")
		}
		first, _ := collection.ThreadAt(0)
		second, secondOK := collection.ThreadAt(1)
		if err == nil || requests != 2 || !secondOK || collection.ThreadCount() != 2 || collection.CommentCount() != 1 ||
			collection.Counts().ExactDuplicateComments != 1 || collection.Counts().ConflictedComments != 0 ||
			collectionHasThreadIssue(collection, ThreadIssueCommentIdentityConflict) ||
			collection.NestedCoverage(0) != ThreadEnumerationComplete || collection.NestedCoverage(1) != ThreadEnumerationComplete {
			t.Fatalf("requests=%d threads=%d comments=%d counts=%+v nested=[%q,%q] issues=%v err=%v", requests,
				collection.ThreadCount(), collection.CommentCount(), collection.Counts(), collection.NestedCoverage(0),
				collection.NestedCoverage(1), collection.Issues(), err)
		}
		comment, _ := collection.CommentAt(0)
		if first.NodeID().State() != ThreadFieldValid || second.Path().State() != ThreadFieldMissing || comment.ThreadIndex() != 0 {
			t.Fatalf("retained rows first=%q second path=%q comment thread index=%d", first.NodeID().State(), second.Path().State(), comment.ThreadIndex())
		}
	})

	t.Run("complete connection followed by contradictory embedded evidence becomes partial", func(t *testing.T) {
		requests := 0
		client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
			requests++
			var envelope struct {
				Variables map[string]json.RawMessage `json:"variables"`
			}
			if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
				t.Fatal(err)
			}
			cursor := "null"
			if raw := envelope.Variables["cursor"]; string(raw) != "null" {
				if err := json.Unmarshal(raw, &cursor); err != nil {
					t.Fatal(err)
				}
			}
			commentID := "comment-first"
			if cursor == "outer-next" {
				commentID = "comment-second"
			}
			node := testThreadNode("thread-A", testCommentsConnection([]string{
				testThreadComment(commentID, "1", "null"),
			}, false, "null"))
			return successResponse(request, testOuterThreadPage([]string{node}, cursor == "null", `"outer-next"`,
				"PR_node", testHeadSHA, "")), nil
		})
		source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
		if err != nil {
			t.Fatal(err)
		}
		collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
		if collection == nil {
			t.Fatal("collection is nil")
		}
		if err == nil || requests != 2 || collection.ThreadCount() != 1 || collection.CommentCount() != 2 ||
			collection.NestedCoverage(0) != ThreadEnumerationPartial || !collectionHasThreadIssue(collection, ThreadIssueNestedIncomplete) {
			t.Fatalf("requests=%d threads=%d comments=%d nested=%q issues=%v err=%v", requests, collection.ThreadCount(),
				collection.CommentCount(), collection.NestedCoverage(0), collection.Issues(), err)
		}
	})
}

func TestCollectReviewThreadsFatalAccessSurvivesMalformedErrorSiblingOrder(t *testing.T) {
	for _, operation := range []string{"outer", "nested"} {
		for _, malformedFirst := range []bool{false, true} {
			name := operation + "/malformed-first-" + fmt.Sprint(malformedFirst)
			t.Run(name, func(t *testing.T) {
				requests := 0
				var sequence []string
				budget := testBudget(t)
				client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
					requests++
					var envelope struct {
						Query     string                     `json:"query"`
						Variables map[string]json.RawMessage `json:"variables"`
					}
					if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
						t.Fatal(err)
					}
					cursor := "null"
					if raw := envelope.Variables["cursor"]; string(raw) != "null" {
						if err := json.Unmarshal(raw, &cursor); err != nil {
							t.Fatal(err)
						}
					}
					sequence = append(sequence, envelope.Query+":"+cursor)
					if envelope.Query == reviewThreadsQuery {
						if operation == "outer" {
							return successResponse(request, testOuterThreadPage([]string{
								testThreadNode("thread-A", testCommentsConnection(nil, false, "null")),
							}, false, "null", "PR_node", testHeadSHA,
								`,"errors":[`+testAccessErrorJSON(`["repository","pullRequest"]`, malformedFirst)+`]`)), nil
						}
						return successResponse(request, testOuterThreadPage([]string{
							testThreadNode("thread-A", testCommentsConnection([]string{
								testThreadComment("comment-root", "1", "null"),
							}, true, `"nested-cursor"`)),
						}, false, "null", "PR_node", testHeadSHA, "")), nil
					}
					if operation != "nested" {
						t.Fatalf("unexpected nested operation %q", envelope.Query)
					}
					body := testNestedThreadPage("thread-A", nil, false, "null")
					body = append(body[:len(body)-1], []byte(`,"errors":[`+testAccessErrorJSON(`["node"]`, malformedFirst)+`]}`)...)
					return successResponse(request, body), nil
				})
				source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
				if err != nil {
					t.Fatal(err)
				}
				collection, collectErr := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
				if collection == nil {
					t.Fatal("collection is nil")
				}
				var reviewErr *ReviewThreadsCollectionError
				if !errors.As(collectErr, &reviewErr) || !reviewErr.Fatal() || reviewErr.FailureClass() != ErrorPermissionDenied ||
					reviewErr.IssueKind() != ThreadIssuePermissionDenied || collection.Coverage() != ThreadCollectionFatal ||
					collection.ThreadCount() != 0 || collection.CommentCount() != 0 || collection.PRObservationCount() != 0 ||
					collection.Counts().RetainedThreads != 0 || collection.Counts().RetainedComments != 0 ||
					budget.RetainedPayloads().Used() != 0 {
					t.Fatalf("operation=%s malformedFirst=%t requests=%d sequence=%v coverage=%q counts=%+v issues=%v bytes=%d err=%v",
						operation, malformedFirst, requests, sequence, collection.Coverage(), collection.Counts(),
						collection.Issues(), budget.RetainedPayloads().Used(), collectErr)
				}
				wantRequests := 1
				if operation == "nested" {
					wantRequests = 2
				}
				if requests != wantRequests {
					t.Fatalf("requests=%d, want %d; sequence=%v", requests, wantRequests, sequence)
				}
				for _, issue := range collection.Issues() {
					if strings.Contains(string(issue.Kind()), "FORBIDDEN") {
						t.Fatal("raw error code leaked into issue kind")
					}
				}
				collection.Release()
			})
		}
	}
}

func TestCollectReviewThreadsFatalAccessSurvivesAmbiguousData(t *testing.T) {
	for _, operation := range []string{"outer", "nested"} {
		t.Run(operation, func(t *testing.T) {
			requests := 0
			budget := testBudget(t)
			client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
				requests++
				var envelope struct {
					Query string `json:"query"`
				}
				if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
					t.Fatal(err)
				}
				accessError := testAccessErrorJSON(`[
					"repository","pullRequest"]`, false)
				if operation == "outer" {
					return successResponse(request, []byte(`{"data":{},"data":{},"errors":[`+accessError+` ]}`)), nil
				}
				if envelope.Query == reviewThreadsQuery {
					return successResponse(request, testOuterThreadPage([]string{
						testThreadNode("thread-A", testCommentsConnection([]string{
							testThreadComment("comment-root", "1", "null"),
						}, true, `"nested-cursor"`)),
					}, false, "null", "PR_node", testHeadSHA, "")), nil
				}
				nestedAccess := testAccessErrorJSON(`["node"]`, false)
				return successResponse(request, []byte(`{"data":{},"data":{},"errors":[`+nestedAccess+`]}`)), nil
			})
			source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
			if err != nil {
				t.Fatal(err)
			}
			collection, collectErr := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
			if collection == nil {
				t.Fatal("collection is nil")
			}
			var reviewErr *ReviewThreadsCollectionError
			if !errors.As(collectErr, &reviewErr) || !reviewErr.Fatal() || reviewErr.FailureClass() != ErrorPermissionDenied ||
				collection.ThreadCount() != 0 || collection.CommentCount() != 0 || collection.PRObservationCount() != 0 ||
				budget.RetainedPayloads().Used() != 0 {
				t.Fatalf("operation=%s requests=%d coverage=%q counts=%+v issues=%v bytes=%d err=%v", operation,
					requests, collection.Coverage(), collection.Counts(), collection.Issues(), budget.RetainedPayloads().Used(), collectErr)
			}
			wantRequests := 1
			if operation == "nested" {
				wantRequests = 2
			}
			if requests != wantRequests {
				t.Fatalf("requests=%d, want %d", requests, wantRequests)
			}
			collection.Release()
		})
	}
}

func testAccessErrorJSON(path string, malformedSiblingFirst bool) string {
	denial := `{"path":` + path + `,"extensions":{"code":"FORBIDDEN"}}`
	if malformedSiblingFirst {
		return `null,` + denial
	}
	return denial + `,null`
}

func TestCollectReviewThreadsFatalAccessOutranksParserInterruption(t *testing.T) {
	for _, operation := range []string{"outer", "nested"} {
		for _, stop := range []struct {
			name  string
			class ErrorClass
			issue ThreadIssueKind
		}{
			{name: "cancellation", class: ErrorCanceled, issue: ThreadIssueCanceled},
			{name: "deadline", class: ErrorDeadline, issue: ThreadIssueDeadline},
		} {
			t.Run(operation+"/"+stop.name, func(t *testing.T) {
				path := `["repository","pullRequest"]`
				if operation == "nested" {
					path = `["node"]`
				}
				denial := `{"path":` + path + `,"extensions":{"code":"FORBIDDEN"}}`
				body := []byte(`{"data":{},"errors":[` + denial + `,{"message":"` + strings.Repeat("x", 32768) + `"}]}`)
				run := func(checkpoint int) (*ReviewThreadsCollection, error, int) {
					budget := testBudget(t)
					current := time.Now()
					calls := 0
					ctx, cancel := context.WithCancel(context.Background())
					client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
						var envelope struct {
							Query     string                     `json:"query"`
							Variables map[string]json.RawMessage `json:"variables"`
						}
						if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
							t.Fatal(err)
						}
						if operation == "outer" && envelope.Query == reviewThreadsQuery {
							cursor := "null"
							if raw := envelope.Variables["cursor"]; string(raw) != "null" {
								if err := json.Unmarshal(raw, &cursor); err != nil {
									t.Fatal(err)
								}
							}
							if cursor == "null" {
								return successResponse(request, testOuterThreadPage([]string{
									testThreadNode("thread-prior", testCommentsConnection(nil, false, "null")),
								}, true, `"outer-next"`, "PR_node", testHeadSHA, "")), nil
							}
							return successResponse(request, body), nil
						}
						if operation == "nested" && envelope.Query == reviewThreadsQuery {
							return successResponse(request, testOuterThreadPage([]string{
								testThreadNode("thread-A", testCommentsConnection([]string{
									testThreadComment("comment-root", "1", "null"),
								}, true, `"nested-cursor"`)),
							}, false, "null", "PR_node", testHeadSHA, "")), nil
						}
						if operation == "outer" {
							return successResponse(request, testOuterThreadPage([]string{
								testThreadNode("thread-prior", testCommentsConnection(nil, false, "null")),
							}, true, `"outer-next"`, "PR_node", testHeadSHA, "")), nil
						}
						return successResponse(request, body), nil
					})
					budget.now = func() time.Time {
						calls++
						if checkpoint > 0 && calls == checkpoint {
							if stop.class == ErrorCanceled {
								cancel()
							} else {
								current = budget.Deadline()
							}
						}
						return current
					}
					source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
					if err != nil {
						t.Fatal(err)
					}
					collection, collectErr := source.CollectReviewThreads(ctx, testPublicPRIdentity(t))
					cancel()
					return collection, collectErr, calls
				}
				// Probe deterministic parser checkpoints until the interruption lands
				// after the first structured denial has been retained.
				baseline, baselineErr, checkpoints := run(0)
				if baseline == nil || baselineErr == nil || !baselineHasPermissionDenial(baselineErr) {
					t.Fatalf("uninterrupted control did not establish target denial: collection=%v err=%v", baseline, baselineErr)
				}
				baseline.Release()
				found := false
				for checkpoint := 1; checkpoint <= checkpoints; checkpoint++ {
					collection, collectErr, _ := run(checkpoint)
					if collection == nil {
						t.Fatal("collection is nil")
					}
					var reviewErr *ReviewThreadsCollectionError
					if errors.As(collectErr, &reviewErr) && reviewErr.Fatal() &&
						reviewErr.IssueKind() == ThreadIssuePermissionDenied && reviewErr.FailureClass() == ErrorPermissionDenied &&
						collectionHasThreadIssue(collection, stop.issue) {
						if collection.ThreadCount() != 0 || collection.CommentCount() != 0 || collection.PRObservationCount() != 0 {
							t.Fatalf("fatal cleanup retained evidence: threads=%d comments=%d PRs=%d issues=%v", collection.ThreadCount(),
								collection.CommentCount(), collection.PRObservationCount(), collection.Issues())
						}
						found = true
						collection.Release()
						break
					}
					if collection != nil {
						collection.Release()
					}
				}
				if !found {
					t.Fatalf("no one of %d controlled checkpoints preserved both fatal denial and %s", checkpoints, stop.issue)
				}
			})
		}
	}
}

func baselineHasPermissionDenial(err error) bool {
	var reviewErr *ReviewThreadsCollectionError
	return errors.As(err, &reviewErr) && reviewErr.Fatal() &&
		reviewErr.IssueKind() == ThreadIssuePermissionDenied && reviewErr.FailureClass() == ErrorPermissionDenied
}

func TestCollectReviewThreadsFatalAccessOutranksParserWorkLimit(t *testing.T) {
	for _, operation := range []string{"outer", "nested"} {
		t.Run(operation, func(t *testing.T) {
			path := `["repository","pullRequest"]`
			if operation == "nested" {
				path = `["node"]`
			}
			denial := `{"path":` + path + `,"extensions":{"code":"FORBIDDEN"}}`
			errorElements := make([]string, maxGraphQLErrors+1)
			errorElements[0] = denial
			for index := 1; index < len(errorElements); index++ {
				errorElements[index] = `{}`
			}
			body := []byte(`{"data":{},"errors":[` + strings.Join(errorElements, ",") + `]}`)
			requests := 0
			budget := testBudget(t)
			client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
				requests++
				var envelope struct {
					Query string `json:"query"`
				}
				if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
					t.Fatal(err)
				}
				if envelope.Query == reviewThreadsQuery {
					if operation == "outer" && requests == 2 {
						return successResponse(request, body), nil
					}
					return successResponse(request, testOuterThreadPage([]string{
						testThreadNode("thread-prior", testCommentsConnection([]string{
							testThreadComment("comment-root", "1", "null"),
						}, operation == "nested", `"nested-cursor"`)),
					}, operation == "outer", `"outer-next"`, "PR_node", testHeadSHA, "")), nil
				}
				return successResponse(request, body), nil
			})
			source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
			if err != nil {
				t.Fatal(err)
			}
			collection, collectErr := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
			if collection == nil {
				t.Fatal("collection is nil")
			}
			var reviewErr *ReviewThreadsCollectionError
			if !errors.As(collectErr, &reviewErr) || !reviewErr.Fatal() || reviewErr.IssueKind() != ThreadIssuePermissionDenied ||
				reviewErr.FailureClass() != ErrorPermissionDenied || !collectionHasThreadIssue(collection, ThreadIssueResourceLimit) ||
				collection.ThreadCount() != 0 || collection.CommentCount() != 0 || collection.PRObservationCount() != 0 ||
				budget.RetainedPayloads().Used() != 0 {
				t.Fatalf("operation=%s requests=%d coverage=%q counts=%+v issues=%v bytes=%d err=%v", operation,
					requests, collection.Coverage(), collection.Counts(), collection.Issues(), budget.RetainedPayloads().Used(), collectErr)
			}
			wantRequests := 2
			if operation == "nested" {
				wantRequests = 2
			}
			if requests != wantRequests {
				t.Fatalf("requests=%d, want %d", requests, wantRequests)
			}
			collection.Release()
		})
	}
}

func TestCollectReviewThreadsTerminalWorkStopSurvivesSaturatedIssues(t *testing.T) {
	tests := []struct {
		name    string
		issue   ThreadIssueKind
		class   ErrorClass
		prepare func(*testing.T, *InvocationBudget, context.CancelFunc, *time.Time)
	}{
		{
			name:  "cancellation",
			issue: ThreadIssueCanceled,
			class: ErrorCanceled,
			prepare: func(_ *testing.T, _ *InvocationBudget, cancel context.CancelFunc, _ *time.Time) {
				cancel()
			},
		},
		{
			name:  "deadline exhaustion",
			issue: ThreadIssueDeadline,
			class: ErrorDeadline,
			prepare: func(_ *testing.T, budget *InvocationBudget, _ context.CancelFunc, current *time.Time) {
				*current = budget.Deadline()
			},
		},
		{
			name:  "ordinary-work reserve exhaustion",
			issue: ThreadIssueResourceLimit,
			class: ErrorResourceLimit,
			prepare: func(_ *testing.T, budget *InvocationBudget, _ context.CancelFunc, current *time.Time) {
				*current = budget.Deadline().Add(-finalTimeReserve)
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			budget := testBudget(t)
			unrelated, err := budget.RetainedPayloads().Reserve(23)
			if err != nil {
				t.Fatal(err)
			}
			current := time.Now()
			budget.now = func() time.Time { return current }
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			requests := 0
			var sequence []string
			client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
				requests++
				var envelope struct {
					Variables map[string]json.RawMessage `json:"variables"`
				}
				if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
					t.Fatal(err)
				}
				cursor := "null"
				if raw := envelope.Variables["cursor"]; string(raw) != "null" {
					if err := json.Unmarshal(raw, &cursor); err != nil {
						t.Fatal(err)
					}
				}
				sequence = append(sequence, cursor)
				pageNumber := len(sequence)
				nodeCount := 50
				if pageNumber == 2 {
					nodeCount = 20
				} else if pageNumber != 1 {
					t.Fatalf("unexpected request %d", pageNumber)
				}
				nodes := make([]string, 0, nodeCount)
				for index := 0; index < nodeCount; index++ {
					id := fmt.Sprintf("thread-%d-%02d", pageNumber, index)
					node := testThreadNode(id, testCommentsConnection(nil, false, "null"))
					node = strings.Replace(node, `"path":"src/test.go",`, "", 1)
					nodes = append(nodes, node)
				}
				hasNext := pageNumber == 1
				cursorJSON := "null"
				if hasNext {
					cursorJSON = `"outer-1"`
				}
				return successResponse(request, testOuterThreadPage(nodes, hasNext, cursorJSON,
					"PR_node", testHeadSHA, "")), nil
			})
			source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
			if err != nil {
				t.Fatal(err)
			}
			clockCalls := 0
			source.now = func() time.Time {
				clockCalls++
				if clockCalls == 2 {
					test.prepare(t, budget, cancel, &current)
				}
				return fixedCommentClock()
			}
			collection, collectErr := source.CollectReviewThreads(ctx, testPublicPRIdentity(t))
			if collection == nil {
				t.Fatal("collection is nil")
			}
			var reviewErr *ReviewThreadsCollectionError
			if !errors.As(collectErr, &reviewErr) || reviewErr.Fatal() || reviewErr.IssueKind() != test.issue ||
				reviewErr.FailureClass() != test.class || collection.ThreadCount() != 70 ||
				collection.Counts().RetainedThreads != 70 || collection.OuterCoverage() != ThreadEnumerationPartial ||
				collection.state.issueCount != maxThreadIssues || requests != 2 || len(sequence) != 2 ||
				strings.Join(sequence, ",") != "null,outer-1" {
				t.Fatalf("requests=%d sequence=%v threads=%d counts=%+v issueCount=%d outer=%q issues=%v err=%#v",
					requests, sequence, collection.ThreadCount(), collection.Counts(), collection.state.issueCount,
					collection.OuterCoverage(), collection.Issues(), collectErr)
			}
			terminalIssueFound := false
			for _, issue := range collection.Issues() {
				if issue.Kind() == test.issue && issue.FailureClass() == test.class {
					terminalIssueFound = true
				}
			}
			if !terminalIssueFound || len(collection.Issues()) != maxThreadIssues+1 {
				t.Fatalf("terminal issue not exposed alongside saturated secondary issues: count=%d issues=%v", len(collection.Issues()), collection.Issues())
			}
			collection.Release()
			if used := budget.RetainedPayloads().Used(); used != 23 {
				t.Fatalf("collection release left %d bytes, want unrelated 23-byte lease", used)
			}
			unrelated.Release()
			if used := budget.RetainedPayloads().Used(); used != 0 {
				t.Fatalf("unrelated lease release left %d bytes", used)
			}
		})
	}
}

func TestReviewThreadsFatalErrorOutranksTerminalAndSaturatedIssues(t *testing.T) {
	state := &reviewThreadsCollectionState{coverage: ThreadCollectionFatal}
	for index := 0; index < maxThreadIssues; index++ {
		state.addIssue(ThreadIssueFieldUnavailable, ThreadIssueRecordLimitation, ThreadIssueScopeField,
			ErrorInvalidResponse, 1, index, index, 1)
	}
	state.addIssue(ThreadIssueCanceled, ThreadIssueCoverageGap, ThreadIssueScopeOuter, ErrorCanceled, 2, -1, 0, 1)
	state.addIssue(ThreadIssuePermissionDenied, ThreadIssueFatalFailure, ThreadIssueScopePR, ErrorPermissionDenied, 2, -1, 0, 1)
	err := reviewThreadsError(state)
	var reviewErr *ReviewThreadsCollectionError
	if !errors.As(err, &reviewErr) || !reviewErr.Fatal() || reviewErr.IssueKind() != ThreadIssuePermissionDenied ||
		reviewErr.FailureClass() != ErrorPermissionDenied {
		t.Fatalf("primary error=%#v, want fatal permission denial", err)
	}
	issues := (&ReviewThreadsCollection{state: state}).Issues()
	if len(issues) != maxThreadIssues+2 || issues[len(issues)-2].Kind() != ThreadIssuePermissionDenied ||
		issues[len(issues)-1].Kind() != ThreadIssueCanceled || issues[len(issues)-1].FailureClass() != ErrorCanceled {
		t.Fatalf("bounded fatal/terminal summaries missing: count=%d issues=%v", len(issues), issues)
	}
}

func TestCollectReviewThreadsIdentityUncertainCommentsMakeMembershipPartial(t *testing.T) {
	tests := []struct {
		name  string
		nodes []string
	}{
		{
			name:  "invalid identity on terminal connection",
			nodes: []string{testThreadComment("", "1", "null")},
		},
		{
			name:  "same comment id appears under two threads",
			nodes: []string{testThreadComment("shared-comment", "2", "null")},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			threads := []string{testThreadNode("thread-A", testCommentsConnection(test.nodes, false, "null"))}
			if test.name == "same comment id appears under two threads" {
				threads = append(threads, testThreadNode("thread-B", testCommentsConnection(test.nodes, false, "null")))
			}
			client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				requests++
				return successResponse(request, testOuterThreadPage(threads, false, "null", "PR_node", testHeadSHA, "")), nil
			})
			source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
			if err != nil {
				t.Fatal(err)
			}
			collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
			if collection == nil {
				t.Fatal("collection is nil")
			}
			defer collection.Release()
			if err == nil || requests != 1 || collection.CommentCount() != len(threads) {
				t.Fatalf("requests=%d comments=%d threads=%d issues=%v err=%v", requests,
					collection.CommentCount(), len(threads), collection.Issues(), err)
			}
			for index := range threads {
				if collection.NestedCoverage(index) != ThreadEnumerationPartial {
					t.Fatalf("thread %d nested coverage=%q", index, collection.NestedCoverage(index))
				}
			}
			if test.name == "same comment id appears under two threads" {
				for index := range threads {
					comment, _ := collection.CommentAt(index)
					if !comment.IdentityConflicted() {
						t.Fatalf("membership %d was not marked conflicted", index)
					}
				}
			}
		})
	}
}

func TestCollectReviewThreadsNestedFieldAdoptionIsBudgeted(t *testing.T) {
	collect := func(t *testing.T, outerPath string, nestedPath string) int64 {
		t.Helper()
		budget := testBudget(t)
		requests := 0
		client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
			requests++
			if requests == 1 {
				node := testThreadNode("thread-A", testCommentsConnection([]string{
					testThreadComment("comment-root", "1", "null"),
				}, true, `"nested-cursor"`))
				if outerPath == "missing" {
					node = strings.Replace(node, `"path":"src/test.go",`, "", 1)
				} else {
					node = strings.Replace(node, `"path":"src/test.go"`, `"path":`+outerPath, 1)
				}
				node = strings.Replace(node, `"subjectType":"LINE",`, "", 1)
				return successResponse(request, testOuterThreadPage([]string{node}, false, "null", "PR_node", testHeadSHA, "")), nil
			}
			page := string(testNestedThreadPage("thread-A", nil, false, "null"))
			page = strings.Replace(page, `"path":"src/test.go"`, `"path":`+testJSONString(nestedPath), 1)
			page = strings.Replace(page, `"subjectType":"LINE"`, `"subjectType":"FUTURE_KIND"`, 1)
			return successResponse(request, []byte(page)), nil
		})
		source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
		if err != nil {
			t.Fatal(err)
		}
		collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
		if collection == nil {
			t.Fatal("collection is nil")
		}
		defer collection.Release()
		thread, ok := collection.ThreadAt(0)
		if err == nil || requests != 2 || !ok || thread.Path().State() != ThreadFieldValid {
			t.Fatalf("requests=%d thread=%#v issues=%v err=%v", requests, thread, collection.Issues(), err)
		}
		if subject, valid := thread.SubjectType().ObservedValue(); !valid || subject != "FUTURE_KIND" || thread.SubjectType().State() != ThreadFieldUnsupported {
			t.Fatalf("unsupported subject type=%q state=%q valid=%t", subject, thread.SubjectType().State(), valid)
		}
		return collection.state.lease.Size()
	}

	longPath := strings.Repeat("p", 512)
	for _, test := range []struct {
		name      string
		outerPath string
	}{
		{name: "missing path", outerPath: "missing"},
		{name: "invalid path", outerPath: "123"},
	} {
		t.Run(test.name, func(t *testing.T) {
			shortSize := collect(t, test.outerPath, "src/a.go")
			longSize := collect(t, test.outerPath, longPath)
			if delta := longSize - shortSize; delta != int64(len(longPath)-len("src/a.go")) {
				t.Fatalf("retained lease delta=%d, want path byte delta=%d (short=%d long=%d)", delta,
					len(longPath)-len("src/a.go"), shortSize, longSize)
			}
		})
	}
}

func TestCollectReviewThreadsNestedFieldAdmissionFailurePreservesPriorValueAndLease(t *testing.T) {
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		return successResponse(request, testOuterThreadPage([]string{
			testThreadNode("thread-A", testCommentsConnection(nil, false, "null")),
		}, false, "null", "PR_node", testHeadSHA, "")), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if err != nil {
		t.Fatal(err)
	}
	defer collection.Release()
	collection.state.threads[0].path = ThreadField[domain.RepoPath]{state: ThreadFieldInvalid}

	longPath := strings.Repeat("p", 1024)
	nestedBody := testNestedThreadPage("thread-A", nil, false, "null")
	nestedBody = []byte(strings.Replace(string(nestedBody), `"path":"src/test.go"`, `"path":`+testJSONString(longPath), 1))
	envelope, err := decodeGraphQLEnvelope(nestedBody, nil)
	if err != nil {
		t.Fatal(err)
	}
	nested, err := decodeNestedThreadPage(envelope, threadCommentAcquisitionLimit, nil)
	if err != nil {
		t.Fatal(err)
	}
	usedBeforeBlocker := budget.RetainedPayloads().Used()
	competitor, err := budget.RetainedPayloads().Reserve(retainedPayloadLimit - usedBeforeBlocker - 32)
	if err != nil {
		t.Fatal(err)
	}
	usedWithBlocker := budget.RetainedPayloads().Used()
	retained := mergeThreadObservation(collection.state, &threadRetention{}, 0,
		ReviewThreadObservation{path: nested.thread.path}, 2)
	if retained || collection.state.threads[0].path.state != ThreadFieldInvalid ||
		budget.RetainedPayloads().Used() != usedWithBlocker {
		t.Fatalf("merge retained=%t pathState=%q used=%d before=%d", retained,
			collection.state.threads[0].path.state, budget.RetainedPayloads().Used(), usedWithBlocker)
	}
	collection.Release()
	if budget.RetainedPayloads().Used() != competitor.Size() {
		t.Fatalf("collection release disturbed competitor lease: used=%d competitor=%d", budget.RetainedPayloads().Used(), competitor.Size())
	}
	competitor.Release()
	if budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("retained bytes after all releases=%d", budget.RetainedPayloads().Used())
	}
}

func TestRetainThreadObservationAdmissionFailurePreservesLogicalGroupState(t *testing.T) {
	tests := []struct {
		name         string
		conflicting  bool
		wantConflict bool
	}{
		{name: "contradiction is sticky", conflicting: true, wantConflict: true},
		{name: "compatible missing metadata leaves values unconflicted", conflicting: false, wantConflict: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			budget := testBudget(t)
			collection, err := newReviewThreadsCollection(testPublicPRIdentity(t), fixedCommentClock(), budget.RetainedPayloads())
			if err != nil || collection == nil || collection.state == nil {
				t.Fatalf("newReviewThreadsCollection() collection=%v err=%v", collection, err)
			}
			defer collection.Release()
			state := collection.state
			retention := threadRetention{}
			indexes := threadIndexes{byNodeID: make(map[string][]int)}
			previous := ReviewThreadObservation{
				nodeID:   ThreadField[string]{state: ThreadFieldValid, value: "thread-A"},
				resolved: ThreadField[bool]{state: ThreadFieldValid, value: false},
				outdated: ThreadField[bool]{state: ThreadFieldValid, value: true},
			}
			index, knownID, conflicted, duplicate, retained := retainThreadObservation(state, &retention, &indexes, 1, previous)
			if !retained || !knownID || conflicted || duplicate || index != 0 {
				t.Fatalf("initial admission index=%d known=%t conflict=%t duplicate=%t retained=%t", index, knownID, conflicted, duplicate, retained)
			}
			setThreadNestedCoverage(state, index, ThreadEnumerationComplete)

			candidate := previous
			if test.conflicting {
				candidate.resolved.value = true
			} else {
				candidate.outdated = ThreadField[bool]{state: ThreadFieldMissing}
			}
			candidateBytes := threadObservationStringBytes(candidate) + threadIndexEntryBytes
			if candidateBytes <= 1 {
				t.Fatalf("invalid candidate reservation size %d", candidateBytes)
			}
			usedBeforeCompetingLease := budget.RetainedPayloads().Used()
			competitorBytes := retainedPayloadLimit - usedBeforeCompetingLease - candidateBytes + 1
			competitor, err := budget.RetainedPayloads().Reserve(competitorBytes)
			if err != nil {
				t.Fatalf("reserve competing lease: %v", err)
			}
			defer competitor.Release()
			leaseBeforeAdmission := state.lease.Size()
			usedBeforeAdmission := budget.RetainedPayloads().Used()

			candidateIndex, knownID, conflicted, duplicate, retained := retainThreadObservation(state, &retention, &indexes, 2, candidate)
			if retained || candidateIndex != -1 || !knownID || conflicted != test.wantConflict || duplicate {
				t.Fatalf("failed admission index=%d known=%t conflict=%t duplicate=%t retained=%t", candidateIndex, knownID, conflicted, duplicate, retained)
			}
			thread, ok := collection.ThreadAt(0)
			wantConflictedThreads := int64(0)
			if test.wantConflict {
				wantConflictedThreads = 1
			}
			wantCoverage := ThreadEnumerationPartial
			if !ok || collection.ThreadCount() != 1 || collection.NestedCoverage(0) != wantCoverage ||
				state.counts.RetainedThreads != 1 || state.counts.CompleteNestedConnections != 0 ||
				state.counts.IncompleteNestedConnections != 1 || state.counts.ConflictedThreads != wantConflictedThreads ||
				thread.IdentityConflicted() != test.wantConflict || thread.IsResolved().State() != ThreadFieldValid ||
				thread.IsResolved().value || thread.IsOutdated().State() != ThreadFieldValid ||
				!thread.IsOutdated().value || state.lease.Size() != leaseBeforeAdmission ||
				budget.RetainedPayloads().Used() != usedBeforeAdmission {
				t.Fatalf("threads=%d counts=%+v conflict=%t coverage=%q resolved=%+v outdated=%+v lease=%d/%d used=%d/%d",
					collection.ThreadCount(), state.counts, thread.IdentityConflicted(), collection.NestedCoverage(0),
					thread.IsResolved(), thread.IsOutdated(), state.lease.Size(), leaseBeforeAdmission,
					budget.RetainedPayloads().Used(), usedBeforeAdmission)
			}
			clearThreadIndexes(&indexes)
			collection.Release()
			if used := budget.RetainedPayloads().Used(); used != competitor.Size() {
				t.Fatalf("collection release changed competing lease: used=%d competitor=%d", used, competitor.Size())
			}
			competitor.Release()
			if used := budget.RetainedPayloads().Used(); used != 0 {
				t.Fatalf("retained bytes after all releases=%d", used)
			}
		})
	}
}

func TestCollectReviewThreadsConflictingCandidateAdmissionFailurePreservesGroup(t *testing.T) {
	budget := testBudget(t)
	identity := testPublicPRIdentity(t)
	firstBody := testOuterThreadPage([]string{
		testThreadNode("thread-A", testCommentsConnection(nil, false, "null")),
		testThreadNode("thread-B", testCommentsConnection(nil, false, "null")),
	}, true, `"outer-next"`, "PR_node", testHeadSHA, "")
	candidateNode := strings.Replace(testThreadNode("thread-A", testCommentsConnection(nil, false, "null")),
		`"isResolved":false,`, `"isResolved":true,`, 1)
	candidateBody := testOuterThreadPage([]string{candidateNode}, true, `"outer-stop"`, "PR_node", testHeadSHA, "")
	candidateEnvelope, err := decodeGraphQLEnvelope(candidateBody, nil)
	if err != nil {
		t.Fatal(err)
	}
	candidatePage, err := decodeOuterThreadPage(candidateEnvelope, 2, reviewThreadAcquisitionLimit, threadCommentAcquisitionLimit, nil)
	if err != nil || len(candidatePage.threads) != 1 {
		t.Fatalf("decode candidate page: nodes=%d err=%v", len(candidatePage.threads), err)
	}
	if candidatePage.threads[0].observation.resolved.state != ThreadFieldValid || !candidatePage.threads[0].observation.resolved.value {
		t.Fatalf("candidate resolved field=%v, want valid true", candidatePage.threads[0].observation.resolved.State())
	}
	candidateBytes := threadObservationStringBytes(candidatePage.threads[0].observation) + threadIndexEntryBytes
	pageBytes, ok := threadPageEvidenceReservationSize(len(candidateBody), true)
	if !ok {
		t.Fatal("could not compute candidate page reservation")
	}
	prBytes := threadPRObservationStringBytes(candidatePage.prObservation)
	clearDecodedOuterPage(&candidatePage)

	requests := 0
	var sequence []string
	var competitor *PayloadLease
	var usedBeforeSecondResponse, usedAtCompetingLease, usedAfterCompeting int64
	competitorReserved := false
	budgetNow := budget.now
	budget.now = func() time.Time {
		if requests == 2 && !competitorReserved && usedBeforeSecondResponse > 0 {
			used := budget.RetainedPayloads().Used()
			if used == usedBeforeSecondResponse+pageBytes+prBytes {
				usedAtCompetingLease = used
				competingBytes := retainedPayloadLimit - used - candidateBytes + 1
				if competingBytes <= 0 {
					t.Errorf("fixture left no room for competing lease: used=%d candidate=%d page=%d PR=%d",
						used, candidateBytes, pageBytes, prBytes)
				} else {
					var reserveErr error
					competitor, reserveErr = budget.RetainedPayloads().Reserve(competingBytes)
					if reserveErr != nil {
						t.Errorf("reserve competing lease: %v", reserveErr)
					} else {
						usedAfterCompeting = budget.RetainedPayloads().Used()
					}
				}
				competitorReserved = true
			}
		}
		return budgetNow()
	}
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requests++
		var envelope struct {
			Query     string                     `json:"query"`
			Variables map[string]json.RawMessage `json:"variables"`
		}
		if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.Query != reviewThreadsQuery {
			t.Fatalf("unexpected nested request %d", requests)
		}
		cursor := "null"
		if raw := envelope.Variables["cursor"]; string(raw) != "null" {
			if err := json.Unmarshal(raw, &cursor); err != nil {
				t.Fatal(err)
			}
		}
		sequence = append(sequence, "outer:"+cursor)
		switch requests {
		case 1:
			if cursor != "null" {
				t.Fatalf("first outer cursor=%q", cursor)
			}
			return successResponse(request, firstBody), nil
		case 2:
			if cursor != "outer-next" {
				t.Fatalf("second outer cursor=%q", cursor)
			}
			usedBeforeSecondResponse = budget.RetainedPayloads().Used()
			return successResponse(request, candidateBody), nil
		default:
			t.Fatalf("unexpected additional request %d: used=%d before=%d atCompetitor=%d afterCompetitor=%d candidate=%d page=%d pr=%d body=%d",
				requests, budget.RetainedPayloads().Used(), usedBeforeSecondResponse, usedAtCompetingLease, usedAfterCompeting, candidateBytes,
				pageBytes, prBytes, len(candidateBody))
			return nil, context.Canceled
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, collectErr := source.CollectReviewThreads(context.Background(), identity)
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if !competitorReserved || competitor == nil || usedAtCompetingLease != usedBeforeSecondResponse+pageBytes+prBytes ||
		usedAfterCompeting != retainedPayloadLimit-candidateBytes+1 {
		t.Fatalf("competing lease timing=%t lease=%t used=[%d,%d,%d] expected=[%d,%d,%d]",
			competitorReserved, competitor != nil, usedBeforeSecondResponse, usedAtCompetingLease, usedAfterCompeting,
			usedBeforeSecondResponse, usedBeforeSecondResponse+pageBytes+prBytes, retainedPayloadLimit-candidateBytes+1)
	}
	defer competitor.Release()
	var collectionErr *ReviewThreadsCollectionError
	if !errors.As(collectErr, &collectionErr) || collectionErr.Fatal() ||
		collectionErr.IssueKind() != ThreadIssueResourceLimit || collectionErr.FailureClass() != ErrorResourceLimit {
		t.Fatalf("primary error=%#v, want nonfatal resource limit", collectErr)
	}
	counts := collection.Counts()
	threadA, threadAOK := collection.ThreadAt(0)
	threadB, threadBOK := collection.ThreadAt(1)
	if requests != 2 || strings.Join(sequence, ",") != "outer:null,outer:outer-next" ||
		collection.Coverage() != ThreadCollectionPartial || collection.OuterCoverage() != ThreadEnumerationPartial ||
		collection.ThreadCount() != 2 || collection.Counts().RetainedThreads != 2 || counts.RawThreadElements != 3 ||
		collection.PRObservationCount() != 2 || counts.ConflictedThreads != 1 || counts.NestedPagesRequested != 0 ||
		counts.CompleteNestedConnections != 1 || counts.IncompleteNestedConnections != 1 ||
		collection.NestedCoverage(0) != ThreadEnumerationPartial || collection.NestedCoverage(1) != ThreadEnumerationComplete ||
		!threadAOK || !threadA.IdentityConflicted() || threadA.IsResolved().State() != ThreadFieldValid || threadA.IsResolved().value ||
		!threadBOK || threadB.IdentityConflicted() || collectionHasThreadIssue(collection, ThreadIssueResourceLimit) == false ||
		!collectionHasThreadIssue(collection, ThreadIssueThreadIdentityConflict) {
		t.Fatalf("requests=%d sequence=%v coverage=%q outer=%q counts=%+v threads=%d PRs=%d nested=[%q,%q] A=%+v B=%+v issues=%v err=%v",
			requests, sequence, collection.Coverage(), collection.OuterCoverage(), counts, collection.ThreadCount(),
			collection.PRObservationCount(), collection.NestedCoverage(0), collection.NestedCoverage(1), threadA, threadB,
			collection.Issues(), collectErr)
	}
	resourceIssue := false
	conflictIssue := false
	for _, issue := range collection.Issues() {
		if issue.Kind() == ThreadIssueResourceLimit && issue.Scope() == ThreadIssueScopeThread && issue.FailureClass() == ErrorResourceLimit {
			resourceIssue = true
		}
		if issue.Kind() == ThreadIssueThreadIdentityConflict && issue.Impact() == ThreadIssueCoverageGap &&
			issue.Scope() == ThreadIssueScopeThread && issue.FailureClass() == ErrorInvalidResponse &&
			issue.Page() == 2 && issue.ThreadIndex() == -1 {
			conflictIssue = true
		}
	}
	if !resourceIssue || !conflictIssue {
		t.Fatalf("missing typed thread stop/conflict issue: %v", collection.Issues())
	}
	collection.Release()
	if used := budget.RetainedPayloads().Used(); used != competitor.Size() {
		t.Fatalf("collection release changed competing lease: used=%d competitor=%d", used, competitor.Size())
	}
	competitor.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("retained bytes after all releases=%d", used)
	}
}

func TestCollectReviewThreadsAccountsPendingOuterPageDuringNestedRequest(t *testing.T) {
	budget := testBudget(t)
	var usedDuringNested int64
	outerBody := testOuterThreadPage([]string{
		testThreadNode("thread-A", testCommentsConnection([]string{
			testThreadComment("comment-root", "1", "null"),
		}, true, `"nested-cursor"`)),
	}, false, "null", "PR_node", testHeadSHA, "")
	requests := 0
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requests++
		if requests == 1 {
			return successResponse(request, outerBody), nil
		}
		usedDuringNested = budget.RetainedPayloads().Used()
		return successResponse(request, testNestedThreadPage("thread-A", nil, false, "null")), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if err != nil {
		t.Fatal(err)
	}
	defer collection.Release()
	if requests != 2 || usedDuringNested == 0 {
		t.Fatalf("requests=%d used during nested=%d", requests, usedDuringNested)
	}
	pageBytes, ok := threadPageEvidenceReservationSize(len(outerBody), true)
	if !ok {
		t.Fatal("outer pending reservation overflow")
	}
	usedAfterCollection := budget.RetainedPayloads().Used()
	wantDelta := pageBytes + int64(len("nested-cursor")) + 4*threadIndexEntryBytes
	if delta := usedDuringNested - usedAfterCollection; delta != wantDelta {
		t.Fatalf("pending/cursor accounting delta=%d, want %d; during=%d after=%d", delta, wantDelta,
			usedDuringNested, usedAfterCollection)
	}
	collection.Release()
	if budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("retained bytes after collection release=%d", budget.RetainedPayloads().Used())
	}
}

func TestGraphQLParserValuePreservesCheckpointCancellation(t *testing.T) {
	interruption := transportError(ErrorCanceled, OperationBudget, 0, 0)
	checks := 0
	parser := &graphqlJSONParser{tokens: 63, check: func() error {
		checks++
		if checks == 2 {
			return interruption
		}
		return nil
	}}
	position := 0
	if err := parser.value([]byte(`1`), &position, 1); err != interruption {
		t.Fatalf("value error=%v, want preserved cancellation %v", err, interruption)
	}
}

func TestGraphQLParserObjectPreservesMemberCheckpointDeadline(t *testing.T) {
	interruption := transportError(ErrorDeadline, OperationBudget, 0, 0)
	checks := 0
	parser := &graphqlJSONParser{tokens: 63, check: func() error {
		checks++
		if checks == 2 {
			return interruption
		}
		return nil
	}}
	if _, err := parser.object([]byte(`{"x":1}`), []string{"x"}, 1); err != interruption {
		t.Fatalf("object error=%v, want preserved deadline %v", err, interruption)
	}
}

func TestDecodeGraphQLEnvelopePropagatesInterruptionAfterParsedAccessEvidence(t *testing.T) {
	body := []byte(`{"data":{},"errors":[{"path":["repository","pullRequest"],"extensions":{"code":"FORBIDDEN"}},{"message":"` +
		strings.Repeat("x", 8192) + `"}]}`)
	baselineChecks := 0
	if _, err := decodeGraphQLEnvelope(body, func() error {
		baselineChecks++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	interruption := transportError(ErrorCanceled, OperationBudget, 0, 0)
	found := false
	for checkpoint := 1; checkpoint <= baselineChecks; checkpoint++ {
		checks := 0
		envelope, err := decodeGraphQLEnvelope(body, func() error {
			checks++
			if checks == checkpoint {
				return interruption
			}
			return nil
		})
		if err == interruption && envelope.errorCount >= 1 &&
			graphqlOperationAccessClass(envelope, "repository", "pullRequest") == ErrorPermissionDenied {
			if envelope.errorsState != graphqlErrorsMalformed ||
				graphqlOperationAccessClass(envelope, "repository", "pullRequest") != ErrorPermissionDenied {
				t.Fatalf("partial envelope lost access evidence: state=%d count=%d access=%q", envelope.errorsState,
					envelope.errorCount, graphqlOperationAccessClass(envelope, "repository", "pullRequest"))
			}
			found = true
			break
		}
	}
	if !found {
		t.Fatal("no controlled checkpoint propagated cancellation after retaining the first structured access error")
	}
}

func TestGraphQLParserStringPreservesLongScanDeadline(t *testing.T) {
	interruption := transportError(ErrorDeadline, OperationBudget, 0, 0)
	checks := 0
	parser := &graphqlJSONParser{check: func() error {
		checks++
		if checks == 2 {
			return interruption
		}
		return nil
	}}
	position := 0
	input := []byte(`"` + strings.Repeat("a", 8192) + `"`)
	if err := parser.string(input, &position); err != interruption {
		t.Fatalf("string error=%v, want preserved deadline %v", err, interruption)
	}
}

func TestGraphQLErrorPathPreservesCheckpointCancellation(t *testing.T) {
	interruption := transportError(ErrorCanceled, OperationBudget, 0, 0)
	parser := &graphqlJSONParser{check: func() error { return interruption }}
	_, _, err := parser.path([]byte(`[` + `"node"` + `,` + `"comments"` + `,0]`))
	if err != interruption {
		t.Fatalf("path error=%v, want preserved cancellation %v", err, interruption)
	}
}

func TestCommentNestedFieldParsingPreservesWorkInterruption(t *testing.T) {
	interruption := transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	valid := graphqlJSONField{state: ThreadFieldValid, raw: []byte(`{"login":"reviewer"}`)}
	parser := &graphqlJSONParser{check: func() error { return interruption }}
	if _, err := parser.authorLogin(valid); err != interruption {
		t.Fatalf("author parsing error=%v, want preserved resource limit %v", err, interruption)
	}
	parser = &graphqlJSONParser{check: func() error { return interruption }}
	if _, err := parser.replyTo(graphqlJSONField{state: ThreadFieldValid, raw: []byte(`{"id":"comment-root"}`)}); err != interruption {
		t.Fatalf("reply parsing error=%v, want preserved resource limit %v", err, interruption)
	}
	parser = &graphqlJSONParser{}
	if field, err := parser.authorLogin(graphqlJSONField{state: ThreadFieldValid, raw: []byte(`{"login":`)}); err != nil || field.state != ThreadFieldInvalid {
		t.Fatalf("malformed author field=%q error=%v; malformed input should remain a field observation", field.state, err)
	}
}

func TestCollectReviewThreadsFinalCheckPreservesPartialEvidenceOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	requests := 0
	body := testOuterThreadPage([]string{
		testThreadNode("thread-A", testCommentsConnection(nil, false, "null")),
	}, false, "null", "PR_node", testHeadSHA,
		`,"errors":[{"path":["repository","pullRequest","reviewThreads","nodes",0,"isResolved"]}]`)
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requests++
		return successResponse(request, body), nil
	})
	clockCalls := 0
	source, err := NewIdentitySourceWithClock(client, func() time.Time {
		clockCalls++
		if clockCalls == 2 {
			cancel()
		}
		return fixedCommentClock()
	})
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(ctx, testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || requests != 1 || collection.Coverage() != ThreadCollectionPartial ||
		collection.ThreadCount() != 1 || !collectionHasThreadIssue(collection, ThreadIssueCanceled) {
		t.Fatalf("requests=%d coverage=%q threads=%d issues=%v err=%v", requests, collection.Coverage(),
			collection.ThreadCount(), collection.Issues(), err)
	}
}

func TestCollectReviewThreadsFinalCheckPreservesPartialEvidenceOnReserveExhaustion(t *testing.T) {
	budget := testBudget(t)
	current := time.Now()
	budget.now = func() time.Time { return current }
	requests := 0
	body := testOuterThreadPage([]string{
		testThreadNode("thread-A", testCommentsConnection(nil, false, "null")),
	}, false, "null", "PR_node", testHeadSHA,
		`,"errors":[{"path":["repository","pullRequest","reviewThreads","nodes",0,"isResolved"]}]`)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requests++
		return successResponse(request, body), nil
	})
	clockCalls := 0
	source, err := NewIdentitySourceWithClock(client, func() time.Time {
		clockCalls++
		if clockCalls == 2 {
			current = budget.Deadline().Add(-finalTimeReserve)
		}
		return fixedCommentClock()
	})
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || requests != 1 || collection.Coverage() != ThreadCollectionPartial ||
		collection.ThreadCount() != 1 || !collectionHasThreadIssue(collection, ThreadIssueResourceLimit) {
		t.Fatalf("requests=%d coverage=%q threads=%d issues=%v err=%v", requests, collection.Coverage(),
			collection.ThreadCount(), collection.Issues(), err)
	}
}

func TestCollectReviewThreadsFinalCheckHonorsEarlierCallerDeadline(t *testing.T) {
	budget := testBudget(t)
	current := time.Now()
	budget.now = func() time.Time { return current }
	callerDeadline := time.Now().Add(30 * time.Second)
	ctx, cancel := context.WithDeadline(context.Background(), callerDeadline)
	defer cancel()
	requests := 0
	body := testOuterThreadPage([]string{
		testThreadNode("thread-A", testCommentsConnection(nil, false, "null")),
	}, false, "null", "PR_node", testHeadSHA,
		`,"errors":[{"path":["repository","pullRequest","reviewThreads","nodes",0,"isResolved"]}]`)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requests++
		return successResponse(request, body), nil
	})
	clockCalls := 0
	source, err := NewIdentitySourceWithClock(client, func() time.Time {
		clockCalls++
		if clockCalls == 2 {
			current = callerDeadline.Add(-finalTimeReserve)
		}
		return fixedCommentClock()
	})
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreads(ctx, testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || requests != 1 || collection.Coverage() != ThreadCollectionPartial ||
		collection.ThreadCount() != 1 || !collectionHasThreadIssue(collection, ThreadIssueResourceLimit) {
		t.Fatalf("requests=%d coverage=%q threads=%d issues=%v err=%v", requests, collection.Coverage(),
			collection.ThreadCount(), collection.Issues(), err)
	}
}

func TestDecodeOuterThreadResponseReleasesPayloadAndBorrowedEnvelope(t *testing.T) {
	budget := testBudget(t)
	body := testOuterThreadPage([]string{
		testThreadNode("thread-A", testCommentsConnection(nil, false, "null")),
	}, false, "null", "PR_node", testHeadSHA, "")
	lease, err := budget.RetainedPayloads().Reserve(int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	payload := &Payload{state: &payloadState{data: body, lease: lease}}
	page, envelope, decodeErr, unlocalizable := decodeOuterThreadResponse(Response{Payload: payload}, 1,
		reviewThreadAcquisitionLimit, ports.NewReviewCommentAdmission(), nil)
	if decodeErr != nil || unlocalizable || envelope.data != nil || len(payload.Bytes()) != 0 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("decodeErr=%v unlocalizable=%t envelopeData=%d payload=%d retained=%d", decodeErr,
			unlocalizable, len(envelope.data), len(payload.Bytes()), budget.RetainedPayloads().Used())
	}
	if len(page.threads) != 1 || page.threads[0].observation.nodeID.State() != ThreadFieldValid {
		t.Fatalf("normalized page did not survive raw payload release: %#v", page)
	}
}

func testJSONString(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func testOuterThreadPage(nodes []string, hasNext bool, cursorJSON, prID, headSHA, suffix string) []byte {
	return []byte(`{"data":{"repository":{"pullRequest":{"id":` + testJSONString(prID) + `,"headRefOid":` + testJSONString(headSHA) +
		`,"reviewThreads":{"nodes":[` + strings.Join(nodes, ",") + `],"pageInfo":{"hasNextPage":` + fmt.Sprint(hasNext) +
		`,"endCursor":` + cursorJSON + `}}}}}` + suffix + `}`)
}

func testThreadNode(id, commentsJSON string) string {
	return `{"id":` + testJSONString(id) + `,"isResolved":false,"isOutdated":false,"path":"src/test.go","subjectType":"LINE","diffSide":"RIGHT","startDiffSide":"RIGHT","originalLine":5,"originalStartLine":null,"comments":` + commentsJSON + `}`
}

func testCommentsConnection(comments []string, hasNext bool, cursorJSON string) string {
	return `{"nodes":[` + strings.Join(comments, ",") + `],"pageInfo":{"hasNextPage":` + fmt.Sprint(hasNext) + `,"endCursor":` + cursorJSON + `}}`
}

func testThreadComment(id, databaseID, replyToJSON string) string {
	return `{"id":` + testJSONString(id) + `,"databaseId":` + databaseID + `,"author":{"login":"reviewer"},"createdAt":"2026-11-27T10:00:00Z","replyTo":` + replyToJSON + `}`
}

func testNestedThreadPage(threadID string, comments []string, hasNext bool, cursorJSON string) []byte {
	return []byte(`{"data":{"node":{"id":` + testJSONString(threadID) + `,"isResolved":false,"isOutdated":false,"path":"src/test.go","subjectType":"LINE","diffSide":"RIGHT","startDiffSide":"RIGHT","originalLine":5,"originalStartLine":null,"comments":` + testCommentsConnection(comments, hasNext, cursorJSON) + `}}}`)
}

func collectionHasThreadIssue(collection *ReviewThreadsCollection, want ThreadIssueKind) bool {
	for _, issue := range collection.Issues() {
		if issue.Kind() == want {
			return true
		}
	}
	return false
}
