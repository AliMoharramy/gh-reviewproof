package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const reviewCommentAcquisitionLimit int64 = int64(ports.MaximumReviewCommentObservations)

// CommentFieldState preserves whether an upstream observation was missing,
// explicitly null, invalid, too large to retain, or valid.
type CommentFieldState string

const (
	CommentFieldMissing CommentFieldState = "missing"
	CommentFieldNull    CommentFieldState = "null"
	CommentFieldInvalid CommentFieldState = "invalid"
	CommentFieldLimited CommentFieldState = "limited"
	CommentFieldValid   CommentFieldState = "valid"
)

// CommentField is an observed value whose state is independent of its zero
// value. Values borrowed from a collection are valid only until Release.
type CommentField[T any] struct {
	state CommentFieldState
	value T
}

func (field CommentField[T]) State() CommentFieldState { return field.state }

func (field CommentField[T]) Value() (T, bool) {
	return field.value, field.state == CommentFieldValid
}

func (CommentField[T]) String() string { return "CommentField(<redacted>)" }

func (field CommentField[T]) GoString() string { return field.String() }

func (field CommentField[T]) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, field.String())
}

type ReviewCommentRelation string

const (
	ReviewCommentRoot    ReviewCommentRelation = "root"
	ReviewCommentReply   ReviewCommentRelation = "reply"
	ReviewCommentUnknown ReviewCommentRelation = "unknown"
)

// ReviewCommentAnchor contains only C08's selected REST anchor observations.
// DiffHunk is bounded, invocation-owned corroboration input for a later task;
// it is never used here to infer coordinates and is never public output.
type ReviewCommentAnchor struct {
	originalCommit    CommentField[domain.SHA]
	commentCommit     CommentField[domain.SHA]
	path              CommentField[domain.RepoPath]
	side              CommentField[domain.Side]
	startSide         CommentField[domain.Side]
	subject           CommentField[domain.SubjectType]
	originalLine      CommentField[int64]
	originalStartLine CommentField[int64]
	normalizedRange   CommentField[domain.LineRange]
	diffHunk          CommentField[string]
}

func (anchor ReviewCommentAnchor) OriginalCommitID() CommentField[domain.SHA] {
	return anchor.originalCommit
}
func (anchor ReviewCommentAnchor) CommentCommitID() CommentField[domain.SHA] {
	return anchor.commentCommit
}
func (anchor ReviewCommentAnchor) Path() CommentField[domain.RepoPath]       { return anchor.path }
func (anchor ReviewCommentAnchor) Side() CommentField[domain.Side]           { return anchor.side }
func (anchor ReviewCommentAnchor) StartSide() CommentField[domain.Side]      { return anchor.startSide }
func (anchor ReviewCommentAnchor) Subject() CommentField[domain.SubjectType] { return anchor.subject }
func (anchor ReviewCommentAnchor) OriginalLine() CommentField[int64]         { return anchor.originalLine }
func (anchor ReviewCommentAnchor) OriginalStartLine() CommentField[int64] {
	return anchor.originalStartLine
}
func (anchor ReviewCommentAnchor) NormalizedRange() CommentField[domain.LineRange] {
	return anchor.normalizedRange
}
func (anchor ReviewCommentAnchor) DiffHunk() CommentField[string] { return anchor.diffHunk }

func (ReviewCommentAnchor) String() string          { return "ReviewCommentAnchor(<redacted>)" }
func (anchor ReviewCommentAnchor) GoString() string { return anchor.String() }
func (anchor ReviewCommentAnchor) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, anchor.String())
}

// ReviewCommentObservation is one normalized REST comment version. Bodies,
// profiles, URLs, reactions, and unrelated provider data are not retained.
// Identity-conflicted versions remain separate and must not be treated as
// unambiguous records.
type ReviewCommentObservation struct {
	restID             CommentField[string]
	nodeID             CommentField[string]
	parentRESTID       CommentField[string]
	relation           ReviewCommentRelation
	author             CommentField[ports.AuthorLogin]
	createdAt          CommentField[time.Time]
	anchor             ReviewCommentAnchor
	identityConflicted bool
}

func (comment ReviewCommentObservation) RESTID() CommentField[string] { return comment.restID }
func (comment ReviewCommentObservation) NodeID() CommentField[string] { return comment.nodeID }
func (comment ReviewCommentObservation) ParentRESTID() CommentField[string] {
	return comment.parentRESTID
}
func (comment ReviewCommentObservation) Relation() ReviewCommentRelation { return comment.relation }
func (comment ReviewCommentObservation) AuthorLogin() CommentField[ports.AuthorLogin] {
	return comment.author
}
func (comment ReviewCommentObservation) CreatedAt() CommentField[time.Time] { return comment.createdAt }
func (comment ReviewCommentObservation) Anchor() ReviewCommentAnchor        { return comment.anchor }
func (comment ReviewCommentObservation) IdentityConflicted() bool           { return comment.identityConflicted }

func (ReviewCommentObservation) String() string           { return "ReviewCommentObservation(<redacted>)" }
func (comment ReviewCommentObservation) GoString() string { return comment.String() }
func (comment ReviewCommentObservation) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, comment.String())
}

// ReviewCommentsCoverage describes REST enumeration, independently of anchor
// eligibility and per-record metadata limitations. Complete enumeration alone
// cannot establish that the PR author made no reply; future reconciliation
// also needs a known author and unambiguous reply linkage.
type ReviewCommentsCoverage string

const (
	ReviewCommentsComplete ReviewCommentsCoverage = "complete"
	ReviewCommentsPartial  ReviewCommentsCoverage = "partial"
	ReviewCommentsFatal    ReviewCommentsCoverage = "fatal"
)

type ReviewCommentIssueImpact string

const (
	ReviewCommentRecordLimitation ReviewCommentIssueImpact = "record_limitation"
	ReviewCommentCoverageGap      ReviewCommentIssueImpact = "coverage_gap"
	ReviewCommentFatalFailure     ReviewCommentIssueImpact = "fatal"
)

type ReviewCommentIssueKind string

const (
	ReviewCommentIssueInvalidIdentity              ReviewCommentIssueKind = "invalid_public_identity"
	ReviewCommentIssueMalformedPage                ReviewCommentIssueKind = "malformed_page"
	ReviewCommentIssueInvalidLinkMetadata          ReviewCommentIssueKind = "invalid_link_metadata"
	ReviewCommentIssueInvalidLinkSyntax            ReviewCommentIssueKind = "invalid_link_syntax"
	ReviewCommentIssueAmbiguousNextRelation        ReviewCommentIssueKind = "ambiguous_next_relation"
	ReviewCommentIssueInvalidNextDestination       ReviewCommentIssueKind = "invalid_next_destination"
	ReviewCommentIssueInvalidPaginationDestination ReviewCommentIssueKind = "invalid_pagination_destination"
	ReviewCommentIssuePaginationInconsistency      ReviewCommentIssueKind = "pagination_inconsistency"
	ReviewCommentIssueUnsupportedPaginationContext ReviewCommentIssueKind = "unsupported_pagination_context"
	ReviewCommentIssueRepeatedPage                 ReviewCommentIssueKind = "repeated_page"
	ReviewCommentIssueNonContiguousPage            ReviewCommentIssueKind = "non_contiguous_page"
	ReviewCommentIssueInvalidObservation           ReviewCommentIssueKind = "invalid_comment_observation"
	ReviewCommentIssueIdentityConflict             ReviewCommentIssueKind = "identity_conflict"
	ReviewCommentIssuePageFailure                  ReviewCommentIssueKind = "page_failure"
	ReviewCommentIssueResourceLimit                ReviewCommentIssueKind = "resource_limit"
	ReviewCommentIssueInvalidCaptureTime           ReviewCommentIssueKind = "invalid_capture_time"
	ReviewCommentIssueAuthenticationMissing        ReviewCommentIssueKind = "authentication_missing"
	ReviewCommentIssueAuthenticationRejected       ReviewCommentIssueKind = "authentication_rejected"
	ReviewCommentIssuePermissionDenied             ReviewCommentIssueKind = "permission_denied"
	ReviewCommentIssueNotFoundOrHidden             ReviewCommentIssueKind = "not_found_or_hidden"
	ReviewCommentIssueRateLimited                  ReviewCommentIssueKind = "rate_limited"
	ReviewCommentIssueTransientFailure             ReviewCommentIssueKind = "transient_failure"
	ReviewCommentIssueUnsupportedAPIVersion        ReviewCommentIssueKind = "api_version_unsupported"
	ReviewCommentIssueCanceled                     ReviewCommentIssueKind = "canceled"
	ReviewCommentIssueDeadline                     ReviewCommentIssueKind = "deadline_exceeded"
	ReviewCommentIssueUnsafeDestination            ReviewCommentIssueKind = "unsafe_destination"
	ReviewCommentIssueTransportSecurity            ReviewCommentIssueKind = "transport_security_failure"
)

// ReviewCommentIssue contains only fixed classifications and numeric page and
// occurrence metadata; upstream values are never included.
type ReviewCommentIssue struct {
	kind   ReviewCommentIssueKind
	impact ReviewCommentIssueImpact
	class  ErrorClass
	page   int
	count  uint64
}

func (issue ReviewCommentIssue) Kind() ReviewCommentIssueKind     { return issue.kind }
func (issue ReviewCommentIssue) Impact() ReviewCommentIssueImpact { return issue.impact }
func (issue ReviewCommentIssue) FailureClass() ErrorClass         { return issue.class }
func (issue ReviewCommentIssue) Page() int                        { return issue.page }
func (issue ReviewCommentIssue) Count() uint64                    { return issue.count }

// ReviewCommentCounts separates raw array elements, invocation-quota admissions,
// normalized elements and retained versions. RawCommentElements equals admitted
// elements plus at most one overflow witness. A refusal witness is never passed
// to the semantic decoder. Usable, duplicate, invalid, partial-identity and
// relationship counts may overlap raw elements. RetainedRecords describes live
// versions and becomes zero after Release or fatal cleanup. None of these values
// estimates provider totals.
type ReviewCommentCounts struct {
	AdmissionTracked            bool
	DecodedPages                int64
	RawCommentElements          int64
	AdmittedCommentElements     int64
	NormalizedCommentElements   int64
	OverflowWitnesses           int64
	AdmissionRefusals           int64
	UsableObservations          int64
	ExactDuplicateObservations  int64
	ConflictedObservations      int64
	InvalidObservations         int64
	UnusableObservations        int64
	PartialIdentityObservations int64
	KnownRoots                  int64
	KnownReplies                int64
	UnknownRelationships        int64
	RetainedRecords             int64
}

// maxReviewCommentIssues bounds fixed diagnostic state. An unleased emergency
// collection populates one slot only and contains no upstream strings; its
// accompanying ReviewCommentsCollectionError is fixed-size and sanitized.
const maxReviewCommentIssues = 32

type reviewCommentsCollectionState struct {
	mu                 sync.Mutex
	coverage           ReviewCommentsCoverage
	pagination         commentsPaginationState
	observations       []ReviewCommentObservation
	counts             ReviewCommentCounts
	issues             [maxReviewCommentIssues]ReviewCommentIssue
	issueCount         int
	captureStartedAt   time.Time
	captureFinishedAt  time.Time
	publicPRHead       domain.SHA
	publicPRObservedAt time.Time
	lease              *PayloadLease
	released           bool
}

// ReviewCommentsCollection owns its retained observations until Release.
// Observation values and their strings are borrowed from this handle; callers
// must finish using them before Release. Concurrent reads and Release are not
// supported. Release is idempotent and returns its shared payload reservation.
type ReviewCommentsCollection struct {
	state *reviewCommentsCollectionState
}

func (collection *ReviewCommentsCollection) Coverage() ReviewCommentsCoverage {
	if collection == nil || collection.state == nil {
		return ReviewCommentsFatal
	}
	return collection.state.coverage
}

func (collection *ReviewCommentsCollection) ObservationCount() int {
	if collection == nil || collection.state == nil || collection.state.released {
		return 0
	}
	return len(collection.state.observations)
}

// ObservationAt returns a borrowed value whose string data is valid until
// Release. Indexed access keeps callers from mutating the owned backing slice.
func (collection *ReviewCommentsCollection) ObservationAt(index int) (ReviewCommentObservation, bool) {
	if collection == nil || collection.state == nil || collection.state.released || index < 0 || index >= len(collection.state.observations) {
		return ReviewCommentObservation{}, false
	}
	return collection.state.observations[index], true
}

func (collection *ReviewCommentsCollection) Counts() ReviewCommentCounts {
	if collection == nil || collection.state == nil {
		return ReviewCommentCounts{}
	}
	return collection.state.counts
}

func (collection *ReviewCommentsCollection) Issues() []ReviewCommentIssue {
	if collection == nil || collection.state == nil {
		return nil
	}
	return append([]ReviewCommentIssue(nil), collection.state.issues[:collection.state.issueCount]...)
}

func (collection *ReviewCommentsCollection) CaptureInterval() (time.Time, time.Time) {
	if collection == nil || collection.state == nil {
		return time.Time{}, time.Time{}
	}
	return collection.state.captureStartedAt, collection.state.captureFinishedAt
}

func (collection *ReviewCommentsCollection) PublicPRObservation() (domain.SHA, time.Time, bool) {
	if collection == nil || collection.state == nil || !collection.state.publicPRHead.Valid() || collection.state.publicPRObservedAt.IsZero() {
		return domain.SHA{}, time.Time{}, false
	}
	return collection.state.publicPRHead, collection.state.publicPRObservedAt, true
}

func (collection *ReviewCommentsCollection) Release() {
	if collection == nil || collection.state == nil {
		return
	}
	state := collection.state
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.released {
		return
	}
	clear(state.observations)
	state.observations = nil
	state.counts.RetainedRecords = 0
	clear(state.issues[:])
	state.issueCount = 0
	state.pagination = commentsPaginationState{}
	state.publicPRHead = domain.SHA{}
	state.publicPRObservedAt = time.Time{}
	if state.lease != nil {
		state.lease.Release()
	}
	state.released = true
}

func (ReviewCommentsCollection) String() string {
	return "ReviewCommentsCollection(<retained evidence>)"
}
func (collection ReviewCommentsCollection) GoString() string { return collection.String() }
func (collection ReviewCommentsCollection) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, collection.String())
}

// ReviewCommentsCollectionError is a sanitized incomplete or fatal collection
// result. It does not retain upstream error text or a raw Link value.
type ReviewCommentsCollectionError struct {
	issue ReviewCommentIssueKind
	class ErrorClass
	fatal bool
}

func (err *ReviewCommentsCollectionError) Error() string {
	if err == nil {
		return "review comments collection failed"
	}
	if err.fatal {
		return "review comments collection failed fatally"
	}
	return "review comments collection is incomplete"
}
func (err *ReviewCommentsCollectionError) IssueKind() ReviewCommentIssueKind {
	if err == nil {
		return ""
	}
	return err.issue
}
func (err *ReviewCommentsCollectionError) FailureClass() ErrorClass {
	if err == nil {
		return ""
	}
	return err.class
}
func (err *ReviewCommentsCollectionError) Fatal() bool      { return err != nil && err.fatal }
func (err *ReviewCommentsCollectionError) String() string   { return err.Error() }
func (err *ReviewCommentsCollectionError) GoString() string { return err.Error() }
func (err *ReviewCommentsCollectionError) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, err.Error())
}

const (
	reviewCommentIndexEntryBytes   int64 = 128
	reviewCommentCollectionScratch int64 = 256
)

type reviewCommentIndexes struct {
	byRESTID map[string][]int
	byNodeID map[string][]int
}

type reviewCommentRetention struct {
	indexBytes  int64
	stringBytes int64
	recordBytes int64
	hunkBytes   int64
}

type reviewCommentPageOutcome struct {
	nextURL      string
	hasNext      bool
	crossedLimit bool
	failed       bool
}

// CollectReviewComments collects REST review comments for an earlier C07
// public PR identity using the same C06 client and invocation budget. Partial
// results carry both a collection issue and a typed error; only a valid
// terminal Link observation can produce complete coverage.
func (source *IdentitySource) CollectReviewComments(ctx context.Context, identity ports.PRIdentity) (*ReviewCommentsCollection, error) {
	return source.CollectReviewCommentsWithAdmission(ctx, identity, ports.NewReviewCommentAdmission())
}

// CollectReviewCommentsWithAdmission uses the supplied invocation-wide quota.
// Unlike the legacy standalone method, this method never creates or resets a
// quota and refuses an observation before its element is scanned or decoded.
func (source *IdentitySource) CollectReviewCommentsWithAdmission(ctx context.Context, identity ports.PRIdentity,
	admission ports.ReviewCommentAdmission) (*ReviewCommentsCollection, error) {
	if source == nil || source.client == nil || source.client.budget == nil || source.now == nil {
		return fatalReviewCommentsCollection(nil, ReviewCommentIssueInvalidIdentity, ErrorInvalidInput),
			&ReviewCommentsCollectionError{issue: ReviewCommentIssueInvalidIdentity, class: ErrorInvalidInput, fatal: true}
	}
	if !identity.Valid() || identity.Visibility() != ports.VisibilityPublic || !identity.Target().Valid() ||
		!identity.HeadSHA().Valid() || identity.ObservedAt().IsZero() {
		return fatalReviewCommentsCollection(source.client.budget.RetainedPayloads(), ReviewCommentIssueInvalidIdentity, ErrorInvalidInput),
			&ReviewCommentsCollectionError{issue: ReviewCommentIssueInvalidIdentity, class: ErrorInvalidInput, fatal: true}
	}
	if ctx == nil {
		return fatalReviewCommentsCollection(source.client.budget.RetainedPayloads(), ReviewCommentIssueInvalidIdentity, ErrorInvalidInput),
			&ReviewCommentsCollectionError{issue: ReviewCommentIssueInvalidIdentity, class: ErrorInvalidInput, fatal: true}
	}
	if admission == nil {
		return fatalReviewCommentsCollection(source.client.budget.RetainedPayloads(), ReviewCommentIssueResourceLimit, ErrorResourceLimit),
			&ReviewCommentsCollectionError{issue: ReviewCommentIssueResourceLimit, class: ErrorResourceLimit, fatal: true}
	}

	started := source.now().UTC()
	if started.IsZero() {
		return fatalReviewCommentsCollection(source.client.budget.RetainedPayloads(), ReviewCommentIssueInvalidCaptureTime, ErrorInvalidResponse),
			&ReviewCommentsCollectionError{issue: ReviewCommentIssueInvalidCaptureTime, class: ErrorInvalidResponse, fatal: true}
	}
	collection, createErr := newReviewCommentsCollection(identity, started, source.client.budget.RetainedPayloads())
	state := collection.state
	state.counts.AdmissionTracked = true
	if createErr != nil {
		collection.state.coverage = ReviewCommentsPartial
		finishReviewCommentsCollection(source.now, collection)
		return collection, reviewCommentsError(collection.state)
	}
	if failure := reviewCommentWorkError(ctx, source.client.budget); failure != nil {
		addReviewCommentWorkIssue(state, failure, 0)
		state.coverage = ReviewCommentsPartial
		finishReviewCommentsCollection(source.now, collection)
		return collection, reviewCommentsError(state)
	}

	indexes := reviewCommentIndexes{}
	retention := reviewCommentRetention{}
	page := 1
	// Capacity exhaustion permits one following page probe. If that page is
	// empty but nonterminal, coverage stays partial instead of chasing cursors.
	exhaustionProbeUsed := false
	visited := [requestCountLimit]int{}
	visitedCount := 1
	visited[0] = page
	for {
		if failure := reviewCommentWorkError(ctx, source.client.budget); failure != nil {
			addReviewCommentWorkIssue(state, failure, page)
			state.coverage = ReviewCommentsPartial
			break
		}
		if admission.Remaining() == 0 {
			exhaustionProbeUsed = true
		}
		response, err := source.client.GetReviewCommentsPage(ctx, identity.Target(), page)
		if err != nil {
			kind, class, fatal := reviewCommentTransportFailure(err)
			impact := ReviewCommentCoverageGap
			if fatal {
				impact = ReviewCommentFatalFailure
				state.coverage = ReviewCommentsFatal
				clearReviewCommentRecords(state, &retention, &indexes)
			} else {
				state.coverage = ReviewCommentsPartial
			}
			state.addIssue(kind, impact, class, page, 1)
			break
		}
		checkWork := func() error { return reviewCommentWorkError(ctx, source.client.budget) }
		outcome := collectReviewCommentsPage(response, identity.Target(), page, admission,
			state, &indexes, &retention, checkWork)
		if failure := reviewCommentWorkError(ctx, source.client.budget); failure != nil {
			addReviewCommentWorkIssue(state, failure, page)
			state.coverage = ReviewCommentsPartial
			break
		}
		if outcome.crossedLimit {
			state.addIssue(ReviewCommentIssueResourceLimit, ReviewCommentCoverageGap, ErrorResourceLimit, page, 1)
			state.coverage = ReviewCommentsPartial
		}
		var nextPage int
		if outcome.hasNext {
			validated, validationErr := ValidateNextCommentsPage(identity.Target(), outcome.nextURL)
			if validationErr != nil {
				state.addIssue(ReviewCommentIssueInvalidNextDestination, ReviewCommentCoverageGap, ErrorUnsafeDestination, page, 1)
				state.coverage = ReviewCommentsPartial
				break
			}
			nextPage = validated.Page()
			repeated := false
			for index := 0; index < visitedCount; index++ {
				if visited[index] == nextPage {
					repeated = true
					break
				}
			}
			if repeated {
				state.addIssue(ReviewCommentIssueRepeatedPage, ReviewCommentCoverageGap, ErrorInvalidResponse, page, 1)
				state.coverage = ReviewCommentsPartial
				break
			}
			if page >= maxCommentsPage || nextPage != page+1 {
				state.addIssue(ReviewCommentIssueNonContiguousPage, ReviewCommentCoverageGap, ErrorInvalidResponse, page, 1)
				state.coverage = ReviewCommentsPartial
				break
			}
		}
		if outcome.failed {
			state.coverage = ReviewCommentsPartial
			break
		}
		if outcome.crossedLimit {
			state.coverage = ReviewCommentsPartial
			break
		}
		if !outcome.hasNext {
			if failure := reviewCommentWorkError(ctx, source.client.budget); failure != nil {
				addReviewCommentWorkIssue(state, failure, page)
				state.coverage = ReviewCommentsPartial
				break
			}
			state.coverage = ReviewCommentsComplete
			break
		}
		if admission.Remaining() == 0 {
			if exhaustionProbeUsed {
				state.addIssue(ReviewCommentIssueResourceLimit, ReviewCommentCoverageGap, ErrorResourceLimit, page, 1)
				state.coverage = ReviewCommentsPartial
				break
			}
			exhaustionProbeUsed = true
		}
		if visitedCount >= len(visited) {
			state.addIssue(ReviewCommentIssueResourceLimit, ReviewCommentCoverageGap, ErrorResourceLimit, page, 1)
			state.coverage = ReviewCommentsPartial
			break
		}
		visited[visitedCount] = nextPage
		visitedCount++
		page = nextPage
	}

	if state.coverage == ReviewCommentsFatal {
		clearReviewCommentRecords(state, &retention, &indexes)
	}
	indexes = reviewCommentIndexes{}
	if retention.indexBytes > 0 && state.lease != nil {
		if state.lease.shrink(retention.indexBytes) == nil {
			retention.indexBytes = 0
		}
	}
	finishReviewCommentsCollection(source.now, collection)
	if state.coverage == ReviewCommentsFatal {
		clearReviewCommentRecords(state, &retention, &indexes)
	} else if state.coverage == ReviewCommentsComplete {
		if failure := reviewCommentWorkError(ctx, source.client.budget); failure != nil {
			addReviewCommentWorkIssue(state, failure, page)
			state.coverage = ReviewCommentsPartial
		}
	}
	return collection, reviewCommentsError(state)
}

func newReviewCommentsCollection(identity ports.PRIdentity, started time.Time, budget *PayloadBudget) (*ReviewCommentsCollection, error) {
	reserve, sizeOK := reviewCommentsCollectionReservationSize()
	var lease *PayloadLease
	var err error
	if sizeOK {
		lease, err = budget.Reserve(reserve)
	} else {
		err = transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	if err != nil {
		// Fixed diagnostic-only metadata is the bounded emergency exception when
		// the shared payload lease cannot be obtained. No upstream strings or
		// records are attached to this state.
		state := &reviewCommentsCollectionState{coverage: ReviewCommentsPartial, captureStartedAt: started}
		collection := &ReviewCommentsCollection{state: state}
		state.addIssue(ReviewCommentIssueResourceLimit, ReviewCommentCoverageGap, ErrorResourceLimit, 0, 1)
		return collection, err
	}
	state := &reviewCommentsCollectionState{coverage: ReviewCommentsPartial, captureStartedAt: started}
	collection := &ReviewCommentsCollection{state: state}
	state.lease = lease
	state.publicPRObservedAt = identity.ObservedAt()
	if identity.HeadSHA().Valid() {
		state.publicPRHead, _ = domain.ParseSHA(strings.Clone(identity.HeadSHA().String()))
	}
	return collection, nil
}

func fatalReviewCommentsCollection(budget *PayloadBudget, issue ReviewCommentIssueKind, class ErrorClass) *ReviewCommentsCollection {
	reserve, sizeOK := reviewCommentsCollectionReservationSize()
	var lease *PayloadLease
	var err error
	if sizeOK {
		lease, err = budget.Reserve(reserve)
	} else {
		err = transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	state := &reviewCommentsCollectionState{coverage: ReviewCommentsFatal}
	state.counts.AdmissionTracked = true
	collection := &ReviewCommentsCollection{state: state}
	if err == nil {
		state.lease = lease
	}
	// A failed reservation leaves only this fixed-size diagnostic state and one
	// fixed issue; it never retains identity strings or evidence.
	state.addIssue(issue, ReviewCommentFatalFailure, class, 0, 1)
	return collection
}

func reviewCommentsCollectionReservationSize() (int64, bool) {
	stateBytes := int64(unsafe.Sizeof(reviewCommentsCollectionState{}))
	collectionBytes := int64(unsafe.Sizeof(ReviewCommentsCollection{}))
	extraBytes := reviewCommentCollectionScratch + 40
	if stateBytes <= 0 || collectionBytes <= 0 || extraBytes < reviewCommentCollectionScratch ||
		stateBytes > math.MaxInt64-collectionBytes || stateBytes+collectionBytes > math.MaxInt64-extraBytes {
		return 0, false
	}
	return stateBytes + collectionBytes + extraBytes, true
}

func reviewCommentWorkError(ctx context.Context, budget *InvocationBudget) error {
	if ctx == nil || budget == nil {
		return transportError(ErrorInvalidInput, OperationBudget, 0, 0)
	}
	if class := contextErrorClass(ctx.Err()); class != "" {
		return transportError(class, OperationBudget, 0, 0)
	}
	now := budget.currentTime()
	if class := contextErrorClass(ctx.Err()); class != "" {
		return transportError(class, OperationBudget, 0, 0)
	}
	deadline := earliestDeadline(budget.Deadline(), ctx)
	if deadline.IsZero() {
		return transportError(ErrorInvalidInput, OperationBudget, 0, 0)
	}
	if !deadline.After(now) {
		return transportError(ErrorDeadline, OperationBudget, 0, 0)
	}
	if deadline.Sub(now) <= finalTimeReserve {
		return transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	if class := contextErrorClass(ctx.Err()); class != "" {
		return transportError(class, OperationBudget, 0, 0)
	}
	return nil
}

func addReviewCommentWorkIssue(state *reviewCommentsCollectionState, err error, page int) {
	if state == nil || err == nil {
		return
	}
	var transport *TransportError
	if !errors.As(err, &transport) || transport == nil {
		return
	}
	kind, class, _ := reviewCommentTransportFailure(err)
	if kind != ReviewCommentIssueCanceled && kind != ReviewCommentIssueDeadline && kind != ReviewCommentIssueResourceLimit {
		return
	}
	for index := 0; index < state.issueCount; index++ {
		issue := state.issues[index]
		if issue.kind == kind && issue.page == page {
			return
		}
	}
	state.addIssue(kind, ReviewCommentCoverageGap, class, page, 1)
}

func (state *reviewCommentsCollectionState) addIssue(kind ReviewCommentIssueKind, impact ReviewCommentIssueImpact, class ErrorClass, page int, count uint64) {
	if state == nil || kind == "" {
		return
	}
	if count == 0 {
		count = 1
	}
	for index := 0; index < state.issueCount; index++ {
		issue := &state.issues[index]
		if issue.kind == kind {
			if math.MaxUint64-issue.count < count {
				issue.count = math.MaxUint64
			} else {
				issue.count += count
			}
			if reviewCommentImpactRank(impact) > reviewCommentImpactRank(issue.impact) {
				issue.impact = impact
			}
			if issue.class == "" {
				issue.class = class
			}
			if issue.page == 0 {
				issue.page = page
			}
			return
		}
	}
	if state.issueCount >= len(state.issues) {
		return
	}
	state.issues[state.issueCount] = ReviewCommentIssue{kind: kind, impact: impact, class: class, page: page, count: count}
	state.issueCount++
}

func reviewCommentImpactRank(impact ReviewCommentIssueImpact) int {
	switch impact {
	case ReviewCommentFatalFailure:
		return 3
	case ReviewCommentCoverageGap:
		return 2
	case ReviewCommentRecordLimitation:
		return 1
	default:
		return 0
	}
}

func finishReviewCommentsCollection(now func() time.Time, collection *ReviewCommentsCollection) {
	if collection == nil || collection.state == nil {
		return
	}
	finished := time.Time{}
	if now != nil {
		finished = now().UTC()
	}
	state := collection.state
	if finished.IsZero() || finished.Before(state.captureStartedAt) {
		state.addIssue(ReviewCommentIssueInvalidCaptureTime, ReviewCommentFatalFailure, ErrorInvalidResponse, 0, 1)
		state.coverage = ReviewCommentsFatal
		finished = state.captureStartedAt
	}
	state.captureFinishedAt = finished
	for index := 0; index < state.issueCount; index++ {
		if state.issues[index].impact == ReviewCommentFatalFailure {
			state.coverage = ReviewCommentsFatal
			return
		}
		if state.issues[index].impact == ReviewCommentCoverageGap && state.coverage != ReviewCommentsFatal {
			state.coverage = ReviewCommentsPartial
		}
	}
}

func reviewCommentsError(state *reviewCommentsCollectionState) error {
	if state == nil {
		return &ReviewCommentsCollectionError{issue: ReviewCommentIssuePageFailure, class: ErrorInvalidResponse, fatal: true}
	}
	for index := 0; index < state.issueCount; index++ {
		issue := state.issues[index]
		if state.coverage == ReviewCommentsFatal && issue.impact == ReviewCommentFatalFailure {
			return &ReviewCommentsCollectionError{issue: issue.kind, class: issue.class, fatal: true}
		}
	}
	if state.coverage == ReviewCommentsPartial {
		for index := 0; index < state.issueCount; index++ {
			issue := state.issues[index]
			if issue.impact == ReviewCommentCoverageGap {
				return &ReviewCommentsCollectionError{issue: issue.kind, class: issue.class}
			}
		}
		return &ReviewCommentsCollectionError{issue: ReviewCommentIssuePageFailure, class: ErrorInvalidResponse}
	}
	if state.coverage == ReviewCommentsFatal {
		return &ReviewCommentsCollectionError{issue: ReviewCommentIssuePageFailure, class: ErrorInvalidResponse, fatal: true}
	}
	return nil
}

func reviewCommentTransportFailure(err error) (ReviewCommentIssueKind, ErrorClass, bool) {
	var transport *TransportError
	if !errors.As(err, &transport) || transport == nil {
		return ReviewCommentIssuePageFailure, ErrorInvalidResponse, false
	}
	class := transport.Class()
	switch class {
	case ErrorAuthenticationMissing:
		return ReviewCommentIssueAuthenticationMissing, class, true
	case ErrorAuthenticationRejected:
		return ReviewCommentIssueAuthenticationRejected, class, true
	case ErrorPermissionDenied:
		return ReviewCommentIssuePermissionDenied, class, true
	case ErrorNotFoundOrHidden:
		return ReviewCommentIssueNotFoundOrHidden, class, true
	case ErrorRateLimited:
		return ReviewCommentIssueRateLimited, class, false
	case ErrorTransientTransport:
		return ReviewCommentIssueTransientFailure, class, false
	case ErrorUnsupportedAPIVersion:
		return ReviewCommentIssueUnsupportedAPIVersion, class, true
	case ErrorResourceLimit:
		return ReviewCommentIssueResourceLimit, class, false
	case ErrorCanceled:
		return ReviewCommentIssueCanceled, class, false
	case ErrorDeadline:
		return ReviewCommentIssueDeadline, class, false
	case ErrorUnsafeDestination, ErrorUnsafeRedirect:
		return ReviewCommentIssueUnsafeDestination, class, true
	case ErrorTransportSecurity:
		return ReviewCommentIssueTransportSecurity, class, true
	default:
		return ReviewCommentIssuePageFailure, class, false
	}
}

func collectReviewCommentsPage(response Response, target domain.Target, page int, admission ports.ReviewCommentAdmission, state *reviewCommentsCollectionState,
	indexes *reviewCommentIndexes, retention *reviewCommentRetention, check func() error) reviewCommentPageOutcome {
	if response.Payload == nil {
		state.addIssue(ReviewCommentIssueMalformedPage, ReviewCommentCoverageGap, ErrorInvalidResponse, page, 1)
		return reviewCommentPageOutcome{failed: true}
	}
	defer response.Payload.Release()
	pageBytes := response.Payload.Bytes()
	visited, admitted, decoded, refused, decodeErr := decodeReviewCommentPageAdmissionChecked(pageBytes,
		func() bool { return admission.Admit() == ports.ReviewCommentAdmissionAdmitted }, check, func(raw []byte, tokens *int) error {
			result, decodeErr := decodeReviewCommentElementChecked(raw, tokens, 2, check)
			if decodeErr != nil {
				return decodeErr
			}
			if !result.wholeObjectRejected {
				state.counts.NormalizedCommentElements++
			}
			if !result.usable {
				if result.invalid {
					state.counts.InvalidObservations++
				}
				state.counts.UnusableObservations++
				state.addIssue(ReviewCommentIssueInvalidObservation, ReviewCommentCoverageGap, ErrorInvalidResponse, page, 1)
				return nil
			}
			if result.invalid {
				state.counts.InvalidObservations++
				impact := ReviewCommentRecordLimitation
				if result.weakIdentity {
					impact = ReviewCommentCoverageGap
				}
				state.addIssue(ReviewCommentIssueInvalidObservation, impact, ErrorInvalidResponse, page, 1)
			}
			if result.weakIdentity {
				state.counts.PartialIdentityObservations++
				if !result.invalid {
					state.addIssue(ReviewCommentIssueInvalidObservation, ReviewCommentCoverageGap, ErrorInvalidResponse, page, 1)
				}
			}
			state.counts.UsableObservations++
			switch result.observation.relation {
			case ReviewCommentRoot:
				state.counts.KnownRoots++
			case ReviewCommentReply:
				state.counts.KnownReplies++
			default:
				state.counts.UnknownRelationships++
			}
			if !retainReviewComment(state, indexes, retention, page, result.observation) {
				state.addIssue(ReviewCommentIssueResourceLimit, ReviewCommentCoverageGap, ErrorResourceLimit, page, 1)
				return errReviewCommentWorkLimit
			}
			return nil
		})
	state.counts.RawCommentElements += visited
	state.counts.AdmittedCommentElements += admitted
	if refused {
		state.counts.OverflowWitnesses++
		state.counts.AdmissionRefusals++
	}
	if decoded {
		state.counts.DecodedPages++
	}
	if decodeErr != nil {
		if errors.Is(decodeErr, errReviewCommentWorkLimit) {
			state.addIssue(ReviewCommentIssueResourceLimit, ReviewCommentCoverageGap, ErrorResourceLimit, page, 1)
		} else if isReviewCommentInterruption(decodeErr) {
			addReviewCommentWorkIssue(state, decodeErr, page)
		} else {
			state.addIssue(ReviewCommentIssueMalformedPage, ReviewCommentCoverageGap, ErrorInvalidResponse, page, 1)
		}
		return reviewCommentPageOutcome{failed: true, crossedLimit: refused}
	}
	nextURL, hasNext, linkFailed := collectPageLinks(response, target, state, page)
	if linkFailed {
		return reviewCommentPageOutcome{failed: true, nextURL: nextURL, hasNext: hasNext, crossedLimit: refused}
	}
	return reviewCommentPageOutcome{nextURL: nextURL, hasNext: hasNext, crossedLimit: refused}
}

func retainReviewComment(state *reviewCommentsCollectionState, indexes *reviewCommentIndexes, retention *reviewCommentRetention,
	page int, observation ReviewCommentObservation) bool {
	if indexes == nil || retention == nil || state == nil || state.lease == nil {
		return false
	}
	if duplicate := findExactReviewCommentDuplicate(indexes, state.observations, observation); duplicate >= 0 {
		state.counts.ExactDuplicateObservations++
		return true
	}
	conflict := hasReviewCommentIdentityOverlap(indexes, observation)
	if conflict {
		markReviewCommentIdentityConflicts(state, indexes, observation)
		observation.identityConflicted = true
		state.addIssue(ReviewCommentIssueIdentityConflict, ReviewCommentCoverageGap, ErrorInvalidResponse, page, 1)
	}
	indexCount := 0
	if observation.restID.state == CommentFieldValid {
		indexCount++
	}
	if observation.nodeID.state == CommentFieldValid {
		indexCount++
	}
	if !appendRetainedReviewComment(state, retention, observation, indexCount) {
		return false
	}
	index := len(state.observations) - 1
	retained := state.observations[index]
	if retained.restID.state == CommentFieldValid {
		indexes.byRESTID = appendCommentIndex(indexes.byRESTID, retained.restID.value, index)
	}
	if retained.nodeID.state == CommentFieldValid {
		indexes.byNodeID = appendCommentIndex(indexes.byNodeID, retained.nodeID.value, index)
	}
	state.counts.RetainedRecords = int64(len(state.observations))
	if observation.identityConflicted {
		state.counts.ConflictedObservations++
	}
	return true
}

func findExactReviewCommentDuplicate(indexes *reviewCommentIndexes, observations []ReviewCommentObservation,
	candidate ReviewCommentObservation) int {
	if candidate.restID.state != CommentFieldValid || candidate.nodeID.state != CommentFieldValid ||
		!reviewCommentDedupSafe(candidate) {
		return -1
	}
	if indexes.byRESTID != nil {
		for _, index := range indexes.byRESTID[candidate.restID.value] {
			if index >= 0 && index < len(observations) && reviewCommentObservationsCompatible(observations[index], candidate) {
				return index
			}
		}
	}
	if indexes.byNodeID != nil {
		for _, index := range indexes.byNodeID[candidate.nodeID.value] {
			if index >= 0 && index < len(observations) && reviewCommentObservationsCompatible(observations[index], candidate) {
				return index
			}
		}
	}
	return -1
}

func reviewCommentDedupSafe(comment ReviewCommentObservation) bool {
	if comment.relation == ReviewCommentUnknown || comment.parentRESTID.state == CommentFieldInvalid ||
		comment.author.state == CommentFieldInvalid || comment.createdAt.state == CommentFieldInvalid {
		return false
	}
	anchor := comment.anchor
	return commentFieldUsableForDedup(comment.parentRESTID.state) && commentFieldUsableForDedup(comment.author.state) &&
		commentFieldUsableForDedup(comment.createdAt.state) && commentFieldUsableForDedup(anchor.originalCommit.state) &&
		commentFieldUsableForDedup(anchor.commentCommit.state) && commentFieldUsableForDedup(anchor.path.state) &&
		commentFieldUsableForDedup(anchor.side.state) && commentFieldUsableForDedup(anchor.startSide.state) &&
		commentFieldUsableForDedup(anchor.subject.state) && commentFieldUsableForDedup(anchor.originalLine.state) &&
		commentFieldUsableForDedup(anchor.originalStartLine.state) && commentFieldUsableForDedup(anchor.diffHunk.state) &&
		commentFieldUsableForDedup(anchor.normalizedRange.state)
}

func commentFieldUsableForDedup(state CommentFieldState) bool {
	return state != CommentFieldInvalid && state != CommentFieldLimited
}

func reviewCommentObservationsCompatible(left, right ReviewCommentObservation) bool {
	if !reviewCommentDedupSafe(left) || !reviewCommentDedupSafe(right) || left.restID != right.restID || left.nodeID != right.nodeID {
		return false
	}
	left.identityConflicted = false
	right.identityConflicted = false
	return left == right
}

func hasReviewCommentIdentityOverlap(indexes *reviewCommentIndexes, candidate ReviewCommentObservation) bool {
	if candidate.restID.state == CommentFieldValid && indexes.byRESTID != nil && len(indexes.byRESTID[candidate.restID.value]) > 0 {
		return true
	}
	return candidate.nodeID.state == CommentFieldValid && indexes.byNodeID != nil && len(indexes.byNodeID[candidate.nodeID.value]) > 0
}

func markReviewCommentIdentityConflicts(state *reviewCommentsCollectionState, indexes *reviewCommentIndexes, candidate ReviewCommentObservation) {
	if candidate.restID.state == CommentFieldValid && indexes.byRESTID != nil {
		for _, index := range indexes.byRESTID[candidate.restID.value] {
			markReviewCommentConflictAt(state, index)
		}
	}
	if candidate.nodeID.state == CommentFieldValid && indexes.byNodeID != nil {
		for _, index := range indexes.byNodeID[candidate.nodeID.value] {
			markReviewCommentConflictAt(state, index)
		}
	}
}

func markReviewCommentConflictAt(state *reviewCommentsCollectionState, index int) {
	if state == nil || index < 0 || index >= len(state.observations) || state.observations[index].identityConflicted {
		return
	}
	state.observations[index].identityConflicted = true
	state.counts.ConflictedObservations++
}

func appendCommentIndex(indexes map[string][]int, key string, index int) map[string][]int {
	if indexes == nil {
		indexes = make(map[string][]int)
	}
	indexes[key] = append(indexes[key], index)
	return indexes
}

func appendRetainedReviewComment(state *reviewCommentsCollectionState, retention *reviewCommentRetention,
	observation ReviewCommentObservation, indexCount int) bool {
	if observation.anchor.diffHunk.state == CommentFieldValid {
		hunkSize := int64(len(observation.anchor.diffHunk.value))
		if hunkWouldExceed(retention.hunkBytes, hunkSize) {
			observation.anchor.diffHunk = CommentField[string]{state: CommentFieldLimited}
			state.addIssue(ReviewCommentIssueInvalidObservation, ReviewCommentRecordLimitation, ErrorResourceLimit, 0, 1)
		} else {
			retention.hunkBytes += hunkSize
		}
	}
	stringBytes := reviewCommentStringBytes(observation)
	indexBytes := int64(indexCount) * reviewCommentIndexEntryBytes
	if stringBytes < 0 || indexBytes < 0 || stringBytes > math.MaxInt64-indexBytes {
		return false
	}
	if !reserveReviewCommentSliceGrowth(state, retention, len(state.observations)+1) {
		return false
	}
	if err := state.lease.Grow(stringBytes + indexBytes); err != nil {
		return false
	}
	retention.stringBytes += stringBytes
	retention.indexBytes += indexBytes
	state.observations = append(state.observations, cloneReviewCommentObservation(observation))
	return true
}

func hunkWouldExceed(current, added int64) bool {
	return added < 0 || current > maxReviewCommentHunksPerRun-added
}

func reserveReviewCommentSliceGrowth(state *reviewCommentsCollectionState, retention *reviewCommentRetention, needed int) bool {
	if needed <= cap(state.observations) {
		return true
	}
	newCapacity := cap(state.observations) * 2
	if newCapacity < 8 {
		newCapacity = 8
	}
	for newCapacity < needed {
		if newCapacity > math.MaxInt/2 {
			newCapacity = needed
			break
		}
		newCapacity *= 2
	}
	unitBytes := int64(unsafe.Sizeof(ReviewCommentObservation{}))
	if unitBytes <= 0 || int64(newCapacity) > math.MaxInt64/unitBytes {
		return false
	}
	newBytes := int64(newCapacity) * unitBytes
	oldBytes := int64(cap(state.observations)) * unitBytes
	if err := state.lease.Grow(newBytes); err != nil {
		return false
	}
	newSlice := make([]ReviewCommentObservation, len(state.observations), newCapacity)
	copy(newSlice, state.observations)
	state.observations = newSlice
	if oldBytes > 0 {
		if err := state.lease.shrink(oldBytes); err != nil {
			// The replacement is live and Grow reserved its full capacity. Keep
			// the old and new allocation costs accounted for if the release fails.
			retention.recordBytes += newBytes
			return false
		}
	}
	retention.recordBytes += newBytes - oldBytes
	return true
}

func clearReviewCommentRecords(state *reviewCommentsCollectionState, retention *reviewCommentRetention, indexes *reviewCommentIndexes) {
	if state == nil || retention == nil {
		return
	}
	if indexes != nil {
		*indexes = reviewCommentIndexes{}
	}
	clear(state.observations)
	state.observations = nil
	state.counts.RetainedRecords = 0
	state.pagination = commentsPaginationState{}
	state.publicPRHead = domain.SHA{}
	state.publicPRObservedAt = time.Time{}
	if state.lease != nil {
		release := retention.stringBytes + retention.recordBytes
		if release > 0 && state.lease.shrink(release) == nil {
			retention.stringBytes = 0
			retention.recordBytes = 0
		}
	}
}

func collectPageLinks(response Response, target domain.Target, state *reviewCommentsCollectionState, page int) (string, bool, bool) {
	link := response.CommentsLinkMetadata()
	stateName := link.State()
	if stateName == "absent" {
		if state.pagination.hasLastPage && page != state.pagination.lastPage.Page() {
			state.addIssue(ReviewCommentIssuePaginationInconsistency, ReviewCommentCoverageGap, ErrorInvalidResponse, page, 1)
			return "", false, true
		}
		return "", false, false
	}
	if stateName != "available" {
		state.addIssue(ReviewCommentIssueInvalidLinkMetadata, ReviewCommentCoverageGap, ErrorInvalidResponse, page, 1)
		return "", false, true
	}
	count := link.Count()
	if count < 1 || count > maxCommentsLinkValues {
		state.addIssue(ReviewCommentIssueInvalidLinkMetadata, ReviewCommentCoverageGap, ErrorInvalidResponse, page, 1)
		return "", false, true
	}
	values := make([][]byte, 0, count)
	for index := 0; index < count; index++ {
		value, ok := link.Value(index)
		if !ok {
			state.addIssue(ReviewCommentIssueInvalidLinkMetadata, ReviewCommentCoverageGap, ErrorInvalidResponse, page, 1)
			return "", false, true
		}
		values = append(values, value)
	}
	links, err := parseCommentsLinkValues(values)
	if err != nil {
		issue := ReviewCommentIssueInvalidLinkSyntax
		if errors.Is(err, errCommentsLinkAmbiguous) {
			issue = ReviewCommentIssueAmbiguousNextRelation
		} else if errors.Is(err, errCommentsLinkContext) {
			issue = ReviewCommentIssueUnsupportedPaginationContext
		}
		state.addIssue(issue, ReviewCommentCoverageGap, ErrorInvalidResponse, page, 1)
		return "", false, true
	}
	decision := validateCommentsPagination(target, page, links, state.pagination)
	if decision.issue == "" {
		state.pagination = decision.state
		return decision.nextURL, decision.hasNext, false
	}
	class := ErrorInvalidResponse
	if decision.issue == ReviewCommentIssueInvalidPaginationDestination || decision.issue == ReviewCommentIssueInvalidNextDestination {
		class = ErrorUnsafeDestination
	}
	state.addIssue(decision.issue, ReviewCommentCoverageGap, class, page, 1)
	return "", false, true
}
