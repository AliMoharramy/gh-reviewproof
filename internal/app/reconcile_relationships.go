package app

import (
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

func validateRESTRelationships(result *Result, view ports.ReviewCommentsView, entries []restEntry) bool {
	if result == nil || view == nil {
		return false
	}
	unambiguous := true
	byID := make(map[string][]int)
	for index, entry := range entries {
		if entry.validRESTID && !entry.duplicate {
			byID[entry.restID] = append(byID[entry.restID], index)
		}
	}
	for index, entry := range entries {
		if entry.duplicate || entry.relation == ports.ReviewCommentRelationRoot {
			continue
		}
		if entry.relation != ports.ReviewCommentRelationReply && entry.relation != ports.ReviewCommentRelationUnknown {
			continue
		}
		_, known, issue := restParentChain(index, entries, view, byID, make(map[int]bool), 0)
		if !known {
			unambiguous = false
			if issue == 0 {
				issue = IssueParentUnknown
			}
			result.addIssue(issue, 1)
			result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, 1)
		}
		if entry.relation == ports.ReviewCommentRelationUnknown {
			unambiguous = false
			result.addIssue(IssueParentUnknown, 1)
		}
	}
	return unambiguous
}

func indexRESTReplies(entries []restEntry) map[string][]int {
	byParent := make(map[string][]int)
	for index, entry := range entries {
		if entry.duplicate || !entry.validParentID ||
			(entry.relation != ports.ReviewCommentRelationReply && entry.relation != ports.ReviewCommentRelationUnknown) {
			continue
		}
		byParent[entry.parentID] = append(byParent[entry.parentID], index)
	}
	return byParent
}

func restParentChain(index int, entries []restEntry, view ports.ReviewCommentsView, byID map[string][]int,
	visiting map[int]bool, depth int) (bool, bool, IssueCode) {
	if depth > len(entries) || index < 0 || index >= len(entries) || visiting[index] {
		return false, false, IssueParentCycle
	}
	entry := entries[index]
	if entry.identityBad {
		return false, false, IssueParentConflict
	}
	if !entry.validParentID || entry.parentID == "" {
		return false, false, IssueParentUnknown
	}
	parents := activeRESTEntries(entries, byID[entry.parentID])
	if len(parents) == 0 {
		return false, false, IssueParentUnknown
	}
	if len(parents) > 1 {
		return false, false, IssueParentConflict
	}
	parentIndex := parents[0]
	parent, ok := view.ObservationAt(entries[parentIndex].index)
	if !ok || entries[parentIndex].identityBad {
		return false, false, IssueParentConflict
	}
	if parent.Relation == ports.ReviewCommentRelationRoot {
		return false, true, 0
	}
	visiting[index] = true
	linked, known, issue := restParentChain(parentIndex, entries, view, byID, visiting, depth+1)
	delete(visiting, index)
	return linked, known, issue
}

func validateGraphRelationships(result *Result, view ports.ReviewThreadsView, entries []graphEntry,
	globalNodeIndex map[string][]int, groups map[string]*graphThreadGroup) {
	if result == nil || view == nil {
		return
	}
	for _, group := range groups {
		local := make(map[string][]int)
		for _, index := range group.commentIndexes {
			if index >= 0 && index < len(entries) && entries[index].nodeValid && !entries[index].duplicate {
				local[entries[index].nodeID] = append(local[entries[index].nodeID], index)
			}
		}
		for _, index := range group.commentIndexes {
			if index < 0 || index >= len(entries) || entries[index].duplicate {
				continue
			}
			comment, ok := view.CommentAt(entries[index].index)
			if !ok || comment.ReplyToNodeID.State == domain.ObservationNull {
				continue
			}
			_, known, issue := graphParentChain(index, group, entries, view, local, globalNodeIndex, make(map[int]bool), 0)
			if !known {
				if issue == 0 {
					issue = IssueParentUnknown
				}
				result.addIssue(issue, 1)
				result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, 1)
			}
		}
	}
}

func detectCrossSourceIdentityConflicts(result *Result, restView ports.ReviewCommentsView, restEntries []restEntry,
	restByID map[string][]int, graphView ports.ReviewThreadsView, graphEntries []graphEntry,
	graphByNode, graphByDatabase map[string][]int, groups map[string]*graphThreadGroup) {
	if result == nil || restView == nil || graphView == nil {
		return
	}
	for restIndex := range restEntries {
		restEntry := restEntries[restIndex]
		if restEntry.duplicate {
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
			for _, graphIndex := range activeGraphEntries(graphEntries, graphByDatabase[restEntry.restID]) {
				if !restEntry.validNodeID || !graphEntries[graphIndex].nodeValid || restEntry.nodeID == graphEntries[graphIndex].nodeID {
					continue
				}
				markCrossSourceConflict(result, restEntries, restIndex, graphEntries, graphIndex, groups, false)
			}
		}
		if !restEntry.validNodeID {
			continue
		}
		for _, graphIndex := range activeGraphEntries(graphEntries, graphByNode[restEntry.nodeID]) {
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
				restEntries[restIndex].observationConflict = true
				restEntries[restIndex].authorChronologyConflict = true
				graphEntries[graphIndex].observationConflict = true
				graphEntries[graphIndex].authorChronologyConflict = true
				if group := groups[graphEntry.threadID]; group != nil {
					group.observationConflict = true
				}
				result.addIssue(IssueObservationConflict, 1)
			}
			rootReplyContradiction := restEntry.relation == ports.ReviewCommentRelationRoot && graphEntries[graphIndex].parentValid ||
				restEntry.relation == ports.ReviewCommentRelationReply && restEntry.validParentID && graphComment.ReplyToNodeID.State == domain.ObservationNull
			if rootReplyContradiction {
				markCrossSourceConflict(result, restEntries, restIndex, graphEntries, graphIndex, groups, true)
				continue
			}
			if restEntry.relation != ports.ReviewCommentRelationReply || !restEntry.validParentID || !graphComment.ReplyToNodeID.Known() {
				continue
			}
			parentIndexes := activeRESTEntries(restEntries, restByID[restEntry.parentID])
			if len(parentIndexes) != 1 {
				continue
			}
			parent, exists := restView.ObservationAt(restEntries[parentIndexes[0]].index)
			if exists && parent.NodeID.Known() && domain.ValidDecimalIdentity(restEntry.parentID) &&
				validOpaqueIdentity(parent.NodeID.Value) && validOpaqueIdentity(graphComment.ReplyToNodeID.Value) &&
				parent.NodeID.Value != graphComment.ReplyToNodeID.Value {
				markCrossSourceConflict(result, restEntries, restIndex, graphEntries, graphIndex, groups, false)
				result.addIssue(IssueParentConflict, 1)
			}
		}
	}
}

func markCrossSourceConflict(result *Result, restEntries []restEntry, restIndex int,
	graphEntries []graphEntry, graphIndex int, groups map[string]*graphThreadGroup, rootReplyConflict bool) {
	if restIndex < 0 || restIndex >= len(restEntries) || graphIndex < 0 || graphIndex >= len(graphEntries) {
		return
	}
	newConflict := !restEntries[restIndex].identityBad || !graphEntries[graphIndex].identityBad
	restEntries[restIndex].identityBad = true
	graphEntries[graphIndex].identityBad = true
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

func graphParentChain(index int, group *graphThreadGroup, entries []graphEntry, view ports.ReviewThreadsView,
	local, global map[string][]int, visiting map[int]bool, depth int) (bool, bool, IssueCode) {
	if depth > len(entries) || index < 0 || index >= len(entries) || visiting[index] {
		return false, false, IssueParentCycle
	}
	entry := entries[index]
	if entry.identityBad || !entry.nodeValid {
		return false, false, IssueParentConflict
	}
	comment, ok := view.CommentAt(entry.index)
	if !ok {
		return false, false, IssueParentUnknown
	}
	if !entry.parentValid || comment.ReplyToNodeID.State != domain.ObservationValid {
		return false, false, IssueParentUnknown
	}
	parents := activeGraphEntries(entries, local[entry.parentNodeID])
	if len(parents) == 0 {
		if hasOtherThreadNode(group, entries, activeGraphEntries(entries, global[entry.parentNodeID])) {
			return false, false, IssueCrossThreadParent
		}
		return false, false, IssueParentUnknown
	}
	if len(parents) > 1 {
		return false, false, IssueParentConflict
	}
	parentIndex := parents[0]
	parentEntry := entries[parentIndex]
	if parentEntry.identityBad {
		return false, false, IssueParentConflict
	}
	parent, found := view.CommentAt(parentEntry.index)
	if !found {
		return false, false, IssueParentUnknown
	}
	if parent.ReplyToNodeID.State == domain.ObservationNull {
		if group.rootKnown && parentEntry.nodeID == group.rootNodeID {
			return true, true, 0
		}
		return false, false, IssueParentConflict
	}
	visiting[index] = true
	linked, known, issue := graphParentChain(parentIndex, group, entries, view, local, global, visiting, depth+1)
	delete(visiting, index)
	return linked, known, issue
}

func hasOtherThreadNode(group *graphThreadGroup, entries []graphEntry, indices []int) bool {
	for _, index := range indices {
		if index >= 0 && index < len(entries) && entries[index].threadID != group.id {
			return true
		}
	}
	return false
}
