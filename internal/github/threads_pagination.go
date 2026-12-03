package github

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash"
	"io"
	"math"
	"unsafe"

	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

// CollectReviewThreads uses the fixed C06 GraphQL operations and the earlier
// C07 public identity. Traversal is sequential: for each outer page it first
// consumes each thread's embedded comments connection, follows that thread's
// nested pages, then advances the outer cursor. This bounds concurrent work
// and retains earlier observations when one nested connection fails.
func (source *IdentitySource) CollectReviewThreads(ctx context.Context, identity ports.PRIdentity) (*ReviewThreadsCollection, error) {
	return source.CollectReviewThreadsWithAdmissions(ctx, identity, ports.NewReviewThreadAdmission(),
		ports.NewReviewCommentAdmission())
}

// CollectReviewThreadsWithAdmission uses the supplied invocation-wide quota
// for all embedded and nested comment connections. It never creates a local
// allowance or resets consumed admissions.
func (source *IdentitySource) CollectReviewThreadsWithAdmission(ctx context.Context, identity ports.PRIdentity,
	commentAdmission ports.ReviewCommentAdmission) (*ReviewThreadsCollection, error) {
	return source.CollectReviewThreadsWithAdmissions(ctx, identity, ports.NewReviewThreadAdmission(), commentAdmission)
}

// CollectReviewThreadsWithAdmissions consumes the supplied invocation-wide
// thread and comment quotas before semantic decoding. The thread quota remains
// shared across attempts; the comment quota remains independent.
func (source *IdentitySource) CollectReviewThreadsWithAdmissions(ctx context.Context, identity ports.PRIdentity,
	threadAdmission ports.ReviewThreadAdmission, commentAdmission ports.ReviewCommentAdmission,
) (*ReviewThreadsCollection, error) {
	if source == nil || source.client == nil || source.client.budget == nil || source.now == nil {
		collection := fatalReviewThreadsCollection(nil, ThreadIssueInvalidIdentity, ErrorInvalidInput)
		return collection, &ReviewThreadsCollectionError{issue: ThreadIssueInvalidIdentity, class: ErrorInvalidInput, fatal: true}
	}
	budget := source.client.budget
	if !identity.Valid() || identity.Visibility() != ports.VisibilityPublic || !identity.Target().Valid() ||
		!identity.HeadSHA().Valid() || identity.ObservedAt().IsZero() || ctx == nil {
		collection := fatalReviewThreadsCollection(budget.RetainedPayloads(), ThreadIssueInvalidIdentity, ErrorInvalidInput)
		return collection, &ReviewThreadsCollectionError{issue: ThreadIssueInvalidIdentity, class: ErrorInvalidInput, fatal: true}
	}
	if threadAdmission == nil || commentAdmission == nil {
		collection := fatalReviewThreadsCollection(budget.RetainedPayloads(), ThreadIssueResourceLimit, ErrorResourceLimit)
		return collection, &ReviewThreadsCollectionError{issue: ThreadIssueResourceLimit, class: ErrorResourceLimit, fatal: true}
	}
	started := source.now().UTC()
	if started.IsZero() {
		collection := fatalReviewThreadsCollection(budget.RetainedPayloads(), ThreadIssueInvalidCaptureTime, ErrorInvalidResponse)
		return collection, &ReviewThreadsCollectionError{issue: ThreadIssueInvalidCaptureTime, class: ErrorInvalidResponse, fatal: true}
	}
	collection, createErr := newReviewThreadsCollection(identity, started, budget.RetainedPayloads())
	if collection == nil || collection.state == nil {
		return collection, &ReviewThreadsCollectionError{issue: ThreadIssueResourceLimit, class: ErrorResourceLimit}
	}
	state := collection.state
	state.counts.AdmissionTracked = true
	state.counts.ThreadAdmissionTracked = true
	if createErr != nil {
		finishReviewThreadsCollection(source.now, state)
		return collection, reviewThreadsError(state)
	}
	if failure := threadWorkError(ctx, budget); failure != nil {
		addThreadWorkIssue(state, failure, ThreadIssueScopeOuter, 0, -1)
		state.outerCoverage = ThreadEnumerationPartial
		finishReviewThreadsCollection(source.now, state)
		return collection, reviewThreadsError(state)
	}

	retention := threadRetention{stringBytes: 40} // C07's pinned SHA is copied into collection provenance.
	indexes := threadIndexes{}
	outerCursors := newThreadCursorTracker()
	nestedCursors := newThreadCursorTracker()
	var cursor *string
	pageNumber := 1
	outerGap := false
	outerTerminal := false
	// The outer connection gets one page probe after exact quota exhaustion;
	// empty nonterminal probes remain unknown and are never followed repeatedly.
	outerExhaustionProbeUsed := false
	threadExhaustionProbeUsed := false
	commentAdmissionExhausted := false
	stopAll := false
	var page decodedOuterThreadPage
	var envelope graphqlEnvelope
	var decodeErr error
	var unlocalizable bool
	var pendingOuterPageBytes int64
	var pageReservationOK bool
	for {
		if threadAdmission.Remaining() == 0 {
			if threadExhaustionProbeUsed {
				state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
					ErrorResourceLimit, pageNumber, -1, 0, 1)
				outerGap = true
				break
			}
			threadExhaustionProbeUsed = true
		}
		if failure := threadWorkError(ctx, budget); failure != nil {
			addThreadWorkIssue(state, failure, ThreadIssueScopeOuter, pageNumber, -1)
			outerGap = true
			break
		}
		if commentAdmission.Remaining() == 0 {
			outerExhaustionProbeUsed = true
		}
		state.counts.OuterPagesRequested = saturatingAddInt64(state.counts.OuterPagesRequested, 1)
		response, requestErr := source.client.ReviewThreads(ctx, identity.Target(), cursor)
		if requestErr != nil {
			kind, class, fatal := threadTransportFailure(requestErr)
			impact := ThreadIssueCoverageGap
			if fatal {
				impact = ThreadIssueFatalFailure
				state.coverage = ThreadCollectionFatal
			}
			state.addIssue(kind, impact, ThreadIssueScopeOuter, class, pageNumber, -1, 0, 1)
			outerGap = true
			break
		}
		pendingOuterPageBytes, pageReservationOK = reserveThreadPageEvidence(state, &retention, response.Payload, true)
		if !pageReservationOK {
			if response.Payload != nil {
				response.Payload.Release()
			}
			state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorResourceLimit, pageNumber, -1, 0, 1)
			outerGap = true
			stopAll = true
			break
		}
		page, envelope, decodeErr, unlocalizable = decodeOuterThreadResponseWithAdmissions(response, pageNumber,
			reviewThreadAcquisitionLimit-state.counts.RawThreadElements, threadAdmission, commentAdmission,
			func() error { return threadWorkError(ctx, budget) })
		state.counts.RawThreadElements = saturatingAddInt64(state.counts.RawThreadElements, page.rawCount)
		state.counts.AdmittedThreadElements = saturatingAddInt64(state.counts.AdmittedThreadElements,
			page.admittedThreadCount)
		state.counts.NormalizedThreadElements = saturatingAddInt64(state.counts.NormalizedThreadElements,
			page.normalizedThreadCount)
		state.counts.UsableThreadElements = saturatingAddInt64(state.counts.UsableThreadElements,
			page.usableThreadCount)
		state.counts.ThreadOverflowWitnesses = saturatingAddInt64(state.counts.ThreadOverflowWitnesses,
			page.threadOverflowWitnesses)
		state.counts.ThreadAdmissionRefusals = saturatingAddInt64(state.counts.ThreadAdmissionRefusals,
			page.threadAdmissionRefusals)
		state.counts.RawCommentElements = saturatingAddInt64(state.counts.RawCommentElements, page.rawCommentCount)
		state.counts.AdmittedCommentElements = saturatingAddInt64(state.counts.AdmittedCommentElements,
			page.admittedCommentCount)
		state.counts.NormalizedCommentElements = saturatingAddInt64(state.counts.NormalizedCommentElements,
			page.normalizedCommentCount)
		state.counts.OverflowWitnesses = saturatingAddInt64(state.counts.OverflowWitnesses,
			page.commentOverflowWitnesses)
		state.counts.AdmissionRefusals = saturatingAddInt64(state.counts.AdmissionRefusals,
			page.commentAdmissionRefusals)
		if accessClass := graphqlOperationAccessClass(envelope, "repository", "pullRequest"); accessClass != "" {
			if decodeErr != nil {
				kind, class := threadDecodeFailure(decodeErr)
				if isThreadTerminalWorkIssue(kind, class) {
					state.addIssue(kind, ThreadIssueCoverageGap, ThreadIssueScopeOuter, class, pageNumber, -1, 0, 1)
					outerGap = true
					stopAll = true
				}
			}
			state.addIssue(threadAccessIssue(accessClass), ThreadIssueFatalFailure, ThreadIssueScopePR,
				accessClass, pageNumber, -1, 0, 1)
			state.coverage = ThreadCollectionFatal
			break
		}
		if decodeErr != nil {
			kind, class := threadDecodeFailure(decodeErr)
			state.addIssue(kind, ThreadIssueCoverageGap, ThreadIssueScopeOuter, class, pageNumber, -1, 0, 1)
			outerGap = true
			stopAll = true
		}
		if envelope.errorsState == graphqlErrorsMalformed {
			state.addIssue(ThreadIssueMalformedErrors, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorInvalidResponse, pageNumber, -1, 0, 1)
			outerGap = true
			break
		}
		if envelope.errorsState == graphqlErrorsPresent {
			state.coverage = ThreadCollectionPartial
			state.addIssue(ThreadIssuePartialGraphQLErrors, ThreadIssueRecordLimitation, ThreadIssueScopeOuter,
				ErrorInvalidResponse, pageNumber, -1, 0, uint64(envelope.errorCount))
		}
		if envelope.dataState == ThreadFieldMissing {
			state.addIssue(ThreadIssueMissingData, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorInvalidResponse, pageNumber, -1, 0, 1)
			outerGap = true
			break
		}
		if envelope.dataState == ThreadFieldNull {
			state.addIssue(ThreadIssueNullData, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorInvalidResponse, pageNumber, -1, 0, 1)
			outerGap = true
			break
		}
		if envelope.dataState != ThreadFieldValid {
			state.addIssue(ThreadIssueInvalidEnvelope, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorInvalidResponse, pageNumber, -1, 0, 1)
			outerGap = true
			break
		}
		if unlocalizable {
			state.addIssue(ThreadIssueUnlocalizableGraphQLError, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorInvalidResponse, pageNumber, -1, 0, 1)
			outerGap = true
			break
		}

		state.counts.OuterPagesDecoded = saturatingAddInt64(state.counts.OuterPagesDecoded, 1)
		admission := recordThreadPRObservation(state, &retention, identity, page.prObservation)
		if !admission.identityTrusted {
			state.coverage = ThreadCollectionPartial
			outerGap = true
			stopAll = true
			break
		}
		prIdentityTrusted := admission.identityTrusted
		if page.nodesState != ThreadFieldValid || !page.connectionUsable {
			state.addIssue(ThreadIssueInvalidConnection, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorInvalidResponse, pageNumber, -1, 0, 1)
			outerGap = true
		} else {
			if page.crossedLimit {
				state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
					ErrorResourceLimit, pageNumber, -1, 0, 1)
				outerGap = true
			}
			if page.commentLimitCrossed {
				state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
					ErrorResourceLimit, pageNumber, -1, 0, 1)
				commentAdmissionExhausted = true
			}
			allowNestedRequests := !page.crossedLimit && !page.commentLimitCrossed && !stopAll && prIdentityTrusted
			for _, node := range page.threads {
				if !node.admitted || !node.normalized {
					outerGap = true
					continue
				}
				if failure := threadWorkError(ctx, budget); failure != nil {
					addThreadWorkIssue(state, failure, ThreadIssueScopeOuter, pageNumber, -1)
					outerGap = true
					stopAll = true
					allowNestedRequests = false
				}
				threadIndex, knownID, conflicted, _, retained := retainThreadObservation(state, &retention, &indexes,
					pageNumber, node.observation)
				if !retained {
					if conflicted {
						state.addIssue(ThreadIssueThreadIdentityConflict, ThreadIssueCoverageGap, ThreadIssueScopeThread,
							ErrorInvalidResponse, pageNumber, threadIndex, node.rawIndex, 1)
					}
					state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeThread,
						ErrorResourceLimit, pageNumber, threadIndex, node.rawIndex, 1)
					outerGap = true
					stopAll = true
					break
				}
				if node.invalid || hasMissingThreadField(node.observation) {
					if node.invalid {
						state.counts.InvalidThreadObservations = saturatingAddInt64(state.counts.InvalidThreadObservations, 1)
					}
					state.addIssue(ThreadIssueFieldUnavailable, ThreadIssueRecordLimitation, ThreadIssueScopeField,
						ErrorInvalidResponse, pageNumber, threadIndex, node.rawIndex, 1)
				}
				if !knownID {
					state.addIssue(ThreadIssueInvalidThreadIdentity, ThreadIssueCoverageGap, ThreadIssueScopeThread,
						ErrorInvalidResponse, pageNumber, threadIndex, node.rawIndex, 1)
					setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
					outerGap = true
					continue
				}
				if conflicted {
					state.addIssue(ThreadIssueThreadIdentityConflict, ThreadIssueCoverageGap, ThreadIssueScopeThread,
						ErrorInvalidResponse, pageNumber, threadIndex, node.rawIndex, 1)
					allowNestedRequests = false
					outerGap = true
				}
				if !prIdentityTrusted {
					allowNestedRequests = false
				}
				if commentAdmissionExhausted {
					allowNestedRequests = false
				}
				if !processThreadCommentConnection(ctx, source, state, &retention, &indexes, identity, commentAdmission, &nestedCursors,
					threadIndex, node.observation.nodeID.value, node.comments, pageNumber, allowNestedRequests,
					&commentAdmissionExhausted) {
					stopAll = true
					outerGap = true
					break
				}
			}
		}
		if page.traversalError {
			outerGap = true
		}
		if stopAll || state.coverage == ThreadCollectionFatal {
			break
		}
		if commentAdmissionExhausted {
			outerGap = true
			break
		}
		if page.crossedLimit {
			break
		}
		hasNext, hasNextKnown := page.hasNext.Value()
		if !hasNextKnown {
			state.addIssue(ThreadIssueOuterIncomplete, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorInvalidResponse, pageNumber, -1, 0, 1)
			outerGap = true
			break
		}
		if !hasNext {
			outerTerminal = true
			break
		}
		if threadAdmission.Remaining() == 0 {
			state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorResourceLimit, pageNumber, -1, 0, 1)
			outerGap = true
			break
		}
		if state.counts.RawThreadElements >= reviewThreadAcquisitionLimit {
			state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorResourceLimit, pageNumber, -1, 0, 1)
			break
		}
		if commentAdmission.Remaining() == 0 {
			if outerExhaustionProbeUsed {
				state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
					ErrorResourceLimit, pageNumber, -1, 0, 1)
				outerGap = true
				break
			}
			outerExhaustionProbeUsed = true
		}
		cursorValue, cursorKnown := page.endCursor.Value()
		if !cursorKnown || !validCursor(&cursorValue) {
			kind := ThreadIssueMissingCursor
			if page.endCursor.state == ThreadFieldInvalid || page.endCursor.state == ThreadFieldLimited {
				kind = ThreadIssueInvalidCursor
			}
			state.addIssue(kind, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorInvalidResponse, pageNumber, -1, 0, 1)
			outerGap = true
			break
		}
		if outerCursors.contains(cursorValue) {
			state.addIssue(ThreadIssueRepeatedCursor, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorInvalidResponse, pageNumber, -1, 0, 1)
			outerGap = true
			break
		}
		if !outerCursors.add(cursorValue, state, &retention) {
			state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorResourceLimit, pageNumber, -1, 0, 1)
			outerGap = true
			break
		}
		cursor = &outerCursors.values[outerCursors.count-1]
		clearDecodedOuterPage(&page)
		envelope = graphqlEnvelope{}
		if !releaseThreadPageEvidence(state, &retention, &pendingOuterPageBytes) {
			state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorResourceLimit, pageNumber, -1, 0, 1)
			outerGap = true
			stopAll = true
			break
		}
		pageNumber++
	}
	clearDecodedOuterPage(&page)
	envelope = graphqlEnvelope{}
	if pendingOuterPageBytes > 0 && !releaseThreadPageEvidence(state, &retention, &pendingOuterPageBytes) {
		state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
			ErrorResourceLimit, pageNumber, -1, 0, 1)
		outerGap = true
	}
	outerCursors.release(state, &retention)
	nestedCursors.release(state, &retention)
	if state.coverage == ThreadCollectionFatal {
		clearThreadIndexes(&indexes)
		clearReviewThreadEvidence(state)
		finishReviewThreadsCollection(source.now, state)
		return collection, reviewThreadsError(state)
	}
	if stopAll {
		outerGap = true
	}
	if outerTerminal && !outerGap {
		state.outerCoverage = ThreadEnumerationComplete
	} else {
		state.outerCoverage = ThreadEnumerationPartial
	}
	clearThreadIndexes(&indexes)
	if retention.indexBytes > 0 && state.lease != nil {
		if state.lease.shrink(retention.indexBytes) == nil {
			retention.indexBytes = 0
		}
	}
	if retention.cursorBytes > 0 && state.lease != nil {
		if state.lease.shrink(retention.cursorBytes) == nil {
			retention.cursorBytes = 0
		}
	}
	if outerGap || state.outerCoverage != ThreadEnumerationComplete || state.counts.IncompleteNestedConnections > 0 ||
		reviewThreadsHaveLimitation(state) {
		state.coverage = ThreadCollectionPartial
	} else {
		state.coverage = ThreadCollectionComplete
	}
	finishReviewThreadsCollection(source.now, state)
	if state.coverage != ThreadCollectionFatal {
		if failure := threadWorkError(ctx, budget); failure != nil {
			addThreadWorkIssue(state, failure, ThreadIssueScopeOuter, pageNumber, -1)
			if state.coverage != ThreadCollectionFatal {
				state.coverage = ThreadCollectionPartial
				state.outerCoverage = ThreadEnumerationPartial
			}
		}
	}
	if state.coverage == ThreadCollectionFatal {
		clearReviewThreadEvidence(state)
	}
	return collection, reviewThreadsError(state)
}

func reviewThreadsHaveLimitation(state *reviewThreadsCollectionState) bool {
	if state == nil {
		return true
	}
	for index := 0; index < state.issueCount; index++ {
		issue := state.issues[index]
		if issue.impact == ThreadIssueCoverageGap || issue.kind == ThreadIssuePartialGraphQLErrors ||
			issue.kind == ThreadIssueFieldUnavailable {
			return true
		}
	}
	return false
}

func processThreadCommentConnection(ctx context.Context, source *IdentitySource, state *reviewThreadsCollectionState,
	retention *threadRetention, indexes *threadIndexes, identity ports.PRIdentity, admission ports.ReviewCommentAdmission,
	cursors *threadCursorTracker,
	threadIndex int, threadID string,
	initial decodedThreadCommentConnection, pageNumber int, allowRequests bool,
	commentAdmissionExhausted *bool) (continueCollection bool) {
	if state == nil || source == nil || source.client == nil || admission == nil || retention == nil || indexes == nil || cursors == nil ||
		threadIndex < 0 || threadIndex >= len(state.threads) {
		return false
	}
	groupIndex := state.threads[threadIndex].identityGroup
	if groupIndex < 0 || groupIndex >= len(state.threadGroups) {
		return false
	}
	nestedPageNumber := 1
	// Nested connections use the same one-page exhausted-cap probe policy as
	// the outer connection, scoped to this thread's comment connection.
	exhaustionProbeUsed := false
	logical := &state.threadGroups[groupIndex]
	var nested decodedNestedThreadPage
	var envelope graphqlEnvelope
	var decodeErr error
	var unlocalizable bool
	var pendingNestedPageBytes int64
	var nestedReservationOK bool
	defer func() {
		clearDecodedNestedPage(&nested)
		envelope = graphqlEnvelope{}
		if pendingNestedPageBytes > 0 && !releaseThreadPageEvidence(state, retention, &pendingNestedPageBytes) {
			state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorResourceLimit, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			continueCollection = false
		}
	}()
	fingerprint := threadCommentConnectionFingerprint(initial)
	repeated := logical.initialSeen
	if !repeated {
		logical.initialSeen = true
		logical.initialFingerprint = fingerprint
	}
	for _, comment := range initial.nodes {
		if failure := threadWorkError(ctx, source.client.budget); failure != nil {
			addThreadWorkIssue(state, failure, ThreadIssueScopeNested, pageNumber, threadIndex)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return false
		}
		if !retainThreadComment(state, retention, indexes, pageNumber, threadIndex, comment) {
			state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorResourceLimit, pageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return false
		}
	}
	if !initial.connectionUsable || initial.nodesState != ThreadFieldValid || initial.enumerationError {
		state.addIssue(ThreadIssueInvalidConnection, ThreadIssueCoverageGap, ThreadIssueScopeNested,
			ErrorInvalidResponse, pageNumber, threadIndex, 0, 1)
		state.addIssue(ThreadIssueNestedIncomplete, ThreadIssueCoverageGap, ThreadIssueScopeNested,
			ErrorInvalidResponse, pageNumber, threadIndex, 0, 1)
		setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
		return true
	}
	if initial.crossedLimit {
		state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
			ErrorResourceLimit, pageNumber, threadIndex, 0, 1)
		setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
		if commentAdmissionExhausted != nil {
			*commentAdmissionExhausted = true
		}
		return true
	}
	if logical.identityConflicted || logical.membershipPartial {
		state.addIssue(ThreadIssueNestedIncomplete, ThreadIssueCoverageGap, ThreadIssueScopeNested,
			ErrorInvalidResponse, pageNumber, threadIndex, 0, 1)
		markThreadMembershipPartial(state, threadIndex)
		return true
	}
	if repeated {
		if logical.initialFingerprint != fingerprint {
			state.addIssue(ThreadIssueNestedIncomplete, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorInvalidResponse, pageNumber, threadIndex, 0, 1)
			markThreadMembershipPartial(state, threadIndex)
		}
		return true
	}
	hasNext, known := initial.hasNext.Value()
	if !known {
		state.addIssue(ThreadIssueNestedIncomplete, ThreadIssueCoverageGap, ThreadIssueScopeNested,
			ErrorInvalidResponse, pageNumber, threadIndex, 0, 1)
		setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
		return true
	}
	if !hasNext {
		setThreadNestedCoverage(state, threadIndex, ThreadEnumerationComplete)
		return true
	}
	if !allowRequests {
		state.addIssue(ThreadIssueNestedIncomplete, ThreadIssueCoverageGap, ThreadIssueScopeNested,
			ErrorInvalidResponse, pageNumber, threadIndex, 0, 1)
		setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
		return true
	}
	cursor, known := initial.endCursor.Value()
	if !known || !validCursor(&cursor) {
		kind := ThreadIssueMissingCursor
		if initial.endCursor.state == ThreadFieldInvalid || initial.endCursor.state == ThreadFieldLimited {
			kind = ThreadIssueInvalidCursor
		}
		state.addIssue(kind, ThreadIssueCoverageGap, ThreadIssueScopeNested,
			ErrorInvalidResponse, pageNumber, threadIndex, 0, 1)
		setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
		return true
	}
	if !cursors.addFor(groupIndex, cursor, state, retention) {
		state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
			ErrorResourceLimit, pageNumber, threadIndex, 0, 1)
		setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
		return false
	}
	for {
		if failure := threadWorkError(ctx, source.client.budget); failure != nil {
			addThreadWorkIssue(state, failure, ThreadIssueScopeNested, nestedPageNumber, threadIndex)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return false
		}
		if admission.Remaining() == 0 {
			exhaustionProbeUsed = true
		}
		state.counts.NestedPagesRequested = saturatingAddInt64(state.counts.NestedPagesRequested, 1)
		response, requestErr := source.client.ThreadComments(ctx, threadID, &cursor)
		if requestErr != nil {
			kind, class, fatal := threadTransportFailure(requestErr)
			impact := ThreadIssueCoverageGap
			if fatal {
				impact = ThreadIssueFatalFailure
				state.coverage = ThreadCollectionFatal
			}
			state.addIssue(kind, impact, ThreadIssueScopeNested, class, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			if fatal || class == ErrorCanceled || class == ErrorDeadline || class == ErrorResourceLimit {
				return false
			}
			return true
		}
		pendingNestedPageBytes, nestedReservationOK = reserveThreadPageEvidence(state, retention, response.Payload, false)
		if !nestedReservationOK {
			if response.Payload != nil {
				response.Payload.Release()
			}
			state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorResourceLimit, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return false
		}
		nested, envelope, decodeErr, unlocalizable = decodeNestedThreadResponse(response, admission,
			func() error { return threadWorkError(ctx, source.client.budget) })
		state.counts.RawCommentElements = saturatingAddInt64(state.counts.RawCommentElements, nested.comments.rawCount)
		state.counts.AdmittedCommentElements = saturatingAddInt64(state.counts.AdmittedCommentElements,
			nested.comments.admittedCount)
		state.counts.NormalizedCommentElements = saturatingAddInt64(state.counts.NormalizedCommentElements,
			nested.comments.normalizedCount)
		state.counts.OverflowWitnesses = saturatingAddInt64(state.counts.OverflowWitnesses,
			nested.comments.overflowWitnesses)
		state.counts.AdmissionRefusals = saturatingAddInt64(state.counts.AdmissionRefusals,
			nested.comments.admissionRefusals)
		if (nested.comments.overflowWitnesses > 0 || nested.comments.admissionRefusals > 0) && commentAdmissionExhausted != nil {
			*commentAdmissionExhausted = true
		}
		if accessClass := graphqlOperationAccessClass(envelope, "node"); accessClass != "" {
			if decodeErr != nil {
				kind, class := threadDecodeFailure(decodeErr)
				if isThreadTerminalWorkIssue(kind, class) {
					state.addIssue(kind, ThreadIssueCoverageGap, ThreadIssueScopeNested, class, nestedPageNumber, threadIndex, 0, 1)
					setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
				}
			}
			state.addIssue(threadAccessIssue(accessClass), ThreadIssueFatalFailure, ThreadIssueScopePR,
				accessClass, nestedPageNumber, threadIndex, 0, 1)
			state.coverage = ThreadCollectionFatal
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return false
		}
		if decodeErr != nil {
			kind, class := threadDecodeFailure(decodeErr)
			state.addIssue(kind, ThreadIssueCoverageGap, ThreadIssueScopeNested, class, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			if isThreadTerminalWorkIssue(kind, class) {
				return false
			}
			return true
		}
		if envelope.errorsState == graphqlErrorsMalformed {
			state.addIssue(ThreadIssueMalformedErrors, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorInvalidResponse, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return true
		}
		if envelope.errorsState == graphqlErrorsPresent {
			state.coverage = ThreadCollectionPartial
			state.addIssue(ThreadIssuePartialGraphQLErrors, ThreadIssueRecordLimitation, ThreadIssueScopeNested,
				ErrorInvalidResponse, nestedPageNumber, threadIndex, 0, uint64(envelope.errorCount))
		}
		if envelope.dataState != ThreadFieldValid {
			kind := ThreadIssueNullData
			if envelope.dataState == ThreadFieldMissing {
				kind = ThreadIssueMissingData
			} else if envelope.dataState != ThreadFieldNull {
				kind = ThreadIssueInvalidEnvelope
			}
			state.addIssue(kind, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorInvalidResponse, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return true
		}
		if unlocalizable {
			state.addIssue(ThreadIssueUnlocalizableGraphQLError, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorInvalidResponse, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return true
		}
		state.counts.NestedPagesDecoded = saturatingAddInt64(state.counts.NestedPagesDecoded, 1)
		nodeID, nodeIDValid := nested.nodeID.Value()
		if !nested.nodeUsable || !nodeIDValid || nodeID != threadID {
			state.addIssue(ThreadIssueNestedIdentityMismatch, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorInvalidResponse, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return true
		}
		merged := mergeThreadObservation(state, retention, threadIndex, nested.thread, nestedPageNumber)
		for _, comment := range nested.comments.nodes {
			if failure := threadWorkError(ctx, source.client.budget); failure != nil {
				addThreadWorkIssue(state, failure, ThreadIssueScopeNested, nestedPageNumber, threadIndex)
				setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
				return false
			}
			if !retainThreadComment(state, retention, indexes, nestedPageNumber, threadIndex, comment) {
				state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
					ErrorResourceLimit, nestedPageNumber, threadIndex, 0, 1)
				setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
				return false
			}
		}
		if !merged {
			state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorResourceLimit, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return false
		}
		if nested.comments.crossedLimit {
			state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorResourceLimit, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			if commentAdmissionExhausted != nil {
				*commentAdmissionExhausted = true
			}
			return true
		}
		if logical.identityConflicted || logical.membershipPartial {
			state.addIssue(ThreadIssueNestedIncomplete, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorInvalidResponse, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return true
		}
		if !nested.comments.connectionUsable || nested.comments.nodesState != ThreadFieldValid ||
			nested.comments.enumerationError || nested.traversalError {
			state.addIssue(ThreadIssueNestedIncomplete, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorInvalidResponse, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return true
		}
		hasNext, nextKnown := nested.comments.hasNext.Value()
		if !nextKnown {
			state.addIssue(ThreadIssueNestedIncomplete, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorInvalidResponse, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return true
		}
		if !hasNext {
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationComplete)
			return true
		}
		if admission.Remaining() == 0 {
			if exhaustionProbeUsed {
				state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
					ErrorResourceLimit, nestedPageNumber, threadIndex, 0, 1)
				setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
				return true
			}
			exhaustionProbeUsed = true
		}
		nextCursor, cursorKnown := nested.comments.endCursor.Value()
		if !cursorKnown || !validCursor(&nextCursor) {
			kind := ThreadIssueMissingCursor
			if nested.comments.endCursor.state == ThreadFieldInvalid || nested.comments.endCursor.state == ThreadFieldLimited {
				kind = ThreadIssueInvalidCursor
			}
			state.addIssue(kind, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorInvalidResponse, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return true
		}
		if cursors.containsFor(groupIndex, nextCursor) {
			state.addIssue(ThreadIssueRepeatedCursor, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorInvalidResponse, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return true
		}
		if !cursors.addFor(groupIndex, nextCursor, state, retention) {
			state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorResourceLimit, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return false
		}
		cursor = cursors.values[cursors.count-1]
		clearDecodedNestedPage(&nested)
		envelope = graphqlEnvelope{}
		if !releaseThreadPageEvidence(state, retention, &pendingNestedPageBytes) {
			state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorResourceLimit, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return false
		}
		nestedPageNumber++
	}
}

func threadCommentConnectionFingerprint(connection decodedThreadCommentConnection) [32]byte {
	hasher := sha256.New()
	writeFingerprintString(hasher, string(connection.nodesState))
	writeFingerprintBool(hasher, connection.hasNext)
	writeFingerprintStringField(hasher, connection.endCursor)
	writeFingerprintInt64(hasher, connection.rawCount)
	writeFingerprintBoolValue(hasher, connection.crossedLimit)
	writeFingerprintBoolValue(hasher, connection.enumerationError)
	writeFingerprintBoolValue(hasher, connection.connectionUsable)
	for _, comment := range connection.nodes {
		writeFingerprintStringField(hasher, comment.nodeID)
		writeFingerprintStringField(hasher, comment.databaseID)
		writeFingerprintString(hasher, string(comment.authorLogin.state))
		if comment.authorLogin.state == ThreadFieldValid {
			if value, ok := comment.authorLogin.value.Value(); ok {
				writeFingerprintString(hasher, value)
			}
		}
		writeFingerprintString(hasher, string(comment.createdAt.state))
		if comment.createdAt.state == ThreadFieldValid {
			var encoded [12]byte
			value := comment.createdAt.value.UTC()
			binary.LittleEndian.PutUint64(encoded[:8], uint64(value.Unix()))
			binary.LittleEndian.PutUint32(encoded[8:], uint32(value.Nanosecond()))
			_, _ = hasher.Write(encoded[:])
		}
		writeFingerprintStringField(hasher, comment.replyToNodeID)
	}
	var fingerprint [32]byte
	copy(fingerprint[:], hasher.Sum(nil))
	return fingerprint
}

func writeFingerprintStringField(hasher hash.Hash, field ThreadField[string]) {
	writeFingerprintString(hasher, string(field.state))
	if field.state == ThreadFieldValid || field.state == ThreadFieldUnsupported {
		writeFingerprintString(hasher, field.value)
	}
}

func writeFingerprintBool(hasher hash.Hash, field ThreadField[bool]) {
	writeFingerprintString(hasher, string(field.state))
	if field.state == ThreadFieldValid {
		writeFingerprintBoolValue(hasher, field.value)
	}
}

func writeFingerprintBoolValue(hasher hash.Hash, value bool) {
	if value {
		_, _ = hasher.Write([]byte{1})
	} else {
		_, _ = hasher.Write([]byte{0})
	}
}

func writeFingerprintInt64(hasher hash.Hash, value int64) {
	var encoded [8]byte
	binary.LittleEndian.PutUint64(encoded[:], uint64(value))
	_, _ = hasher.Write(encoded[:])
}

func writeFingerprintString(hasher hash.Hash, value string) {
	var size [8]byte
	binary.LittleEndian.PutUint64(size[:], uint64(len(value)))
	_, _ = hasher.Write(size[:])
	_, _ = io.WriteString(hasher, value)
}

func reserveThreadPageEvidence(state *reviewThreadsCollectionState, retention *threadRetention, payload *Payload,
	outer bool) (int64, bool) {
	if state == nil || retention == nil || state.lease == nil || payload == nil {
		return 0, false
	}
	size, ok := threadPageEvidenceReservationSize(len(payload.Bytes()), outer)
	if !ok || size > math.MaxInt64-retention.pendingBytes || state.lease.Grow(size) != nil {
		return 0, false
	}
	retention.pendingBytes += size
	return size, true
}

func releaseThreadPageEvidence(state *reviewThreadsCollectionState, retention *threadRetention, size *int64) bool {
	if state == nil || retention == nil || size == nil || *size < 0 {
		return false
	}
	if *size == 0 {
		return true
	}
	if state.lease == nil || *size > retention.pendingBytes || state.lease.shrink(*size) != nil {
		return false
	}
	retention.pendingBytes -= *size
	*size = 0
	return true
}

func threadPageEvidenceReservationSize(payloadBytes int, outer bool) (int64, bool) {
	if payloadBytes < 0 {
		return 0, false
	}
	// The payload length bounds copied string data. The array terms cover the
	// normalized page and maximum per-thread comment slice capacities. Parser
	// token/field arrays are bounded transient decoder scratch, not retained evidence.
	bytes := int64(payloadBytes)
	add := func(count int64, unit uintptr) bool {
		if count < 0 || unit == 0 || count > math.MaxInt64/int64(unit) {
			return false
		}
		part := count * int64(unit)
		if bytes > math.MaxInt64-part {
			return false
		}
		bytes += part
		return true
	}
	if outer {
		comments := int64(maxGraphQLPageNodes) * int64(maxGraphQLPageNodes)
		ok := add(1, unsafe.Sizeof(decodedOuterThreadPage{})) &&
			add(maxGraphQLPageNodes, unsafe.Sizeof(decodedThreadNode{})) &&
			add(comments, unsafe.Sizeof(ReviewThreadCommentObservation{}))
		return bytes, ok
	}
	ok := add(1, unsafe.Sizeof(decodedNestedThreadPage{})) &&
		add(maxGraphQLPageNodes, unsafe.Sizeof(ReviewThreadCommentObservation{}))
	return bytes, ok
}

func clearDecodedOuterPage(page *decodedOuterThreadPage) {
	if page == nil {
		return
	}
	for index := range page.threads {
		clear(page.threads[index].comments.nodes)
		page.threads[index].comments.nodes = nil
	}
	clear(page.threads)
	*page = decodedOuterThreadPage{}
}

func clearDecodedNestedPage(page *decodedNestedThreadPage) {
	if page == nil {
		return
	}
	clear(page.comments.nodes)
	*page = decodedNestedThreadPage{}
}

func decodeOuterThreadResponse(response Response, pageNumber int, remainingThreads int64, admission ports.ReviewCommentAdmission,
	check func() error) (page decodedOuterThreadPage, envelope graphqlEnvelope, decodeErr error, unlocalizable bool) {
	return decodeOuterThreadResponseWithAdmissions(response, pageNumber, remainingThreads,
		ports.NewReviewThreadAdmission(), admission, check)
}

func decodeOuterThreadResponseWithAdmissions(response Response, pageNumber int, remainingThreads int64,
	threadAdmission ports.ReviewThreadAdmission, commentAdmission ports.ReviewCommentAdmission,
	check func() error,
) (page decodedOuterThreadPage, envelope graphqlEnvelope, decodeErr error, unlocalizable bool) {
	if response.Payload == nil || threadAdmission == nil || commentAdmission == nil {
		return page, envelope, errGraphQLMalformed, false
	}
	payload := response.Payload
	defer func() {
		envelope.data = nil
		payload.Release()
	}()
	envelope, decodeErr = decodeGraphQLEnvelope(payload.Bytes(), check)
	if decodeErr != nil {
		return page, envelope, decodeErr, false
	}
	if envelope.errorsState == graphqlErrorsMalformed || envelope.dataState != ThreadFieldValid {
		return page, envelope, nil, false
	}
	page, decodeErr = decodeOuterThreadPageWithAdmissions(envelope, pageNumber, remainingThreads,
		threadAdmission, func() bool {
			return commentAdmission.Admit() == ports.ReviewCommentAdmissionAdmitted
		}, check)
	if decodeErr != nil {
		if envelope.errorsState == graphqlErrorsPresent && !applyOuterGraphQLErrors(&page, envelope) {
			return page, envelope, decodeErr, true
		}
		return page, envelope, decodeErr, false
	}
	if envelope.errorCount > 0 && !applyOuterGraphQLErrors(&page, envelope) {
		return page, envelope, nil, true
	}
	return page, envelope, nil, false
}

func decodeNestedThreadResponse(response Response, admission ports.ReviewCommentAdmission,
	check func() error) (page decodedNestedThreadPage, envelope graphqlEnvelope, decodeErr error, unlocalizable bool) {
	if response.Payload == nil {
		return page, envelope, errGraphQLMalformed, false
	}
	payload := response.Payload
	defer func() {
		envelope.data = nil
		payload.Release()
	}()
	envelope, decodeErr = decodeGraphQLEnvelope(payload.Bytes(), check)
	if decodeErr != nil {
		return page, envelope, decodeErr, false
	}
	if envelope.errorsState == graphqlErrorsMalformed || envelope.dataState != ThreadFieldValid {
		return page, envelope, nil, false
	}
	page, decodeErr = decodeNestedThreadPageWithAdmission(envelope, admission, check)
	if decodeErr != nil {
		return page, envelope, decodeErr, false
	}
	if envelope.errorCount > 0 && !applyNestedGraphQLErrors(&page, envelope) {
		return page, envelope, nil, true
	}
	return page, envelope, nil, false
}

func threadWorkError(ctx context.Context, budget *InvocationBudget) error {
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

func threadDecodeFailure(err error) (ThreadIssueKind, ErrorClass) {
	if errors.Is(err, errGraphQLWorkLimit) || errors.Is(err, errReviewCommentWorkLimit) {
		return ThreadIssueResourceLimit, ErrorResourceLimit
	}
	var transport *TransportError
	if errors.As(err, &transport) && transport != nil {
		kind, class, _ := threadTransportFailure(err)
		return kind, class
	}
	return ThreadIssueInvalidResponse, ErrorInvalidResponse
}

func addThreadWorkIssue(state *reviewThreadsCollectionState, err error, scope ThreadIssueScope, page, threadIndex int) {
	if state == nil || err == nil {
		return
	}
	kind, class, fatal := threadTransportFailure(err)
	impact := ThreadIssueCoverageGap
	if fatal {
		impact = ThreadIssueFatalFailure
	}
	state.addIssue(kind, impact, scope, class, page, threadIndex, 0, 1)
	if fatal {
		state.coverage = ThreadCollectionFatal
	} else if state.coverage != ThreadCollectionFatal {
		state.coverage = ThreadCollectionPartial
	}
}

func threadTransportFailure(err error) (ThreadIssueKind, ErrorClass, bool) {
	var transport *TransportError
	if !errors.As(err, &transport) || transport == nil {
		return ThreadIssueInvalidResponse, ErrorInvalidResponse, false
	}
	class := transport.Class()
	switch class {
	case ErrorAuthenticationMissing:
		return ThreadIssueAuthenticationMissing, class, true
	case ErrorAuthenticationRejected:
		return ThreadIssueAuthenticationRejected, class, true
	case ErrorPermissionDenied:
		return ThreadIssuePermissionDenied, class, true
	case ErrorNotFoundOrHidden:
		return ThreadIssueNotFoundOrHidden, class, true
	case ErrorRateLimited:
		return ThreadIssueRateLimited, class, false
	case ErrorTransientTransport:
		return ThreadIssueTransientFailure, class, false
	case ErrorUnsupportedAPIVersion:
		return ThreadIssueUnsupportedAPIVersion, class, true
	case ErrorResourceLimit:
		return ThreadIssueResourceLimit, class, false
	case ErrorCanceled:
		return ThreadIssueCanceled, class, false
	case ErrorDeadline:
		return ThreadIssueDeadline, class, false
	case ErrorUnsafeDestination, ErrorUnsafeRedirect:
		return ThreadIssueUnsafeDestination, class, true
	case ErrorTransportSecurity:
		return ThreadIssueTransportSecurity, class, true
	default:
		return ThreadIssueInvalidResponse, class, false
	}
}

func threadAccessIssue(class ErrorClass) ThreadIssueKind {
	if class == ErrorPermissionDenied {
		return ThreadIssuePermissionDenied
	}
	return ThreadIssueNotFoundOrHidden
}

func saturatingAddInt64(current, added int64) int64 {
	if added <= 0 {
		return current
	}
	if current > math.MaxInt64-added {
		return math.MaxInt64
	}
	return current + added
}
