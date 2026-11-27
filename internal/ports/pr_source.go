// Package ports defines provider-neutral acquisition interfaces and values.
package ports

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

var ErrInvalidIdentity = errors.New("invalid pull request identity")

type PRState string

const (
	PRStateOpen   PRState = "open"
	PRStateClosed PRState = "closed"
	PRStateMerged PRState = "merged"
)

func (state PRState) Valid() bool {
	return state == PRStateOpen || state == PRStateClosed || state == PRStateMerged
}

type RepositoryVisibility string

const (
	VisibilityUnknown RepositoryVisibility = ""
	VisibilityPublic  RepositoryVisibility = "public"
)

// PublicRepositoryIdentity is evidence that a validated repository target
// passed the adapter's explicit public-eligibility check. Its zero value is
// invalid and cannot be used to construct a PRIdentity.
type PublicRepositoryIdentity struct {
	target           domain.Target
	visibilityPassed bool
}

func NewPublicRepositoryIdentity(target domain.Target) (PublicRepositoryIdentity, error) {
	if !target.Valid() {
		return PublicRepositoryIdentity{}, ErrInvalidIdentity
	}
	return PublicRepositoryIdentity{target: target, visibilityPassed: true}, nil
}

func (identity PublicRepositoryIdentity) Valid() bool {
	return identity.visibilityPassed && identity.target.Valid()
}

func (identity PublicRepositoryIdentity) Target() domain.Target {
	return identity.target
}

func (identity PublicRepositoryIdentity) ConfirmedPublic() bool {
	return identity.Valid()
}

func (identity PublicRepositoryIdentity) Visibility() RepositoryVisibility {
	if !identity.Valid() {
		return VisibilityUnknown
	}
	return VisibilityPublic
}

func (PublicRepositoryIdentity) String() string { return "PublicRepositoryIdentity(<validated>)" }

func (identity PublicRepositoryIdentity) GoString() string { return identity.String() }

func (identity PublicRepositoryIdentity) Format(state fmt.State, _ rune) {
	_, _ = state.Write([]byte(identity.String()))
}

// AuthorLogin distinguishes a known PR author from an unavailable author.
// The login is intentionally omitted from formatting and diagnostics.
type AuthorLogin struct {
	value string
	known bool
}

func UnknownAuthorLogin() AuthorLogin { return AuthorLogin{} }

func NewAuthorLogin(value string) (AuthorLogin, error) {
	if !validAuthorLogin(value) {
		return AuthorLogin{}, ErrInvalidIdentity
	}
	return AuthorLogin{value: value, known: true}, nil
}

func (login AuthorLogin) Value() (string, bool) {
	if !login.Valid() || !login.known {
		return "", false
	}
	return login.value, true
}

func (login AuthorLogin) Valid() bool {
	if !login.known {
		return login.value == ""
	}
	return validAuthorLogin(login.value)
}

func (AuthorLogin) String() string { return "AuthorLogin(<redacted>)" }

func (login AuthorLogin) GoString() string { return login.String() }

func (login AuthorLogin) Format(state fmt.State, _ rune) {
	_, _ = state.Write([]byte(login.String()))
}

func validAuthorLogin(value string) bool {
	if value == "" || len(value) > 4096 || !utf8.ValidString(value) {
		return false
	}
	first, _ := utf8.DecodeRuneInString(value)
	last, _ := utf8.DecodeLastRuneInString(value)
	if unicode.IsSpace(first) || unicode.IsSpace(last) {
		return false
	}
	for _, character := range value {
		if unicode.IsControl(character) || character == utf8.RuneError {
			return false
		}
	}
	return true
}

// PRObservation contains a validated PR response independent of any public
// visibility claim. Final head reads use this type; C17 must still perform its
// reserved repository visibility read before publishing output.
type PRObservation struct {
	target     domain.Target
	state      PRState
	author     AuthorLogin
	headSHA    domain.SHA
	observedAt time.Time
}

func NewPRObservation(target domain.Target, state PRState, author AuthorLogin, headSHA domain.SHA, observedAt time.Time) (PRObservation, error) {
	if !target.Valid() || !state.Valid() || !author.Valid() || !headSHA.Valid() || observedAt.IsZero() {
		return PRObservation{}, ErrInvalidIdentity
	}
	return PRObservation{
		target:     target,
		state:      state,
		author:     author,
		headSHA:    headSHA,
		observedAt: observedAt.UTC(),
	}, nil
}

func (observation PRObservation) Valid() bool {
	return observation.target.Valid() && observation.state.Valid() && observation.author.Valid() &&
		observation.headSHA.Valid() && !observation.observedAt.IsZero()
}

func (observation PRObservation) Target() domain.Target { return observation.target }

func (observation PRObservation) State() PRState { return observation.state }

func (observation PRObservation) Author() AuthorLogin { return observation.author }

func (observation PRObservation) HeadSHA() domain.SHA { return observation.headSHA }

func (observation PRObservation) ObservedAt() time.Time { return observation.observedAt }

func (observation PRObservation) SourceURL() string {
	if !observation.Valid() {
		return ""
	}
	return canonicalPRURL(observation.target)
}

func (PRObservation) String() string { return "PRObservation(<validated>)" }

func (observation PRObservation) GoString() string { return observation.String() }

func (observation PRObservation) Format(state fmt.State, _ rune) {
	_, _ = state.Write([]byte(observation.String()))
}

// PRIdentity joins a validated PR observation to the public repository
// observation required by FR-03. The zero value is invalid.
type PRIdentity struct {
	repository  PublicRepositoryIdentity
	observation PRObservation
}

func NewPRIdentity(repository PublicRepositoryIdentity, observation PRObservation) (PRIdentity, error) {
	if !repository.Valid() || !observation.Valid() ||
		!repository.target.SameRepository(observation.target) ||
		repository.target.PRNumber() != observation.target.PRNumber() {
		return PRIdentity{}, ErrInvalidIdentity
	}
	return PRIdentity{repository: repository, observation: observation}, nil
}

func (identity PRIdentity) Valid() bool {
	return identity.repository.Valid() && identity.observation.Valid() &&
		identity.repository.target.SameRepository(identity.observation.target) &&
		identity.repository.target.PRNumber() == identity.observation.target.PRNumber()
}

func (identity PRIdentity) Target() domain.Target {
	if !identity.Valid() {
		return domain.Target{}
	}
	return identity.repository.target
}

func (identity PRIdentity) Visibility() RepositoryVisibility {
	if !identity.Valid() {
		return VisibilityUnknown
	}
	return VisibilityPublic
}

func (identity PRIdentity) SourceURL() string {
	if !identity.Valid() {
		return ""
	}
	return canonicalPRURL(identity.repository.target)
}

func (identity PRIdentity) State() PRState {
	if !identity.Valid() {
		return ""
	}
	return identity.observation.state
}

func (identity PRIdentity) Author() AuthorLogin {
	if !identity.Valid() {
		return UnknownAuthorLogin()
	}
	return identity.observation.author
}

func (identity PRIdentity) HeadSHA() domain.SHA {
	if !identity.Valid() {
		return domain.SHA{}
	}
	return identity.observation.headSHA
}

func (identity PRIdentity) ObservedAt() time.Time {
	if !identity.Valid() {
		return time.Time{}
	}
	return identity.observation.observedAt
}

func (PRIdentity) String() string { return "PRIdentity(<validated>)" }

func (identity PRIdentity) GoString() string { return identity.String() }

func (identity PRIdentity) Format(state fmt.State, _ rune) {
	_, _ = state.Write([]byte(identity.String()))
}

func canonicalPRURL(target domain.Target) string {
	return "https://github.com/" + target.Owner() + "/" + target.Repository() + "/pull/" +
		strconv.FormatInt(int64(target.PRNumber()), 10)
}

// PRSource provides the initial public-gated PR identity operation.
type PRSource interface {
	GetPR(context.Context, domain.Target) (PRIdentity, error)
}

// PRFinalSource contains the two explicit C06-reserved reads needed by C17.
// Final PR metadata does not itself assert public visibility.
type PRFinalSource interface {
	GetFinalPR(context.Context, domain.Target) (PRObservation, error)
	GetFinalRepository(context.Context, domain.Target) (PublicRepositoryIdentity, error)
}

type AcquisitionFailureKind string

const (
	FailureInvalidTarget          AcquisitionFailureKind = "invalid_target"
	FailureInvalidContext         AcquisitionFailureKind = "invalid_context"
	FailurePrivateRepository      AcquisitionFailureKind = "private_repository"
	FailureUnknownVisibility      AcquisitionFailureKind = "unknown_visibility"
	FailureRepositoryIdentity     AcquisitionFailureKind = "repository_identity"
	FailurePullRequestIdentity    AcquisitionFailureKind = "pull_request_identity"
	FailureInvalidResponse        AcquisitionFailureKind = "invalid_response"
	FailureAuthenticationMissing  AcquisitionFailureKind = "authentication_missing"
	FailureAuthenticationRejected AcquisitionFailureKind = "authentication_rejected"
	FailurePermissionDenied       AcquisitionFailureKind = "permission_denied"
	FailureNotFoundOrHidden       AcquisitionFailureKind = "not_found_or_hidden"
	FailureRateLimited            AcquisitionFailureKind = "rate_limited"
	FailureTransientTransport     AcquisitionFailureKind = "transient_transport_failure"
	FailureUnsupportedAPIVersion  AcquisitionFailureKind = "api_version_unsupported"
	FailureResourceLimit          AcquisitionFailureKind = "resource_limit_exceeded"
	FailureCanceled               AcquisitionFailureKind = "canceled"
	FailureDeadline               AcquisitionFailureKind = "deadline_exceeded"
	FailureUnsafeDestination      AcquisitionFailureKind = "unsafe_destination"
	FailureUnsafeRedirect         AcquisitionFailureKind = "unsafe_redirect"
	FailureTransportSecurity      AcquisitionFailureKind = "transport_security_failure"
	FailureSource                 AcquisitionFailureKind = "source_failure"
)

// AcquisitionError carries only a provider-neutral failure category. It
// intentionally does not wrap transport errors or retain upstream text.
type AcquisitionError struct {
	kind AcquisitionFailureKind
}

func NewAcquisitionError(kind AcquisitionFailureKind) *AcquisitionError {
	if !validFailureKind(kind) {
		kind = FailureSource
	}
	return &AcquisitionError{kind: kind}
}

func (err *AcquisitionError) Kind() AcquisitionFailureKind {
	if err == nil {
		return ""
	}
	return err.kind
}

func (err *AcquisitionError) Error() string {
	if err == nil {
		return "PR acquisition failed"
	}
	switch err.kind {
	case FailureInvalidTarget:
		return "PR target is invalid"
	case FailureInvalidContext:
		return "PR acquisition context is invalid"
	case FailurePrivateRepository:
		return "repository is not eligible for public acquisition"
	case FailureUnknownVisibility:
		return "public repository eligibility could not be confirmed"
	case FailureRepositoryIdentity:
		return "repository identity could not be validated"
	case FailurePullRequestIdentity:
		return "pull request identity could not be validated"
	case FailureInvalidResponse:
		return "upstream response is invalid"
	case FailureAuthenticationMissing:
		return "authentication is unavailable"
	case FailureAuthenticationRejected:
		return "authentication was rejected"
	case FailurePermissionDenied:
		return "the requested operation is not permitted"
	case FailureNotFoundOrHidden:
		return "the requested resource was not found or is hidden"
	case FailureRateLimited:
		return "the request rate limit was reached"
	case FailureTransientTransport:
		return "the request could not be completed"
	case FailureUnsupportedAPIVersion:
		return "the API version is unsupported"
	case FailureResourceLimit:
		return "an acquisition resource limit was reached"
	case FailureCanceled:
		return "PR acquisition was canceled"
	case FailureDeadline:
		return "PR acquisition deadline was exceeded"
	case FailureUnsafeDestination, FailureUnsafeRedirect:
		return "the request destination was rejected"
	case FailureTransportSecurity:
		return "transport security validation failed"
	default:
		return "PR acquisition failed"
	}
}

func (err *AcquisitionError) String() string { return err.Error() }

func (err *AcquisitionError) GoString() string { return err.Error() }

func (err *AcquisitionError) Format(state fmt.State, _ rune) {
	_, _ = state.Write([]byte(err.Error()))
}

func FailureKindOf(err error) (AcquisitionFailureKind, bool) {
	var acquisitionError *AcquisitionError
	if !errors.As(err, &acquisitionError) || acquisitionError == nil {
		return "", false
	}
	return acquisitionError.kind, true
}

func validFailureKind(kind AcquisitionFailureKind) bool {
	switch kind {
	case FailureInvalidTarget, FailureInvalidContext, FailurePrivateRepository, FailureUnknownVisibility,
		FailureRepositoryIdentity, FailurePullRequestIdentity, FailureInvalidResponse,
		FailureAuthenticationMissing, FailureAuthenticationRejected, FailurePermissionDenied,
		FailureNotFoundOrHidden, FailureRateLimited, FailureTransientTransport,
		FailureUnsupportedAPIVersion, FailureResourceLimit, FailureCanceled, FailureDeadline,
		FailureUnsafeDestination, FailureUnsafeRedirect, FailureTransportSecurity, FailureSource:
		return true
	default:
		return false
	}
}
