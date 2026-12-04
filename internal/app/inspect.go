package app

import (
	"context"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/patch"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const (
	inspectRecordBaseBytes   = int64(768)
	inspectEvidenceBaseBytes = int64(512)
)

type Inspector struct {
	dependencies     InspectDependencies
	reviewComments   ports.ReviewCommentsAdmissionSource
	reviewThreads    ports.ReviewThreadsInvocationAdmissionSource
	commentAdmission ports.ReviewCommentAdmission
	threadAdmission  ports.ReviewThreadAdmission
	replayCalls      atomic.Uint64
}

func NewInspector(dependencies InspectDependencies) (*Inspector, error) {
	if dependencies.PRSource == nil || dependencies.ReviewComments == nil ||
		dependencies.ReviewThreads == nil || dependencies.Comparisons == nil ||
		dependencies.Blobs == nil || dependencies.Admission == nil ||
		dependencies.Invocation == nil || dependencies.Clock == nil {
		return nil, ErrInspectDependencies
	}
	comments, commentsOK := dependencies.ReviewComments.(ports.ReviewCommentsAdmissionSource)
	threads, threadsOK := dependencies.ReviewThreads.(ports.ReviewThreadsInvocationAdmissionSource)
	commentAdmission := dependencies.Invocation.ReviewCommentAdmission()
	threadAdmission := dependencies.Invocation.ReviewThreadAdmission()
	if !commentsOK || !threadsOK || comments == nil || threads == nil || commentAdmission == nil ||
		threadAdmission == nil {
		return nil, ErrInspectDependencies
	}
	return &Inspector{dependencies: dependencies, reviewComments: comments, reviewThreads: threads,
		commentAdmission: commentAdmission, threadAdmission: threadAdmission}, nil
}

// Inspect performs one pinned, provider-neutral attempt. It deliberately
// leaves final head and visibility confirmation pending for C17.
func (inspector *Inspector) Inspect(ctx context.Context, target domain.Target) *AttemptResult {
	return inspector.inspect(ctx, target, nil, nil)
}

func (inspector *Inspector) inspect(ctx context.Context, target domain.Target, sharedCache *inspectCache,
	sharedAdmission *inspectInvocationAdmission,
) *AttemptResult {
	result := &AttemptResult{
		mu:     &sync.RWMutex{},
		Status: AttemptFatal, Finalization: FinalizationPending,
		release: &attemptReleaseState{},
	}
	defer result.finalizeFatal()
	if inspector == nil {
		result.addDiagnostic(InspectIssueInvalidResponse, 1)
		return result
	}
	dependencies := inspector.dependencies
	result.invocation = dependencies.Invocation
	result.requestCountAtStart = dependencies.Invocation.RequestCount()
	if ctx == nil {
		result.addDiagnostic(InspectIssueInvalidResponse, 1)
		result.requestCountAtEnd = dependencies.Invocation.RequestCount()
		return result
	}
	result.captureStartedAt = dependencies.Clock.Now()
	if !target.Valid() {
		result.addDiagnostic(InspectIssueInvalidTarget, 1)
		result.captureFinishedAt = dependencies.Clock.Now()
		result.requestCountAtEnd = dependencies.Invocation.RequestCount()
		return result
	}
	budgetDeadline := dependencies.Invocation.Deadline()
	if budgetDeadline.IsZero() {
		result.addDiagnostic(InspectIssueInvalidResponse, 1)
		result.captureFinishedAt = dependencies.Clock.Now()
		result.requestCountAtEnd = dependencies.Invocation.RequestCount()
		return result
	}
	providerContext, cancelProviders := context.WithDeadline(ctx, budgetDeadline)
	defer cancelProviders()
	providerDeadline, _ := providerContext.Deadline()
	localContext, cancelLocal := context.WithDeadline(providerContext, providerDeadline.Add(-inspectFinalizationReserve))
	defer cancelLocal()
	if providerContext.Err() != nil {
		result.addContextDiagnostic(providerContext)
		result.captureFinishedAt = dependencies.Clock.Now()
		result.requestCountAtEnd = dependencies.Invocation.RequestCount()
		return result
	}
	if localContext.Err() != nil {
		result.addContextDiagnostic(localContext)
		result.captureFinishedAt = dependencies.Clock.Now()
		result.requestCountAtEnd = dependencies.Invocation.RequestCount()
		return result
	}

	identity, err := dependencies.PRSource.GetPR(providerContext, target)
	if err != nil {
		result.addDiagnostic(InspectIssueFatalAcquisition, 1)
		if kind, ok := ports.FailureKindOf(err); ok && (kind == ports.FailureUnsafeDestination ||
			kind == ports.FailureUnsafeRedirect || kind == ports.FailureTransportSecurity ||
			kind == ports.FailureAuthenticationRejected || kind == ports.FailurePrivateRepository ||
			kind == ports.FailureUnknownVisibility) {
			result.addDiagnostic(InspectIssueInvalidPublicIdentity, 1)
		}
		result.captureFinishedAt = dependencies.Clock.Now()
		result.requestCountAtEnd = dependencies.Invocation.RequestCount()
		return result
	}
	if !validInitialIdentity(identity, target) {
		result.addDiagnostic(InspectIssueInvalidPublicIdentity, 1)
		result.captureFinishedAt = dependencies.Clock.Now()
		result.requestCountAtEnd = dependencies.Invocation.RequestCount()
		return result
	}
	result.identity = identity
	result.Status = AttemptPartial
	if sharedCache != nil {
		result.cache = sharedCache
		result.cacheBorrowed = true
	} else {
		result.cache = newInspectCache(dependencies.Admission)
	}
	if localContext.Err() != nil {
		result.addContextDiagnostic(localContext)
		result.captureFinishedAt = dependencies.Clock.Now()
		result.requestCountAtEnd = dependencies.Invocation.RequestCount()
		return result
	}

	var restView ports.ReviewCommentsView
	var restErr error
	if localContext.Err() == nil {
		restView, restErr = inspector.reviewComments.ListReviewCommentsWithAdmission(providerContext, identity,
			inspector.commentAdmission)
	} else {
		restErr = ports.NewReviewCollectionError(ports.CollectionFailureDeadline, "", false)
	}
	var threadsView ports.ReviewThreadsView
	var threadsErr error
	if !fatalCollectionResponse(restView, restErr) && providerContext.Err() == nil && localContext.Err() == nil {
		threadsView, threadsErr = inspector.reviewThreads.ListReviewThreadsWithAdmissions(providerContext, identity,
			inspector.threadAdmission, inspector.commentAdmission)
	} else if !fatalCollectionResponse(restView, restErr) {
		failure := ports.CollectionFailureDeadline
		if providerContext.Err() != nil && !errors.Is(providerContext.Err(), context.DeadlineExceeded) ||
			localContext.Err() != nil && !errors.Is(localContext.Err(), context.DeadlineExceeded) {
			failure = ports.CollectionFailureCanceled
		}
		threadsErr = ports.NewReviewCollectionError(failure, "", false)
	}
	var summaryRetained bool
	var collectionLease ports.ReconciliationLease
	result.reviewCollections, collectionLease, summaryRetained = summarizeReviewCollections(restView, threadsView, dependencies.Admission)
	result.reviewCollections.RESTFailure = summarizeCollectionFailure(restErr)
	result.reviewCollections.GraphQLFailure = summarizeCollectionFailure(threadsErr)
	result.collectionLease = collectionLease
	if !summaryRetained {
		result.addGlobalResourceAdmissionDiagnostic(1)
	}
	restForReconcile, restReconcileErr := retainedCollectionView(restView, restErr)
	threadsForReconcile, threadsReconcileErr := retainedThreadView(threadsView, threadsErr)
	result.reconciliation = Reconcile(localContext, identity, restForReconcile, restReconcileErr,
		threadsForReconcile, threadsReconcileErr, dependencies.Admission)
	if restView != nil {
		restView.Release()
	}
	if threadsView != nil {
		threadsView.Release()
	}
	result.mapReconciliationIssues()
	result.Status = outcomeFromReconciliation(result.reconciliation.Status)
	if result.reconciliation.Status == OutcomeFatal {
		if result.cache != nil {
			result.cache.Release()
			result.cache = nil
		}
		result.captureFinishedAt = dependencies.Clock.Now()
		result.requestCountAtEnd = dependencies.Invocation.RequestCount()
		return result
	}

	records := result.reconciliation.Records()
	baseBytes, ok := inspectRecordAllocationBytes(len(records))
	if !ok || !result.reserveResultBytes(baseBytes) {
		result.Status = AttemptPartial
		result.addGlobalResourceAdmissionDiagnostic(int64(maxInt(len(records), 1)))
		result.captureFinishedAt = dependencies.Clock.Now()
		result.requestCountAtEnd = dependencies.Invocation.RequestCount()
		return result
	}
	result.records = make([]attemptRecordData, len(records))
	for index := range records {
		result.records[index].review = records[index]
	}

	if providerContext.Err() != nil || localContext.Err() != nil {
		canceledContext := providerContext
		if providerContext.Err() != nil {
			result.addContextDiagnostic(providerContext)
		} else {
			canceledContext = localContext
			result.addContextDiagnostic(localContext)
		}
		result.Status = AttemptPartial
		for index := range result.records {
			inspector.correlateUnavailableRecord(canceledContext, result, index, ComparisonSummary{})
		}
		result.captureFinishedAt = dependencies.Clock.Now()
		result.requestCountAtEnd = dependencies.Invocation.RequestCount()
		return result
	}
	inspector.acquireStructuralEvidenceWithAdmission(providerContext, localContext, result, sharedAdmission)
	if result.Status != AttemptFatal {
		inspector.markIncompleteRecords(result)
	}
	result.captureFinishedAt = dependencies.Clock.Now()
	result.requestCountAtEnd = dependencies.Invocation.RequestCount()
	if result.Status != AttemptFatal && hasMaterialDiagnostic(result.diagnostics) {
		result.Status = AttemptPartial
	}
	return result
}

func validInitialIdentity(identity ports.PRIdentity, target domain.Target) bool {
	return identity.Valid() && identity.Visibility() == ports.VisibilityPublic &&
		identity.Target().SameRepository(target) && identity.Target().PRNumber() == target.PRNumber() &&
		identity.HeadSHA().Valid() && !identity.ObservedAt().IsZero() && identity.State().Valid()
}

func summarizeReviewCollections(rest ports.ReviewCommentsView, threads ports.ReviewThreadsView,
	admission ports.ReconciliationAdmission) (ReviewCollectionSummary, ports.ReconciliationLease, bool) {
	summary := ReviewCollectionSummary{}
	retained := true
	var restIssues, graphQLIssues []ports.CollectionIssue
	if rest != nil {
		if rest.Retained() {
			summary.RESTCoverage = rest.Coverage()
			summary.CommentCounts = rest.Counts()
			summary.RESTProvenance = rest.Provenance()
			restIssues = rest.Issues()
		}
	}
	if threads != nil {
		if threads.Retained() {
			summary.GraphQLCoverage = threads.Coverage()
			summary.OuterCoverage = threads.OuterCoverage()
			summary.ThreadCounts = threads.Counts()
			summary.GraphQLProvenance = threads.Provenance()
			graphQLIssues = threads.Issues()
		}
	}
	const issueBaseBytes = int64(96)
	if len(restIssues) > math.MaxInt-len(graphQLIssues) {
		return summary, nil, false
	}
	issueCount := len(restIssues) + len(graphQLIssues)
	var lease ports.ReconciliationLease
	if issueCount > 0 {
		if int64(issueCount) > math.MaxInt64/issueBaseBytes {
			retained = false
		} else {
			retainedBytes := int64(issueCount) * issueBaseBytes
			for _, issues := range [][]ports.CollectionIssue{restIssues, graphQLIssues} {
				for _, issue := range issues {
					if !issue.ThreadID.Known() || !validOpaqueIdentity(issue.ThreadID.Value) {
						continue
					}
					threadIDBytes := int64(len(issue.ThreadID.Value))
					if threadIDBytes > math.MaxInt64-retainedBytes {
						retained = false
						break
					}
					retainedBytes += threadIDBytes
				}
				if !retained {
					break
				}
			}
			if retained && admission == nil {
				retained = false
			}
			if retained {
				var err error
				lease, err = admission.Reserve(retainedBytes)
				if err != nil || lease == nil {
					if lease != nil {
						lease.Release()
					}
					lease = nil
					retained = false
				}
			}
		}
	}
	if retained {
		for _, issue := range restIssues {
			summary.Issues = append(summary.Issues, summarizeCollectionIssue("rest", issue))
		}
		for _, issue := range graphQLIssues {
			summary.Issues = append(summary.Issues, summarizeCollectionIssue("graphql", issue))
		}
	}
	return summary, lease, retained
}

func summarizeCollectionIssue(source string, issue ports.CollectionIssue) CollectionIssueSummary {
	code := safeCode(issue.Code)
	return CollectionIssueSummary{Source: source, Code: code, Impact: issue.Impact, Scope: issue.Scope,
		Page: issue.Page, Position: issue.Position, Count: issue.Count, ThreadID: detachedIssueThreadID(issue.ThreadID)}
}

func summarizeCollectionFailure(err error) domain.Observation[ports.CollectionFailureKind] {
	if err == nil {
		return domain.MissingObservation[ports.CollectionFailureKind]()
	}
	collectionError, ok := ports.ReviewCollectionErrorOf(err)
	if !ok {
		return domain.UnknownObservation[ports.CollectionFailureKind]()
	}
	return domain.KnownObservation(collectionError.Kind())
}

func detachedIssueThreadID(observation domain.Observation[string]) domain.Observation[string] {
	if !observation.Known() {
		observation.Value = ""
		return observation
	}
	if !validOpaqueIdentity(observation.Value) {
		return domain.InvalidObservation[string]()
	}
	observation.Value = strings.Clone(observation.Value)
	return observation
}

func retainedCollectionView(view ports.ReviewCommentsView, acquisitionErr error) (ports.ReviewCommentsView, error) {
	if view == nil || view.Retained() {
		return view, acquisitionErr
	}
	return nil, ports.NewReviewCollectionError(ports.CollectionFailureInvalidResponse, "", false)
}

func retainedThreadView(view ports.ReviewThreadsView, acquisitionErr error) (ports.ReviewThreadsView, error) {
	if view == nil || view.Retained() {
		return view, acquisitionErr
	}
	return nil, ports.NewReviewCollectionError(ports.CollectionFailureInvalidResponse, "", false)
}

func fatalCollectionResponse(rest ports.ReviewCommentsView, acquisitionErr error) bool {
	if acquisitionErr != nil {
		collectionError, ok := ports.ReviewCollectionErrorOf(acquisitionErr)
		if !ok || collectionError.Fatal() {
			return true
		}
	}
	if rest == nil || !rest.Retained() {
		return false
	}
	if rest.Coverage() == ports.CollectionCoverageFatal {
		return true
	}
	for _, issue := range rest.Issues() {
		if issue.Impact == ports.CollectionIssueFatalFailure {
			return true
		}
	}
	return false
}

func safeCode(value string) string {
	if len(value) == 0 || len(value) > 64 {
		return "unknown"
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		if !(character >= 'a' && character <= 'z' || character >= '0' && character <= '9' || character == '_') {
			return "unknown"
		}
	}
	return value
}

func (result *AttemptResult) mapReconciliationIssues() {
	issues := result.reconciliation.Issues()
	for _, issue := range issues {
		code := InspectIssueReconciliation
		switch issue.Code {
		case IssueInvalidPublicIdentity:
			code = InspectIssueInvalidPublicIdentity
		case IssueFatalAcquisition:
			code = InspectIssueFatalAcquisition
		case IssueCollectionIncomplete, IssueNonfatalCollectionError, IssueCollectionReleased:
			code = InspectIssueCollectionIncomplete
		case IssueCombinedAdmissionDeferred:
			code = InspectIssueCombinedCommentCap
		case IssueResourceAdmission:
			code = InspectIssueResourceAdmission
		case IssueCanceled:
			code = InspectIssueCanceled
		case IssueDeadline:
			code = InspectIssueDeadline
		}
		if code == InspectIssueResourceAdmission {
			result.addGlobalResourceAdmissionDiagnostic(issue.Count)
		} else {
			result.addDiagnostic(code, issue.Count)
		}
	}
}

func outcomeFromReconciliation(outcome Outcome) AttemptOutcome {
	switch outcome {
	case OutcomeComplete:
		return AttemptComplete
	case OutcomeFatal:
		return AttemptFatal
	default:
		return AttemptPartial
	}
}

func hasMaterialDiagnostic(diagnostics []InspectDiagnostic) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.Code != InspectIssueTreeCacheUnavailable && diagnostic.Code != InspectIssueComparisonTruncated {
			return true
		}
	}
	return false
}

func (inspector *Inspector) markIncompleteRecords(result *AttemptResult) {
	if inspector == nil || result == nil || result.Status == AttemptFatal {
		return
	}
	var incomplete int64
	for index := range result.records {
		record := &result.records[index]
		if record.evidence.Classification() == domain.EvidenceUnknown ||
			record.evidence.RangeCoverage() != domain.CoverageComplete {
			if incomplete < math.MaxInt64 {
				incomplete++
			}
		}
	}
	if incomplete > 0 {
		result.addDiagnostic(InspectIssueEvidenceIncomplete, incomplete)
		result.Status = AttemptPartial
	}
}

func (result *AttemptResult) addDiagnostic(code InspectDiagnosticCode, count int64) {
	result.addDiagnosticWithScope(code, count, InspectDiagnosticScopeUnspecified)
}

func (result *AttemptResult) addGlobalResourceAdmissionDiagnostic(count int64) {
	result.addDiagnosticWithScope(InspectIssueResourceAdmission, count, InspectDiagnosticScopeGlobal)
}

func (result *AttemptResult) addRecordResourceAdmissionDiagnostic(count int64) {
	result.addDiagnosticWithScope(InspectIssueResourceAdmission, count, InspectDiagnosticScopeRecord)
}

func (result *AttemptResult) addDiagnosticWithScope(code InspectDiagnosticCode, count int64, scope InspectDiagnosticScope) {
	if result == nil || code == "" {
		return
	}
	if count < 0 {
		count = 0
	}
	for index := range result.diagnostics {
		if result.diagnostics[index].Code == code && result.diagnostics[index].Scope == scope {
			if result.diagnostics[index].Count > math.MaxInt64-count {
				result.diagnostics[index].Count = math.MaxInt64
			} else {
				result.diagnostics[index].Count += count
			}
			return
		}
	}
	result.diagnostics = append(result.diagnostics, InspectDiagnostic{Code: code, Count: count, Scope: scope})
}

func (result *AttemptResult) addContextDiagnostic(ctx context.Context) {
	if ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		result.addDiagnostic(InspectIssueDeadline, 1)
	} else {
		result.addDiagnostic(InspectIssueCanceled, 1)
	}
}

func (result *AttemptResult) reserveResultBytes(bytes int64) bool {
	if bytes < 0 || result == nil || result.cache == nil {
		return false
	}
	if bytes == 0 {
		return true
	}
	lease, ok := result.cache.reserve(bytes)
	if !ok {
		return false
	}
	result.resultLease = &serializedLease{inner: lease}
	return true
}

func (result *AttemptResult) growResultBytes(bytes int64) bool {
	if result == nil || result.resultLease == nil || bytes < 0 {
		return bytes == 0
	}
	return result.resultLease.Grow(bytes) == nil
}

func inspectRecordAllocationBytes(count int) (int64, bool) {
	const base = int64(512)
	if count < 0 || int64(count) > (math.MaxInt64-base)/inspectRecordBaseBytes {
		return 0, false
	}
	return base + int64(count)*inspectRecordBaseBytes, true
}

func inspectEvidenceWorkingBytes(count int) int64 {
	const base = int64(1024)
	const perRecord = int64(256)
	if count < 0 || int64(count) > (math.MaxInt64-base)/perRecord {
		return math.MaxInt64
	}
	return base + int64(count)*perRecord
}

func maxInt(value, minimum int) int {
	if value < minimum {
		return minimum
	}
	return value
}

func canonicalRepositoryKey(target domain.Target) string {
	return strings.ToLower(target.Owner()) + "/" + strings.ToLower(target.Repository())
}

func boundedWorkerCount(taskCount int) int {
	if taskCount < 1 {
		return 0
	}
	if taskCount < MaximumInspectFileWorkers {
		return taskCount
	}
	return MaximumInspectFileWorkers
}

func runBounded(ctx context.Context, taskCount int, work func(int)) []int {
	workers := boundedWorkerCount(taskCount)
	if workers == 0 {
		return nil
	}
	queue := make(chan int)
	var wait sync.WaitGroup
	wait.Add(workers)
	for worker := 0; worker < workers; worker++ {
		go func() {
			defer wait.Done()
			for index := range queue {
				work(index)
			}
		}()
	}
	next := 0
	for ; next < taskCount; next++ {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		select {
		case queue <- next:
		case <-doneChannel(ctx):
			close(queue)
			wait.Wait()
			return makeTaskIndexes(next, taskCount)
		}
	}
	close(queue)
	wait.Wait()
	if next < taskCount {
		return makeTaskIndexes(next, taskCount)
	}
	return nil
}

func doneChannel(ctx context.Context) <-chan struct{} {
	if ctx == nil {
		return nil
	}
	return ctx.Done()
}

func makeTaskIndexes(start, end int) []int {
	if start >= end {
		return nil
	}
	indexes := make([]int, end-start)
	for index := range indexes {
		indexes[index] = start + index
	}
	return indexes
}

type evidenceGroupKey struct {
	repository string
	original   domain.SHA
	head       domain.SHA
	path       domain.RepoPath
}

type inspectInvocationAdmission struct {
	mu              sync.Mutex
	comparisonPairs map[comparisonKey]struct{}
	fileGroups      map[evidenceGroupKey]struct{}
}

func newInspectInvocationAdmission() *inspectInvocationAdmission {
	return &inspectInvocationAdmission{
		comparisonPairs: make(map[comparisonKey]struct{}, MaximumInspectComparisonPairs),
		fileGroups:      make(map[evidenceGroupKey]struct{}, MaximumInspectFileGroups),
	}
}

func (admission *inspectInvocationAdmission) admitComparisonPair(key comparisonKey) bool {
	if admission == nil {
		return false
	}
	admission.mu.Lock()
	defer admission.mu.Unlock()
	if _, exists := admission.comparisonPairs[key]; exists {
		return true
	}
	if len(admission.comparisonPairs) >= MaximumInspectComparisonPairs {
		return false
	}
	admission.comparisonPairs[key] = struct{}{}
	return true
}

func (admission *inspectInvocationAdmission) admitFileGroup(key evidenceGroupKey) bool {
	if admission == nil {
		return false
	}
	admission.mu.Lock()
	defer admission.mu.Unlock()
	if _, exists := admission.fileGroups[key]; exists {
		return true
	}
	if len(admission.fileGroups) >= MaximumInspectFileGroups {
		return false
	}
	admission.fileGroups[key] = struct{}{}
	return true
}

type evidenceGroup struct {
	key           evidenceGroupKey
	comparisonKey comparisonKey
	path          domain.RepoPath
	indices       []int
	anchors       []domain.ReconciledAnchor
	selected      comparisonSelection
	comparison    ComparisonSummary
	destination   domain.Observation[domain.RepoPath]
	lineEligible  bool
	invalidRange  bool
	limited       bool
}

type comparisonTask struct {
	key   comparisonKey
	paths []domain.RepoPath
}

type comparisonTaskResult struct {
	entry comparisonCacheEntry
	valid bool
	fatal bool
	issue InspectDiagnosticCode
}

type evidenceGroupResult struct {
	group           evidenceGroup
	old             FileEvidenceSummary
	head            FileEvidenceSummary
	dest            FileEvidenceSummary
	contentEqual    domain.Observation[bool]
	patchResult     domain.PatchResult
	patchFailure    patch.VerificationFailure
	evidences       []domain.Evidence
	correlated      []bool
	resourceLimited bool
	fatal           bool
	issue           InspectDiagnosticCode
}

func (inspector *Inspector) acquireStructuralEvidence(providerContext, localContext context.Context, result *AttemptResult) {
	inspector.acquireStructuralEvidenceWithAdmission(providerContext, localContext, result, nil)
}

func (inspector *Inspector) acquireStructuralEvidenceWithAdmission(providerContext, localContext context.Context,
	result *AttemptResult, invocationAdmission *inspectInvocationAdmission,
) {
	if result == nil || result.cache == nil {
		return
	}
	defer func() {
		if result.Status == AttemptFatal {
			result.finalizeFatal()
		}
	}()
	if !result.growResultBytes(inspectEvidenceWorkingBytes(len(result.records))) {
		result.addRecordResourceAdmissionDiagnostic(int64(maxInt(len(result.records), 1)))
		for index := range result.records {
			result.records[index].resourceLimited = true
		}
		return
	}
	identity := result.identity
	repository, err := ports.NewPublicRepositoryIdentity(identity.Target())
	if err != nil {
		result.addDiagnostic(InspectIssueInvalidPublicIdentity, 1)
		result.Status = AttemptFatal
		return
	}
	groupMap := make(map[evidenceGroupKey]*evidenceGroup)
	groupedRecords := make([]bool, len(result.records))
	for index := range result.records {
		anchor := result.records[index].review.Anchor
		if !anchor.IdentityTrusted || !anchor.ProvenanceConsistent || !anchor.OriginalCommit.Known() || !anchor.OriginalCommit.Value.Valid() ||
			!anchor.Path.Known() || !anchor.Path.Value.Valid() {
			continue
		}
		key := evidenceGroupKey{repository: canonicalRepositoryKey(identity.Target()),
			original: anchor.OriginalCommit.Value, head: identity.HeadSHA(), path: anchor.Path.Value}
		group := groupMap[key]
		if group == nil {
			group = &evidenceGroup{key: key, comparisonKey: comparisonKey{repository: key.repository,
				original: key.original, head: key.head}, path: key.path}
			groupMap[key] = group
		}
		group.indices = append(group.indices, index)
		group.anchors = append(group.anchors, anchor)
		group.lineEligible = group.lineEligible || anchor.StructuralEligible
		group.invalidRange = group.invalidRange || anchor.Range.State == domain.ObservationInvalid ||
			anchor.Range.Known() && !anchor.Range.Value.Valid()
		groupedRecords[index] = true
	}
	for index, grouped := range groupedRecords {
		if !grouped {
			inspector.correlateUnavailableRecord(providerContext, result, index, ComparisonSummary{})
		}
	}
	groups := make([]evidenceGroup, 0, len(groupMap))
	for _, group := range groupMap {
		groups = append(groups, *group)
	}
	sort.Slice(groups, func(left, right int) bool { return evidenceGroupLess(groups[left], groups[right]) })
	admittedGroups := groups[:0]
	omittedGroups := make([]evidenceGroup, 0)
	for _, group := range groups {
		admitted := invocationAdmission == nil && len(admittedGroups) < MaximumInspectFileGroups
		if invocationAdmission != nil {
			admitted = invocationAdmission.admitFileGroup(group.key)
		}
		if admitted {
			admittedGroups = append(admittedGroups, group)
		} else {
			omittedGroups = append(omittedGroups, group)
		}
	}
	for _, group := range omittedGroups {
		for _, index := range group.indices {
			result.records[index].resourceLimited = true
			result.records[index].comparison = plannedComparison(group.key)
		}
		inspector.correlateUnavailableGroup(localContext, result, group, plannedComparison(group.key))
	}
	if len(omittedGroups) > 0 {
		result.addDiagnostic(InspectIssueFileGroupLimit, int64(len(omittedGroups)))
	}
	groups = admittedGroups
	pairPaths := make(map[comparisonKey]map[domain.RepoPath]struct{})
	for _, group := range groups {
		if group.key.original == group.key.head {
			continue
		}
		paths := pairPaths[group.comparisonKey]
		if paths == nil {
			paths = make(map[domain.RepoPath]struct{})
			pairPaths[group.comparisonKey] = paths
		}
		paths[group.path] = struct{}{}
	}
	pairKeys := make([]comparisonKey, 0, len(pairPaths))
	for key := range pairPaths {
		pairKeys = append(pairKeys, key)
	}
	sort.Slice(pairKeys, func(left, right int) bool { return comparisonKeyLess(pairKeys[left], pairKeys[right]) })
	acceptedPairs := make(map[comparisonKey]struct{}, len(pairKeys))
	admittedPairKeys := make([]comparisonKey, 0, len(pairKeys))
	omittedPairs := make(map[comparisonKey]struct{})
	for _, key := range pairKeys {
		admitted := invocationAdmission == nil && len(acceptedPairs) < MaximumInspectComparisonPairs
		if invocationAdmission != nil {
			admitted = invocationAdmission.admitComparisonPair(key)
		}
		if admitted {
			acceptedPairs[key] = struct{}{}
			admittedPairKeys = append(admittedPairKeys, key)
		} else {
			omittedPairs[key] = struct{}{}
		}
	}
	for _, group := range groups {
		if _, omitted := omittedPairs[group.comparisonKey]; !omitted {
			continue
		}
		for _, recordIndex := range group.indices {
			result.records[recordIndex].resourceLimited = true
			result.records[recordIndex].comparison = plannedComparison(group.key)
		}
		inspector.correlateUnavailableGroup(localContext, result, group, plannedComparison(group.key))
	}
	if len(omittedPairs) > 0 {
		result.addDiagnostic(InspectIssueComparisonPairLimit, int64(len(omittedPairs)))
	}
	pairKeys = admittedPairKeys
	filtered := groups[:0]
	for _, group := range groups {
		if group.key.original != group.key.head {
			if _, ok := acceptedPairs[group.comparisonKey]; !ok {
				continue
			}
		}
		filtered = append(filtered, group)
	}
	groups = filtered

	tasks := make([]comparisonTask, len(pairKeys))
	for taskIndex, key := range pairKeys {
		paths := make([]domain.RepoPath, 0, len(pairPaths[key]))
		for path := range pairPaths[key] {
			paths = append(paths, path)
		}
		sort.Slice(paths, func(left, right int) bool { return paths[left].String() < paths[right].String() })
		tasks[taskIndex] = comparisonTask{key: key, paths: paths}
	}
	comparisonResults := make([]comparisonTaskResult, len(tasks))
	comparisonProviderContext, cancelComparisons := context.WithCancel(providerContext)
	unstartedComparisons := runBounded(localContext, len(tasks), func(index int) {
		comparisonResults[index] = inspector.readComparison(comparisonProviderContext, localContext, repository, tasks[index])
		if comparisonResults[index].fatal {
			cancelComparisons()
		}
	})
	cancelComparisons()
	for _, index := range unstartedComparisons {
		comparisonResults[index] = unavailableComparisonTask(tasks[index], deadlineIssue(localContext))
	}
	comparisons := make(map[comparisonKey]comparisonCacheEntry, len(groups)+len(tasks))
	for taskIndex, task := range tasks {
		response := comparisonResults[taskIndex]
		if response.entry.lease != nil {
			if response.valid {
				result.cache.putComparison(task.key, response.entry)
			} else {
				result.cache.addLease(response.entry.lease)
				response.entry.lease = nil
			}
		}
		comparisons[task.key] = response.entry
		if response.issue != "" {
			if response.issue == InspectIssueResourceAdmission {
				result.addRecordResourceAdmissionDiagnostic(1)
			} else {
				result.addDiagnostic(response.issue, 1)
			}
		}
		if response.fatal {
			result.Status = AttemptFatal
		}
		if response.entry.summary.FileListCoverage == domain.ComparisonFileListPotentiallyTruncated {
			result.addDiagnostic(InspectIssueComparisonTruncated, 1)
		}
	}
	for _, group := range groups {
		if group.key.original == group.key.head {
			entry := comparisonCacheEntry{summary: ComparisonSummary{
				RequestedOriginal: group.key.original, RequestedHead: group.key.head,
				ReturnedBase: domain.KnownObservation(group.key.original),
				Relationship: domain.CommitRelationship{Kind: domain.CommitRelationIdentical,
					OriginalCommit: domain.KnownObservation(group.key.original), HeadCommit: domain.KnownObservation(group.key.head)},
				SelectedFile: domain.FileComparisonObservation{
					Status:          domain.MissingObservation[domain.ComparisonFileChange](),
					OriginalPath:    domain.MissingObservation[domain.RepoPath](),
					DestinationPath: domain.MissingObservation[domain.RepoPath](),
				},
				FileListCoverage: domain.ComparisonFileListUnknown,
			}}
			comparisons[group.comparisonKey] = entry
		}
	}
	for index := range groups {
		entry, ok := comparisons[groups[index].comparisonKey]
		if !ok {
			continue
		}
		groups[index].comparison = entry.summary
		if selected, found := entry.selected[groups[index].path.String()]; found {
			groups[index].selected = selected
			groups[index].comparison.SelectedFile = selected.file
			groups[index].comparison.SelectedMetadata = ComparisonMetadataSummary{
				Additions: selected.additions, Deletions: selected.deletions, Changes: selected.changes,
				BlobSHA: selected.blobSHA, PatchState: selected.patchState, PatchSize: selected.patchSize,
			}
			groups[index].destination = selected.file.DestinationPath
		}
	}
	needsFiles := groups[:0]
	withoutFiles := make([]evidenceGroup, 0, len(groups))
	for _, group := range groups {
		if group.comparison.Relationship.Kind == domain.CommitRelationAncestor ||
			group.comparison.Relationship.Kind == domain.CommitRelationIdentical {
			if groupNeedsExactContent(group) || selectedFileRequiresFileLevelEvidence(group.comparison.SelectedFile) {
				needsFiles = append(needsFiles, group)
			} else {
				withoutFiles = append(withoutFiles, group)
			}
		} else {
			withoutFiles = append(withoutFiles, group)
			result.addDiagnostic(InspectIssueCollectionIncomplete, 1)
		}
	}
	groups = needsFiles
	if hasRepeatedTreePaths(groups) && !supportsImmutableTreeCache(inspector.dependencies.Blobs) {
		result.addDiagnostic(InspectIssueTreeCacheUnavailable, 1)
	}
	if result.Status == AttemptFatal {
		result.addDiagnostic(InspectIssueFatalAcquisition, 1)
		inspector.correlateWithoutFileReads(providerContext, result, append(groups, withoutFiles...))
		return
	}
	if providerContext.Err() != nil || localContext.Err() != nil {
		canceledContext := providerContext
		if providerContext.Err() != nil {
			result.addContextDiagnostic(providerContext)
		} else {
			canceledContext = localContext
			result.addContextDiagnostic(localContext)
		}
		result.Status = AttemptPartial
		inspector.correlateWithoutFileReads(canceledContext, result, append(groups, withoutFiles...))
		return
	}
	inspector.correlateWithoutFileReads(providerContext, result, withoutFiles)

	groupResults := make([]evidenceGroupResult, len(groups))
	fileProviderContext, cancelFileProviders := context.WithCancel(providerContext)
	contentRequired := requiredContentKeys(groups)
	unstartedGroups := runBounded(localContext, len(groups), func(index int) {
		groupResults[index] = inspector.readEvidenceGroup(result.cache, result.resultLease, fileProviderContext, localContext,
			repository, groups[index], contentRequired)
		if groupResults[index].fatal {
			cancelFileProviders()
		}
	})
	cancelFileProviders()
	for _, index := range unstartedGroups {
		groupResults[index] = unavailableEvidenceGroup(groups[index], deadlineIssue(localContext))
	}
	for index := range groupResults {
		inspector.applyEvidenceGroupResult(result, groupResults[index])
	}
}

func (inspector *Inspector) correlateWithoutFileReads(ctx context.Context, result *AttemptResult, groups []evidenceGroup) {
	for _, group := range groups {
		for anchorIndex, recordIndex := range group.indices {
			if recordIndex < 0 || recordIndex >= len(result.records) || anchorIndex >= len(group.anchors) {
				result.Status = AttemptFatal
				result.addDiagnostic(InspectIssueInvalidResponse, 1)
				continue
			}
			record := &result.records[recordIndex]
			record.comparison = group.comparison
			input := domain.CorrelationInput{
				Anchor:          group.anchors[anchorIndex],
				Relationship:    group.comparison.Relationship,
				ComparisonFile:  group.comparison.SelectedFile,
				ComparisonFiles: group.comparison.FileListCoverage,
				Patch:           record.patchResult,
				Limitations:     group.anchors[anchorIndex].Limitations,
			}
			if ctx != nil && ctx.Err() != nil {
				result.addContextDiagnostic(ctx)
				input.Patch = domain.PatchResult{}
				record.patchFailure = patchFailureForIssue(deadlineIssue(ctx))
			}
			if estimate, ok := estimateCorrelationRetention(input.Patch, group.selected); ok && result.resultLease != nil &&
				result.resultLease.Grow(estimate) == nil {
				record.evidence = domain.Correlate(input)
				record.patchVerification = record.evidence.PatchVerification()
			} else {
				record.resourceLimited = true
				record.patchFailure = patch.VerifyFailureResourceLimit
				result.addRecordResourceAdmissionDiagnostic(1)
			}
		}
	}
}

func (inspector *Inspector) correlateUnavailableRecord(ctx context.Context, result *AttemptResult,
	index int, comparison ComparisonSummary) {
	if result == nil || index < 0 || index >= len(result.records) {
		return
	}
	anchor := result.records[index].review.Anchor
	if ctx != nil && ctx.Err() != nil {
		result.addContextDiagnostic(ctx)
		result.records[index].patchFailure = patchFailureForIssue(deadlineIssue(ctx))
	}
	if estimate, ok := estimateCorrelationRetention(domain.PatchResult{}, comparisonSelection{}); ok && result.resultLease != nil &&
		result.resultLease.Grow(estimate) == nil {
		result.records[index].comparison = comparison
		result.records[index].evidence = domain.Correlate(domain.CorrelationInput{
			Anchor: anchor, ComparisonFile: comparison.SelectedFile,
			ComparisonFiles: comparison.FileListCoverage, Limitations: anchor.Limitations,
		})
		result.records[index].patchVerification = result.records[index].evidence.PatchVerification()
	} else {
		result.records[index].resourceLimited = true
		result.records[index].patchFailure = patch.VerifyFailureResourceLimit
		result.addRecordResourceAdmissionDiagnostic(1)
	}
}

func patchFailureForIssue(issue InspectDiagnosticCode) patch.VerificationFailure {
	switch issue {
	case InspectIssueDeadline:
		return patch.VerifyFailureDeadline
	case InspectIssueCanceled:
		return patch.VerifyFailureCanceled
	case InspectIssueResourceAdmission:
		return patch.VerifyFailureResourceLimit
	default:
		return patch.VerifyFailureBaselineUnavailable
	}
}

func (inspector *Inspector) correlateUnavailableGroup(ctx context.Context, result *AttemptResult,
	group evidenceGroup, comparison ComparisonSummary) {
	for _, recordIndex := range group.indices {
		inspector.correlateUnavailableRecord(ctx, result, recordIndex, comparison)
	}
}

func plannedComparison(key evidenceGroupKey) ComparisonSummary {
	return ComparisonSummary{RequestedOriginal: key.original, RequestedHead: key.head,
		Relationship: domain.CommitRelationship{
			Kind:           domain.CommitRelationUnknown,
			OriginalCommit: domain.KnownObservation(key.original),
			HeadCommit:     domain.KnownObservation(key.head),
		}, SelectedFile: missingComparisonFile(), FileListCoverage: domain.ComparisonFileListUnknown}
}

func evidenceGroupLess(left, right evidenceGroup) bool {
	if left.key.repository != right.key.repository {
		return left.key.repository < right.key.repository
	}
	if left.key.original.String() != right.key.original.String() {
		return left.key.original.String() < right.key.original.String()
	}
	if left.key.head.String() != right.key.head.String() {
		return left.key.head.String() < right.key.head.String()
	}
	return left.path.String() < right.path.String()
}

func comparisonKeyLess(left, right comparisonKey) bool {
	if left.repository != right.repository {
		return left.repository < right.repository
	}
	if left.original.String() != right.original.String() {
		return left.original.String() < right.original.String()
	}
	return left.head.String() < right.head.String()
}

func hasRepeatedTreePaths(groups []evidenceGroup) bool {
	type repositoryCommit struct {
		repository string
		commit     domain.SHA
	}
	paths := make(map[repositoryCommit]map[domain.RepoPath]struct{})
	for _, group := range groups {
		for _, commit := range []domain.SHA{group.key.original, group.key.head} {
			key := repositoryCommit{repository: group.key.repository, commit: commit}
			if paths[key] == nil {
				paths[key] = make(map[domain.RepoPath]struct{})
			}
			paths[key][group.path] = struct{}{}
		}
		if group.destination.Known() {
			key := repositoryCommit{repository: group.key.repository, commit: group.key.head}
			paths[key][group.destination.Value] = struct{}{}
		}
	}
	for _, uniquePaths := range paths {
		if len(uniquePaths) > 1 {
			return true
		}
	}
	return false
}

func supportsImmutableTreeCache(source ports.BlobSource) bool {
	capability, ok := source.(ports.ImmutableTreeCacheCapability)
	return ok && capability.SupportsImmutableTreeCache()
}

func selectedFileRequiresFileLevelEvidence(file domain.FileComparisonObservation) bool {
	return file.Status.Known() && (file.Status.Value == domain.ComparisonFileChangeRenamed ||
		file.Status.Value == domain.ComparisonFileChangeRemoved)
}

func requiredContentKeys(groups []evidenceGroup) map[fileKey]bool {
	keys := make(map[fileKey]bool, len(groups)*2)
	for _, group := range groups {
		if !groupNeedsExactContent(group) || selectedFileRequiresFileLevelEvidence(group.comparison.SelectedFile) {
			continue
		}
		keys[fileKey{repository: group.key.repository, commit: group.key.original, path: group.path.String()}] = true
		keys[fileKey{repository: group.key.repository, commit: group.key.head, path: group.path.String()}] = true
	}
	return keys
}

func groupNeedsExactContent(group evidenceGroup) bool {
	if group.lineEligible || group.invalidRange || group.key.original == group.key.head {
		return true
	}
	switch group.comparison.SelectedFile.Status.State {
	case domain.ObservationMissing, domain.ObservationUnknown:
		return true
	default:
		return false
	}
}

func unavailableComparisonTask(task comparisonTask, issue InspectDiagnosticCode) comparisonTaskResult {
	entry := comparisonCacheEntry{summary: plannedComparison(evidenceGroupKey{repository: task.key.repository,
		original: task.key.original, head: task.key.head})}
	entry.selected = make(map[string]comparisonSelection, len(task.paths))
	for _, path := range task.paths {
		entry.selected[path.String()] = comparisonSelection{file: missingComparisonFile(), patchState: patch.PatchUnavailable}
	}
	return comparisonTaskResult{entry: entry, issue: issue}
}

func unavailableEvidenceGroup(group evidenceGroup, issue InspectDiagnosticCode) evidenceGroupResult {
	return evidenceGroupResult{group: group, issue: issue, contentEqual: domain.UnknownObservation[bool]()}
}

func (inspector *Inspector) readComparison(providerContext, localContext context.Context,
	repository ports.PublicRepositoryIdentity, task comparisonTask) comparisonTaskResult {
	result := comparisonTaskResult{entry: comparisonCacheEntry{
		summary: ComparisonSummary{RequestedOriginal: task.key.original, RequestedHead: task.key.head,
			SelectedFile: missingComparisonFile()},
	}}
	if providerContext == nil || localContext == nil || providerContext.Err() != nil || localContext.Err() != nil {
		result.issue = InspectIssueDeadline
		if providerContext != nil && providerContext.Err() != nil && !errors.Is(providerContext.Err(), context.DeadlineExceeded) ||
			localContext != nil && localContext.Err() != nil && !errors.Is(localContext.Err(), context.DeadlineExceeded) {
			result.issue = InspectIssueCanceled
		}
		return result
	}
	baseBytes := int64(768)
	pathBytes := int64(len(task.key.repository))
	for _, path := range task.paths {
		if int64(len(path.String())) > math.MaxInt64-baseBytes-pathBytes {
			result.issue = InspectIssueResourceAdmission
			return result
		}
		pathBytes += int64(len(path.String()))
	}
	if int64(len(task.paths)) > (math.MaxInt64-baseBytes-pathBytes)/256 {
		result.issue = InspectIssueResourceAdmission
		return result
	}
	baseBytes += pathBytes + int64(len(task.paths))*256
	lease, leaseOK := resultCacheReserve(inspector, baseBytes)
	if !leaseOK {
		result.issue = InspectIssueResourceAdmission
		return result
	}
	result.entry.lease = lease
	if localContext.Err() != nil {
		lease.Release()
		result.entry.lease = nil
		result.issue = InspectIssueDeadline
		if !errors.Is(localContext.Err(), context.DeadlineExceeded) {
			result.issue = InspectIssueCanceled
		}
		return result
	}
	view, acquisitionErr := inspector.dependencies.Comparisons.Compare(providerContext, repository, task.key.original, task.key.head)
	if view == nil {
		lease.Release()
		result.entry.lease = nil
		if kind, ok := ports.ComparisonErrorOf(acquisitionErr); ok {
			result.entry.summary.AcquisitionError = kind.Kind()
			result.fatal = fatalComparisonFailure(kind.Kind())
			result.issue = InspectIssueCollectionIncomplete
		} else if acquisitionErr != nil {
			result.entry.summary.AcquisitionError = ports.ComparisonFailureSource
			result.fatal = true
			result.issue = InspectIssueCollectionIncomplete
		} else {
			result.issue = InspectIssueInvalidResponse
			result.fatal = true
		}
		return result
	}
	defer view.Release()
	if !view.Retained() || !sameRepositoryIdentity(view.Repository(), repository) ||
		view.RequestedOriginal() != task.key.original || view.RequestedHead() != task.key.head {
		lease.Release()
		result.entry.lease = nil
		result.issue = InspectIssueInvalidResponse
		result.fatal = true
		return result
	}
	summary := &result.entry.summary
	summary.ReturnedBase = view.ReturnedBase()
	summary.MergeBase = view.MergeBase()
	summary.ProviderStatus = view.ProviderStatus()
	summary.AheadBy = view.AheadBy()
	summary.BehindBy = view.BehindBy()
	summary.FileListPresent = view.FileListObservation()
	summary.Counts = view.Counts()
	rawFileListCoverage := view.FileListCoverage()
	summary.FileListCoverage = comparisonCoverage(rawFileListCoverage)
	if acquisitionErr != nil {
		if kind, ok := ports.ComparisonErrorOf(acquisitionErr); ok {
			summary.AcquisitionError = kind.Kind()
			result.fatal = fatalComparisonFailure(kind.Kind())
		} else {
			summary.AcquisitionError = ports.ComparisonFailureSource
			result.fatal = true
		}
		result.issue = InspectIssueCollectionIncomplete
	}
	if !validComparisonCounts(summary.Counts, view.FileCount()) || !rawFileListCoverage.Valid() ||
		!validSHAObservation(summary.ReturnedBase) || !validSHAObservation(summary.MergeBase) ||
		!validComparisonStatusObservation(summary.ProviderStatus) || !validNonnegativeObservation(summary.AheadBy) ||
		!validNonnegativeObservation(summary.BehindBy) ||
		summary.FileListPresent.State > domain.ObservationConflicted ||
		summary.FileListPresent.Known() && summary.FileListPresent.Value != ports.ComparisonFilesPresent ||
		!view.Relationship().Valid() {
		clear(summary.Issues)
		summary.Issues = nil
		lease.Release()
		result.entry.lease = nil
		result.issue = InspectIssueInvalidResponse
		result.fatal = true
		return result
	}
	issues := view.Issues()
	const issueBytes = int64(32)
	if int64(len(issues)) > math.MaxInt64/issueBytes || lease.Grow(int64(len(issues))*issueBytes) != nil {
		result.issue = InspectIssueResourceAdmission
	} else {
		for _, issue := range issues {
			summary.Issues = append(summary.Issues, ComparisonIssueSummary{Code: ports.ComparisonIssueCode(safeCode(string(issue.Code))), Count: issue.Count})
		}
	}
	reportedRelationship := view.Relationship()
	verifiedRelationship := ports.VerifyComparisonRelationship(task.key.original, task.key.head, summary.ReturnedBase,
		summary.MergeBase, summary.ProviderStatus, summary.AheadBy, summary.BehindBy)
	if !reportedRelationship.Valid() || reportedRelationship != verifiedRelationship {
		clear(summary.Issues)
		summary.Issues = nil
		lease.Release()
		result.entry.lease = nil
		result.issue = InspectIssueInvalidResponse
		result.fatal = true
		return result
	}
	summary.Relationship = domain.CommitRelationship{
		Kind:           mapCommitRelation(reportedRelationship),
		OriginalCommit: domain.KnownObservation(task.key.original),
		HeadCommit:     domain.KnownObservation(task.key.head),
	}

	fileCount := view.FileCount()
	if fileCount < 0 || fileCount > maximumInspectComparisonRows {
		clear(summary.Issues)
		summary.Issues = nil
		lease.Release()
		result.entry.lease = nil
		result.issue = InspectIssueInvalidResponse
		result.fatal = true
		return result
	}
	const filenameIndexBytes = int64(64)
	if int64(fileCount) > math.MaxInt64/filenameIndexBytes || lease.Grow(int64(fileCount)*filenameIndexBytes) != nil {
		result.issue = InspectIssueResourceAdmission
		return result
	}
	type candidate struct {
		row   ports.ComparisonFileObservation
		count int
	}
	candidates := make(map[string]candidate, len(task.paths))
	filenameCounts := make(map[domain.RepoPath]int, fileCount)
	for _, path := range task.paths {
		candidates[path.String()] = candidate{}
	}
	for rowIndex := 0; rowIndex < fileCount; rowIndex++ {
		if providerContext.Err() != nil || localContext.Err() != nil {
			result.issue = InspectIssueDeadline
			if providerContext.Err() != nil && !errors.Is(providerContext.Err(), context.DeadlineExceeded) ||
				localContext.Err() != nil && !errors.Is(localContext.Err(), context.DeadlineExceeded) {
				result.issue = InspectIssueCanceled
			}
			return result
		}
		row, ok := view.FileAt(rowIndex)
		if !ok {
			clear(summary.Issues)
			summary.Issues = nil
			lease.Release()
			result.entry.lease = nil
			result.issue = InspectIssueInvalidResponse
			result.fatal = true
			return result
		}
		if !validComparisonRowObservations(row) {
			clear(summary.Issues)
			summary.Issues = nil
			lease.Release()
			result.entry.lease = nil
			result.issue = InspectIssueInvalidResponse
			result.fatal = true
			return result
		}
		if row.Filename.Known() {
			filenameCounts[row.Filename.Value]++
		}
		for _, path := range task.paths {
			if !comparisonRowMatchesOldPath(row, path) {
				continue
			}
			key := path.String()
			selected := candidates[key]
			selected.count++
			if selected.count == 1 {
				selected.row = row
			}
			candidates[key] = selected
		}
	}
	result.entry.selected = make(map[string]comparisonSelection, len(task.paths))
	for _, path := range task.paths {
		result.entry.selected[path.String()] = comparisonSelection{file: missingComparisonFile(), patchState: patch.PatchUnavailable}
	}
	for _, path := range task.paths {
		selected := candidates[path.String()]
		selection := comparisonSelection{file: missingComparisonFile(), patchState: patch.PatchUnavailable}
		if selected.count == 1 {
			selection = normalizeSelectedComparison(selected.row, path)
		} else if selected.count > 1 {
			selection.file = domain.FileComparisonObservation{
				Status:          domain.ConflictedObservation[domain.ComparisonFileChange](),
				OriginalPath:    domain.KnownObservation(path),
				DestinationPath: domain.ConflictedObservation[domain.RepoPath](),
			}
			selection.patchState = patch.PatchConflicted
		}
		if selection.file.Status.Known() && selection.file.Status.Value == domain.ComparisonFileChangeRenamed &&
			selection.file.DestinationPath.Known() && filenameCounts[selection.file.DestinationPath.Value] > 1 {
			selection.file.Status = domain.ConflictedObservation[domain.ComparisonFileChange]()
			selection.file.DestinationPath = domain.ConflictedObservation[domain.RepoPath]()
			selection.patchState = patch.PatchConflicted
		}
		if selection.patchState == patch.PatchSelected && selected.count == 1 {
			patchObservation := selected.row.Patch
			if patchObservation.Known() {
				selection.patchSize = len(patchObservation.Value)
				if selection.patchSize > patch.MaxPatchBytes {
					selection.patchState = patch.PatchLimited
					result.issue = InspectIssueResourceAdmission
				} else if leaseOK && lease.Grow(int64(selection.patchSize)) == nil {
					selection.patchBytes = []byte(patchObservation.Value)
				} else {
					selection.patchState = patch.PatchLimited
					result.issue = InspectIssueResourceAdmission
				}
			}
		}
		result.entry.selected[path.String()] = selection
	}
	result.valid = true
	if acquisitionErr != nil {
		result.valid = false
	}
	return result
}

func resultCacheReserve(inspector *Inspector, bytes int64) (ports.ReconciliationLease, bool) {
	if inspector == nil || bytes < 0 {
		return nil, false
	}
	lease, err := inspector.dependencies.Admission.Reserve(bytes)
	if err != nil || lease == nil {
		if lease != nil {
			lease.Release()
		}
		return nil, false
	}
	return lease, true
}

func missingComparisonFile() domain.FileComparisonObservation {
	return domain.FileComparisonObservation{
		Status:          domain.MissingObservation[domain.ComparisonFileChange](),
		OriginalPath:    domain.MissingObservation[domain.RepoPath](),
		DestinationPath: domain.MissingObservation[domain.RepoPath](),
	}
}

func validComparisonCounts(counts ports.ComparisonFileCounts, fileCount int) bool {
	return fileCount >= 0 && counts.Examined >= 0 && counts.Retained >= 0 && counts.Invalid >= 0 &&
		counts.Duplicates >= 0 && counts.Conflicted >= 0 && counts.Retained == int64(fileCount) &&
		counts.Retained <= counts.Examined && counts.Invalid <= counts.Examined &&
		counts.Duplicates <= counts.Examined && counts.Conflicted <= counts.Examined
}

func validObservationState[T any](observation domain.Observation[T]) bool {
	return observation.State <= domain.ObservationConflicted
}

func validSHAObservation(observation domain.Observation[domain.SHA]) bool {
	return validObservationState(observation) && (!observation.Known() || observation.Value.Valid())
}

func validNonnegativeObservation(observation domain.Observation[int64]) bool {
	return validObservationState(observation) && (!observation.Known() || observation.Value >= 0)
}

func validComparisonStatusObservation(observation domain.Observation[ports.ComparisonProviderStatus]) bool {
	return validObservationState(observation) && (!observation.Known() || observation.Value.Valid())
}

func validComparisonRowObservations(row ports.ComparisonFileObservation) bool {
	return validObservationState(row.Filename) && (!row.Filename.Known() || row.Filename.Value.Valid()) &&
		validObservationState(row.PreviousFilename) && (!row.PreviousFilename.Known() || row.PreviousFilename.Value.Valid()) &&
		validObservationState(row.Status) && (!row.Status.Known() || row.Status.Value.Valid()) &&
		validNonnegativeObservation(row.Additions) && validNonnegativeObservation(row.Deletions) &&
		validNonnegativeObservation(row.Changes) && validObservationState(row.Patch) && validSHAObservation(row.BlobSHA)
}

func sameRepositoryIdentity(left, right ports.PublicRepositoryIdentity) bool {
	if !left.Valid() || !right.Valid() {
		return false
	}
	return left.Target().SameRepository(right.Target())
}

func comparisonCoverage(coverage ports.ComparisonFileListCoverage) domain.ComparisonFileListCoverage {
	switch coverage {
	case ports.ComparisonFileListNotTruncatedObserved:
		return domain.ComparisonFileListNotTruncated
	case ports.ComparisonFileListPotentiallyTruncated:
		return domain.ComparisonFileListPotentiallyTruncated
	default:
		return domain.ComparisonFileListUnknown
	}
}

func mapCommitRelation(relationship ports.VerifiedRelationship) domain.CommitRelation {
	switch relationship {
	case ports.VerifiedRelationshipIdentical:
		return domain.CommitRelationIdentical
	case ports.VerifiedRelationshipAncestor:
		return domain.CommitRelationAncestor
	default:
		return domain.CommitRelationUnknown
	}
}

func fatalComparisonFailure(kind ports.ComparisonFailureKind) bool {
	switch kind {
	case ports.ComparisonFailureInvalidIdentity, ports.ComparisonFailureInvalidSHA,
		ports.ComparisonFailureInvalidContext, ports.ComparisonFailureInvalidResponse,
		ports.ComparisonFailureAuthenticationMissing,
		ports.ComparisonFailureAuthenticationRejected, ports.ComparisonFailureUnsafeDestination,
		ports.ComparisonFailureUnsafeRedirect, ports.ComparisonFailureTransportSecurity:
		return true
	default:
		return false
	}
}

func comparisonRowMatchesOldPath(file ports.ComparisonFileObservation, path domain.RepoPath) bool {
	if file.Status.Known() && file.Status.Value == ports.ComparisonFileStatusRenamed {
		return file.PreviousFilename.Known() && file.PreviousFilename.Value == path
	}
	if file.Status.Known() && file.Status.Value != ports.ComparisonFileStatusRenamed {
		return file.Filename.Known() && file.Filename.Value == path
	}
	return file.Filename.Known() && file.Filename.Value == path ||
		file.PreviousFilename.Known() && file.PreviousFilename.Value == path
}

func normalizeSelectedComparison(file ports.ComparisonFileObservation, path domain.RepoPath) comparisonSelection {
	selection := comparisonSelection{
		file: domain.FileComparisonObservation{
			OriginalPath:    domain.KnownObservation(path),
			DestinationPath: domain.MissingObservation[domain.RepoPath](),
		},
		patchState: patchStateFromObservation(file.Patch),
		additions:  file.Additions, deletions: file.Deletions, changes: file.Changes,
		blobSHA: file.BlobSHA,
	}
	if file.Conflicted || file.Status.State == domain.ObservationConflicted ||
		file.Filename.State == domain.ObservationConflicted || file.PreviousFilename.State == domain.ObservationConflicted {
		selection.file.Status = domain.ConflictedObservation[domain.ComparisonFileChange]()
		selection.file.DestinationPath = domain.ConflictedObservation[domain.RepoPath]()
		selection.patchState = patch.PatchConflicted
		return selection
	}
	if !file.Status.Known() || !file.Status.Value.Valid() {
		selection.file.Status = comparisonStatusObservation(file.Status)
		return selection
	}
	switch file.Status.Value {
	case ports.ComparisonFileStatusModified:
		selection.file.Status = domain.KnownObservation(domain.ComparisonFileChangeModified)
	case ports.ComparisonFileStatusRemoved:
		selection.file.Status = domain.KnownObservation(domain.ComparisonFileChangeRemoved)
	case ports.ComparisonFileStatusRenamed:
		if !file.PreviousFilename.Known() || file.PreviousFilename.Value != path ||
			!file.Filename.Known() || file.Filename.Value == path {
			selection.file.Status = domain.ConflictedObservation[domain.ComparisonFileChange]()
			selection.file.DestinationPath = domain.ConflictedObservation[domain.RepoPath]()
			selection.patchState = patch.PatchConflicted
			return selection
		}
		selection.file.Status = domain.KnownObservation(domain.ComparisonFileChangeRenamed)
		selection.file.DestinationPath = domain.KnownObservation(file.Filename.Value)
	default:
		selection.file.Status = domain.InvalidObservation[domain.ComparisonFileChange]()
	}
	return selection
}

func patchStateFromObservation(observation domain.Observation[string]) patch.PatchInputState {
	switch observation.State {
	case domain.ObservationValid:
		return patch.PatchSelected
	case domain.ObservationMissing, domain.ObservationNull:
		return patch.PatchMissing
	case domain.ObservationLimited:
		return patch.PatchLimited
	case domain.ObservationUnsupported:
		return patch.PatchUnsupported
	case domain.ObservationConflicted:
		return patch.PatchConflicted
	default:
		return patch.PatchUnavailable
	}
}

func comparisonStatusObservation(observation domain.Observation[ports.ComparisonFileStatus]) domain.Observation[domain.ComparisonFileChange] {
	switch observation.State {
	case domain.ObservationUnknown:
		return domain.UnknownObservation[domain.ComparisonFileChange]()
	case domain.ObservationMissing:
		return domain.MissingObservation[domain.ComparisonFileChange]()
	case domain.ObservationNull:
		return domain.NullObservation[domain.ComparisonFileChange]()
	case domain.ObservationInvalid:
		return domain.InvalidObservation[domain.ComparisonFileChange]()
	case domain.ObservationLimited:
		return domain.LimitedObservation[domain.ComparisonFileChange]()
	case domain.ObservationErrorAffected:
		return domain.ErrorAffectedObservation[domain.ComparisonFileChange]()
	case domain.ObservationUnsupported:
		return domain.UnsupportedObservation[domain.ComparisonFileChange]()
	case domain.ObservationConflicted:
		return domain.ConflictedObservation[domain.ComparisonFileChange]()
	default:
		return domain.InvalidObservation[domain.ComparisonFileChange]()
	}
}

func (inspector *Inspector) readEvidenceGroup(cache *inspectCache, resultLease ports.ReconciliationLease,
	providerContext, localContext context.Context, repository ports.PublicRepositoryIdentity,
	group evidenceGroup, contentRequired map[fileKey]bool) evidenceGroupResult {
	result := evidenceGroupResult{group: group, contentEqual: domain.UnknownObservation[bool]()}
	if providerContext == nil || localContext == nil {
		result.issue = InspectIssueCanceled
		return result
	}
	if providerContext.Err() != nil || localContext.Err() != nil {
		if providerContext.Err() != nil {
			result.issue = deadlineIssue(providerContext)
		} else {
			result.issue = deadlineIssue(localContext)
		}
		return result
	}
	oldKey := fileKey{repository: group.key.repository, commit: group.key.original, path: group.path.String()}
	headKey := fileKey{repository: group.key.repository, commit: group.key.head, path: group.path.String()}
	old, releaseOld, oldOK := inspector.readFile(cache, providerContext, localContext, repository, oldKey, contentRequired[oldKey])
	if releaseOld != nil {
		defer releaseOld()
	}
	if !oldOK && localContext.Err() != nil {
		result.issue = deadlineIssue(localContext)
	}
	var summaryOK bool
	result.old, summaryOK = fileSummary(old, resultLease)
	if !summaryOK {
		result.resourceLimited = true
	}
	if old != nil && old.fatal {
		result.fatal = true
		result.issue = InspectIssueFatalAcquisition
		return result
	}
	if providerContext.Err() != nil {
		result.issue = InspectIssueDeadline
		if !errors.Is(providerContext.Err(), context.DeadlineExceeded) {
			result.issue = InspectIssueCanceled
		}
		return result
	}
	head, releaseHead, headOK := inspector.readFile(cache, providerContext, localContext, repository, headKey, contentRequired[headKey])
	if releaseHead != nil {
		defer releaseHead()
	}
	if !headOK && localContext.Err() != nil {
		result.issue = deadlineIssue(localContext)
	}
	result.head, summaryOK = fileSummary(head, resultLease)
	if !summaryOK {
		result.resourceLimited = true
	}
	if head != nil && head.fatal {
		result.fatal = true
		result.issue = InspectIssueFatalAcquisition
		return result
	}
	if providerContext.Err() != nil {
		result.issue = InspectIssueDeadline
		if !errors.Is(providerContext.Err(), context.DeadlineExceeded) {
			result.issue = InspectIssueCanceled
		}
		return result
	}
	if group.destination.Known() {
		destinationKey := fileKey{repository: group.key.repository, commit: group.key.head,
			path: group.destination.Value.String()}
		destination, releaseDestination, destinationOK := inspector.readFile(cache, providerContext, localContext, repository, destinationKey,
			contentRequired[destinationKey])
		if releaseDestination != nil {
			defer releaseDestination()
		}
		result.dest, summaryOK = fileSummary(destination, resultLease)
		if !summaryOK {
			result.resourceLimited = true
		}
		if destination != nil && destination.fatal {
			result.fatal = true
		}
		if destination != nil && destination.resourceLimited {
			result.resourceLimited = true
		}
		if destination != nil {
			result.issue = mergeFailureDiagnostic(result.issue, destination.summary.Failure)
		}
		if !destinationOK && providerContext.Err() != nil {
			result.issue = deadlineIssue(providerContext)
		} else if !destinationOK && localContext.Err() != nil {
			result.issue = deadlineIssue(localContext)
		}
	}
	if old != nil && old.fatal || head != nil && head.fatal {
		result.fatal = true
	}
	if old != nil && old.resourceLimited || head != nil && head.resourceLimited {
		result.resourceLimited = true
	}
	for _, snapshot := range []*fileSnapshot{old, head} {
		if snapshot != nil {
			result.issue = mergeFailureDiagnostic(result.issue, snapshot.summary.Failure)
		}
	}
	if old != nil && old.resourceLimited || head != nil && head.resourceLimited {
		result.resourceLimited = true
	}
	if providerContext.Err() != nil {
		result.issue = InspectIssueDeadline
		if !errors.Is(providerContext.Err(), context.DeadlineExceeded) {
			result.issue = InspectIssueCanceled
		}
	}
	result.contentEqual = exactEndpointContentEquality(localContext, old, head, group.key.original,
		group.key.head, group.path)

	result.patchResult = domain.PatchResult{}
	if !result.fatal && groupNeedsExactContent(group) &&
		!selectedFileRequiresFileLevelEvidence(group.comparison.SelectedFile) && old != nil && head != nil {
		var patchLimited bool
		result.patchResult, result.patchFailure, patchLimited = inspector.verifyPatch(cache, resultLease, localContext,
			group, old, head, result.contentEqual.Known() && result.contentEqual.Value)
		result.resourceLimited = result.resourceLimited || patchLimited
	}
	if result.resourceLimited && result.issue == "" {
		result.issue = InspectIssueResourceAdmission
	}
	result.evidences = make([]domain.Evidence, len(group.anchors))
	result.correlated = make([]bool, len(group.anchors))
	for anchorIndex, anchor := range group.anchors {
		if localContext.Err() != nil || providerContext.Err() != nil {
			result.issue = deadlineIssue(localContext)
			if providerContext.Err() != nil {
				result.issue = deadlineIssue(providerContext)
			}
			continue
		}
		estimate, ok := estimateCorrelationRetention(result.patchResult, group.selected)
		if !ok || resultLease == nil || resultLease.Grow(estimate) != nil {
			result.resourceLimited = true
			result.issue = InspectIssueResourceAdmission
			continue
		}
		if localContext.Err() != nil || providerContext.Err() != nil {
			result.issue = deadlineIssue(localContext)
			if providerContext.Err() != nil {
				result.issue = deadlineIssue(providerContext)
			}
			continue
		}
		input := domain.CorrelationInput{
			Anchor:           anchor,
			Relationship:     group.comparison.Relationship,
			OriginalFile:     result.old.Observation,
			HeadFile:         result.head.Observation,
			DestinationFile:  result.dest.Observation,
			FileContentEqual: result.contentEqual,
			ComparisonFile:   group.comparison.SelectedFile,
			ComparisonFiles:  group.comparison.FileListCoverage,
			Patch:            result.patchResult,
			Limitations:      anchor.Limitations,
		}
		result.evidences[anchorIndex] = domain.Correlate(input)
		result.correlated[anchorIndex] = true
	}
	return result
}

func exactEndpointContentEquality(ctx context.Context, old, head *fileSnapshot,
	oldCommit, headCommit domain.SHA, path domain.RepoPath) domain.Observation[bool] {
	if ctx == nil || ctx.Err() != nil || old == nil || head == nil || !old.contentAvailable || !head.contentAvailable {
		return domain.UnknownObservation[bool]()
	}
	for _, endpoint := range []struct {
		snapshot *fileSnapshot
		commit   domain.SHA
	}{{old, oldCommit}, {head, headCommit}} {
		file := endpoint.snapshot.summary.Observation
		if file.Identity != domain.EndpointIdentityRegularFile || file.Text != domain.EndpointTextSupported ||
			!file.Commit.Known() || file.Commit.Value != endpoint.commit || !file.Path.Known() || file.Path.Value != path ||
			!file.Blob.Known() || !file.Blob.Value.Valid() {
			return domain.UnknownObservation[bool]()
		}
	}
	if len(old.content) != len(head.content) {
		return domain.KnownObservation(false)
	}
	const compareChunk = 32 * 1024
	for start := 0; start < len(old.content); start += compareChunk {
		if ctx.Err() != nil {
			return domain.UnknownObservation[bool]()
		}
		end := start + compareChunk
		if end > len(old.content) {
			end = len(old.content)
		}
		for index := start; index < end; index++ {
			if old.content[index] != head.content[index] {
				return domain.KnownObservation(false)
			}
		}
	}
	return domain.KnownObservation(true)
}

func estimateCorrelationRetention(patchResult domain.PatchResult, selected comparisonSelection) (int64, bool) {
	bytes := inspectEvidenceBaseBytes
	if patchResult.HasVerifiedFacts() && patchResult.Verification() == domain.PatchLineReconstructionVerified {
		if !selected.additions.Known() || !selected.deletions.Known() || selected.additions.Value < 0 || selected.deletions.Value < 0 {
			return 0, false
		}
		// A deletion can add at most one interval; an insertion can add at most
		// one boundary. The factors cover temporary getter copies and retained
		// Evidence slices without allocating to discover their exact lengths.
		if selected.deletions.Value > (math.MaxInt64-bytes)/64 {
			return 0, false
		}
		bytes += selected.deletions.Value * 64
		if selected.additions.Value > (math.MaxInt64-bytes)/32 {
			return 0, false
		}
		bytes += selected.additions.Value * 32
	}
	return bytes, true
}

func deadlineIssue(ctx context.Context) InspectDiagnosticCode {
	if ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return InspectIssueDeadline
	}
	return InspectIssueCanceled
}

func (inspector *Inspector) readFile(cache *inspectCache, providerContext, localContext context.Context,
	repository ports.PublicRepositoryIdentity, key fileKey, requireContent bool) (*fileSnapshot, func(), bool) {
	if cache == nil || providerContext == nil || localContext == nil {
		return nil, nil, false
	}
	if providerContext.Err() != nil || localContext.Err() != nil {
		return nil, nil, false
	}
	return cache.file(localContext, key, func(context.Context) (*fileSnapshot, bool) {
		if providerContext.Err() != nil || localContext.Err() != nil {
			return nil, false
		}
		return inspector.readFileSnapshot(providerContext, repository, key, requireContent)
	})
}

func (inspector *Inspector) readFileSnapshot(ctx context.Context, repository ports.PublicRepositoryIdentity,
	key fileKey, requireContent bool) (*fileSnapshot, bool) {
	unknown := FileEvidenceSummary{
		Observation: domain.ImmutableFileObservation{
			Commit: domain.UnknownObservation[domain.SHA](), Path: domain.UnknownObservation[domain.RepoPath](),
			Identity: domain.EndpointIdentityUnknown, Text: domain.EndpointTextUnknown,
			Blob: domain.UnknownObservation[domain.SHA](), LineCount: domain.UnknownObservation[int64](),
		},
		RootTreeSHA:     domain.UnknownObservation[domain.SHA](),
		TerminalEntry:   domain.UnknownObservation[ports.FileTreeEntry](),
		ExpectedBlobSHA: domain.UnknownObservation[domain.SHA](),
		ReturnedBlobSHA: domain.UnknownObservation[domain.SHA](),
		ReportedSize:    domain.UnknownObservation[int64](), DecodedSize: domain.UnknownObservation[int64](),
		TrailingNewline: domain.UnknownObservation[bool](),
	}
	version, acquisitionErr := inspector.dependencies.Blobs.ReadFile(ctx, repository, key.commit, mustRepoPath(key.path))
	snapshot := &fileSnapshot{summary: unknown}
	if acquisitionErr != nil {
		if kind, ok := ports.BlobErrorOf(acquisitionErr); ok {
			snapshot.summary.Failure = kind.Kind()
			snapshot.fatal = fatalBlobFailure(kind.Kind())
		} else {
			snapshot.summary.Failure = ports.BlobFailureSource
			snapshot.fatal = true
		}
	}
	if version == nil {
		if acquisitionErr == nil {
			snapshot.summary.Failure = ports.BlobFailureInvalidMetadata
			snapshot.fatal = true
		}
		return snapshot, false
	}
	defer version.Release()
	if !version.Retained() || !sameRepositoryIdentity(version.Repository(), repository) ||
		version.RequestedCommit() != key.commit || version.RequestedPath().String() != key.path {
		snapshot.summary.Failure = ports.BlobFailureInvalidMetadata
		snapshot.fatal = true
		return snapshot, false
	}
	if !version.IdentityState().Valid() || !version.ContentState().Valid() || !version.Provenance().Valid() ||
		version.TraversalCount() < 0 || version.TraversalCount() > len(strings.Split(key.path, "/")) {
		snapshot.summary.Failure = ports.BlobFailureInvalidMetadata
		snapshot.fatal = true
		return snapshot, false
	}
	snapshot.summary.RootTreeSHA = version.RootTreeSHA()
	snapshot.summary.TerminalEntry = version.TerminalEntry()
	snapshot.summary.TraversalCount = version.TraversalCount()
	snapshot.summary.Provenance = version.Provenance()
	snapshot.summary.ExpectedBlobSHA = version.ExpectedBlobSHA()
	snapshot.summary.ReturnedBlobSHA = version.ReturnedBlobSHA()
	snapshot.summary.ReportedSize = version.ReportedSize()
	snapshot.summary.DecodedSize = version.DecodedSize()
	snapshot.summary.TrailingNewline = version.TrailingNewline()
	snapshot.summary.ContentState = version.ContentState()
	if !validFileVersionObservations(version, key.path) {
		snapshot.summary.Failure = ports.BlobFailureInvalidMetadata
		snapshot.fatal = true
		return snapshot, false
	}
	if acquisitionErr == nil {
		snapshot.summary.Failure = ""
	}
	returnedCommit := version.ReturnedCommitSHA()
	identityValid := returnedCommit.Known() && returnedCommit.Value.Valid() && returnedCommit.Value == key.commit &&
		snapshot.summary.RootTreeSHA.Known() && snapshot.summary.RootTreeSHA.Value.Valid()
	if identityValid {
		snapshot.summary.Observation.Commit = domain.KnownObservation(key.commit)
		snapshot.summary.Observation.Path = domain.KnownObservation(mustRepoPath(key.path))
	} else if returnedCommit.State == domain.ObservationConflicted {
		snapshot.summary.Observation.Commit = domain.ConflictedObservation[domain.SHA]()
		snapshot.summary.Observation.Path = domain.ConflictedObservation[domain.RepoPath]()
		snapshot.summary.Observation.Identity = domain.EndpointIdentityConflicted
		snapshot.summary.Failure = ports.BlobFailureCommitIdentityConflict
		snapshot.fatal = true
	} else if returnedCommit.Known() && returnedCommit.Value != key.commit {
		snapshot.summary.Observation.Commit = domain.ConflictedObservation[domain.SHA]()
		snapshot.summary.Observation.Path = domain.ConflictedObservation[domain.RepoPath]()
		snapshot.summary.Observation.Identity = domain.EndpointIdentityConflicted
		snapshot.summary.Failure = ports.BlobFailureCommitIdentityConflict
		snapshot.fatal = true
	} else {
		snapshot.summary.Observation.Commit = returnedCommit
	}
	snapshot.summary.Observation.LineCount = version.LineCount()
	if identityValid {
		switch version.IdentityState() {
		case ports.FileIdentityRegularFile:
			snapshot.summary.Observation.Identity = domain.EndpointIdentityRegularFile
		case ports.FileIdentityPathAbsent:
			if snapshot.summary.Failure == ports.BlobFailurePathAbsent ||
				hasBlobFailure(version.Limitations(), ports.BlobFailurePathAbsent) {
				snapshot.summary.Observation.Identity = domain.EndpointIdentityPathAbsent
			}
		case ports.FileIdentityUnsupportedObject:
			snapshot.summary.Observation.Identity = domain.EndpointIdentityUnsupportedObject
		default:
			snapshot.summary.Observation.Identity = domain.EndpointIdentityUnknown
		}
	}
	if snapshot.summary.Observation.Identity == domain.EndpointIdentityRegularFile {
		snapshot.summary.Observation.Blob = verifiedBlobObservation(version.VerifiedBlobSHA())
	} else if version.VerifiedBlobSHA().Known() {
		snapshot.summary.Observation.Identity = domain.EndpointIdentityConflicted
		snapshot.summary.Failure = ports.BlobFailureConflictingObservation
		snapshot.fatal = true
	}
	if snapshot.summary.Observation.Identity == domain.EndpointIdentityRegularFile {
		switch version.ContentState() {
		case ports.FileContentVerifiedSupportedText:
			snapshot.summary.Observation.Text = domain.EndpointTextSupported
		case ports.FileContentVerifiedUnsupportedText:
			snapshot.summary.Observation.Text = domain.EndpointTextUnsupported
		}
	}
	metadataValid := identityValid && (snapshot.summary.Observation.Identity == domain.EndpointIdentityRegularFile ||
		snapshot.summary.Observation.Identity == domain.EndpointIdentityPathAbsent ||
		snapshot.summary.Observation.Identity == domain.EndpointIdentityUnsupportedObject)
	if acquisitionErr == nil && !metadataValid {
		snapshot.summary.Failure = ports.BlobFailureInvalidMetadata
		snapshot.fatal = true
	}
	baseBytes, sizeOK := estimateCacheEntryBytes(key)
	if !sizeOK {
		snapshot.resourceLimited = true
		snapshot.summary.Failure = ports.BlobFailureResourceLimit
		return snapshot, false
	}
	lease, reserveErr := inspector.dependencies.Admission.Reserve(baseBytes)
	if reserveErr != nil || lease == nil {
		if lease != nil {
			lease.Release()
		}
		snapshot.resourceLimited = true
		snapshot.summary.Failure = ports.BlobFailureResourceLimit
		return snapshot, false
	}
	snapshot.lease = lease
	limitations := version.Limitations()
	const bytesPerFailure = int64(16)
	if int64(len(limitations)) > math.MaxInt64/bytesPerFailure ||
		lease.Grow(int64(len(limitations))*bytesPerFailure) != nil {
		snapshot.resourceLimited = true
		snapshot.summary.Failure = ports.BlobFailureResourceLimit
	} else {
		snapshot.summary.Limitations = limitations
	}
	contentState := version.ContentState()
	decodedSize := version.DecodedSize()
	if metadataValid && snapshot.summary.Observation.Identity == domain.EndpointIdentityRegularFile &&
		snapshot.summary.Observation.Blob.Known() &&
		contentState == ports.FileContentVerifiedSupportedText && requireContent && decodedSize.Known() &&
		decodedSize.Value >= 0 && decodedSize.Value <= patch.MaxEndpointBytes {
		if lease.Grow(decodedSize.Value) != nil {
			snapshot.resourceLimited = true
			snapshot.summary.Failure = ports.BlobFailureResourceLimit
			return snapshot, false
		}
		content, available := version.ContentCopy()
		if available && int64(len(content)) == decodedSize.Value {
			snapshot.content = content
			snapshot.contentAvailable = true
		} else {
			clear(content)
			if !available {
				snapshot.summary.Failure = ports.BlobFailureMissingContent
			} else {
				snapshot.summary.Failure = ports.BlobFailureSizeMismatch
				snapshot.fatal = true
			}
		}
	}
	pathAbsenceVerified := snapshot.summary.Observation.Identity == domain.EndpointIdentityPathAbsent &&
		(snapshot.summary.Failure == ports.BlobFailurePathAbsent || hasBlobFailure(limitations, ports.BlobFailurePathAbsent))
	regularFileVerified := snapshot.summary.Observation.Identity == domain.EndpointIdentityRegularFile &&
		snapshot.summary.Observation.Blob.Known() && (version.ContentState() == ports.FileContentVerifiedUnsupportedText ||
		version.ContentState() == ports.FileContentVerifiedSupportedText && (snapshot.contentAvailable || !requireContent))
	cacheable := !snapshot.resourceLimited && (pathAbsenceVerified || acquisitionErr == nil && metadataValid &&
		(version.IdentityState() == ports.FileIdentityUnsupportedObject || regularFileVerified) &&
		version.IdentityState().Valid() && version.ContentState().Valid())
	if !cacheable {
		if snapshot.summary.Failure == "" {
			snapshot.summary.Failure = ports.BlobFailureInvalidMetadata
		}
	}
	return snapshot, cacheable
}

func validFileVersionObservations(version ports.FileVersion, exactPath string) bool {
	if version == nil || !validSHAObservation(version.ReturnedCommitSHA()) ||
		!validSHAObservation(version.RootTreeSHA()) || !validSHAObservation(version.ExpectedBlobSHA()) ||
		!validSHAObservation(version.ReturnedBlobSHA()) || !validSHAObservation(version.VerifiedBlobSHA()) ||
		!validNonnegativeObservation(version.ReportedSize()) || !validNonnegativeObservation(version.DecodedSize()) ||
		!validNonnegativeObservation(version.LineCount()) || !validObservationState(version.TrailingNewline()) {
		return false
	}
	terminal := version.TerminalEntry()
	if !validObservationState(terminal) {
		return false
	}
	if version.IdentityState() == ports.FileIdentityRegularFile && !terminal.Known() ||
		version.IdentityState() == ports.FileIdentityPathAbsent && terminal.State != domain.ObservationMissing {
		return false
	}
	if !terminal.Known() {
		return true
	}
	entry := terminal.Value
	segments := strings.Split(exactPath, "/")
	if entry.PathSegment == "" || len(segments) == 0 || entry.PathSegment != segments[len(segments)-1] ||
		!entry.Mode.Valid() || !entry.Type.Valid() || !entry.ObjectSHA.Valid() {
		return false
	}
	if version.IdentityState() == ports.FileIdentityRegularFile {
		if (entry.Mode != ports.GitFileModeRegular && entry.Mode != ports.GitFileModeExecutable) ||
			entry.Type != ports.GitObjectTypeBlob || !version.ExpectedBlobSHA().Known() ||
			version.ExpectedBlobSHA().Value != entry.ObjectSHA ||
			version.VerifiedBlobSHA().Known() && version.VerifiedBlobSHA().Value != entry.ObjectSHA {
			return false
		}
	}
	return true
}

func mustRepoPath(value string) domain.RepoPath {
	path, _ := domain.NewRepoPath(value)
	return path
}

func verifiedBlobObservation(observation domain.Observation[domain.SHA]) domain.Observation[domain.SHA] {
	if observation.State == domain.ObservationValid && !observation.Value.Valid() {
		return domain.InvalidObservation[domain.SHA]()
	}
	return observation
}

func hasBlobFailure(failures []ports.BlobFailureKind, want ports.BlobFailureKind) bool {
	for _, failure := range failures {
		if failure == want {
			return true
		}
	}
	return false
}

func fileSummary(snapshot *fileSnapshot, resultLease ports.ReconciliationLease) (FileEvidenceSummary, bool) {
	if snapshot == nil {
		return FileEvidenceSummary{}, true
	}
	summary := snapshot.summary
	if len(summary.Limitations) == 0 {
		return summary, true
	}
	const bytesPerFailure = int64(16)
	if int64(len(summary.Limitations)) > math.MaxInt64/bytesPerFailure || resultLease == nil ||
		resultLease.Grow(int64(len(summary.Limitations))*bytesPerFailure) != nil {
		summary.Limitations = nil
		return summary, false
	}
	summary.Limitations = append([]ports.BlobFailureKind(nil), summary.Limitations...)
	return summary, true
}

func fatalBlobFailure(kind ports.BlobFailureKind) bool {
	switch kind {
	case ports.BlobFailureInvalidInput, ports.BlobFailureCommitIdentityInvalid,
		ports.BlobFailureCommitIdentityConflict, ports.BlobFailureTreeIdentityInvalid,
		ports.BlobFailureTreeIdentityConflict, ports.BlobFailureInvalidMetadata,
		ports.BlobFailureConflictingObservation, ports.BlobFailureBlobHashMismatch,
		ports.BlobFailureAuthenticationMissing, ports.BlobFailureAuthenticationRejected,
		ports.BlobFailureUnsafeDestination, ports.BlobFailureUnsafeRedirect,
		ports.BlobFailureTransportSecurity:
		return true
	default:
		return false
	}
}

func mergeFailureDiagnostic(current InspectDiagnosticCode, kind ports.BlobFailureKind) InspectDiagnosticCode {
	if kind == "" || kind == ports.BlobFailurePathAbsent {
		return current
	}
	switch kind {
	case ports.BlobFailureResourceLimit:
		return InspectIssueResourceAdmission
	case ports.BlobFailureCanceled:
		return InspectIssueCanceled
	case ports.BlobFailureDeadline:
		return InspectIssueDeadline
	default:
		if current == InspectIssueResourceAdmission || current == InspectIssueCanceled || current == InspectIssueDeadline {
			return current
		}
		return InspectIssueCollectionIncomplete
	}
}

func (inspector *Inspector) verifyPatch(cache *inspectCache, resultLease ports.ReconciliationLease,
	ctx context.Context, group evidenceGroup, old, head *fileSnapshot, endpointsEqual bool) (domain.PatchResult, patch.VerificationFailure, bool) {
	key := patchKey{repository: group.key.repository, original: group.key.original, head: group.key.head,
		path: group.path.String(), algorithmVersion: inspectPatchAlgorithmVersion}
	if cached, ok := cache.patch(key); ok {
		return cached.result, "", false
	}
	if ctx == nil || ctx.Err() != nil {
		if ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return domain.PatchResult{}, patch.VerifyFailureDeadline, false
		}
		return domain.PatchResult{}, patch.VerifyFailureCanceled, false
	}
	replayPatchSize := group.selected.patchSize
	if endpointsEqual {
		// Verify checks eligible endpoint bytes before parsing the selected patch.
		replayPatchSize = 0
	}
	estimate, ok := estimatePatchReplayBytes(replayPatchSize)
	if !ok {
		return domain.PatchResult{}, patch.VerifyFailureResourceLimit, true
	}
	factBytes, ok := estimateVerifiedPatchBytes(group.selected, endpointsEqual)
	if !ok {
		return domain.PatchResult{}, patch.VerifyFailureResourceLimit, true
	}
	workspaceLease, err := inspector.dependencies.Admission.Reserve(estimate)
	if err != nil || workspaceLease == nil {
		if workspaceLease != nil {
			workspaceLease.Release()
		}
		return domain.PatchResult{}, patch.VerifyFailureResourceLimit, true
	}
	defer workspaceLease.Release()
	factLease, err := inspector.dependencies.Admission.Reserve(factBytes)
	if err != nil || factLease == nil {
		if factLease != nil {
			factLease.Release()
		}
		return domain.PatchResult{}, patch.VerifyFailureResourceLimit, true
	}
	factLeaseOwned := true
	defer func() {
		if factLeaseOwned {
			factLease.Release()
		}
	}()
	input := patch.VerificationInput{
		Old: endpointInput(old), Head: endpointInput(head),
		Patch:     patch.NewPatchInput(group.selected.patchState, group.selected.patchBytes),
		Additions: group.selected.additions, Deletions: group.selected.deletions,
		Changes: group.selected.changes,
	}
	inspector.replayCalls.Add(1)
	verified, diagnostic := patch.Verify(ctx, input)
	if diagnostic != nil {
		if verified.HasVerifiedFacts() && (resultLease == nil || resultLease.Grow(factBytes) != nil) {
			return domain.PatchResult{}, patch.VerifyFailureResourceLimit, true
		}
		return verified, diagnostic.Kind(), false
	}
	if !verified.HasVerifiedFacts() {
		return verified, patch.VerifyFailureInvalidResponse, false
	}
	if !cache.putPatch(key, patchCacheEntry{result: verified, lease: factLease}) {
		factLeaseOwned = false // putPatch releases a lease it cannot retain.
		if resultLease == nil || resultLease.Grow(factBytes) != nil {
			return domain.PatchResult{}, patch.VerifyFailureResourceLimit, true
		}
		return verified, "", true
	}
	factLeaseOwned = false
	return verified, "", false
}

func estimateVerifiedPatchBytes(selected comparisonSelection, endpointsEqual bool) (int64, bool) {
	const base = int64(256)
	const perDeletion = int64(48)
	const perAddition = int64(24)
	bytes := base
	if endpointsEqual {
		return bytes, true
	}
	if selected.additions.Known() && selected.additions.Value >= 0 {
		if selected.additions.Value > (math.MaxInt64-bytes)/perAddition {
			return 0, false
		}
		bytes += selected.additions.Value * perAddition
	}
	if selected.deletions.Known() && selected.deletions.Value >= 0 {
		if selected.deletions.Value > (math.MaxInt64-bytes)/perDeletion {
			return 0, false
		}
		bytes += selected.deletions.Value * perDeletion
	}
	return bytes, true
}

func endpointInput(snapshot *fileSnapshot) patch.EndpointInput {
	if snapshot == nil {
		return patch.NewEndpointInput(patch.EndpointUnavailable, patch.EndpointEligibilityUnknown, nil)
	}
	file := snapshot.summary.Observation
	switch file.Identity {
	case domain.EndpointIdentityConflicted:
		return patch.NewEndpointInput(patch.EndpointUnavailable, patch.EndpointIdentityConflict, nil)
	case domain.EndpointIdentityUnsupportedObject:
		return patch.NewEndpointInput(patch.EndpointUnavailable, patch.EndpointUnsupportedFileType, nil)
	case domain.EndpointIdentityRegularFile:
		if file.Text == domain.EndpointTextUnsupported {
			return patch.NewEndpointInput(patch.EndpointUnavailable, patch.EndpointUnsupportedEncoding, nil)
		}
		if !file.Commit.Known() || !file.Path.Known() || !file.Blob.Known() || !snapshot.contentAvailable ||
			file.Text != domain.EndpointTextSupported {
			return patch.NewEndpointInput(patch.EndpointUnavailable, patch.EndpointEligibilityUnknown, nil)
		}
		return patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, snapshot.content)
	default:
		return patch.NewEndpointInput(patch.EndpointUnavailable, patch.EndpointEligibilityUnknown, nil)
	}
}

func (inspector *Inspector) applyEvidenceGroupResult(result *AttemptResult, groupResult evidenceGroupResult) {
	if groupResult.issue != "" {
		if groupResult.issue == InspectIssueResourceAdmission {
			result.addRecordResourceAdmissionDiagnostic(1)
		} else {
			result.addDiagnostic(groupResult.issue, 1)
		}
	}
	if groupResult.fatal {
		result.Status = AttemptFatal
		result.addDiagnostic(InspectIssueFatalAcquisition, 1)
	}
	if groupResult.resourceLimited {
		result.addRecordResourceAdmissionDiagnostic(1)
	}
	for anchorIndex, recordIndex := range groupResult.group.indices {
		if recordIndex < 0 || recordIndex >= len(result.records) {
			result.Status = AttemptFatal
			result.addDiagnostic(InspectIssueInvalidResponse, 1)
			continue
		}
		if anchorIndex >= len(groupResult.group.anchors) {
			result.Status = AttemptFatal
			result.addDiagnostic(InspectIssueInvalidResponse, 1)
			continue
		}
		record := &result.records[recordIndex]
		record.comparison = groupResult.group.comparison
		record.originalFile = groupResult.old
		record.headFile = groupResult.head
		record.destinationFile = groupResult.dest
		record.fileContentEqual = groupResult.contentEqual
		record.patchResult = groupResult.patchResult
		record.patchFailure = groupResult.patchFailure
		if anchorIndex < len(groupResult.evidences) && anchorIndex < len(groupResult.correlated) && groupResult.correlated[anchorIndex] {
			record.evidence = groupResult.evidences[anchorIndex]
			record.patchVerification = record.evidence.PatchVerification()
		} else if !groupResult.fatal {
			anchor := groupResult.group.anchors[anchorIndex]
			patchFailure := groupResult.patchFailure
			patchForCorrelation := groupResult.patchResult
			if groupResult.issue == InspectIssueCanceled || groupResult.issue == InspectIssueDeadline || groupResult.resourceLimited {
				patchFailure = patchFailureForIssue(groupResult.issue)
				if groupResult.resourceLimited {
					patchFailure = patch.VerifyFailureResourceLimit
				}
				patchForCorrelation = domain.PatchResult{}
			}
			if estimate, ok := estimateCorrelationRetention(patchForCorrelation, groupResult.group.selected); ok && result.resultLease != nil &&
				result.resultLease.Grow(estimate) == nil {
				record.evidence = domain.Correlate(domain.CorrelationInput{
					Anchor: anchor, Relationship: groupResult.group.comparison.Relationship,
					OriginalFile: groupResult.old.Observation, HeadFile: groupResult.head.Observation,
					DestinationFile: groupResult.dest.Observation, FileContentEqual: groupResult.contentEqual,
					ComparisonFile:  groupResult.group.comparison.SelectedFile,
					ComparisonFiles: groupResult.group.comparison.FileListCoverage,
					Patch:           patchForCorrelation, Limitations: anchor.Limitations,
				})
				record.patchVerification = record.evidence.PatchVerification()
				record.patchFailure = patchFailure
			} else {
				record.resourceLimited = true
				record.patchFailure = patch.VerifyFailureResourceLimit
				result.addRecordResourceAdmissionDiagnostic(1)
			}
		}
		if groupResult.resourceLimited {
			record.resourceLimited = true
		}
	}
}
