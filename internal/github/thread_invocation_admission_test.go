package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

type threadPageQueue struct {
	mu       sync.Mutex
	bodies   [][]byte
	requests int
}

func (queue *threadPageQueue) roundTrip(request *http.Request) (*http.Response, error) {
	if request.Method != http.MethodPost {
		return nil, fmt.Errorf("unexpected synthetic request method")
	}
	var envelope struct {
		Query string `json:"query"`
	}
	if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
		return nil, err
	}
	if envelope.Query != reviewThreadsQuery {
		return nil, fmt.Errorf("unexpected synthetic query")
	}
	queue.mu.Lock()
	defer queue.mu.Unlock()
	index := queue.requests
	queue.requests++
	if index >= len(queue.bodies) {
		return nil, fmt.Errorf("synthetic thread page queue exhausted")
	}
	return successResponse(request, queue.bodies[index]), nil
}

func (queue *threadPageQueue) requestCount() int {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	return queue.requests
}

func queuedThreadSource(t *testing.T, queue *threadPageQueue) (*IdentitySource, *InvocationBudget) {
	t.Helper()
	budget := testBudget(t)
	client := testClient(t, budget, queue.roundTrip)
	source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
	if err != nil {
		t.Fatalf("NewIdentitySourceWithClock() error = %v", err)
	}
	return source, budget
}

func syntheticThreadPages(count, identityStart int, terminalAtLimit bool) [][]byte {
	if count == 0 {
		return [][]byte{testOuterThreadPage(nil, false, "null", "PR_node", testHeadSHA, "")}
	}
	pages := make([][]byte, 0, (count+maxGraphQLPageNodes-1)/maxGraphQLPageNodes)
	for pageIndex, consumed := 0, 0; consumed < count; pageIndex++ {
		pageCount := min(count-consumed, maxGraphQLPageNodes)
		if count-consumed == maxGraphQLPageNodes+1 {
			// Simulate one bounded overfull response element after the 50 admitted
			// page nodes. The decoder frames that single overflow witness only.
			pageCount++
		}
		nodes := make([]string, 0, pageCount)
		for offset := 0; offset < pageCount; offset++ {
			threadID := fmt.Sprintf("restart-thread-%04d", identityStart+consumed+offset+1)
			nodes = append(nodes, testThreadNode(threadID, testCommentsConnection(nil, false, "null")))
		}
		consumed += pageCount
		hasNext := consumed < count || terminalAtLimit && consumed == count
		cursor := "null"
		if hasNext {
			cursor = fmt.Sprintf("%q", fmt.Sprintf("outer-cursor-%d", pageIndex+1))
		}
		pages = append(pages, testOuterThreadPage(nodes, hasNext, cursor, "PR_node", testHeadSHA, ""))
	}
	return pages
}

func assertInvocationThreadCounts(t *testing.T, counts ThreadAcquisitionCounts,
	raw, admitted, normalized, usable, witnesses, refusals, retained int64,
) {
	t.Helper()
	if !counts.ThreadAdmissionTracked || counts.RawThreadElements != raw || counts.AdmittedThreadElements != admitted ||
		counts.NormalizedThreadElements != normalized || counts.UsableThreadElements != usable ||
		counts.ThreadOverflowWitnesses != witnesses || counts.ThreadAdmissionRefusals != refusals ||
		counts.RetainedThreads != retained {
		t.Fatalf("thread admission counts = %+v, want raw/admitted/normalized/usable/witness/refusal/retained %d/%d/%d/%d/%d/%d/%d",
			counts, raw, admitted, normalized, usable, witnesses, refusals, retained)
	}
}

func assertThreadAdmissionIssue(t *testing.T, collection *ReviewThreadsCollection) {
	t.Helper()
	for _, issue := range collection.Issues() {
		if issue.Kind() == ThreadIssueResourceLimit && issue.FailureClass() == ErrorResourceLimit {
			return
		}
	}
	t.Fatalf("missing bounded resource-limit issue: %v", collection.Issues())
}

func TestInvocationThreadAdmissionSurvivesRealBudgetRestart(t *testing.T) {
	for _, test := range []struct {
		name             string
		first            int
		second           int
		duplicateSecond  bool
		continuation     bool
		wantSecondRaw    int64
		wantSecondAdmit  int64
		wantSecondUsable int64
		wantWitness      int64
		wantRefusal      int64
		wantRetained     int64
		wantPartial      bool
	}{
		{name: "350 plus 150 duplicate identities complete", first: 350, second: 150, duplicateSecond: true,
			wantSecondRaw: 150, wantSecondAdmit: 150, wantSecondUsable: 150, wantRetained: 150},
		{name: "350 plus 151 stops at one refused witness", first: 350, second: 151,
			wantSecondRaw: 151, wantSecondAdmit: 150, wantSecondUsable: 150, wantWitness: 1,
			wantRefusal: 1, wantRetained: 150, wantPartial: true},
		{name: "exact 500 terminal then one empty terminal probe", first: 500,
			wantSecondRaw: 0, wantSecondAdmit: 0, wantSecondUsable: 0, wantRetained: 0},
		{name: "exact 500 with known continuation does not probe", first: 500, continuation: true,
			wantSecondRaw: 0, wantSecondAdmit: 0, wantSecondUsable: 0, wantRetained: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			pages := syntheticThreadPages(test.first, 0, test.continuation)
			secondStart := test.first
			if test.duplicateSecond {
				secondStart = 0
			}
			pages = append(pages, syntheticThreadPages(test.second, secondStart, false)...)
			queue := &threadPageQueue{bodies: pages}
			source, budget := queuedThreadSource(t, queue)
			threadQuota := budget.ReviewThreadAdmission()
			commentQuota := budget.ReviewCommentAdmission()
			ctx := context.Background()

			first, firstErr := source.CollectReviewThreadsWithAdmissions(ctx, testPublicPRIdentity(t),
				threadQuota, commentQuota)
			if first == nil || test.continuation && firstErr == nil || !test.continuation && firstErr != nil {
				t.Fatalf("first collection = %v, error %v", first, firstErr)
			}
			firstCounts := first.Counts()
			assertInvocationThreadCounts(t, firstCounts, int64(test.first), int64(test.first),
				int64(test.first), int64(test.first), 0, 0, int64(test.first))
			if test.first == 500 && !test.continuation &&
				(first.Coverage() != ThreadCollectionComplete || first.OuterCoverage() != ThreadEnumerationComplete) {
				t.Fatalf("exact terminal limit should be complete: coverage=%q outer=%q issues=%v",
					first.Coverage(), first.OuterCoverage(), first.Issues())
			}
			if test.continuation {
				if first.Coverage() != ThreadCollectionPartial || first.OuterCoverage() != ThreadEnumerationPartial {
					t.Fatalf("known continuation at exact limit should be partial: coverage=%q outer=%q",
						first.Coverage(), first.OuterCoverage())
				}
				assertThreadAdmissionIssue(t, first)
			}
			first.Release()
			if threadQuota.Admitted() != uint64(test.first) || threadQuota.Remaining() != uint64(500-test.first) {
				t.Fatalf("view release refunded thread quota: admitted=%d remaining=%d",
					threadQuota.Admitted(), threadQuota.Remaining())
			}
			if budget.RetainedPayloads().Used() != 0 {
				t.Fatalf("first collection release left retained payload bytes: %d", budget.RetainedPayloads().Used())
			}
			if !budget.RestartFits(ctx, 1, time.Second) {
				t.Fatal("real InvocationBudget rejected a restart while preserving finalization capacity")
			}
			if err := budget.BeginNextAttempt(ctx, 1, time.Second); err != nil {
				t.Fatalf("real InvocationBudget restart transition failed: %v", err)
			}
			if threadQuota != budget.ReviewThreadAdmission() || threadQuota.Admitted() != uint64(test.first) {
				t.Fatalf("restart replaced or reset thread quota: admitted=%d", threadQuota.Admitted())
			}

			second, secondErr := source.CollectReviewThreadsWithAdmissions(ctx, testPublicPRIdentity(t),
				threadQuota, commentQuota)
			if second == nil {
				t.Fatalf("second collection is nil: %v", secondErr)
			}
			secondCounts := second.Counts()
			assertInvocationThreadCounts(t, secondCounts, test.wantSecondRaw, test.wantSecondAdmit,
				test.wantSecondAdmit, test.wantSecondUsable, test.wantWitness, test.wantRefusal, test.wantRetained)
			if test.wantPartial {
				if second.Coverage() != ThreadCollectionPartial || second.OuterCoverage() != ThreadEnumerationPartial || secondErr == nil {
					t.Fatalf("overflow should remain reportable partial evidence: coverage=%q outer=%q error=%v",
						second.Coverage(), second.OuterCoverage(), secondErr)
				}
				assertThreadAdmissionIssue(t, second)
				var collectionError *ReviewThreadsCollectionError
				if !errors.As(secondErr, &collectionError) || collectionError.FailureClass() != ErrorResourceLimit {
					t.Fatalf("overflow error is not typed resource admission: %v", secondErr)
				}
			} else if second.Coverage() != ThreadCollectionComplete || second.OuterCoverage() != ThreadEnumerationComplete || secondErr != nil {
				t.Fatalf("terminal second collection should be complete: coverage=%q outer=%q error=%v",
					second.Coverage(), second.OuterCoverage(), secondErr)
			}
			if threadQuota.Admitted() != ports.MaximumReviewThreadObservations || commentQuota.Admitted() != 0 {
				t.Fatalf("invocation quotas after restart = thread %d, comment %d", threadQuota.Admitted(), commentQuota.Admitted())
			}
			second.Release()
			if budget.RequestCount() != queue.requestCount() || queue.requestCount() != len(pages) {
				t.Fatalf("HTTP accounting mismatch: budget=%d transport=%d queuedPages=%d",
					budget.RequestCount(), queue.requestCount(), len(pages))
			}
			if used := budget.RetainedPayloads().Used(); used != 0 {
				t.Fatalf("released collections left %d retained payload bytes", used)
			}
			budget.Release()
		})
	}
}

func TestThreadAdmissionRefusalSkipsSemanticNodeAndComments(t *testing.T) {
	threadQuota := ports.NewReviewThreadAdmission()
	for range ports.MaximumReviewThreadObservations {
		if threadQuota.Admit() != ports.ReviewThreadAdmissionAdmitted {
			t.Fatal("failed to seed exhausted thread quota")
		}
	}
	commentQuota := ports.NewReviewCommentAdmission()
	thread := testThreadNode("must-not-be-decoded", testCommentsConnection([]string{
		testThreadComment("must-not-be-admitted", "1", "null"),
	}, false, "null"))
	queue := &threadPageQueue{bodies: [][]byte{testOuterThreadPage([]string{thread,
		testThreadNode("second-refused-witness", testCommentsConnection(nil, false, "null")),
	}, true, `"outer-next"`, "PR_node", testHeadSHA, "")}}
	source, budget := queuedThreadSource(t, queue)
	collection, err := source.CollectReviewThreadsWithAdmissions(context.Background(), testPublicPRIdentity(t),
		threadQuota, commentQuota)
	if collection == nil || err == nil {
		t.Fatalf("refused collection=%v error=%v", collection, err)
	}
	counts := collection.Counts()
	assertInvocationThreadCounts(t, counts, 1, 0, 0, 0, 1, 1, 0)
	if counts.RawCommentElements != 0 || counts.AdmittedCommentElements != 0 || commentQuota.Admitted() != 0 ||
		collection.ThreadCount() != 0 || collection.CommentCount() != 0 || queue.requestCount() != 1 {
		t.Fatalf("refused node was semantically processed: counts=%+v retained=%d/%d comments=%d requests=%d",
			counts, collection.ThreadCount(), collection.CommentCount(), commentQuota.Admitted(), queue.requestCount())
	}
	if collection.Coverage() != ThreadCollectionPartial || collection.OuterCoverage() != ThreadEnumerationPartial {
		t.Fatalf("refused node coverage=%q outer=%q", collection.Coverage(), collection.OuterCoverage())
	}
	assertThreadAdmissionIssue(t, collection)
	collection.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("refusal cleanup left %d retained bytes", used)
	}
	budget.Release()
}

func TestIdentitySourceAdmissionAdapterReturnsProviderNeutralThreadCounts(t *testing.T) {
	threadQuota := ports.NewReviewThreadAdmission()
	for range ports.MaximumReviewThreadObservations {
		if threadQuota.Admit() != ports.ReviewThreadAdmissionAdmitted {
			t.Fatal("failed to seed exhausted thread quota")
		}
	}
	commentQuota := ports.NewReviewCommentAdmission()
	queue := &threadPageQueue{bodies: [][]byte{testOuterThreadPage([]string{
		testThreadNode("refused-through-adapter", testCommentsConnection([]string{
			testThreadComment("refused-comment", "1", "null"),
		}, false, "null")),
	}, true, `"outer-next"`, "PR_node", testHeadSHA, "")}}
	source, budget := queuedThreadSource(t, queue)
	view, err := source.ListReviewThreadsWithAdmissions(context.Background(), testPublicPRIdentity(t),
		threadQuota, commentQuota)
	if view == nil || err == nil {
		t.Fatalf("adapter view=%v error=%v", view, err)
	}
	defer view.Release()
	collectionError, ok := ports.ReviewCollectionErrorOf(err)
	counts := view.Counts()
	if !ok || collectionError.Kind() != ports.CollectionFailureResourceLimit || !counts.ThreadAdmissionTracked ||
		counts.RawThreadObservations != 1 || counts.AdmittedThreadObservations != 0 ||
		counts.NormalizedThreadObservations != 0 || counts.UsableThreadObservations != 0 ||
		counts.ThreadOverflowWitnesses != 1 || counts.ThreadAdmissionRefusals != 1 ||
		counts.RawCommentObservations != 0 || commentQuota.Admitted() != 0 || queue.requestCount() != 1 {
		t.Fatalf("provider-neutral adapter lost thread admission or refusal evidence: counts=%+v error=%v comments=%d requests=%d",
			counts, err, commentQuota.Admitted(), queue.requestCount())
	}
	view.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("adapter release left %d retained bytes", used)
	}
	budget.Release()
}

func TestThreadAdmissionAllowsOneBoundedWitnessInPage(t *testing.T) {
	threadQuota := ports.NewReviewThreadAdmission()
	for range ports.MaximumReviewThreadObservations - 1 {
		if threadQuota.Admit() != ports.ReviewThreadAdmissionAdmitted {
			t.Fatal("failed to seed one remaining thread admission")
		}
	}
	commentQuota := ports.NewReviewCommentAdmission()
	nodes := []string{
		testThreadNode("last-admitted", testCommentsConnection(nil, true, `"nested-next"`)),
		testThreadNode("first-refused", testCommentsConnection([]string{
			testThreadComment("refused-comment", "2", "null"),
		}, false, "null")),
		testThreadNode("second-refused", testCommentsConnection(nil, false, "null")),
	}
	queue := &threadPageQueue{bodies: [][]byte{testOuterThreadPage(nodes, true, `"outer-next"`, "PR_node", testHeadSHA, "")}}
	source, budget := queuedThreadSource(t, queue)
	collection, err := source.CollectReviewThreadsWithAdmissions(context.Background(), testPublicPRIdentity(t),
		threadQuota, commentQuota)
	if collection == nil || err == nil {
		t.Fatalf("overflow collection=%v error=%v", collection, err)
	}
	counts := collection.Counts()
	assertInvocationThreadCounts(t, counts, 2, 1, 1, 1, 1, 1, 1)
	if commentQuota.Admitted() != 0 || counts.RawCommentElements != 0 || collection.ThreadCount() != 1 ||
		counts.IncompleteNestedConnections != 1 || queue.requestCount() != 1 {
		t.Fatalf("refused node/comments escaped bounded witness: counts=%+v retained=%d comments=%d requests=%d",
			counts, collection.ThreadCount(), commentQuota.Admitted(), queue.requestCount())
	}
	collection.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("bounded witness cleanup left %d retained bytes", used)
	}
	budget.Release()
}

func TestCommentExhaustionDoesNotBypassThreadAdmission(t *testing.T) {
	threadQuota := ports.NewReviewThreadAdmission()
	commentQuota := ports.NewReviewCommentAdmission()
	for range ports.MaximumReviewCommentObservations {
		if commentQuota.Admit() != ports.ReviewCommentAdmissionAdmitted {
			t.Fatal("failed to seed exhausted comment quota")
		}
	}
	queue := &threadPageQueue{bodies: [][]byte{testOuterThreadPage([]string{
		testThreadNode("thread-still-admitted", testCommentsConnection([]string{
			testThreadComment("refused-comment", "1", "null"),
		}, false, "null")),
	}, false, "null", "PR_node", testHeadSHA, "")}}
	source, budget := queuedThreadSource(t, queue)
	collection, err := source.CollectReviewThreadsWithAdmissions(context.Background(), testPublicPRIdentity(t),
		threadQuota, commentQuota)
	if collection == nil || err == nil || collection.Coverage() != ThreadCollectionPartial {
		t.Fatalf("comment-exhausted collection=%v error=%v", collection, err)
	}
	counts := collection.Counts()
	assertInvocationThreadCounts(t, counts, 1, 1, 1, 1, 0, 0, 1)
	if threadQuota.Admitted() != 1 || commentQuota.Admitted() != ports.MaximumReviewCommentObservations ||
		counts.RawCommentElements != 1 || counts.AdmittedCommentElements != 0 || counts.OverflowWitnesses != 1 ||
		counts.AdmissionRefusals != 1 || queue.requestCount() != 1 {
		t.Fatalf("comment and thread exhaustion were coupled: counts=%+v thread=%d comment=%d requests=%d",
			counts, threadQuota.Admitted(), commentQuota.Admitted(), queue.requestCount())
	}
	collection.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("independent quota cleanup left %d bytes", used)
	}
	budget.Release()
}

func TestThreadAdmissionCountsDuplicatesAndUnusableNodesBeforeRetention(t *testing.T) {
	first := testThreadNode("duplicate-thread", testCommentsConnection(nil, false, "null"))
	invalidID := strings.Replace(testThreadNode("invalid-thread", testCommentsConnection(nil, false, "null")),
		`"id":"invalid-thread"`, `"id":17`, 1)
	unusableID := strings.Replace(testThreadNode("unusable-thread", testCommentsConnection(nil, false, "null")),
		`"id":"unusable-thread"`, `"id":null`, 1)
	queue := &threadPageQueue{bodies: [][]byte{testOuterThreadPage([]string{first, first, invalidID, unusableID},
		false, "null", "PR_node", testHeadSHA, "")}}
	source, budget := queuedThreadSource(t, queue)
	threadQuota := budget.ReviewThreadAdmission()
	collection, err := source.CollectReviewThreadsWithAdmissions(context.Background(), testPublicPRIdentity(t),
		threadQuota, budget.ReviewCommentAdmission())
	if collection == nil || err == nil || collection.Coverage() != ThreadCollectionPartial {
		t.Fatalf("collection=%v error=%v", collection, err)
	}
	counts := collection.Counts()
	assertInvocationThreadCounts(t, counts, 4, 4, 4, 2, 0, 0, counts.RetainedThreads)
	if counts.ExactDuplicateThreads != 1 || counts.InvalidThreadObservations == 0 || counts.UnusableThreadObservations == 0 ||
		threadQuota.Admitted() != 4 || collection.Coverage() != ThreadCollectionPartial {
		t.Fatalf("duplicate/invalid/unusable observations bypassed admission or were not diagnosed: counts=%+v coverage=%q",
			counts, collection.Coverage())
	}
	collection.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("duplicate/unusable cleanup left %d retained bytes", used)
	}
	budget.Release()
}

func TestZeroCapacityThreadProbeStopsAfterEmptyNonterminalPage(t *testing.T) {
	threadQuota := ports.NewReviewThreadAdmission()
	for range ports.MaximumReviewThreadObservations {
		threadQuota.Admit()
	}
	queue := &threadPageQueue{bodies: [][]byte{testOuterThreadPage(nil, true, `"outer-next"`, "PR_node", testHeadSHA, "")}}
	source, budget := queuedThreadSource(t, queue)
	collection, err := source.CollectReviewThreadsWithAdmissions(context.Background(), testPublicPRIdentity(t),
		threadQuota, ports.NewReviewCommentAdmission())
	if collection == nil || err == nil || collection.Coverage() != ThreadCollectionPartial ||
		collection.OuterCoverage() != ThreadEnumerationPartial || queue.requestCount() != 1 {
		t.Fatalf("empty nonterminal capacity probe repeated or claimed completion: collection=%v err=%v requests=%d",
			collection, err, queue.requestCount())
	}
	assertInvocationThreadCounts(t, collection.Counts(), 0, 0, 0, 0, 0, 0, 0)
	assertThreadAdmissionIssue(t, collection)
	collection.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("empty probe cleanup left %d retained bytes", used)
	}
	budget.Release()
}

type cancelAfterReviewThreadAdmission struct {
	inner  ports.ReviewThreadAdmission
	cancel context.CancelFunc
	once   sync.Once
}

func (admission *cancelAfterReviewThreadAdmission) Admit() ports.ReviewThreadAdmissionResult {
	result := admission.inner.Admit()
	if result == ports.ReviewThreadAdmissionAdmitted && admission.cancel != nil {
		admission.once.Do(admission.cancel)
	}
	return result
}

func (admission *cancelAfterReviewThreadAdmission) Admitted() uint64 {
	return admission.inner.Admitted()
}

func (admission *cancelAfterReviewThreadAdmission) Remaining() uint64 {
	return admission.inner.Remaining()
}

func TestThreadCancellationAfterAdmissionDoesNotRefund(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	threadQuota := &cancelAfterReviewThreadAdmission{inner: ports.NewReviewThreadAdmission(), cancel: cancel}
	commentQuota := ports.NewReviewCommentAdmission()
	queue := &threadPageQueue{bodies: [][]byte{testOuterThreadPage([]string{
		testThreadNode("cancel-after-admission", testCommentsConnection([]string{
			testThreadComment("never-processed", "1", "null"),
		}, false, "null")),
	}, false, "null", "PR_node", testHeadSHA, "")}}
	source, budget := queuedThreadSource(t, queue)
	collection, err := source.CollectReviewThreadsWithAdmissions(ctx, testPublicPRIdentity(t), threadQuota, commentQuota)
	if collection == nil || err == nil || collection.Coverage() != ThreadCollectionPartial {
		t.Fatalf("canceled collection=%v error=%v", collection, err)
	}
	assertInvocationThreadCounts(t, collection.Counts(), 1, 1, 0, 0, 0, 0, 0)
	if threadQuota.Admitted() != 1 || commentQuota.Admitted() != 0 || collection.ThreadCount() != 0 ||
		collection.CommentCount() != 0 || queue.requestCount() != 1 {
		t.Fatalf("cancellation refunded or semantically processed node: thread=%d comment=%d counts=%+v requests=%d",
			threadQuota.Admitted(), commentQuota.Admitted(), collection.Counts(), queue.requestCount())
	}
	collection.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("cancellation cleanup left %d retained bytes", used)
	}
	budget.Release()
}

func TestFailedThreadDecodeAdmissionSurvivesRestart(t *testing.T) {
	badConnection := `{"nodes":[],"pageInfo":[]}`
	firstPage := testOuterThreadPage([]string{testThreadNode("admitted-before-decode-failure", badConnection)},
		false, "null", "PR_node", testHeadSHA, "")
	secondPage := testOuterThreadPage([]string{testThreadNode("next-attempt-node",
		testCommentsConnection(nil, false, "null"))}, false, "null", "PR_node", testHeadSHA, "")
	queue := &threadPageQueue{bodies: [][]byte{firstPage, secondPage}}
	source, budget := queuedThreadSource(t, queue)
	threadQuota, commentQuota := budget.ReviewThreadAdmission(), budget.ReviewCommentAdmission()
	ctx := context.Background()
	first, err := source.CollectReviewThreadsWithAdmissions(ctx, testPublicPRIdentity(t), threadQuota, commentQuota)
	if first == nil || err == nil || first.Coverage() != ThreadCollectionPartial {
		t.Fatalf("decode-failing first collection=%v error=%v", first, err)
	}
	assertInvocationThreadCounts(t, first.Counts(), 1, 1, 1, 1, 0, 0, 1)
	first.Release()
	if threadQuota.Admitted() != 1 {
		t.Fatalf("first failed decode refunded admission: %d", threadQuota.Admitted())
	}
	if !budget.RestartFits(ctx, 1, time.Second) {
		t.Fatal("InvocationBudget rejected restart after failed decode")
	}
	if err := budget.BeginNextAttempt(ctx, 1, time.Second); err != nil {
		t.Fatalf("BeginNextAttempt() after decode failure: %v", err)
	}
	second, secondErr := source.CollectReviewThreadsWithAdmissions(ctx, testPublicPRIdentity(t), threadQuota, commentQuota)
	if second == nil || secondErr != nil || second.Coverage() != ThreadCollectionComplete {
		t.Fatalf("second collection after decode failure=%v error=%v", second, secondErr)
	}
	assertInvocationThreadCounts(t, second.Counts(), 1, 1, 1, 1, 0, 0, 1)
	if threadQuota != budget.ReviewThreadAdmission() || threadQuota.Admitted() != 2 || queue.requestCount() != 2 ||
		budget.RequestCount() != queue.requestCount() {
		t.Fatalf("restart reset quota or miscounted HTTP calls: admitted=%d transport=%d budget=%d",
			threadQuota.Admitted(), queue.requestCount(), budget.RequestCount())
	}
	second.Release()
	if used := budget.RetainedPayloads().Used(); used != 0 {
		t.Fatalf("failed/restarted collection cleanup left %d bytes", used)
	}
	budget.Release()
}

func TestIndependentInvocationGetsFreshConcreteThreadCapacity(t *testing.T) {
	threadBody := testOuterThreadPage([]string{testThreadNode("fresh-invocation",
		testCommentsConnection(nil, false, "null"))}, false, "null", "PR_node", testHeadSHA, "")
	firstSource, firstBudget := queuedThreadSource(t, &threadPageQueue{bodies: [][]byte{threadBody}})
	firstQuota := firstBudget.ReviewThreadAdmission()
	first, err := firstSource.CollectReviewThreadsWithAdmissions(context.Background(), testPublicPRIdentity(t),
		firstQuota, firstBudget.ReviewCommentAdmission())
	if first == nil || err != nil || firstQuota.Admitted() != 1 {
		t.Fatalf("first invocation did not consume one thread: view=%v quota=%d error=%v", first, firstQuota.Admitted(), err)
	}
	first.Release()

	secondSource, secondBudget := queuedThreadSource(t, &threadPageQueue{bodies: [][]byte{threadBody}})
	secondQuota := secondBudget.ReviewThreadAdmission()
	if secondQuota == firstQuota || secondQuota.Admitted() != 0 || secondQuota.Remaining() != ports.MaximumReviewThreadObservations {
		t.Fatalf("independent invocation inherited quota: first=%d second=%d remaining=%d",
			firstQuota.Admitted(), secondQuota.Admitted(), secondQuota.Remaining())
	}
	second, err := secondSource.CollectReviewThreadsWithAdmissions(context.Background(), testPublicPRIdentity(t),
		secondQuota, secondBudget.ReviewCommentAdmission())
	if second == nil || err != nil || secondQuota.Admitted() != 1 {
		t.Fatalf("fresh invocation did not admit its own thread: view=%v quota=%d error=%v", second, secondQuota.Admitted(), err)
	}
	second.Release()
	if firstBudget.RetainedPayloads().Used() != 0 || secondBudget.RetainedPayloads().Used() != 0 {
		t.Fatal("independent invocation cleanup left retained payload bytes")
	}
	firstBudget.Release()
	secondBudget.Release()
}
