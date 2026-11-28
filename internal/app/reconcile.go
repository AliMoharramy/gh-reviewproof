package app

import (
	"context"
	"math"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const (
	MaximumRESTCommentObservations     = 2_000
	MaximumGraphQLCommentObservations  = 2_000
	MaximumGraphQLThreadObservations   = 500
	MaximumExaminedCommentObservations = 2_000
	maximumReconciliationIssues        = 128
	maximumOpaqueIdentityBytes         = 4_096
)

type Outcome uint8

const (
	OutcomeUnknown Outcome = iota
	OutcomeComplete
	OutcomePartial
	OutcomeFatal
)

type RecordIdentityKind uint8

const (
	RecordIdentityUnknown RecordIdentityKind = iota
	RecordMatched
	RecordRESTOnly
	RecordGraphQLOnly
	RecordAmbiguous
)

type IssueCode uint16

const (
	IssueInvalidPublicIdentity IssueCode = iota + 1
	IssueFatalAcquisition
	IssueNonfatalCollectionError
	IssueCollectionIncomplete
	IssueCollectionReleased
	IssueProvenanceMissing
	IssueProvenanceMismatch
	IssueHeadInconsistent
	IssueGraphQLPRIdentityConflict
	IssueIdentityConflict
	IssueObservationConflict
	IssueAnchorConflict
	IssueUnmatchedRESTRoot
	IssueUnmatchedGraphQLThread
	IssueUnidentifiedObservation
	IssueParentUnknown
	IssueParentConflict
	IssueParentCycle
	IssueCrossThreadParent
	IssueAuthorReplyUnknown
	IssueResourceAdmission
	IssueCombinedAdmissionDeferred
	IssueInputLimitExceeded
	IssueCanceled
	IssueDiagnosticLimit
)

type Issue struct {
	Code  IssueCode
	Count int64
}

type Counts struct {
	ExaminedRESTCommentObservations    int64
	ExaminedGraphQLCommentObservations int64
	ExaminedGraphQLThreadObservations  int64
	RawCommentObservations             int64
	RetainedRESTCommentObservations    int64
	RetainedGraphQLCommentObservations int64
	RetainedGraphQLThreadObservations  int64
	DistinctValidatedIdentities        int64
	ExactDuplicates                    int64
	IdentityConflicts                  int64
	ObservedRESTRoots                  int64
	ObservedGraphQLLogicalThreads      int64
	UnmatchedRESTRoots                 int64
	UnmatchedGraphQLThreads            int64
	UnidentifiedObservations           int64
	UnaccountedLogicalObservations     int64
	LogicalReviewRecords               int64
	UnmaterializedConflictObservations int64
}

type RecordIdentity struct {
	Kind       RecordIdentityKind
	RESTID     domain.Observation[string]
	RESTNodeID domain.Observation[string]
	ThreadID   domain.Observation[string]
	RootNodeID domain.Observation[string]
}

type RecordCoverage struct {
	RESTEnumeration    domain.CoverageState
	GraphQLOuter       domain.CoverageState
	GraphQLNested      domain.CoverageState
	ReplyRelationships domain.CoverageState
	RootIdentityKnown  bool
	HeadConsistent     bool
}

type LogicalReviewRecord struct {
	Identity    RecordIdentity
	Anchor      domain.ReconciledAnchor
	Platform    domain.PlatformState
	Coverage    RecordCoverage
	Limitations []IssueCode
}

type resultLeaseState struct {
	once  sync.Once
	lease ports.ReconciliationLease
}

// Result owns its bounded reconciliation allocation until Release. Release is
// copy-safe and idempotent; callers must stop using the result after release.
type Result struct {
	Status  Outcome
	Records []LogicalReviewRecord
	Counts  Counts
	Issues  []Issue
	release *resultLeaseState
}

func (result Result) HasIssue(code IssueCode) bool {
	for _, issue := range result.Issues {
		if issue.Code == code {
			return true
		}
	}
	return false
}

func (result *Result) Release() {
	if result == nil || result.release == nil {
		return
	}
	result.release.once.Do(func() {
		if result.release.lease != nil {
			result.release.lease.Release()
		}
	})
}

type restEntry struct {
	index                    int
	restID                   string
	nodeID                   string
	parentID                 string
	relation                 ports.ReviewCommentRelation
	identityBad              bool
	observationConflict      bool
	authorChronologyConflict bool
	relationshipConflict     bool
	duplicate                bool
	validRESTID              bool
	validNodeID              bool
	validParentID            bool
}

type graphEntry struct {
	index                    int
	threadIndex              int
	threadID                 string
	nodeID                   string
	databaseID               string
	parentNodeID             string
	nodeValid                bool
	threadValid              bool
	databaseValid            bool
	parentValid              bool
	identityBad              bool
	duplicate                bool
	observationConflict      bool
	authorChronologyConflict bool
}

type restRootGroup struct {
	key                 string
	id                  string
	nodeID              string
	indices             []int
	conflict            bool
	nodeConflict        bool
	observationConflict bool
	matched             bool
}

type graphThreadGroup struct {
	id                   string
	threadIndexes        []int
	commentIndexes       []int
	rootNodeID           string
	rootIndex            int
	rootKnown            bool
	identityConflict     bool
	observationConflict  bool
	rootConflict         bool
	relationshipConflict bool
	matched              bool
}

// Reconcile deterministically joins supplied neutral observations. It performs
// no acquisition. Source views remain caller-owned; all strings retained in
// records are copied before returning.
func Reconcile(ctx context.Context, identity ports.PRIdentity,
	rest ports.ReviewCommentsView, restErr error,
	threads ports.ReviewThreadsView, threadsErr error,
	admission ports.ReconciliationAdmission) Result {
	result := Result{Status: OutcomeComplete}
	result.Counts = collectCounts(rest, threads)
	if !identity.Valid() || identity.Visibility() != ports.VisibilityPublic {
		result.Status = OutcomeFatal
		result.addIssue(IssueInvalidPublicIdentity, 1)
		return result
	}
	if fatalAcquisition(restErr, rest, threadsErr, threads) {
		result.Status = OutcomeFatal
		result.addIssue(IssueFatalAcquisition, 1)
		return result
	}
	if ctx == nil {
		result.Status = OutcomeFatal
		result.addIssue(IssueCanceled, 1)
		return result
	}
	if ctx.Err() != nil {
		result.addIssue(IssueCanceled, 1)
		return result
	}
	if restErr != nil || threadsErr != nil {
		result.addIssue(IssueNonfatalCollectionError, 1)
	}
	if rest == nil || threads == nil ||
		rest != nil && rest.Coverage() != ports.CollectionCoverageComplete ||
		threads != nil && (threads.Coverage() != ports.CollectionCoverageComplete || threads.OuterCoverage() != ports.EnumerationCoverageComplete) {
		result.addIssue(IssueCollectionIncomplete, 1)
	}

	restUsable := validateCommentsView(&result, identity, rest)
	threadsUsable := validateThreadsView(&result, identity, threads)
	if rest != nil && !rest.Retained() || threads != nil && !threads.Retained() {
		result.addIssue(IssueCollectionReleased, 1)
	}
	if rest != nil && !restUsable {
		result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations,
			nonnegative(rest.Counts().KnownRoots))
	}
	if threads != nil && !threadsUsable {
		result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations,
			nonnegative(threads.Counts().RetainedThreadObservations))
	}
	if !restUsable && !threadsUsable {
		result.finalize()
		return result
	}
	addSourceIssues(&result, rest, threads, restUsable, threadsUsable)
	if restUsable && rest.ObservationCount() > MaximumRESTCommentObservations ||
		threadsUsable && (threads.CommentCount() > MaximumGraphQLCommentObservations || threads.ThreadCount() > MaximumGraphQLThreadObservations ||
			threads.PRObservationCount() > MaximumGraphQLCommentObservations) {
		result.addIssue(IssueInputLimitExceeded, 1)
		restOverage, threadOverage := int64(0), int64(0)
		if restUsable {
			restOverage = int64(max(0, rest.ObservationCount()-MaximumRESTCommentObservations))
		}
		if threadsUsable {
			threadOverage = int64(max(0, threads.CommentCount()-MaximumGraphQLCommentObservations))
		}
		result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations,
			saturatingAdd(restOverage, threadOverage))
		result.finalize()
		return result
	}
	if result.Counts.ExaminedRESTCommentObservations > MaximumRESTCommentObservations ||
		result.Counts.ExaminedGraphQLCommentObservations > MaximumGraphQLCommentObservations ||
		result.Counts.ExaminedGraphQLThreadObservations > MaximumGraphQLThreadObservations {
		result.addIssue(IssueInputLimitExceeded, 1)
		result.finalize()
		return result
	}
	if result.Counts.RawCommentObservations > MaximumExaminedCommentObservations {
		// The approved combined policy is recorded here. C10 has no shared
		// acquisition admission point, so already observed evidence is retained
		// and counted; C16 must enforce this cap before the next acquisition.
		result.addIssue(IssueCombinedAdmissionDeferred, result.Counts.RawCommentObservations-MaximumExaminedCommentObservations)
	}

	if restUsable && threadsUsable &&
		!ports.SameIdentityAttempt(rest.Provenance().Identity, threads.Provenance().Identity) {
		result.addIssue(IssueProvenanceMismatch, 1)
		threadsUsable = false
	}
	headInconsistent := false
	if restUsable && !rest.Provenance().HeadMatchesExpected(identity) {
		headInconsistent = true
	}
	if threadsUsable && !threads.Provenance().HeadMatchesExpected(identity) {
		headInconsistent = true
	}
	graphqlPRConsistent := true
	if threadsUsable {
		var observedNode string
		for index := 0; index < threads.PRObservationCount(); index++ {
			if ctx.Err() != nil {
				result.addIssue(IssueCanceled, 1)
				result.finalize()
				return result
			}
			observation, ok := threads.PRObservationAt(index)
			if !ok {
				graphqlPRConsistent = false
				continue
			}
			if observation.IdentityConflict || observation.NodeID.State == domain.ObservationConflicted {
				graphqlPRConsistent = false
			}
			if observation.NodeID.Known() && validOpaqueIdentity(observation.NodeID.Value) {
				if observedNode != "" && observation.NodeID.Value != observedNode {
					graphqlPRConsistent = false
				}
				observedNode = observation.NodeID.Value
			}
			if observation.HeadConflict || !observation.HeadSHA.Known() || observation.HeadSHA.Value != identity.HeadSHA() {
				headInconsistent = true
			}
		}
		if !graphqlPRConsistent {
			result.addIssue(IssueGraphQLPRIdentityConflict, 1)
		}
	}
	if headInconsistent {
		result.addIssue(IssueHeadInconsistent, 1)
	}
	allowJoin := restUsable && threadsUsable && graphqlPRConsistent
	estimate, ok := estimateReconciliationBytes(rest, threads, restUsable, threadsUsable)
	if !ok || admission == nil {
		result.addIssue(IssueResourceAdmission, 1)
		preserveUnmaterializedConflicts(&result, rest, threads)
		result.finalize()
		return result
	}
	lease, err := admission.Reserve(estimate)
	if err != nil || lease == nil {
		result.addIssue(IssueResourceAdmission, 1)
		preserveUnmaterializedConflicts(&result, rest, threads)
		result.finalize()
		return result
	}
	result.release = &resultLeaseState{lease: lease}

	restEntries, restByID, restByNode := indexREST(ctx, &result, rest, restUsable)
	if ctx.Err() != nil {
		result.addIssue(IssueCanceled, 1)
		result.finalize()
		return result
	}
	graphEntries, graphByNode, graphByDatabase, graphThreads := indexGraphQL(ctx, &result, threads, threadsUsable)
	if ctx.Err() != nil {
		result.addIssue(IssueCanceled, 1)
		result.finalize()
		return result
	}
	markIdentityCollisions(&result, rest, restEntries, restByID, restByNode, threads, graphEntries, graphByNode, graphByDatabase, graphThreads)
	detectCrossSourceIdentityConflicts(&result, rest, restEntries, restByID, threads, graphEntries, graphByNode, graphByDatabase, graphThreads)
	selectGraphRoots(&result, threads, graphEntries, graphThreads)
	restRelationshipsUnambiguous := validateRESTRelationships(&result, rest, restEntries)
	restRepliesByParent := indexRESTReplies(restEntries)
	validateGraphRelationships(&result, threads, graphEntries, graphByNode, graphThreads)
	result.Counts.ObservedGraphQLLogicalThreads = max(result.Counts.ObservedGraphQLLogicalThreads, int64(len(graphThreads)))

	restRoots := buildRESTRootGroups(&result, rest, restEntries, restByID, restByNode)
	matchedREST, matchedThreads := joinRoots(&result, rest, restEntries, threads, restRoots, graphEntries, graphByNode, graphByDatabase, graphThreads, allowJoin)
	for _, root := range restRoots {
		if ctx.Err() != nil {
			result.addIssue(IssueCanceled, 1)
			break
		}
		threadGroup := matchedREST[root.key]
		record := buildRecord(identity, root, threadGroup, rest, threads, restEntries,
			restRepliesByParent, restRelationshipsUnambiguous, graphEntries, restUsable, threadsUsable)
		accountRecordLimitations(&result, record)
		result.Records = append(result.Records, record)
		root.matched = threadGroup != nil
		if threadGroup == nil {
			result.Counts.UnmatchedRESTRoots = saturatingAdd(result.Counts.UnmatchedRESTRoots, 1)
			result.addIssue(IssueUnmatchedRESTRoot, 1)
		}
	}
	for _, group := range sortedThreadGroups(graphThreads) {
		if ctx.Err() != nil {
			result.addIssue(IssueCanceled, 1)
			break
		}
		if _, matched := matchedThreads[group.id]; matched {
			continue
		}
		if !group.rootKnown && len(group.commentIndexes) == 0 && len(group.threadIndexes) == 0 {
			continue
		}
		record := buildRecord(identity, nil, group, rest, threads, restEntries,
			restRepliesByParent, restRelationshipsUnambiguous, graphEntries, restUsable, threadsUsable)
		accountRecordLimitations(&result, record)
		result.Records = append(result.Records, record)
		result.Counts.UnmatchedGraphQLThreads = saturatingAdd(result.Counts.UnmatchedGraphQLThreads, 1)
		result.addIssue(IssueUnmatchedGraphQLThread, 1)
	}
	if ctx.Err() != nil {
		result.addIssue(IssueCanceled, 1)
	}
	sort.SliceStable(result.Records, func(i, j int) bool { return recordLess(result.Records[i], result.Records[j]) })
	result.Counts.LogicalReviewRecords = int64(len(result.Records))
	if result.Counts.UnaccountedLogicalObservations > 0 {
		result.addIssue(IssueUnidentifiedObservation, result.Counts.UnaccountedLogicalObservations)
	}
	result.finalize()
	return result
}

func accountRecordLimitations(result *Result, record LogicalReviewRecord) {
	for _, limitation := range record.Limitations {
		switch limitation {
		case IssueIdentityConflict, IssueObservationConflict, IssueAnchorConflict, IssueParentConflict,
			IssueHeadInconsistent, IssueProvenanceMissing, IssueProvenanceMismatch:
			result.addIssue(limitation, 1)
		}
	}
	if !record.Platform.AuthorReplyObserved.Known() {
		result.addIssue(IssueAuthorReplyUnknown, 1)
	}
}

func (result *Result) addIssue(code IssueCode, count int64) {
	if result == nil || code == 0 {
		return
	}
	if count < 0 {
		count = 0
	}
	for index := range result.Issues {
		if result.Issues[index].Code == code {
			result.Issues[index].Count = saturatingAdd(result.Issues[index].Count, count)
			return
		}
	}
	if len(result.Issues) >= maximumReconciliationIssues {
		for index := range result.Issues {
			if result.Issues[index].Code == IssueDiagnosticLimit {
				result.Issues[index].Count = saturatingAdd(result.Issues[index].Count, count)
				return
			}
		}
		result.Issues[len(result.Issues)-1] = Issue{Code: IssueDiagnosticLimit, Count: 1}
		result.Status = OutcomePartial
		return
	}
	result.Issues = append(result.Issues, Issue{Code: code, Count: count})
	if result.Status == OutcomeComplete {
		result.Status = OutcomePartial
	}
}

func (record *LogicalReviewRecord) addLimitation(code IssueCode) {
	if record == nil || code == 0 {
		return
	}
	for _, existing := range record.Limitations {
		if existing == code {
			return
		}
	}
	record.Limitations = append(record.Limitations, code)
}

func (result *Result) finalize() {
	if result == nil {
		return
	}
	if result.Status == OutcomeUnknown {
		result.Status = OutcomePartial
	}
	if result.Status != OutcomeFatal {
		for _, issue := range result.Issues {
			if issue.Code != 0 {
				result.Status = OutcomePartial
				break
			}
		}
	}
	sort.SliceStable(result.Issues, func(i, j int) bool { return result.Issues[i].Code < result.Issues[j].Code })
	for index := range result.Records {
		sort.SliceStable(result.Records[index].Limitations, func(i, j int) bool {
			return result.Records[index].Limitations[i] < result.Records[index].Limitations[j]
		})
	}
}

func fatalAcquisition(restErr error, rest ports.ReviewCommentsView, threadsErr error, threads ports.ReviewThreadsView) bool {
	if fatalCollectionError(restErr) {
		return true
	}
	if fatalCollectionError(threadsErr) {
		return true
	}
	if rest != nil {
		if rest.Coverage() == ports.CollectionCoverageFatal {
			return true
		}
		for _, issue := range rest.Issues() {
			if issue.Impact == ports.CollectionIssueFatalFailure {
				return true
			}
		}
	}
	if threads != nil {
		if threads.Coverage() == ports.CollectionCoverageFatal {
			return true
		}
		for _, issue := range threads.Issues() {
			if issue.Impact == ports.CollectionIssueFatalFailure {
				return true
			}
		}
	}
	return false
}

func fatalCollectionError(err error) bool {
	if err == nil {
		return false
	}
	collectionError, ok := ports.ReviewCollectionErrorOf(err)
	return !ok || collectionError.Fatal()
}

func validateCommentsView(result *Result, identity ports.PRIdentity, view ports.ReviewCommentsView) bool {
	if view == nil {
		return false
	}
	if !view.Retained() {
		return false
	}
	if !view.Coverage().Valid() || view.ObservationCount() < 0 {
		result.addIssue(IssueCollectionIncomplete, 1)
		return false
	}
	provenance := view.Provenance()
	if !provenance.Identity.Valid() {
		result.addIssue(IssueProvenanceMissing, 1)
		return false
	}
	if !ports.SameIdentityAttempt(provenance.Identity, identity) {
		result.addIssue(IssueProvenanceMismatch, 1)
		return false
	}
	if !provenance.ValidFor(identity) {
		result.addIssue(IssueProvenanceMissing, 1)
		return false
	}
	return true
}

func validateThreadsView(result *Result, identity ports.PRIdentity, view ports.ReviewThreadsView) bool {
	if view == nil {
		return false
	}
	if !view.Retained() {
		return false
	}
	if !view.Coverage().Valid() || !view.OuterCoverage().Valid() || view.ThreadCount() < 0 ||
		view.CommentCount() < 0 || view.PRObservationCount() < 0 {
		result.addIssue(IssueCollectionIncomplete, 1)
		return false
	}
	provenance := view.Provenance()
	if !provenance.Identity.Valid() {
		result.addIssue(IssueProvenanceMissing, 1)
		return false
	}
	if !ports.SameIdentityAttempt(provenance.Identity, identity) {
		result.addIssue(IssueProvenanceMismatch, 1)
		return false
	}
	if !provenance.ValidFor(identity) {
		result.addIssue(IssueProvenanceMissing, 1)
		return false
	}
	return true
}

func collectCounts(rest ports.ReviewCommentsView, threads ports.ReviewThreadsView) Counts {
	var result Counts
	if rest != nil {
		counts := rest.Counts()
		result.ExaminedRESTCommentObservations = max(counts.RawCommentObservations, int64(max(0, rest.ObservationCount())))
		result.RetainedRESTCommentObservations = max(counts.RetainedObservations, int64(max(0, rest.ObservationCount())))
		result.ExactDuplicates = saturatingAdd(result.ExactDuplicates, nonnegative(counts.ExactDuplicateObservations))
		result.IdentityConflicts = saturatingAdd(result.IdentityConflicts, nonnegative(counts.ConflictedObservations))
		result.ObservedRESTRoots = nonnegative(counts.KnownRoots)
	}
	if threads != nil {
		counts := threads.Counts()
		result.ExaminedGraphQLCommentObservations = max(counts.RawCommentObservations, int64(max(0, threads.CommentCount())))
		result.ExaminedGraphQLThreadObservations = max(counts.RawThreadObservations, int64(max(0, threads.ThreadCount())))
		result.RetainedGraphQLCommentObservations = max(counts.RetainedCommentObservations, int64(max(0, threads.CommentCount())))
		result.RetainedGraphQLThreadObservations = max(counts.RetainedThreadObservations, int64(max(0, threads.ThreadCount())))
		result.ExactDuplicates = saturatingAdd(result.ExactDuplicates,
			saturatingAdd(nonnegative(counts.ExactDuplicateThreads), nonnegative(counts.ExactDuplicateComments)))
		result.IdentityConflicts = saturatingAdd(result.IdentityConflicts,
			saturatingAdd(nonnegative(counts.ConflictedThreads), nonnegative(counts.ConflictedComments)))
	}
	result.RawCommentObservations = saturatingAdd(result.ExaminedRESTCommentObservations, result.ExaminedGraphQLCommentObservations)
	return result
}

func preserveUnmaterializedConflicts(result *Result, rest ports.ReviewCommentsView, threads ports.ReviewThreadsView) {
	if result == nil {
		return
	}
	result.Counts.UnmaterializedConflictObservations = result.Counts.IdentityConflicts
	if rest != nil {
		result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, nonnegative(rest.Counts().KnownRoots))
	}
	if threads != nil {
		result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations,
			nonnegative(threads.Counts().RetainedThreadObservations))
	}
}

func estimateReconciliationBytes(rest ports.ReviewCommentsView, threads ports.ReviewThreadsView, restUsable, threadsUsable bool) (int64, bool) {
	bytes := int64(4096)
	add := func(value int64) bool {
		if value < 0 || bytes > math.MaxInt64-value {
			return false
		}
		bytes += value
		return true
	}
	if restUsable {
		count := rest.ObservationCount()
		if int64(count) > math.MaxInt64/512 || !add(int64(count)*512) {
			return 0, false
		}
		for index := 0; index < count; index++ {
			comment, ok := rest.ObservationAt(index)
			if !ok {
				return 0, false
			}
			for _, field := range []domain.Observation[string]{comment.RESTID, comment.NodeID, comment.ParentRESTID} {
				if field.Known() && !add(int64(len(field.Value))) {
					return 0, false
				}
			}
			if comment.Author.Known() {
				if author, ok := comment.Author.Value.Value(); ok && !add(int64(len(author))) {
					return 0, false
				}
			}
			for _, path := range []domain.Observation[domain.RepoPath]{comment.Anchor.Fields.Path} {
				if path.Known() && !add(int64(len(path.Value.String()))) {
					return 0, false
				}
			}
			if comment.Anchor.DiffHunk.Known() && !add(int64(len(comment.Anchor.DiffHunk.Value))) {
				return 0, false
			}
		}
	}
	if threadsUsable {
		commentCount, threadCount := threads.CommentCount(), threads.ThreadCount()
		prObservationCount := threads.PRObservationCount()
		if int64(commentCount) > math.MaxInt64/512 || int64(threadCount) > math.MaxInt64/384 ||
			int64(prObservationCount) > math.MaxInt64/128 ||
			!add(int64(commentCount)*512) || !add(int64(threadCount)*384) {
			return 0, false
		}
		if !add(int64(prObservationCount) * 128) {
			return 0, false
		}
		for index := 0; index < threadCount; index++ {
			thread, ok := threads.ThreadAt(index)
			if !ok {
				return 0, false
			}
			if thread.NodeID.Known() && !add(int64(len(thread.NodeID.Value))) {
				return 0, false
			}
			if thread.Path.Known() && !add(int64(len(thread.Path.Value.String()))) {
				return 0, false
			}
			for _, field := range []domain.Observation[string]{thread.SubjectType, thread.DiffSide, thread.StartDiffSide} {
				if field.Known() && !add(int64(len(field.Value))) {
					return 0, false
				}
			}
		}
		for index := 0; index < commentCount; index++ {
			comment, ok := threads.CommentAt(index)
			if !ok {
				return 0, false
			}
			for _, field := range []domain.Observation[string]{comment.ThreadID, comment.NodeID, comment.DatabaseID, comment.ReplyToNodeID} {
				if field.Known() && !add(int64(len(field.Value))) {
					return 0, false
				}
			}
			if comment.Author.Known() {
				if author, ok := comment.Author.Value.Value(); ok && !add(int64(len(author))) {
					return 0, false
				}
			}
		}
		for index := 0; index < prObservationCount; index++ {
			observation, ok := threads.PRObservationAt(index)
			if !ok {
				return 0, false
			}
			if observation.NodeID.Known() && !add(int64(len(observation.NodeID.Value))) {
				return 0, false
			}
		}
	}
	return bytes, true
}

func validOpaqueIdentity(value string) bool {
	if value == "" || len(value) > maximumOpaqueIdentityBytes || !utf8.ValidString(value) {
		return false
	}
	for index := 0; index < len(value); index++ {
		if value[index] < 0x20 || value[index] == 0x7f {
			return false
		}
	}
	return true
}

func nonnegative(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

func saturatingAdd(left, right int64) int64 {
	if right <= 0 {
		return left
	}
	if left > math.MaxInt64-right {
		return math.MaxInt64
	}
	return left + right
}

func cloneStringObservation(observation domain.Observation[string]) domain.Observation[string] {
	if !observation.Known() {
		observation.Value = ""
		return observation
	}
	if observation.Value != "" {
		observation.Value = strings.Clone(observation.Value)
	}
	return observation
}

func clonePathObservation(observation domain.Observation[domain.RepoPath]) domain.Observation[domain.RepoPath] {
	if !observation.Known() {
		observation.Value = domain.RepoPath{}
		return observation
	}
	if observation.Value.String() != "" {
		path, err := domain.NewRepoPath(strings.Clone(observation.Value.String()))
		if err == nil {
			observation.Value = path
		} else {
			observation.State = domain.ObservationInvalid
			observation.Value = domain.RepoPath{}
		}
	}
	return observation
}

func recordLess(left, right LogicalReviewRecord) bool {
	if left.Identity.Kind != right.Identity.Kind {
		return left.Identity.Kind < right.Identity.Kind
	}
	leftREST, rightREST := knownString(left.Identity.RESTID), knownString(right.Identity.RESTID)
	if leftREST != rightREST {
		return leftREST < rightREST
	}
	leftThread, rightThread := knownString(left.Identity.ThreadID), knownString(right.Identity.ThreadID)
	if leftThread != rightThread {
		return leftThread < rightThread
	}
	return knownString(left.Identity.RootNodeID) < knownString(right.Identity.RootNodeID)
}

func knownString(value domain.Observation[string]) string {
	if value.Known() {
		return value.Value
	}
	return ""
}
