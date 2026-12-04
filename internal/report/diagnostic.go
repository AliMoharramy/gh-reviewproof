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
	DiagnosticIDReportInputNotReportable           = "report_input_not_reportable"
	DiagnosticIDReportMappingFailed                = "report_mapping_failed"
	DiagnosticIDRecordMappingFailed                = "record_mapping_failed"
	DiagnosticIDCollectionReasonMappingFailed      = "collection_reason_mapping_failed"
	DiagnosticIDReportValidationFailed             = "report_validation_failed"
	DiagnosticIDRecordDefinitiveReasonIncompatible = "record_definitive_reason_incompatible"
	DiagnosticIDSerializationFailed                = "serialization_failed"
	DiagnosticIDHumanRenderingFailed               = "human_rendering_failed"
	DiagnosticIDOutputWriterFailed                 = "output_writer_failed"
)

// DiagnosticInfo carries only fixed identifiers and allowlisted report values.
// RecordOrdinal is one-based and is clamped before it is formatted for stderr.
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
	if info.InvariantID == DiagnosticIDRecordDefinitiveReasonIncompatible {
		ordinal := info.RecordOrdinal
		if ordinal < 1 {
			ordinal = 1
		}
		if ordinal > 999 {
			ordinal = 999
		}
		class := info.Class
		if !validDiagnosticClass(class) {
			class = ClassificationUnknown
		}
		reason := info.Reason
		if !validReason(reason) {
			reason = ReasonInvalidResponse
		}
		line += fmt.Sprintf(" record=%d class=%s reason=%s", ordinal, class, reason)
	}
	return line + "\n"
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
			info.InvariantID == DiagnosticIDRecordDefinitiveReasonIncompatible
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

func validDiagnosticClass(value Classification) bool {
	return oneOf(value, ClassificationRangeOverlap, ClassificationAdjacentInsert,
		ClassificationChangeElsewhere, ClassificationFileUnchanged, ClassificationFileRenamed,
		ClassificationFileRemoved, ClassificationUnknown)
}
