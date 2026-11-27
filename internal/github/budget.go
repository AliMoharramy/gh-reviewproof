package github

import (
	"context"
	"math"
	"sync"
	"time"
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
	requests             int
	finalizationRequests map[Operation]bool
	diagnostics          []RequestDiagnostic
	retained             *PayloadBudget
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

// RestartFits reports whether a new ordinary acquisition of the supplied
// minimum size can fit while preserving both finalization reservations.
func (budget *InvocationBudget) RestartFits(ctx context.Context, ordinaryRequests int, estimatedDuration time.Duration) bool {
	if budget == nil || ctx == nil || ctx.Err() != nil || ordinaryRequests < 0 || estimatedDuration < 0 {
		return false
	}
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if ordinaryRequests > ordinaryRequestLimit || budget.requests > ordinaryRequestLimit-ordinaryRequests {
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

type requestAdmission struct {
	ctx    context.Context
	cancel context.CancelFunc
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
		if !retry {
			budget.finalizationRequests[operation] = true
		}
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
	budget.mu.Unlock()

	attemptCtx, cancel := context.WithDeadline(ctx, deadline)
	if class := contextErrorClass(attemptCtx.Err()); class != "" {
		cancel()
		return requestAdmission{}, transportError(class, operation, 0, 0)
	}
	return requestAdmission{ctx: attemptCtx, cancel: cancel}, nil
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
		remainingFinalOperations := finalRequestReserve - len(budget.finalizationRequests)
		needed := 1 + remainingFinalOperations
		if needed < 1 || budget.requests > requestCountLimit-needed {
			return time.Time{}, false, ErrorResourceLimit
		}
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
	if diagnostic.Retries < 0 {
		diagnostic.Retries = 0
	}
	if diagnostic.Retries > 2 {
		diagnostic.Retries = 2
	}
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
	return &PayloadLease{budget: budget, size: size}, nil
}

// PayloadLease is an ownership token for retained bytes. Grow reserves
// additional capacity before retention; Release is safe to call more than once.
type PayloadLease struct {
	mu       sync.Mutex
	budget   *PayloadBudget
	size     int64
	released bool
}

// Grow atomically reserves more bytes for this owner before it retains them.
func (lease *PayloadLease) Grow(size int64) error {
	if lease == nil || size < 0 {
		return transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	lease.mu.Lock()
	defer lease.mu.Unlock()
	if lease.released || lease.budget == nil {
		return transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	if size == 0 {
		return nil
	}
	lease.budget.mu.Lock()
	defer lease.budget.mu.Unlock()
	if size > retainedPayloadLimit-lease.budget.used || lease.size > math.MaxInt64-size {
		return transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	lease.budget.used += size
	lease.size += size
	return nil
}

// Release returns all bytes owned by this lease. A second call has no effect.
func (lease *PayloadLease) Release() {
	if lease == nil {
		return
	}
	lease.mu.Lock()
	defer lease.mu.Unlock()
	if lease.released || lease.budget == nil {
		return
	}
	lease.budget.mu.Lock()
	if lease.size <= lease.budget.used {
		lease.budget.used -= lease.size
	} else {
		// Private counters cannot normally reach this branch. Saturating at zero
		// prevents corrupted ownership from creating capacity by underflow.
		lease.budget.used = 0
	}
	lease.budget.mu.Unlock()
	lease.size = 0
	lease.released = true
}

// Size returns this lease's currently owned byte count.
func (lease *PayloadLease) Size() int64 {
	if lease == nil {
		return 0
	}
	lease.mu.Lock()
	defer lease.mu.Unlock()
	return lease.size
}
