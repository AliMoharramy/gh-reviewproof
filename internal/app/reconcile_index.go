package app

import (
	"context"
	"sort"
	"strings"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func indexREST(ctx context.Context, result *Result, view ports.ReviewCommentsView, usable bool) ([]restEntry, map[string][]int, map[string][]int) {
	byID, byNode := make(map[string][]int), make(map[string][]int)
	if !usable {
		return nil, byID, byNode
	}
	entries := make([]restEntry, 0, view.ObservationCount())
	identities := make(map[string]struct{})
	for index := 0; index < view.ObservationCount(); index++ {
		if ctx.Err() != nil {
			break
		}
		comment, ok := view.ObservationAt(index)
		if !ok {
			result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, 1)
			result.addIssue(IssueUnidentifiedObservation, 1)
			continue
		}
		entry := restEntry{index: index, relation: comment.Relation}
		if comment.RESTID.Known() {
			if domain.ValidDecimalIdentity(comment.RESTID.Value) {
				entry.restID, entry.validRESTID = domain.CanonicalDecimalIdentity(comment.RESTID.Value), true
				byID[entry.restID] = append(byID[entry.restID], len(entries))
				identities["rest:"+entry.restID] = struct{}{}
			} else {
				entry.identityBad = true
			}
		}
		if comment.NodeID.Known() {
			if validOpaqueIdentity(comment.NodeID.Value) {
				entry.nodeID, entry.validNodeID = comment.NodeID.Value, true
				byNode[entry.nodeID] = append(byNode[entry.nodeID], len(entries))
				identities["rest-node:"+entry.nodeID] = struct{}{}
			} else {
				entry.identityBad = true
			}
		}
		if comment.ParentRESTID.Known() {
			if domain.ValidDecimalIdentity(comment.ParentRESTID.Value) {
				entry.parentID, entry.validParentID = domain.CanonicalDecimalIdentity(comment.ParentRESTID.Value), true
				identities["rest-parent:"+entry.parentID] = struct{}{}
			} else {
				entry.identityBad = true
			}
		}
		if comment.IdentityConflicted || comment.RESTID.State == domain.ObservationConflicted || comment.NodeID.State == domain.ObservationConflicted {
			entry.identityBad = true
		}
		if entry.identityBad {
			result.Counts.IdentityConflicts = saturatingAdd(result.Counts.IdentityConflicts, 1)
			result.addIssue(IssueIdentityConflict, 1)
		}
		if entry.relation == ports.ReviewCommentRelationUnknown {
			result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, 1)
			result.addIssue(IssueParentUnknown, 1)
		}
		if entry.relation == ports.ReviewCommentRelationRoot && !entry.validRESTID && !entry.validNodeID {
			result.Counts.UnidentifiedObservations = saturatingAdd(result.Counts.UnidentifiedObservations, 1)
			result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, 1)
		}
		entries = append(entries, entry)
	}
	result.Counts.DistinctValidatedIdentities = saturatingAdd(result.Counts.DistinctValidatedIdentities, int64(len(identities)))
	return entries, byID, byNode
}

func indexGraphQL(ctx context.Context, result *Result, view ports.ReviewThreadsView, usable bool) ([]graphEntry, map[string][]int, map[string][]int, map[string]*graphThreadGroup) {
	byNode, byDatabase := make(map[string][]int), make(map[string][]int)
	groups := make(map[string]*graphThreadGroup)
	if !usable {
		return nil, byNode, byDatabase, groups
	}
	threadIdentities := make(map[string][]int)
	distinctThreadIDs := make(map[string]struct{})
	for index := 0; index < view.ThreadCount(); index++ {
		if ctx.Err() != nil {
			break
		}
		thread, ok := view.ThreadAt(index)
		if !ok {
			result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, 1)
			result.addIssue(IssueUnidentifiedObservation, 1)
			continue
		}
		key := ""
		valid := thread.NodeID.Known() && validOpaqueIdentity(thread.NodeID.Value)
		if valid {
			key = thread.NodeID.Value
			threadIdentities["thread:"+key] = append(threadIdentities["thread:"+key], index)
			distinctThreadIDs["thread:"+key] = struct{}{}
		} else {
			result.Counts.UnidentifiedObservations = saturatingAdd(result.Counts.UnidentifiedObservations, 1)
			result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, 1)
			result.addIssue(IssueUnidentifiedObservation, 1)
			continue
		}
		group := groups[key]
		if group == nil {
			group = &graphThreadGroup{id: key, rootIndex: -1}
			if valid {
				group.id = key
			}
			groups[key] = group
		}
		group.threadIndexes = append(group.threadIndexes, index)
		if thread.IdentityConflicted {
			group.identityConflict = true
			result.Counts.IdentityConflicts = saturatingAdd(result.Counts.IdentityConflicts, 1)
			result.addIssue(IssueIdentityConflict, 1)
		}
		if thread.ObservationConflicted {
			group.observationConflict = true
			result.addIssue(IssueObservationConflict, 1)
		}
	}
	commentIdentities := make(map[string]struct{})
	entries := make([]graphEntry, 0, view.CommentCount())
	for index := 0; index < view.CommentCount(); index++ {
		if ctx.Err() != nil {
			break
		}
		comment, ok := view.CommentAt(index)
		if !ok {
			result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, 1)
			result.addIssue(IssueUnidentifiedObservation, 1)
			continue
		}
		entry := graphEntry{index: index, threadIndex: -1}
		if comment.ThreadID.Known() && validOpaqueIdentity(comment.ThreadID.Value) {
			entry.threadID, entry.threadValid = comment.ThreadID.Value, true
			distinctThreadIDs["thread:"+entry.threadID] = struct{}{}
			group := groups[entry.threadID]
			if group == nil {
				group = &graphThreadGroup{id: entry.threadID, rootIndex: -1}
				groups[entry.threadID] = group
			}
			group.commentIndexes = append(group.commentIndexes, len(entries))
		} else {
			entry.identityBad = true
			result.Counts.UnidentifiedObservations = saturatingAdd(result.Counts.UnidentifiedObservations, 1)
			result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, 1)
			result.addIssue(IssueUnidentifiedObservation, 1)
		}
		if comment.NodeID.Known() {
			if validOpaqueIdentity(comment.NodeID.Value) {
				entry.nodeID, entry.nodeValid = comment.NodeID.Value, true
				byNode[entry.nodeID] = append(byNode[entry.nodeID], len(entries))
				commentIdentities["comment:"+entry.nodeID] = struct{}{}
			} else {
				entry.identityBad = true
			}
		}
		if comment.DatabaseID.Known() {
			if domain.ValidDecimalIdentity(comment.DatabaseID.Value) {
				entry.databaseID, entry.databaseValid = domain.CanonicalDecimalIdentity(comment.DatabaseID.Value), true
				byDatabase[entry.databaseID] = append(byDatabase[entry.databaseID], len(entries))
				commentIdentities["database:"+entry.databaseID] = struct{}{}
			} else {
				entry.identityBad = true
			}
		}
		if comment.ReplyToNodeID.Known() {
			if validOpaqueIdentity(comment.ReplyToNodeID.Value) {
				entry.parentNodeID, entry.parentValid = comment.ReplyToNodeID.Value, true
				commentIdentities["parent:"+entry.parentNodeID] = struct{}{}
			} else {
				entry.identityBad = true
			}
		}
		if comment.IdentityConflicted || comment.ThreadID.State == domain.ObservationConflicted ||
			comment.NodeID.State == domain.ObservationConflicted || comment.ReplyToNodeID.State == domain.ObservationConflicted {
			entry.identityBad = true
		}
		if entry.identityBad {
			result.Counts.IdentityConflicts = saturatingAdd(result.Counts.IdentityConflicts, 1)
			result.addIssue(IssueIdentityConflict, 1)
		}
		entries = append(entries, entry)
	}
	for _, indices := range threadIdentities {
		if len(indices) > 1 {
			first, ok := view.ThreadAt(indices[0])
			if !ok {
				continue
			}
			for _, index := range indices[1:] {
				other, found := view.ThreadAt(index)
				if found && equalThreadObservation(first, other) {
					result.Counts.ExactDuplicates = saturatingAdd(result.Counts.ExactDuplicates, 1)
				} else {
					group := groups[first.NodeID.Value]
					if group != nil {
						group.observationConflict = true
					}
					result.addIssue(IssueObservationConflict, 1)
				}
			}
		}
	}
	result.Counts.DistinctValidatedIdentities = saturatingAdd(result.Counts.DistinctValidatedIdentities, int64(len(distinctThreadIDs)+len(commentIdentities)))
	return entries, byNode, byDatabase, groups
}

func markIdentityCollisions(result *Result, restView ports.ReviewCommentsView, rest []restEntry, restByID, restByNode map[string][]int,
	graphView ports.ReviewThreadsView, graph []graphEntry, graphByNode, graphByDatabase map[string][]int,
	graphThreads map[string]*graphThreadGroup) {
	for _, indices := range restByID {
		if len(indices) < 2 {
			continue
		}
		first, ok := restObservationAtIndex(restView, indices[0], rest)
		if !ok {
			continue
		}
		for _, index := range indices[1:] {
			other, found := restObservationAtIndex(restView, index, rest)
			if found && first == other {
				rest[index].duplicate = true
				result.Counts.ExactDuplicates = saturatingAdd(result.Counts.ExactDuplicates, 1)
			} else {
				if found {
					identityConflict, relationshipConflict, authorChronologyConflict, observationConflict := compareRESTObservations(first, other)
					for _, overlapping := range indices {
						rest[overlapping].identityBad = rest[overlapping].identityBad || identityConflict
						rest[overlapping].relationshipConflict = rest[overlapping].relationshipConflict || relationshipConflict
						rest[overlapping].observationConflict = rest[overlapping].observationConflict || observationConflict
						rest[overlapping].authorChronologyConflict = rest[overlapping].authorChronologyConflict || authorChronologyConflict
					}
					if identityConflict {
						result.Counts.IdentityConflicts = saturatingAdd(result.Counts.IdentityConflicts, 1)
						result.addIssue(IssueIdentityConflict, 1)
					}
					if relationshipConflict {
						result.addIssue(IssueParentConflict, 1)
					}
					if observationConflict {
						result.addIssue(IssueObservationConflict, 1)
					}
				}
			}
		}
	}
	for _, indices := range restByNode {
		active := activeRESTEntries(rest, indices)
		if len(active) > 1 && !sameRESTLogicalIdentity(rest, active) {
			for _, index := range active {
				rest[index].identityBad = true
			}
			result.Counts.IdentityConflicts = saturatingAdd(result.Counts.IdentityConflicts, 1)
			result.addIssue(IssueIdentityConflict, 1)
		}
	}
	for _, indices := range graphByNode {
		if len(indices) < 2 {
			continue
		}
		first, ok := graphObservationAtIndex(graphView, indices[0], graph)
		if !ok {
			continue
		}
		for _, index := range indices[1:] {
			other, found := graphObservationAtIndex(graphView, index, graph)
			if found && first == other {
				graph[index].duplicate = true
				result.Counts.ExactDuplicates = saturatingAdd(result.Counts.ExactDuplicates, 1)
			} else {
				if found {
					identityConflict, relationshipConflict, authorChronologyConflict, observationConflict := compareGraphComments(first, other)
					for _, overlapping := range indices {
						graph[overlapping].identityBad = graph[overlapping].identityBad || identityConflict || relationshipConflict
						graph[overlapping].observationConflict = graph[overlapping].observationConflict || observationConflict
						graph[overlapping].authorChronologyConflict = graph[overlapping].authorChronologyConflict || authorChronologyConflict
						if group := graphThreads[graph[overlapping].threadID]; group != nil {
							group.identityConflict = group.identityConflict || identityConflict
							group.relationshipConflict = group.relationshipConflict || relationshipConflict
							group.observationConflict = group.observationConflict || observationConflict
						}
					}
					if identityConflict {
						result.Counts.IdentityConflicts = saturatingAdd(result.Counts.IdentityConflicts, 1)
						result.addIssue(IssueIdentityConflict, 1)
					}
					if relationshipConflict {
						result.addIssue(IssueParentConflict, 1)
					}
					if observationConflict {
						result.addIssue(IssueObservationConflict, 1)
					}
				}
			}
		}
	}
	for _, indices := range graphByDatabase {
		active := activeGraphEntries(graph, indices)
		if len(active) > 1 && !sameGraphLogicalIdentity(graph, active) {
			for _, index := range active {
				graph[index].identityBad = true
				if group := graphThreads[graph[index].threadID]; group != nil {
					group.identityConflict = true
				}
			}
			result.Counts.IdentityConflicts = saturatingAdd(result.Counts.IdentityConflicts, 1)
			result.addIssue(IssueIdentityConflict, 1)
		}
	}
}

func sameGraphLogicalIdentity(entries []graphEntry, indices []int) bool {
	if len(indices) == 0 {
		return false
	}
	first := indices[0]
	if first < 0 || first >= len(entries) || !entries[first].nodeValid || entries[first].identityBad {
		return false
	}
	for _, index := range indices[1:] {
		if index < 0 || index >= len(entries) || !entries[index].nodeValid || entries[index].identityBad ||
			entries[index].nodeID != entries[first].nodeID || entries[index].threadID != entries[first].threadID {
			return false
		}
	}
	return true
}

func selectGraphRoots(result *Result, view ports.ReviewThreadsView, entries []graphEntry, groups map[string]*graphThreadGroup) {
	for _, group := range groups {
		rootNodes := make(map[string]int)
		rootUnknown := false
		for _, entryIndex := range group.commentIndexes {
			if entryIndex < 0 || entryIndex >= len(entries) || entries[entryIndex].duplicate {
				continue
			}
			comment, ok := view.CommentAt(entries[entryIndex].index)
			if !ok {
				rootUnknown = true
				continue
			}
			if comment.ReplyToNodeID.State != domain.ObservationNull {
				continue
			}
			if !entries[entryIndex].nodeValid || entries[entryIndex].identityBad {
				rootUnknown = true
				continue
			}
			rootNodes[entries[entryIndex].nodeID] = entryIndex
		}
		if len(rootNodes) == 1 && !rootUnknown {
			for nodeID, index := range rootNodes {
				group.rootNodeID, group.rootIndex, group.rootKnown = nodeID, index, true
			}
		}
		if len(rootNodes) > 1 || rootUnknown && len(rootNodes) > 0 {
			group.rootConflict = true
			result.Counts.IdentityConflicts = saturatingAdd(result.Counts.IdentityConflicts, 1)
			result.addIssue(IssueIdentityConflict, 1)
		}
		if len(rootNodes) == 0 && len(group.commentIndexes) > 0 {
			group.rootConflict = group.rootConflict || rootUnknown
		}
	}
}

func buildRESTRootGroups(result *Result, view ports.ReviewCommentsView, entries []restEntry, restByID, restByNode map[string][]int) []*restRootGroup {
	byKey := make(map[string]*restRootGroup)
	for index := range entries {
		entry := entries[index]
		if entry.duplicate || entry.relation != ports.ReviewCommentRelationRoot {
			continue
		}
		key := ""
		if entry.validRESTID {
			key = "rest:" + entry.restID
		} else if entry.validNodeID {
			key = "rest-node:" + entry.nodeID
		} else {
			continue
		}
		group := byKey[key]
		if group == nil {
			group = &restRootGroup{key: key, indices: make([]int, 0, 1)}
			byKey[key] = group
		}
		group.indices = append(group.indices, index)
		if entry.identityBad {
			group.conflict = true
		}
		if entry.relationshipConflict {
			group.conflict = true
		}
		group.observationConflict = group.observationConflict || entry.observationConflict
		if entry.validRESTID {
			if group.id == "" {
				group.id = strings.Clone(entry.restID)
			}
		}
		if entry.validNodeID && group.nodeID == "" && !group.nodeConflict {
			group.nodeID = strings.Clone(entry.nodeID)
		} else if entry.validNodeID && group.nodeID != entry.nodeID {
			group.conflict, group.nodeConflict, group.nodeID = true, true, ""
		}
	}
	// Merge a node-only root version into the sole root with the same exact
	// node ID. Multiple numeric roots with the same node remain separate and
	// conflicted; a missing numeric observation never becomes a join key.
	groupsByNode := make(map[string][]*restRootGroup)
	for _, group := range byKey {
		groupNodeIdentity := restNodeIdentityForGroup(view, entries, group)
		if groupNodeIdentity.Known() {
			group.nodeID = strings.Clone(groupNodeIdentity.Value)
		} else if groupNodeIdentity.State == domain.ObservationConflicted {
			group.conflict, group.nodeConflict, group.nodeID = true, true, ""
		}
		if group.id != "" && group.nodeID != "" {
			groupsByNode[group.nodeID] = append(groupsByNode[group.nodeID], group)
		}
	}
	absorbed := make(map[string]bool)
	for _, group := range byKey {
		if group.id != "" || group.nodeID == "" {
			continue
		}
		candidates := groupsByNode[group.nodeID]
		if len(candidates) == 1 {
			target := candidates[0]
			target.indices = append(target.indices, group.indices...)
			target.conflict = target.conflict || group.conflict
			target.nodeConflict = target.nodeConflict || group.nodeConflict
			target.observationConflict = target.observationConflict || group.observationConflict
			absorbed[group.key] = true
		} else if len(candidates) > 1 {
			group.conflict = true
		}
	}
	groups := make([]*restRootGroup, 0, len(byKey))
	for _, group := range byKey {
		if absorbed[group.key] {
			continue
		}
		if len(group.indices) > 1 {
			for _, entryIndex := range group.indices {
				if entries[entryIndex].identityBad {
					group.conflict = true
				}
			}
		}
		if group.nodeID != "" {
			if indices := activeRESTEntries(entries, restByNode[group.nodeID]); len(indices) > 1 && !sameRESTLogicalIdentity(entries, indices) {
				group.conflict = true
			}
		}
		groups = append(groups, group)
	}
	result.Counts.ObservedRESTRoots = int64(len(groups))
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].key < groups[j].key })
	_ = restByID
	return groups
}

func joinRoots(result *Result, restView ports.ReviewCommentsView, restEntries []restEntry, graphView ports.ReviewThreadsView, restRoots []*restRootGroup,
	graph []graphEntry, graphByNode, graphByDatabase map[string][]int, graphThreads map[string]*graphThreadGroup,
	allowJoin bool) (map[string]*graphThreadGroup, map[string]*restRootGroup) {
	matchedREST := make(map[string]*graphThreadGroup)
	matchedThreads := make(map[string]*restRootGroup)
	if !allowJoin {
		return matchedREST, matchedThreads
	}
	for _, root := range restRoots {
		if root == nil || root.conflict || root.nodeID == "" {
			continue
		}
		graphIndexes := activeGraphEntries(graph, graphByNode[root.nodeID])
		var group *graphThreadGroup
		for _, index := range graphIndexes {
			candidate := graphThreads[graph[index].threadID]
			if candidate == nil {
				continue
			}
			if group != nil && group != candidate {
				group = nil
				break
			}
			group = candidate
		}
		if group == nil || !group.rootKnown || group.rootConflict || group.identityConflict || group.rootNodeID != root.nodeID {
			continue
		}
		rootIndex := group.rootIndex
		if rootIndex < 0 || rootIndex >= len(graph) || graph[rootIndex].identityBad {
			continue
		}
		_, ok := graphObservationAtIndex(graphView, rootIndex, graph)
		if !ok {
			continue
		}
		restID := restIdentityForGroup(restView, restEntries, root)
		graphID := graphRootDatabaseIdentity(graphView, graph, group)
		if restID.State == domain.ObservationConflicted || graphID.State == domain.ObservationConflicted ||
			restID.Known() && graphID.Known() && domain.CanonicalDecimalIdentity(restID.Value) != domain.CanonicalDecimalIdentity(graphID.Value) {
			root.conflict, group.identityConflict = true, true
			result.Counts.IdentityConflicts = saturatingAdd(result.Counts.IdentityConflicts, 1)
			result.addIssue(IssueIdentityConflict, 1)
			continue
		}
		matchedREST[root.key] = group
		matchedThreads[group.id] = root
		root.matched, group.matched = true, true
	}
	_ = graphByDatabase // Numeric IDs corroborate a node-ID join only.
	return matchedREST, matchedThreads
}

func restNodeIdentityForGroup(view ports.ReviewCommentsView, entries []restEntry, group *restRootGroup) domain.Observation[string] {
	result := domain.UnknownObservation[string]()
	if view == nil || group == nil {
		return result
	}
	for _, index := range group.indices {
		if index < 0 || index >= len(entries) {
			continue
		}
		comment, ok := view.ObservationAt(entries[index].index)
		if !ok {
			continue
		}
		result = mergeIdentityObservation(result, comment.NodeID, func(a, b string) bool { return a == b })
	}
	return result
}

func graphRootDatabaseIdentity(view ports.ReviewThreadsView, entries []graphEntry, group *graphThreadGroup) domain.Observation[string] {
	result := domain.UnknownObservation[string]()
	if view == nil || group == nil || !group.rootKnown {
		return result
	}
	for _, index := range group.commentIndexes {
		if index < 0 || index >= len(entries) || entries[index].duplicate || entries[index].nodeID != group.rootNodeID {
			continue
		}
		comment, ok := view.CommentAt(entries[index].index)
		if !ok || !compatibleGraphRootRelation(comment.ReplyToNodeID.State) {
			continue
		}
		result = mergeIdentityObservation(result, comment.DatabaseID, func(a, b string) bool {
			return domain.CanonicalDecimalIdentity(a) == domain.CanonicalDecimalIdentity(b)
		})
	}
	return result
}

func compatibleGraphRootRelation(state domain.ObservationState) bool {
	return state == domain.ObservationNull || state == domain.ObservationMissing || state == domain.ObservationUnknown
}

func mergeIdentityObservation(left, right domain.Observation[string], equal func(string, string) bool) domain.Observation[string] {
	if conflictingObservation(left, right, equal) {
		return domain.ConflictedObservation[string]()
	}
	if left.Known() && right.Known() {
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

func sortedThreadGroups(groups map[string]*graphThreadGroup) []*graphThreadGroup {
	result := make([]*graphThreadGroup, 0, len(groups))
	for _, group := range groups {
		if group != nil {
			result = append(result, group)
		}
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].id < result[j].id })
	return result
}

func activeRESTEntries(entries []restEntry, indices []int) []int {
	active := make([]int, 0, len(indices))
	for _, index := range indices {
		if index >= 0 && index < len(entries) && !entries[index].duplicate {
			active = append(active, index)
		}
	}
	return active
}

func activeGraphEntries(entries []graphEntry, indices []int) []int {
	active := make([]int, 0, len(indices))
	for _, index := range indices {
		if index >= 0 && index < len(entries) && !entries[index].duplicate {
			active = append(active, index)
		}
	}
	return active
}

func restObservationAtIndex(view ports.ReviewCommentsView, entryIndex int, entries []restEntry) (ports.ReviewCommentObservation, bool) {
	if view == nil || entryIndex < 0 || entryIndex >= len(entries) {
		return ports.ReviewCommentObservation{}, false
	}
	return view.ObservationAt(entries[entryIndex].index)
}

func graphObservationAtIndex(view ports.ReviewThreadsView, entryIndex int, entries []graphEntry) (ports.ReviewThreadCommentObservation, bool) {
	if view == nil || entryIndex < 0 || entryIndex >= len(entries) {
		return ports.ReviewThreadCommentObservation{}, false
	}
	return view.CommentAt(entries[entryIndex].index)
}

func equalThreadObservation(left, right ports.ReviewThreadObservation) bool {
	return left == right
}
