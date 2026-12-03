package app

import (
	"context"
	"math"
	"reflect"
	"sync"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const (
	minimumRestartOrdinaryRequests = 4 // repository, PR, REST comments, GraphQL threads
	restartRequestEstimateFloor    = time.Second
)

type finalHeadCheck struct {
	observation ports.PRObservation
	err         error
	diagnostic  ConsistencyDiagnosticCode
	fatal       bool
}

// NewConsistencyCoordinator creates one invocation-level C17 coordinator.
// Inspect.Invocation and Inspect.Clock are reused unchanged for all attempts.
func NewConsistencyCoordinator(dependencies ConsistencyDependencies) (*ConsistencyCoordinator, error) {
	if nilInterface(dependencies.FinalSource) || nilInterface(dependencies.Inspect.Invocation) ||
		nilInterface(dependencies.Inspect.Clock) {
		return nil, ErrConsistencyDependencies
	}
	inspector, err := NewInspector(dependencies.Inspect)
	if err != nil {
		return nil, err
	}
	return &ConsistencyCoordinator{
		inspector:   inspector,
		finalSource: dependencies.FinalSource,
		invocation:  dependencies.Inspect.Invocation,
		clock:       dependencies.Inspect.Clock,
		cache:       newInspectCache(dependencies.Inspect.Admission),
		admission:   newInspectInvocationAdmission(),
	}, nil
}

// Inspect runs one C16 pinned attempt, the mandatory final PR and visibility
// reads, and at most one restart admitted by the same invocation budget.
func (coordinator *ConsistencyCoordinator) Inspect(ctx context.Context, target domain.Target) *FinalizedResult {
	if coordinator == nil {
		return fatalFinalizedResult(nil, nil, 0, InvocationRequestAccounting{}, time.Time{},
			ConsistencyIssueInvalidAttempt)
	}
	if !coordinator.started.CompareAndSwap(false, true) {
		return fatalFinalizedResult(nil, nil, 0, InvocationRequestAccounting{}, time.Time{},
			ConsistencyIssueInvocationAlreadyUsed)
	}
	if coordinator.inspector == nil || coordinator.finalSource == nil || coordinator.invocation == nil ||
		coordinator.clock == nil || coordinator.cache == nil || coordinator.admission == nil {
		return coordinator.fatal(nil, 0, InvocationRequestAccounting{}, time.Time{},
			ConsistencyIssueInvalidAttempt, RestartAdmissionDiagnostics{State: RestartNotRequired})
	}

	first := coordinator.inspector.inspect(ctx, target, coordinator.cache, coordinator.admission)
	firstStarted, _ := first.CaptureInterval()
	if !coordinator.validAttempt(first, target) {
		return coordinator.fatal(first, 1, coordinator.initialAccounting(first), firstStarted,
			ConsistencyIssueInvalidAttempt, RestartAdmissionDiagnostics{State: RestartNotRequired})
	}

	accounting := coordinator.initialAccounting(first)
	firstCheck := coordinator.readFinalHead(ctx, target, &accounting, 0)
	if firstCheck.fatal {
		return coordinator.fatal(first, 1, accounting, firstStarted, firstCheck.diagnostic,
			RestartAdmissionDiagnostics{State: RestartNotRequired})
	}
	publicConfirmed, visibilityDiagnostic := coordinator.readFinalVisibility(ctx, target, &accounting, 0)
	if !publicConfirmed {
		return coordinator.fatal(first, 1, accounting, firstStarted, visibilityDiagnostic,
			RestartAdmissionDiagnostics{State: RestartNotRequired})
	}
	if firstCheck.err != nil {
		return coordinator.finish(first, 1, accounting, firstStarted, ConsistencyUnverified,
			domain.UnknownObservation[domain.SHA](), time.Time{}, []ConsistencyReason{ConsistencyReasonHeadRecheckFailed},
			[]ConsistencyDiagnostic{{Code: ConsistencyIssueFinalHeadUnavailable}}, true,
			RestartAdmissionDiagnostics{State: RestartNotRequired})
	}
	if firstCheck.observation.HeadSHA() == first.PinnedHead() {
		// Equal observed heads do not rule out intermediate movement (ABA) and
		// do not create an atomic snapshot of the review threads or visibility.
		return coordinator.finish(first, 1, accounting, firstStarted, ConsistencyMatchedOnRecheck,
			domain.KnownObservation(firstCheck.observation.HeadSHA()), firstCheck.observation.ObservedAt(), nil, nil, true,
			RestartAdmissionDiagnostics{State: RestartNotRequired})
	}

	requestEstimate, durationEstimate, estimateOK := restartAdmissionEstimate(first)
	if !estimateOK {
		return coordinator.fatal(first, 1, accounting, firstStarted, ConsistencyIssueInvalidAttempt,
			RestartAdmissionDiagnostics{State: RestartNotRequired})
	}
	restartAdmission := RestartAdmissionDiagnostics{State: RestartNotAdmitted,
		EstimatedOrdinaryRequests: requestEstimate, EstimatedDuration: durationEstimate}
	if !coordinator.invocation.RestartFits(ctx, requestEstimate, durationEstimate) {
		return coordinator.finish(first, 1, accounting, firstStarted, ConsistencyChanged,
			domain.KnownObservation(firstCheck.observation.HeadSHA()), firstCheck.observation.ObservedAt(),
			[]ConsistencyReason{ConsistencyReasonHeadChanged},
			[]ConsistencyDiagnostic{{Code: ConsistencyIssueRestartNotAdmitted}}, true, restartAdmission)
	}
	if err := coordinator.invocation.BeginNextAttempt(ctx, requestEstimate, durationEstimate); err != nil {
		restartAdmission.State = RestartTransitionRefused
		return coordinator.finish(first, 1, accounting, firstStarted, ConsistencyChanged,
			domain.KnownObservation(firstCheck.observation.HeadSHA()), firstCheck.observation.ObservedAt(),
			[]ConsistencyReason{ConsistencyReasonHeadChanged},
			[]ConsistencyDiagnostic{{Code: ConsistencyIssueRestartTransitionRefused}}, true, restartAdmission)
	}

	if !first.invalidateForConsistency(ConsistencyReasonNone) {
		return coordinator.fatal(first, 1, accounting, firstStarted, ConsistencyIssueInvalidAttempt,
			RestartAdmissionDiagnostics{State: RestartTransitionRefused,
				EstimatedOrdinaryRequests: requestEstimate, EstimatedDuration: durationEstimate})
	}
	if !first.setFinalization(FinalizationChanged) {
		return coordinator.fatal(first, 1, accounting, firstStarted, ConsistencyIssueInvalidAttempt,
			RestartAdmissionDiagnostics{State: RestartTransitionRefused,
				EstimatedOrdinaryRequests: requestEstimate, EstimatedDuration: durationEstimate})
	}
	first.Release()

	restartAdmission.State = RestartPerformed
	second := coordinator.inspector.inspect(ctx, target, coordinator.cache, coordinator.admission)
	coordinator.recordAttempt(&accounting, 1, second)
	if !coordinator.validAttempt(second, target) {
		return coordinator.fatal(second, 2, accounting, firstStarted, ConsistencyIssueInvalidAttempt,
			restartAdmission)
	}
	secondCheck := coordinator.readFinalHead(ctx, target, &accounting, 1)
	if secondCheck.fatal {
		return coordinator.fatal(second, 2, accounting, firstStarted, secondCheck.diagnostic, restartAdmission)
	}
	publicConfirmed, visibilityDiagnostic = coordinator.readFinalVisibility(ctx, target, &accounting, 1)
	if !publicConfirmed {
		return coordinator.fatal(second, 2, accounting, firstStarted, visibilityDiagnostic, restartAdmission)
	}
	if secondCheck.err != nil {
		return coordinator.finish(second, 2, accounting, firstStarted, ConsistencyUnverified,
			domain.UnknownObservation[domain.SHA](), time.Time{}, []ConsistencyReason{ConsistencyReasonHeadRecheckFailed},
			[]ConsistencyDiagnostic{{Code: ConsistencyIssueFinalHeadUnavailable}}, true, restartAdmission)
	}
	if secondCheck.observation.HeadSHA() == second.PinnedHead() {
		return coordinator.finish(second, 2, accounting, firstStarted, ConsistencyMatchedOnRecheck,
			domain.KnownObservation(secondCheck.observation.HeadSHA()), secondCheck.observation.ObservedAt(), nil, nil, true,
			restartAdmission)
	}
	return coordinator.finish(second, 2, accounting, firstStarted, ConsistencyChanged,
		domain.KnownObservation(secondCheck.observation.HeadSHA()), secondCheck.observation.ObservedAt(),
		[]ConsistencyReason{ConsistencyReasonHeadChanged}, nil, true, restartAdmission)
}

func (coordinator *ConsistencyCoordinator) validAttempt(attempt *AttemptResult, target domain.Target) bool {
	if coordinator == nil || attempt == nil || !attempt.Retained() ||
		attempt.Status != AttemptComplete && attempt.Status != AttemptPartial ||
		attempt.Finalization != FinalizationPending || !sameInvocationBudget(attempt.invocation, coordinator.invocation) {
		return false
	}
	identity := attempt.Identity()
	if !identity.Valid() || identity.Visibility() != ports.VisibilityPublic ||
		!identity.Target().Valid() || !identity.Target().SameRepository(target) ||
		identity.Target().PRNumber() != target.PRNumber() || !identity.HeadSHA().Valid() {
		return false
	}
	started, finished := attempt.CaptureInterval()
	if started.IsZero() || finished.IsZero() || finished.Before(started) {
		return false
	}
	requestStart, requestEnd := attempt.RequestCounts()
	return requestStart >= 0 && requestEnd >= requestStart
}

func sameInvocationBudget(left, right InvocationBudget) bool {
	if nilInterface(left) || nilInterface(right) {
		return false
	}
	leftValue, rightValue := reflect.ValueOf(left), reflect.ValueOf(right)
	if leftValue.Type() != rightValue.Type() || !leftValue.Comparable() {
		return false
	}
	return leftValue.Interface() == rightValue.Interface()
}

func nilInterface(value any) bool {
	if value == nil {
		return true
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return reflected.IsNil()
	default:
		return false
	}
}

func restartAdmissionEstimate(attempt *AttemptResult) (int, time.Duration, bool) {
	// Use the measured first-attempt HTTP count with a four-request floor for
	// repository, PR, REST and GraphQL work. Estimate at least one second per
	// ordinary request, or twice the observed attempt duration when larger. The
	// budget separately reserves both final reads and ten seconds; admission is
	// not a guarantee because retries and content work can vary between attempts.
	if attempt == nil {
		return 0, 0, false
	}
	startCount, endCount := attempt.RequestCounts()
	if startCount < 0 || endCount < startCount {
		return 0, 0, false
	}
	ordinaryRequests := endCount - startCount
	if ordinaryRequests < minimumRestartOrdinaryRequests {
		ordinaryRequests = minimumRestartOrdinaryRequests
	}
	if ordinaryRequests <= 0 || int64(ordinaryRequests) > math.MaxInt64/int64(restartRequestEstimateFloor) {
		return 0, 0, false
	}
	estimate := time.Duration(ordinaryRequests) * restartRequestEstimateFloor
	started, finished := attempt.CaptureInterval()
	if finished.Before(started) {
		return 0, 0, false
	}
	observed := finished.Sub(started)
	if observed > time.Duration(math.MaxInt64/2) {
		observed = time.Duration(math.MaxInt64)
	} else {
		observed *= 2
	}
	if observed > estimate {
		estimate = observed
	}
	return ordinaryRequests, estimate, true
}

func (coordinator *ConsistencyCoordinator) initialAccounting(attempt *AttemptResult) InvocationRequestAccounting {
	var accounting InvocationRequestAccounting
	if attempt != nil {
		accounting.InitialRequestCount, _ = attempt.RequestCounts()
	}
	coordinator.recordAttempt(&accounting, 0, attempt)
	return accounting
}

func (coordinator *ConsistencyCoordinator) recordAttempt(accounting *InvocationRequestAccounting, index int,
	attempt *AttemptResult,
) {
	if accounting == nil || attempt == nil || index < 0 || index >= len(accounting.Attempts) {
		return
	}
	start, end := attempt.RequestCounts()
	ordinary := end - start
	if ordinary < 0 {
		ordinary = 0
	}
	accounting.Attempts[index] = AttemptRequestAccounting{
		AttemptNumber: index + 1, RequestCountAtStart: start, OrdinaryRequests: ordinary,
	}
	if accounting.Count < index+1 {
		accounting.Count = index + 1
	}
}

func (coordinator *ConsistencyCoordinator) readFinalHead(ctx context.Context, target domain.Target,
	accounting *InvocationRequestAccounting, index int,
) finalHeadCheck {
	if accounting != nil && index >= 0 && index < len(accounting.Attempts) {
		accounting.Attempts[index].FinalHeadInvocations = 1
	}
	before := coordinator.invocation.RequestCount()
	observation, err := coordinator.finalSource.GetFinalPR(ctx, target)
	after := coordinator.invocation.RequestCount()
	delta, validDelta := admittedRequestDelta(before, after)
	if accounting != nil && index >= 0 && index < len(accounting.Attempts) && validDelta {
		accounting.Attempts[index].FinalHeadRequests = delta
	}
	if !validDelta || delta > 1 {
		return finalHeadCheck{diagnostic: ConsistencyIssueFinalHeadObservationInvalid, fatal: true}
	}
	if err != nil {
		if fatalFinalHeadFailure(err) {
			return finalHeadCheck{diagnostic: ConsistencyIssueFinalHeadObservationInvalid, fatal: true}
		}
		if delta == 0 && accounting != nil && index >= 0 && index < len(accounting.Attempts) {
			accounting.Attempts[index].FinalHeadRecoverableWithoutAdmission = true
		}
		return finalHeadCheck{err: err}
	}
	if delta != 1 {
		return finalHeadCheck{diagnostic: ConsistencyIssueFinalHeadObservationInvalid, fatal: true}
	}
	if !observation.Valid() {
		return finalHeadCheck{diagnostic: ConsistencyIssueFinalHeadObservationInvalid, fatal: true}
	}
	if !observation.Target().SameRepository(target) || observation.Target().PRNumber() != target.PRNumber() {
		return finalHeadCheck{diagnostic: ConsistencyIssueFinalIdentityMismatch, fatal: true}
	}
	return finalHeadCheck{observation: observation}
}

func fatalFinalHeadFailure(err error) bool {
	kind, ok := ports.FailureKindOf(err)
	if !ok {
		return true
	}
	switch kind {
	case ports.FailureInvalidTarget, ports.FailureInvalidContext, ports.FailurePrivateRepository,
		ports.FailureUnknownVisibility, ports.FailureRepositoryIdentity, ports.FailurePullRequestIdentity,
		ports.FailureAuthenticationMissing, ports.FailureAuthenticationRejected, ports.FailureUnsafeDestination,
		ports.FailureUnsafeRedirect, ports.FailureTransportSecurity:
		return true
	default:
		return false
	}
}

func (coordinator *ConsistencyCoordinator) readFinalVisibility(ctx context.Context, target domain.Target,
	accounting *InvocationRequestAccounting, index int,
) (bool, ConsistencyDiagnosticCode) {
	if accounting != nil && index >= 0 && index < len(accounting.Attempts) {
		accounting.Attempts[index].FinalVisibilityInvocations = 1
	}
	before := coordinator.invocation.RequestCount()
	identity, err := coordinator.finalSource.GetFinalRepository(ctx, target)
	after := coordinator.invocation.RequestCount()
	delta, validDelta := admittedRequestDelta(before, after)
	if accounting != nil && index >= 0 && index < len(accounting.Attempts) && validDelta {
		accounting.Attempts[index].FinalVisibilityRequests = delta
	}
	if !validDelta || delta != 1 {
		return false, ConsistencyIssueFinalVisibilityUnavailable
	}
	if err != nil {
		return false, ConsistencyIssueFinalVisibilityUnavailable
	}
	if !identity.Valid() || !identity.ConfirmedPublic() || identity.Visibility() != ports.VisibilityPublic {
		return false, ConsistencyIssueFinalVisibilityUnavailable
	}
	if !identity.Target().SameRepository(target) {
		return false, ConsistencyIssueFinalVisibilityMismatch
	}
	return true, ""
}

func admittedRequestDelta(before, after int) (int, bool) {
	if before < 0 || after < before {
		return 0, false
	}
	return after - before, true
}

func (coordinator *ConsistencyCoordinator) finish(attempt *AttemptResult, attemptCount int,
	accounting InvocationRequestAccounting, captureStarted time.Time, consistency HeadConsistency,
	rechecked domain.Observation[domain.SHA], observedAt time.Time, reasons []ConsistencyReason,
	diagnostics []ConsistencyDiagnostic, publicConfirmed bool, restart RestartAdmissionDiagnostics,
) *FinalizedResult {
	if attempt == nil || attemptCount < 1 || attemptCount > 2 || !publicConfirmed {
		return coordinator.fatal(attempt, attemptCount, accounting, captureStarted, ConsistencyIssueInvalidAttempt, restart)
	}
	if len(reasons) > 0 {
		if len(reasons) != 1 || !reasons[0].Valid() || !attempt.invalidateForConsistency(reasons[0]) {
			return coordinator.fatal(attempt, attemptCount, accounting, captureStarted, ConsistencyIssueInvalidAttempt, restart)
		}
	}
	finalization, valid := finalizationFor(consistency)
	if !valid || !attempt.setFinalization(finalization) {
		return coordinator.fatal(attempt, attemptCount, accounting, captureStarted, ConsistencyIssueInvalidAttempt, restart)
	}
	if captureStarted.IsZero() {
		captureStarted, _ = attempt.CaptureInterval()
	}
	captureFinished := coordinator.clock.Now()
	accounting.Count = attemptCount
	accounting.Total = coordinator.invocation.RequestCount()
	cache := coordinator.cache
	coordinator.cache = nil
	result := &FinalizedResult{
		mu: &sync.RWMutex{}, attempt: attempt, cache: cache, status: attempt.Status,
		finalization: finalization, consistency: consistency, recheckedHead: rechecked,
		finalHeadObservedAt: observedAt, publicConfirmed: publicConfirmed, attemptCount: attemptCount,
		restartPerformed: restart.State == RestartPerformed, restartAdmission: restart,
		globalReasons: append([]ConsistencyReason(nil), reasons...), diagnostics: append([]ConsistencyDiagnostic(nil), diagnostics...),
		requests: accounting, captureStartedAt: captureStarted, captureFinishedAt: captureFinished,
		release: &finalizedReleaseState{},
	}
	if !result.validateAndCachePublication() {
		result.Release()
		return coordinator.fatal(nil, attemptCount, accounting, captureStarted, ConsistencyIssueInvalidAttempt, restart)
	}
	return result
}

func finalizationFor(consistency HeadConsistency) (AttemptFinalization, bool) {
	switch consistency {
	case ConsistencyMatchedOnRecheck:
		return FinalizationMatchedOnRecheck, true
	case ConsistencyChanged:
		return FinalizationChanged, true
	case ConsistencyUnverified:
		return FinalizationUnverified, true
	default:
		return FinalizationUnknown, false
	}
}

func (coordinator *ConsistencyCoordinator) fatal(attempt *AttemptResult, attemptCount int,
	accounting InvocationRequestAccounting, captureStarted time.Time, diagnostic ConsistencyDiagnosticCode,
	restart RestartAdmissionDiagnostics,
) *FinalizedResult {
	if attempt != nil {
		attempt.setFatalFinalization()
		attempt.finalizeFatal()
		attempt.Release()
	}
	cache := (*inspectCache)(nil)
	var finished time.Time
	if coordinator != nil {
		cache = coordinator.cache
		coordinator.cache = nil
		if coordinator.invocation != nil {
			accounting.Total = coordinator.invocation.RequestCount()
		}
		if coordinator.clock != nil {
			finished = coordinator.clock.Now()
		}
	}
	if cache != nil {
		cache.Release()
	}
	if attemptCount < 0 {
		attemptCount = 0
	}
	if attemptCount > 2 {
		attemptCount = 2
	}
	accounting.Count = attemptCount
	return &FinalizedResult{
		mu: &sync.RWMutex{}, status: AttemptFatal, finalization: FinalizationFatal,
		attemptCount: attemptCount, restartAdmission: restart, requests: accounting,
		diagnostics:      []ConsistencyDiagnostic{{Code: diagnostic}},
		captureStartedAt: captureStarted, captureFinishedAt: finished,
		release: &finalizedReleaseState{},
	}
}

func fatalFinalizedResult(attempt *AttemptResult, cache *inspectCache, attemptCount int,
	accounting InvocationRequestAccounting, captureStarted time.Time, diagnostic ConsistencyDiagnosticCode,
) *FinalizedResult {
	if attempt != nil {
		attempt.setFatalFinalization()
		attempt.finalizeFatal()
		attempt.Release()
	}
	if cache != nil {
		cache.Release()
	}
	return &FinalizedResult{mu: &sync.RWMutex{}, status: AttemptFatal, finalization: FinalizationFatal,
		attemptCount: attemptCount, requests: accounting,
		diagnostics: []ConsistencyDiagnostic{{Code: diagnostic}}, captureStartedAt: captureStarted,
		release: &finalizedReleaseState{}}
}
