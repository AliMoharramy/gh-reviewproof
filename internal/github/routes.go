package github

import (
	"encoding/json"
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
	if !target.Valid() || !path.Valid() || !ref.Valid() {
		return requestSpec{}, transportError(ErrorInvalidInput, OperationContents, 0, 0)
	}
	base, _ := repoPath(target)
	logicalPath, escapedPath := escapedRepoPath(path.String())
	query := url.Values{"ref": {ref.String()}}
	routePath := base + "/contents/" + escapedPath
	rawQuery := query.Encode()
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
	return requestSpec{operation: operation, method: "GET", url: requestURL}
}

func graphqlRequest(operation Operation, body []byte) requestSpec {
	return requestSpec{
		operation: operation,
		method:    "POST",
		url:       &url.URL{Scheme: apiScheme, Host: apiHost, Path: "/graphql"},
		body:      body,
		graphql:   true,
	}
}

func repoPath(target domain.Target) (string, error) {
	if !target.Valid() {
		return "", transportError(ErrorInvalidInput, OperationRepository, 0, 0)
	}
	return "/repos/" + url.PathEscape(target.Owner()) + "/" + url.PathEscape(target.Repository()), nil
}

func escapedRepoPath(path string) (string, string) {
	segments := strings.Split(path, "/")
	escaped := make([]string, len(segments))
	for index, segment := range segments {
		escaped[index] = url.PathEscape(segment)
	}
	return path, strings.Join(escaped, "/")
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
