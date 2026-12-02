// Package ports defines provider-neutral acquisition interfaces and values.
package ports

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

// FileIdentityState describes what immutable tree evidence established about
// the requested path. Its zero value is unavailable, never a successful file.
type FileIdentityState uint8

const (
	FileIdentityUnavailable FileIdentityState = iota
	FileIdentityPathAbsent
	FileIdentityRegularFile
	FileIdentityUnsupportedObject
)

func (state FileIdentityState) Valid() bool { return state <= FileIdentityUnsupportedObject }

// FileContentState keeps verified Git bytes separate from support for text and
// range analysis. A verified empty file is represented by VerifiedSupportedText
// plus a known zero DecodedSize, never by an empty slice alone.
type FileContentState uint8

const (
	FileContentUnavailable FileContentState = iota
	FileContentVerifiedSupportedText
	FileContentVerifiedUnsupportedText
)

func (state FileContentState) Valid() bool { return state <= FileContentVerifiedUnsupportedText }

// GitFileMode is the provider-neutral Git tree mode vocabulary used by the
// file-version contract. Unsupported preserves a syntactically valid mode that
// this implementation does not analyze.
type GitFileMode uint8

const (
	GitFileModeUnknown GitFileMode = iota
	GitFileModeRegular
	GitFileModeExecutable
	GitFileModeSymlink
	GitFileModeTree
	GitFileModeSubmodule
	GitFileModeUnsupported
)

func (mode GitFileMode) Valid() bool { return mode <= GitFileModeUnsupported }

func (mode GitFileMode) String() string {
	switch mode {
	case GitFileModeRegular:
		return "100644"
	case GitFileModeExecutable:
		return "100755"
	case GitFileModeSymlink:
		return "120000"
	case GitFileModeTree:
		return "040000"
	case GitFileModeSubmodule:
		return "160000"
	case GitFileModeUnsupported:
		return "unsupported"
	default:
		return ""
	}
}

// GitObjectType describes the Git object kind named by a tree entry.
type GitObjectType uint8

const (
	GitObjectTypeUnknown GitObjectType = iota
	GitObjectTypeBlob
	GitObjectTypeTree
	GitObjectTypeCommit
	GitObjectTypeUnsupported
)

func (objectType GitObjectType) Valid() bool { return objectType <= GitObjectTypeUnsupported }

func (objectType GitObjectType) String() string {
	switch objectType {
	case GitObjectTypeBlob:
		return "blob"
	case GitObjectTypeTree:
		return "tree"
	case GitObjectTypeCommit:
		return "commit"
	case GitObjectTypeUnsupported:
		return "unsupported"
	default:
		return ""
	}
}

// FileTreeEntry is an exact, one-segment entry observed in an immutable tree.
// It contains no provider DTO fields or executable URLs.
type FileTreeEntry struct {
	PathSegment string
	Mode        GitFileMode
	Type        GitObjectType
	ObjectSHA   domain.SHA
}

// FileTreeTraversalObservation records one non-recursive tree lookup. Entry is
// Missing only when a complete, valid tree had no exact case-sensitive segment.
type FileTreeTraversalObservation struct {
	RequestedTreeSHA domain.SHA
	ReturnedTreeSHA  domain.Observation[domain.SHA]
	Truncated        domain.Observation[bool]
	PathSegment      string
	EntryCount       domain.Observation[int64]
	Entry            domain.Observation[FileTreeEntry]
}

// BlobProvider identifies the provider without exposing provider payload types.
type BlobProvider uint8

const (
	BlobProviderUnknown BlobProvider = iota
	BlobProviderGitHub
)

func (provider BlobProvider) Valid() bool { return provider <= BlobProviderGitHub }

// BlobEndpoint is a bounded source category, not a URL or transport capability.
type BlobEndpoint uint8

const (
	BlobEndpointUnknown BlobEndpoint = iota
	BlobEndpointGitCommit
	BlobEndpointGitTree
	BlobEndpointRepositoryContents
	BlobEndpointGitBlob
)

func (endpoint BlobEndpoint) Valid() bool { return endpoint <= BlobEndpointGitBlob }

// BlobProvenance describes which fixed acquisition methods produced the file
// evidence. It never carries arbitrary URLs, request bodies, or credentials.
type BlobProvenance struct {
	Provider      BlobProvider
	CommitSource  BlobEndpoint
	TreeSource    BlobEndpoint
	ContentSource BlobEndpoint
}

func (provenance BlobProvenance) Valid() bool {
	return provenance.Provider.Valid() && provenance.CommitSource.Valid() &&
		provenance.TreeSource.Valid() && provenance.ContentSource.Valid()
}

// BlobFailureKind is a sanitized, typed acquisition limitation.
type BlobFailureKind string

const (
	BlobFailureSource                     BlobFailureKind = "source_failure"
	BlobFailureInvalidInput               BlobFailureKind = "invalid_input"
	BlobFailureInvalidContext             BlobFailureKind = "invalid_context"
	BlobFailureCommitIdentityInvalid      BlobFailureKind = "commit_identity_invalid"
	BlobFailureCommitIdentityConflict     BlobFailureKind = "commit_identity_conflict"
	BlobFailureTreeIdentityInvalid        BlobFailureKind = "tree_identity_invalid"
	BlobFailureTreeIdentityConflict       BlobFailureKind = "tree_identity_conflict"
	BlobFailureTreeTruncated              BlobFailureKind = "tree_truncated"
	BlobFailurePathAbsent                 BlobFailureKind = "path_absent"
	BlobFailureUnsupportedObjectType      BlobFailureKind = "unsupported_object_type"
	BlobFailureInvalidMetadata            BlobFailureKind = "invalid_metadata"
	BlobFailureConflictingObservation     BlobFailureKind = "conflicting_observation"
	BlobFailureMissingContent             BlobFailureKind = "missing_content"
	BlobFailureUnsupportedContentEncoding BlobFailureKind = "unsupported_content_encoding"
	BlobFailureInvalidBase64              BlobFailureKind = "invalid_base64"
	BlobFailureSizeMismatch               BlobFailureKind = "size_mismatch"
	BlobFailureBlobHashMismatch           BlobFailureKind = "blob_hash_mismatch"
	BlobFailureUnsupportedTextEncoding    BlobFailureKind = "unsupported_text_encoding"
	BlobFailureLFSAmbiguity               BlobFailureKind = "lfs_ambiguity"
	BlobFailureAuthenticationMissing      BlobFailureKind = "authentication_missing"
	BlobFailureAuthenticationRejected     BlobFailureKind = "authentication_rejected"
	BlobFailurePermissionDenied           BlobFailureKind = "permission_denied"
	BlobFailureNotFoundOrHidden           BlobFailureKind = "not_found_or_hidden"
	BlobFailureRateLimited                BlobFailureKind = "rate_limited"
	BlobFailureUnsupportedAPIVersion      BlobFailureKind = "api_version_unsupported"
	BlobFailureResourceLimit              BlobFailureKind = "resource_limit_exceeded"
	BlobFailureCanceled                   BlobFailureKind = "canceled"
	BlobFailureDeadline                   BlobFailureKind = "deadline_exceeded"
	BlobFailureUnsafeDestination          BlobFailureKind = "unsafe_destination"
	BlobFailureUnsafeRedirect             BlobFailureKind = "unsafe_redirect"
	BlobFailureTransportSecurity          BlobFailureKind = "transport_security_failure"
	BlobFailureTransport                  BlobFailureKind = "transport_failure"
)

// BlobError contains only one fixed failure kind; provider text is never wrapped.
type BlobError struct{ kind BlobFailureKind }

func NewBlobError(kind BlobFailureKind) *BlobError {
	if !validBlobFailureKind(kind) {
		kind = BlobFailureSource
	}
	return &BlobError{kind: kind}
}

func (err *BlobError) Kind() BlobFailureKind {
	if err == nil {
		return ""
	}
	return err.kind
}

func (err *BlobError) Error() string {
	if err == nil {
		return "file acquisition failed"
	}
	switch err.kind {
	case BlobFailureInvalidInput:
		return "file acquisition input is invalid"
	case BlobFailureInvalidContext:
		return "file acquisition context is invalid"
	case BlobFailureCommitIdentityInvalid, BlobFailureCommitIdentityConflict:
		return "immutable commit identity could not be validated"
	case BlobFailureTreeIdentityInvalid, BlobFailureTreeIdentityConflict:
		return "immutable tree identity could not be validated"
	case BlobFailureTreeTruncated:
		return "the immutable tree response was truncated"
	case BlobFailurePathAbsent:
		return "the exact path was absent from a verified complete tree"
	case BlobFailureUnsupportedObjectType:
		return "the path identifies an unsupported Git object"
	case BlobFailureInvalidMetadata:
		return "file acquisition metadata is invalid"
	case BlobFailureConflictingObservation:
		return "file acquisition observations conflict"
	case BlobFailureMissingContent:
		return "file content is unavailable"
	case BlobFailureUnsupportedContentEncoding:
		return "file content encoding is unsupported"
	case BlobFailureInvalidBase64:
		return "file content encoding is invalid"
	case BlobFailureSizeMismatch:
		return "file content size could not be verified"
	case BlobFailureBlobHashMismatch:
		return "file content identity could not be verified"
	case BlobFailureUnsupportedTextEncoding:
		return "file content is unsupported for text analysis"
	case BlobFailureLFSAmbiguity:
		return "Git LFS content is unresolved"
	case BlobFailureAuthenticationMissing:
		return "authentication is unavailable"
	case BlobFailureAuthenticationRejected:
		return "authentication was rejected"
	case BlobFailurePermissionDenied:
		return "the file acquisition is not permitted"
	case BlobFailureNotFoundOrHidden:
		return "the requested resource was not found or is hidden"
	case BlobFailureRateLimited:
		return "the request rate limit was reached"
	case BlobFailureUnsupportedAPIVersion:
		return "the API version is unsupported"
	case BlobFailureResourceLimit:
		return "a file acquisition resource limit was reached"
	case BlobFailureCanceled:
		return "file acquisition was canceled"
	case BlobFailureDeadline:
		return "the file acquisition deadline was exceeded"
	case BlobFailureUnsafeDestination, BlobFailureUnsafeRedirect:
		return "the file acquisition destination was rejected"
	case BlobFailureTransportSecurity:
		return "file acquisition transport security validation failed"
	case BlobFailureTransport:
		return "the file acquisition request could not be completed"
	default:
		return "file acquisition failed"
	}
}

func (err *BlobError) String() string   { return err.Error() }
func (err *BlobError) GoString() string { return err.Error() }
func (err *BlobError) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, err.Error())
}

func BlobErrorOf(err error) (*BlobError, bool) {
	var blobError *BlobError
	if !errors.As(err, &blobError) || blobError == nil {
		return nil, false
	}
	return blobError, true
}

func validBlobFailureKind(kind BlobFailureKind) bool {
	switch kind {
	case BlobFailureSource, BlobFailureInvalidInput, BlobFailureInvalidContext,
		BlobFailureCommitIdentityInvalid, BlobFailureCommitIdentityConflict,
		BlobFailureTreeIdentityInvalid, BlobFailureTreeIdentityConflict, BlobFailureTreeTruncated,
		BlobFailurePathAbsent, BlobFailureUnsupportedObjectType, BlobFailureInvalidMetadata,
		BlobFailureConflictingObservation, BlobFailureMissingContent, BlobFailureUnsupportedContentEncoding, BlobFailureInvalidBase64,
		BlobFailureSizeMismatch, BlobFailureBlobHashMismatch, BlobFailureUnsupportedTextEncoding,
		BlobFailureLFSAmbiguity, BlobFailureAuthenticationMissing, BlobFailureAuthenticationRejected,
		BlobFailurePermissionDenied, BlobFailureNotFoundOrHidden, BlobFailureRateLimited,
		BlobFailureUnsupportedAPIVersion, BlobFailureResourceLimit, BlobFailureCanceled,
		BlobFailureDeadline, BlobFailureUnsafeDestination, BlobFailureUnsafeRedirect,
		BlobFailureTransportSecurity, BlobFailureTransport:
		return true
	default:
		return false
	}
}

// BlobSource acquires one file version through a validated public repository,
// immutable full commit SHA, and validated exact repository path. It never
// accepts a branch, arbitrary URL, response DTO, or transport method.
//
// A non-nil FileVersion may accompany a typed error and may retain independently
// justified commit/tree evidence. Call Release on every non-nil result.
type BlobSource interface {
	ReadFile(context.Context, PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (FileVersion, error)
}

// ImmutableTreeCacheCapability reports whether a BlobSource can reuse fully
// validated immutable Git tree indexes within its owning invocation. It does
// not claim that a particular lookup is cached or that memory admission will
// always allow retention.
type ImmutableTreeCacheCapability interface {
	SupportsImmutableTreeCache() bool
}

// FileVersion owns bounded immutable evidence for one requested file version.
// ContentCopy returns detached bytes, so callers cannot mutate verified bytes;
// an empty copy with true is a verified empty file. Reads are safe alongside
// Release; metadata remains valid only until Release. Release is idempotent and copy-safe.
type FileVersion interface {
	Retained() bool
	Repository() PublicRepositoryIdentity
	RequestedCommit() domain.SHA
	RequestedPath() domain.RepoPath
	IdentityState() FileIdentityState
	ReturnedCommitSHA() domain.Observation[domain.SHA]
	RootTreeSHA() domain.Observation[domain.SHA]
	TraversalCount() int
	TraversalAt(int) (FileTreeTraversalObservation, bool)
	TerminalEntry() domain.Observation[FileTreeEntry]
	ExpectedBlobSHA() domain.Observation[domain.SHA]
	ReturnedBlobSHA() domain.Observation[domain.SHA]
	VerifiedBlobSHA() domain.Observation[domain.SHA]
	ReportedSize() domain.Observation[int64]
	DecodedSize() domain.Observation[int64]
	ContentState() FileContentState
	LineCount() domain.Observation[int64]
	TrailingNewline() domain.Observation[bool]
	Limitations() []BlobFailureKind
	Provenance() BlobProvenance
	ContentCopy() ([]byte, bool)
	Release()
}
