package report

import (
	"bytes"
	"encoding/json"
	"errors"
)

const SchemaVersion = "0.1.0"

// Nullable preserves null independently from known false, zero, and empty
// values. Known must be true for a JSON value other than null.
type Nullable[T any] struct {
	Known bool
	Value T
}

func Null[T any]() Nullable[T] {
	return Nullable[T]{}
}

func Some[T any](value T) Nullable[T] {
	return Nullable[T]{Known: true, Value: value}
}

func (value Nullable[T]) MarshalJSON() ([]byte, error) {
	if !value.Known {
		return []byte("null"), nil
	}
	return json.Marshal(value.Value)
}

func (value *Nullable[T]) UnmarshalJSON(data []byte) error {
	if value == nil {
		return errNilNullableReceiver
	}
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		var zero T
		value.Known = false
		value.Value = zero
		return nil
	}
	var decoded T
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	value.Known = true
	value.Value = decoded
	return nil
}

type PRState string

const (
	PRStateOpen   PRState = "open"
	PRStateClosed PRState = "closed"
	PRStateMerged PRState = "merged"
)

type CoverageState string

const (
	CoverageComplete CoverageState = "complete"
	CoveragePartial  CoverageState = "partial"
	CoverageUnknown  CoverageState = "unknown"
)

type ReportStatus string

const (
	ReportComplete ReportStatus = "complete"
	ReportPartial  ReportStatus = "partial"
)

type HeadConsistency string

const (
	HeadMatchedOnRecheck HeadConsistency = "matched_on_recheck"
	HeadChanged          HeadConsistency = "changed"
	HeadUnverified       HeadConsistency = "unverified"
)

type Side string

const (
	SideRight Side = "RIGHT"
	SideLeft  Side = "LEFT"
)

type Subject string

const (
	SubjectLine Subject = "LINE"
	SubjectFile Subject = "FILE"
)

type Classification string

const (
	ClassificationRangeOverlap    Classification = "range_overlap_observed"
	ClassificationAdjacentInsert  Classification = "adjacent_insertion_observed"
	ClassificationChangeElsewhere Classification = "change_elsewhere_in_file"
	ClassificationFileUnchanged   Classification = "file_unchanged"
	ClassificationFileRenamed     Classification = "file_renamed"
	ClassificationFileRemoved     Classification = "file_removed"
	ClassificationUnknown         Classification = "unknown"
)

type PatchVerification string

const (
	PatchLineReconstructionVerified PatchVerification = "line_reconstruction_verified"
	PatchIdenticalBytesVerified     PatchVerification = "identical_bytes_verified"
	PatchFailed                     PatchVerification = "failed"
	PatchUnavailable                PatchVerification = "unavailable"
	PatchNotApplicable              PatchVerification = "not_applicable"
)

type Provider string

const ProviderGitHubRemote Provider = "github_remote"

type AlgorithmVersion string

const AlgorithmRemoteUnifiedV1 AlgorithmVersion = "remote-unified-v1"

type ComparisonType string

const ComparisonEndpointNetDiff ComparisonType = "endpoint_net_diff"

type RESTAPIVersion string

const RESTAPIVersion20260310 RESTAPIVersion = "2026-03-10"

type Relation string

const (
	RelationAncestor  Relation = "ancestor"
	RelationIdentical Relation = "identical"
	RelationUnknown   Relation = "unknown"
)

type CompareFileListCoverage string

const (
	CompareNotTruncatedObserved CompareFileListCoverage = "not_truncated_observed"
	ComparePotentiallyTruncated CompareFileListCoverage = "potentially_truncated"
	CompareNotApplicable        CompareFileListCoverage = "not_applicable"
	CompareUnknown              CompareFileListCoverage = "unknown"
)

type Source string

const (
	SourceRESTPR         Source = "rest_pr"
	SourceRESTComments   Source = "rest_comments"
	SourceGraphQLThreads Source = "graphql_threads"
	SourceRESTCompare    Source = "rest_compare"
	SourceRESTContents   Source = "rest_contents"
	SourceRESTGitTree    Source = "rest_git_tree"
	SourceRESTGitBlob    Source = "rest_git_blob"
	SourceRESTGitCommit  Source = "rest_git_commit"
)

type Reason string

const (
	ReasonMissingOriginalCommit       Reason = "missing_original_commit"
	ReasonUnsupportedAnchorSide       Reason = "unsupported_anchor_side"
	ReasonUnsupportedSubject          Reason = "unsupported_subject"
	ReasonInvalidAnchorRange          Reason = "invalid_anchor_range"
	ReasonDivergedHistory             Reason = "diverged_history"
	ReasonBaselineUnavailable         Reason = "baseline_unavailable"
	ReasonPatchMissing                Reason = "patch_missing"
	ReasonPatchMismatch               Reason = "patch_mismatch"
	ReasonComparisonTruncated         Reason = "comparison_truncated"
	ReasonPermissionDenied            Reason = "permission_denied"
	ReasonRateLimited                 Reason = "rate_limited"
	ReasonHeadChanged                 Reason = "head_changed"
	ReasonHeadRecheckFailed           Reason = "head_recheck_failed"
	ReasonIncompleteThreads           Reason = "incomplete_threads"
	ReasonIncompleteComments          Reason = "incomplete_comments"
	ReasonUnmatchedComment            Reason = "unmatched_comment"
	ReasonIdentityConflict            Reason = "identity_conflict"
	ReasonBinaryOrUnsupportedEncoding Reason = "binary_or_unsupported_encoding"
	ReasonNotFoundOrHidden            Reason = "not_found_or_hidden"
	ReasonLimitExceeded               Reason = "limit_exceeded"
	ReasonInvalidResponse             Reason = "invalid_response"
	ReasonTransientFailure            Reason = "transient_failure"
	ReasonAPIVersionUnsupported       Reason = "api_version_unsupported"
	ReasonUnsupportedRename           Reason = "unsupported_rename"
	ReasonUnsupportedFileType         Reason = "unsupported_file_type"
	ReasonFileRemoved                 Reason = "file_removed"
	ReasonMissingAuthor               Reason = "missing_author"
	ReasonUnknownVisibility           Reason = "unknown_visibility"
)

type Warning string

const WarningComparisonTruncated Warning = "comparison_truncated"

type Report struct {
	SchemaVersion     string           `json:"schema_version"`
	ToolVersion       string           `json:"tool_version"`
	Repository        string           `json:"repository"`
	PullRequest       int32            `json:"pull_request"`
	SourceURL         string           `json:"source_url"`
	PRState           PRState          `json:"pr_state"`
	HeadSHA           string           `json:"head_sha"`
	RecheckedHeadSHA  Nullable[string] `json:"rechecked_head_sha"`
	CaptureStartedAt  string           `json:"capture_started_at"`
	CaptureFinishedAt string           `json:"capture_finished_at"`
	Coverage          GlobalCoverage   `json:"coverage"`
	Records           []Record         `json:"records"`
}

type GlobalCoverage struct {
	ReportStatus        ReportStatus    `json:"report_status"`
	RESTComments        CoverageState   `json:"rest_comments"`
	ThreadEnumeration   CoverageState   `json:"thread_enumeration"`
	HeadConsistency     HeadConsistency `json:"head_consistency"`
	ThreadStateAtomic   bool            `json:"thread_state_atomic"`
	ObservedThreadCount int64           `json:"observed_thread_count"`
	ObservedRootCount   int64           `json:"observed_root_count"`
	ObservedRecordCount int64           `json:"observed_record_count"`
	SelectedRecordCount int64           `json:"selected_record_count"`
	OmittedRecordCount  int64           `json:"omitted_record_count"`
	UnresolvedFilter    bool            `json:"unresolved_filter"`
	Reasons             []Reason        `json:"reasons"`
	Warnings            []Warning       `json:"warnings"`
}

type Record struct {
	RecordID             string           `json:"record_id"`
	ThreadID             Nullable[string] `json:"thread_id"`
	CommentID            Nullable[string] `json:"comment_id"`
	CommentNodeID        Nullable[string] `json:"comment_node_id"`
	SourceURL            string           `json:"source_url"`
	Anchor               Anchor           `json:"anchor"`
	PlatformState        PlatformState    `json:"platform_state"`
	Coverage             RecordCoverage   `json:"coverage"`
	Evidence             Evidence         `json:"evidence"`
	Provenance           Provenance       `json:"provenance"`
	SemanticVerification string           `json:"semantic_verification"`
	RequiresHumanReview  bool             `json:"requires_human_review"`
}

type Anchor struct {
	Path              Nullable[string]  `json:"path"`
	Side              Nullable[Side]    `json:"side"`
	StartSide         Nullable[Side]    `json:"start_side"`
	Subject           Nullable[Subject] `json:"subject"`
	Start             Nullable[int64]   `json:"start"`
	End               Nullable[int64]   `json:"end"`
	OriginalCommitSHA Nullable[string]  `json:"original_commit_sha"`
	CommentCommitSHA  Nullable[string]  `json:"comment_commit_sha"`
}

type PlatformState struct {
	Resolved            Nullable[bool] `json:"resolved"`
	Outdated            Nullable[bool] `json:"outdated"`
	AuthorReplyObserved Nullable[bool] `json:"author_reply_observed"`
}

type RecordCoverage struct {
	ReplyEnumeration CoverageState `json:"reply_enumeration"`
	RangeEvidence    CoverageState `json:"range_evidence"`
	Reasons          []Reason      `json:"reasons"`
}

// LineInterval is encoded as a JSON array with exactly two integers.
type LineInterval [2]int64

type Evidence struct {
	Classification                Classification           `json:"classification"`
	FileChanged                   Nullable[bool]           `json:"file_changed"`
	DirectOverlap                 Nullable[bool]           `json:"direct_overlap"`
	NearestChangedOldLineDistance Nullable[int64]          `json:"nearest_changed_old_line_distance"`
	NearestChangedOldLines        Nullable[[]LineInterval] `json:"nearest_changed_old_lines"`
	ChangedOldRanges              Nullable[[]LineInterval] `json:"changed_old_ranges"`
	InsertionBoundaries           Nullable[[]int64]        `json:"insertion_boundaries"`
	AdjacentInsertion             Nullable[bool]           `json:"adjacent_insertion"`
	PatchVerification             PatchVerification        `json:"patch_verification"`
}

type Provenance struct {
	Provider                Provider                `json:"provider"`
	AlgorithmVersion        AlgorithmVersion        `json:"algorithm_version"`
	ComparisonType          ComparisonType          `json:"comparison_type"`
	RESTAPIVersion          RESTAPIVersion          `json:"rest_api_version"`
	Relation                Relation                `json:"relation"`
	CompareFileListCoverage CompareFileListCoverage `json:"compare_file_list_coverage"`
	OldBlob                 Nullable[string]        `json:"old_blob"`
	HeadBlob                Nullable[string]        `json:"head_blob"`
	HeadSHA                 string                  `json:"head_sha"`
	ObservedAt              string                  `json:"observed_at"`
	Sources                 []Source                `json:"sources"`
}

var errNilNullableReceiver = errors.New("report.Nullable: UnmarshalJSON on nil receiver")
