package domain

import (
	"fmt"
	"io"
)

// EvidenceClassification is a structural summary. It never implies intent,
// correctness, causation, resolution, or merge safety.
type EvidenceClassification uint8

const (
	EvidenceUnknown EvidenceClassification = iota
	EvidenceRangeOverlap
	EvidenceAdjacentInsertion
	EvidenceChangeElsewhere
	EvidenceFileUnchanged
	EvidenceFileRenamed
	EvidenceFileRemoved
)

func (classification EvidenceClassification) Valid() bool {
	return classification <= EvidenceFileRemoved
}

func (classification EvidenceClassification) String() string {
	switch classification {
	case EvidenceRangeOverlap:
		return "range_overlap_observed"
	case EvidenceAdjacentInsertion:
		return "adjacent_insertion_observed"
	case EvidenceChangeElsewhere:
		return "change_elsewhere_in_file"
	case EvidenceFileUnchanged:
		return "file_unchanged"
	case EvidenceFileRenamed:
		return "file_renamed"
	case EvidenceFileRemoved:
		return "file_removed"
	default:
		return "unknown"
	}
}

// CommitRelation is a domain-owned, already verified relationship between
// immutable commit identities. It is not a provider status string.
type CommitRelation uint8

const (
	CommitRelationUnknown CommitRelation = iota
	CommitRelationIdentical
	CommitRelationAncestor
	CommitRelationBehind
	CommitRelationDiverged
	CommitRelationConflicted
)

func (relation CommitRelation) Valid() bool {
	return relation <= CommitRelationConflicted
}

// CommitRelationship preserves the exact immutable identities C11 compared.
type CommitRelationship struct {
	Kind           CommitRelation
	OriginalCommit Observation[SHA]
	HeadCommit     Observation[SHA]
}

// EndpointIdentityState records what C12's immutable tree traversal
// established about the requested repository path. PathAbsent must represent
// exact absence from a complete verified tree; a 404 or missing response is
// never sufficient.
type EndpointIdentityState uint8

const (
	EndpointIdentityUnknown EndpointIdentityState = iota
	EndpointIdentityRegularFile
	EndpointIdentityPathAbsent
	EndpointIdentityUnsupportedObject
	EndpointIdentityConflicted
)

func (state EndpointIdentityState) Valid() bool {
	return state <= EndpointIdentityConflicted
}

// EndpointTextState separates supported text from file identity. A regular
// file can have verified identity while its encoding is unsupported for range
// analysis.
type EndpointTextState uint8

const (
	EndpointTextUnknown EndpointTextState = iota
	EndpointTextSupported
	EndpointTextUnsupported
)

func (state EndpointTextState) Valid() bool {
	return state <= EndpointTextUnsupported
}

// ImmutableFileObservation is a provider-neutral summary of one C12 file
// version. Blob is admissible only when C12 verified its Git object identity by
// recomputing the hash from the exact returned bytes; provider expected or
// returned hash metadata alone is not verified blob identity. FileContentEqual
// is separate evidence and is admissible only when exact byte equality was
// independently established. Commit, Path, Blob, and LineCount are
// observations, so missing data cannot be confused with ordinary Go zero
// values.
type ImmutableFileObservation struct {
	Commit    Observation[SHA]
	Path      Observation[RepoPath]
	Identity  EndpointIdentityState
	Text      EndpointTextState
	Blob      Observation[SHA]
	LineCount Observation[int64]
}

// ComparisonFileChange is normalized comparison metadata for the exact
// original path. It is useful for rename/removal confirmation only when paired
// with C12 endpoint tree evidence.
type ComparisonFileChange uint8

const (
	ComparisonFileChangeUnknown ComparisonFileChange = iota
	ComparisonFileChangeModified
	ComparisonFileChangeRemoved
	ComparisonFileChangeRenamed
)

func (change ComparisonFileChange) Valid() bool {
	return change <= ComparisonFileChangeRenamed
}

// FileComparisonObservation contains the selected row, if any, after C11 has
// normalized its paths. OriginalPath always names the old path when known;
// DestinationPath is only applicable to a rename.
type FileComparisonObservation struct {
	Status          Observation[ComparisonFileChange]
	OriginalPath    Observation[RepoPath]
	DestinationPath Observation[RepoPath]
}

// ComparisonFileListCoverage describes the comparison listing only. A
// potentially truncated list does not reduce independently complete file
// evidence for the selected path.
type ComparisonFileListCoverage uint8

const (
	ComparisonFileListUnknown ComparisonFileListCoverage = iota
	ComparisonFileListNotTruncated
	ComparisonFileListPotentiallyTruncated
)

func (coverage ComparisonFileListCoverage) Valid() bool {
	return coverage <= ComparisonFileListPotentiallyTruncated
}

// CorrelationInput combines established domain facts from earlier tasks.
// C10 supplies Anchor; C11 supplies Relationship and normalized comparison
// metadata; C12 supplies immutable file identity, blob identity, text
// eligibility, and line count; C14 supplies Patch. C16 will adapt its acquired
// observations into this value. No field contains endpoint bytes or provider
// DTOs. Limitations contains only reasons applicable to this anchor's selected
// structural evidence.
type CorrelationInput struct {
	Anchor           ReconciledAnchor
	Relationship     CommitRelationship
	OriginalFile     ImmutableFileObservation
	HeadFile         ImmutableFileObservation
	DestinationFile  ImmutableFileObservation
	FileContentEqual Observation[bool]
	ComparisonFile   FileComparisonObservation
	ComparisonFiles  ComparisonFileListCoverage
	Patch            PatchResult
	// Platform-state observations are intentionally absent; resolved, outdated,
	// and reply status cannot affect structural evidence.
	Limitations []Reason
}

func (CorrelationInput) String() string   { return "CorrelationInput(<immutable evidence omitted>)" }
func (CorrelationInput) GoString() string { return "CorrelationInput(<immutable evidence omitted>)" }
func (CorrelationInput) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "CorrelationInput(<immutable evidence omitted>)")
}

// Evidence is the immutable structural result returned by Correlate. Slice
// observations are private and every accessor returns an owned copy.
type Evidence struct {
	classification  EvidenceClassification
	fileChanged     Observation[bool]
	directOverlap   Observation[bool]
	nearestDistance Observation[int64]
	nearestLines    Observation[[]LineRange]
	changedRanges   Observation[[]LineRange]
	insertions      Observation[[]int]
	adjacentInsert  Observation[bool]
	patch           PatchVerification
	rangeCoverage   CoverageState
	reasons         []Reason
}

func (evidence Evidence) Classification() EvidenceClassification {
	return evidence.classification
}

func (evidence Evidence) FileChanged() Observation[bool] {
	return evidence.fileChanged
}

func (evidence Evidence) DirectOverlap() Observation[bool] {
	return evidence.directOverlap
}

func (evidence Evidence) NearestChangedOldLineDistance() Observation[int64] {
	return evidence.nearestDistance
}

func (evidence Evidence) NearestChangedOldLines() Observation[[]LineRange] {
	return cloneSliceObservation(evidence.nearestLines)
}

func (evidence Evidence) ChangedOldRanges() Observation[[]LineRange] {
	return cloneSliceObservation(evidence.changedRanges)
}

func (evidence Evidence) InsertionBoundaries() Observation[[]int] {
	return cloneSliceObservation(evidence.insertions)
}

func (evidence Evidence) AdjacentInsertion() Observation[bool] {
	return evidence.adjacentInsert
}

func (evidence Evidence) PatchVerification() PatchVerification {
	return evidence.patch
}

func (evidence Evidence) RangeCoverage() CoverageState {
	return evidence.rangeCoverage
}

// SemanticVerification is fixed to unknown because structural overlap does
// not establish intent, correctness, causation, or resolution.
func (Evidence) SemanticVerification() string { return "unknown" }

// RequiresHumanReview remains true for every structural outcome.
func (Evidence) RequiresHumanReview() bool { return true }

func (evidence Evidence) Reasons() []Reason {
	if evidence.reasons == nil {
		return nil
	}
	result := make([]Reason, len(evidence.reasons))
	copy(result, evidence.reasons)
	return result
}

func cloneSliceObservation[T any](observation Observation[[]T]) Observation[[]T] {
	if !observation.Known() {
		return observation
	}
	result := make([]T, len(observation.Value))
	copy(result, observation.Value)
	return KnownObservation(result)
}
