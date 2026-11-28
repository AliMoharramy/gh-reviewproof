package app

import (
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
	if conflictingObservation(left.ParentRESTID, right.ParentRESTID, func(a, b string) bool {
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
	if conflictingObservation(left.ReplyToNodeID, right.ReplyToNodeID, func(a, b string) bool { return a == b }) {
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
	if left.Known() {
		return stateContradictsKnownValue(right.State)
	}
	if right.Known() {
		return stateContradictsKnownValue(left.State)
	}
	return false
}

func stateContradictsKnownValue(state domain.ObservationState) bool {
	switch state {
	case domain.ObservationNull, domain.ObservationInvalid, domain.ObservationLimited,
		domain.ObservationErrorAffected, domain.ObservationUnsupported, domain.ObservationConflicted:
		return true
	default:
		return false
	}
}

func sameAuthorLogin(left, right ports.AuthorLogin) bool {
	leftValue, leftOK := left.Value()
	rightValue, rightOK := right.Value()
	return leftOK && rightOK && sameGitHubLogin(leftValue, rightValue)
}

func sameRESTLogicalIdentity(entries []restEntry, indices []int) bool {
	if len(indices) == 0 {
		return false
	}
	knownRESTID := ""
	for _, index := range indices {
		if index < 0 || index >= len(entries) {
			return false
		}
		entry := entries[index]
		if entry.identityBad || entry.relationshipConflict {
			return false
		}
		if !entry.validRESTID {
			continue
		}
		if knownRESTID != "" && entry.restID != knownRESTID {
			return false
		}
		knownRESTID = entry.restID
	}
	return true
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
