package report

import (
	"errors"
	"strconv"
	"strings"
)

var (
	errHumanDocumentLimit = errors.New("human report exceeds the bounded display size")
	errHumanFieldLimit    = errors.New("human report field exceeds the bounded display size")
)

type humanRenderer struct {
	document *boundedHumanDocument
	markdown bool
}

// RenderTerminal prepares a deterministic plain-text report from the validated
// C18 DTO. It does not interpret platform state as a semantic conclusion.
func RenderTerminal(value Report) (string, error) {
	return renderHuman(value, false)
}

// RenderMarkdown prepares a deterministic Markdown report from the same
// validated C18 DTO. Only validated canonical report URLs become links.
func RenderMarkdown(value Report) (string, error) {
	return renderHuman(value, true)
}

func renderHuman(value Report, markdown bool) (string, error) {
	if err := value.Validate(); err != nil {
		return "", err
	}
	renderer := humanRenderer{document: &boundedHumanDocument{}, markdown: markdown}
	renderer.heading(1, "ReviewProof evidence report")
	renderer.field("Tool version", value.ToolVersion)
	renderer.field("Schema version", value.SchemaVersion)
	renderer.field("Repository", value.Repository)
	renderer.field("Pull request", "#"+strconv.FormatInt(int64(value.PullRequest), 10)+" ("+prStateLabel(value.PRState)+")")
	renderer.sourceLink("Canonical PR source", value.SourceURL)
	renderer.field("PR state", prStateLabel(value.PRState))
	renderer.field("Pinned head SHA", value.HeadSHA)
	renderer.field("Rechecked head SHA", humanNullableString(value.RecheckedHeadSHA))
	renderer.field("Capture interval", value.CaptureStartedAt+" through "+value.CaptureFinishedAt)

	renderer.heading(2, "Coverage and limitations")
	renderer.field("Report coverage", reportStatusLabel(value.Coverage.ReportStatus))
	renderer.field("REST review-comment coverage", coverageLabel(value.Coverage.RESTComments))
	renderer.field("Review-thread enumeration", coverageLabel(value.Coverage.ThreadEnumeration))
	renderer.field("Head consistency", headConsistencyLabel(value.Coverage.HeadConsistency))
	renderer.field("Thread-state atomicity", "No; platform thread state is not an atomic snapshot")
	renderer.field("Observed threads", strconv.FormatInt(value.Coverage.ObservedThreadCount, 10))
	renderer.field("Observed REST roots", strconv.FormatInt(value.Coverage.ObservedRootCount, 10))
	renderer.field("Observed logical records", strconv.FormatInt(value.Coverage.ObservedRecordCount, 10))
	renderer.field("Selected records", strconv.FormatInt(value.Coverage.SelectedRecordCount, 10))
	renderer.field("Omitted records", strconv.FormatInt(value.Coverage.OmittedRecordCount, 10))
	if value.Coverage.UnresolvedFilter {
		renderer.field("Unresolved filter", "Enabled")
	} else {
		renderer.field("Unresolved filter", "Disabled")
	}
	renderer.listField("Global reasons", reasonList(value.Coverage.Reasons))
	renderer.listField("Global warnings", warningList(value.Coverage.Warnings))
	renderer.field("Semantic verification", "Unknown")
	renderer.field("Human review required", "Yes")
	renderer.field("Evidence limitation", "Structural observations compare immutable endpoints and do not establish merge safety")
	renderer.field("Snapshot limitation", "Matching observed heads do not prove an atomic review-thread snapshot")

	renderer.heading(2, "Selected records")
	if len(value.Records) == 0 {
		renderer.line("No records are selected.")
	}
	for index := range value.Records {
		if renderer.document.err != nil {
			break
		}
		renderer.record(index+1, value.Records[index])
	}
	return renderer.document.finish()
}

func (renderer humanRenderer) heading(level int, title string) {
	if renderer.markdown {
		renderer.document.line(strings.Repeat("#", level) + " " + title)
		return
	}
	if level == 1 {
		renderer.document.line(title)
		renderer.document.line(strings.Repeat("=", len(title)))
		return
	}
	renderer.document.line("")
	renderer.document.line(title)
	renderer.document.line(strings.Repeat("-", len(title)))
}

func (renderer humanRenderer) field(label, value string) {
	if renderer.markdown {
		renderer.document.line("- **" + label + ":** " + markdownInlineLiteral(value))
		return
	}
	renderer.document.line(label + ": " + SanitizeTerminalText(value, maxHumanFieldBytes))
}

func (renderer humanRenderer) listField(label, value string) {
	if len(value) > maxHumanFieldBytes {
		renderer.document.err = errHumanFieldLimit
		return
	}
	if renderer.markdown {
		renderer.document.line("- **" + label + ":** " + markdownCodeSpanLiteral(value))
		return
	}
	renderer.document.line(label + ": " + value)
}

// markdownInlineLiteral uses a trusted single-line code span so metadata can
// never become a Markdown URL, heading, table cell, HTML element, or link. The
// delimiter is longer than any bounded backtick run in the sanitized value.
func markdownInlineLiteral(value string) string {
	literal := SanitizeTerminalText(value, maxHumanFieldBytes)
	return markdownCodeSpanLiteral(literal)
}

func markdownCodeSpanLiteral(literal string) string {
	longestRun, currentRun := 0, 0
	for _, r := range literal {
		if r == '`' {
			currentRun++
			if currentRun > longestRun {
				longestRun = currentRun
			}
		} else {
			currentRun = 0
		}
	}
	delimiter := strings.Repeat("`", longestRun+1)
	padding := ""
	if strings.HasPrefix(literal, " ") || strings.HasSuffix(literal, " ") ||
		strings.HasPrefix(literal, "`") || strings.HasSuffix(literal, "`") {
		padding = " "
	}
	return delimiter + padding + literal + padding + delimiter
}

func (renderer humanRenderer) sourceLink(label, sourceURL string) {
	if renderer.markdown {
		// Report.Validate has already checked the exact GitHub URL grammar and
		// its repository/PR identity. No upstream URL is accepted here.
		renderer.document.line("- **" + label + ":** [Pull request](" + sourceURL + ")")
		return
	}
	renderer.field(label, sourceURL)
}

func (renderer humanRenderer) line(value string) {
	if renderer.markdown {
		renderer.document.line(EscapeMarkdownText(value, maxHumanFieldBytes))
		return
	}
	renderer.document.line(SanitizeTerminalText(value, maxHumanFieldBytes))
}

func (renderer humanRenderer) record(number int, value Record) {
	renderer.heading(3, "Record "+strconv.Itoa(number))
	renderer.field("Stable record ID", value.RecordID)
	renderer.field("Thread identity", humanNullableString(value.ThreadID))
	renderer.field("Comment identity", humanNullableString(value.CommentID))
	renderer.field("Comment node identity", humanNullableString(value.CommentNodeID))
	renderer.sourceLink("Canonical source", value.SourceURL)
	renderer.field("Repository-relative path", humanNullableString(value.Anchor.Path))
	renderer.field("Anchor start line", nullableInt64(value.Anchor.Start))
	renderer.field("Anchor end line", nullableInt64(value.Anchor.End))
	renderer.field("Anchor side", nullableSide(value.Anchor.Side))
	renderer.field("Anchor start side", nullableSide(value.Anchor.StartSide))
	renderer.field("Anchor subject", nullableSubject(value.Anchor.Subject))
	renderer.field("Original commit SHA", humanNullableString(value.Anchor.OriginalCommitSHA))
	renderer.field("Comment commit SHA", humanNullableString(value.Anchor.CommentCommitSHA))
	renderer.field("Resolved (observed GitHub flag)", humanNullableBool(value.PlatformState.Resolved))
	renderer.field("Outdated (observed GitHub flag)", humanNullableBool(value.PlatformState.Outdated))
	renderer.field("Author reply observed", humanNullableBool(value.PlatformState.AuthorReplyObserved))
	renderer.field("Reply enumeration coverage", coverageLabel(value.Coverage.ReplyEnumeration))
	renderer.field("Range evidence coverage", coverageLabel(value.Coverage.RangeEvidence))
	renderer.field("Structural classification", classificationLabel(value.Evidence.Classification))
	renderer.field("File change between compared endpoints", humanNullableBool(value.Evidence.FileChanged))
	renderer.field("Direct range overlap observed", humanNullableBool(value.Evidence.DirectOverlap))
	renderer.field("Nearest changed old-line distance", nullableInt64(value.Evidence.NearestChangedOldLineDistance))
	renderer.listField("Nearest changed old-line intervals", intervalList(value.Evidence.NearestChangedOldLines))
	renderer.listField("Changed old-line intervals", intervalList(value.Evidence.ChangedOldRanges))
	renderer.listField("Insertion boundaries", integerList(value.Evidence.InsertionBoundaries))
	renderer.field("Adjacent insertion observed", humanNullableBool(value.Evidence.AdjacentInsertion))
	renderer.field("Patch verification", patchVerificationLabel(value.Evidence.PatchVerification))
	renderer.listField("Applicable reasons", reasonList(value.Coverage.Reasons))
	renderer.field("Provider", string(value.Provenance.Provider))
	renderer.field("Algorithm version", string(value.Provenance.AlgorithmVersion))
	renderer.field("Comparison semantics", string(value.Provenance.ComparisonType))
	renderer.field("REST API version", string(value.Provenance.RESTAPIVersion))
	renderer.field("Commit relation", relationLabel(value.Provenance.Relation))
	renderer.field("Comparison file-list coverage", compareCoverageLabel(value.Provenance.CompareFileListCoverage))
	renderer.field("Original blob identity", humanNullableString(value.Provenance.OldBlob))
	renderer.field("Head blob identity", humanNullableString(value.Provenance.HeadBlob))
	renderer.field("Provenance head SHA", value.Provenance.HeadSHA)
	renderer.field("Evidence observed at", value.Provenance.ObservedAt)
	renderer.listField("Source endpoint identities", sourceList(value.Provenance.Sources))
	renderer.field("Semantic verification", "Unknown")
	renderer.field("Human review required", "Yes")
}

func humanNullableString(value Nullable[string]) string {
	if !value.Known {
		return "Unknown"
	}
	if value.Value == "Unknown" {
		return `"Unknown"`
	}
	return value.Value
}

func nullableInt64(value Nullable[int64]) string {
	if !value.Known {
		return "Unknown"
	}
	return strconv.FormatInt(value.Value, 10)
}

func humanNullableBool(value Nullable[bool]) string {
	if !value.Known {
		return "Unknown"
	}
	if value.Value {
		return "Observed true"
	}
	return "Observed false"
}

func nullableSide(value Nullable[Side]) string {
	if !value.Known {
		return "Unknown"
	}
	if value.Value == SideRight {
		return "RIGHT"
	}
	return "LEFT"
}

func nullableSubject(value Nullable[Subject]) string {
	if !value.Known {
		return "Unknown"
	}
	if value.Value == SubjectLine {
		return "LINE"
	}
	return "FILE"
}

func intervalList(value Nullable[[]LineInterval]) string {
	if !value.Known {
		return "Unknown"
	}
	if len(value.Value) == 0 {
		return "None observed (0 intervals)"
	}
	return boundedHumanList(len(value.Value), "intervals", func(index int) string {
		return "[" + strconv.FormatInt(value.Value[index][0], 10) + "–" +
			strconv.FormatInt(value.Value[index][1], 10) + "]"
	})
}

func integerList(value Nullable[[]int64]) string {
	if !value.Known {
		return "Unknown"
	}
	if len(value.Value) == 0 {
		return "None observed (0 boundaries)"
	}
	return boundedHumanList(len(value.Value), "boundaries", func(index int) string {
		return strconv.FormatInt(value.Value[index], 10)
	})
}

func boundedHumanList(total int, itemName string, item func(int) string) string {
	if total <= 0 || item == nil {
		return ""
	}
	var output strings.Builder
	limit := min(total, maxHumanListItems)
	shown := 0
	for index := 0; index < limit; index++ {
		value := item(index)
		separator := ""
		if shown > 0 {
			separator = ", "
		}
		omittedSuffix := humanListOmissionSuffix(total, shown+1, itemName)
		if output.Len()+len(separator)+len(value)+len(omittedSuffix) > maxHumanFieldBytes {
			break
		}
		output.WriteString(separator)
		output.WriteString(value)
		shown++
	}
	if shown < total {
		output.WriteString(humanListOmissionSuffix(total, shown, itemName))
	}
	return output.String()
}

func humanListOmissionSuffix(total, shown int, itemName string) string {
	if total <= shown {
		return ""
	}
	prefix := "; "
	if shown == 0 {
		prefix = ""
	}
	return prefix + "showing " + strconv.Itoa(shown) + " of " + strconv.Itoa(total) + " " +
		itemName + "; " + strconv.Itoa(total-shown) + " omitted"
}

func reasonList(values []Reason) string {
	if len(values) == 0 {
		return "None"
	}
	return boundedHumanList(len(values), "reasons", func(index int) string {
		return reasonLabel(values[index])
	})
}

func warningList(values []Warning) string {
	if len(values) == 0 {
		return "None"
	}
	return boundedHumanList(len(values), "warnings", func(index int) string {
		return warningLabel(values[index])
	})
}

func sourceList(values []Source) string {
	if len(values) == 0 {
		return "None recorded (0 sources)"
	}
	return boundedHumanList(len(values), "sources", func(index int) string {
		return sourceLabel(values[index])
	})
}

func reportStatusLabel(value ReportStatus) string {
	if value == ReportComplete {
		return "Complete"
	}
	return "Partial"
}

func prStateLabel(value PRState) string {
	switch value {
	case PRStateOpen:
		return "Open"
	case PRStateClosed:
		return "Closed"
	case PRStateMerged:
		return "Merged"
	default:
		return "Unknown"
	}
}

func coverageLabel(value CoverageState) string {
	switch value {
	case CoverageComplete:
		return "Complete"
	case CoveragePartial:
		return "Partial"
	case CoverageUnknown:
		return "Unknown"
	default:
		return "Unknown"
	}
}

func headConsistencyLabel(value HeadConsistency) string {
	switch value {
	case HeadMatchedOnRecheck:
		return "Matched on recheck"
	case HeadChanged:
		return "Changed"
	case HeadUnverified:
		return "Unverified"
	default:
		return "Unknown"
	}
}

func classificationLabel(value Classification) string {
	switch value {
	case ClassificationRangeOverlap:
		return "Range overlap observed"
	case ClassificationAdjacentInsert:
		return "Adjacent insertion observed"
	case ClassificationChangeElsewhere:
		return "Change elsewhere in file"
	case ClassificationFileUnchanged:
		return "File unchanged at compared endpoints"
	case ClassificationFileRenamed:
		return "File renamed"
	case ClassificationFileRemoved:
		return "File removed"
	default:
		return "Unknown"
	}
}

func patchVerificationLabel(value PatchVerification) string {
	switch value {
	case PatchLineReconstructionVerified:
		return "Line reconstruction verified"
	case PatchIdenticalBytesVerified:
		return "Identical endpoint bytes verified"
	case PatchFailed:
		return "Failed"
	case PatchNotApplicable:
		return "Not applicable"
	default:
		return "Unavailable"
	}
}

func relationLabel(value Relation) string {
	switch value {
	case RelationAncestor:
		return "Ancestor observed"
	case RelationIdentical:
		return "Identical endpoints observed"
	default:
		return "Unknown"
	}
}

func compareCoverageLabel(value CompareFileListCoverage) string {
	switch value {
	case CompareNotTruncatedObserved:
		return "Not truncated observed"
	case ComparePotentiallyTruncated:
		return "Potentially truncated"
	case CompareNotApplicable:
		return "Not applicable"
	default:
		return "Unknown"
	}
}

func sourceLabel(value Source) string {
	switch value {
	case SourceRESTPR:
		return "REST pull request"
	case SourceRESTComments:
		return "REST review comments"
	case SourceGraphQLThreads:
		return "GraphQL review threads"
	case SourceRESTCompare:
		return "REST comparison"
	case SourceRESTContents:
		return "REST contents"
	case SourceRESTGitTree:
		return "REST Git tree"
	case SourceRESTGitBlob:
		return "REST Git blob"
	case SourceRESTGitCommit:
		return "REST Git commit"
	default:
		return "Unknown source"
	}
}

func warningLabel(value Warning) string {
	if value == WarningComparisonTruncated {
		return "Comparison list may be truncated"
	}
	return "Unknown warning"
}

func reasonLabel(value Reason) string {
	labels := map[Reason]string{
		ReasonMissingOriginalCommit:       "Original commit unavailable",
		ReasonUnsupportedAnchorSide:       "Anchor side unsupported",
		ReasonUnsupportedSubject:          "Anchor subject unsupported",
		ReasonInvalidAnchorRange:          "Anchor range invalid",
		ReasonDivergedHistory:             "Commit history diverged or is unverified",
		ReasonBaselineUnavailable:         "Original file baseline unavailable",
		ReasonPatchMissing:                "Comparison patch unavailable",
		ReasonPatchMismatch:               "Patch did not verify against immutable file versions",
		ReasonComparisonTruncated:         "Comparison list may be truncated",
		ReasonPermissionDenied:            "Permission denied",
		ReasonRateLimited:                 "Rate limit reached",
		ReasonHeadChanged:                 "Pull request head changed during inspection",
		ReasonHeadRecheckFailed:           "Final head recheck failed",
		ReasonIncompleteThreads:           "Review-thread enumeration is incomplete",
		ReasonIncompleteComments:          "Review-comment enumeration is incomplete",
		ReasonUnmatchedComment:            "Some review comments could not be matched",
		ReasonIdentityConflict:            "Review identities conflict",
		ReasonBinaryOrUnsupportedEncoding: "File is binary or uses an unsupported encoding",
		ReasonNotFoundOrHidden:            "Resource was not found or is hidden",
		ReasonLimitExceeded:               "An acquisition or evidence limit was reached",
		ReasonInvalidResponse:             "A response failed validation",
		ReasonTransientFailure:            "A transient acquisition failed",
		ReasonAPIVersionUnsupported:       "GitHub API version is unsupported",
		ReasonUnsupportedRename:           "File rename is observed; range mapping is unsupported",
		ReasonUnsupportedFileType:         "File type is unsupported",
		ReasonFileRemoved:                 "File removal is observed",
		ReasonMissingAuthor:               "Pull request author is unavailable",
		ReasonUnknownVisibility:           "Repository visibility is unknown",
	}
	if label, ok := labels[value]; ok {
		return label
	}
	return "Unknown reason"
}
