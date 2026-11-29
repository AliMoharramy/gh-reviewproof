package app

import (
	"strings"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func buildRecord(identity ports.PRIdentity, restRoot *restRootGroup, graphGroup *graphThreadGroup,
	rest ports.ReviewCommentsView, threads ports.ReviewThreadsView, restEntries []restEntry,
	restRepliesByParent map[string][]int, restRelationshipsUnambiguous bool, graphEntries []graphEntry,
	restUsable, threadsUsable bool) LogicalReviewRecord {
	record := LogicalReviewRecord{}
	matched := restRoot != nil && graphGroup != nil && restRoot.matched && graphGroup.matched
	switch {
	case restRoot != nil && restRoot.conflict:
		record.Identity.Kind = RecordAmbiguous
	case graphGroup != nil && (graphGroup.identityConflict || graphGroup.rootConflict):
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
		restAnchor, hunk = restAnchorForGroup(rest, restEntries, restRoot)
		for _, index := range restRoot.indices {
			if index < 0 || index >= len(restEntries) {
				continue
			}
			entry := restEntries[index]
			if entry.validRESTID || entry.validNodeID {
				rootIdentityTrusted = !entry.identityBad && !restRoot.conflict
				break
			}
		}
		record.Identity.RESTID = restIdentityForGroup(rest, restEntries, restRoot)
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
		graphAnchor = graphAnchorForGroup(threads, graphGroup)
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
		if graphGroup.rootKnown && !graphGroup.identityConflict && !graphGroup.rootConflict {
			rootIdentityTrusted = restRoot == nil || matched
		}
		if restRoot == nil || !matched {
			record.Coverage.RESTEnumeration = domain.CoverageUnknown
		}
		record.Coverage.GraphQLOuter = enumerationDomainCoverage(threads.OuterCoverage())
		record.Coverage.GraphQLNested = nestedCoverageForGroup(threads, graphGroup)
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
		rootIdentityTrusted = rootIdentityTrusted && graphGroup.rootKnown && !graphGroup.identityConflict && !graphGroup.rootConflict
	}

	record.Platform = platformForGroup(threads, graphGroup)
	anchorProvenanceConsistent := recordProvenanceConsistent(identity, restRoot, graphGroup, rest, threads, restUsable, threadsUsable)
	record.Coverage.RootIdentityKnown = rootIdentityTrusted
	record.Coverage.HeadConsistent = anchorProvenanceConsistent
	record.Anchor = domain.ReconcileAnchor(restAnchor, graphAnchor, hunk, identity.HeadSHA(),
		anchorProvenanceConsistent, rootIdentityTrusted)
	for _, reason := range record.Anchor.Limitations {
		if reason == domain.ReasonIdentityConflict {
			record.addLimitation(IssueAnchorConflict)
			break
		}
	}
	if restRoot != nil && restRoot.conflict || graphGroup != nil && (graphGroup.identityConflict || graphGroup.rootConflict) {
		record.addLimitation(IssueIdentityConflict)
	}
	if restRoot != nil && restRoot.observationConflict || graphGroup != nil && graphGroup.observationConflict {
		record.addLimitation(IssueObservationConflict)
	}
	if graphGroup != nil && graphGroup.relationshipConflict {
		record.addLimitation(IssueParentConflict)
	}
	if restRoot != nil && restRoot.matched && graphGroup != nil && graphGroup.matched && !record.Anchor.StructuralEligible {
		record.addLimitation(IssueAnchorConflict)
	}

	reply, replyCoverage := authorReplyForRecord(identity, restRoot, graphGroup, rest, threads,
		restEntries, restRepliesByParent, restRelationshipsUnambiguous, graphEntries, rootIdentityTrusted)
	record.Platform.AuthorReplyObserved = reply
	record.Coverage.ReplyRelationships = replyCoverage
	return record
}

func restIdentityForGroup(view ports.ReviewCommentsView, entries []restEntry, group *restRootGroup) domain.Observation[string] {
	if view == nil || group == nil || len(group.indices) == 0 {
		return domain.UnknownObservation[string]()
	}
	result := domain.UnknownObservation[string]()
	for _, entryIndex := range group.indices {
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

func restAnchorForGroup(view ports.ReviewCommentsView, entries []restEntry, group *restRootGroup) (domain.AnchorObservation, domain.Observation[string]) {
	anchor := domain.AnchorObservation{}
	hunk := domain.UnknownObservation[string]()
	first := true
	for _, index := range group.indices {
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
		if comment.Anchor.DiffHunk.Known() {
			if !hunk.Known() {
				hunk = comment.Anchor.DiffHunk
			} else if hunk.Value != comment.Anchor.DiffHunk.Value {
				hunk = domain.ConflictedObservation[string]()
			}
		} else if comment.Anchor.DiffHunk.State == domain.ObservationInvalid || comment.Anchor.DiffHunk.State == domain.ObservationLimited ||
			comment.Anchor.DiffHunk.State == domain.ObservationConflicted {
			hunk = comment.Anchor.DiffHunk
		}
	}
	return cloneAnchorObservation(anchor), cloneStringObservation(hunk)
}

func graphAnchorForGroup(view ports.ReviewThreadsView, group *graphThreadGroup) domain.AnchorObservation {
	anchor := domain.AnchorObservation{}
	if view == nil || group == nil {
		return anchor
	}
	first := true
	for _, index := range group.threadIndexes {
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
		StartSide:         mergeDomainObservation(left.StartSide, right.StartSide),
		Subject:           mergeDomainObservation(left.Subject, right.Subject),
		OriginalLine:      mergeDomainObservation(left.OriginalLine, right.OriginalLine),
		OriginalStartLine: mergeDomainObservation(left.OriginalStartLine, right.OriginalStartLine),
		Range:             mergeDomainObservation(left.Range, right.Range),
	}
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
	anchor.Path = clonePathObservation(anchor.Path)
	return anchor
}

func cloneIntObservation(observation domain.Observation[int64]) domain.Observation[int64] {
	return observation
}

func platformForGroup(view ports.ReviewThreadsView, group *graphThreadGroup) domain.PlatformState {
	platform := domain.PlatformState{}
	if view == nil || group == nil || group.identityConflict {
		return platform
	}
	resolved := domain.UnknownObservation[bool]()
	outdated := domain.UnknownObservation[bool]()
	for _, index := range group.threadIndexes {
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

func recordProvenanceConsistent(identity ports.PRIdentity, restRoot *restRootGroup, graphGroup *graphThreadGroup,
	rest ports.ReviewCommentsView, threads ports.ReviewThreadsView, restUsable, threadsUsable bool) bool {
	restConsistent := restRoot == nil || restUsable && rest.Provenance().HeadMatchesExpected(identity)
	graphConsistent := graphGroup == nil || threadsUsable && threads.Provenance().HeadMatchesExpected(identity) &&
		graphPRIdentityConsistent(threads) && graphPRHeadConsistent(identity, threads)
	if restRoot != nil && graphGroup != nil && !ports.SameIdentityAttempt(rest.Provenance().Identity, threads.Provenance().Identity) {
		return false
	}
	return restConsistent && graphConsistent
}

func graphPRIdentityConsistent(view ports.ReviewThreadsView) bool {
	if view == nil {
		return false
	}
	var nodeID string
	for index := 0; index < view.PRObservationCount(); index++ {
		observation, ok := view.PRObservationAt(index)
		if !ok || observation.IdentityConflict || observation.NodeID.State == domain.ObservationConflicted {
			return false
		}
		if !observation.NodeID.Known() || !validOpaqueIdentity(observation.NodeID.Value) {
			return false
		}
		if nodeID != "" && nodeID != observation.NodeID.Value {
			return false
		}
		nodeID = observation.NodeID.Value
	}
	return true
}

func graphPRHeadConsistent(identity ports.PRIdentity, view ports.ReviewThreadsView) bool {
	if view == nil {
		return false
	}
	for index := 0; index < view.PRObservationCount(); index++ {
		observation, ok := view.PRObservationAt(index)
		if !ok || observation.HeadConflict || !observation.HeadSHA.Known() || observation.HeadSHA.Value != identity.HeadSHA() {
			return false
		}
	}
	return true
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

func nestedCoverageForGroup(view ports.ReviewThreadsView, group *graphThreadGroup) domain.CoverageState {
	if view == nil || group == nil || len(group.threadIndexes) == 0 {
		return domain.CoverageUnknown
	}
	complete := true
	partial := false
	for _, index := range group.threadIndexes {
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

func authorReplyForRecord(identity ports.PRIdentity, restRoot *restRootGroup, graphGroup *graphThreadGroup,
	rest ports.ReviewCommentsView, threads ports.ReviewThreadsView, restEntries []restEntry,
	restRepliesByParent map[string][]int, restRelationshipsUnambiguous bool,
	graphEntries []graphEntry, rootIdentityTrusted bool) (domain.BoolObservation, domain.CoverageState) {
	candidates := make([]domain.ReplyCandidate, 0, 16)
	rootAuthor := domain.UnknownObservation[ports.AuthorLogin]()
	rootCreatedAt := domain.UnknownObservation[time.Time]()
	restRelationsUnambiguous, graphRelationsUnambiguous := restRelationshipsUnambiguous, true
	relevantComplete := restRoot != nil && graphGroup != nil && rest != nil && threads != nil &&
		rest.Coverage() == ports.CollectionCoverageComplete && threads.Coverage() == ports.CollectionCoverageComplete &&
		threads.OuterCoverage() == ports.EnumerationCoverageComplete && nestedCoverageForGroup(threads, graphGroup) == domain.CoverageComplete
	positiveSeen := false
	if restRoot != nil && rest != nil {
		author, createdAt := restRootReplyFacts(rest, restEntries, restRoot)
		rootAuthor = mergeAuthorObservation(rootAuthor, author)
		rootCreatedAt = mergeDomainObservation(rootCreatedAt, createdAt)
	}
	if graphGroup != nil && threads != nil {
		author, createdAt := graphRootReplyFacts(threads, graphGroup, graphEntries)
		rootAuthor = mergeAuthorObservation(rootAuthor, author)
		rootCreatedAt = mergeDomainObservation(rootCreatedAt, createdAt)
	}
	if restRoot != nil && rest != nil {
		restCandidates, positive := restReplyCandidates(identity, rest, restEntries, restRoot, restRepliesByParent, rootCreatedAt)
		candidates = append(candidates, restCandidates...)
		positiveSeen = positiveSeen || positive
	}
	if graphGroup != nil && threads != nil {
		graphCandidates, unambiguous, positive := graphReplyCandidates(identity, threads, graphGroup, graphEntries, rootCreatedAt)
		candidates = append(candidates, graphCandidates...)
		graphRelationsUnambiguous = unambiguous
		positiveSeen = positiveSeen || positive
	}
	_, prAuthorKnown := identity.Author().Value()
	rootAuthorKnown := false
	if rootAuthor.Known() {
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

func restRootReplyFacts(view ports.ReviewCommentsView, entries []restEntry, root *restRootGroup) (domain.Observation[ports.AuthorLogin], domain.Observation[time.Time]) {
	author, createdAt := domain.UnknownObservation[ports.AuthorLogin](), domain.UnknownObservation[time.Time]()
	for _, index := range root.indices {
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

func graphRootReplyFacts(view ports.ReviewThreadsView, group *graphThreadGroup, entries []graphEntry) (domain.Observation[ports.AuthorLogin], domain.Observation[time.Time]) {
	author, createdAt := domain.UnknownObservation[ports.AuthorLogin](), domain.UnknownObservation[time.Time]()
	if !group.rootKnown || group.rootIndex < 0 || group.rootIndex >= len(entries) {
		return author, createdAt
	}
	for _, index := range group.commentIndexes {
		if index < 0 || index >= len(entries) || entries[index].duplicate || entries[index].nodeID != group.rootNodeID {
			continue
		}
		comment, ok := view.CommentAt(entries[index].index)
		if !ok || !compatibleGraphRootRelation(comment.ReplyToNodeID.State) {
			continue
		}
		author = mergeAuthorObservation(author, comment.Author)
		createdAt = mergeDomainObservation(createdAt, comment.CreatedAt)
	}
	return author, createdAt
}

func restReplyCandidates(identity ports.PRIdentity, view ports.ReviewCommentsView, entries []restEntry,
	root *restRootGroup, repliesByParent map[string][]int, rootTime domain.Observation[time.Time]) ([]domain.ReplyCandidate, bool) {
	candidates := make([]domain.ReplyCandidate, 0, 8)
	if view == nil || root == nil {
		return candidates, false
	}
	rootEntry := firstRESTRootEntry(root)
	if rootEntry < 0 || rootEntry >= len(entries) {
		return candidates, false
	}
	if _, ok := view.ObservationAt(entries[rootEntry].index); !ok {
		return candidates, false
	}
	positive := false
	if root.id == "" {
		return candidates, false
	}
	queue := []string{root.id}
	visitedParents := make(map[string]bool)
	visitedEntries := make(map[int]bool)
	for len(queue) > 0 {
		parentID := queue[0]
		queue = queue[1:]
		if visitedParents[parentID] {
			continue
		}
		visitedParents[parentID] = true
		for _, entryIndex := range repliesByParent[parentID] {
			if entryIndex < 0 || entryIndex >= len(entries) || entries[entryIndex].duplicate || visitedEntries[entryIndex] {
				continue
			}
			visitedEntries[entryIndex] = true
			entry := entries[entryIndex]
			comment, exists := view.ObservationAt(entry.index)
			if !exists {
				continue
			}
			if entry.relation == ports.ReviewCommentRelationRoot {
				continue
			}
			known := entry.relation == ports.ReviewCommentRelationReply && entry.validParentID && !entry.identityBad && !root.conflict
			candidate := domain.ReplyCandidate{LinkKnown: known, LinkedToRoot: true,
				IdentityTrusted: known,
				Conflicted:      entry.identityBad || entry.authorChronologyConflict || comment.Author.State == domain.ObservationConflicted,
				AuthorMatches:   authorMatchesPR(identity, comment.Author),
				RootCreatedAt:   rootTime, ReplyCreatedAt: comment.CreatedAt}
			candidates = append(candidates, candidate)
			positive = positive || candidatePositive(candidate)
			if entry.relation == ports.ReviewCommentRelationReply && entry.validRESTID {
				queue = append(queue, entry.restID)
			}
		}
	}
	return candidates, positive
}

func graphReplyCandidates(identity ports.PRIdentity, view ports.ReviewThreadsView, group *graphThreadGroup,
	entries []graphEntry, rootTime domain.Observation[time.Time]) ([]domain.ReplyCandidate, bool, bool) {
	candidates := make([]domain.ReplyCandidate, 0, 8)
	if view == nil || group == nil || !group.rootKnown || group.rootIndex < 0 || group.rootIndex >= len(entries) {
		return candidates, false, false
	}
	if _, ok := view.CommentAt(entries[group.rootIndex].index); !ok {
		return candidates, false, false
	}
	localNodeIndex := make(map[string][]int)
	for _, index := range group.commentIndexes {
		if index >= 0 && index < len(entries) && entries[index].nodeValid && !entries[index].duplicate {
			localNodeIndex[entries[index].nodeID] = append(localNodeIndex[entries[index].nodeID], index)
		}
	}
	unambiguous, positive := !group.identityConflict && !group.rootConflict && !group.relationshipConflict, false
	for _, index := range group.commentIndexes {
		if index < 0 || index >= len(entries) || entries[index].duplicate || index == group.rootIndex {
			continue
		}
		comment, exists := view.CommentAt(entries[index].index)
		if !exists {
			unambiguous = false
			continue
		}
		linked, known := graphReplyReachesRoot(index, group, entries, view, localNodeIndex, make(map[int]bool), 0)
		if !known {
			unambiguous = false
		}
		candidate := domain.ReplyCandidate{LinkKnown: known, LinkedToRoot: linked,
			IdentityTrusted: known && !entries[index].identityBad && !group.identityConflict && !group.rootConflict,
			Conflicted:      entries[index].identityBad || entries[index].authorChronologyConflict || comment.Author.State == domain.ObservationConflicted,
			AuthorMatches:   authorMatchesPR(identity, comment.Author),
			RootCreatedAt:   rootTime, ReplyCreatedAt: comment.CreatedAt}
		candidates = append(candidates, candidate)
		positive = positive || candidatePositive(candidate)
	}
	return candidates, unambiguous, positive
}

func graphReplyReachesRoot(entryIndex int, group *graphThreadGroup, entries []graphEntry,
	view ports.ReviewThreadsView, localNodeIndex map[string][]int,
	visiting map[int]bool, depth int) (bool, bool) {
	if depth > len(entries) || entryIndex < 0 || entryIndex >= len(entries) || visiting[entryIndex] || entries[entryIndex].identityBad {
		return false, false
	}
	_, ok := view.CommentAt(entries[entryIndex].index)
	if !ok || !entries[entryIndex].parentValid {
		return false, false
	}
	parentID := entries[entryIndex].parentNodeID
	if parentID == group.rootNodeID {
		return true, true
	}
	parentIndices := activeGraphEntries(entries, localNodeIndex[parentID])
	if len(parentIndices) != 1 {
		return false, false
	}
	parentComment, found := view.CommentAt(entries[parentIndices[0]].index)
	if !found || parentComment.ReplyToNodeID.State == domain.ObservationNull {
		return false, false
	}
	visiting[entryIndex] = true
	linked, known := graphReplyReachesRoot(parentIndices[0], group, entries, view, localNodeIndex, visiting, depth+1)
	delete(visiting, entryIndex)
	return linked, known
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
