package github

import (
	"math"
	"strings"
	"time"
	"unsafe"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func newReviewThreadsCollection(identity ports.PRIdentity, started time.Time, budget *PayloadBudget) (*ReviewThreadsCollection, error) {
	reserve, ok := threadCollectionReservationSize()
	if !ok || budget == nil {
		return diagnosticReviewThreadsCollection(started, ThreadCollectionPartial, ThreadIssueResourceLimit, ErrorResourceLimit),
			transportError(ErrorResourceLimit, OperationBudget, 0, 0)
	}
	lease, err := budget.Reserve(reserve)
	if err != nil {
		return diagnosticReviewThreadsCollection(started, ThreadCollectionPartial, ThreadIssueResourceLimit, ErrorResourceLimit), err
	}
	state := &reviewThreadsCollectionState{coverage: ThreadCollectionPartial, captureStartedAt: started, lease: lease,
		pinnedObservedAt: identity.ObservedAt()}
	if head := identity.HeadSHA(); head.Valid() {
		state.pinnedHead, _ = domain.ParseSHA(strings.Clone(head.String()))
	}
	return &ReviewThreadsCollection{state: state}, nil
}

func diagnosticReviewThreadsCollection(started time.Time, coverage ThreadCollectionCoverage, issue ThreadIssueKind, class ErrorClass) *ReviewThreadsCollection {
	state := &reviewThreadsCollectionState{coverage: coverage, captureStartedAt: started}
	state.addIssue(issue, ThreadIssueCoverageGap, ThreadIssueScopeOuter, class, 0, -1, 0, 1)
	return &ReviewThreadsCollection{state: state}
}

func fatalReviewThreadsCollection(budget *PayloadBudget, issue ThreadIssueKind, class ErrorClass) *ReviewThreadsCollection {
	state := &reviewThreadsCollectionState{coverage: ThreadCollectionFatal}
	collection := &ReviewThreadsCollection{state: state}
	if reserve, ok := threadCollectionReservationSize(); ok && budget != nil {
		state.lease, _ = budget.Reserve(reserve)
	}
	state.addIssue(issue, ThreadIssueFatalFailure, ThreadIssueScopePR, class, 0, -1, 0, 1)
	return collection
}

func finishReviewThreadsCollection(now func() time.Time, state *reviewThreadsCollectionState) {
	if state == nil {
		return
	}
	finished := time.Time{}
	if now != nil {
		finished = now().UTC()
	}
	if finished.IsZero() || finished.Before(state.captureStartedAt) {
		state.addIssue(ThreadIssueInvalidCaptureTime, ThreadIssueFatalFailure, ThreadIssueScopePR,
			ErrorInvalidResponse, 0, -1, 0, 1)
		state.coverage = ThreadCollectionFatal
		finished = state.captureStartedAt
	}
	state.captureFinishedAt = finished
	for index := 0; index < state.issueCount; index++ {
		issue := state.issues[index]
		if issue.impact == ThreadIssueFatalFailure {
			state.coverage = ThreadCollectionFatal
			return
		}
		if issue.impact == ThreadIssueCoverageGap && state.coverage != ThreadCollectionFatal {
			state.coverage = ThreadCollectionPartial
		}
	}
}

func reviewThreadsError(state *reviewThreadsCollectionState) error {
	if state == nil {
		return &ReviewThreadsCollectionError{issue: ThreadIssueInvalidResponse, class: ErrorInvalidResponse, fatal: true}
	}
	for index := 0; index < state.issueCount; index++ {
		issue := state.issues[index]
		if state.coverage == ThreadCollectionFatal && issue.impact == ThreadIssueFatalFailure {
			return &ReviewThreadsCollectionError{issue: issue.kind, class: issue.class, fatal: true}
		}
	}
	if state.coverage == ThreadCollectionPartial {
		for index := 0; index < state.issueCount; index++ {
			issue := state.issues[index]
			if issue.impact != ThreadIssueFatalFailure {
				return &ReviewThreadsCollectionError{issue: issue.kind, class: issue.class}
			}
		}
		return &ReviewThreadsCollectionError{issue: ThreadIssueInvalidResponse, class: ErrorInvalidResponse}
	}
	if state.coverage == ThreadCollectionFatal {
		return &ReviewThreadsCollectionError{issue: ThreadIssueInvalidResponse, class: ErrorInvalidResponse, fatal: true}
	}
	return nil
}

func clearReviewThreadEvidence(state *reviewThreadsCollectionState) {
	if state == nil {
		return
	}
	clear(state.threads)
	clear(state.comments)
	clear(state.nestedCoverage)
	clear(state.prObservations)
	state.threads = nil
	state.comments = nil
	state.nestedCoverage = nil
	state.prObservations = nil
	state.counts.RetainedThreads = 0
	state.counts.RetainedComments = 0
	state.counts.CompleteNestedConnections = 0
	state.counts.IncompleteNestedConnections = 0
	state.pinnedHead = domain.SHA{}
	state.pinnedObservedAt = time.Time{}
	if state.lease != nil {
		state.lease.Release()
		state.lease = nil
	}
}

type threadCursorTracker struct {
	values       [requestCountLimit]string
	count        int
	chargedBytes int64
}

func newThreadCursorTracker() threadCursorTracker { return threadCursorTracker{} }

func (tracker *threadCursorTracker) contains(value string) bool {
	if tracker == nil {
		return false
	}
	for index := 0; index < tracker.count; index++ {
		if tracker.values[index] == value {
			return true
		}
	}
	return false
}

func (tracker *threadCursorTracker) add(value string, state *reviewThreadsCollectionState, retention *threadRetention) bool {
	if tracker == nil || state == nil || retention == nil || state.lease == nil || tracker.count >= len(tracker.values) ||
		tracker.contains(value) {
		return false
	}
	charge := int64(len(value)) + threadIndexEntryBytes
	if charge < threadIndexEntryBytes || state.lease.Grow(charge) != nil {
		return false
	}
	tracker.values[tracker.count] = strings.Clone(value)
	tracker.count++
	retention.cursorBytes += charge
	tracker.chargedBytes += charge
	return true
}

func (tracker *threadCursorTracker) release(state *reviewThreadsCollectionState, retention *threadRetention) {
	if tracker == nil {
		return
	}
	for index := 0; index < tracker.count; index++ {
		tracker.values[index] = ""
	}
	tracker.count = 0
	if state != nil && state.lease != nil && retention != nil && tracker.chargedBytes > 0 {
		if state.lease.shrink(tracker.chargedBytes) == nil {
			retention.cursorBytes -= tracker.chargedBytes
			tracker.chargedBytes = 0
		}
	}
}

func reserveThreadSlice[T any](state *reviewThreadsCollectionState, slice *[]T, needed int, accounted *int64) bool {
	if state == nil || state.lease == nil || slice == nil || accounted == nil || needed < 0 {
		return false
	}
	if needed <= cap(*slice) {
		return true
	}
	newCapacity := cap(*slice) * 2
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
	var zero T
	unit := int64(unsafe.Sizeof(zero))
	if unit <= 0 || int64(newCapacity) > math.MaxInt64/unit {
		return false
	}
	newBytes := int64(newCapacity) * unit
	oldBytes := int64(cap(*slice)) * unit
	if state.lease.Grow(newBytes) != nil {
		return false
	}
	previous := *slice
	replacement := make([]T, len(previous), newCapacity)
	copy(replacement, previous)
	clear(previous)
	*slice = replacement
	if oldBytes > 0 {
		if state.lease.shrink(oldBytes) != nil {
			*accounted += newBytes
			return false
		}
	}
	*accounted += newBytes - oldBytes
	return true
}

func retainThreadObservation(state *reviewThreadsCollectionState, retention *threadRetention, indexes *threadIndexes,
	page int, observation ReviewThreadObservation) (int, bool, bool, bool, bool) {
	if state == nil || state.lease == nil || retention == nil || indexes == nil {
		return -1, false, false, false, false
	}
	knownID := observation.nodeID.state == ThreadFieldValid && validOpaqueValue(observation.nodeID.value, maxGraphQLThreadIDBytes, false)
	if knownID {
		if duplicate := findExactThreadDuplicate(state, indexes, observation); duplicate >= 0 {
			state.counts.ExactDuplicateThreads = saturatingAddInt64(state.counts.ExactDuplicateThreads, 1)
			return duplicate, true, observation.identityConflicted, true, true
		}
	}
	conflicted := false
	newlyConflicted := int64(0)
	if knownID && indexes.byNodeID != nil {
		for _, index := range indexes.byNodeID[observation.nodeID.value] {
			if index < 0 || index >= len(state.threads) {
				continue
			}
			if threadObservationsConflict(state.threads[index], observation) {
				if !state.threads[index].identityConflicted {
					state.threads[index].identityConflicted = true
					newlyConflicted++
				}
				conflicted = true
			}
		}
	}
	if conflicted {
		observation.identityConflicted = true
		newlyConflicted++
		state.counts.ConflictedThreads = saturatingAddInt64(state.counts.ConflictedThreads, newlyConflicted)
	}
	indexCount := 0
	if knownID {
		indexCount = 1
	}
	stringBytes := threadObservationStringBytes(observation)
	indexBytes := int64(indexCount) * threadIndexEntryBytes
	if stringBytes < 0 || indexBytes < 0 || stringBytes > math.MaxInt64-indexBytes {
		return -1, knownID, conflicted, false, false
	}
	if !reserveThreadSlice(state, &state.threads, len(state.threads)+1, &retention.threadBytes) ||
		!reserveThreadSlice(state, &state.nestedCoverage, len(state.nestedCoverage)+1, &retention.nestedBytes) ||
		state.lease.Grow(stringBytes+indexBytes) != nil {
		return -1, knownID, conflicted, false, false
	}
	retention.stringBytes += stringBytes
	retention.indexBytes += indexBytes
	state.threads = append(state.threads, cloneThreadObservation(observation))
	state.nestedCoverage = append(state.nestedCoverage, ThreadEnumerationUnknown)
	index := len(state.threads) - 1
	if knownID {
		indexes.byNodeID = appendThreadIndex(indexes.byNodeID, state.threads[index].nodeID.value, index)
	}
	state.counts.RetainedThreads = int64(len(state.threads))
	if !knownID {
		state.counts.UnusableThreadObservations = saturatingAddInt64(state.counts.UnusableThreadObservations, 1)
		state.counts.PartialThreadIdentities = saturatingAddInt64(state.counts.PartialThreadIdentities, 1)
	}
	return index, knownID, conflicted, false, true
}

func findExactThreadDuplicate(state *reviewThreadsCollectionState, indexes *threadIndexes, candidate ReviewThreadObservation) int {
	if state == nil || indexes == nil || candidate.nodeID.state != ThreadFieldValid || !threadDedupSafe(candidate) || indexes.byNodeID == nil {
		return -1
	}
	for _, index := range indexes.byNodeID[candidate.nodeID.value] {
		if index >= 0 && index < len(state.threads) && threadObservationsEqual(state.threads[index], candidate) {
			return index
		}
	}
	return -1
}

func threadDedupSafe(thread ReviewThreadObservation) bool {
	return !threadHasUnsafeForDedup(thread)
}

func threadHasUnsafeForDedup(thread ReviewThreadObservation) bool {
	fields := []ThreadFieldState{thread.nodeID.state, thread.resolved.state, thread.outdated.state, thread.path.state,
		thread.subjectType.state, thread.diffSide.state, thread.startDiffSide.state, thread.originalLine.state, thread.originalStartLine.state}
	for _, state := range fields {
		if state == ThreadFieldInvalid || state == ThreadFieldLimited || state == ThreadFieldError || state == ThreadFieldConflict {
			return true
		}
	}
	return thread.observationConflicted
}

func threadObservationsEqual(left, right ReviewThreadObservation) bool {
	left.identityConflicted, right.identityConflicted = false, false
	left.observationConflicted, right.observationConflicted = false, false
	return left == right && threadDedupSafe(left) && threadDedupSafe(right)
}

func threadObservationsConflict(left, right ReviewThreadObservation) bool {
	return fieldConflict(left.resolved, right.resolved) || fieldConflict(left.outdated, right.outdated) ||
		fieldConflict(left.path, right.path) || fieldConflict(left.subjectType, right.subjectType) ||
		fieldConflict(left.diffSide, right.diffSide) || fieldConflict(left.startDiffSide, right.startDiffSide) ||
		fieldConflict(left.originalLine, right.originalLine) || fieldConflict(left.originalStartLine, right.originalStartLine)
}

func fieldConflict[T comparable](left, right ThreadField[T]) bool {
	if !threadFieldHasValue(left.state) || !threadFieldHasValue(right.state) {
		return false
	}
	return left.state != right.state || left.value != right.value
}

func threadFieldHasValue(state ThreadFieldState) bool {
	return state == ThreadFieldValid || state == ThreadFieldUnsupported || state == ThreadFieldNull
}

func recordThreadPRObservation(state *reviewThreadsCollectionState, retention *threadRetention, identity ports.PRIdentity,
	observation ThreadPRObservation) bool {
	if state == nil || retention == nil || state.lease == nil {
		return false
	}
	identityConflict, headConflict := false, false
	for index := range state.prObservations {
		previous := &state.prObservations[index]
		if previous.nodeID.state == ThreadFieldValid && observation.nodeID.state == ThreadFieldValid && previous.nodeID.value != observation.nodeID.value {
			previous.identityConflict = true
			identityConflict = true
		}
		if previous.headSHA.state == ThreadFieldValid && observation.headSHA.state == ThreadFieldValid && previous.headSHA.value != observation.headSHA.value {
			previous.headConflict = true
			headConflict = true
		}
	}
	if identityConflict {
		observation.identityConflict = true
		state.addIssue(ThreadIssuePullRequestIDConflict, ThreadIssueCoverageGap, ThreadIssueScopePR,
			ErrorInvalidResponse, observation.page, -1, 0, 1)
	}
	if headConflict {
		observation.headConflict = true
		state.addIssue(ThreadIssueHeadConflict, ThreadIssueCoverageGap, ThreadIssueScopePR,
			ErrorInvalidResponse, observation.page, -1, 0, 1)
	}
	if observation.nodeID.state != ThreadFieldValid || observation.headSHA.state != ThreadFieldValid {
		state.addIssue(ThreadIssueFieldUnavailable, ThreadIssueCoverageGap, ThreadIssueScopePR,
			ErrorInvalidResponse, observation.page, -1, 0, 1)
	}
	if head, ok := observation.headSHA.Value(); ok && head != identity.HeadSHA() {
		observation.headConflict = true
		state.addIssue(ThreadIssueHeadMismatch, ThreadIssueCoverageGap, ThreadIssueScopePR,
			ErrorInvalidResponse, observation.page, -1, 0, 1)
	}
	stringBytes := threadPRObservationStringBytes(observation)
	if stringBytes < 0 || !reserveThreadSlice(state, &state.prObservations, len(state.prObservations)+1, &retention.prBytes) ||
		state.lease.Grow(stringBytes) != nil {
		state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopePR,
			ErrorResourceLimit, observation.page, -1, 0, 1)
		return identityConflict
	}
	if observation.nodeID.state == ThreadFieldValid {
		observation.nodeID.value = strings.Clone(observation.nodeID.value)
	}
	if observation.headSHA.state == ThreadFieldValid {
		observation.headSHA.value, _ = domain.ParseSHA(strings.Clone(observation.headSHA.value.String()))
	}
	retention.stringBytes += stringBytes
	state.prObservations = append(state.prObservations, observation)
	return identityConflict
}

func setThreadNestedCoverage(state *reviewThreadsCollectionState, threadIndex int, coverage ThreadEnumerationCoverage) {
	if state == nil || threadIndex < 0 || threadIndex >= len(state.nestedCoverage) ||
		(coverage != ThreadEnumerationComplete && coverage != ThreadEnumerationPartial) {
		return
	}
	previous := state.nestedCoverage[threadIndex]
	if previous == coverage {
		return
	}
	if previous == ThreadEnumerationComplete && state.counts.CompleteNestedConnections > 0 {
		state.counts.CompleteNestedConnections--
	}
	if previous == ThreadEnumerationPartial && state.counts.IncompleteNestedConnections > 0 {
		state.counts.IncompleteNestedConnections--
	}
	state.nestedCoverage[threadIndex] = coverage
	if coverage == ThreadEnumerationComplete {
		state.counts.CompleteNestedConnections = saturatingAddInt64(state.counts.CompleteNestedConnections, 1)
	} else {
		state.counts.IncompleteNestedConnections = saturatingAddInt64(state.counts.IncompleteNestedConnections, 1)
	}
}

func retainThreadComment(state *reviewThreadsCollectionState, retention *threadRetention, indexes *threadIndexes,
	page, threadIndex int, observation ReviewThreadCommentObservation) bool {
	if state == nil || retention == nil || indexes == nil || state.lease == nil {
		return false
	}
	observation.threadIndex = threadIndex
	if observation.replyToNodeID.state == ThreadFieldNull {
		state.counts.KnownRoots = saturatingAddInt64(state.counts.KnownRoots, 1)
	} else if observation.replyToNodeID.state == ThreadFieldValid {
		state.counts.KnownReplies = saturatingAddInt64(state.counts.KnownReplies, 1)
	} else {
		state.counts.UnknownRelationships = saturatingAddInt64(state.counts.UnknownRelationships, 1)
	}
	if hasInvalidThreadCommentField(observation) || hasMissingThreadCommentField(observation) {
		if hasInvalidThreadCommentField(observation) {
			state.counts.InvalidCommentObservations = saturatingAddInt64(state.counts.InvalidCommentObservations, 1)
		}
		state.addIssue(ThreadIssueFieldUnavailable, ThreadIssueRecordLimitation, ThreadIssueScopeField,
			ErrorInvalidResponse, page, threadIndex, 0, 1)
	}
	knownID := observation.nodeID.state == ThreadFieldValid && validOpaqueValue(observation.nodeID.value, maxReviewCommentNodeIDBytes, false)
	if !knownID {
		state.counts.UnusableCommentObservations = saturatingAddInt64(state.counts.UnusableCommentObservations, 1)
		state.counts.PartialCommentIdentities = saturatingAddInt64(state.counts.PartialCommentIdentities, 1)
		state.addIssue(ThreadIssueInvalidCommentIdentity, ThreadIssueCoverageGap, ThreadIssueScopeNested,
			ErrorInvalidResponse, page, threadIndex, 0, 1)
	}
	if knownID {
		if duplicate := findExactThreadCommentDuplicate(state, indexes, observation); duplicate >= 0 {
			state.counts.ExactDuplicateComments = saturatingAddInt64(state.counts.ExactDuplicateComments, 1)
			return true
		}
	}
	conflicted := false
	newlyConflicted := int64(0)
	if knownID && indexes.byCommentNodeID != nil {
		for _, index := range indexes.byCommentNodeID[observation.nodeID.value] {
			if index < 0 || index >= len(state.comments) {
				continue
			}
			if threadCommentObservationsConflict(state.comments[index], observation) {
				if !state.comments[index].identityConflicted {
					state.comments[index].identityConflicted = true
					newlyConflicted++
				}
				conflicted = true
			}
		}
	}
	if observation.databaseID.state == ThreadFieldValid && indexes.byCommentDatabaseID != nil {
		for _, index := range indexes.byCommentDatabaseID[observation.databaseID.value] {
			if index >= 0 && index < len(state.comments) && state.comments[index].nodeID != observation.nodeID {
				if !state.comments[index].identityConflicted {
					state.comments[index].identityConflicted = true
					newlyConflicted++
				}
				conflicted = true
			}
		}
	}
	if conflicted {
		observation.identityConflicted = true
		newlyConflicted++
		state.counts.ConflictedComments = saturatingAddInt64(state.counts.ConflictedComments, newlyConflicted)
		state.addIssue(ThreadIssueCommentIdentityConflict, ThreadIssueCoverageGap, ThreadIssueScopeNested,
			ErrorInvalidResponse, page, threadIndex, 0, uint64(newlyConflicted))
	}
	indexCount := 0
	if knownID {
		indexCount++
	}
	if observation.databaseID.state == ThreadFieldValid {
		indexCount++
	}
	stringBytes := threadCommentStringBytes(observation)
	indexBytes := int64(indexCount) * threadIndexEntryBytes
	if stringBytes < 0 || indexBytes < 0 || stringBytes > math.MaxInt64-indexBytes ||
		!reserveThreadSlice(state, &state.comments, len(state.comments)+1, &retention.commentBytes) ||
		state.lease.Grow(stringBytes+indexBytes) != nil {
		return false
	}
	retention.stringBytes += stringBytes
	retention.indexBytes += indexBytes
	state.comments = append(state.comments, cloneThreadCommentObservation(observation))
	index := len(state.comments) - 1
	if knownID {
		indexes.byCommentNodeID = appendThreadIndex(indexes.byCommentNodeID, state.comments[index].nodeID.value, index)
	}
	if state.comments[index].databaseID.state == ThreadFieldValid {
		indexes.byCommentDatabaseID = appendThreadIndex(indexes.byCommentDatabaseID, state.comments[index].databaseID.value, index)
	}
	state.counts.RetainedComments = int64(len(state.comments))
	return true
}

func findExactThreadCommentDuplicate(state *reviewThreadsCollectionState, indexes *threadIndexes, candidate ReviewThreadCommentObservation) int {
	if state == nil || indexes == nil || candidate.nodeID.state != ThreadFieldValid ||
		threadCommentHasUnsafeForDedup(candidate) || indexes.byCommentNodeID == nil {
		return -1
	}
	for _, index := range indexes.byCommentNodeID[candidate.nodeID.value] {
		if index < 0 || index >= len(state.comments) {
			continue
		}
		previous := state.comments[index]
		if previous.threadIndex == candidate.threadIndex && !threadCommentHasUnsafeForDedup(previous) &&
			threadCommentObservationsEqual(previous, candidate) {
			return index
		}
	}
	return -1
}

func threadCommentHasUnsafeForDedup(comment ReviewThreadCommentObservation) bool {
	states := []ThreadFieldState{comment.nodeID.state, comment.databaseID.state, comment.authorLogin.state,
		comment.createdAt.state, comment.replyToNodeID.state}
	for _, state := range states {
		if state == ThreadFieldInvalid || state == ThreadFieldLimited || state == ThreadFieldError || state == ThreadFieldConflict {
			return true
		}
	}
	return false
}

func threadCommentObservationsEqual(left, right ReviewThreadCommentObservation) bool {
	left.identityConflicted, right.identityConflicted = false, false
	return left == right
}

func threadCommentObservationsConflict(left, right ReviewThreadCommentObservation) bool {
	return fieldConflict(left.nodeID, right.nodeID) || fieldConflict(left.databaseID, right.databaseID) ||
		fieldConflict(left.authorLogin, right.authorLogin) || fieldConflict(left.createdAt, right.createdAt) ||
		fieldConflict(left.replyToNodeID, right.replyToNodeID) || left.threadIndex != right.threadIndex
}

func hasInvalidThreadCommentField(comment ReviewThreadCommentObservation) bool {
	states := []ThreadFieldState{comment.nodeID.state, comment.databaseID.state, comment.authorLogin.state,
		comment.createdAt.state, comment.replyToNodeID.state}
	for _, state := range states {
		if state == ThreadFieldInvalid || state == ThreadFieldLimited || state == ThreadFieldError {
			return true
		}
	}
	return comment.createdAt.state == ThreadFieldNull
}

func hasMissingThreadCommentField(comment ReviewThreadCommentObservation) bool {
	states := []ThreadFieldState{comment.nodeID.state, comment.databaseID.state, comment.authorLogin.state,
		comment.createdAt.state, comment.replyToNodeID.state}
	for _, state := range states {
		if state == ThreadFieldMissing {
			return true
		}
	}
	return false
}

func mergeThreadObservation(state *reviewThreadsCollectionState, threadIndex int, observed ReviewThreadObservation, page int) {
	if state == nil || threadIndex < 0 || threadIndex >= len(state.threads) {
		return
	}
	current := &state.threads[threadIndex]
	mergeThreadField(&current.resolved, observed.resolved)
	mergeThreadField(&current.outdated, observed.outdated)
	mergeThreadField(&current.path, observed.path)
	mergeThreadField(&current.subjectType, observed.subjectType)
	mergeThreadField(&current.diffSide, observed.diffSide)
	mergeThreadField(&current.startDiffSide, observed.startDiffSide)
	mergeThreadField(&current.originalLine, observed.originalLine)
	mergeThreadField(&current.originalStartLine, observed.originalStartLine)
	if threadObservationHasConflict(*current) && !current.observationConflicted {
		current.observationConflicted = true
		state.counts.ConflictedThreads = saturatingAddInt64(state.counts.ConflictedThreads, 1)
		state.addIssue(ThreadIssueThreadObservationConflict, ThreadIssueCoverageGap, ThreadIssueScopeThread,
			ErrorInvalidResponse, page, threadIndex, 0, 1)
	}
}

func mergeThreadField[T comparable](current *ThreadField[T], observed ThreadField[T]) {
	if current == nil || !threadFieldHasValue(observed.state) {
		return
	}
	if !threadFieldHasValue(current.state) {
		if current.state == ThreadFieldMissing || current.state == ThreadFieldInvalid || current.state == ThreadFieldLimited {
			*current = observed
		}
		return
	}
	if fieldConflict(*current, observed) {
		*current = ThreadField[T]{state: ThreadFieldConflict}
	}
}

func threadObservationHasConflict(thread ReviewThreadObservation) bool {
	return thread.resolved.state == ThreadFieldConflict || thread.outdated.state == ThreadFieldConflict ||
		thread.path.state == ThreadFieldConflict || thread.subjectType.state == ThreadFieldConflict ||
		thread.diffSide.state == ThreadFieldConflict || thread.startDiffSide.state == ThreadFieldConflict ||
		thread.originalLine.state == ThreadFieldConflict || thread.originalStartLine.state == ThreadFieldConflict
}

func clearThreadIndexes(indexes *threadIndexes) {
	if indexes == nil {
		return
	}
	for key := range indexes.byNodeID {
		delete(indexes.byNodeID, key)
	}
	for key := range indexes.byCommentNodeID {
		delete(indexes.byCommentNodeID, key)
	}
	for key := range indexes.byCommentDatabaseID {
		delete(indexes.byCommentDatabaseID, key)
	}
	*indexes = threadIndexes{}
}
