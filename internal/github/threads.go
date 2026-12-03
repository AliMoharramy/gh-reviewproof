package github

import (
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

const (
	reviewThreadAcquisitionLimit  int64 = 500
	threadCommentAcquisitionLimit int64 = int64(ports.MaximumReviewCommentObservations)
	maxThreadIssues                     = 64
	threadIndexEntryBytes         int64 = 160
	threadCollectionScratch       int64 = 4096
)

// ThreadFieldState records both JSON presence and whether the fixed GraphQL
// observation was usable. A zero value is deliberately unknown.
type ThreadFieldState string

const (
	ThreadFieldMissing     ThreadFieldState = "missing"
	ThreadFieldNull        ThreadFieldState = "null"
	ThreadFieldInvalid     ThreadFieldState = "invalid"
	ThreadFieldLimited     ThreadFieldState = "limited"
	ThreadFieldValid       ThreadFieldState = "valid"
	ThreadFieldError       ThreadFieldState = "graphql_error"
	ThreadFieldUnsupported ThreadFieldState = "unsupported"
	ThreadFieldConflict    ThreadFieldState = "conflict"
)

// ThreadField preserves field availability independently from its zero value.
// Values borrowed from a collection are valid only until Release.
type ThreadField[T any] struct {
	state ThreadFieldState
	value T
}

func (field ThreadField[T]) State() ThreadFieldState { return field.state }

func (field ThreadField[T]) Value() (T, bool) {
	return field.value, field.state == ThreadFieldValid
}

// ObservedValue also exposes a syntactically valid but unsupported enum value.
func (field ThreadField[T]) ObservedValue() (T, bool) {
	return field.value, field.state == ThreadFieldValid || field.state == ThreadFieldUnsupported
}

func (ThreadField[T]) String() string         { return "ThreadField(<redacted>)" }
func (field ThreadField[T]) GoString() string { return field.String() }
func (field ThreadField[T]) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, field.String())
}

// ThreadEnumerationCoverage describes the page traversal of one connection.
// It does not describe field availability on the retained observations.
type ThreadEnumerationCoverage string

const (
	ThreadEnumerationUnknown  ThreadEnumerationCoverage = "unknown"
	ThreadEnumerationComplete ThreadEnumerationCoverage = "complete"
	ThreadEnumerationPartial  ThreadEnumerationCoverage = "partial"
)

// ThreadCollectionCoverage is the aggregate outcome across the outer and all
// nested comment connections.
type ThreadCollectionCoverage string

const (
	ThreadCollectionComplete ThreadCollectionCoverage = "complete"
	ThreadCollectionPartial  ThreadCollectionCoverage = "partial"
	ThreadCollectionFatal    ThreadCollectionCoverage = "fatal"
)

// ReviewThreadObservation is one retained observation of a GitHub review
// thread. Anchor and platform fields remain independent, nullable observations.
// Conflicted versions are retained separately and must not be used as stable
// join evidence.
type ReviewThreadObservation struct {
	identityGroup         int
	nodeID                ThreadField[string]
	resolved              ThreadField[bool]
	outdated              ThreadField[bool]
	path                  ThreadField[domain.RepoPath]
	subjectType           ThreadField[string]
	diffSide              ThreadField[string]
	startDiffSide         ThreadField[string]
	originalLine          ThreadField[int64]
	originalStartLine     ThreadField[int64]
	identityConflicted    bool
	observationConflicted bool
}

func (thread ReviewThreadObservation) NodeID() ThreadField[string]        { return thread.nodeID }
func (thread ReviewThreadObservation) IsResolved() ThreadField[bool]      { return thread.resolved }
func (thread ReviewThreadObservation) IsOutdated() ThreadField[bool]      { return thread.outdated }
func (thread ReviewThreadObservation) Path() ThreadField[domain.RepoPath] { return thread.path }
func (thread ReviewThreadObservation) SubjectType() ThreadField[string]   { return thread.subjectType }
func (thread ReviewThreadObservation) DiffSide() ThreadField[string]      { return thread.diffSide }
func (thread ReviewThreadObservation) StartDiffSide() ThreadField[string] {
	return thread.startDiffSide
}
func (thread ReviewThreadObservation) OriginalLine() ThreadField[int64] { return thread.originalLine }
func (thread ReviewThreadObservation) OriginalStartLine() ThreadField[int64] {
	return thread.originalStartLine
}
func (thread ReviewThreadObservation) IdentityConflicted() bool { return thread.identityConflicted }
func (thread ReviewThreadObservation) ObservationConflicted() bool {
	return thread.observationConflicted
}
func (ReviewThreadObservation) String() string          { return "ReviewThreadObservation(<redacted>)" }
func (thread ReviewThreadObservation) GoString() string { return thread.String() }
func (thread ReviewThreadObservation) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, thread.String())
}

// ReviewThreadCommentObservation is a minimal nested GraphQL comment
// observation. It retains no body, profile, URL, or unrelated response data.
type ReviewThreadCommentObservation struct {
	threadIndex        int
	nodeID             ThreadField[string]
	databaseID         ThreadField[string]
	authorLogin        ThreadField[ports.AuthorLogin]
	createdAt          ThreadField[time.Time]
	replyToNodeID      ThreadField[string]
	identityConflicted bool
}

func (comment ReviewThreadCommentObservation) ThreadIndex() int            { return comment.threadIndex }
func (comment ReviewThreadCommentObservation) NodeID() ThreadField[string] { return comment.nodeID }
func (comment ReviewThreadCommentObservation) DatabaseID() ThreadField[string] {
	return comment.databaseID
}
func (comment ReviewThreadCommentObservation) AuthorLogin() ThreadField[ports.AuthorLogin] {
	return comment.authorLogin
}
func (comment ReviewThreadCommentObservation) CreatedAt() ThreadField[time.Time] {
	return comment.createdAt
}

// A null replyToNodeID is an explicit root observation. Missing or errored
// replyToNodeID values remain unknown and must not be treated as roots.
func (comment ReviewThreadCommentObservation) ReplyToNodeID() ThreadField[string] {
	return comment.replyToNodeID
}
func (comment ReviewThreadCommentObservation) IdentityConflicted() bool {
	return comment.identityConflicted
}
func (ReviewThreadCommentObservation) String() string {
	return "ReviewThreadCommentObservation(<redacted>)"
}
func (comment ReviewThreadCommentObservation) GoString() string { return comment.String() }
func (comment ReviewThreadCommentObservation) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, comment.String())
}

// ThreadPRObservation keeps the GraphQL PR node and head separate from the
// earlier C07 identity observation. Each page is retained independently.
type ThreadPRObservation struct {
	page             int
	nodeID           ThreadField[string]
	headSHA          ThreadField[domain.SHA]
	identityConflict bool
	headConflict     bool
}

func (observation ThreadPRObservation) Page() int                        { return observation.page }
func (observation ThreadPRObservation) NodeID() ThreadField[string]      { return observation.nodeID }
func (observation ThreadPRObservation) HeadSHA() ThreadField[domain.SHA] { return observation.headSHA }
func (observation ThreadPRObservation) IdentityConflict() bool           { return observation.identityConflict }
func (observation ThreadPRObservation) HeadConflict() bool               { return observation.headConflict }
func (ThreadPRObservation) String() string                               { return "ThreadPRObservation(<redacted>)" }
func (observation ThreadPRObservation) GoString() string                 { return observation.String() }
func (observation ThreadPRObservation) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, observation.String())
}

type ThreadIssueImpact string

const (
	ThreadIssueRecordLimitation ThreadIssueImpact = "record_limitation"
	ThreadIssueCoverageGap      ThreadIssueImpact = "coverage_gap"
	ThreadIssueFatalFailure     ThreadIssueImpact = "fatal"
)

type ThreadIssueScope string

const (
	ThreadIssueScopePR     ThreadIssueScope = "pull_request"
	ThreadIssueScopeOuter  ThreadIssueScope = "outer"
	ThreadIssueScopeThread ThreadIssueScope = "thread"
	ThreadIssueScopeNested ThreadIssueScope = "nested"
	ThreadIssueScopeField  ThreadIssueScope = "field"
)

// ThreadIssueKind is a bounded safe classification. No provider message, ID,
// cursor, login, path, or raw error path is exposed.
type ThreadIssueKind string

const (
	ThreadIssueInvalidIdentity           ThreadIssueKind = "invalid_public_identity"
	ThreadIssueInvalidEnvelope           ThreadIssueKind = "invalid_graphql_envelope"
	ThreadIssueInvalidResponse           ThreadIssueKind = "invalid_graphql_response"
	ThreadIssueMissingData               ThreadIssueKind = "missing_graphql_data"
	ThreadIssueNullData                  ThreadIssueKind = "null_graphql_data"
	ThreadIssueMalformedErrors           ThreadIssueKind = "malformed_graphql_errors"
	ThreadIssuePartialGraphQLErrors      ThreadIssueKind = "graphql_partial_errors"
	ThreadIssueUnlocalizableGraphQLError ThreadIssueKind = "unlocalizable_graphql_error"
	ThreadIssueInvalidConnection         ThreadIssueKind = "invalid_connection"
	ThreadIssueInvalidThreadIdentity     ThreadIssueKind = "invalid_thread_identity"
	ThreadIssueInvalidCommentIdentity    ThreadIssueKind = "invalid_comment_identity"
	ThreadIssueNestedIdentityMismatch    ThreadIssueKind = "nested_thread_identity_mismatch"
	ThreadIssueThreadIdentityConflict    ThreadIssueKind = "thread_identity_conflict"
	ThreadIssueThreadObservationConflict ThreadIssueKind = "thread_observation_conflict"
	ThreadIssueCommentIdentityConflict   ThreadIssueKind = "comment_identity_conflict"
	ThreadIssuePullRequestIDConflict     ThreadIssueKind = "pull_request_identity_conflict"
	ThreadIssuePullRequestIDUnavailable  ThreadIssueKind = "pull_request_identity_unavailable"
	ThreadIssueInvalidPullRequestID      ThreadIssueKind = "invalid_pull_request_identity"
	ThreadIssueHeadConflict              ThreadIssueKind = "head_observation_conflict"
	ThreadIssueHeadMismatch              ThreadIssueKind = "head_mismatch"
	ThreadIssueMissingCursor             ThreadIssueKind = "missing_cursor"
	ThreadIssueInvalidCursor             ThreadIssueKind = "invalid_cursor"
	ThreadIssueRepeatedCursor            ThreadIssueKind = "repeated_cursor"
	ThreadIssueOuterIncomplete           ThreadIssueKind = "incomplete_outer_enumeration"
	ThreadIssueNestedIncomplete          ThreadIssueKind = "incomplete_nested_enumeration"
	ThreadIssueFieldUnavailable          ThreadIssueKind = "field_unavailable"
	ThreadIssueResourceLimit             ThreadIssueKind = "resource_limit"
	ThreadIssueInvalidCaptureTime        ThreadIssueKind = "invalid_capture_time"
	ThreadIssueAuthenticationMissing     ThreadIssueKind = "authentication_missing"
	ThreadIssueAuthenticationRejected    ThreadIssueKind = "authentication_rejected"
	ThreadIssuePermissionDenied          ThreadIssueKind = "permission_denied"
	ThreadIssueNotFoundOrHidden          ThreadIssueKind = "not_found_or_hidden"
	ThreadIssueRateLimited               ThreadIssueKind = "rate_limited"
	ThreadIssueTransientFailure          ThreadIssueKind = "transient_failure"
	ThreadIssueUnsupportedAPIVersion     ThreadIssueKind = "api_version_unsupported"
	ThreadIssueCanceled                  ThreadIssueKind = "canceled"
	ThreadIssueDeadline                  ThreadIssueKind = "deadline_exceeded"
	ThreadIssueUnsafeDestination         ThreadIssueKind = "unsafe_destination"
	ThreadIssueTransportSecurity         ThreadIssueKind = "transport_security_failure"
)

// ReviewThreadIssue contains only fixed classifications and bounded numeric
// positions. ThreadIndex is -1 when an issue is collection-wide.
type ReviewThreadIssue struct {
	kind        ThreadIssueKind
	impact      ThreadIssueImpact
	scope       ThreadIssueScope
	class       ErrorClass
	page        int
	threadIndex int
	position    int
	count       uint64
}

func (issue ReviewThreadIssue) Kind() ThreadIssueKind     { return issue.kind }
func (issue ReviewThreadIssue) Impact() ThreadIssueImpact { return issue.impact }
func (issue ReviewThreadIssue) Scope() ThreadIssueScope   { return issue.scope }
func (issue ReviewThreadIssue) FailureClass() ErrorClass  { return issue.class }
func (issue ReviewThreadIssue) Page() int                 { return issue.page }
func (issue ReviewThreadIssue) ThreadIndex() int          { return issue.threadIndex }
func (issue ReviewThreadIssue) Position() int             { return issue.position }
func (issue ReviewThreadIssue) Count() uint64             { return issue.count }

// ThreadAcquisitionCounts separate raw comment observations from quota
// admissions, normalized comments and retained unique observations. Raw comment
// counts include admitted comments plus at most one overflow witness per
// collection; a refused witness is not normalized or retained. Duplicate,
// invalid, unusable and conflict counts can overlap raw elements. Retained
// counts describe live entries and become zero after fatal cleanup or Release.
type ThreadAcquisitionCounts struct {
	AdmissionTracked            bool
	ThreadAdmissionTracked      bool
	OuterPagesRequested         int64
	OuterPagesDecoded           int64
	NestedPagesRequested        int64
	NestedPagesDecoded          int64
	RawThreadElements           int64
	AdmittedThreadElements      int64
	NormalizedThreadElements    int64
	UsableThreadElements        int64
	ThreadOverflowWitnesses     int64
	ThreadAdmissionRefusals     int64
	RawCommentElements          int64
	AdmittedCommentElements     int64
	NormalizedCommentElements   int64
	OverflowWitnesses           int64
	AdmissionRefusals           int64
	RetainedThreads             int64
	RetainedComments            int64
	ExactDuplicateThreads       int64
	ExactDuplicateComments      int64
	ConflictedThreads           int64
	ConflictedComments          int64
	InvalidThreadObservations   int64
	UnusableThreadObservations  int64
	PartialThreadIdentities     int64
	InvalidCommentObservations  int64
	UnusableCommentObservations int64
	PartialCommentIdentities    int64
	KnownRoots                  int64
	KnownReplies                int64
	UnknownRelationships        int64
	CompleteNestedConnections   int64
	IncompleteNestedConnections int64
}

type reviewThreadsCollectionState struct {
	mu                sync.Mutex
	coverage          ThreadCollectionCoverage
	outerCoverage     ThreadEnumerationCoverage
	threads           []ReviewThreadObservation
	comments          []ReviewThreadCommentObservation
	nestedCoverage    []ThreadEnumerationCoverage
	threadGroups      []threadConnectionState
	prObservations    []ThreadPRObservation
	counts            ThreadAcquisitionCounts
	issues            [maxThreadIssues]ReviewThreadIssue
	issueCount        int
	fatalIssue        ReviewThreadIssue
	hasFatalIssue     bool
	terminalIssue     ReviewThreadIssue
	hasTerminalIssue  bool
	captureStartedAt  time.Time
	captureFinishedAt time.Time
	pinnedHead        domain.SHA
	pinnedObservedAt  time.Time
	lease             *PayloadLease
	released          bool
}

// threadConnectionState keeps traversal and consistency evidence for one
// validated opaque thread node ID, regardless of retained observation count.
type threadConnectionState struct {
	identityConflicted bool
	membershipPartial  bool
	coverage           ThreadEnumerationCoverage
	initialSeen        bool
	initialFingerprint [32]byte
}

// ReviewThreadsCollection owns normalized GraphQL observations until Release.
// Returned string-bearing values are borrowed and must not outlive the handle.
// Concurrent reads and Release are unsupported; Release is idempotent.
type ReviewThreadsCollection struct{ state *reviewThreadsCollectionState }

func (collection *ReviewThreadsCollection) Coverage() ThreadCollectionCoverage {
	if collection == nil || collection.state == nil {
		return ThreadCollectionFatal
	}
	return collection.state.coverage
}
func (collection *ReviewThreadsCollection) OuterCoverage() ThreadEnumerationCoverage {
	if collection == nil || collection.state == nil {
		return ThreadEnumerationUnknown
	}
	return collection.state.outerCoverage
}
func (collection *ReviewThreadsCollection) ThreadCount() int {
	if collection == nil || collection.state == nil || collection.state.released {
		return 0
	}
	return len(collection.state.threads)
}
func (collection *ReviewThreadsCollection) ThreadAt(index int) (ReviewThreadObservation, bool) {
	if collection == nil || collection.state == nil || collection.state.released || index < 0 || index >= len(collection.state.threads) {
		return ReviewThreadObservation{}, false
	}
	return collection.state.threads[index], true
}
func (collection *ReviewThreadsCollection) NestedCoverage(threadIndex int) ThreadEnumerationCoverage {
	if collection == nil || collection.state == nil || collection.state.released || threadIndex < 0 || threadIndex >= len(collection.state.nestedCoverage) {
		return ThreadEnumerationUnknown
	}
	groupIndex := collection.state.threads[threadIndex].identityGroup
	if groupIndex >= 0 && groupIndex < len(collection.state.threadGroups) {
		return collection.state.threadGroups[groupIndex].coverage
	}
	return collection.state.nestedCoverage[threadIndex]
}
func (collection *ReviewThreadsCollection) CommentCount() int {
	if collection == nil || collection.state == nil || collection.state.released {
		return 0
	}
	return len(collection.state.comments)
}
func (collection *ReviewThreadsCollection) CommentAt(index int) (ReviewThreadCommentObservation, bool) {
	if collection == nil || collection.state == nil || collection.state.released || index < 0 || index >= len(collection.state.comments) {
		return ReviewThreadCommentObservation{}, false
	}
	return collection.state.comments[index], true
}
func (collection *ReviewThreadsCollection) PRObservationCount() int {
	if collection == nil || collection.state == nil || collection.state.released {
		return 0
	}
	return len(collection.state.prObservations)
}
func (collection *ReviewThreadsCollection) PRObservationAt(index int) (ThreadPRObservation, bool) {
	if collection == nil || collection.state == nil || collection.state.released || index < 0 || index >= len(collection.state.prObservations) {
		return ThreadPRObservation{}, false
	}
	return collection.state.prObservations[index], true
}
func (collection *ReviewThreadsCollection) Counts() ThreadAcquisitionCounts {
	if collection == nil || collection.state == nil {
		return ThreadAcquisitionCounts{}
	}
	return collection.state.counts
}
func (collection *ReviewThreadsCollection) Issues() []ReviewThreadIssue {
	if collection == nil || collection.state == nil {
		return nil
	}
	issues := append([]ReviewThreadIssue(nil), collection.state.issues[:collection.state.issueCount]...)
	appendSummary := func(summary ReviewThreadIssue) {
		for index := range issues {
			if sameThreadIssueKey(issues[index], summary) {
				if threadIssueImpactRank(summary.impact) >= threadIssueImpactRank(issues[index].impact) {
					issues[index] = summary
				}
				return
			}
		}
		issues = append(issues, summary)
	}
	if collection.state.hasFatalIssue {
		appendSummary(collection.state.fatalIssue)
	}
	if collection.state.hasTerminalIssue {
		appendSummary(collection.state.terminalIssue)
	}
	return issues
}
func (collection *ReviewThreadsCollection) CaptureInterval() (time.Time, time.Time) {
	if collection == nil || collection.state == nil {
		return time.Time{}, time.Time{}
	}
	return collection.state.captureStartedAt, collection.state.captureFinishedAt
}
func (collection *ReviewThreadsCollection) PinnedPRObservation() (domain.SHA, time.Time, bool) {
	if collection == nil || collection.state == nil || !collection.state.pinnedHead.Valid() || collection.state.pinnedObservedAt.IsZero() {
		return domain.SHA{}, time.Time{}, false
	}
	return collection.state.pinnedHead, collection.state.pinnedObservedAt, true
}

func (collection *ReviewThreadsCollection) Release() {
	if collection == nil || collection.state == nil {
		return
	}
	state := collection.state
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.released {
		return
	}
	clear(state.threads)
	clear(state.comments)
	clear(state.nestedCoverage)
	clear(state.threadGroups)
	clear(state.prObservations)
	state.threads = nil
	state.comments = nil
	state.nestedCoverage = nil
	state.threadGroups = nil
	state.prObservations = nil
	state.counts.RetainedThreads = 0
	state.counts.RetainedComments = 0
	clear(state.issues[:])
	state.issueCount = 0
	state.pinnedHead = domain.SHA{}
	state.pinnedObservedAt = time.Time{}
	if state.lease != nil {
		state.lease.Release()
	}
	state.released = true
}

func (ReviewThreadsCollection) String() string              { return "ReviewThreadsCollection(<retained evidence>)" }
func (collection ReviewThreadsCollection) GoString() string { return collection.String() }
func (collection ReviewThreadsCollection) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, collection.String())
}

// ReviewThreadsCollectionError is a fixed safe summary of partial or fatal
// acquisition. It never wraps an upstream message or body.
type ReviewThreadsCollectionError struct {
	issue ThreadIssueKind
	class ErrorClass
	fatal bool
}

func (err *ReviewThreadsCollectionError) Error() string {
	if err == nil {
		return "review threads collection failed"
	}
	if err.fatal {
		return "review threads collection failed fatally"
	}
	return "review threads collection is incomplete"
}
func (err *ReviewThreadsCollectionError) IssueKind() ThreadIssueKind {
	if err == nil {
		return ""
	}
	return err.issue
}
func (err *ReviewThreadsCollectionError) FailureClass() ErrorClass {
	if err == nil {
		return ""
	}
	return err.class
}
func (err *ReviewThreadsCollectionError) Fatal() bool      { return err != nil && err.fatal }
func (err *ReviewThreadsCollectionError) String() string   { return err.Error() }
func (err *ReviewThreadsCollectionError) GoString() string { return err.Error() }
func (err *ReviewThreadsCollectionError) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, err.Error())
}

type threadRetention struct {
	threadBytes  int64
	nestedBytes  int64
	logicalBytes int64
	commentBytes int64
	prBytes      int64
	stringBytes  int64
	indexBytes   int64
	cursorBytes  int64
	pendingBytes int64
}

type threadIndexes struct {
	byNodeID            map[string][]int
	byCommentNodeID     map[string][]int
	byCommentDatabaseID map[string][]int
}

func threadCollectionReservationSize() (int64, bool) {
	stateBytes := int64(unsafe.Sizeof(reviewThreadsCollectionState{}))
	collectionBytes := int64(unsafe.Sizeof(ReviewThreadsCollection{}))
	if stateBytes <= 0 || collectionBytes <= 0 || stateBytes > math.MaxInt64-collectionBytes ||
		stateBytes+collectionBytes > math.MaxInt64-threadCollectionScratch {
		return 0, false
	}
	return stateBytes + collectionBytes + threadCollectionScratch, true
}

func cloneThreadObservation(thread ReviewThreadObservation) ReviewThreadObservation {
	thread.nodeID = cloneThreadString(thread.nodeID)
	thread.subjectType = cloneThreadString(thread.subjectType)
	thread.diffSide = cloneThreadString(thread.diffSide)
	thread.startDiffSide = cloneThreadString(thread.startDiffSide)
	if thread.path.state == ThreadFieldValid {
		thread.path.value, _ = domain.NewRepoPath(strings.Clone(thread.path.value.String()))
	}
	return thread
}

func cloneThreadCommentObservation(comment ReviewThreadCommentObservation) ReviewThreadCommentObservation {
	comment.nodeID = cloneThreadString(comment.nodeID)
	comment.databaseID = cloneThreadString(comment.databaseID)
	comment.replyToNodeID = cloneThreadString(comment.replyToNodeID)
	if comment.authorLogin.state == ThreadFieldValid {
		value, ok := comment.authorLogin.value.Value()
		if ok {
			cloned, err := ports.NewAuthorLogin(strings.Clone(value))
			if err == nil {
				comment.authorLogin.value = cloned
			}
		}
	}
	return comment
}

func cloneThreadString(field ThreadField[string]) ThreadField[string] {
	if field.state == ThreadFieldValid || field.state == ThreadFieldUnsupported {
		field.value = strings.Clone(field.value)
	}
	return field
}

func threadObservationStringBytes(thread ReviewThreadObservation) int64 {
	var total int64
	add := func(size int) bool {
		if size <= 0 {
			return true
		}
		if total > math.MaxInt64-int64(size) {
			return false
		}
		total += int64(size)
		return true
	}
	if thread.nodeID.state == ThreadFieldValid && !add(len(thread.nodeID.value)) {
		return -1
	}
	if thread.path.state == ThreadFieldValid && !add(len(thread.path.value.String())) {
		return -1
	}
	if (thread.subjectType.state == ThreadFieldValid || thread.subjectType.state == ThreadFieldUnsupported) && !add(len(thread.subjectType.value)) {
		return -1
	}
	if (thread.diffSide.state == ThreadFieldValid || thread.diffSide.state == ThreadFieldUnsupported) && !add(len(thread.diffSide.value)) {
		return -1
	}
	if (thread.startDiffSide.state == ThreadFieldValid || thread.startDiffSide.state == ThreadFieldUnsupported) && !add(len(thread.startDiffSide.value)) {
		return -1
	}
	return total
}

func threadCommentStringBytes(comment ReviewThreadCommentObservation) int64 {
	var total int64
	add := func(size int) bool {
		if size <= 0 {
			return true
		}
		if total > math.MaxInt64-int64(size) {
			return false
		}
		total += int64(size)
		return true
	}
	if comment.nodeID.state == ThreadFieldValid && !add(len(comment.nodeID.value)) {
		return -1
	}
	if comment.databaseID.state == ThreadFieldValid && !add(len(comment.databaseID.value)) {
		return -1
	}
	if comment.replyToNodeID.state == ThreadFieldValid && !add(len(comment.replyToNodeID.value)) {
		return -1
	}
	if comment.authorLogin.state == ThreadFieldValid {
		if value, ok := comment.authorLogin.value.Value(); ok && !add(len(value)) {
			return -1
		}
	}
	return total
}

func threadPRObservationStringBytes(observation ThreadPRObservation) int64 {
	var total int64
	if observation.nodeID.state == ThreadFieldValid {
		total += int64(len(observation.nodeID.value))
	}
	if observation.headSHA.state == ThreadFieldValid {
		total += int64(len(observation.headSHA.value.String()))
	}
	return total
}

func (state *reviewThreadsCollectionState) addIssue(kind ThreadIssueKind, impact ThreadIssueImpact, scope ThreadIssueScope,
	class ErrorClass, page, threadIndex, position int, count uint64) {
	if state == nil || kind == "" {
		return
	}
	if count == 0 {
		count = 1
	}
	candidate := ReviewThreadIssue{kind: kind, impact: impact, scope: scope, class: class,
		page: page, threadIndex: threadIndex, position: position, count: count}
	if impact != ThreadIssueFatalFailure && isThreadTerminalWorkIssue(kind, class) {
		state.terminalIssue = candidate
		state.hasTerminalIssue = true
	}
	if impact == ThreadIssueFatalFailure {
		state.fatalIssue = candidate
		state.hasFatalIssue = true
	}
	for index := 0; index < state.issueCount; index++ {
		issue := &state.issues[index]
		if sameThreadIssueKey(*issue, candidate) {
			if math.MaxUint64-issue.count < count {
				issue.count = math.MaxUint64
			} else {
				issue.count += count
			}
			if threadIssueImpactRank(impact) > threadIssueImpactRank(issue.impact) {
				issue.impact = impact
			}
			if issue.class == "" {
				issue.class = class
			}
			if impact == ThreadIssueFatalFailure {
				state.fatalIssue = *issue
			}
			return
		}
	}
	if state.issueCount >= len(state.issues) {
		return
	}
	state.issues[state.issueCount] = candidate
	state.issueCount++
}

func isThreadTerminalWorkIssue(kind ThreadIssueKind, class ErrorClass) bool {
	return kind == ThreadIssueCanceled || kind == ThreadIssueDeadline || kind == ThreadIssueResourceLimit ||
		class == ErrorCanceled || class == ErrorDeadline || class == ErrorResourceLimit
}

func sameThreadIssueKey(left, right ReviewThreadIssue) bool {
	return left.kind == right.kind && left.scope == right.scope && left.page == right.page &&
		left.threadIndex == right.threadIndex && left.position == right.position
}

func threadIssueImpactRank(impact ThreadIssueImpact) int {
	switch impact {
	case ThreadIssueFatalFailure:
		return 3
	case ThreadIssueCoverageGap:
		return 2
	case ThreadIssueRecordLimitation:
		return 1
	default:
		return 0
	}
}

func appendThreadIndex(indexes map[string][]int, key string, index int) map[string][]int {
	if indexes == nil {
		indexes = make(map[string][]int)
	}
	indexes[key] = append(indexes[key], index)
	return indexes
}
