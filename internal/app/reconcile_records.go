package app

import (
	"context"
	"strings"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func buildRecord(ctx context.Context, identity ports.PRIdentity, restRoot *restRootGroup, graphGroup *graphThreadGroup,
	rest ports.ReviewCommentsView, threads ports.ReviewThreadsView, restEntries []restEntry,
	restReplyIndicesByRoot map[int][]int, restProofs []relationshipProof, restRelationshipsUnambiguous bool,
	graphEntries []graphEntry, graphProofs []relationshipProof,
	restUsable, threadsUsable, restHeadConsistent, graphHeadConsistent, graphqlPRConsistent,
	restHeadMismatch, graphHeadMismatch bool) LogicalReviewRecord {
	record := LogicalReviewRecord{}
	matched := restRoot != nil && graphGroup != nil && restRoot.matched && graphGroup.matched
	switch {
	case restRoot != nil && (restRoot.conflict || restRoot.identityUnknown):
		record.Identity.Kind = RecordAmbiguous
	case graphGroup != nil && (graphGroup.threadIdentityConflict || graphGroup.rootConflict ||
		graphGroup.rootIdentityConflict || graphGroup.rootIdentityUnknown):
		record.Identity.Kind = RecordAmbiguous
	case matched:
		record.Identity.Kind = RecordMatched
	case restRoot != nil:
		record.Identity.Kind = RecordRESTOnly
	case graphGroup != nil:
		record.Identity.Kind = RecordGraphQLOnly
	default:
		record.Identity.Kind = RecordAmbiguous
	}

	rootIdentityTrusted := false
	restAnchor := domain.AnchorObservation{}
	graphAnchor := domain.AnchorObservation{}
	hunk := domain.UnknownObservation[string]()
	if restRoot != nil {
		restAnchor, hunk = restAnchorForGroup(ctx, rest, restEntries, restRoot)
		if ctx.Err() != nil {
			return record
		}
		for _, index := range restRoot.indices {
			if ctx.Err() != nil {
				return record
			}
			if index < 0 || index >= len(restEntries) {
				continue
			}
			entry := restEntries[index]
			if entry.validRESTID || entry.validNodeID {
				rootIdentityTrusted = !entry.identityBad && !restRoot.conflict && !restRoot.identityUnknown &&
					!restRoot.relationshipConflict && restHeadConsistent
				break
			}
		}
		record.Identity.RESTID = restIdentityForGroup(ctx, rest, restEntries, restRoot)
		if ctx.Err() != nil {
			return record
		}
		if restRoot.nodeConflict {
			record.Identity.RESTNodeID = domain.ConflictedObservation[string]()
		} else if restRoot.nodeID != "" {
			record.Identity.RESTNodeID = domain.KnownObservation(strings.Clone(restRoot.nodeID))
		} else {
			record.Identity.RESTNodeID = domain.UnknownObservation[string]()
		}
		record.Coverage.RESTEnumeration = collectionDomainCoverage(rest.Coverage())
	}
	if graphGroup != nil {
		graphAnchor = graphAnchorForGroup(ctx, threads, graphGroup)
		if ctx.Err() != nil {
			return record
		}
		threadID := graphGroup.id
		if !validOpaqueIdentity(threadID) {
			record.Identity.ThreadID = domain.InvalidObservation[string]()
		} else {
			record.Identity.ThreadID = domain.KnownObservation(strings.Clone(threadID))
		}
		if graphGroup.rootConflict {
			record.Identity.RootNodeID = domain.ConflictedObservation[string]()
		} else if graphGroup.rootKnown {
			record.Identity.RootNodeID = domain.KnownObservation(strings.Clone(graphGroup.rootNodeID))
		}
		if graphGroup.rootKnown && !graphGroup.threadIdentityConflict && !graphGroup.rootConflict &&
			!graphGroup.rootIdentityConflict && !graphGroup.rootIdentityUnknown &&
			!graphGroup.rootRelationshipConflict && graphGroup.provenanceTrusted && graphqlPRConsistent {
			rootIdentityTrusted = restRoot == nil || matched
		}
		if restRoot == nil || !matched {
			record.Coverage.RESTEnumeration = domain.CoverageUnknown
		}
		record.Coverage.GraphQLOuter = enumerationDomainCoverage(threads.OuterCoverage())
		record.Coverage.GraphQLNested = nestedCoverageForGroup(ctx, threads, graphGroup)
		if ctx.Err() != nil {
			return record
		}
	}
	if restRoot == nil {
		record.Identity.RESTID = domain.UnknownObservation[string]()
		record.Identity.RESTNodeID = domain.UnknownObservation[string]()
		record.Coverage.RESTEnumeration = domain.CoverageUnknown
	}
	if graphGroup == nil {
		record.Identity.ThreadID = domain.UnknownObservation[string]()
		record.Identity.RootNodeID = domain.UnknownObservation[string]()
		record.Coverage.GraphQLOuter = domain.CoverageUnknown
		record.Coverage.GraphQLNested = domain.CoverageUnknown
	}
	if matched {
		rootIdentityTrusted = rootIdentityTrusted && graphGroup.rootKnown && !graphGroup.threadIdentityConflict &&
			!graphGroup.rootConflict && !graphGroup.rootIdentityConflict && !graphGroup.rootIdentityUnknown &&
			!graphGroup.rootRelationshipConflict && graphGroup.provenanceTrusted && graphqlPRConsistent
	}

	record.Platform = platformForGroup(ctx, threads, graphGroup)
	if ctx.Err() != nil {
		return record
	}
	if graphGroup != nil && !graphGroup.provenanceTrusted {
		record.addLimitation(graphGroup.provenanceIssue)
	}
	if restRoot != nil && restHeadMismatch || graphGroup != nil && graphHeadMismatch {
		record.addLimitation(IssueHeadInconsistent)
	}
	if restRoot != nil && !restHeadConsistent && !restHeadMismatch ||
		graphGroup != nil && !graphHeadConsistent && !graphHeadMismatch {
		record.addLimitation(IssueProvenanceMissing)
	}
	if restRoot != nil && graphGroup != nil &&
		!ports.SameIdentityAttempt(rest.Provenance().Identity, threads.Provenance().Identity) {
		record.addLimitation(IssueProvenanceMismatch)
	}
	anchorProvenanceConsistent := recordProvenanceConsistent(restRoot, graphGroup, rest, threads,
		restUsable, threadsUsable, restHeadConsistent, graphHeadConsistent, graphqlPRConsistent)
	record.Coverage.RootIdentityKnown = rootIdentityTrusted
	record.Coverage.HeadConsistent = anchorProvenanceConsistent
	record.Anchor = domain.ReconcileAnchor(restAnchor, graphAnchor, hunk, identity.HeadSHA(),
		anchorProvenanceConsistent, rootIdentityTrusted)
	if restRoot != nil && !restAnchorIndependentlySufficient(ctx, rest, restEntries, restRoot) {
		if ctx.Err() != nil {
			return record
		}
		record.Anchor.StructuralEligible = false
	}
	for _, reason := range record.Anchor.Limitations {
		if ctx.Err() != nil {
			return record
		}
		if reason == domain.ReasonIdentityConflict {
			record.addLimitation(IssueAnchorConflict)
			break
		}
	}
	if restRoot != nil && restRoot.conflict || graphGroup != nil &&
		(graphGroup.threadIdentityConflict || graphGroup.rootConflict || graphGroup.rootIdentityConflict) {
		record.addLimitation(IssueIdentityConflict)
	}
	if restRoot != nil && restRoot.identityUnknown || graphGroup != nil && graphGroup.rootIdentityUnknown {
		record.addLimitation(IssueIdentityEvidenceUnknown)
	}
	if restRoot != nil && restRoot.observationConflict || graphGroup != nil && graphGroup.rootObservationConflict {
		record.addLimitation(IssueObservationConflict)
	}
	if restRoot != nil && restRoot.relationshipConflict || graphGroup != nil && graphGroup.rootRelationshipConflict {
		record.addLimitation(IssueParentConflict)
	}
	if restRoot != nil && restRoot.matched && graphGroup != nil && graphGroup.matched && !record.Anchor.StructuralEligible {
		record.addLimitation(IssueAnchorConflict)
	}

	reply, replyCoverage := authorReplyForRecord(ctx, identity, restRoot, graphGroup, rest, threads,
		restEntries, restReplyIndicesByRoot, restProofs, restRelationshipsUnambiguous, restHeadConsistent,
		graphEntries, graphProofs, graphHeadConsistent && graphqlPRConsistent, rootIdentityTrusted)
	if ctx.Err() != nil {
		return record
	}
	if graphGroup != nil {
		for _, index := range graphGroup.commentIndexes {
			if ctx.Err() != nil {
				return record
			}
			if index < 0 || index >= len(graphEntries) || index >= len(graphProofs) {
				continue
			}
			if graphEntries[index].identityConflict {
				limitation := IssueIdentityConflict
				if index != graphGroup.rootIndex {
					limitation = IssueReplyIdentityConflict
				}
				record.addLimitation(limitation)
			} else if graphEntries[index].identityBad {
				limitation := IssueIdentityEvidenceUnknown
				if index != graphGroup.rootIndex && rootIdentityTrusted && graphEntries[index].parentValid {
					limitation = IssueReplyIdentityEvidenceUnknown
				}
				record.addLimitation(limitation)
			}
			if graphEntries[index].relationshipConflict {
				limitation := IssueParentConflict
				if index != graphGroup.rootIndex {
					limitation = IssueReplyParentConflict
				}
				record.addLimitation(limitation)
			}
			if graphEntries[index].observationConflict || graphEntries[index].authorChronologyConflict {
				record.addLimitation(IssueObservationConflict)
			}
			if graphProofs[index].issue != 0 {
				limitation := graphProofs[index].issue
				if index != graphGroup.rootIndex && limitation == IssueParentConflict {
					limitation = IssueReplyParentConflict
				}
				record.addLimitation(limitation)
			}
		}
	}
	if !reply.Known() {
		record.addLimitation(IssueAuthorReplyUnknown)
	}
	record.Platform.AuthorReplyObserved = reply
	record.Coverage.ReplyRelationships = replyCoverage
	return record
}

func restAnchorIndependentlySufficient(ctx context.Context, view ports.ReviewCommentsView, entries []restEntry,
	group *restRootGroup) bool {
	if view == nil || group == nil {
		return false
	}
	for _, index := range group.indices {
		if ctx.Err() != nil {
			return false
		}
		if index < 0 || index >= len(entries) || entries[index].duplicate {
			continue
		}
		comment, ok := view.ObservationAt(entries[index].index)
		if !ok {
			continue
		}
		anchor := comment.Anchor.Fields
		if anchor.OriginalLine.State == domain.ObservationUnknown && comment.Anchor.OriginalLine.State != domain.ObservationUnknown {
			anchor.OriginalLine = comment.Anchor.OriginalLine
		}
		if anchor.OriginalStartLine.State == domain.ObservationUnknown && comment.Anchor.OriginalStartLine.State != domain.ObservationUnknown {
			anchor.OriginalStartLine = comment.Anchor.OriginalStartLine
		}
		if domain.ReconcileAnchor(anchor, domain.AnchorObservation{}, domain.UnknownObservation[string](),
			domain.SHA{}, true, true).StructuralEligible {
			return true
		}
	}
	return false
}

func restIdentityForGroup(ctx context.Context, view ports.ReviewCommentsView, entries []restEntry,
	group *restRootGroup) domain.Observation[string] {
	if view == nil || group == nil || len(group.indices) == 0 {
		return domain.UnknownObservation[string]()
	}
	result := domain.UnknownObservation[string]()
	for _, entryIndex := range group.indices {
		if ctx.Err() != nil {
			return domain.UnknownObservation[string]()
		}
		if entryIndex < 0 || entryIndex >= len(entries) {
			continue
		}
		entry := entries[entryIndex]
		comment, ok := view.ObservationAt(entry.index)
		if !ok {
			continue
		}
		observed := comment.RESTID
		if observed.Known() {
			if !domain.ValidDecimalIdentity(observed.Value) {
				observed = domain.InvalidObservation[string]()
			} else {
				observed.Value = domain.CanonicalDecimalIdentity(observed.Value)
			}
		}
		result = mergeIdentityObservation(result, observed, func(a, b string) bool {
			return domain.CanonicalDecimalIdentity(a) == domain.CanonicalDecimalIdentity(b)
		})
	}
	return cloneStringObservation(result)
}

func restAnchorForGroup(ctx context.Context, view ports.ReviewCommentsView, entries []restEntry,
	group *restRootGroup) (domain.AnchorObservation, domain.Observation[string]) {
	anchor := domain.AnchorObservation{}
	hunk := domain.UnknownObservation[string]()
	first := true
	for _, index := range group.indices {
		if ctx.Err() != nil {
			return domain.AnchorObservation{}, domain.UnknownObservation[string]()
		}
		if index < 0 || index >= len(entries) || entries[index].duplicate {
			continue
		}
		comment, ok := view.ObservationAt(entries[index].index)
		if !ok {
			continue
		}
		observed := comment.Anchor.Fields
		if observed.OriginalLine.State == domain.ObservationUnknown && comment.Anchor.OriginalLine.State != domain.ObservationUnknown {
			observed.OriginalLine = comment.Anchor.OriginalLine
		}
		if observed.OriginalStartLine.State == domain.ObservationUnknown && comment.Anchor.OriginalStartLine.State != domain.ObservationUnknown {
			observed.OriginalStartLine = comment.Anchor.OriginalStartLine
		}
		if first {
			anchor = observed
			first = false
		} else {
			anchor = mergeAnchorObservations(anchor, observed)
		}
		hunk = mergeDomainObservation(hunk, comment.Anchor.DiffHunk)
	}
	return cloneAnchorObservation(anchor), cloneStringObservation(hunk)
}

func graphAnchorForGroup(ctx context.Context, view ports.ReviewThreadsView, group *graphThreadGroup) domain.AnchorObservation {
	anchor := domain.AnchorObservation{}
	if view == nil || group == nil {
		return anchor
	}
	first := true
	for _, index := range group.threadIndexes {
		if ctx.Err() != nil {
			return domain.AnchorObservation{}
		}
		thread, ok := view.ThreadAt(index)
		if !ok {
			continue
		}
		observed := anchorFromThread(thread)
		if thread.ObservationConflicted {
			observed = conflictedAnchor(observed)
		}
		if first {
			anchor, first = observed, false
		} else {
			anchor = mergeAnchorObservations(anchor, observed)
		}
	}
	return cloneAnchorObservation(anchor)
}

func anchorFromThread(thread ports.ReviewThreadObservation) domain.AnchorObservation {
	return domain.AnchorObservation{
		Path:              clonePathObservation(thread.Path),
		Side:              enumObservation(thread.DiffSide, parseSide),
		StartSide:         enumObservation(thread.StartDiffSide, parseSide),
		Subject:           enumObservation(thread.SubjectType, parseSubject),
		OriginalLine:      cloneIntObservation(thread.OriginalLine),
		OriginalStartLine: cloneIntObservation(thread.OriginalStartLine),
		Range:             rangeFromThread(thread.OriginalLine, thread.OriginalStartLine),
	}
}

func rangeFromThread(end, start domain.Observation[int64]) domain.Observation[domain.LineRange] {
	if end.Known() && start.Known() {
		if start.Value <= 0 || end.Value <= 0 || start.Value > end.Value ||
			start.Value > int64(^uint(0)>>1) || end.Value > int64(^uint(0)>>1) {
			return domain.InvalidObservation[domain.LineRange]()
		}
		value, err := domain.NewLineRange(int(start.Value), int(end.Value))
		if err != nil {
			return domain.InvalidObservation[domain.LineRange]()
		}
		return domain.KnownObservation(value)
	}
	if end.Known() && (start.State == domain.ObservationNull || start.State == domain.ObservationMissing) {
		if end.Value <= 0 || end.Value > int64(^uint(0)>>1) {
			return domain.InvalidObservation[domain.LineRange]()
		}
		value, err := domain.NewSingleLineRange(int(end.Value))
		if err != nil {
			return domain.InvalidObservation[domain.LineRange]()
		}
		return domain.KnownObservation(value)
	}
	state := higherObservationState(end.State, start.State)
	if state == domain.ObservationValid {
		return domain.InvalidObservation[domain.LineRange]()
	}
	return domain.Observation[domain.LineRange]{State: state}
}

func enumObservation[T comparable](input domain.Observation[string], parse func(string) (T, bool)) domain.Observation[T] {
	if !input.Known() {
		return domain.Observation[T]{State: input.State}
	}
	value, ok := parse(input.Value)
	if !ok {
		return domain.UnsupportedObservation[T]()
	}
	return domain.KnownObservation(value)
}

func parseSide(value string) (domain.Side, bool) {
	switch value {
	case "RIGHT":
		return domain.SideRight, true
	case "LEFT":
		return domain.SideLeft, true
	default:
		return domain.SideUnknown, false
	}
}

func parseSubject(value string) (domain.SubjectType, bool) {
	switch value {
	case "LINE":
		return domain.SubjectLine, true
	case "FILE":
		return domain.SubjectFile, true
	default:
		return domain.SubjectUnknown, false
	}
}

func mergeAnchorObservations(left, right domain.AnchorObservation) domain.AnchorObservation {
	return domain.AnchorObservation{
		OriginalCommit:    mergeDomainObservation(left.OriginalCommit, right.OriginalCommit),
		CommentCommit:     mergeDomainObservation(left.CommentCommit, right.CommentCommit),
		Path:              mergeDomainObservation(left.Path, right.Path),
		Side:              mergeDomainObservation(left.Side, right.Side),
		StartSide:         mergeStartSideObservation(left.StartSide, right.StartSide),
		Subject:           mergeDomainObservation(left.Subject, right.Subject),
		OriginalLine:      mergeDomainObservation(left.OriginalLine, right.OriginalLine),
		OriginalStartLine: mergeDomainObservation(left.OriginalStartLine, right.OriginalStartLine),
		Range:             mergeDomainObservation(left.Range, right.Range),
	}
}

func mergeStartSideObservation(left, right domain.Observation[domain.Side]) domain.Observation[domain.Side] {
	if left.State == domain.ObservationConflicted || right.State == domain.ObservationConflicted {
		return domain.ConflictedObservation[domain.Side]()
	}
	if left.Known() && right.Known() {
		if left.Value != right.Value {
			return domain.ConflictedObservation[domain.Side]()
		}
		return left
	}
	if left.Known() && (right.State == domain.ObservationNull || right.State == domain.ObservationMissing || right.State == domain.ObservationUnknown) {
		return left
	}
	if right.Known() && (left.State == domain.ObservationNull || left.State == domain.ObservationMissing || left.State == domain.ObservationUnknown) {
		return right
	}
	return mergeDomainObservation(left, right)
}

func mergeDomainObservation[T comparable](left, right domain.Observation[T]) domain.Observation[T] {
	if left.State == domain.ObservationConflicted || right.State == domain.ObservationConflicted {
		return domain.ConflictedObservation[T]()
	}
	if left.Known() && right.Known() {
		if left.Value != right.Value {
			return domain.ConflictedObservation[T]()
		}
		return left
	}
	if left.Known() && (right.State == domain.ObservationMissing || right.State == domain.ObservationUnknown) {
		return left
	}
	if right.Known() && (left.State == domain.ObservationMissing || left.State == domain.ObservationUnknown) {
		return right
	}
	if observationStatePriority(right.State) > observationStatePriority(left.State) {
		return right
	}
	return left
}

func mergeAuthorObservation(left, right domain.Observation[ports.AuthorLogin]) domain.Observation[ports.AuthorLogin] {
	if left.Known() && right.Known() {
		if !sameAuthorLogin(left.Value, right.Value) {
			return domain.ConflictedObservation[ports.AuthorLogin]()
		}
		return left
	}
	return mergeDomainObservation(left, right)
}

func observationStatePriority(state domain.ObservationState) int {
	switch state {
	case domain.ObservationConflicted:
		return 9
	case domain.ObservationErrorAffected:
		return 8
	case domain.ObservationLimited:
		return 7
	case domain.ObservationInvalid:
		return 6
	case domain.ObservationUnsupported:
		return 5
	case domain.ObservationNull:
		return 4
	case domain.ObservationMissing:
		return 3
	case domain.ObservationUnknown:
		return 2
	case domain.ObservationValid:
		return 1
	default:
		return 0
	}
}

func higherObservationState(left, right domain.ObservationState) domain.ObservationState {
	if observationStatePriority(right) > observationStatePriority(left) {
		return right
	}
	return left
}

func conflictedAnchor(anchor domain.AnchorObservation) domain.AnchorObservation {
	anchor.OriginalCommit = domain.ConflictedObservation[domain.SHA]()
	anchor.CommentCommit = domain.ConflictedObservation[domain.SHA]()
	anchor.Path = domain.ConflictedObservation[domain.RepoPath]()
	anchor.Side = domain.ConflictedObservation[domain.Side]()
	anchor.StartSide = domain.ConflictedObservation[domain.Side]()
	anchor.Subject = domain.ConflictedObservation[domain.SubjectType]()
	anchor.OriginalLine = domain.ConflictedObservation[int64]()
	anchor.OriginalStartLine = domain.ConflictedObservation[int64]()
	anchor.Range = domain.ConflictedObservation[domain.LineRange]()
	return anchor
}

func cloneAnchorObservation(anchor domain.AnchorObservation) domain.AnchorObservation {
	anchor.OriginalCommit = cloneSHAObservation(anchor.OriginalCommit)
	anchor.CommentCommit = cloneSHAObservation(anchor.CommentCommit)
	anchor.Path = clonePathObservation(anchor.Path)
	return anchor
}

func cloneSHAObservation(observation domain.Observation[domain.SHA]) domain.Observation[domain.SHA] {
	if !observation.Known() {
		observation.Value = domain.SHA{}
		return observation
	}
	sha, err := domain.ParseSHA(strings.Clone(observation.Value.String()))
	if err != nil {
		observation.State = domain.ObservationInvalid
		observation.Value = domain.SHA{}
		return observation
	}
	observation.Value = sha
	return observation
}

func cloneIntObservation(observation domain.Observation[int64]) domain.Observation[int64] {
	return observation
}

func platformForGroup(ctx context.Context, view ports.ReviewThreadsView, group *graphThreadGroup) domain.PlatformState {
	platform := domain.PlatformState{}
	if view == nil || group == nil || group.threadIdentityConflict || !group.provenanceTrusted {
		return platform
	}
	resolved := domain.UnknownObservation[bool]()
	outdated := domain.UnknownObservation[bool]()
	for _, index := range group.threadIndexes {
		if ctx.Err() != nil {
			return domain.PlatformState{}
		}
		thread, ok := view.ThreadAt(index)
		if !ok {
			continue
		}
		observedResolved, observedOutdated := thread.Resolved, thread.Outdated
		if thread.ObservationConflicted {
			observedResolved, observedOutdated = domain.ConflictedObservation[bool](), domain.ConflictedObservation[bool]()
		}
		resolved = mergeDomainObservation(resolved, observedResolved)
		outdated = mergeDomainObservation(outdated, observedOutdated)
	}
	if resolved.Known() {
		platform.Resolved = domain.KnownBool(resolved.Value)
	}
	if outdated.Known() {
		platform.Outdated = domain.KnownBool(outdated.Value)
	}
	return platform
}

func recordProvenanceConsistent(restRoot *restRootGroup, graphGroup *graphThreadGroup,
	rest ports.ReviewCommentsView, threads ports.ReviewThreadsView, restUsable, threadsUsable,
	restHeadConsistent, graphHeadConsistent, graphqlPRConsistent bool) bool {
	restConsistent := restRoot == nil || restUsable && restHeadConsistent
	graphConsistent := graphGroup == nil || threadsUsable && graphHeadConsistent && graphqlPRConsistent
	if restRoot != nil && graphGroup != nil && !ports.SameIdentityAttempt(rest.Provenance().Identity, threads.Provenance().Identity) {
		return false
	}
	return restConsistent && graphConsistent
}

func collectionDomainCoverage(coverage ports.CollectionCoverage) domain.CoverageState {
	switch coverage {
	case ports.CollectionCoverageComplete:
		return domain.CoverageComplete
	case ports.CollectionCoveragePartial:
		return domain.CoveragePartial
	default:
		return domain.CoverageUnknown
	}
}

func enumerationDomainCoverage(coverage ports.EnumerationCoverage) domain.CoverageState {
	switch coverage {
	case ports.EnumerationCoverageComplete:
		return domain.CoverageComplete
	case ports.EnumerationCoveragePartial:
		return domain.CoveragePartial
	default:
		return domain.CoverageUnknown
	}
}

func nestedCoverageForGroup(ctx context.Context, view ports.ReviewThreadsView,
	group *graphThreadGroup) domain.CoverageState {
	if view == nil || group == nil || len(group.threadIndexes) == 0 {
		return domain.CoverageUnknown
	}
	complete := true
	partial := false
	for _, index := range group.threadIndexes {
		if ctx.Err() != nil {
			return domain.CoverageUnknown
		}
		switch view.NestedCoverage(index) {
		case ports.EnumerationCoverageComplete:
		case ports.EnumerationCoveragePartial:
			partial = true
			complete = false
		default:
			complete = false
		}
	}
	if complete {
		return domain.CoverageComplete
	}
	if partial {
		return domain.CoveragePartial
	}
	return domain.CoverageUnknown
}

func authorReplyForRecord(ctx context.Context, identity ports.PRIdentity, restRoot *restRootGroup, graphGroup *graphThreadGroup,
	rest ports.ReviewCommentsView, threads ports.ReviewThreadsView, restEntries []restEntry,
	restReplyIndicesByRoot map[int][]int, restProofs []relationshipProof, restRelationshipsUnambiguous, restSourceTrusted bool,
	graphEntries []graphEntry, graphProofs []relationshipProof, graphSourceTrusted, rootIdentityTrusted bool) (domain.BoolObservation, domain.CoverageState) {
	candidateCapacity := 0
	if restRoot != nil {
		candidateCapacity += len(restReplyIndicesByRoot[firstRESTRootEntry(restRoot)])
	}
	if graphGroup != nil {
		candidateCapacity += len(graphGroup.commentIndexes)
	}
	candidates := make([]domain.ReplyCandidate, 0, candidateCapacity)
	rootAuthor := domain.UnknownObservation[ports.AuthorLogin]()
	rootCreatedAt := domain.UnknownObservation[time.Time]()
	restRelationsUnambiguous, graphRelationsUnambiguous := restRelationshipsUnambiguous, true
	relevantComplete := restRoot != nil && graphGroup != nil && rest != nil && threads != nil &&
		rest.Coverage() == ports.CollectionCoverageComplete && threads.Coverage() == ports.CollectionCoverageComplete &&
		threads.OuterCoverage() == ports.EnumerationCoverageComplete && nestedCoverageForGroup(ctx, threads, graphGroup) == domain.CoverageComplete &&
		graphGroup.provenanceTrusted && restSourceTrusted && graphSourceTrusted
	if ctx.Err() != nil {
		return domain.UnknownBool(), domain.CoverageUnknown
	}
	positiveSeen := false
	if restRoot != nil && rest != nil {
		author, createdAt := restRootReplyFacts(ctx, rest, restEntries, restRoot)
		if ctx.Err() != nil {
			return domain.UnknownBool(), domain.CoverageUnknown
		}
		rootAuthor = mergeAuthorObservation(rootAuthor, author)
		rootCreatedAt = mergeDomainObservation(rootCreatedAt, createdAt)
	}
	if graphGroup != nil && threads != nil {
		author, createdAt := graphRootReplyFacts(ctx, threads, graphGroup, graphEntries)
		if ctx.Err() != nil {
			return domain.UnknownBool(), domain.CoverageUnknown
		}
		rootAuthor = mergeAuthorObservation(rootAuthor, author)
		rootCreatedAt = mergeDomainObservation(rootCreatedAt, createdAt)
	}
	if restRoot != nil && rest != nil {
		restCandidates, positive := restReplyCandidates(ctx, identity, rest, restEntries, restRoot,
			restReplyIndicesByRoot[firstRESTRootEntry(restRoot)], restProofs, rootCreatedAt, restSourceTrusted)
		if ctx.Err() != nil {
			return domain.UnknownBool(), domain.CoverageUnknown
		}
		candidates = append(candidates, restCandidates...)
		positiveSeen = positiveSeen || positive
	}
	if graphGroup != nil && threads != nil {
		graphCandidates, unambiguous, positive := graphReplyCandidates(ctx, identity, threads, graphGroup, graphEntries, graphProofs, rootCreatedAt, graphSourceTrusted)
		if ctx.Err() != nil {
			return domain.UnknownBool(), domain.CoverageUnknown
		}
		candidates = append(candidates, graphCandidates...)
		graphRelationsUnambiguous = unambiguous
		positiveSeen = positiveSeen || positive
	}
	_, prAuthorKnown := identity.Author().Value()
	rootAuthorKnown := false
	if rootAuthor.Known() && rootCreatedAt.Known() {
		_, rootAuthorKnown = rootAuthor.Value.Value()
	}
	relationshipsUnambiguous := restRelationsUnambiguous && graphRelationsUnambiguous
	reply := domain.DecideAuthorReply(prAuthorKnown, rootAuthorKnown, rootIdentityTrusted,
		relevantComplete, relationshipsUnambiguous, candidates)
	coverage := domain.CoverageUnknown
	if relevantComplete && relationshipsUnambiguous {
		coverage = domain.CoverageComplete
	} else if positiveSeen || rest != nil || threads != nil {
		coverage = domain.CoveragePartial
	}
	return reply, coverage
}

func restRootReplyFacts(ctx context.Context, view ports.ReviewCommentsView, entries []restEntry,
	root *restRootGroup) (domain.Observation[ports.AuthorLogin], domain.Observation[time.Time]) {
	author, createdAt := domain.UnknownObservation[ports.AuthorLogin](), domain.UnknownObservation[time.Time]()
	for _, index := range root.indices {
		if ctx.Err() != nil {
			return domain.UnknownObservation[ports.AuthorLogin](), domain.UnknownObservation[time.Time]()
		}
		if index < 0 || index >= len(entries) {
			continue
		}
		comment, ok := view.ObservationAt(entries[index].index)
		if ok {
			author = mergeAuthorObservation(author, comment.Author)
			createdAt = mergeDomainObservation(createdAt, comment.CreatedAt)
		}
	}
	return author, createdAt
}

func graphRootReplyFacts(ctx context.Context, view ports.ReviewThreadsView, group *graphThreadGroup,
	entries []graphEntry) (domain.Observation[ports.AuthorLogin], domain.Observation[time.Time]) {
	author, createdAt := domain.UnknownObservation[ports.AuthorLogin](), domain.UnknownObservation[time.Time]()
	if !group.rootKnown || group.rootIndex < 0 || group.rootIndex >= len(entries) {
		return author, createdAt
	}
	for _, index := range group.commentIndexes {
		if ctx.Err() != nil {
			return domain.UnknownObservation[ports.AuthorLogin](), domain.UnknownObservation[time.Time]()
		}
		if index < 0 || index >= len(entries) || entries[index].duplicate || entries[index].nodeID != group.rootNodeID {
			continue
		}
		comment, ok := view.CommentAt(entries[index].index)
		if !ok || !compatibleGraphRootRelation(entries[index].parentObservation.State) {
			continue
		}
		author = mergeAuthorObservation(author, comment.Author)
		createdAt = mergeDomainObservation(createdAt, comment.CreatedAt)
	}
	return author, createdAt
}

func restReplyCandidates(ctx context.Context, identity ports.PRIdentity, view ports.ReviewCommentsView, entries []restEntry,
	root *restRootGroup, replyIndices []int, proofs []relationshipProof,
	rootTime domain.Observation[time.Time], sourceTrusted bool) ([]domain.ReplyCandidate, bool) {
	candidates := make([]domain.ReplyCandidate, 0, len(replyIndices))
	if view == nil || root == nil {
		return candidates, false
	}
	rootEntry := firstRESTRootEntry(root)
	if rootEntry < 0 || rootEntry >= len(entries) || len(proofs) != len(entries) {
		return candidates, false
	}
	positive := false
	for _, entryIndex := range replyIndices {
		if ctx.Err() != nil {
			return candidates, positive
		}
		if entryIndex < 0 || entryIndex >= len(entries) || entries[entryIndex].duplicate {
			continue
		}
		proof := proofs[entryIndex]
		if !proof.known || !proof.linked || proof.rootIndex != rootEntry {
			continue
		}
		entry := entries[entryIndex]
		comment, exists := view.ObservationAt(entry.index)
		if !exists {
			continue
		}
		identityKnown := entry.validRESTID || entry.validNodeID
		candidate := domain.ReplyCandidate{LinkKnown: true, LinkedToRoot: true,
			IdentityTrusted: sourceTrusted && identityKnown && !entry.identityBad && !entry.relationshipConflict &&
				!root.conflict && !root.identityUnknown && !root.relationshipConflict,
			Conflicted: entry.identityConflict || entry.relationshipConflict || entry.observationConflict ||
				entry.authorChronologyConflict || root.conflict || root.relationshipConflict ||
				comment.Author.State == domain.ObservationConflicted,
			AuthorMatches: authorMatchesPR(identity, comment.Author),
			RootCreatedAt: rootTime, ReplyCreatedAt: comment.CreatedAt}
		candidates = append(candidates, candidate)
		positive = positive || candidatePositive(candidate)
	}
	return candidates, positive
}

func graphReplyCandidates(ctx context.Context, identity ports.PRIdentity, view ports.ReviewThreadsView, group *graphThreadGroup,
	entries []graphEntry, proofs []relationshipProof, rootTime domain.Observation[time.Time], sourceTrusted bool) ([]domain.ReplyCandidate, bool, bool) {
	candidates := make([]domain.ReplyCandidate, 0, len(group.commentIndexes))
	if view == nil || group == nil || !group.rootKnown || group.rootIndex < 0 || group.rootIndex >= len(entries) || len(proofs) != len(entries) {
		return candidates, false, false
	}
	unambiguous, positive := !group.threadIdentityConflict && !group.rootConflict && !group.rootIdentityConflict &&
		!group.rootIdentityUnknown && !group.rootRelationshipConflict && group.provenanceTrusted && sourceTrusted, false
	for _, index := range group.commentIndexes {
		if ctx.Err() != nil {
			return candidates, false, positive
		}
		if index < 0 || index >= len(entries) || entries[index].duplicate || index == group.rootIndex {
			continue
		}
		comment, exists := view.CommentAt(entries[index].index)
		if !exists {
			unambiguous = false
			continue
		}
		proof := proofs[index]
		linked, known := proof.linked && proof.rootIndex == group.rootIndex, proof.known
		if !known {
			unambiguous = false
		}
		candidate := domain.ReplyCandidate{LinkKnown: known, LinkedToRoot: linked,
			IdentityTrusted: known && entries[index].nodeValid && !entries[index].identityBad &&
				!entries[index].identityConflict && !entries[index].relationshipConflict &&
				!group.threadIdentityConflict && !group.rootConflict && !group.rootIdentityConflict &&
				!group.rootIdentityUnknown && !group.rootRelationshipConflict && group.provenanceTrusted && sourceTrusted,
			Conflicted: entries[index].identityConflict || entries[index].relationshipConflict ||
				entries[index].observationConflict || entries[index].authorChronologyConflict ||
				comment.Author.State == domain.ObservationConflicted,
			AuthorMatches: authorMatchesPR(identity, comment.Author),
			RootCreatedAt: rootTime, ReplyCreatedAt: comment.CreatedAt}
		candidates = append(candidates, candidate)
		positive = positive || candidatePositive(candidate)
	}
	return candidates, unambiguous, positive
}

func firstRESTRootEntry(root *restRootGroup) int {
	if root == nil || len(root.indices) == 0 {
		return -1
	}
	return root.indices[0]
}

func authorMatchesPR(identity ports.PRIdentity, author domain.Observation[ports.AuthorLogin]) domain.Observation[bool] {
	prAuthor, known := identity.Author().Value()
	if !known || !author.Known() {
		return domain.UnknownObservation[bool]()
	}
	authorValue, authorKnown := author.Value.Value()
	if !authorKnown {
		return domain.UnknownObservation[bool]()
	}
	return domain.KnownObservation(sameGitHubLogin(prAuthor, authorValue))
}

func candidatePositive(candidate domain.ReplyCandidate) bool {
	return candidate.LinkKnown && candidate.LinkedToRoot && candidate.IdentityTrusted && !candidate.Conflicted &&
		candidate.AuthorMatches.Known() && candidate.AuthorMatches.Value && candidate.RootCreatedAt.Known() &&
		candidate.ReplyCreatedAt.Known() && candidate.ReplyCreatedAt.Value.After(candidate.RootCreatedAt.Value)
}
