package report

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AliMoharramy/gh-reviewproof/internal/app"
	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

var (
	ErrBuildNotReportable = errors.New("report input is not a retained, reportable finalized result")
	ErrBuildInvariant     = errors.New("finalized result violates the report mapping contract")
)

// Build converts a retained, reportable result into a detached, validated
// schema DTO. The result must remain valid for the duration of this call. Build
// neither mutates nor releases it, and checks its lifetime again before return.
func Build(result *app.FinalizedResult, toolVersion string, unresolved bool) (output Report, buildErr error) {
	var zero Report
	stage := DiagnosticStageReportMapping
	diagnosticID := DiagnosticIDReportMappingFailed
	recordOrdinal := 0
	defer func() {
		buildErr = withBuildDiagnostic(buildErr, DiagnosticInfo{Stage: stage, InvariantID: diagnosticID,
			RecordOrdinal: recordOrdinal})
	}()
	if result == nil || !result.Reportable() || !result.FinalPublicVisibilityConfirmed() {
		return zero, NewDiagnosticError(DiagnosticInfo{Stage: DiagnosticStageReportInput,
			InvariantID: DiagnosticIDReportInputNotReportable}, ErrBuildNotReportable)
	}
	if toolVersion == "" || !utf8.ValidString(toolVersion) {
		return zero, ErrBuildInvariant
	}

	identity := result.Identity()
	if !identity.Valid() || identity.Visibility() != ports.VisibilityPublic {
		return zero, ErrBuildInvariant
	}
	target := identity.Target()
	head := result.PinnedHead()
	if !target.Valid() || !head.Valid() || head != identity.HeadSHA() || !utf8.ValidString(target.Owner()) ||
		!utf8.ValidString(target.Repository()) {
		return zero, ErrBuildInvariant
	}
	state, ok := mapPRState(identity.State())
	if !ok {
		return zero, ErrBuildInvariant
	}
	startedAt, finishedAt := result.CaptureInterval()
	if startedAt.IsZero() || finishedAt.IsZero() || finishedAt.Before(startedAt) {
		return zero, ErrBuildInvariant
	}

	consistency, err := mapHeadConsistency(result.HeadConsistency())
	if err != nil {
		return zero, err
	}
	rechecked := Null[string]()
	if value := result.RecheckedHead(); value.Known() {
		if !value.Value.Valid() {
			return zero, ErrBuildInvariant
		}
		rechecked = Some(value.Value.String())
	}

	collections := result.CollectionSummary()
	counts := result.ReconciliationCounts()
	allCount := result.RecordCount()
	if allCount < 0 || int64(allCount) != counts.LogicalReviewRecords ||
		counts.ObservedGraphQLLogicalThreads < 0 || counts.ObservedRESTRoots < 0 {
		return zero, ErrBuildInvariant
	}
	restCoverage, ok := mapCoverage(coverageFromCollection(collections.RESTCoverage))
	if !ok {
		return zero, ErrBuildInvariant
	}
	threadCoverage, ok := mapCoverage(coverageFromEnumeration(collections.OuterCoverage))
	if !ok {
		return zero, ErrBuildInvariant
	}

	coverageReasons := newReasonSet()
	if restCoverage != CoverageComplete {
		coverageReasons.add(ReasonIncompleteComments)
	}
	if threadCoverage != CoverageComplete {
		coverageReasons.add(ReasonIncompleteThreads)
	}
	if _, authorKnown := identity.Author().Value(); !authorKnown {
		coverageReasons.add(ReasonMissingAuthor)
	}
	if err := addCollectionFailureReason(coverageReasons, collections.RESTFailure); err != nil {
		return zero, err
	}
	if err := addCollectionFailureReason(coverageReasons, collections.GraphQLFailure); err != nil {
		return zero, err
	}
	for _, reason := range result.GlobalConsistencyReasons() {
		mapped, ok := mapConsistencyReason(reason)
		if !ok {
			return zero, ErrBuildInvariant
		}
		coverageReasons.add(mapped)
	}
	warnings := newWarningSet()

	diagnostics := result.InspectionDiagnostics()
	for _, diagnostic := range diagnostics {
		switch diagnostic.Code {
		case app.InspectIssueComparisonTruncated:
			warnings.add(WarningComparisonTruncated)
		case app.InspectIssueResourceAdmission:
			switch diagnostic.Scope {
			case app.InspectDiagnosticScopeGlobal:
				coverageReasons.add(ReasonLimitExceeded)
			case app.InspectDiagnosticScopeRecord:
			case app.InspectDiagnosticScopeUnspecified:
				return zero, ErrBuildInvariant
			default:
				return zero, ErrBuildInvariant
			}
		}
	}

	fullRecords := make([]builtRecord, 0, allCount)
	for index := 0; index < allCount; index++ {
		attemptRecord, exists := result.RecordAt(index)
		if !exists {
			return zero, ErrBuildNotReportable
		}
		stage, diagnosticID, recordOrdinal = DiagnosticStageRecordMapping, DiagnosticIDRecordMappingFailed, index+1
		built, err := mapRecord(attemptRecord, identity, head, result.HeadConsistency(), finishedAt)
		if err != nil {
			return zero, err
		}
		fullRecords = append(fullRecords, built)
	}
	stage, diagnosticID, recordOrdinal = DiagnosticStageCollectionReasons, DiagnosticIDCollectionReasonMappingFailed, 0
	if err := mapCollectionIssues(fullRecords, collections.Issues, coverageReasons); err != nil {
		return zero, err
	}
	if err := addUnmaterializedReconciliationReasons(coverageReasons, result.ReconciliationIssues(), counts); err != nil {
		return zero, err
	}
	stage, diagnosticID, recordOrdinal = DiagnosticStageReportMapping, DiagnosticIDReportMappingFailed, 0
	if err := assignRecordIDs(fullRecords); err != nil {
		return zero, err
	}
	sortBuiltRecords(fullRecords)

	selected := make([]Record, 0, len(fullRecords))
	var omitted int64
	for _, built := range fullRecords {
		if unresolved && built.record.PlatformState.Resolved.Known && built.record.PlatformState.Resolved.Value {
			omitted++
			continue
		}
		selected = append(selected, built.record)
		coverageReasons.addAll(built.deferredReasons)
		switch built.identityKind {
		case app.RecordMatched:
		case app.RecordRESTOnly, app.RecordGraphQLOnly:
			// The v0.1.0 validator does not allow unmatched_comment alongside
			// definitive record evidence. Keep the specific limitation at report
			// scope, and only while an affected record remains selected.
			coverageReasons.add(ReasonUnmatchedComment)
		case app.RecordAmbiguous, app.RecordIdentityUnknown:
			coverageReasons.add(ReasonIdentityConflict)
		default:
			return zero, ErrBuildInvariant
		}
	}
	if omitted > int64(len(fullRecords)) || int64(len(selected)) > int64(len(fullRecords)) {
		return zero, ErrBuildInvariant
	}
	for _, record := range selected {
		for _, reason := range record.Coverage.Reasons {
			if !validReason(reason) {
				return zero, ErrBuildInvariant
			}
		}
		if record.Provenance.CompareFileListCoverage == ComparePotentiallyTruncated {
			warnings.add(WarningComparisonTruncated)
		}
	}

	status := ReportPartial
	if restCoverage == CoverageComplete && threadCoverage == CoverageComplete &&
		consistency == HeadMatchedOnRecheck && len(coverageReasons.values()) == 0 && selectedRecordsComplete(selected) {
		status = ReportComplete
	}
	if status == ReportPartial && len(coverageReasons.values()) == 0 && !hasRecordReasons(selected) {
		return zero, ErrBuildInvariant
	}

	report := Report{
		SchemaVersion: SchemaVersion, ToolVersion: strings.Clone(toolVersion),
		Repository: strings.Clone(target.Owner() + "/" + target.Repository()), PullRequest: target.PRNumber(),
		SourceURL: canonicalPRURL(target), PRState: state, HeadSHA: head.String(), RecheckedHeadSHA: rechecked,
		CaptureStartedAt: startedAt.UTC().Format(time.RFC3339Nano), CaptureFinishedAt: finishedAt.UTC().Format(time.RFC3339Nano),
		Coverage: GlobalCoverage{
			ReportStatus: status, RESTComments: restCoverage, ThreadEnumeration: threadCoverage,
			HeadConsistency: consistency, ThreadStateAtomic: false,
			ObservedThreadCount: counts.ObservedGraphQLLogicalThreads, ObservedRootCount: counts.ObservedRESTRoots,
			ObservedRecordCount: int64(allCount), SelectedRecordCount: int64(len(selected)), OmittedRecordCount: omitted,
			UnresolvedFilter: unresolved, Reasons: coverageReasons.values(), Warnings: warnings.values(),
		},
		Records: selected,
	}
	stage, diagnosticID = DiagnosticStageReportValidation, DiagnosticIDReportValidationFailed
	if err := report.Validate(); err != nil {
		if diagnostic, ok := DiagnosticFromError(err); ok {
			return zero, NewDiagnosticError(diagnostic, ErrBuildInvariant)
		}
		return zero, ErrBuildInvariant
	}
	if !result.Reportable() {
		return zero, NewDiagnosticError(DiagnosticInfo{Stage: DiagnosticStageReportMapping,
			InvariantID: DiagnosticIDReportMappingFailed}, ErrBuildNotReportable)
	}
	return report, nil
}

func withBuildDiagnostic(err error, info DiagnosticInfo) error {
	if err == nil {
		return nil
	}
	if _, ok := DiagnosticFromError(err); ok {
		return err
	}
	return NewDiagnosticError(info, err)
}

type builtRecord struct {
	record          Record
	canonical       []byte
	identityKind    app.RecordIdentityKind
	deferredReasons []Reason
	pathKnown       bool
	path            string
	startKnown      bool
	start           int64
	commentKnown    bool
	commentID       string
	graphKnown      bool
	graphID         string
}

func mapPRState(state ports.PRState) (PRState, bool) {
	switch state {
	case ports.PRStateOpen:
		return PRStateOpen, true
	case ports.PRStateClosed:
		return PRStateClosed, true
	case ports.PRStateMerged:
		return PRStateMerged, true
	default:
		return "", false
	}
}

func mapHeadConsistency(consistency app.HeadConsistency) (HeadConsistency, error) {
	switch consistency {
	case app.ConsistencyMatchedOnRecheck:
		return HeadMatchedOnRecheck, nil
	case app.ConsistencyChanged:
		return HeadChanged, nil
	case app.ConsistencyUnverified:
		return HeadUnverified, nil
	default:
		return "", ErrBuildInvariant
	}
}

func coverageFromCollection(value ports.CollectionCoverage) domain.CoverageState {
	switch value {
	case ports.CollectionCoverageComplete:
		return domain.CoverageComplete
	case ports.CollectionCoveragePartial:
		return domain.CoveragePartial
	default:
		return domain.CoverageUnknown
	}
}

func coverageFromEnumeration(value ports.EnumerationCoverage) domain.CoverageState {
	switch value {
	case ports.EnumerationCoverageComplete:
		return domain.CoverageComplete
	case ports.EnumerationCoveragePartial:
		return domain.CoveragePartial
	default:
		return domain.CoverageUnknown
	}
}

func mapCoverage(value domain.CoverageState) (CoverageState, bool) {
	switch value {
	case domain.CoverageComplete:
		return CoverageComplete, true
	case domain.CoveragePartial:
		return CoveragePartial, true
	case domain.CoverageUnknown:
		return CoverageUnknown, true
	default:
		return "", false
	}
}

func canonicalPRURL(target domain.Target) string {
	return fmt.Sprintf("https://github.com/%s/%s/pull/%d", target.Owner(), target.Repository(), target.PRNumber())
}

func selectedRecordsComplete(records []Record) bool {
	for _, record := range records {
		if record.Coverage.ReplyEnumeration != CoverageComplete || record.Coverage.RangeEvidence != CoverageComplete ||
			record.Evidence.Classification == ClassificationUnknown || record.Evidence.Classification == ClassificationFileRenamed ||
			record.Evidence.Classification == ClassificationFileRemoved || len(record.Coverage.Reasons) != 0 ||
			!record.PlatformState.Resolved.Known || !record.PlatformState.Outdated.Known ||
			!record.PlatformState.AuthorReplyObserved.Known {
			return false
		}
	}
	return true
}

func hasRecordReasons(records []Record) bool {
	for _, record := range records {
		if len(record.Coverage.Reasons) > 0 {
			return true
		}
	}
	return false
}
