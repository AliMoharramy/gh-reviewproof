package app

import (
	"context"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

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
	byID := make(map[string][]int)
	for index, entry := range entries {
		if ctx.Err() != nil {
			return false, proofs
		}
		if entry.validRESTID && !entry.duplicate {
			byID[entry.restID] = append(byID[entry.restID], index)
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
			if entry.identityBad || !entry.validRESTID && !entry.validNodeID || entry.relationshipConflict {
				unambiguous = false
				result.addIssue(IssueParentConflict, 1)
				result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, 1)
				proofs[index] = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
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
			if currentEntry.identityBad || currentEntry.relationshipConflict ||
				!currentEntry.validRESTID && !currentEntry.validNodeID {
				outcome = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
				break
			}
			if currentEntry.relation != ports.ReviewCommentRelationReply || !currentEntry.validParentID {
				outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
				break
			}
			parentIndex, parentCount := uniqueActiveRESTEntry(entries, byID[currentEntry.parentID])
			if parentCount == 0 {
				outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
				break
			}
			if parentCount != 1 {
				outcome = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
				break
			}
			parent := entries[parentIndex]
			if parent.identityBad || parent.relationshipConflict || !parent.validRESTID && !parent.validNodeID {
				outcome = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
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
	for _, group := range groups {
		if ctx.Err() != nil {
			return proofs
		}
		local := make(map[string][]int)
		for _, index := range group.commentIndexes {
			if ctx.Err() != nil {
				return proofs
			}
			if index >= 0 && index < len(entries) && entries[index].nodeValid && !entries[index].duplicate {
				local[entries[index].nodeID] = append(local[entries[index].nodeID], index)
			}
		}
		for _, index := range group.commentIndexes {
			if ctx.Err() != nil {
				return proofs
			}
			if index < 0 || index >= len(entries) || entries[index].duplicate {
				continue
			}
			comment, ok := view.CommentAt(entries[index].index)
			if !ok {
				proofs[index] = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
				result.addIssue(IssueParentUnknown, 1)
				result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, 1)
				continue
			}
			if comment.ReplyToNodeID.State == domain.ObservationNull {
				if group.rootKnown && index == group.rootIndex && !entries[index].identityBad && group.provenanceTrusted {
					proofs[index] = relationshipProof{known: true, linked: true, rootIndex: index}
				} else {
					proofs[index] = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
				}
				continue
			}
			proofs[index] = resolveGraphRelationship(ctx, index, group, entries, view,
				local, globalNodeIndex, state, positions, path, proofs)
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
	entries []graphEntry, view ports.ReviewThreadsView, local, global map[string][]int,
	state []uint8, positions []int, path []int, proofs []relationshipProof) relationshipProof {
	if start < 0 || start >= len(entries) || group == nil || group.identityConflict || group.rootConflict {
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
		if entry.identityBad || !entry.nodeValid {
			outcome = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
			break
		}
		comment, ok := view.CommentAt(entry.index)
		if !ok {
			outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
			break
		}
		if !entry.parentValid || comment.ReplyToNodeID.State != domain.ObservationValid {
			outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
			break
		}
		parentIndex, parentCount := uniqueActiveGraphEntry(entries, local[entry.parentNodeID])
		if entry.parentNodeID == group.rootNodeID {
			if parentCount == 1 && parentIndex == group.rootIndex && !entries[group.rootIndex].identityBad {
				outcome = relationshipProof{known: true, linked: true, rootIndex: group.rootIndex}
			} else {
				outcome = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
			}
			break
		}
		if parentCount == 0 {
			if hasOtherThreadNode(group, entries, global[entry.parentNodeID]) {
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
		if parentEntry.identityBad || !parentEntry.nodeValid {
			outcome = relationshipProof{issue: IssueParentConflict, rootIndex: -1}
			break
		}
		parent, found := view.CommentAt(parentEntry.index)
		if !found {
			outcome = relationshipProof{issue: IssueParentUnknown, rootIndex: -1}
			break
		}
		if parent.ReplyToNodeID.State == domain.ObservationNull {
			if parentIndex == group.rootIndex && parentEntry.nodeID == group.rootNodeID {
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

func detectCrossSourceIdentityConflicts(ctx context.Context, result *Result, restView ports.ReviewCommentsView, restEntries []restEntry,
	restByID map[string][]int, graphView ports.ReviewThreadsView, graphEntries []graphEntry,
	graphByNode, graphByDatabase map[string][]int, groups map[string]*graphThreadGroup) bool {
	if result == nil || restView == nil || graphView == nil {
		return true
	}
	// Pick one already-validated representative per exact provider identity.
	// markIdentityCollisions has summarized every version in these groups, so
	// cross-source validation never expands duplicate-heavy keys into a Cartesian
	// product.
	graphNodeRepresentative := make(map[string]int, len(graphByNode))
	for nodeID, indices := range graphByNode {
		if ctx.Err() != nil {
			return false
		}
		for _, index := range indices {
			if index >= 0 && index < len(graphEntries) && !graphEntries[index].duplicate &&
				!graphEntries[index].identityBad {
				graphNodeRepresentative[nodeID] = index
				break
			}
		}
	}
	graphDatabaseRepresentative := make(map[string]int, len(graphByDatabase))
	for databaseID, indices := range graphByDatabase {
		if ctx.Err() != nil {
			return false
		}
		for _, index := range indices {
			if index >= 0 && index < len(graphEntries) && !graphEntries[index].duplicate &&
				!graphEntries[index].identityBad && graphEntries[index].databaseValid {
				graphDatabaseRepresentative[databaseID] = index
				break
			}
		}
	}
	restParentNodeRepresentative := make(map[string]string, len(restByID))
	for restID, indices := range restByID {
		if ctx.Err() != nil {
			return false
		}
		for _, index := range indices {
			if index >= 0 && index < len(restEntries) && !restEntries[index].duplicate &&
				!restEntries[index].identityBad && !restEntries[index].relationshipConflict && restEntries[index].validNodeID {
				restParentNodeRepresentative[restID] = restEntries[index].nodeID
				break
			}
		}
	}
	for restIndex := range restEntries {
		if ctx.Err() != nil {
			return false
		}
		restEntry := restEntries[restIndex]
		if restEntry.duplicate || restEntry.identityBad || restEntry.relationshipConflict {
			continue
		}
		var restComment ports.ReviewCommentObservation
		var restOK bool
		if restEntry.validNodeID || restEntry.validRESTID {
			restComment, restOK = restView.ObservationAt(restEntry.index)
		}
		if !restOK {
			continue
		}
		if restEntry.validRESTID {
			if graphIndex, ok := graphDatabaseRepresentative[restEntry.restID]; ok && restEntry.validNodeID &&
				graphEntries[graphIndex].nodeValid && restEntry.nodeID != graphEntries[graphIndex].nodeID {
				markCrossSourceConflict(result, restEntries, restIndex, graphEntries, graphIndex, groups, false)
			}
		}
		if !restEntry.validNodeID {
			continue
		}
		graphIndex, matched := graphNodeRepresentative[restEntry.nodeID]
		if !matched {
			continue
		}
		graphEntry := graphEntries[graphIndex]
		graphComment, ok := graphView.CommentAt(graphEntry.index)
		if !ok {
			continue
		}
		if restEntry.validRESTID && graphEntry.databaseValid && restEntry.restID != graphEntry.databaseID {
			markCrossSourceConflict(result, restEntries, restIndex, graphEntries, graphIndex, groups, false)
		}
		authorConflict := restComment.Author.Known() && graphComment.Author.Known() &&
			!sameAuthorLogin(restComment.Author.Value, graphComment.Author.Value)
		timeConflict := restComment.CreatedAt.Known() && graphComment.CreatedAt.Known() &&
			!restComment.CreatedAt.Value.Equal(graphComment.CreatedAt.Value)
		if authorConflict || timeConflict {
			newObservation := !restEntries[restIndex].observationCounted && !graphEntries[graphIndex].observationCounted
			restEntries[restIndex].observationConflict = true
			restEntries[restIndex].authorChronologyConflict = true
			restEntries[restIndex].observationCounted = true
			graphEntries[graphIndex].observationConflict = true
			graphEntries[graphIndex].authorChronologyConflict = true
			graphEntries[graphIndex].observationCounted = true
			if group := groups[graphEntry.threadID]; group != nil {
				group.observationConflict = true
			}
			if newObservation {
				result.addIssue(IssueObservationConflict, 1)
			}
		}
		rootReplyContradiction := restEntry.relation == ports.ReviewCommentRelationRoot && graphEntry.parentValid ||
			restEntry.relation == ports.ReviewCommentRelationReply && restEntry.validParentID && graphComment.ReplyToNodeID.State == domain.ObservationNull
		if rootReplyContradiction {
			markCrossSourceConflict(result, restEntries, restIndex, graphEntries, graphIndex, groups, true)
			continue
		}
		if restEntry.relation != ports.ReviewCommentRelationReply || !restEntry.validParentID || !graphComment.ReplyToNodeID.Known() {
			continue
		}
		if parentNodeID, found := restParentNodeRepresentative[restEntry.parentID]; found &&
			validOpaqueIdentity(parentNodeID) && validOpaqueIdentity(graphComment.ReplyToNodeID.Value) &&
			parentNodeID != graphComment.ReplyToNodeID.Value {
			markCrossSourceConflict(result, restEntries, restIndex, graphEntries, graphIndex, groups, false)
			result.addIssue(IssueParentConflict, 1)
		}
	}
	return ctx.Err() == nil
}

func markCrossSourceConflict(result *Result, restEntries []restEntry, restIndex int,
	graphEntries []graphEntry, graphIndex int, groups map[string]*graphThreadGroup, rootReplyConflict bool) {
	if restIndex < 0 || restIndex >= len(restEntries) || graphIndex < 0 || graphIndex >= len(graphEntries) {
		return
	}
	newConflict := !restEntries[restIndex].identityCollisionCounted && !graphEntries[graphIndex].identityCollisionCounted
	restEntries[restIndex].identityBad = true
	restEntries[restIndex].identityCollisionCounted = true
	graphEntries[graphIndex].identityBad = true
	graphEntries[graphIndex].identityCollisionCounted = true
	group := groups[graphEntries[graphIndex].threadID]
	if group != nil {
		group.relationshipConflict = true
		if rootReplyConflict {
			group.rootConflict = true
		}
	}
	if newConflict {
		result.Counts.IdentityConflicts = saturatingAdd(result.Counts.IdentityConflicts, 1)
		result.addIssue(IssueIdentityConflict, 1)
		if rootReplyConflict {
			result.addIssue(IssueParentConflict, 1)
		}
	}
}

func hasOtherThreadNode(group *graphThreadGroup, entries []graphEntry, indices []int) bool {
	for _, index := range indices {
		if index >= 0 && index < len(entries) && entries[index].threadID != group.id {
			return true
		}
	}
	return false
}
