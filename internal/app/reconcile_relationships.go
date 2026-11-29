package app

import (
	"context"
	"sort"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

type activeIdentitySelection struct {
	first int
	count int
}

func addSourceIssues(result *Result, rest ports.ReviewCommentsView, threads ports.ReviewThreadsView,
	restUsable, threadsUsable bool) {
	if result == nil {
		return
	}
	if restUsable {
		for _, issue := range rest.Issues() {
			count := safeIssueCount(issue.Count)
			switch issue.Impact {
			case ports.CollectionIssueCoverageGap:
				result.addIssue(IssueCollectionIncomplete, count)
			case ports.CollectionIssueRecordLimitation:
				result.addIssue(IssueNonfatalCollectionError, count)
			case ports.CollectionIssueFatalFailure:
				result.addIssue(IssueFatalAcquisition, count)
			}
		}
	}
	if threadsUsable {
		for _, issue := range threads.Issues() {
			count := safeIssueCount(issue.Count)
			switch issue.Impact {
			case ports.CollectionIssueCoverageGap:
				result.addIssue(IssueCollectionIncomplete, count)
			case ports.CollectionIssueRecordLimitation:
				result.addIssue(IssueNonfatalCollectionError, count)
			case ports.CollectionIssueFatalFailure:
				result.addIssue(IssueFatalAcquisition, count)
			}
		}
		if threads.OuterCoverage() != ports.EnumerationCoverageComplete {
			result.addIssue(IssueCollectionIncomplete, 1)
		}
		for index := 0; index < threads.ThreadCount(); index++ {
			if threads.NestedCoverage(index) != ports.EnumerationCoverageComplete {
				result.addIssue(IssueCollectionIncomplete, 1)
			}
		}
	}
}

func safeIssueCount(value uint64) int64 {
	if value == 0 {
		return 1
	}
	if value > uint64(^uint64(0)>>1) {
		return int64(^uint64(0) >> 1)
	}
	return int64(value)
}

func validateRESTRelationships(ctx context.Context, result *Result, view ports.ReviewCommentsView,
	entries []restEntry) (bool, []relationshipProof) {
	proofs := make([]relationshipProof, len(entries))
	if result == nil || view == nil {
		return false, proofs
	}
	unambiguous := true
	byID := make(map[string]activeIdentitySelection)
	for index, entry := range entries {
		if ctx.Err() != nil {
			return false, proofs
		}
		if entry.validRESTID && !entry.duplicate {
			group := byID[entry.restID]
			if group.count == 0 {
				group.first = index
				group.count = 1
			}
			byID[entry.restID] = group
		}
	}
	state := make([]uint8, len(entries))
	positions := make([]int, len(entries))
	path := make([]int, 0, len(entries))
	for index, entry := range entries {
		if ctx.Err() != nil {
			return false, proofs
		}
		if entry.duplicate {
			continue
		}
		if entry.relation == ports.ReviewCommentRelationRoot {
			if entry.identityConflict || entry.relationshipConflict {
				unambiguous = false
				result.addIssue(IssueParentConflict, 1)
				result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, 1)
				proofs[index] = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
			} else if entry.identityBad || !entry.validRESTID && !entry.validNodeID {
				unambiguous = false
				result.addIssue(IssueParentUnknown, 1)
				result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, 1)
				proofs[index] = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
			} else {
				proofs[index] = relationshipProof{known: true, linked: true, rootIndex: index}
			}
			continue
		}
		if entry.relation != ports.ReviewCommentRelationReply && entry.relation != ports.ReviewCommentRelationUnknown {
			continue
		}
		if state[index] == 2 {
			if !proofs[index].known {
				unambiguous = false
			}
			continue
		}
		path = path[:0]
		current := index
		outcome := relationshipProof{rootIndex: -1}
		for {
			if ctx.Err() != nil {
				return false, proofs
			}
			if current < 0 || current >= len(entries) {
				outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
				break
			}
			if state[current] == 2 {
				outcome = proofs[current]
				break
			}
			if positions[current] != 0 {
				outcome = relationshipProof{issue: IssueParentCycle, rootIndex: -1}
				break
			}
			positions[current] = len(path) + 1
			state[current] = 1
			path = append(path, current)
			currentEntry := entries[current]
			if currentEntry.identityConflict || currentEntry.relationshipConflict {
				outcome = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
				break
			}
			if currentEntry.identityBad || currentEntry.relationshipUnknown ||
				!currentEntry.validRESTID && !currentEntry.validNodeID {
				outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
				break
			}
			if currentEntry.relation != ports.ReviewCommentRelationReply || !currentEntry.validParentID {
				outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
				break
			}
			parentGroup := byID[currentEntry.parentID]
			parentIndex, parentCount := parentGroup.first, parentGroup.count
			if parentCount == 0 {
				outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
				break
			}
			if parentCount != 1 {
				outcome = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
				break
			}
			parent := entries[parentIndex]
			if parent.identityConflict || parent.relationshipConflict {
				outcome = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
				break
			}
			if parent.identityBad || parent.relationshipUnknown || !parent.validRESTID && !parent.validNodeID {
				outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
				break
			}
			if parent.relation == ports.ReviewCommentRelationRoot {
				outcome = relationshipProof{known: true, linked: true, rootIndex: parentIndex}
				break
			}
			if parent.relation != ports.ReviewCommentRelationReply {
				outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
				break
			}
			current = parentIndex
		}
		for pathIndex := len(path) - 1; pathIndex >= 0; pathIndex-- {
			entryIndex := path[pathIndex]
			proofs[entryIndex] = outcome
			state[entryIndex] = 2
			positions[entryIndex] = 0
		}
		if !proofs[index].known {
			unambiguous = false
			issue := proofs[index].issue
			if issue == 0 {
				issue = IssueParentUnknown
			}
			result.addIssue(issue, 1)
			result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, 1)
		}
	}
	return unambiguous, proofs
}

func indexRESTRepliesByRoot(ctx context.Context, entries []restEntry, proofs []relationshipProof) (map[int][]int, bool) {
	byRoot := make(map[int][]int)
	if len(entries) != len(proofs) {
		return byRoot, false
	}
	for index, proof := range proofs {
		if ctx.Err() != nil {
			return byRoot, false
		}
		if entries[index].duplicate || entries[index].relation == ports.ReviewCommentRelationRoot ||
			!proof.known || !proof.linked || proof.rootIndex < 0 {
			continue
		}
		byRoot[proof.rootIndex] = append(byRoot[proof.rootIndex], index)
	}
	return byRoot, true
}

func validateGraphRelationships(ctx context.Context, result *Result, view ports.ReviewThreadsView, entries []graphEntry,
	globalNodeIndex map[string][]int, groups map[string]*graphThreadGroup) []relationshipProof {
	proofs := make([]relationshipProof, len(entries))
	if result == nil || view == nil {
		return proofs
	}
	state := make([]uint8, len(entries))
	positions := make([]int, len(entries))
	path := make([]int, 0, len(entries))
	crossThreadNode := make(map[string]bool)
	nodeOwner := make(map[string]string)
	for nodeID, indices := range globalNodeIndex {
		if ctx.Err() != nil {
			return proofs
		}
		owner := ""
		for _, index := range indices {
			if ctx.Err() != nil {
				return proofs
			}
			if index < 0 || index >= len(entries) || entries[index].duplicate || !entries[index].threadValid {
				continue
			}
			if owner == "" {
				owner = entries[index].threadID
			} else if owner != entries[index].threadID {
				crossThreadNode[nodeID] = true
				break
			}
		}
		if owner != "" {
			nodeOwner[nodeID] = owner
		}
	}
	for _, group := range groups {
		if ctx.Err() != nil {
			return proofs
		}
		local := make(map[string]activeIdentitySelection)
		for _, index := range group.commentIndexes {
			if ctx.Err() != nil {
				return proofs
			}
			if index >= 0 && index < len(entries) && entries[index].nodeValid && !entries[index].duplicate {
				selection := local[entries[index].nodeID]
				if selection.count == 0 {
					selection.first = index
					selection.count = 1
				} else if entries[selection.first].identityConflict || entries[index].identityConflict {
					selection.count = 2
				}
				local[entries[index].nodeID] = selection
			}
		}
		for _, index := range group.commentIndexes {
			if ctx.Err() != nil {
				return proofs
			}
			if index < 0 || index >= len(entries) || entries[index].duplicate {
				continue
			}
			_, ok := view.CommentAt(entries[index].index)
			if !ok {
				proofs[index] = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
				result.addIssue(IssueParentUnknown, 1)
				result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, 1)
				continue
			}
			if entries[index].parentObservation.State == domain.ObservationNull {
				if group.rootKnown && entries[index].nodeID == group.rootNodeID && !entries[index].identityBad &&
					!entries[index].identityConflict && !entries[index].relationshipConflict && group.provenanceTrusted {
					proofs[index] = relationshipProof{known: true, linked: true, rootIndex: group.rootIndex}
				} else if entries[index].identityConflict || entries[index].relationshipConflict || group.rootConflict {
					proofs[index] = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
				} else {
					proofs[index] = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
				}
				continue
			}
			proofs[index] = resolveGraphRelationship(ctx, index, group, entries, view,
				local, nodeOwner, crossThreadNode, state, positions, path, proofs)
			if !proofs[index].known {
				issue := proofs[index].issue
				if issue == 0 {
					issue = IssueParentUnknown
				}
				result.addIssue(issue, 1)
				result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, 1)
			}
		}
	}
	return proofs
}

func resolveGraphRelationship(ctx context.Context, start int, group *graphThreadGroup,
	entries []graphEntry, view ports.ReviewThreadsView, local map[string]activeIdentitySelection,
	nodeOwner map[string]string, crossThreadNode map[string]bool,
	state []uint8, positions []int, path []int, proofs []relationshipProof) relationshipProof {
	if start < 0 || start >= len(entries) || group == nil || group.threadIdentityConflict || group.rootConflict {
		return relationshipProof{issue: IssueParentConflict, rootIndex: -1}
	}
	path = path[:0]
	current := start
	outcome := relationshipProof{rootIndex: -1}
	for {
		if ctx.Err() != nil {
			return relationshipProof{issue: contextIssue(ctx), rootIndex: -1}
		}
		if current < 0 || current >= len(entries) {
			outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
			break
		}
		if state[current] == 2 {
			outcome = proofs[current]
			break
		}
		if positions[current] != 0 {
			outcome = relationshipProof{issue: IssueParentCycle, rootIndex: -1}
			break
		}
		positions[current] = len(path) + 1
		state[current] = 1
		path = append(path, current)
		entry := entries[current]
		if entry.identityConflict || entry.relationshipConflict {
			outcome = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
			break
		}
		if entry.identityBad || entry.relationshipUnknown || !entry.nodeValid {
			outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
			break
		}
		_, ok := view.CommentAt(entry.index)
		if !ok {
			outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
			break
		}
		if !entry.parentValid || entry.parentObservation.State != domain.ObservationValid {
			outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
			break
		}
		parentSelection := local[entry.parentNodeID]
		parentIndex, parentCount := parentSelection.first, parentSelection.count
		if entry.parentNodeID == group.rootNodeID {
			if parentCount == 1 && entries[parentIndex].nodeID == group.rootNodeID &&
				!entries[parentIndex].identityBad && !entries[parentIndex].identityConflict &&
				!entries[parentIndex].relationshipConflict {
				outcome = relationshipProof{known: true, linked: true, rootIndex: group.rootIndex}
			} else {
				outcome = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
			}
			break
		}
		if parentCount == 0 {
			if crossThreadNode[entry.parentNodeID] || nodeOwner[entry.parentNodeID] != "" &&
				nodeOwner[entry.parentNodeID] != group.id {
				outcome = relationshipProof{issue: IssueCrossThreadParent, rootIndex: -1}
			} else {
				outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
			}
			break
		}
		if parentCount != 1 {
			outcome = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
			break
		}
		parentEntry := entries[parentIndex]
		if parentEntry.identityConflict || parentEntry.relationshipConflict {
			outcome = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
			break
		}
		if parentEntry.identityBad || parentEntry.relationshipUnknown || !parentEntry.nodeValid {
			outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
			break
		}
		_, found := view.CommentAt(parentEntry.index)
		if !found {
			outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
			break
		}
		if parentEntry.parentObservation.State == domain.ObservationNull {
			if group.rootKnown && parentEntry.nodeID == group.rootNodeID {
				outcome = relationshipProof{known: true, linked: true, rootIndex: group.rootIndex}
			} else {
				outcome = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
			}
			break
		}
		current = parentIndex
	}
	for pathIndex := len(path) - 1; pathIndex >= 0; pathIndex-- {
		entryIndex := path[pathIndex]
		proofs[entryIndex] = outcome
		state[entryIndex] = 2
		positions[entryIndex] = 0
	}
	return outcome
}

type crossSourceCommentFacts struct {
	author               domain.Observation[ports.AuthorLogin]
	createdAt            domain.Observation[time.Time]
	numericID            domain.Observation[string]
	restParentID         domain.Observation[string]
	graphParentNodeID    domain.Observation[string]
	restRoot             bool
	restReply            bool
	graphRoot            bool
	graphReply           bool
	identityConflict     bool
	relationshipConflict bool
	observationConflict  bool
}

func sortedIdentityGroupKeys(groups map[string][]int) []string {
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// detectCrossSourceIdentityConflicts compares accumulated facts for every exact
// comment-node group. It never chooses a representative, so an unavailable
// first row cannot conceal later known evidence and excluded rows still
// participate in conflict validation.
func detectCrossSourceIdentityConflicts(ctx context.Context, result *Result, restEntries []restEntry,
	restByID, restByNode map[string][]int, graphEntries []graphEntry,
	graphByNode, graphByDatabase map[string][]int, groups map[string]*graphThreadGroup) bool {
	if result == nil {
		return true
	}
	restParentNodes, ok := restNodeFactsByNumericID(ctx, restEntries, restByID)
	if !ok {
		return false
	}
	conflictedNodeIDs := make(map[string]struct{})
	for _, nodeID := range sortedIdentityGroupKeys(restByNode) {
		if ctx.Err() != nil {
			return false
		}
		restIndices := restByNode[nodeID]
		graphIndices := graphByNode[nodeID]
		if len(graphIndices) == 0 {
			continue
		}
		restFacts, complete := summarizeRESTCrossSourceFacts(ctx, restEntries, restIndices)
		if !complete {
			return false
		}
		graphFacts, complete := summarizeGraphCrossSourceFacts(ctx, graphEntries, graphIndices)
		if !complete {
			return false
		}
		identityConflict := restFacts.identityConflict || graphFacts.identityConflict ||
			crossFactConflict(restFacts.numericID, graphFacts.numericID, func(left, right string) bool { return left == right })
		observationConflict := restFacts.observationConflict || graphFacts.observationConflict ||
			crossFactConflict(restFacts.author, graphFacts.author, sameAuthorLogin) ||
			crossFactConflict(restFacts.createdAt, graphFacts.createdAt, func(left, right time.Time) bool { return left.Equal(right) })
		relationshipConflict := restFacts.relationshipConflict || graphFacts.relationshipConflict ||
			restFacts.restRoot && graphFacts.graphReply || restFacts.restReply && graphFacts.graphRoot ||
			restFacts.restRoot && restFacts.restReply || graphFacts.graphRoot && graphFacts.graphReply ||
			restFacts.restParentID.State == domain.ObservationConflicted ||
			graphFacts.graphParentNodeID.State == domain.ObservationConflicted
		if restFacts.restReply && restFacts.restParentID.Known() {
			parentNode := restParentNodes[restFacts.restParentID.Value]
			if parentNode.State == domain.ObservationConflicted ||
				parentNode.Known() && graphFacts.graphParentNodeID.Known() &&
					parentNode.Value != graphFacts.graphParentNodeID.Value {
				relationshipConflict = true
			}
		}
		if !markCrossSourceGroupConflict(ctx, result, restEntries, restIndices, graphEntries, graphIndices, groups,
			identityConflict, relationshipConflict, observationConflict) {
			return false
		}
	}
	// Numeric IDs are only corroboration. When both providers report the same
	// numeric ID for different exact node IDs, preserve the contradiction on both
	// affected groups without treating the numeric value as a join key.
	for _, numericID := range sortedIdentityGroupKeys(restByID) {
		if ctx.Err() != nil {
			return false
		}
		restIndices := restByID[numericID]
		graphIndices := graphByDatabase[numericID]
		if len(graphIndices) == 0 {
			continue
		}
		restNodeID, complete := restNodeIDForEntries(ctx, restEntries, restIndices)
		if !complete {
			return false
		}
		graphNodeID, complete := graphNodeIDForEntries(ctx, graphEntries, graphIndices)
		if !complete {
			return false
		}
		identityConflict := crossFactConflict(restNodeID, graphNodeID, func(left, right string) bool { return left == right })
		if !markCrossSourceGroupConflict(ctx, result, restEntries, restIndices, graphEntries, graphIndices, groups,
			identityConflict, false, false) {
			return false
		}
		if identityConflict {
			for _, index := range restIndices {
				if ctx.Err() != nil {
					return false
				}
				if index >= 0 && index < len(restEntries) && restEntries[index].validNodeID {
					conflictedNodeIDs[restEntries[index].nodeID] = struct{}{}
				}
			}
			for _, index := range graphIndices {
				if ctx.Err() != nil {
					return false
				}
				if index >= 0 && index < len(graphEntries) && graphEntries[index].nodeValid {
					conflictedNodeIDs[graphEntries[index].nodeID] = struct{}{}
				}
			}
		}
	}
	return propagateNumericIdentityConflicts(ctx, restEntries, restByNode, graphEntries,
		graphByNode, groups, conflictedNodeIDs)
}

// propagateNumericIdentityConflicts spreads proven numeric corroboration
// contradictions to every observation in the involved exact-node groups.
// Collecting identities first keeps overlapping groups to one bounded fanout
// pass; missing numeric values inherit a contradiction only after known values
// established it.
func propagateNumericIdentityConflicts(ctx context.Context, restEntries []restEntry,
	restByNode map[string][]int, graphEntries []graphEntry, graphByNode map[string][]int,
	groups map[string]*graphThreadGroup, nodeIDs map[string]struct{}) bool {
	orderedNodeIDs := make([]string, 0, len(nodeIDs))
	for nodeID := range nodeIDs {
		if ctx.Err() != nil {
			return false
		}
		orderedNodeIDs = append(orderedNodeIDs, nodeID)
	}
	sort.Strings(orderedNodeIDs)
	for _, nodeID := range orderedNodeIDs {
		if ctx.Err() != nil {
			return false
		}
		for _, index := range restByNode[nodeID] {
			if ctx.Err() != nil {
				return false
			}
			if index >= 0 && index < len(restEntries) {
				entry := &restEntries[index]
				entry.identityBad, entry.identityConflict, entry.identityCollisionCounted = true, true, true
			}
		}
		for _, index := range graphByNode[nodeID] {
			if ctx.Err() != nil {
				return false
			}
			if index >= 0 && index < len(graphEntries) {
				entry := &graphEntries[index]
				entry.identityBad, entry.identityConflict, entry.identityCollisionCounted = true, true, true
				if group := groups[entry.threadID]; group != nil {
					group.identityConflict = true
				}
			}
		}
	}
	return ctx.Err() == nil
}

func summarizeRESTCrossSourceFacts(ctx context.Context, entries []restEntry,
	indices []int) (crossSourceCommentFacts, bool) {
	facts := crossSourceCommentFacts{
		author:    domain.UnknownObservation[ports.AuthorLogin](),
		createdAt: domain.UnknownObservation[time.Time](), numericID: domain.UnknownObservation[string](),
		restParentID: domain.UnknownObservation[string](), graphParentNodeID: domain.UnknownObservation[string](),
	}
	for _, index := range indices {
		if ctx.Err() != nil {
			return facts, false
		}
		if index < 0 || index >= len(entries) {
			continue
		}
		entry := entries[index]
		facts.author = mergeConflictSummary(facts.author, entry.author, sameAuthorLogin)
		facts.createdAt = mergeConflictSummary(facts.createdAt, entry.createdAt, func(left, right time.Time) bool { return left.Equal(right) })
		if entry.validRESTID {
			facts.numericID = mergeConflictSummary(facts.numericID, domain.KnownObservation(entry.restID), func(left, right string) bool { return left == right })
		}
		facts.restParentID = mergeParentConflictSummary(facts.restParentID,
			normalizeRESTNumericObservation(entry.parentObservation), func(left, right string) bool { return left == right })
		facts.restRoot = facts.restRoot || entry.relation == ports.ReviewCommentRelationRoot
		facts.restReply = facts.restReply || entry.relation == ports.ReviewCommentRelationReply
		facts.identityConflict = facts.identityConflict || entry.identityConflict
		facts.relationshipConflict = facts.relationshipConflict || entry.relationshipConflict
		facts.observationConflict = facts.observationConflict || entry.observationConflict || entry.authorChronologyConflict
	}
	return facts, ctx.Err() == nil
}

func summarizeGraphCrossSourceFacts(ctx context.Context, entries []graphEntry,
	indices []int) (crossSourceCommentFacts, bool) {
	facts := crossSourceCommentFacts{
		author:    domain.UnknownObservation[ports.AuthorLogin](),
		createdAt: domain.UnknownObservation[time.Time](), numericID: domain.UnknownObservation[string](),
		restParentID: domain.UnknownObservation[string](), graphParentNodeID: domain.UnknownObservation[string](),
	}
	for _, index := range indices {
		if ctx.Err() != nil {
			return facts, false
		}
		if index < 0 || index >= len(entries) {
			continue
		}
		entry := entries[index]
		facts.author = mergeConflictSummary(facts.author, entry.author, sameAuthorLogin)
		facts.createdAt = mergeConflictSummary(facts.createdAt, entry.createdAt, func(left, right time.Time) bool { return left.Equal(right) })
		if entry.databaseValid {
			facts.numericID = mergeConflictSummary(facts.numericID, domain.KnownObservation(entry.databaseID), func(left, right string) bool { return left == right })
		}
		parent := entry.parentObservation
		if parent.Known() && !validOpaqueIdentity(parent.Value) {
			parent = domain.InvalidObservation[string]()
		}
		facts.graphParentNodeID = mergeParentConflictSummary(facts.graphParentNodeID, parent, func(left, right string) bool { return left == right })
		facts.graphRoot = facts.graphRoot || parent.State == domain.ObservationNull
		facts.graphReply = facts.graphReply || entry.parentValid
		facts.identityConflict = facts.identityConflict || entry.identityConflict
		facts.relationshipConflict = facts.relationshipConflict || entry.relationshipConflict
		facts.observationConflict = facts.observationConflict || entry.observationConflict || entry.authorChronologyConflict
	}
	return facts, ctx.Err() == nil
}

func normalizeRESTNumericObservation(observation domain.Observation[string]) domain.Observation[string] {
	if observation.State == domain.ObservationConflicted {
		return domain.ConflictedObservation[string]()
	}
	if !observation.Known() {
		return observation
	}
	if !domain.ValidDecimalIdentity(observation.Value) || len(observation.Value) > maximumOpaqueIdentityBytes {
		return domain.InvalidObservation[string]()
	}
	return domain.KnownObservation(domain.CanonicalDecimalIdentity(observation.Value))
}

func crossFactConflict[T any](left, right domain.Observation[T], equal func(T, T) bool) bool {
	if left.State == domain.ObservationConflicted || right.State == domain.ObservationConflicted {
		return true
	}
	return left.Known() && right.Known() && !equal(left.Value, right.Value)
}

func restNodeFactsByNumericID(ctx context.Context, entries []restEntry, byID map[string][]int) (map[string]domain.Observation[string], bool) {
	facts := make(map[string]domain.Observation[string], len(byID))
	for numericID, indices := range byID {
		if ctx.Err() != nil {
			return nil, false
		}
		fact, complete := restNodeIDForEntries(ctx, entries, indices)
		if !complete {
			return nil, false
		}
		facts[numericID] = fact
	}
	return facts, ctx.Err() == nil
}

func restNodeIDForEntries(ctx context.Context, entries []restEntry,
	indices []int) (domain.Observation[string], bool) {
	fact := domain.UnknownObservation[string]()
	for _, index := range indices {
		if ctx.Err() != nil {
			return fact, false
		}
		if index < 0 || index >= len(entries) {
			continue
		}
		entry := entries[index]
		if entry.identityConflict {
			fact = domain.ConflictedObservation[string]()
			continue
		}
		if entry.validNodeID {
			fact = mergeConflictSummary(fact, domain.KnownObservation(entry.nodeID), func(left, right string) bool { return left == right })
		}
	}
	return fact, ctx.Err() == nil
}

func graphNodeIDForEntries(ctx context.Context, entries []graphEntry,
	indices []int) (domain.Observation[string], bool) {
	fact := domain.UnknownObservation[string]()
	for _, index := range indices {
		if ctx.Err() != nil {
			return fact, false
		}
		if index < 0 || index >= len(entries) {
			continue
		}
		entry := entries[index]
		if entry.identityConflict {
			fact = domain.ConflictedObservation[string]()
			continue
		}
		if entry.nodeValid {
			fact = mergeConflictSummary(fact, domain.KnownObservation(entry.nodeID), func(left, right string) bool { return left == right })
		}
	}
	return fact, ctx.Err() == nil
}

func markCrossSourceGroupConflict(ctx context.Context, result *Result, restEntries []restEntry, restIndices []int,
	graphEntries []graphEntry, graphIndices []int, groups map[string]*graphThreadGroup,
	identityConflict, relationshipConflict, observationConflict bool) bool {
	newIdentity, newRelationship, newObservation := identityConflict, relationshipConflict, observationConflict
	for _, index := range restIndices {
		if ctx.Err() != nil {
			return false
		}
		if index < 0 || index >= len(restEntries) {
			continue
		}
		entry := &restEntries[index]
		if identityConflict {
			if entry.identityCollisionCounted {
				newIdentity = false
			}
			entry.identityBad, entry.identityConflict, entry.identityCollisionCounted = true, true, true
		}
		if relationshipConflict {
			if entry.relationshipCounted {
				newRelationship = false
			}
			entry.relationshipConflict, entry.relationshipCounted = true, true
		}
		if observationConflict {
			if entry.observationCounted {
				newObservation = false
			}
			entry.observationConflict, entry.authorChronologyConflict, entry.observationCounted = true, true, true
		}
	}
	for _, index := range graphIndices {
		if ctx.Err() != nil {
			return false
		}
		if index < 0 || index >= len(graphEntries) {
			continue
		}
		entry := &graphEntries[index]
		if identityConflict {
			if entry.identityCollisionCounted {
				newIdentity = false
			}
			entry.identityBad, entry.identityConflict, entry.identityCollisionCounted = true, true, true
		}
		if relationshipConflict {
			if entry.relationshipCounted {
				newRelationship = false
			}
			entry.relationshipConflict, entry.relationshipCounted = true, true
		}
		if observationConflict {
			if entry.observationCounted {
				newObservation = false
			}
			entry.observationConflict, entry.authorChronologyConflict, entry.observationCounted = true, true, true
		}
		if group := groups[entry.threadID]; group != nil {
			group.identityConflict = group.identityConflict || identityConflict
			group.relationshipConflict = group.relationshipConflict || relationshipConflict
			group.observationConflict = group.observationConflict || observationConflict
		}
	}
	if identityConflict && newIdentity {
		result.Counts.IdentityConflicts = saturatingAdd(result.Counts.IdentityConflicts, 1)
		result.addIssue(IssueIdentityConflict, 1)
	}
	if relationshipConflict && newRelationship {
		result.addIssue(IssueParentConflict, 1)
	}
	if observationConflict && newObservation {
		result.addIssue(IssueObservationConflict, 1)
	}
	return ctx.Err() == nil
}
