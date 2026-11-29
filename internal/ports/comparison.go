// Package ports defines provider-neutral acquisition interfaces and values.
package ports

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

type ComparisonProviderStatus uint8

const (
	ComparisonStatusUnknown ComparisonProviderStatus = iota
	ComparisonStatusAhead
	ComparisonStatusBehind
	ComparisonStatusDiverged
	ComparisonStatusIdentical
)

func (status ComparisonProviderStatus) Valid() bool {
	return status >= ComparisonStatusAhead && status <= ComparisonStatusIdentical
}

func (status ComparisonProviderStatus) String() string {
	switch status {
	case ComparisonStatusAhead:
		return "ahead"
	case ComparisonStatusBehind:
		return "behind"
	case ComparisonStatusDiverged:
		return "diverged"
	case ComparisonStatusIdentical:
		return "identical"
	default:
		return ""
	}
}

type VerifiedRelationship uint8

const (
	VerifiedRelationshipUnknown VerifiedRelationship = iota
	VerifiedRelationshipIdentical
	VerifiedRelationshipAncestor
)

func (relationship VerifiedRelationship) Valid() bool {
	return relationship <= VerifiedRelationshipAncestor
}

func (relationship VerifiedRelationship) String() string {
	switch relationship {
	case VerifiedRelationshipIdentical:
		return "identical"
	case VerifiedRelationshipAncestor:
		return "ancestor"
	default:
		return "unknown"
	}
}

// VerifyComparisonRelationship applies only the approved immutable SHA rules.
// Provider status and counts remain independent observations; they cannot
// substitute for either requested SHA or the returned base identities.
func VerifyComparisonRelationship(
	original, head domain.SHA,
	base, mergeBase domain.Observation[domain.SHA],
	status domain.Observation[ComparisonProviderStatus],
	aheadBy, behindBy domain.Observation[int64],
) VerifiedRelationship {
	if !original.Valid() || !head.Valid() {
		return VerifiedRelationshipUnknown
	}
	if original == head {
		return VerifiedRelationshipIdentical
	}
	if !base.Known() || !base.Value.Valid() || base.Value != original ||
		!mergeBase.Known() || !mergeBase.Value.Valid() || mergeBase.Value != original ||
		!status.Known() || status.Value != ComparisonStatusAhead ||
		!aheadBy.Known() || aheadBy.Value <= 0 ||
		!behindBy.Known() || behindBy.Value != 0 {
		return VerifiedRelationshipUnknown
	}
	return VerifiedRelationshipAncestor
}

// ComparisonFileListCoverage describes only the observed provider list size.
// Not-truncated-observed is not proof of global completeness.
type ComparisonFileListCoverage uint8

const (
	ComparisonFileListCoverageUnknown ComparisonFileListCoverage = iota
	ComparisonFileListNotTruncatedObserved
	ComparisonFileListPotentiallyTruncated
)

func (coverage ComparisonFileListCoverage) Valid() bool {
	return coverage <= ComparisonFileListPotentiallyTruncated
}

func (coverage ComparisonFileListCoverage) String() string {
	switch coverage {
	case ComparisonFileListNotTruncatedObserved:
		return "not_truncated_observed"
	case ComparisonFileListPotentiallyTruncated:
		return "potentially_truncated"
	default:
		return "unknown"
	}
}

// ComparisonFileListPresence distinguishes an observed array from missing,
// null, malformed, conflicted, or resource-limited list evidence. The value is
// meaningful only while the Observation state is valid.
type ComparisonFileListPresence uint8

const ComparisonFilesPresent ComparisonFileListPresence = 1

type ComparisonFileStatus uint8

const (
	ComparisonFileStatusUnknown ComparisonFileStatus = iota
	ComparisonFileStatusAdded
	ComparisonFileStatusModified
	ComparisonFileStatusRemoved
	ComparisonFileStatusRenamed
)

func (status ComparisonFileStatus) Valid() bool {
	return status >= ComparisonFileStatusAdded && status <= ComparisonFileStatusRenamed
}

func (status ComparisonFileStatus) String() string {
	switch status {
	case ComparisonFileStatusAdded:
		return "added"
	case ComparisonFileStatusModified:
		return "modified"
	case ComparisonFileStatusRemoved:
		return "removed"
	case ComparisonFileStatusRenamed:
		return "renamed"
	default:
		return ""
	}
}

// ComparisonFileObservation is one compare-list row. Its path and patch
// strings are borrowed from the owning ComparisonView and must not outlive
// Release. Metadata is descriptive only: it does not prove deletion, rename
// mapping, file equality, range removal, or semantic resolution.
type ComparisonFileObservation struct {
	Filename         domain.Observation[domain.RepoPath]
	PreviousFilename domain.Observation[domain.RepoPath]
	Status           domain.Observation[ComparisonFileStatus]
	Additions        domain.Observation[int64]
	Deletions        domain.Observation[int64]
	Changes          domain.Observation[int64]
	Patch            domain.Observation[string]
	BlobSHA          domain.Observation[domain.SHA]
	Conflicted       bool
}

// String redacts upstream paths and patches from accidental diagnostic output.
func (ComparisonFileObservation) String() string {
	return "ComparisonFileObservation(<bounded metadata>)"
}
func (ComparisonFileObservation) GoString() string {
	return "ComparisonFileObservation(<bounded metadata>)"
}
func (ComparisonFileObservation) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "ComparisonFileObservation(<bounded metadata>)")
}

// ComparisonFileCounts describes rows inspected by one bounded pass. Examined
// includes a 301st sentinel when the upstream list exceeds the retention cap.
// Retained counts stored nonduplicate row observations (including partial
// observations); invalid counts malformed rows or required metadata; duplicates
// count exact same-path repeats omitted from storage; conflicted counts examined
// rows with contradictory fields or membership in a contradictory same-path
// group, each row at most once. A later group contradiction includes earlier
// compatible and duplicate rows in that group. Rows beyond the sentinel are not
// examined or included in any count.
type ComparisonFileCounts struct {
	Examined   int64
	Retained   int64
	Invalid    int64
	Duplicates int64
	Conflicted int64
}

type ComparisonIssueCode string

const (
	ComparisonIssueAcquisitionFailure        ComparisonIssueCode = "acquisition_failure"
	ComparisonIssueInvalidResponse           ComparisonIssueCode = "invalid_response"
	ComparisonIssueConflictedResponseField   ComparisonIssueCode = "conflicted_response_field"
	ComparisonIssueReturnedBaseMismatch      ComparisonIssueCode = "returned_base_mismatch"
	ComparisonIssueMergeBaseMismatch         ComparisonIssueCode = "merge_base_mismatch"
	ComparisonIssueUnsupportedStatus         ComparisonIssueCode = "unsupported_status"
	ComparisonIssueInvalidComparisonCount    ComparisonIssueCode = "invalid_comparison_count"
	ComparisonIssueInconsistentCounts        ComparisonIssueCode = "inconsistent_counts"
	ComparisonIssueUnverifiedRelationship    ComparisonIssueCode = "relationship_unverified"
	ComparisonIssueMissingFiles              ComparisonIssueCode = "files_missing"
	ComparisonIssueNullFiles                 ComparisonIssueCode = "files_null"
	ComparisonIssueInvalidFiles              ComparisonIssueCode = "files_invalid"
	ComparisonIssueFilesPotentiallyTruncated ComparisonIssueCode = "files_potentially_truncated"
	ComparisonIssueOversizedFiles            ComparisonIssueCode = "files_oversized"
	ComparisonIssueInvalidFileEntry          ComparisonIssueCode = "invalid_file_entry"
	ComparisonIssueConflictedFileField       ComparisonIssueCode = "conflicted_file_field"
	ComparisonIssueDuplicateFileEntry        ComparisonIssueCode = "duplicate_file_entry"
	ComparisonIssueConflictedFileEntry       ComparisonIssueCode = "conflicted_file_entry"
	ComparisonIssueRenamePreviousPathMissing ComparisonIssueCode = "rename_previous_path_missing"
	ComparisonIssueInvalidFileField          ComparisonIssueCode = "invalid_file_field"
	ComparisonIssuePatchLimited              ComparisonIssueCode = "patch_limited"
	ComparisonIssueCanceled                  ComparisonIssueCode = "canceled"
	ComparisonIssueDeadline                  ComparisonIssueCode = "deadline_exceeded"
)

// ComparisonIssue contains only a fixed code and bounded occurrence count.
// It never retains upstream text, paths, patches, or response bodies.
type ComparisonIssue struct {
	Code  ComparisonIssueCode
	Count int64
}

type ComparisonFailureKind string

const (
	ComparisonFailureSource                 ComparisonFailureKind = "source_failure"
	ComparisonFailureInvalidIdentity        ComparisonFailureKind = "invalid_identity"
	ComparisonFailureInvalidSHA             ComparisonFailureKind = "invalid_sha"
	ComparisonFailureInvalidContext         ComparisonFailureKind = "invalid_context"
	ComparisonFailureInvalidResponse        ComparisonFailureKind = "invalid_response"
	ComparisonFailureAuthenticationMissing  ComparisonFailureKind = "authentication_missing"
	ComparisonFailureAuthenticationRejected ComparisonFailureKind = "authentication_rejected"
	ComparisonFailurePermissionDenied       ComparisonFailureKind = "permission_denied"
	ComparisonFailureNotFoundOrHidden       ComparisonFailureKind = "not_found_or_hidden"
	ComparisonFailureRateLimited            ComparisonFailureKind = "rate_limited"
	ComparisonFailureTransientTransport     ComparisonFailureKind = "transient_transport_failure"
	ComparisonFailureUnsupportedAPIVersion  ComparisonFailureKind = "api_version_unsupported"
	ComparisonFailureResourceLimit          ComparisonFailureKind = "resource_limit_exceeded"
	ComparisonFailureCanceled               ComparisonFailureKind = "canceled"
	ComparisonFailureDeadline               ComparisonFailureKind = "deadline_exceeded"
	ComparisonFailureUnsafeDestination      ComparisonFailureKind = "unsafe_destination"
	ComparisonFailureUnsafeRedirect         ComparisonFailureKind = "unsafe_redirect"
	ComparisonFailureTransportSecurity      ComparisonFailureKind = "transport_security_failure"
)

// ComparisonError is a typed, sanitized failure. It never wraps provider text.
type ComparisonError struct{ kind ComparisonFailureKind }

func NewComparisonError(kind ComparisonFailureKind) *ComparisonError {
	if !validComparisonFailureKind(kind) {
		kind = ComparisonFailureSource
	}
	return &ComparisonError{kind: kind}
}

func (err *ComparisonError) Kind() ComparisonFailureKind {
	if err == nil {
		return ""
	}
	return err.kind
}

func (err *ComparisonError) Error() string {
	if err == nil {
		return "comparison acquisition failed"
	}
	switch err.kind {
	case ComparisonFailureInvalidIdentity:
		return "comparison repository identity is invalid"
	case ComparisonFailureInvalidSHA:
		return "comparison commit identity is invalid"
	case ComparisonFailureInvalidContext:
		return "comparison acquisition context is invalid"
	case ComparisonFailureInvalidResponse:
		return "comparison response is invalid"
	case ComparisonFailureAuthenticationMissing:
		return "authentication is unavailable"
	case ComparisonFailureAuthenticationRejected:
		return "authentication was rejected"
	case ComparisonFailurePermissionDenied:
		return "the comparison operation is not permitted"
	case ComparisonFailureNotFoundOrHidden:
		return "the comparison was not found or is hidden"
	case ComparisonFailureRateLimited:
		return "the request rate limit was reached"
	case ComparisonFailureTransientTransport:
		return "the comparison request could not be completed"
	case ComparisonFailureUnsupportedAPIVersion:
		return "the API version is unsupported"
	case ComparisonFailureResourceLimit:
		return "a comparison resource limit was reached"
	case ComparisonFailureCanceled:
		return "comparison acquisition was canceled"
	case ComparisonFailureDeadline:
		return "the comparison deadline was exceeded"
	case ComparisonFailureUnsafeDestination, ComparisonFailureUnsafeRedirect:
		return "the comparison destination was rejected"
	case ComparisonFailureTransportSecurity:
		return "comparison transport security validation failed"
	default:
		return "comparison acquisition failed"
	}
}

func (err *ComparisonError) String() string   { return err.Error() }
func (err *ComparisonError) GoString() string { return err.Error() }
func (err *ComparisonError) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, err.Error())
}

func ComparisonErrorOf(err error) (*ComparisonError, bool) {
	var comparisonError *ComparisonError
	if !errors.As(err, &comparisonError) || comparisonError == nil {
		return nil, false
	}
	return comparisonError, true
}

func validComparisonFailureKind(kind ComparisonFailureKind) bool {
	switch kind {
	case ComparisonFailureSource, ComparisonFailureInvalidIdentity, ComparisonFailureInvalidSHA,
		ComparisonFailureInvalidContext, ComparisonFailureInvalidResponse,
		ComparisonFailureAuthenticationMissing, ComparisonFailureAuthenticationRejected,
		ComparisonFailurePermissionDenied, ComparisonFailureNotFoundOrHidden,
		ComparisonFailureRateLimited, ComparisonFailureTransientTransport,
		ComparisonFailureUnsupportedAPIVersion, ComparisonFailureResourceLimit,
		ComparisonFailureCanceled, ComparisonFailureDeadline, ComparisonFailureUnsafeDestination,
		ComparisonFailureUnsafeRedirect, ComparisonFailureTransportSecurity:
		return true
	default:
		return false
	}
}

// ComparisonView owns a bounded comparison result and its retained strings.
// File observations and issue slices are valid only until Release. Reads and
// Release must not be concurrent; Release is idempotent and copy-safe.
type ComparisonView interface {
	Retained() bool
	Repository() PublicRepositoryIdentity
	RequestedOriginal() domain.SHA
	RequestedHead() domain.SHA
	ReturnedBase() domain.Observation[domain.SHA]
	MergeBase() domain.Observation[domain.SHA]
	ProviderStatus() domain.Observation[ComparisonProviderStatus]
	AheadBy() domain.Observation[int64]
	BehindBy() domain.Observation[int64]
	Relationship() VerifiedRelationship
	FileListObservation() domain.Observation[ComparisonFileListPresence]
	FileListCoverage() ComparisonFileListCoverage
	Counts() ComparisonFileCounts
	Issues() []ComparisonIssue
	FileCount() int
	FileAt(index int) (ComparisonFileObservation, bool)
	Release()
}

// ComparisonSource acquires one comparison for a validated public repository
// and two immutable full commit identities. It never accepts a mutable ref or
// arbitrary endpoint. A partial view may accompany a typed error; callers must
// Release every non-nil view whether acquisition succeeds or fails.
type ComparisonSource interface {
	Compare(context.Context, PublicRepositoryIdentity, domain.SHA, domain.SHA) (ComparisonView, error)
}
