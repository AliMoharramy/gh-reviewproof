package app

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/patch"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const (
	MaximumInspectComparisonPairs = 50
	MaximumInspectFileGroups      = 100
	MaximumInspectFileWorkers     = 2
	maximumInspectComparisonRows  = 300
	inspectFinalizationReserve    = 10 * time.Second
	inspectPatchAlgorithmVersion  = "remote-unified-v1"
)

var ErrInspectDependencies = errors.New("inspect dependencies are incomplete")

// InvocationBudget is the provider-neutral C06 invocation surface used by the
// application. The same instance must be passed to every provider adapter.
// C16 uses its absolute deadline and request counter; C17 can use the restart
// admission methods without importing the GitHub adapter.
type InvocationBudget interface {
	Deadline() time.Time
	RequestCount() int
	RestartFits(context.Context, int, time.Duration) bool
	BeginNextAttempt(context.Context, int, time.Duration) error
}

// InspectClock is injectable so local admission decisions are deterministic.
type InspectClock interface {
	Now() time.Time
}

type InspectDependencies struct {
	PRSource       ports.PRSource
	ReviewComments ports.ReviewCommentsSource
	ReviewThreads  ports.ReviewThreadsSource
	Comparisons    ports.ComparisonSource
	Blobs          ports.BlobSource
	Admission      ports.ReconciliationAdmission
	Invocation     InvocationBudget
	Clock          InspectClock
}

type AttemptOutcome uint8

const (
	AttemptUnknown AttemptOutcome = iota
	AttemptComplete
	AttemptPartial
	AttemptFatal
)

func (outcome AttemptOutcome) Valid() bool { return outcome <= AttemptFatal }

type AttemptFinalization uint8

const (
	FinalizationUnknown AttemptFinalization = iota
	FinalizationPending
)

type InspectDiagnosticCode string

const (
	InspectIssueInvalidTarget         InspectDiagnosticCode = "invalid_target"
	InspectIssueInvalidPublicIdentity InspectDiagnosticCode = "invalid_public_identity"
	InspectIssueFatalAcquisition      InspectDiagnosticCode = "fatal_acquisition"
	InspectIssueCollectionIncomplete  InspectDiagnosticCode = "collection_incomplete"
	InspectIssueReconciliation        InspectDiagnosticCode = "reconciliation_incomplete"
	InspectIssueCombinedCommentCap    InspectDiagnosticCode = "combined_comment_admission_deferred"
	InspectIssueComparisonPairLimit   InspectDiagnosticCode = "comparison_pair_limit_exceeded"
	InspectIssueFileGroupLimit        InspectDiagnosticCode = "file_group_limit_exceeded"
	InspectIssueResourceAdmission     InspectDiagnosticCode = "resource_admission_failed"
	InspectIssueDeadline              InspectDiagnosticCode = "deadline_exceeded"
	InspectIssueCanceled              InspectDiagnosticCode = "canceled"
	InspectIssueInvalidResponse       InspectDiagnosticCode = "invalid_response"
	InspectIssueComparisonTruncated   InspectDiagnosticCode = "comparison_truncated_warning"
	InspectIssueTreeCacheUnavailable  InspectDiagnosticCode = "tree_sha_cache_unavailable"
)

type InspectDiagnostic struct {
	Code  InspectDiagnosticCode
	Count int64
}

type CollectionIssueSummary struct {
	Source   string
	Code     string
	Impact   ports.CollectionIssueImpact
	Scope    ports.CollectionIssueScope
	Page     int
	Position int
	Count    uint64
}

type ReviewCollectionSummary struct {
	RESTCoverage      ports.CollectionCoverage
	GraphQLCoverage   ports.CollectionCoverage
	OuterCoverage     ports.EnumerationCoverage
	CommentCounts     ports.ReviewCommentCounts
	ThreadCounts      ports.ReviewThreadCounts
	RESTProvenance    ports.ReviewCollectionProvenance
	GraphQLProvenance ports.ReviewCollectionProvenance
	Issues            []CollectionIssueSummary
}

// ComparisonSummary retains normalized C11 observations needed by C18. It
// never retains a provider DTO or raw comparison patch.
type ComparisonSummary struct {
	RequestedOriginal domain.SHA
	RequestedHead     domain.SHA
	ReturnedBase      domain.Observation[domain.SHA]
	MergeBase         domain.Observation[domain.SHA]
	ProviderStatus    domain.Observation[ports.ComparisonProviderStatus]
	AheadBy           domain.Observation[int64]
	BehindBy          domain.Observation[int64]
	Relationship      domain.CommitRelationship
	FileListPresent   domain.Observation[ports.ComparisonFileListPresence]
	FileListCoverage  domain.ComparisonFileListCoverage
	Counts            ports.ComparisonFileCounts
	SelectedFile      domain.FileComparisonObservation
	SelectedMetadata  ComparisonMetadataSummary
	AcquisitionError  ports.ComparisonFailureKind
	Issues            []ComparisonIssueSummary
}

// ComparisonMetadataSummary preserves the selected row's descriptive facts
// without retaining its raw patch or promoting provider blob metadata into a
// verified file identity.
type ComparisonMetadataSummary struct {
	Additions  domain.Observation[int64]
	Deletions  domain.Observation[int64]
	Changes    domain.Observation[int64]
	BlobSHA    domain.Observation[domain.SHA]
	PatchState patch.PatchInputState
	PatchSize  int
}

type ComparisonIssueSummary struct {
	Code  ports.ComparisonIssueCode
	Count int64
}

// FileEvidenceSummary holds only C12's verified immutable identities and
// source categories. Endpoint content remains in the private attempt cache.
type FileEvidenceSummary struct {
	Observation     domain.ImmutableFileObservation
	RootTreeSHA     domain.Observation[domain.SHA]
	TerminalEntry   domain.Observation[ports.FileTreeEntry]
	ExpectedBlobSHA domain.Observation[domain.SHA]
	ReturnedBlobSHA domain.Observation[domain.SHA]
	ReportedSize    domain.Observation[int64]
	DecodedSize     domain.Observation[int64]
	TrailingNewline domain.Observation[bool]
	ContentState    ports.FileContentState
	TraversalCount  int
	Provenance      ports.BlobProvenance
	Failure         ports.BlobFailureKind
	Limitations     []ports.BlobFailureKind
}

// AttemptRecord is a provider-neutral, owned view of one reconciled logical
// record. Review returns detached copies of the C10 record; Evidence is
// immutable and its slice accessors return detached copies.
type AttemptRecord struct {
	review            LogicalReviewRecord
	evidence          domain.Evidence
	comparison        ComparisonSummary
	originalFile      FileEvidenceSummary
	headFile          FileEvidenceSummary
	destinationFile   FileEvidenceSummary
	fileContentEqual  domain.Observation[bool]
	patchResult       domain.PatchResult
	patchFailure      patch.VerificationFailure
	patchVerification domain.PatchVerification
	resourceLimited   bool
}

func (record AttemptRecord) Review() LogicalReviewRecord {
	result := record.review
	result.Limitations = append([]IssueCode(nil), record.review.Limitations...)
	result.Anchor.Limitations = append([]domain.Reason(nil), record.review.Anchor.Limitations...)
	return result
}

func (record AttemptRecord) Evidence() domain.Evidence { return record.evidence }

func (record AttemptRecord) Comparison() ComparisonSummary { return record.comparison }

func (record AttemptRecord) OriginalFile() FileEvidenceSummary { return record.originalFile }

func (record AttemptRecord) HeadFile() FileEvidenceSummary { return record.headFile }

func (record AttemptRecord) DestinationFile() FileEvidenceSummary { return record.destinationFile }

func (record AttemptRecord) FileContentEqual() domain.Observation[bool] {
	return record.fileContentEqual
}

func (record AttemptRecord) PatchFailure() patch.VerificationFailure { return record.patchFailure }

func (record AttemptRecord) PatchVerification() domain.PatchVerification {
	return record.patchVerification
}

func (record AttemptRecord) PatchResult() domain.PatchResult { return record.patchResult }

func (record AttemptRecord) ResourceLimited() bool { return record.resourceLimited }

type attemptReleaseState struct {
	once     sync.Once
	released atomic.Bool
}

type serializedLease struct {
	mu       sync.Mutex
	inner    ports.ReconciliationLease
	released bool
}

func (lease *serializedLease) Grow(bytes int64) error {
	if lease == nil {
		return ports.ErrReconciliationAdmission
	}
	lease.mu.Lock()
	defer lease.mu.Unlock()
	if lease.released || lease.inner == nil {
		return ports.ErrReconciliationAdmission
	}
	return lease.inner.Grow(bytes)
}

func (lease *serializedLease) Release() {
	if lease == nil {
		return
	}
	lease.mu.Lock()
	defer lease.mu.Unlock()
	if lease.released {
		return
	}
	lease.released = true
	if lease.inner != nil {
		lease.inner.Release()
	}
}

func (lease *serializedLease) Size() int64 {
	if lease == nil {
		return 0
	}
	lease.mu.Lock()
	defer lease.mu.Unlock()
	if lease.released || lease.inner == nil {
		return 0
	}
	return lease.inner.Size()
}

// AttemptResult owns C10 reconciliation memory, cached immutable evidence,
// and its per-record result array until Release. It is an intermediate pinned
// attempt only; FinalizationPending never asserts that head or visibility was
// rechecked. RecordAt and diagnostics return caller-owned snapshots.
type AttemptResult struct {
	mu           sync.RWMutex
	Status       AttemptOutcome
	Finalization AttemptFinalization

	identity            ports.PRIdentity
	captureStartedAt    time.Time
	captureFinishedAt   time.Time
	requestCountAtStart int
	requestCountAtEnd   int
	reviewCollections   ReviewCollectionSummary
	collectionLease     ports.ReconciliationLease
	reconciliation      Result
	records             []AttemptRecord
	diagnostics         []InspectDiagnostic
	resultLease         ports.ReconciliationLease
	cache               *inspectCache
	invocation          InvocationBudget
	release             *attemptReleaseState
}

func (result *AttemptResult) Retained() bool {
	if result == nil || result.release == nil {
		return false
	}
	result.mu.RLock()
	defer result.mu.RUnlock()
	return !result.release.released.Load()
}

func (result *AttemptResult) Identity() ports.PRIdentity {
	if result == nil {
		return ports.PRIdentity{}
	}
	result.mu.RLock()
	defer result.mu.RUnlock()
	if result.release == nil || result.release.released.Load() {
		return ports.PRIdentity{}
	}
	return result.identity
}

func (result *AttemptResult) Target() domain.Target {
	if result == nil {
		return domain.Target{}
	}
	result.mu.RLock()
	defer result.mu.RUnlock()
	if result.release == nil || result.release.released.Load() || !result.identity.Valid() {
		return domain.Target{}
	}
	return result.identity.Target()
}

func (result *AttemptResult) PinnedHead() domain.SHA {
	if result == nil {
		return domain.SHA{}
	}
	result.mu.RLock()
	defer result.mu.RUnlock()
	if result.release == nil || result.release.released.Load() || !result.identity.Valid() {
		return domain.SHA{}
	}
	return result.identity.HeadSHA()
}

func (result *AttemptResult) CaptureInterval() (time.Time, time.Time) {
	if result == nil {
		return time.Time{}, time.Time{}
	}
	result.mu.RLock()
	defer result.mu.RUnlock()
	if result.release == nil || result.release.released.Load() {
		return time.Time{}, time.Time{}
	}
	return result.captureStartedAt, result.captureFinishedAt
}

func (result *AttemptResult) RequestCounts() (int, int) {
	if result == nil {
		return 0, 0
	}
	result.mu.RLock()
	defer result.mu.RUnlock()
	if result.release == nil || result.release.released.Load() {
		return 0, 0
	}
	return result.requestCountAtStart, result.requestCountAtEnd
}

func (result *AttemptResult) CollectionSummary() ReviewCollectionSummary {
	if result == nil {
		return ReviewCollectionSummary{}
	}
	result.mu.RLock()
	defer result.mu.RUnlock()
	if result.release == nil || result.release.released.Load() {
		return ReviewCollectionSummary{}
	}
	summary := result.reviewCollections
	summary.Issues = append([]CollectionIssueSummary(nil), summary.Issues...)
	return summary
}

func (result *AttemptResult) ReconciliationCounts() Counts {
	if result == nil {
		return Counts{}
	}
	result.mu.RLock()
	defer result.mu.RUnlock()
	if result.release == nil || result.release.released.Load() {
		return Counts{}
	}
	return result.reconciliation.Counts
}

func (result *AttemptResult) ReconciliationIssues() []Issue {
	if result == nil {
		return nil
	}
	result.mu.RLock()
	defer result.mu.RUnlock()
	if result.release == nil || result.release.released.Load() {
		return nil
	}
	return append([]Issue(nil), result.reconciliation.Issues()...)
}

func (result *AttemptResult) RecordCount() int {
	if result == nil {
		return 0
	}
	result.mu.RLock()
	defer result.mu.RUnlock()
	if result.release == nil || result.release.released.Load() {
		return 0
	}
	return len(result.records)
}

func (result *AttemptResult) RecordAt(index int) (AttemptRecord, bool) {
	if result == nil {
		return AttemptRecord{}, false
	}
	result.mu.RLock()
	defer result.mu.RUnlock()
	if result.release == nil || result.release.released.Load() || index < 0 || index >= len(result.records) {
		return AttemptRecord{}, false
	}
	record := result.records[index]
	record.review.Limitations = append([]IssueCode(nil), record.review.Limitations...)
	record.review.Anchor.Limitations = append([]domain.Reason(nil), record.review.Anchor.Limitations...)
	record.comparison.Issues = append([]ComparisonIssueSummary(nil), record.comparison.Issues...)
	record.originalFile.Limitations = append([]ports.BlobFailureKind(nil), record.originalFile.Limitations...)
	record.headFile.Limitations = append([]ports.BlobFailureKind(nil), record.headFile.Limitations...)
	record.destinationFile.Limitations = append([]ports.BlobFailureKind(nil), record.destinationFile.Limitations...)
	return record, true
}

func (result *AttemptResult) Diagnostics() []InspectDiagnostic {
	if result == nil {
		return nil
	}
	result.mu.RLock()
	defer result.mu.RUnlock()
	if result.release == nil || result.release.released.Load() {
		return nil
	}
	return append([]InspectDiagnostic(nil), result.diagnostics...)
}

// InvocationBudget returns the shared provider-neutral invocation budget for
// C17. The returned interface is borrowed from the original invocation and is
// never recreated or reset by C16.
func (result *AttemptResult) InvocationBudget() InvocationBudget {
	if result == nil {
		return nil
	}
	result.mu.RLock()
	defer result.mu.RUnlock()
	if result.release == nil || result.release.released.Load() {
		return nil
	}
	return result.invocation
}

// ClearStructuralEvidence is the narrow C17 invalidation seam. It retains
// identity, platform state, anchors, and source provenance while replacing all
// endpoint-derived structural conclusions with unknown evidence.
func (result *AttemptResult) ClearStructuralEvidence() {
	if result == nil {
		return
	}
	result.mu.Lock()
	defer result.mu.Unlock()
	if result.release == nil || result.release.released.Load() {
		return
	}
	for index := range result.records {
		result.records[index].evidence = domain.Evidence{}
		result.records[index].patchResult = domain.PatchResult{}
		result.records[index].originalFile = FileEvidenceSummary{}
		result.records[index].headFile = FileEvidenceSummary{}
		result.records[index].destinationFile = FileEvidenceSummary{}
		result.records[index].fileContentEqual = domain.UnknownObservation[bool]()
		result.records[index].comparison.ReturnedBase = domain.UnknownObservation[domain.SHA]()
		result.records[index].comparison.MergeBase = domain.UnknownObservation[domain.SHA]()
		result.records[index].comparison.RequestedOriginal = domain.SHA{}
		result.records[index].comparison.RequestedHead = domain.SHA{}
		result.records[index].comparison.ProviderStatus = domain.UnknownObservation[ports.ComparisonProviderStatus]()
		result.records[index].comparison.AheadBy = domain.UnknownObservation[int64]()
		result.records[index].comparison.BehindBy = domain.UnknownObservation[int64]()
		result.records[index].comparison.Relationship = domain.CommitRelationship{}
		result.records[index].comparison.SelectedFile = domain.FileComparisonObservation{}
		result.records[index].comparison.SelectedMetadata = ComparisonMetadataSummary{}
		result.records[index].comparison.FileListCoverage = domain.ComparisonFileListUnknown
		result.records[index].comparison.Counts = ports.ComparisonFileCounts{}
		result.records[index].comparison.FileListPresent = domain.UnknownObservation[ports.ComparisonFileListPresence]()
		result.records[index].comparison.AcquisitionError = ""
		clear(result.records[index].comparison.Issues)
		result.records[index].comparison.Issues = nil
		result.records[index].patchVerification = domain.PatchUnavailable
		result.records[index].patchFailure = ""
	}
	if result.cache != nil {
		result.cache.Release()
		result.cache = nil
	}
}

func (result *AttemptResult) Release() {
	if result == nil || result.release == nil {
		return
	}
	result.release.once.Do(func() {
		result.mu.Lock()
		defer result.mu.Unlock()
		for index := range result.records {
			clear(result.records[index].review.Limitations)
			clear(result.records[index].review.Anchor.Limitations)
			clear(result.records[index].comparison.Issues)
			clear(result.records[index].originalFile.Limitations)
			clear(result.records[index].headFile.Limitations)
			clear(result.records[index].destinationFile.Limitations)
		}
		clear(result.records)
		result.records = nil
		if result.cache != nil {
			result.cache.Release()
		}
		clear(result.diagnostics)
		result.diagnostics = nil
		result.reconciliation.Release()
		if result.resultLease != nil {
			result.resultLease.Release()
		}
		result.resultLease = nil
		result.cache = nil
		result.reconciliation = Result{}
		result.identity = ports.PRIdentity{}
		result.captureStartedAt = time.Time{}
		result.captureFinishedAt = time.Time{}
		clear(result.reviewCollections.Issues)
		result.reviewCollections = ReviewCollectionSummary{}
		if result.collectionLease != nil {
			result.collectionLease.Release()
		}
		result.collectionLease = nil
		result.invocation = nil
		result.release.released.Store(true)
	})
}
