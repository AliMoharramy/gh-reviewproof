package app

import (
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

var ErrConsistencyDependencies = errors.New("consistency dependencies are incomplete")

// ConsistencyDependencies gathers the existing C16 inspect ports with the
// accepted final-read port. Invocation and Clock are explicit members of
// Inspect so one budget and one clock govern both attempts and finalization.
type ConsistencyDependencies struct {
	Inspect     InspectDependencies
	FinalSource ports.PRFinalSource
}

type ConsistencyCoordinator struct {
	inspector   *Inspector
	finalSource ports.PRFinalSource
	invocation  InvocationBudget
	clock       InspectClock
	cache       *inspectCache
	admission   *inspectInvocationAdmission
	started     atomic.Bool
}

type HeadConsistency string

const (
	ConsistencyUnknown          HeadConsistency = ""
	ConsistencyMatchedOnRecheck HeadConsistency = "matched_on_recheck"
	ConsistencyChanged          HeadConsistency = "changed"
	ConsistencyUnverified       HeadConsistency = "unverified"
)

type ConsistencyReason string

const (
	ConsistencyReasonNone              ConsistencyReason = ""
	ConsistencyReasonHeadChanged       ConsistencyReason = "head_changed"
	ConsistencyReasonHeadRecheckFailed ConsistencyReason = "head_recheck_failed"
)

func (reason ConsistencyReason) Valid() bool {
	return reason == ConsistencyReasonHeadChanged || reason == ConsistencyReasonHeadRecheckFailed
}

type RestartAdmissionState string

const (
	RestartNotRequired       RestartAdmissionState = "not_required"
	RestartNotAdmitted       RestartAdmissionState = "not_admitted"
	RestartTransitionRefused RestartAdmissionState = "transition_refused"
	RestartPerformed         RestartAdmissionState = "performed"
)

// RestartAdmissionDiagnostics contains only bounded estimates and fixed
// lifecycle categories; it never retains an upstream error string.
type RestartAdmissionDiagnostics struct {
	State                     RestartAdmissionState
	EstimatedOrdinaryRequests int
	EstimatedDuration         time.Duration
}

type ConsistencyDiagnosticCode string

const (
	ConsistencyIssueInvalidAttempt              ConsistencyDiagnosticCode = "invalid_attempt"
	ConsistencyIssueFinalHeadUnavailable        ConsistencyDiagnosticCode = "final_head_unavailable"
	ConsistencyIssueFinalHeadObservationInvalid ConsistencyDiagnosticCode = "final_head_observation_invalid"
	ConsistencyIssueFinalIdentityMismatch       ConsistencyDiagnosticCode = "final_identity_mismatch"
	ConsistencyIssueFinalVisibilityUnavailable  ConsistencyDiagnosticCode = "final_visibility_unavailable"
	ConsistencyIssueFinalVisibilityMismatch     ConsistencyDiagnosticCode = "final_visibility_mismatch"
	ConsistencyIssueRestartNotAdmitted          ConsistencyDiagnosticCode = "restart_not_admitted"
	ConsistencyIssueRestartTransitionRefused    ConsistencyDiagnosticCode = "restart_transition_refused"
	ConsistencyIssueInvocationAlreadyUsed       ConsistencyDiagnosticCode = "invocation_already_used"
)

type ConsistencyDiagnostic struct {
	Code ConsistencyDiagnosticCode
}

type AttemptRequestAccounting struct {
	AttemptNumber                        int
	RequestCountAtStart                  int
	OrdinaryRequests                     int
	FinalHeadInvocations                 int
	FinalHeadRequests                    int
	FinalHeadRecoverableWithoutAdmission bool
	FinalVisibilityInvocations           int
	FinalVisibilityRequests              int
}

type InvocationRequestAccounting struct {
	Attempts            [2]AttemptRequestAccounting
	Count               int
	InitialRequestCount int
	Total               int
}

type finalizedReleaseState struct {
	once     sync.Once
	released atomic.Bool
}

// FinalizedResult owns the retained C16 attempt and the cross-attempt immutable
// file cache. The invocation budget remains borrowed and must outlive cache and
// result release. It exposes read-only snapshots and generation-checked record
// handles, never the mutable AttemptResult owner.
type FinalizedResult struct {
	mu *sync.RWMutex

	attempt             *AttemptResult
	cache               *inspectCache
	status              AttemptOutcome
	finalization        AttemptFinalization
	consistency         HeadConsistency
	recheckedHead       domain.Observation[domain.SHA]
	finalHeadObservedAt time.Time
	publicConfirmed     bool
	attemptCount        int
	restartPerformed    bool
	restartAdmission    RestartAdmissionDiagnostics
	globalReasons       []ConsistencyReason
	diagnostics         []ConsistencyDiagnostic
	requests            InvocationRequestAccounting
	captureStartedAt    time.Time
	captureFinishedAt   time.Time
	validated           bool
	release             *finalizedReleaseState
}

func (result *FinalizedResult) mutex() *sync.RWMutex {
	if result != nil && result.mu != nil {
		return result.mu
	}
	return &sync.RWMutex{}
}

// Reportable is true only after a complete finalization with a confirmed
// public repository and a validator-compatible head observation.
func (result *FinalizedResult) Reportable() bool {
	if result == nil || result.release == nil || result.release.released.Load() {
		return false
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.validated && !result.release.released.Load()
}

func (result *FinalizedResult) validateAndCachePublication() bool {
	if result == nil || result.release == nil || result.release.released.Load() {
		return false
	}
	result.mutex().Lock()
	defer result.mutex().Unlock()
	result.validated = result.validForPublicationLocked()
	return result.validated
}

func (result *FinalizedResult) validForPublicationLocked() bool {
	if result.attempt == nil || !result.attempt.Retained() || !result.publicConfirmed ||
		result.finalization == FinalizationPending || result.finalization == FinalizationUnknown ||
		result.finalization == FinalizationFatal || result.status == AttemptFatal ||
		result.status != AttemptComplete && result.status != AttemptPartial {
		return false
	}
	identity := result.attempt.Identity()
	if !identity.Valid() || identity.Visibility() != ports.VisibilityPublic || !identity.HeadSHA().Valid() {
		return false
	}
	switch result.consistency {
	case ConsistencyMatchedOnRecheck:
		return result.finalization == FinalizationMatchedOnRecheck && result.recheckedHead.Known() &&
			result.recheckedHead.Value.Valid() && result.recheckedHead.Value == identity.HeadSHA() &&
			!result.finalHeadObservedAt.IsZero() && len(result.globalReasons) == 0 && result.finalReadAccountingValid()
	case ConsistencyChanged:
		return result.finalization == FinalizationChanged && result.status == AttemptPartial && result.recheckedHead.Known() &&
			result.recheckedHead.Value.Valid() && result.recheckedHead.Value != identity.HeadSHA() &&
			!result.finalHeadObservedAt.IsZero() && hasConsistencyReason(result.globalReasons, ConsistencyReasonHeadChanged) &&
			result.recordsHaveReason(ConsistencyReasonHeadChanged) && result.finalReadAccountingValid()
	case ConsistencyUnverified:
		return result.finalization == FinalizationUnverified && result.status == AttemptPartial && !result.recheckedHead.Known() &&
			result.finalHeadObservedAt.IsZero() && hasConsistencyReason(result.globalReasons, ConsistencyReasonHeadRecheckFailed) &&
			result.recordsHaveReason(ConsistencyReasonHeadRecheckFailed) && result.finalReadAccountingValid()
	default:
		return false
	}
}

func (result *FinalizedResult) finalReadAccountingValid() bool {
	if result.attemptCount < 1 || result.attemptCount > 2 || result.requests.Count != result.attemptCount ||
		result.requests.InitialRequestCount < 0 || result.requests.Total < result.requests.InitialRequestCount ||
		result.requests.Total > MaximumInvocationHTTPRequests {
		return false
	}
	maximumInt := int(^uint(0) >> 1)
	expectedRequestStart := result.requests.InitialRequestCount
	for index := 0; index < result.attemptCount; index++ {
		attempt := result.requests.Attempts[index]
		if attempt.AttemptNumber != index+1 || attempt.RequestCountAtStart != expectedRequestStart ||
			attempt.OrdinaryRequests < 0 || attempt.FinalHeadInvocations != 1 ||
			attempt.FinalVisibilityInvocations != 1 || attempt.FinalVisibilityRequests != 1 ||
			attempt.FinalHeadRequests < 0 || attempt.FinalHeadRequests > 1 ||
			attempt.FinalHeadRequests == 0 && (!attempt.FinalHeadRecoverableWithoutAdmission ||
				result.consistency != ConsistencyUnverified) ||
			attempt.FinalHeadRequests == 1 && attempt.FinalHeadRecoverableWithoutAdmission ||
			attempt.OrdinaryRequests > maximumInt-attempt.RequestCountAtStart {
			return false
		}
		ordinaryEnd := attempt.RequestCountAtStart + attempt.OrdinaryRequests
		if ordinaryEnd > maximumInt-attempt.FinalHeadRequests {
			return false
		}
		headEnd := ordinaryEnd + attempt.FinalHeadRequests
		if headEnd > maximumInt-attempt.FinalVisibilityRequests {
			return false
		}
		expectedRequestStart = headEnd + attempt.FinalVisibilityRequests
		if expectedRequestStart > MaximumInvocationHTTPRequests {
			return false
		}
	}
	for index := result.attemptCount; index < len(result.requests.Attempts); index++ {
		if result.requests.Attempts[index] != (AttemptRequestAccounting{}) {
			return false
		}
	}
	return result.requests.Total == expectedRequestStart
}

func (result *FinalizedResult) recordsHaveReason(reason ConsistencyReason) bool {
	if result.attempt == nil {
		return false
	}
	for index := 0; index < result.attempt.RecordCount(); index++ {
		record, ok := result.attempt.RecordAt(index)
		if !ok || !hasConsistencyReason(record.ConsistencyReasons(), reason) {
			return false
		}
	}
	return true
}

func hasConsistencyReason(reasons []ConsistencyReason, want ConsistencyReason) bool {
	for _, reason := range reasons {
		if reason == want {
			return true
		}
	}
	return false
}

func (result *FinalizedResult) Outcome() AttemptOutcome {
	if !result.Reportable() {
		return AttemptFatal
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.status
}

func (result *FinalizedResult) Finalization() AttemptFinalization {
	if result == nil || result.release == nil || result.release.released.Load() {
		return FinalizationUnknown
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.finalization
}

func (result *FinalizedResult) HeadConsistency() HeadConsistency {
	if !result.Reportable() {
		return ConsistencyUnknown
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.consistency
}

func (result *FinalizedResult) Identity() ports.PRIdentity {
	if !result.Reportable() {
		return ports.PRIdentity{}
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.attempt.Identity()
}

func (result *FinalizedResult) PinnedHead() domain.SHA {
	if !result.Reportable() {
		return domain.SHA{}
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.attempt.PinnedHead()
}

func (result *FinalizedResult) CollectionSummary() ReviewCollectionSummary {
	if !result.Reportable() {
		return ReviewCollectionSummary{}
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.attempt.CollectionSummary()
}

func (result *FinalizedResult) ReconciliationCounts() Counts {
	if !result.Reportable() {
		return Counts{}
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.attempt.ReconciliationCounts()
}

func (result *FinalizedResult) ReconciliationIssues() []Issue {
	if !result.Reportable() {
		return nil
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.attempt.ReconciliationIssues()
}

func (result *FinalizedResult) InspectionDiagnostics() []InspectDiagnostic {
	if !result.Reportable() {
		return nil
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.attempt.Diagnostics()
}

func (result *FinalizedResult) RecheckedHead() domain.Observation[domain.SHA] {
	if !result.Reportable() {
		return domain.UnknownObservation[domain.SHA]()
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.recheckedHead
}

func (result *FinalizedResult) FinalHeadObservedAt() time.Time {
	if !result.Reportable() {
		return time.Time{}
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.finalHeadObservedAt
}

func (result *FinalizedResult) FinalPublicVisibilityConfirmed() bool {
	return result.Reportable()
}

func (result *FinalizedResult) AttemptCount() int {
	if result == nil || result.release == nil || result.release.released.Load() {
		return 0
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.attemptCount
}

func (result *FinalizedResult) RestartPerformed() bool {
	if result == nil || result.release == nil || result.release.released.Load() {
		return false
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.restartPerformed
}

func (result *FinalizedResult) RestartAdmission() RestartAdmissionDiagnostics {
	if result == nil || result.release == nil || result.release.released.Load() {
		return RestartAdmissionDiagnostics{}
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.restartAdmission
}

func (result *FinalizedResult) GlobalConsistencyReasons() []ConsistencyReason {
	if !result.Reportable() {
		return nil
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return append([]ConsistencyReason(nil), result.globalReasons...)
}

func (result *FinalizedResult) RecordCount() int {
	if !result.Reportable() {
		return 0
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.attempt.RecordCount()
}

func (result *FinalizedResult) RecordAt(index int) (AttemptRecord, bool) {
	if !result.Reportable() {
		return AttemptRecord{}, false
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.attempt.RecordAt(index)
}

func (result *FinalizedResult) RecordConsistencyReasons(index int) []ConsistencyReason {
	record, ok := result.RecordAt(index)
	if !ok {
		return nil
	}
	return record.ConsistencyReasons()
}

func (result *FinalizedResult) InvocationRequests() InvocationRequestAccounting {
	if result == nil || result.release == nil || result.release.released.Load() {
		return InvocationRequestAccounting{}
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.requests
}

func (result *FinalizedResult) CaptureInterval() (time.Time, time.Time) {
	if !result.Reportable() {
		return time.Time{}, time.Time{}
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return result.captureStartedAt, result.captureFinishedAt
}

func (result *FinalizedResult) Diagnostics() []ConsistencyDiagnostic {
	if result == nil || result.release == nil || result.release.released.Load() {
		return nil
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return append([]ConsistencyDiagnostic(nil), result.diagnostics...)
}

// Release drops the retained attempt before the shared file-version cache.
// Callers release only after report consumption; C19 then releases the original
// invocation budget and its provider cache after this owner is released.
func (result *FinalizedResult) Release() {
	if result == nil || result.release == nil {
		return
	}
	result.release.once.Do(func() {
		result.mutex().Lock()
		attempt, cache := result.attempt, result.cache
		result.attempt, result.cache = nil, nil
		clear(result.globalReasons)
		result.globalReasons = nil
		clear(result.diagnostics)
		result.diagnostics = nil
		result.recheckedHead = domain.UnknownObservation[domain.SHA]()
		result.finalHeadObservedAt = time.Time{}
		result.publicConfirmed = false
		result.status = AttemptFatal
		result.finalization = FinalizationFatal
		result.consistency = ConsistencyUnknown
		result.attemptCount = 0
		result.restartPerformed = false
		result.restartAdmission = RestartAdmissionDiagnostics{}
		result.requests = InvocationRequestAccounting{}
		result.captureStartedAt = time.Time{}
		result.captureFinishedAt = time.Time{}
		result.validated = false
		result.mu.Unlock()
		if attempt != nil {
			attempt.Release()
		}
		if cache != nil {
			cache.Release()
		}
		result.release.released.Store(true)
	})
}

func (result *FinalizedResult) String() string   { return "FinalizedResult(<inspection data omitted>)" }
func (result *FinalizedResult) GoString() string { return result.String() }
func (result *FinalizedResult) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, result.String())
}

func (diagnostic ConsistencyDiagnostic) String() string {
	return string(diagnostic.Code)
}

func (diagnostic ConsistencyDiagnostic) GoString() string { return diagnostic.String() }
func (diagnostic ConsistencyDiagnostic) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, diagnostic.String())
}
