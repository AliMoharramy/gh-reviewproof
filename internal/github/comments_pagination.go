package github

import (
	"errors"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

const maxCommentsRelationValueBytes = maxCommentsLinkBytes

var (
	errCommentsLinkSyntax    = errors.New("review comments Link metadata is malformed")
	errCommentsLinkAmbiguous = errors.New("review comments Link metadata has ambiguous relations")
	errCommentsLinkContext   = errors.New("review comments Link metadata uses an unsupported anchor context")
)

type commentsPaginationRelation uint8

const (
	commentsRelationNext commentsPaginationRelation = 1 << iota
	commentsRelationPrev
	commentsRelationFirst
	commentsRelationLast
)

type parsedCommentsLink struct {
	target    string
	relations commentsPaginationRelation
}

// commentsPaginationState carries only the validated last-page observation
// across responses owned by one review-comment collection.
type commentsPaginationState struct {
	lastPage    CommentsPage
	hasLastPage bool
}

type commentsPaginationDecision struct {
	nextURL string
	hasNext bool
	state   commentsPaginationState
	issue   ReviewCommentIssueKind
}

func (link parsedCommentsLink) has(relation commentsPaginationRelation) bool {
	return link.relations&relation != 0
}

// parseCommentsLinkValues accepts a bounded RFC 8288 subset: angle-bracket
// URI references; token parameter names and values; quoted values with
// visible-ASCII quoted-pair escapes; and a required rel parameter containing
// tokenized relation types. It retains only next, prev, first, and last; other
// valid relations are ignored. Duplicate recognized tokens within one rel
// value and unsupported anchor parameters are rejected. Commas and semicolons
// are separators only outside URI references and quoted values.
func parseCommentsLinkValues(values [][]byte) ([]parsedCommentsLink, error) {
	if len(values) == 0 || len(values) > maxCommentsLinkValues {
		return nil, errCommentsLinkSyntax
	}
	links := make([]parsedCommentsLink, 0, 2)
	for _, value := range values {
		if len(value) == 0 || len(value) > maxCommentsLinkBytes || !utf8.Valid(value) {
			return nil, errCommentsLinkSyntax
		}
		for _, current := range value {
			if (current < 0x20 && current != '\t') || current == 0x7f {
				return nil, errCommentsLinkSyntax
			}
		}
		parsed, err := parseCommentsLinkField(value)
		if err != nil {
			return nil, err
		}
		links = append(links, parsed...)
	}
	return links, nil
}

func parseCommentsLinkField(value []byte) ([]parsedCommentsLink, error) {
	links := make([]parsedCommentsLink, 0, 2)
	position := 0
	skipHTTPWhitespace(value, &position)
	if position == len(value) {
		return nil, errCommentsLinkSyntax
	}
	for {
		if position >= len(value) || value[position] != '<' {
			return nil, errCommentsLinkSyntax
		}
		position++
		targetStart := position
		for position < len(value) && value[position] != '>' {
			current := value[position]
			if current == '<' || current == '"' || current == '\\' || current <= 0x20 || current == 0x7f {
				return nil, errCommentsLinkSyntax
			}
			position++
		}
		if position >= len(value) {
			return nil, errCommentsLinkSyntax
		}
		targetBytes := value[targetStart:position]
		position++
		if _, err := url.Parse(string(targetBytes)); err != nil {
			return nil, errCommentsLinkSyntax
		}
		link := parsedCommentsLink{target: string(targetBytes)}
		relSeen := false
		skipHTTPWhitespace(value, &position)
		for position < len(value) && value[position] == ';' {
			position++
			skipHTTPWhitespace(value, &position)
			name, ok := parseHTTPToken(value, &position)
			if !ok {
				return nil, errCommentsLinkSyntax
			}
			skipHTTPWhitespace(value, &position)
			var parameterValue []byte
			valuePresent := false
			if position < len(value) && value[position] == '=' {
				position++
				skipHTTPWhitespace(value, &position)
				valuePresent = true
				if position < len(value) && value[position] == '"' {
					quoted, ok := parseCommentsQuotedString(value, &position)
					if !ok {
						return nil, errCommentsLinkSyntax
					}
					parameterValue = quoted
				} else {
					tokenStart := position
					if _, ok := parseHTTPToken(value, &position); !ok {
						return nil, errCommentsLinkSyntax
					}
					parameterValue = value[tokenStart:position]
				}
			}
			if asciiEqualFold(name, "anchor") {
				return nil, errCommentsLinkContext
			}
			if asciiEqualFold(name, "rel") {
				if relSeen || !valuePresent {
					return nil, errCommentsLinkSyntax
				}
				relSeen = true
				relations, duplicate, ok := parseCommentsRelations(parameterValue)
				if !ok {
					return nil, errCommentsLinkSyntax
				}
				if duplicate {
					return nil, errCommentsLinkAmbiguous
				}
				link.relations = relations
			}
			skipHTTPWhitespace(value, &position)
			if position < len(value) && value[position] != ';' && value[position] != ',' {
				return nil, errCommentsLinkSyntax
			}
		}
		if !relSeen {
			return nil, errCommentsLinkSyntax
		}
		links = append(links, link)
		skipHTTPWhitespace(value, &position)
		if position == len(value) {
			return links, nil
		}
		if value[position] != ',' {
			return nil, errCommentsLinkSyntax
		}
		position++
		skipHTTPWhitespace(value, &position)
		if position == len(value) {
			return nil, errCommentsLinkSyntax
		}
	}
}

func parseCommentsQuotedString(value []byte, position *int) ([]byte, bool) {
	if position == nil || *position >= len(value) || value[*position] != '"' {
		return nil, false
	}
	*position++
	result := make([]byte, 0, 32)
	for *position < len(value) {
		current := value[*position]
		*position++
		switch current {
		case '"':
			if len(result) > maxCommentsRelationValueBytes {
				return nil, false
			}
			return result, true
		case '\\':
			if *position >= len(value) {
				return nil, false
			}
			escaped := value[*position]
			*position++
			if escaped < 0x20 || escaped > 0x7e {
				return nil, false
			}
			result = append(result, escaped)
		default:
			if current < 0x20 && current != '\t' || current == 0x7f {
				return nil, false
			}
			result = append(result, current)
		}
		if len(result) > maxCommentsRelationValueBytes {
			return nil, false
		}
	}
	return nil, false
}

func parseCommentsRelations(value []byte) (commentsPaginationRelation, bool, bool) {
	position := 0
	var relations commentsPaginationRelation
	seenToken := false
	duplicate := false
	for position < len(value) {
		for position < len(value) && isHTTPWhitespace(value[position]) {
			position++
		}
		if position == len(value) {
			break
		}
		start := position
		for position < len(value) && !isHTTPWhitespace(value[position]) {
			position++
		}
		relation := value[start:position]
		if !validRelationType(relation) {
			return 0, false, false
		}
		var flag commentsPaginationRelation
		switch {
		case asciiEqualFold(string(relation), "next"):
			flag = commentsRelationNext
		case asciiEqualFold(string(relation), "prev"):
			flag = commentsRelationPrev
		case asciiEqualFold(string(relation), "first"):
			flag = commentsRelationFirst
		case asciiEqualFold(string(relation), "last"):
			flag = commentsRelationLast
		}
		if flag != 0 {
			if relations&flag != 0 {
				duplicate = true
			}
			relations |= flag
		}
		seenToken = true
	}
	return relations, duplicate, seenToken
}

func validRelationType(value []byte) bool {
	if len(value) == 0 {
		return false
	}
	if isHTTPToken(value) {
		return true
	}
	parsed, err := url.Parse(string(value))
	return err == nil && parsed.IsAbs() && parsed.Scheme != ""
}

func validateCommentsPagination(target domain.Target, current int, links []parsedCommentsLink, previous commentsPaginationState) commentsPaginationDecision {
	type relationObservation struct {
		seen bool
		page int
	}
	var observed [4]relationObservation
	var nextURL string
	for _, link := range links {
		if link.relations == 0 {
			continue
		}
		page, err := validateCommentsPaginationPage(target, link.target)
		if err != nil {
			if link.has(commentsRelationNext) {
				return commentsPaginationDecision{state: previous, issue: ReviewCommentIssueInvalidNextDestination}
			}
			return commentsPaginationDecision{state: previous, issue: ReviewCommentIssueInvalidPaginationDestination}
		}
		for index, relation := range [...]commentsPaginationRelation{
			commentsRelationNext, commentsRelationPrev, commentsRelationFirst, commentsRelationLast,
		} {
			if !link.has(relation) {
				continue
			}
			if observed[index].seen && observed[index].page != page.Page() {
				if relation == commentsRelationNext {
					return commentsPaginationDecision{state: previous, issue: ReviewCommentIssueAmbiguousNextRelation}
				}
				return commentsPaginationDecision{state: previous, issue: ReviewCommentIssuePaginationInconsistency}
			}
			observed[index] = relationObservation{seen: true, page: page.Page()}
			if relation == commentsRelationNext && nextURL == "" {
				nextURL = link.target
			}
		}
	}
	first, prev := observed[2], observed[1]
	next, last := observed[0], observed[3]
	if first.seen && first.page != 1 || prev.seen && (current <= 1 || prev.page != current-1) {
		return commentsPaginationDecision{state: previous, issue: ReviewCommentIssuePaginationInconsistency}
	}
	if last.seen && last.page < current {
		return commentsPaginationDecision{state: previous, issue: ReviewCommentIssuePaginationInconsistency}
	}
	if next.seen && last.seen && next.page > last.page {
		return commentsPaginationDecision{state: previous, issue: ReviewCommentIssuePaginationInconsistency}
	}
	if last.seen && last.page > current && !next.seen {
		return commentsPaginationDecision{state: previous, issue: ReviewCommentIssuePaginationInconsistency}
	}
	if previous.hasLastPage {
		previousLast := previous.lastPage.Page()
		if previousLast < 1 || current > previousLast || last.seen && last.page != previousLast ||
			next.seen && next.page > previousLast || !next.seen && current < previousLast {
			return commentsPaginationDecision{state: previous, issue: ReviewCommentIssuePaginationInconsistency}
		}
	}
	state := previous
	if last.seen {
		state = commentsPaginationState{lastPage: CommentsPage{page: last.page}, hasLastPage: true}
	}
	return commentsPaginationDecision{nextURL: nextURL, hasNext: next.seen, state: state}
}

func validateCommentsPaginationPage(target domain.Target, raw string) (CommentsPage, error) {
	page, err := ValidateNextCommentsPage(target, raw)
	if err == nil {
		return page, nil
	}
	canonical, ok := canonicalPageOneLink(target, raw)
	if !ok {
		return CommentsPage{}, err
	}
	page, err = ValidateNextCommentsPage(target, canonical)
	if err != nil {
		return CommentsPage{}, err
	}
	return page, nil
}

func canonicalPageOneLink(target domain.Target, raw string) (string, bool) {
	if !target.Valid() || raw == "" || len(raw) > maxPaginationURLBytes || strings.Contains(raw, "#") {
		return "", false
	}
	parsed, err := url.Parse(raw)
	if err != nil || !parsed.IsAbs() || parsed.Scheme != apiScheme || parsed.Opaque != "" ||
		parsed.Host != apiHost || parsed.Hostname() != apiHost || parsed.Port() != "" || parsed.User != nil ||
		parsed.RawFragment != "" || parsed.Fragment != "" {
		return "", false
	}
	expected, err := commentsRoute(target, 1)
	if err != nil || parsed.EscapedPath() != expected.url.EscapedPath() {
		return "", false
	}
	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil || len(query) != 1 || len(query["per_page"]) != 1 || query.Get("per_page") != "100" {
		return "", false
	}
	return apiOrigin + expected.url.EscapedPath() + "?page=1&per_page=100", true
}

func parseHTTPToken(value []byte, position *int) (string, bool) {
	if position == nil {
		return "", false
	}
	start := *position
	for *position < len(value) && isHTTPTokenByte(value[*position]) {
		*position++
	}
	if *position == start {
		return "", false
	}
	return string(value[start:*position]), true
}

func isHTTPToken(value []byte) bool {
	if len(value) == 0 {
		return false
	}
	for _, current := range value {
		if !isHTTPTokenByte(current) {
			return false
		}
	}
	return true
}

func isHTTPTokenByte(value byte) bool {
	if value >= '0' && value <= '9' || value >= 'A' && value <= 'Z' || value >= 'a' && value <= 'z' {
		return true
	}
	switch value {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	default:
		return false
	}
}

func skipHTTPWhitespace(value []byte, position *int) {
	for position != nil && *position < len(value) && isHTTPWhitespace(value[*position]) {
		*position++
	}
}

func isHTTPWhitespace(value byte) bool { return value == ' ' || value == '\t' }

func asciiEqualFold(left, right string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		first, second := left[index], right[index]
		if first >= 'A' && first <= 'Z' {
			first += 'a' - 'A'
		}
		if second >= 'A' && second <= 'Z' {
			second += 'a' - 'A'
		}
		if first != second {
			return false
		}
	}
	return true
}
