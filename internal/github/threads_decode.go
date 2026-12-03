package github

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const (
	maxGraphQLDocumentBytes = int(maxResponsePayloadBytes)
	maxGraphQLErrors        = 128
	maxGraphQLPathParts     = 32
	maxGraphQLPathString    = 128
	maxGraphQLPageNodes     = 50
	maxGraphQLJSONTokens    = maxReviewCommentJSONTokens * 8
)

var (
	errGraphQLMalformed = errors.New("malformed GraphQL response")
	errGraphQLWorkLimit = errors.New("GraphQL response work limit reached")
)

type graphqlJSONField struct {
	state ThreadFieldState
	raw   []byte
	seen  bool
}

type graphqlErrorPathPart struct {
	field   string
	index   int
	isIndex bool
}

type graphqlError struct {
	path         [maxGraphQLPathParts]graphqlErrorPathPart
	pathCount    int
	hasPath      bool
	pathValid    bool
	code         string
	codeConflict bool
}

type graphqlErrorsState uint8

const (
	graphqlErrorsAbsent graphqlErrorsState = iota
	graphqlErrorsEmpty
	graphqlErrorsPresent
	graphqlErrorsMalformed
)

type graphqlEnvelope struct {
	dataState   ThreadFieldState
	data        []byte
	errorsState graphqlErrorsState
	errors      [maxGraphQLErrors]graphqlError
	errorCount  int
	accessClass ErrorClass
	tokens      int
}

type graphqlJSONParser struct {
	tokens int
	check  func() error
}

func decodeGraphQLEnvelope(data []byte, check func() error) (graphqlEnvelope, error) {
	var envelope graphqlEnvelope
	if err := checkGraphQLWork(check); err != nil {
		return envelope, err
	}
	if len(data) == 0 || len(data) > maxGraphQLDocumentBytes || !utf8.Valid(data) || !json.Valid(data) {
		return envelope, errGraphQLMalformed
	}
	position := skipJSONWhitespace(data, 0)
	if position >= len(data) || data[position] != '{' {
		return envelope, errGraphQLMalformed
	}
	parser := &graphqlJSONParser{check: check}
	fields, err := parser.object(data, []string{"data", "errors"}, 1)
	if err != nil {
		return envelope, err
	}
	dataField := fields[0]
	envelope.dataState = dataField.state
	envelope.data = dataField.raw
	errorsField := fields[1]
	switch errorsField.state {
	case ThreadFieldMissing:
		envelope.errorsState = graphqlErrorsAbsent
	case ThreadFieldNull, ThreadFieldInvalid:
		envelope.errorsState = graphqlErrorsMalformed
	case ThreadFieldValid:
		parsed, count, parseErr := parser.errorArray(errorsField.raw)
		envelope.errors = parsed
		envelope.errorCount = count
		if parseErr != nil {
			envelope.errorsState = graphqlErrorsMalformed
			envelope.tokens = parser.tokens
			if !errors.Is(parseErr, errGraphQLMalformed) {
				return envelope, parseErr
			}
			break
		}
		if count == 0 {
			envelope.errorsState = graphqlErrorsEmpty
		} else {
			envelope.errorsState = graphqlErrorsPresent
		}
	default:
		envelope.errorsState = graphqlErrorsMalformed
	}
	envelope.tokens = parser.tokens
	if envelope.dataState == ThreadFieldNull {
		envelope.accessClass = graphqlTargetAccessClass(envelope)
	}
	if envelope.dataState == ThreadFieldInvalid {
		return envelope, errGraphQLMalformed
	}
	if envelope.errorsState == graphqlErrorsMalformed {
		return envelope, nil
	}
	return envelope, nil
}

func graphqlTargetAccessClass(envelope graphqlEnvelope) ErrorClass {
	for index := 0; index < envelope.errorCount; index++ {
		failure := envelope.errors[index]
		if failure.codeConflict {
			continue
		}
		if failure.hasPath && (!failure.pathValid || failure.pathCount > 2) {
			continue
		}
		switch failure.code {
		case "FORBIDDEN", "ACCESS_DENIED", "RESOURCE_NOT_ACCESSIBLE":
			return ErrorPermissionDenied
		case "NOT_FOUND", "NOT_FOUND_OR_HIDDEN":
			return ErrorNotFoundOrHidden
		}
	}
	return ""
}

func graphqlOperationAccessClass(envelope graphqlEnvelope, rootPath ...string) ErrorClass {
	if envelope.errorCount == 0 || len(rootPath) == 0 {
		return ""
	}
	for index := 0; index < envelope.errorCount; index++ {
		failure := envelope.errors[index]
		if failure.codeConflict {
			continue
		}
		class := graphqlAccessCodeClass(failure.code)
		if class == "" {
			continue
		}
		if envelope.dataState == ThreadFieldNull && !failure.hasPath {
			return class
		}
		if !failure.pathValid {
			continue
		}
		path := failure.path[:failure.pathCount]
		if len(path) == 0 || len(path) > len(rootPath) {
			continue
		}
		matchesRoot := true
		for pathIndex := range path {
			if path[pathIndex].isIndex || path[pathIndex].field != rootPath[pathIndex] {
				matchesRoot = false
				break
			}
		}
		if matchesRoot {
			return class
		}
	}
	return ""
}

func graphqlAccessCodeClass(code string) ErrorClass {
	switch code {
	case "FORBIDDEN", "ACCESS_DENIED", "RESOURCE_NOT_ACCESSIBLE":
		return ErrorPermissionDenied
	case "NOT_FOUND", "NOT_FOUND_OR_HIDDEN":
		return ErrorNotFoundOrHidden
	default:
		return ""
	}
}

func (parser *graphqlJSONParser) object(data []byte, names []string, depth int) ([]graphqlJSONField, error) {
	if err := checkGraphQLWork(parser.check); err != nil {
		return nil, err
	}
	if depth > maxReviewCommentJSONDepth || len(data) == 0 {
		return nil, errGraphQLMalformed
	}
	fields := make([]graphqlJSONField, len(names))
	for index := range fields {
		fields[index].state = ThreadFieldMissing
	}
	position := skipJSONWhitespace(data, 0)
	if position >= len(data) || data[position] != '{' {
		return nil, errGraphQLMalformed
	}
	position++
	skipWhitespaceInto(data, &position)
	if position < len(data) && data[position] == '}' {
		position++
		if skipJSONWhitespace(data, position) != len(data) {
			return nil, errGraphQLMalformed
		}
		return fields, nil
	}
	for {
		if err := parser.increment(); err != nil {
			return nil, err
		}
		keyStart := position
		if err := parser.string(data, &position); err != nil {
			return nil, err
		}
		keyEnd := position
		var key string
		if err := json.Unmarshal(data[keyStart:keyEnd], &key); err != nil || !utf8.ValidString(key) {
			return nil, errGraphQLMalformed
		}
		fieldIndex, aliased := consumedGraphQLKey(key, names)
		skipWhitespaceInto(data, &position)
		if position >= len(data) || data[position] != ':' {
			return nil, errGraphQLMalformed
		}
		position++
		skipWhitespaceInto(data, &position)
		valueStart := position
		if err := parser.value(data, &position, depth+1); err != nil {
			return nil, err
		}
		if fieldIndex >= 0 {
			field := &fields[fieldIndex]
			if field.seen || aliased {
				field.state = ThreadFieldInvalid
				field.raw = nil
				field.seen = true
			} else {
				field.seen = true
				field.raw = data[valueStart:position]
				if bytes.Equal(bytes.TrimSpace(field.raw), []byte("null")) {
					field.state = ThreadFieldNull
				} else {
					field.state = ThreadFieldValid
				}
			}
		}
		skipWhitespaceInto(data, &position)
		if position >= len(data) {
			return nil, errGraphQLMalformed
		}
		switch data[position] {
		case ',':
			position++
			skipWhitespaceInto(data, &position)
		case '}':
			position++
			if skipJSONWhitespace(data, position) != len(data) {
				return nil, errGraphQLMalformed
			}
			return fields, nil
		default:
			return nil, errGraphQLMalformed
		}
	}
}

func consumedGraphQLKey(key string, names []string) (index int, alias bool) {
	folded := normalizedGraphQLKey(key)
	for candidate, name := range names {
		if folded == normalizedGraphQLKey(name) {
			return candidate, key != name
		}
	}
	return -1, false
}

func normalizedGraphQLKey(value string) string {
	var builder strings.Builder
	for _, character := range value {
		if unicode.Is(unicode.Mn, character) || unicode.Is(unicode.Cf, character) {
			continue
		}
		if character >= 0xff01 && character <= 0xff5e {
			character -= 0xfee0
		}
		if character <= 0x7f {
			if character >= 'A' && character <= 'Z' {
				character += 'a' - 'A'
			}
			builder.WriteByte(byte(character))
			continue
		}
		mapped, ok := graphQLConfusableASCII(character)
		if !ok {
			builder.WriteRune('\ufffd')
			continue
		}
		builder.WriteByte(mapped)
	}
	return builder.String()
}

func graphQLConfusableASCII(character rune) (byte, bool) {
	switch character {
	case 'а', 'А', 'α', 'Α':
		return 'a', true
	case 'в', 'Β', 'β':
		return 'b', true
	case 'с', 'ϲ', 'С':
		return 'c', true
	case 'ԁ', 'д':
		return 'd', true
	case 'е', 'Ε', 'ε', 'Е':
		return 'e', true
	case 'һ', 'Η', 'η':
		return 'h', true
	case 'і', 'Ι', 'ι', 'ӏ':
		return 'i', true
	case 'ј', 'Ј':
		return 'j', true
	case 'к', 'Κ', 'κ', 'К':
		return 'k', true
	case 'м', 'Μ', 'μ':
		return 'm', true
	case 'н', 'Ν':
		return 'n', true
	case 'о', 'Ο', 'ο', 'О':
		return 'o', true
	case 'р', 'Ρ', 'ρ', 'Р':
		return 'p', true
	case 'ѕ', 'Ѕ':
		return 's', true
	case 'т', 'Τ', 'τ', 'Т':
		return 't', true
	case 'υ', 'Υ', 'у', 'У':
		return 'y', true
	case 'ν':
		return 'v', true
	case 'х', 'Χ', 'χ', 'Х':
		return 'x', true
	case 'Ζ', 'ζ':
		return 'z', true
	default:
		return 0, false
	}
}

func (parser *graphqlJSONParser) value(data []byte, position *int, depth int) error {
	if err := checkGraphQLWork(parser.check); err != nil {
		return err
	}
	if depth > maxReviewCommentJSONDepth {
		return errGraphQLWorkLimit
	}
	if err := parser.increment(); err != nil {
		return err
	}
	skipWhitespaceInto(data, position)
	if *position >= len(data) {
		return errGraphQLMalformed
	}
	switch data[*position] {
	case '"':
		return parser.string(data, position)
	case '{':
		*position++
		skipWhitespaceInto(data, position)
		if *position < len(data) && data[*position] == '}' {
			*position++
			return nil
		}
		for {
			if err := parser.increment(); err != nil {
				return err
			}
			if err := parser.string(data, position); err != nil {
				return err
			}
			skipWhitespaceInto(data, position)
			if *position >= len(data) || data[*position] != ':' {
				return errGraphQLMalformed
			}
			*position++
			if err := parser.value(data, position, depth+1); err != nil {
				return err
			}
			skipWhitespaceInto(data, position)
			if *position >= len(data) {
				return errGraphQLMalformed
			}
			if data[*position] == '}' {
				*position++
				return nil
			}
			if data[*position] != ',' {
				return errGraphQLMalformed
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
			if err := parser.value(data, position, depth+1); err != nil {
				return err
			}
			skipWhitespaceInto(data, position)
			if *position >= len(data) {
				return errGraphQLMalformed
			}
			if data[*position] == ']' {
				*position++
				return nil
			}
			if data[*position] != ',' {
				return errGraphQLMalformed
			}
			*position++
			skipWhitespaceInto(data, position)
		}
	default:
		start := *position
		for *position < len(data) && !isJSONValueDelimiter(data[*position]) {
			*position++
			if parser.check != nil && *position-start >= 4096 && (*position-start)%4096 == 0 {
				if err := checkGraphQLWork(parser.check); err != nil {
					return err
				}
			}
		}
		if *position == start {
			return errGraphQLMalformed
		}
		return nil
	}
}

func (parser *graphqlJSONParser) string(data []byte, position *int) error {
	start := *position
	if err := scanReviewJSONString(data, position, parser.check); err != nil {
		if errors.Is(err, errReviewCommentMalformed) {
			return errGraphQLMalformed
		}
		return err
	}
	valid, err := validJSONStringUnicodeEscapesChecked(data[start:*position], parser.check)
	if err != nil {
		return err
	}
	if !valid {
		return errGraphQLMalformed
	}
	return nil
}

func (parser *graphqlJSONParser) increment() error {
	if parser == nil || parser.tokens >= maxGraphQLJSONTokens {
		return errGraphQLWorkLimit
	}
	parser.tokens++
	if parser.tokens%64 == 0 {
		return checkGraphQLWork(parser.check)
	}
	return nil
}

func checkGraphQLWork(check func() error) error {
	if check == nil {
		return nil
	}
	return check()
}

func (parser *graphqlJSONParser) errorArray(data []byte) (result [maxGraphQLErrors]graphqlError, count int, err error) {
	position := skipJSONWhitespace(data, 0)
	if position >= len(data) || data[position] != '[' {
		return result, 0, errGraphQLMalformed
	}
	position++
	skipWhitespaceInto(data, &position)
	if position < len(data) && data[position] == ']' {
		return result, 0, nil
	}
	malformedElement := false
	for {
		if err := checkGraphQLWork(parser.check); err != nil {
			return result, count, err
		}
		if count >= len(result) {
			return result, count, errGraphQLWorkLimit
		}
		start := position
		elementIndex := count
		count++
		if err := parser.value(data, &position, 2); err != nil {
			return result, count, err
		}
		raw := data[start:position]
		decoded, err := parser.errorObject(raw)
		if err != nil {
			if !errors.Is(err, errGraphQLMalformed) {
				return result, count, err
			}
			malformedElement = true
		} else {
			result[elementIndex] = decoded
		}
		skipWhitespaceInto(data, &position)
		if position >= len(data) {
			return result, count, errGraphQLMalformed
		}
		if data[position] == ']' {
			position++
			if skipJSONWhitespace(data, position) != len(data) {
				return result, count, errGraphQLMalformed
			}
			if malformedElement {
				return result, count, errGraphQLMalformed
			}
			return result, count, nil
		}
		if data[position] != ',' {
			return result, count, errGraphQLMalformed
		}
		position++
		skipWhitespaceInto(data, &position)
	}
}

func (parser *graphqlJSONParser) errorObject(data []byte) (graphqlError, error) {
	fields, err := parser.object(data, []string{"path", "extensions", "type"}, 2)
	if err != nil {
		return graphqlError{}, err
	}
	var result graphqlError
	result.hasPath = fields[0].state != ThreadFieldMissing
	typeCode := ""
	if fields[2].state == ThreadFieldValid {
		value, state := decodeGraphQLString(fields[2], 64, false)
		if state == ThreadFieldValid {
			typeCode = value
		}
	}
	extensionCode := ""
	if fields[1].state == ThreadFieldValid {
		extension, parseErr := parser.object(fields[1].raw, []string{"code"}, 3)
		if parseErr != nil {
			return graphqlError{}, parseErr
		}
		if extension[0].state == ThreadFieldValid {
			value, state := decodeGraphQLString(extension[0], 64, false)
			if state == ThreadFieldValid {
				extensionCode = value
			}
		}
	}
	if typeCode != "" && extensionCode != "" && typeCode != extensionCode {
		result.codeConflict = true
	} else if extensionCode != "" {
		result.code = extensionCode
	} else {
		result.code = typeCode
	}
	if fields[0].state == ThreadFieldValid {
		path, valid, pathErr := parser.path(fields[0].raw)
		if pathErr != nil {
			return graphqlError{}, pathErr
		}
		if valid {
			copy(result.path[:], path)
			result.pathCount = len(path)
			result.pathValid = true
		}
	}
	return result, nil
}

func (parser *graphqlJSONParser) path(data []byte) ([]graphqlErrorPathPart, bool, error) {
	position := skipJSONWhitespace(data, 0)
	if position >= len(data) || data[position] != '[' {
		return nil, false, nil
	}
	position++
	skipWhitespaceInto(data, &position)
	parts := make([]graphqlErrorPathPart, 0, 8)
	if position < len(data) && data[position] == ']' {
		return nil, false, nil
	}
	for {
		if len(parts) >= maxGraphQLPathParts {
			return nil, false, nil
		}
		start := position
		if err := parser.value(data, &position, 3); err != nil {
			if errors.Is(err, errGraphQLMalformed) {
				return nil, false, nil
			}
			return nil, false, err
		}
		raw := bytes.TrimSpace(data[start:position])
		if len(raw) > 0 && raw[0] == '"' {
			value, valid := decodeGraphQLString(graphqlJSONField{state: ThreadFieldValid, raw: raw}, maxGraphQLPathString, true)
			if valid != ThreadFieldValid {
				return nil, false, nil
			}
			parts = append(parts, graphqlErrorPathPart{field: value})
		} else {
			index, valid := parseGraphQLPathIndex(raw)
			if !valid {
				return nil, false, nil
			}
			parts = append(parts, graphqlErrorPathPart{index: index, isIndex: true})
		}
		skipWhitespaceInto(data, &position)
		if position >= len(data) {
			return nil, false, nil
		}
		if data[position] == ']' {
			position++
			return parts, skipJSONWhitespace(data, position) == len(data), nil
		}
		if data[position] != ',' {
			return nil, false, nil
		}
		position++
		skipWhitespaceInto(data, &position)
	}
}

func parseGraphQLPathIndex(raw []byte) (int, bool) {
	if len(raw) == 0 || len(raw) > 10 || (len(raw) > 1 && raw[0] == '0') {
		return 0, false
	}
	for _, value := range raw {
		if value < '0' || value > '9' {
			return 0, false
		}
	}
	parsed, err := strconv.ParseUint(string(raw), 10, 31)
	if err != nil || parsed > uint64(math.MaxInt) {
		return 0, false
	}
	return int(parsed), true
}

func decodeGraphQLString(field graphqlJSONField, maximum int, allowEmpty bool) (string, ThreadFieldState) {
	if field.state != ThreadFieldValid {
		return "", field.state
	}
	if maximum < 1 || len(field.raw) > maximum*6+2 {
		return "", ThreadFieldLimited
	}
	var value string
	if json.Unmarshal(field.raw, &value) != nil || !utf8.ValidString(value) || (!allowEmpty && value == "") || len(value) > maximum {
		return "", ThreadFieldInvalid
	}
	return value, ThreadFieldValid
}

func decodeGraphQLBool(field graphqlJSONField) ThreadField[bool] {
	if field.state != ThreadFieldValid {
		return ThreadField[bool]{state: field.state}
	}
	switch string(bytes.TrimSpace(field.raw)) {
	case "true":
		return ThreadField[bool]{state: ThreadFieldValid, value: true}
	case "false":
		return ThreadField[bool]{state: ThreadFieldValid, value: false}
	default:
		return ThreadField[bool]{state: ThreadFieldInvalid}
	}
}

func decodeGraphQLOpaqueString(field graphqlJSONField, maximum int) ThreadField[string] {
	value, state := decodeGraphQLString(field, maximum, false)
	if state != ThreadFieldValid {
		return ThreadField[string]{state: state}
	}
	if !validOpaqueValue(value, maximum, false) {
		return ThreadField[string]{state: ThreadFieldInvalid}
	}
	return ThreadField[string]{state: ThreadFieldValid, value: value}
}

func decodeGraphQLLine(field graphqlJSONField) ThreadField[int64] {
	if field.state != ThreadFieldValid {
		return ThreadField[int64]{state: field.state}
	}
	raw := bytes.TrimSpace(field.raw)
	if len(raw) == 0 || len(raw) > 10 || (len(raw) > 1 && raw[0] == '0') {
		return ThreadField[int64]{state: ThreadFieldInvalid}
	}
	for _, value := range raw {
		if value < '0' || value > '9' {
			return ThreadField[int64]{state: ThreadFieldInvalid}
		}
	}
	parsed, err := strconv.ParseInt(string(raw), 10, 32)
	if err != nil || parsed < 1 {
		return ThreadField[int64]{state: ThreadFieldInvalid}
	}
	return ThreadField[int64]{state: ThreadFieldValid, value: parsed}
}

func decodeGraphQLDatabaseID(field graphqlJSONField) ThreadField[string] {
	if field.state != ThreadFieldValid {
		return ThreadField[string]{state: field.state}
	}
	raw := bytes.TrimSpace(field.raw)
	if len(raw) == 0 || len(raw) > 20 || (len(raw) > 1 && raw[0] == '0') {
		return ThreadField[string]{state: ThreadFieldInvalid}
	}
	for _, value := range raw {
		if value < '0' || value > '9' {
			return ThreadField[string]{state: ThreadFieldInvalid}
		}
	}
	parsed, err := strconv.ParseUint(string(raw), 10, 64)
	if err != nil || parsed == 0 {
		return ThreadField[string]{state: ThreadFieldInvalid}
	}
	return ThreadField[string]{state: ThreadFieldValid, value: strconv.FormatUint(parsed, 10)}
}

func decodeGraphQLSHA(field graphqlJSONField) ThreadField[domain.SHA] {
	value, state := decodeGraphQLString(field, 40, false)
	if state != ThreadFieldValid {
		return ThreadField[domain.SHA]{state: state}
	}
	sha, err := domain.ParseSHA(value)
	if err != nil {
		return ThreadField[domain.SHA]{state: ThreadFieldInvalid}
	}
	return ThreadField[domain.SHA]{state: ThreadFieldValid, value: sha}
}

func decodeGraphQLPath(field graphqlJSONField) ThreadField[domain.RepoPath] {
	value, state := decodeGraphQLString(field, maxRouteURLBytes, false)
	if state != ThreadFieldValid {
		return ThreadField[domain.RepoPath]{state: state}
	}
	path, err := domain.NewRepoPath(value)
	if err != nil {
		return ThreadField[domain.RepoPath]{state: ThreadFieldInvalid}
	}
	return ThreadField[domain.RepoPath]{state: ThreadFieldValid, value: path}
}

func decodeGraphQLEnum(field graphqlJSONField, maximum int, allowed ...string) ThreadField[string] {
	value, state := decodeGraphQLString(field, maximum, false)
	if state != ThreadFieldValid {
		return ThreadField[string]{state: state}
	}
	for _, option := range allowed {
		if value == option {
			return ThreadField[string]{state: ThreadFieldValid, value: value}
		}
	}
	return ThreadField[string]{state: ThreadFieldUnsupported, value: value}
}

type decodedThreadCommentConnection struct {
	nodes             []ReviewThreadCommentObservation
	nodesState        ThreadFieldState
	hasNext           ThreadField[bool]
	endCursor         ThreadField[string]
	rawCount          int64
	admittedCount     int64
	normalizedCount   int64
	overflowWitnesses int64
	admissionRefusals int64
	crossedLimit      bool
	enumerationError  bool
	connectionUsable  bool
}

type decodedThreadNode struct {
	observation  ReviewThreadObservation
	comments     decodedThreadCommentConnection
	admitted     bool
	normalized   bool
	usable       bool
	invalid      bool
	weakIdentity bool
	rawIndex     int
}

type decodedOuterThreadPage struct {
	prObservation            ThreadPRObservation
	threads                  []decodedThreadNode
	nodesState               ThreadFieldState
	hasNext                  ThreadField[bool]
	endCursor                ThreadField[string]
	rawCount                 int64
	admittedThreadCount      int64
	normalizedThreadCount    int64
	usableThreadCount        int64
	threadOverflowWitnesses  int64
	threadAdmissionRefusals  int64
	rawCommentCount          int64
	admittedCommentCount     int64
	normalizedCommentCount   int64
	commentOverflowWitnesses int64
	commentAdmissionRefusals int64
	crossedLimit             bool
	commentLimitCrossed      bool
	connectionUsable         bool
	traversalError           bool
	localizedErrors          bool
}

type decodedNestedThreadPage struct {
	nodeID          ThreadField[string]
	thread          ReviewThreadObservation
	comments        decodedThreadCommentConnection
	nodeUsable      bool
	traversalError  bool
	localizedErrors bool
}

func decodeOuterThreadPage(envelope graphqlEnvelope, page int, remainingThreads, remainingComments int64,
	check func() error) (decodedOuterThreadPage, error) {
	localRemaining := remainingComments
	return decodeOuterThreadPageWithAdmissions(envelope, page, remainingThreads, ports.NewReviewThreadAdmission(),
		func() bool {
			if localRemaining <= 0 {
				return false
			}
			localRemaining--
			return true
		}, check)
}

func decodeOuterThreadPageWithAdmission(envelope graphqlEnvelope, page int, remainingThreads int64,
	admission ports.ReviewCommentAdmission, check func() error) (decodedOuterThreadPage, error) {
	if admission == nil {
		return decodedOuterThreadPage{}, errGraphQLMalformed
	}
	return decodeOuterThreadPageWithAdmissions(envelope, page, remainingThreads, ports.NewReviewThreadAdmission(),
		func() bool { return admission.Admit() == ports.ReviewCommentAdmissionAdmitted }, check)
}

func decodeOuterThreadPageWithAdmitter(envelope graphqlEnvelope, page int, remainingThreads int64,
	admit func() bool, check func() error) (decodedOuterThreadPage, error) {
	return decodeOuterThreadPageWithAdmissions(envelope, page, remainingThreads, ports.NewReviewThreadAdmission(),
		func() bool { return admit != nil && admit() }, check)
}

func decodeOuterThreadPageWithAdmissions(envelope graphqlEnvelope, page int, remainingThreads int64,
	threadAdmission ports.ReviewThreadAdmission, admit func() bool, check func() error,
) (decodedOuterThreadPage, error) {
	result := decodedOuterThreadPage{nodesState: ThreadFieldMissing}
	if envelope.dataState != ThreadFieldValid || threadAdmission == nil || admit == nil {
		return result, errGraphQLMalformed
	}
	parser := &graphqlJSONParser{tokens: envelope.tokens, check: check}
	data, err := parser.object(envelope.data, []string{"repository"}, 1)
	if err != nil {
		return result, err
	}
	if data[0].state != ThreadFieldValid {
		return result, nil
	}
	repository, err := parser.object(data[0].raw, []string{"pullRequest"}, 2)
	if err != nil {
		return result, err
	}
	if repository[0].state != ThreadFieldValid {
		return result, nil
	}
	pullRequest, err := parser.object(repository[0].raw, []string{"id", "headRefOid", "reviewThreads"}, 3)
	if err != nil {
		return result, err
	}
	result.prObservation = ThreadPRObservation{page: page,
		nodeID:  decodeGraphQLOpaqueString(pullRequest[0], maxGraphQLThreadIDBytes),
		headSHA: decodeGraphQLSHA(pullRequest[1])}
	if pullRequest[2].state != ThreadFieldValid {
		result.nodesState = pullRequest[2].state
		return result, nil
	}
	connection, err := parser.object(pullRequest[2].raw, []string{"nodes", "pageInfo"}, 4)
	if err != nil {
		return result, err
	}
	result.nodesState = connection[0].state
	if connection[0].state == ThreadFieldValid {
		allowance := minGraphQLAllowance(remainingThreads, maxGraphQLPageNodes)
		result.connectionUsable = true
		result.threads, result.rawCount, result.admittedThreadCount, result.normalizedThreadCount,
			result.usableThreadCount, result.threadOverflowWitnesses, result.threadAdmissionRefusals,
			result.crossedLimit, err = parser.threadArray(connection[0].raw, allowance, threadAdmission, admit)
		for _, thread := range result.threads {
			result.rawCommentCount = saturatingAddInt64(result.rawCommentCount, thread.comments.rawCount)
			result.admittedCommentCount = saturatingAddInt64(result.admittedCommentCount, thread.comments.admittedCount)
			result.normalizedCommentCount = saturatingAddInt64(result.normalizedCommentCount, thread.comments.normalizedCount)
			result.commentOverflowWitnesses = saturatingAddInt64(result.commentOverflowWitnesses,
				thread.comments.overflowWitnesses)
			result.commentAdmissionRefusals = saturatingAddInt64(result.commentAdmissionRefusals,
				thread.comments.admissionRefusals)
			if thread.comments.crossedLimit {
				result.commentLimitCrossed = true
			}
		}
		if err != nil {
			return result, err
		}
	}
	result.hasNext, result.endCursor, err = parser.pageInfo(connection[1], 5)
	if err != nil {
		return result, err
	}
	return result, nil
}

func decodeNestedThreadPage(envelope graphqlEnvelope, remainingComments int64, check func() error) (decodedNestedThreadPage, error) {
	localRemaining := remainingComments
	return decodeNestedThreadPageWithAdmitter(envelope, func() bool {
		if localRemaining <= 0 {
			return false
		}
		localRemaining--
		return true
	}, check)
}

func decodeNestedThreadPageWithAdmission(envelope graphqlEnvelope, admission ports.ReviewCommentAdmission,
	check func() error) (decodedNestedThreadPage, error) {
	if admission == nil {
		return decodedNestedThreadPage{}, errGraphQLMalformed
	}
	return decodeNestedThreadPageWithAdmitter(envelope,
		func() bool { return admission.Admit() == ports.ReviewCommentAdmissionAdmitted }, check)
}

func decodeNestedThreadPageWithAdmitter(envelope graphqlEnvelope, admit func() bool,
	check func() error) (decodedNestedThreadPage, error) {
	result := decodedNestedThreadPage{}
	if envelope.dataState != ThreadFieldValid {
		return result, errGraphQLMalformed
	}
	parser := &graphqlJSONParser{tokens: envelope.tokens, check: check}
	data, err := parser.object(envelope.data, []string{"node"}, 1)
	if err != nil {
		return result, err
	}
	if data[0].state != ThreadFieldValid {
		result.nodeID = ThreadField[string]{state: data[0].state}
		return result, nil
	}
	fields, err := parser.object(data[0].raw, []string{"id", "isResolved", "isOutdated", "path", "subjectType", "diffSide", "startDiffSide", "originalLine", "originalStartLine", "comments"}, 2)
	if err != nil {
		return result, err
	}
	result.nodeID = decodeGraphQLOpaqueString(fields[0], maxGraphQLThreadIDBytes)
	result.thread = decodeThreadObservation(fields[0:9])
	result.nodeUsable = result.nodeID.state == ThreadFieldValid
	result.comments, err = parser.commentConnection(fields[9], maxGraphQLPageNodes, admit, 3)
	if err != nil {
		return result, err
	}
	return result, nil
}

func minGraphQLAllowance(remaining int64, pageMaximum int) int64 {
	if remaining < 0 {
		return 0
	}
	if remaining < int64(pageMaximum) {
		return remaining
	}
	return int64(pageMaximum)
}

func (parser *graphqlJSONParser) threadArray(data []byte, allowance int64,
	threadAdmission ports.ReviewThreadAdmission, admit func() bool,
) ([]decodedThreadNode, int64, int64, int64, int64, int64, int64, bool, error) {
	position := skipJSONWhitespace(data, 0)
	if position >= len(data) || data[position] != '[' || threadAdmission == nil || admit == nil {
		return nil, 0, 0, 0, 0, 0, 0, false, errGraphQLMalformed
	}
	position++
	skipWhitespaceInto(data, &position)
	result := make([]decodedThreadNode, 0, minInt(int(allowance), maxGraphQLPageNodes))
	if position < len(data) && data[position] == ']' {
		return result, 0, 0, 0, 0, 0, 0, false, nil
	}
	var rawCount, admittedCount, normalizedCount, usableCount int64
	var overflowWitnesses, admissionRefusals int64
	commentProbeUsed := false
	for {
		if err := checkGraphQLWork(parser.check); err != nil {
			return result, rawCount, admittedCount, normalizedCount, usableCount,
				overflowWitnesses, admissionRefusals, false, err
		}
		start := position
		if err := parser.value(data, &position, 5); err != nil {
			return result, rawCount, admittedCount, normalizedCount, usableCount,
				overflowWitnesses, admissionRefusals, false, err
		}
		rawCount = saturatingAddInt64(rawCount, 1)
		if admittedCount >= allowance {
			overflowWitnesses = 1
			if threadAdmission.Remaining() == 0 &&
				threadAdmission.Admit() == ports.ReviewThreadAdmissionRefused {
				admissionRefusals = 1
			}
			return result, rawCount, admittedCount, normalizedCount, usableCount,
				overflowWitnesses, admissionRefusals, true, nil
		}
		if threadAdmission.Admit() != ports.ReviewThreadAdmissionAdmitted {
			overflowWitnesses = 1
			admissionRefusals = 1
			return result, rawCount, admittedCount, normalizedCount, usableCount,
				overflowWitnesses, admissionRefusals, true, nil
		}
		admittedCount = saturatingAddInt64(admittedCount, 1)
		rawIndex := int(rawCount - 1)
		node, err := parser.threadNode(data[start:position], rawIndex, admit, !commentProbeUsed)
		node.admitted = true
		if node.normalized {
			normalizedCount = saturatingAddInt64(normalizedCount, 1)
		}
		if node.usable {
			usableCount = saturatingAddInt64(usableCount, 1)
		}
		result = append(result, node)
		if err != nil {
			return result, rawCount, admittedCount, normalizedCount, usableCount,
				overflowWitnesses, admissionRefusals, false, err
		}
		if node.comments.crossedLimit {
			commentProbeUsed = true
		}
		skipWhitespaceInto(data, &position)
		if position >= len(data) {
			return result, rawCount, admittedCount, normalizedCount, usableCount,
				overflowWitnesses, admissionRefusals, false, errGraphQLMalformed
		}
		if data[position] == ']' {
			position++
			if skipJSONWhitespace(data, position) != len(data) {
				return result, rawCount, admittedCount, normalizedCount, usableCount,
					overflowWitnesses, admissionRefusals, false, errGraphQLMalformed
			}
			return result, rawCount, admittedCount, normalizedCount, usableCount,
				overflowWitnesses, admissionRefusals, false, nil
		}
		if data[position] != ',' {
			return result, rawCount, admittedCount, normalizedCount, usableCount,
				overflowWitnesses, admissionRefusals, false, errGraphQLMalformed
		}
		position++
		skipWhitespaceInto(data, &position)
	}
}

func (parser *graphqlJSONParser) threadNode(data []byte, rawIndex int, admit func() bool, decodeComments bool) (decodedThreadNode, error) {
	node := decodedThreadNode{rawIndex: rawIndex}
	fields, err := parser.object(data, []string{"id", "isResolved", "isOutdated", "path", "subjectType", "diffSide", "startDiffSide", "originalLine", "originalStartLine", "comments"}, 6)
	if err != nil {
		if errors.Is(err, errGraphQLMalformed) {
			node.observation = invalidThreadObservation()
			node.comments.nodesState = ThreadFieldInvalid
			node.normalized = true
			node.invalid = true
			return node, nil
		}
		return node, err
	}
	node.observation = decodeThreadObservation(fields[:9])
	node.normalized = true
	node.usable = node.observation.nodeID.state == ThreadFieldValid
	node.invalid = hasInvalidThreadField(node.observation)
	node.weakIdentity = !node.usable
	if !decodeComments {
		node.comments = decodedThreadCommentConnection{nodesState: ThreadFieldLimited,
			hasNext: ThreadField[bool]{state: ThreadFieldLimited}, endCursor: ThreadField[string]{state: ThreadFieldLimited}}
		return node, nil
	}
	node.comments, err = parser.commentConnection(fields[9], maxGraphQLPageNodes, admit, 7)
	if err != nil {
		return node, err
	}
	return node, nil
}

func decodeThreadObservation(fields []graphqlJSONField) ReviewThreadObservation {
	if len(fields) < 9 {
		return invalidThreadObservation()
	}
	return ReviewThreadObservation{
		nodeID:            decodeGraphQLOpaqueString(fields[0], maxGraphQLThreadIDBytes),
		resolved:          decodeGraphQLBool(fields[1]),
		outdated:          decodeGraphQLBool(fields[2]),
		path:              decodeGraphQLPath(fields[3]),
		subjectType:       decodeGraphQLEnum(fields[4], 64, "LINE", "FILE"),
		diffSide:          decodeGraphQLEnum(fields[5], 32, "RIGHT", "LEFT"),
		startDiffSide:     decodeGraphQLEnum(fields[6], 32, "RIGHT", "LEFT"),
		originalLine:      decodeGraphQLLine(fields[7]),
		originalStartLine: decodeGraphQLLine(fields[8]),
	}
}

func invalidThreadObservation() ReviewThreadObservation {
	return ReviewThreadObservation{
		nodeID:            ThreadField[string]{state: ThreadFieldInvalid},
		resolved:          ThreadField[bool]{state: ThreadFieldInvalid},
		outdated:          ThreadField[bool]{state: ThreadFieldInvalid},
		path:              ThreadField[domain.RepoPath]{state: ThreadFieldInvalid},
		subjectType:       ThreadField[string]{state: ThreadFieldInvalid},
		diffSide:          ThreadField[string]{state: ThreadFieldInvalid},
		startDiffSide:     ThreadField[string]{state: ThreadFieldInvalid},
		originalLine:      ThreadField[int64]{state: ThreadFieldInvalid},
		originalStartLine: ThreadField[int64]{state: ThreadFieldInvalid},
	}
}

func hasInvalidThreadField(thread ReviewThreadObservation) bool {
	return thread.nodeID.state == ThreadFieldInvalid || thread.resolved.state == ThreadFieldInvalid ||
		thread.outdated.state == ThreadFieldInvalid || thread.path.state == ThreadFieldInvalid ||
		thread.subjectType.state == ThreadFieldInvalid || thread.diffSide.state == ThreadFieldInvalid ||
		thread.startDiffSide.state == ThreadFieldInvalid || thread.originalLine.state == ThreadFieldInvalid ||
		thread.originalStartLine.state == ThreadFieldInvalid
}

func hasMissingThreadField(thread ReviewThreadObservation) bool {
	fields := []ThreadFieldState{thread.nodeID.state, thread.resolved.state, thread.outdated.state, thread.path.state,
		thread.subjectType.state, thread.diffSide.state, thread.startDiffSide.state, thread.originalLine.state,
		thread.originalStartLine.state}
	for _, state := range fields {
		if state == ThreadFieldMissing {
			return true
		}
	}
	return false
}

func (parser *graphqlJSONParser) commentConnection(field graphqlJSONField, allowance int64, admit func() bool,
	depth int) (decodedThreadCommentConnection, error) {
	result := decodedThreadCommentConnection{nodesState: field.state}
	if field.state != ThreadFieldValid {
		return result, nil
	}
	connection, err := parser.object(field.raw, []string{"nodes", "pageInfo"}, depth)
	if err != nil {
		return result, err
	}
	result.nodesState = connection[0].state
	if connection[0].state == ThreadFieldValid {
		result.nodes, result.rawCount, result.admittedCount, result.normalizedCount,
			result.overflowWitnesses, result.admissionRefusals, result.crossedLimit,
			err = parser.commentArray(connection[0].raw, allowance, admit)
		if err != nil {
			return result, err
		}
		result.connectionUsable = true
	}
	result.hasNext, result.endCursor, err = parser.pageInfo(connection[1], depth+1)
	if err != nil {
		return result, err
	}
	return result, nil
}

func (parser *graphqlJSONParser) commentArray(data []byte, allowance int64, admit func() bool) (
	[]ReviewThreadCommentObservation, int64, int64, int64, int64, int64, bool, error) {
	position := skipJSONWhitespace(data, 0)
	if position >= len(data) || data[position] != '[' {
		return nil, 0, 0, 0, 0, 0, false, errGraphQLMalformed
	}
	position++
	skipWhitespaceInto(data, &position)
	result := make([]ReviewThreadCommentObservation, 0, minInt(int(allowance), maxGraphQLPageNodes))
	if position < len(data) && data[position] == ']' {
		return result, 0, 0, 0, 0, 0, false, nil
	}
	var count, admitted, normalized, overflowWitnesses, refusals int64
	for {
		if err := checkGraphQLWork(parser.check); err != nil {
			return result, count, admitted, normalized, overflowWitnesses, refusals, false, err
		}
		if count >= allowance {
			overflowWitnesses++
			return result, count + 1, admitted, normalized, overflowWitnesses, refusals, true, nil
		}
		count++
		if admit == nil || !admit() {
			overflowWitnesses++
			refusals++
			return result, count, admitted, normalized, overflowWitnesses, refusals, true, nil
		}
		admitted++
		if err := checkGraphQLWork(parser.check); err != nil {
			return result, count, admitted, normalized, overflowWitnesses, refusals, false, err
		}
		start := position
		if err := parser.value(data, &position, 8); err != nil {
			return result, count, admitted, normalized, overflowWitnesses, refusals, false, err
		}
		comment, err := parser.commentNode(data[start:position])
		if err != nil {
			return result, count, admitted, normalized, overflowWitnesses, refusals, false, err
		}
		result = append(result, comment)
		normalized++
		skipWhitespaceInto(data, &position)
		if position >= len(data) {
			return result, count, admitted, normalized, overflowWitnesses, refusals, false, errGraphQLMalformed
		}
		if data[position] == ']' {
			position++
			if skipJSONWhitespace(data, position) != len(data) {
				return result, count, admitted, normalized, overflowWitnesses, refusals, false, errGraphQLMalformed
			}
			return result, count, admitted, normalized, overflowWitnesses, refusals, false, nil
		}
		if data[position] != ',' {
			return result, count, admitted, normalized, overflowWitnesses, refusals, false, errGraphQLMalformed
		}
		position++
		skipWhitespaceInto(data, &position)
	}
}

func (parser *graphqlJSONParser) commentNode(data []byte) (ReviewThreadCommentObservation, error) {
	fields, err := parser.object(data, []string{"id", "databaseId", "author", "createdAt", "replyTo"}, 9)
	if err != nil {
		if errors.Is(err, errGraphQLMalformed) {
			return ReviewThreadCommentObservation{
				nodeID:        ThreadField[string]{state: ThreadFieldInvalid},
				databaseID:    ThreadField[string]{state: ThreadFieldInvalid},
				authorLogin:   ThreadField[ports.AuthorLogin]{state: ThreadFieldInvalid},
				createdAt:     ThreadField[time.Time]{state: ThreadFieldInvalid},
				replyToNodeID: ThreadField[string]{state: ThreadFieldInvalid},
			}, nil
		}
		return ReviewThreadCommentObservation{}, err
	}
	authorLogin, err := parser.authorLogin(fields[2])
	if err != nil {
		return ReviewThreadCommentObservation{}, err
	}
	replyTo, err := parser.replyTo(fields[4])
	if err != nil {
		return ReviewThreadCommentObservation{}, err
	}
	return ReviewThreadCommentObservation{
		nodeID:        decodeGraphQLOpaqueString(fields[0], maxReviewCommentNodeIDBytes),
		databaseID:    decodeGraphQLDatabaseID(fields[1]),
		authorLogin:   authorLogin,
		createdAt:     decodeGraphQLTimestamp(fields[3]),
		replyToNodeID: replyTo,
	}, nil
}

func (parser *graphqlJSONParser) authorLogin(field graphqlJSONField) (ThreadField[ports.AuthorLogin], error) {
	if field.state != ThreadFieldValid {
		return ThreadField[ports.AuthorLogin]{state: field.state}, nil
	}
	fields, err := parser.object(field.raw, []string{"login"}, 10)
	if err != nil {
		if errors.Is(err, errGraphQLMalformed) {
			return ThreadField[ports.AuthorLogin]{state: ThreadFieldInvalid}, nil
		}
		return ThreadField[ports.AuthorLogin]{state: ThreadFieldInvalid}, err
	}
	value, state := decodeGraphQLString(fields[0], maxReviewCommentAuthorBytes, false)
	if state != ThreadFieldValid {
		return ThreadField[ports.AuthorLogin]{state: state}, nil
	}
	login, err := ports.NewAuthorLogin(value)
	if err != nil {
		return ThreadField[ports.AuthorLogin]{state: ThreadFieldInvalid}, nil
	}
	return ThreadField[ports.AuthorLogin]{state: ThreadFieldValid, value: login}, nil
}

func (parser *graphqlJSONParser) replyTo(field graphqlJSONField) (ThreadField[string], error) {
	if field.state == ThreadFieldNull {
		return ThreadField[string]{state: ThreadFieldNull}, nil
	}
	if field.state != ThreadFieldValid {
		return ThreadField[string]{state: field.state}, nil
	}
	fields, err := parser.object(field.raw, []string{"id"}, 10)
	if err != nil {
		if errors.Is(err, errGraphQLMalformed) {
			return ThreadField[string]{state: ThreadFieldInvalid}, nil
		}
		return ThreadField[string]{state: ThreadFieldInvalid}, err
	}
	if fields[0].state == ThreadFieldNull {
		return ThreadField[string]{state: ThreadFieldInvalid}, nil
	}
	return decodeGraphQLOpaqueString(fields[0], maxReviewCommentNodeIDBytes), nil
}

func (parser *graphqlJSONParser) pageInfo(field graphqlJSONField, depth int) (ThreadField[bool], ThreadField[string], error) {
	if field.state != ThreadFieldValid {
		return ThreadField[bool]{state: field.state}, ThreadField[string]{state: field.state}, nil
	}
	fields, err := parser.object(field.raw, []string{"hasNextPage", "endCursor"}, depth)
	if err != nil {
		return ThreadField[bool]{}, ThreadField[string]{}, err
	}
	hasNext := decodeGraphQLBool(fields[0])
	cursor := decodeGraphQLOpaqueString(fields[1], maxGraphQLCursorBytes)
	return hasNext, cursor, nil
}

func minInt(value, maximum int) int {
	if value < 0 {
		return 0
	}
	if value < maximum {
		return value
	}
	return maximum
}

func validateOuterGraphQLErrorPaths(page *decodedOuterThreadPage, envelope graphqlEnvelope) bool {
	if page == nil {
		return false
	}
	for errorIndex := 0; errorIndex < envelope.errorCount; errorIndex++ {
		failure := envelope.errors[errorIndex]
		if !failure.pathValid || !validOuterGraphQLPath(failure, page) {
			return false
		}
	}
	return true
}

func validateNestedGraphQLErrorPaths(page *decodedNestedThreadPage, envelope graphqlEnvelope) bool {
	if page == nil {
		return false
	}
	for errorIndex := 0; errorIndex < envelope.errorCount; errorIndex++ {
		failure := envelope.errors[errorIndex]
		if !failure.pathValid || !validNestedGraphQLPath(failure, page) {
			return false
		}
	}
	return true
}

func validOuterGraphQLPath(failure graphqlError, page *decodedOuterThreadPage) bool {
	path := failure.path[:failure.pathCount]
	if len(path) == 1 && pathField(path, 0, "repository") {
		return true
	}
	if len(path) == 2 && pathField(path, 0, "repository") && pathField(path, 1, "pullRequest") {
		return true
	}
	if len(path) < 3 || !pathField(path, 0, "repository") || !pathField(path, 1, "pullRequest") {
		return false
	}
	if len(path) == 3 && (pathField(path, 2, "id") || pathField(path, 2, "headRefOid") || pathField(path, 2, "reviewThreads")) {
		return true
	}
	if !pathField(path, 2, "reviewThreads") {
		return false
	}
	if len(path) == 4 && (pathField(path, 3, "nodes") || pathField(path, 3, "pageInfo")) {
		return true
	}
	if len(path) == 5 && pathField(path, 3, "pageInfo") && (pathField(path, 4, "hasNextPage") || pathField(path, 4, "endCursor")) {
		return true
	}
	if !pathField(path, 3, "nodes") || len(path) < 5 || !pathIndexIn(path, 4, len(page.threads)) {
		return false
	}
	thread := page.threads[path[4].index]
	if len(path) == 5 {
		return true
	}
	if len(path) == 6 {
		switch path[5].field {
		case "id", "isResolved", "isOutdated", "path", "subjectType", "diffSide", "startDiffSide", "originalLine", "originalStartLine", "comments":
			return !path[5].isIndex
		default:
			return false
		}
	}
	if pathField(path, 5, "comments") {
		if len(path) == 7 && (pathField(path, 6, "nodes") || pathField(path, 6, "pageInfo")) {
			return true
		}
		if len(path) == 8 && pathField(path, 6, "pageInfo") && (pathField(path, 7, "hasNextPage") || pathField(path, 7, "endCursor")) {
			return true
		}
		if len(path) < 8 || !pathField(path, 6, "nodes") || !pathIndexIn(path, 7, len(thread.comments.nodes)) {
			return false
		}
		if len(path) == 8 {
			return true
		}
		if len(path) == 9 {
			switch path[8].field {
			case "id", "databaseId", "author", "createdAt", "replyTo":
				return !path[8].isIndex
			default:
				return false
			}
		}
		if len(path) == 10 && ((pathField(path, 8, "author") && pathField(path, 9, "login")) ||
			(pathField(path, 8, "replyTo") && pathField(path, 9, "id"))) {
			return true
		}
		return false
	}
	return false
}

func validNestedGraphQLPath(failure graphqlError, page *decodedNestedThreadPage) bool {
	path := failure.path[:failure.pathCount]
	if len(path) == 1 && pathField(path, 0, "node") {
		return true
	}
	if len(path) < 2 || !pathField(path, 0, "node") {
		return false
	}
	if len(path) == 2 {
		switch path[1].field {
		case "id", "isResolved", "isOutdated", "path", "subjectType", "diffSide", "startDiffSide", "originalLine", "originalStartLine", "comments":
			return !path[1].isIndex
		default:
			return false
		}
	}
	if !pathField(path, 1, "comments") {
		return false
	}
	if len(path) == 3 && (pathField(path, 2, "nodes") || pathField(path, 2, "pageInfo")) {
		return true
	}
	if len(path) == 4 && pathField(path, 2, "pageInfo") && (pathField(path, 3, "hasNextPage") || pathField(path, 3, "endCursor")) {
		return true
	}
	if len(path) < 4 || !pathField(path, 2, "nodes") || !pathIndexIn(path, 3, len(page.comments.nodes)) {
		return false
	}
	if len(path) == 4 {
		return true
	}
	if len(path) == 5 {
		switch path[4].field {
		case "id", "databaseId", "author", "createdAt", "replyTo":
			return !path[4].isIndex
		default:
			return false
		}
	}
	if len(path) == 6 && ((pathField(path, 4, "author") && pathField(path, 5, "login")) ||
		(pathField(path, 4, "replyTo") && pathField(path, 5, "id"))) {
		return true
	}
	return false
}

func pathField(path []graphqlErrorPathPart, index int, value string) bool {
	return index >= 0 && index < len(path) && !path[index].isIndex && path[index].field == value
}

func pathIndexIn(path []graphqlErrorPathPart, index, count int) bool {
	return index >= 0 && index < len(path) && path[index].isIndex && path[index].index >= 0 && path[index].index < count
}

func applyOuterGraphQLErrors(page *decodedOuterThreadPage, envelope graphqlEnvelope) bool {
	if page == nil || !validateOuterGraphQLErrorPaths(page, envelope) {
		return false
	}
	if envelope.errorCount == 0 {
		return true
	}
	page.localizedErrors = true
	for errorIndex := 0; errorIndex < envelope.errorCount; errorIndex++ {
		failure := envelope.errors[errorIndex]
		path := failure.path[:failure.pathCount]
		if errorAffectsPath(failure, "repository", "pullRequest", "id") {
			page.prObservation.nodeID = ThreadField[string]{state: ThreadFieldError}
		}
		if errorAffectsPath(failure, "repository", "pullRequest", "headRefOid") {
			page.prObservation.headSHA = ThreadField[domain.SHA]{state: ThreadFieldError}
		}
		if graphqlErrorBreaksConnection(failure, "repository", "pullRequest", "reviewThreads") {
			page.traversalError = true
			connectionRoot := []string{"repository", "pullRequest", "reviewThreads"}
			nodesRoot := append(append([]string(nil), connectionRoot...), "nodes")
			if pathIsFieldPrefix(path, connectionRoot) || (len(path) == len(nodesRoot) && pathIsFieldPrefix(path, nodesRoot)) {
				page.threads = nil
				page.nodesState = ThreadFieldError
				page.connectionUsable = false
			}
			if graphQLErrorTouchesPageInfo(failure, connectionRoot) || pathIsFieldPrefix(path, connectionRoot) {
				page.hasNext = ThreadField[bool]{state: ThreadFieldError}
				page.endCursor = ThreadField[string]{state: ThreadFieldError}
			}
		}
		for threadIndex := range page.threads {
			threadPrefix := []string{"repository", "pullRequest", "reviewThreads", "nodes"}
			if !errorAffectsIndexedObject(failure, threadPrefix, threadIndex) {
				continue
			}
			thread := &page.threads[threadIndex]
			if errorAffectsIndexRoot(failure, threadPrefix, threadIndex) {
				thread.observation = errorThreadObservation()
				markThreadCommentConnectionError(&thread.comments)
				page.traversalError = true
				continue
			}
			applyThreadFieldErrors(failure, thread.observation, func(updated ReviewThreadObservation) { thread.observation = updated }, threadPrefix, threadIndex)
			commentRoot := appendPath(threadPrefix, threadIndex, "comments")
			if graphqlErrorBreaksConnection(failure, commentRoot...) {
				applyThreadConnectionError(&thread.comments, failure, commentRoot)
				continue
			}
			for commentIndex := range thread.comments.nodes {
				comment := &thread.comments.nodes[commentIndex]
				commentPrefix := appendPath(threadPrefix, threadIndex, "comments", "nodes")
				if !errorAffectsIndexedObject(failure, commentPrefix, commentIndex) {
					continue
				}
				if errorAffectsIndexRoot(failure, commentPrefix, commentIndex) {
					*comment = errorThreadCommentObservation()
					thread.comments.enumerationError = true
					continue
				}
				applyThreadCommentFieldErrors(failure, comment, commentPrefix, commentIndex)
			}
		}
	}
	return true
}

func applyNestedGraphQLErrors(page *decodedNestedThreadPage, envelope graphqlEnvelope) bool {
	if page == nil || !validateNestedGraphQLErrorPaths(page, envelope) {
		return false
	}
	if envelope.errorCount == 0 {
		return true
	}
	page.localizedErrors = true
	for errorIndex := 0; errorIndex < envelope.errorCount; errorIndex++ {
		failure := envelope.errors[errorIndex]
		if errorAffectsPath(failure, "node", "id") {
			page.nodeID = ThreadField[string]{state: ThreadFieldError}
		}
		if errorAffectsPath(failure, "node") {
			page.nodeID = ThreadField[string]{state: ThreadFieldError}
			page.thread = errorThreadObservation()
			markThreadCommentConnectionError(&page.comments)
			page.traversalError = true
			continue
		}
		applyThreadFieldErrors(failure, page.thread, func(updated ReviewThreadObservation) { page.thread = updated }, []string{"node"}, -1)
		commentRoot := []string{"node", "comments"}
		if graphqlErrorBreaksConnection(failure, commentRoot...) {
			applyThreadConnectionError(&page.comments, failure, commentRoot)
			page.traversalError = true
			continue
		}
		for commentIndex := range page.comments.nodes {
			comment := &page.comments.nodes[commentIndex]
			commentPrefix := []string{"node", "comments", "nodes"}
			if !errorAffectsIndexedObject(failure, commentPrefix, commentIndex) {
				continue
			}
			if errorAffectsIndexRoot(failure, commentPrefix, commentIndex) {
				*comment = errorThreadCommentObservation()
				page.comments.enumerationError = true
				continue
			}
			applyThreadCommentFieldErrors(failure, comment, commentPrefix, commentIndex)
		}
	}
	return true
}

func errorAffectsPath(failure graphqlError, target ...string) bool {
	path := failure.path[:failure.pathCount]
	if len(path) > len(target) {
		return false
	}
	for index := range path {
		part := target[index]
		if strings.HasPrefix(part, "#") {
			value, err := strconv.Atoi(part[1:])
			if err != nil || !path[index].isIndex || path[index].index != value {
				return false
			}
			continue
		}
		if path[index].isIndex || path[index].field != part {
			return false
		}
	}
	return len(path) > 0
}

func graphqlErrorBreaksConnection(failure graphqlError, connection ...string) bool {
	path := failure.path[:failure.pathCount]
	if pathIsFieldPrefix(path, connection) {
		return true
	}
	nodes := append(append([]string(nil), connection...), "nodes")
	if pathIsFieldPrefix(path, nodes) {
		return true
	}
	pageInfo := append(append([]string(nil), connection...), "pageInfo")
	if pathIsFieldPrefix(path, pageInfo) || pathHasFieldPrefix(pageInfo, path) {
		return true
	}
	return false
}

func pathHasFieldPrefix(fields []string, path []graphqlErrorPathPart) bool {
	if len(fields) > len(path) {
		return false
	}
	return pathMatchesGraphQLErrorPattern(path[:len(fields)], fields)
}

func pathIsFieldPrefix(path []graphqlErrorPathPart, fields []string) bool {
	return pathMatchesGraphQLErrorPattern(path, fields)
}

func pathFields(path []graphqlErrorPathPart) []string {
	fields := make([]string, len(path))
	for index := range path {
		if path[index].isIndex {
			return nil
		}
		fields[index] = path[index].field
	}
	return fields
}

func pathHasNodeIndex(path []graphqlErrorPathPart, nodes []string) bool {
	if len(path) != len(nodes)+1 || !pathIsFieldPrefix(path[:len(nodes)], nodes) {
		return false
	}
	return path[len(nodes)].isIndex
}

func errorAffectsIndexedObject(failure graphqlError, nodes []string, index int) bool {
	path := failure.path[:failure.pathCount]
	if len(path) <= len(nodes) {
		return pathMatchesGraphQLErrorPattern(path, nodes)
	}
	return pathMatchesGraphQLErrorPattern(path[:len(nodes)], nodes) && path[len(nodes)].isIndex && path[len(nodes)].index == index
}

func errorAffectsIndexRoot(failure graphqlError, nodes []string, index int) bool {
	path := failure.path[:failure.pathCount]
	return len(path) == len(nodes)+1 && pathMatchesGraphQLErrorPattern(path[:len(nodes)], nodes) &&
		path[len(nodes)].isIndex && path[len(nodes)].index == index
}

func pathMatchesGraphQLErrorPattern(path []graphqlErrorPathPart, pattern []string) bool {
	if len(path) > len(pattern) {
		return false
	}
	for index := range path {
		part := pattern[index]
		if strings.HasPrefix(part, "#") {
			expected, err := strconv.Atoi(part[1:])
			if err != nil || !path[index].isIndex || path[index].index != expected {
				return false
			}
			continue
		}
		if path[index].isIndex || path[index].field != part {
			return false
		}
	}
	return true
}

func appendPath(prefix []string, index int, suffix ...string) []string {
	result := make([]string, 0, len(prefix)+1+len(suffix))
	result = append(result, prefix...)
	result = append(result, "#"+strconv.Itoa(index))
	result = append(result, suffix...)
	return result
}

func applyThreadFieldErrors(failure graphqlError, thread ReviewThreadObservation,
	set func(ReviewThreadObservation), prefix []string, index int) {
	base := append([]string(nil), prefix...)
	if len(base) == 4 && index >= 0 {
		base = append(base, "#"+strconv.Itoa(index))
	}
	mark := func(field string, matched bool) bool {
		target := append(append([]string(nil), base...), field)
		return matched && errorAffectsPath(failure, target...)
	}
	if mark("id", true) {
		thread.nodeID = ThreadField[string]{state: ThreadFieldError}
	}
	if mark("isResolved", true) {
		thread.resolved = ThreadField[bool]{state: ThreadFieldError}
	}
	if mark("isOutdated", true) {
		thread.outdated = ThreadField[bool]{state: ThreadFieldError}
	}
	if mark("path", true) {
		thread.path = ThreadField[domain.RepoPath]{state: ThreadFieldError}
	}
	if mark("subjectType", true) {
		thread.subjectType = ThreadField[string]{state: ThreadFieldError}
	}
	if mark("diffSide", true) {
		thread.diffSide = ThreadField[string]{state: ThreadFieldError}
	}
	if mark("startDiffSide", true) {
		thread.startDiffSide = ThreadField[string]{state: ThreadFieldError}
	}
	if mark("originalLine", true) {
		thread.originalLine = ThreadField[int64]{state: ThreadFieldError}
	}
	if mark("originalStartLine", true) {
		thread.originalStartLine = ThreadField[int64]{state: ThreadFieldError}
	}
	set(thread)
}
func applyThreadCommentFieldErrors(failure graphqlError, comment *ReviewThreadCommentObservation, nodes []string, index int) {
	base := append(append([]string(nil), nodes...), "#"+strconv.Itoa(index))
	if errorAffectsPath(failure, append(append([]string(nil), base...), "id")...) {
		comment.nodeID = ThreadField[string]{state: ThreadFieldError}
	}
	if errorAffectsPath(failure, append(append([]string(nil), base...), "databaseId")...) {
		comment.databaseID = ThreadField[string]{state: ThreadFieldError}
	}
	if errorAffectsPath(failure, append(append([]string(nil), base...), "author", "login")...) ||
		errorAffectsPath(failure, append(append([]string(nil), base...), "author")...) {
		comment.authorLogin = ThreadField[ports.AuthorLogin]{state: ThreadFieldError}
	}
	if errorAffectsPath(failure, append(append([]string(nil), base...), "createdAt")...) {
		comment.createdAt = ThreadField[time.Time]{state: ThreadFieldError}
	}
	if errorAffectsPath(failure, append(append([]string(nil), base...), "replyTo", "id")...) ||
		errorAffectsPath(failure, append(append([]string(nil), base...), "replyTo")...) {
		comment.replyToNodeID = ThreadField[string]{state: ThreadFieldError}
	}
}

func errorThreadObservation() ReviewThreadObservation {
	return ReviewThreadObservation{
		nodeID:            ThreadField[string]{state: ThreadFieldError},
		resolved:          ThreadField[bool]{state: ThreadFieldError},
		outdated:          ThreadField[bool]{state: ThreadFieldError},
		path:              ThreadField[domain.RepoPath]{state: ThreadFieldError},
		subjectType:       ThreadField[string]{state: ThreadFieldError},
		diffSide:          ThreadField[string]{state: ThreadFieldError},
		startDiffSide:     ThreadField[string]{state: ThreadFieldError},
		originalLine:      ThreadField[int64]{state: ThreadFieldError},
		originalStartLine: ThreadField[int64]{state: ThreadFieldError},
	}
}

func errorThreadCommentObservation() ReviewThreadCommentObservation {
	return ReviewThreadCommentObservation{
		nodeID:        ThreadField[string]{state: ThreadFieldError},
		databaseID:    ThreadField[string]{state: ThreadFieldError},
		authorLogin:   ThreadField[ports.AuthorLogin]{state: ThreadFieldError},
		createdAt:     ThreadField[time.Time]{state: ThreadFieldError},
		replyToNodeID: ThreadField[string]{state: ThreadFieldError},
	}
}

func markThreadCommentConnectionError(connection *decodedThreadCommentConnection) {
	if connection == nil {
		return
	}
	connection.nodesState = ThreadFieldError
	connection.hasNext = ThreadField[bool]{state: ThreadFieldError}
	connection.endCursor = ThreadField[string]{state: ThreadFieldError}
	connection.nodes = nil
	connection.connectionUsable = false
	connection.enumerationError = true
}

func applyThreadConnectionError(connection *decodedThreadCommentConnection, failure graphqlError, root []string) {
	if connection == nil {
		return
	}
	path := failure.path[:failure.pathCount]
	connection.enumerationError = true
	nodesRoot := append(append([]string(nil), root...), "nodes")
	if pathIsFieldPrefix(path, root) || (len(path) == len(nodesRoot) && pathIsFieldPrefix(path, nodesRoot)) {
		connection.nodesState = ThreadFieldError
		connection.nodes = nil
		connection.connectionUsable = false
	}
	if graphQLErrorTouchesPageInfo(failure, root) || pathIsFieldPrefix(path, root) {
		connection.hasNext = ThreadField[bool]{state: ThreadFieldError}
		connection.endCursor = ThreadField[string]{state: ThreadFieldError}
	}
}

func graphQLErrorTouchesPageInfo(failure graphqlError, root []string) bool {
	pageInfo := append(append([]string(nil), root...), "pageInfo")
	path := failure.path[:failure.pathCount]
	return pathIsFieldPrefix(path, pageInfo) || pathHasFieldPrefix(pageInfo, path)
}

func decodeGraphQLTimestamp(field graphqlJSONField) ThreadField[time.Time] {
	if field.state != ThreadFieldValid {
		return ThreadField[time.Time]{state: field.state}
	}
	value, state := decodeGraphQLString(field, maxReviewCommentTimeBytes, false)
	if state != ThreadFieldValid {
		return ThreadField[time.Time]{state: state}
	}
	parsed, valid := parseStrictReviewCommentTimestamp(value)
	if !valid {
		return ThreadField[time.Time]{state: ThreadFieldInvalid}
	}
	return ThreadField[time.Time]{state: ThreadFieldValid, value: parsed.UTC()}
}
