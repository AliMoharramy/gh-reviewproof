package report

import (
	"errors"
	"fmt"
)

type DiagnosticStage string

const (
	DiagnosticStageReportInput       DiagnosticStage = "report_input"
	DiagnosticStageReportMapping     DiagnosticStage = "report_mapping"
	DiagnosticStageRecordMapping     DiagnosticStage = "record_mapping"
	DiagnosticStageCollectionReasons DiagnosticStage = "collection_reason_mapping"
	DiagnosticStageReportValidation  DiagnosticStage = "report_validation"
	DiagnosticStageSerialization     DiagnosticStage = "serialization"
	DiagnosticStageHumanRendering    DiagnosticStage = "human_rendering"
	DiagnosticStageOutputWriter      DiagnosticStage = "output_writer"
)

const (
	DiagnosticIDReportInputNotReportable             = "report_input_not_reportable"
	DiagnosticIDReportMappingFailed                  = "report_mapping_failed"
	DiagnosticIDRecordMappingFailed                  = "record_mapping_failed"
	DiagnosticIDCollectionReasonMappingFailed        = "collection_reason_mapping_failed"
	DiagnosticIDReportValidationFailed               = "report_validation_failed"
	DiagnosticIDRecordCoverageStateInvalid           = "record_coverage_state_invalid"
	DiagnosticIDRecordCoverageReasonsInvalid         = "record_coverage_reasons_invalid"
	DiagnosticIDRecordForbiddenVisibilityReason      = "record_forbidden_visibility_reason"
	DiagnosticIDRecordIncompleteRepliesNoLimitation  = "record_incomplete_replies_without_limitation"
	DiagnosticIDRecordIncompleteRangeNoReason        = "record_incomplete_range_without_reason"
	DiagnosticIDRecordUnknownClassNoReason           = "record_unknown_classification_without_reason"
	DiagnosticIDRecordUnsupportedAnchorReasonMissing = "record_missing_unsupported_anchor_reason"
	DiagnosticIDRecordDefinitiveRangeIncomplete      = "record_definitive_without_complete_range_coverage"
	DiagnosticIDRecordDefinitiveReasonIncompatible   = "record_definitive_reason_incompatible"
	DiagnosticIDRecordRenameRemovalInconsistent      = "record_rename_removal_coverage_inconsistent"
	DiagnosticIDRecordRenameRemovalReasonMissing     = "record_missing_rename_removal_reason"
	DiagnosticIDRecordComparisonTruncationInvalid    = "record_comparison_truncation_reason_invalid"
	DiagnosticIDRecordHeadConsistencyReasonMissing   = "record_head_consistency_reason_missing"
	DiagnosticIDSerializationFailed                  = "serialization_failed"
	DiagnosticIDHumanRenderingFailed                 = "human_rendering_failed"
	DiagnosticIDOutputWriterFailed                   = "output_writer_failed"
)

// DiagnosticInfo carries only fixed identifiers and allowlisted report values.
// RecordOrdinal is one-based; out-of-range values are represented explicitly.
type DiagnosticInfo struct {
	Stage         DiagnosticStage
	InvariantID   string
	RecordOrdinal int
	Class         Classification
	Reason        Reason
}

// DiagnosticError preserves the original error for callers while exposing a
// bounded, allowlisted summary for CLI diagnostics.
type DiagnosticError struct {
	info  DiagnosticInfo
	cause error
}

func NewDiagnosticError(info DiagnosticInfo, cause error) *DiagnosticError {
	return &DiagnosticError{info: info, cause: cause}
}

func (failure *DiagnosticError) Error() string {
	if failure == nil || failure.cause == nil {
		return "report operation failed"
	}
	return failure.cause.Error()
}

func (failure *DiagnosticError) Unwrap() error {
	if failure == nil {
		return nil
	}
	return failure.cause
}

func DiagnosticFromError(err error) (DiagnosticInfo, bool) {
	var diagnostic *DiagnosticError
	if !errors.As(err, &diagnostic) || diagnostic == nil {
		return DiagnosticInfo{}, false
	}
	return diagnostic.info, true
}

// FormatDiagnostic emits only fixed IDs, an allowlisted class and reason, and
// a bounded one-based record ordinal. It never includes the wrapped error.
func FormatDiagnostic(info DiagnosticInfo) string {
	if !allowedDiagnostic(info) {
		info = DiagnosticInfo{Stage: DiagnosticStageReportMapping, InvariantID: DiagnosticIDReportMappingFailed}
	}
	line := fmt.Sprintf("diagnostic stage=%s invariant=%s", info.Stage, info.InvariantID)
	if recordValidationDiagnosticID(info.InvariantID) {
		line += " record=" + formatDiagnosticOrdinal(info.RecordOrdinal)
		if diagnosticClassField(info.InvariantID) && validDiagnosticClass(info.Class) {
			line += " class=" + string(info.Class)
		}
		if diagnosticReasonField(info.InvariantID) && validReason(info.Reason) {
			line += " reason=" + string(info.Reason)
		}
	}
	return line + "\n"
}

func formatDiagnosticOrdinal(ordinal int) string {
	switch {
	case ordinal < 1:
		return "invalid"
	case ordinal > 999:
		return "overflow"
	default:
		return fmt.Sprintf("%d", ordinal)
	}
}

func recordValidationDiagnosticID(id string) bool {
	switch id {
	case DiagnosticIDRecordCoverageStateInvalid,
		DiagnosticIDRecordCoverageReasonsInvalid,
		DiagnosticIDRecordForbiddenVisibilityReason,
		DiagnosticIDRecordIncompleteRepliesNoLimitation,
		DiagnosticIDRecordIncompleteRangeNoReason,
		DiagnosticIDRecordUnknownClassNoReason,
		DiagnosticIDRecordUnsupportedAnchorReasonMissing,
		DiagnosticIDRecordDefinitiveRangeIncomplete,
		DiagnosticIDRecordDefinitiveReasonIncompatible,
		DiagnosticIDRecordRenameRemovalInconsistent,
		DiagnosticIDRecordRenameRemovalReasonMissing,
		DiagnosticIDRecordComparisonTruncationInvalid,
		DiagnosticIDRecordHeadConsistencyReasonMissing:
		return true
	default:
		return false
	}
}

func diagnosticClassField(id string) bool {
	return recordValidationDiagnosticID(id)
}

func diagnosticReasonField(id string) bool {
	switch id {
	case DiagnosticIDRecordCoverageReasonsInvalid,
		DiagnosticIDRecordForbiddenVisibilityReason,
		DiagnosticIDRecordUnsupportedAnchorReasonMissing,
		DiagnosticIDRecordDefinitiveReasonIncompatible,
		DiagnosticIDRecordRenameRemovalInconsistent,
		DiagnosticIDRecordRenameRemovalReasonMissing,
		DiagnosticIDRecordComparisonTruncationInvalid,
		DiagnosticIDRecordHeadConsistencyReasonMissing:
		return true
	default:
		return false
	}
}

func allowedDiagnostic(info DiagnosticInfo) bool {
	switch info.Stage {
	case DiagnosticStageReportInput:
		return info.InvariantID == DiagnosticIDReportInputNotReportable
	case DiagnosticStageReportMapping:
		return info.InvariantID == DiagnosticIDReportMappingFailed
	case DiagnosticStageRecordMapping:
		return info.InvariantID == DiagnosticIDRecordMappingFailed
	case DiagnosticStageCollectionReasons:
		return info.InvariantID == DiagnosticIDCollectionReasonMappingFailed
	case DiagnosticStageReportValidation:
		return info.InvariantID == DiagnosticIDReportValidationFailed ||
			recordValidationDiagnosticID(info.InvariantID)
	case DiagnosticStageSerialization:
		return info.InvariantID == DiagnosticIDSerializationFailed
	case DiagnosticStageHumanRendering:
		return info.InvariantID == DiagnosticIDHumanRenderingFailed
	case DiagnosticStageOutputWriter:
		return info.InvariantID == DiagnosticIDOutputWriterFailed
	default:
		return false
	}
}

func recordValidationError(record Record, invariantID string, ordinal int, reason Reason, cause error) error {
	info := DiagnosticInfo{Stage: DiagnosticStageReportValidation, InvariantID: invariantID, RecordOrdinal: ordinal}
	if validDiagnosticClass(record.Evidence.Classification) {
		info.Class = record.Evidence.Classification
	}
	if validReason(reason) {
		info.Reason = reason
	}
	return NewDiagnosticError(info, cause)
}

func validDiagnosticClass(value Classification) bool {
	return oneOf(value, ClassificationRangeOverlap, ClassificationAdjacentInsert,
		ClassificationChangeElsewhere, ClassificationFileUnchanged, ClassificationFileRenamed,
		ClassificationFileRemoved, ClassificationUnknown)
}
