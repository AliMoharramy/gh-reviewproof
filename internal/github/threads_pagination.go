package github

import (
	"context"
	"errors"
	"math"

	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

// CollectReviewThreads uses the fixed C06 GraphQL operations and the earlier
// C07 public identity. Traversal is sequential: for each outer page it first
// consumes each thread's embedded comments connection, follows that thread's
// nested pages, then advances the outer cursor. This bounds concurrent work
// and retains earlier observations when one nested connection fails.
func (source *IdentitySource) CollectReviewThreads(ctx context.Context, identity ports.PRIdentity) (*ReviewThreadsCollection, error) {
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
	var cursor *string
	pageNumber := 1
	outerGap := false
	outerTerminal := false
	stopAll := false
	for {
		if failure := threadWorkError(ctx, budget); failure != nil {
			addThreadWorkIssue(state, failure, ThreadIssueScopeOuter, pageNumber, -1)
			outerGap = true
			break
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
		page, envelope, decodeErr, unlocalizable := decodeOuterThreadResponse(response, pageNumber,
			reviewThreadAcquisitionLimit-state.counts.RawThreadElements,
			threadCommentAcquisitionLimit-state.counts.RawCommentElements,
			func() error { return threadWorkError(ctx, budget) })
		if decodeErr != nil {
			kind, class := threadDecodeFailure(decodeErr)
			state.addIssue(kind, ThreadIssueCoverageGap, ThreadIssueScopeOuter, class, pageNumber, -1, 0, 1)
			outerGap = true
			if class == ErrorCanceled || class == ErrorDeadline || class == ErrorResourceLimit {
				stopAll = true
			}
			break
		}
		if envelope.errorsState == graphqlErrorsMalformed {
			state.addIssue(ThreadIssueMalformedErrors, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorInvalidResponse, pageNumber, -1, 0, 1)
			outerGap = true
			break
		}
		if accessClass := graphqlOperationAccessClass(envelope, "repository", "pullRequest"); accessClass != "" {
			state.addIssue(threadAccessIssue(accessClass), ThreadIssueFatalFailure, ThreadIssueScopePR,
				accessClass, pageNumber, -1, 0, 1)
			state.coverage = ThreadCollectionFatal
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
			state.counts.RawThreadElements = saturatingAddInt64(state.counts.RawThreadElements, page.rawCount)
			state.counts.RawCommentElements = saturatingAddInt64(state.counts.RawCommentElements, page.rawCommentCount)
			state.addIssue(ThreadIssueUnlocalizableGraphQLError, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorInvalidResponse, pageNumber, -1, 0, 1)
			outerGap = true
			break
		}

		state.counts.OuterPagesDecoded = saturatingAddInt64(state.counts.OuterPagesDecoded, 1)
		prIdentityConflict := recordThreadPRObservation(state, &retention, identity, page.prObservation)
		prIdentityTrusted := page.prObservation.nodeID.state == ThreadFieldValid && !prIdentityConflict
		if !prIdentityTrusted {
			state.coverage = ThreadCollectionPartial
		}
		if page.nodesState != ThreadFieldValid || !page.connectionUsable {
			state.addIssue(ThreadIssueInvalidConnection, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorInvalidResponse, pageNumber, -1, 0, 1)
			outerGap = true
		} else {
			state.counts.RawThreadElements = saturatingAddInt64(state.counts.RawThreadElements, page.rawCount)
			state.counts.RawCommentElements = saturatingAddInt64(state.counts.RawCommentElements, page.rawCommentCount)
			if page.crossedLimit {
				state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
					ErrorResourceLimit, pageNumber, -1, 0, 1)
				outerGap = true
			}
			if page.commentLimitCrossed {
				state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
					ErrorResourceLimit, pageNumber, -1, 0, 1)
			}
			allowNestedRequests := !page.crossedLimit && !page.commentLimitCrossed && prIdentityTrusted
			for _, node := range page.threads {
				if failure := threadWorkError(ctx, budget); failure != nil {
					addThreadWorkIssue(state, failure, ThreadIssueScopeOuter, pageNumber, -1)
					outerGap = true
					stopAll = true
					break
				}
				threadIndex, knownID, conflicted, _, retained := retainThreadObservation(state, &retention, &indexes,
					pageNumber, node.observation)
				if !retained {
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
				if !processThreadCommentConnection(ctx, source, state, &retention, &indexes, identity,
					threadIndex, node.observation.nodeID.value, node.comments, pageNumber, allowNestedRequests) {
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
		if state.counts.RawThreadElements >= reviewThreadAcquisitionLimit ||
			state.counts.RawCommentElements >= threadCommentAcquisitionLimit {
			state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeOuter,
				ErrorResourceLimit, pageNumber, -1, 0, 1)
			break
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
		pageNumber++
	}
	outerCursors.release(state, &retention)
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
	if failure := threadWorkError(ctx, budget); failure != nil && state.coverage == ThreadCollectionComplete {
		addThreadWorkIssue(state, failure, ThreadIssueScopeOuter, pageNumber, -1)
		state.coverage = ThreadCollectionPartial
	}
	finishReviewThreadsCollection(source.now, state)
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
	retention *threadRetention, indexes *threadIndexes, identity ports.PRIdentity, threadIndex int, threadID string,
	initial decodedThreadCommentConnection, pageNumber int, allowRequests bool) bool {
	if state == nil || source == nil || source.client == nil || retention == nil || indexes == nil || threadIndex < 0 {
		return false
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
		return false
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
	if state.counts.RawCommentElements >= threadCommentAcquisitionLimit {
		state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
			ErrorResourceLimit, pageNumber, threadIndex, 0, 1)
		setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
		return false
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
	cursors := newThreadCursorTracker()
	defer cursors.release(state, retention)
	if !cursors.add(cursor, state, retention) {
		state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
			ErrorResourceLimit, pageNumber, threadIndex, 0, 1)
		setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
		return false
	}
	nestedPageNumber := 1
	for {
		if failure := threadWorkError(ctx, source.client.budget); failure != nil {
			addThreadWorkIssue(state, failure, ThreadIssueScopeNested, nestedPageNumber, threadIndex)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return false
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
		nested, envelope, decodeErr, unlocalizable := decodeNestedThreadResponse(response,
			threadCommentAcquisitionLimit-state.counts.RawCommentElements,
			func() error { return threadWorkError(ctx, source.client.budget) })
		if decodeErr != nil {
			kind, class := threadDecodeFailure(decodeErr)
			state.addIssue(kind, ThreadIssueCoverageGap, ThreadIssueScopeNested, class, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			if class == ErrorCanceled || class == ErrorDeadline || class == ErrorResourceLimit {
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
		if accessClass := graphqlOperationAccessClass(envelope, "node"); accessClass != "" {
			state.addIssue(threadAccessIssue(accessClass), ThreadIssueFatalFailure, ThreadIssueScopePR,
				accessClass, nestedPageNumber, threadIndex, 0, 1)
			state.coverage = ThreadCollectionFatal
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return false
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
			state.counts.RawCommentElements = saturatingAddInt64(state.counts.RawCommentElements, nested.comments.rawCount)
			state.addIssue(ThreadIssueUnlocalizableGraphQLError, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorInvalidResponse, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return true
		}
		state.counts.NestedPagesDecoded = saturatingAddInt64(state.counts.NestedPagesDecoded, 1)
		state.counts.RawCommentElements = saturatingAddInt64(state.counts.RawCommentElements, nested.comments.rawCount)
		nodeID, nodeIDValid := nested.nodeID.Value()
		if !nested.nodeUsable || !nodeIDValid || nodeID != threadID {
			state.addIssue(ThreadIssueNestedIdentityMismatch, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorInvalidResponse, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return true
		}
		mergeThreadObservation(state, threadIndex, nested.thread, nestedPageNumber)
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
		if nested.comments.crossedLimit {
			state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorResourceLimit, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return false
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
		if state.counts.RawCommentElements >= threadCommentAcquisitionLimit {
			state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorResourceLimit, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return false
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
		if cursors.contains(nextCursor) {
			state.addIssue(ThreadIssueRepeatedCursor, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorInvalidResponse, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return true
		}
		if !cursors.add(nextCursor, state, retention) {
			state.addIssue(ThreadIssueResourceLimit, ThreadIssueCoverageGap, ThreadIssueScopeNested,
				ErrorResourceLimit, nestedPageNumber, threadIndex, 0, 1)
			setThreadNestedCoverage(state, threadIndex, ThreadEnumerationPartial)
			return false
		}
		cursor = cursors.values[cursors.count-1]
		nestedPageNumber++
	}
}

func decodeOuterThreadResponse(response Response, pageNumber int, remainingThreads, remainingComments int64,
	check func() error) (decodedOuterThreadPage, graphqlEnvelope, error, bool) {
	var page decodedOuterThreadPage
	var envelope graphqlEnvelope
	if response.Payload == nil {
		return page, envelope, errGraphQLMalformed, false
	}
	defer response.Payload.Release()
	var err error
	envelope, err = decodeGraphQLEnvelope(response.Payload.Bytes(), check)
	if err != nil {
		return page, envelope, err, false
	}
	if envelope.errorsState == graphqlErrorsMalformed || envelope.dataState != ThreadFieldValid {
		return page, envelope, nil, false
	}
	page, err = decodeOuterThreadPage(envelope, pageNumber, remainingThreads, remainingComments, check)
	if err != nil {
		return page, envelope, err, false
	}
	if envelope.errorCount > 0 && !applyOuterGraphQLErrors(&page, envelope) {
		return page, envelope, nil, true
	}
	return page, envelope, nil, false
}

func decodeNestedThreadResponse(response Response, remainingComments int64,
	check func() error) (decodedNestedThreadPage, graphqlEnvelope, error, bool) {
	var page decodedNestedThreadPage
	var envelope graphqlEnvelope
	if response.Payload == nil {
		return page, envelope, errGraphQLMalformed, false
	}
	defer response.Payload.Release()
	var err error
	envelope, err = decodeGraphQLEnvelope(response.Payload.Bytes(), check)
	if err != nil {
		return page, envelope, err, false
	}
	if envelope.errorsState == graphqlErrorsMalformed || envelope.dataState != ThreadFieldValid {
		return page, envelope, nil, false
	}
	page, err = decodeNestedThreadPage(envelope, remainingComments, check)
	if err != nil {
		return page, envelope, err, false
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
	if errors.Is(err, errGraphQLWorkLimit) {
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
