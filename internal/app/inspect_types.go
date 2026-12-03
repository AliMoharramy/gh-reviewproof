package app

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	MaximumInvocationHTTPRequests = 150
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
	// ReviewCommentAdmission returns the single monotonic 2,000-observation
	// quota owned by this invocation. It is not a request or payload-byte cap.
	ReviewCommentAdmission() ports.ReviewCommentAdmission
	// ReviewThreadAdmission returns the separate monotonic 500-node quota for
	// raw GraphQL thread observations. It survives the C17 attempt restart.
	ReviewThreadAdmission() ports.ReviewThreadAdmission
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

func (InspectDependencies) String() string { return "InspectDependencies(<provider details omitted>)" }
func (InspectDependencies) GoString() string {
	return "InspectDependencies(<provider details omitted>)"
}
func (InspectDependencies) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "InspectDependencies(<provider details omitted>)")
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
	FinalizationMatchedOnRecheck
	FinalizationChanged
	FinalizationUnverified
	FinalizationFatal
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
	InspectIssueEvidenceIncomplete    InspectDiagnosticCode = "evidence_incomplete"
)

// InspectDiagnosticScope identifies whether a resource-admission diagnostic
// limits the invocation as a whole or one or more logical records.
type InspectDiagnosticScope string

const (
	InspectDiagnosticScopeUnspecified InspectDiagnosticScope = ""
	InspectDiagnosticScopeGlobal      InspectDiagnosticScope = "global"
	InspectDiagnosticScopeRecord      InspectDiagnosticScope = "record"
)

type InspectDiagnostic struct {
	Code  InspectDiagnosticCode
	Count int64
	Scope InspectDiagnosticScope
}

type CollectionIssueSummary struct {
	Source   string
	Code     string
	Impact   ports.CollectionIssueImpact
	Scope    ports.CollectionIssueScope
	Page     int
	Position int
	Count    uint64
	ThreadID domain.Observation[string]
}

type ReviewCollectionSummary struct {
	RESTCoverage      ports.CollectionCoverage
	GraphQLCoverage   ports.CollectionCoverage
	OuterCoverage     ports.EnumerationCoverage
	RESTFailure       domain.Observation[ports.CollectionFailureKind]
	GraphQLFailure    domain.Observation[ports.CollectionFailureKind]
	CommentCounts     ports.ReviewCommentCounts
	ThreadCounts      ports.ReviewThreadCounts
	RESTProvenance    ports.ReviewCollectionProvenance
	GraphQLProvenance ports.ReviewCollectionProvenance
	Issues            []CollectionIssueSummary
}

func (ReviewCollectionSummary) String() string   { return "ReviewCollectionSummary(<details omitted>)" }
func (ReviewCollectionSummary) GoString() string { return "ReviewCollectionSummary(<details omitted>)" }
func (ReviewCollectionSummary) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "ReviewCollectionSummary(<details omitted>)")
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

func (ComparisonSummary) String() string   { return "ComparisonSummary(<details omitted>)" }
func (ComparisonSummary) GoString() string { return "ComparisonSummary(<details omitted>)" }
func (ComparisonSummary) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "ComparisonSummary(<details omitted>)")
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

func (FileEvidenceSummary) String() string   { return "FileEvidenceSummary(<details omitted>)" }
func (FileEvidenceSummary) GoString() string { return "FileEvidenceSummary(<details omitted>)" }
func (FileEvidenceSummary) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "FileEvidenceSummary(<details omitted>)")
}

// AttemptRecord is a borrowed handle to one record in an AttemptResult. The
// handle is valid until Release or ClearStructuralEvidence. Review, comparison
// issues, and file limitations are detached on access; immutable domain facts
// are borrowed and must not be used beyond the handle lifetime.
type AttemptRecord struct {
	owner      *AttemptResult
	index      int
	generation uint64
}

type attemptRecordData struct {
	review             LogicalReviewRecord
	evidence           domain.Evidence
	comparison         ComparisonSummary
	originalFile       FileEvidenceSummary
	headFile           FileEvidenceSummary
	destinationFile    FileEvidenceSummary
	fileContentEqual   domain.Observation[bool]
	patchResult        domain.PatchResult
	patchFailure       patch.VerificationFailure
	patchVerification  domain.PatchVerification
	resourceLimited    bool
	consistencyReasons []ConsistencyReason
}

func (attemptRecordData) String() string   { return "attemptRecordData(<review omitted>)" }
func (attemptRecordData) GoString() string { return "attemptRecordData(<review omitted>)" }
func (attemptRecordData) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "attemptRecordData(<review omitted>)")
}

func (record AttemptRecord) withRecord(read func(*attemptRecordData)) bool {
	if record.owner == nil || read == nil {
		return false
	}
	result := record.owner
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	if result.release == nil || result.release.released.Load() || result.Status == AttemptFatal ||
		result.recordGeneration != record.generation || record.index < 0 || record.index >= len(result.records) {
		return false
	}
	read(&result.records[record.index])
	return true
}

func (record AttemptRecord) Review() LogicalReviewRecord {
	var result LogicalReviewRecord
	record.withRecord(func(data *attemptRecordData) {
		result = data.review
		result.Limitations = append([]IssueCode(nil), data.review.Limitations...)
		result.Anchor.Limitations = append([]domain.Reason(nil), data.review.Anchor.Limitations...)
	})
	return result
}

func (record AttemptRecord) Evidence() (result domain.Evidence) {
	record.withRecord(func(data *attemptRecordData) { result = data.evidence })
	return result
}

func (record AttemptRecord) Comparison() (result ComparisonSummary) {
	record.withRecord(func(data *attemptRecordData) {
		result = data.comparison
		result.Issues = append([]ComparisonIssueSummary(nil), data.comparison.Issues...)
	})
	return result
}

func (record AttemptRecord) OriginalFile() (result FileEvidenceSummary) {
	record.withRecord(func(data *attemptRecordData) {
		result = data.originalFile
		result.Limitations = append([]ports.BlobFailureKind(nil), data.originalFile.Limitations...)
	})
	return result
}

func (record AttemptRecord) HeadFile() (result FileEvidenceSummary) {
	record.withRecord(func(data *attemptRecordData) {
		result = data.headFile
		result.Limitations = append([]ports.BlobFailureKind(nil), data.headFile.Limitations...)
	})
	return result
}

func (record AttemptRecord) DestinationFile() (result FileEvidenceSummary) {
	record.withRecord(func(data *attemptRecordData) {
		result = data.destinationFile
		result.Limitations = append([]ports.BlobFailureKind(nil), data.destinationFile.Limitations...)
	})
	return result
}

func (record AttemptRecord) FileContentEqual() (result domain.Observation[bool]) {
	record.withRecord(func(data *attemptRecordData) { result = data.fileContentEqual })
	return result
}

func (record AttemptRecord) PatchFailure() (result patch.VerificationFailure) {
	record.withRecord(func(data *attemptRecordData) { result = data.patchFailure })
	return result
}

func (record AttemptRecord) PatchVerification() (result domain.PatchVerification) {
	record.withRecord(func(data *attemptRecordData) { result = data.patchVerification })
	return result
}

func (record AttemptRecord) PatchResult() (result domain.PatchResult) {
	record.withRecord(func(data *attemptRecordData) { result = data.patchResult })
	return result
}

func (record AttemptRecord) ResourceLimited() (result bool) {
	record.withRecord(func(data *attemptRecordData) { result = data.resourceLimited })
	return result
}

// ConsistencyReasons returns detached C17 limitations for this retained
// record. It is empty on stable results and unavailable after handle invalidation.
func (record AttemptRecord) ConsistencyReasons() (result []ConsistencyReason) {
	record.withRecord(func(data *attemptRecordData) {
		result = append([]ConsistencyReason(nil), data.consistencyReasons...)
	})
	return result
}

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
// rechecked. RecordAt returns a borrowed generation-checked handle. Collection
// summaries, diagnostics, review records, and list accessors return detached
// copies owned by the caller and outside this attempt's retained-byte lease;
// immutable domain facts remain borrowed through the handle lifetime. Admission
// estimates cover retained data and bounded patch/correlation work, not Go
// allocator overhead or caller-owned copies, so they are not a process RSS cap.
type AttemptResult struct {
	mu           *sync.RWMutex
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
	records             []attemptRecordData
	recordGeneration    uint64
	diagnostics         []InspectDiagnostic
	resultLease         ports.ReconciliationLease
	cache               *inspectCache
	cacheBorrowed       bool
	invocation          InvocationBudget
	release             *attemptReleaseState
}

func (result *AttemptResult) mutex() *sync.RWMutex {
	if result != nil && result.mu != nil {
		return result.mu
	}
	return &sync.RWMutex{}
}

func (result *AttemptResult) Retained() bool {
	if result == nil || result.release == nil {
		return false
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	return !result.release.released.Load()
}

func (result *AttemptResult) Identity() ports.PRIdentity {
	if result == nil {
		return ports.PRIdentity{}
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	if result.release == nil || result.release.released.Load() || result.Status == AttemptFatal {
		return ports.PRIdentity{}
	}
	return result.identity
}

func (result *AttemptResult) Target() domain.Target {
	if result == nil {
		return domain.Target{}
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	if result.release == nil || result.release.released.Load() || result.Status == AttemptFatal || !result.identity.Valid() {
		return domain.Target{}
	}
	return result.identity.Target()
}

func (result *AttemptResult) PinnedHead() domain.SHA {
	if result == nil {
		return domain.SHA{}
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	if result.release == nil || result.release.released.Load() || result.Status == AttemptFatal || !result.identity.Valid() {
		return domain.SHA{}
	}
	return result.identity.HeadSHA()
}

func (result *AttemptResult) CaptureInterval() (time.Time, time.Time) {
	if result == nil {
		return time.Time{}, time.Time{}
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	if result.release == nil || result.release.released.Load() {
		return time.Time{}, time.Time{}
	}
	return result.captureStartedAt, result.captureFinishedAt
}

func (result *AttemptResult) RequestCounts() (int, int) {
	if result == nil {
		return 0, 0
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	if result.release == nil || result.release.released.Load() {
		return 0, 0
	}
	return result.requestCountAtStart, result.requestCountAtEnd
}

func (result *AttemptResult) CollectionSummary() ReviewCollectionSummary {
	if result == nil {
		return ReviewCollectionSummary{}
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	if result.release == nil || result.release.released.Load() || result.Status == AttemptFatal {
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
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	if result.release == nil || result.release.released.Load() || result.Status == AttemptFatal {
		return Counts{}
	}
	return result.reconciliation.Counts
}

func (result *AttemptResult) ReconciliationIssues() []Issue {
	if result == nil {
		return nil
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	if result.release == nil || result.release.released.Load() || result.Status == AttemptFatal {
		return nil
	}
	return append([]Issue(nil), result.reconciliation.Issues()...)
}

func (result *AttemptResult) RecordCount() int {
	if result == nil {
		return 0
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	if result.release == nil || result.release.released.Load() || result.Status == AttemptFatal {
		return 0
	}
	return len(result.records)
}

func (result *AttemptResult) RecordAt(index int) (AttemptRecord, bool) {
	if result == nil {
		return AttemptRecord{}, false
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	if result.release == nil || result.release.released.Load() || result.Status == AttemptFatal ||
		index < 0 || index >= len(result.records) {
		return AttemptRecord{}, false
	}
	return AttemptRecord{owner: result, index: index, generation: result.recordGeneration}, true
}

func (result *AttemptResult) Diagnostics() []InspectDiagnostic {
	if result == nil {
		return nil
	}
	result.mutex().RLock()
	defer result.mutex().RUnlock()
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
	result.mutex().RLock()
	defer result.mutex().RUnlock()
	if result.release == nil || result.release.released.Load() || result.Status == AttemptFatal {
		return nil
	}
	return result.invocation
}

// ClearStructuralEvidence is the narrow C17 invalidation seam. It retains
// identity, platform state, anchors, and source provenance while replacing all
// endpoint-derived structural conclusions with unknown evidence.
func (result *AttemptResult) ClearStructuralEvidence() {
	result.clearStructuralEvidence(ConsistencyReasonNone, false, true)
}

func (result *AttemptResult) invalidateForConsistency(reason ConsistencyReason) bool {
	if reason != ConsistencyReasonNone && !reason.Valid() {
		return false
	}
	return result.clearStructuralEvidence(reason, true, false)
}

func (result *AttemptResult) clearStructuralEvidence(reason ConsistencyReason, consistencyInvalidation, releaseOwnedCache bool) bool {
	if result == nil {
		return false
	}
	result.mutex().Lock()
	if result.release == nil || result.release.released.Load() {
		result.mutex().Unlock()
		return false
	}
	result.recordGeneration++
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
		if consistencyInvalidation {
			result.records[index].consistencyReasons = appendUniqueConsistencyReason(result.records[index].consistencyReasons, reason)
		}
	}
	if consistencyInvalidation {
		result.Status = AttemptPartial
	}
	cache := result.cache
	releaseCache := cache != nil && !result.cacheBorrowed && releaseOwnedCache
	if releaseCache {
		result.cache = nil
		result.cacheBorrowed = false
	}
	result.mutex().Unlock()
	if releaseCache {
		cache.Release()
		return true
	}
	if cache != nil && consistencyInvalidation && !cache.discardAttemptStructural() {
		return false
	}
	return true
}

func appendUniqueConsistencyReason(reasons []ConsistencyReason, reason ConsistencyReason) []ConsistencyReason {
	if reason == ConsistencyReasonNone {
		return reasons
	}
	for _, existing := range reasons {
		if existing == reason {
			return reasons
		}
	}
	return append(reasons, reason)
}

func (result *AttemptResult) setFinalization(finalization AttemptFinalization) bool {
	if result == nil || finalization < FinalizationMatchedOnRecheck || finalization > FinalizationUnverified {
		return false
	}
	result.mutex().Lock()
	defer result.mutex().Unlock()
	if result.release == nil || result.release.released.Load() || result.Status == AttemptFatal ||
		result.Finalization != FinalizationPending {
		return false
	}
	result.Finalization = finalization
	return true
}

func (result *AttemptResult) setFatalFinalization() {
	if result == nil {
		return
	}
	result.mutex().Lock()
	defer result.mutex().Unlock()
	if result.release == nil || result.release.released.Load() {
		return
	}
	result.Status = AttemptFatal
	result.Finalization = FinalizationFatal
}

// finalizeFatal destroys all attempt data that could feed a report while
// preserving bounded diagnostics, status, request counts, and capture times.
func (result *AttemptResult) finalizeFatal() {
	if result == nil {
		return
	}
	result.mutex().Lock()
	defer result.mutex().Unlock()
	if result.Status != AttemptFatal || result.release == nil || result.release.released.Load() {
		return
	}
	result.recordGeneration++
	for index := range result.records {
		clear(result.records[index].review.Limitations)
		clear(result.records[index].review.Anchor.Limitations)
		clear(result.records[index].comparison.Issues)
		clear(result.records[index].originalFile.Limitations)
		clear(result.records[index].headFile.Limitations)
		clear(result.records[index].destinationFile.Limitations)
		clear(result.records[index].consistencyReasons)
	}
	clear(result.records)
	result.records = nil
	if result.cache != nil {
		if !result.cacheBorrowed {
			result.cache.Release()
		}
		result.cache = nil
		result.cacheBorrowed = false
	}
	result.reconciliation.Release()
	result.reconciliation = Result{}
	if result.resultLease != nil {
		result.resultLease.Release()
		result.resultLease = nil
	}
	if result.collectionLease != nil {
		result.collectionLease.Release()
		result.collectionLease = nil
	}
	clear(result.reviewCollections.Issues)
	result.reviewCollections = ReviewCollectionSummary{}
	result.identity = ports.PRIdentity{}
	result.invocation = nil
}

func (AttemptRecord) String() string   { return "AttemptRecord(<review and evidence omitted>)" }
func (AttemptRecord) GoString() string { return "AttemptRecord(<review and evidence omitted>)" }
func (AttemptRecord) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "AttemptRecord(<review and evidence omitted>)")
}

func (LogicalReviewRecord) String() string   { return "LogicalReviewRecord(<review details omitted>)" }
func (LogicalReviewRecord) GoString() string { return "LogicalReviewRecord(<review details omitted>)" }
func (LogicalReviewRecord) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "LogicalReviewRecord(<review details omitted>)")
}

func (Result) String() string   { return "Result(<reconciliation details omitted>)" }
func (Result) GoString() string { return "Result(<reconciliation details omitted>)" }
func (Result) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "Result(<reconciliation details omitted>)")
}

func (evidenceGroup) String() string   { return "evidenceGroup(<anchor details omitted>)" }
func (evidenceGroup) GoString() string { return "evidenceGroup(<anchor details omitted>)" }
func (evidenceGroup) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "evidenceGroup(<anchor details omitted>)")
}

func (evidenceGroupResult) String() string { return "evidenceGroupResult(<evidence details omitted>)" }
func (evidenceGroupResult) GoString() string {
	return "evidenceGroupResult(<evidence details omitted>)"
}
func (evidenceGroupResult) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "evidenceGroupResult(<evidence details omitted>)")
}

func (comparisonTaskResult) String() string {
	return "comparisonTaskResult(<comparison details omitted>)"
}
func (comparisonTaskResult) GoString() string {
	return "comparisonTaskResult(<comparison details omitted>)"
}
func (comparisonTaskResult) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "comparisonTaskResult(<comparison details omitted>)")
}

func (AttemptResult) String() string   { return "AttemptResult(<attempt data omitted>)" }
func (AttemptResult) GoString() string { return "AttemptResult(<attempt data omitted>)" }
func (AttemptResult) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "AttemptResult(<attempt data omitted>)")
}

func (result *AttemptResult) Release() {
	if result == nil || result.release == nil {
		return
	}
	result.release.once.Do(func() {
		result.mutex().Lock()
		defer result.mutex().Unlock()
		result.recordGeneration++
		for index := range result.records {
			clear(result.records[index].review.Limitations)
			clear(result.records[index].review.Anchor.Limitations)
			clear(result.records[index].comparison.Issues)
			clear(result.records[index].originalFile.Limitations)
			clear(result.records[index].headFile.Limitations)
			clear(result.records[index].destinationFile.Limitations)
			clear(result.records[index].consistencyReasons)
		}
		clear(result.records)
		result.records = nil
		if result.cache != nil && !result.cacheBorrowed {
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
		result.cacheBorrowed = false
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
