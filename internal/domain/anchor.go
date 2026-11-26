package domain

// Side describes which version of the diff an anchor refers to. The zero
// value represents missing or unknown side information.
type Side uint8

const (
	SideUnknown Side = iota
	SideRight
	SideLeft
)

func (s Side) String() string {
	switch s {
	case SideRight:
		return "RIGHT"
	case SideLeft:
		return "LEFT"
	default:
		return ""
	}
}

// SubjectType identifies whether an anchor addresses a line range or a file.
// Its zero value is missing or unknown.
type SubjectType uint8

const (
	SubjectUnknown SubjectType = iota
	SubjectLine
	SubjectFile
)

func (s SubjectType) String() string {
	switch s {
	case SubjectLine:
		return "LINE"
	case SubjectFile:
		return "FILE"
	default:
		return ""
	}
}

// Reason is a limitation code from the approved report schema. The zero value
// is deliberately not a wire reason.
type Reason string

const (
	ReasonNone                        Reason = ""
	ReasonMissingOriginalCommit       Reason = "missing_original_commit"
	ReasonUnsupportedAnchorSide       Reason = "unsupported_anchor_side"
	ReasonUnsupportedSubject          Reason = "unsupported_subject"
	ReasonInvalidAnchorRange          Reason = "invalid_anchor_range"
	ReasonDivergedHistory             Reason = "diverged_history"
	ReasonBaselineUnavailable         Reason = "baseline_unavailable"
	ReasonPatchMissing                Reason = "patch_missing"
	ReasonPatchMismatch               Reason = "patch_mismatch"
	ReasonComparisonTruncated         Reason = "comparison_truncated"
	ReasonIdentityConflict            Reason = "identity_conflict"
	ReasonBinaryOrUnsupportedEncoding Reason = "binary_or_unsupported_encoding"
	ReasonInvalidResponse             Reason = "invalid_response"
	ReasonUnsupportedRename           Reason = "unsupported_rename"
	ReasonUnsupportedFileType         Reason = "unsupported_file_type"
	ReasonFileRemoved                 Reason = "file_removed"
)

func (r Reason) String() string {
	return string(r)
}

func (r Reason) Valid() bool {
	switch r {
	case ReasonMissingOriginalCommit,
		ReasonUnsupportedAnchorSide,
		ReasonUnsupportedSubject,
		ReasonInvalidAnchorRange,
		ReasonDivergedHistory,
		ReasonBaselineUnavailable,
		ReasonPatchMissing,
		ReasonPatchMismatch,
		ReasonComparisonTruncated,
		ReasonIdentityConflict,
		ReasonBinaryOrUnsupportedEncoding,
		ReasonInvalidResponse,
		ReasonUnsupportedRename,
		ReasonUnsupportedFileType,
		ReasonFileRemoved:
		return true
	default:
		return false
	}
}

// Anchor retains independent facts about an inline review location. Missing
// and unsupported facts stay representable; ValidateAnchorEligibility reports
// whether the facts are sufficient for structural analysis.
type Anchor struct {
	OriginalCommit SHA
	CommentCommit  SHA
	Path           RepoPath
	Side           Side
	StartSide      Side
	Subject        SubjectType
	OriginalRange  LineRange
}

// AnchorEligibility is a structural support check. Eligible does not assert
// that file contents, patches, semantics, or platform observations are valid.
type AnchorEligibility struct {
	Eligible bool
	Reasons  []Reason
}

func EvaluateAnchorEligibility(anchor Anchor) AnchorEligibility {
	reasons := make([]Reason, 0, 5)
	if !anchor.OriginalCommit.Valid() {
		reasons = append(reasons, ReasonMissingOriginalCommit)
	}
	if !anchor.Path.Valid() {
		// The public reason vocabulary has no path-specific code; an absent or
		// malformed required path is an invalid response observation.
		reasons = append(reasons, ReasonInvalidResponse)
	}
	if anchor.Side != SideRight || anchor.StartSide != SideRight {
		reasons = append(reasons, ReasonUnsupportedAnchorSide)
	}
	if anchor.Subject != SubjectLine {
		reasons = append(reasons, ReasonUnsupportedSubject)
	}
	if !anchor.OriginalRange.Valid() {
		reasons = append(reasons, ReasonInvalidAnchorRange)
	}
	return AnchorEligibility{Eligible: len(reasons) == 0, Reasons: reasons}
}

// NormalizeKnownSingleLineRightAnchor fills an absent start side only when
// the supplied facts already identify a RIGHT LINE anchor with a valid
// single-line range. It leaves ambiguous ranges and explicit side values
// unchanged.
func NormalizeKnownSingleLineRightAnchor(anchor Anchor) Anchor {
	if anchor.Side == SideRight &&
		anchor.Subject == SubjectLine &&
		anchor.OriginalRange.Valid() &&
		anchor.OriginalRange.Start == anchor.OriginalRange.End &&
		anchor.StartSide == SideUnknown {
		anchor.StartSide = SideRight
	}
	return anchor
}
