// Package patch parses bounded per-file unified hunk syntax.
package patch

import (
	"fmt"
	"io"
)

// MaxPatchBytes is the maximum accepted per-file patch serialization.
const MaxPatchBytes = 2 << 20

// FailureKind is the bounded parser failure vocabulary.
type FailureKind string

const (
	FailureMissing        FailureKind = "missing"
	FailureEmpty          FailureKind = "empty"
	FailureMalformed      FailureKind = "malformed"
	FailureUnsupported    FailureKind = "unsupported"
	FailureResourceLimit  FailureKind = "resource_limit"
	FailureCanceled       FailureKind = "canceled"
	FailureDeadline       FailureKind = "deadline"
	FailureInvalidContext FailureKind = "invalid_context"
)

// ParseError contains only a fixed failure kind and sanitized diagnostic.
type ParseError struct {
	kind FailureKind
}

func (err *ParseError) Kind() FailureKind {
	if err == nil {
		return ""
	}
	return err.kind
}

func (err *ParseError) Error() string {
	if err == nil {
		return "patch parsing failed"
	}
	switch err.kind {
	case FailureMissing:
		return "patch is unavailable"
	case FailureEmpty:
		return "patch is empty"
	case FailureMalformed:
		return "patch syntax is malformed"
	case FailureUnsupported:
		return "patch encoding or format is unsupported"
	case FailureResourceLimit:
		return "patch exceeds a parser resource limit"
	case FailureCanceled:
		return "patch parsing was canceled"
	case FailureDeadline:
		return "patch parsing exceeded its deadline"
	case FailureInvalidContext:
		return "patch parser context is invalid"
	default:
		return "patch parsing failed"
	}
}

func (err *ParseError) String() string   { return err.Error() }
func (err *ParseError) GoString() string { return err.Error() }
func (err *ParseError) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, err.Error())
}

// Range retains the original unified-diff start and line count. A zero count
// start is a boundary; a nonzero count start is one-based.
type Range struct {
	start         uint64
	count         uint64
	countExplicit bool
}

func (r Range) Start() uint64       { return r.start }
func (r Range) Count() uint64       { return r.count }
func (r Range) CountExplicit() bool { return r.countExplicit }
func (r Range) BeforeLines() (uint64, bool) {
	if r.count == 0 {
		return r.start, true
	}
	if r.start == 0 {
		return 0, false
	}
	return r.start - 1, true
}
func (r Range) EndBoundary() (uint64, bool) {
	before, ok := r.BeforeLines()
	if !ok || r.count > ^uint64(0)-before {
		return 0, false
	}
	return before + r.count, true
}

// OperationKind identifies one parsed unified-diff body record.
type OperationKind uint8

const (
	OperationUnknown OperationKind = iota
	OperationContext
	OperationRemoval
	OperationAddition
)

func (kind OperationKind) Valid() bool {
	return kind >= OperationContext && kind <= OperationAddition
}

func (kind OperationKind) String() string {
	switch kind {
	case OperationContext:
		return "context"
	case OperationRemoval:
		return "removal"
	case OperationAddition:
		return "addition"
	default:
		return "unknown"
	}
}

type hunkRecord struct {
	oldRange    Range
	newRange    Range
	firstOp     uint32
	afterLastOp uint32
}

type operationRecord struct {
	kind         OperationKind
	payloadStart uint32
	payloadEnd   uint32
	oldEOF       bool
	newEOF       bool
}

// ParsedPatch owns one immutable copy of its input and validated syntax
// records. MaxPatchBytes bounds the serialized source, not total retained
// heap: fixed-size hunk and operation records add bounded per-record storage,
// so dense short-record patches can retain more memory than their input size.
// The raw source is never exposed by its diagnostic formatting.
type ParsedPatch struct {
	source     string
	hunks      []hunkRecord
	operations []operationRecord
}

func (parsed *ParsedPatch) HunkCount() int {
	if parsed == nil {
		return 0
	}
	return len(parsed.hunks)
}

func (parsed *ParsedPatch) HunkAt(index int) (Hunk, bool) {
	if parsed == nil || index < 0 || index >= len(parsed.hunks) {
		return Hunk{}, false
	}
	return Hunk{parsed: parsed, index: uint32(index)}, true
}

func (ParsedPatch) String() string          { return "ParsedPatch(<validated syntax>)" }
func (parsed ParsedPatch) GoString() string { return parsed.String() }
func (parsed ParsedPatch) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, parsed.String())
}

// Hunk is an immutable view of one hunk in its owning ParsedPatch.
type Hunk struct {
	parsed *ParsedPatch
	index  uint32
}

func (hunk Hunk) Valid() bool {
	return hunk.parsed != nil && int(hunk.index) < len(hunk.parsed.hunks)
}

func (hunk Hunk) OldRange() Range {
	if !hunk.Valid() {
		return Range{}
	}
	return hunk.parsed.hunks[hunk.index].oldRange
}

func (hunk Hunk) NewRange() Range {
	if !hunk.Valid() {
		return Range{}
	}
	return hunk.parsed.hunks[hunk.index].newRange
}

func (hunk Hunk) OperationCount() int {
	if !hunk.Valid() {
		return 0
	}
	record := hunk.parsed.hunks[hunk.index]
	return int(record.afterLastOp - record.firstOp)
}

func (hunk Hunk) OperationAt(index int) (LineOperation, bool) {
	if !hunk.Valid() || index < 0 || index >= hunk.OperationCount() {
		return LineOperation{}, false
	}
	record := hunk.parsed.hunks[hunk.index]
	return LineOperation{parsed: hunk.parsed, index: record.firstOp + uint32(index)}, true
}

func (hunk Hunk) String() string   { return "Hunk(<validated metadata>)" }
func (hunk Hunk) GoString() string { return hunk.String() }
func (hunk Hunk) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, hunk.String())
}

// LineOperation is an immutable view of one context, removal, or addition.
type LineOperation struct {
	parsed *ParsedPatch
	index  uint32
}

func (operation LineOperation) Valid() bool {
	return operation.parsed != nil && int(operation.index) < len(operation.parsed.operations)
}

func (operation LineOperation) Kind() OperationKind {
	if !operation.Valid() {
		return OperationUnknown
	}
	return operation.parsed.operations[operation.index].kind
}

// Payload returns an owned string and a presence flag. An empty payload is
// present and therefore differs from an invalid or absent operation.
func (operation LineOperation) Payload() (string, bool) {
	if !operation.Valid() {
		return "", false
	}
	record := operation.parsed.operations[operation.index]
	return operation.parsed.source[record.payloadStart:record.payloadEnd], true
}

func (operation LineOperation) MarksOldEOF() bool {
	return operation.Valid() && operation.parsed.operations[operation.index].oldEOF
}

func (operation LineOperation) MarksNewEOF() bool {
	return operation.Valid() && operation.parsed.operations[operation.index].newEOF
}

func (operation LineOperation) String() string   { return "LineOperation(<validated metadata>)" }
func (operation LineOperation) GoString() string { return operation.String() }
func (operation LineOperation) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, operation.String())
}
