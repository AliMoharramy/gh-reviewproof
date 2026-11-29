package app

import (
	"context"
	"sort"
	"strings"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func indexREST(ctx context.Context, result *Result, view ports.ReviewCommentsView, usable bool,
	distinctIdentities map[string]struct{}) ([]restEntry, map[string][]int, map[string][]int) {
	byID, byNode := make(map[string][]int), make(map[string][]int)
	if !usable {
		return nil, byID, byNode
	}
	entries := make([]restEntry, 0, view.ObservationCount())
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
			if len(comment.RESTID.Value) <= maximumOpaqueIdentityBytes && domain.ValidDecimalIdentity(comment.RESTID.Value) {
				entry.restID, entry.validRESTID = domain.CanonicalDecimalIdentity(comment.RESTID.Value), true
				byID[entry.restID] = append(byID[entry.restID], len(entries))
				distinctIdentities["numeric:"+entry.restID] = struct{}{}
			} else {
				entry.identityBad = true
			}
		}
		if comment.NodeID.Known() {
			if validOpaqueIdentity(comment.NodeID.Value) {
				entry.nodeID, entry.validNodeID = comment.NodeID.Value, true
				byNode[entry.nodeID] = append(byNode[entry.nodeID], len(entries))
				distinctIdentities["node:"+entry.nodeID] = struct{}{}
			} else {
				entry.identityBad = true
			}
		}
		if comment.ParentRESTID.Known() {
			if len(comment.ParentRESTID.Value) <= maximumOpaqueIdentityBytes && domain.ValidDecimalIdentity(comment.ParentRESTID.Value) {
				entry.parentID, entry.validParentID = domain.CanonicalDecimalIdentity(comment.ParentRESTID.Value), true
				result.Counts.ParentIdentityReferences = saturatingAdd(result.Counts.ParentIdentityReferences, 1)
			} else {
				entry.identityBad = true
			}
		}
		if comment.IdentityConflicted || comment.RESTID.State == domain.ObservationConflicted || comment.NodeID.State == domain.ObservationConflicted {
			entry.identityBad = true
		}
		if identityObservationUntrusted(comment.RESTID.State) || identityObservationUntrusted(comment.NodeID.State) {
			entry.identityBad = true
		}
		if entry.identityBad {
			result.Counts.IdentityConflicts = saturatingAdd(result.Counts.IdentityConflicts, 1)
			result.addIssue(IssueIdentityConflict, 1)
			entry.identityCollisionCounted = true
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
	return entries, byID, byNode
}

func indexGraphQL(ctx context.Context, result *Result, view ports.ReviewThreadsView, usable bool,
	distinctIdentities map[string]struct{}) ([]graphEntry, map[string][]int, map[string][]int, map[string]*graphThreadGroup) {
	byNode, byDatabase := make(map[string][]int), make(map[string][]int)
	groups := make(map[string]*graphThreadGroup)
	if !usable {
		return nil, byNode, byDatabase, groups
	}
	threadIdentities := make(map[string][]int)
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
			distinctIdentities["thread:"+key] = struct{}{}
		} else {
			result.Counts.UnidentifiedObservations = saturatingAdd(result.Counts.UnidentifiedObservations, 1)
			result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, 1)
			result.addIssue(IssueUnidentifiedObservation, 1)
			continue
		}
		group := groups[key]
		if group == nil {
			group = &graphThreadGroup{id: key, rootIndex: -1, provenanceTrusted: true}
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
			distinctIdentities["thread:"+entry.threadID] = struct{}{}
			group := groups[entry.threadID]
			if group == nil {
				group = &graphThreadGroup{id: entry.threadID, rootIndex: -1, provenanceTrusted: true}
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
				distinctIdentities["node:"+entry.nodeID] = struct{}{}
			} else {
				entry.identityBad = true
			}
		}
		if comment.DatabaseID.Known() {
			if len(comment.DatabaseID.Value) <= maximumOpaqueIdentityBytes && domain.ValidDecimalIdentity(comment.DatabaseID.Value) {
				entry.databaseID, entry.databaseValid = domain.CanonicalDecimalIdentity(comment.DatabaseID.Value), true
				byDatabase[entry.databaseID] = append(byDatabase[entry.databaseID], len(entries))
				distinctIdentities["numeric:"+entry.databaseID] = struct{}{}
			} else {
				entry.identityBad = true
			}
		}
		if comment.ReplyToNodeID.Known() {
			if validOpaqueIdentity(comment.ReplyToNodeID.Value) {
				entry.parentNodeID, entry.parentValid = comment.ReplyToNodeID.Value, true
				result.Counts.ParentIdentityReferences = saturatingAdd(result.Counts.ParentIdentityReferences, 1)
			} else {
				entry.identityBad = true
			}
		}
		if comment.IdentityConflicted || comment.ThreadID.State == domain.ObservationConflicted ||
			comment.NodeID.State == domain.ObservationConflicted || comment.ReplyToNodeID.State == domain.ObservationConflicted {
			entry.identityBad = true
		}
		if identityObservationUntrusted(comment.ThreadID.State) || identityObservationUntrusted(comment.NodeID.State) ||
			identityObservationUntrusted(comment.DatabaseID.State) || identityObservationUntrusted(comment.ReplyToNodeID.State) {
			entry.identityBad = true
		}
		if entry.identityBad {
			result.Counts.IdentityConflicts = saturatingAdd(result.Counts.IdentityConflicts, 1)
			result.addIssue(IssueIdentityConflict, 1)
			entry.identityCollisionCounted = true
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
	return entries, byNode, byDatabase, groups
}

func identityObservationUntrusted(state domain.ObservationState) bool {
	switch state {
	case domain.ObservationInvalid, domain.ObservationLimited, domain.ObservationErrorAffected,
		domain.ObservationUnsupported, domain.ObservationConflicted:
		return true
	default:
		return false
	}
}

func markIdentityCollisions(ctx context.Context, result *Result, restView ports.ReviewCommentsView, rest []restEntry, restByID, restByNode map[string][]int,
	graphView ports.ReviewThreadsView, graph []graphEntry, graphByNode, graphByDatabase map[string][]int,
	graphThreads map[string]*graphThreadGroup) bool {
	for _, indices := range restByID {
		if ctx.Err() != nil {
			return false
		}
		if len(indices) < 2 {
			continue
		}
		var summary ports.ReviewCommentObservation
		seen := make(map[ports.ReviewCommentObservation]struct{}, len(indices))
		hasSummary := false
		identityConflict, relationshipConflict, authorChronologyConflict, observationConflict := false, false, false, false
		for _, index := range indices {
			if ctx.Err() != nil {
				return false
			}
			other, found := restObservationAtIndex(restView, index, rest)
			if !found {
				continue
			}
			if _, duplicate := seen[other]; duplicate && safeRESTDuplicate(rest[index]) {
				rest[index].duplicate = true
				result.Counts.ExactDuplicates = saturatingAdd(result.Counts.ExactDuplicates, 1)
				continue
			}
			seen[other] = struct{}{}
			if !hasSummary {
				summary, hasSummary = other, true
				continue
			}
			id, relation, chronology, observation := compareRESTObservations(summary, other)
			identityConflict = identityConflict || id
			relationshipConflict = relationshipConflict || relation
			authorChronologyConflict = authorChronologyConflict || chronology
			observationConflict = observationConflict || observation
			summary = summarizeRESTObservation(summary, other)
		}
		if identityConflict || relationshipConflict || authorChronologyConflict || observationConflict {
			newIdentity, newRelationship, newObservation := identityConflict, relationshipConflict, observationConflict
			for _, index := range indices {
				rest[index].identityBad = rest[index].identityBad || identityConflict
				rest[index].relationshipConflict = rest[index].relationshipConflict || relationshipConflict
				rest[index].observationConflict = rest[index].observationConflict || observationConflict
				rest[index].authorChronologyConflict = rest[index].authorChronologyConflict || authorChronologyConflict
				if identityConflict && rest[index].identityCollisionCounted {
					newIdentity = false
				}
				if relationshipConflict && rest[index].relationshipCounted {
					newRelationship = false
				}
				if observationConflict && rest[index].observationCounted {
					newObservation = false
				}
				rest[index].identityCollisionCounted = rest[index].identityCollisionCounted || identityConflict
				rest[index].relationshipCounted = rest[index].relationshipCounted || relationshipConflict
				rest[index].observationCounted = rest[index].observationCounted || observationConflict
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
		}
	}
	for _, indices := range restByNode {
		if ctx.Err() != nil {
			return false
		}
		active := activeRESTEntries(rest, indices)
		if len(active) > 1 && !markRESTVersionGroup(ctx, result, restView, rest, active) {
			return false
		}
		if len(active) > 1 && !sameRESTLogicalIdentity(rest, active) {
			newConflict := true
			for _, index := range active {
				rest[index].identityBad = true
				if rest[index].identityCollisionCounted {
					newConflict = false
				}
				rest[index].identityCollisionCounted = true
			}
			if newConflict {
				result.Counts.IdentityConflicts = saturatingAdd(result.Counts.IdentityConflicts, 1)
				result.addIssue(IssueIdentityConflict, 1)
			}
		}
	}
	for _, indices := range graphByNode {
		if ctx.Err() != nil {
			return false
		}
		if len(indices) < 2 {
			continue
		}
		var summary ports.ReviewThreadCommentObservation
		seen := make(map[ports.ReviewThreadCommentObservation]struct{}, len(indices))
		hasSummary := false
		identityConflict, relationshipConflict, authorChronologyConflict, observationConflict := false, false, false, false
		for _, index := range indices {
			if ctx.Err() != nil {
				return false
			}
			other, found := graphObservationAtIndex(graphView, index, graph)
			if !found {
				continue
			}
			if _, duplicate := seen[other]; duplicate && safeGraphDuplicate(graph[index]) {
				graph[index].duplicate = true
				result.Counts.ExactDuplicates = saturatingAdd(result.Counts.ExactDuplicates, 1)
				continue
			}
			seen[other] = struct{}{}
			if !hasSummary {
				summary, hasSummary = other, true
				continue
			}
			id, relation, chronology, observation := compareGraphComments(summary, other)
			identityConflict = identityConflict || id
			relationshipConflict = relationshipConflict || relation
			authorChronologyConflict = authorChronologyConflict || chronology
			observationConflict = observationConflict || observation
			summary = summarizeGraphComment(summary, other)
		}
		if identityConflict || relationshipConflict || authorChronologyConflict || observationConflict {
			newIdentity, newRelationship, newObservation := identityConflict, relationshipConflict, observationConflict
			for _, index := range indices {
				graph[index].identityBad = graph[index].identityBad || identityConflict || relationshipConflict
				graph[index].observationConflict = graph[index].observationConflict || observationConflict
				graph[index].authorChronologyConflict = graph[index].authorChronologyConflict || authorChronologyConflict
				if identityConflict && graph[index].identityCollisionCounted {
					newIdentity = false
				}
				if relationshipConflict && graph[index].relationshipCounted {
					newRelationship = false
				}
				if observationConflict && graph[index].observationCounted {
					newObservation = false
				}
				graph[index].identityCollisionCounted = graph[index].identityCollisionCounted || identityConflict
				graph[index].relationshipCounted = graph[index].relationshipCounted || relationshipConflict
				graph[index].observationCounted = graph[index].observationCounted || observationConflict
				if group := graphThreads[graph[index].threadID]; group != nil {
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
		}
	}
	for _, indices := range graphByDatabase {
		if ctx.Err() != nil {
			return false
		}
		active := activeGraphEntries(graph, indices)
		if len(active) > 1 && !markGraphVersionGroup(ctx, result, graphView, graph, active, graphThreads) {
			return false
		}
	}
	for _, indices := range graphByDatabase {
		if ctx.Err() != nil {
			return false
		}
		active := activeGraphEntries(graph, indices)
		if len(active) > 1 && !sameGraphLogicalIdentity(graph, active) {
			newConflict := true
			for _, index := range active {
				graph[index].identityBad = true
				if graph[index].identityCollisionCounted {
					newConflict = false
				}
				graph[index].identityCollisionCounted = true
				if group := graphThreads[graph[index].threadID]; group != nil {
					group.identityConflict = true
				}
			}
			if newConflict {
				result.Counts.IdentityConflicts = saturatingAdd(result.Counts.IdentityConflicts, 1)
				result.addIssue(IssueIdentityConflict, 1)
			}
		}
	}
	return ctx.Err() == nil
}

func markRESTVersionGroup(ctx context.Context, result *Result, view ports.ReviewCommentsView,
	entries []restEntry, indices []int) bool {
	var summary ports.ReviewCommentObservation
	seen := make(map[ports.ReviewCommentObservation]struct{}, len(indices))
	hasSummary := false
	identityConflict, relationshipConflict, chronologyConflict, observationConflict := false, false, false, false
	for _, index := range indices {
		if ctx.Err() != nil {
			return false
		}
		other, found := restObservationAtIndex(view, index, entries)
		if !found {
			continue
		}
		if _, duplicate := seen[other]; duplicate && safeRESTDuplicate(entries[index]) {
			entries[index].duplicate = true
			result.Counts.ExactDuplicates = saturatingAdd(result.Counts.ExactDuplicates, 1)
			continue
		}
		seen[other] = struct{}{}
		if !hasSummary {
			summary, hasSummary = other, true
			continue
		}
		id, relation, chronology, observation := compareRESTObservations(summary, other)
		identityConflict = identityConflict || id
		relationshipConflict = relationshipConflict || relation
		chronologyConflict = chronologyConflict || chronology
		observationConflict = observationConflict || observation
		summary = summarizeRESTObservation(summary, other)
	}
	if !(identityConflict || relationshipConflict || chronologyConflict || observationConflict) {
		return true
	}
	newIdentity, newRelationship, newObservation := identityConflict, relationshipConflict, observationConflict
	for _, index := range indices {
		entries[index].identityBad = entries[index].identityBad || identityConflict
		entries[index].relationshipConflict = entries[index].relationshipConflict || relationshipConflict
		entries[index].authorChronologyConflict = entries[index].authorChronologyConflict || chronologyConflict
		entries[index].observationConflict = entries[index].observationConflict || observationConflict
		if identityConflict && entries[index].identityCollisionCounted {
			newIdentity = false
		}
		if relationshipConflict && entries[index].relationshipCounted {
			newRelationship = false
		}
		if observationConflict && entries[index].observationCounted {
			newObservation = false
		}
		entries[index].identityCollisionCounted = entries[index].identityCollisionCounted || identityConflict
		entries[index].relationshipCounted = entries[index].relationshipCounted || relationshipConflict
		entries[index].observationCounted = entries[index].observationCounted || observationConflict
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
	return true
}

func markGraphVersionGroup(ctx context.Context, result *Result, view ports.ReviewThreadsView,
	entries []graphEntry, indices []int, groups map[string]*graphThreadGroup) bool {
	var summary ports.ReviewThreadCommentObservation
	seen := make(map[ports.ReviewThreadCommentObservation]struct{}, len(indices))
	hasSummary := false
	identityConflict, relationshipConflict, chronologyConflict, observationConflict := false, false, false, false
	for _, index := range indices {
		if ctx.Err() != nil {
			return false
		}
		other, found := graphObservationAtIndex(view, index, entries)
		if !found {
			continue
		}
		if _, duplicate := seen[other]; duplicate && safeGraphDuplicate(entries[index]) {
			entries[index].duplicate = true
			result.Counts.ExactDuplicates = saturatingAdd(result.Counts.ExactDuplicates, 1)
			continue
		}
		seen[other] = struct{}{}
		if !hasSummary {
			summary, hasSummary = other, true
			continue
		}
		id, relation, chronology, observation := compareGraphComments(summary, other)
		identityConflict = identityConflict || id
		relationshipConflict = relationshipConflict || relation
		chronologyConflict = chronologyConflict || chronology
		observationConflict = observationConflict || observation
		summary = summarizeGraphComment(summary, other)
	}
	if !(identityConflict || relationshipConflict || chronologyConflict || observationConflict) {
		return true
	}
	newIdentity, newRelationship, newObservation := identityConflict, relationshipConflict, observationConflict
	for _, index := range indices {
		entries[index].identityBad = entries[index].identityBad || identityConflict || relationshipConflict
		entries[index].authorChronologyConflict = entries[index].authorChronologyConflict || chronologyConflict
		entries[index].observationConflict = entries[index].observationConflict || observationConflict
		if identityConflict && entries[index].identityCollisionCounted {
			newIdentity = false
		}
		if relationshipConflict && entries[index].relationshipCounted {
			newRelationship = false
		}
		if observationConflict && entries[index].observationCounted {
			newObservation = false
		}
		entries[index].identityCollisionCounted = entries[index].identityCollisionCounted || identityConflict
		entries[index].relationshipCounted = entries[index].relationshipCounted || relationshipConflict
		entries[index].observationCounted = entries[index].observationCounted || observationConflict
		if group := groups[entries[index].threadID]; group != nil {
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
	return true
}

func safeRESTDuplicate(entry restEntry) bool {
	return !entry.identityBad && !entry.relationshipConflict && (entry.validRESTID || entry.validNodeID) &&
		(entry.relation != ports.ReviewCommentRelationReply || entry.validParentID)
}

func safeGraphDuplicate(entry graphEntry) bool {
	return !entry.identityBad && entry.threadValid && entry.nodeValid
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

func selectGraphRoots(ctx context.Context, result *Result, view ports.ReviewThreadsView, entries []graphEntry,
	groups map[string]*graphThreadGroup) bool {
	for _, group := range groups {
		if ctx.Err() != nil {
			return false
		}
		rootNodes := make(map[string]int)
		rootUnknown := false
		for _, entryIndex := range group.commentIndexes {
			if ctx.Err() != nil {
				return false
			}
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
	return ctx.Err() == nil
}

func buildRESTRootGroups(result *Result, view ports.ReviewCommentsView, entries []restEntry) []*restRootGroup {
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
		groups = append(groups, group)
	}
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].key < groups[j].key })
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
		var group *graphThreadGroup
		for _, index := range graphByNode[root.nodeID] {
			if index < 0 || index >= len(graph) || graph[index].duplicate {
				continue
			}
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

func uniqueActiveRESTEntry(entries []restEntry, indices []int) (int, int) {
	found, count := -1, 0
	for _, index := range indices {
		if index < 0 || index >= len(entries) || entries[index].duplicate {
			continue
		}
		found = index
		count++
		if count == 2 {
			return found, count
		}
	}
	return found, count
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

func uniqueActiveGraphEntry(entries []graphEntry, indices []int) (int, int) {
	found, count := -1, 0
	for _, index := range indices {
		if index < 0 || index >= len(entries) || entries[index].duplicate {
			continue
		}
		found = index
		count++
		if count == 2 {
			return found, count
		}
	}
	return found, count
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
