package github

import (
	"bytes"
	"encoding/json"
	"io"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

const (
	apiScheme               = "https"
	apiHost                 = "api.github.com"
	apiOrigin               = apiScheme + "://" + apiHost
	restAPIVersion          = "2026-03-10"
	maxCommentsPage         = 1_000_000
	maxGraphQLCursorBytes   = 4_096
	maxGraphQLThreadIDBytes = 512
	maxGraphQLRequestBytes  = 16 << 10
	maxRouteURLBytes        = 16 << 10
	maxPaginationURLBytes   = 4 << 10
)

const reviewThreadsQuery = `query ReviewThreads($owner: String!, $name: String!, $number: Int!, $cursor: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      id
      headRefOid
      reviewThreads(first: 50, after: $cursor) {
        nodes {
          id
          isResolved
          isOutdated
          path
          subjectType
          diffSide
          startDiffSide
          originalLine
          originalStartLine
          comments(first: 50) {
            nodes {
              id
              databaseId
              author { login }
              createdAt
              replyTo { id }
            }
            pageInfo { hasNextPage endCursor }
          }
        }
        pageInfo { hasNextPage endCursor }
      }
    }
  }
}`

const threadCommentsQuery = `query PullRequestReviewThreadComments($threadID: ID!, $cursor: String) {
  node(id: $threadID) {
    ... on PullRequestReviewThread {
      id
      isResolved
      isOutdated
      path
      subjectType
      diffSide
      startDiffSide
      originalLine
      originalStartLine
      comments(first: 50, after: $cursor) {
        nodes {
          id
          databaseId
          author { login }
          createdAt
          replyTo { id }
        }
        pageInfo { hasNextPage endCursor }
      }
    }
  }
}`

type requestSpec struct {
	operation  Operation
	method     string
	url        *url.URL
	body       []byte
	graphql    bool
	capability *requestCapability
}

type requestCapability struct {
	operation Operation
	method    string
	url       *url.URL
	body      []byte
	graphql   bool
}

// CommentsPage is a validated page number recovered from an approved comments
// pagination URL. The raw URL is never retained or executed.
type CommentsPage struct{ page int }

// Page returns this validated positive page number.
func (page CommentsPage) Page() int { return page.page }

func repositoryRoute(target domain.Target) (requestSpec, error) {
	base, err := repoPath(target)
	if err != nil {
		return requestSpec{}, err
	}
	return restRequest(OperationRepository, base, nil), nil
}

func pullRequestRoute(target domain.Target) (requestSpec, error) {
	base, err := repoPath(target)
	if err != nil {
		return requestSpec{}, err
	}
	return restRequest(OperationPullRequest, base+"/pulls/"+strconv.FormatInt(int64(target.PRNumber()), 10), nil), nil
}

func commentsRoute(target domain.Target, page int) (requestSpec, error) {
	if !target.Valid() || page < 1 || page > maxCommentsPage {
		return requestSpec{}, transportError(ErrorInvalidInput, OperationReviewComments, 0, 0)
	}
	base, _ := repoPath(target)
	query := url.Values{"per_page": {"100"}}
	if page > 1 {
		query.Set("page", strconv.Itoa(page))
	}
	return restRequest(OperationReviewComments, base+"/pulls/"+strconv.FormatInt(int64(target.PRNumber()), 10)+"/comments", query), nil
}

func compareRoute(target domain.Target, original, head domain.SHA) (requestSpec, error) {
	if !target.Valid() || !original.Valid() || !head.Valid() {
		return requestSpec{}, transportError(ErrorInvalidInput, OperationCompare, 0, 0)
	}
	base, _ := repoPath(target)
	query := url.Values{"page": {"1"}, "per_page": {"1"}}
	path := base + "/compare/" + original.String() + "..." + head.String()
	return restRequest(OperationCompare, path, query), nil
}

func contentsRoute(target domain.Target, path domain.RepoPath, ref domain.SHA) (requestSpec, error) {
	if !target.Valid() || !ref.Valid() {
		return requestSpec{}, transportError(ErrorInvalidInput, OperationContents, 0, 0)
	}
	logicalPath := path.String()
	if len(logicalPath) > maxRouteURLBytes {
		return requestSpec{}, transportError(ErrorResourceLimit, OperationContents, 0, 0)
	}
	if !path.Valid() {
		return requestSpec{}, transportError(ErrorInvalidInput, OperationContents, 0, 0)
	}
	base, _ := repoPath(target)
	query := url.Values{"ref": {ref.String()}}
	rawQuery := query.Encode()
	maxEscapedBytes := maxRouteURLBytes - len(apiOrigin) - len(base+"/contents/") - 1 - len(rawQuery)
	escapedPath, ok := escapedRepoPathBounded(logicalPath, maxEscapedBytes)
	if !ok {
		return requestSpec{}, transportError(ErrorResourceLimit, OperationContents, 0, 0)
	}
	routePath := base + "/contents/" + escapedPath
	if len(apiOrigin)+len(routePath)+1+len(rawQuery) > maxRouteURLBytes {
		return requestSpec{}, transportError(ErrorResourceLimit, OperationContents, 0, 0)
	}
	return restRequestWithEscapedPath(OperationContents, base+"/contents/"+logicalPath, routePath, query), nil
}

func gitObjectRoute(target domain.Target, sha domain.SHA, operation Operation) (requestSpec, error) {
	if !target.Valid() || !sha.Valid() {
		return requestSpec{}, transportError(ErrorInvalidInput, operation, 0, 0)
	}
	base, _ := repoPath(target)
	var suffix string
	switch operation {
	case OperationCommit:
		suffix = "/git/commits/"
	case OperationTree:
		suffix = "/git/trees/"
	case OperationBlob:
		suffix = "/git/blobs/"
	default:
		return requestSpec{}, transportError(ErrorUnsafeDestination, operation, 0, 0)
	}
	return restRequest(operation, base+suffix+sha.String(), nil), nil
}

func reviewThreadsRoute(target domain.Target, cursor *string) (requestSpec, error) {
	if !target.Valid() || !validCursor(cursor) {
		return requestSpec{}, transportError(ErrorInvalidInput, OperationReviewThreads, 0, 0)
	}
	body, err := marshalGraphQL(reviewThreadsQuery, map[string]any{
		"owner":  target.Owner(),
		"name":   target.Repository(),
		"number": target.PRNumber(),
		"cursor": cursor,
	})
	if err != nil {
		return requestSpec{}, transportError(ErrorInvalidInput, OperationReviewThreads, 0, 0)
	}
	return graphqlRequest(OperationReviewThreads, body), nil
}

func threadCommentsRoute(threadID string, cursor *string) (requestSpec, error) {
	if !validOpaqueValue(threadID, maxGraphQLThreadIDBytes, false) || !validCursor(cursor) {
		return requestSpec{}, transportError(ErrorInvalidInput, OperationThreadComments, 0, 0)
	}
	body, err := marshalGraphQL(threadCommentsQuery, map[string]any{
		"threadID": threadID,
		"cursor":   cursor,
	})
	if err != nil {
		return requestSpec{}, transportError(ErrorInvalidInput, OperationThreadComments, 0, 0)
	}
	return graphqlRequest(OperationThreadComments, body), nil
}

func restRequest(operation Operation, path string, query url.Values) requestSpec {
	return restRequestWithEscapedPath(operation, path, path, query)
}

func restRequestWithEscapedPath(operation Operation, path, escapedPath string, query url.Values) requestSpec {
	requestURL := &url.URL{
		Scheme:  apiScheme,
		Host:    apiHost,
		Path:    path,
		RawPath: escapedPath,
	}
	if query != nil {
		requestURL.RawQuery = query.Encode()
	}
	return sealRequestSpec(requestSpec{operation: operation, method: "GET", url: requestURL})
}

func graphqlRequest(operation Operation, body []byte) requestSpec {
	return sealRequestSpec(requestSpec{
		operation: operation,
		method:    "POST",
		url:       &url.URL{Scheme: apiScheme, Host: apiHost, Path: "/graphql"},
		body:      body,
		graphql:   true,
	})
}

func sealRequestSpec(spec requestSpec) requestSpec {
	var expectedURL *url.URL
	if spec.url != nil {
		copyURL := *spec.url
		expectedURL = &copyURL
	}
	spec.capability = &requestCapability{
		operation: spec.operation,
		method:    spec.method,
		url:       expectedURL,
		body:      bytes.Clone(spec.body),
		graphql:   spec.graphql,
	}
	return spec
}

func repoPath(target domain.Target) (string, error) {
	if !target.Valid() {
		return "", transportError(ErrorInvalidInput, OperationRepository, 0, 0)
	}
	return "/repos/" + url.PathEscape(target.Owner()) + "/" + url.PathEscape(target.Repository()), nil
}

func escapedRepoPathBounded(path string, maximum int) (string, bool) {
	if maximum < 0 || len(path) > maxRouteURLBytes {
		return "", false
	}
	segments := strings.Split(path, "/")
	var escaped strings.Builder
	if len(path) < maximum {
		escaped.Grow(len(path))
	} else {
		escaped.Grow(maximum)
	}
	for index, segment := range segments {
		if index > 0 {
			if escaped.Len() == maximum {
				return "", false
			}
			escaped.WriteByte('/')
		}
		encoded := url.PathEscape(segment)
		if len(encoded) > maximum-escaped.Len() {
			return "", false
		}
		escaped.WriteString(encoded)
	}
	return escaped.String(), true
}

// validateRequestSpec is the final closed dispatch boundary. It reconstructs
// every approved request from validated typed values and compares the complete
// URL and body before execute can attach credentials.
func validateRequestSpec(spec requestSpec) bool {
	capability := spec.capability
	if capability == nil || capability.operation != spec.operation || capability.method != spec.method ||
		capability.graphql != spec.graphql || !sameRequestURL(spec.url, capability.url) || !bytes.Equal(spec.body, capability.body) ||
		!validOperation(spec.operation) || spec.url == nil || spec.url.Scheme != apiScheme ||
		spec.url.Host != apiHost || spec.url.Hostname() != apiHost || spec.url.Port() != "" ||
		spec.url.User != nil || spec.url.Opaque != "" || spec.url.Fragment != "" ||
		spec.url.RawFragment != "" || spec.url.ForceQuery {
		return false
	}
	if spec.graphql {
		return validateGraphQLRequestSpec(spec)
	}
	if spec.method != "GET" || spec.body != nil {
		return false
	}
	parts := strings.Split(spec.url.Path, "/")
	if len(parts) < 4 || parts[0] != "" || parts[1] != "repos" {
		return false
	}
	target, err := domain.NewTarget(parts[2], parts[3], 1)
	if err != nil {
		return false
	}
	var expected requestSpec
	switch spec.operation {
	case OperationRepository:
		if len(parts) != 4 {
			return false
		}
		expected, err = repositoryRoute(target)
	case OperationPullRequest:
		if len(parts) != 6 || parts[4] != "pulls" {
			return false
		}
		number, parseErr := strconv.ParseInt(parts[5], 10, 32)
		if parseErr != nil || number < 1 {
			return false
		}
		target, err = domain.NewTarget(parts[2], parts[3], number)
		if err == nil {
			expected, err = pullRequestRoute(target)
		}
	case OperationReviewComments:
		if len(parts) != 7 || parts[4] != "pulls" || parts[6] != "comments" {
			return false
		}
		number, parseErr := strconv.ParseInt(parts[5], 10, 32)
		if parseErr != nil || number < 1 {
			return false
		}
		target, err = domain.NewTarget(parts[2], parts[3], number)
		if err != nil {
			return false
		}
		query, parseErr := url.ParseQuery(spec.url.RawQuery)
		if parseErr != nil || len(query["per_page"]) != 1 || query.Get("per_page") != "100" || len(query) > 2 {
			return false
		}
		page := 1
		if pages, exists := query["page"]; exists {
			if len(pages) != 1 {
				return false
			}
			page, err = strconv.Atoi(pages[0])
			if err != nil || page < 1 || page > maxCommentsPage {
				return false
			}
		}
		expected, err = commentsRoute(target, page)
	case OperationCompare:
		if len(parts) != 6 || parts[4] != "compare" {
			return false
		}
		identities := strings.Split(parts[5], "...")
		if len(identities) != 2 {
			return false
		}
		original, firstErr := domain.ParseSHA(identities[0])
		head, secondErr := domain.ParseSHA(identities[1])
		if firstErr != nil || secondErr != nil {
			return false
		}
		expected, err = compareRoute(target, original, head)
	case OperationContents:
		const suffix = "/contents/"
		prefix := "/repos/" + parts[2] + "/" + parts[3] + suffix
		if !strings.HasPrefix(spec.url.Path, prefix) {
			return false
		}
		logicalPath := strings.TrimPrefix(spec.url.Path, prefix)
		path, pathErr := domain.NewRepoPath(logicalPath)
		if pathErr != nil {
			return false
		}
		query, parseErr := url.ParseQuery(spec.url.RawQuery)
		if parseErr != nil || len(query) != 1 || len(query["ref"]) != 1 {
			return false
		}
		ref, parseErr := domain.ParseSHA(query.Get("ref"))
		if parseErr != nil {
			return false
		}
		expected, err = contentsRoute(target, path, ref)
	case OperationCommit, OperationTree, OperationBlob:
		if len(parts) != 7 || parts[4] != "git" {
			return false
		}
		var wantType string
		switch spec.operation {
		case OperationCommit:
			wantType = "commits"
		case OperationTree:
			wantType = "trees"
		case OperationBlob:
			wantType = "blobs"
		}
		if parts[5] != wantType {
			return false
		}
		sha, parseErr := domain.ParseSHA(parts[6])
		if parseErr != nil {
			return false
		}
		expected, err = gitObjectRoute(target, sha, spec.operation)
	default:
		return false
	}
	return err == nil && sameRequestURL(spec.url, expected.url)
}

func validateGraphQLRequestSpec(spec requestSpec) bool {
	if (spec.operation != OperationReviewThreads && spec.operation != OperationThreadComments) ||
		spec.method != "POST" || spec.url.Path != "/graphql" || spec.url.RawPath != "" ||
		spec.url.RawQuery != "" || len(spec.body) == 0 || len(spec.body) > maxGraphQLRequestBytes {
		return false
	}
	wantURL := &url.URL{Scheme: apiScheme, Host: apiHost, Path: "/graphql"}
	if !sameRequestURL(spec.url, wantURL) {
		return false
	}
	var envelope struct {
		Query     string          `json:"query"`
		Variables json.RawMessage `json:"variables"`
	}
	if !decodeStrictJSON(spec.body, &envelope) {
		return false
	}
	var expected requestSpec
	switch spec.operation {
	case OperationReviewThreads:
		if envelope.Query != reviewThreadsQuery {
			return false
		}
		var variables struct {
			Owner  string  `json:"owner"`
			Name   string  `json:"name"`
			Number int64   `json:"number"`
			Cursor *string `json:"cursor"`
		}
		if !decodeStrictJSON(envelope.Variables, &variables) {
			return false
		}
		target, err := domain.NewTarget(variables.Owner, variables.Name, variables.Number)
		if err != nil {
			return false
		}
		expected, err = reviewThreadsRoute(target, variables.Cursor)
		if err != nil {
			return false
		}
	case OperationThreadComments:
		if envelope.Query != threadCommentsQuery {
			return false
		}
		var variables struct {
			ThreadID string  `json:"threadID"`
			Cursor   *string `json:"cursor"`
		}
		if !decodeStrictJSON(envelope.Variables, &variables) {
			return false
		}
		var routeErr error
		expected, routeErr = threadCommentsRoute(variables.ThreadID, variables.Cursor)
		if routeErr != nil {
			return false
		}
	}
	return bytes.Equal(spec.body, expected.body)
}

func decodeStrictJSON(data []byte, destination any) bool {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(destination) != nil {
		return false
	}
	var trailing any
	return decoder.Decode(&trailing) == io.EOF
}

func sameRequestURL(got, want *url.URL) bool {
	return got != nil && want != nil && got.Scheme == want.Scheme && got.Host == want.Host &&
		got.Path == want.Path && got.RawPath == want.RawPath && got.RawQuery == want.RawQuery &&
		got.ForceQuery == want.ForceQuery && got.Opaque == want.Opaque && got.User == nil &&
		got.Fragment == "" && got.RawFragment == ""
}

func marshalGraphQL(query string, variables map[string]any) ([]byte, error) {
	body, err := json.Marshal(struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}{Query: query, Variables: variables})
	if err != nil || len(body) > maxGraphQLRequestBytes {
		return nil, errGraphQLBodyLimit
	}
	return body, nil
}

func validCursor(cursor *string) bool {
	if cursor == nil {
		return true
	}
	return validOpaqueValue(*cursor, maxGraphQLCursorBytes, false)
}

func validOpaqueValue(value string, maximum int, allowEmpty bool) bool {
	if (!allowEmpty && value == "") || len(value) > maximum || !utf8.ValidString(value) {
		return false
	}
	for _, character := range value {
		if unicode.IsControl(character) {
			return false
		}
	}
	return true
}

var errGraphQLBodyLimit = &routeBuildError{}

type routeBuildError struct{}

func (*routeBuildError) Error() string { return "fixed GraphQL request exceeded its input limit" }

// ValidateNextCommentsPage validates a returned pagination URL but returns only
// a typed page number. A caller must reconstruct the request from this value.
func ValidateNextCommentsPage(target domain.Target, raw string) (CommentsPage, error) {
	if !target.Valid() || raw == "" || len(raw) > maxPaginationURLBytes || strings.Contains(raw, "#") {
		return CommentsPage{}, transportError(ErrorUnsafeDestination, OperationReviewComments, 0, 0)
	}
	parsed, err := url.Parse(raw)
	if err != nil || !parsed.IsAbs() || parsed.Scheme != apiScheme || parsed.Opaque != "" ||
		parsed.Host != apiHost || parsed.Hostname() != apiHost || parsed.Port() != "" || parsed.User != nil ||
		parsed.RawFragment != "" || parsed.Fragment != "" {
		return CommentsPage{}, transportError(ErrorUnsafeDestination, OperationReviewComments, 0, 0)
	}
	expected, err := commentsRoute(target, 1)
	if err != nil || parsed.EscapedPath() != expected.url.EscapedPath() {
		return CommentsPage{}, transportError(ErrorUnsafeDestination, OperationReviewComments, 0, 0)
	}
	if strings.ContainsAny(parsed.EscapedPath(), "\\") || hasEncodedSeparator(parsed.EscapedPath()) || hasDotSegment(parsed.EscapedPath()) {
		return CommentsPage{}, transportError(ErrorUnsafeDestination, OperationReviewComments, 0, 0)
	}
	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil || len(query) != 2 || len(query["per_page"]) != 1 || len(query["page"]) != 1 || query.Get("per_page") != "100" {
		return CommentsPage{}, transportError(ErrorUnsafeDestination, OperationReviewComments, 0, 0)
	}
	if !isDecimal(query.Get("page")) {
		return CommentsPage{}, transportError(ErrorUnsafeDestination, OperationReviewComments, 0, 0)
	}
	pageNumber, err := strconv.ParseInt(query.Get("page"), 10, 32)
	if err != nil || pageNumber < 1 || pageNumber > maxCommentsPage {
		return CommentsPage{}, transportError(ErrorUnsafeDestination, OperationReviewComments, 0, 0)
	}
	return CommentsPage{page: int(pageNumber)}, nil
}

func hasEncodedSeparator(path string) bool {
	lower := strings.ToLower(path)
	return strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c")
}

func hasDotSegment(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." {
			return true
		}
	}
	return false
}
