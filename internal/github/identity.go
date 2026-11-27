package github

import (
	"context"
	"errors"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

// IdentitySource adapts the bounded C06 metadata operations to the
// provider-neutral C07 PR identity port.
type IdentitySource struct {
	client *Client
	now    func() time.Time
}

func NewIdentitySource(client *Client) (*IdentitySource, error) {
	return NewIdentitySourceWithClock(client, time.Now)
}

// NewIdentitySourceWithClock provides a narrow observation-time seam for
// deterministic tests and controlled composition.
func NewIdentitySourceWithClock(client *Client, now func() time.Time) (*IdentitySource, error) {
	if client == nil || now == nil {
		return nil, ports.NewAcquisitionError(ports.FailureSource)
	}
	return &IdentitySource{client: client, now: now}, nil
}

var (
	_ ports.PRSource      = (*IdentitySource)(nil)
	_ ports.PRFinalSource = (*IdentitySource)(nil)
)

// GetPR confirms public repository eligibility before requesting PR metadata.
// The repository payload is released before the canonical-target PR read.
func (source *IdentitySource) GetPR(ctx context.Context, requested domain.Target) (ports.PRIdentity, error) {
	if !requested.Valid() {
		return ports.PRIdentity{}, ports.NewAcquisitionError(ports.FailureInvalidTarget)
	}
	if err := acquisitionContextError(ctx); err != nil {
		return ports.PRIdentity{}, err
	}
	if source == nil || source.client == nil || source.now == nil {
		return ports.PRIdentity{}, ports.NewAcquisitionError(ports.FailureSource)
	}

	repository, err := source.getInitialRepository(ctx, requested)
	if err != nil {
		return ports.PRIdentity{}, err
	}
	if err := acquisitionContextError(ctx); err != nil {
		return ports.PRIdentity{}, err
	}

	observation, err := source.getPullRequest(ctx, repository.Target(), false)
	if err != nil {
		return ports.PRIdentity{}, err
	}
	identity, err := ports.NewPRIdentity(repository, observation)
	if err != nil {
		return ports.PRIdentity{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	return identity, nil
}

// GetFinalPR performs only C06's reserved final PR read. It returns validated
// PR metadata without asserting that visibility remains public. An explicit
// nonpublic base observation is a privacy failure and must be fatal to future
// C17 orchestration, not downgraded to an ordinary head inconsistency. A
// successful PR observation does not replace GetFinalRepository; the reads
// do not imply an atomic visibility or head-state snapshot.
func (source *IdentitySource) GetFinalPR(ctx context.Context, target domain.Target) (ports.PRObservation, error) {
	if !target.Valid() {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureInvalidTarget)
	}
	if err := acquisitionContextError(ctx); err != nil {
		return ports.PRObservation{}, err
	}
	if source == nil || source.client == nil || source.now == nil {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureSource)
	}
	return source.getPullRequest(ctx, target, true)
}

// GetFinalRepository performs only C06's reserved repository read and
// re-applies the initial public identity and visibility validation rules.
func (source *IdentitySource) GetFinalRepository(ctx context.Context, target domain.Target) (ports.PublicRepositoryIdentity, error) {
	if !target.Valid() {
		return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailureInvalidTarget)
	}
	if err := acquisitionContextError(ctx); err != nil {
		return ports.PublicRepositoryIdentity{}, err
	}
	if source == nil || source.client == nil {
		return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailureSource)
	}
	response, err := source.client.FinalRepository(ctx, target)
	if err != nil {
		return ports.PublicRepositoryIdentity{}, translateTransportError(err)
	}
	identity, err := decodeRepositoryResponse(response, target)
	if err != nil {
		return ports.PublicRepositoryIdentity{}, err
	}
	if err := acquisitionContextError(ctx); err != nil {
		return ports.PublicRepositoryIdentity{}, err
	}
	return identity, nil
}

func (source *IdentitySource) getInitialRepository(ctx context.Context, requested domain.Target) (ports.PublicRepositoryIdentity, error) {
	response, err := source.client.GetRepository(ctx, requested)
	if err != nil {
		return ports.PublicRepositoryIdentity{}, translateTransportError(err)
	}
	return decodeRepositoryResponse(response, requested)
}

func (source *IdentitySource) getPullRequest(ctx context.Context, target domain.Target, finalization bool) (ports.PRObservation, error) {
	var response Response
	var err error
	if finalization {
		response, err = source.client.FinalPullRequest(ctx, target)
	} else {
		response, err = source.client.GetPullRequest(ctx, target)
	}
	if err != nil {
		return ports.PRObservation{}, translateTransportError(err)
	}
	if response.Payload == nil {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureInvalidResponse)
	}
	defer response.Payload.Release()
	observation, decodeErr := decodePRResponse(response.Payload.Bytes(), target, source.now)
	if decodeErr != nil {
		return ports.PRObservation{}, decodeErr
	}
	if err := acquisitionContextError(ctx); err != nil {
		return ports.PRObservation{}, err
	}
	return observation, nil
}

func decodeRepositoryResponse(response Response, requested domain.Target) (ports.PublicRepositoryIdentity, error) {
	if response.Payload == nil {
		return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailureInvalidResponse)
	}
	defer response.Payload.Release()
	return decodeRepositoryMetadata(response.Payload.Bytes(), requested)
}

func acquisitionContextError(ctx context.Context) error {
	if ctx == nil {
		return ports.NewAcquisitionError(ports.FailureInvalidContext)
	}
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return ports.NewAcquisitionError(ports.FailureCanceled)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return ports.NewAcquisitionError(ports.FailureDeadline)
	default:
		return nil
	}
}

func translateTransportError(err error) error {
	var transport *TransportError
	if !errors.As(err, &transport) || transport == nil {
		return ports.NewAcquisitionError(ports.FailureSource)
	}
	switch transport.Class() {
	case ErrorInvalidInput:
		return ports.NewAcquisitionError(ports.FailureInvalidTarget)
	case ErrorAuthenticationMissing:
		return ports.NewAcquisitionError(ports.FailureAuthenticationMissing)
	case ErrorAuthenticationRejected:
		return ports.NewAcquisitionError(ports.FailureAuthenticationRejected)
	case ErrorPermissionDenied:
		return ports.NewAcquisitionError(ports.FailurePermissionDenied)
	case ErrorNotFoundOrHidden:
		return ports.NewAcquisitionError(ports.FailureNotFoundOrHidden)
	case ErrorRateLimited:
		return ports.NewAcquisitionError(ports.FailureRateLimited)
	case ErrorTransientTransport:
		return ports.NewAcquisitionError(ports.FailureTransientTransport)
	case ErrorUnsupportedAPIVersion:
		return ports.NewAcquisitionError(ports.FailureUnsupportedAPIVersion)
	case ErrorInvalidResponse:
		return ports.NewAcquisitionError(ports.FailureInvalidResponse)
	case ErrorResourceLimit:
		return ports.NewAcquisitionError(ports.FailureResourceLimit)
	case ErrorCanceled:
		return ports.NewAcquisitionError(ports.FailureCanceled)
	case ErrorDeadline:
		return ports.NewAcquisitionError(ports.FailureDeadline)
	case ErrorUnsafeDestination:
		return ports.NewAcquisitionError(ports.FailureUnsafeDestination)
	case ErrorUnsafeRedirect:
		return ports.NewAcquisitionError(ports.FailureUnsafeRedirect)
	case ErrorTransportSecurity:
		return ports.NewAcquisitionError(ports.FailureTransportSecurity)
	default:
		return ports.NewAcquisitionError(ports.FailureSource)
	}
}
