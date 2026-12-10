package report

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AliMoharramy/gh-reviewproof/internal/app"
	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/patch"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func mapRecord(source app.AttemptRecord, identity ports.PRIdentity, head domain.SHA,
	consistency app.HeadConsistency, observedAt time.Time) (builtRecord, error) {
	var result builtRecord
	review := source.Review()
	evidence := source.Evidence()
	comparison := source.Comparison()
	originalFile := source.OriginalFile()
	headFile := source.HeadFile()
	destinationFile := source.DestinationFile()
	patchFailure := source.PatchFailure()
	resourceLimited := source.ResourceLimited()
	consistencyReasons := source.ConsistencyReasons()
	anchor, anchorReasons, err := mapAnchor(review.Anchor)
	if err != nil {
		return result, err
	}
	threadID, threadReasons, err := mapOpaqueObservation(review.Identity.ThreadID)
	if err != nil {
		return result, err
	}
	commentID, commentReasons, err := mapCommentID(review.Identity.RESTID)
	if err != nil {
		return result, err
	}
	commentNodeID, nodeReasons, err := mapCommentNodeID(review.Identity.RESTNodeID, review.Identity.RootNodeID)
	if err != nil {
		return result, err
	}
	baseURL := canonicalPRURL(identity.Target())
	sourceURL := baseURL
	if commentID.Known {
		sourceURL += "#discussion_r" + commentID.Value
	}

	platform := PlatformState{
		Resolved:            mapBoolObservation(review.Platform.Resolved),
		Outdated:            mapBoolObservation(review.Platform.Outdated),
		AuthorReplyObserved: mapBoolObservation(review.Platform.AuthorReplyObserved),
	}
	_, prAuthorKnown := identity.Author().Value()
	if !prAuthorKnown {
		// A reply cannot be attributed to an unavailable PR author. Keep the
		// observation unknown; Build records the missing PR author globally.
		platform.AuthorReplyObserved = Null[bool]()
	}
	replyCoverage, ok := mapCoverage(review.Coverage.ReplyRelationships)
	if !ok {
		return result, ErrBuildInvariant
	}
	truncatedWithoutSelectedRow := comparisonMissingSelectedEvidence(comparison, review, evidence,
		patchFailure, originalFile, headFile)
	rangeCoverage, ok := mapCoverage(evidence.RangeCoverage())
	if !ok {
		return result, ErrBuildInvariant
	}
	if platform.AuthorReplyObserved.Known && !platform.AuthorReplyObserved.Value && replyCoverage != CoverageComplete {
		return result, ErrBuildInvariant
	}

	recordEvidence, err := mapEvidence(evidence)
	if err != nil {
		return result, err
	}
	if consistency != app.ConsistencyMatchedOnRecheck {
		recordEvidence = unknownEvidence(PatchUnavailable)
		if consistency == app.ConsistencyChanged {
			anchorReasons.add(ReasonHeadChanged)
		} else if consistency == app.ConsistencyUnverified {
			anchorReasons.add(ReasonHeadRecheckFailed)
		} else {
			return result, ErrBuildInvariant
		}
	}

	reasons := newReasonSet()
	switch comparison.Relationship.Kind {
	case domain.CommitRelationBehind, domain.CommitRelationDiverged:
		reasons.add(ReasonDivergedHistory)
	case domain.CommitRelationConflicted:
		reasons.add(ReasonIdentityConflict)
	}
	for _, reason := range anchorReasons.values() {
		reasons.add(reason)
	}
	for _, reason := range threadReasons {
		reasons.add(reason)
	}
	for _, reason := range commentReasons {
		reasons.add(reason)
	}
	for _, reason := range nodeReasons {
		reasons.add(reason)
	}
	deferParentUnknown := canDeferParentUnknown(review, evidence, consistency, rangeCoverage, recordEvidence)
	deferIndependentRecordLimitation := canDeferIndependentStructuralEvidence(
		review, evidence, consistency, rangeCoverage, recordEvidence)
	for _, limitation := range review.Limitations {
		reason, ok := reconciliationIssueReason(limitation)
		if ok {
			// Keep the limitation origin until after deduplication. Only typed
			// reply-observation origins may move to report scope, and only when
			// the selected root, anchor, and immutable structural evidence are
			// independently trusted. Structural conflicts remain record-local.
			if shouldDeferReconciliationIssue(limitation, deferParentUnknown, deferIndependentRecordLimitation) {
				result.deferredReasons = append(result.deferredReasons, reason)
				continue
			}
			reasons.add(reason)
		}
	}
	for _, reason := range evidence.Reasons() {
		if truncatedWithoutSelectedRow && reason == domain.ReasonInvalidResponse {
			continue
		}
		mapped, ok := mapDomainReason(reason)
		if !ok {
			return result, ErrBuildInvariant
		}
		reasons.add(mapped)
	}
	if truncatedWithoutSelectedRow {
		reasons.add(ReasonComparisonTruncated)
	} else {
		for _, reason := range patchFailureReasons(patchFailure) {
			reasons.add(reason)
		}
	}
	if resourceLimited {
		reasons.add(ReasonLimitExceeded)
	}
	for _, reason := range consistencyReasons {
		mapped, ok := mapConsistencyReason(reason)
		if !ok {
			return result, ErrBuildInvariant
		}
		reasons.add(mapped)
	}
	for _, reason := range comparisonReasons(comparison) {
		reasons.add(reason)
	}
	for _, file := range []app.FileEvidenceSummary{originalFile, headFile, destinationFile} {
		for _, reason := range blobFailureReasons(file.Failure) {
			reasons.add(reason)
		}
		for _, failure := range file.Limitations {
			for _, reason := range blobFailureReasons(failure) {
				reasons.add(reason)
			}
		}
	}
	if replyCoverage != CoverageComplete {
		if review.Coverage.GraphQLOuter != domain.CoverageComplete || review.Coverage.GraphQLNested != domain.CoverageComplete {
			reasons.add(ReasonIncompleteThreads)
		}
		if review.Coverage.RESTEnumeration != domain.CoverageComplete {
			reasons.add(ReasonIncompleteComments)
		}
		if !reasons.has(ReasonIncompleteThreads) && !reasons.has(ReasonIncompleteComments) {
			reasons.add(ReasonIncompleteThreads)
		}
	}
	if rangeCoverage != CoverageComplete && len(reasons.values()) == 0 {
		reasons.add(ReasonBaselineUnavailable)
	}
	if !platform.Resolved.Known || !platform.Outdated.Known || !platform.AuthorReplyObserved.Known {
		if !platform.Resolved.Known || !platform.Outdated.Known {
			reasons.add(ReasonIncompleteThreads)
		}
		if !platform.AuthorReplyObserved.Known && prAuthorKnown {
			if review.Coverage.RESTEnumeration != domain.CoverageComplete {
				reasons.add(ReasonIncompleteComments)
			} else {
				reasons.add(ReasonIncompleteThreads)
			}
		}
	}
	if consistency == app.ConsistencyChanged {
		reasons.add(ReasonHeadChanged)
	} else if consistency == app.ConsistencyUnverified {
		reasons.add(ReasonHeadRecheckFailed)
	}

	provenance, err := mapProvenance(review, comparison, originalFile, headFile, destinationFile,
		head, evidence, observedAt)
	if err != nil {
		return result, err
	}
	publicRecord := Record{
		ThreadID: threadID, CommentID: commentID, CommentNodeID: commentNodeID,
		SourceURL: sourceURL, Anchor: anchor, PlatformState: platform,
		Coverage: RecordCoverage{ReplyEnumeration: replyCoverage, RangeEvidence: rangeCoverage, Reasons: reasons.values()},
		Evidence: recordEvidence, Provenance: provenance,
		SemanticVerification: "unknown", RequiresHumanReview: true,
	}
	result.record = publicRecord
	result.identityKind = review.Identity.Kind
	result.pathKnown = anchor.Path.Known
	if result.pathKnown {
		result.path = anchor.Path.Value
	}
	result.startKnown = anchor.Start.Known
	if result.startKnown {
		result.start = anchor.Start.Value
	}
	result.commentKnown = commentID.Known
	if commentID.Known {
		result.commentID = commentID.Value
	}
	if threadID.Known {
		result.graphKnown, result.graphID = true, threadID.Value
	} else if commentNodeID.Known {
		result.graphKnown, result.graphID = true, commentNodeID.Value
	}
	if !utf8.ValidString(sourceURL) || !utf8.ValidString(result.path) || !utf8.ValidString(result.graphID) {
		return builtRecord{}, ErrBuildInvariant
	}
	return result, nil
}

func comparisonMissingSelectedEvidence(comparison app.ComparisonSummary, review app.LogicalReviewRecord,
	evidence domain.Evidence, patchFailure patch.VerificationFailure,
	original, head app.FileEvidenceSummary) bool {
	if comparison.FileListCoverage != domain.ComparisonFileListPotentiallyTruncated ||
		comparison.Relationship.Kind != domain.CommitRelationAncestor || comparison.AcquisitionError != "" ||
		!comparison.RequestedOriginal.Valid() || !comparison.RequestedHead.Valid() ||
		comparison.SelectedFile.OriginalPath.Known() || comparison.SelectedFile.DestinationPath.Known() ||
		comparison.SelectedFile.Status.Known() || patchFailure != patch.VerifyFailureMetadataUnavailable ||
		evidence.Classification() != domain.EvidenceUnknown || !evidence.FileChanged().Known() || !evidence.FileChanged().Value ||
		original.Observation.Identity != domain.EndpointIdentityRegularFile ||
		head.Observation.Identity != domain.EndpointIdentityRegularFile ||
		!original.Observation.Commit.Known() || original.Observation.Commit.Value != comparison.RequestedOriginal ||
		!head.Observation.Commit.Known() || head.Observation.Commit.Value != comparison.RequestedHead ||
		!original.Observation.Path.Known() || !head.Observation.Path.Known() ||
		original.Observation.Path.Value != head.Observation.Path.Value || !review.Anchor.Path.Known() ||
		original.Observation.Path.Value != review.Anchor.Path.Value ||
		!original.Observation.Blob.Known() || !head.Observation.Blob.Known() ||
		original.Observation.Blob.Value == head.Observation.Blob.Value {
		return false
	}
	anchorReasons := evidence.Reasons()
	return len(anchorReasons) == 1 && anchorReasons[0] == domain.ReasonInvalidResponse
}

func mapAnchor(anchor domain.ReconciledAnchor) (Anchor, *reasonSet, error) {
	if anchor.Path.Known() && !anchor.Path.Value.Valid() ||
		anchor.OriginalCommit.Known() && !anchor.OriginalCommit.Value.Valid() ||
		anchor.CommentCommit.Known() && !anchor.CommentCommit.Value.Valid() ||
		anchor.OriginalLine.Known() && anchor.OriginalLine.Value < 1 ||
		anchor.OriginalStartLine.Known() && anchor.OriginalStartLine.Value < 1 {
		return Anchor{}, nil, ErrBuildInvariant
	}
	result := Anchor{
		Path:              mapPathObservation(anchor.Path),
		Side:              mapSideObservation(anchor.Side),
		StartSide:         mapSideObservation(anchor.StartSide),
		Subject:           mapSubjectObservation(anchor.Subject),
		OriginalCommitSHA: mapSHAObservation(anchor.OriginalCommit),
		CommentCommitSHA:  mapSHAObservation(anchor.CommentCommit),
	}
	reasons := newReasonSet()
	for _, reason := range anchor.Limitations {
		mapped, ok := mapDomainReason(reason)
		if !ok {
			return Anchor{}, nil, ErrBuildInvariant
		}
		reasons.add(mapped)
	}
	if anchor.Range.Known() {
		if !anchor.Range.Value.Valid() {
			return Anchor{}, nil, ErrBuildInvariant
		}
		result.Start = Some(int64(anchor.Range.Value.Start))
		result.End = Some(int64(anchor.Range.Value.End))
	} else {
		result.Start = mapPositiveIntObservation(anchor.OriginalStartLine)
		result.End = mapPositiveIntObservation(anchor.OriginalLine)
		if result.Start.Known && result.End.Known && result.Start.Value > result.End.Value {
			result.Start, result.End = Null[int64](), Null[int64]()
			reasons.add(ReasonIdentityConflict)
		}
	}
	if !anchor.OriginalCommit.Known() {
		reasons.add(ReasonMissingOriginalCommit)
	}
	if !anchor.Side.Known() || anchor.Side.Value != domain.SideRight || !anchor.StartSide.Known() || anchor.StartSide.Value != domain.SideRight {
		reasons.add(ReasonUnsupportedAnchorSide)
	}
	if !anchor.Subject.Known() || anchor.Subject.Value != domain.SubjectLine {
		reasons.add(ReasonUnsupportedSubject)
	}
	if !result.Start.Known || !result.End.Known {
		reasons.add(ReasonInvalidAnchorRange)
	}
	return result, reasons, nil
}

func mapPathObservation(observation domain.Observation[domain.RepoPath]) Nullable[string] {
	if !observation.Known() {
		return Null[string]()
	}
	return Some(strings.Clone(observation.Value.String()))
}

func mapSHAObservation(observation domain.Observation[domain.SHA]) Nullable[string] {
	if !observation.Known() {
		return Null[string]()
	}
	return Some(observation.Value.String())
}

func mapPositiveIntObservation(observation domain.Observation[int64]) Nullable[int64] {
	if !observation.Known() || observation.Value < 1 {
		return Null[int64]()
	}
	return Some(observation.Value)
}

func mapSideObservation(observation domain.Observation[domain.Side]) Nullable[Side] {
	if !observation.Known() {
		return Null[Side]()
	}
	switch observation.Value {
	case domain.SideRight:
		return Some(SideRight)
	case domain.SideLeft:
		return Some(SideLeft)
	default:
		return Null[Side]()
	}
}

func mapSubjectObservation(observation domain.Observation[domain.SubjectType]) Nullable[Subject] {
	if !observation.Known() {
		return Null[Subject]()
	}
	switch observation.Value {
	case domain.SubjectLine:
		return Some(SubjectLine)
	case domain.SubjectFile:
		return Some(SubjectFile)
	default:
		return Null[Subject]()
	}
}

func mapOpaqueObservation(observation domain.Observation[string]) (Nullable[string], []Reason, error) {
	if !observation.Known() {
		return Null[string](), observationReasons(observation.State), nil
	}
	if observation.Value == "" || len(observation.Value) > 4096 || !utf8.ValidString(observation.Value) {
		return Nullable[string]{}, nil, ErrBuildInvariant
	}
	return Some(strings.Clone(observation.Value)), nil, nil
}

func mapCommentID(observation domain.Observation[string]) (Nullable[string], []Reason, error) {
	if !observation.Known() {
		return Null[string](), observationReasons(observation.State), nil
	}
	if !decimalIDPattern.MatchString(observation.Value) || !utf8.ValidString(observation.Value) {
		return Nullable[string]{}, nil, ErrBuildInvariant
	}
	return Some(strings.Clone(observation.Value)), nil, nil
}

func mapCommentNodeID(rest, graph domain.Observation[string]) (Nullable[string], []Reason, error) {
	restValue, restReasons, err := mapOpaqueObservation(rest)
	if err != nil {
		return Nullable[string]{}, nil, err
	}
	graphValue, graphReasons, err := mapOpaqueObservation(graph)
	if err != nil {
		return Nullable[string]{}, nil, err
	}
	reasons := append(restReasons, graphReasons...)
	if restValue.Known && graphValue.Known {
		if restValue.Value != graphValue.Value {
			return Null[string](), append(reasons, ReasonIdentityConflict), nil
		}
		return restValue, reasons, nil
	}
	if restValue.Known {
		return restValue, reasons, nil
	}
	return graphValue, reasons, nil
}

func observationReasons(state domain.ObservationState) []Reason {
	switch state {
	case domain.ObservationConflicted:
		return []Reason{ReasonIdentityConflict}
	case domain.ObservationInvalid, domain.ObservationErrorAffected:
		return []Reason{ReasonInvalidResponse}
	case domain.ObservationLimited:
		return []Reason{ReasonLimitExceeded}
	case domain.ObservationUnsupported:
		return []Reason{ReasonInvalidResponse}
	default:
		return nil
	}
}

func mapBoolObservation(observation domain.BoolObservation) Nullable[bool] {
	value, known := observation.Value()
	if !known {
		return Null[bool]()
	}
	return Some(value)
}

func mapEvidence(source domain.Evidence) (Evidence, error) {
	if !source.Classification().Valid() || !source.PatchVerification().Valid() {
		return Evidence{}, ErrBuildInvariant
	}
	classification := Classification(source.Classification().String())
	if !oneOf(classification, ClassificationRangeOverlap, ClassificationAdjacentInsert, ClassificationChangeElsewhere,
		ClassificationFileUnchanged, ClassificationFileRenamed, ClassificationFileRemoved, ClassificationUnknown) {
		return Evidence{}, ErrBuildInvariant
	}
	patchVerification, ok := mapPatchVerification(source.PatchVerification())
	if !ok {
		return Evidence{}, ErrBuildInvariant
	}
	nearest, err := mapLineRangeObservation(source.NearestChangedOldLines())
	if err != nil {
		return Evidence{}, err
	}
	ranges, err := mapLineRangeObservation(source.ChangedOldRanges())
	if err != nil {
		return Evidence{}, err
	}
	boundaries, err := mapBoundaryObservation(source.InsertionBoundaries())
	if err != nil {
		return Evidence{}, err
	}
	return Evidence{
		Classification: classification, FileChanged: mapObservation(source.FileChanged()),
		DirectOverlap:                 mapObservation(source.DirectOverlap()),
		NearestChangedOldLineDistance: mapObservation(source.NearestChangedOldLineDistance()),
		NearestChangedOldLines:        nearest, ChangedOldRanges: ranges, InsertionBoundaries: boundaries,
		AdjacentInsertion: mapObservation(source.AdjacentInsertion()), PatchVerification: patchVerification,
	}, nil
}

func unknownEvidence(patchState PatchVerification) Evidence {
	return Evidence{Classification: ClassificationUnknown, PatchVerification: patchState}
}

func mapObservation[T any](observation domain.Observation[T]) Nullable[T] {
	if !observation.Known() {
		return Null[T]()
	}
	return Some(observation.Value)
}

func mapLineRangeObservation(observation domain.Observation[[]domain.LineRange]) (Nullable[[]LineInterval], error) {
	if !observation.Known() {
		return Null[[]LineInterval](), nil
	}
	if observation.Value == nil {
		return Nullable[[]LineInterval]{}, ErrBuildInvariant
	}
	result := make([]LineInterval, len(observation.Value))
	for index, value := range observation.Value {
		if !value.Valid() {
			return Nullable[[]LineInterval]{}, ErrBuildInvariant
		}
		result[index] = LineInterval{int64(value.Start), int64(value.End)}
	}
	return Some(result), nil
}

func mapBoundaryObservation(observation domain.Observation[[]int]) (Nullable[[]int64], error) {
	if !observation.Known() {
		return Null[[]int64](), nil
	}
	if observation.Value == nil {
		return Nullable[[]int64]{}, ErrBuildInvariant
	}
	result := make([]int64, len(observation.Value))
	for index, value := range observation.Value {
		if value < 0 {
			return Nullable[[]int64]{}, ErrBuildInvariant
		}
		result[index] = int64(value)
	}
	return Some(result), nil
}

func mapPatchVerification(verification domain.PatchVerification) (PatchVerification, bool) {
	switch verification {
	case domain.PatchLineReconstructionVerified:
		return PatchLineReconstructionVerified, true
	case domain.PatchIdenticalBytesVerified:
		return PatchIdenticalBytesVerified, true
	case domain.PatchFailed:
		return PatchFailed, true
	case domain.PatchUnavailable, domain.PatchUnknown:
		return PatchUnavailable, true
	case domain.PatchNotApplicable:
		return PatchNotApplicable, true
	default:
		return "", false
	}
}

func mapProvenance(review app.LogicalReviewRecord, comparison app.ComparisonSummary,
	original, headFile, destination app.FileEvidenceSummary, head domain.SHA,
	evidence domain.Evidence, observedAt time.Time) (Provenance, error) {
	if !comparison.Relationship.Kind.Valid() || !comparison.FileListCoverage.Valid() {
		return Provenance{}, ErrBuildInvariant
	}
	for _, file := range []app.FileEvidenceSummary{original, headFile, destination} {
		if !file.Provenance.Valid() {
			return Provenance{}, ErrBuildInvariant
		}
	}
	relation := mapRelation(comparison.Relationship.Kind)
	fileListCoverage, actualComparison := mapFileListCoverage(comparison.FileListCoverage)
	if comparison.Relationship.Kind == domain.CommitRelationIdentical && !actualComparison && comparison.AcquisitionError == "" {
		fileListCoverage = CompareNotApplicable
	}
	if comparison.Relationship.Kind == domain.CommitRelationAncestor || actualComparison || comparison.ReturnedBase.Known() ||
		comparison.MergeBase.Known() || comparison.ProviderStatus.Known() || comparison.FileListPresent.Known() ||
		comparison.SelectedFile.Status.Known() || comparison.SelectedFile.OriginalPath.Known() ||
		comparison.SelectedFile.DestinationPath.Known() {
		actualComparison = true
	}
	oldBlob := mapSHAObservation(original.Observation.Blob)
	headBlobSource := headFile.Observation.Blob
	if evidence.Classification() == domain.EvidenceFileRenamed && destination.Observation.Blob.Known() {
		headBlobSource = destination.Observation.Blob
	}
	headBlob := mapSHAObservation(headBlobSource)
	sources := map[Source]struct{}{SourceRESTPR: {}}
	if review.Identity.RESTID.Known() || review.Identity.RESTNodeID.Known() || review.Coverage.RESTEnumeration != domain.CoverageUnknown {
		sources[SourceRESTComments] = struct{}{}
	}
	if review.Identity.ThreadID.Known() || review.Identity.RootNodeID.Known() || review.Coverage.GraphQLOuter != domain.CoverageUnknown {
		sources[SourceGraphQLThreads] = struct{}{}
	}
	if actualComparison {
		sources[SourceRESTCompare] = struct{}{}
	}
	for _, file := range []app.FileEvidenceSummary{original, headFile, destination} {
		addBlobEndpointSources(sources, file.Provenance)
	}
	orderedSources := make([]Source, 0, len(sources))
	for source := range sources {
		orderedSources = append(orderedSources, source)
	}
	sort.Slice(orderedSources, func(i, j int) bool { return orderedSources[i] < orderedSources[j] })
	if !utf8.ValidString(head.String()) || headBlob.Known && !canonicalSHA(headBlob.Value) ||
		oldBlob.Known && !canonicalSHA(oldBlob.Value) {
		return Provenance{}, ErrBuildInvariant
	}
	return Provenance{
		Provider: ProviderGitHubRemote, AlgorithmVersion: AlgorithmRemoteUnifiedV1,
		ComparisonType: ComparisonEndpointNetDiff, RESTAPIVersion: RESTAPIVersion20260310,
		Relation: relation, CompareFileListCoverage: fileListCoverage,
		OldBlob: oldBlob, HeadBlob: headBlob, HeadSHA: head.String(),
		ObservedAt: observedAt.UTC().Format(time.RFC3339Nano), Sources: orderedSources,
	}, nil
}

func mapRelation(relation domain.CommitRelation) Relation {
	switch relation {
	case domain.CommitRelationIdentical:
		return RelationIdentical
	case domain.CommitRelationAncestor:
		return RelationAncestor
	default:
		return RelationUnknown
	}
}

func mapFileListCoverage(coverage domain.ComparisonFileListCoverage) (CompareFileListCoverage, bool) {
	switch coverage {
	case domain.ComparisonFileListNotTruncated:
		return CompareNotTruncatedObserved, true
	case domain.ComparisonFileListPotentiallyTruncated:
		return ComparePotentiallyTruncated, true
	default:
		return CompareUnknown, false
	}
}

func addCollectionFailureReason(reasons *reasonSet, observation domain.Observation[ports.CollectionFailureKind]) error {
	if reasons == nil {
		return ErrBuildInvariant
	}
	switch observation.State {
	case domain.ObservationValid:
		reason, ok := collectionFailureReason(observation.Value)
		if !ok {
			return ErrBuildInvariant
		}
		reasons.add(reason)
	case domain.ObservationUnknown:
		reasons.add(ReasonInvalidResponse)
	case domain.ObservationMissing, domain.ObservationNull:
	case domain.ObservationLimited:
		reasons.add(ReasonLimitExceeded)
	case domain.ObservationConflicted:
		reasons.add(ReasonIdentityConflict)
	case domain.ObservationInvalid, domain.ObservationErrorAffected, domain.ObservationUnsupported:
		reasons.add(ReasonInvalidResponse)
	default:
		return ErrBuildInvariant
	}
	return nil
}

func collectionFailureReason(kind ports.CollectionFailureKind) (Reason, bool) {
	switch kind {
	case ports.CollectionFailureSource, ports.CollectionFailureInvalidResponse,
		ports.CollectionFailureUnsafeDestination, ports.CollectionFailureUnsafeRedirect,
		ports.CollectionFailureTransportSecurity:
		return ReasonInvalidResponse, true
	case ports.CollectionFailureInvalidIdentity:
		return ReasonIdentityConflict, true
	case ports.CollectionFailureAuthenticationMissing, ports.CollectionFailureAuthenticationRejected,
		ports.CollectionFailurePermissionDenied:
		return ReasonPermissionDenied, true
	case ports.CollectionFailureNotFoundOrHidden:
		return ReasonNotFoundOrHidden, true
	case ports.CollectionFailureRateLimited:
		return ReasonRateLimited, true
	case ports.CollectionFailureTransientTransport, ports.CollectionFailureCanceled, ports.CollectionFailureDeadline:
		return ReasonTransientFailure, true
	case ports.CollectionFailureUnsupportedAPIVersion:
		return ReasonAPIVersionUnsupported, true
	case ports.CollectionFailureResourceLimit:
		return ReasonLimitExceeded, true
	default:
		return "", false
	}
}

func addBlobEndpointSources(sources map[Source]struct{}, provenance ports.BlobProvenance) {
	if provenance.Provider != ports.BlobProviderGitHub {
		return
	}
	add := func(endpoint ports.BlobEndpoint) {
		switch endpoint {
		case ports.BlobEndpointGitCommit:
			sources[SourceRESTGitCommit] = struct{}{}
		case ports.BlobEndpointGitTree:
			sources[SourceRESTGitTree] = struct{}{}
		case ports.BlobEndpointRepositoryContents:
			sources[SourceRESTContents] = struct{}{}
		case ports.BlobEndpointGitBlob:
			sources[SourceRESTGitBlob] = struct{}{}
		}
	}
	add(provenance.CommitSource)
	add(provenance.TreeSource)
	add(provenance.ContentSource)
}

func mapDomainReason(reason domain.Reason) (Reason, bool) {
	if reason == domain.ReasonNone {
		return "", false
	}
	mapped := Reason(reason.String())
	return mapped, validReason(mapped)
}

func patchFailureReasons(failure patch.VerificationFailure) []Reason {
	switch failure {
	case patch.VerifyFailureInvalidContext, patch.VerifyFailureCanceled, patch.VerifyFailureDeadline:
		return []Reason{ReasonTransientFailure}
	case patch.VerifyFailureResourceLimit:
		return []Reason{ReasonLimitExceeded}
	case patch.VerifyFailureBaselineUnavailable:
		return []Reason{ReasonBaselineUnavailable}
	case patch.VerifyFailureUnsupportedEncoding:
		return []Reason{ReasonBinaryOrUnsupportedEncoding}
	case patch.VerifyFailureUnsupportedFileType:
		return []Reason{ReasonUnsupportedFileType}
	case patch.VerifyFailureIdentityConflict, patch.VerifyFailurePatchConflicted:
		return []Reason{ReasonIdentityConflict}
	case patch.VerifyFailurePatchMissing, patch.VerifyFailurePatchUnavailable:
		return []Reason{ReasonPatchMissing}
	case patch.VerifyFailurePatchMismatch:
		return []Reason{ReasonPatchMismatch}
	case patch.VerifyFailurePatchUnsupported, patch.VerifyFailureInvalidResponse, patch.VerifyFailureInvalidMetadata,
		patch.VerifyFailureMetadataUnavailable:
		return []Reason{ReasonInvalidResponse}
	default:
		return nil
	}
}

func comparisonReasons(comparison app.ComparisonSummary) []Reason {
	result := make([]Reason, 0, len(comparison.Issues)+1)
	if reason, ok := comparisonFailureReason(comparison.AcquisitionError); ok {
		result = append(result, reason)
	}
	for _, issue := range comparison.Issues {
		if reason, ok := comparisonIssueReason(string(issue.Code)); ok {
			result = append(result, reason)
		}
	}
	return result
}

func comparisonFailureReason(kind ports.ComparisonFailureKind) (Reason, bool) {
	switch kind {
	case ports.ComparisonFailurePermissionDenied, ports.ComparisonFailureAuthenticationMissing,
		ports.ComparisonFailureAuthenticationRejected:
		return ReasonPermissionDenied, true
	case ports.ComparisonFailureNotFoundOrHidden:
		return ReasonNotFoundOrHidden, true
	case ports.ComparisonFailureRateLimited:
		return ReasonRateLimited, true
	case ports.ComparisonFailureResourceLimit:
		return ReasonLimitExceeded, true
	case ports.ComparisonFailureUnsupportedAPIVersion:
		return ReasonAPIVersionUnsupported, true
	case ports.ComparisonFailureCanceled, ports.ComparisonFailureDeadline, ports.ComparisonFailureTransientTransport:
		return ReasonTransientFailure, true
	case ports.ComparisonFailureInvalidIdentity, ports.ComparisonFailureInvalidSHA:
		return ReasonIdentityConflict, true
	case ports.ComparisonFailureSource, ports.ComparisonFailureInvalidContext, ports.ComparisonFailureInvalidResponse,
		ports.ComparisonFailureUnsafeDestination, ports.ComparisonFailureUnsafeRedirect,
		ports.ComparisonFailureTransportSecurity:
		return ReasonInvalidResponse, true
	default:
		return "", false
	}
}

func comparisonIssueReason(code string) (Reason, bool) {
	switch code {
	case string(ports.ComparisonIssueAcquisitionFailure), string(ports.ComparisonIssueCanceled), string(ports.ComparisonIssueDeadline):
		return ReasonTransientFailure, true
	case string(ports.ComparisonIssueInvalidResponse), string(ports.ComparisonIssueConflictedResponseField),
		string(ports.ComparisonIssueInvalidComparisonCount), string(ports.ComparisonIssueInconsistentCounts),
		string(ports.ComparisonIssueUnverifiedRelationship), string(ports.ComparisonIssueInvalidFiles),
		string(ports.ComparisonIssueInvalidFileEntry), string(ports.ComparisonIssueInvalidFileField):
		return ReasonInvalidResponse, true
	case string(ports.ComparisonIssueReturnedBaseMismatch), string(ports.ComparisonIssueMergeBaseMismatch),
		string(ports.ComparisonIssueConflictedFileField), string(ports.ComparisonIssueConflictedFileEntry),
		string(ports.ComparisonIssueDuplicateFileEntry):
		return ReasonIdentityConflict, true
	case string(ports.ComparisonIssueMissingFiles), string(ports.ComparisonIssueNullFiles):
		return ReasonBaselineUnavailable, true
	case string(ports.ComparisonIssueOversizedFiles), string(ports.ComparisonIssuePatchLimited):
		return ReasonLimitExceeded, true
	case string(ports.ComparisonIssueRenamePreviousPathMissing):
		return ReasonUnsupportedRename, true
	case string(ports.ComparisonIssueFilesPotentiallyTruncated):
		return "", false
	default:
		return "", false
	}
}

func blobFailureReasons(kind ports.BlobFailureKind) []Reason {
	switch kind {
	case "":
		return nil
	case ports.BlobFailurePermissionDenied, ports.BlobFailureAuthenticationMissing, ports.BlobFailureAuthenticationRejected:
		return []Reason{ReasonPermissionDenied}
	case ports.BlobFailureNotFoundOrHidden:
		return []Reason{ReasonNotFoundOrHidden}
	case ports.BlobFailureRateLimited:
		return []Reason{ReasonRateLimited}
	case ports.BlobFailureResourceLimit, ports.BlobFailureTreeTruncated:
		return []Reason{ReasonLimitExceeded}
	case ports.BlobFailureUnsupportedAPIVersion:
		return []Reason{ReasonAPIVersionUnsupported}
	case ports.BlobFailureCanceled, ports.BlobFailureDeadline, ports.BlobFailureTransport:
		return []Reason{ReasonTransientFailure}
	case ports.BlobFailureUnsupportedObjectType:
		return []Reason{ReasonUnsupportedFileType}
	case ports.BlobFailureUnsupportedContentEncoding, ports.BlobFailureInvalidBase64,
		ports.BlobFailureUnsupportedTextEncoding, ports.BlobFailureLFSAmbiguity:
		return []Reason{ReasonBinaryOrUnsupportedEncoding}
	case ports.BlobFailurePathAbsent:
		// A provider failure kind alone does not prove that an exact path is
		// absent from a complete immutable tree. Correlate supplies
		// ReasonFileRemoved only after it verifies that evidence.
		return nil
	case ports.BlobFailureInvalidInput, ports.BlobFailureInvalidContext, ports.BlobFailureCommitIdentityInvalid,
		ports.BlobFailureTreeIdentityInvalid, ports.BlobFailureInvalidMetadata, ports.BlobFailureMissingContent,
		ports.BlobFailureSizeMismatch, ports.BlobFailureBlobHashMismatch, ports.BlobFailureUnsafeDestination,
		ports.BlobFailureUnsafeRedirect, ports.BlobFailureTransportSecurity, ports.BlobFailureSource:
		return []Reason{ReasonInvalidResponse}
	case ports.BlobFailureCommitIdentityConflict, ports.BlobFailureTreeIdentityConflict,
		ports.BlobFailureConflictingObservation:
		return []Reason{ReasonIdentityConflict}
	default:
		return []Reason{ReasonInvalidResponse}
	}
}

func reconciliationIssueReason(code app.IssueCode) (Reason, bool) {
	switch code {
	case app.IssueUnmatchedRESTRoot, app.IssueUnmatchedGraphQLThread, app.IssueUnidentifiedObservation,
		app.IssueParentUnknown, app.IssueCrossThreadParent:
		return ReasonUnmatchedComment, true
	case app.IssueIdentityConflict, app.IssueObservationConflict, app.IssueAnchorConflict,
		app.IssueParentConflict, app.IssueReplyIdentityConflict, app.IssueReplyParentConflict,
		app.IssueReplyIdentityEvidenceUnknown, app.IssueParentCycle, app.IssueGraphQLPRIdentityConflict,
		app.IssueIdentityEvidenceUnknown:
		return ReasonIdentityConflict, true
	case app.IssueResourceAdmission, app.IssueCombinedAdmissionDeferred, app.IssueInputLimitExceeded,
		app.IssueDiagnosticLimit:
		return ReasonLimitExceeded, true
	case app.IssueDeadline, app.IssueCanceled:
		return ReasonTransientFailure, true
	case app.IssueInvalidPublicIdentity, app.IssueFatalAcquisition, app.IssueProvenanceMissing,
		app.IssueProvenanceMismatch, app.IssueHeadInconsistent, app.IssueSourceCountInconsistent:
		return ReasonInvalidResponse, true
	default:
		return "", false
	}
}

func shouldDeferReconciliationIssue(code app.IssueCode, parentUnknownTrusted, evidenceIndependent bool) bool {
	switch code {
	case app.IssueParentUnknown:
		return parentUnknownTrusted
	case app.IssueObservationConflict, app.IssueReplyIdentityConflict, app.IssueReplyParentConflict,
		app.IssueReplyIdentityEvidenceUnknown:
		return evidenceIndependent
	default:
		return false
	}
}

func canDeferParentUnknown(review app.LogicalReviewRecord, evidence domain.Evidence,
	consistency app.HeadConsistency, rangeCoverage CoverageState, mapped Evidence) bool {
	return review.Coverage.ReplyRelationships == domain.CoveragePartial &&
		canDeferIndependentStructuralEvidence(review, evidence, consistency, rangeCoverage, mapped)
}

func canDeferIndependentStructuralEvidence(review app.LogicalReviewRecord, evidence domain.Evidence,
	consistency app.HeadConsistency, rangeCoverage CoverageState, mapped Evidence) bool {
	definitiveClassification := false
	switch evidence.Classification() {
	case domain.EvidenceRangeOverlap, domain.EvidenceAdjacentInsertion,
		domain.EvidenceChangeElsewhere, domain.EvidenceFileUnchanged:
		definitiveClassification = true
	}
	return review.Identity.Kind == app.RecordMatched && review.Coverage.RootIdentityKnown &&
		review.Coverage.HeadConsistent && consistency == app.ConsistencyMatchedOnRecheck &&
		review.Anchor.IdentityTrusted && review.Anchor.ProvenanceConsistent && review.Anchor.StructuralEligible &&
		rangeCoverage == CoverageComplete && definitiveClassification && mapped.Classification != ClassificationUnknown &&
		(mapped.PatchVerification == PatchLineReconstructionVerified ||
			mapped.PatchVerification == PatchIdenticalBytesVerified) && evidence.PatchVerification().Verified()
}

func mapConsistencyReason(reason app.ConsistencyReason) (Reason, bool) {
	switch reason {
	case app.ConsistencyReasonHeadChanged:
		return ReasonHeadChanged, true
	case app.ConsistencyReasonHeadRecheckFailed:
		return ReasonHeadRecheckFailed, true
	default:
		return "", false
	}
}

func collectionIssueReason(code string) Reason {
	switch strings.ToLower(code) {
	case "permission_denied", "authentication_missing", "authentication_rejected":
		return ReasonPermissionDenied
	case "rate_limited":
		return ReasonRateLimited
	case "not_found_or_hidden":
		return ReasonNotFoundOrHidden
	case "resource_limit_exceeded", "combined_admission_deferred", "input_limit_exceeded", "diagnostic_limit_exceeded":
		return ReasonLimitExceeded
	case "api_version_unsupported", "unsupported_api_version":
		return ReasonAPIVersionUnsupported
	case "transient_transport_failure", "transport_failure", "canceled", "deadline_exceeded":
		return ReasonTransientFailure
	case "incomplete_comments", "comments_incomplete":
		return ReasonIncompleteComments
	case "incomplete_threads", "threads_incomplete":
		return ReasonIncompleteThreads
	case "unmatched_comment":
		return ReasonUnmatchedComment
	case "identity_conflict", "conflicted_observation":
		return ReasonIdentityConflict
	case "unsupported_encoding", "unsupported_content_encoding":
		return ReasonBinaryOrUnsupportedEncoding
	case "unsupported_file_type":
		return ReasonUnsupportedFileType
	case "missing_author":
		return ReasonMissingAuthor
	case "", "unknown":
		return ReasonInvalidResponse
	default:
		return ReasonInvalidResponse
	}
}

func mapCollectionIssues(records []builtRecord, issues []app.CollectionIssueSummary, global *reasonSet) error {
	if global == nil {
		return ErrBuildInvariant
	}
	byThreadID := make(map[string][]int, len(records))
	for index := range records {
		threadID := records[index].record.ThreadID
		if threadID.Known {
			byThreadID[threadID.Value] = append(byThreadID[threadID.Value], index)
		}
	}
	for _, issue := range issues {
		if issue.Source != "rest" && issue.Source != "graphql" {
			return ErrBuildInvariant
		}
		if issue.Impact != ports.CollectionIssueRecordLimitation && issue.Impact != ports.CollectionIssueCoverageGap &&
			issue.Impact != ports.CollectionIssueFatalFailure {
			return ErrBuildInvariant
		}
		switch issue.Scope {
		case ports.CollectionIssueScopeUnknown, ports.CollectionIssueScopeCollection, ports.CollectionIssueScopeOuter,
			ports.CollectionIssueScopeNested, ports.CollectionIssueScopeField:
		default:
			return ErrBuildInvariant
		}
		if issue.ThreadID.Known() && (issue.ThreadID.Value == "" || len(issue.ThreadID.Value) > 4096 ||
			!utf8.ValidString(issue.ThreadID.Value)) {
			return ErrBuildInvariant
		}
		reason := collectionIssueReason(issue.Code)
		if !validReason(reason) || issue.Count == 0 {
			if issue.Count == 0 {
				continue
			}
			return ErrBuildInvariant
		}
		var matches []int
		if issue.ThreadID.Known() {
			matches = byThreadID[issue.ThreadID.Value]
		}
		threadScoped := issue.ThreadID.Known() && len(matches) == 1 &&
			(issue.Scope == ports.CollectionIssueScopeNested || issue.Scope == ports.CollectionIssueScopeField)
		if threadScoped && (issue.Impact == ports.CollectionIssueRecordLimitation || issue.Impact == ports.CollectionIssueCoverageGap) {
			index := matches[0]
			set := newReasonSet()
			set.addAll(records[index].record.Coverage.Reasons)
			localReason := reason
			if issue.Scope == ports.CollectionIssueScopeNested {
				localReason = ReasonIncompleteThreads
			} else if issue.Scope == ports.CollectionIssueScopeField {
				if issue.Source == "rest" {
					localReason = ReasonIncompleteComments
				} else {
					localReason = ReasonIncompleteThreads
				}
			}
			if !validReason(localReason) {
				return ErrBuildInvariant
			}
			set.add(localReason)
			records[index].record.Coverage.Reasons = set.values()
			if reason != localReason {
				records[index].deferredReasons = append(records[index].deferredReasons, reason)
			}
			continue
		}
		global.add(reason)
		if issue.Source == "rest" && reason != ReasonPermissionDenied && reason != ReasonRateLimited &&
			reason != ReasonLimitExceeded && reason != ReasonInvalidResponse && reason != ReasonTransientFailure &&
			reason != ReasonNotFoundOrHidden && reason != ReasonAPIVersionUnsupported {
			global.add(ReasonIncompleteComments)
		}
		if issue.Source == "graphql" && reason != ReasonPermissionDenied && reason != ReasonRateLimited &&
			reason != ReasonLimitExceeded && reason != ReasonInvalidResponse && reason != ReasonTransientFailure &&
			reason != ReasonNotFoundOrHidden && reason != ReasonAPIVersionUnsupported {
			global.add(ReasonIncompleteThreads)
		}
	}
	return nil
}

func assignRecordIDs(records []builtRecord) error {
	for index := range records {
		records[index].record.RecordID = ""
		canonical, err := json.Marshal(recordIDProjectionFor(records[index].record))
		if err != nil {
			return ErrBuildInvariant
		}
		if !utf8.Valid(canonical) {
			return ErrBuildInvariant
		}
		records[index].canonical = canonical
	}
	byHash := make(map[string][]int, len(records))
	for index := range records {
		digest := sha256.Sum256(records[index].canonical)
		key := hex.EncodeToString(digest[:])
		byHash[key] = append(byHash[key], index)
	}
	for key, indexes := range byHash {
		if len(indexes) == 1 {
			records[indexes[0]].record.RecordID = "rp1-" + key
			continue
		}
		sort.Slice(indexes, func(i, j int) bool {
			return bytes.Compare(records[indexes[i]].canonical, records[indexes[j]].canonical) < 0
		})
		for ordinal, index := range indexes {
			records[index].record.RecordID = "rp1-" + key + "-" + strconv.Itoa(ordinal+1)
		}
	}
	return nil
}

func sortBuiltRecords(records []builtRecord) {
	sort.Slice(records, func(i, j int) bool {
		left, right := records[i], records[j]
		if left.pathKnown != right.pathKnown {
			return !left.pathKnown
		}
		if left.pathKnown && left.path != right.path {
			return left.path < right.path
		}
		if left.startKnown != right.startKnown {
			return !left.startKnown
		}
		if left.startKnown && left.start != right.start {
			return left.start < right.start
		}
		if left.commentKnown != right.commentKnown {
			return !left.commentKnown
		}
		if left.commentKnown && left.commentID != right.commentID {
			return left.commentID < right.commentID
		}
		if left.graphKnown != right.graphKnown {
			return !left.graphKnown
		}
		if left.graphKnown && left.graphID != right.graphID {
			return left.graphID < right.graphID
		}
		if compared := bytes.Compare(left.canonical, right.canonical); compared != 0 {
			return compared < 0
		}
		return left.record.RecordID < right.record.RecordID
	})
}

type reasonSet struct{ valuesMap map[Reason]struct{} }

func newReasonSet() *reasonSet { return &reasonSet{valuesMap: make(map[Reason]struct{})} }

func (set *reasonSet) add(reason Reason) {
	if set == nil || !validReason(reason) {
		return
	}
	set.valuesMap[reason] = struct{}{}
}

func (set *reasonSet) addAll(reasons []Reason) {
	for _, reason := range reasons {
		set.add(reason)
	}
}

func (set *reasonSet) has(reason Reason) bool {
	if set == nil {
		return false
	}
	_, exists := set.valuesMap[reason]
	return exists
}

func (set *reasonSet) values() []Reason {
	result := make([]Reason, 0, len(set.valuesMap))
	for reason := range set.valuesMap {
		result = append(result, reason)
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}

type warningSet map[Warning]struct{}

func newWarningSet() warningSet { return make(warningSet) }
func (set warningSet) add(warning Warning) {
	if warning == WarningComparisonTruncated {
		set[warning] = struct{}{}
	}
}
func (set warningSet) values() []Warning {
	result := make([]Warning, 0, len(set))
	for warning := range set {
		result = append(result, warning)
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}

func addUnmaterializedReconciliationReasons(reasons *reasonSet, issues []app.Issue, counts app.Counts) error {
	if reasons == nil {
		return ErrBuildInvariant
	}
	if counts.UnaccountedLogicalObservations < 0 || counts.UnmaterializedConflictObservations < 0 {
		return ErrBuildInvariant
	}
	for _, issue := range issues {
		if issue.Count < 0 {
			return ErrBuildInvariant
		}
		if reason, ok := reconciliationGlobalIssueReason(issue.Code); ok && issue.Count > 0 {
			reasons.add(reason)
		}
	}
	if counts.UnaccountedLogicalObservations > 0 {
		reasons.add(ReasonUnmatchedComment)
	}
	if counts.UnmaterializedConflictObservations > 0 {
		reasons.add(ReasonIdentityConflict)
	}
	return nil
}

func reconciliationGlobalIssueReason(code app.IssueCode) (Reason, bool) {
	switch code {
	case app.IssueInvalidPublicIdentity, app.IssueFatalAcquisition, app.IssueCollectionReleased,
		app.IssueProvenanceMissing, app.IssueProvenanceMismatch,
		app.IssueHeadInconsistent, app.IssueSourceCountInconsistent:
		return ReasonInvalidResponse, true
	case app.IssueGraphQLPRIdentityConflict:
		return ReasonIdentityConflict, true
	case app.IssueResourceAdmission, app.IssueCombinedAdmissionDeferred, app.IssueInputLimitExceeded,
		app.IssueDiagnosticLimit:
		return ReasonLimitExceeded, true
	case app.IssueDeadline, app.IssueCanceled:
		return ReasonTransientFailure, true
	default:
		// Reconciliation identity, parent, author-reply, and collection
		// completeness issues can be attached to a record. Their aggregate
		// counts do not prove a separate global failure; explicit Counts fields
		// above preserve unmaterialized observations and conflicts.
		return "", false
	}
}

type recordIDProjection struct {
	ThreadID             Nullable[string]             `json:"thread_id"`
	CommentID            Nullable[string]             `json:"comment_id"`
	CommentNodeID        Nullable[string]             `json:"comment_node_id"`
	SourceURL            string                       `json:"source_url"`
	Anchor               Anchor                       `json:"anchor"`
	PlatformState        PlatformState                `json:"platform_state"`
	Coverage             RecordCoverage               `json:"coverage"`
	Evidence             Evidence                     `json:"evidence"`
	Provenance           recordIDProvenanceProjection `json:"provenance"`
	SemanticVerification string                       `json:"semantic_verification"`
	RequiresHumanReview  bool                         `json:"requires_human_review"`
}

type recordIDProvenanceProjection struct {
	Provider                Provider                `json:"provider"`
	AlgorithmVersion        AlgorithmVersion        `json:"algorithm_version"`
	ComparisonType          ComparisonType          `json:"comparison_type"`
	RESTAPIVersion          RESTAPIVersion          `json:"rest_api_version"`
	Relation                Relation                `json:"relation"`
	CompareFileListCoverage CompareFileListCoverage `json:"compare_file_list_coverage"`
	OldBlob                 Nullable[string]        `json:"old_blob"`
	HeadBlob                Nullable[string]        `json:"head_blob"`
	HeadSHA                 string                  `json:"head_sha"`
	Sources                 []Source                `json:"sources"`
}

// recordIDProjectionFor includes admitted report facts and excludes only the
// generated record ID and observation timestamp. Timestamps remain in the
// public report but do not perturb identity or the final deterministic tie-breaker.
func recordIDProjectionFor(record Record) recordIDProjection {
	provenance := record.Provenance
	return recordIDProjection{
		ThreadID: record.ThreadID, CommentID: record.CommentID, CommentNodeID: record.CommentNodeID,
		SourceURL: record.SourceURL, Anchor: record.Anchor, PlatformState: record.PlatformState,
		Coverage: record.Coverage, Evidence: record.Evidence,
		Provenance: recordIDProvenanceProjection{
			Provider: provenance.Provider, AlgorithmVersion: provenance.AlgorithmVersion,
			ComparisonType: provenance.ComparisonType, RESTAPIVersion: provenance.RESTAPIVersion,
			Relation: provenance.Relation, CompareFileListCoverage: provenance.CompareFileListCoverage,
			OldBlob: provenance.OldBlob, HeadBlob: provenance.HeadBlob, HeadSHA: provenance.HeadSHA,
			Sources: provenance.Sources,
		},
		SemanticVerification: record.SemanticVerification, RequiresHumanReview: record.RequiresHumanReview,
	}
}
