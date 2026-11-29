package app

import (
	"context"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func compareRESTObservations(left, right ports.ReviewCommentObservation) (identityConflict, relationshipConflict, authorChronologyConflict, observationConflict bool) {
	if left.IdentityConflicted || right.IdentityConflicted ||
		conflictingObservation(left.RESTID, right.RESTID, func(a, b string) bool {
			return domain.CanonicalDecimalIdentity(a) == domain.CanonicalDecimalIdentity(b)
		}) || conflictingObservation(left.NodeID, right.NodeID, func(a, b string) bool { return a == b }) {
		identityConflict = true
	}
	if left.Relation != ports.ReviewCommentRelationUnknown && right.Relation != ports.ReviewCommentRelationUnknown &&
		left.Relation != right.Relation {
		relationshipConflict = true
	}
	if conflictingParentObservation(left.ParentRESTID, right.ParentRESTID, func(a, b string) bool {
		return domain.CanonicalDecimalIdentity(a) == domain.CanonicalDecimalIdentity(b)
	}) {
		relationshipConflict = true
	}
	authorChronologyConflict = conflictingObservation(left.Author, right.Author, sameAuthorLogin) ||
		conflictingObservation(left.CreatedAt, right.CreatedAt, func(a, b time.Time) bool { return a.Equal(b) })
	observationConflict = authorChronologyConflict
	if conflictingObservation(left.Anchor.Fields.OriginalCommit, right.Anchor.Fields.OriginalCommit, func(a, b domain.SHA) bool { return a == b }) ||
		conflictingObservation(left.Anchor.Fields.CommentCommit, right.Anchor.Fields.CommentCommit, func(a, b domain.SHA) bool { return a == b }) ||
		conflictingObservation(left.Anchor.Fields.Path, right.Anchor.Fields.Path, func(a, b domain.RepoPath) bool { return a == b }) ||
		conflictingObservation(left.Anchor.Fields.Side, right.Anchor.Fields.Side, func(a, b domain.Side) bool { return a == b }) ||
		conflictingObservation(left.Anchor.Fields.StartSide, right.Anchor.Fields.StartSide, func(a, b domain.Side) bool { return a == b }) ||
		conflictingObservation(left.Anchor.Fields.Subject, right.Anchor.Fields.Subject, func(a, b domain.SubjectType) bool { return a == b }) ||
		conflictingObservation(left.Anchor.Fields.OriginalLine, right.Anchor.Fields.OriginalLine, func(a, b int64) bool { return a == b }) ||
		conflictingObservation(left.Anchor.Fields.OriginalStartLine, right.Anchor.Fields.OriginalStartLine, func(a, b int64) bool { return a == b }) ||
		conflictingObservation(left.Anchor.Fields.Range, right.Anchor.Fields.Range, func(a, b domain.LineRange) bool { return a == b }) ||
		conflictingObservation(left.Anchor.OriginalLine, right.Anchor.OriginalLine, func(a, b int64) bool { return a == b }) ||
		conflictingObservation(left.Anchor.OriginalStartLine, right.Anchor.OriginalStartLine, func(a, b int64) bool { return a == b }) ||
		conflictingObservation(left.Anchor.DiffHunk, right.Anchor.DiffHunk, func(a, b string) bool { return a == b }) {
		observationConflict = true
	}
	return identityConflict, relationshipConflict, authorChronologyConflict, observationConflict
}

func compareGraphComments(left, right ports.ReviewThreadCommentObservation) (identityConflict, relationshipConflict, authorChronologyConflict, observationConflict bool) {
	if left.IdentityConflicted || right.IdentityConflicted ||
		conflictingObservation(left.ThreadID, right.ThreadID, func(a, b string) bool { return a == b }) ||
		conflictingObservation(left.NodeID, right.NodeID, func(a, b string) bool { return a == b }) ||
		conflictingObservation(left.DatabaseID, right.DatabaseID, func(a, b string) bool {
			return domain.CanonicalDecimalIdentity(a) == domain.CanonicalDecimalIdentity(b)
		}) {
		identityConflict = true
	}
	if conflictingParentObservation(left.ReplyToNodeID, right.ReplyToNodeID, func(a, b string) bool { return a == b }) {
		relationshipConflict = true
	}
	authorChronologyConflict = conflictingObservation(left.Author, right.Author, sameAuthorLogin) ||
		conflictingObservation(left.CreatedAt, right.CreatedAt, func(a, b time.Time) bool { return a.Equal(b) })
	observationConflict = authorChronologyConflict
	return identityConflict, relationshipConflict, authorChronologyConflict, observationConflict
}

func conflictingObservation[T any](left, right domain.Observation[T], equal func(T, T) bool) bool {
	if left.State == domain.ObservationConflicted || right.State == domain.ObservationConflicted {
		return true
	}
	if left.Known() && right.Known() {
		return !equal(left.Value, right.Value)
	}
	return false
}

// Parent null is an explicit root observation. Other unavailable field states
// provide no relationship fact and cannot contradict a known parent edge.
func conflictingParentObservation[T any](left, right domain.Observation[T], equal func(T, T) bool) bool {
	if conflictingObservation(left, right, equal) {
		return true
	}
	return left.Known() && right.State == domain.ObservationNull ||
		right.Known() && left.State == domain.ObservationNull
}

func mergeConflictSummary[T any](left, right domain.Observation[T], equal func(T, T) bool) domain.Observation[T] {
	if conflictingObservation(left, right, equal) {
		return domain.ConflictedObservation[T]()
	}
	if left.Known() {
		return left
	}
	if right.Known() {
		return right
	}
	if observationStatePriority(right.State) > observationStatePriority(left.State) {
		return right
	}
	return left
}

func mergeParentConflictSummary[T any](left, right domain.Observation[T], equal func(T, T) bool) domain.Observation[T] {
	if conflictingParentObservation(left, right, equal) {
		return domain.ConflictedObservation[T]()
	}
	if left.Known() {
		return left
	}
	if right.Known() {
		return right
	}
	if observationStatePriority(right.State) > observationStatePriority(left.State) {
		return right
	}
	return left
}

func summarizeRESTObservation(left, right ports.ReviewCommentObservation) ports.ReviewCommentObservation {
	left.RESTID = mergeConflictSummary(left.RESTID, right.RESTID, func(a, b string) bool {
		return domain.CanonicalDecimalIdentity(a) == domain.CanonicalDecimalIdentity(b)
	})
	left.NodeID = mergeConflictSummary(left.NodeID, right.NodeID, func(a, b string) bool { return a == b })
	left.ParentRESTID = mergeParentConflictSummary(left.ParentRESTID, right.ParentRESTID, func(a, b string) bool {
		return domain.CanonicalDecimalIdentity(a) == domain.CanonicalDecimalIdentity(b)
	})
	left.Author = mergeConflictSummary(left.Author, right.Author, sameAuthorLogin)
	left.CreatedAt = mergeConflictSummary(left.CreatedAt, right.CreatedAt, func(a, b time.Time) bool { return a.Equal(b) })
	left.Anchor.Fields.OriginalCommit = mergeConflictSummary(left.Anchor.Fields.OriginalCommit, right.Anchor.Fields.OriginalCommit, func(a, b domain.SHA) bool { return a == b })
	left.Anchor.Fields.CommentCommit = mergeConflictSummary(left.Anchor.Fields.CommentCommit, right.Anchor.Fields.CommentCommit, func(a, b domain.SHA) bool { return a == b })
	left.Anchor.Fields.Path = mergeConflictSummary(left.Anchor.Fields.Path, right.Anchor.Fields.Path, func(a, b domain.RepoPath) bool { return a == b })
	left.Anchor.Fields.Side = mergeConflictSummary(left.Anchor.Fields.Side, right.Anchor.Fields.Side, func(a, b domain.Side) bool { return a == b })
	left.Anchor.Fields.StartSide = mergeConflictSummary(left.Anchor.Fields.StartSide, right.Anchor.Fields.StartSide, func(a, b domain.Side) bool { return a == b })
	left.Anchor.Fields.Subject = mergeConflictSummary(left.Anchor.Fields.Subject, right.Anchor.Fields.Subject, func(a, b domain.SubjectType) bool { return a == b })
	left.Anchor.Fields.OriginalLine = mergeConflictSummary(left.Anchor.Fields.OriginalLine, right.Anchor.Fields.OriginalLine, func(a, b int64) bool { return a == b })
	left.Anchor.Fields.OriginalStartLine = mergeConflictSummary(left.Anchor.Fields.OriginalStartLine, right.Anchor.Fields.OriginalStartLine, func(a, b int64) bool { return a == b })
	left.Anchor.Fields.Range = mergeConflictSummary(left.Anchor.Fields.Range, right.Anchor.Fields.Range, func(a, b domain.LineRange) bool { return a == b })
	left.Anchor.OriginalLine = mergeConflictSummary(left.Anchor.OriginalLine, right.Anchor.OriginalLine, func(a, b int64) bool { return a == b })
	left.Anchor.OriginalStartLine = mergeConflictSummary(left.Anchor.OriginalStartLine, right.Anchor.OriginalStartLine, func(a, b int64) bool { return a == b })
	left.Anchor.DiffHunk = mergeConflictSummary(left.Anchor.DiffHunk, right.Anchor.DiffHunk, func(a, b string) bool { return a == b })
	left.IdentityConflicted = left.IdentityConflicted || right.IdentityConflicted
	if left.Relation == ports.ReviewCommentRelationUnknown {
		left.Relation = right.Relation
	} else if right.Relation != ports.ReviewCommentRelationUnknown && left.Relation != right.Relation {
		left.Relation = ports.ReviewCommentRelationUnknown
	}
	return left
}

func summarizeGraphComment(left, right ports.ReviewThreadCommentObservation) ports.ReviewThreadCommentObservation {
	left.ThreadID = mergeConflictSummary(left.ThreadID, right.ThreadID, func(a, b string) bool { return a == b })
	left.NodeID = mergeConflictSummary(left.NodeID, right.NodeID, func(a, b string) bool { return a == b })
	left.DatabaseID = mergeConflictSummary(left.DatabaseID, right.DatabaseID, func(a, b string) bool {
		return domain.CanonicalDecimalIdentity(a) == domain.CanonicalDecimalIdentity(b)
	})
	left.ReplyToNodeID = mergeParentConflictSummary(left.ReplyToNodeID, right.ReplyToNodeID, func(a, b string) bool { return a == b })
	left.Author = mergeConflictSummary(left.Author, right.Author, sameAuthorLogin)
	left.CreatedAt = mergeConflictSummary(left.CreatedAt, right.CreatedAt, func(a, b time.Time) bool { return a.Equal(b) })
	left.IdentityConflicted = left.IdentityConflicted || right.IdentityConflicted
	return left
}

func sameAuthorLogin(left, right ports.AuthorLogin) bool {
	leftValue, leftOK := left.Value()
	rightValue, rightOK := right.Value()
	return leftOK && rightOK && sameGitHubLogin(leftValue, rightValue)
}

func sameRESTLogicalIdentity(ctx context.Context, entries []restEntry, indices []int) (bool, bool) {
	if len(indices) == 0 {
		return false, ctx.Err() == nil
	}
	knownRESTID := ""
	for _, index := range indices {
		if ctx.Err() != nil {
			return false, false
		}
		if index < 0 || index >= len(entries) {
			return false, true
		}
		entry := entries[index]
		if entry.identityConflict {
			return false, true
		}
		if !entry.validRESTID {
			continue
		}
		if knownRESTID != "" && entry.restID != knownRESTID {
			return false, true
		}
		knownRESTID = entry.restID
	}
	return true, ctx.Err() == nil
}

// sameGitHubLogin follows GitHub login semantics narrowly: ASCII letters are
// case-insensitive and every non-ASCII byte must match exactly.
func sameGitHubLogin(left, right string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := 0; index < len(left); index++ {
		leftByte, rightByte := left[index], right[index]
		if leftByte >= 'A' && leftByte <= 'Z' {
			leftByte += 'a' - 'A'
		}
		if rightByte >= 'A' && rightByte <= 'Z' {
			rightByte += 'a' - 'A'
		}
		if leftByte != rightByte {
			return false
		}
	}
	return true
}
