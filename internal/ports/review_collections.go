package ports

import (
	"context"
	"errors"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

// CollectionCoverage describes enumeration, independently of per-field
// availability and anchor eligibility.
type CollectionCoverage uint8

const (
	CollectionCoverageUnknown CollectionCoverage = iota
	CollectionCoverageComplete
	CollectionCoveragePartial
	CollectionCoverageFatal
)

func (coverage CollectionCoverage) Valid() bool {
	return coverage <= CollectionCoverageFatal
}

// EnumerationCoverage is the coverage of one outer or nested connection.
type EnumerationCoverage uint8

const (
	EnumerationCoverageUnknown EnumerationCoverage = iota
	EnumerationCoverageComplete
	EnumerationCoveragePartial
)

func (coverage EnumerationCoverage) Valid() bool {
	return coverage <= EnumerationCoveragePartial
}

type CollectionIssueImpact uint8

const (
	CollectionIssueRecordLimitation CollectionIssueImpact = iota + 1
	CollectionIssueCoverageGap
	CollectionIssueFatalFailure
)

type CollectionIssueScope uint8

const (
	CollectionIssueScopeUnknown CollectionIssueScope = iota
	CollectionIssueScopeCollection
	CollectionIssueScopeOuter
	CollectionIssueScopeNested
	CollectionIssueScopeField
)

// CollectionIssue contains only a fixed internal classification and bounded
// numeric context. It never contains upstream text, IDs, cursors or bodies.
type CollectionIssue struct {
	Code     string
	Impact   CollectionIssueImpact
	Scope    CollectionIssueScope
	Page     int
	Position int
	Count    uint64
	ThreadID domain.Observation[string]
}

// ReviewCollectionProvenance ties a view to the validated public identity
// passed into its acquisition. The pinned observation and capture interval
// are distinct from the identity's expected head and observation time.
type ReviewCollectionProvenance struct {
	Identity          PRIdentity
	PinnedHead        domain.Observation[domain.SHA]
	PinnedObservedAt  time.Time
	CaptureStartedAt  time.Time
	CaptureFinishedAt time.Time
}

func (provenance ReviewCollectionProvenance) ValidFor(identity PRIdentity) bool {
	return provenance.Identity.Valid() && identity.Valid() &&
		SameIdentityAttempt(provenance.Identity, identity) &&
		provenance.PinnedObservedAt.Equal(identity.ObservedAt()) &&
		provenance.PinnedHead.Known() && provenance.PinnedHead.Value.Valid() &&
		!provenance.PinnedObservedAt.IsZero() &&
		!provenance.CaptureStartedAt.IsZero() && !provenance.CaptureFinishedAt.IsZero() &&
		!provenance.CaptureFinishedAt.Before(provenance.CaptureStartedAt)
}

func (provenance ReviewCollectionProvenance) HeadMatchesExpected(identity PRIdentity) bool {
	return provenance.ValidFor(identity) && provenance.PinnedHead.Value == identity.HeadSHA()
}

// SameIdentityAttempt compares the public repository, PR, and full initial
// pinned identity observation. It does not treat a later head observation as
// a new identity and does not infer an atomic collection snapshot.
func SameIdentityAttempt(left, right PRIdentity) bool {
	if !left.Valid() || !right.Valid() ||
		left.Visibility() != VisibilityPublic || right.Visibility() != VisibilityPublic ||
		!left.Target().SameRepository(right.Target()) ||
		left.Target().PRNumber() != right.Target().PRNumber() ||
		left.HeadSHA() != right.HeadSHA() || left.State() != right.State() ||
		!left.ObservedAt().Equal(right.ObservedAt()) {
		return false
	}
	leftAuthor, leftKnown := left.Author().Value()
	rightAuthor, rightKnown := right.Author().Value()
	return leftKnown == rightKnown && (!leftKnown || sameAuthorIdentity(leftAuthor, rightAuthor))
}

func sameAuthorIdentity(left, right string) bool {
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

type ReviewCommentRelation uint8

const (
	ReviewCommentRelationUnknown ReviewCommentRelation = iota
	ReviewCommentRelationRoot
	ReviewCommentRelationReply
)

// ReviewCommentAnchor is the neutral REST anchor plus bounded hunk
// corroboration input. DiffHunk is borrowed from its collection and must not
// outlive Release or be retained in result records.
type ReviewCommentAnchor struct {
	Fields            domain.AnchorObservation
	OriginalLine      domain.Observation[int64]
	OriginalStartLine domain.Observation[int64]
	DiffHunk          domain.Observation[string]
}

// ReviewCommentObservation is one normalized REST version. Its string and
// path values are borrowed from the parent collection until Release.
type ReviewCommentObservation struct {
	RESTID             domain.Observation[string]
	NodeID             domain.Observation[string]
	ParentRESTID       domain.Observation[string]
	Relation           ReviewCommentRelation
	Author             domain.Observation[AuthorLogin]
	CreatedAt          domain.Observation[time.Time]
	Anchor             ReviewCommentAnchor
	IdentityConflicted bool
}

type ReviewCommentCounts struct {
	// AdmissionTracked means this source used the invocation-wide quota. Raw is
	// admitted work plus at most one refused overflow witness; normalized and
	// retained counts exclude an unprocessed witness.
	AdmissionTracked            bool
	RawCommentObservations      int64
	AdmittedCommentObservations int64
	NormalizedObservations      int64
	OverflowWitnesses           int64
	AdmissionRefusals           int64
	UsableObservations          int64
	ExactDuplicateObservations  int64
	ConflictedObservations      int64
	InvalidObservations         int64
	UnusableObservations        int64
	PartialIdentityObservations int64
	KnownRoots                  int64
	KnownReplies                int64
	UnknownRelationships        int64
	RetainedObservations        int64
}

type ReviewThreadCounts struct {
	RawThreadObservations int64
	// ThreadAdmissionTracked means raw thread nodes consumed the separate
	// invocation-wide thread quota before semantic processing. The raw count
	// includes admitted nodes and at most one refused witness per collection.
	ThreadAdmissionTracked       bool
	AdmittedThreadObservations   int64
	NormalizedThreadObservations int64
	UsableThreadObservations     int64
	ThreadOverflowWitnesses      int64
	ThreadAdmissionRefusals      int64
	// AdmissionTracked means every embedded and nested comment connection used
	// the invocation-wide quota. Comment raw counts include admitted work and at
	// most one refused witness for this source.
	AdmissionTracked            bool
	RawCommentObservations      int64
	AdmittedCommentObservations int64
	NormalizedObservations      int64
	OverflowWitnesses           int64
	AdmissionRefusals           int64
	RetainedThreadObservations  int64
	RetainedCommentObservations int64
	ExactDuplicateThreads       int64
	ExactDuplicateComments      int64
	ConflictedThreads           int64
	ConflictedComments          int64
	InvalidThreadObservations   int64
	UnusableThreadObservations  int64
	PartialThreadIdentities     int64
	InvalidCommentObservations  int64
	UnusableCommentObservations int64
	PartialCommentIdentities    int64
	KnownRoots                  int64
	KnownReplies                int64
	UnknownRelationships        int64
	CompleteNestedConnections   int64
	IncompleteNestedConnections int64
}

// ReviewThreadObservation preserves nullable thread flags and independent
// anchor fields. SubjectType and sides remain raw enum strings so unsupported
// upstream enum values are not silently converted to a zero-value enum.
type ReviewThreadObservation struct {
	NodeID                domain.Observation[string]
	Resolved              domain.Observation[bool]
	Outdated              domain.Observation[bool]
	Path                  domain.Observation[domain.RepoPath]
	SubjectType           domain.Observation[string]
	DiffSide              domain.Observation[string]
	StartDiffSide         domain.Observation[string]
	OriginalLine          domain.Observation[int64]
	OriginalStartLine     domain.Observation[int64]
	IdentityConflicted    bool
	ObservationConflicted bool
}

// ReviewThreadCommentObservation maps a retained source thread row index to
// its exact logical thread identity before crossing this port boundary.
type ReviewThreadCommentObservation struct {
	ThreadID           domain.Observation[string]
	NodeID             domain.Observation[string]
	DatabaseID         domain.Observation[string]
	Author             domain.Observation[AuthorLogin]
	CreatedAt          domain.Observation[time.Time]
	ReplyToNodeID      domain.Observation[string]
	IdentityConflicted bool
}

type PullRequestThreadObservation struct {
	Page             int
	NodeID           domain.Observation[string]
	HeadSHA          domain.Observation[domain.SHA]
	IdentityConflict bool
	HeadConflict     bool
}

// ReviewCommentsView owns a bounded read-only REST collection. Observation
// values borrow retained strings and are valid only until Release. Reads and
// Release are not concurrent; Release is idempotent and safe through copies of
// the owning handle.
type ReviewCommentsView interface {
	Retained() bool
	Provenance() ReviewCollectionProvenance
	Coverage() CollectionCoverage
	Counts() ReviewCommentCounts
	Issues() []CollectionIssue
	ObservationCount() int
	ObservationAt(index int) (ReviewCommentObservation, bool)
	Release()
}

// ReviewThreadsView owns bounded read-only outer and nested GraphQL views.
// Thread comment membership uses an explicit logical thread ID, never a
// provider-local retained row index.
type ReviewThreadsView interface {
	Retained() bool
	Provenance() ReviewCollectionProvenance
	Coverage() CollectionCoverage
	OuterCoverage() EnumerationCoverage
	Counts() ReviewThreadCounts
	Issues() []CollectionIssue
	ThreadCount() int
	ThreadAt(index int) (ReviewThreadObservation, bool)
	NestedCoverage(threadIndex int) EnumerationCoverage
	CommentCount() int
	CommentAt(index int) (ReviewThreadCommentObservation, bool)
	PRObservationCount() int
	PRObservationAt(index int) (PullRequestThreadObservation, bool)
	Release()
}

// ReviewCommentsSource and ReviewThreadsSource are independent provider-neutral
// acquisitions. A source may return a usable partial view and a typed error.
type ReviewCommentsSource interface {
	ListReviewComments(context.Context, PRIdentity) (ReviewCommentsView, error)
}

type ReviewThreadsSource interface {
	ListReviewThreads(context.Context, PRIdentity) (ReviewThreadsView, error)
}

// ReviewCommentsAdmissionSource is the quota-aware C16 collection capability.
// The supplied invocation-owned admission must be used before normalizing or
// retaining each REST comment observation. Implementations must not fall back
// to ReviewCommentsSource when this capability is unavailable.
type ReviewCommentsAdmissionSource interface {
	ListReviewCommentsWithAdmission(context.Context, PRIdentity, ReviewCommentAdmission) (ReviewCommentsView, error)
}

// ReviewThreadsAdmissionSource is the quota-aware C16 collection capability.
// Thread nodes do not consume comment admission; every raw comment in embedded
// and nested connections must use the supplied shared invocation quota.
type ReviewThreadsAdmissionSource interface {
	ListReviewThreadsWithAdmission(context.Context, PRIdentity, ReviewCommentAdmission) (ReviewThreadsView, error)
}

// ReviewThreadsInvocationAdmissionSource is the production C16/C17
// acquisition capability. Implementations must consume the supplied shared
// thread quota before decoding each raw thread node and the independent shared
// comment quota before decoding each comment node. Inspect requires this
// capability and does not fall back to the legacy comment-only interface.
type ReviewThreadsInvocationAdmissionSource interface {
	ListReviewThreadsWithAdmissions(context.Context, PRIdentity, ReviewThreadAdmission,
		ReviewCommentAdmission) (ReviewThreadsView, error)
}

type CollectionFailureKind uint8

const (
	CollectionFailureSource CollectionFailureKind = iota
	CollectionFailureInvalidIdentity
	CollectionFailureInvalidResponse
	CollectionFailureAuthenticationMissing
	CollectionFailureAuthenticationRejected
	CollectionFailurePermissionDenied
	CollectionFailureNotFoundOrHidden
	CollectionFailureRateLimited
	CollectionFailureTransientTransport
	CollectionFailureUnsupportedAPIVersion
	CollectionFailureResourceLimit
	CollectionFailureCanceled
	CollectionFailureDeadline
	CollectionFailureUnsafeDestination
	CollectionFailureUnsafeRedirect
	CollectionFailureTransportSecurity
)

// ReviewCollectionError is a bounded, provider-neutral failure summary.
// Upstream error strings and response bodies are deliberately not retained.
type ReviewCollectionError struct {
	kind  CollectionFailureKind
	issue string
	fatal bool
}

func NewReviewCollectionError(kind CollectionFailureKind, issue string, fatal bool) *ReviewCollectionError {
	if kind > CollectionFailureTransportSecurity {
		kind = CollectionFailureSource
	}
	return &ReviewCollectionError{kind: kind, issue: issue, fatal: fatal}
}

func (err *ReviewCollectionError) Kind() CollectionFailureKind {
	if err == nil {
		return CollectionFailureSource
	}
	return err.kind
}

func (err *ReviewCollectionError) IssueCode() string {
	if err == nil {
		return ""
	}
	return err.issue
}

func (err *ReviewCollectionError) Fatal() bool { return err != nil && err.fatal }

func (err *ReviewCollectionError) Error() string {
	if err == nil {
		return "review collection failed"
	}
	if err.fatal {
		return "review collection failed fatally"
	}
	return "review collection is incomplete"
}

func (err *ReviewCollectionError) String() string   { return err.Error() }
func (err *ReviewCollectionError) GoString() string { return err.Error() }

func ReviewCollectionErrorOf(err error) (*ReviewCollectionError, bool) {
	var collectionError *ReviewCollectionError
	if !errors.As(err, &collectionError) || collectionError == nil {
		return nil, false
	}
	return collectionError, true
}

// ReconciliationAdmission reserves output and temporary index capacity from
// an invocation-owned budget. C10 does not create an independent memory cap.
type ReconciliationAdmission interface {
	Reserve(bytes int64) (ReconciliationLease, error)
}

type ReconciliationLease interface {
	Grow(bytes int64) error
	Release()
	Size() int64
}

var ErrReconciliationAdmission = errors.New("reconciliation retention admission failed")
