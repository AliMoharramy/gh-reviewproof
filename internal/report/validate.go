package report

import (
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

var (
	sourceURLPattern = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/pull/([1-9][0-9]*)(#discussion_r[1-9][0-9]*)?$`)
	decimalIDPattern = regexp.MustCompile(`^[1-9][0-9]*$`)
	dateTimePattern  = regexp.MustCompile("^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])[Tt]([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](\\.[0-9]{1,9})?([Zz]|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$")
)

// Validate checks the v0.1.0 field contract and report cross-field invariants.
func (report Report) Validate() error {
	if report.SchemaVersion != SchemaVersion {
		return invalid("schema_version", "must be %q", SchemaVersion)
	}
	if report.ToolVersion == "" {
		return invalid("tool_version", "must be nonempty")
	}
	if report.PullRequest < 1 {
		return invalid("pull_request", "must be in the positive GraphQL Int range")
	}
	if _, err := targetForRepository(report.Repository, int64(report.PullRequest)); err != nil {
		return invalid("repository", "must satisfy the approved repository target grammar")
	}
	// The schema permits a discussion fragment on the report-level PR URL;
	// only record URLs have a comment_id to bind that fragment to.
	if err := validateSourceURL(report.SourceURL, report.Repository, report.PullRequest); err != nil {
		return invalid("source_url", "%v", err)
	}
	if !oneOf(report.PRState, PRStateOpen, PRStateClosed, PRStateMerged) {
		return invalid("pr_state", "has unsupported value %q", report.PRState)
	}
	if !canonicalSHA(report.HeadSHA) {
		return invalid("head_sha", "must be a canonical lowercase full SHA")
	}
	if report.RecheckedHeadSHA.Known && !canonicalSHA(report.RecheckedHeadSHA.Value) {
		return invalid("rechecked_head_sha", "must be null or a canonical lowercase full SHA")
	}
	startedAt, err := parseDateTime(report.CaptureStartedAt)
	if err != nil {
		return invalid("capture_started_at", "%v", err)
	}
	finishedAt, err := parseDateTime(report.CaptureFinishedAt)
	if err != nil {
		return invalid("capture_finished_at", "%v", err)
	}
	if finishedAt.Before(startedAt) {
		return invalid("capture_finished_at", "must not be before capture_started_at")
	}

	coverage := report.Coverage
	if !oneOf(coverage.ReportStatus, ReportComplete, ReportPartial) {
		return invalid("coverage.report_status", "has unsupported value %q", coverage.ReportStatus)
	}
	if !validCoverageState(coverage.RESTComments) || !validCoverageState(coverage.ThreadEnumeration) {
		return invalid("coverage", "contains an unsupported collection coverage value")
	}
	if !oneOf(coverage.HeadConsistency, HeadMatchedOnRecheck, HeadChanged, HeadUnverified) {
		return invalid("coverage.head_consistency", "has unsupported value %q", coverage.HeadConsistency)
	}
	if coverage.ThreadStateAtomic {
		return invalid("coverage.thread_state_atomic", "must always be false")
	}
	for name, count := range map[string]int64{
		"observed_thread_count": coverage.ObservedThreadCount,
		"observed_root_count":   coverage.ObservedRootCount,
		"observed_record_count": coverage.ObservedRecordCount,
		"selected_record_count": coverage.SelectedRecordCount,
		"omitted_record_count":  coverage.OmittedRecordCount,
	} {
		if count < 0 {
			return invalid("coverage."+name, "must be nonnegative")
		}
	}
	if coverage.OmittedRecordCount > coverage.ObservedRecordCount || coverage.SelectedRecordCount != coverage.ObservedRecordCount-coverage.OmittedRecordCount {
		return invalid("coverage", "selected and omitted record counts must sum to observed records")
	}
	if coverage.SelectedRecordCount != int64(len(report.Records)) {
		return invalid("coverage.selected_record_count", "must equal the number of records")
	}
	if !coverage.UnresolvedFilter && coverage.OmittedRecordCount != 0 {
		return invalid("coverage.omitted_record_count", "must be zero when unresolved_filter is false")
	}
	if report.Records == nil {
		return invalid("records", "must be an array")
	}
	if err := validateReasons("coverage.reasons", coverage.Reasons); err != nil {
		return err
	}
	if containsReason(coverage.Reasons, ReasonUnknownVisibility) {
		return invalid("coverage.reasons", "unknown visibility is fatal and cannot produce a report")
	}
	if err := validateWarnings(coverage.Warnings); err != nil {
		return err
	}
	if containsReason(coverage.Reasons, ReasonComparisonTruncated) && !containsWarning(coverage.Warnings, WarningComparisonTruncated) {
		return invalid("coverage.warnings", "must include comparison_truncated when that limitation reason is present")
	}
	if coverage.RESTComments != CoverageComplete && !containsReason(coverage.Reasons, ReasonIncompleteComments) {
		return invalid("coverage.reasons", "must include incomplete_comments for incomplete REST comment coverage")
	}
	if coverage.ThreadEnumeration != CoverageComplete && !containsReason(coverage.Reasons, ReasonIncompleteThreads) {
		return invalid("coverage.reasons", "must include incomplete_threads for incomplete thread enumeration")
	}
	if coverage.RESTComments == CoverageComplete && containsReason(coverage.Reasons, ReasonIncompleteComments) {
		return invalid("coverage.reasons", "cannot claim incomplete_comments when REST comment coverage is complete")
	}
	if coverage.ThreadEnumeration == CoverageComplete && containsReason(coverage.Reasons, ReasonIncompleteThreads) {
		return invalid("coverage.reasons", "cannot claim incomplete_threads when thread enumeration is complete")
	}

	switch coverage.HeadConsistency {
	case HeadMatchedOnRecheck:
		if !report.RecheckedHeadSHA.Known || report.RecheckedHeadSHA.Value != report.HeadSHA {
			return invalid("coverage.head_consistency", "matched_on_recheck requires rechecked_head_sha to equal head_sha")
		}
		if containsReason(coverage.Reasons, ReasonHeadChanged) || containsReason(coverage.Reasons, ReasonHeadRecheckFailed) {
			return invalid("coverage.reasons", "head inconsistency reasons conflict with matched_on_recheck")
		}
	case HeadChanged:
		if !report.RecheckedHeadSHA.Known || report.RecheckedHeadSHA.Value == report.HeadSHA {
			return invalid("rechecked_head_sha", "changed head consistency requires a different full SHA")
		}
		if !containsReason(coverage.Reasons, ReasonHeadChanged) {
			return invalid("coverage.reasons", "must include head_changed")
		}
	case HeadUnverified:
		if report.RecheckedHeadSHA.Known {
			return invalid("rechecked_head_sha", "unverified head consistency requires null")
		}
		if !containsReason(coverage.Reasons, ReasonHeadRecheckFailed) {
			return invalid("coverage.reasons", "must include head_recheck_failed")
		}
	}

	seenIDs := make(map[string]struct{}, len(report.Records))
	hasRecordReason := false
	hasIncompleteRecord := false
	needsComparisonWarning := false
	hasRecordTruncationReason := false
	for i := range report.Records {
		record := &report.Records[i]
		path := fmt.Sprintf("records[%d]", i)
		if _, exists := seenIDs[record.RecordID]; exists {
			return invalid(path+".record_id", "must be unique")
		}
		seenIDs[record.RecordID] = struct{}{}
		if err := validateRecord(*record, path, report.Repository, report.PullRequest, report.HeadSHA,
			coverage.HeadConsistency, coverage.UnresolvedFilter, i+1); err != nil {
			return err
		}
		if containsReason(coverage.Reasons, ReasonMissingAuthor) && record.PlatformState.AuthorReplyObserved.Known {
			return invalid(path+".platform_state.author_reply_observed", "must be null when the report-level author is missing")
		}
		if record.Provenance.CompareFileListCoverage == ComparePotentiallyTruncated {
			needsComparisonWarning = true
		}
		if containsReason(record.Coverage.Reasons, ReasonComparisonTruncated) {
			hasRecordTruncationReason = true
		}
		if len(record.Coverage.Reasons) != 0 {
			hasRecordReason = true
		}
		if record.Coverage.ReplyEnumeration != CoverageComplete || record.Coverage.RangeEvidence != CoverageComplete ||
			record.Evidence.Classification == ClassificationUnknown || record.Evidence.Classification == ClassificationFileRenamed || record.Evidence.Classification == ClassificationFileRemoved ||
			!record.PlatformState.Resolved.Known || !record.PlatformState.Outdated.Known || !record.PlatformState.AuthorReplyObserved.Known {
			hasIncompleteRecord = true
		}
	}
	if needsComparisonWarning && !containsWarning(coverage.Warnings, WarningComparisonTruncated) {
		return invalid("coverage.warnings", "must include comparison_truncated for a potentially truncated comparison list")
	}
	if containsReason(coverage.Reasons, ReasonComparisonTruncated) && !hasRecordTruncationReason {
		return invalid("coverage.reasons", "comparison_truncated as a limitation requires an affected selected record")
	}
	if coverage.ReportStatus == ReportComplete {
		if coverage.RESTComments != CoverageComplete || coverage.ThreadEnumeration != CoverageComplete || coverage.HeadConsistency != HeadMatchedOnRecheck {
			return invalid("coverage.report_status", "complete requires complete collections and a matched head recheck")
		}
		if len(coverage.Reasons) != 0 || hasRecordReason || hasIncompleteRecord {
			return invalid("coverage.report_status", "complete cannot contain report limitations or incomplete selected records")
		}
	}
	if coverage.ReportStatus == ReportPartial && len(coverage.Reasons) == 0 && !hasRecordReason {
		return invalid("coverage.report_status", "partial requires at least one typed limitation reason")
	}
	return nil
}

func validateRecord(record Record, path, repository string, pullRequest int32, headSHA string,
	headConsistency HeadConsistency, unresolvedFilter bool, recordOrdinal int) error {
	if record.RecordID == "" {
		return invalid(path+".record_id", "must be nonempty")
	}
	if record.ThreadID.Known && record.ThreadID.Value == "" {
		return invalid(path+".thread_id", "must be null or nonempty")
	}
	if record.CommentNodeID.Known && record.CommentNodeID.Value == "" {
		return invalid(path+".comment_node_id", "must be null or nonempty")
	}
	if record.CommentID.Known && !decimalIDPattern.MatchString(record.CommentID.Value) {
		return invalid(path+".comment_id", "must be null or a positive decimal string")
	}
	if err := validateSourceURL(record.SourceURL, repository, pullRequest); err != nil {
		return invalid(path+".source_url", "%v", err)
	}
	if err := validateCommentURLIdentity(record.SourceURL, record.CommentID); err != nil {
		return invalid(path+".source_url", "%v", err)
	}
	if record.SemanticVerification != "unknown" {
		return invalid(path+".semantic_verification", "must always be unknown")
	}
	if !record.RequiresHumanReview {
		return invalid(path+".requires_human_review", "must always be true")
	}
	if unresolvedFilter && record.PlatformState.Resolved.Known && record.PlatformState.Resolved.Value {
		return invalid(path+".platform_state.resolved", "resolved records cannot be selected by unresolved_filter")
	}
	if err := validateAnchor(record.Anchor, path+".anchor"); err != nil {
		return err
	}
	if !validCoverageState(record.Coverage.ReplyEnumeration) || !validCoverageState(record.Coverage.RangeEvidence) {
		return recordValidationError(record, DiagnosticIDRecordCoverageStateInvalid, recordOrdinal, "",
			invalid(path+".coverage", "contains an unsupported coverage value"))
	}
	if err := validateReasons(path+".coverage.reasons", record.Coverage.Reasons); err != nil {
		return recordValidationError(record, DiagnosticIDRecordCoverageReasonsInvalid, recordOrdinal,
			firstValidDiagnosticReason(record.Coverage.Reasons), err)
	}
	if containsReason(record.Coverage.Reasons, ReasonUnknownVisibility) {
		return recordValidationError(record, DiagnosticIDRecordForbiddenVisibilityReason, recordOrdinal,
			ReasonUnknownVisibility, invalid(path+".coverage.reasons", "unknown visibility is fatal and cannot produce a report"))
	}
	if containsReason(record.Coverage.Reasons, ReasonMissingAuthor) && record.PlatformState.AuthorReplyObserved.Known {
		return invalid(path+".platform_state.author_reply_observed", "must be null when the author is missing")
	}
	if record.PlatformState.AuthorReplyObserved.Known && !record.PlatformState.AuthorReplyObserved.Value && record.Coverage.ReplyEnumeration != CoverageComplete {
		return invalid(path+".platform_state.author_reply_observed", "known false requires complete reply enumeration")
	}
	if record.Coverage.ReplyEnumeration != CoverageComplete &&
		!containsReason(record.Coverage.Reasons, ReasonIncompleteThreads) &&
		!containsReason(record.Coverage.Reasons, ReasonIncompleteComments) {
		return recordValidationError(record, DiagnosticIDRecordIncompleteRepliesNoLimitation, recordOrdinal, "",
			invalid(path+".coverage.reasons", "must identify incomplete thread or comment enumeration"))
	}
	if record.Coverage.RangeEvidence != CoverageComplete && len(record.Coverage.Reasons) == 0 {
		return recordValidationError(record, DiagnosticIDRecordIncompleteRangeNoReason, recordOrdinal, "",
			invalid(path+".coverage.reasons", "must identify why range evidence is incomplete"))
	}
	if err := validateEvidence(record, path, headConsistency, recordOrdinal); err != nil {
		return err
	}
	if containsReason(record.Coverage.Reasons, ReasonComparisonTruncated) &&
		(record.Coverage.RangeEvidence == CoverageComplete || record.Evidence.Classification != ClassificationUnknown || record.Provenance.CompareFileListCoverage != ComparePotentiallyTruncated) {
		return recordValidationError(record, DiagnosticIDRecordComparisonTruncationInvalid, recordOrdinal,
			ReasonComparisonTruncated, invalid(path+".coverage.reasons", "comparison_truncated requires missing selected evidence from a potentially truncated list"))
	}
	if err := validateProvenance(record.Provenance, record.Anchor, path+".provenance", headSHA); err != nil {
		return err
	}
	if err := validateEvidenceProvenance(record, path, headConsistency); err != nil {
		return err
	}
	if headConsistency != HeadMatchedOnRecheck && patchVerificationIsVerified(record.Evidence.PatchVerification) {
		return invalid(path+".evidence.patch_verification", "head inconsistency requires verified structural state to be cleared")
	}
	if headConsistency != HeadMatchedOnRecheck {
		if record.Evidence.Classification != ClassificationUnknown ||
			record.Evidence.FileChanged.Known || record.Evidence.DirectOverlap.Known ||
			record.Evidence.NearestChangedOldLineDistance.Known || record.Evidence.NearestChangedOldLines.Known ||
			record.Evidence.ChangedOldRanges.Known || record.Evidence.InsertionBoundaries.Known || record.Evidence.AdjacentInsertion.Known {
			return invalid(path+".evidence", "head inconsistency requires unknown classification and cleared structural assertions")
		}
		reason := ReasonHeadChanged
		if headConsistency == HeadUnverified {
			reason = ReasonHeadRecheckFailed
		}
		if !containsReason(record.Coverage.Reasons, reason) {
			return recordValidationError(record, DiagnosticIDRecordHeadConsistencyReasonMissing, recordOrdinal, reason,
				invalid(path+".coverage.reasons", "must include %q when head consistency invalidates evidence", reason))
		}
	}
	return nil
}

func firstValidDiagnosticReason(reasons []Reason) Reason {
	for _, reason := range reasons {
		if validReason(reason) {
			return reason
		}
	}
	return ""
}

func validateAnchor(anchor Anchor, path string) error {
	if anchor.Path.Known && anchor.Path.Value == "" {
		return invalid(path+".path", "must be null or nonempty")
	}
	if anchor.Side.Known && !oneOf(anchor.Side.Value, SideRight, SideLeft) {
		return invalid(path+".side", "has unsupported value %q", anchor.Side.Value)
	}
	if anchor.StartSide.Known && !oneOf(anchor.StartSide.Value, SideRight, SideLeft) {
		return invalid(path+".start_side", "has unsupported value %q", anchor.StartSide.Value)
	}
	if anchor.Subject.Known && !oneOf(anchor.Subject.Value, SubjectLine, SubjectFile) {
		return invalid(path+".subject", "has unsupported value %q", anchor.Subject.Value)
	}
	for name, value := range map[string]Nullable[string]{
		"original_commit_sha": anchor.OriginalCommitSHA,
		"comment_commit_sha":  anchor.CommentCommitSHA,
	} {
		if value.Known && !canonicalSHA(value.Value) {
			return invalid(path+"."+name, "must be null or a canonical lowercase full SHA")
		}
	}
	if anchor.Start.Known && anchor.Start.Value < 1 {
		return invalid(path+".start", "must be null or a positive line number")
	}
	if anchor.End.Known && anchor.End.Value < 1 {
		return invalid(path+".end", "must be null or a positive line number")
	}
	if anchor.Start.Known && anchor.End.Known && anchor.Start.Value > anchor.End.Value {
		return invalid(path, "start must not exceed end")
	}
	return nil
}

func validateEvidence(record Record, path string, headConsistency HeadConsistency, recordOrdinal int) error {
	evidence := record.Evidence
	evidencePath := path + ".evidence"
	if !oneOf(evidence.Classification, ClassificationRangeOverlap, ClassificationAdjacentInsert, ClassificationChangeElsewhere, ClassificationFileUnchanged, ClassificationFileRenamed, ClassificationFileRemoved, ClassificationUnknown) {
		return invalid(evidencePath+".classification", "has unsupported value %q", evidence.Classification)
	}
	if !oneOf(evidence.PatchVerification, PatchLineReconstructionVerified, PatchIdenticalBytesVerified, PatchFailed, PatchUnavailable, PatchNotApplicable) {
		return invalid(evidencePath+".patch_verification", "has unsupported value %q", evidence.PatchVerification)
	}
	if headConsistency == HeadMatchedOnRecheck && evidence.PatchVerification == PatchIdenticalBytesVerified &&
		(!evidence.FileChanged.Known || evidence.FileChanged.Value) {
		return invalid(evidencePath+".file_changed", "identical-byte verification requires file_changed=false")
	}
	if evidence.NearestChangedOldLineDistance.Known && evidence.NearestChangedOldLineDistance.Value < 0 {
		return invalid(evidencePath+".nearest_changed_old_line_distance", "must be null or nonnegative")
	}
	if evidence.NearestChangedOldLines.Known && evidence.NearestChangedOldLines.Value == nil {
		return invalid(evidencePath+".nearest_changed_old_lines", "known arrays must be non-nil; use null for unknown")
	}
	if evidence.ChangedOldRanges.Known && evidence.ChangedOldRanges.Value == nil {
		return invalid(evidencePath+".changed_old_ranges", "known arrays must be non-nil; use null for unknown")
	}
	if evidence.InsertionBoundaries.Known && evidence.InsertionBoundaries.Value == nil {
		return invalid(evidencePath+".insertion_boundaries", "known arrays must be non-nil; use null for unknown")
	}
	if evidence.Classification == ClassificationUnknown {
		if len(record.Coverage.Reasons) == 0 {
			return recordValidationError(record, DiagnosticIDRecordUnknownClassNoReason, recordOrdinal, "",
				invalid(path+".coverage.reasons", "unknown classification requires an applicable reason"))
		}
		if record.Coverage.RangeEvidence == CoverageComplete {
			return invalid(path+".coverage.range_evidence", "unknown classification requires partial or unknown range coverage")
		}
		if evidence.DirectOverlap.Known || evidence.NearestChangedOldLineDistance.Known || evidence.NearestChangedOldLines.Known || evidence.ChangedOldRanges.Known || evidence.InsertionBoundaries.Known || evidence.AdjacentInsertion.Known {
			return invalid(evidencePath, "unknown classification requires null range observations and collections")
		}
		eligibility := anchorEligibility(record.Anchor)
		if !eligibility.Eligible {
			for _, reason := range eligibility.Reasons {
				if !containsReason(record.Coverage.Reasons, Reason(reason.String())) {
					return recordValidationError(record, DiagnosticIDRecordUnsupportedAnchorReasonMissing, recordOrdinal,
						Reason(reason.String()), invalid(path+".coverage.reasons", "unsupported anchor requires reason %q", reason))
				}
			}
		}
		return validateBlobAssertions(record, evidencePath)
	}
	if evidence.Classification == ClassificationFileRenamed || evidence.Classification == ClassificationFileRemoved {
		if record.Provenance.Relation != RelationAncestor {
			return recordValidationError(record, DiagnosticIDRecordRenameRemovalInconsistent, recordOrdinal, "",
				invalid(path+".provenance.relation", "file-level rename/removal requires distinct known endpoint commits"))
		}
		if !evidence.FileChanged.Known || !evidence.FileChanged.Value {
			return recordValidationError(record, DiagnosticIDRecordRenameRemovalInconsistent, recordOrdinal, "",
				invalid(evidencePath+".file_changed", "file-level rename/removal requires a known changed file"))
		}
		if evidence.DirectOverlap.Known || evidence.NearestChangedOldLineDistance.Known || evidence.NearestChangedOldLines.Known || evidence.ChangedOldRanges.Known || evidence.InsertionBoundaries.Known || evidence.AdjacentInsertion.Known {
			return recordValidationError(record, DiagnosticIDRecordRenameRemovalInconsistent, recordOrdinal, "",
				invalid(evidencePath, "file-level rename/removal keeps range evidence unknown in v0.1.0"))
		}
		if record.Coverage.RangeEvidence != CoveragePartial {
			return recordValidationError(record, DiagnosticIDRecordRenameRemovalInconsistent, recordOrdinal, "",
				invalid(path+".coverage.range_evidence", "file-level rename/removal requires partial range coverage"))
		}
		reason := ReasonUnsupportedRename
		if evidence.Classification == ClassificationFileRemoved {
			reason = ReasonFileRemoved
		}
		if !containsReason(record.Coverage.Reasons, reason) {
			return recordValidationError(record, DiagnosticIDRecordRenameRemovalReasonMissing, recordOrdinal, reason,
				invalid(path+".coverage.reasons", "file-level classification requires reason %q", reason))
		}
		for _, source := range []Source{SourceRESTCompare, SourceRESTGitCommit, SourceRESTGitTree} {
			if !containsSource(record.Provenance.Sources, source) {
				return recordValidationError(record, DiagnosticIDRecordRenameRemovalInconsistent, recordOrdinal, reason,
					invalid(path+".provenance.sources", "file-level classification requires source %q", source))
			}
		}
		if evidence.Classification == ClassificationFileRemoved {
			if !record.Provenance.OldBlob.Known || record.Provenance.HeadBlob.Known {
				return recordValidationError(record, DiagnosticIDRecordRenameRemovalInconsistent, recordOrdinal, reason,
					invalid(path+".provenance", "file_removed requires a known old blob and a null head blob"))
			}
		} else if !record.Provenance.OldBlob.Known || !record.Provenance.HeadBlob.Known {
			return recordValidationError(record, DiagnosticIDRecordRenameRemovalInconsistent, recordOrdinal, reason,
				invalid(path+".provenance", "file_renamed requires known old and head blob identities"))
		}
		if evidence.PatchVerification != PatchNotApplicable && evidence.PatchVerification != PatchUnavailable && evidence.PatchVerification != PatchFailed {
			return recordValidationError(record, DiagnosticIDRecordRenameRemovalInconsistent, recordOrdinal, reason,
				invalid(evidencePath+".patch_verification", "file-level rename/removal cannot claim verified range evidence"))
		}
		if err := validateBlobAssertions(record, evidencePath); err != nil {
			return recordValidationError(record, DiagnosticIDRecordRenameRemovalInconsistent, recordOrdinal, reason, err)
		}
		return nil
	}
	if headConsistency != HeadMatchedOnRecheck {
		return invalid(evidencePath, "definitive classification requires a matched head recheck")
	}
	if !anchorEligibility(record.Anchor).Eligible {
		return invalid(evidencePath, "definitive classification requires a valid original RIGHT inline anchor")
	}
	if record.Coverage.RangeEvidence != CoverageComplete {
		return recordValidationError(record, DiagnosticIDRecordDefinitiveRangeIncomplete, recordOrdinal, "",
			invalid(path+".coverage.range_evidence", "definitive range evidence requires complete range coverage"))
	}
	for _, reason := range record.Coverage.Reasons {
		if !reasonIndependentOfRangeEvidence(reason) {
			return recordValidationError(record, DiagnosticIDRecordDefinitiveReasonIncompatible, recordOrdinal, reason,
				invalid(path+".coverage.reasons", "limitation %q is incompatible with definitive range evidence", reason))
		}
	}
	if !oneOf(record.Provenance.Relation, RelationAncestor, RelationIdentical) {
		return invalid(path+".provenance.relation", "definitive classification requires a known commit relation")
	}
	if !evidence.FileChanged.Known || !evidence.DirectOverlap.Known || !evidence.NearestChangedOldLines.Known || !evidence.ChangedOldRanges.Known || !evidence.InsertionBoundaries.Known || !evidence.AdjacentInsertion.Known {
		return invalid(evidencePath, "definitive classification requires known file and range observations")
	}
	if !patchVerificationIsVerified(evidence.PatchVerification) {
		return invalid(evidencePath+".patch_verification", "definitive classification requires verified immutable evidence")
	}
	if evidence.PatchVerification == PatchIdenticalBytesVerified && record.Provenance.Relation != RelationIdentical && evidence.FileChanged.Value {
		return invalid(evidencePath+".patch_verification", "identical-byte verification cannot assert changed file content")
	}
	if err := validateLineCollections(evidence, record.Anchor, evidencePath); err != nil {
		return err
	}
	if err := validateBlobAssertions(record, evidencePath); err != nil {
		return err
	}
	if evidence.PatchVerification == PatchIdenticalBytesVerified && evidence.FileChanged.Value {
		return invalid(evidencePath+".file_changed", "identical-byte verification cannot assert a changed file")
	}
	if record.Provenance.Relation == RelationIdentical && (evidence.FileChanged.Value || len(evidence.ChangedOldRanges.Value) != 0 || len(evidence.InsertionBoundaries.Value) != 0) {
		return invalid(path+".provenance.relation", "identical endpoint commits cannot contain changed file facts")
	}
	return validateClassification(evidence, evidencePath)
}

func validateLineCollections(evidence Evidence, anchor Anchor, path string) error {
	ranges := evidence.ChangedOldRanges.Value
	nearest := evidence.NearestChangedOldLines.Value
	boundaries := evidence.InsertionBoundaries.Value
	for i, interval := range ranges {
		if interval[0] < 1 || interval[1] < interval[0] {
			return invalid(fmt.Sprintf("%s.changed_old_ranges[%d]", path, i), "must be a positive inclusive range")
		}
		if i > 0 {
			previous := ranges[i-1]
			if interval[0] <= previous[1] || previous[1] < math.MaxInt64 && interval[0] == previous[1]+1 {
				return invalid(path+".changed_old_ranges", "must be sorted, coalesced, and non-overlapping")
			}
		}
	}
	for i, boundary := range boundaries {
		if boundary < 0 || i > 0 && boundary <= boundaries[i-1] {
			return invalid(path+".insertion_boundaries", "must be sorted, unique, and nonnegative")
		}
	}
	if !domainPatchCollectionsValid(ranges, boundaries) {
		return invalid(path, "removed ranges and pure insertion boundaries contradict C03 patch invariants")
	}
	if len(ranges) == 0 {
		if evidence.NearestChangedOldLineDistance.Known || len(nearest) != 0 {
			return invalid(path, "no removed intervals requires null nearest distance and a known-empty nearest interval array")
		}
		if evidence.DirectOverlap.Value {
			return invalid(path+".direct_overlap", "cannot be true when no removed intervals are present")
		}
	} else {
		if !evidence.NearestChangedOldLineDistance.Known {
			return invalid(path+".nearest_changed_old_line_distance", "must be known when removed intervals exist")
		}
		start := anchor.Start.Value
		end := anchor.End.Value
		minimum := int64(math.MaxInt64)
		wantNearest := make([]LineInterval, 0, len(ranges))
		wantOverlap := false
		for _, interval := range ranges {
			distance := intervalDistance(start, end, interval)
			if distance == 0 {
				wantOverlap = true
			}
			if distance < minimum {
				minimum = distance
				wantNearest = wantNearest[:0]
				wantNearest = append(wantNearest, interval)
			} else if distance == minimum {
				wantNearest = append(wantNearest, interval)
			}
		}
		if evidence.NearestChangedOldLineDistance.Value != minimum {
			return invalid(path+".nearest_changed_old_line_distance", "does not match the minimum interval distance")
		}
		if evidence.DirectOverlap.Value != wantOverlap {
			return invalid(path+".direct_overlap", "must reflect overlap with removed old-line intervals")
		}
		if !sameIntervals(nearest, wantNearest) {
			return invalid(path+".nearest_changed_old_lines", "must contain every nearest tied interval and no others")
		}
	}
	start := anchor.Start.Value
	end := anchor.End.Value
	wantAdjacent := false
	for _, boundary := range boundaries {
		if boundary >= start-1 && boundary <= end {
			wantAdjacent = true
			break
		}
	}
	if evidence.AdjacentInsertion.Value != wantAdjacent {
		return invalid(path+".adjacent_insertion", "must reflect insertion boundaries in [start-1,end]")
	}
	if !evidence.FileChanged.Value && (evidence.DirectOverlap.Value || wantAdjacent || len(ranges) != 0 || len(boundaries) != 0) {
		return invalid(path+".file_changed", "unchanged file cannot contain structural changes")
	}
	return nil
}

func validateClassification(evidence Evidence, path string) error {
	want := ClassificationChangeElsewhere
	switch {
	case !evidence.FileChanged.Value:
		want = ClassificationFileUnchanged
	case evidence.DirectOverlap.Value:
		want = ClassificationRangeOverlap
	case evidence.AdjacentInsertion.Value:
		want = ClassificationAdjacentInsert
	}
	if evidence.Classification != want {
		return invalid(path+".classification", "does not match structural evidence; expected %q", want)
	}
	if evidence.Classification == ClassificationFileUnchanged {
		if evidence.NearestChangedOldLineDistance.Known || len(evidence.NearestChangedOldLines.Value) != 0 || len(evidence.ChangedOldRanges.Value) != 0 || len(evidence.InsertionBoundaries.Value) != 0 || evidence.DirectOverlap.Value || evidence.AdjacentInsertion.Value {
			return invalid(path, "file_unchanged requires false overlap, null nearest distance, and known-empty ranges and boundaries")
		}
	}
	return nil
}

func validateProvenance(provenance Provenance, anchor Anchor, path, headSHA string) error {
	if provenance.Provider != ProviderGitHubRemote {
		return invalid(path+".provider", "has unsupported value %q", provenance.Provider)
	}
	if provenance.AlgorithmVersion != AlgorithmRemoteUnifiedV1 {
		return invalid(path+".algorithm_version", "has unsupported value %q", provenance.AlgorithmVersion)
	}
	if provenance.ComparisonType != ComparisonEndpointNetDiff {
		return invalid(path+".comparison_type", "has unsupported value %q", provenance.ComparisonType)
	}
	if provenance.RESTAPIVersion != RESTAPIVersion20260310 {
		return invalid(path+".rest_api_version", "has unsupported value %q", provenance.RESTAPIVersion)
	}
	if !oneOf(provenance.Relation, RelationAncestor, RelationIdentical, RelationUnknown) {
		return invalid(path+".relation", "has unsupported value %q", provenance.Relation)
	}
	if !oneOf(provenance.CompareFileListCoverage, CompareNotTruncatedObserved, ComparePotentiallyTruncated, CompareNotApplicable, CompareUnknown) {
		return invalid(path+".compare_file_list_coverage", "has unsupported value %q", provenance.CompareFileListCoverage)
	}
	for name, value := range map[string]Nullable[string]{"old_blob": provenance.OldBlob, "head_blob": provenance.HeadBlob} {
		if value.Known && !canonicalSHA(value.Value) {
			return invalid(path+"."+name, "must be null or a canonical lowercase full blob SHA")
		}
	}
	if !canonicalSHA(provenance.HeadSHA) {
		return invalid(path+".head_sha", "must be a canonical lowercase full SHA")
	}
	if provenance.HeadSHA != headSHA {
		return invalid(path+".head_sha", "must match the report head snapshot")
	}
	if _, err := parseDateTime(provenance.ObservedAt); err != nil {
		return invalid(path+".observed_at", "%v", err)
	}
	if provenance.Sources == nil {
		return invalid(path+".sources", "must be an array")
	}
	for i, source := range provenance.Sources {
		if !oneOf(source, SourceRESTPR, SourceRESTComments, SourceGraphQLThreads, SourceRESTCompare, SourceRESTContents, SourceRESTGitTree, SourceRESTGitBlob, SourceRESTGitCommit) {
			return invalid(fmt.Sprintf("%s.sources[%d]", path, i), "has unsupported value %q", source)
		}
	}
	if provenance.Relation == RelationIdentical {
		if !anchor.OriginalCommitSHA.Known || anchor.OriginalCommitSHA.Value != headSHA {
			return invalid(path+".relation", "identical requires original and head commit identities to match")
		}
	}
	if provenance.Relation == RelationAncestor {
		if !anchor.OriginalCommitSHA.Known || anchor.OriginalCommitSHA.Value == headSHA {
			return invalid(path+".relation", "ancestor requires distinct known endpoint SHAs")
		}
		if !containsSource(provenance.Sources, SourceRESTCompare) {
			return invalid(path+".sources", "ancestor relation requires compare provenance")
		}
		if !oneOf(provenance.CompareFileListCoverage, CompareNotTruncatedObserved, ComparePotentiallyTruncated) {
			return invalid(path+".compare_file_list_coverage", "ancestor relation requires observed comparison-list coverage")
		}
	}
	return nil
}

func validateEvidenceProvenance(record Record, path string, headConsistency HeadConsistency) error {
	if headConsistency != HeadMatchedOnRecheck {
		// The old provenance remains historical context after structural assertions
		// have been cleared for an inconsistent head.
		return nil
	}

	provenance := record.Provenance
	evidence := record.Evidence
	fileLevelClassification := evidence.Classification == ClassificationFileRenamed || evidence.Classification == ClassificationFileRemoved
	patchVerified := patchVerificationIsVerified(evidence.PatchVerification)
	if fileLevelClassification || evidence.FileChanged.Known || patchVerified {
		if !record.Anchor.Path.Known {
			return invalid(path+".anchor.path", "verified file assertions require a known repository-relative path")
		}
		if _, err := domain.NewRepoPath(record.Anchor.Path.Value); err != nil {
			return invalid(path+".anchor.path", "verified file assertions require a valid repository-relative path")
		}
	}
	if patchVerified && !oneOf(provenance.Relation, RelationAncestor, RelationIdentical) {
		return invalid(path+".provenance.relation", "verified patch evidence requires a known endpoint relation")
	}
	if fileLevelClassification {
		return nil
	}

	needsVerifiedEndpoints := patchVerified ||
		evidence.Classification == ClassificationUnknown && evidence.FileChanged.Known
	if !needsVerifiedEndpoints {
		return nil
	}
	if !provenance.OldBlob.Known || !provenance.HeadBlob.Known {
		return invalid(path+".provenance", "verified structural or file-change assertions require both endpoint blob identities")
	}
	if !hasImmutableEndpointFileSources(provenance.Sources) {
		return invalid(path+".provenance.sources", "verified file assertions require commit, tree, and contents or blob sources")
	}
	if evidence.PatchVerification == PatchLineReconstructionVerified && !containsSource(provenance.Sources, SourceRESTCompare) {
		return invalid(path+".provenance.sources", "line reconstruction requires compare provenance")
	}
	if evidence.PatchVerification == PatchIdenticalBytesVerified && provenance.OldBlob.Value != provenance.HeadBlob.Value {
		return invalid(path+".provenance", "identical-byte verification requires matching endpoint blob identities")
	}
	if evidence.Classification == ClassificationUnknown && evidence.FileChanged.Known {
		switch provenance.Relation {
		case RelationAncestor, RelationIdentical:
		default:
			return invalid(path+".provenance.relation", "known file_changed requires a known endpoint relation")
		}
	}
	return nil
}

// Endpoint source enums are consistency metadata for an assertion; their
// presence does not prove that a provider request or content verification ran.
func hasImmutableEndpointFileSources(sources []Source) bool {
	return containsSource(sources, SourceRESTGitCommit) && containsSource(sources, SourceRESTGitTree) &&
		(containsSource(sources, SourceRESTContents) || containsSource(sources, SourceRESTGitBlob))
}

func reasonIndependentOfRangeEvidence(reason Reason) bool {
	// These reasons describe reply/comment observations; all other record
	// limitations may undermine structural evidence and remain fail-closed.
	switch reason {
	case ReasonIncompleteComments, ReasonIncompleteThreads, ReasonMissingAuthor:
		return true
	default:
		return false
	}
}

func validateBlobAssertions(record Record, path string) error {
	oldBlob := record.Provenance.OldBlob
	headBlob := record.Provenance.HeadBlob
	if record.Provenance.Relation == RelationIdentical {
		if record.Evidence.FileChanged.Known && record.Evidence.FileChanged.Value {
			return invalid(path+".file_changed", "identical endpoint commits cannot assert changed file content")
		}
		if oldBlob.Known && headBlob.Known && oldBlob.Value != headBlob.Value {
			return invalid(path+".provenance", "identical endpoint commits cannot have different known blob identities")
		}
	}
	if oldBlob.Known && headBlob.Known {
		if oldBlob.Value == headBlob.Value && record.Evidence.FileChanged.Known && record.Evidence.FileChanged.Value && record.Evidence.Classification != ClassificationFileRenamed {
			return invalid(path+".file_changed", "conflicts with identical known blob identities")
		}
		if oldBlob.Value != headBlob.Value && record.Evidence.FileChanged.Known && !record.Evidence.FileChanged.Value {
			return invalid(path+".file_changed", "conflicts with different known blob identities")
		}
	}
	if record.Evidence.PatchVerification == PatchIdenticalBytesVerified && oldBlob.Known && headBlob.Known && oldBlob.Value != headBlob.Value {
		return invalid(path+".patch_verification", "identical-byte verification conflicts with different blob identities")
	}
	return nil
}

func domainPatchCollectionsValid(intervals []LineInterval, boundaries []int64) bool {
	maxInt := int64(int(^uint(0) >> 1))
	domainIntervals := make([]domain.LineRange, len(intervals))
	for i, interval := range intervals {
		if interval[0] > maxInt || interval[1] > maxInt {
			return false
		}
		domainIntervals[i] = domain.LineRange{Start: int(interval[0]), End: int(interval[1])}
	}
	domainBoundaries := make([]int, len(boundaries))
	for i, boundary := range boundaries {
		if boundary > maxInt {
			return false
		}
		domainBoundaries[i] = int(boundary)
	}
	_, err := domain.NewVerifiedPatch(domain.PatchLineReconstructionVerified, domainIntervals, domainBoundaries)
	return err == nil
}

func anchorEligibility(anchor Anchor) domain.AnchorEligibility {
	var domainAnchor domain.Anchor
	if anchor.OriginalCommitSHA.Known {
		domainAnchor.OriginalCommit, _ = domain.ParseSHA(anchor.OriginalCommitSHA.Value)
	}
	if anchor.CommentCommitSHA.Known {
		domainAnchor.CommentCommit, _ = domain.ParseSHA(anchor.CommentCommitSHA.Value)
	}
	if anchor.Path.Known {
		domainAnchor.Path, _ = domain.NewRepoPath(anchor.Path.Value)
	}
	if anchor.Side.Known {
		switch anchor.Side.Value {
		case SideRight:
			domainAnchor.Side = domain.SideRight
		case SideLeft:
			domainAnchor.Side = domain.SideLeft
		}
	}
	if anchor.StartSide.Known {
		switch anchor.StartSide.Value {
		case SideRight:
			domainAnchor.StartSide = domain.SideRight
		case SideLeft:
			domainAnchor.StartSide = domain.SideLeft
		}
	}
	if anchor.Subject.Known {
		switch anchor.Subject.Value {
		case SubjectLine:
			domainAnchor.Subject = domain.SubjectLine
		case SubjectFile:
			domainAnchor.Subject = domain.SubjectFile
		}
	}
	maxInt := int64(int(^uint(0) >> 1))
	if anchor.Start.Known && anchor.End.Known && anchor.Start.Value <= maxInt && anchor.End.Value <= maxInt {
		domainAnchor.OriginalRange = domain.LineRange{Start: int(anchor.Start.Value), End: int(anchor.End.Value)}
	}
	return domain.EvaluateAnchorEligibility(domainAnchor)
}

func validateReasons(path string, reasons []Reason) error {
	if reasons == nil {
		return invalid(path, "must be an array")
	}
	seen := make(map[Reason]struct{}, len(reasons))
	for i, reason := range reasons {
		if !validReason(reason) {
			return invalid(fmt.Sprintf("%s[%d]", path, i), "has unsupported value %q", reason)
		}
		if _, exists := seen[reason]; exists {
			return invalid(path, "items must be unique")
		}
		seen[reason] = struct{}{}
	}
	return nil
}

func validateWarnings(warnings []Warning) error {
	if warnings == nil {
		return invalid("coverage.warnings", "must be an array")
	}
	seen := make(map[Warning]struct{}, len(warnings))
	for i, warning := range warnings {
		if warning != WarningComparisonTruncated {
			return invalid(fmt.Sprintf("coverage.warnings[%d]", i), "has unsupported value %q", warning)
		}
		if _, exists := seen[warning]; exists {
			return invalid("coverage.warnings", "items must be unique")
		}
		seen[warning] = struct{}{}
	}
	return nil
}

func validReason(reason Reason) bool {
	switch reason {
	case ReasonMissingOriginalCommit, ReasonUnsupportedAnchorSide, ReasonUnsupportedSubject, ReasonInvalidAnchorRange,
		ReasonDivergedHistory, ReasonBaselineUnavailable, ReasonPatchMissing, ReasonPatchMismatch, ReasonComparisonTruncated,
		ReasonPermissionDenied, ReasonRateLimited, ReasonHeadChanged, ReasonHeadRecheckFailed, ReasonIncompleteThreads,
		ReasonIncompleteComments, ReasonUnmatchedComment, ReasonIdentityConflict, ReasonBinaryOrUnsupportedEncoding,
		ReasonNotFoundOrHidden, ReasonLimitExceeded, ReasonInvalidResponse, ReasonTransientFailure,
		ReasonAPIVersionUnsupported, ReasonUnsupportedRename, ReasonUnsupportedFileType, ReasonFileRemoved,
		ReasonMissingAuthor, ReasonUnknownVisibility:
		return true
	default:
		return false
	}
}

func containsReason(reasons []Reason, want Reason) bool {
	for _, reason := range reasons {
		if reason == want {
			return true
		}
	}
	return false
}

func containsWarning(warnings []Warning, want Warning) bool {
	for _, warning := range warnings {
		if warning == want {
			return true
		}
	}
	return false
}

func containsSource(sources []Source, want Source) bool {
	for _, source := range sources {
		if source == want {
			return true
		}
	}
	return false
}

func validCoverageState(value CoverageState) bool {
	return oneOf(value, CoverageComplete, CoveragePartial, CoverageUnknown)
}

func validateSourceURL(value, repository string, pullRequest int32) error {
	matches := sourceURLPattern.FindStringSubmatch(value)
	if matches == nil {
		return fmt.Errorf("must be a canonical GitHub pull request URI")
	}
	parsed, err := url.Parse(value)
	if err != nil || !parsed.IsAbs() || parsed.Scheme != "https" || parsed.Host != "github.com" || parsed.User != nil || parsed.RawQuery != "" {
		return fmt.Errorf("must be an absolute canonical https://github.com URI")
	}
	if _, err := targetForRepository(matches[1]+"/"+matches[2], int64(pullRequest)); err != nil {
		return fmt.Errorf("repository components do not satisfy the approved target grammar")
	}
	if matches[1]+"/"+matches[2] != repository {
		return fmt.Errorf("repository does not match the report identity")
	}
	if matches[3] != strconv.FormatInt(int64(pullRequest), 10) {
		return fmt.Errorf("pull request number does not match the report identity")
	}
	return nil
}

func targetForRepository(repository string, pullRequest int64) (domain.Target, error) {
	owner, name, hasSlash := strings.Cut(repository, "/")
	if !hasSlash || strings.Contains(name, "/") {
		return domain.Target{}, domain.ErrInvalidTarget
	}
	return domain.NewTarget(owner, name, pullRequest)
}

func validateCommentURLIdentity(value string, commentID Nullable[string]) error {
	if !commentID.Known {
		return nil
	}
	matches := sourceURLPattern.FindStringSubmatch(value)
	if matches == nil || matches[4] == "" {
		return nil
	}
	if strings.TrimPrefix(matches[4], "#discussion_r") != commentID.Value {
		return fmt.Errorf("discussion fragment does not match comment_id")
	}
	return nil
}

func canonicalSHA(value string) bool {
	parsed, err := domain.ParseSHA(value)
	return err == nil && parsed.String() == value
}

func parseDateTime(value string) (time.Time, error) {
	if !dateTimePattern.MatchString(value) {
		return time.Time{}, fmt.Errorf("must be a supported RFC 3339 date-time")
	}
	// time.Time cannot represent leap seconds or more than nanosecond
	// fractional precision. Normalize lowercase RFC 3339 delimiters only in
	// this parser copy; the DTO retains the caller's original string.
	parseValue := []byte(value)
	if parseValue[10] == 't' {
		parseValue[10] = 'T'
	}
	if parseValue[len(parseValue)-1] == 'z' {
		parseValue[len(parseValue)-1] = 'Z'
	}
	parsed, err := time.Parse(time.RFC3339Nano, string(parseValue))
	if err != nil || parsed.Year() < 1 {
		return time.Time{}, fmt.Errorf("must be a valid supported RFC 3339 date-time")
	}
	return parsed, nil
}

func intervalDistance(start, end int64, interval LineInterval) int64 {
	if interval[0] > end {
		return interval[0] - end
	}
	if start > interval[1] {
		return start - interval[1]
	}
	return 0
}

func sameIntervals(left, right []LineInterval) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func patchVerificationIsVerified(value PatchVerification) bool {
	return value == PatchLineReconstructionVerified || value == PatchIdenticalBytesVerified
}

func oneOf[T comparable](value T, choices ...T) bool {
	for _, choice := range choices {
		if value == choice {
			return true
		}
	}
	return false
}

func invalid(path, format string, args ...any) error {
	return fmt.Errorf("%s: %s", path, fmt.Sprintf(format, args...))
}
