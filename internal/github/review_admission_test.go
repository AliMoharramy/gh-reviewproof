package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/app"
	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

type sharedReviewTransport struct {
	mu              sync.Mutex
	restTotal       int
	restFailurePage int
	restBodies      map[int][]byte
	outerBody       []byte
	nestedBodies    map[string][]byte
	fatalGraphQL    bool
	operations      []string
}

type cancelAfterReviewAdmission struct {
	inner  ports.ReviewCommentAdmission
	cancel context.CancelFunc
	once   sync.Once
}

func (admission *cancelAfterReviewAdmission) Admit() ports.ReviewCommentAdmissionResult {
	result := admission.inner.Admit()
	if result == ports.ReviewCommentAdmissionAdmitted && admission.cancel != nil {
		admission.once.Do(admission.cancel)
	}
	return result
}

func (admission *cancelAfterReviewAdmission) Admitted() uint64 { return admission.inner.Admitted() }

func (admission *cancelAfterReviewAdmission) Remaining() uint64 { return admission.inner.Remaining() }

func (transport *sharedReviewTransport) roundTrip(request *http.Request) (*http.Response, error) {
	if request.Method == http.MethodGet {
		page, _ := strconv.Atoi(request.URL.Query().Get("page"))
		if page < 1 {
			page = 1
		}
		transport.record(fmt.Sprintf("rest:%d", page))
		if page == transport.restFailurePage {
			response := successResponse(request, []byte(`{"message":"synthetic failure"}`))
			response.StatusCode = http.StatusUnprocessableEntity
			return response, nil
		}
		body, overridden := transport.restBodies[page]
		if !overridden {
			first := (page-1)*100 + 1
			count := transport.restTotal - first + 1
			if count < 0 {
				count = 0
			}
			if count > 100 {
				count = 100
			}
			body = commentPageBody(first, count)
		}
		response := successResponse(request, body)
		if page*100 < transport.restTotal {
			response.Header.Set("Link", fmt.Sprintf(
				"<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=%d&per_page=100>; rel=\"next\"", page+1))
		}
		return response, nil
	}
	if request.Method != http.MethodPost {
		return nil, fmt.Errorf("unexpected synthetic method")
	}
	var envelope struct {
		Query     string                     `json:"query"`
		Variables map[string]json.RawMessage `json:"variables"`
	}
	if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
		return nil, err
	}
	switch envelope.Query {
	case reviewThreadsQuery:
		transport.record("graphql:outer")
		if transport.fatalGraphQL {
			response := successResponse(request, []byte(`{"message":"synthetic authorization failure"}`))
			response.StatusCode = http.StatusForbidden
			return response, nil
		}
		body := transport.outerBody
		if body == nil {
			body = testOuterThreadPage(nil, false, "null", "PR_node", testHeadSHA, "")
		}
		return successResponse(request, body), nil
	case threadCommentsQuery:
		var threadID string
		if err := json.Unmarshal(envelope.Variables["threadID"], &threadID); err != nil {
			return nil, err
		}
		transport.record("graphql:nested:" + threadID)
		body := transport.nestedBodies[threadID]
		if body == nil {
			body = testNestedThreadPage(threadID, nil, false, "null")
		}
		return successResponse(request, body), nil
	default:
		return nil, fmt.Errorf("unexpected synthetic GraphQL operation")
	}
}

func (transport *sharedReviewTransport) record(operation string) {
	transport.mu.Lock()
	transport.operations = append(transport.operations, operation)
	transport.mu.Unlock()
}

func (transport *sharedReviewTransport) operationsSnapshot() []string {
	transport.mu.Lock()
	defer transport.mu.Unlock()
	return append([]string(nil), transport.operations...)
}

func newAdmissionTestSource(t *testing.T, transport *sharedReviewTransport) (*IdentitySource, *InvocationBudget) {
	t.Helper()
	budget := testBudget(t)
	client := testClient(t, budget, transport.roundTrip)
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatalf("NewIdentitySourceWithClock() error = %v", err)
	}
	return source, budget
}

func outerPageWithCommentCount(count int) []byte {
	nodes := make([]string, 0, (count+maxGraphQLPageNodes-1)/maxGraphQLPageNodes)
	remaining := count
	commentNumber := 1
	for threadNumber := 1; remaining > 0; threadNumber++ {
		pageCount := remaining
		if pageCount > maxGraphQLPageNodes {
			pageCount = maxGraphQLPageNodes
		}
		comments := make([]string, 0, pageCount)
		for range pageCount {
			comments = append(comments, testThreadComment(fmt.Sprintf("comment-%d", commentNumber),
				strconv.Itoa(commentNumber), "null"))
			commentNumber++
		}
		nodes = append(nodes, testThreadNode(fmt.Sprintf("thread-%d", threadNumber),
			testCommentsConnection(comments, false, "null")))
		remaining -= pageCount
	}
	return testOuterThreadPage(nodes, false, "null", "PR_node", testHeadSHA, "")
}

func admissionViews(t *testing.T, source *IdentitySource, admission ports.ReviewCommentAdmission) (
	ports.ReviewCommentsView, error, ports.ReviewThreadsView, error) {
	t.Helper()
	rest, restErr := source.ListReviewCommentsWithAdmission(context.Background(), testPublicPRIdentity(t), admission)
	threads, threadsErr := source.ListReviewThreadsWithAdmission(context.Background(), testPublicPRIdentity(t), admission)
	return rest, restErr, threads, threadsErr
}

func assertAdmissionSourceCounts(t *testing.T, raw, admitted, normalized, witnesses, refusals, retained int64) {
	t.Helper()
	if raw != admitted+witnesses || admitted < 0 || admitted > int64(ports.MaximumReviewCommentObservations) ||
		normalized < 0 || normalized > admitted || retained < 0 || retained > normalized ||
		witnesses < 0 || witnesses > 1 || refusals < 0 || refusals > witnesses {
		t.Fatalf("inconsistent shared-admission counts: raw=%d admitted=%d normalized=%d witnesses=%d refusals=%d retained=%d",
			raw, admitted, normalized, witnesses, refusals, retained)
	}
}

func assertAdapterAdmissionAccounting(t *testing.T, rest ports.ReviewCommentsView, threads ports.ReviewThreadsView,
	quota ports.ReviewCommentAdmission) {
	t.Helper()
	restCounts, threadCounts := rest.Counts(), threads.Counts()
	if !restCounts.AdmissionTracked || !threadCounts.AdmissionTracked {
		t.Fatalf("admission tracking missing: rest=%+v threads=%+v", restCounts, threadCounts)
	}
	if !threadCounts.ThreadAdmissionTracked || threadCounts.AdmittedThreadObservations < 0 ||
		uint64(threadCounts.AdmittedThreadObservations) > ports.MaximumReviewThreadObservations ||
		threadCounts.RawThreadObservations < threadCounts.AdmittedThreadObservations ||
		threadCounts.RawThreadObservations-threadCounts.AdmittedThreadObservations != threadCounts.ThreadOverflowWitnesses ||
		threadCounts.NormalizedThreadObservations > threadCounts.AdmittedThreadObservations ||
		threadCounts.UsableThreadObservations > threadCounts.NormalizedThreadObservations ||
		threadCounts.RetainedThreadObservations > threadCounts.NormalizedThreadObservations ||
		threadCounts.ThreadOverflowWitnesses > 1 || threadCounts.ThreadAdmissionRefusals > threadCounts.ThreadOverflowWitnesses {
		t.Fatalf("thread-specific admission counts are inconsistent: %+v", threadCounts)
	}
	assertAdmissionSourceCounts(t, restCounts.RawCommentObservations, restCounts.AdmittedCommentObservations,
		restCounts.NormalizedObservations, restCounts.OverflowWitnesses, restCounts.AdmissionRefusals,
		restCounts.RetainedObservations)
	assertAdmissionSourceCounts(t, threadCounts.RawCommentObservations, threadCounts.AdmittedCommentObservations,
		threadCounts.NormalizedObservations, threadCounts.OverflowWitnesses, threadCounts.AdmissionRefusals,
		threadCounts.RetainedCommentObservations)
	if want := uint64(restCounts.AdmittedCommentObservations + threadCounts.AdmittedCommentObservations); quota.Admitted() != want {
		t.Fatalf("quota admitted=%d, source admitted sum=%d", quota.Admitted(), want)
	}
}

func checkAdapterRelease(t *testing.T, rest ports.ReviewCommentsView, threads ports.ReviewThreadsView,
	budget *InvocationBudget, transport *sharedReviewTransport) {
	t.Helper()
	t.Cleanup(func() {
		if budget.RequestCount() != len(transport.operationsSnapshot()) {
			t.Errorf("C06 request count=%d, fake transport operations=%v", budget.RequestCount(), transport.operationsSnapshot())
		}
		rest.Release()
		threads.Release()
		if used := budget.RetainedPayloads().Used(); used != 0 {
			t.Errorf("released adapter views left %d retained payload bytes", used)
		}
	})
}

func TestGraphQLAdmissionRefusalStopsOuterContinuationAndPreservesCurrentPage(t *testing.T) {
	for _, test := range []struct {
		name        string
		invalidID   bool
		wantInvalid int64
	}{
		{name: "invalid thread identity", invalidID: true, wantInvalid: 1},
		{name: "valid thread identity"},
	} {
		t.Run(test.name, func(t *testing.T) {
			quota := ports.NewReviewCommentAdmission()
			for index := uint64(0); index < ports.MaximumReviewCommentObservations; index++ {
				if quota.Admit() != ports.ReviewCommentAdmissionAdmitted {
					t.Fatalf("seed admission %d refused", index)
				}
			}
			firstThread := testThreadNode("refusal-thread", testCommentsConnection(
				[]string{testThreadComment("refused", "1", "null")}, false, "null"))
			if test.invalidID {
				firstThread = strings.Replace(firstThread, `"id":"refusal-thread"`, `"id":17`, 1)
			}
			secondThread := testThreadNode("valid-after-refusal", testCommentsConnection(nil, false, "null"))
			firstPage := testOuterThreadPage([]string{firstThread, secondThread}, true, testJSONString("outer-next"),
				"PR_node", testHeadSHA, "")
			secondPage := testOuterThreadPage(nil, false, "null", "PR_node", testHeadSHA, "")
			var cursors []string
			budget := testBudget(t)
			client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
				var envelope struct {
					Query     string                     `json:"query"`
					Variables map[string]json.RawMessage `json:"variables"`
				}
				if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
					t.Fatalf("decode GraphQL request: %v", err)
				}
				if envelope.Query != reviewThreadsQuery {
					t.Fatalf("query=%q, want fixed outer thread query", envelope.Query)
				}
				var cursor string
				if string(envelope.Variables["cursor"]) != "null" {
					if err := json.Unmarshal(envelope.Variables["cursor"], &cursor); err != nil {
						t.Fatalf("decode cursor: %v", err)
					}
				}
				cursors = append(cursors, cursor)
				switch cursor {
				case "":
					return successResponse(request, firstPage), nil
				case "outer-next":
					return successResponse(request, secondPage), nil
				default:
					t.Fatalf("unexpected outer cursor %q", cursor)
					return nil, nil
				}
			})
			source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
			if err != nil {
				t.Fatal(err)
			}
			collection, err := source.CollectReviewThreadsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
			if collection == nil {
				t.Fatal("collection is nil")
			}
			counts := collection.Counts()
			used := budget.RetainedPayloads().Used()
			collection.Release()
			if err == nil || collection.Coverage() != ThreadCollectionPartial || len(cursors) != 1 ||
				counts.RawCommentElements != 1 || counts.AdmittedCommentElements != 0 || counts.NormalizedCommentElements != 0 ||
				counts.OverflowWitnesses != 1 || counts.AdmissionRefusals != 1 || counts.RetainedThreads != 2 ||
				counts.InvalidThreadObservations != test.wantInvalid || collection.ThreadCount() != 0 || used == 0 ||
				budget.RetainedPayloads().Used() != 0 || budget.RequestCount() != 1 ||
				quota.Admitted() != ports.MaximumReviewCommentObservations {
				t.Fatalf("refusal did not stop pagination or preserve current-page threads: cursors=%v coverage=%v counts=%+v quota=%d used=%d remaining=%d err=%v",
					cursors, collection.Coverage(), counts, quota.Admitted(), used, budget.RetainedPayloads().Used(), err)
			}
		})
	}
}

func TestGraphQLExhaustionProbesAreBoundedForOuterAndNestedConnections(t *testing.T) {
	newExhaustedQuota := func(t *testing.T) ports.ReviewCommentAdmission {
		t.Helper()
		quota := ports.NewReviewCommentAdmission()
		for index := uint64(0); index < ports.MaximumReviewCommentObservations; index++ {
			if quota.Admit() != ports.ReviewCommentAdmissionAdmitted {
				t.Fatalf("seed admission %d refused", index)
			}
		}
		return quota
	}

	t.Run("empty nonterminal outer page stops after one probe", func(t *testing.T) {
		quota := newExhaustedQuota(t)
		var cursors []string
		budget := testBudget(t)
		client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
			var envelope struct {
				Variables map[string]json.RawMessage `json:"variables"`
			}
			if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
				t.Fatalf("decode GraphQL request: %v", err)
			}
			var cursor string
			if string(envelope.Variables["cursor"]) != "null" {
				if err := json.Unmarshal(envelope.Variables["cursor"], &cursor); err != nil {
					t.Fatalf("decode cursor: %v", err)
				}
			}
			cursors = append(cursors, cursor)
			return successResponse(request, testOuterThreadPage(nil, true, testJSONString("outer-next"),
				"PR_node", testHeadSHA, "")), nil
		})
		source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
		if err != nil {
			t.Fatal(err)
		}
		collection, err := source.CollectReviewThreadsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
		if collection == nil {
			t.Fatal("collection is nil")
		}
		counts := collection.Counts()
		outerCoverage := collection.OuterCoverage()
		collection.Release()
		if err == nil || collection.Coverage() != ThreadCollectionPartial || outerCoverage != ThreadEnumerationPartial ||
			len(cursors) != 1 || counts.RawCommentElements != 0 || counts.OverflowWitnesses != 0 ||
			counts.OuterPagesRequested != 1 || budget.RequestCount() != 1 || budget.RetainedPayloads().Used() != 0 {
			t.Fatalf("outer exhaustion probe repeated or claimed completion: cursors=%v coverage=%v outer=%v counts=%+v requests=%d error=%v",
				cursors, collection.Coverage(), outerCoverage, counts, budget.RequestCount(), err)
		}
	})

	t.Run("empty nonterminal nested page stops after one probe", func(t *testing.T) {
		quota := newExhaustedQuota(t)
		outer := testOuterThreadPage([]string{testThreadNode("nested-probe-thread",
			testCommentsConnection(nil, true, testJSONString("nested-first")))}, false, "null", "PR_node", testHeadSHA, "")
		nested := testNestedThreadPage("nested-probe-thread", nil, true, testJSONString("nested-next"))
		var operations []string
		budget := testBudget(t)
		client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
			var envelope struct {
				Query     string                     `json:"query"`
				Variables map[string]json.RawMessage `json:"variables"`
			}
			if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
				t.Fatalf("decode GraphQL request: %v", err)
			}
			switch envelope.Query {
			case reviewThreadsQuery:
				operations = append(operations, "outer")
				return successResponse(request, outer), nil
			case threadCommentsQuery:
				operations = append(operations, "nested")
				return successResponse(request, nested), nil
			default:
				t.Fatalf("unexpected query %q", envelope.Query)
				return nil, nil
			}
		})
		source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
		if err != nil {
			t.Fatal(err)
		}
		collection, err := source.CollectReviewThreadsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
		if collection == nil {
			t.Fatal("collection is nil")
		}
		counts := collection.Counts()
		nestedCoverage := collection.NestedCoverage(0)
		outerCoverage := collection.OuterCoverage()
		collection.Release()
		if err == nil || collection.Coverage() != ThreadCollectionPartial || outerCoverage != ThreadEnumerationComplete ||
			nestedCoverage != ThreadEnumerationPartial || strings.Join(operations, ",") != "outer,nested" ||
			counts.NestedPagesRequested != 1 || counts.OverflowWitnesses != 0 || budget.RequestCount() != 2 ||
			budget.RetainedPayloads().Used() != 0 {
			t.Fatalf("nested exhaustion probe repeated or claimed completion: ops=%v coverage=%v outer=%v nested=%v counts=%+v requests=%d error=%v",
				operations, collection.Coverage(), outerCoverage, nestedCoverage, counts, budget.RequestCount(), err)
		}
	})
}

func TestRESTZeroQuotaTerminalProbeDistinguishesEmptyAndNonemptySources(t *testing.T) {
	for _, test := range []struct {
		name           string
		body           []byte
		wantCoverage   ReviewCommentsCoverage
		wantRaw        int64
		wantAdmitted   int64
		wantNormalized int64
		wantWitnesses  int64
		wantRefusals   int64
	}{
		{name: "empty terminal source", body: []byte(`[]`), wantCoverage: ReviewCommentsComplete},
		{name: "nonempty source", body: []byte(`[{"id":1,"node_id":"refused","in_reply_to_id":null}]`),
			wantCoverage: ReviewCommentsPartial, wantRaw: 1, wantWitnesses: 1, wantRefusals: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			quota := ports.NewReviewCommentAdmission()
			for index := uint64(0); index < ports.MaximumReviewCommentObservations; index++ {
				if quota.Admit() != ports.ReviewCommentAdmissionAdmitted {
					t.Fatalf("seed admission %d refused", index)
				}
			}
			transport := &sharedReviewTransport{restBodies: map[int][]byte{1: test.body}}
			source, budget := newAdmissionTestSource(t, transport)
			view, err := source.CollectReviewCommentsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
			if view == nil {
				t.Fatal("collection is nil")
			}
			counts := view.Counts()
			operations := transport.operationsSnapshot()
			records := view.ObservationCount()
			view.Release()
			if view.Coverage() != test.wantCoverage || len(operations) != 1 || budget.RequestCount() != 1 ||
				counts.RawCommentElements != test.wantRaw || counts.AdmittedCommentElements != test.wantAdmitted ||
				counts.NormalizedCommentElements != test.wantNormalized || counts.OverflowWitnesses != test.wantWitnesses ||
				counts.AdmissionRefusals != test.wantRefusals || records != int(test.wantAdmitted) ||
				budget.RetainedPayloads().Used() != 0 || (test.wantCoverage == ReviewCommentsPartial) != (err != nil) {
				t.Fatalf("zero-quota result coverage=%v counts=%+v records=%d operations=%v requests=%d error=%v",
					view.Coverage(), counts, records, operations, budget.RequestCount(), err)
			}
		})
	}
}

func TestGraphQLRefusalWithLocalizedErrorsKeepsSingleWitnessAndPageEvidence(t *testing.T) {
	quota := ports.NewReviewCommentAdmission()
	for index := uint64(0); index < ports.MaximumReviewCommentObservations-1; index++ {
		if quota.Admit() != ports.ReviewCommentAdmissionAdmitted {
			t.Fatalf("seed admission %d refused", index)
		}
	}
	firstThread := testThreadNode("first-thread", testCommentsConnection([]string{
		testThreadComment("admitted", "1", "null"),
		testThreadComment("refused", "2", `{"id":"admitted"}`),
		testThreadComment("later-refused", "3", `{"id":"admitted"}`),
	}, false, "null"))
	secondThread := testThreadNode("second-thread", testCommentsConnection([]string{
		testThreadComment("not-normalized", "4", "null"),
	}, false, "null"))
	body := testOuterThreadPage([]string{firstThread, secondThread}, true, testJSONString("outer-next"),
		"PR_node", testHeadSHA, "")
	body = append(body[:len(body)-1], []byte(`,"errors":[{"message":"synthetic localized error","path":["repository","pullRequest","reviewThreads","nodes",0,"comments","nodes",0,"author","login"]}]}`)...)
	requests := 0
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requests++
		return successResponse(request, body), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreadsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
	if collection == nil {
		t.Fatal("collection is nil")
	}
	counts := collection.Counts()
	retainedThreads, retainedComments := collection.ThreadCount(), collection.CommentCount()
	collection.Release()
	if err == nil || collection.Coverage() != ThreadCollectionPartial || requests != 1 || budget.RequestCount() != 1 ||
		counts.RawCommentElements != 2 || counts.AdmittedCommentElements != 1 || counts.NormalizedCommentElements != 1 ||
		counts.OverflowWitnesses != 1 || counts.AdmissionRefusals != 1 || counts.RetainedThreads != 2 ||
		counts.RetainedComments != 1 || retainedThreads != 2 || retainedComments != 1 || quota.Admitted() != ports.MaximumReviewCommentObservations ||
		budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("localized refusal mishandled page or emitted repeated witness: coverage=%v requests=%d counts=%+v retained=%d/%d quota=%d remainingLease=%d err=%v",
			collection.Coverage(), requests, counts, retainedThreads, retainedComments, quota.Admitted(), budget.RetainedPayloads().Used(), err)
	}
}

func TestGraphQLRefusalWithMalformedOuterPageInfoStopsSource(t *testing.T) {
	quota := ports.NewReviewCommentAdmission()
	for index := uint64(0); index < ports.MaximumReviewCommentObservations; index++ {
		if quota.Admit() != ports.ReviewCommentAdmissionAdmitted {
			t.Fatalf("seed admission %d refused", index)
		}
	}
	thread := testThreadNode("metadata-refusal-thread", testCommentsConnection(
		[]string{testThreadComment("refused", "1", "null")}, false, "null"))
	body := testOuterThreadPage([]string{thread}, true, testJSONString("outer-next"),
		"PR_node", testHeadSHA, "")
	body = bytes.Replace(body, []byte(`"pageInfo":{"hasNextPage":true,"endCursor":"outer-next"}`),
		[]byte(`"pageInfo":[]`), 1)
	requests := 0
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requests++
		return successResponse(request, body), nil
	})
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatal(err)
	}
	collection, err := source.CollectReviewThreadsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
	if collection == nil {
		t.Fatal("collection is nil")
	}
	counts := collection.Counts()
	collection.Release()
	if err == nil || collection.Coverage() != ThreadCollectionPartial || requests != 1 || budget.RequestCount() != 1 ||
		counts.RawCommentElements != 1 || counts.AdmittedCommentElements != 0 || counts.NormalizedCommentElements != 0 ||
		counts.OverflowWitnesses != 1 || counts.AdmissionRefusals != 1 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("malformed metadata after refusal did not remain bounded and partial: coverage=%v counts=%+v requests=%d remainingLease=%d err=%v",
			collection.Coverage(), counts, requests, budget.RetainedPayloads().Used(), err)
	}
}

func TestGraphQLNestedRefusalStopsOuterContinuationAndKeepsCurrentPageSibling(t *testing.T) {
	quota := ports.NewReviewCommentAdmission()
	for index := uint64(0); index < ports.MaximumReviewCommentObservations-1; index++ {
		if quota.Admit() != ports.ReviewCommentAdmissionAdmitted {
			t.Fatalf("seed admission %d refused", index)
		}
	}
	firstThread := testThreadNode("nested-refusal-thread", testCommentsConnection([]string{
		testThreadComment("admitted-before-refusal", "1", "null"),
	}, true, testJSONString("nested-first")))
	secondThread := testThreadNode("page-sibling-thread", testCommentsConnection(nil, false, "null"))
	outer := testOuterThreadPage([]string{firstThread, secondThread}, true, testJSONString("outer-next"),
		"PR_node", testHeadSHA, "")
	nested := testNestedThreadPage("nested-refusal-thread", []string{
		testThreadComment("refused-in-nested-page", "2", `{"id":"admitted-before-refusal"}`),
	}, false, "null")
	transport := &sharedReviewTransport{outerBody: outer,
		nestedBodies: map[string][]byte{"nested-refusal-thread": nested}}
	source, budget := newAdmissionTestSource(t, transport)
	view, err := source.CollectReviewThreadsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
	if view == nil {
		t.Fatal("collection is nil")
	}
	counts := view.Counts()
	operations := transport.operationsSnapshot()
	nestedCoverage := view.NestedCoverage(0)
	view.Release()
	if err == nil || view.Coverage() != ThreadCollectionPartial || strings.Join(operations, ",") !=
		"graphql:outer,graphql:nested:nested-refusal-thread" || budget.RequestCount() != 2 ||
		counts.RawCommentElements != 2 || counts.AdmittedCommentElements != 1 || counts.NormalizedCommentElements != 1 ||
		counts.OverflowWitnesses != 1 || counts.AdmissionRefusals != 1 || counts.RetainedThreads != 2 ||
		counts.RetainedComments != 1 || nestedCoverage != ThreadEnumerationPartial || view.ThreadCount() != 0 ||
		budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("nested refusal did not stop pagination or keep earlier evidence: operations=%v coverage=%v nested=%v counts=%+v requests=%d remainingLease=%d err=%v",
			operations, view.Coverage(), nestedCoverage, counts, budget.RequestCount(), budget.RetainedPayloads().Used(), err)
	}
}

func TestReviewCollectionCancellationAfterAdmissionKeepsCountsAndStopsRequests(t *testing.T) {
	t.Run("REST", func(t *testing.T) {
		budget := testBudget(t)
		requests := 0
		client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
			requests++
			response := successResponse(request, []byte(`[{"id":1,"node_id":"rest-admitted","in_reply_to_id":null}]`))
			response.Header.Set("Link", `<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; rel="next"`)
			return response, nil
		})
		source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		admission := &cancelAfterReviewAdmission{inner: ports.NewReviewCommentAdmission(), cancel: cancel}
		collection, err := source.CollectReviewCommentsWithAdmission(ctx, testPublicPRIdentity(t), admission)
		if collection == nil {
			t.Fatal("collection is nil")
		}
		counts := collection.Counts()
		retained := collection.ObservationCount()
		collection.Release()
		if err == nil || collection.Coverage() != ReviewCommentsPartial || requests != 1 || budget.RequestCount() != 1 ||
			counts.RawCommentElements != 1 || counts.AdmittedCommentElements != 1 || counts.NormalizedCommentElements != 0 ||
			counts.OverflowWitnesses != 0 || retained != 0 || budget.RetainedPayloads().Used() != 0 {
			t.Fatalf("REST cancellation lost admission counts or continued acquisition: coverage=%v counts=%+v retained=%d requests=%d error=%v",
				collection.Coverage(), counts, retained, requests, err)
		}
	})

	t.Run("GraphQL", func(t *testing.T) {
		budget := testBudget(t)
		requests := 0
		body := testOuterThreadPage([]string{testThreadNode("cancel-thread", testCommentsConnection(
			[]string{testThreadComment("graphql-admitted", "1", "null")}, false, "null"))}, true,
			testJSONString("outer-next"), "PR_node", testHeadSHA, "")
		client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
			requests++
			return successResponse(request, body), nil
		})
		source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		admission := &cancelAfterReviewAdmission{inner: ports.NewReviewCommentAdmission(), cancel: cancel}
		collection, err := source.CollectReviewThreadsWithAdmission(ctx, testPublicPRIdentity(t), admission)
		if collection == nil {
			t.Fatal("collection is nil")
		}
		counts := collection.Counts()
		retained := collection.CommentCount()
		collection.Release()
		if err == nil || collection.Coverage() != ThreadCollectionPartial || requests != 1 || budget.RequestCount() != 1 ||
			counts.RawCommentElements != 1 || counts.AdmittedCommentElements != 1 || counts.NormalizedCommentElements != 0 ||
			counts.OverflowWitnesses != 0 || retained != 0 || budget.RetainedPayloads().Used() != 0 {
			t.Fatalf("GraphQL cancellation lost admission counts or continued acquisition: coverage=%v counts=%+v retained=%d requests=%d error=%v",
				collection.Coverage(), counts, retained, requests, err)
		}
	})
}

func TestSharedReviewAdmissionConcreteAdaptersAcrossOrders(t *testing.T) {
	tests := []struct {
		name             string
		restTotal        int
		graphQLTotal     int
		graphQLFirst     bool
		wantRESTCoverage ports.CollectionCoverage
		wantGQLCoverage  ports.CollectionCoverage
		wantRESTRaw      int64
		wantRESTAdmitted int64
		wantGQLRaw       int64
		wantGQLAdmitted  int64
		wantRESTRequests int
	}{
		{name: "REST 1200 then GraphQL 800 exact", restTotal: 1200, graphQLTotal: 800,
			wantRESTCoverage: ports.CollectionCoverageComplete, wantGQLCoverage: ports.CollectionCoverageComplete,
			wantRESTRaw: 1200, wantRESTAdmitted: 1200, wantGQLRaw: 800, wantGQLAdmitted: 800, wantRESTRequests: 12},
		{name: "REST 1200 then GraphQL 801", restTotal: 1200, graphQLTotal: 801,
			wantRESTCoverage: ports.CollectionCoverageComplete, wantGQLCoverage: ports.CollectionCoveragePartial,
			wantRESTRaw: 1200, wantRESTAdmitted: 1200, wantGQLRaw: 801, wantGQLAdmitted: 800, wantRESTRequests: 12},
		{name: "GraphQL 1200 then REST 801", restTotal: 801, graphQLTotal: 1200, graphQLFirst: true,
			wantRESTCoverage: ports.CollectionCoveragePartial, wantGQLCoverage: ports.CollectionCoverageComplete,
			wantRESTRaw: 801, wantRESTAdmitted: 800, wantGQLRaw: 1200, wantGQLAdmitted: 1200, wantRESTRequests: 9},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			transport := &sharedReviewTransport{restTotal: test.restTotal, outerBody: outerPageWithCommentCount(test.graphQLTotal)}
			source, budget := newAdmissionTestSource(t, transport)
			quota := budget.ReviewCommentAdmission()
			var rest ports.ReviewCommentsView
			var threads ports.ReviewThreadsView
			var restErr, threadsErr error
			if test.graphQLFirst {
				threads, threadsErr = source.ListReviewThreadsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
				rest, restErr = source.ListReviewCommentsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
			} else {
				rest, restErr, threads, threadsErr = admissionViews(t, source, quota)
			}
			if rest == nil || threads == nil {
				t.Fatalf("adapter views missing: REST=%v GraphQL=%v", rest, threads)
			}
			defer rest.Release()
			defer threads.Release()
			checkAdapterRelease(t, rest, threads, budget, transport)
			if rest.Coverage() != test.wantRESTCoverage || threads.Coverage() != test.wantGQLCoverage {
				t.Fatalf("coverage REST=%v GraphQL=%v, want %v/%v; errors=%v/%v",
					rest.Coverage(), threads.Coverage(), test.wantRESTCoverage, test.wantGQLCoverage, restErr, threadsErr)
			}
			restCounts, threadCounts := rest.Counts(), threads.Counts()
			if restCounts.RawCommentObservations != test.wantRESTRaw || restCounts.AdmittedCommentObservations != test.wantRESTAdmitted ||
				threadCounts.RawCommentObservations != test.wantGQLRaw || threadCounts.AdmittedCommentObservations != test.wantGQLAdmitted ||
				quota.Admitted() != ports.MaximumReviewCommentObservations {
				t.Fatalf("counts REST=%+v GraphQL=%+v quota=%d", restCounts, threadCounts, quota.Admitted())
			}
			if test.wantRESTCoverage == ports.CollectionCoveragePartial {
				if _, ok := ports.ReviewCollectionErrorOf(restErr); !ok {
					t.Fatalf("partial REST result has no typed error: %v", restErr)
				}
			} else if restErr != nil {
				t.Fatalf("complete REST result has error: %v", restErr)
			}
			if test.wantGQLCoverage == ports.CollectionCoveragePartial {
				if _, ok := ports.ReviewCollectionErrorOf(threadsErr); !ok {
					t.Fatalf("partial GraphQL result has no typed error: %v", threadsErr)
				}
			} else if threadsErr != nil {
				t.Fatalf("complete GraphQL result has error: %v", threadsErr)
			}
			assertAdapterAdmissionAccounting(t, rest, threads, quota)
			operations := transport.operationsSnapshot()
			if budget.RequestCount() != len(operations) {
				t.Fatalf("request count=%d, fake transport operations=%v", budget.RequestCount(), operations)
			}
			restRequests, outerRequests := 0, 0
			for _, operation := range operations {
				if strings.HasPrefix(operation, "rest:") {
					restRequests++
				}
				if operation == "graphql:outer" {
					outerRequests++
				}
			}
			if restRequests != test.wantRESTRequests || outerRequests != 1 {
				t.Fatalf("operation counts REST=%d GraphQL outer=%d all=%v", restRequests, outerRequests, operations)
			}
			rest.Release()
			threads.Release()
			if used := budget.RetainedPayloads().Used(); used != 0 {
				t.Fatalf("released adapter views left %d retained payload bytes", used)
			}
		})
	}
}

func TestSharedReviewAdmissionEmptyAndZeroCapacitySources(t *testing.T) {
	t.Run("both empty", func(t *testing.T) {
		transport := &sharedReviewTransport{outerBody: outerPageWithCommentCount(0)}
		source, budget := newAdmissionTestSource(t, transport)
		quota := budget.ReviewCommentAdmission()
		rest, restErr, threads, threadsErr := admissionViews(t, source, quota)
		defer rest.Release()
		defer threads.Release()
		checkAdapterRelease(t, rest, threads, budget, transport)
		if restErr != nil || threadsErr != nil || rest.Coverage() != ports.CollectionCoverageComplete ||
			threads.Coverage() != ports.CollectionCoverageComplete || quota.Admitted() != 0 || budget.RequestCount() != 2 {
			t.Fatalf("empty collections REST=%v/%v GraphQL=%v/%v admitted=%d requests=%d",
				rest.Coverage(), restErr, threads.Coverage(), threadsErr, quota.Admitted(), budget.RequestCount())
		}
		assertAdapterAdmissionAccounting(t, rest, threads, quota)
	})

	t.Run("full quota then empty GraphQL enumeration", func(t *testing.T) {
		transport := &sharedReviewTransport{restTotal: 2000, outerBody: outerPageWithCommentCount(0)}
		source, budget := newAdmissionTestSource(t, transport)
		quota := budget.ReviewCommentAdmission()
		rest, restErr := source.ListReviewCommentsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
		threads, threadsErr := source.ListReviewThreadsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
		defer rest.Release()
		defer threads.Release()
		checkAdapterRelease(t, rest, threads, budget, transport)
		if restErr != nil || threadsErr != nil || rest.Coverage() != ports.CollectionCoverageComplete ||
			threads.Coverage() != ports.CollectionCoverageComplete || quota.Remaining() != 0 || budget.RequestCount() != 21 {
			t.Fatalf("full then empty coverage=%v/%v errors=%v/%v remaining=%d requests=%d",
				rest.Coverage(), threads.Coverage(), restErr, threadsErr, quota.Remaining(), budget.RequestCount())
		}
		if got := threads.Counts(); got.RawCommentObservations != 0 || got.AdmittedCommentObservations != 0 || got.OverflowWitnesses != 0 {
			t.Fatalf("empty zero-capacity source fabricated comment evidence: %+v", got)
		}
		assertAdapterAdmissionAccounting(t, rest, threads, quota)
	})

	t.Run("full quota then nonempty GraphQL enumeration", func(t *testing.T) {
		transport := &sharedReviewTransport{restTotal: 2000, outerBody: outerPageWithCommentCount(1)}
		source, budget := newAdmissionTestSource(t, transport)
		quota := budget.ReviewCommentAdmission()
		rest, restErr := source.ListReviewCommentsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
		threads, threadsErr := source.ListReviewThreadsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
		defer rest.Release()
		defer threads.Release()
		checkAdapterRelease(t, rest, threads, budget, transport)
		counts := threads.Counts()
		if restErr != nil || rest.Coverage() != ports.CollectionCoverageComplete || threadsErr == nil ||
			threads.Coverage() != ports.CollectionCoveragePartial || counts.RawCommentObservations != 1 ||
			counts.AdmittedCommentObservations != 0 || counts.NormalizedObservations != 0 ||
			counts.OverflowWitnesses != 1 || counts.AdmissionRefusals != 1 || counts.RetainedCommentObservations != 0 {
			t.Fatalf("zero-capacity nonempty enumeration counts=%+v coverage=%v/%v errors=%v/%v",
				counts, rest.Coverage(), threads.Coverage(), restErr, threadsErr)
		}
		assertAdapterAdmissionAccounting(t, rest, threads, quota)
	})
}

func TestSharedReviewAdmissionDuplicateInvalidAndNestedPagination(t *testing.T) {
	t.Run("same logical observation from both sources consumes twice", func(t *testing.T) {
		restBody := []byte(`[{"id":7,"node_id":"shared-comment","in_reply_to_id":null}]`)
		graphQLComment := testThreadComment("shared-comment", "7", "null")
		outer := testOuterThreadPage([]string{testThreadNode("shared-thread",
			testCommentsConnection([]string{graphQLComment}, false, "null"))}, false, "null", "PR_node", testHeadSHA, "")
		transport := &sharedReviewTransport{restBodies: map[int][]byte{1: restBody}, outerBody: outer}
		source, budget := newAdmissionTestSource(t, transport)
		quota := budget.ReviewCommentAdmission()
		rest, restErr, threads, threadsErr := admissionViews(t, source, quota)
		defer rest.Release()
		defer threads.Release()
		checkAdapterRelease(t, rest, threads, budget, transport)
		left, leftOK := rest.ObservationAt(0)
		right, rightOK := threads.CommentAt(0)
		if restErr != nil || threadsErr != nil || !leftOK || !rightOK ||
			left.NodeID.Value != right.NodeID.Value || left.RESTID.Value != right.DatabaseID.Value || quota.Admitted() != 2 {
			t.Fatalf("cross-source duplicate was not separately admitted: REST=%#v/%v GraphQL=%#v/%v quota=%d errors=%v/%v",
				left, leftOK, right, rightOK, quota.Admitted(), restErr, threadsErr)
		}
		assertAdapterAdmissionAccounting(t, rest, threads, quota)
	})

	t.Run("invalid observations consume capacity", func(t *testing.T) {
		invalidOuter := testOuterThreadPage([]string{testThreadNode("invalid-thread",
			testCommentsConnection([]string{"null"}, false, "null"))}, false, "null", "PR_node", testHeadSHA, "")
		transport := &sharedReviewTransport{restBodies: map[int][]byte{1: []byte(`[null]`)}, outerBody: invalidOuter}
		source, budget := newAdmissionTestSource(t, transport)
		quota := budget.ReviewCommentAdmission()
		rest, restErr, threads, threadsErr := admissionViews(t, source, quota)
		defer rest.Release()
		defer threads.Release()
		checkAdapterRelease(t, rest, threads, budget, transport)
		restCounts, threadCounts := rest.Counts(), threads.Counts()
		if restErr == nil || threadsErr == nil || restCounts.AdmittedCommentObservations != 1 ||
			restCounts.NormalizedObservations != 0 || restCounts.InvalidObservations != 1 ||
			threadCounts.AdmittedCommentObservations != 1 || threadCounts.NormalizedObservations != 1 ||
			threadCounts.InvalidCommentObservations != 1 || quota.Admitted() != 2 {
			t.Fatalf("invalid raw observations not separately accounted: REST=%+v GraphQL=%+v errors=%v/%v quota=%d",
				restCounts, threadCounts, restErr, threadsErr, quota.Admitted())
		}
		assertAdapterAdmissionAccounting(t, rest, threads, quota)
	})

	t.Run("nested pagination crosses combined cap", func(t *testing.T) {
		first := testThreadComment("nested-first", "1", "null")
		outer := testOuterThreadPage([]string{testThreadNode("nested-thread",
			testCommentsConnection([]string{first}, true, testJSONString("nested-cursor")))}, false, "null", "PR_node", testHeadSHA, "")
		nested := testNestedThreadPage("nested-thread", []string{testThreadComment("nested-refused", "2", `{"id":"nested-first"}`)}, false, "null")
		transport := &sharedReviewTransport{restTotal: 1999, outerBody: outer,
			nestedBodies: map[string][]byte{"nested-thread": nested}}
		source, budget := newAdmissionTestSource(t, transport)
		quota := budget.ReviewCommentAdmission()
		rest, restErr := source.ListReviewCommentsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
		threads, threadsErr := source.ListReviewThreadsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
		defer rest.Release()
		defer threads.Release()
		checkAdapterRelease(t, rest, threads, budget, transport)
		counts := threads.Counts()
		operations := transport.operationsSnapshot()
		if restErr != nil || threadsErr == nil || rest.Coverage() != ports.CollectionCoverageComplete ||
			threads.Coverage() != ports.CollectionCoveragePartial || counts.RawCommentObservations != 2 ||
			counts.AdmittedCommentObservations != 1 || counts.NormalizedObservations != 1 ||
			counts.OverflowWitnesses != 1 || counts.AdmissionRefusals != 1 ||
			counts.RetainedCommentObservations != 1 || countOperation(operations, "graphql:nested:nested-thread") != 1 ||
			threads.NestedCoverage(0) != ports.EnumerationCoveragePartial ||
			!containsOperation(operations, "graphql:nested:nested-thread") {
			t.Fatalf("nested overflow counts=%+v nestedCoverage=%v operations=%v errors=%v/%v",
				counts, threads.NestedCoverage(0), operations, restErr, threadsErr)
		}
		assertAdapterAdmissionAccounting(t, rest, threads, quota)
	})
}

func containsOperation(operations []string, want string) bool {
	for _, operation := range operations {
		if operation == want {
			return true
		}
	}
	return false
}

func countOperation(operations []string, want string) int {
	count := 0
	for _, operation := range operations {
		if operation == want {
			count++
		}
	}
	return count
}

func TestSharedReviewAdmissionPartialThenExhaustionAndFatalResponse(t *testing.T) {
	t.Run("partial REST evidence then GraphQL consumes remaining quota", func(t *testing.T) {
		transport := &sharedReviewTransport{restTotal: 200, restFailurePage: 2,
			outerBody: outerPageWithCommentCount(1901)}
		source, budget := newAdmissionTestSource(t, transport)
		quota := budget.ReviewCommentAdmission()
		rest, restErr, threads, threadsErr := admissionViews(t, source, quota)
		defer rest.Release()
		defer threads.Release()
		checkAdapterRelease(t, rest, threads, budget, transport)
		restCounts, threadCounts := rest.Counts(), threads.Counts()
		restFailure, restTyped := ports.ReviewCollectionErrorOf(restErr)
		if !restTyped || restFailure.Fatal() || rest.Coverage() != ports.CollectionCoveragePartial ||
			restCounts.RawCommentObservations != 100 || restCounts.AdmittedCommentObservations != 100 ||
			threadsErr == nil || threads.Coverage() != ports.CollectionCoveragePartial ||
			threadCounts.RawCommentObservations != 1901 || threadCounts.AdmittedCommentObservations != 1900 ||
			threadCounts.OverflowWitnesses != 1 || quota.Admitted() != ports.MaximumReviewCommentObservations {
			t.Fatalf("partial-then-exhausted counts REST=%+v GraphQL=%+v coverage=%v/%v errors=%v/%v quota=%d",
				restCounts, threadCounts, rest.Coverage(), threads.Coverage(), restErr, threadsErr, quota.Admitted())
		}
		assertAdapterAdmissionAccounting(t, rest, threads, quota)
	})

	t.Run("fatal GraphQL after REST evidence keeps adapter evidence isolated", func(t *testing.T) {
		transport := &sharedReviewTransport{restTotal: 1, fatalGraphQL: true}
		source, budget := newAdmissionTestSource(t, transport)
		quota := budget.ReviewCommentAdmission()
		rest, restErr := source.ListReviewCommentsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
		threads, threadsErr := source.ListReviewThreadsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
		defer rest.Release()
		defer threads.Release()
		checkAdapterRelease(t, rest, threads, budget, transport)
		threadFailure, typed := ports.ReviewCollectionErrorOf(threadsErr)
		if restErr != nil || rest.Coverage() != ports.CollectionCoverageComplete || rest.ObservationCount() != 1 ||
			!typed || !threadFailure.Fatal() || threads.Coverage() != ports.CollectionCoverageFatal ||
			threads.CommentCount() != 0 || threads.ThreadCount() != 0 || quota.Admitted() != 1 {
			t.Fatalf("fatal GraphQL result REST=%v/%d GraphQL=%v/%d error=%v typed=%t quota=%d",
				rest.Coverage(), rest.ObservationCount(), threads.Coverage(), threads.CommentCount(), threadsErr, typed, quota.Admitted())
		}
		assertAdapterAdmissionAccounting(t, rest, threads, quota)
	})
}

func TestConcurrentSharedReviewAdapterCollectionNeverOverAdmits(t *testing.T) {
	transport := &sharedReviewTransport{restTotal: 1200, outerBody: outerPageWithCommentCount(1200)}
	source, budget := newAdmissionTestSource(t, transport)
	quota := budget.ReviewCommentAdmission()
	type restResult struct {
		view ports.ReviewCommentsView
		err  error
	}
	type threadResult struct {
		view ports.ReviewThreadsView
		err  error
	}
	threadResults := make(chan threadResult, 1)
	restResults := make(chan restResult, 1)
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		view, err := source.ListReviewCommentsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
		restResults <- restResult{view: view, err: err}
	}()
	go func() {
		defer workers.Done()
		view, err := source.ListReviewThreadsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
		threadResults <- threadResult{view: view, err: err}
	}()
	workers.Wait()
	rest, threads := <-restResults, <-threadResults
	if rest.view == nil || threads.view == nil {
		t.Fatalf("concurrent collection missing view: REST=%v GraphQL=%v", rest.view, threads.view)
	}
	defer rest.view.Release()
	defer threads.view.Release()
	checkAdapterRelease(t, rest.view, threads.view, budget, transport)
	if quota.Admitted() != ports.MaximumReviewCommentObservations || quota.Remaining() != 0 {
		t.Fatalf("concurrent quota admitted=%d remaining=%d", quota.Admitted(), quota.Remaining())
	}
	assertAdapterAdmissionAccounting(t, rest.view, threads.view, quota)
	if budget.RequestCount() != len(transport.operationsSnapshot()) {
		t.Fatalf("concurrent requests=%d operations=%v", budget.RequestCount(), transport.operationsSnapshot())
	}
	rest.view.Release()
	threads.view.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("concurrent view release left %d retained payload bytes", used)
	}
}

func TestRESTDecoderRefusesBeforeVisitAndNeverRefunds(t *testing.T) {
	quota := ports.NewReviewCommentAdmission()
	for index := uint64(0); index < ports.MaximumReviewCommentObservations-1; index++ {
		if quota.Admit() != ports.ReviewCommentAdmissionAdmitted {
			t.Fatalf("pre-admit %d refused", index)
		}
	}
	visits := 0
	visited, admitted, decoded, refused, err := decodeReviewCommentPageAdmissionChecked(
		[]byte(`[{"id":1,"node_id":"admitted","in_reply_to_id":null},["refused"]]`),
		func() bool { return quota.Admit() == ports.ReviewCommentAdmissionAdmitted }, nil,
		func([]byte, *int) error { visits++; return nil })
	if err != nil || decoded || !refused || visited != 2 || admitted != 1 || visits != 1 ||
		quota.Admitted() != ports.MaximumReviewCommentObservations {
		t.Fatalf("refusal was processed or miscounted: visited=%d admitted=%d visits=%d decoded=%t refused=%t quota=%d err=%v",
			visited, admitted, visits, decoded, refused, quota.Admitted(), err)
	}
	visitFailure := errors.New("synthetic decoder stop")
	quota = ports.NewReviewCommentAdmission()
	visited, admitted, decoded, refused, err = decodeReviewCommentPageAdmissionChecked(
		[]byte(`[{"id":2,"node_id":"admitted-before-error","in_reply_to_id":null}]`),
		func() bool { return quota.Admit() == ports.ReviewCommentAdmissionAdmitted }, nil,
		func([]byte, *int) error { return visitFailure })
	if !errors.Is(err, visitFailure) || visited != 1 || admitted != 1 || decoded || refused || quota.Admitted() != 1 {
		t.Fatalf("decoder failure refunded or lost admission: visited=%d admitted=%d quota=%d decoded=%t refused=%t err=%v",
			visited, admitted, quota.Admitted(), decoded, refused, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	quota = ports.NewReviewCommentAdmission()
	visitCalls := 0
	visited, admitted, decoded, refused, err = decodeReviewCommentPageAdmissionChecked(
		[]byte(`[{"id":3,"node_id":"admitted-before-cancel","in_reply_to_id":null}]`),
		func() bool {
			admitted := quota.Admit() == ports.ReviewCommentAdmissionAdmitted
			cancel()
			return admitted
		}, func() error { return ctx.Err() }, func([]byte, *int) error { visitCalls++; return nil })
	if !errors.Is(err, context.Canceled) || visited != 1 || admitted != 1 || decoded || refused ||
		visitCalls != 0 || quota.Admitted() != 1 {
		t.Fatalf("cancellation refunded or normalized admitted observation: visited=%d admitted=%d quota=%d visits=%d err=%v",
			visited, admitted, quota.Admitted(), visitCalls, err)
	}
}

func TestGraphQLRetainsAdmissionCountsWhenLaterNodeMetadataIsMalformed(t *testing.T) {
	comment := testThreadComment("count-before-pageinfo-error", "1", "null")
	badConnection := `{"nodes":[` + comment + `],"pageInfo":[]}`
	transport := &sharedReviewTransport{outerBody: testOuterThreadPage([]string{
		testThreadNode("malformed-pageinfo-thread", badConnection),
	}, false, "null", "PR_node", testHeadSHA, "")}
	source, budget := newAdmissionTestSource(t, transport)
	quota := budget.ReviewCommentAdmission()
	collection, err := source.CollectReviewThreadsWithAdmission(context.Background(), testPublicPRIdentity(t), quota)
	if collection == nil {
		t.Fatal("malformed GraphQL collection is nil")
	}
	defer collection.Release()
	counts := collection.Counts()
	if err == nil || collection.Coverage() != ThreadCollectionPartial || counts.RawCommentElements != 1 ||
		counts.AdmittedCommentElements != 1 || counts.NormalizedCommentElements != 1 ||
		counts.OverflowWitnesses != 0 || counts.RetainedComments != 1 || quota.Admitted() != 1 {
		t.Fatalf("later metadata failure lost earlier admission: counts=%+v coverage=%v quota=%d err=%v",
			counts, collection.Coverage(), quota.Admitted(), err)
	}
}

type admissionInspectPRSource struct{ identity ports.PRIdentity }

func (source admissionInspectPRSource) GetPR(_ context.Context, target domain.Target) (ports.PRIdentity, error) {
	if !target.SameRepository(source.identity.Target()) || target.PRNumber() != source.identity.Target().PRNumber() {
		return ports.PRIdentity{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	return source.identity, nil
}

type admissionInspectComparisonSource struct{}

func (admissionInspectComparisonSource) Compare(context.Context, ports.PublicRepositoryIdentity,
	domain.SHA, domain.SHA) (ports.ComparisonView, error) {
	return nil, ports.NewComparisonError(ports.ComparisonFailureSource)
}

type admissionInspectBlobSource struct{}

func (admissionInspectBlobSource) ReadFile(context.Context, ports.PublicRepositoryIdentity,
	domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
	return nil, ports.NewBlobError(ports.BlobFailureSource)
}

type admissionInspectClock struct{}

func (admissionInspectClock) Now() time.Time { return fixedCommentClock() }

func newAdmissionTestInspector(t *testing.T, source *IdentitySource, budget *InvocationBudget) *app.Inspector {
	t.Helper()
	identity := testPublicPRIdentity(t)
	inspector, err := app.NewInspector(app.InspectDependencies{
		PRSource:       admissionInspectPRSource{identity: identity},
		ReviewComments: source, ReviewThreads: source,
		Comparisons: admissionInspectComparisonSource{}, Blobs: admissionInspectBlobSource{},
		Admission: source.ReconciliationAdmission(), Invocation: budget, Clock: admissionInspectClock{},
	})
	if err != nil {
		t.Fatalf("app.NewInspector() error = %v", err)
	}
	return inspector
}

func sharedLogicalObservationFixtures() (restBody, outerBody []byte) {
	restBody = []byte(`[{"id":7,"node_id":"shared-app-comment","in_reply_to_id":null}]`)
	comment := testThreadComment("shared-app-comment", "7", "null")
	outerBody = testOuterThreadPage([]string{testThreadNode("shared-app-thread",
		testCommentsConnection([]string{comment}, false, "null"))}, false, "null", "PR_node", testHeadSHA, "")
	return restBody, outerBody
}

func TestInspectConcreteAdaptersShareAdmissionAcrossAttemptsAndInvocations(t *testing.T) {
	t.Run("partial quota exhaustion preserves acquired record and does not reset", func(t *testing.T) {
		restBody, outerBody := sharedLogicalObservationFixtures()
		transport := &sharedReviewTransport{restBodies: map[int][]byte{1: restBody}, outerBody: outerBody}
		source, budget := newAdmissionTestSource(t, transport)
		quota := budget.ReviewCommentAdmission()
		for index := uint64(0); index < ports.MaximumReviewCommentObservations-1; index++ {
			if quota.Admit() != ports.ReviewCommentAdmissionAdmitted {
				t.Fatalf("seed admission %d refused", index)
			}
		}
		inspector := newAdmissionTestInspector(t, source, budget)
		identity := testPublicPRIdentity(t)
		first := inspector.Inspect(context.Background(), identity.Target())
		if first.Status != app.AttemptPartial || first.Finalization != app.FinalizationPending || first.RecordCount() == 0 {
			t.Fatalf("first Inspect outcome=%v finalization=%v records=%d, want partial with retained logical record",
				first.Status, first.Finalization, first.RecordCount())
		}
		summary := first.CollectionSummary()
		if summary.RESTCoverage != ports.CollectionCoverageComplete || summary.GraphQLCoverage != ports.CollectionCoveragePartial ||
			summary.CommentCounts.AdmittedCommentObservations != 1 ||
			summary.ThreadCounts.AdmittedCommentObservations != 0 || summary.ThreadCounts.OverflowWitnesses != 1 ||
			quota.Admitted() != ports.MaximumReviewCommentObservations {
			t.Fatalf("first Inspect summary=%#v quota=%d", summary, quota.Admitted())
		}
		first.Release()

		second := inspector.Inspect(context.Background(), identity.Target())
		defer second.Release()
		secondSummary := second.CollectionSummary()
		if second.Status != app.AttemptPartial || second.Finalization != app.FinalizationPending ||
			secondSummary.CommentCounts.AdmittedCommentObservations != 0 ||
			secondSummary.CommentCounts.OverflowWitnesses != 1 ||
			secondSummary.ThreadCounts.AdmittedCommentObservations != 0 ||
			secondSummary.ThreadCounts.OverflowWitnesses != 1 || quota.Admitted() != ports.MaximumReviewCommentObservations {
			t.Fatalf("second Inspect reset or misreported exhausted quota: status=%v summary=%#v quota=%d",
				second.Status, secondSummary, quota.Admitted())
		}
		if budget.RequestCount() != 4 {
			t.Fatalf("ordinary source requests=%d, want four; C17 finalization remains pending", budget.RequestCount())
		}
	})

	t.Run("exactly full quota can complete when the other source is empty", func(t *testing.T) {
		restBody, _ := sharedLogicalObservationFixtures()
		transport := &sharedReviewTransport{restBodies: map[int][]byte{1: restBody}, outerBody: outerPageWithCommentCount(0)}
		source, budget := newAdmissionTestSource(t, transport)
		quota := budget.ReviewCommentAdmission()
		for index := uint64(0); index < ports.MaximumReviewCommentObservations-1; index++ {
			if quota.Admit() != ports.ReviewCommentAdmissionAdmitted {
				t.Fatalf("seed admission %d refused", index)
			}
		}
		inspector := newAdmissionTestInspector(t, source, budget)
		identity := testPublicPRIdentity(t)
		result := inspector.Inspect(context.Background(), identity.Target())
		defer result.Release()
		summary := result.CollectionSummary()
		if result.Status == app.AttemptFatal || result.Finalization != app.FinalizationPending ||
			summary.RESTCoverage != ports.CollectionCoverageComplete || summary.GraphQLCoverage != ports.CollectionCoverageComplete ||
			summary.CommentCounts.AdmittedCommentObservations != 1 ||
			summary.ThreadCounts.AdmittedCommentObservations != 0 || quota.Admitted() != ports.MaximumReviewCommentObservations ||
			budget.RequestCount() != 2 {
			t.Fatalf("exact-boundary Inspect status=%v finalization=%v summary=%#v quota=%d requests=%d",
				result.Status, result.Finalization, summary, quota.Admitted(), budget.RequestCount())
		}
	})

	t.Run("fresh invocation admits the same logical comment twice", func(t *testing.T) {
		restBody, outerBody := sharedLogicalObservationFixtures()
		transport := &sharedReviewTransport{restBodies: map[int][]byte{1: restBody}, outerBody: outerBody}
		source, budget := newAdmissionTestSource(t, transport)
		if budget.ReviewCommentAdmission().Admitted() != 0 {
			t.Fatal("new invocation did not start with a fresh quota")
		}
		inspector := newAdmissionTestInspector(t, source, budget)
		identity := testPublicPRIdentity(t)
		result := inspector.Inspect(context.Background(), identity.Target())
		defer result.Release()
		if result.Status == app.AttemptFatal || result.Finalization != app.FinalizationPending ||
			budget.ReviewCommentAdmission().Admitted() != 2 || budget.RequestCount() != 2 {
			t.Fatalf("fresh invocation result=%v finalization=%v quota=%d requests=%d",
				result.Status, result.Finalization, budget.ReviewCommentAdmission().Admitted(), budget.RequestCount())
		}
		if result.RecordCount() != 1 {
			t.Fatalf("cross-source duplicate produced %d logical records, want one", result.RecordCount())
		}
	})

	t.Run("fatal collection sanitizes application result", func(t *testing.T) {
		restBody, _ := sharedLogicalObservationFixtures()
		transport := &sharedReviewTransport{restBodies: map[int][]byte{1: restBody}, fatalGraphQL: true}
		source, budget := newAdmissionTestSource(t, transport)
		inspector := newAdmissionTestInspector(t, source, budget)
		identity := testPublicPRIdentity(t)
		result := inspector.Inspect(context.Background(), identity.Target())
		defer result.Release()
		if result.Status != app.AttemptFatal || result.Finalization != app.FinalizationPending || result.RecordCount() != 0 {
			t.Fatalf("fatal Inspect result status=%v finalization=%v records=%d",
				result.Status, result.Finalization, result.RecordCount())
		}
		if budget.RequestCount() != 2 {
			t.Fatalf("fatal acquisition used %d requests; finalization must remain unconsumed", budget.RequestCount())
		}
	})
}
