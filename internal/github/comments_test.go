package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func TestCollectReviewCommentsKeepsEarlierPageWhenLaterPageFails(t *testing.T) {
	var requestedPages []string
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		page := request.URL.Query().Get("page")
		if page == "" {
			page = "1"
		}
		requestedPages = append(requestedPages, page)
		if page == "1" {
			response := successResponse(request, []byte(`[{"id":9007199254740993,"node_id":"opaque-root","in_reply_to_id":null}]`))
			response.Header.Set("Link", "<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; rel=\"next\"")
			return response, nil
		}
		response := successResponse(request, []byte(`{"message":"synthetic failure"}`))
		response.StatusCode = http.StatusUnprocessableEntity
		return response, nil
	})
	source, err := NewIdentitySourceWithClock(client, func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) })
	if err != nil {
		t.Fatal(err)
	}
	identity := testPublicPRIdentity(t)

	collection, err := source.CollectReviewComments(context.Background(), identity)
	if collection == nil {
		t.Fatal("partial result is nil after a later page failure")
	}
	if coverage, count := collection.Coverage(), collection.ObservationCount(); coverage != ReviewCommentsPartial || count != 1 || err == nil {
		t.Fatalf("later page failure produced coverage=%q observations=%d err=%t, want partial/1/error", coverage, count, err != nil)
	}
	observation := mustCommentObservation(t, collection, 0)
	if id, ok := observation.RESTID().Value(); !ok || id != "9007199254740993" {
		t.Fatalf("exact REST ID = %q, valid=%t, want exact decimal identity", id, ok)
	}
	if node, ok := observation.NodeID().Value(); !ok || node != "opaque-root" {
		t.Fatalf("opaque node ID = %q, valid=%t", node, ok)
	}
	if head, observedAt, ok := collection.PublicPRObservation(); !ok || head.String() != testHeadSHA || !observedAt.Equal(identity.ObservedAt()) {
		t.Fatalf("public PR provenance head=%q observed=%s valid=%t", head.String(), observedAt, ok)
	}
	if len(requestedPages) != 2 || requestedPages[0] != "1" || requestedPages[1] != "2" {
		t.Fatalf("requested pages = %v, want [1 2]", requestedPages)
	}
	collection.Release()
}

func TestCollectReviewCommentsRejectsRepeatedPageBeforeAnotherRequest(t *testing.T) {
	var requestedPages []string
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		page := request.URL.Query().Get("page")
		if page == "" {
			page = "1"
		}
		requestedPages = append(requestedPages, page)
		response := successResponse(request, []byte(`[]`))
		response.Header.Set("Link", "<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=1&per_page=100>; rel=\"next\"")
		return response, nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("repeated-page result is nil")
	}
	defer collection.Release()
	if collection.Coverage() != ReviewCommentsPartial || err == nil {
		t.Fatalf("repeated page produced coverage=%q err=%v, want partial with error", collection.Coverage(), err)
	}
	if len(requestedPages) != 1 || requestedPages[0] != "1" {
		t.Fatalf("requests = %v, rejected next page must not be fetched", requestedPages)
	}
	if !collectionHasIssue(collection, ReviewCommentIssueRepeatedPage) {
		t.Fatalf("issues = %v, want repeated-page issue", collection.Issues())
	}
}

func TestCommentsLinkParserHandlesBoundedRFC8288Subset(t *testing.T) {
	tests := []struct {
		name      string
		values    [][]byte
		wantNext  string
		wantFound bool
		wantIssue error
	}{
		{
			name: "multiple field values and relation tokens",
			values: [][]byte{
				[]byte(`<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; title="first, page"; rel="prev NEXT"`),
				[]byte(`<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=20&per_page=100>; rel=last`),
			},
			wantNext:  "https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100",
			wantFound: true,
		},
		{
			name:      "multiple link values with escaped quoted parameter",
			values:    [][]byte{[]byte(`<https://example.invalid/first>; title="a, b; \\\"quoted\\\""; rel=prev, <https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=3&per_page=100>; rel="next last"`)},
			wantNext:  "https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=3&per_page=100",
			wantFound: true,
		},
		{
			name:   "valid terminal relation set",
			values: [][]byte{[]byte(`<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=1&per_page=100>; rel="first prev"`)},
		},
		{name: "missing opening bracket", values: [][]byte{[]byte(`https://example.invalid; rel=next`)}, wantIssue: errCommentsLinkSyntax},
		{name: "missing closing bracket", values: [][]byte{[]byte(`<https://example.invalid; rel=next`)}, wantIssue: errCommentsLinkSyntax},
		{name: "unterminated quoted value", values: [][]byte{[]byte(`<https://example.invalid>; title="unterminated; rel=next`)}, wantIssue: errCommentsLinkSyntax},
		{name: "duplicate next token", values: [][]byte{[]byte(`<https://example.invalid>; rel="next NEXT"`)}, wantIssue: errCommentsLinkAmbiguous},
		{name: "conflicting next links", values: [][]byte{[]byte(`<https://example.invalid/one>; rel=next, <https://example.invalid/two>; rel=next`)}, wantIssue: errCommentsLinkAmbiguous},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gotURL, gotFound, err := parseCommentsLinkValues(test.values)
			if test.wantIssue != nil {
				if !errors.Is(err, test.wantIssue) {
					t.Fatalf("parse error = %v, want %v", err, test.wantIssue)
				}
				return
			}
			if err != nil || gotURL != test.wantNext || gotFound != test.wantFound {
				t.Fatalf("parse result url=%q found=%t err=%v, want url=%q found=%t", gotURL, gotFound, err, test.wantNext, test.wantFound)
			}
		})
	}
}

func TestCollectReviewCommentsRejectsUnsafeOrNonProgressingNextURLs(t *testing.T) {
	unsafeURLs := []struct {
		name string
		url  string
	}{
		{name: "cross host", url: "https://evil.example/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100"},
		{name: "wrong repository", url: "https://api.github.com/repos/Other/Repo_Name/pulls/42/comments?page=2&per_page=100"},
		{name: "wrong pull request", url: "https://api.github.com/repos/Owner/Repo_Name/pulls/43/comments?page=2&per_page=100"},
		{name: "userinfo", url: "https://name@api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100"},
		{name: "explicit port", url: "https://api.github.com:443/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100"},
		{name: "fragment", url: "https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100#fragment"},
		{name: "encoded path separator", url: "https://api.github.com/repos/Owner/Repo_Name/pulls%2F42/comments?page=2&per_page=100"},
		{name: "duplicate query", url: "https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&page=3&per_page=100"},
		{name: "overflowing page", url: "https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=999999999999999999999&per_page=100"},
		{name: "skipped page", url: "https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=3&per_page=100"},
	}
	for _, test := range unsafeURLs {
		t.Run(test.name, func(t *testing.T) {
			var requestedPages []string
			client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				page := request.URL.Query().Get("page")
				if page == "" {
					page = "1"
				}
				requestedPages = append(requestedPages, page)
				response := successResponse(request, []byte(`[]`))
				response.Header.Set("Link", "<"+test.url+">; rel=next")
				return response, nil
			})
			source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
			if err != nil {
				t.Fatal(err)
			}
			collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
			if collection == nil {
				t.Fatal("invalid-next collection is nil")
			}
			defer collection.Release()
			if err == nil || collection.Coverage() != ReviewCommentsPartial || len(requestedPages) != 1 || requestedPages[0] != "1" {
				t.Fatalf("invalid next result coverage=%q requests=%v err=%v", collection.Coverage(), requestedPages, err)
			}
			if !collectionHasIssue(collection, ReviewCommentIssueInvalidNextDestination) && !collectionHasIssue(collection, ReviewCommentIssueNonContiguousPage) {
				t.Fatalf("issues %v do not identify destination or progress rejection", collection.Issues())
			}
		})
	}
}

func TestCollectReviewCommentsAcceptsMultipleLinkFieldValues(t *testing.T) {
	var requestedPages []string
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		page := request.URL.Query().Get("page")
		if page == "" {
			page = "1"
		}
		requestedPages = append(requestedPages, page)
		response := successResponse(request, []byte(`[]`))
		if page == "1" {
			response.Header.Add("Link", `<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; title="next, page"; rel="prev next"`)
			response.Header.Add("Link", `<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=20&per_page=100>; rel=last`)
		}
		return response, nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err != nil || collection.Coverage() != ReviewCommentsComplete || len(requestedPages) != 2 || requestedPages[0] != "1" || requestedPages[1] != "2" {
		t.Fatalf("multiple field values result coverage=%q requests=%v err=%v", collection.Coverage(), requestedPages, err)
	}
}

func TestCollectReviewCommentsRequiresOneUnambiguousNextRelation(t *testing.T) {
	tests := []struct {
		name         string
		link         string
		wantCoverage ReviewCommentsCoverage
		wantIssue    ReviewCommentIssueKind
		wantError    bool
	}{
		{
			name:         "terminal last relation is not a fallback",
			link:         `<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=20&per_page=100>; rel=last`,
			wantCoverage: ReviewCommentsComplete,
		},
		{
			name:         "conflicting next relations fail closed",
			link:         `<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; rel=next, <https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=3&per_page=100>; rel=next`,
			wantCoverage: ReviewCommentsPartial,
			wantIssue:    ReviewCommentIssueAmbiguousNextRelation,
			wantError:    true,
		},
		{
			name:         "malformed quote is not terminal",
			link:         `<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; title="bad; rel=next`,
			wantCoverage: ReviewCommentsPartial,
			wantIssue:    ReviewCommentIssueInvalidLinkSyntax,
			wantError:    true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var requestedPages []string
			client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				page := request.URL.Query().Get("page")
				if page == "" {
					page = "1"
				}
				requestedPages = append(requestedPages, page)
				response := successResponse(request, []byte(`[]`))
				response.Header.Set("Link", test.link)
				return response, nil
			})
			source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
			if err != nil {
				t.Fatal(err)
			}
			collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
			if collection == nil {
				t.Fatal("collection is nil")
			}
			defer collection.Release()
			if collection.Coverage() != test.wantCoverage || (err != nil) != test.wantError || len(requestedPages) != 1 || requestedPages[0] != "1" {
				t.Fatalf("Link decision coverage=%q requests=%v err=%v", collection.Coverage(), requestedPages, err)
			}
			if test.wantIssue != "" && !collectionHasIssue(collection, test.wantIssue) {
				t.Fatalf("Link issue missing: got %v, want %q", collection.Issues(), test.wantIssue)
			}
		})
	}
}

func TestCollectReviewCommentsRejectsInvalidLinkMetadataState(t *testing.T) {
	var requested int
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requested++
		response := successResponse(request, []byte(`[]`))
		response.Header.Set("Link", strings.Repeat("x", maxCommentsLinkBytes+1))
		return response, nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || collection.Coverage() != ReviewCommentsPartial || requested != 1 || !collectionHasIssue(collection, ReviewCommentIssueInvalidLinkMetadata) {
		t.Fatalf("invalid Link state result coverage=%q requests=%d issues=%v err=%v", collection.Coverage(), requested, collection.Issues(), err)
	}
}

func TestCollectReviewCommentsStopsOnCancellationBetweenPages(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var requestedPages []string
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		page := request.URL.Query().Get("page")
		if page == "" {
			page = "1"
		}
		requestedPages = append(requestedPages, page)
		response := successResponse(request, []byte(`[{"id":1,"node_id":"first-page"}]`))
		response.Header.Set("Link", "<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; rel=next")
		if page == "1" {
			response.Body = &cancelOnCloseBody{ReadCloser: response.Body, cancel: cancel}
		}
		return response, nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(ctx, testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || collection.Coverage() != ReviewCommentsPartial || len(requestedPages) != 1 ||
		collection.ObservationCount() != 1 || !collectionHasIssue(collection, ReviewCommentIssueCanceled) {
		t.Fatalf("canceled traversal coverage=%q pages=%v records=%d issues=%v err=%v", collection.Coverage(), requestedPages, collection.ObservationCount(), collection.Issues(), err)
	}
}

func TestCollectReviewCommentsTreatsAuthenticationRejectionAfterDataAsFatal(t *testing.T) {
	var requestedPages []string
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		page := request.URL.Query().Get("page")
		if page == "" {
			page = "1"
		}
		requestedPages = append(requestedPages, page)
		if page == "1" {
			response := successResponse(request, []byte(`[{"id":1,"node_id":"private-canary"}]`))
			response.Header.Set("Link", "<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; rel=next")
			return response, nil
		}
		response := successResponse(request, []byte(`{"message":"auth-canary"}`))
		response.StatusCode = http.StatusUnauthorized
		return response, nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("fatal collection is nil")
	}
	defer collection.Release()
	var collectionErr *ReviewCommentsCollectionError
	if !errors.As(err, &collectionErr) || !collectionErr.Fatal() || collectionErr.FailureClass() != ErrorAuthenticationRejected ||
		collection.Coverage() != ReviewCommentsFatal || collection.ObservationCount() != 0 || len(requestedPages) != 2 {
		t.Fatalf("authentication rejection result coverage=%q records=%d pages=%v err=%v", collection.Coverage(), collection.ObservationCount(), requestedPages, err)
	}
	if strings.Contains(fmt.Sprint(collection, err, collection.Issues()), "auth-canary") || strings.Contains(fmt.Sprint(collection, err, collection.Issues()), "private-canary") {
		t.Fatal("fatal result formatting disclosed upstream canary data")
	}
}

func TestCollectReviewCommentsRetainedBudgetFailureKeepsEarlierAdmittedRecord(t *testing.T) {
	budget := testBudget(t)
	identity := testPublicPRIdentity(t)
	probe, err := newReviewCommentsCollection(identity, fixedCommentClock(), budget.RetainedPayloads())
	if err != nil {
		t.Fatal(err)
	}
	baseBytes := probe.state.lease.Size()
	if !reserveReviewCommentSliceGrowth(probe.state, &reviewCommentRetention{}, 1) {
		t.Fatal("could not measure bounded observation slice reservation")
	}
	sliceBytes := probe.state.lease.Size() - baseBytes
	probe.Release()
	firstElement := []byte(`{"id":1,"node_id":"one"}`)
	tokens := 0
	first := decodeReviewCommentElement(firstElement, &tokens, 2)
	if !first.usable {
		t.Fatal("test observation is not usable")
	}
	body := []byte(`[{"id":1,"node_id":"one"},{"id":2,"node_id":"two"}]`)
	firstCost := sliceBytes + reviewCommentStringBytes(first.observation) + 2*reviewCommentIndexEntryBytes
	reservedForCollection := baseBytes + int64(len(body)) + firstCost
	if reservedForCollection >= retainedPayloadLimit {
		t.Fatalf("test reservation unexpectedly exceeds budget: %d", reservedForCollection)
	}
	blocker, err := budget.RetainedPayloads().Reserve(retainedPayloadLimit - reservedForCollection)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Release()
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		return successResponse(request, body), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), identity)
	if collection == nil {
		t.Fatal("budget-limited collection is nil")
	}
	if err == nil || collection.Coverage() != ReviewCommentsPartial || collection.ObservationCount() != 1 ||
		collection.Counts().RawCommentElements != 2 || collection.Counts().UsableObservations != 2 ||
		collection.Counts().UnusableObservations != 0 || !collectionHasIssue(collection, ReviewCommentIssueResourceLimit) {
		collection.Release()
		t.Fatalf("budget-limited result coverage=%q counts=%+v err=%v", collection.Coverage(), collection.Counts(), err)
	}
	usedWithCollection := budget.RetainedPayloads().Used()
	collection.Release()
	if budget.RetainedPayloads().Used() != blocker.Size() {
		t.Fatalf("collection release changed unrelated reservation: used=%d blocker=%d", budget.RetainedPayloads().Used(), blocker.Size())
	}
	if usedWithCollection <= blocker.Size() {
		t.Fatalf("collection reservation was not held before release: used=%d blocker=%d", usedWithCollection, blocker.Size())
	}
}

func TestCollectReviewCommentsReleasesPagePayloadBeforeNextRequest(t *testing.T) {
	budget := testBudget(t)
	body := []byte(`[{"id":1,"node_id":"kept","body":"` + strings.Repeat("x", 256<<10) + `"}]`)
	var nextRequestBudget int64 = -1
	var requested int
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requested++
		if requested == 2 {
			nextRequestBudget = budget.RetainedPayloads().Used()
		}
		response := successResponse(request, body)
		if requested == 1 {
			response.Header.Set("Link", "<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; rel=next")
		}
		return response, nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err != nil || collection.Coverage() != ReviewCommentsComplete || requested != 2 || nextRequestBudget < 0 || nextRequestBudget >= int64(len(body)) {
		t.Fatalf("page release result coverage=%q requests=%d next-request-retained=%d body=%d err=%v", collection.Coverage(), requested, nextRequestBudget, len(body), err)
	}
}

type cancelOnCloseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (body *cancelOnCloseBody) Close() error {
	err := body.ReadCloser.Close()
	body.cancel()
	return err
}

func TestCollectReviewCommentsKeepsConflictingRESTIdentitiesSeparate(t *testing.T) {
	var requestedPages []string
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		page := request.URL.Query().Get("page")
		if page == "" {
			page = "1"
		}
		requestedPages = append(requestedPages, page)
		if page == "1" {
			response := successResponse(request, []byte(`[{"id":7,"node_id":"opaque-a","in_reply_to_id":null}]`))
			response.Header.Set("Link", "<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; rel=\"next\"")
			return response, nil
		}
		return successResponse(request, []byte(`[{"id":7,"node_id":"opaque-b","in_reply_to_id":null}]`)), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("identity-conflict result is nil")
	}
	defer collection.Release()
	observations := commentObservations(t, collection)
	if collection.Coverage() != ReviewCommentsPartial || err == nil || len(observations) != 2 {
		t.Fatalf("conflict result coverage=%q observations=%d err=%t, want partial/two/error", collection.Coverage(), len(observations), err != nil)
	}
	if !observations[0].IdentityConflicted() || !observations[1].IdentityConflicted() ||
		collection.Counts().ConflictedObservations != 2 || !collectionHasIssue(collection, ReviewCommentIssueIdentityConflict) {
		t.Fatalf("conflicting observations were not preserved and marked: counts=%+v issues=%v", collection.Counts(), collection.Issues())
	}
}

func TestCollectReviewCommentsPreservesMalformedParentAsUnknown(t *testing.T) {
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return successResponse(request, []byte(`[{"id":17,"node_id":"opaque-reply","in_reply_to_id":0}]`)), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("comment result is nil")
	}
	defer collection.Release()
	if err != nil || collection.Coverage() != ReviewCommentsComplete || collection.ObservationCount() != 1 {
		t.Fatalf("valid page produced coverage=%q records=%d err=%v", collection.Coverage(), collection.ObservationCount(), err)
	}
	comment := mustCommentObservation(t, collection, 0)
	if comment.Relation() != ReviewCommentUnknown || comment.ParentRESTID().State() != CommentFieldInvalid {
		t.Fatalf("malformed parent became %q with state %q; want unknown/invalid", comment.Relation(), comment.ParentRESTID().State())
	}
}

func TestCollectReviewCommentsPreservesReplyOrderAnchorFieldsAndBotAuthor(t *testing.T) {
	body := `[` +
		`{"id":11,"node_id":"opaque-reply","in_reply_to_id":10,"user":{"login":"ci-helper[bot]"},"created_at":"2026-11-27T12:34:56+02:30","original_commit_id":"` + testOwnerSHA + `","commit_id":"` + testHeadSHA + `","path":"src/雪 #?.go","side":"LEFT","start_side":"RIGHT","subject_type":"line","original_line":12,"original_start_line":10},` +
		`{"id":12,"node_id":"opaque-orphan-reply","in_reply_to_id":999},` +
		`{"id":10,"node_id":"opaque-root"},` +
		`{"id":9007199254740993,"node_id":"opaque-null-root","in_reply_to_id":null}]`
	collection := collectCommentBody(t, []byte(body))
	defer collection.Release()
	if collection.Coverage() != ReviewCommentsComplete || collection.ObservationCount() != 4 {
		t.Fatalf("collection coverage=%q records=%d", collection.Coverage(), collection.ObservationCount())
	}
	reply := mustCommentObservation(t, collection, 0)
	if reply.Relation() != ReviewCommentReply {
		t.Fatalf("first record relation=%q, want reply before its root", reply.Relation())
	}
	if parent, ok := reply.ParentRESTID().Value(); !ok || parent != "10" {
		t.Fatalf("reply parent=%q valid=%t, want exact id 10", parent, ok)
	}
	author, authorOK := reply.AuthorLogin().Value()
	login, loginOK := author.Value()
	if !authorOK || !loginOK || login != "ci-helper[bot]" {
		t.Fatalf("bot author login=%q valid=%t/%t", login, authorOK, loginOK)
	}
	createdAt, ok := reply.CreatedAt().Value()
	if !ok || !createdAt.Equal(time.Date(2026, 11, 27, 10, 4, 56, 0, time.UTC)) {
		t.Fatalf("created_at=%s valid=%t, want normalized UTC observation", createdAt, ok)
	}
	anchor := reply.Anchor()
	original, originalOK := anchor.OriginalCommitID().Value()
	comment, commentOK := anchor.CommentCommitID().Value()
	if !originalOK || !commentOK || original.String() != testOwnerSHA || comment.String() != testHeadSHA || original == comment {
		t.Fatalf("original/comment commit observation mismatch original=%q comment=%q", original.String(), comment.String())
	}
	path, pathOK := anchor.Path().Value()
	if !pathOK || path.String() != "src/雪 #?.go" {
		t.Fatalf("Unicode path=%q valid=%t", path.String(), pathOK)
	}
	if side, sideOK := anchor.Side().Value(); !sideOK || side != domain.SideLeft {
		t.Fatalf("side=%v valid=%t, want explicit LEFT", side, sideOK)
	}
	if startSide, startSideOK := anchor.StartSide().Value(); !startSideOK || startSide != domain.SideRight {
		t.Fatalf("start_side=%v valid=%t, want explicit RIGHT", startSide, startSideOK)
	}
	lineRange, rangeOK := anchor.NormalizedRange().Value()
	if !rangeOK || lineRange.Start != 10 || lineRange.End != 12 {
		t.Fatalf("normalized original range=%+v valid=%t, want [10,12]", lineRange, rangeOK)
	}
	orphan := mustCommentObservation(t, collection, 1)
	if orphan.Relation() != ReviewCommentReply {
		t.Fatal("valid parent identity was not preserved for an uncollected parent")
	}
	if parent, ok := orphan.ParentRESTID().Value(); !ok || parent != "999" {
		t.Fatalf("orphan parent=%q valid=%t, want preserved exact id 999", parent, ok)
	}
	root := mustCommentObservation(t, collection, 2)
	if root.Relation() != ReviewCommentRoot || root.ParentRESTID().State() != CommentFieldMissing ||
		root.AuthorLogin().State() != CommentFieldMissing || root.CreatedAt().State() != CommentFieldMissing {
		t.Fatal("absent parent was not retained as an absent-parent root")
	}
	if mustCommentObservation(t, collection, 3).Relation() != ReviewCommentRoot ||
		mustCommentObservation(t, collection, 3).ParentRESTID().State() != CommentFieldNull {
		t.Fatal("null parent was not retained as an explicit-null root")
	}
	counts := collection.Counts()
	if counts.KnownReplies != 2 || counts.KnownRoots != 2 || counts.UnknownRelationships != 0 {
		t.Fatalf("relationship counters=%+v", counts)
	}
}

func TestCollectReviewCommentsDeduplicatesExactVersionsAndPreservesAllConflictKinds(t *testing.T) {
	var requested int
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requested++
		if requested == 1 {
			response := successResponse(request, []byte(`[{"id":1,"node_id":"node-a","in_reply_to_id":null},{"id":2,"node_id":"node-b","in_reply_to_id":null}]`))
			response.Header.Set("Link", "<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; rel=next")
			return response, nil
		}
		return successResponse(request, []byte(`[{"id":1,"node_id":"node-a","in_reply_to_id":null},{"id":2,"node_id":"node-b","in_reply_to_id":null,"user":{"login":"changed[bot]"}},{"id":3,"node_id":"node-c","in_reply_to_id":null}]`)), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	observations := commentObservations(t, collection)
	counts := collection.Counts()
	if err == nil || collection.Coverage() != ReviewCommentsPartial || requested != 2 || len(observations) != 4 {
		t.Fatalf("dedupe/conflict result coverage=%q requests=%d records=%d err=%v", collection.Coverage(), requested, len(observations), err)
	}
	if counts.RawCommentElements != 5 || counts.UsableObservations != 5 || counts.ExactDuplicateObservations != 1 ||
		counts.RetainedRecords != 4 || counts.KnownRoots != 5 || counts.ConflictedObservations != 2 {
		t.Fatalf("dedupe/conflict counters=%+v", counts)
	}
	for _, idIndex := range []int{1, 2} {
		id, ok := observations[idIndex].RESTID().Value()
		if !ok || id != "2" || !observations[idIndex].IdentityConflicted() {
			t.Fatalf("conflict record at %d = id %q valid=%t conflicted=%t", idIndex, id, ok, observations[idIndex].IdentityConflicted())
		}
	}
	firstID, _ := observations[0].RESTID().Value()
	lastID, _ := observations[3].RESTID().Value()
	if firstID != "1" || lastID != "3" || observations[0].IdentityConflicted() || observations[3].IdentityConflicted() {
		t.Fatalf("stable order or unrelated identities changed: first=%q last=%q", firstID, lastID)
	}
}

func TestCollectReviewCommentsDetectsBothIdentityCollisionDirectionsAndPairConflict(t *testing.T) {
	body := `[` +
		`{"id":7,"node_id":"node-a"},` +
		`{"id":7,"node_id":"node-b"},` +
		`{"id":8,"node_id":"node-c"},` +
		`{"id":9,"node_id":"node-c"},` +
		`{"id":10,"node_id":"node-d","user":{"login":"first[bot]"}},` +
		`{"id":10,"node_id":"node-d","user":{"login":"second[bot]"}}]`
	collection := collectCommentBody(t, []byte(body))
	defer collection.Release()
	if collection.Coverage() != ReviewCommentsPartial || collection.ObservationCount() != 6 ||
		collection.Counts().ConflictedObservations != 6 || !collectionHasIssue(collection, ReviewCommentIssueIdentityConflict) {
		t.Fatalf("collision result coverage=%q counts=%+v issues=%v", collection.Coverage(), collection.Counts(), collection.Issues())
	}
	for index := 0; index < collection.ObservationCount(); index++ {
		if !mustCommentObservation(t, collection, index).IdentityConflicted() {
			t.Fatalf("collision observation %d is not marked ambiguous", index)
		}
	}
}

func TestCollectReviewCommentsRetainsInvalidFieldsWithoutFabricatingValues(t *testing.T) {
	body := []byte(`[{"id":31,"node_id":"opaque-invalid-fields","in_reply_to_id":false,"user":{"login":7},"created_at":"not-a-time","original_commit_id":null,"commit_id":"` + testHeadSHA + `","path":"src/../escape.go","side":"LEFT","subject_type":"file","original_line":-1,"body":"secret-body-canary","profile":{"token":"secret-profile-canary","nested":[{"x":1}]}}]`)
	collection := collectCommentBody(t, body)
	defer collection.Release()
	if collection.Coverage() != ReviewCommentsComplete || collection.ObservationCount() != 1 {
		t.Fatalf("independent metadata limitations made enumeration coverage=%q records=%d", collection.Coverage(), collection.ObservationCount())
	}
	comment := mustCommentObservation(t, collection, 0)
	if comment.Relation() != ReviewCommentUnknown || comment.ParentRESTID().State() != CommentFieldInvalid {
		t.Fatalf("invalid parent became relation=%q state=%q", comment.Relation(), comment.ParentRESTID().State())
	}
	if comment.AuthorLogin().State() != CommentFieldInvalid || comment.CreatedAt().State() != CommentFieldInvalid {
		t.Fatalf("invalid author/time states=%q/%q", comment.AuthorLogin().State(), comment.CreatedAt().State())
	}
	anchor := comment.Anchor()
	if anchor.OriginalCommitID().State() != CommentFieldNull || anchor.CommentCommitID().State() != CommentFieldValid ||
		anchor.Path().State() != CommentFieldInvalid || anchor.Side().State() != CommentFieldValid ||
		anchor.Subject().State() != CommentFieldValid || anchor.OriginalLine().State() != CommentFieldInvalid {
		t.Fatalf("field presence/validity was not preserved: anchor=%+v", anchor)
	}
	if _, ok := anchor.NormalizedRange().Value(); ok {
		t.Fatal("invalid original line was coerced to a valid range")
	}
	formatted := fmt.Sprintf("%v %s %s %s", collection, comment, anchor, comment.AuthorLogin())
	for _, canary := range []string{"secret-body-canary", "secret-profile-canary", "opaque-invalid-fields", "ci-helper"} {
		if strings.Contains(formatted, canary) {
			t.Fatalf("diagnostic formatting disclosed %q: %s", canary, formatted)
		}
	}
	if collection.Counts().InvalidObservations != 1 || collection.Counts().UnknownRelationships != 1 {
		t.Fatalf("invalid observation counters=%+v", collection.Counts())
	}
}

func TestCollectReviewCommentsDoesNotHideInvalidStartLineAsMissingRange(t *testing.T) {
	for _, body := range []string{
		`[{"id":40,"node_id":"start-only","subject_type":"line","original_start_line":0}]`,
		`[{"id":41,"node_id":"null-end","subject_type":"line","original_line":null,"original_start_line":0}]`,
	} {
		collection := collectCommentBody(t, []byte(body))
		comment := mustCommentObservation(t, collection, 0)
		if comment.Anchor().OriginalStartLine().State() != CommentFieldInvalid || comment.Anchor().NormalizedRange().State() != CommentFieldInvalid {
			collection.Release()
			t.Fatalf("invalid incomplete range became start=%q range=%q", comment.Anchor().OriginalStartLine().State(), comment.Anchor().NormalizedRange().State())
		}
		collection.Release()
	}
}

func TestCollectReviewCommentsRejectsMalformedPagesAndConsumedFieldAliases(t *testing.T) {
	invalidPages := []struct {
		name string
		body []byte
	}{
		{name: "wrong root", body: []byte(`{}`)},
		{name: "trailing document", body: []byte(`[] []`)},
		{name: "invalid UTF-8", body: []byte{'[', 0xff, ']'}},
		{name: "malformed element after valid prefix", body: []byte(`[{"id":1,"node_id":"first"},{`)},
	}
	for _, test := range invalidPages {
		t.Run(test.name, func(t *testing.T) {
			collection := collectCommentBody(t, test.body)
			defer collection.Release()
			if collection.Coverage() != ReviewCommentsPartial || !collectionHasIssue(collection, ReviewCommentIssueMalformedPage) {
				t.Fatalf("malformed page coverage=%q issues=%v", collection.Coverage(), collection.Issues())
			}
			if collection.ObservationCount() != 0 {
				t.Fatalf("structurally malformed page retained a valid prefix: %d", collection.ObservationCount())
			}
		})
	}
	aliases := []struct {
		name string
		body string
	}{
		{name: "duplicate consumed field", body: `[{"id":1,"id":2,"node_id":"node"}]`},
		{name: "ASCII case alias", body: `[{"ID":1,"node_id":"node"}]`},
		{name: "Unicode case alias", body: `[{"id":1,"node_id":"node","ſubject_type":"file"}]`},
		{name: "escaped duplicate alias", body: `[{"id":1,"\u0069d":2,"node_id":"node"}]`},
	}
	for _, test := range aliases {
		t.Run(test.name, func(t *testing.T) {
			collection := collectCommentBody(t, []byte(test.body))
			defer collection.Release()
			observation := mustCommentObservation(t, collection, 0)
			wantInvalidID := test.name != "Unicode case alias"
			wantIDState := CommentFieldValid
			if wantInvalidID {
				wantIDState = CommentFieldInvalid
			}
			if collection.ObservationCount() != 1 || observation.RESTID().State() != wantIDState ||
				observation.NodeID().State() != CommentFieldValid ||
				(test.name == "Unicode case alias" && (observation.Anchor().Subject().State() != CommentFieldInvalid || observation.Anchor().NormalizedRange().State() != CommentFieldInvalid)) ||
				(wantInvalidID && collection.Coverage() != ReviewCommentsPartial) {
				t.Fatalf("ambiguous alias state coverage=%q counts=%+v observations=%+v", collection.Coverage(), collection.Counts(), commentObservations(t, collection))
			}
		})
	}
}

func TestCollectReviewCommentsRejectsLossyRESTIDFormsAndCountsUnusableIdentity(t *testing.T) {
	invalidIDs := []struct {
		name string
		id   string
	}{
		{name: "fraction", id: `1.5`},
		{name: "decimal form", id: `1.0`},
		{name: "exponent", id: `1e3`},
		{name: "zero", id: `0`},
		{name: "negative", id: `-1`},
		{name: "string", id: `"1"`},
		{name: "uint64 overflow", id: `18446744073709551616`},
	}
	for _, test := range invalidIDs {
		t.Run(test.name, func(t *testing.T) {
			body := []byte(`[{"id":` + test.id + `,"node_id":"opaque"}]`)
			collection := collectCommentBody(t, body)
			defer collection.Release()
			observation := mustCommentObservation(t, collection, 0)
			if observation.RESTID().State() != CommentFieldInvalid || observation.NodeID().State() != CommentFieldValid ||
				collection.Coverage() != ReviewCommentsPartial || collection.Counts().PartialIdentityObservations != 1 {
				t.Fatalf("lossy identifier accepted: REST=%q node=%q coverage=%q counts=%+v", observation.RESTID().State(), observation.NodeID().State(), collection.Coverage(), collection.Counts())
			}
		})
	}
	collection := collectCommentBody(t, []byte(`[{"id":0,"node_id":null}]`))
	defer collection.Release()
	if collection.ObservationCount() != 0 || collection.Counts().UnusableObservations != 1 || collection.Counts().UsableObservations != 0 ||
		collection.Coverage() != ReviewCommentsPartial {
		t.Fatalf("record without trustworthy identity was fabricated: records=%d counts=%+v coverage=%q", collection.ObservationCount(), collection.Counts(), collection.Coverage())
	}
}

func TestCollectReviewCommentsPreservesCaptureIntervalAndSafeSingleLineNormalization(t *testing.T) {
	started := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	finished := started.Add(3 * time.Second)
	clockCalls := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return successResponse(request, []byte(`[{"id":1,"node_id":"single","original_commit_id":"`+testOwnerSHA+`","path":"src/a.go","side":"RIGHT","subject_type":"line","original_line":4}]`)), nil
	})
	source, err := NewIdentitySourceWithClock(client, func() time.Time {
		clockCalls++
		if clockCalls == 1 {
			return started
		}
		return finished
	})
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	first, last := collection.CaptureInterval()
	comment := mustCommentObservation(t, collection, 0)
	anchor := comment.Anchor()
	lineRange, rangeOK := anchor.NormalizedRange().Value()
	if err != nil || collection.Coverage() != ReviewCommentsComplete || !first.Equal(started) || !last.Equal(finished) ||
		!rangeOK || lineRange.Start != 4 || lineRange.End != 4 || anchor.StartSide().State() != CommentFieldMissing {
		t.Fatalf("capture/anchor result coverage=%q interval=(%s,%s) range=%+v start-side=%q err=%v", collection.Coverage(), first, last, lineRange, anchor.StartSide().State(), err)
	}
	if normalized := anchor.NormalizedDomainAnchor(); normalized.StartSide != domain.SideRight {
		t.Fatalf("C03 single-line normalization produced start side %v, want RIGHT", normalized.StartSide)
	}
}

func TestCollectReviewCommentsStopsAtOrdinaryRequestAdmissionLimit(t *testing.T) {
	budget := testBudget(t)
	var requestedPages []int
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		page := request.URL.Query().Get("page")
		pageNumber := 1
		if page != "" {
			pageNumber, _ = strconv.Atoi(page)
		}
		requestedPages = append(requestedPages, pageNumber)
		response := successResponse(request, []byte(fmt.Sprintf(`[{"id":%d,"node_id":"node-%d"}]`, pageNumber, pageNumber)))
		response.Header.Set("Link", fmt.Sprintf("<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=%d&per_page=100>; rel=next", pageNumber+1))
		return response, nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	if err == nil || collection.Coverage() != ReviewCommentsPartial || budget.RequestCount() != ordinaryRequestLimit ||
		len(requestedPages) != ordinaryRequestLimit || collection.ObservationCount() != ordinaryRequestLimit ||
		collection.Counts().RawCommentElements != ordinaryRequestLimit || !collectionHasIssue(collection, ReviewCommentIssueResourceLimit) {
		t.Fatalf("request limit result coverage=%q admitted=%d sent=%d records=%d counts=%+v err=%v", collection.Coverage(), budget.RequestCount(), len(requestedPages), collection.ObservationCount(), collection.Counts(), err)
	}
	for index, page := range requestedPages {
		if page != index+1 {
			t.Fatalf("page request %d was %d, want contiguous %d", index, page, index+1)
		}
	}
}

func collectCommentBody(t *testing.T, body []byte) *ReviewCommentsCollection {
	t.Helper()
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return successResponse(request, body), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, _ := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection result is nil")
	}
	return collection
}

func TestCollectReviewCommentsDoesNotUseHeadWhenOriginalSHAIsMissing(t *testing.T) {
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return successResponse(request, []byte(`[{"id":99,"node_id":"opaque-comment","commit_id":"`+testHeadSHA+`"}]`)), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("comment result is nil")
	}
	defer collection.Release()
	if err != nil || collection.ObservationCount() != 1 {
		t.Fatalf("collection records=%d err=%v, want one usable observation", collection.ObservationCount(), err)
	}
	anchor := mustCommentObservation(t, collection, 0).Anchor()
	if anchor.OriginalCommitID().State() != CommentFieldMissing || anchor.CommentCommitID().State() != CommentFieldValid {
		t.Fatalf("original/comment SHA states = %q/%q, want missing/valid", anchor.OriginalCommitID().State(), anchor.CommentCommitID().State())
	}
	if got, ok := anchor.CommentCommitID().Value(); !ok || got.String() != testHeadSHA {
		t.Fatalf("comment commit = %q, valid=%t", got.String(), ok)
	}
}

func TestCollectReviewCommentsDoesNotReplaceMalformedOriginalSHA(t *testing.T) {
	body := []byte(`[{"id":100,"node_id":"opaque-malformed-sha","original_commit_id":"not-a-sha","commit_id":"` + testHeadSHA + `"}]`)
	collection := collectCommentBody(t, body)
	defer collection.Release()
	if collection.Coverage() != ReviewCommentsComplete || collection.ObservationCount() != 1 {
		t.Fatalf("malformed original SHA dropped record: coverage=%q records=%d", collection.Coverage(), collection.ObservationCount())
	}
	anchor := mustCommentObservation(t, collection, 0).Anchor()
	if anchor.OriginalCommitID().State() != CommentFieldInvalid || anchor.CommentCommitID().State() != CommentFieldValid {
		t.Fatalf("malformed original/comment SHA states=%q/%q", anchor.OriginalCommitID().State(), anchor.CommentCommitID().State())
	}
}

func TestCollectReviewCommentsCompletesAtExactCapWhenPaginationEnds(t *testing.T) {
	requested := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		page, _ := strconv.Atoi(request.URL.Query().Get("page"))
		if page == 0 {
			page = 1
		}
		requested++
		response := successResponse(request, commentPageBody((page-1)*100+1, 100))
		if page < 20 {
			response.Header.Set("Link", fmt.Sprintf("<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=%d&per_page=100>; rel=\"next\"", page+1))
		}
		return response, nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("exact-cap collection is nil")
	}
	defer collection.Release()
	counts := collection.Counts()
	if err != nil || collection.Coverage() != ReviewCommentsComplete || requested != 20 ||
		counts.RawCommentElements != 2000 || counts.RetainedRecords != 2000 || collection.ObservationCount() != 2000 {
		t.Fatalf("exact-cap result coverage=%q requests=%d counts=%+v records=%d err=%v", collection.Coverage(), requested, counts, collection.ObservationCount(), err)
	}
}

func TestCollectReviewCommentsDoesNotFetchAfterCapWhenNextPageRemains(t *testing.T) {
	requestedPages := make([]string, 0, 21)
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		page := request.URL.Query().Get("page")
		if page == "" {
			page = "1"
		}
		requestedPages = append(requestedPages, page)
		pageNumber, _ := strconv.Atoi(page)
		response := successResponse(request, commentPageBody((pageNumber-1)*100+1, 100))
		response.Header.Set("Link", fmt.Sprintf("<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=%d&per_page=100>; rel=\"next\"", pageNumber+1))
		return response, nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("capped collection is nil")
	}
	defer collection.Release()
	if err == nil || collection.Coverage() != ReviewCommentsPartial || len(requestedPages) != 20 || requestedPages[19] != "20" {
		t.Fatalf("capped result coverage=%q requests=%v err=%v, want partial after page 20", collection.Coverage(), requestedPages, err)
	}
	if collection.Counts().RawCommentElements != 2000 || collection.Counts().RetainedRecords != 2000 ||
		!collectionHasIssue(collection, ReviewCommentIssueResourceLimit) {
		t.Fatalf("cap result counts=%+v issues=%v", collection.Counts(), collection.Issues())
	}
}

func TestCollectReviewCommentsCountsOnlyExaminedObservationBeyondCap(t *testing.T) {
	requested := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requested++
		return successResponse(request, commentPageBody(1, 2001)), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("over-cap collection is nil")
	}
	defer collection.Release()
	counts := collection.Counts()
	if err == nil || collection.Coverage() != ReviewCommentsPartial || requested != 1 ||
		counts.RawCommentElements != 2001 || counts.RetainedRecords != 2000 || collection.ObservationCount() != 2000 {
		t.Fatalf("over-cap result coverage=%q requests=%d counts=%+v records=%d err=%v", collection.Coverage(), requested, counts, collection.ObservationCount(), err)
	}
}

func TestReleasePartialReviewCommentsRestoresOnlyItsReservation(t *testing.T) {
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		response := successResponse(request, []byte(`[{"id":51,"node_id":"opaque-owned","in_reply_to_id":null}]`))
		response.Header.Set("Link", "<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; rel=\"next\"")
		return response, nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil || err == nil {
		t.Fatalf("partial collection=%v err=%v, want retained partial result", collection, err)
	}
	other, err := budget.RetainedPayloads().Reserve(777)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Release()
	before := budget.RetainedPayloads().Used()
	if before <= 777 {
		t.Fatalf("retained budget used=%d, want collection and independent lease", before)
	}
	borrowed := mustCommentObservation(t, collection, 0)
	borrowed.restID = CommentField[string]{state: CommentFieldInvalid}
	if _, ok := mustCommentObservation(t, collection, 0).RESTID().Value(); !ok {
		t.Fatal("mutating an accessor copy changed collection-owned observations")
	}
	collection.Release()
	if _, _, ok := collection.PublicPRObservation(); ok {
		t.Fatal("Release retained public PR provenance after returning its reservation")
	}
	if got := budget.RetainedPayloads().Used(); got != 777 {
		t.Fatalf("after collection release used=%d, want unrelated 777-byte reservation", got)
	}
	collection.Release()
	if got := budget.RetainedPayloads().Used(); got != 777 {
		t.Fatalf("after repeated release used=%d, want unrelated 777-byte reservation", got)
	}
}

func testPublicPRIdentity(t *testing.T) ports.PRIdentity {
	t.Helper()
	target := testTarget(t)
	repository, err := ports.NewPublicRepositoryIdentity(target)
	if err != nil {
		t.Fatal(err)
	}
	head, err := domain.ParseSHA(testHeadSHA)
	if err != nil {
		t.Fatal(err)
	}
	observation, err := ports.NewPRObservation(target, ports.PRStateOpen, ports.UnknownAuthorLogin(), head, time.Date(2026, 11, 27, 11, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	identity, err := ports.NewPRIdentity(repository, observation)
	if err != nil {
		t.Fatal(err)
	}
	return identity
}

func fixedCommentClock() time.Time {
	return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
}

func commentPageBody(firstID, count int) []byte {
	var body strings.Builder
	body.Grow(count * 70)
	body.WriteByte('[')
	for index := 0; index < count; index++ {
		if index > 0 {
			body.WriteByte(',')
		}
		id := firstID + index
		fmt.Fprintf(&body, `{"id":%d,"node_id":"opaque-%d","in_reply_to_id":null}`, id, id)
	}
	body.WriteByte(']')
	return []byte(body.String())
}

func collectionHasIssue(collection *ReviewCommentsCollection, want ReviewCommentIssueKind) bool {
	for _, issue := range collection.Issues() {
		if issue.Kind() == want {
			return true
		}
	}
	return false
}

func commentObservations(t *testing.T, collection *ReviewCommentsCollection) []ReviewCommentObservation {
	t.Helper()
	observations := make([]ReviewCommentObservation, collection.ObservationCount())
	for index := range observations {
		observations[index] = mustCommentObservation(t, collection, index)
	}
	return observations
}

func mustCommentObservation(t *testing.T, collection *ReviewCommentsCollection, index int) ReviewCommentObservation {
	t.Helper()
	observation, ok := collection.ObservationAt(index)
	if !ok {
		t.Fatalf("observation at index %d is unavailable", index)
	}
	return observation
}
