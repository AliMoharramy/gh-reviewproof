package domain

import "errors"

var ErrInvalidPatchFacts = errors.New("invalid patch facts")

// PatchVerification records the verification result for immutable endpoint
// evidence. Its zero value is unknown and is never trusted.
type PatchVerification uint8

const (
	PatchUnknown PatchVerification = iota
	PatchLineReconstructionVerified
	PatchIdenticalBytesVerified
	PatchFailed
	PatchUnavailable
	PatchNotApplicable
)

func (v PatchVerification) String() string {
	switch v {
	case PatchLineReconstructionVerified:
		return "line_reconstruction_verified"
	case PatchIdenticalBytesVerified:
		return "identical_bytes_verified"
	case PatchFailed:
		return "failed"
	case PatchUnavailable:
		return "unavailable"
	case PatchNotApplicable:
		return "not_applicable"
	case PatchUnknown:
		return ""
	default:
		return ""
	}
}

func (v PatchVerification) Valid() bool {
	return v >= PatchUnknown && v <= PatchNotApplicable
}

func (v PatchVerification) Verified() bool {
	return v == PatchLineReconstructionVerified || v == PatchIdenticalBytesVerified
}

// VerifiedPatch contains immutable, validated line-level facts. Its zero value
// contains no trusted facts.
type VerifiedPatch struct {
	verification       PatchVerification
	removedOldLines    []LineRange
	pureInsertionLines []int
}

func NewVerifiedPatch(verification PatchVerification, removedOldLines []LineRange, pureInsertionBoundaries []int) (VerifiedPatch, error) {
	if !verification.Verified() ||
		!validRemovedIntervals(removedOldLines) ||
		!validInsertionBoundaries(pureInsertionBoundaries) ||
		!consistentPatchFacts(removedOldLines, pureInsertionBoundaries) {
		return VerifiedPatch{}, ErrInvalidPatchFacts
	}
	if verification == PatchIdenticalBytesVerified && (len(removedOldLines) != 0 || len(pureInsertionBoundaries) != 0) {
		return VerifiedPatch{}, ErrInvalidPatchFacts
	}
	return VerifiedPatch{
		verification:       verification,
		removedOldLines:    cloneRanges(removedOldLines),
		pureInsertionLines: cloneInts(pureInsertionBoundaries),
	}, nil
}

func (p VerifiedPatch) Verification() PatchVerification {
	return p.verification
}

func (p VerifiedPatch) RemovedOldLineIntervals() []LineRange {
	if !p.valid() {
		return nil
	}
	return cloneRanges(p.removedOldLines)
}

func (p VerifiedPatch) PureInsertionBoundaries() []int {
	if !p.valid() {
		return nil
	}
	return cloneInts(p.pureInsertionLines)
}

func (p VerifiedPatch) valid() bool {
	if !p.verification.Verified() ||
		!validRemovedIntervals(p.removedOldLines) ||
		!validInsertionBoundaries(p.pureInsertionLines) ||
		!consistentPatchFacts(p.removedOldLines, p.pureInsertionLines) {
		return false
	}
	return p.verification != PatchIdenticalBytesVerified || len(p.removedOldLines) == 0 && len(p.pureInsertionLines) == 0
}

// PatchResult couples a verification state with either trusted facts or a
// typed reason. Its zero value is unknown with no trusted facts.
type PatchResult struct {
	verification PatchVerification
	facts        VerifiedPatch
	hasFacts     bool
	reason       Reason
}

// NewPatchResult rejects state/fact combinations that could imply verified
// facts after a failed, unavailable, or inapplicable observation.
func NewPatchResult(verification PatchVerification, facts *VerifiedPatch, reason Reason) (PatchResult, error) {
	if !verification.Valid() || verification == PatchUnknown {
		return PatchResult{}, ErrInvalidPatchFacts
	}
	if verification.Verified() {
		if facts == nil || !facts.valid() || facts.verification != verification || reason != ReasonNone {
			return PatchResult{}, ErrInvalidPatchFacts
		}
		return PatchResult{
			verification: verification,
			facts: VerifiedPatch{
				verification:       facts.verification,
				removedOldLines:    cloneRanges(facts.removedOldLines),
				pureInsertionLines: cloneInts(facts.pureInsertionLines),
			},
			hasFacts: true,
		}, nil
	}
	if facts != nil || !reason.Valid() {
		return PatchResult{}, ErrInvalidPatchFacts
	}
	return PatchResult{verification: verification, reason: reason}, nil
}

func (p PatchResult) Verification() PatchVerification {
	return p.verification
}

func (p PatchResult) HasVerifiedFacts() bool {
	return p.hasFacts && p.verification.Verified() && p.facts.valid()
}

// RemovedOldLineIntervals returns a copy and a known flag. A known empty slice
// is distinct from unavailable facts.
func (p PatchResult) RemovedOldLineIntervals() ([]LineRange, bool) {
	if !p.HasVerifiedFacts() {
		return nil, false
	}
	return cloneRanges(p.facts.removedOldLines), true
}

// PureInsertionBoundaries returns a copy and a known flag. Boundary zero is
// valid and means insertion before the first old line.
func (p PatchResult) PureInsertionBoundaries() ([]int, bool) {
	if !p.HasVerifiedFacts() {
		return nil, false
	}
	return cloneInts(p.facts.pureInsertionLines), true
}

func (p PatchResult) Reason() (Reason, bool) {
	if !p.reason.Valid() {
		return ReasonNone, false
	}
	return p.reason, true
}

func validRemovedIntervals(intervals []LineRange) bool {
	maxInt := int(^uint(0) >> 1)
	for i, interval := range intervals {
		if !interval.Valid() {
			return false
		}
		if i == 0 {
			continue
		}
		previous := intervals[i-1]
		if interval.Start <= previous.End {
			return false
		}
		if previous.End < maxInt && interval.Start == previous.End+1 {
			return false
		}
	}
	return true
}

func validInsertionBoundaries(boundaries []int) bool {
	for i, boundary := range boundaries {
		if boundary < 0 || i > 0 && boundary <= boundaries[i-1] {
			return false
		}
	}
	return true
}

// consistentPatchFacts rejects insertion boundaries belonging to the same
// contiguous edit groups as removed old lines. Both inputs are sorted, so a
// two-pointer traversal checks all intervals and boundaries in linear time.
func consistentPatchFacts(removed []LineRange, boundaries []int) bool {
	intervalIndex := 0
	boundaryIndex := 0
	for intervalIndex < len(removed) && boundaryIndex < len(boundaries) {
		interval := removed[intervalIndex]
		boundary := boundaries[boundaryIndex]
		firstContiguousBoundary := interval.Start - 1
		if boundary < firstContiguousBoundary {
			boundaryIndex++
			continue
		}
		if boundary > interval.End {
			intervalIndex++
			continue
		}
		return false
	}
	return true
}

func cloneRanges(ranges []LineRange) []LineRange {
	clone := make([]LineRange, len(ranges))
	copy(clone, ranges)
	return clone
}

func cloneInts(values []int) []int {
	clone := make([]int, len(values))
	copy(clone, values)
	return clone
}
