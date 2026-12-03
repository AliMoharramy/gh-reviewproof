package github

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

type reviewViewLifetime struct {
	once     sync.Once
	released atomic.Bool
}

type githubReviewCommentsView struct {
	collection *ReviewCommentsCollection
	identity   ports.PRIdentity
	lifetime   *reviewViewLifetime
}

type githubReviewThreadsView struct {
	collection *ReviewThreadsCollection
	identity   ports.PRIdentity
	lifetime   *reviewViewLifetime
}

var (
	_ ports.ReviewCommentsSource                   = (*IdentitySource)(nil)
	_ ports.ReviewThreadsSource                    = (*IdentitySource)(nil)
	_ ports.ReviewCommentsAdmissionSource          = (*IdentitySource)(nil)
	_ ports.ReviewThreadsAdmissionSource           = (*IdentitySource)(nil)
	_ ports.ReviewThreadsInvocationAdmissionSource = (*IdentitySource)(nil)
	_ ports.ReviewCommentsView                     = (*githubReviewCommentsView)(nil)
	_ ports.ReviewThreadsView                      = (*githubReviewThreadsView)(nil)
)

// ListReviewComments adapts the accepted C08 collector without changing its
// request, authentication, pagination, retry, or budget behavior.
func (source *IdentitySource) ListReviewComments(ctx context.Context, identity ports.PRIdentity) (ports.ReviewCommentsView, error) {
	collection, err := source.CollectReviewComments(ctx, identity)
	view := newGitHubReviewCommentsView(identity, collection)
	return view, neutralReviewCommentsError(err)
}

// ListReviewCommentsWithAdmission is the required C16 production path. The
// quota is supplied by the invocation owner and is never replaced by a local
// fallback; the legacy ListReviewComments method remains for isolated C08 use.
func (source *IdentitySource) ListReviewCommentsWithAdmission(ctx context.Context, identity ports.PRIdentity,
	admission ports.ReviewCommentAdmission) (ports.ReviewCommentsView, error) {
	collection, err := source.CollectReviewCommentsWithAdmission(ctx, identity, admission)
	view := newGitHubReviewCommentsView(identity, collection)
	return view, neutralReviewCommentsError(err)
}

// ListReviewThreads adapts the accepted C09 collector without changing its
// request, authentication, pagination, retry, or budget behavior.
func (source *IdentitySource) ListReviewThreads(ctx context.Context, identity ports.PRIdentity) (ports.ReviewThreadsView, error) {
	collection, err := source.CollectReviewThreads(ctx, identity)
	view := newGitHubReviewThreadsView(identity, collection)
	return view, neutralReviewThreadsError(err)
}

// ListReviewThreadsWithAdmission is the required C16 production path. The
// supplied quota spans all embedded and nested GraphQL comment connections.
func (source *IdentitySource) ListReviewThreadsWithAdmission(ctx context.Context, identity ports.PRIdentity,
	admission ports.ReviewCommentAdmission) (ports.ReviewThreadsView, error) {
	collection, err := source.CollectReviewThreadsWithAdmission(ctx, identity, admission)
	view := newGitHubReviewThreadsView(identity, collection)
	return view, neutralReviewThreadsError(err)
}

// ListReviewThreadsWithAdmissions is the required C16/C17 production path.
// It passes the invocation-owned thread and comment quotas through to the
// concrete decoder without replacing either with a local fallback.
func (source *IdentitySource) ListReviewThreadsWithAdmissions(ctx context.Context, identity ports.PRIdentity,
	threadAdmission ports.ReviewThreadAdmission, commentAdmission ports.ReviewCommentAdmission,
) (ports.ReviewThreadsView, error) {
	collection, err := source.CollectReviewThreadsWithAdmissions(ctx, identity, threadAdmission, commentAdmission)
	view := newGitHubReviewThreadsView(identity, collection)
	return view, neutralReviewThreadsError(err)
}

// ReconciliationAdmission exposes the same invocation payload budget used by
// both accepted collectors. C10 creates no second or independent budget.
func (source *IdentitySource) ReconciliationAdmission() ports.ReconciliationAdmission {
	if source == nil || source.client == nil || source.client.budget == nil {
		return nil
	}
	return githubReconciliationAdmission{budget: source.client.budget.RetainedPayloads()}
}

type githubReconciliationAdmission struct{ budget *PayloadBudget }

func (admission githubReconciliationAdmission) Reserve(bytes int64) (ports.ReconciliationLease, error) {
	if admission.budget == nil {
		return nil, ports.ErrReconciliationAdmission
	}
	lease, err := admission.budget.Reserve(bytes)
	if err != nil {
		return nil, ports.ErrReconciliationAdmission
	}
	return githubReconciliationLease{lease: lease}, nil
}

type githubReconciliationLease struct{ lease *PayloadLease }

func (lease githubReconciliationLease) Grow(bytes int64) error {
	if lease.lease == nil || lease.lease.Grow(bytes) != nil {
		return ports.ErrReconciliationAdmission
	}
	return nil
}

func (lease githubReconciliationLease) Release() {
	if lease.lease != nil {
		lease.lease.Release()
	}
}

func (lease githubReconciliationLease) Size() int64 {
	if lease.lease == nil {
		return 0
	}
	return lease.lease.Size()
}

func newGitHubReviewCommentsView(identity ports.PRIdentity, collection *ReviewCommentsCollection) *githubReviewCommentsView {
	lifetime := &reviewViewLifetime{}
	lifetime.released.Store(collection == nil)
	return &githubReviewCommentsView{collection: collection, identity: identity, lifetime: lifetime}
}

func newGitHubReviewThreadsView(identity ports.PRIdentity, collection *ReviewThreadsCollection) *githubReviewThreadsView {
	lifetime := &reviewViewLifetime{}
	lifetime.released.Store(collection == nil)
	return &githubReviewThreadsView{collection: collection, identity: identity, lifetime: lifetime}
}

func (view *githubReviewCommentsView) Retained() bool {
	return view != nil && view.collection != nil && view.lifetime != nil && !view.lifetime.released.Load()
}

func (view *githubReviewCommentsView) Provenance() ports.ReviewCollectionProvenance {
	if !view.Retained() {
		return ports.ReviewCollectionProvenance{}
	}
	started, finished := view.collection.CaptureInterval()
	head, observedAt, ok := view.collection.PublicPRObservation()
	provenance := ports.ReviewCollectionProvenance{
		Identity:          view.identity,
		CaptureStartedAt:  started,
		CaptureFinishedAt: finished,
		PinnedObservedAt:  observedAt,
	}
	if ok {
		provenance.PinnedHead = domain.KnownObservation(head)
	}
	return provenance
}

func (view *githubReviewCommentsView) Coverage() ports.CollectionCoverage {
	if !view.Retained() {
		return ports.CollectionCoverageFatal
	}
	switch view.collection.Coverage() {
	case ReviewCommentsComplete:
		return ports.CollectionCoverageComplete
	case ReviewCommentsPartial:
		return ports.CollectionCoveragePartial
	default:
		return ports.CollectionCoverageFatal
	}
}

func (view *githubReviewCommentsView) Counts() ports.ReviewCommentCounts {
	if view == nil || view.collection == nil {
		return ports.ReviewCommentCounts{}
	}
	counts := view.collection.Counts()
	return ports.ReviewCommentCounts{
		AdmissionTracked:            counts.AdmissionTracked,
		RawCommentObservations:      counts.RawCommentElements,
		AdmittedCommentObservations: counts.AdmittedCommentElements,
		NormalizedObservations:      counts.NormalizedCommentElements,
		OverflowWitnesses:           counts.OverflowWitnesses,
		AdmissionRefusals:           counts.AdmissionRefusals,
		UsableObservations:          counts.UsableObservations,
		ExactDuplicateObservations:  counts.ExactDuplicateObservations,
		ConflictedObservations:      counts.ConflictedObservations,
		InvalidObservations:         counts.InvalidObservations,
		UnusableObservations:        counts.UnusableObservations,
		PartialIdentityObservations: counts.PartialIdentityObservations,
		KnownRoots:                  counts.KnownRoots,
		KnownReplies:                counts.KnownReplies,
		UnknownRelationships:        counts.UnknownRelationships,
		RetainedObservations:        counts.RetainedRecords,
	}
}

func (view *githubReviewCommentsView) Issues() []ports.CollectionIssue {
	if !view.Retained() {
		return nil
	}
	issues := view.collection.Issues()
	result := make([]ports.CollectionIssue, 0, len(issues))
	for _, issue := range issues {
		result = append(result, ports.CollectionIssue{
			Code:   string(issue.Kind()),
			Impact: mapCommentIssueImpact(issue.Impact()),
			Scope:  ports.CollectionIssueScopeCollection,
			Page:   issue.Page(),
			Count:  issue.Count(),
		})
	}
	return result
}

func (view *githubReviewCommentsView) ObservationCount() int {
	if !view.Retained() {
		return 0
	}
	return view.collection.ObservationCount()
}

func (view *githubReviewCommentsView) ObservationAt(index int) (ports.ReviewCommentObservation, bool) {
	if !view.Retained() {
		return ports.ReviewCommentObservation{}, false
	}
	comment, ok := view.collection.ObservationAt(index)
	if !ok {
		return ports.ReviewCommentObservation{}, false
	}
	anchor := comment.Anchor()
	restAnchor := domain.AnchorObservation{
		OriginalCommit:    domainCommentField(anchor.OriginalCommitID()),
		CommentCommit:     domainCommentField(anchor.CommentCommitID()),
		Path:              domainCommentField(anchor.Path()),
		Side:              domainCommentField(anchor.Side()),
		StartSide:         domainCommentField(anchor.StartSide()),
		Subject:           domainCommentField(anchor.Subject()),
		OriginalLine:      domainCommentField(anchor.OriginalLine()),
		OriginalStartLine: domainCommentField(anchor.OriginalStartLine()),
		Range:             domainCommentField(anchor.NormalizedRange()),
	}
	return ports.ReviewCommentObservation{
		RESTID:       domainCommentField(comment.RESTID()),
		NodeID:       domainCommentField(comment.NodeID()),
		ParentRESTID: domainCommentField(comment.ParentRESTID()),
		Relation:     mapCommentRelation(comment.Relation()),
		Author:       domainCommentField(comment.AuthorLogin()),
		CreatedAt:    domainCommentField(comment.CreatedAt()),
		Anchor: ports.ReviewCommentAnchor{
			Fields:            restAnchor,
			OriginalLine:      restAnchor.OriginalLine,
			OriginalStartLine: restAnchor.OriginalStartLine,
			DiffHunk:          domainCommentField(anchor.DiffHunk()),
		},
		IdentityConflicted: comment.IdentityConflicted(),
	}, true
}

func (view *githubReviewCommentsView) Release() {
	if view == nil || view.collection == nil || view.lifetime == nil {
		return
	}
	view.lifetime.once.Do(func() {
		view.collection.Release()
		view.lifetime.released.Store(true)
	})
}

func (view *githubReviewThreadsView) Retained() bool {
	return view != nil && view.collection != nil && view.lifetime != nil && !view.lifetime.released.Load()
}

func (view *githubReviewThreadsView) Provenance() ports.ReviewCollectionProvenance {
	if !view.Retained() {
		return ports.ReviewCollectionProvenance{}
	}
	started, finished := view.collection.CaptureInterval()
	head, observedAt, ok := view.collection.PinnedPRObservation()
	provenance := ports.ReviewCollectionProvenance{
		Identity:          view.identity,
		CaptureStartedAt:  started,
		CaptureFinishedAt: finished,
		PinnedObservedAt:  observedAt,
	}
	if ok {
		provenance.PinnedHead = domain.KnownObservation(head)
	}
	return provenance
}

func (view *githubReviewThreadsView) Coverage() ports.CollectionCoverage {
	if !view.Retained() {
		return ports.CollectionCoverageFatal
	}
	switch view.collection.Coverage() {
	case ThreadCollectionComplete:
		return ports.CollectionCoverageComplete
	case ThreadCollectionPartial:
		return ports.CollectionCoveragePartial
	default:
		return ports.CollectionCoverageFatal
	}
}

func (view *githubReviewThreadsView) OuterCoverage() ports.EnumerationCoverage {
	if !view.Retained() {
		return ports.EnumerationCoverageUnknown
	}
	switch view.collection.OuterCoverage() {
	case ThreadEnumerationComplete:
		return ports.EnumerationCoverageComplete
	case ThreadEnumerationPartial:
		return ports.EnumerationCoveragePartial
	default:
		return ports.EnumerationCoverageUnknown
	}
}

func (view *githubReviewThreadsView) Counts() ports.ReviewThreadCounts {
	if view == nil || view.collection == nil {
		return ports.ReviewThreadCounts{}
	}
	counts := view.collection.Counts()
	return ports.ReviewThreadCounts{
		RawThreadObservations:        counts.RawThreadElements,
		ThreadAdmissionTracked:       counts.ThreadAdmissionTracked,
		AdmittedThreadObservations:   counts.AdmittedThreadElements,
		NormalizedThreadObservations: counts.NormalizedThreadElements,
		UsableThreadObservations:     counts.UsableThreadElements,
		ThreadOverflowWitnesses:      counts.ThreadOverflowWitnesses,
		ThreadAdmissionRefusals:      counts.ThreadAdmissionRefusals,
		AdmissionTracked:             counts.AdmissionTracked,
		RawCommentObservations:       counts.RawCommentElements,
		AdmittedCommentObservations:  counts.AdmittedCommentElements,
		NormalizedObservations:       counts.NormalizedCommentElements,
		OverflowWitnesses:            counts.OverflowWitnesses,
		AdmissionRefusals:            counts.AdmissionRefusals,
		RetainedThreadObservations:   counts.RetainedThreads,
		RetainedCommentObservations:  counts.RetainedComments,
		ExactDuplicateThreads:        counts.ExactDuplicateThreads,
		ExactDuplicateComments:       counts.ExactDuplicateComments,
		ConflictedThreads:            counts.ConflictedThreads,
		ConflictedComments:           counts.ConflictedComments,
		InvalidThreadObservations:    counts.InvalidThreadObservations,
		UnusableThreadObservations:   counts.UnusableThreadObservations,
		PartialThreadIdentities:      counts.PartialThreadIdentities,
		InvalidCommentObservations:   counts.InvalidCommentObservations,
		UnusableCommentObservations:  counts.UnusableCommentObservations,
		PartialCommentIdentities:     counts.PartialCommentIdentities,
		KnownRoots:                   counts.KnownRoots,
		KnownReplies:                 counts.KnownReplies,
		UnknownRelationships:         counts.UnknownRelationships,
		CompleteNestedConnections:    counts.CompleteNestedConnections,
		IncompleteNestedConnections:  counts.IncompleteNestedConnections,
	}
}

func (view *githubReviewThreadsView) Issues() []ports.CollectionIssue {
	if !view.Retained() {
		return nil
	}
	issues := view.collection.Issues()
	result := make([]ports.CollectionIssue, 0, len(issues))
	for _, issue := range issues {
		threadID := domain.MissingObservation[string]()
		if index := issue.ThreadIndex(); index >= 0 {
			if thread, ok := view.collection.ThreadAt(index); ok {
				threadID = domainThreadField(thread.NodeID())
				if thread.IdentityConflicted() {
					threadID = domain.ConflictedObservation[string]()
				}
			}
		}
		result = append(result, ports.CollectionIssue{
			Code:     string(issue.Kind()),
			Impact:   mapThreadIssueImpact(issue.Impact()),
			Scope:    mapThreadIssueScope(issue.Scope()),
			Page:     issue.Page(),
			Position: issue.Position(),
			Count:    issue.Count(),
			ThreadID: threadID,
		})
	}
	return result
}

func (view *githubReviewThreadsView) ThreadCount() int {
	if !view.Retained() {
		return 0
	}
	return view.collection.ThreadCount()
}

func (view *githubReviewThreadsView) ThreadAt(index int) (ports.ReviewThreadObservation, bool) {
	if !view.Retained() {
		return ports.ReviewThreadObservation{}, false
	}
	thread, ok := view.collection.ThreadAt(index)
	if !ok {
		return ports.ReviewThreadObservation{}, false
	}
	return ports.ReviewThreadObservation{
		NodeID:                domainThreadField(thread.NodeID()),
		Resolved:              domainThreadField(thread.IsResolved()),
		Outdated:              domainThreadField(thread.IsOutdated()),
		Path:                  domainThreadField(thread.Path()),
		SubjectType:           domainThreadField(thread.SubjectType()),
		DiffSide:              domainThreadField(thread.DiffSide()),
		StartDiffSide:         domainThreadField(thread.StartDiffSide()),
		OriginalLine:          domainThreadField(thread.OriginalLine()),
		OriginalStartLine:     domainThreadField(thread.OriginalStartLine()),
		IdentityConflicted:    thread.IdentityConflicted(),
		ObservationConflicted: thread.ObservationConflicted(),
	}, true
}

func (view *githubReviewThreadsView) NestedCoverage(threadIndex int) ports.EnumerationCoverage {
	if !view.Retained() {
		return ports.EnumerationCoverageUnknown
	}
	switch view.collection.NestedCoverage(threadIndex) {
	case ThreadEnumerationComplete:
		return ports.EnumerationCoverageComplete
	case ThreadEnumerationPartial:
		return ports.EnumerationCoveragePartial
	default:
		return ports.EnumerationCoverageUnknown
	}
}

func (view *githubReviewThreadsView) CommentCount() int {
	if !view.Retained() {
		return 0
	}
	return view.collection.CommentCount()
}

func (view *githubReviewThreadsView) CommentAt(index int) (ports.ReviewThreadCommentObservation, bool) {
	if !view.Retained() {
		return ports.ReviewThreadCommentObservation{}, false
	}
	comment, ok := view.collection.CommentAt(index)
	if !ok {
		return ports.ReviewThreadCommentObservation{}, false
	}
	threadID := domain.MissingObservation[string]()
	membershipConflicted := false
	if thread, found := view.collection.ThreadAt(comment.ThreadIndex()); found {
		threadID = domainThreadField(thread.NodeID())
		if thread.IdentityConflicted() {
			membershipConflicted = true
		}
	} else {
		threadID = domain.LimitedObservation[string]()
	}
	return ports.ReviewThreadCommentObservation{
		ThreadID:           threadID,
		NodeID:             domainThreadField(comment.NodeID()),
		DatabaseID:         domainThreadField(comment.DatabaseID()),
		Author:             domainThreadField(comment.AuthorLogin()),
		CreatedAt:          domainThreadField(comment.CreatedAt()),
		ReplyToNodeID:      domainThreadField(comment.ReplyToNodeID()),
		IdentityConflicted: comment.IdentityConflicted() || membershipConflicted,
	}, true
}

func (view *githubReviewThreadsView) PRObservationCount() int {
	if !view.Retained() {
		return 0
	}
	return view.collection.PRObservationCount()
}

func (view *githubReviewThreadsView) PRObservationAt(index int) (ports.PullRequestThreadObservation, bool) {
	if !view.Retained() {
		return ports.PullRequestThreadObservation{}, false
	}
	observation, ok := view.collection.PRObservationAt(index)
	if !ok {
		return ports.PullRequestThreadObservation{}, false
	}
	return ports.PullRequestThreadObservation{
		Page:             observation.Page(),
		NodeID:           domainThreadField(observation.NodeID()),
		HeadSHA:          domainThreadField(observation.HeadSHA()),
		IdentityConflict: observation.IdentityConflict(),
		HeadConflict:     observation.HeadConflict(),
	}, true
}

func (view *githubReviewThreadsView) Release() {
	if view == nil || view.collection == nil || view.lifetime == nil {
		return
	}
	view.lifetime.once.Do(func() {
		view.collection.Release()
		view.lifetime.released.Store(true)
	})
}

func domainCommentField[T any](field CommentField[T]) domain.Observation[T] {
	switch field.State() {
	case CommentFieldMissing:
		return domain.MissingObservation[T]()
	case CommentFieldNull:
		return domain.NullObservation[T]()
	case CommentFieldInvalid:
		return domain.InvalidObservation[T]()
	case CommentFieldLimited:
		return domain.LimitedObservation[T]()
	case CommentFieldValid:
		value, ok := field.Value()
		if ok {
			return domain.KnownObservation(value)
		}
	}
	return domain.UnknownObservation[T]()
}

func domainThreadField[T any](field ThreadField[T]) domain.Observation[T] {
	switch field.State() {
	case ThreadFieldMissing:
		return domain.MissingObservation[T]()
	case ThreadFieldNull:
		return domain.NullObservation[T]()
	case ThreadFieldInvalid:
		return domain.InvalidObservation[T]()
	case ThreadFieldLimited:
		return domain.LimitedObservation[T]()
	case ThreadFieldError:
		return domain.ErrorAffectedObservation[T]()
	case ThreadFieldConflict:
		return domain.ConflictedObservation[T]()
	case ThreadFieldUnsupported:
		value, ok := field.ObservedValue()
		if ok {
			return domain.Observation[T]{State: domain.ObservationUnsupported, Value: value}
		}
		return domain.UnsupportedObservation[T]()
	case ThreadFieldValid:
		value, ok := field.Value()
		if ok {
			return domain.KnownObservation(value)
		}
	}
	return domain.UnknownObservation[T]()
}

func mapCommentRelation(relation ReviewCommentRelation) ports.ReviewCommentRelation {
	switch relation {
	case ReviewCommentRoot:
		return ports.ReviewCommentRelationRoot
	case ReviewCommentReply:
		return ports.ReviewCommentRelationReply
	default:
		return ports.ReviewCommentRelationUnknown
	}
}

func mapCommentIssueImpact(impact ReviewCommentIssueImpact) ports.CollectionIssueImpact {
	switch impact {
	case ReviewCommentRecordLimitation:
		return ports.CollectionIssueRecordLimitation
	case ReviewCommentCoverageGap:
		return ports.CollectionIssueCoverageGap
	default:
		return ports.CollectionIssueFatalFailure
	}
}

func mapThreadIssueImpact(impact ThreadIssueImpact) ports.CollectionIssueImpact {
	switch impact {
	case ThreadIssueRecordLimitation:
		return ports.CollectionIssueRecordLimitation
	case ThreadIssueCoverageGap:
		return ports.CollectionIssueCoverageGap
	default:
		return ports.CollectionIssueFatalFailure
	}
}

func mapThreadIssueScope(scope ThreadIssueScope) ports.CollectionIssueScope {
	switch scope {
	case ThreadIssueScopePR:
		return ports.CollectionIssueScopeCollection
	case ThreadIssueScopeOuter:
		return ports.CollectionIssueScopeOuter
	case ThreadIssueScopeThread, ThreadIssueScopeNested:
		return ports.CollectionIssueScopeNested
	case ThreadIssueScopeField:
		return ports.CollectionIssueScopeField
	default:
		return ports.CollectionIssueScopeUnknown
	}
}

func neutralReviewCommentsError(err error) error {
	if err == nil {
		return nil
	}
	var collectionError *ReviewCommentsCollectionError
	if !errors.As(err, &collectionError) || collectionError == nil {
		return ports.NewReviewCollectionError(ports.CollectionFailureSource, "source_failure", true)
	}
	return ports.NewReviewCollectionError(mapCommentFailure(collectionError.FailureClass()), string(collectionError.IssueKind()), collectionError.Fatal())
}

func neutralReviewThreadsError(err error) error {
	if err == nil {
		return nil
	}
	var collectionError *ReviewThreadsCollectionError
	if !errors.As(err, &collectionError) || collectionError == nil {
		return ports.NewReviewCollectionError(ports.CollectionFailureSource, "source_failure", true)
	}
	return ports.NewReviewCollectionError(mapThreadFailure(collectionError.FailureClass()), string(collectionError.IssueKind()), collectionError.Fatal())
}

func mapCommentFailure(class ErrorClass) ports.CollectionFailureKind {
	switch class {
	case ErrorInvalidInput:
		return ports.CollectionFailureInvalidIdentity
	case ErrorAuthenticationMissing:
		return ports.CollectionFailureAuthenticationMissing
	case ErrorAuthenticationRejected:
		return ports.CollectionFailureAuthenticationRejected
	case ErrorPermissionDenied:
		return ports.CollectionFailurePermissionDenied
	case ErrorNotFoundOrHidden:
		return ports.CollectionFailureNotFoundOrHidden
	case ErrorRateLimited:
		return ports.CollectionFailureRateLimited
	case ErrorTransientTransport:
		return ports.CollectionFailureTransientTransport
	case ErrorUnsupportedAPIVersion:
		return ports.CollectionFailureUnsupportedAPIVersion
	case ErrorResourceLimit:
		return ports.CollectionFailureResourceLimit
	case ErrorCanceled:
		return ports.CollectionFailureCanceled
	case ErrorDeadline:
		return ports.CollectionFailureDeadline
	case ErrorUnsafeDestination:
		return ports.CollectionFailureUnsafeDestination
	case ErrorUnsafeRedirect:
		return ports.CollectionFailureUnsafeRedirect
	case ErrorTransportSecurity:
		return ports.CollectionFailureTransportSecurity
	case ErrorInvalidResponse:
		return ports.CollectionFailureInvalidResponse
	default:
		return ports.CollectionFailureSource
	}
}

func mapThreadFailure(class ErrorClass) ports.CollectionFailureKind {
	return mapCommentFailure(class)
}
