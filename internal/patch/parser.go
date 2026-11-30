package patch

import (
	"context"
	"errors"
	"unicode/utf8"
)

const (
	noNewlineMarker    = "\\ No newline at end of file"
	maxPatchOperations = (MaxPatchBytes + 1) / 2
	maxPatchHunks      = MaxPatchBytes / 12
)

// Parse validates one bounded per-file unified-hunk serialization. A nil
// slice means the patch was unavailable; a non-nil empty slice means an
// available but empty patch. The parser copies accepted input once, and the
// returned syntax owns that copy. Callers must not mutate input concurrently
// with Parse.
func Parse(ctx context.Context, input []byte) (*ParsedPatch, error) {
	if ctx == nil {
		return nil, parseFailure(FailureInvalidContext)
	}
	if kind := contextFailure(ctx); kind != "" {
		return nil, parseFailure(kind)
	}
	if input == nil {
		return nil, parseFailure(FailureMissing)
	}
	if len(input) == 0 {
		return nil, parseFailure(FailureEmpty)
	}
	if len(input) > MaxPatchBytes {
		return nil, parseFailure(FailureResourceLimit)
	}
	if !utf8.Valid(input) {
		return nil, parseFailure(FailureUnsupported)
	}
	for index, value := range input {
		if index&4095 == 0 {
			if kind := contextFailure(ctx); kind != "" {
				return nil, parseFailure(kind)
			}
		}
		if value == 0 || value == '\r' {
			return nil, parseFailure(FailureUnsupported)
		}
	}
	if kind := contextFailure(ctx); kind != "" {
		return nil, parseFailure(kind)
	}

	parsed := &ParsedPatch{source: string(input)}
	reader := lineReader{source: parsed.source}
	header, ok, kind := reader.next(ctx)
	if kind != "" {
		return nil, parseFailure(kind)
	}
	if !ok {
		return nil, parseFailure(FailureEmpty)
	}

	var previousOldEnd, previousNewEnd uint64
	var oldEOF, newEOF bool
	var oldEOFBoundary, newEOFBoundary uint64
	for {
		if kind := contextFailure(ctx); kind != "" {
			return nil, parseFailure(kind)
		}
		headerBytes := reader.bytes(header)
		if isCombinedDiffHeader(headerBytes) {
			return nil, parseFailure(FailureUnsupported)
		}
		if len(headerBytes) > 0 && headerBytes[0] == '@' && !startsWithHunkDelimiter(headerBytes) {
			return nil, parseFailure(FailureMalformed)
		}
		if !startsWithHunkDelimiter(headerBytes) {
			if len(headerBytes) == 0 {
				return nil, parseFailure(FailureMalformed)
			}
			if isUnsupportedMetadata(headerBytes) {
				return nil, parseFailure(FailureUnsupported)
			}
			if isUnexpectedBodyRecord(headerBytes) {
				return nil, parseFailure(FailureMalformed)
			}
			return nil, parseFailure(FailureUnsupported)
		}

		oldRange, newRange, failure := parseHunkHeader(headerBytes)
		if failure != "" {
			return nil, parseFailure(failure)
		}
		oldBefore, oldEnd, oldOK := rangeBoundaries(oldRange)
		newBefore, newEnd, newOK := rangeBoundaries(newRange)
		if !oldOK || !newOK || oldRange.count == 0 && newRange.count == 0 {
			return nil, parseFailure(FailureMalformed)
		}
		if oldBefore < previousOldEnd || newBefore < previousNewEnd {
			return nil, parseFailure(FailureMalformed)
		}
		// Untouched spans must contain the same number of lines on both
		// sides. Monotonicity above makes both unsigned subtractions safe.
		if oldBefore-previousOldEnd != newBefore-previousNewEnd {
			return nil, parseFailure(FailureMalformed)
		}
		if oldEOF && (oldRange.count != 0 || oldBefore != oldEOFBoundary) {
			return nil, parseFailure(FailureMalformed)
		}
		if newEOF && (newRange.count != 0 || newBefore != newEOFBoundary) {
			return nil, parseFailure(FailureMalformed)
		}
		if len(parsed.hunks) >= maxPatchHunks {
			return nil, parseFailure(FailureResourceLimit)
		}

		firstOperation := uint32(len(parsed.operations))
		failure = parseHunkBody(
			ctx,
			&reader,
			parsed,
			oldRange,
			newRange,
			oldBefore,
			newBefore,
			&oldEOF,
			&oldEOFBoundary,
			&newEOF,
			&newEOFBoundary,
		)
		if failure != "" {
			return nil, parseFailure(failure)
		}
		parsed.hunks = append(parsed.hunks, hunkRecord{
			oldRange:    oldRange,
			newRange:    newRange,
			firstOp:     firstOperation,
			afterLastOp: uint32(len(parsed.operations)),
		})

		previousOldEnd, previousNewEnd = oldEnd, newEnd
		header, ok, kind = reader.next(ctx)
		if kind != "" {
			return nil, parseFailure(kind)
		}
		if !ok {
			return parsed, nil
		}
	}
}

func parseFailure(kind FailureKind) *ParseError {
	return &ParseError{kind: kind}
}

func contextFailure(ctx context.Context) FailureKind {
	if ctx == nil {
		return FailureInvalidContext
	}
	err := ctx.Err()
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return FailureDeadline
	case err != nil:
		return FailureCanceled
	default:
		return ""
	}
}

type lineRecord struct {
	start int
	end   int
}

type lineReader struct {
	source     string
	offset     int
	pending    lineRecord
	hasPending bool
}

func (reader *lineReader) next(ctx context.Context) (lineRecord, bool, FailureKind) {
	if reader.hasPending {
		record := reader.pending
		reader.pending = lineRecord{}
		reader.hasPending = false
		return record, true, ""
	}
	if reader.offset >= len(reader.source) {
		return lineRecord{}, false, ""
	}
	start := reader.offset
	for index := start; index < len(reader.source); index++ {
		if (index-start)&4095 == 0 {
			if kind := contextFailure(ctx); kind != "" {
				return lineRecord{}, false, kind
			}
		}
		if reader.source[index] == '\n' {
			reader.offset = index + 1
			return lineRecord{start: start, end: index}, true, ""
		}
	}
	reader.offset = len(reader.source)
	return lineRecord{start: start, end: len(reader.source)}, true, ""
}

func (reader *lineReader) unread(record lineRecord) {
	reader.pending = record
	reader.hasPending = true
}

func (reader *lineReader) bytes(record lineRecord) string {
	return reader.source[record.start:record.end]
}

func startsWithHunkDelimiter(line string) bool {
	return len(line) >= 2 && line[0] == '@' && line[1] == '@'
}

func isCombinedDiffHeader(line string) bool {
	return len(line) >= 3 && line[0] == '@' && line[1] == '@' && line[2] == '@'
}

func isEOFMarker(line string) bool { return line == noNewlineMarker }

func isUnsupportedMetadata(line string) bool {
	switch {
	case hasPrefix(line, "diff --git "),
		hasPrefix(line, "diff --cc "),
		hasPrefix(line, "diff --combined "),
		hasPrefix(line, "GIT binary patch"),
		hasPrefix(line, "Binary files "),
		hasPrefix(line, "index "),
		hasPrefix(line, "new file mode "),
		hasPrefix(line, "deleted file mode "),
		hasPrefix(line, "old mode "),
		hasPrefix(line, "new mode "),
		hasPrefix(line, "rename from "),
		hasPrefix(line, "rename to "),
		hasPrefix(line, "copy from "),
		hasPrefix(line, "copy to "),
		hasPrefix(line, "similarity index "),
		hasPrefix(line, "--- "),
		hasPrefix(line, "+++ "):
		return true
	default:
		return false
	}
}

func isUnexpectedBodyRecord(line string) bool {
	return len(line) == 0 || isEOFMarker(line) || line[0] == ' ' || line[0] == '+' || line[0] == '-' || line[0] == '\\'
}

func hasPrefix(line string, prefix string) bool {
	if len(line) < len(prefix) {
		return false
	}
	for index := range prefix {
		if line[index] != prefix[index] {
			return false
		}
	}
	return true
}

func parseHunkHeader(line string) (Range, Range, FailureKind) {
	if isCombinedDiffHeader(line) {
		return Range{}, Range{}, FailureUnsupported
	}
	if len(line) < 11 || line[0] != '@' || line[1] != '@' || line[2] != ' ' {
		return Range{}, Range{}, FailureMalformed
	}
	position := 3
	if position >= len(line) || line[position] != '-' {
		return Range{}, Range{}, FailureMalformed
	}
	position++
	oldRange, next, ok := parseRange(line, position)
	if !ok {
		return Range{}, Range{}, FailureMalformed
	}
	position = next
	if position >= len(line) || line[position] != ' ' {
		return Range{}, Range{}, FailureMalformed
	}
	position++
	if position >= len(line) || line[position] != '+' {
		return Range{}, Range{}, FailureMalformed
	}
	position++
	newRange, next, ok := parseRange(line, position)
	if !ok {
		return Range{}, Range{}, FailureMalformed
	}
	position = next
	if position >= len(line) || line[position] != ' ' {
		return Range{}, Range{}, FailureMalformed
	}
	position++
	if position+1 >= len(line) || line[position] != '@' || line[position+1] != '@' {
		return Range{}, Range{}, FailureMalformed
	}
	position += 2
	if position < len(line) && line[position] != ' ' {
		return Range{}, Range{}, FailureMalformed
	}
	if _, _, ok := rangeBoundaries(oldRange); !ok {
		return Range{}, Range{}, FailureMalformed
	}
	if _, _, ok := rangeBoundaries(newRange); !ok {
		return Range{}, Range{}, FailureMalformed
	}
	return oldRange, newRange, ""
}

func parseRange(line string, position int) (Range, int, bool) {
	start, next, ok := parseDecimal(line, position)
	if !ok {
		return Range{}, position, false
	}
	count := uint64(1)
	explicit := false
	if next < len(line) && line[next] == ',' {
		explicit = true
		count, next, ok = parseDecimal(line, next+1)
		if !ok {
			return Range{}, position, false
		}
	}
	rangeValue := Range{start: start, count: count, countExplicit: explicit}
	if _, _, ok := rangeBoundaries(rangeValue); !ok {
		return Range{}, position, false
	}
	return rangeValue, next, true
}

func parseDecimal(line string, position int) (uint64, int, bool) {
	start := position
	value := uint64(0)
	const maximum = ^uint64(0)
	for position < len(line) && line[position] >= '0' && line[position] <= '9' {
		if position-start >= 20 {
			return 0, position, false
		}
		digit := uint64(line[position] - '0')
		if value > (maximum-digit)/10 {
			return 0, position, false
		}
		value = value*10 + digit
		position++
	}
	if position == start {
		return 0, position, false
	}
	return value, position, true
}

func rangeBoundaries(rangeValue Range) (before, end uint64, ok bool) {
	if rangeValue.count == 0 {
		before = rangeValue.start
	} else {
		if rangeValue.start == 0 {
			return 0, 0, false
		}
		before = rangeValue.start - 1
	}
	if rangeValue.count > ^uint64(0)-before {
		return 0, 0, false
	}
	return before, before + rangeValue.count, true
}

func parseHunkBody(
	ctx context.Context,
	reader *lineReader,
	parsed *ParsedPatch,
	oldRange, newRange Range,
	oldBefore, newBefore uint64,
	oldEOF *bool,
	oldEOFBoundary *uint64,
	newEOF *bool,
	newEOFBoundary *uint64,
) FailureKind {
	var consumedOld, consumedNew uint64
	var lastOperation uint32
	hasLastOperation := false
	markerSeen := false
	for {
		if kind := contextFailure(ctx); kind != "" {
			return kind
		}
		countsComplete := consumedOld == oldRange.count && consumedNew == newRange.count
		record, ok, kind := reader.next(ctx)
		if kind != "" {
			return kind
		}
		if !ok {
			if countsComplete {
				return ""
			}
			return FailureMalformed
		}
		line := reader.bytes(record)
		if isEOFMarker(line) {
			if !hasLastOperation || markerSeen {
				return FailureMalformed
			}
			if !applyEOFMarker(
				parsed,
				lastOperation,
				oldBefore,
				newBefore,
				consumedOld,
				consumedNew,
				oldEOF,
				oldEOFBoundary,
				newEOF,
				newEOFBoundary,
			) {
				return FailureMalformed
			}
			markerSeen = true
			continue
		}
		if countsComplete {
			if len(line) == 0 {
				return FailureMalformed
			}
			if isUnsupportedMetadata(line) {
				reader.unread(record)
				return ""
			}
			if startsWithHunkDelimiter(line) {
				reader.unread(record)
				return ""
			}
			if line[0] == ' ' || line[0] == '+' || line[0] == '-' || line[0] == '\\' {
				reader.unread(record)
				return ""
			}
			reader.unread(record)
			return ""
		}
		if startsWithHunkDelimiter(line) {
			return FailureMalformed
		}
		if len(line) == 0 {
			return FailureMalformed
		}
		if line[0] == '\\' {
			return FailureMalformed
		}
		if line[0] != '+' && line[0] != '-' && isUnsupportedMetadata(line) {
			return FailureUnsupported
		}

		var operationKind OperationKind
		consumesOld, consumesNew := false, false
		switch line[0] {
		case ' ':
			operationKind = OperationContext
			consumesOld, consumesNew = true, true
		case '-':
			operationKind = OperationRemoval
			consumesOld = true
		case '+':
			operationKind = OperationAddition
			consumesNew = true
		default:
			return FailureMalformed
		}
		if consumesOld && (*oldEOF || consumedOld >= oldRange.count) {
			return FailureMalformed
		}
		if consumesNew && (*newEOF || consumedNew >= newRange.count) {
			return FailureMalformed
		}
		if len(parsed.operations) >= maxPatchOperations {
			return FailureResourceLimit
		}
		if consumesOld {
			consumedOld++
		}
		if consumesNew {
			consumedNew++
		}
		parsed.operations = append(parsed.operations, operationRecord{
			kind:         operationKind,
			payloadStart: uint32(record.start + 1),
			payloadEnd:   uint32(record.end),
		})
		lastOperation = uint32(len(parsed.operations) - 1)
		hasLastOperation = true
		markerSeen = false
	}
}

func applyEOFMarker(
	parsed *ParsedPatch,
	operationIndex uint32,
	oldBefore, newBefore uint64,
	consumedOld, consumedNew uint64,
	oldEOF *bool,
	oldEOFBoundary *uint64,
	newEOF *bool,
	newEOFBoundary *uint64,
) bool {
	operation := &parsed.operations[operationIndex]
	if operation.payloadStart == operation.payloadEnd {
		// A zero-byte line cannot be unterminated: an empty file has no line.
		return false
	}
	switch operation.kind {
	case OperationContext:
		if *oldEOF || *newEOF {
			return false
		}
		*oldEOF, *newEOF = true, true
		*oldEOFBoundary = oldBefore + consumedOld
		*newEOFBoundary = newBefore + consumedNew
		operation.oldEOF, operation.newEOF = true, true
	case OperationRemoval:
		if *oldEOF {
			return false
		}
		*oldEOF = true
		*oldEOFBoundary = oldBefore + consumedOld
		operation.oldEOF = true
	case OperationAddition:
		if *newEOF {
			return false
		}
		*newEOF = true
		*newEOFBoundary = newBefore + consumedNew
		operation.newEOF = true
	default:
		return false
	}
	return true
}
