package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
		want      []parsedCommentsLink
		wantIssue error
	}{
		{
			name: "multiple field values and relation tokens",
			values: [][]byte{
				[]byte(`<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; title="first, page"; rel="prev NEXT"`),
				[]byte(`<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=20&per_page=100>; rel=last`),
			},
			want: []parsedCommentsLink{
				{target: "https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100", relations: commentsRelationPrev | commentsRelationNext},
				{target: "https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=20&per_page=100", relations: commentsRelationLast},
			},
		},
		{
			name:   "multiple link values with escaped quoted parameter",
			values: [][]byte{[]byte(`<https://example.invalid/first>; title="a, b; \\\"quoted\\\""; rel=prev, <https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=3&per_page=100>; rel="next last"`)},
			want: []parsedCommentsLink{
				{target: "https://example.invalid/first", relations: commentsRelationPrev},
				{target: "https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=3&per_page=100", relations: commentsRelationNext | commentsRelationLast},
			},
		},
		{
			name:   "valid terminal relation set",
			values: [][]byte{[]byte(`<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=1&per_page=100>; rel="first prev"`)},
			want:   []parsedCommentsLink{{target: "https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=1&per_page=100", relations: commentsRelationFirst | commentsRelationPrev}},
		},
		{name: "missing opening bracket", values: [][]byte{[]byte(`https://example.invalid; rel=next`)}, wantIssue: errCommentsLinkSyntax},
		{name: "missing closing bracket", values: [][]byte{[]byte(`<https://example.invalid; rel=next`)}, wantIssue: errCommentsLinkSyntax},
		{name: "unterminated quoted value", values: [][]byte{[]byte(`<https://example.invalid>; title="unterminated; rel=next`)}, wantIssue: errCommentsLinkSyntax},
		{name: "duplicate next token", values: [][]byte{[]byte(`<https://example.invalid>; rel="next NEXT"`)}, wantIssue: errCommentsLinkAmbiguous},
		{name: "duplicate recognized relation tokens", values: [][]byte{[]byte(`<https://example.invalid/one>; rel="next NEXT"`)}, wantIssue: errCommentsLinkAmbiguous},
		{name: "missing relation parameter", values: [][]byte{[]byte(`<https://example.invalid/one>; title="orphan"`)}, wantIssue: errCommentsLinkSyntax},
		{name: "unsupported anchor context", values: [][]byte{[]byte(`<https://example.invalid/one>; rel=first; anchor="https://example.invalid/context"`)}, wantIssue: errCommentsLinkContext},
		{
			name:   "conflicting next links remain available to consistency validation",
			values: [][]byte{[]byte(`<https://example.invalid/one>; rel=next, <https://example.invalid/two>; rel=next`)},
			want: []parsedCommentsLink{
				{target: "https://example.invalid/one", relations: commentsRelationNext},
				{target: "https://example.invalid/two", relations: commentsRelationNext},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseCommentsLinkValues(test.values)
			if test.wantIssue != nil {
				if !errors.Is(err, test.wantIssue) {
					t.Fatalf("parse error = %v, want %v", err, test.wantIssue)
				}
				return
			}
			if err != nil || len(got) != len(test.want) {
				t.Fatalf("parse result links=%v err=%v, want %v", got, err, test.want)
			}
			for index := range got {
				if got[index] != test.want[index] {
					t.Fatalf("parsed link %d=%+v, want %+v", index, got[index], test.want[index])
				}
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
			response.Header.Add("Link", `<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; title="next, page"; rel=next`)
			response.Header.Add("Link", `<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; rel=last`)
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
			name:         "last relation proves later pages exist and is not a fallback",
			link:         `<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=20&per_page=100>; rel=last`,
			wantCoverage: ReviewCommentsPartial,
			wantIssue:    ReviewCommentIssuePaginationInconsistency,
			wantError:    true,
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

func TestCollectReviewCommentsValidatesPaginationConsistencyBeforeCompleting(t *testing.T) {
	pageURL := func(page int) string {
		return "<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=" + strconv.Itoa(page) + "&per_page=100>"
	}
	tests := []struct {
		name         string
		links        map[string][]string
		wantCoverage ReviewCommentsCoverage
		wantError    bool
		wantPages    []string
	}{
		{name: "absent Link is a valid terminal observation", wantCoverage: ReviewCommentsComplete, wantPages: []string{"1"}},
		{name: "last current is valid terminal metadata", links: map[string][]string{"1": {pageURL(1) + "; rel=last"}}, wantCoverage: ReviewCommentsComplete, wantPages: []string{"1"}},
		{
			name:         "valid prev only terminal page",
			links:        map[string][]string{"1": {pageURL(2) + "; rel=next"}, "2": {pageURL(1) + "; rel=prev"}},
			wantCoverage: ReviewCommentsComplete,
			wantPages:    []string{"1", "2"},
		},
		{name: "later last page without next is incomplete", links: map[string][]string{"1": {pageURL(20) + "; rel=last"}}, wantCoverage: ReviewCommentsPartial, wantError: true, wantPages: []string{"1"}},
		{
			name:         "last below current is inconsistent",
			links:        map[string][]string{"1": {pageURL(2) + "; rel=next"}, "2": {pageURL(1) + "; rel=last"}},
			wantCoverage: ReviewCommentsPartial,
			wantError:    true,
			wantPages:    []string{"1", "2"},
		},
		{name: "next beyond last is rejected before request", links: map[string][]string{"1": {pageURL(2) + "; rel=next, " + pageURL(1) + "; rel=last"}}, wantCoverage: ReviewCommentsPartial, wantError: true, wantPages: []string{"1"}},
		{name: "conflicting duplicate last relations are incomplete", links: map[string][]string{"1": {pageURL(2) + "; rel=last, " + pageURL(3) + "; rel=last"}}, wantCoverage: ReviewCommentsPartial, wantError: true, wantPages: []string{"1"}},
		{name: "first relation must identify page one", links: map[string][]string{"1": {pageURL(2) + "; rel=first"}}, wantCoverage: ReviewCommentsPartial, wantError: true, wantPages: []string{"1"}},
		{name: "prev is contradictory on page one", links: map[string][]string{"1": {pageURL(1) + "; rel=prev"}}, wantCoverage: ReviewCommentsPartial, wantError: true, wantPages: []string{"1"}},
		{name: "relation parameter is required", links: map[string][]string{"1": {pageURL(2) + `; title="orphan link"`}}, wantCoverage: ReviewCommentsPartial, wantError: true, wantPages: []string{"1"}},
		{name: "unsupported anchor context is rejected", links: map[string][]string{"1": {pageURL(1) + `; rel=first; anchor="https://api.github.com/other"`}}, wantCoverage: ReviewCommentsPartial, wantError: true, wantPages: []string{"1"}},
		{name: "unsafe first destination is rejected", links: map[string][]string{"1": {"<https://evil.example/comments?page=1&per_page=100>; rel=first"}}, wantCoverage: ReviewCommentsPartial, wantError: true, wantPages: []string{"1"}},
		{name: "canonical page one may omit page query for first relation", links: map[string][]string{"1": {"<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100>; rel=first"}}, wantCoverage: ReviewCommentsComplete, wantPages: []string{"1"}},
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
				for _, link := range test.links[page] {
					response.Header.Add("Link", link)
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
			if collection.Coverage() != test.wantCoverage || (err != nil) != test.wantError || strings.Join(requestedPages, ",") != strings.Join(test.wantPages, ",") {
				t.Fatalf("pagination decision coverage=%q pages=%v issues=%v err=%v; want coverage=%q pages=%v error=%t", collection.Coverage(), requestedPages, collection.Issues(), err, test.wantCoverage, test.wantPages, test.wantError)
			}
			if test.wantError && len(collection.Issues()) == 0 {
				t.Fatal("partial decision did not retain a typed issue")
			}
		})
	}
}

func TestCollectReviewCommentsRetainsLastPageEvidenceAcrossPages(t *testing.T) {
	pageURL := func(page int) string {
		return "<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=" + strconv.Itoa(page) + "&per_page=100>"
	}
	link := func(page int, relation string) string { return pageURL(page) + "; rel=" + relation }
	type scenario struct {
		name              string
		links             map[int][]string
		wantPages         []string
		wantIDs           []string
		wantCoverage      ReviewCommentsCoverage
		wantInconsistency bool
	}
	tests := []scenario{
		{
			name:              "prior last page three and absent terminal Link is partial",
			links:             map[int][]string{1: {link(2, "next"), link(3, "last")}},
			wantPages:         []string{"1", "2"},
			wantIDs:           []string{"801", "802"},
			wantCoverage:      ReviewCommentsPartial,
			wantInconsistency: true,
		},
		{
			name:              "prior last page three and prev-only terminal Link is partial",
			links:             map[int][]string{1: {link(2, "next"), link(3, "last")}, 2: {link(1, "prev")}},
			wantPages:         []string{"1", "2"},
			wantIDs:           []string{"801", "802"},
			wantCoverage:      ReviewCommentsPartial,
			wantInconsistency: true,
		},
		{
			name:              "later last page shrinks",
			links:             map[int][]string{1: {link(2, "next"), link(3, "last")}, 2: {link(2, "last")}},
			wantPages:         []string{"1", "2"},
			wantIDs:           []string{"801", "802"},
			wantCoverage:      ReviewCommentsPartial,
			wantInconsistency: true,
		},
		{
			name:              "later last page grows",
			links:             map[int][]string{1: {link(2, "next"), link(3, "last")}, 2: {link(3, "next"), link(4, "last")}},
			wantPages:         []string{"1", "2"},
			wantIDs:           []string{"801", "802"},
			wantCoverage:      ReviewCommentsPartial,
			wantInconsistency: true,
		},
		{
			name:              "next page exceeds previously observed last",
			links:             map[int][]string{1: {link(2, "next"), link(2, "last")}, 2: {link(3, "next")}},
			wantPages:         []string{"1", "2"},
			wantIDs:           []string{"801", "802"},
			wantCoverage:      ReviewCommentsPartial,
			wantInconsistency: true,
		},
		{
			name:         "reaches prior last page and terminal Link is absent",
			links:        map[int][]string{1: {link(2, "next"), link(3, "last")}, 2: {link(3, "next")}},
			wantPages:    []string{"1", "2", "3"},
			wantIDs:      []string{"801", "802", "803"},
			wantCoverage: ReviewCommentsComplete,
		},
		{
			name:         "reaches prior last page and terminal last agrees",
			links:        map[int][]string{1: {link(2, "next"), link(3, "last")}, 2: {link(3, "next")}, 3: {link(3, "last")}},
			wantPages:    []string{"1", "2", "3"},
			wantIDs:      []string{"801", "802", "803"},
			wantCoverage: ReviewCommentsComplete,
		},
		{
			name:         "no last evidence preserves ordinary terminal behavior",
			links:        map[int][]string{1: {link(2, "next")}},
			wantPages:    []string{"1", "2"},
			wantIDs:      []string{"801", "802"},
			wantCoverage: ReviewCommentsComplete,
		},
		{
			name:         "single empty terminal page remains complete",
			wantPages:    []string{"1"},
			wantCoverage: ReviewCommentsComplete,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			budget := testBudget(t)
			var requestedPages []string
			client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
				if !strings.HasSuffix(request.URL.Path, "/comments") {
					return successResponse(request, []byte(`{}`)), nil
				}
				pageText := request.URL.Query().Get("page")
				if pageText == "" {
					pageText = "1"
				}
				page, err := strconv.Atoi(pageText)
				if err != nil {
					t.Fatalf("request contained non-integer page %q", pageText)
				}
				requestedPages = append(requestedPages, pageText)
				body := []byte("[]")
				if page >= 1 && page <= 3 && page <= len(test.wantIDs) {
					body = []byte(`[{"id":` + strconv.Itoa(800+page) + `,"node_id":"page-` + pageText + `"}]`)
				}
				response := successResponse(request, body)
				for _, value := range test.links[page] {
					response.Header.Add("Link", value)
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
			defer func() {
				collection.Release()
				if used := budget.RetainedPayloads().Used(); used != 0 {
					t.Errorf("collection release left %d retained payload bytes", used)
				}
			}()
			if collection.Coverage() != test.wantCoverage || (err != nil) != (test.wantCoverage == ReviewCommentsPartial) ||
				strings.Join(requestedPages, ",") != strings.Join(test.wantPages, ",") {
				t.Fatalf("pagination coverage=%q pages=%v counts=%+v issues=%v err=%v; want coverage=%q pages=%v",
					collection.Coverage(), requestedPages, collection.Counts(), collection.Issues(), err, test.wantCoverage, test.wantPages)
			}
			counts := collection.Counts()
			wantCount := int64(len(test.wantIDs))
			if collection.ObservationCount() != len(test.wantIDs) || counts.RawCommentElements != wantCount ||
				counts.UsableObservations != wantCount || counts.RetainedRecords != wantCount ||
				counts.DecodedPages != int64(len(test.wantPages)) {
				t.Fatalf("pagination observation counts=%+v observations=%d, want records=%d pages=%d",
					counts, collection.ObservationCount(), wantCount, len(test.wantPages))
			}
			if test.wantInconsistency != collectionHasIssue(collection, ReviewCommentIssuePaginationInconsistency) {
				t.Fatalf("pagination inconsistency issue=%t, issues=%v", test.wantInconsistency, collection.Issues())
			}
			if test.wantInconsistency {
				var collectionErr *ReviewCommentsCollectionError
				if !errors.As(err, &collectionErr) || collectionErr.IssueKind() != ReviewCommentIssuePaginationInconsistency {
					t.Fatalf("typed pagination error=%v, want %q", err, ReviewCommentIssuePaginationInconsistency)
				}
			}
			for index, wantID := range test.wantIDs {
				comment := mustCommentObservation(t, collection, index)
				if got, ok := comment.RESTID().Value(); !ok || got != wantID {
					t.Fatalf("retained record %d id=%q valid=%t, want %q", index, got, ok, wantID)
				}
			}
			if budget.RequestCount() != len(test.wantPages) {
				t.Fatalf("shared request accounting=%d, want page requests=%d", budget.RequestCount(), len(test.wantPages))
			}
			if budget.RetainedPayloads().Used() != collection.state.lease.Size() {
				t.Fatalf("page payload remained leased: used=%d collection=%d", budget.RetainedPayloads().Used(), collection.state.lease.Size())
			}
			for _, finalRead := range []func(context.Context, domain.Target) (Response, error){client.FinalRepository, client.FinalPullRequest} {
				response, finalErr := finalRead(context.Background(), testPublicPRIdentity(t).Target())
				if finalErr != nil {
					t.Fatalf("reserved final read unavailable after pagination decision: %v", finalErr)
				}
				if response.Payload == nil {
					t.Fatal("reserved final read returned no payload")
				}
				response.Payload.Release()
			}
			if budget.RequestCount() != len(test.wantPages)+2 {
				t.Fatalf("finalization request accounting=%d, want page requests plus two reads", budget.RequestCount())
			}
		})
	}
}

func TestCollectReviewCommentsRejectsMalformedObjectKeysAndKeepsValidNeighbors(t *testing.T) {
	const canary = "key-canary-should-not-escape"
	body := []byte(`[
		{"id":9007199254740993,"node_id":"node-�","path":"src/�.go"},
		{"id":17,"node_id":"` + canary + `-high","\ud800":0},
		{"id":18,"node_id":"` + canary + `-paired-with-ordinary","\ud800\u0041":0},
		{"id":19,"node_id":"unicode-key","雪":0},
		{"id":20,"node_id":"after-malformed-keys"}
	]`)
	budget := testBudget(t)
	var requested int
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requested++
		return successResponse(request, body), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer func() {
		collection.Release()
		if used := budget.RetainedPayloads().Used(); used != 0 {
			t.Errorf("collection release left %d retained payload bytes", used)
		}
	}()
	counts := collection.Counts()
	if err == nil || collection.Coverage() != ReviewCommentsPartial || requested != 1 || budget.RequestCount() != 1 ||
		collection.ObservationCount() != 3 || counts.RawCommentElements != 5 || counts.UsableObservations != 3 ||
		counts.UnusableObservations != 2 || counts.InvalidObservations != 2 || counts.RetainedRecords != 3 ||
		counts.DecodedPages != 1 || !collectionHasIssue(collection, ReviewCommentIssueInvalidObservation) {
		t.Fatalf("malformed object keys coverage=%q requests=%d observations=%d counts=%+v issues=%v err=%v",
			collection.Coverage(), requested, collection.ObservationCount(), counts, collection.Issues(), err)
	}
	wantIDs := []string{"9007199254740993", "19", "20"}
	for index, wantID := range wantIDs {
		comment := mustCommentObservation(t, collection, index)
		if got, ok := comment.RESTID().Value(); !ok || got != wantID {
			t.Fatalf("retained neighbor %d id=%q valid=%t, want exact id %q", index, got, ok, wantID)
		}
	}
	first := mustCommentObservation(t, collection, 0)
	if node, ok := first.NodeID().Value(); !ok || node != "node-�" {
		t.Fatalf("literal replacement-character identity=%q valid=%t", node, ok)
	}
	if path, ok := first.Anchor().Path().Value(); !ok || path.String() != "src/�.go" {
		t.Fatalf("literal replacement-character path=%q valid=%t", path.String(), ok)
	}
	if strings.Contains(fmt.Sprint(collection.Issues()), canary) || err != nil && strings.Contains(err.Error(), canary) {
		t.Fatal("malformed-key diagnostics disclosed upstream canary text")
	}
	if budget.RetainedPayloads().Used() != collection.state.lease.Size() {
		t.Fatalf("page payload remained leased: used=%d collection=%d", budget.RetainedPayloads().Used(), collection.state.lease.Size())
	}
}

func TestCollectReviewCommentsCountsWholeObjectTokenBudgetRejection(t *testing.T) {
	const canary = "token-budget-canary-should-not-escape"
	var body strings.Builder
	body.WriteString(`[{"id":9007199254740993,"node_id":"before-token-budget"},{"id":21,"node_id":"` + canary + `"`)
	for index := 0; index < 50_200; index++ {
		body.WriteString(`,"f`)
		body.WriteString(strconv.Itoa(index))
		body.WriteString(`":0`)
	}
	body.WriteString(`}]`)
	if body.Len() >= 8<<20 {
		t.Fatalf("synthetic token-budget fixture unexpectedly exceeds the C06 response cap: %d bytes", body.Len())
	}
	budget := testBudget(t)
	var requested int
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requested++
		return successResponse(request, []byte(body.String())), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer func() {
		collection.Release()
		if used := budget.RetainedPayloads().Used(); used != 0 {
			t.Errorf("collection release left %d retained payload bytes", used)
		}
	}()
	counts := collection.Counts()
	if err == nil || collection.Coverage() != ReviewCommentsPartial || requested != 1 || budget.RequestCount() != 1 ||
		collection.ObservationCount() != 1 || counts.RawCommentElements != 2 || counts.UsableObservations != 1 ||
		counts.UnusableObservations != 1 || counts.InvalidObservations != 1 || counts.RetainedRecords != 1 ||
		counts.DecodedPages != 1 || !collectionHasIssue(collection, ReviewCommentIssueInvalidObservation) {
		t.Fatalf("token-budget object rejection coverage=%q requests=%d observations=%d counts=%+v issues=%v err=%v",
			collection.Coverage(), requested, collection.ObservationCount(), counts, collection.Issues(), err)
	}
	if got, ok := mustCommentObservation(t, collection, 0).RESTID().Value(); !ok || got != "9007199254740993" {
		t.Fatalf("valid record before rejected object id=%q valid=%t", got, ok)
	}
	if err != nil && strings.Contains(err.Error(), canary) || strings.Contains(fmt.Sprint(collection.Issues()), canary) {
		t.Fatal("token-budget rejection diagnostics disclosed upstream canary text")
	}
	if budget.RetainedPayloads().Used() != collection.state.lease.Size() {
		t.Fatalf("page payload remained leased: used=%d collection=%d", budget.RetainedPayloads().Used(), collection.state.lease.Size())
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
	// Cancellation at the current response's close may prevent C06 from
	// returning a payload for decoding; this initial page has no earlier record.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	budget := testBudget(t)
	var requestedPages []string
	bodyClosed := false
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		page := request.URL.Query().Get("page")
		if page == "" {
			page = "1"
		}
		requestedPages = append(requestedPages, page)
		response := successResponse(request, []byte(`[{"id":1,"node_id":"first-page"}]`))
		response.Header.Set("Link", "<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; rel=next")
		if page == "1" {
			response.Body = &cancelOnCloseBody{ReadCloser: response.Body, cancel: cancel, closed: &bodyClosed}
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
		collection.ObservationCount() != 0 || !bodyClosed || !collectionHasIssue(collection, ReviewCommentIssueCanceled) {
		t.Fatalf("nonterminal close cancellation coverage=%q pages=%v records=%d closed=%t issues=%v err=%v", collection.Coverage(), requestedPages, collection.ObservationCount(), bodyClosed, collection.Issues(), err)
	}
	if budget.RetainedPayloads().Used() != collection.state.lease.Size() {
		t.Fatalf("nonterminal page payload remained leased: used=%d collection=%d", budget.RetainedPayloads().Used(), collection.state.lease.Size())
	}
}

func TestCollectReviewCommentsPreservesPartialAfterCancellationDuringTerminalBodyClose(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	budget := testBudget(t)
	identity := testPublicPRIdentity(t)
	var requestedPages []string
	terminalBodyClosed := false
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		if strings.HasSuffix(request.URL.Path, "/comments") {
			page := request.URL.Query().Get("page")
			if page == "" {
				page = "1"
			}
			requestedPages = append(requestedPages, page)
			if page == "1" {
				response := successResponse(request, []byte(`[{"id":41,"node_id":"first-page"}]`))
				response.Header.Set("Link", "<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; rel=next")
				return response, nil
			}
			response := successResponse(request, []byte(`[{"id":42,"node_id":"terminal-page"}]`))
			response.Body = &cancelOnCloseBody{ReadCloser: response.Body, cancel: cancel, closed: &terminalBodyClosed}
			return response, nil
		}
		return successResponse(request, []byte(`[]`)), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(ctx, identity)
	if collection == nil {
		t.Fatal("canceled terminal collection is nil")
	}
	defer collection.Release()
	if err == nil || collection.Coverage() != ReviewCommentsPartial || collection.ObservationCount() != 1 ||
		strings.Join(requestedPages, ",") != "1,2" || !terminalBodyClosed || !collectionHasIssue(collection, ReviewCommentIssueCanceled) {
		t.Fatalf("terminal cancellation coverage=%q pages=%v records=%d closed=%t issues=%v err=%v", collection.Coverage(), requestedPages, collection.ObservationCount(), terminalBodyClosed, collection.Issues(), err)
	}
	if budget.RetainedPayloads().Used() != collection.state.lease.Size() {
		t.Fatalf("page payload remained leased: used=%d collection=%d", budget.RetainedPayloads().Used(), collection.state.lease.Size())
	}
	for _, finalRead := range []func(context.Context, domain.Target) (Response, error){client.FinalRepository, client.FinalPullRequest} {
		response, finalErr := finalRead(context.Background(), identity.Target())
		if finalErr != nil {
			t.Fatalf("reserved final read unavailable after collection cancellation: %v", finalErr)
		}
		response.Payload.Release()
	}
}

func TestCollectReviewCommentsStopsWhenCanceledDuringLocalDecode(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	budget := testBudget(t)
	identity := testPublicPRIdentity(t)
	probe, err := newReviewCommentsCollection(identity, fixedCommentClock(), budget.RetainedPayloads())
	if err != nil {
		t.Fatal(err)
	}
	baseBytes := probe.state.lease.Size()
	probe.Release()
	body := []byte(`[{"id":51,"node_id":"first"},{"id":52,"node_id":"second"}]`)
	responseReturned := false
	budget.now = func() time.Time {
		if responseReturned && budget.RetainedPayloads().Used() > baseBytes+int64(len(body)) {
			cancel()
		}
		return time.Now()
	}
	var requested int
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requested++
		responseReturned = true
		return successResponse(request, body), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(ctx, identity)
	if collection == nil {
		t.Fatal("locally canceled collection is nil")
	}
	defer collection.Release()
	if err == nil || collection.Coverage() != ReviewCommentsPartial || collection.ObservationCount() != 1 || requested != 1 ||
		!collectionHasIssue(collection, ReviewCommentIssueCanceled) {
		t.Fatalf("local decode cancellation coverage=%q requests=%d records=%d counts=%+v issues=%v err=%v", collection.Coverage(), requested, collection.ObservationCount(), collection.Counts(), collection.Issues(), err)
	}
}

func TestCollectReviewCommentsStopsWhenEarlierCallerDeadlineExpires(t *testing.T) {
	deadline := time.Now().Add(30 * time.Second)
	ctx := newManualReviewCommentsDeadlineContext(deadline, time.Now())
	budget := testBudget(t)
	budget.now = func() time.Time { return ctx.currentTime() }
	identity := testPublicPRIdentity(t)
	var requestedPages []string
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		page := request.URL.Query().Get("page")
		if page == "" {
			page = "1"
		}
		requestedPages = append(requestedPages, page)
		if page == "1" {
			response := successResponse(request, []byte(`[{"id":61,"node_id":"first-page"}]`))
			response.Header.Set("Link", "<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; rel=next")
			return response, nil
		}
		ctx.advance(deadline.Add(time.Second))
		return successResponse(request, []byte(`[{"id":62,"node_id":"second-page"}]`)), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(ctx, identity)
	if collection == nil {
		t.Fatal("deadline-limited collection is nil")
	}
	defer collection.Release()
	if err == nil || collection.Coverage() != ReviewCommentsPartial || collection.ObservationCount() != 1 ||
		strings.Join(requestedPages, ",") != "1,2" || !collectionHasIssue(collection, ReviewCommentIssueDeadline) {
		t.Fatalf("caller deadline result coverage=%q pages=%v records=%d issues=%v err=%v", collection.Coverage(), requestedPages, collection.ObservationCount(), collection.Issues(), err)
	}
}

func TestCollectReviewCommentsStopsWhenSharedOrdinaryTimeReserveExpires(t *testing.T) {
	budget := testBudget(t)
	identity := testPublicPRIdentity(t)
	responseReturned := false
	budget.now = func() time.Time {
		if responseReturned {
			return budget.Deadline().Add(-5 * time.Second)
		}
		return time.Now()
	}
	var requestedPages []string
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		page := request.URL.Query().Get("page")
		if page == "" {
			page = "1"
		}
		requestedPages = append(requestedPages, page)
		if page == "1" {
			response := successResponse(request, []byte(`[{"id":71,"node_id":"first-page"}]`))
			response.Header.Set("Link", "<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; rel=next")
			return response, nil
		}
		responseReturned = true
		return successResponse(request, []byte(`[{"id":72,"node_id":"second-page"}]`)), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), identity)
	if collection == nil {
		t.Fatal("reserve-limited collection is nil")
	}
	defer collection.Release()
	if err == nil || collection.Coverage() != ReviewCommentsPartial || collection.ObservationCount() != 1 ||
		strings.Join(requestedPages, ",") != "1,2" || !collectionHasIssue(collection, ReviewCommentIssueResourceLimit) {
		t.Fatalf("ordinary reserve result coverage=%q pages=%v records=%d issues=%v err=%v", collection.Coverage(), requestedPages, collection.ObservationCount(), collection.Issues(), err)
	}
}

func TestCollectReviewCommentsReservationFailureReturnsDiagnosticOnlyState(t *testing.T) {
	budget := testBudget(t)
	blocker, err := budget.RetainedPayloads().Reserve(retainedPayloadLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Release()
	usedBefore := budget.RetainedPayloads().Used()
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		return successResponse(request, []byte(`[]`)), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewComments(context.Background(), testPublicPRIdentity(t))
	if collection == nil {
		t.Fatal("budget failure did not return bounded diagnostic metadata")
	}
	defer collection.Release()
	if err == nil || collection.Coverage() != ReviewCommentsPartial || collection.ObservationCount() != 0 || collection.Counts().RetainedRecords != 0 ||
		budget.RetainedPayloads().Used() != usedBefore || !collectionHasIssue(collection, ReviewCommentIssueResourceLimit) {
		t.Fatalf("initial reservation failure returned evidence: coverage=%q records=%d counts=%+v used=%d before=%d issues=%v err=%v", collection.Coverage(), collection.ObservationCount(), collection.Counts(), budget.RetainedPayloads().Used(), usedBefore, collection.Issues(), err)
	}
	if _, _, ok := collection.PublicPRObservation(); ok {
		t.Fatal("diagnostic-only reservation failure retained unaccounted public identity strings")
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
	if _, _, ok := collection.PublicPRObservation(); ok {
		t.Fatal("fatal collection kept identity provenance accessible")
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
	closed *bool
}

func (body *cancelOnCloseBody) Close() error {
	err := body.ReadCloser.Close()
	if body.closed != nil {
		*body.closed = true
	}
	body.cancel()
	return err
}

type manualReviewCommentsDeadlineContext struct {
	context.Context
	deadline time.Time
	now      atomic.Int64
	done     chan struct{}
	once     sync.Once
}

func newManualReviewCommentsDeadlineContext(deadline, now time.Time) *manualReviewCommentsDeadlineContext {
	ctx := &manualReviewCommentsDeadlineContext{Context: context.Background(), deadline: deadline, done: make(chan struct{})}
	ctx.now.Store(now.UnixNano())
	return ctx
}

func (ctx *manualReviewCommentsDeadlineContext) Deadline() (time.Time, bool) {
	return ctx.deadline, true
}

func (ctx *manualReviewCommentsDeadlineContext) Done() <-chan struct{} { return ctx.done }

func (ctx *manualReviewCommentsDeadlineContext) Err() error {
	if err := ctx.Context.Err(); err != nil {
		return err
	}
	if ctx.currentTime().Before(ctx.deadline) {
		return nil
	}
	ctx.once.Do(func() { close(ctx.done) })
	return context.DeadlineExceeded
}

func (ctx *manualReviewCommentsDeadlineContext) Value(key any) any { return ctx.Context.Value(key) }

func (ctx *manualReviewCommentsDeadlineContext) currentTime() time.Time {
	return time.Unix(0, ctx.now.Load())
}

func (ctx *manualReviewCommentsDeadlineContext) advance(now time.Time) { ctx.now.Store(now.UnixNano()) }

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

func TestCollectReviewCommentsRejectsUnpairedSurrogatesInSelectedStrings(t *testing.T) {
	tests := []struct {
		name      string
		jsonValue string
		wantState CommentFieldState
		wantValue string
	}{
		{name: "unpaired high in node id", jsonValue: `"node-\ud800"`, wantState: CommentFieldInvalid},
		{name: "unpaired low in node id", jsonValue: `"node-\udc00"`, wantState: CommentFieldInvalid},
		{name: "two high surrogates", jsonValue: `"node-\ud800\ud801"`, wantState: CommentFieldInvalid},
		{name: "two low surrogates", jsonValue: `"node-\udc00\udc01"`, wantState: CommentFieldInvalid},
		{name: "reversed surrogate pair", jsonValue: `"node-\udc00\ud800"`, wantState: CommentFieldInvalid},
		{name: "high surrogate followed by ordinary escape", jsonValue: `"node-\ud800\u0041"`, wantState: CommentFieldInvalid},
		{name: "valid surrogate pair", jsonValue: `"node-\ud83d\ude00"`, wantState: CommentFieldValid, wantValue: "node-😀"},
		{name: "literal replacement character", jsonValue: strconv.Quote("node-�"), wantState: CommentFieldValid, wantValue: "node-�"},
		{name: "escaped replacement character", jsonValue: `"node-\ufffd"`, wantState: CommentFieldValid, wantValue: "node-�"},
		{name: "escaped literal backslash", jsonValue: `"node-\\ud800"`, wantState: CommentFieldValid, wantValue: `node-\ud800`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := []byte(`[{"id":17,"node_id":` + test.jsonValue + `}]`)
			collection := collectCommentBody(t, body)
			defer collection.Release()
			if collection.ObservationCount() != 1 {
				t.Fatalf("comment was discarded for selected node_id state %q", test.name)
			}
			node := mustCommentObservation(t, collection, 0).NodeID()
			if node.State() != test.wantState {
				t.Fatalf("node_id state=%q, want %q", node.State(), test.wantState)
			}
			if value, ok := node.Value(); ok != (test.wantState == CommentFieldValid) || ok && value != test.wantValue {
				t.Fatalf("node_id value=%q valid=%t, want %q valid=%t", value, ok, test.wantValue, test.wantState == CommentFieldValid)
			}
		})
	}

	t.Run("malformed path cannot become an eligible anchor", func(t *testing.T) {
		body := []byte(`[{"id":18,"node_id":"opaque","original_commit_id":"` + testOwnerSHA + `","path":"src/\ud800.go","side":"RIGHT","subject_type":"line","original_line":4}]`)
		collection := collectCommentBody(t, body)
		defer collection.Release()
		if collection.ObservationCount() != 1 {
			t.Fatalf("comment with malformed path was discarded")
		}
		anchor := mustCommentObservation(t, collection, 0).Anchor()
		if anchor.Path().State() != CommentFieldInvalid || domain.EvaluateAnchorEligibility(anchor.NormalizedDomainAnchor()).Eligible {
			t.Fatalf("malformed path state=%q yielded an eligible anchor", anchor.Path().State())
		}
	})

	t.Run("valid surrogate pair remains a supported path", func(t *testing.T) {
		body := []byte(`[{"id":19,"node_id":"opaque","original_commit_id":"` + testOwnerSHA + `","path":"src/\ud83d\ude00.go","side":"RIGHT","subject_type":"line","original_line":4}]`)
		collection := collectCommentBody(t, body)
		defer collection.Release()
		path, ok := mustCommentObservation(t, collection, 0).Anchor().Path().Value()
		if !ok || path.String() != "src/😀.go" {
			t.Fatalf("valid Unicode path=%q valid=%t", path.String(), ok)
		}
	})

	for _, pathJSON := range []string{strconv.Quote("src/�.go"), `"src/\ufffd.go"`} {
		t.Run("replacement character path remains literal "+pathJSON, func(t *testing.T) {
			body := []byte(`[{"id":19,"node_id":"opaque","original_commit_id":"` + testOwnerSHA + `","path":` + pathJSON + `,"side":"RIGHT","subject_type":"line","original_line":4}]`)
			collection := collectCommentBody(t, body)
			defer collection.Release()
			path, ok := mustCommentObservation(t, collection, 0).Anchor().Path().Value()
			if !ok || path.String() != "src/�.go" {
				t.Fatalf("replacement-character path=%q valid=%t", path.String(), ok)
			}
		})
	}

	t.Run("malformed author and hunk remain invalid", func(t *testing.T) {
		body := []byte(`[{"id":20,"node_id":"opaque","user":{"login":"bot-\ud800"},"diff_hunk":"@@ -1 +1 @@\n-\ud800\n"}]`)
		collection := collectCommentBody(t, body)
		defer collection.Release()
		comment := mustCommentObservation(t, collection, 0)
		if comment.AuthorLogin().State() != CommentFieldInvalid || comment.Anchor().DiffHunk().State() != CommentFieldInvalid {
			t.Fatalf("selected string states author=%q hunk=%q, want both invalid", comment.AuthorLogin().State(), comment.Anchor().DiffHunk().State())
		}
	})
}

func TestCollectReviewCommentsRequiresStrictCreationTimestamp(t *testing.T) {
	tests := []struct {
		name      string
		value     string
		wantState CommentFieldState
		wantUTC   time.Time
	}{
		{name: "invalid 24 hour offset", value: "2026-11-27T12:00:00+24:00", wantState: CommentFieldInvalid},
		{name: "single digit hour", value: "2026-11-27T1:00:00Z", wantState: CommentFieldInvalid},
		{name: "fraction exceeds nanosecond precision", value: "2026-11-27T12:00:00.1234567891Z", wantState: CommentFieldInvalid},
		{name: "leap second is not coerced", value: "2026-11-27T23:59:60Z", wantState: CommentFieldInvalid},
		{name: "valid nanosecond fraction", value: "2026-11-27T12:00:00.123456789Z", wantState: CommentFieldValid, wantUTC: time.Date(2026, 11, 27, 12, 0, 0, 123456789, time.UTC)},
		{name: "valid maximum numeric offset", value: "2026-11-27T12:00:00+23:59", wantState: CommentFieldValid, wantUTC: time.Date(2026, 11, 26, 12, 1, 0, 0, time.UTC)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := []byte(`[{"id":21,"node_id":"opaque","created_at":"` + test.value + `"}]`)
			collection := collectCommentBody(t, body)
			defer collection.Release()
			if collection.ObservationCount() != 1 {
				t.Fatal("invalid creation time caused its comment to be discarded")
			}
			createdAt := mustCommentObservation(t, collection, 0).CreatedAt()
			if createdAt.State() != test.wantState {
				t.Fatalf("created_at state=%q, want %q", createdAt.State(), test.wantState)
			}
			if value, ok := createdAt.Value(); ok != (test.wantState == CommentFieldValid) || ok && (!value.Equal(test.wantUTC) || value.Location() != time.UTC) {
				t.Fatalf("created_at=%v valid=%t, want UTC %v valid=%t", value, ok, test.wantUTC, test.wantState == CommentFieldValid)
			}
		})
	}
}

func TestCollectReviewCommentsDoesNotDeduplicateMalformedIdentityAsReplacementCharacter(t *testing.T) {
	body := []byte(`[{"id":22,"node_id":"node-\ud800"},{"id":22,"node_id":"node-\ufffd"}]`)
	collection := collectCommentBody(t, body)
	defer collection.Release()
	if collection.ObservationCount() != 2 || collection.Counts().ExactDuplicateObservations != 0 ||
		collection.Coverage() != ReviewCommentsPartial || !collectionHasIssue(collection, ReviewCommentIssueIdentityConflict) {
		t.Fatalf("malformed and literal replacement identity were merged: coverage=%q counts=%+v", collection.Coverage(), collection.Counts())
	}
	first, second := mustCommentObservation(t, collection, 0), mustCommentObservation(t, collection, 1)
	if first.NodeID().State() != CommentFieldInvalid || second.NodeID().State() != CommentFieldValid || !first.IdentityConflicted() || !second.IdentityConflicted() {
		t.Fatalf("collision states first=%q/%t second=%q/%t", first.NodeID().State(), first.IdentityConflicted(), second.NodeID().State(), second.IdentityConflicted())
	}
	if strings.Contains(fmt.Sprint(collection.Issues()), "node-") || strings.Contains(fmt.Sprint(collection.Issues()), "ud800") {
		t.Fatal("diagnostics exposed a selected identity value")
	}
}

func TestCollectReviewCommentsDoesNotNormalizeInvalidStartSideAsAbsent(t *testing.T) {
	base := `[{"id":1,"node_id":"opaque","original_commit_id":"` + testOwnerSHA + `","path":"src/main.go","side":"RIGHT","subject_type":"line","original_line":4`
	tests := []struct {
		name          string
		fields        string
		state         CommentFieldState
		wantStartSide domain.Side
		wantEligible  bool
	}{
		{name: "missing", state: CommentFieldMissing, wantStartSide: domain.SideRight, wantEligible: true},
		{name: "null", fields: `,"start_side":null`, state: CommentFieldNull, wantStartSide: domain.SideRight, wantEligible: true},
		{name: "valid right", fields: `,"start_side":"RIGHT"`, state: CommentFieldValid, wantStartSide: domain.SideRight, wantEligible: true},
		{name: "valid left", fields: `,"start_side":"LEFT"`, state: CommentFieldValid, wantStartSide: domain.SideLeft},
		{name: "unsupported string", fields: `,"start_side":"BOGUS"`, state: CommentFieldInvalid},
		{name: "wrong JSON type", fields: `,"start_side":7`, state: CommentFieldInvalid},
		{name: "duplicate", fields: `,"start_side":"RIGHT","start_side":"RIGHT"`, state: CommentFieldInvalid},
		{name: "ASCII case alias", fields: `,"START_SIDE":"RIGHT"`, state: CommentFieldInvalid},
		{name: "Unicode case alias", fields: `,"ſtart_side":"RIGHT"`, state: CommentFieldInvalid},
		{name: "limited", fields: `,"start_side":"` + strings.Repeat("x", 100) + `"`, state: CommentFieldLimited},
		{name: "multiline with missing start side", fields: `,"original_start_line":3`, state: CommentFieldMissing},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			collection := collectCommentBody(t, []byte(base+test.fields+`}]`))
			defer collection.Release()
			if collection.ObservationCount() != 1 {
				t.Fatalf("comment was discarded: records=%d coverage=%q", collection.ObservationCount(), collection.Coverage())
			}
			anchor := mustCommentObservation(t, collection, 0).Anchor()
			if got := anchor.StartSide().State(); got != test.state {
				t.Fatalf("start_side state=%q, want %q", got, test.state)
			}
			normalized := anchor.NormalizedDomainAnchor()
			if normalized.StartSide != test.wantStartSide {
				t.Fatalf("normalized start_side=%q, want %q", normalized.StartSide, test.wantStartSide)
			}
			eligibility := domain.EvaluateAnchorEligibility(normalized)
			if eligibility.Eligible != test.wantEligible {
				t.Fatalf("anchor eligibility=%t reasons=%v, want eligible=%t", eligibility.Eligible, eligibility.Reasons, test.wantEligible)
			}
		})
	}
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

func TestCollectReviewCommentsProbesOnePageAfterExactCapAndStopsOnOverflowWitness(t *testing.T) {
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
	if err == nil || collection.Coverage() != ReviewCommentsPartial || len(requestedPages) != 21 ||
		requestedPages[19] != "20" || requestedPages[20] != "21" {
		t.Fatalf("capped result coverage=%q requests=%v err=%v, want one bounded page-21 overflow probe", collection.Coverage(), requestedPages, err)
	}
	if collection.Counts().RawCommentElements != 2001 || collection.Counts().AdmittedCommentElements != 2000 ||
		collection.Counts().OverflowWitnesses != 1 || collection.Counts().AdmissionRefusals != 1 ||
		collection.Counts().RetainedRecords != 2000 ||
		!collectionHasIssue(collection, ReviewCommentIssueResourceLimit) {
		t.Fatalf("cap result counts=%+v issues=%v", collection.Counts(), collection.Issues())
	}
}

func TestCollectReviewCommentsStopsAfterOneEmptyNonterminalExhaustionProbe(t *testing.T) {
	quota := ports.NewReviewCommentAdmission()
	for index := uint64(0); index < ports.MaximumReviewCommentObservations; index++ {
		if quota.Admit() != ports.ReviewCommentAdmissionAdmitted {
			t.Fatalf("seed admission %d refused", index)
		}
	}
	var requestedPages []string
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		page := request.URL.Query().Get("page")
		if page == "" {
			page = "1"
		}
		requestedPages = append(requestedPages, page)
		pageNumber, _ := strconv.Atoi(page)
		response := successResponse(request, []byte(`[]`))
		response.Header.Set("Link", fmt.Sprintf(
			"<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=%d&per_page=100>; rel=\"next\"", pageNumber+1))
		return response, nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewCommentsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
	if collection == nil {
		t.Fatal("collection is nil")
	}
	defer collection.Release()
	counts := collection.Counts()
	if err == nil || collection.Coverage() != ReviewCommentsPartial || len(requestedPages) != 1 ||
		counts.RawCommentElements != 0 || counts.AdmittedCommentElements != 0 || counts.OverflowWitnesses != 0 ||
		collection.ObservationCount() != 0 || budget.RequestCount() != 1 {
		t.Fatalf("empty exhausted probe was repeated or misreported: pages=%v coverage=%v counts=%+v observations=%d requests=%d err=%v",
			requestedPages, collection.Coverage(), counts, collection.ObservationCount(), budget.RequestCount(), err)
	}
}

func TestCollectReviewCommentsStopsAfterEmptyNonterminalProbeFollowingExactLimit(t *testing.T) {
	var requestedPages []string
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		page := request.URL.Query().Get("page")
		if page == "" {
			page = "1"
		}
		pageNumber, _ := strconv.Atoi(page)
		requestedPages = append(requestedPages, page)
		body := []byte(`[]`)
		if pageNumber <= 20 {
			body = commentPageBody((pageNumber-1)*100+1, 100)
		}
		response := successResponse(request, body)
		response.Header.Set("Link", fmt.Sprintf(
			"<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=%d&per_page=100>; rel=\"next\"", pageNumber+1))
		return response, nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewCommentsWithAdmission(context.Background(), testPublicPRIdentity(t), ports.NewReviewCommentAdmission())
	if collection == nil {
		t.Fatal("collection is nil")
	}
	counts := collection.Counts()
	retained := collection.ObservationCount()
	collection.Release()
	if err == nil || collection.Coverage() != ReviewCommentsPartial || len(requestedPages) != 21 ||
		requestedPages[20] != "21" || counts.RawCommentElements != 2000 || counts.AdmittedCommentElements != 2000 ||
		counts.OverflowWitnesses != 0 || retained != 2000 || budget.RequestCount() != 21 ||
		budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("exact-limit empty nonterminal probe was repeated or claimed completion: pages=%v coverage=%v counts=%+v retained=%d requests=%d error=%v",
			requestedPages, collection.Coverage(), counts, retained, budget.RequestCount(), err)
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
	copiedHandle := *collection
	copiedHandle.Release()
	if collection.ObservationCount() != 0 || collection.Counts().RetainedRecords != 0 {
		t.Fatalf("copied-handle release left live-record accounting: observations=%d counts=%+v", collection.ObservationCount(), collection.Counts())
	}
	if _, _, ok := collection.PublicPRObservation(); ok {
		t.Fatal("Release retained public PR provenance after returning its reservation")
	}
	if got := budget.RetainedPayloads().Used(); got != 777 {
		t.Fatalf("after collection release used=%d, want unrelated 777-byte reservation", got)
	}
	collection.Release()
	copiedHandle.Release()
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
