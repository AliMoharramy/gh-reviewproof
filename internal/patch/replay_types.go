package patch

import (
	"fmt"
	"io"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

// EndpointAvailability distinguishes a verified empty file from unavailable
// content. The zero value is unavailable.
type EndpointAvailability uint8

const (
	EndpointUnavailable EndpointAvailability = iota
	EndpointAvailable
)

// EndpointEligibility records whether C12 admitted an endpoint for supported
// text replay. EndpointEligible asserts that the caller already established
// immutable repository, commit, path, and provider provenance. C14 validates
// only the borrowed bytes; it does not prove those identities or authenticity.
// Unsupported states are never promoted by this package.
type EndpointEligibility uint8

const (
	EndpointEligibilityUnknown EndpointEligibility = iota
	EndpointEligible
	EndpointUnsupportedEncoding
	EndpointUnsupportedFileType
	EndpointLFSAmbiguous
	EndpointIdentityConflict
)

// EndpointInput borrows endpoint bytes for one Verify call. When availability
// is EndpointAvailable and eligibility is EndpointEligible, nil and non-nil
// zero-length content both represent a verified empty file; nil bytes alone
// never establish availability or eligibility. The bytes must still
// correspond to the independently verified acquisition evidence at the time
// of Verify. Callers must not mutate borrowed bytes before or during
// verification in a way that invalidates that provenance.
type EndpointInput struct {
	availability EndpointAvailability
	eligibility  EndpointEligibility
	content      []byte
}

// NewEndpointInput constructs an endpoint observation without copying content.
func NewEndpointInput(availability EndpointAvailability, eligibility EndpointEligibility, content []byte) EndpointInput {
	return EndpointInput{availability: availability, eligibility: eligibility, content: content}
}

func (EndpointInput) String() string   { return "EndpointInput(<content omitted>)" }
func (EndpointInput) GoString() string { return "EndpointInput(<content omitted>)" }
func (EndpointInput) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "EndpointInput(<content omitted>)")
}

// PatchInputState describes the selected patch observation. A selected empty
// patch remains distinct from a missing or unavailable patch.
type PatchInputState uint8

const (
	PatchStateUnknown PatchInputState = iota
	PatchSelected
	PatchMissing
	PatchUnavailable
	PatchUnsupported
	PatchConflicted
	PatchLimited
)

// PatchInput borrows selected patch bytes for one Verify call. The accepted
// parser takes its own single bounded copy when the patch is parsed.
type PatchInput struct {
	state PatchInputState
	data  []byte
}

// NewPatchInput constructs a selected-patch observation without copying data.
func NewPatchInput(state PatchInputState, data []byte) PatchInput {
	return PatchInput{state: state, data: data}
}

func (PatchInput) String() string   { return "PatchInput(<patch omitted>)" }
func (PatchInput) GoString() string { return "PatchInput(<patch omitted>)" }
func (PatchInput) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "PatchInput(<patch omitted>)")
}

// MetadataField identifies which provider total was unavailable or invalid.
type MetadataField uint8

const (
	MetadataFieldUnknown MetadataField = iota
	MetadataAdditions
	MetadataDeletions
	MetadataChanges
)

// VerificationInput contains the independent endpoint observations and the
// selected patch metadata needed for pure replay.
type VerificationInput struct {
	Old       EndpointInput
	Head      EndpointInput
	Patch     PatchInput
	Additions domain.Observation[int64]
	Deletions domain.Observation[int64]
	Changes   domain.Observation[int64]
}

func (VerificationInput) String() string   { return "VerificationInput(<source content omitted>)" }
func (VerificationInput) GoString() string { return "VerificationInput(<source content omitted>)" }
func (VerificationInput) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "VerificationInput(<source content omitted>)")
}

// VerificationFailure is an internal, sanitized verifier diagnostic. It does
// not expand the report's approved reason vocabulary.
type VerificationFailure string

const (
	VerifyFailureInvalidContext      VerificationFailure = "invalid_context"
	VerifyFailureCanceled            VerificationFailure = "canceled"
	VerifyFailureDeadline            VerificationFailure = "deadline"
	VerifyFailureResourceLimit       VerificationFailure = "resource_limit"
	VerifyFailureBaselineUnavailable VerificationFailure = "baseline_unavailable"
	VerifyFailureUnsupportedEncoding VerificationFailure = "unsupported_encoding"
	VerifyFailureUnsupportedFileType VerificationFailure = "unsupported_file_type"
	VerifyFailureIdentityConflict    VerificationFailure = "identity_conflict"
	VerifyFailurePatchMissing        VerificationFailure = "patch_missing"
	VerifyFailurePatchUnavailable    VerificationFailure = "patch_unavailable"
	VerifyFailurePatchUnsupported    VerificationFailure = "patch_unsupported"
	VerifyFailurePatchConflicted     VerificationFailure = "patch_conflicted"
	VerifyFailurePatchMismatch       VerificationFailure = "patch_mismatch"
	VerifyFailureInvalidResponse     VerificationFailure = "invalid_response"
	VerifyFailureInvalidMetadata     VerificationFailure = "invalid_metadata"
	VerifyFailureMetadataUnavailable VerificationFailure = "metadata_unavailable"
)

// VerificationError stores only fixed diagnostic categories and observation
// states. It never retains endpoint, patch, or provider text.
type VerificationError struct {
	kind             VerificationFailure
	metadataField    MetadataField
	observationState domain.ObservationState
}

func (err *VerificationError) Kind() VerificationFailure {
	if err == nil {
		return ""
	}
	return err.kind
}

func (err *VerificationError) MetadataField() MetadataField {
	if err == nil {
		return MetadataFieldUnknown
	}
	return err.metadataField
}

func (err *VerificationError) ObservationState() domain.ObservationState {
	if err == nil {
		return domain.ObservationUnknown
	}
	return err.observationState
}

func (err *VerificationError) Error() string {
	if err == nil {
		return "patch verification failed"
	}
	switch err.kind {
	case VerifyFailureInvalidContext:
		return "patch verification context is invalid"
	case VerifyFailureCanceled:
		return "patch verification was canceled"
	case VerifyFailureDeadline:
		return "patch verification exceeded its deadline"
	case VerifyFailureResourceLimit:
		return "patch verification resource limit was reached"
	case VerifyFailureBaselineUnavailable:
		return "immutable endpoint evidence is unavailable"
	case VerifyFailureUnsupportedEncoding:
		return "endpoint text encoding is unsupported"
	case VerifyFailureUnsupportedFileType:
		return "endpoint file type is unsupported"
	case VerifyFailureIdentityConflict:
		return "endpoint or patch evidence conflicts"
	case VerifyFailurePatchMissing:
		return "selected patch is missing"
	case VerifyFailurePatchUnavailable:
		return "selected patch is unavailable"
	case VerifyFailurePatchUnsupported:
		return "selected patch format is unsupported"
	case VerifyFailurePatchConflicted:
		return "selected patch evidence conflicts"
	case VerifyFailurePatchMismatch:
		return "selected patch does not match endpoint content"
	case VerifyFailureInvalidMetadata:
		return "comparison metadata is invalid"
	case VerifyFailureMetadataUnavailable:
		return "comparison metadata is unavailable"
	default:
		return "patch verification response is invalid"
	}
}

func (err *VerificationError) String() string   { return err.Error() }
func (err *VerificationError) GoString() string { return err.Error() }
func (err *VerificationError) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, err.Error())
}
