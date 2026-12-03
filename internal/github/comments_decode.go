package github

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const (
	maxReviewCommentJSONDepth     = 64
	maxReviewCommentJSONTokens    = 200_000
	maxReviewCommentHunkBytes     = 64 << 10
	maxReviewCommentHunksPerRun   = 2 << 20
	maxReviewCommentNodeIDBytes   = maxGraphQLThreadIDBytes
	maxReviewCommentRepoPathBytes = maxRouteURLBytes
	maxReviewCommentAuthorBytes   = 4096
	maxReviewCommentTimeBytes     = 128
	maxEncodedReviewCommentKey    = 512
)

var (
	errReviewCommentMalformed = errors.New("review comments page is malformed")
	errReviewCommentWorkLimit = errors.New("review comments decoding work limit was reached")
)

func checkReviewCommentWork(check func() error) error {
	if check == nil {
		return nil
	}
	return check()
}

func isReviewCommentInterruption(err error) bool {
	var transport *TransportError
	if !errors.As(err, &transport) || transport == nil {
		return false
	}
	switch transport.Class() {
	case ErrorCanceled, ErrorDeadline, ErrorResourceLimit:
		return true
	default:
		return false
	}
}

type reviewCommentJSONField uint8

const (
	reviewFieldID reviewCommentJSONField = iota
	reviewFieldNodeID
	reviewFieldParentID
	reviewFieldUser
	reviewFieldCreatedAt
	reviewFieldOriginalCommitID
	reviewFieldCommitID
	reviewFieldPath
	reviewFieldSide
	reviewFieldStartSide
	reviewFieldSubjectType
	reviewFieldOriginalLine
	reviewFieldOriginalStartLine
	reviewFieldDiffHunk
	reviewFieldCount
)

var reviewCommentJSONFieldNames = [...]string{
	"id", "node_id", "in_reply_to_id", "user", "created_at", "original_commit_id", "commit_id",
	"path", "side", "start_side", "subject_type", "original_line", "original_start_line", "diff_hunk",
}

var reviewCommentAuthorJSONFieldNames = [...]string{"login"}

type rawCommentJSONField struct {
	state CommentFieldState
	raw   []byte
	seen  bool
}

type decodedReviewComment struct {
	observation         ReviewCommentObservation
	usable              bool
	invalid             bool
	weakIdentity        bool
	wholeObjectRejected bool
}

// decodeReviewCommentPage visits independently framed elements in one valid
// top-level JSON array. It stops at the first element over the remaining
// acquisition allowance, recording only the one extra observed element that
// proves the cap was crossed. The C06 8 MiB page cap, 64-level nesting limit,
// and 200,000-token limit bound scanner work and temporary field decoding; no
// arbitrary object maps or unselected comment bodies are retained. Only
// selected strings cloned into the collection are charged to its shared
// retained-payload lease.
func decodeReviewCommentPage(data []byte, remaining int64, visit func([]byte, *int) error) (visited int64, decoded, crossedCap bool, err error) {
	return decodeReviewCommentPageChecked(data, remaining, nil, visit)
}

func decodeReviewCommentPageChecked(data []byte, remaining int64, check func() error, visit func([]byte, *int) error) (visited int64, decoded, crossedCap bool, err error) {
	if remaining < 0 {
		return 0, false, false, errReviewCommentMalformed
	}
	localRemaining := remaining
	returnedVisited, _, returnedDecoded, returnedCrossed, returnedErr := decodeReviewCommentPageAdmissionChecked(data,
		func() bool {
			if localRemaining <= 0 {
				return false
			}
			localRemaining--
			return true
		}, check, visit)
	return returnedVisited, returnedDecoded, returnedCrossed, returnedErr
}

func decodeReviewCommentPageAdmissionChecked(data []byte, admit func() bool, check func() error,
	visit func([]byte, *int) error) (visited, admitted int64, decoded, refused bool, err error) {
	if err := checkReviewCommentWork(check); err != nil {
		return 0, 0, false, false, err
	}
	if admit == nil || visit == nil || len(data) == 0 || !utf8.Valid(data) {
		return 0, 0, false, false, errReviewCommentMalformed
	}
	if err := checkReviewCommentWork(check); err != nil {
		return 0, 0, false, false, err
	}
	if !json.Valid(data) {
		return 0, 0, false, false, errReviewCommentMalformed
	}
	if err := checkReviewCommentWork(check); err != nil {
		return 0, 0, false, false, err
	}
	position := skipJSONWhitespace(data, 0)
	if position >= len(data) || data[position] != '[' {
		return 0, 0, false, false, errReviewCommentMalformed
	}
	position++
	tokens := 0
	skipWhitespaceInto(data, &position)
	if position < len(data) && data[position] == ']' {
		position++
		if skipJSONWhitespace(data, position) != len(data) {
			return 0, 0, false, false, errReviewCommentMalformed
		}
		if err := checkReviewCommentWork(check); err != nil {
			return 0, 0, false, false, err
		}
		return 0, 0, true, false, nil
	}
	for {
		if err := checkReviewCommentWork(check); err != nil {
			return visited, admitted, false, false, err
		}
		skipWhitespaceInto(data, &position)
		if position >= len(data) {
			return visited, admitted, false, false, errReviewCommentMalformed
		}
		if data[position] == ']' {
			position++
			if skipJSONWhitespace(data, position) != len(data) {
				return visited, admitted, false, false, errReviewCommentMalformed
			}
			if err := checkReviewCommentWork(check); err != nil {
				return visited, admitted, false, false, err
			}
			return visited, admitted, true, false, nil
		}
		// The array element is a raw observation once its position in the
		// already validated top-level array is established. Refuse it before
		// scanning or normalizing the element when shared capacity is spent.
		visited++
		if !admit() {
			return visited, admitted, false, true, nil
		}
		admitted++
		if err := checkReviewCommentWork(check); err != nil {
			return visited, admitted, false, false, err
		}
		start := position
		scanErr := scanReviewJSONValue(data, &position, 2, &tokens, check)
		if scanErr != nil {
			if isReviewCommentInterruption(scanErr) {
				return visited, admitted, false, false, scanErr
			}
			return visited, admitted, false, false, errReviewCommentWorkLimit
		}
		if err := checkReviewCommentWork(check); err != nil {
			return visited, admitted, false, false, err
		}
		if err := visit(data[start:position], &tokens); err != nil {
			return visited, admitted, false, false, err
		}
		if err := checkReviewCommentWork(check); err != nil {
			return visited, admitted, false, false, err
		}
		skipWhitespaceInto(data, &position)
		if position >= len(data) {
			return visited, admitted, false, false, errReviewCommentMalformed
		}
		switch data[position] {
		case ',':
			position++
		case ']':
			position++
			if skipJSONWhitespace(data, position) != len(data) {
				return visited, admitted, false, false, errReviewCommentMalformed
			}
			if err := checkReviewCommentWork(check); err != nil {
				return visited, admitted, false, false, err
			}
			return visited, admitted, true, false, nil
		default:
			return visited, admitted, false, false, errReviewCommentMalformed
		}
	}
}

func decodeReviewCommentElement(data []byte, tokens *int, depth int) decodedReviewComment {
	result, _ := decodeReviewCommentElementChecked(data, tokens, depth, nil)
	return result
}

func decodeReviewCommentElementChecked(data []byte, tokens *int, depth int, check func() error) (decodedReviewComment, error) {
	if err := checkReviewCommentWork(check); err != nil {
		return decodedReviewComment{}, err
	}
	var fields [reviewFieldCount]rawCommentJSONField
	if err := parseCommentJSONObject(data, reviewCommentJSONFieldNames[:], fields[:], depth, tokens, check); err != nil {
		if isReviewCommentInterruption(err) {
			return decodedReviewComment{}, err
		}
		return decodedReviewComment{invalid: true, wholeObjectRejected: true}, nil
	}

	var comment ReviewCommentObservation
	comment.restID = decodeRESTIDField(fields[reviewFieldID])
	comment.nodeID = decodeOpaqueStringField(fields[reviewFieldNodeID], maxReviewCommentNodeIDBytes)
	comment.parentRESTID = decodeRESTIDField(fields[reviewFieldParentID])
	switch comment.parentRESTID.state {
	case CommentFieldMissing, CommentFieldNull:
		comment.relation = ReviewCommentRoot
	case CommentFieldValid:
		comment.relation = ReviewCommentReply
	default:
		comment.relation = ReviewCommentUnknown
	}
	author, err := decodeReviewCommentAuthor(fields[reviewFieldUser], depth+1, tokens, check)
	if err != nil {
		return decodedReviewComment{}, err
	}
	comment.author = author
	comment.createdAt = decodeCommentTimestamp(fields[reviewFieldCreatedAt])
	comment.anchor.originalCommit = decodeCommentSHA(fields[reviewFieldOriginalCommitID])
	comment.anchor.commentCommit = decodeCommentSHA(fields[reviewFieldCommitID])
	comment.anchor.path = decodeCommentPath(fields[reviewFieldPath])
	comment.anchor.side = decodeCommentSide(fields[reviewFieldSide])
	comment.anchor.startSide = decodeCommentSide(fields[reviewFieldStartSide])
	comment.anchor.subject = decodeCommentSubject(fields[reviewFieldSubjectType])
	comment.anchor.originalLine = decodeCommentPositiveLine(fields[reviewFieldOriginalLine])
	comment.anchor.originalStartLine = decodeCommentPositiveLine(fields[reviewFieldOriginalStartLine])
	comment.anchor.diffHunk, err = decodeCommentHunkChecked(fields[reviewFieldDiffHunk], check)
	if err != nil {
		return decodedReviewComment{}, err
	}
	comment.anchor.normalizedRange = normalizeOriginalRange(comment.anchor)

	invalid := false
	for index := range fields {
		invalid = invalid || fields[index].state == CommentFieldInvalid
	}
	invalid = invalid || comment.restID.state == CommentFieldInvalid || comment.nodeID.state == CommentFieldInvalid ||
		comment.parentRESTID.state == CommentFieldInvalid || comment.author.state == CommentFieldInvalid ||
		comment.createdAt.state == CommentFieldInvalid || comment.anchor.originalCommit.state == CommentFieldInvalid ||
		comment.anchor.commentCommit.state == CommentFieldInvalid || comment.anchor.path.state == CommentFieldInvalid ||
		comment.anchor.side.state == CommentFieldInvalid || comment.anchor.startSide.state == CommentFieldInvalid ||
		comment.anchor.subject.state == CommentFieldInvalid || comment.anchor.originalLine.state == CommentFieldInvalid ||
		comment.anchor.originalStartLine.state == CommentFieldInvalid || comment.anchor.diffHunk.state == CommentFieldInvalid ||
		comment.anchor.normalizedRange.state == CommentFieldInvalid
	if comment.restID.state == CommentFieldLimited || comment.nodeID.state == CommentFieldLimited ||
		comment.author.state == CommentFieldLimited || comment.createdAt.state == CommentFieldLimited ||
		comment.anchor.originalCommit.state == CommentFieldLimited || comment.anchor.commentCommit.state == CommentFieldLimited ||
		comment.anchor.path.state == CommentFieldLimited || comment.anchor.side.state == CommentFieldLimited ||
		comment.anchor.startSide.state == CommentFieldLimited || comment.anchor.subject.state == CommentFieldLimited ||
		comment.anchor.originalLine.state == CommentFieldLimited || comment.anchor.originalStartLine.state == CommentFieldLimited ||
		comment.anchor.diffHunk.state == CommentFieldLimited {
		invalid = true
	}
	_, restValid := comment.restID.Value()
	_, nodeValid := comment.nodeID.Value()
	if err := checkReviewCommentWork(check); err != nil {
		return decodedReviewComment{}, err
	}
	return decodedReviewComment{
		observation:  comment,
		usable:       restValid || nodeValid,
		invalid:      invalid,
		weakIdentity: !restValid || !nodeValid,
	}, nil
}

func parseCommentJSONObject(data []byte, names []string, fields []rawCommentJSONField, depth int, tokens *int, check func() error) error {
	if err := checkReviewCommentWork(check); err != nil {
		return err
	}
	for index := range fields {
		fields[index].state = CommentFieldMissing
	}
	position := skipJSONWhitespace(data, 0)
	if len(names) != len(fields) || depth > maxReviewCommentJSONDepth || position >= len(data) || data[position] != '{' {
		return errReviewCommentMalformed
	}
	position++
	skipWhitespaceInto(data, &position)
	if position < len(data) && data[position] == '}' {
		position++
		if skipJSONWhitespace(data, position) != len(data) {
			return errReviewCommentMalformed
		}
		return nil
	}
	for {
		if tokens != nil && *tokens%64 == 0 {
			if err := checkReviewCommentWork(check); err != nil {
				return err
			}
		}
		if incrementReviewJSONToken(tokens) != nil {
			return errReviewCommentWorkLimit
		}
		keyStart := position
		if err := scanReviewJSONString(data, &position, check); err != nil {
			if isReviewCommentInterruption(err) {
				return err
			}
			return errReviewCommentMalformed
		}
		keyEnd := position
		validEscapes, escapeErr := validJSONStringUnicodeEscapesChecked(data[keyStart:keyEnd], check)
		if escapeErr != nil {
			return escapeErr
		}
		if !validEscapes {
			return errReviewCommentMalformed
		}
		fieldIndex := -1
		canonicalKey := ""
		if keyEnd-keyStart <= maxEncodedReviewCommentKey {
			var key string
			if json.Unmarshal(data[keyStart:keyEnd], &key) != nil {
				return errReviewCommentMalformed
			}
			for index, name := range names {
				if strings.EqualFold(key, name) {
					fieldIndex = index
					canonicalKey = name
					break
				}
			}
			if fieldIndex >= 0 {
				field := &fields[fieldIndex]
				if field.seen || key != canonicalKey {
					field.state = CommentFieldInvalid
					field.raw = nil
					field.seen = true
				} else {
					field.seen = true
				}
			}
		}
		skipWhitespaceInto(data, &position)
		if position >= len(data) || data[position] != ':' {
			return errReviewCommentMalformed
		}
		position++
		skipWhitespaceInto(data, &position)
		valueStart := position
		if err := scanReviewJSONValue(data, &position, depth+1, tokens, check); err != nil {
			if isReviewCommentInterruption(err) {
				return err
			}
			return errReviewCommentWorkLimit
		}
		if fieldIndex >= 0 {
			field := &fields[fieldIndex]
			if field.state != CommentFieldInvalid {
				field.raw = data[valueStart:position]
				if bytes.Equal(bytes.TrimSpace(field.raw), []byte("null")) {
					field.state = CommentFieldNull
				} else {
					field.state = CommentFieldValid
				}
			}
		}
		skipWhitespaceInto(data, &position)
		if position >= len(data) {
			return errReviewCommentMalformed
		}
		switch data[position] {
		case ',':
			position++
			skipWhitespaceInto(data, &position)
		case '}':
			position++
			if skipJSONWhitespace(data, position) != len(data) {
				return errReviewCommentMalformed
			}
			return nil
		default:
			return errReviewCommentMalformed
		}
	}
}

func decodeReviewCommentAuthor(field rawCommentJSONField, depth int, tokens *int, check func() error) (CommentField[ports.AuthorLogin], error) {
	if field.state == CommentFieldMissing || field.state == CommentFieldNull || field.state == CommentFieldInvalid {
		return CommentField[ports.AuthorLogin]{state: field.state}, nil
	}
	var fields [1]rawCommentJSONField
	if err := parseCommentJSONObject(field.raw, reviewCommentAuthorJSONFieldNames[:], fields[:], depth, tokens, check); err != nil {
		if isReviewCommentInterruption(err) {
			return CommentField[ports.AuthorLogin]{}, err
		}
		return CommentField[ports.AuthorLogin]{state: CommentFieldInvalid}, nil
	}
	login := decodeStringField(fields[0], maxReviewCommentAuthorBytes)
	if login.state != CommentFieldValid {
		return CommentField[ports.AuthorLogin]{state: login.state}, nil
	}
	author, err := ports.NewAuthorLogin(login.value)
	if err != nil {
		return CommentField[ports.AuthorLogin]{state: CommentFieldInvalid}, nil
	}
	return CommentField[ports.AuthorLogin]{state: CommentFieldValid, value: author}, nil
}

func decodeRESTIDField(field rawCommentJSONField) CommentField[string] {
	if field.state != CommentFieldValid {
		return CommentField[string]{state: field.state}
	}
	value, ok := parsePositiveRESTID(field.raw)
	if !ok {
		return CommentField[string]{state: CommentFieldInvalid}
	}
	return CommentField[string]{state: CommentFieldValid, value: value}
}

func parsePositiveRESTID(raw []byte) (string, bool) {
	value := bytes.TrimSpace(raw)
	if len(value) == 0 || len(value) > 20 {
		return "", false
	}
	for _, current := range value {
		if current < '0' || current > '9' {
			return "", false
		}
	}
	parsed, err := strconv.ParseUint(string(value), 10, 64)
	if err != nil || parsed == 0 {
		return "", false
	}
	return strconv.FormatUint(parsed, 10), true
}

func decodeOpaqueStringField(field rawCommentJSONField, maximum int) CommentField[string] {
	value := decodeStringField(field, maximum)
	if value.state == CommentFieldValid && !validOpaqueValue(value.value, maximum, false) {
		return CommentField[string]{state: CommentFieldInvalid}
	}
	return value
}

func decodeStringField(field rawCommentJSONField, maximum int) CommentField[string] {
	if field.state != CommentFieldValid {
		return CommentField[string]{state: field.state}
	}
	if maximum < 1 || len(field.raw) > maximum*6+2 {
		return CommentField[string]{state: CommentFieldLimited}
	}
	if !validJSONStringUnicodeEscapes(field.raw) {
		return CommentField[string]{state: CommentFieldInvalid}
	}
	var value string
	if json.Unmarshal(field.raw, &value) != nil || !utf8.ValidString(value) {
		return CommentField[string]{state: CommentFieldInvalid}
	}
	if len(value) == 0 || len(value) > maximum {
		return CommentField[string]{state: CommentFieldInvalid}
	}
	return CommentField[string]{state: CommentFieldValid, value: value}
}

func decodeCommentSHA(field rawCommentJSONField) CommentField[domain.SHA] {
	value := decodeStringField(field, 40)
	if value.state != CommentFieldValid {
		return CommentField[domain.SHA]{state: value.state}
	}
	sha, err := domain.ParseSHA(value.value)
	if err != nil {
		return CommentField[domain.SHA]{state: CommentFieldInvalid}
	}
	return CommentField[domain.SHA]{state: CommentFieldValid, value: sha}
}

func decodeCommentPath(field rawCommentJSONField) CommentField[domain.RepoPath] {
	value := decodeStringField(field, maxReviewCommentRepoPathBytes)
	if value.state != CommentFieldValid {
		return CommentField[domain.RepoPath]{state: value.state}
	}
	path, err := domain.NewRepoPath(value.value)
	if err != nil {
		return CommentField[domain.RepoPath]{state: CommentFieldInvalid}
	}
	return CommentField[domain.RepoPath]{state: CommentFieldValid, value: path}
}

func decodeCommentSide(field rawCommentJSONField) CommentField[domain.Side] {
	value := decodeStringField(field, 16)
	if value.state != CommentFieldValid {
		return CommentField[domain.Side]{state: value.state}
	}
	switch value.value {
	case "RIGHT":
		return CommentField[domain.Side]{state: CommentFieldValid, value: domain.SideRight}
	case "LEFT":
		return CommentField[domain.Side]{state: CommentFieldValid, value: domain.SideLeft}
	default:
		return CommentField[domain.Side]{state: CommentFieldInvalid}
	}
}

func decodeCommentSubject(field rawCommentJSONField) CommentField[domain.SubjectType] {
	value := decodeStringField(field, 16)
	if value.state != CommentFieldValid {
		return CommentField[domain.SubjectType]{state: value.state}
	}
	switch strings.ToLower(value.value) {
	case "line":
		return CommentField[domain.SubjectType]{state: CommentFieldValid, value: domain.SubjectLine}
	case "file":
		return CommentField[domain.SubjectType]{state: CommentFieldValid, value: domain.SubjectFile}
	default:
		return CommentField[domain.SubjectType]{state: CommentFieldInvalid}
	}
}

func decodeCommentPositiveLine(field rawCommentJSONField) CommentField[int64] {
	if field.state != CommentFieldValid {
		return CommentField[int64]{state: field.state}
	}
	value := bytes.TrimSpace(field.raw)
	if len(value) == 0 || len(value) > 19 {
		return CommentField[int64]{state: CommentFieldInvalid}
	}
	for _, current := range value {
		if current < '0' || current > '9' {
			return CommentField[int64]{state: CommentFieldInvalid}
		}
	}
	parsed, err := strconv.ParseInt(string(value), 10, 64)
	if err != nil || parsed < 1 {
		return CommentField[int64]{state: CommentFieldInvalid}
	}
	return CommentField[int64]{state: CommentFieldValid, value: parsed}
}

func decodeCommentTimestamp(field rawCommentJSONField) CommentField[time.Time] {
	value := decodeStringField(field, maxReviewCommentTimeBytes)
	if value.state != CommentFieldValid {
		return CommentField[time.Time]{state: value.state}
	}
	parsed, ok := parseStrictReviewCommentTimestamp(value.value)
	if !ok {
		return CommentField[time.Time]{state: CommentFieldInvalid}
	}
	return CommentField[time.Time]{state: CommentFieldValid, value: parsed.UTC()}
}

func decodeCommentHunkChecked(field rawCommentJSONField, check func() error) (CommentField[string], error) {
	if field.state != CommentFieldValid {
		return CommentField[string]{state: field.state}, nil
	}
	if len(field.raw) > maxReviewCommentHunkBytes*6+2 {
		return CommentField[string]{state: CommentFieldLimited}, nil
	}
	validEscapes, err := validJSONStringUnicodeEscapesChecked(field.raw, check)
	if err != nil {
		return CommentField[string]{}, err
	}
	if !validEscapes {
		return CommentField[string]{state: CommentFieldInvalid}, nil
	}
	var value string
	if json.Unmarshal(field.raw, &value) != nil || !utf8.ValidString(value) {
		return CommentField[string]{state: CommentFieldInvalid}, nil
	}
	if len(value) > maxReviewCommentHunkBytes {
		return CommentField[string]{state: CommentFieldLimited}, nil
	}
	if err := checkReviewCommentWork(check); err != nil {
		return CommentField[string]{}, err
	}
	return CommentField[string]{state: CommentFieldValid, value: value}, nil
}

func normalizeOriginalRange(anchor ReviewCommentAnchor) CommentField[domain.LineRange] {
	switch anchor.subject.state {
	case CommentFieldMissing, CommentFieldNull:
		return CommentField[domain.LineRange]{state: CommentFieldMissing}
	case CommentFieldInvalid:
		return CommentField[domain.LineRange]{state: CommentFieldInvalid}
	case CommentFieldLimited:
		return CommentField[domain.LineRange]{state: CommentFieldLimited}
	case CommentFieldValid:
		if anchor.subject.value != domain.SubjectLine {
			return CommentField[domain.LineRange]{state: CommentFieldMissing}
		}
	default:
		return CommentField[domain.LineRange]{state: CommentFieldInvalid}
	}
	if anchor.originalLine.state != CommentFieldValid {
		switch anchor.originalLine.state {
		case CommentFieldMissing, CommentFieldNull:
			switch anchor.originalStartLine.state {
			case CommentFieldMissing, CommentFieldNull:
				return CommentField[domain.LineRange]{state: CommentFieldMissing}
			case CommentFieldLimited:
				return CommentField[domain.LineRange]{state: CommentFieldLimited}
			default:
				return CommentField[domain.LineRange]{state: CommentFieldInvalid}
			}
		case CommentFieldLimited:
			return CommentField[domain.LineRange]{state: CommentFieldLimited}
		default:
			return CommentField[domain.LineRange]{state: CommentFieldInvalid}
		}
	}
	start := anchor.originalLine.value
	switch anchor.originalStartLine.state {
	case CommentFieldMissing, CommentFieldNull:
	case CommentFieldValid:
		start = anchor.originalStartLine.value
	case CommentFieldLimited:
		return CommentField[domain.LineRange]{state: CommentFieldLimited}
	default:
		return CommentField[domain.LineRange]{state: CommentFieldInvalid}
	}
	if start < 1 || anchor.originalLine.value < start || start > int64(int(^uint(0)>>1)) ||
		anchor.originalLine.value > int64(int(^uint(0)>>1)) {
		return CommentField[domain.LineRange]{state: CommentFieldInvalid}
	}
	rangeValue, err := domain.NewLineRange(int(start), int(anchor.originalLine.value))
	if err != nil {
		return CommentField[domain.LineRange]{state: CommentFieldInvalid}
	}
	return CommentField[domain.LineRange]{state: CommentFieldValid, value: rangeValue}
}

func scanReviewJSONValue(data []byte, position *int, depth int, tokens *int, check func() error) error {
	if tokens != nil && *tokens%64 == 0 {
		if err := checkReviewCommentWork(check); err != nil {
			return err
		}
	}
	if depth > maxReviewCommentJSONDepth || incrementReviewJSONToken(tokens) != nil {
		return errReviewCommentWorkLimit
	}
	skipWhitespaceInto(data, position)
	if *position >= len(data) {
		return errReviewCommentMalformed
	}
	switch data[*position] {
	case '"':
		return scanReviewJSONString(data, position, check)
	case '{':
		*position++
		skipWhitespaceInto(data, position)
		if *position < len(data) && data[*position] == '}' {
			*position++
			return nil
		}
		for {
			if incrementReviewJSONToken(tokens) != nil {
				return errReviewCommentWorkLimit
			}
			if err := scanReviewJSONString(data, position, check); err != nil {
				if isReviewCommentInterruption(err) {
					return err
				}
				return errReviewCommentWorkLimit
			}
			skipWhitespaceInto(data, position)
			if *position >= len(data) || data[*position] != ':' {
				return errReviewCommentMalformed
			}
			*position++
			if err := scanReviewJSONValue(data, position, depth+1, tokens, check); err != nil {
				return err
			}
			skipWhitespaceInto(data, position)
			if *position >= len(data) {
				return errReviewCommentMalformed
			}
			if data[*position] == '}' {
				*position++
				return nil
			}
			if data[*position] != ',' {
				return errReviewCommentMalformed
			}
			*position++
			skipWhitespaceInto(data, position)
		}
	case '[':
		*position++
		skipWhitespaceInto(data, position)
		if *position < len(data) && data[*position] == ']' {
			*position++
			return nil
		}
		for {
			if err := scanReviewJSONValue(data, position, depth+1, tokens, check); err != nil {
				return err
			}
			skipWhitespaceInto(data, position)
			if *position >= len(data) {
				return errReviewCommentMalformed
			}
			if data[*position] == ']' {
				*position++
				return nil
			}
			if data[*position] != ',' {
				return errReviewCommentMalformed
			}
			*position++
			skipWhitespaceInto(data, position)
		}
	default:
		start := *position
		for *position < len(data) && !isJSONValueDelimiter(data[*position]) {
			*position++
			if check != nil && *position-start >= 4096 && (*position-start)%4096 == 0 {
				if err := checkReviewCommentWork(check); err != nil {
					return err
				}
			}
		}
		if *position == start {
			return errReviewCommentMalformed
		}
		return nil
	}
}

func scanReviewJSONString(data []byte, position *int, check func() error) error {
	if position == nil || *position >= len(data) || data[*position] != '"' {
		return errReviewCommentMalformed
	}
	if err := checkReviewCommentWork(check); err != nil {
		return err
	}
	*position++
	nextCheck := *position + 4096
	for *position < len(data) {
		if check != nil && *position >= nextCheck {
			if err := checkReviewCommentWork(check); err != nil {
				return err
			}
			nextCheck = *position + 4096
		}
		current := data[*position]
		*position++
		if current == '"' {
			return nil
		}
		if current == '\\' {
			if *position >= len(data) {
				return errReviewCommentMalformed
			}
			*position++
		}
	}
	return errReviewCommentMalformed
}

func validJSONStringUnicodeEscapes(raw []byte) bool {
	valid, _ := validJSONStringUnicodeEscapesChecked(raw, nil)
	return valid
}

func validJSONStringUnicodeEscapesChecked(raw []byte, check func() error) (bool, error) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' || !utf8.Valid(raw) {
		return false, nil
	}
	nextCheck := 1
	for index := 1; index < len(raw)-1; {
		if check != nil && index >= nextCheck {
			if err := checkReviewCommentWork(check); err != nil {
				return false, err
			}
			nextCheck = index + 4096
		}
		if raw[index] != '\\' {
			index++
			continue
		}
		if index+1 >= len(raw)-1 {
			return false, nil
		}
		if raw[index+1] != 'u' {
			index += 2
			continue
		}
		if index+6 > len(raw)-1 {
			return false, nil
		}
		codeUnit, ok := parseJSONHexCodeUnit(raw[index+2 : index+6])
		if !ok {
			return false, nil
		}
		switch {
		case codeUnit >= 0xd800 && codeUnit <= 0xdbff:
			if index+12 > len(raw)-1 || raw[index+6] != '\\' || raw[index+7] != 'u' {
				return false, nil
			}
			low, ok := parseJSONHexCodeUnit(raw[index+8 : index+12])
			if !ok || low < 0xdc00 || low > 0xdfff {
				return false, nil
			}
			index += 12
		case codeUnit >= 0xdc00 && codeUnit <= 0xdfff:
			return false, nil
		default:
			index += 6
		}
	}
	if err := checkReviewCommentWork(check); err != nil {
		return false, err
	}
	return true, nil
}

func parseJSONHexCodeUnit(raw []byte) (uint16, bool) {
	if len(raw) != 4 {
		return 0, false
	}
	var value uint16
	for _, current := range raw {
		value <<= 4
		switch {
		case current >= '0' && current <= '9':
			value |= uint16(current - '0')
		case current >= 'a' && current <= 'f':
			value |= uint16(current-'a') + 10
		case current >= 'A' && current <= 'F':
			value |= uint16(current-'A') + 10
		default:
			return 0, false
		}
	}
	return value, true
}

func parseStrictReviewCommentTimestamp(value string) (time.Time, bool) {
	if len(value) < 20 || !asciiDigits(value[0:4]) || value[4] != '-' || !asciiDigits(value[5:7]) ||
		value[7] != '-' || !asciiDigits(value[8:10]) || value[10] != 'T' || !asciiDigits(value[11:13]) ||
		value[13] != ':' || !asciiDigits(value[14:16]) || value[16] != ':' || !asciiDigits(value[17:19]) {
		return time.Time{}, false
	}
	year := decimalPair(value[0:2])*100 + decimalPair(value[2:4])
	hour, minute, second := decimalPair(value[11:13]), decimalPair(value[14:16]), decimalPair(value[17:19])
	if year == 0 || hour > 23 || minute > 59 || second > 59 {
		return time.Time{}, false
	}
	position := 19
	if position < len(value) && value[position] == '.' {
		position++
		fractionStart := position
		for position < len(value) && value[position] >= '0' && value[position] <= '9' {
			position++
		}
		if position == fractionStart || position-fractionStart > 9 {
			return time.Time{}, false
		}
	}
	if position >= len(value) {
		return time.Time{}, false
	}
	switch value[position] {
	case 'Z':
		if position+1 != len(value) {
			return time.Time{}, false
		}
	case '+', '-':
		if position+6 != len(value) || !asciiDigits(value[position+1:position+3]) || value[position+3] != ':' ||
			!asciiDigits(value[position+4:position+6]) {
			return time.Time{}, false
		}
		offsetHour, offsetMinute := decimalPair(value[position+1:position+3]), decimalPair(value[position+4:position+6])
		if offsetHour > 23 || offsetMinute > 59 {
			return time.Time{}, false
		}
	default:
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil || parsed.Year() < 1 {
		return time.Time{}, false
	}
	return parsed, true
}

func asciiDigits(value string) bool {
	if value == "" {
		return false
	}
	for index := range value {
		if value[index] < '0' || value[index] > '9' {
			return false
		}
	}
	return true
}

func decimalPair(value string) int {
	return int(value[0]-'0')*10 + int(value[1]-'0')
}

func incrementReviewJSONToken(tokens *int) error {
	if tokens == nil || *tokens >= maxReviewCommentJSONTokens {
		return errReviewCommentWorkLimit
	}
	*tokens++
	return nil
}

func isJSONValueDelimiter(value byte) bool {
	return value == ',' || value == ']' || value == '}' || value == ' ' || value == '\t' || value == '\r' || value == '\n'
}

func skipJSONWhitespace(data []byte, position int) int {
	for position < len(data) && (data[position] == ' ' || data[position] == '\t' || data[position] == '\r' || data[position] == '\n') {
		position++
	}
	return position
}

func skipWhitespaceInto(data []byte, position *int) {
	*position = skipJSONWhitespace(data, *position)
}

func (anchor ReviewCommentAnchor) NormalizedDomainAnchor() domain.Anchor {
	var result domain.Anchor
	if anchor.originalCommit.state == CommentFieldValid {
		result.OriginalCommit = anchor.originalCommit.value
	}
	if anchor.commentCommit.state == CommentFieldValid {
		result.CommentCommit = anchor.commentCommit.value
	}
	if anchor.path.state == CommentFieldValid {
		result.Path = anchor.path.value
	}
	if anchor.side.state == CommentFieldValid {
		result.Side = anchor.side.value
	}
	if anchor.startSide.state == CommentFieldValid {
		result.StartSide = anchor.startSide.value
	}
	if anchor.subject.state == CommentFieldValid {
		result.Subject = anchor.subject.value
	}
	if anchor.normalizedRange.state == CommentFieldValid {
		result.OriginalRange = anchor.normalizedRange.value
	}
	if anchor.startSide.state != CommentFieldMissing && anchor.startSide.state != CommentFieldNull {
		return result
	}
	return domain.NormalizeKnownSingleLineRightAnchor(result)
}

func cloneCommentFieldString(field CommentField[string]) CommentField[string] {
	if field.state != CommentFieldValid {
		return field
	}
	field.value = strings.Clone(field.value)
	return field
}

func cloneReviewCommentObservation(comment ReviewCommentObservation) ReviewCommentObservation {
	comment.restID = cloneCommentFieldString(comment.restID)
	comment.nodeID = cloneCommentFieldString(comment.nodeID)
	comment.parentRESTID = cloneCommentFieldString(comment.parentRESTID)
	if comment.author.state == CommentFieldValid {
		value, ok := comment.author.value.Value()
		if ok {
			cloned, err := ports.NewAuthorLogin(strings.Clone(value))
			if err == nil {
				comment.author.value = cloned
			}
		}
	}
	if comment.anchor.originalCommit.state == CommentFieldValid {
		comment.anchor.originalCommit.value, _ = domain.ParseSHA(strings.Clone(comment.anchor.originalCommit.value.String()))
	}
	if comment.anchor.commentCommit.state == CommentFieldValid {
		comment.anchor.commentCommit.value, _ = domain.ParseSHA(strings.Clone(comment.anchor.commentCommit.value.String()))
	}
	if comment.anchor.path.state == CommentFieldValid {
		comment.anchor.path.value, _ = domain.NewRepoPath(strings.Clone(comment.anchor.path.value.String()))
	}
	comment.anchor.diffHunk = cloneCommentFieldString(comment.anchor.diffHunk)
	return comment
}

func reviewCommentStringBytes(comment ReviewCommentObservation) int64 {
	var total int64
	add := func(size int) {
		if size > 0 && total <= int64(^uint64(0)>>1)-int64(size) {
			total += int64(size)
		}
	}
	if comment.restID.state == CommentFieldValid {
		add(len(comment.restID.value))
	}
	if comment.nodeID.state == CommentFieldValid {
		add(len(comment.nodeID.value))
	}
	if comment.parentRESTID.state == CommentFieldValid {
		add(len(comment.parentRESTID.value))
	}
	if comment.author.state == CommentFieldValid {
		if value, ok := comment.author.value.Value(); ok {
			add(len(value))
		}
	}
	if comment.anchor.originalCommit.state == CommentFieldValid {
		add(len(comment.anchor.originalCommit.value.String()))
	}
	if comment.anchor.commentCommit.state == CommentFieldValid {
		add(len(comment.anchor.commentCommit.value.String()))
	}
	if comment.anchor.path.state == CommentFieldValid {
		add(len(comment.anchor.path.value.String()))
	}
	if comment.anchor.diffHunk.state == CommentFieldValid {
		add(len(comment.anchor.diffHunk.value))
	}
	return total
}
