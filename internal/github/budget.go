package github

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const (
	invocationLimit      = 60 * time.Second
	requestLimit         = 10 * time.Second
	requestCountLimit    = 150
	finalRequestReserve  = 2
	finalTimeReserve     = 10 * time.Second
	retainedPayloadLimit = int64(32 << 20)
	ordinaryRequestLimit = requestCountLimit - finalRequestReserve
)

// RequestDiagnostic retains only fixed operation names, safe error classes,
// status codes, retry counts and request latency.
type RequestDiagnostic struct {
	Operation  Operation
	StatusCode int
	Retries    int
	Latency    time.Duration
	ErrorClass ErrorClass
}

// InvocationBudget is shared by all clients and adapters in one invocation.
// The supplied deadline is absolute and is never renewed by a retry.
type InvocationBudget struct {
	mu                   sync.Mutex
	deadline             time.Time
	closed               bool
	requests             int
	inFlight             int
	activeOperations     int
	restarted            bool
	finalizationRequests map[Operation]bool
	diagnostics          []RequestDiagnostic
	retained             *PayloadBudget
	commentAdmission     ports.ReviewCommentAdmission
	threadAdmission      ports.ReviewThreadAdmission
	immutableCache       *immutableObjectCache
	now                  func() time.Time
}

// NewInvocationBudget preserves an earlier supplied deadline and caps later
// deadlines at sixty seconds from construction. Callers that start work before
// authentication should pass that original invocation deadline here.
func NewInvocationBudget(deadline time.Time) (*InvocationBudget, error) {
	now := time.Now()
	if deadline.IsZero() || !deadline.After(now) {
		return nil, transportError(ErrorDeadline, OperationBudget, 0, 0)
	}
	maximum := now.Add(invocationLimit)
	if deadline.After(maximum) {
		deadline = maximum
	}
	return &InvocationBudget{
		deadline:             deadline,
		finalizationRequests: make(map[Operation]bool, finalRequestReserve),
		diagnostics:          make([]RequestDiagnostic, 0, requestCountLimit),
		retained:             NewPayloadBudget(),
		commentAdmission:     ports.NewReviewCommentAdmission(),
		threadAdmission:      ports.NewReviewThreadAdmission(),
		now:                  time.Now,
	}, nil
}

// Deadline returns the immutable overall deadline for this invocation.
func (budget *InvocationBudget) Deadline() time.Time {
	if budget == nil {
		return time.Time{}
	}
	return budget.deadline
}

// RequestCount returns the number of admitted outbound attempts, including
// failed exchanges and retries.
func (budget *InvocationBudget) RequestCount() int {
	if budget == nil {
		return 0
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	return budget.requests
}

// Diagnostics returns a copy of sanitized per-attempt operational evidence.
func (budget *InvocationBudget) Diagnostics() []RequestDiagnostic {
	if budget == nil {
		return nil
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	return append([]RequestDiagnostic(nil), budget.diagnostics...)
}

// RetainedPayloads exposes the invocation's shared retained-payload counter
// so later provider and cache owners can reserve and release their byte share.
func (budget *InvocationBudget) RetainedPayloads() *PayloadBudget {
	if budget == nil {
		return nil
	}
	return budget.retained
}

// ReviewCommentAdmission returns the invocation-wide monotonic comment quota.
// It is separate from request count and retained-payload leases, and survives
// BeginNextAttempt so retries cannot reset admitted acquisition work.
func (budget *InvocationBudget) ReviewCommentAdmission() ports.ReviewCommentAdmission {
	if budget == nil {
		return nil
	}
	return budget.commentAdmission
}

// ReviewThreadAdmission returns the separate invocation-wide monotonic quota
// for raw GraphQL thread nodes. It survives retries and collection release.
func (budget *InvocationBudget) ReviewThreadAdmission() ports.ReviewThreadAdmission {
	if budget == nil {
		return nil
	}
	return budget.threadAdmission
}

// Release ends this invocation and releases its immutable object cache. The
// composition owner must call it after joining acquisition workers and
// releasing their FileVersion owners. It is safe to call more than once.
// BeginNextAttempt deliberately leaves the cache open so validated immutable
// objects remain reusable across C17's future restart seam.
func (budget *InvocationBudget) Release() {
	if budget == nil {
		return
	}
	budget.mu.Lock()
	budget.closed = true
	cache := budget.immutableCache
	budget.mu.Unlock()
	if cache != nil {
		cache.release()
	}
}

func (budget *InvocationBudget) cacheForInvocation() (*immutableObjectCache, bool) {
	if budget == nil {
		return nil, false
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if budget.closed {
		return nil, false
	}
	if budget.immutableCache == nil {
		cache, available := newImmutableObjectCache(budget)
		if !available {
			return nil, true
		}
		budget.immutableCache = cache
	}
	return budget.immutableCache, true
}

func (budget *InvocationBudget) isClosed() bool {
	if budget == nil {
		return true
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	return budget.closed
}

// RestartFits reports whether a new ordinary acquisition of the supplied
// minimum size can fit while preserving both finalization reservations.
func (budget *InvocationBudget) RestartFits(ctx context.Context, ordinaryRequests int, estimatedDuration time.Duration) bool {
	if budget == nil || ctx == nil || ctx.Err() != nil || ordinaryRequests < 0 || estimatedDuration < 0 {
		return false
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if budget.closed || budget.restarted || budget.inFlight != 0 || budget.activeOperations != 0 || ordinaryRequests > ordinaryRequestLimit ||
		budget.requests > requestCountLimit-finalRequestReserve-ordinaryRequests {
		return false
	}
	now := budget.currentTime()
	deadline := earliestDeadline(budget.deadline, ctx)
	remaining := deadline.Sub(now)
	if remaining <= finalTimeReserve {
		return false
	}
	return estimatedDuration <= remaining-finalTimeReserve
}

// BeginNextAttempt atomically reserves room for a future attempt's ordinary
// acquisition and its two required final reads. It preserves the invocation
// deadline, total request count and retained-payload budget; only the per-
// attempt final-read markers are refreshed. The transition is deliberately
// narrow and does not implement restart orchestration.
// Future C17 orchestration must join all of its workers before calling this
// method; the budget can only track logical operations that entered execute.
func (budget *InvocationBudget) BeginNextAttempt(ctx context.Context, ordinaryRequests int, estimatedDuration time.Duration) error {
	if budget == nil || ctx == nil || ordinaryRequests < 0 || estimatedDuration < 0 {
		return transportError(ErrorInvalidInput, OperationBudget, 0, 0)
	}
	if class := contextErrorClass(ctx.Err()); class != "" {
		return transportError(class, OperationBudget, 0, 0)
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if budget.closed || budget.restarted || budget.inFlight != 0 || budget.activeOperations != 0 || ordinaryRequests > ordinaryRequestLimit ||
		budget.requests > requestCountLimit-finalRequestReserve-ordinaryRequests {
		return transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	now := budget.currentTime()
	deadline := earliestDeadline(budget.deadline, ctx)
	remaining := deadline.Sub(now)
	if remaining <= finalTimeReserve || estimatedDuration > remaining-finalTimeReserve {
		return transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	if class := contextErrorClass(ctx.Err()); class != "" {
		return transportError(class, OperationBudget, 0, 0)
	}
	budget.restarted = true
	budget.finalizationRequests = make(map[Operation]bool, finalRequestReserve)
	return nil
}

// logicalOperation keeps attempt-transition ownership from transport entry
// through all exchanges, retry waits, response cleanup and the final return.
type logicalOperation struct {
	budget     *InvocationBudget
	releaseOne *sync.Once
}

func (budget *InvocationBudget) beginOperation(ctx context.Context, operation Operation) (logicalOperation, error) {
	if budget == nil || ctx == nil {
		return logicalOperation{}, transportError(ErrorInvalidInput, operation, 0, 0)
	}
	if !validOperation(operation) {
		return logicalOperation{}, transportError(ErrorUnsafeDestination, operation, 0, 0)
	}
	if class := contextErrorClass(ctx.Err()); class != "" {
		return logicalOperation{}, transportError(class, operation, 0, 0)
	}
	budget.mu.Lock()
	if budget.closed {
		budget.mu.Unlock()
		return logicalOperation{}, transportError(ErrorResourceLimit, operation, 0, 0)
	}
	if class := contextErrorClass(ctx.Err()); class != "" {
		budget.mu.Unlock()
		return logicalOperation{}, transportError(class, operation, 0, 0)
	}
	budget.activeOperations++
	budget.mu.Unlock()
	return logicalOperation{budget: budget, releaseOne: &sync.Once{}}, nil
}

func (operation logicalOperation) release() {
	if operation.budget == nil || operation.releaseOne == nil {
		return
	}
	operation.releaseOne.Do(func() {
		operation.budget.mu.Lock()
		if operation.budget.activeOperations > 0 {
			operation.budget.activeOperations--
		}
		operation.budget.mu.Unlock()
	})
}

type requestAdmission struct {
	ctx        context.Context
	cancel     context.CancelFunc
	budget     *InvocationBudget
	releaseOne *sync.Once
}

func (admission requestAdmission) release() {
	if admission.releaseOne == nil {
		if admission.cancel != nil {
			admission.cancel()
		}
		return
	}
	admission.releaseOne.Do(func() {
		if admission.cancel != nil {
			admission.cancel()
		}
		if admission.budget != nil {
			admission.budget.mu.Lock()
			if admission.budget.inFlight > 0 {
				admission.budget.inFlight--
			}
			admission.budget.mu.Unlock()
		}
	})
}

func (budget *InvocationBudget) admit(ctx context.Context, operation Operation, finalization, retry bool) (requestAdmission, error) {
	if budget == nil || ctx == nil || !validOperation(operation) {
		return requestAdmission{}, transportError(ErrorInvalidInput, operation, 0, 0)
	}
	if finalization && operation != OperationRepository && operation != OperationPullRequest {
		return requestAdmission{}, transportError(ErrorUnsafeDestination, operation, 0, 0)
	}
	if class := contextErrorClass(ctx.Err()); class != "" {
		return requestAdmission{}, transportError(class, operation, 0, 0)
	}

	budget.mu.Lock()
	now := budget.currentTime()
	if budget.closed {
		budget.mu.Unlock()
		return requestAdmission{}, transportError(ErrorResourceLimit, operation, 0, 0)
	}
	sharedDeadline := earliestDeadline(budget.deadline, ctx)
	if !sharedDeadline.After(now) {
		budget.mu.Unlock()
		return requestAdmission{}, transportError(ErrorDeadline, operation, 0, 0)
	}
	if budget.requests >= requestCountLimit {
		budget.mu.Unlock()
		return requestAdmission{}, transportError(ErrorResourceLimit, operation, 0, 0)
	}
	if finalization {
		// Each required final read is one shot. Retrying one could consume the
		// other operation's protected slot, so finalization retries are disabled.
		if retry || budget.finalizationRequests[operation] {
			budget.mu.Unlock()
			return requestAdmission{}, transportError(ErrorResourceLimit, operation, 0, 0)
		}
		budget.finalizationRequests[operation] = true
	} else if budget.requests >= ordinaryRequestLimit {
		budget.mu.Unlock()
		return requestAdmission{}, transportError(ErrorResourceLimit, operation, 0, 0)
	}
	deadline := minTime(sharedDeadline, now.Add(requestLimit))
	if !finalization {
		ordinaryDeadline := sharedDeadline.Add(-finalTimeReserve)
		if !ordinaryDeadline.After(now) {
			budget.mu.Unlock()
			return requestAdmission{}, transportError(ErrorResourceLimit, operation, 0, 0)
		}
		deadline = minTime(deadline, ordinaryDeadline)
	}
	budget.requests++
	budget.inFlight++
	budget.mu.Unlock()

	attemptCtx, cancel := context.WithDeadline(ctx, deadline)
	if class := contextErrorClass(attemptCtx.Err()); class != "" {
		cancel()
		budget.mu.Lock()
		budget.inFlight--
		budget.mu.Unlock()
		return requestAdmission{}, transportError(class, operation, 0, 0)
	}
	return requestAdmission{ctx: attemptCtx, cancel: cancel, budget: budget, releaseOne: &sync.Once{}}, nil
}

func (budget *InvocationBudget) retryWindow(ctx context.Context, operation Operation, finalization bool, delay time.Duration) (time.Time, bool, ErrorClass) {
	if budget == nil || ctx == nil || delay < 0 || !validOperation(operation) {
		return time.Time{}, false, ErrorInvalidInput
	}
	if class := contextErrorClass(ctx.Err()); class != "" {
		return time.Time{}, false, class
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if budget.requests >= requestCountLimit {
		return time.Time{}, false, ErrorResourceLimit
	}
	now := budget.currentTime()
	deadline := earliestDeadline(budget.deadline, ctx)
	if !finalization {
		if budget.requests >= ordinaryRequestLimit {
			return time.Time{}, false, ErrorResourceLimit
		}
		deadline = deadline.Add(-finalTimeReserve)
	} else {
		if operation != OperationRepository && operation != OperationPullRequest {
			return time.Time{}, false, ErrorUnsafeDestination
		}
		return time.Time{}, false, ErrorResourceLimit
	}
	remaining := deadline.Sub(now)
	if remaining <= 0 || delay >= remaining || requestLimit > remaining-delay {
		return time.Time{}, false, ErrorResourceLimit
	}
	return deadline, true, ""
}

func (budget *InvocationBudget) record(diagnostic RequestDiagnostic) {
	if budget == nil {
		return
	}
	if diagnostic.Latency < 0 {
		diagnostic.Latency = 0
	}
	diagnostic = normalizeDiagnostic(diagnostic)
	budget.mu.Lock()
	if len(budget.diagnostics) < requestCountLimit {
		budget.diagnostics = append(budget.diagnostics, diagnostic)
	}
	budget.mu.Unlock()
}

func (budget *InvocationBudget) currentTime() time.Time {
	if budget.now != nil {
		return budget.now()
	}
	return time.Now()
}

func earliestDeadline(shared time.Time, ctx context.Context) time.Time {
	if deadline, ok := ctx.Deadline(); ok {
		return minTime(shared, deadline)
	}
	return shared
}

func minTime(first, second time.Time) time.Time {
	if second.Before(first) {
		return second
	}
	return first
}

func contextErrorClass(err error) ErrorClass {
	switch err {
	case context.Canceled:
		return ErrorCanceled
	case context.DeadlineExceeded:
		return ErrorDeadline
	default:
		return ""
	}
}

func validOperation(operation Operation) bool {
	switch operation {
	case OperationRepository, OperationPullRequest, OperationReviewComments, OperationCompare,
		OperationContents, OperationCommit, OperationTree, OperationBlob,
		OperationReviewThreads, OperationThreadComments:
		return true
	default:
		return false
	}
}

// PayloadBudget accounts for bytes retained across an entire invocation.
type PayloadBudget struct {
	mu   sync.Mutex
	used int64
	peak int64
}

// NewPayloadBudget creates a standalone 32 MiB retained-payload counter.
func NewPayloadBudget() *PayloadBudget { return &PayloadBudget{} }

// Used returns the number of bytes currently reserved by live leases.
func (budget *PayloadBudget) Used() int64 {
	if budget == nil {
		return 0
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	return budget.used
}

// PeakUsed returns the high-water mark of admitted retained-payload bytes for
// bounded offline diagnostics. It is not a process heap or RSS measurement.
func (budget *PayloadBudget) PeakUsed() int64 {
	if budget == nil {
		return 0
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	return budget.peak
}

// Reserve atomically accounts for size bytes before the caller allocates or
// retains them. Each successful reservation has one idempotently releasable
// owner.
func (budget *PayloadBudget) Reserve(size int64) (*PayloadLease, error) {
	if budget == nil || size < 0 || size > retainedPayloadLimit {
		return nil, transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if size > retainedPayloadLimit-budget.used {
		return nil, transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	budget.used += size
	if budget.used > budget.peak {
		budget.peak = budget.used
	}
	return &PayloadLease{state: &payloadLeaseState{budget: budget, size: size}}, nil
}

// PayloadLease is an ownership token for retained bytes. Grow reserves
// additional capacity before retention; Release is safe to call more than once.
type PayloadLease struct{ state *payloadLeaseState }

type payloadLeaseState struct {
	mu       sync.Mutex
	budget   *PayloadBudget
	size     int64
	released bool
	invalid  bool
}

// Grow atomically reserves more bytes for this owner before it retains them.
func (lease *PayloadLease) Grow(size int64) error {
	if lease == nil || lease.state == nil || size < 0 {
		return transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	state := lease.state
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.released || state.invalid || state.budget == nil {
		return transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	if size == 0 {
		return nil
	}
	state.budget.mu.Lock()
	defer state.budget.mu.Unlock()
	if state.size > state.budget.used {
		state.invalid = true
		return transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	if size > retainedPayloadLimit-state.budget.used || size > math.MaxInt64-state.size {
		return transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	state.budget.used += size
	state.size += size
	if state.budget.used > state.budget.peak {
		state.budget.peak = state.budget.used
	}
	return nil
}

// shrink releases bytes after the owner has stopped retaining the corresponding
// allocation. A mismatch invalidates the token and fails closed without
// changing the shared counter.
func (lease *PayloadLease) shrink(size int64) error {
	if lease == nil || lease.state == nil || size < 0 {
		return transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	state := lease.state
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.released || state.invalid || state.budget == nil || size > state.size {
		state.invalid = true
		return transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	state.budget.mu.Lock()
	defer state.budget.mu.Unlock()
	if state.size > state.budget.used {
		state.invalid = true
		return transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	state.size -= size
	state.budget.used -= size
	return nil
}

// Release returns all bytes owned by this lease. A second call has no effect.
func (lease *PayloadLease) Release() {
	if lease == nil || lease.state == nil {
		return
	}
	state := lease.state
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.released || state.invalid || state.budget == nil {
		return
	}
	state.budget.mu.Lock()
	if state.size > state.budget.used {
		state.invalid = true
		state.budget.mu.Unlock()
		return
	}
	state.budget.used -= state.size
	state.budget.mu.Unlock()
	state.size = 0
	state.released = true
}

// Size returns this lease's currently owned byte count.
func (lease *PayloadLease) Size() int64 {
	if lease == nil || lease.state == nil {
		return 0
	}
	state := lease.state
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.size
}
