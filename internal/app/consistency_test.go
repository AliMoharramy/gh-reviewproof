package app

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

type consistencyPRReply struct {
	observation ports.PRObservation
	err         error
}

type consistencyRepositoryReply struct {
	identity ports.PublicRepositoryIdentity
	err      error
}

type consistencyFinalSource struct {
	budget          *coordinatorBudget
	prReplies       []consistencyPRReply
	repoReply       []consistencyRepositoryReply
	prRequestDeltas []int
	prCalls         int
	repoCalls       int
	callOrder       []string
	prContexts      []context.Context
	repoContexts    []context.Context
}

type consistencyFinalSourceFuncs struct {
	pr   func(context.Context, domain.Target) (ports.PRObservation, error)
	repo func(context.Context, domain.Target) (ports.PublicRepositoryIdentity, error)
}

func (source consistencyFinalSourceFuncs) GetFinalPR(ctx context.Context, target domain.Target) (ports.PRObservation, error) {
	return source.pr(ctx, target)
}

func (source consistencyFinalSourceFuncs) GetFinalRepository(ctx context.Context, target domain.Target) (ports.PublicRepositoryIdentity, error) {
	return source.repo(ctx, target)
}

type consistencyGatedClock struct {
	entered chan struct{}
	proceed chan struct{}
	once    sync.Once
	now     time.Time
}

func (clock *consistencyGatedClock) Now() time.Time {
	clock.once.Do(func() { close(clock.entered) })
	<-clock.proceed
	return clock.now
}

func (source *consistencyFinalSource) GetFinalPR(ctx context.Context, _ domain.Target) (ports.PRObservation, error) {
	source.callOrder = append(source.callOrder, "head")
	source.prContexts = append(source.prContexts, ctx)
	source.prCalls++
	requestDelta := 1
	if source.prCalls <= len(source.prRequestDeltas) {
		requestDelta = source.prRequestDeltas[source.prCalls-1]
	}
	source.budget.addRequests(requestDelta)
	if source.prCalls > len(source.prReplies) {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureSource)
	}
	reply := source.prReplies[source.prCalls-1]
	return reply.observation, reply.err
}

func TestConsistencyCoordinatorChecksVisibilityAfterPreAdmissionFinalHeadFailure(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	budget := newCoordinatorBudget()
	final := &consistencyFinalSource{
		prReplies:       []consistencyPRReply{{err: ports.NewAcquisitionError(ports.FailureTransientTransport)}},
		repoReply:       []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}},
		prRequestDeltas: []int{0},
	}
	coordinator := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{identity}, final)
	result := coordinator.Inspect(context.Background(), target)
	defer result.Release()
	if !result.Reportable() || result.Outcome() != AttemptPartial || result.HeadConsistency() != ConsistencyUnverified ||
		result.Identity().HeadSHA() != identity.HeadSHA() || final.repoCalls != 1 {
		t.Fatalf("pre-admission recoverable head failure skipped safe unverified finalization: reportable=%t outcome=%v consistency=%q repoCalls=%d diagnostics=%v",
			result.Reportable(), result.Outcome(), result.HeadConsistency(), final.repoCalls, result.Diagnostics())
	}
	requests := result.InvocationRequests()
	if requests.Total != 5 || requests.Attempts[0].FinalHeadInvocations != 1 ||
		requests.Attempts[0].FinalHeadRequests != 0 || !requests.Attempts[0].FinalHeadRecoverableWithoutAdmission ||
		requests.Attempts[0].FinalVisibilityInvocations != 1 || requests.Attempts[0].FinalVisibilityRequests != 1 {
		t.Fatalf("logical final call and actual attempts were not separated truthfully: %+v", requests)
	}
}

func TestConsistencyCoordinatorRequiresAnAdmittedRequestForSuccessfulFinalHead(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	budget := newCoordinatorBudget()
	final := &consistencyFinalSource{
		prReplies:       []consistencyPRReply{{observation: consistencyObservation(t, target, identity.HeadSHA().String(), ports.PRStateOpen, "author")}},
		repoReply:       []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}},
		prRequestDeltas: []int{0},
	}
	coordinator := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{identity}, final)
	result := coordinator.Inspect(context.Background(), target)
	defer result.Release()
	if result.Reportable() || result.Outcome() != AttemptFatal || final.repoCalls != 0 {
		t.Fatalf("successful observation without an admitted request was accepted: reportable=%t outcome=%v visibilityCalls=%d",
			result.Reportable(), result.Outcome(), final.repoCalls)
	}
	if got := result.Diagnostics(); len(got) != 1 || got[0].Code != ConsistencyIssueFinalHeadObservationInvalid {
		t.Fatalf("diagnostic = %v, want invalid final-head accounting", got)
	}
}

func TestConsistencyCoordinatorRejectsRequestCounterRegressionsOverflowAndCeiling(t *testing.T) {
	targetIdentity := testIdentity(t, true)
	target := targetIdentity.Target()
	for _, test := range []struct {
		name       string
		initial    int
		headDelta  []int
		wantReason ConsistencyDiagnosticCode
		wantFinal  int
	}{
		{name: "head counter regression", headDelta: []int{-1}, wantReason: ConsistencyIssueFinalHeadObservationInvalid},
		{name: "counter overflow during identity", initial: int(^uint(0)>>1) - 1, wantReason: ConsistencyIssueInvalidAttempt},
		{name: "invocation request ceiling", initial: MaximumInvocationHTTPRequests - 1, wantReason: ConsistencyIssueInvalidAttempt, wantFinal: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			budget := newCoordinatorBudget()
			if test.initial != 0 {
				budget.addRequests(test.initial)
			}
			final := &consistencyFinalSource{
				prReplies:       []consistencyPRReply{{observation: consistencyObservation(t, target, targetIdentity.HeadSHA().String(), ports.PRStateOpen, "author")}},
				repoReply:       []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}},
				prRequestDeltas: test.headDelta,
			}
			coordinator := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{targetIdentity}, final)
			result := coordinator.Inspect(context.Background(), target)
			defer result.Release()
			if result.Reportable() || result.Outcome() != AttemptFatal || final.repoCalls != test.wantFinal {
				t.Fatalf("invalid accounting produced report: reportable=%t outcome=%v visibilityCalls=%d", result.Reportable(), result.Outcome(), final.repoCalls)
			}
			if got := result.Diagnostics(); len(got) != 1 || got[0].Code != test.wantReason {
				t.Fatalf("diagnostic = %v, want %q", got, test.wantReason)
			}
			if test.name == "invocation request ceiling" && result.InvocationRequests().Total <= MaximumInvocationHTTPRequests {
				t.Fatalf("ceiling case did not preserve actual over-budget count: %+v", result.InvocationRequests())
			}
		})
	}
}

func TestConsistencyCoordinatorKeepsComparisonPairAdmissionAcrossRestart(t *testing.T) {
	first := testIdentity(t, true)
	target := first.Target()
	second := consistencyIdentity(t, target, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", ports.PRStateOpen, "review-author")
	firstKeys := consistencyEvidenceKeys(t, 40, 0, true)
	secondKeys := consistencyEvidenceKeys(t, 20, 100, true)
	budget := newCoordinatorBudget()
	keysByHead := map[string][]consistencyEvidenceKey{
		first.HeadSHA().String():  firstKeys,
		second.HeadSHA().String(): secondKeys,
	}
	threadViewsByHead := make(map[string]*fakeThreadsView)
	comments := inspectAdmissionCommentsSourceFunc(func(_ context.Context, identity ports.PRIdentity,
		_ ports.ReviewCommentAdmission,
	) (ports.ReviewCommentsView, error) {
		budget.addRequests(1)
		rest, threads := consistencyReviewViews(t, identity, keysByHead[identity.HeadSHA().String()])
		threadViewsByHead[identity.HeadSHA().String()] = threads
		return rest, nil
	})
	threads := inspectThreadsSourceFunc(func(_ context.Context, identity ports.PRIdentity) (ports.ReviewThreadsView, error) {
		budget.addRequests(1)
		return threadViewsByHead[identity.HeadSHA().String()], nil
	})
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{
			{observation: consistencyObservation(t, target, second.HeadSHA().String(), ports.PRStateOpen, "review-author")},
			{observation: consistencyObservation(t, target, second.HeadSHA().String(), ports.PRStateOpen, "review-author")},
		},
		repoReply: []consistencyRepositoryReply{
			{identity: consistencyRepository(t, target)},
			{identity: consistencyRepository(t, target)},
		},
	}
	var firstComparisonCalls, secondComparisonCalls atomic.Int32
	comparisons := inspectComparisonSourceFunc(func(_ context.Context, _ ports.PublicRepositoryIdentity,
		_, head domain.SHA,
	) (ports.ComparisonView, error) {
		budget.addRequests(1)
		if head == first.HeadSHA() {
			firstComparisonCalls.Add(1)
		} else if head == second.HeadSHA() {
			secondComparisonCalls.Add(1)
		}
		return nil, ports.NewComparisonError(ports.ComparisonFailureTransientTransport)
	})
	blobs := inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
		t.Fatal("file source ran without a verified comparison")
		return nil, nil
	})
	coordinator := newConsistencyCoordinatorWithSources(t, budget, []ports.PRIdentity{first, second}, final,
		comments, threads, comparisons, blobs, nil)
	result := coordinator.Inspect(context.Background(), target)
	defer result.Release()
	if !result.Reportable() || result.AttemptCount() != 2 || result.HeadConsistency() != ConsistencyMatchedOnRecheck ||
		result.RecordCount() != len(secondKeys) {
		t.Fatalf("restart result was not retained: reportable=%t attempts=%d consistency=%q records=%d diagnostics=%v",
			result.Reportable(), result.AttemptCount(), result.HeadConsistency(), result.RecordCount(), result.Diagnostics())
	}
	if firstComparisonCalls.Load() != 40 || secondComparisonCalls.Load() != 10 {
		t.Fatalf("per-attempt comparison limits multiplied: first=%d second=%d, want 40 and 10", firstComparisonCalls.Load(), secondComparisonCalls.Load())
	}
	limited := 0
	for index := 0; index < result.RecordCount(); index++ {
		record, ok := result.RecordAt(index)
		if !ok {
			t.Fatalf("record %d is unavailable", index)
		}
		if record.ResourceLimited() {
			limited++
		}
	}
	if limited != 10 {
		t.Fatalf("resource-limited second-attempt records=%d, want 10 denied new pairs", limited)
	}
}

func TestConsistencyCoordinatorKeepsFileGroupAdmissionAcrossRestart(t *testing.T) {
	first := testIdentity(t, true)
	target := first.Target()
	second := consistencyIdentity(t, target, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", ports.PRStateOpen, "review-author")
	firstKeys := consistencyEvidenceKeys(t, 80, 0, false)
	secondKeys := consistencyEvidenceKeys(t, 30, 0, false)
	result, calls, budget, retainedAdmission, commentQuota := runConsistencyAdmissionScenario(t,
		[]ports.PRIdentity{first, second}, [][]consistencyEvidenceKey{firstKeys, secondKeys},
		[]domain.SHA{second.HeadSHA(), second.HeadSHA()}, ports.ComparisonFailureTransientTransport)
	if !result.Reportable() || result.AttemptCount() != 2 || result.HeadConsistency() != ConsistencyMatchedOnRecheck ||
		result.RecordCount() != len(secondKeys) {
		result.Release()
		t.Fatalf("restart result was not retained: reportable=%t attempts=%d consistency=%q records=%d",
			result.Reportable(), result.AttemptCount(), result.HeadConsistency(), result.RecordCount())
	}
	if calls[first.HeadSHA().String()] != 1 || calls[second.HeadSHA().String()] != 1 {
		result.Release()
		t.Fatalf("head SHA did not distinguish immutable comparison keys: calls=%v", calls)
	}
	limited := 0
	for index := 0; index < result.RecordCount(); index++ {
		record, ok := result.RecordAt(index)
		if !ok {
			t.Fatalf("record %d is unavailable", index)
		}
		if record.ResourceLimited() {
			limited++
		}
	}
	if limited != 10 {
		result.Release()
		t.Fatalf("resource-limited second-attempt records=%d, want 10 denied new groups", limited)
	}
	requests := result.InvocationRequests()
	if requests.Total > MaximumInvocationHTTPRequests || requests.Attempts[1].RequestCountAtStart <= requests.Attempts[0].RequestCountAtStart ||
		commentQuota.Admitted() != uint64(2*(len(firstKeys)+len(secondKeys))) {
		result.Release()
		t.Fatalf("shared request/comment accounting changed across restart: requests=%+v comments=%d",
			requests, commentQuota.Admitted())
	}
	result.Release()
	if retainedAdmission.Used() != 0 {
		t.Fatalf("retained payload admission leaked after release: %d bytes", retainedAdmission.Used())
	}
	if budget.inspectBudget.Deadline() != budget.deadline {
		t.Fatalf("invocation deadline changed: got=%v want=%v", budget.inspectBudget.Deadline(), budget.deadline)
	}
}

func TestConsistencyCoordinatorReusesExactPairKeysWithoutRefundingFailures(t *testing.T) {
	for _, failure := range []ports.ComparisonFailureKind{
		ports.ComparisonFailureTransientTransport,
		ports.ComparisonFailureCanceled,
	} {
		t.Run(string(failure), func(t *testing.T) {
			first := testIdentity(t, true)
			second := consistencyIdentity(t, first.Target(), first.HeadSHA().String(), ports.PRStateOpen, "review-author")
			newHead, _ := domain.ParseSHA("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
			firstKeys := consistencyEvidenceKeys(t, 50, 0, true)
			newPair := consistencyEvidenceKeys(t, 1, 100, true)[0]
			secondKeys := []consistencyEvidenceKey{firstKeys[0], newPair}
			result, calls, budget, retainedAdmission, commentQuota := runConsistencyAdmissionScenario(t,
				[]ports.PRIdentity{first, second}, [][]consistencyEvidenceKey{firstKeys, secondKeys},
				[]domain.SHA{newHead, second.HeadSHA()}, failure)
			if !result.Reportable() || result.AttemptCount() != 2 || result.HeadConsistency() != ConsistencyMatchedOnRecheck ||
				result.RecordCount() != 2 || calls[first.HeadSHA().String()] != 51 {
				result.Release()
				t.Fatalf("exact admission was not reused or failed keys were refunded: reportable=%t attempts=%d consistency=%q records=%d calls=%v",
					result.Reportable(), result.AttemptCount(), result.HeadConsistency(), result.RecordCount(), calls)
			}
			firstRecord, firstOK := result.RecordAt(0)
			secondRecord, secondOK := result.RecordAt(1)
			if !firstOK || !secondOK || firstRecord.ResourceLimited() || !secondRecord.ResourceLimited() {
				result.Release()
				t.Fatalf("exact admitted key and new key limitations = (%t,%t), want (false,true)",
					firstOK && firstRecord.ResourceLimited(), secondOK && secondRecord.ResourceLimited())
			}
			if commentQuota.Admitted() != uint64(2*(len(firstKeys)+len(secondKeys))) || budget.RequestCount() > MaximumInvocationHTTPRequests {
				result.Release()
				t.Fatalf("comment/request admission changed: comments=%d requests=%d", commentQuota.Admitted(), budget.RequestCount())
			}
			result.Release()
			if retainedAdmission.Used() != 0 {
				t.Fatalf("retained payload admission leaked after %s: %d bytes", failure, retainedAdmission.Used())
			}
		})
	}
}

func TestConsistencyCoordinatorDoesNotReuseComparisonPairAfterHeadChanges(t *testing.T) {
	first := testIdentity(t, true)
	newHead, _ := domain.ParseSHA("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	second := consistencyIdentity(t, first.Target(), newHead.String(), ports.PRStateOpen, "review-author")
	firstKeys := consistencyEvidenceKeys(t, 50, 0, true)
	secondKeys := []consistencyEvidenceKey{firstKeys[0]}
	result, calls, _, retainedAdmission, _ := runConsistencyAdmissionScenario(t,
		[]ports.PRIdentity{first, second}, [][]consistencyEvidenceKey{firstKeys, secondKeys},
		[]domain.SHA{newHead, newHead}, ports.ComparisonFailureTransientTransport)
	if !result.Reportable() || result.AttemptCount() != 2 || calls[first.HeadSHA().String()] != 50 ||
		calls[second.HeadSHA().String()] != 0 || result.RecordCount() != 1 {
		result.Release()
		t.Fatalf("new head did not create a separately limited key: reportable=%t attempts=%d calls=%v records=%d",
			result.Reportable(), result.AttemptCount(), calls, result.RecordCount())
	}
	record, ok := result.RecordAt(0)
	if !ok || !record.ResourceLimited() {
		result.Release()
		t.Fatalf("different head SHA reused the exhausted old key: record=%+v ok=%t", record, ok)
	}
	result.Release()
	if retainedAdmission.Used() != 0 {
		t.Fatalf("retained payload admission leaked after head change: %d bytes", retainedAdmission.Used())
	}
}

type consistencyEvidenceKey struct {
	original domain.SHA
	path     domain.RepoPath
}

func consistencyEvidenceKeys(t *testing.T, count, offset int, uniqueOriginals bool) []consistencyEvidenceKey {
	t.Helper()
	keys := make([]consistencyEvidenceKey, count)
	for index := range keys {
		originalIndex := offset + index + 1
		if !uniqueOriginals {
			originalIndex = offset + 1
		}
		original, err := domain.ParseSHA(fmt.Sprintf("%040x", originalIndex))
		if err != nil {
			t.Fatal(err)
		}
		path, err := domain.NewRepoPath(fmt.Sprintf("src/evidence-%04d.go", index+1))
		if err != nil {
			t.Fatal(err)
		}
		keys[index] = consistencyEvidenceKey{original: original, path: path}
	}
	return keys
}

func consistencyReviewViews(t *testing.T, identity ports.PRIdentity,
	keys []consistencyEvidenceKey,
) (*fakeCommentsView, *fakeThreadsView) {
	t.Helper()
	rest, threads := completeViews(identity)
	rest.items = make([]ports.ReviewCommentObservation, 0, len(keys))
	threads.threads = make([]ports.ReviewThreadObservation, 0, len(keys))
	threads.nested = make([]ports.EnumerationCoverage, 0, len(keys))
	threads.comments = make([]ports.ReviewThreadCommentObservation, 0, len(keys))
	for index, key := range keys {
		suffix := fmt.Sprintf("%04d", index+1)
		id := fmt.Sprintf("%d", index+10)
		nodeID := "opaque:root:" + suffix
		threadID := "opaque:thread:" + suffix
		comment := restRoot(id, nodeID, "root-author", index+1)
		comment.Anchor.Fields.OriginalCommit = domain.KnownObservation(key.original)
		comment.Anchor.Fields.Path = domain.KnownObservation(key.path)
		comment.Anchor.Fields.OriginalLine = domain.KnownObservation[int64](1)
		comment.Anchor.Fields.Range = domain.KnownObservation(domain.LineRange{Start: 1, End: 1})
		rest.items = append(rest.items, comment)

		threadObservation := thread(threadID, domain.KnownObservation(false), domain.KnownObservation(false))
		threadObservation.Path = domain.KnownObservation(key.path)
		threadObservation.OriginalLine = domain.KnownObservation[int64](1)
		threadObservation.OriginalStartLine = domain.NullObservation[int64]()
		threads.threads = append(threads.threads, threadObservation)
		threads.nested = append(threads.nested, ports.EnumerationCoverageComplete)
		graphqlComment := graphqlRoot(threadID, nodeID, "root-author", index+1)
		graphqlComment.DatabaseID = domain.KnownObservation(id)
		threads.comments = append(threads.comments, graphqlComment)
	}
	return rest, threads
}

func runConsistencyAdmissionScenario(t *testing.T, identities []ports.PRIdentity,
	keySets [][]consistencyEvidenceKey, recheckedHeads []domain.SHA, failure ports.ComparisonFailureKind,
) (*FinalizedResult, map[string]int, *coordinatorBudget, *inspectAdmission, ports.ReviewCommentAdmission) {
	t.Helper()
	if len(identities) != 2 || len(keySets) != 2 || len(recheckedHeads) != 2 {
		t.Fatal("admission scenario requires exactly two attempts")
	}
	budget := newCoordinatorBudget()
	initialDeadline := budget.Deadline()
	commentQuotas := make([]ports.ReviewCommentAdmission, 0, 4)
	var activeThreads *fakeThreadsView
	var activeCommentCount int
	commentSourceCalls := 0
	comments := inspectAdmissionCommentsSourceFunc(func(_ context.Context, identity ports.PRIdentity,
		admission ports.ReviewCommentAdmission,
	) (ports.ReviewCommentsView, error) {
		budget.addRequests(1)
		attemptIndex := commentSourceCalls
		commentSourceCalls++
		if attemptIndex < 0 || attemptIndex >= len(keySets) {
			t.Fatalf("no evidence keys for attempt %d", attemptIndex+1)
		}
		keys := keySets[attemptIndex]
		for range keys {
			if admission.Admit() != ports.ReviewCommentAdmissionAdmitted {
				t.Fatal("synthetic REST comment exceeded the shared comment quota")
			}
		}
		commentQuotas = append(commentQuotas, admission)
		var threads *fakeThreadsView
		var rest *fakeCommentsView
		rest, threads = consistencyReviewViews(t, identity, keys)
		activeThreads, activeCommentCount = threads, len(keys)
		return rest, nil
	})
	threads := inspectAdmissionThreadsSourceFunc(func(_ context.Context, _ ports.PRIdentity,
		admission ports.ReviewCommentAdmission,
	) (ports.ReviewThreadsView, error) {
		budget.addRequests(1)
		for range activeCommentCount {
			if admission.Admit() != ports.ReviewCommentAdmissionAdmitted {
				t.Fatal("synthetic GraphQL comment exceeded the shared comment quota")
			}
		}
		commentQuotas = append(commentQuotas, admission)
		return activeThreads, nil
	})
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{
			{observation: consistencyObservation(t, identities[0].Target(), recheckedHeads[0].String(), ports.PRStateOpen, "review-author")},
			{observation: consistencyObservation(t, identities[0].Target(), recheckedHeads[1].String(), ports.PRStateOpen, "review-author")},
		},
		repoReply: []consistencyRepositoryReply{
			{identity: consistencyRepository(t, identities[0].Target())},
			{identity: consistencyRepository(t, identities[0].Target())},
		},
	}
	var callsMu sync.Mutex
	comparisonCalls := make(map[string]int)
	comparisons := inspectComparisonSourceFunc(func(_ context.Context, _ ports.PublicRepositoryIdentity,
		_, head domain.SHA,
	) (ports.ComparisonView, error) {
		budget.addRequests(1)
		callsMu.Lock()
		comparisonCalls[head.String()]++
		callsMu.Unlock()
		return nil, ports.NewComparisonError(failure)
	})
	blobs := inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
		t.Fatal("file source ran without a verified comparison")
		return nil, nil
	})
	retainedAdmission := &inspectAdmission{limit: 32 << 20}
	coordinator := newConsistencyCoordinatorWithSources(t, budget, identities, final, comments, threads,
		comparisons, blobs, retainedAdmission)
	result := coordinator.Inspect(context.Background(), identities[0].Target())
	if len(commentQuotas) != 4 {
		result.Release()
		t.Fatalf("collected %d source quota references, want one shared instance per source per attempt", len(commentQuotas))
	}
	for index := 1; index < len(commentQuotas); index++ {
		if commentQuotas[index] != commentQuotas[0] {
			result.Release()
			t.Fatal("restart replaced the invocation-wide comment quota")
		}
	}
	if commentQuotas[0].Admitted() == 0 || budget.Deadline() != initialDeadline {
		result.Release()
		t.Fatalf("comment quota or original deadline changed: admitted=%d deadline=%v want=%v",
			commentQuotas[0].Admitted(), budget.Deadline(), initialDeadline)
	}
	callsMu.Lock()
	calls := make(map[string]int, len(comparisonCalls))
	for head, count := range comparisonCalls {
		calls[head] = count
	}
	callsMu.Unlock()
	return result, calls, budget, retainedAdmission, commentQuotas[0]
}

func (source *consistencyFinalSource) GetFinalRepository(ctx context.Context, _ domain.Target) (ports.PublicRepositoryIdentity, error) {
	source.callOrder = append(source.callOrder, "visibility")
	source.repoContexts = append(source.repoContexts, ctx)
	source.repoCalls++
	source.budget.addRequests(1)
	if source.repoCalls > len(source.repoReply) {
		return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailureSource)
	}
	reply := source.repoReply[source.repoCalls-1]
	return reply.identity, reply.err
}

type coordinatorBudget struct {
	*inspectBudget
	requestCountCalls atomic.Int64
	fits              bool
	cancelAfterFit    context.CancelFunc
	beginErr          error
	fitsCalls         int
	beginCalls        int
	fitRequests       []int
	fitDurations      []time.Duration
	beginRequests     []int
	beginDurations    []time.Duration
}

func (budget *coordinatorBudget) addRequests(count int) {
	budget.inspectBudget.mu.Lock()
	budget.inspectBudget.requests += count
	budget.inspectBudget.mu.Unlock()
}

func (budget *coordinatorBudget) RequestCount() int {
	budget.requestCountCalls.Add(1)
	return budget.inspectBudget.RequestCount()
}

func (budget *coordinatorBudget) RestartFits(_ context.Context, requests int, duration time.Duration) bool {
	budget.fitsCalls++
	budget.fitRequests = append(budget.fitRequests, requests)
	budget.fitDurations = append(budget.fitDurations, duration)
	if budget.cancelAfterFit != nil {
		budget.cancelAfterFit()
	}
	return budget.fits
}

func (budget *coordinatorBudget) BeginNextAttempt(ctx context.Context, requests int, duration time.Duration) error {
	budget.beginCalls++
	budget.beginRequests = append(budget.beginRequests, requests)
	budget.beginDurations = append(budget.beginDurations, duration)
	if err := ctx.Err(); err != nil {
		return ports.NewAcquisitionError(ports.FailureInvalidContext)
	}
	return budget.beginErr
}

func newCoordinatorBudget() *coordinatorBudget {
	return &coordinatorBudget{inspectBudget: &inspectBudget{deadline: time.Now().Add(2 * time.Minute)}, fits: true}
}

func consistencyIdentity(t *testing.T, target domain.Target, head string, state ports.PRState, author string) ports.PRIdentity {
	t.Helper()
	sha, err := domain.ParseSHA(head)
	if err != nil {
		t.Fatal(err)
	}
	login, err := ports.NewAuthorLogin(author)
	if err != nil {
		t.Fatal(err)
	}
	observation, err := ports.NewPRObservation(target, state, login, sha, time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	repository, err := ports.NewPublicRepositoryIdentity(target)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := ports.NewPRIdentity(repository, observation)
	if err != nil {
		t.Fatal(err)
	}
	return identity
}

func consistencyObservation(t *testing.T, target domain.Target, head string, state ports.PRState, author string) ports.PRObservation {
	t.Helper()
	sha, err := domain.ParseSHA(head)
	if err != nil {
		t.Fatal(err)
	}
	login, err := ports.NewAuthorLogin(author)
	if err != nil {
		t.Fatal(err)
	}
	observation, err := ports.NewPRObservation(target, state, login, sha, time.Date(2026, 12, 3, 10, 5, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return observation
}

func consistencyRepository(t *testing.T, target domain.Target) ports.PublicRepositoryIdentity {
	t.Helper()
	identity, err := ports.NewPublicRepositoryIdentity(target)
	if err != nil {
		t.Fatal(err)
	}
	return identity
}

func consistencyEvidence(t *testing.T, classification domain.EvidenceClassification) domain.Evidence {
	t.Helper()
	original, _ := domain.ParseSHA(strings.Repeat("a", 40))
	head, _ := domain.ParseSHA(strings.Repeat("b", 40))
	blob, _ := domain.ParseSHA(strings.Repeat("c", 40))
	newBlob, _ := domain.ParseSHA(strings.Repeat("d", 40))
	path, _ := domain.NewRepoPath("src/feature.go")
	input := domain.CorrelationInput{
		Anchor: domain.ReconciledAnchor{
			OriginalCommit: domain.KnownObservation(original), CommentCommit: domain.KnownObservation(original),
			Path: domain.KnownObservation(path), Side: domain.KnownObservation(domain.SideRight),
			StartSide: domain.KnownObservation(domain.SideRight), Subject: domain.KnownObservation(domain.SubjectLine),
			Range:              domain.KnownObservation(domain.LineRange{Start: 20, End: 25}),
			StructuralEligible: true, ProvenanceConsistent: true, IdentityTrusted: true,
		},
		Relationship: domain.CommitRelationship{Kind: domain.CommitRelationAncestor,
			OriginalCommit: domain.KnownObservation(original), HeadCommit: domain.KnownObservation(head)},
		OriginalFile: domain.ImmutableFileObservation{Commit: domain.KnownObservation(original), Path: domain.KnownObservation(path),
			Identity: domain.EndpointIdentityRegularFile, Text: domain.EndpointTextSupported,
			Blob: domain.KnownObservation(blob), LineCount: domain.KnownObservation[int64](40)},
		HeadFile: domain.ImmutableFileObservation{Commit: domain.KnownObservation(head), Path: domain.KnownObservation(path),
			Identity: domain.EndpointIdentityRegularFile, Text: domain.EndpointTextSupported,
			Blob: domain.KnownObservation(newBlob), LineCount: domain.KnownObservation[int64](40)},
		ComparisonFiles: domain.ComparisonFileListNotTruncated,
	}
	verification := domain.PatchLineReconstructionVerified
	var removed []domain.LineRange
	var insertions []int
	switch classification {
	case domain.EvidenceRangeOverlap:
		removed = []domain.LineRange{{Start: 23, End: 27}}
	case domain.EvidenceAdjacentInsertion:
		input.HeadFile.LineCount = domain.KnownObservation[int64](41)
		insertions = []int{25}
	case domain.EvidenceChangeElsewhere:
		removed = []domain.LineRange{{Start: 1, End: 3}}
	case domain.EvidenceFileUnchanged:
		input.Relationship = domain.CommitRelationship{Kind: domain.CommitRelationIdentical,
			OriginalCommit: domain.KnownObservation(original), HeadCommit: domain.KnownObservation(original)}
		input.HeadFile.Commit = domain.KnownObservation(original)
		input.HeadFile.Blob = input.OriginalFile.Blob
		input.FileContentEqual = domain.KnownObservation(true)
		verification = domain.PatchIdenticalBytesVerified
	case domain.EvidenceFileRenamed, domain.EvidenceFileRemoved:
		input.HeadFile = domain.ImmutableFileObservation{Commit: domain.KnownObservation(head), Path: domain.KnownObservation(path),
			Identity: domain.EndpointIdentityPathAbsent, Text: domain.EndpointTextUnknown}
		status, reason := domain.ComparisonFileChangeRenamed, domain.ReasonUnsupportedRename
		destinationPath, _ := domain.NewRepoPath("src/renamed.go")
		destination := domain.KnownObservation(destinationPath)
		if classification == domain.EvidenceFileRemoved {
			status, reason = domain.ComparisonFileChangeRemoved, domain.ReasonFileRemoved
			destination = domain.MissingObservation[domain.RepoPath]()
		}
		input.ComparisonFile = domain.FileComparisonObservation{Status: domain.KnownObservation(status),
			OriginalPath: domain.KnownObservation(path), DestinationPath: destination}
		if classification == domain.EvidenceFileRenamed {
			input.DestinationFile = domain.ImmutableFileObservation{Commit: domain.KnownObservation(head),
				Path: destination, Identity: domain.EndpointIdentityRegularFile, Text: domain.EndpointTextUnsupported,
				Blob: domain.KnownObservation(newBlob)}
		}
		patchResult, err := domain.NewPatchResult(domain.PatchNotApplicable, nil, reason)
		if err != nil {
			t.Fatal(err)
		}
		input.Patch = patchResult
	default:
		t.Fatalf("unsupported test classification %v", classification)
	}
	if input.Patch.Verification() == domain.PatchUnknown {
		facts, err := domain.NewVerifiedPatch(verification, removed, insertions)
		if err != nil {
			t.Fatal(err)
		}
		patchResult, err := domain.NewPatchResult(verification, &facts, domain.ReasonNone)
		if err != nil {
			t.Fatal(err)
		}
		input.Patch = patchResult
	}
	evidence := domain.Correlate(input)
	if evidence.Classification() != classification {
		t.Fatalf("fixture classification=%v, want %v", evidence.Classification(), classification)
	}
	return evidence
}

func newConsistencyCoordinatorForTest(t *testing.T, budget *coordinatorBudget, identities []ports.PRIdentity,
	finalSource *consistencyFinalSource,
) *ConsistencyCoordinator {
	return newConsistencyCoordinatorWithSources(t, budget, identities, finalSource, nil, nil, nil, nil, nil)
}

func newConsistencyCoordinatorWithSources(t *testing.T, budget *coordinatorBudget, identities []ports.PRIdentity,
	finalSource *consistencyFinalSource, comments ports.ReviewCommentsSource, threads ports.ReviewThreadsSource,
	comparisons ports.ComparisonSource, blobs ports.BlobSource, admission ports.ReconciliationAdmission,
) *ConsistencyCoordinator {
	t.Helper()
	if len(identities) == 0 {
		t.Fatal("test must supply at least one initial identity")
	}
	target := identities[0].Target()
	baseBudget := budget.inspectBudget
	initialCalls := 0
	if comments == nil {
		comments = inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) {
			budget.addRequests(1)
			return nil, nil
		})
	}
	if threads == nil {
		threads = inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) {
			budget.addRequests(1)
			return nil, nil
		})
	}
	if comparisons == nil {
		comparisons = inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			budget.addRequests(1)
			return nil, nil
		})
	}
	if blobs == nil {
		blobs = inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			budget.addRequests(1)
			return nil, nil
		})
	}
	if admission == nil {
		admission = &inspectAdmission{limit: 32 << 20}
	}
	dependencies := inspectTestDependencies(identities[0], comments, threads, comparisons, blobs, admission, baseBudget)
	dependencies.Clock = inspectClock{now: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
	dependencies.Invocation = budget
	dependencies.PRSource = inspectPRSourceFunc(func(_ context.Context, got domain.Target) (ports.PRIdentity, error) {
		budget.addRequests(2)
		if !got.SameRepository(target) || got.PRNumber() != target.PRNumber() {
			return ports.PRIdentity{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
		}
		if initialCalls >= len(identities) {
			return ports.PRIdentity{}, ports.NewAcquisitionError(ports.FailureSource)
		}
		identity := identities[initialCalls]
		initialCalls++
		return identity, nil
	})
	finalSource.budget = budget
	coordinator, err := NewConsistencyCoordinator(ConsistencyDependencies{Inspect: dependencies, FinalSource: finalSource})
	if err != nil {
		t.Fatal(err)
	}
	return coordinator
}

func TestNewConsistencyCoordinatorRequiresFinalReadCapability(t *testing.T) {
	identity := testIdentity(t, true)
	budget := newCoordinatorBudget()
	dependencies := inspectTestDependencies(identity, inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) { return nil, nil }),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) { return nil, nil }),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			return nil, nil
		}),
		inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			return nil, nil
		}),
		&inspectAdmission{limit: 1 << 20}, budget.inspectBudget)
	dependencies.Invocation = budget
	if _, err := NewConsistencyCoordinator(ConsistencyDependencies{Inspect: dependencies}); !errors.Is(err, ErrConsistencyDependencies) {
		t.Fatalf("NewConsistencyCoordinator() error = %v, want missing final-read capability", err)
	}
}

func TestConsistencyCoordinatorStableHeadFinalizesAfterPublicVisibility(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	budget := newCoordinatorBudget()
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{{observation: consistencyObservation(t, target, identity.HeadSHA().String(), ports.PRStateClosed, "different-author")}},
		repoReply: []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}},
	}
	coordinator := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{identity}, final)
	result := coordinator.Inspect(context.Background(), target)
	defer result.Release()
	if !result.Reportable() || result.Outcome() != AttemptComplete || result.HeadConsistency() != ConsistencyMatchedOnRecheck ||
		result.Finalization() != FinalizationMatchedOnRecheck || result.AttemptCount() != 1 || result.RestartPerformed() ||
		!result.FinalPublicVisibilityConfirmed() {
		t.Fatalf("unexpected finalized stable result: reportable=%v outcome=%v consistency=%q finalization=%v attempts=%d restarted=%v public=%v",
			result.Reportable(), result.Outcome(), result.HeadConsistency(), result.Finalization(), result.AttemptCount(), result.RestartPerformed(), result.FinalPublicVisibilityConfirmed())
	}
	if got, want := final.callOrder, []string{"head", "visibility"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("final read order=%v, want %v", got, want)
	}
	if result.RecheckedHead().Value != identity.HeadSHA() || !result.RecheckedHead().Known() ||
		result.FinalHeadObservedAt().IsZero() || len(result.GlobalConsistencyReasons()) != 0 {
		t.Fatalf("invalid final head contract: rechecked=%#v observed=%v reasons=%v", result.RecheckedHead(), result.FinalHeadObservedAt(), result.GlobalConsistencyReasons())
	}
	initialAuthor, initialAuthorKnown := identity.Author().Value()
	retainedAuthor, retainedAuthorKnown := result.Identity().Author().Value()
	if result.Identity().State() != ports.PRStateOpen || !initialAuthorKnown || !retainedAuthorKnown || retainedAuthor != initialAuthor {
		t.Fatal("mutable final PR metadata replaced the initial pinned identity")
	}
	if requests := result.InvocationRequests(); requests.Total != 6 || requests.Attempts[0].FinalHeadRequests != 1 ||
		requests.Attempts[0].FinalVisibilityRequests != 1 {
		t.Fatalf("request accounting=%+v, want four ordinary requests and two final reads", requests)
	}
}

func TestConsistencyCoordinatorAcceptsPartialAttemptBelowRestartEstimateFloor(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	budget := newCoordinatorBudget()
	budget.inspectBudget.deadline = time.Now().Add(inspectFinalizationReserve + 200*time.Millisecond)
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{{observation: consistencyObservation(t, target, identity.HeadSHA().String(), ports.PRStateOpen, "author")}},
		repoReply: []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}},
	}
	dependencies := inspectTestDependencies(identity,
		inspectAdmissionCommentsSourceFunc(func(context.Context, ports.PRIdentity, ports.ReviewCommentAdmission) (ports.ReviewCommentsView, error) {
			t.Fatal("ordinary collection started after its deadline")
			return nil, nil
		}),
		inspectAdmissionThreadsSourceFunc(func(context.Context, ports.PRIdentity, ports.ReviewCommentAdmission) (ports.ReviewThreadsView, error) {
			t.Fatal("ordinary thread collection started after its deadline")
			return nil, nil
		}),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			t.Fatal("comparison started without collection")
			return nil, nil
		}),
		inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			t.Fatal("file acquisition started without collection")
			return nil, nil
		}),
		&inspectAdmission{limit: 32 << 20}, budget.inspectBudget)
	dependencies.Invocation = budget
	dependencies.Clock = inspectClock{now: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
	dependencies.PRSource = inspectPRSourceFunc(func(_ context.Context, got domain.Target) (ports.PRIdentity, error) {
		budget.addRequests(2)
		if !got.SameRepository(target) || got.PRNumber() != target.PRNumber() {
			return ports.PRIdentity{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
		}
		time.Sleep(250 * time.Millisecond)
		return identity, nil
	})
	final.budget = budget
	coordinator, err := NewConsistencyCoordinator(ConsistencyDependencies{Inspect: dependencies, FinalSource: final})
	if err != nil {
		t.Fatal(err)
	}
	result := coordinator.Inspect(context.Background(), target)
	defer result.Release()
	if !result.Reportable() || result.Outcome() != AttemptPartial || result.HeadConsistency() != ConsistencyMatchedOnRecheck ||
		result.Identity().HeadSHA() != identity.HeadSHA() || result.RecordCount() != 0 {
		t.Fatalf("two-request partial attempt was not retained: reportable=%t outcome=%v consistency=%q identity=%v records=%d diagnostics=%v",
			result.Reportable(), result.Outcome(), result.HeadConsistency(), result.Identity(), result.RecordCount(), result.InspectionDiagnostics())
	}
	requests := result.InvocationRequests()
	if requests.Count != 1 || requests.Total != 4 || requests.Attempts[0].OrdinaryRequests != 2 ||
		requests.Attempts[0].FinalHeadRequests != 1 || requests.Attempts[0].FinalVisibilityRequests != 1 {
		t.Fatalf("actual request accounting = %+v, want 2 ordinary and both reserved final reads", requests)
	}
	if result.CollectionSummary().RESTCoverage != ports.CollectionCoverageUnknown ||
		result.CollectionSummary().GraphQLCoverage != ports.CollectionCoverageUnknown {
		t.Fatalf("unstarted collections have fabricated coverage: %+v", result.CollectionSummary())
	}
	if !hasInspectDiagnostic(result.InspectionDiagnostics(), InspectIssueDeadline) {
		t.Fatalf("ordinary deadline limitation was lost: %v", result.InspectionDiagnostics())
	}
}

func TestConsistencyCoordinatorAcceptsThreeRequestPartialWithUnstartedSecondCollection(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	budget := newCoordinatorBudget()
	budget.inspectBudget.deadline = time.Now().Add(inspectFinalizationReserve + 200*time.Millisecond)
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{{observation: consistencyObservation(t, target, identity.HeadSHA().String(), ports.PRStateOpen, "author")}},
		repoReply: []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}},
	}
	dependencies := inspectTestDependencies(identity,
		inspectAdmissionCommentsSourceFunc(func(context.Context, ports.PRIdentity, ports.ReviewCommentAdmission) (ports.ReviewCommentsView, error) {
			budget.addRequests(1)
			time.Sleep(250 * time.Millisecond)
			return nil, nil
		}),
		inspectAdmissionThreadsSourceFunc(func(context.Context, ports.PRIdentity, ports.ReviewCommentAdmission) (ports.ReviewThreadsView, error) {
			t.Fatal("second collection source started after the first exhausted ordinary time")
			return nil, nil
		}),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			t.Fatal("comparison started without collected records")
			return nil, nil
		}),
		inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			t.Fatal("file acquisition started without collected records")
			return nil, nil
		}),
		&inspectAdmission{limit: 32 << 20}, budget.inspectBudget)
	dependencies.Invocation = budget
	dependencies.PRSource = inspectPRSourceFunc(func(_ context.Context, got domain.Target) (ports.PRIdentity, error) {
		budget.addRequests(2)
		if !got.SameRepository(target) || got.PRNumber() != target.PRNumber() {
			return ports.PRIdentity{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
		}
		return identity, nil
	})
	dependencies.Clock = inspectClock{now: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
	final.budget = budget
	coordinator, err := NewConsistencyCoordinator(ConsistencyDependencies{Inspect: dependencies, FinalSource: final})
	if err != nil {
		t.Fatal(err)
	}
	result := coordinator.Inspect(context.Background(), target)
	defer result.Release()
	if !result.Reportable() || result.Outcome() != AttemptPartial || result.HeadConsistency() != ConsistencyMatchedOnRecheck ||
		result.Identity().HeadSHA() != identity.HeadSHA() || final.repoCalls != 1 || !hasInspectDiagnostic(result.InspectionDiagnostics(), InspectIssueDeadline) {
		t.Fatalf("three-request partial attempt lost identity or finalization: reportable=%t outcome=%v consistency=%q diagnostics=%v",
			result.Reportable(), result.Outcome(), result.HeadConsistency(), result.InspectionDiagnostics())
	}
	requests := result.InvocationRequests()
	if requests.Total != 5 || requests.Attempts[0].OrdinaryRequests != 3 || requests.Attempts[0].FinalHeadRequests != 1 ||
		requests.Attempts[0].FinalVisibilityRequests != 1 {
		t.Fatalf("actual three-request accounting = %+v", requests)
	}
}

func TestConsistencyCoordinatorRetainsPartialSecondAttemptAfterRestart(t *testing.T) {
	first := testIdentity(t, true)
	target := first.Target()
	second := consistencyIdentity(t, target, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", ports.PRStateOpen, "author")
	budget := newCoordinatorBudget()
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{
			{observation: consistencyObservation(t, target, second.HeadSHA().String(), ports.PRStateOpen, "author")},
			{observation: consistencyObservation(t, target, second.HeadSHA().String(), ports.PRStateOpen, "author")},
		},
		repoReply: []consistencyRepositoryReply{
			{identity: consistencyRepository(t, target)},
			{identity: consistencyRepository(t, target)},
		},
	}
	comments := inspectAdmissionCommentsSourceFunc(func(context.Context, ports.PRIdentity, ports.ReviewCommentAdmission) (ports.ReviewCommentsView, error) {
		budget.addRequests(1)
		return nil, ports.NewReviewCollectionError(ports.CollectionFailureRateLimited, "rate_limited", false)
	})
	coordinator := newConsistencyCoordinatorWithSources(t, budget, []ports.PRIdentity{first, second}, final,
		comments, nil, nil, nil, nil)
	result := coordinator.Inspect(context.Background(), target)
	defer result.Release()
	if !result.Reportable() || result.Outcome() != AttemptPartial || result.HeadConsistency() != ConsistencyMatchedOnRecheck ||
		result.AttemptCount() != 2 || !result.RestartPerformed() || result.Identity().HeadSHA() != second.HeadSHA() {
		t.Fatalf("valid partial second attempt was not retained: reportable=%t outcome=%v consistency=%q attempts=%d restarted=%t identity=%v diagnostics=%v",
			result.Reportable(), result.Outcome(), result.HeadConsistency(), result.AttemptCount(), result.RestartPerformed(), result.Identity(), result.Diagnostics())
	}
	requests := result.InvocationRequests()
	if requests.Count != 2 || requests.Total != 12 || requests.Attempts[0].OrdinaryRequests != 4 ||
		requests.Attempts[1].OrdinaryRequests != 4 || requests.Attempts[1].RequestCountAtStart != 6 {
		t.Fatalf("restart accounting reset or invented request counts: %+v", requests)
	}
	if result.CollectionSummary().RESTCoverage != ports.CollectionCoverageUnknown ||
		result.CollectionSummary().GraphQLCoverage != ports.CollectionCoverageUnknown {
		t.Fatalf("incomplete collection became complete after restart: %+v", result.CollectionSummary())
	}
}

func TestConsistencyCoordinatorPassesOriginalContextToReservedReads(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	budget := newCoordinatorBudget()
	deadline := time.Now().Add(45 * time.Second)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{{observation: consistencyObservation(t, target,
			identity.HeadSHA().String(), ports.PRStateOpen, "reviewproof-test")}},
		repoReply: []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}},
	}
	result := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{identity}, final).Inspect(ctx, target)
	defer result.Release()
	if !result.Reportable() || len(final.prContexts) != 1 || len(final.repoContexts) != 1 ||
		final.prContexts[0] != ctx || final.repoContexts[0] != ctx {
		t.Fatal("final reads did not receive the original caller context")
	}
	for _, finalContext := range []context.Context{final.prContexts[0], final.repoContexts[0]} {
		got, ok := finalContext.Deadline()
		if !ok || !got.Equal(deadline) {
			t.Fatalf("final read deadline=%v present=%v, want caller deadline=%v", got, ok, deadline)
		}
	}
}

func TestConsistencyCoordinatorStableHeadPreservesPartialAcquisition(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	budget := newCoordinatorBudget()
	comments := inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) {
		budget.addRequests(1)
		return nil, ports.NewReviewCollectionError(ports.CollectionFailureRateLimited, "", false)
	})
	threads := inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) {
		budget.addRequests(1)
		return nil, nil
	})
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{{observation: consistencyObservation(t, target,
			identity.HeadSHA().String(), ports.PRStateClosed, "mutable-final-author")}},
		repoReply: []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}},
	}
	result := newConsistencyCoordinatorWithSources(t, budget, []ports.PRIdentity{identity}, final,
		comments, threads, nil, nil, nil).Inspect(context.Background(), target)
	defer result.Release()
	if !result.Reportable() || result.Outcome() != AttemptPartial || result.HeadConsistency() != ConsistencyMatchedOnRecheck ||
		result.Identity().State() != ports.PRStateOpen || result.Finalization() != FinalizationMatchedOnRecheck {
		t.Fatalf("stable head upgraded partial collection or replaced initial metadata: reportable=%v outcome=%v state=%q identity=%v finalization=%v",
			result.Reportable(), result.Outcome(), result.HeadConsistency(), result.Identity(), result.Finalization())
	}
}

func TestConsistencyCoordinatorRestartsOnceAndDropsObsoleteMismatchReason(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	firstHead := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	secondHead := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	first := identity
	second := consistencyIdentity(t, target, secondHead, ports.PRStateOpen, "reviewproof-test")
	budget := newCoordinatorBudget()
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{
			{observation: consistencyObservation(t, target, firstHead, ports.PRStateOpen, "reviewproof-test")},
			{observation: consistencyObservation(t, target, secondHead, ports.PRStateOpen, "reviewproof-test")},
		},
		repoReply: []consistencyRepositoryReply{
			{identity: consistencyRepository(t, target)},
			{identity: consistencyRepository(t, target)},
		},
	}
	coordinator := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{first, second}, final)
	result := coordinator.Inspect(context.Background(), target)
	defer result.Release()
	if !result.Reportable() || result.Outcome() != AttemptComplete || result.HeadConsistency() != ConsistencyMatchedOnRecheck ||
		result.AttemptCount() != 2 || !result.RestartPerformed() || result.RestartAdmission().State != RestartPerformed ||
		result.RecheckedHead().Value.String() != secondHead {
		t.Fatalf("unexpected restarted result: reportable=%v outcome=%v consistency=%q attempts=%d restart=%+v rechecked=%v",
			result.Reportable(), result.Outcome(), result.HeadConsistency(), result.AttemptCount(), result.RestartAdmission(), result.RecheckedHead())
	}
	if len(result.GlobalConsistencyReasons()) != 0 || result.RecordCount() != 0 || final.prCalls != 2 || final.repoCalls != 2 {
		t.Fatalf("obsolete mismatch or extra checks survived: reasons=%v records=%d final reads=%d/%d",
			result.GlobalConsistencyReasons(), result.RecordCount(), final.prCalls, final.repoCalls)
	}
	if budget.fitsCalls != 1 || budget.beginCalls != 1 || budget.fitRequests[0] < minimumRestartOrdinaryRequests ||
		budget.fitDurations[0] <= 0 || budget.beginRequests[0] != budget.fitRequests[0] || budget.beginDurations[0] != budget.fitDurations[0] {
		t.Fatalf("restart admission estimate not reused: fits=%v/%v begin=%v/%v",
			budget.fitRequests, budget.fitDurations, budget.beginRequests, budget.beginDurations)
	}
	if got, want := budget.ReviewCommentAdmission().Admitted(), uint64(0); got != want {
		t.Fatalf("empty collection consumed comment quota=%d, want %d", got, want)
	}
}

func TestConsistencyCoordinatorBudgetDenialRetainsChangedHeadAndInvalidatesEvidence(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	changedHead := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	budget := newCoordinatorBudget()
	budget.fits = false
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{{observation: consistencyObservation(t, target, changedHead, ports.PRStateOpen, "reviewproof-test")}},
		repoReply: []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}},
	}
	coordinator := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{identity}, final)
	result := coordinator.Inspect(context.Background(), target)
	defer result.Release()
	if !result.Reportable() || result.Outcome() != AttemptPartial || result.HeadConsistency() != ConsistencyChanged ||
		result.Finalization() != FinalizationChanged || result.RecheckedHead().Value.String() != changedHead ||
		result.RestartPerformed() || result.RestartAdmission().State != RestartNotAdmitted {
		t.Fatalf("changed head was not retained safely: reportable=%v outcome=%v consistency=%q rechecked=%v restart=%+v",
			result.Reportable(), result.Outcome(), result.HeadConsistency(), result.RecheckedHead(), result.RestartAdmission())
	}
	if !reflect.DeepEqual(result.GlobalConsistencyReasons(), []ConsistencyReason{ConsistencyReasonHeadChanged}) || budget.beginCalls != 0 {
		t.Fatalf("head-change reason or admission calls wrong: reasons=%v begin=%d", result.GlobalConsistencyReasons(), budget.beginCalls)
	}
}

func TestConsistencyCoordinatorFailedHeadReadStillChecksVisibilityAndReturnsUnverified(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	budget := newCoordinatorBudget()
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{{err: ports.NewAcquisitionError(ports.FailureTransientTransport)}},
		repoReply: []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}},
	}
	coordinator := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{identity}, final)
	result := coordinator.Inspect(context.Background(), target)
	defer result.Release()
	if !result.Reportable() || result.Outcome() != AttemptPartial || result.HeadConsistency() != ConsistencyUnverified ||
		result.RecheckedHead().Known() || !result.FinalHeadObservedAt().IsZero() ||
		!reflect.DeepEqual(result.GlobalConsistencyReasons(), []ConsistencyReason{ConsistencyReasonHeadRecheckFailed}) {
		t.Fatalf("head failure did not produce safe unverified result: reportable=%v outcome=%v consistency=%q head=%#v reasons=%v",
			result.Reportable(), result.Outcome(), result.HeadConsistency(), result.RecheckedHead(), result.GlobalConsistencyReasons())
	}
	if !reflect.DeepEqual(final.callOrder, []string{"head", "visibility"}) || budget.fitsCalls != 0 {
		t.Fatalf("failed head read skipped visibility or requested restart: order=%v fits=%d", final.callOrder, budget.fitsCalls)
	}
}

func TestConsistencyCoordinatorFatalVisibilityDoesNotExposeAttemptOrHead(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	budget := newCoordinatorBudget()
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{{observation: consistencyObservation(t, target, identity.HeadSHA().String(), ports.PRStateOpen, "reviewproof-test")}},
		repoReply: []consistencyRepositoryReply{{err: ports.NewAcquisitionError(ports.FailurePrivateRepository)}},
	}
	coordinator := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{identity}, final)
	result := coordinator.Inspect(context.Background(), target)
	defer result.Release()
	if result.Reportable() || result.Outcome() != AttemptFatal || result.Finalization() != FinalizationFatal ||
		result.Identity().Valid() || result.PinnedHead().Valid() || result.RecordCount() != 0 || result.RecheckedHead().Known() ||
		result.FinalPublicVisibilityConfirmed() || budget.fitsCalls != 0 {
		t.Fatalf("fatal visibility leaked reportable state: reportable=%v outcome=%v finalization=%v attempt=%v head=%#v public=%v fits=%d",
			result.Reportable(), result.Outcome(), result.Finalization(), result.Identity(), result.RecheckedHead(), result.FinalPublicVisibilityConfirmed(), budget.fitsCalls)
	}
	if strings.Contains(fmt.Sprintf("%v %+v %#v", result, result.Diagnostics(), result.InvocationRequests()), "PRIVATE") {
		t.Fatal("fatal result formatting exposed private data")
	}
}

func TestConsistencyCoordinatorSuccessfulResponseWithWrongTargetIsFatal(t *testing.T) {
	for _, mismatch := range []string{"repository", "pull_request"} {
		t.Run(mismatch, func(t *testing.T) {
			identity := testIdentity(t, true)
			target := identity.Target()
			otherTarget := target
			var err error
			if mismatch == "repository" {
				otherTarget, err = domain.NewTarget("different", "repository", int64(target.PRNumber()))
			} else {
				otherTarget, err = domain.NewTarget(target.Owner(), target.Repository(), int64(target.PRNumber()+1))
			}
			if err != nil {
				t.Fatal(err)
			}
			budget := newCoordinatorBudget()
			final := &consistencyFinalSource{
				prReplies: []consistencyPRReply{{observation: consistencyObservation(t, otherTarget,
					identity.HeadSHA().String(), ports.PRStateOpen, "reviewproof-test")}},
				repoReply: []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}},
			}
			coordinator := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{identity}, final)
			result := coordinator.Inspect(context.Background(), target)
			defer result.Release()
			if result.Reportable() || result.Outcome() != AttemptFatal || final.repoCalls != 0 || budget.fitsCalls != 0 {
				t.Fatalf("mismatched successful PR response was not fatal: reportable=%v outcome=%v visibility=%d fits=%d",
					result.Reportable(), result.Outcome(), final.repoCalls, budget.fitsCalls)
			}
		})
	}
}

func TestConsistencyCoordinatorAllowsCaseInsensitiveCanonicalIdentity(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	caseVariant, err := domain.NewTarget("OWNER", "REPO", int64(target.PRNumber()))
	if err != nil {
		t.Fatal(err)
	}
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{{observation: consistencyObservation(t, caseVariant,
			identity.HeadSHA().String(), ports.PRStateClosed, "mutable-final-author")}},
		repoReply: []consistencyRepositoryReply{{identity: consistencyRepository(t, caseVariant)}},
	}
	result := newConsistencyCoordinatorForTest(t, newCoordinatorBudget(), []ports.PRIdentity{identity}, final).Inspect(context.Background(), target)
	defer result.Release()
	if !result.Reportable() || result.HeadConsistency() != ConsistencyMatchedOnRecheck ||
		result.Identity().Target().Owner() != target.Owner() || result.Identity().Target().Repository() != target.Repository() {
		t.Fatal("case-insensitive final identity matching replaced the original canonical output identity")
	}
}

func TestConsistencyCoordinatorRejectsFinalVisibilityForDifferentRepository(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	other, err := domain.NewTarget("different", "repository", int64(target.PRNumber()))
	if err != nil {
		t.Fatal(err)
	}
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{{observation: consistencyObservation(t, target,
			identity.HeadSHA().String(), ports.PRStateOpen, "reviewproof-test")}},
		repoReply: []consistencyRepositoryReply{{identity: consistencyRepository(t, other)}},
	}
	result := newConsistencyCoordinatorForTest(t, newCoordinatorBudget(), []ports.PRIdentity{identity}, final).Inspect(context.Background(), target)
	defer result.Release()
	if result.Reportable() || result.Identity().Valid() || result.PinnedHead().Valid() || result.Finalization() != FinalizationFatal ||
		result.RecheckedHead().Known() || final.repoCalls != 1 {
		t.Fatal("contradictory final repository visibility did not fail closed")
	}
}

func TestNewConsistencyCoordinatorRejectsTypedNilFinalSource(t *testing.T) {
	identity := testIdentity(t, true)
	budget := newCoordinatorBudget()
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) { return nil, nil }),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) { return nil, nil }),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			return nil, nil
		}),
		inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			return nil, nil
		}),
		&inspectAdmission{limit: 1 << 20}, budget.inspectBudget)
	dependencies.Invocation = budget
	var final *consistencyFinalSource
	if _, err := NewConsistencyCoordinator(ConsistencyDependencies{Inspect: dependencies, FinalSource: final}); !errors.Is(err, ErrConsistencyDependencies) {
		t.Fatalf("typed nil final source error=%v, want ErrConsistencyDependencies", err)
	}
}

func TestConsistencyCoordinatorTransitionRefusalRetainsLastPinnedAttempt(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	changedHead := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	budget := newCoordinatorBudget()
	budget.beginErr = ports.NewAcquisitionError(ports.FailureResourceLimit)
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{{observation: consistencyObservation(t, target, changedHead, ports.PRStateOpen, "reviewproof-test")}},
		repoReply: []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}},
	}
	coordinator := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{identity}, final)
	result := coordinator.Inspect(context.Background(), target)
	defer result.Release()
	if result.Outcome() != AttemptPartial || result.HeadConsistency() != ConsistencyChanged ||
		result.RestartAdmission().State != RestartTransitionRefused || result.AttemptCount() != 1 || final.prCalls != 1 {
		t.Fatalf("transition refusal did not retain first attempt: outcome=%v consistency=%q restart=%+v attempts=%d final=%d",
			result.Outcome(), result.HeadConsistency(), result.RestartAdmission(), result.AttemptCount(), final.prCalls)
	}
}

func TestConsistencyCoordinatorPersistentMismatchUsesOnlySecondAttempt(t *testing.T) {
	base := testIdentity(t, true)
	target := base.Target()
	firstPinned := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	secondPinned := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	finalHead := "cccccccccccccccccccccccccccccccccccccccc"
	second := consistencyIdentity(t, target, secondPinned, ports.PRStateOpen, "reviewproof-test")
	budget := newCoordinatorBudget()
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{
			{observation: consistencyObservation(t, target, firstPinned, ports.PRStateOpen, "reviewproof-test")},
			{observation: consistencyObservation(t, target, finalHead, ports.PRStateOpen, "reviewproof-test")},
		},
		repoReply: []consistencyRepositoryReply{
			{identity: consistencyRepository(t, target)},
			{identity: consistencyRepository(t, target)},
		},
	}
	coordinator := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{base, second}, final)
	result := coordinator.Inspect(context.Background(), target)
	defer result.Release()
	if !result.Reportable() || result.Outcome() != AttemptPartial || result.HeadConsistency() != ConsistencyChanged ||
		result.AttemptCount() != 2 || !result.RestartPerformed() || result.PinnedHead().String() != secondPinned ||
		result.RecheckedHead().Value.String() != finalHead || final.prCalls != 2 || final.repoCalls != 2 ||
		result.InvocationRequests().Count != 2 {
		t.Fatalf("persistent mismatch did not retain only the last attempt: reportable=%v outcome=%v pinned=%v rechecked=%v attempts=%d reads=%d/%d accounting=%+v",
			result.Reportable(), result.Outcome(), result.PinnedHead(), result.RecheckedHead(),
			result.AttemptCount(), final.prCalls, final.repoCalls, result.InvocationRequests())
	}
	if !reflect.DeepEqual(result.GlobalConsistencyReasons(), []ConsistencyReason{ConsistencyReasonHeadChanged}) {
		t.Fatalf("persistent mismatch reasons=%v", result.GlobalConsistencyReasons())
	}
	for index := 0; index < result.RecordCount(); index++ {
		if !reflect.DeepEqual(result.RecordConsistencyReasons(index), []ConsistencyReason{ConsistencyReasonHeadChanged}) {
			t.Fatalf("record %d consistency reasons=%v", index, result.RecordConsistencyReasons(index))
		}
	}
}

func TestConsistencyCoordinatorReacquiresMutableStateAndReusesOnlyExactImmutableFiles(t *testing.T) {
	firstIdentity := testIdentity(t, true)
	target := firstIdentity.Target()
	secondHead := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	secondIdentity := consistencyIdentity(t, target, secondHead, ports.PRStateOpen, "second-attempt-author")
	identities := []ports.PRIdentity{firstIdentity, secondIdentity}
	budget := newCoordinatorBudget()
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{
			{observation: consistencyObservation(t, target, secondHead, ports.PRStateClosed, "mutable-final-author")},
			{observation: consistencyObservation(t, target, secondHead, ports.PRStateClosed, "mutable-final-author")},
		},
		repoReply: []consistencyRepositoryReply{
			{identity: consistencyRepository(t, target)},
			{identity: consistencyRepository(t, target)},
		},
	}
	views := make(map[string]*fakeCommentsView, 2)
	threadViews := make(map[string]*fakeThreadsView, 2)
	var admissions []ports.ReviewCommentAdmission
	var threadAdmissions []ports.ReviewThreadAdmission
	comments := inspectCommentsSourceFunc(func(_ context.Context, identity ports.PRIdentity) (ports.ReviewCommentsView, error) {
		budget.addRequests(1)
		admission := budget.ReviewCommentAdmission()
		admissions = append(admissions, admission)
		if admission.Admit() != ports.ReviewCommentAdmissionAdmitted {
			return nil, ports.NewReviewCollectionError(ports.CollectionFailureResourceLimit, "", false)
		}
		key := identity.HeadSHA().String()
		if views[key] == nil {
			views[key], threadViews[key], _, _ = inspectAnchoredCollections(identity)
			if key == secondHead {
				threadViews[key].threads[0].Resolved = domain.KnownObservation(true)
			}
		}
		return views[key], nil
	})
	threads := inspectInvocationThreadsSourceFunc(func(_ context.Context, identity ports.PRIdentity,
		threadAdmission ports.ReviewThreadAdmission, admission ports.ReviewCommentAdmission,
	) (ports.ReviewThreadsView, error) {
		budget.addRequests(1)
		threadAdmissions = append(threadAdmissions, threadAdmission)
		if threadAdmission.Admit() != ports.ReviewThreadAdmissionAdmitted {
			return nil, ports.NewReviewCollectionError(ports.CollectionFailureResourceLimit, "", false)
		}
		admissions = append(admissions, admission)
		if admission.Admit() != ports.ReviewCommentAdmissionAdmitted {
			return nil, ports.NewReviewCollectionError(ports.CollectionFailureResourceLimit, "", false)
		}
		key := identity.HeadSHA().String()
		if threadViews[key] == nil {
			return nil, ports.NewReviewCollectionError(ports.CollectionFailureInvalidResponse, "", true)
		}
		return threadViews[key], nil
	})
	var compareCalls int
	comparisons := inspectComparisonSourceFunc(func(_ context.Context, _ ports.PublicRepositoryIdentity,
		original, head domain.SHA,
	) (ports.ComparisonView, error) {
		budget.addRequests(1)
		compareCalls++
		for _, identity := range identities {
			if identity.HeadSHA() == head {
				_, _, _, path := inspectAnchoredCollections(identity)
				return inspectComparisonViewFor(identity, original, path, "@@ -1 +1 @@\n-old\n+new\n"), nil
			}
		}
		return nil, ports.NewComparisonError(ports.ComparisonFailureInvalidSHA)
	})
	original, _ := domain.ParseSHA("1111111111111111111111111111111111111111")
	oldBlob := mustSHAForConsistencyTest(t, r1OldBlob)
	newBlob := mustSHAForConsistencyTest(t, r1NewBlob)
	var fileReads = make(map[domain.SHA]int)
	blobs := inspectBlobSourceFunc(func(_ context.Context, repository ports.PublicRepositoryIdentity,
		commit domain.SHA, requestedPath domain.RepoPath,
	) (ports.FileVersion, error) {
		budget.addRequests(1)
		fileReads[commit]++
		content, blob := []byte("old\n"), oldBlob
		if commit != original {
			content, blob = []byte("new\n"), newBlob
		}
		return inspectR1Version(repository, commit, requestedPath, content, blob,
			mustSHAForConsistencyTest(t, r1Tree), 1, nil), nil
	})
	admission := &inspectAdmission{limit: 32 << 20}
	coordinator := newConsistencyCoordinatorWithSources(t, budget, identities, final, comments, threads,
		comparisons, blobs, admission)
	result := coordinator.Inspect(context.Background(), target)
	defer result.Release()
	if !result.Reportable() || result.HeadConsistency() != ConsistencyMatchedOnRecheck || result.AttemptCount() != 2 ||
		result.RecordCount() != 1 || final.prCalls != 2 || final.repoCalls != 2 || compareCalls != 2 ||
		fileReads[original] != 1 || fileReads[firstIdentity.HeadSHA()] != 1 || fileReads[secondIdentity.HeadSHA()] != 1 {
		t.Fatalf("restart did not reacquire current state and reuse exact immutable file keys: reportable=%v outcome=%v finalization=%v consistency=%q attempts=%d records=%d reads=%d/%d compares=%d fileReads=%v diagnostics=%v requests=%+v",
			result.Reportable(), result.Outcome(), result.Finalization(), result.HeadConsistency(), result.AttemptCount(), result.RecordCount(),
			final.prCalls, final.repoCalls, compareCalls, fileReads, result.Diagnostics(), result.InvocationRequests())
	}
	collectionSummary := result.CollectionSummary()
	if collectionSummary.RESTCoverage != ports.CollectionCoverageComplete ||
		collectionSummary.GraphQLCoverage != ports.CollectionCoverageComplete ||
		result.ReconciliationCounts().LogicalReviewRecords != 1 {
		t.Fatalf("finalized output did not expose second-attempt collection coverage: summary=%v counts=%+v",
			collectionSummary, result.ReconciliationCounts())
	}
	retainedIdentity := result.Identity()
	retainedAuthor, retainedAuthorKnown := retainedIdentity.Author().Value()
	if retainedIdentity.HeadSHA() != secondIdentity.HeadSHA() || !retainedAuthorKnown || retainedAuthor != "second-attempt-author" ||
		retainedIdentity.State() != ports.PRStateOpen {
		t.Fatal("final mutable PR metadata replaced the second attempt's pinned identity")
	}
	record, ok := result.RecordAt(0)
	resolved, resolvedKnown := record.Review().Platform.Resolved.Value()
	if !ok || record.Comparison().RequestedHead != secondIdentity.HeadSHA() ||
		record.Evidence().Classification() != domain.EvidenceRangeOverlap || !resolvedKnown || !resolved {
		t.Fatalf("finalized result mixed prior attempt state or lost second-attempt data: ok=%v review=%v comparison=%v evidence=%v",
			ok, record.Review(), record.Comparison(), record.Evidence())
	}
	if len(admissions) != 4 || admissions[0] != admissions[1] || admissions[0] != admissions[2] || admissions[0] != admissions[3] ||
		admissions[0] != budget.ReviewCommentAdmission() || admissions[0].Admitted() != 4 {
		t.Fatalf("comment quota was replaced or reset across restart: count=%d admissions=%d quota=%p want=%p",
			admissions[0].Admitted(), len(admissions), admissions[0], budget.ReviewCommentAdmission())
	}
	if len(threadAdmissions) != 2 || threadAdmissions[0] == nil || threadAdmissions[1] == nil {
		t.Fatalf("thread quota was missing across restart: admissions=%d values=%v", len(threadAdmissions), threadAdmissions)
	}
	if threadAdmissions[0] != threadAdmissions[1] || threadAdmissions[0] != budget.ReviewThreadAdmission() ||
		threadAdmissions[0].Admitted() != 2 || !result.ReconciliationCounts().SharedThreadAdmissionTracked {
		t.Fatalf("thread quota was replaced or reset across restart: values=%v admitted=%d",
			threadAdmissions, threadAdmissions[0].Admitted())
	}
	if got := result.InvocationRequests(); got.Count != 2 || got.Attempts[0].FinalHeadRequests != 1 ||
		got.Attempts[0].FinalVisibilityRequests != 1 || got.Attempts[1].FinalHeadRequests != 1 ||
		got.Attempts[1].FinalVisibilityRequests != 1 || got.Total != budget.RequestCount() {
		t.Fatalf("invocation request accounting did not remain cumulative: %+v total budget=%d", got, budget.RequestCount())
	}
	if admission.Used() == 0 {
		t.Fatal("shared application payload ledger released before result consumption")
	}
	result.Release()
	result.Release()
	if admission.Used() != 0 {
		t.Fatalf("finalized result release left %d bytes in the shared application ledger", admission.Used())
	}
}

func TestConsistencyCoordinatorCancellationAfterAdmissionDoesNotStartAttempt(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	ctx, cancel := context.WithCancel(context.Background())
	budget := newCoordinatorBudget()
	budget.cancelAfterFit = cancel
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{{observation: consistencyObservation(t, target,
			"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", ports.PRStateOpen, "reviewproof-test")}},
		repoReply: []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}},
	}
	coordinator := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{identity}, final)
	result := coordinator.Inspect(ctx, target)
	defer result.Release()
	requests := result.InvocationRequests()
	if !result.Reportable() || result.HeadConsistency() != ConsistencyChanged || result.AttemptCount() != 1 ||
		result.RestartAdmission().State != RestartTransitionRefused || budget.fitsCalls != 1 || budget.beginCalls != 1 ||
		final.prCalls != 1 || final.repoCalls != 1 || requests.Attempts[0].OrdinaryRequests != 4 {
		t.Fatalf("canceled transition started ordinary work or lost the observed mismatch: reportable=%v consistency=%q attempts=%d restart=%+v fit/begin=%d/%d reads=%d/%d requests=%+v",
			result.Reportable(), result.HeadConsistency(), result.AttemptCount(), result.RestartAdmission(),
			budget.fitsCalls, budget.beginCalls, final.prCalls, final.repoCalls, requests)
	}
}

func TestConsistencyCoordinatorReuseDoesNotReleaseActiveInvocationCache(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	budget := newCoordinatorBudget()
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{{observation: consistencyObservation(t, target,
			identity.HeadSHA().String(), ports.PRStateOpen, "reviewproof-test")}},
		repoReply: []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}},
	}
	coordinator := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{identity}, final)
	entered, proceed := make(chan struct{}), make(chan struct{})
	coordinator.inspector.dependencies.PRSource = inspectPRSourceFunc(func(context.Context, domain.Target) (ports.PRIdentity, error) {
		budget.addRequests(2)
		close(entered)
		<-proceed
		return identity, nil
	})
	firstDone := make(chan *FinalizedResult, 1)
	go func() { firstDone <- coordinator.Inspect(context.Background(), target) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(proceed)
		t.Fatal("first invocation did not enter its initial acquisition")
	}
	sharedCache := coordinator.cache
	requestCountCalls := budget.requestCountCalls.Load()
	for index := 0; index < 2; index++ {
		second := coordinator.Inspect(context.Background(), target)
		secondDiagnostics := second.Diagnostics()
		if second.Reportable() || len(secondDiagnostics) != 1 || secondDiagnostics[0].Code != ConsistencyIssueInvocationAlreadyUsed ||
			second.InvocationRequests() != (InvocationRequestAccounting{}) || budget.requestCountCalls.Load() != requestCountCalls {
			close(proceed)
			second.Release()
			t.Fatal("coordinator reuse did not return a fixed, zero-accounting fatal result")
		}
		second.Release()
	}
	sharedCache.mu.Lock()
	releasedDuringFirst := sharedCache.released
	sharedCache.mu.Unlock()
	if releasedDuringFirst {
		close(proceed)
		t.Fatal("rejected second call released the first invocation's active cache")
	}
	close(proceed)
	first := <-firstDone
	defer first.Release()
	if !first.Reportable() || first.HeadConsistency() != ConsistencyMatchedOnRecheck {
		t.Fatalf("first invocation was damaged by rejected reuse: reportable=%v consistency=%q diagnostics=%v",
			first.Reportable(), first.HeadConsistency(), first.Diagnostics())
	}
	postCompletionRequestCountCalls := budget.requestCountCalls.Load()
	repeated := coordinator.Inspect(context.Background(), target)
	defer repeated.Release()
	if repeated.Reportable() || len(repeated.Diagnostics()) != 1 ||
		repeated.Diagnostics()[0].Code != ConsistencyIssueInvocationAlreadyUsed ||
		repeated.InvocationRequests() != (InvocationRequestAccounting{}) || budget.requestCountCalls.Load() != postCompletionRequestCountCalls {
		t.Fatal("post-completion reuse read invocation state or returned a nonfixed result")
	}
}

func TestConsistencyCoordinatorReuseDuringSuccessfulFinalizationHasOneResultOwner(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	budget := newCoordinatorBudget()
	coordinator := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{identity}, &consistencyFinalSource{budget: budget})
	gate := &consistencyGatedClock{entered: make(chan struct{}), proceed: make(chan struct{}),
		now: time.Date(2026, 12, 3, 10, 0, 7, 0, time.UTC)}
	coordinator.finalSource = consistencyFinalSourceFuncs{
		pr: func(context.Context, domain.Target) (ports.PRObservation, error) {
			budget.addRequests(1)
			return consistencyObservation(t, target, identity.HeadSHA().String(), ports.PRStateOpen, "reviewproof-test"), nil
		},
		repo: func(context.Context, domain.Target) (ports.PublicRepositoryIdentity, error) {
			budget.addRequests(1)
			coordinator.clock = gate
			return consistencyRepository(t, target), nil
		},
	}
	sharedCache := coordinator.cache
	firstDone := make(chan *FinalizedResult, 1)
	go func() { firstDone <- coordinator.Inspect(context.Background(), target) }()
	select {
	case <-gate.entered:
	case <-time.After(2 * time.Second):
		close(gate.proceed)
		t.Fatal("successful invocation did not reach finalization")
	}
	requestCountCalls := budget.requestCountCalls.Load()
	rejected := coordinator.Inspect(context.Background(), target)
	if rejected.Reportable() || len(rejected.Diagnostics()) != 1 ||
		rejected.Diagnostics()[0].Code != ConsistencyIssueInvocationAlreadyUsed ||
		rejected.InvocationRequests() != (InvocationRequestAccounting{}) || budget.requestCountCalls.Load() != requestCountCalls {
		rejected.Release()
		close(gate.proceed)
		t.Fatal("concurrent finalization reuse read the active invocation or returned a nonfixed result")
	}
	rejected.Release()
	if coordinator.cache != sharedCache {
		close(gate.proceed)
		t.Fatal("rejected finalization reuse took ownership of the active cache")
	}
	sharedCache.mu.Lock()
	releasedDuringFinish := sharedCache.released
	sharedCache.mu.Unlock()
	if releasedDuringFinish {
		close(gate.proceed)
		t.Fatal("rejected finalization reuse released the active cache")
	}
	close(gate.proceed)
	first := <-firstDone
	defer first.Release()
	if !first.Reportable() || first.HeadConsistency() != ConsistencyMatchedOnRecheck {
		t.Fatalf("concurrent reuse displaced the sole reportable result: reportable=%v consistency=%q diagnostics=%v",
			first.Reportable(), first.HeadConsistency(), first.Diagnostics())
	}
	postCompletionRequestCountCalls := budget.requestCountCalls.Load()
	repeated := coordinator.Inspect(context.Background(), target)
	defer repeated.Release()
	if repeated.Reportable() || len(repeated.Diagnostics()) != 1 ||
		repeated.Diagnostics()[0].Code != ConsistencyIssueInvocationAlreadyUsed ||
		repeated.InvocationRequests() != (InvocationRequestAccounting{}) || budget.requestCountCalls.Load() != postCompletionRequestCountCalls {
		t.Fatal("post-success reuse changed invocation accounting or exposed another reportable result")
	}
}

func TestConsistencyCoordinatorReuseDuringFatalCleanupHasFixedResult(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	budget := newCoordinatorBudget()
	coordinator := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{identity}, &consistencyFinalSource{budget: budget})
	gate := &consistencyGatedClock{entered: make(chan struct{}), proceed: make(chan struct{}),
		now: time.Date(2026, 12, 3, 10, 0, 8, 0, time.UTC)}
	coordinator.finalSource = consistencyFinalSourceFuncs{
		pr: func(context.Context, domain.Target) (ports.PRObservation, error) {
			budget.addRequests(1)
			coordinator.clock = gate
			return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureInvalidTarget)
		},
		repo: func(context.Context, domain.Target) (ports.PublicRepositoryIdentity, error) {
			t.Fatal("fatal head read continued to visibility")
			return ports.PublicRepositoryIdentity{}, nil
		},
	}
	sharedCache := coordinator.cache
	firstDone := make(chan *FinalizedResult, 1)
	go func() { firstDone <- coordinator.Inspect(context.Background(), target) }()
	select {
	case <-gate.entered:
	case <-time.After(2 * time.Second):
		close(gate.proceed)
		t.Fatal("fatal invocation did not enter cleanup")
	}
	if coordinator.cache != nil {
		close(gate.proceed)
		t.Fatal("fatal cleanup gate ran before the coordinator detached its cache")
	}
	sharedCache.mu.Lock()
	releasedBeforeCleanupResumed := sharedCache.released
	sharedCache.mu.Unlock()
	if releasedBeforeCleanupResumed {
		close(gate.proceed)
		t.Fatal("fatal cleanup released its cache before the gate")
	}
	requestCountCalls := budget.requestCountCalls.Load()
	rejected := coordinator.Inspect(context.Background(), target)
	if rejected.Reportable() || len(rejected.Diagnostics()) != 1 ||
		rejected.Diagnostics()[0].Code != ConsistencyIssueInvocationAlreadyUsed ||
		rejected.InvocationRequests() != (InvocationRequestAccounting{}) || budget.requestCountCalls.Load() != requestCountCalls {
		rejected.Release()
		close(gate.proceed)
		t.Fatalf("reuse during fatal cleanup did not return the fixed invocation-used result: %v", rejected.Diagnostics())
	}
	rejected.Release()
	sharedCache.mu.Lock()
	releasedByRejectedCall := sharedCache.released
	sharedCache.mu.Unlock()
	if releasedByRejectedCall {
		close(gate.proceed)
		t.Fatal("rejected fatal-cleanup reuse released the first invocation's cache")
	}
	close(gate.proceed)
	first := <-firstDone
	defer first.Release()
	if first.Reportable() || first.Outcome() != AttemptFatal || len(first.Diagnostics()) != 1 ||
		first.Diagnostics()[0].Code != ConsistencyIssueFinalHeadObservationInvalid {
		t.Fatalf("fatal owner returned an unexpected result: reportable=%v outcome=%v diagnostics=%v",
			first.Reportable(), first.Outcome(), first.Diagnostics())
	}
	postFatalRequestCountCalls := budget.requestCountCalls.Load()
	repeated := coordinator.Inspect(context.Background(), target)
	defer repeated.Release()
	if repeated.Reportable() || len(repeated.Diagnostics()) != 1 ||
		repeated.Diagnostics()[0].Code != ConsistencyIssueInvocationAlreadyUsed ||
		repeated.InvocationRequests() != (InvocationRequestAccounting{}) || budget.requestCountCalls.Load() != postFatalRequestCountCalls {
		t.Fatal("post-fatal reuse read invocation state or returned another result owner")
	}
}

func TestConsistencyCoordinatorFatalSecondInitialIdentityDoesNotFallBack(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	budget := newCoordinatorBudget()
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{{observation: consistencyObservation(t, target,
			"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", ports.PRStateOpen, "reviewproof-test")}},
		repoReply: []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}},
	}
	coordinator := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{identity, {}}, final)
	result := coordinator.Inspect(context.Background(), target)
	defer result.Release()
	if result.Reportable() || result.Outcome() != AttemptFatal || result.Identity().Valid() || result.PinnedHead().Valid() ||
		final.prCalls != 1 || final.repoCalls != 1 || result.AttemptCount() != 2 {
		t.Fatalf("fatal second initial gate fell back to the first result: reportable=%v outcome=%v attempt=%v final=%d/%d attempts=%d",
			result.Reportable(), result.Outcome(), result.Identity(), final.prCalls, final.repoCalls, result.AttemptCount())
	}
}

func TestConsistencyCoordinatorFatalSecondAcquisitionDoesNotFallBack(t *testing.T) {
	identity := testIdentity(t, true)
	target := identity.Target()
	budget := newCoordinatorBudget()
	commentCalls := 0
	comments := inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) {
		budget.addRequests(1)
		commentCalls++
		if commentCalls == 1 {
			return nil, nil
		}
		return nil, ports.NewReviewCollectionError(ports.CollectionFailureInvalidResponse, "", true)
	})
	threads := inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) {
		budget.addRequests(1)
		return nil, nil
	})
	final := &consistencyFinalSource{
		prReplies: []consistencyPRReply{{observation: consistencyObservation(t, target,
			"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", ports.PRStateOpen, "reviewproof-test")}},
		repoReply: []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}},
	}
	result := newConsistencyCoordinatorWithSources(t, budget, []ports.PRIdentity{identity, identity}, final,
		comments, threads, nil, nil, nil).Inspect(context.Background(), target)
	defer result.Release()
	if result.Reportable() || result.Outcome() != AttemptFatal || result.Identity().Valid() || result.RecordCount() != 0 ||
		commentCalls != 2 || final.prCalls != 1 || final.repoCalls != 1 || result.AttemptCount() != 2 {
		t.Fatalf("fatal second acquisition fell back to prior attempt: reportable=%v outcome=%v identity=%v records=%d comments=%d final=%d/%d attempts=%d",
			result.Reportable(), result.Outcome(), result.Identity(), result.RecordCount(), commentCalls,
			final.prCalls, final.repoCalls, result.AttemptCount())
	}
}

func TestConsistencyCoordinatorFinalHeadFailurePolicy(t *testing.T) {
	recoverable := []ports.AcquisitionFailureKind{
		ports.FailureTransientTransport, ports.FailureRateLimited, ports.FailureInvalidResponse,
		ports.FailurePermissionDenied, ports.FailureNotFoundOrHidden, ports.FailureSource,
	}
	for _, kind := range recoverable {
		t.Run("recoverable_"+string(kind), func(t *testing.T) {
			identity := testIdentity(t, true)
			target := identity.Target()
			budget := newCoordinatorBudget()
			final := &consistencyFinalSource{
				prReplies: []consistencyPRReply{{err: ports.NewAcquisitionError(kind)}},
				repoReply: []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}},
			}
			result := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{identity}, final).Inspect(context.Background(), target)
			defer result.Release()
			if !result.Reportable() || result.HeadConsistency() != ConsistencyUnverified || result.RecheckedHead().Known() ||
				final.prCalls != 1 || final.repoCalls != 1 || budget.fitsCalls != 0 ||
				!reflect.DeepEqual(result.GlobalConsistencyReasons(), []ConsistencyReason{ConsistencyReasonHeadRecheckFailed}) {
				t.Fatalf("typed recoverable head failure %q did not yield unverified after visibility: reportable=%v state=%q reads=%d/%d reasons=%v",
					kind, result.Reportable(), result.HeadConsistency(), final.prCalls, final.repoCalls, result.GlobalConsistencyReasons())
			}
		})
	}
	fatal := []ports.AcquisitionFailureKind{
		ports.FailureInvalidTarget, ports.FailureInvalidContext, ports.FailurePrivateRepository,
		ports.FailureUnknownVisibility, ports.FailureRepositoryIdentity, ports.FailurePullRequestIdentity,
		ports.FailureAuthenticationMissing, ports.FailureAuthenticationRejected, ports.FailureUnsafeDestination,
		ports.FailureUnsafeRedirect, ports.FailureTransportSecurity,
	}
	for _, kind := range fatal {
		t.Run("fatal_"+string(kind), func(t *testing.T) {
			identity := testIdentity(t, true)
			target := identity.Target()
			budget := newCoordinatorBudget()
			final := &consistencyFinalSource{prReplies: []consistencyPRReply{{err: ports.NewAcquisitionError(kind)}}}
			result := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{identity}, final).Inspect(context.Background(), target)
			defer result.Release()
			if result.Reportable() || result.Outcome() != AttemptFatal || result.Identity().Valid() || result.PinnedHead().Valid() ||
				final.repoCalls != 0 || budget.fitsCalls != 0 {
				t.Fatalf("fatal typed head failure %q became reportable or continued: reportable=%v outcome=%v visibility=%d fit=%d",
					kind, result.Reportable(), result.Outcome(), final.repoCalls, budget.fitsCalls)
			}
		})
	}
}

func TestConsistencyCoordinatorFinalVisibilityFailureAlwaysOverrides(t *testing.T) {
	failures := []ports.AcquisitionFailureKind{
		ports.FailurePrivateRepository, ports.FailureUnknownVisibility, ports.FailurePermissionDenied,
		ports.FailureNotFoundOrHidden, ports.FailureAuthenticationRejected, ports.FailureInvalidResponse,
	}
	for _, headFailure := range []ports.AcquisitionFailureKind{"", ports.FailureTransientTransport} {
		for _, visibilityFailure := range failures {
			t.Run(string(headFailure)+"_"+string(visibilityFailure), func(t *testing.T) {
				identity := testIdentity(t, true)
				target := identity.Target()
				final := &consistencyFinalSource{
					prReplies: []consistencyPRReply{{err: func() error {
						if headFailure == "" {
							return nil
						}
						return ports.NewAcquisitionError(headFailure)
					}()}},
					repoReply: []consistencyRepositoryReply{{err: ports.NewAcquisitionError(visibilityFailure)}},
				}
				if headFailure == "" {
					final.prReplies[0].observation = consistencyObservation(t, target,
						identity.HeadSHA().String(), ports.PRStateOpen, "reviewproof-test")
				}
				budget := newCoordinatorBudget()
				result := newConsistencyCoordinatorForTest(t, budget, []ports.PRIdentity{identity}, final).Inspect(context.Background(), target)
				defer result.Release()
				if result.Reportable() || result.Outcome() != AttemptFatal || result.Identity().Valid() || result.PinnedHead().Valid() ||
					result.RecheckedHead().Known() || final.repoCalls != 1 || budget.fitsCalls != 0 {
					t.Fatalf("visibility failure %q after head state %q did not override: reportable=%v outcome=%v retained=%v head=%#v visibility=%d",
						visibilityFailure, headFailure, result.Reportable(), result.Outcome(), result.Identity(), result.RecheckedHead(), final.repoCalls)
				}
			})
		}
	}
}

func TestConsistencyCoordinatorNeverExposesUnknownFinalErrorText(t *testing.T) {
	const marker = "PRIVATE_FINAL_PROVIDER_CANARY"
	for _, stage := range []string{"head", "visibility"} {
		t.Run(stage, func(t *testing.T) {
			identity := testIdentity(t, true)
			target := identity.Target()
			final := &consistencyFinalSource{repoReply: []consistencyRepositoryReply{{identity: consistencyRepository(t, target)}}}
			if stage == "head" {
				final.prReplies = []consistencyPRReply{{err: errors.New(marker)}}
			} else {
				final.prReplies = []consistencyPRReply{{observation: consistencyObservation(t, target,
					identity.HeadSHA().String(), ports.PRStateOpen, "reviewproof-test")}}
				final.repoReply[0] = consistencyRepositoryReply{err: errors.New(marker)}
			}
			result := newConsistencyCoordinatorForTest(t, newCoordinatorBudget(), []ports.PRIdentity{identity}, final).Inspect(context.Background(), target)
			defer result.Release()
			formatted := fmt.Sprintf("%v %+v %#v", result, result.Diagnostics(), result.InvocationRequests())
			if result.Reportable() || strings.Contains(formatted, marker) {
				t.Fatalf("unknown provider error was exposed or reportable: %s", formatted)
			}
		})
	}
}

func TestAttemptConsistencyInvalidationClearsEveryStructuralClassification(t *testing.T) {
	classes := []domain.EvidenceClassification{
		domain.EvidenceRangeOverlap, domain.EvidenceAdjacentInsertion, domain.EvidenceChangeElsewhere,
		domain.EvidenceFileUnchanged, domain.EvidenceFileRenamed, domain.EvidenceFileRemoved,
	}
	for _, classification := range classes {
		t.Run(classification.String(), func(t *testing.T) {
			path, _ := domain.NewRepoPath("src/feature.go")
			evidence := consistencyEvidence(t, classification)
			cache := newInspectCache(&inspectAdmission{limit: 1 << 20})
			result := &AttemptResult{
				mu: &sync.RWMutex{}, Status: AttemptComplete, Finalization: FinalizationPending,
				cache: cache, release: &attemptReleaseState{},
				records: []attemptRecordData{{
					review: LogicalReviewRecord{
						Identity: RecordIdentity{Kind: RecordMatched, RESTID: domain.KnownObservation("10")},
						Anchor: domain.ReconciledAnchor{Path: domain.KnownObservation(path),
							Limitations: []domain.Reason{domain.ReasonUnsupportedSubject}},
						Platform:    domain.PlatformState{Resolved: domain.KnownBool(true), Outdated: domain.KnownBool(false)},
						Limitations: []IssueCode{IssueCollectionIncomplete},
					},
					evidence: evidence,
					originalFile: FileEvidenceSummary{Observation: domain.ImmutableFileObservation{
						Identity: domain.EndpointIdentityRegularFile, Blob: domain.KnownObservation(mustSHAForConsistencyTest(t, "cccccccccccccccccccccccccccccccccccccccc")),
					}},
					headFile: FileEvidenceSummary{Observation: domain.ImmutableFileObservation{
						Identity: domain.EndpointIdentityRegularFile, Blob: domain.KnownObservation(mustSHAForConsistencyTest(t, "dddddddddddddddddddddddddddddddddddddddd")),
					}},
					fileContentEqual:  domain.KnownObservation(true),
					patchVerification: evidence.PatchVerification(),
				}},
			}
			fileCommit := mustSHAForConsistencyTest(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
			snapshot := &fileSnapshot{summary: FileEvidenceSummary{Observation: domain.ImmutableFileObservation{
				Commit: domain.KnownObservation(fileCommit), Path: domain.KnownObservation(path),
				Identity: domain.EndpointIdentityRegularFile,
			}}, content: []byte("immutable-content"), contentAvailable: true, cacheable: true}
			cache.mu.Lock()
			cache.files[fileKey{repository: "owner/repository", commit: fileCommit, path: path.String()}] = snapshot
			selectionPatch := []byte("stale-selected-patch")
			cache.comparisons[comparisonKey{repository: "owner/repository", original: fileCommit,
				head: mustSHAForConsistencyTest(t, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")}] = comparisonCacheEntry{
				selected: map[string]comparisonSelection{path.String(): {patchBytes: selectionPatch}},
			}
			cache.mu.Unlock()
			oldHandle, ok := result.RecordAt(0)
			if !ok || !evidence.Classification().Valid() {
				t.Fatal("could not establish a valid pre-invalidation record")
			}
			if !result.invalidateForConsistency(ConsistencyReasonHeadChanged) ||
				!result.invalidateForConsistency(ConsistencyReasonHeadChanged) {
				t.Fatal("repeated consistency invalidation failed")
			}
			if oldHandle.Review().Identity.Kind != RecordIdentityUnknown || result.Status != AttemptPartial {
				t.Fatal("borrowed handle remained valid or outcome did not become partial")
			}
			record, ok := result.RecordAt(0)
			if !ok {
				t.Fatal("record identity did not survive recoverable invalidation")
			}
			gotEvidence := record.Evidence()
			if gotEvidence.Classification() != domain.EvidenceUnknown || gotEvidence.FileChanged().Known() ||
				gotEvidence.DirectOverlap().Known() || gotEvidence.NearestChangedOldLineDistance().Known() ||
				gotEvidence.NearestChangedOldLines().Known() || gotEvidence.ChangedOldRanges().Known() ||
				gotEvidence.InsertionBoundaries().Known() || gotEvidence.AdjacentInsertion().Known() ||
				gotEvidence.PatchVerification() != domain.PatchUnknown || record.PatchVerification() != domain.PatchUnavailable ||
				record.PatchResult().HasVerifiedFacts() || record.FileContentEqual().Known() ||
				record.OriginalFile().Observation.Identity != domain.EndpointIdentityUnknown ||
				record.HeadFile().Observation.Blob.Known() {
				t.Fatalf("structural evidence survived invalidation: evidence=%v patch=%v contentEqual=%#v", gotEvidence, record.PatchVerification(), record.FileContentEqual())
			}
			review := record.Review()
			if review.Identity.Kind != RecordMatched || review.Anchor.Path.Value != path || !review.Platform.Resolved.Known() ||
				!containsIssueCode(review.Limitations, IssueCollectionIncomplete) ||
				!reflect.DeepEqual(review.Anchor.Limitations, []domain.Reason{domain.ReasonUnsupportedSubject}) {
				t.Fatal("recoverable invalidation discarded review identity, anchor, platform state, or independent limitations")
			}
			if !reflect.DeepEqual(record.ConsistencyReasons(), []ConsistencyReason{ConsistencyReasonHeadChanged}) {
				t.Fatalf("record consistency reasons=%v", record.ConsistencyReasons())
			}
			if len(cache.comparisons) != 0 || len(cache.patches) != 0 || len(cache.files) != 1 || cache.files[cacheFileKeyForTest(cache, fileCommit, path)] != snapshot ||
				cache.released || !reflect.DeepEqual(selectionPatch, make([]byte, len(selectionPatch))) {
				t.Fatal("invalidation did not discard structural cache entries while preserving the immutable file snapshot")
			}
			result.Release()
			result.Release()
			cache.Release()
		})
	}
}

func TestFinalizedResultConsistencyReasonContractAndReleasedAccessors(t *testing.T) {
	for _, consistency := range []HeadConsistency{ConsistencyChanged, ConsistencyUnverified} {
		t.Run(string(consistency), func(t *testing.T) {
			identity := testIdentity(t, true)
			budget := newCoordinatorBudget()
			budget.addRequests(6)
			attempt := newConsistencyAttemptWithRecord(t, identity, budget, consistencyEvidence(t, domain.EvidenceRangeOverlap))
			coordinator := &ConsistencyCoordinator{invocation: budget,
				clock: inspectClock{now: time.Date(2026, 12, 3, 10, 0, 5, 0, time.UTC)}, cache: attempt.cache}
			accounting := InvocationRequestAccounting{Count: 1, Attempts: [2]AttemptRequestAccounting{{
				AttemptNumber: 1, RequestCountAtStart: 0, OrdinaryRequests: 4,
				FinalHeadInvocations: 1, FinalHeadRequests: 1,
				FinalVisibilityInvocations: 1, FinalVisibilityRequests: 1,
			}}}
			var rechecked domain.Observation[domain.SHA]
			var observedAt time.Time
			reason := ConsistencyReasonHeadChanged
			if consistency == ConsistencyChanged {
				rechecked = domain.KnownObservation(mustSHAForConsistencyTest(t, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"))
				observedAt = time.Date(2026, 12, 3, 10, 0, 4, 0, time.UTC)
			} else {
				reason = ConsistencyReasonHeadRecheckFailed
			}
			result := coordinator.finish(attempt, 1, accounting, attempt.captureStartedAt, consistency,
				rechecked, observedAt, []ConsistencyReason{reason}, nil, true,
				RestartAdmissionDiagnostics{State: RestartNotRequired})
			if !result.Reportable() || result.HeadConsistency() != consistency || result.RecordCount() != 1 ||
				!reflect.DeepEqual(result.GlobalConsistencyReasons(), []ConsistencyReason{reason}) ||
				!reflect.DeepEqual(result.RecordConsistencyReasons(0), []ConsistencyReason{reason}) {
				t.Fatalf("finalized consistency reason contract failed: reportable=%v state=%q global=%v record=%v",
					result.Reportable(), result.HeadConsistency(), result.GlobalConsistencyReasons(), result.RecordConsistencyReasons(0))
			}
			record, ok := result.RecordAt(0)
			if !ok || record.Evidence().Classification() != domain.EvidenceUnknown ||
				record.Evidence().FileChanged().Known() || record.PatchResult().HasVerifiedFacts() ||
				!record.Review().Platform.Resolved.Known() {
				t.Fatal("finalized inconsistent result retained structural facts or lost independent platform state")
			}
			result.Release()
			result.Release()
			if result.Reportable() || result.Outcome() != AttemptFatal || result.Finalization() != FinalizationUnknown ||
				result.Identity().Valid() || result.PinnedHead().Valid() || result.RecordCount() != 0 || result.InvocationRequests() != (InvocationRequestAccounting{}) {
				t.Fatal("released finalized result continued exposing retained data")
			}
		})
	}

	identity := testIdentity(t, true)
	budget := newCoordinatorBudget()
	pendingAttempt := newConsistencyAttemptWithRecord(t, identity, budget, consistencyEvidence(t, domain.EvidenceRangeOverlap))
	pending := &FinalizedResult{mu: &sync.RWMutex{}, attempt: pendingAttempt, status: AttemptComplete,
		finalization: FinalizationPending, consistency: ConsistencyMatchedOnRecheck,
		recheckedHead: domain.KnownObservation(identity.HeadSHA()), publicConfirmed: true, attemptCount: 1,
		release: &finalizedReleaseState{}}
	if pending.Reportable() {
		t.Fatal("pending result masqueraded as finalized")
	}
	pending.Release()
}

var finalizedRecordBenchmarkSink AttemptRecord

func BenchmarkFinalizedResultRecordTraversal(b *testing.B) {
	for _, consistency := range []HeadConsistency{
		ConsistencyMatchedOnRecheck, ConsistencyChanged, ConsistencyUnverified,
	} {
		for _, count := range []int{100, 500, 2000} {
			b.Run(fmt.Sprintf("%s/records_%d", consistency, count), func(b *testing.B) {
				result := newFinalizedResultForBenchmark(b, count, consistency)
				defer result.Release()
				b.ReportAllocs()
				b.ResetTimer()
				for iteration := 0; iteration < b.N; iteration++ {
					for index := 0; index < result.RecordCount(); index++ {
						record, ok := result.RecordAt(index)
						if !ok {
							b.Fatal("finalized record traversal failed")
						}
						finalizedRecordBenchmarkSink = record
					}
				}
			})
		}
	}
}

func newFinalizedResultForBenchmark(b *testing.B, recordCount int, consistency HeadConsistency) *FinalizedResult {
	b.Helper()
	target, err := domain.NewTarget("owner", "repo", 17)
	if err != nil {
		b.Fatal(err)
	}
	repository, err := ports.NewPublicRepositoryIdentity(target)
	if err != nil {
		b.Fatal(err)
	}
	head, err := domain.ParseSHA("0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		b.Fatal(err)
	}
	author, err := ports.NewAuthorLogin("review-author")
	if err != nil {
		b.Fatal(err)
	}
	observedAt := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	observation, err := ports.NewPRObservation(target, ports.PRStateOpen, author, head, observedAt)
	if err != nil {
		b.Fatal(err)
	}
	identity, err := ports.NewPRIdentity(repository, observation)
	if err != nil {
		b.Fatal(err)
	}
	budget := &coordinatorBudget{inspectBudget: &inspectBudget{
		deadline: observedAt.Add(time.Minute), requests: 6,
	}, fits: true}
	started := observedAt.Add(-time.Second)
	attempt := &AttemptResult{
		mu: &sync.RWMutex{}, Status: AttemptComplete, Finalization: FinalizationPending,
		identity: identity, captureStartedAt: started, captureFinishedAt: observedAt,
		requestCountAtStart: 0, requestCountAtEnd: 4, invocation: budget,
		cache: newInspectCache(nil), cacheBorrowed: true, release: &attemptReleaseState{},
		records: make([]attemptRecordData, recordCount),
	}
	accounting := InvocationRequestAccounting{Count: 1, InitialRequestCount: 0, Total: 6,
		Attempts: [2]AttemptRequestAccounting{{
			AttemptNumber: 1, RequestCountAtStart: 0, OrdinaryRequests: 4,
			FinalHeadInvocations: 1, FinalHeadRequests: 1,
			FinalVisibilityInvocations: 1, FinalVisibilityRequests: 1,
		}}}
	coordinator := &ConsistencyCoordinator{invocation: budget, clock: inspectClock{now: observedAt},
		cache: newInspectCache(nil)}
	var rechecked domain.Observation[domain.SHA]
	finalHeadAt := observedAt
	var reasons []ConsistencyReason
	switch consistency {
	case ConsistencyMatchedOnRecheck:
		rechecked = domain.KnownObservation(head)
	case ConsistencyChanged:
		changedHead, err := domain.ParseSHA("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
		if err != nil {
			b.Fatal(err)
		}
		rechecked = domain.KnownObservation(changedHead)
		reasons = []ConsistencyReason{ConsistencyReasonHeadChanged}
	case ConsistencyUnverified:
		finalHeadAt = time.Time{}
		reasons = []ConsistencyReason{ConsistencyReasonHeadRecheckFailed}
	default:
		b.Fatalf("unsupported benchmark consistency %q", consistency)
	}
	result := coordinator.finish(attempt, 1, accounting, started, consistency,
		rechecked, finalHeadAt, reasons, nil, true, RestartAdmissionDiagnostics{State: RestartNotRequired})
	if !result.Reportable() {
		result.Release()
		b.Fatal("benchmark fixture did not produce a valid finalized result")
	}
	return result
}

func mustSHAForConsistencyTest(t *testing.T, value string) domain.SHA {
	t.Helper()
	sha, err := domain.ParseSHA(value)
	if err != nil {
		t.Fatal(err)
	}
	return sha
}

func newConsistencyAttemptWithRecord(t *testing.T, identity ports.PRIdentity, budget *coordinatorBudget,
	evidence domain.Evidence,
) *AttemptResult {
	t.Helper()
	path, _ := domain.NewRepoPath("src/feature.go")
	start := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	return &AttemptResult{
		mu: &sync.RWMutex{}, Status: AttemptComplete, Finalization: FinalizationPending,
		identity: identity, captureStartedAt: start, captureFinishedAt: start.Add(time.Second),
		requestCountAtStart: 0, requestCountAtEnd: 4, invocation: budget,
		cache: newInspectCache(&inspectAdmission{limit: 1 << 20}), cacheBorrowed: true,
		release: &attemptReleaseState{},
		records: []attemptRecordData{{
			review: LogicalReviewRecord{
				Identity: RecordIdentity{Kind: RecordMatched, RESTID: domain.KnownObservation("10")},
				Anchor: domain.ReconciledAnchor{Path: domain.KnownObservation(path),
					Limitations: []domain.Reason{domain.ReasonUnsupportedSubject}},
				Platform: domain.PlatformState{Resolved: domain.KnownBool(true), Outdated: domain.KnownBool(false)},
			},
			evidence: evidence,
		}},
	}
}

func cacheFileKeyForTest(cache *inspectCache, commit domain.SHA, path domain.RepoPath) fileKey {
	for key := range cache.files {
		if key.commit == commit && key.path == path.String() {
			return key
		}
	}
	return fileKey{}
}
