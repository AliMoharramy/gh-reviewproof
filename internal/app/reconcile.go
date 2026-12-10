package app

import (
	"context"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
	"unsafe"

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
	IssueDeadline
	IssueSourceCountInconsistent
	IssueIdentityEvidenceUnknown
	IssueReplyIdentityConflict
	IssueReplyParentConflict
	IssueReplyIdentityEvidenceUnknown
)

type Issue struct {
	Code  IssueCode
	Count int64
}

type Counts struct {
	// Examined* count raw source rows before reconciliation. RawCommentObservations
	// is the saturated cross-source sum; Retained* count view slots and
	// Accessible* count slots whose observation getters returned a row.
	SharedAdmissionTracked                             bool
	SharedThreadAdmissionTracked                       bool
	ExaminedRESTCommentObservations                    int64
	ExaminedGraphQLCommentObservations                 int64
	ExaminedGraphQLThreadObservations                  int64
	RawCommentObservations                             int64
	RetainedRESTCommentObservations                    int64
	RetainedGraphQLCommentObservations                 int64
	RetainedGraphQLThreadObservations                  int64
	SourceReportedRawRESTCommentObservations           int64
	SourceReportedAdmittedRESTCommentObservations      int64
	SourceReportedNormalizedRESTCommentObservations    int64
	SourceReportedRESTCommentOverflowWitnesses         int64
	SourceReportedRESTCommentAdmissionRefusals         int64
	SourceReportedRetainedRESTCommentObservations      int64
	SourceReportedRawGraphQLCommentObservations        int64
	SourceReportedAdmittedGraphQLCommentObservations   int64
	SourceReportedNormalizedGraphQLCommentObservations int64
	SourceReportedGraphQLCommentOverflowWitnesses      int64
	SourceReportedGraphQLCommentAdmissionRefusals      int64
	SourceReportedRetainedGraphQLCommentObservations   int64
	SourceReportedRawGraphQLThreadObservations         int64
	SourceReportedAdmittedGraphQLThreadObservations    int64
	SourceReportedNormalizedGraphQLThreadObservations  int64
	SourceReportedUsableGraphQLThreadObservations      int64
	SourceReportedGraphQLThreadOverflowWitnesses       int64
	SourceReportedGraphQLThreadAdmissionRefusals       int64
	SourceReportedRetainedGraphQLThreadObservations    int64
	AccessibleRESTCommentObservations                  int64
	AccessibleGraphQLCommentObservations               int64
	AccessibleGraphQLThreadObservations                int64
	UnexplainedRetainedCountDiscrepancies              int64
	AdmittedCommentObservations                        int64
	NormalizedCommentObservations                      int64
	CommentOverflowWitnesses                           int64
	CommentAdmissionRefusals                           int64
	AdmittedGraphQLThreadObservations                  int64
	NormalizedGraphQLThreadObservations                int64
	UsableGraphQLThreadObservations                    int64
	GraphQLThreadOverflowWitnesses                     int64
	GraphQLThreadAdmissionRefusals                     int64
	// DistinctValidatedIdentities counts unique typed identity values; repeated
	// parent references are reported separately and never inflate this count.
	DistinctValidatedIdentities int64
	ParentIdentityReferences    int64
	// Source* are adapter reported counts; ExactDuplicates and IdentityConflicts
	// are reconciliation detections and are intentionally independent.
	SourceExactDuplicates   int64
	SourceReportedConflicts int64
	ExactDuplicates         int64
	IdentityConflicts       int64
	ObservedRESTRoots       int64
	// ObservedGraphQLLogicalThreads preserves the source reported raw thread-row
	// count. Represented* counts groups actually built from retained evidence.
	ObservedGraphQLLogicalThreads  int64
	RepresentedRESTRootGroups      int64
	RepresentedGraphQLThreadGroups int64
	UnmatchedRESTRoots             int64
	UnmatchedGraphQLThreads        int64
	// UnidentifiedObservations counts retained rows without a usable logical
	// identity. It may overlap with the unaccounted row occurrences below.
	UnidentifiedObservations int64
	// UnaccountedLogicalObservations counts represented source-row occurrences
	// that reconciliation could not safely materialize; it is not a unique ID count.
	UnaccountedLogicalObservations int64
	LogicalReviewRecords           int64
	// UnmaterializedConflictObservations preserves source conflict units when
	// admission fails. Source-reported counts can overlap across providers and
	// are not a global unique-row estimate.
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
	once     sync.Once
	lease    ports.ReconciliationLease
	released atomic.Bool
	records  []LogicalReviewRecord
	issues   []Issue
}

// Result owns its bounded reconciliation allocation until Release. Release is
// copy-safe and idempotent. Records and Issues return borrowed slices that are
// cleared by Release and must not be used afterward.
type Result struct {
	Status  Outcome
	Counts  Counts
	records []LogicalReviewRecord
	issues  []Issue
	release *resultLeaseState
}

func (result Result) HasIssue(code IssueCode) bool {
	for _, issue := range result.Issues() {
		if issue.Code == code {
			return true
		}
	}
	return false
}

func (result Result) Records() []LogicalReviewRecord {
	if result.release == nil || result.release.released.Load() {
		return nil
	}
	return result.release.records
}

func (result Result) Issues() []Issue {
	if result.release == nil || result.release.released.Load() {
		return nil
	}
	return result.release.issues
}

func (result Result) Retained() bool {
	return result.release != nil && !result.release.released.Load()
}

func (result *Result) Release() {
	if result == nil || result.release == nil {
		return
	}
	result.release.once.Do(func() {
		clear(result.release.records)
		clear(result.release.issues)
		result.release.records = nil
		result.release.issues = nil
		result.records = nil
		result.issues = nil
		result.release.released.Store(true)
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
	parentObservation        domain.Observation[string]
	author                   domain.Observation[ports.AuthorLogin]
	createdAt                domain.Observation[time.Time]
	restIDObservation        domain.Observation[string]
	relation                 ports.ReviewCommentRelation
	identityBad              bool
	identityConflict         bool
	identityUnknown          bool
	observationConflict      bool
	authorChronologyConflict bool
	relationshipConflict     bool
	relationshipUnknown      bool
	identityCollisionCounted bool
	relationshipCounted      bool
	observationCounted       bool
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
	parentObservation        domain.Observation[string]
	author                   domain.Observation[ports.AuthorLogin]
	createdAt                domain.Observation[time.Time]
	databaseObservation      domain.Observation[string]
	nodeValid                bool
	threadValid              bool
	databaseValid            bool
	parentValid              bool
	identityBad              bool
	identityConflict         bool
	identityUnknown          bool
	duplicate                bool
	observationConflict      bool
	authorChronologyConflict bool
	relationshipConflict     bool
	relationshipUnknown      bool
	identityCollisionCounted bool
	relationshipCounted      bool
	observationCounted       bool
}

type relationshipProof struct {
	known     bool
	linked    bool
	rootIndex int
	issue     IssueCode
}

type restRootGroup struct {
	key                  string
	id                   string
	nodeID               string
	indices              []int
	conflict             bool
	identityUnknown      bool
	relationshipConflict bool
	nodeConflict         bool
	observationConflict  bool
	matched              bool
}

type graphThreadGroup struct {
	id                       string
	threadIndexes            []int
	commentIndexes           []int
	rootNodeID               string
	rootIndex                int
	rootKnown                bool
	identityConflict         bool
	threadIdentityConflict   bool
	identityUnknown          bool
	rootIdentityConflict     bool
	rootIdentityUnknown      bool
	rootObservationConflict  bool
	rootRelationshipConflict bool
	observationConflict      bool
	rootConflict             bool
	relationshipConflict     bool
	matched                  bool
	provenanceTrusted        bool
	provenanceIssue          IssueCode
	replyProofs              []relationshipProof
}

// Reconcile deterministically joins supplied neutral observations. It performs
// no acquisition. Source views remain caller-owned; all strings retained in
// records are copied before returning.
func Reconcile(ctx context.Context, identity ports.PRIdentity,
	rest ports.ReviewCommentsView, restErr error,
	threads ports.ReviewThreadsView, threadsErr error,
	admission ports.ReconciliationAdmission) Result {
	result := Result{Status: OutcomeComplete, release: &resultLeaseState{}}
	result.Counts = collectCounts(rest, threads)
	if !identity.Valid() || identity.Visibility() != ports.VisibilityPublic {
		result.Status = OutcomeFatal
		result.addIssue(IssueInvalidPublicIdentity, 1)
		result.finalize()
		return result
	}
	if fatalAcquisition(restErr, rest, threadsErr, threads) {
		result.Status = OutcomeFatal
		result.addIssue(IssueFatalAcquisition, 1)
		result.finalize()
		return result
	}
	if ctx == nil {
		result.Status = OutcomeFatal
		result.addIssue(IssueCanceled, 1)
		result.finalize()
		return result
	}
	if ctx.Err() != nil {
		result.addIssue(contextIssue(ctx), 1)
		result.finalize()
		return result
	}
	if restErr != nil || threadsErr != nil {
		result.addIssue(IssueNonfatalCollectionError, 1)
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
	if !withinInputBounds(&result, rest, threads, restUsable, threadsUsable) {
		result.finalize()
		return result
	}
	if rest == nil || threads == nil ||
		rest != nil && rest.Coverage() != ports.CollectionCoverageComplete ||
		threads != nil && (threads.Coverage() != ports.CollectionCoverageComplete || threads.OuterCoverage() != ports.EnumerationCoverageComplete) {
		result.addIssue(IssueCollectionIncomplete, 1)
	}
	addSourceIssues(&result, rest, threads, restUsable, threadsUsable)
	if ctx.Err() != nil {
		result.addIssue(contextIssue(ctx), 1)
		result.finalize()
		return result
	}
	sourceCountsTrusted := sourceCountsConsistent(&result, rest, threads, restUsable, threadsUsable)
	combinedAdmissionCount := result.Counts.RawCommentObservations
	if result.Counts.SharedAdmissionTracked {
		combinedAdmissionCount = result.Counts.AdmittedCommentObservations
	}
	if combinedAdmissionCount > MaximumExaminedCommentObservations {
		// New quota-aware sources report the monotonic admitted count separately
		// from one unadmitted overflow witness. Legacy isolated C08/C09 views keep
		// their accepted raw-count compatibility behavior.
		result.addIssue(IssueCombinedAdmissionDeferred, combinedAdmissionCount-MaximumExaminedCommentObservations)
	}

	if restUsable && threadsUsable &&
		!ports.SameIdentityAttempt(rest.Provenance().Identity, threads.Provenance().Identity) {
		result.addIssue(IssueProvenanceMismatch, 1)
		threadsUsable = false
	}
	restHeadConsistent := restUsable && rest.Provenance().HeadMatchesExpected(identity)
	graphHeadConsistent := threadsUsable && threads.Provenance().HeadMatchesExpected(identity)
	restHeadMismatch := restUsable && !restHeadConsistent
	graphHeadMismatch := threadsUsable && !graphHeadConsistent
	headInconsistent := false
	if restUsable && !restHeadConsistent {
		headInconsistent = true
	}
	if threadsUsable && !graphHeadConsistent {
		headInconsistent = true
	}
	graphqlPRHeadConsistent := true
	prHeadSeen := false
	graphqlPRConsistent := false
	graphqlPRIssue := IssueProvenanceMissing
	if threadsUsable {
		var observedNode string
		identitySeen, identityConflict, identityMissing, headMissing := false, false, false, false
		for index := 0; index < threads.PRObservationCount(); index++ {
			if ctx.Err() != nil {
				result.addIssue(contextIssue(ctx), 1)
				result.finalize()
				return result
			}
			observation, ok := threads.PRObservationAt(index)
			if !ok {
				identityMissing = true
				headMissing = true
				graphqlPRHeadConsistent = false
				continue
			}
			if observation.Page <= 0 {
				identityMissing = true
			}
			if observation.IdentityConflict || observation.NodeID.State == domain.ObservationConflicted {
				identityConflict = true
			}
			if observation.NodeID.Known() {
				if !validOpaqueIdentity(observation.NodeID.Value) {
					identityMissing = true
				} else {
					if observedNode != "" && observation.NodeID.Value != observedNode {
						identityConflict = true
					}
					observedNode = observation.NodeID.Value
					identitySeen = true
				}
			} else if observation.NodeID.State != domain.ObservationConflicted {
				identityMissing = true
			}
			prHeadSeen = true
			if observation.HeadConflict || observation.HeadSHA.State == domain.ObservationConflicted {
				headInconsistent = true
				graphHeadMismatch = true
				graphqlPRHeadConsistent = false
			} else if observation.HeadSHA.Known() {
				if !observation.HeadSHA.Value.Valid() {
					headMissing = true
					graphqlPRHeadConsistent = false
				} else if observation.HeadSHA.Value != identity.HeadSHA() {
					headInconsistent = true
					graphHeadMismatch = true
					graphqlPRHeadConsistent = false
				}
			} else {
				headMissing = true
				graphqlPRHeadConsistent = false
			}
		}
		graphqlPRConsistent = identitySeen && !identityConflict && !identityMissing
		if !prHeadSeen {
			graphqlPRHeadConsistent = false
			headMissing = true
		}
		if identityConflict {
			graphqlPRIssue = IssueGraphQLPRIdentityConflict
			result.addIssue(IssueGraphQLPRIdentityConflict, 1)
		}
		if !identitySeen || identityMissing || headMissing {
			result.addIssue(IssueProvenanceMissing, 1)
			if !identityConflict {
				graphqlPRIssue = IssueProvenanceMissing
			}
		}
	}
	if headInconsistent {
		result.addIssue(IssueHeadInconsistent, 1)
	}
	graphHeadConsistent = graphHeadConsistent && graphqlPRHeadConsistent
	allowJoin := restUsable && threadsUsable && graphqlPRConsistent
	estimate, ok := estimateReconciliationBytes(ctx, rest, threads, restUsable, threadsUsable)
	if ctx.Err() != nil {
		result.addIssue(contextIssue(ctx), 1)
		result.finalize()
		return result
	}
	if !ok || admission == nil {
		result.addIssue(IssueResourceAdmission, 1)
		preserveUnmaterializedConflicts(&result, rest, threads)
		result.finalize()
		return result
	}
	lease, err := admission.Reserve(estimate)
	if err != nil || lease == nil {
		if lease != nil {
			lease.Release()
		}
		result.addIssue(IssueResourceAdmission, 1)
		preserveUnmaterializedConflicts(&result, rest, threads)
		result.finalize()
		return result
	}
	result.release.lease = lease
	recordCapacity := 0
	if restUsable {
		recordCapacity += rest.ObservationCount()
	}
	if threadsUsable {
		recordCapacity += threads.CommentCount() + threads.ThreadCount()
	}
	result.records = make([]LogicalReviewRecord, 0, recordCapacity)
	priorIssues := result.issues
	result.issues = make([]Issue, len(priorIssues), maximumReconciliationIssues)
	copy(result.issues, priorIssues)

	distinctIdentityValues := make(map[string]struct{})
	restEntries, restByID, restByNode := indexREST(ctx, &result, rest, restUsable, distinctIdentityValues)
	result.Counts.DistinctValidatedIdentities = int64(len(distinctIdentityValues))
	if ctx.Err() != nil {
		result.addIssue(contextIssue(ctx), 1)
		result.finalize()
		return result
	}
	graphEntries, graphByNode, graphByDatabase, graphThreads := indexGraphQL(ctx, &result, threads, threadsUsable, distinctIdentityValues)
	result.Counts.DistinctValidatedIdentities = int64(len(distinctIdentityValues))
	if ctx.Err() != nil {
		result.addIssue(contextIssue(ctx), 1)
		accountUnprocessedSources(&result, rest, threads, restUsable, threadsUsable)
		result.finalize()
		return result
	}
	sourceCountsTrusted = validateAccessibleRetainedCounts(&result, rest, threads, restUsable, threadsUsable) && sourceCountsTrusted
	if !graphqlPRConsistent {
		for _, group := range graphThreads {
			group.provenanceTrusted = false
			group.provenanceIssue = graphqlPRIssue
		}
	}
	if !markIdentityCollisions(ctx, &result, rest, restEntries, restByID, restByNode, threads, graphEntries, graphByNode, graphByDatabase, graphThreads) {
		result.addIssue(contextIssue(ctx), 1)
		accountUnprocessedSources(&result, rest, threads, restUsable, threadsUsable)
		result.finalize()
		return result
	}
	if !detectCrossSourceIdentityConflicts(ctx, &result, restEntries, restByID, restByNode,
		graphEntries, graphByNode, graphByDatabase, graphThreads) {
		result.addIssue(contextIssue(ctx), 1)
		accountUnprocessedSources(&result, rest, threads, restUsable, threadsUsable)
		result.finalize()
		return result
	}
	if !selectGraphRoots(ctx, &result, threads, graphEntries, graphThreads) {
		result.addIssue(contextIssue(ctx), 1)
		accountUnprocessedSources(&result, rest, threads, restUsable, threadsUsable)
		result.finalize()
		return result
	}
	restRelationshipsUnambiguous, restProofs := validateRESTRelationships(ctx, &result, rest, restEntries)
	if ctx.Err() != nil {
		result.addIssue(contextIssue(ctx), 1)
		accountUnprocessedSources(&result, rest, threads, restUsable, threadsUsable)
		result.finalize()
		return result
	}
	restReplyIndicesByRoot, complete := indexRESTRepliesByRoot(ctx, restEntries, restProofs)
	if !complete {
		result.addIssue(contextIssue(ctx), 1)
		accountUnprocessedSources(&result, rest, threads, restUsable, threadsUsable)
		result.finalize()
		return result
	}
	graphProofs := validateGraphRelationships(ctx, &result, threads, graphEntries, graphByNode, graphThreads)
	if ctx.Err() != nil {
		result.addIssue(contextIssue(ctx), 1)
		accountUnprocessedSources(&result, rest, threads, restUsable, threadsUsable)
		result.finalize()
		return result
	}

	restRoots, complete := buildRESTRootGroups(ctx, &result, rest, restEntries)
	if !complete {
		result.addIssue(contextIssue(ctx), 1)
		accountUnprocessedSources(&result, rest, threads, restUsable, threadsUsable)
		result.finalize()
		return result
	}
	result.Counts.RepresentedRESTRootGroups = int64(len(restRoots))
	result.Counts.RepresentedGraphQLThreadGroups = int64(len(graphThreads))
	matchedREST, matchedThreads, complete := joinRoots(ctx, &result, restEntries, restRoots,
		graphEntries, graphByNode, graphByDatabase, graphThreads, allowJoin)
	if !complete {
		result.addIssue(contextIssue(ctx), 1)
		accountUnprocessedSources(&result, rest, threads, restUsable, threadsUsable)
		result.finalize()
		return result
	}
	negativeProofsTrusted := restRelationshipsUnambiguous && sourceCountsTrusted &&
		result.Counts.UnidentifiedObservations == 0 && result.Counts.UnaccountedLogicalObservations == 0 &&
		!hasSourceCoverageGap(rest, threads, restUsable, threadsUsable)
	for rootIndex, root := range restRoots {
		if ctx.Err() != nil {
			result.addIssue(contextIssue(ctx), 1)
			result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations, int64(len(restRoots)-rootIndex))
			break
		}
		threadGroup := matchedREST[root.key]
		record := buildRecord(ctx, identity, root, threadGroup, rest, threads, restEntries,
			restReplyIndicesByRoot, restProofs, negativeProofsTrusted,
			graphEntries, graphProofs, restUsable, threadsUsable,
			restHeadConsistent, graphHeadConsistent, graphqlPRConsistent, restHeadMismatch, graphHeadMismatch)
		if ctx.Err() != nil {
			result.addIssue(contextIssue(ctx), 1)
			result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations,
				int64(len(restRoots)-rootIndex))
			break
		}
		accountRecordLimitations(&result, record)
		result.records = append(result.records, record)
		root.matched = threadGroup != nil
		if threadGroup == nil {
			result.Counts.UnmatchedRESTRoots = saturatingAdd(result.Counts.UnmatchedRESTRoots, 1)
			result.addIssue(IssueUnmatchedRESTRoot, 1)
		}
	}
	threadGroups := sortedThreadGroups(graphThreads)
	for groupIndex, group := range threadGroups {
		if ctx.Err() != nil {
			result.addIssue(contextIssue(ctx), 1)
			result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations,
				int64(max(0, len(graphThreads)-len(matchedThreads)-len(result.records)+len(restRoots))))
			break
		}
		if _, matched := matchedThreads[group.id]; matched {
			continue
		}
		if !group.rootKnown && len(group.commentIndexes) == 0 && len(group.threadIndexes) == 0 {
			continue
		}
		record := buildRecord(ctx, identity, nil, group, rest, threads, restEntries,
			restReplyIndicesByRoot, restProofs, negativeProofsTrusted,
			graphEntries, graphProofs, restUsable, threadsUsable,
			restHeadConsistent, graphHeadConsistent, graphqlPRConsistent, restHeadMismatch, graphHeadMismatch)
		if ctx.Err() != nil {
			result.addIssue(contextIssue(ctx), 1)
			for _, pending := range threadGroups[groupIndex:] {
				result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations,
					int64(len(pending.commentIndexes)+len(pending.threadIndexes)))
			}
			break
		}
		accountRecordLimitations(&result, record)
		result.records = append(result.records, record)
		result.Counts.UnmatchedGraphQLThreads = saturatingAdd(result.Counts.UnmatchedGraphQLThreads, 1)
		result.addIssue(IssueUnmatchedGraphQLThread, 1)
	}
	if ctx.Err() != nil {
		result.addIssue(contextIssue(ctx), 1)
	}
	sort.SliceStable(result.records, func(i, j int) bool { return recordLess(result.records[i], result.records[j]) })
	result.Counts.LogicalReviewRecords = int64(len(result.records))
	if result.Counts.UnaccountedLogicalObservations > 0 {
		result.addIssue(IssueUnidentifiedObservation, result.Counts.UnaccountedLogicalObservations)
	}
	result.finalize()
	return result
}

func contextIssue(ctx context.Context) IssueCode {
	if ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return IssueDeadline
	}
	return IssueCanceled
}

func withinInputBounds(result *Result, rest ports.ReviewCommentsView, threads ports.ReviewThreadsView,
	restUsable, threadsUsable bool) bool {
	if result == nil {
		return false
	}
	invalid := false
	checkRawSentinel := func(raw, retained, actual, maximum int64, partial bool) bool {
		if actual < 0 {
			result.addIssue(IssueSourceCountInconsistent, 1)
			return false
		}
		if actual > maximum {
			return false
		}
		if raw < 0 || retained < 0 || retained > raw || raw < actual || retained < actual {
			result.addIssue(IssueSourceCountInconsistent, 1)
			return true
		}
		if raw <= maximum {
			return true
		}
		if raw == maximum+1 && retained == maximum && actual == maximum && partial {
			return true
		}
		result.addIssue(IssueSourceCountInconsistent, 1)
		result.addIssue(IssueInputLimitExceeded, 1)
		return true
	}
	checkCommentAdmission := func(raw, admitted, normalized, witnesses, refusals, retained, actual, maximum int64,
		partial bool) bool {
		if actual < 0 || raw < 0 || admitted < 0 || normalized < 0 || witnesses < 0 || refusals < 0 || retained < 0 ||
			actual > maximum || admitted > maximum || normalized > admitted || retained > normalized ||
			admitted > raw || raw-admitted != witnesses || refusals > witnesses || retained < actual {
			result.addIssue(IssueSourceCountInconsistent, 1)
			return actual <= maximum && admitted <= maximum
		}
		if witnesses > 1 || witnesses > 0 && !partial {
			result.addIssue(IssueSourceCountInconsistent, 1)
			result.addIssue(IssueInputLimitExceeded, 1)
			return true
		}
		if raw > maximum && !(raw == maximum+1 && admitted == maximum && witnesses == 1 && partial) {
			result.addIssue(IssueSourceCountInconsistent, 1)
			result.addIssue(IssueInputLimitExceeded, 1)
			return true
		}
		return true
	}
	if restUsable {
		counts := rest.Counts()
		actual := int64(rest.ObservationCount())
		partial := rest.Coverage() == ports.CollectionCoveragePartial
		withinBounds := false
		if counts.AdmissionTracked {
			withinBounds = checkCommentAdmission(counts.RawCommentObservations, counts.AdmittedCommentObservations,
				counts.NormalizedObservations, counts.OverflowWitnesses, counts.AdmissionRefusals,
				counts.RetainedObservations, actual, MaximumRESTCommentObservations, partial)
		} else {
			withinBounds = checkRawSentinel(counts.RawCommentObservations, counts.RetainedObservations, actual,
				MaximumRESTCommentObservations, partial)
		}
		if !withinBounds {
			invalid = true
		}
	}
	if threadsUsable {
		counts := threads.Counts()
		comments := int64(threads.CommentCount())
		threadCount := int64(threads.ThreadCount())
		partial := threads.Coverage() == ports.CollectionCoveragePartial
		commentPartial := partial || threads.OuterCoverage() == ports.EnumerationCoveragePartial
		withinCommentBounds := false
		if counts.AdmissionTracked {
			withinCommentBounds = checkCommentAdmission(counts.RawCommentObservations, counts.AdmittedCommentObservations,
				counts.NormalizedObservations, counts.OverflowWitnesses, counts.AdmissionRefusals,
				counts.RetainedCommentObservations, comments, MaximumGraphQLCommentObservations, commentPartial)
		} else {
			withinCommentBounds = checkRawSentinel(counts.RawCommentObservations, counts.RetainedCommentObservations, comments,
				MaximumGraphQLCommentObservations, commentPartial)
		}
		if !withinCommentBounds {
			invalid = true
		}
		threadPartial := partial || threads.OuterCoverage() == ports.EnumerationCoveragePartial
		withinThreadBounds := false
		if counts.ThreadAdmissionTracked {
			withinThreadBounds = checkThreadAdmission(counts.RawThreadObservations,
				counts.AdmittedThreadObservations, counts.NormalizedThreadObservations,
				counts.UsableThreadObservations, counts.ThreadOverflowWitnesses,
				counts.ThreadAdmissionRefusals, counts.RetainedThreadObservations,
				threadCount, MaximumGraphQLThreadObservations, threadPartial)
		} else {
			withinThreadBounds = checkRawSentinel(counts.RawThreadObservations, counts.RetainedThreadObservations,
				threadCount, MaximumGraphQLThreadObservations, threadPartial)
		}
		if !withinThreadBounds {
			result.addIssue(IssueSourceCountInconsistent, 1)
			invalid = true
		}
		if threads.PRObservationCount() > MaximumGraphQLCommentObservations {
			invalid = true
		}
	}
	if invalid {
		result.addIssue(IssueInputLimitExceeded, 1)
		return false
	}
	return true
}

func checkThreadAdmission(raw, admitted, normalized, usable, witnesses, refusals, retained, actual, maximum int64,
	partial bool,
) bool {
	if actual < 0 || raw < 0 || admitted < 0 || normalized < 0 || usable < 0 || witnesses < 0 || refusals < 0 ||
		retained < 0 || actual > maximum || admitted > maximum || normalized > admitted || usable > normalized ||
		retained > normalized || admitted > raw || raw-admitted != witnesses || refusals > witnesses || retained < actual {
		return false
	}
	if witnesses > 1 || witnesses > 0 && !partial {
		return false
	}
	return raw <= maximum || raw == maximum+1 && admitted == maximum && witnesses == 1 && partial
}

func sourceCountsConsistent(result *Result, rest ports.ReviewCommentsView, threads ports.ReviewThreadsView,
	restUsable, threadsUsable bool) bool {
	consistent := true
	if restUsable {
		counts := rest.Counts()
		actual := int64(rest.ObservationCount())
		if !sourceMetricsWithinRaw(counts.RawCommentObservations,
			counts.UsableObservations, counts.ExactDuplicateObservations, counts.ConflictedObservations,
			counts.InvalidObservations, counts.UnusableObservations, counts.PartialIdentityObservations,
			counts.KnownRoots, counts.KnownReplies, counts.UnknownRelationships) ||
			counts.RawCommentObservations < 0 || counts.RetainedObservations < 0 ||
			counts.RawCommentObservations < counts.RetainedObservations || counts.RawCommentObservations < actual ||
			counts.RetainedObservations < actual || counts.AdmissionTracked &&
			!validCommentAdmissionCounts(counts.RawCommentObservations, counts.AdmittedCommentObservations,
				counts.NormalizedObservations, counts.OverflowWitnesses, counts.AdmissionRefusals,
				counts.RetainedObservations, MaximumRESTCommentObservations) {
			consistent = false
		}
	}
	if threadsUsable {
		counts := threads.Counts()
		commentCount, threadCount := int64(threads.CommentCount()), int64(threads.ThreadCount())
		if !sourceMetricsWithinRaw(counts.RawCommentObservations,
			counts.ExactDuplicateComments, counts.ConflictedComments, counts.InvalidCommentObservations,
			counts.UnusableCommentObservations, counts.PartialCommentIdentities, counts.KnownRoots,
			counts.KnownReplies, counts.UnknownRelationships) ||
			!sourceMetricsWithinRaw(counts.RawThreadObservations,
				counts.AdmittedThreadObservations, counts.NormalizedThreadObservations, counts.UsableThreadObservations,
				counts.ThreadOverflowWitnesses, counts.ThreadAdmissionRefusals,
				counts.ExactDuplicateThreads, counts.ConflictedThreads, counts.InvalidThreadObservations,
				counts.UnusableThreadObservations, counts.PartialThreadIdentities, counts.CompleteNestedConnections,
				counts.IncompleteNestedConnections) ||
			counts.RawCommentObservations < 0 || counts.RetainedCommentObservations < 0 ||
			counts.RawCommentObservations < counts.RetainedCommentObservations || counts.RawCommentObservations < commentCount ||
			counts.RetainedCommentObservations < commentCount || counts.AdmissionTracked &&
			!validCommentAdmissionCounts(counts.RawCommentObservations, counts.AdmittedCommentObservations,
				counts.NormalizedObservations, counts.OverflowWitnesses, counts.AdmissionRefusals,
				counts.RetainedCommentObservations, MaximumGraphQLCommentObservations) || counts.RawThreadObservations < 0 ||
			counts.RetainedThreadObservations < 0 || counts.RawThreadObservations < counts.RetainedThreadObservations ||
			counts.RawThreadObservations < threadCount || counts.RetainedThreadObservations < threadCount ||
			counts.ThreadAdmissionTracked && !validThreadAdmissionCounts(counts.RawThreadObservations,
				counts.AdmittedThreadObservations, counts.NormalizedThreadObservations, counts.UsableThreadObservations,
				counts.ThreadOverflowWitnesses, counts.ThreadAdmissionRefusals,
				counts.RetainedThreadObservations, MaximumGraphQLThreadObservations) {
			consistent = false
		}
	}
	if !consistent && result != nil {
		result.addIssue(IssueSourceCountInconsistent, 1)
	}
	return consistent
}

func validCommentAdmissionCounts(raw, admitted, normalized, witnesses, refusals, retained, maximum int64) bool {
	return raw >= 0 && admitted >= 0 && normalized >= 0 && witnesses >= 0 && refusals >= 0 && retained >= 0 &&
		admitted <= maximum && normalized <= admitted && retained <= normalized && admitted <= raw &&
		raw-admitted == witnesses && witnesses <= 1 && refusals <= witnesses
}

func validThreadAdmissionCounts(raw, admitted, normalized, usable, witnesses, refusals, retained, maximum int64) bool {
	return raw >= 0 && admitted >= 0 && normalized >= 0 && usable >= 0 && witnesses >= 0 && refusals >= 0 &&
		retained >= 0 && admitted <= maximum && normalized <= admitted && usable <= normalized &&
		retained <= normalized && admitted <= raw && raw-admitted == witnesses && witnesses <= 1 && refusals <= witnesses
}

func validateAccessibleRetainedCounts(result *Result, rest ports.ReviewCommentsView, threads ports.ReviewThreadsView,
	restUsable, threadsUsable bool) bool {
	if result == nil {
		return false
	}
	consistent := true
	compare := func(reported, accessible int64, slotCount int64) {
		if reported == accessible {
			return
		}
		consistent = false
		delta := absoluteCountDifference(reported, accessible)
		result.Counts.UnexplainedRetainedCountDiscrepancies = saturatingAdd(
			result.Counts.UnexplainedRetainedCountDiscrepancies, delta)
		result.addIssue(IssueSourceCountInconsistent, 1)
		// Access failures for existing slots have already been counted by the
		// indexer. Only source-reported retained rows beyond all accessible slots
		// are additional unaccounted observations.
		if reported > slotCount {
			result.Counts.UnaccountedLogicalObservations = saturatingAdd(
				result.Counts.UnaccountedLogicalObservations, reported-slotCount)
		}
	}
	if restUsable {
		reported := rest.Counts().RetainedObservations
		accessible := result.Counts.AccessibleRESTCommentObservations
		compare(reported, accessible, int64(max(0, rest.ObservationCount())))
	}
	if threadsUsable {
		counts := threads.Counts()
		compare(counts.RetainedCommentObservations, result.Counts.AccessibleGraphQLCommentObservations,
			int64(max(0, threads.CommentCount())))
		compare(counts.RetainedThreadObservations, result.Counts.AccessibleGraphQLThreadObservations,
			int64(max(0, threads.ThreadCount())))
	}
	return consistent
}

func absoluteCountDifference(left, right int64) int64 {
	if left < 0 || right < 0 {
		return int64(^uint64(0) >> 1)
	}
	if left >= right {
		return left - right
	}
	return right - left
}

func sourceMetricsWithinRaw(raw int64, metrics ...int64) bool {
	if raw < 0 {
		return false
	}
	for _, metric := range metrics {
		if metric < 0 || metric > raw {
			return false
		}
	}
	return true
}

func accountUnprocessedSources(result *Result, rest ports.ReviewCommentsView, threads ports.ReviewThreadsView, restUsable, threadsUsable bool) {
	if result == nil {
		return
	}
	if restUsable {
		result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations,
			int64(max(0, rest.ObservationCount())))
	}
	if threadsUsable {
		result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations,
			int64(max(0, threads.CommentCount()+threads.ThreadCount())))
	}
}

func hasSourceCoverageGap(rest ports.ReviewCommentsView, threads ports.ReviewThreadsView,
	restUsable, threadsUsable bool) bool {
	if restUsable {
		for _, issue := range rest.Issues() {
			if issue.Impact == ports.CollectionIssueCoverageGap {
				return true
			}
		}
	}
	if threadsUsable {
		for _, issue := range threads.Issues() {
			if issue.Impact == ports.CollectionIssueCoverageGap {
				return true
			}
		}
	}
	return false
}

func accountRecordLimitations(result *Result, record LogicalReviewRecord) {
	for _, limitation := range record.Limitations {
		switch limitation {
		case IssueIdentityConflict, IssueIdentityEvidenceUnknown, IssueObservationConflict, IssueAnchorConflict, IssueParentConflict,
			IssueReplyIdentityConflict, IssueReplyParentConflict, IssueReplyIdentityEvidenceUnknown,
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
	for index := range result.issues {
		if result.issues[index].Code == code {
			result.issues[index].Count = saturatingAdd(result.issues[index].Count, count)
			return
		}
	}
	if len(result.issues) >= maximumReconciliationIssues {
		for index := range result.issues {
			if result.issues[index].Code == IssueDiagnosticLimit {
				result.issues[index].Count = saturatingAdd(result.issues[index].Count, count)
				return
			}
		}
		result.issues[len(result.issues)-1] = Issue{Code: IssueDiagnosticLimit, Count: 1}
		result.Status = OutcomePartial
		return
	}
	result.issues = append(result.issues, Issue{Code: code, Count: count})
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
		for _, issue := range result.issues {
			if issue.Code != 0 {
				result.Status = OutcomePartial
				break
			}
		}
	}
	sort.SliceStable(result.issues, func(i, j int) bool { return result.issues[i].Code < result.issues[j].Code })
	for index := range result.records {
		sort.SliceStable(result.records[index].Limitations, func(i, j int) bool {
			return result.records[index].Limitations[i] < result.records[index].Limitations[j]
		})
	}
	if result.release != nil {
		result.release.records = result.records
		result.release.issues = result.issues
		result.records = nil
		result.issues = nil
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
	hasSource := false
	allSourcesTrackAdmission := true
	threadSourceTrackAdmission := false
	if rest != nil {
		hasSource = true
		counts := rest.Counts()
		allSourcesTrackAdmission = allSourcesTrackAdmission && counts.AdmissionTracked
		result.SourceReportedRawRESTCommentObservations = counts.RawCommentObservations
		result.SourceReportedAdmittedRESTCommentObservations = counts.AdmittedCommentObservations
		result.SourceReportedNormalizedRESTCommentObservations = counts.NormalizedObservations
		result.SourceReportedRESTCommentOverflowWitnesses = counts.OverflowWitnesses
		result.SourceReportedRESTCommentAdmissionRefusals = counts.AdmissionRefusals
		result.SourceReportedRetainedRESTCommentObservations = counts.RetainedObservations
		result.ExaminedRESTCommentObservations = max(counts.RawCommentObservations, int64(max(0, rest.ObservationCount())))
		result.RetainedRESTCommentObservations = int64(max(0, rest.ObservationCount()))
		result.SourceExactDuplicates = saturatingAdd(result.SourceExactDuplicates, nonnegative(counts.ExactDuplicateObservations))
		result.SourceReportedConflicts = saturatingAdd(result.SourceReportedConflicts, nonnegative(counts.ConflictedObservations))
		result.ObservedRESTRoots = nonnegative(counts.KnownRoots)
	}
	if threads != nil {
		hasSource = true
		counts := threads.Counts()
		allSourcesTrackAdmission = allSourcesTrackAdmission && counts.AdmissionTracked
		threadSourceTrackAdmission = counts.ThreadAdmissionTracked
		result.SourceReportedRawGraphQLCommentObservations = counts.RawCommentObservations
		result.SourceReportedAdmittedGraphQLCommentObservations = counts.AdmittedCommentObservations
		result.SourceReportedNormalizedGraphQLCommentObservations = counts.NormalizedObservations
		result.SourceReportedGraphQLCommentOverflowWitnesses = counts.OverflowWitnesses
		result.SourceReportedGraphQLCommentAdmissionRefusals = counts.AdmissionRefusals
		result.SourceReportedRetainedGraphQLCommentObservations = counts.RetainedCommentObservations
		result.SourceReportedRawGraphQLThreadObservations = counts.RawThreadObservations
		result.SourceReportedAdmittedGraphQLThreadObservations = counts.AdmittedThreadObservations
		result.SourceReportedNormalizedGraphQLThreadObservations = counts.NormalizedThreadObservations
		result.SourceReportedUsableGraphQLThreadObservations = counts.UsableThreadObservations
		result.SourceReportedGraphQLThreadOverflowWitnesses = counts.ThreadOverflowWitnesses
		result.SourceReportedGraphQLThreadAdmissionRefusals = counts.ThreadAdmissionRefusals
		result.SourceReportedRetainedGraphQLThreadObservations = counts.RetainedThreadObservations
		result.ExaminedGraphQLCommentObservations = max(counts.RawCommentObservations, int64(max(0, threads.CommentCount())))
		result.ExaminedGraphQLThreadObservations = max(counts.RawThreadObservations, int64(max(0, threads.ThreadCount())))
		result.RetainedGraphQLCommentObservations = int64(max(0, threads.CommentCount()))
		result.RetainedGraphQLThreadObservations = int64(max(0, threads.ThreadCount()))
		result.SourceExactDuplicates = saturatingAdd(result.SourceExactDuplicates,
			saturatingAdd(nonnegative(counts.ExactDuplicateThreads), nonnegative(counts.ExactDuplicateComments)))
		result.SourceReportedConflicts = saturatingAdd(result.SourceReportedConflicts,
			saturatingAdd(nonnegative(counts.ConflictedThreads), nonnegative(counts.ConflictedComments)))
		result.ObservedGraphQLLogicalThreads = max(counts.RawThreadObservations, int64(max(0, threads.ThreadCount())))
	}
	result.SharedAdmissionTracked = hasSource && allSourcesTrackAdmission
	result.SharedThreadAdmissionTracked = threads != nil && threadSourceTrackAdmission
	result.RawCommentObservations = saturatingAdd(result.ExaminedRESTCommentObservations, result.ExaminedGraphQLCommentObservations)
	result.AdmittedCommentObservations = saturatingAdd(
		nonnegative(result.SourceReportedAdmittedRESTCommentObservations),
		nonnegative(result.SourceReportedAdmittedGraphQLCommentObservations))
	result.NormalizedCommentObservations = saturatingAdd(
		nonnegative(result.SourceReportedNormalizedRESTCommentObservations),
		nonnegative(result.SourceReportedNormalizedGraphQLCommentObservations))
	result.CommentOverflowWitnesses = saturatingAdd(
		nonnegative(result.SourceReportedRESTCommentOverflowWitnesses),
		nonnegative(result.SourceReportedGraphQLCommentOverflowWitnesses))
	result.CommentAdmissionRefusals = saturatingAdd(
		nonnegative(result.SourceReportedRESTCommentAdmissionRefusals),
		nonnegative(result.SourceReportedGraphQLCommentAdmissionRefusals))
	result.AdmittedGraphQLThreadObservations = nonnegative(result.SourceReportedAdmittedGraphQLThreadObservations)
	result.NormalizedGraphQLThreadObservations = nonnegative(result.SourceReportedNormalizedGraphQLThreadObservations)
	result.UsableGraphQLThreadObservations = nonnegative(result.SourceReportedUsableGraphQLThreadObservations)
	result.GraphQLThreadOverflowWitnesses = nonnegative(result.SourceReportedGraphQLThreadOverflowWitnesses)
	result.GraphQLThreadAdmissionRefusals = nonnegative(result.SourceReportedGraphQLThreadAdmissionRefusals)
	return result
}

func preserveUnmaterializedConflicts(result *Result, rest ports.ReviewCommentsView, threads ports.ReviewThreadsView) {
	if result == nil {
		return
	}
	result.Counts.UnmaterializedConflictObservations = saturatingAdd(result.Counts.IdentityConflicts, result.Counts.SourceReportedConflicts)
	if rest != nil {
		result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations,
			int64(max(0, rest.ObservationCount())))
	}
	if threads != nil {
		result.Counts.UnaccountedLogicalObservations = saturatingAdd(result.Counts.UnaccountedLogicalObservations,
			int64(max(0, threads.CommentCount()+threads.ThreadCount())))
	}
}

func estimateReconciliationBytes(ctx context.Context, rest ports.ReviewCommentsView, threads ports.ReviewThreadsView,
	restUsable, threadsUsable bool) (int64, bool) {
	const (
		baseBytes               int64 = 4 << 10
		mapEntryAndGrowthBytes  int64 = 512 // map buckets, overflow/growth overlap, join and cross-source fact indexes
		temporaryCommentBytes   int64 = 256 // visited state, candidate/queue slots and bounded grouping scratch
		recordLimitationBytes   int64 = 64 * int64(unsafe.Sizeof(IssueCode(0)))
		maximumRepoPathBytes    int64 = 64 << 10
		maximumHunkBytes        int64 = 64 << 10
		maximumAuthorLoginBytes int64 = 4 << 10
		maximumIDBytes          int64 = maximumOpaqueIdentityBytes
	)
	const recordBytes = int64(unsafe.Sizeof(LogicalReviewRecord{})) + recordLimitationBytes +
		16*int64(unsafe.Sizeof(domain.Reason("")))
	bytes := baseBytes
	add := func(value int64) bool {
		if value < 0 || bytes > math.MaxInt64-value {
			return false
		}
		bytes += value
		return true
	}
	addUnits := func(count, unit int64) bool {
		if count < 0 || unit < 0 || count != 0 && unit > math.MaxInt64/count {
			return false
		}
		return add(count * unit)
	}
	addString := func(value string, copies int64, maximum int64) bool {
		length := int64(len(value))
		if length > maximum || copies < 0 || copies != 0 && length > math.MaxInt64/copies {
			return false
		}
		return add(length * copies)
	}
	if restUsable {
		count := rest.ObservationCount()
		if count < 0 || !addUnits(int64(count), int64(unsafe.Sizeof(restEntry{}))+mapEntryAndGrowthBytes*8+
			temporaryCommentBytes+int64(unsafe.Sizeof(domain.ReplyCandidate{}))*2) ||
			!addUnits(int64(count), recordBytes) {
			return 0, false
		}
		for index := 0; index < count; index++ {
			if ctx.Err() != nil {
				return 0, false
			}
			comment, ok := rest.ObservationAt(index)
			if !ok {
				return 0, false
			}
			for _, field := range []domain.Observation[string]{comment.RESTID, comment.NodeID, comment.ParentRESTID} {
				if field.Known() && !addString(field.Value, 3, maximumIDBytes) {
					return 0, false
				}
			}
			if comment.Anchor.Fields.Path.Known() && !addString(comment.Anchor.Fields.Path.Value.String(), 2, maximumRepoPathBytes) {
				return 0, false
			}
			for _, field := range []domain.Observation[domain.SHA]{comment.Anchor.Fields.OriginalCommit, comment.Anchor.Fields.CommentCommit} {
				if field.Known() && !addString(field.Value.String(), 2, 40) {
					return 0, false
				}
			}
			if comment.Anchor.DiffHunk.Known() && !addString(comment.Anchor.DiffHunk.Value, 1, maximumHunkBytes) {
				return 0, false
			}
			if comment.Author.Known() {
				if author, ok := comment.Author.Value.Value(); ok && !addString(author, 1, maximumAuthorLoginBytes) {
					return 0, false
				}
			}
		}
	}
	if threadsUsable {
		commentCount, threadCount, prObservationCount := threads.CommentCount(), threads.ThreadCount(), threads.PRObservationCount()
		if commentCount < 0 || threadCount < 0 || prObservationCount < 0 ||
			!addUnits(int64(commentCount), int64(unsafe.Sizeof(graphEntry{}))+mapEntryAndGrowthBytes*11+
				temporaryCommentBytes+int64(unsafe.Sizeof(domain.ReplyCandidate{}))*2+int64(unsafe.Sizeof(relationshipProof{}))) ||
			!addUnits(int64(threadCount), int64(unsafe.Sizeof(graphThreadGroup{}))+mapEntryAndGrowthBytes*2) ||
			!addUnits(int64(prObservationCount), 128) ||
			!addUnits(int64(commentCount+threadCount), recordBytes) {
			return 0, false
		}
		for index := 0; index < threadCount; index++ {
			if ctx.Err() != nil {
				return 0, false
			}
			thread, ok := threads.ThreadAt(index)
			if !ok {
				return 0, false
			}
			if thread.NodeID.Known() && !addString(thread.NodeID.Value, 3, maximumIDBytes) {
				return 0, false
			}
			if thread.Path.Known() && !addString(thread.Path.Value.String(), 2, maximumRepoPathBytes) {
				return 0, false
			}
			for _, field := range []domain.Observation[string]{thread.SubjectType, thread.DiffSide, thread.StartDiffSide} {
				if field.Known() && !addString(field.Value, 2, maximumIDBytes) {
					return 0, false
				}
			}
		}
		for index := 0; index < commentCount; index++ {
			if ctx.Err() != nil {
				return 0, false
			}
			comment, ok := threads.CommentAt(index)
			if !ok {
				return 0, false
			}
			for _, field := range []domain.Observation[string]{comment.ThreadID, comment.NodeID, comment.DatabaseID, comment.ReplyToNodeID} {
				if field.Known() && !addString(field.Value, 3, maximumIDBytes) {
					return 0, false
				}
			}
			if comment.Author.Known() {
				if author, ok := comment.Author.Value.Value(); ok && !addString(author, 1, maximumAuthorLoginBytes) {
					return 0, false
				}
			}
		}
		for index := 0; index < prObservationCount; index++ {
			if ctx.Err() != nil {
				return 0, false
			}
			observation, ok := threads.PRObservationAt(index)
			if !ok {
				return 0, false
			}
			if observation.NodeID.Known() && !addString(observation.NodeID.Value, 1, maximumIDBytes) {
				return 0, false
			}
		}
	}
	if !addUnits(maximumReconciliationIssues, int64(unsafe.Sizeof(Issue{}))*2) {
		return 0, false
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
