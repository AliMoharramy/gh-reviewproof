package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const (
	maximumDecodedFileBytes      = int64(1 << 20)
	maximumTreeTraversalSegments = 256
	maximumTreeEntries           = 100_000
	maximumJSONObjectFields      = 128
	maximumTreeEntryFields       = 32
	maximumBlobLimitations       = 8
	blobViewMetadataBytes        = int64(128 << 10)
)

// BlobAdapter acquires one immutable Git file version through C06's fixed
// commit, tree, and contents routes. It cannot select a host or endpoint.
type BlobAdapter struct{ client *Client }

func NewBlobAdapter(client *Client) (*BlobAdapter, error) {
	if client == nil || client.budget == nil {
		return nil, ports.NewBlobError(ports.BlobFailureSource)
	}
	return &BlobAdapter{client: client}, nil
}

var _ ports.BlobSource = (*BlobAdapter)(nil)
var _ ports.FileVersion = (*githubFileVersion)(nil)

// ReadFile verifies the commit identity, walks each path segment through
// non-recursive trees, and only fetches content for a regular blob entry.
func (adapter *BlobAdapter) ReadFile(
	ctx context.Context,
	repository ports.PublicRepositoryIdentity,
	commit domain.SHA,
	path domain.RepoPath,
) (ports.FileVersion, error) {
	if adapter == nil || adapter.client == nil || adapter.client.budget == nil {
		return nil, ports.NewBlobError(ports.BlobFailureSource)
	}
	if ctx == nil {
		return nil, ports.NewBlobError(ports.BlobFailureInvalidContext)
	}
	if !repository.Valid() || repository.Visibility() != ports.VisibilityPublic ||
		!commit.Valid() || !path.Valid() {
		return nil, ports.NewBlobError(ports.BlobFailureInvalidInput)
	}
	if len(path.String()) > maxRouteURLBytes {
		return nil, ports.NewBlobError(ports.BlobFailureResourceLimit)
	}
	segments := strings.Split(path.String(), "/")
	if len(segments) > maximumTreeTraversalSegments {
		return nil, ports.NewBlobError(ports.BlobFailureResourceLimit)
	}
	if kind := blobContextFailure(ctx.Err()); kind != "" {
		return nil, ports.NewBlobError(kind)
	}

	lease, err := adapter.client.budget.RetainedPayloads().Reserve(blobViewMetadataBytes)
	if err != nil {
		return nil, ports.NewBlobError(ports.BlobFailureResourceLimit)
	}
	view := &githubFileVersion{
		repository: repository,
		commit:     commit,
		path:       path,
		lease:      lease,
		provenance: ports.BlobProvenance{Provider: ports.BlobProviderGitHub},
	}

	view.provenance.CommitSource = ports.BlobEndpointGitCommit
	commitResponse, err := adapter.client.GetCommit(ctx, repository.Target(), commit)
	if err != nil {
		return failBlobView(view, blobTransportFailure(err))
	}
	commitResult, failure := decodeBlobResponse(ctx, view, commitResponse, OperationCommit,
		func(ctx context.Context, data []byte) (decodedCommitObject, ports.BlobFailureKind) {
			return decodeCommitObject(ctx, data, commit)
		})
	view.returnedCommitSHA = commitResult.returnedSHA
	view.rootTreeSHA = commitResult.rootTreeSHA
	if failure != "" {
		return failBlobView(view, failure)
	}

	currentTreeSHA := commitResult.rootTreeSHA.Value
	visited := make(map[domain.SHA]struct{}, len(segments))
	for index, segment := range segments {
		if kind := blobContextFailure(ctx.Err()); kind != "" {
			return failBlobView(view, kind)
		}
		if _, repeated := visited[currentTreeSHA]; repeated {
			return failBlobView(view, ports.BlobFailureTreeIdentityConflict)
		}
		visited[currentTreeSHA] = struct{}{}

		view.provenance.TreeSource = ports.BlobEndpointGitTree
		response, err := adapter.client.GetTree(ctx, repository.Target(), currentTreeSHA)
		if err != nil {
			return failBlobView(view, blobTransportFailure(err))
		}
		decodedTree, failure := decodeBlobResponse(ctx, view, response, OperationTree,
			func(ctx context.Context, data []byte) (decodedTreeObject, ports.BlobFailureKind) {
				return decodeTreeObjectWithLease(ctx, data, currentTreeSHA, segment, view.lease)
			})
		view.traversals = append(view.traversals, decodedTree.observation)
		if index == len(segments)-1 {
			view.terminalEntry = decodedTree.observation.Entry
		}
		if failure != "" {
			return failBlobView(view, failure)
		}
		if decodedTree.observation.Entry.State == domain.ObservationMissing {
			view.identityState = ports.FileIdentityPathAbsent
			if index == len(segments)-1 {
				view.terminalEntry = domain.MissingObservation[ports.FileTreeEntry]()
			} else {
				view.terminalEntry = domain.UnknownObservation[ports.FileTreeEntry]()
			}
			return failBlobView(view, ports.BlobFailurePathAbsent)
		}
		if !decodedTree.observation.Entry.Known() {
			return failBlobView(view, ports.BlobFailureInvalidMetadata)
		}

		entry := decodedTree.observation.Entry.Value
		if index < len(segments)-1 {
			if entry.Mode != ports.GitFileModeTree || entry.Type != ports.GitObjectTypeTree {
				view.identityState = ports.FileIdentityUnsupportedObject
				return failBlobView(view, ports.BlobFailureUnsupportedObjectType)
			}
			currentTreeSHA = entry.ObjectSHA
			continue
		}

		if (entry.Mode != ports.GitFileModeRegular && entry.Mode != ports.GitFileModeExecutable) ||
			entry.Type != ports.GitObjectTypeBlob {
			view.identityState = ports.FileIdentityUnsupportedObject
			return failBlobView(view, ports.BlobFailureUnsupportedObjectType)
		}
		view.identityState = ports.FileIdentityRegularFile
		view.expectedBlobSHA = domain.KnownObservation(entry.ObjectSHA)

		if kind := blobContextFailure(ctx.Err()); kind != "" {
			return failBlobView(view, kind)
		}
		view.provenance.ContentSource = ports.BlobEndpointRepositoryContents
		contentsResponse, err := adapter.client.GetContents(ctx, repository.Target(), path, commit)
		if err != nil {
			return failBlobView(view, blobTransportFailure(err))
		}
		_, failure = decodeBlobResponse(ctx, view, contentsResponse, OperationContents,
			func(ctx context.Context, data []byte) (struct{}, ports.BlobFailureKind) {
				return struct{}{}, decodeAndVerifyContents(ctx, data, view)
			})
		if failure != "" {
			return failBlobView(view, failure)
		}
		return view, nil
	}
	return failBlobView(view, ports.BlobFailureSource)
}

func decodeBlobResponse[T any](
	ctx context.Context,
	view *githubFileVersion,
	response Response,
	operation Operation,
	decode func(context.Context, []byte) (T, ports.BlobFailureKind),
) (result T, failure ports.BlobFailureKind) {
	var zero T
	if response.Payload != nil {
		defer response.Payload.Release()
	}
	if response.Operation != operation || response.StatusCode != 200 || response.Payload == nil {
		return zero, ports.BlobFailureInvalidMetadata
	}
	data := response.Payload.Bytes()
	if int64(len(data)) > maxResponsePayloadBytes {
		return zero, ports.BlobFailureResourceLimit
	}
	if kind := blobContextFailure(ctx.Err()); kind != "" {
		return zero, kind
	}
	workspace, ok := blobParseWorkspace(int64(len(data)))
	if !ok {
		return zero, ports.BlobFailureResourceLimit
	}
	if err := view.lease.Grow(workspace); err != nil {
		return zero, ports.BlobFailureResourceLimit
	}
	result, failure = decode(ctx, data)
	if err := view.lease.shrink(workspace); err != nil {
		return zero, ports.BlobFailureResourceLimit
	}
	if kind := blobContextFailure(ctx.Err()); kind != "" {
		return zero, kind
	}
	return result, failure
}

func blobParseWorkspace(payloadBytes int64) (int64, bool) {
	if payloadBytes < 0 || payloadBytes > int64(^uint64(0)>>1)/2 {
		return 0, false
	}
	return payloadBytes * 2, true
}

func blobContextFailure(err error) ports.BlobFailureKind {
	switch {
	case errors.Is(err, context.Canceled):
		return ports.BlobFailureCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return ports.BlobFailureDeadline
	default:
		return ""
	}
}

func blobTransportFailure(err error) ports.BlobFailureKind {
	var transport *TransportError
	if !errors.As(err, &transport) || transport == nil {
		return ports.BlobFailureTransport
	}
	switch transport.Class() {
	case ErrorInvalidInput:
		return ports.BlobFailureInvalidInput
	case ErrorAuthenticationMissing:
		return ports.BlobFailureAuthenticationMissing
	case ErrorAuthenticationRejected:
		return ports.BlobFailureAuthenticationRejected
	case ErrorPermissionDenied:
		return ports.BlobFailurePermissionDenied
	case ErrorNotFoundOrHidden:
		return ports.BlobFailureNotFoundOrHidden
	case ErrorRateLimited:
		return ports.BlobFailureRateLimited
	case ErrorTransientTransport:
		return ports.BlobFailureTransport
	case ErrorUnsupportedAPIVersion:
		return ports.BlobFailureUnsupportedAPIVersion
	case ErrorResourceLimit:
		return ports.BlobFailureResourceLimit
	case ErrorCanceled:
		return ports.BlobFailureCanceled
	case ErrorDeadline:
		return ports.BlobFailureDeadline
	case ErrorUnsafeDestination:
		return ports.BlobFailureUnsafeDestination
	case ErrorUnsafeRedirect:
		return ports.BlobFailureUnsafeRedirect
	case ErrorTransportSecurity:
		return ports.BlobFailureTransportSecurity
	case ErrorInvalidResponse:
		return ports.BlobFailureInvalidMetadata
	default:
		return ports.BlobFailureTransport
	}
}

func failBlobView(view *githubFileVersion, kind ports.BlobFailureKind) (ports.FileVersion, error) {
	if kind == "" {
		kind = ports.BlobFailureSource
	}
	view.addLimitation(kind)
	return view, ports.NewBlobError(kind)
}

type githubFileVersion struct {
	mu sync.RWMutex

	repository        ports.PublicRepositoryIdentity
	commit            domain.SHA
	path              domain.RepoPath
	identityState     ports.FileIdentityState
	returnedCommitSHA domain.Observation[domain.SHA]
	rootTreeSHA       domain.Observation[domain.SHA]
	traversals        []ports.FileTreeTraversalObservation
	terminalEntry     domain.Observation[ports.FileTreeEntry]
	expectedBlobSHA   domain.Observation[domain.SHA]
	returnedBlobSHA   domain.Observation[domain.SHA]
	verifiedBlobSHA   domain.Observation[domain.SHA]
	reportedSize      domain.Observation[int64]
	decodedSize       domain.Observation[int64]
	contentState      ports.FileContentState
	lineCount         domain.Observation[int64]
	trailingNewline   domain.Observation[bool]
	limitations       []ports.BlobFailureKind
	provenance        ports.BlobProvenance
	content           []byte
	lease             *PayloadLease
	released          bool
}

func (view *githubFileVersion) addLimitation(kind ports.BlobFailureKind) {
	if view == nil || kind == "" {
		return
	}
	view.mu.Lock()
	defer view.mu.Unlock()
	if view.released {
		return
	}
	for _, current := range view.limitations {
		if current == kind {
			return
		}
	}
	if len(view.limitations) < maximumBlobLimitations {
		view.limitations = append(view.limitations, kind)
	}
}

func (view *githubFileVersion) Retained() bool {
	if view == nil {
		return false
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	return !view.released
}

func (view *githubFileVersion) Repository() ports.PublicRepositoryIdentity {
	if view == nil {
		return ports.PublicRepositoryIdentity{}
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return ports.PublicRepositoryIdentity{}
	}
	return view.repository
}

func (view *githubFileVersion) RequestedCommit() domain.SHA {
	if view == nil {
		return domain.SHA{}
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return domain.SHA{}
	}
	return view.commit
}

func (view *githubFileVersion) RequestedPath() domain.RepoPath {
	if view == nil {
		return domain.RepoPath{}
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return domain.RepoPath{}
	}
	return view.path
}

func (view *githubFileVersion) IdentityState() ports.FileIdentityState {
	if view == nil {
		return ports.FileIdentityUnavailable
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return ports.FileIdentityUnavailable
	}
	return view.identityState
}

func (view *githubFileVersion) ReturnedCommitSHA() domain.Observation[domain.SHA] {
	if view == nil {
		return domain.UnknownObservation[domain.SHA]()
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return domain.UnknownObservation[domain.SHA]()
	}
	return view.returnedCommitSHA
}

func (view *githubFileVersion) RootTreeSHA() domain.Observation[domain.SHA] {
	if view == nil {
		return domain.UnknownObservation[domain.SHA]()
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return domain.UnknownObservation[domain.SHA]()
	}
	return view.rootTreeSHA
}

func (view *githubFileVersion) TraversalCount() int {
	if view == nil {
		return 0
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return 0
	}
	return len(view.traversals)
}

func (view *githubFileVersion) TraversalAt(index int) (ports.FileTreeTraversalObservation, bool) {
	if view == nil {
		return ports.FileTreeTraversalObservation{}, false
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released || index < 0 || index >= len(view.traversals) {
		return ports.FileTreeTraversalObservation{}, false
	}
	return view.traversals[index], true
}

func (view *githubFileVersion) TerminalEntry() domain.Observation[ports.FileTreeEntry] {
	if view == nil {
		return domain.UnknownObservation[ports.FileTreeEntry]()
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return domain.UnknownObservation[ports.FileTreeEntry]()
	}
	return view.terminalEntry
}

func (view *githubFileVersion) ExpectedBlobSHA() domain.Observation[domain.SHA] {
	if view == nil {
		return domain.UnknownObservation[domain.SHA]()
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return domain.UnknownObservation[domain.SHA]()
	}
	return view.expectedBlobSHA
}

func (view *githubFileVersion) ReturnedBlobSHA() domain.Observation[domain.SHA] {
	if view == nil {
		return domain.UnknownObservation[domain.SHA]()
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return domain.UnknownObservation[domain.SHA]()
	}
	return view.returnedBlobSHA
}

func (view *githubFileVersion) VerifiedBlobSHA() domain.Observation[domain.SHA] {
	if view == nil {
		return domain.UnknownObservation[domain.SHA]()
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return domain.UnknownObservation[domain.SHA]()
	}
	return view.verifiedBlobSHA
}

func (view *githubFileVersion) ReportedSize() domain.Observation[int64] {
	if view == nil {
		return domain.UnknownObservation[int64]()
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return domain.UnknownObservation[int64]()
	}
	return view.reportedSize
}

func (view *githubFileVersion) DecodedSize() domain.Observation[int64] {
	if view == nil {
		return domain.UnknownObservation[int64]()
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return domain.UnknownObservation[int64]()
	}
	return view.decodedSize
}

func (view *githubFileVersion) ContentState() ports.FileContentState {
	if view == nil {
		return ports.FileContentUnavailable
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return ports.FileContentUnavailable
	}
	return view.contentState
}

func (view *githubFileVersion) LineCount() domain.Observation[int64] {
	if view == nil {
		return domain.UnknownObservation[int64]()
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return domain.UnknownObservation[int64]()
	}
	return view.lineCount
}

func (view *githubFileVersion) TrailingNewline() domain.Observation[bool] {
	if view == nil {
		return domain.UnknownObservation[bool]()
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return domain.UnknownObservation[bool]()
	}
	return view.trailingNewline
}

func (view *githubFileVersion) Limitations() []ports.BlobFailureKind {
	if view == nil {
		return nil
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return nil
	}
	return append([]ports.BlobFailureKind(nil), view.limitations...)
}

func (view *githubFileVersion) Provenance() ports.BlobProvenance {
	if view == nil {
		return ports.BlobProvenance{}
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released {
		return ports.BlobProvenance{}
	}
	return view.provenance
}

// ContentCopy returns detached bytes only after independent Git blob hash
// verification. The boolean disambiguates a verified zero-byte file.
func (view *githubFileVersion) ContentCopy() ([]byte, bool) {
	if view == nil {
		return nil, false
	}
	view.mu.RLock()
	defer view.mu.RUnlock()
	if view.released || view.contentState == ports.FileContentUnavailable {
		return nil, false
	}
	return append([]byte(nil), view.content...), true
}

// Release zeros retained file bytes and relinquishes their shared invocation
// lease. Copies of the FileVersion interface share this idempotent lifecycle.
func (view *githubFileVersion) Release() {
	if view == nil {
		return
	}
	view.mu.Lock()
	defer view.mu.Unlock()
	if view.released {
		return
	}
	for index := range view.content {
		view.content[index] = 0
	}
	view.content = nil
	view.repository = ports.PublicRepositoryIdentity{}
	view.commit = domain.SHA{}
	view.path = domain.RepoPath{}
	view.identityState = ports.FileIdentityUnavailable
	view.returnedCommitSHA = domain.UnknownObservation[domain.SHA]()
	view.rootTreeSHA = domain.UnknownObservation[domain.SHA]()
	view.traversals = nil
	view.terminalEntry = domain.UnknownObservation[ports.FileTreeEntry]()
	view.expectedBlobSHA = domain.UnknownObservation[domain.SHA]()
	view.returnedBlobSHA = domain.UnknownObservation[domain.SHA]()
	view.verifiedBlobSHA = domain.UnknownObservation[domain.SHA]()
	view.reportedSize = domain.UnknownObservation[int64]()
	view.decodedSize = domain.UnknownObservation[int64]()
	view.contentState = ports.FileContentUnavailable
	view.lineCount = domain.UnknownObservation[int64]()
	view.trailingNewline = domain.UnknownObservation[bool]()
	view.limitations = nil
	view.provenance = ports.BlobProvenance{}
	if view.lease != nil {
		view.lease.Release()
	}
	view.released = true
}

func (*githubFileVersion) String() string   { return "GitHubFileVersion(<bounded evidence>)" }
func (*githubFileVersion) GoString() string { return "GitHubFileVersion(<bounded evidence>)" }
func (*githubFileVersion) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "GitHubFileVersion(<bounded evidence>)")
}
