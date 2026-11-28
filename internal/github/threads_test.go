package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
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
