package github

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const (
	testCredentialValue = "synthetic-transport-token-canary"
	testOwnerSHA        = "0123456789abcdef0123456789abcdef01234567"
	testHeadSHA         = "89abcdef0123456789abcdef0123456789abcdef"
)

type transportRoundTripFunc func(*http.Request) (*http.Response, error)

func (roundTrip transportRoundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTrip(request)
}

type syntheticNetworkError struct {
	message   string
	timeout   bool
	temporary bool
}

func (err syntheticNetworkError) Error() string   { return err.message }
func (err syntheticNetworkError) Timeout() bool   { return err.timeout }
func (err syntheticNetworkError) Temporary() bool { return err.temporary }

type recordedRequest struct {
	Method string
	URL    string
	Header http.Header
	Body   []byte
}

func testBudget(t *testing.T) *InvocationBudget {
	t.Helper()
	budget, err := NewInvocationBudget(time.Now().Add(time.Minute))
	if err != nil {
		t.Fatalf("NewInvocationBudget() error = %v", err)
	}
	return budget
}

func testClient(t *testing.T, budget *InvocationBudget, roundTrip transportRoundTripFunc) *Client {
	t.Helper()
	client, err := NewClient(Credential{value: testCredentialValue}, "0.1.0-alpha (development)", budget)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.httpClient = &http.Client{
		Transport: roundTrip,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	client.now = time.Now
	client.sleep = sleepWithContext
	client.jitter = func(time.Duration) time.Duration { return 0 }
	return client
}

func testTarget(t *testing.T) domain.Target {
	t.Helper()
	target, err := domain.NewTarget("Owner", "Repo_Name", 42)
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func successResponse(request *http.Request, body []byte) *http.Response {
	header := make(http.Header)
	header.Set("Content-Type", "application/json")
	return &http.Response{
		StatusCode:    http.StatusOK,
		Header:        header,
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       request,
	}
}

func recordRequest(request *http.Request) (recordedRequest, error) {
	var body []byte
	if request.Body != nil {
		var err error
		body, err = io.ReadAll(request.Body)
		if err != nil {
			return recordedRequest{}, err
		}
	}
	return recordedRequest{Method: request.Method, URL: request.URL.String(), Header: request.Header.Clone(), Body: body}, nil
}

func TestApprovedOperationsConstructOnlyFixedReadRoutes(t *testing.T) {
	target := testTarget(t)
	path, err := domain.NewRepoPath("dir/has ?%#/雪.txt")
	if err != nil {
		t.Fatal(err)
	}
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	var got []recordedRequest
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		recorded, err := recordRequest(request)
		if err != nil {
			return nil, err
		}
		got = append(got, recorded)
		return successResponse(request, []byte(`{"ok":true}`)), nil
	})

	operations := []struct {
		name string
		call func() (Response, error)
		want string
		post bool
	}{
		{name: "repository", call: func() (Response, error) { return client.GetRepository(context.Background(), target) }, want: "https://api.github.com/repos/Owner/Repo_Name"},
		{name: "pull request", call: func() (Response, error) { return client.GetPullRequest(context.Background(), target) }, want: "https://api.github.com/repos/Owner/Repo_Name/pulls/42"},
		{name: "comments first page", call: func() (Response, error) { return client.GetReviewCommentsPage(context.Background(), target, 1) }, want: "https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100"},
		{name: "comments next page", call: func() (Response, error) { return client.GetReviewCommentsPage(context.Background(), target, 2) }, want: "https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100"},
		{name: "comparison", call: func() (Response, error) { return client.GetComparison(context.Background(), target, original, head) }, want: "https://api.github.com/repos/Owner/Repo_Name/compare/" + testOwnerSHA + "..." + testHeadSHA + "?page=1&per_page=1"},
		{name: "contents", call: func() (Response, error) { return client.GetContents(context.Background(), target, path, original) }, want: "https://api.github.com/repos/Owner/Repo_Name/contents/dir/has%20%3F%25%23/%E9%9B%AA.txt?ref=" + testOwnerSHA},
		{name: "commit", call: func() (Response, error) { return client.GetCommit(context.Background(), target, original) }, want: "https://api.github.com/repos/Owner/Repo_Name/git/commits/" + testOwnerSHA},
		{name: "tree", call: func() (Response, error) { return client.GetTree(context.Background(), target, original) }, want: "https://api.github.com/repos/Owner/Repo_Name/git/trees/" + testOwnerSHA},
		{name: "blob", call: func() (Response, error) { return client.GetBlob(context.Background(), target, original) }, want: "https://api.github.com/repos/Owner/Repo_Name/git/blobs/" + testOwnerSHA},
		{name: "review threads", post: true, call: func() (Response, error) { return client.ReviewThreads(context.Background(), target, nil) }, want: "https://api.github.com/graphql"},
		{name: "thread comments", post: true, call: func() (Response, error) {
			return client.ThreadComments(context.Background(), "opaque-thread-node-id", nil)
		}, want: "https://api.github.com/graphql"},
	}

	for index, operation := range operations {
		t.Run(operation.name, func(t *testing.T) {
			response, err := operation.call()
			if err != nil {
				t.Fatalf("operation error = %v", err)
			}
			defer response.Payload.Release()
			request := got[index]
			wantMethod := http.MethodGet
			if operation.post {
				wantMethod = http.MethodPost
			}
			if request.Method != wantMethod || request.URL != operation.want {
				t.Fatalf("request = %s %s, want %s %s", request.Method, request.URL, wantMethod, operation.want)
			}
			if request.Header.Get("Authorization") != "Bearer "+testCredentialValue {
				t.Fatalf("Authorization header = %q", request.Header.Get("Authorization"))
			}
			if request.Header.Get("User-Agent") != "ReviewProof/0.1.0-alpha (development)" {
				t.Fatalf("User-Agent = %q", request.Header.Get("User-Agent"))
			}
			if request.Header.Get("Cookie") != "" {
				t.Fatalf("unexpected Cookie header %q", request.Header.Get("Cookie"))
			}
			if !operation.post {
				if request.Header.Get("Accept") != "application/vnd.github+json" || request.Header.Get("X-GitHub-Api-Version") != "2026-03-10" {
					t.Fatalf("REST contract headers missing: %#v", request.Header)
				}
				if len(request.Body) != 0 {
					t.Fatalf("GET body = %q", request.Body)
				}
			} else {
				if request.Header.Get("Content-Type") != "application/json" || request.Header.Get("Accept") != "application/vnd.github+json" {
					t.Fatalf("GraphQL headers missing: %#v", request.Header)
				}
				if request.Header.Get("X-GitHub-Api-Version") != "" {
					t.Fatalf("GraphQL unexpectedly used the REST API version header")
				}
				if bytes.Contains(request.Body, []byte(testCredentialValue)) {
					t.Fatalf("credential leaked into GraphQL body")
				}
				var body struct {
					Query     string         `json:"query"`
					Variables map[string]any `json:"variables"`
				}
				if err := json.Unmarshal(request.Body, &body); err != nil {
					t.Fatalf("GraphQL body is not JSON: %v", err)
				}
				if !strings.Contains(body.Query, "query ") || strings.Contains(body.Query, "mutation") || !strings.Contains(body.Query, "first: 50") {
					t.Fatalf("GraphQL query is not one of the bounded source-owned queries: %q", body.Query)
				}
			}
		})
	}
	if len(got) != len(operations) {
		t.Fatalf("requests = %d, want %d", len(got), len(operations))
	}
}

func TestExecuteRejectsSpecsOutsideClosedOperationContract(t *testing.T) {
	target := testTarget(t)
	var attempts atomic.Int32
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		attempts.Add(1)
		return successResponse(request, []byte(`{}`)), nil
	})
	tests := []struct {
		name string
		make func() requestSpec
	}{
		{
			name: "unrelated same-host route",
			make: func() requestSpec {
				spec, _ := repositoryRoute(target)
				spec.url.Path = "/repos/Other/Repo_Name"
				spec.url.RawPath = spec.url.Path
				return spec
			},
		},
		{
			name: "userinfo",
			make: func() requestSpec {
				spec, _ := repositoryRoute(target)
				spec.url.User = url.User("synthetic-dispatch-canary")
				return spec
			},
		},
		{
			name: "explicit port",
			make: func() requestSpec {
				spec, _ := repositoryRoute(target)
				spec.url.Host = apiHost + ":443"
				return spec
			},
		},
		{
			name: "method mismatch",
			make: func() requestSpec {
				spec, _ := repositoryRoute(target)
				spec.method = http.MethodPost
				return spec
			},
		},
		{
			name: "GraphQL operation flag mismatch",
			make: func() requestSpec {
				spec, _ := reviewThreadsRoute(target, nil)
				spec.operation = OperationRepository
				return spec
			},
		},
		{
			name: "fragment",
			make: func() requestSpec {
				spec, _ := repositoryRoute(target)
				spec.url.Fragment = "synthetic-dispatch-canary"
				return spec
			},
		},
		{
			name: "unexpected query",
			make: func() requestSpec {
				spec, _ := repositoryRoute(target)
				spec.url.RawQuery = "private=synthetic-dispatch-canary"
				return spec
			},
		},
		{
			name: "GET body",
			make: func() requestSpec {
				spec, _ := repositoryRoute(target)
				spec.body = []byte("synthetic-dispatch-canary")
				return spec
			},
		},
		{
			name: "unapproved GraphQL query bytes",
			make: func() requestSpec {
				spec, _ := reviewThreadsRoute(target, nil)
				spec.body = []byte(`{"query":"query { mutation }","variables":{}}`)
				return spec
			},
		},
		{
			name: "approved GraphQL query with another valid target",
			make: func() requestSpec {
				spec, _ := reviewThreadsRoute(target, nil)
				otherTarget, _ := domain.NewTarget("Other", "Repo_Name", 7)
				otherSpec, _ := reviewThreadsRoute(otherTarget, nil)
				spec.body = otherSpec.body
				return spec
			},
		},
		{
			name: "invalid GraphQL variables",
			make: func() requestSpec {
				spec, _ := reviewThreadsRoute(target, nil)
				spec.body, _ = json.Marshal(map[string]any{
					"query": reviewThreadsQuery,
					"variables": map[string]any{
						"owner":  "../synthetic-dispatch-canary",
						"name":   "Repo_Name",
						"number": 42,
						"cursor": nil,
					},
				})
				return spec
			},
		},
		{
			name: "unknown operation canary",
			make: func() requestSpec {
				spec, _ := repositoryRoute(target)
				spec.operation = Operation("synthetic-dispatch-canary")
				return spec
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			before := attempts.Load()
			_, err := client.execute(context.Background(), test.make(), false)
			if err == nil {
				t.Fatal("forged request specification was dispatched")
			}
			if attempts.Load() != before || client.budget.RequestCount() != int(before) {
				t.Fatalf("rejected specification caused traffic: attempts=%d requests=%d", attempts.Load(), client.budget.RequestCount())
			}
			if strings.Contains(fmt.Sprint(err), "synthetic-dispatch-canary") {
				t.Fatalf("rejected specification leaked its canary: %v", err)
			}
		})
	}
}

func TestTransportErrorAndDiagnosticsNormalizeUntrustedMetadata(t *testing.T) {
	canary := "synthetic-error-metadata-canary"
	err := transportError(ErrorClass(canary), Operation(canary), 10_000, 99)
	var safe *TransportError
	if !errors.As(err, &safe) {
		t.Fatalf("transport error type = %T", err)
	}
	if string(safe.Operation()) != "unknown" || safe.Class() != ErrorInvalidResponse || safe.StatusCode() != 0 || safe.RetryCount() != 2 {
		t.Fatalf("untrusted error metadata was not normalized: op=%q class=%q status=%d retries=%d", safe.Operation(), safe.Class(), safe.StatusCode(), safe.RetryCount())
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", err, safe), canary) {
		t.Fatalf("error formatting leaked metadata canary: %v", err)
	}

	budget := testBudget(t)
	budget.record(RequestDiagnostic{Operation: Operation(canary), StatusCode: 10_000, Retries: 99, ErrorClass: ErrorClass(canary)})
	diagnostic := budget.Diagnostics()[0]
	if string(diagnostic.Operation) != "unknown" || diagnostic.ErrorClass != ErrorInvalidResponse || diagnostic.StatusCode != 0 || diagnostic.Retries != 2 {
		t.Fatalf("untrusted diagnostic metadata was not normalized: %+v", diagnostic)
	}
}

func inspectCommentsLinkMetadata(t *testing.T, response Response) (string, [][]byte, string) {
	t.Helper()
	method := reflect.ValueOf(response).MethodByName("CommentsLinkMetadata")
	if !method.IsValid() {
		t.Fatal("Response does not expose the narrow comments-only Link metadata accessor")
	}
	result := method.Call(nil)
	if len(result) != 1 {
		t.Fatalf("CommentsLinkMetadata returned %d values, want one typed observation", len(result))
	}
	metadata := result[0]
	stateMethod := metadata.MethodByName("State")
	countMethod := metadata.MethodByName("Count")
	valueMethod := metadata.MethodByName("Value")
	if !stateMethod.IsValid() || !countMethod.IsValid() || !valueMethod.IsValid() {
		t.Fatal("comments Link observation lacks State, Count or Value accessors")
	}
	stateResult := stateMethod.Call(nil)
	countResult := countMethod.Call(nil)
	if len(stateResult) != 1 || stateResult[0].Kind() != reflect.String || len(countResult) != 1 || countResult[0].Kind() != reflect.Int {
		t.Fatal("comments Link observation accessors have unexpected types")
	}
	values := make([][]byte, countResult[0].Int())
	for index := range values {
		valueResult := valueMethod.Call([]reflect.Value{reflect.ValueOf(index)})
		if len(valueResult) != 2 || valueResult[0].Kind() != reflect.Slice || valueResult[0].Type().Elem().Kind() != reflect.Uint8 || !valueResult[1].Bool() {
			t.Fatalf("comments Link value %d was not available", index)
		}
		values[index] = append([]byte(nil), valueResult[0].Bytes()...)
	}
	metadataFormatting := fmt.Sprintf("%+v %#v %v", metadata.Interface(), metadata.Interface(), metadata.Interface())
	return stateResult[0].String(), values, metadataFormatting
}

func TestCommentsLinkMetadataIsBoundedAndReleasedWithPayload(t *testing.T) {
	target := testTarget(t)
	link2 := "<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=2>; rel=\"next\""
	link3 := "<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=3>; rel=\"next\""
	canaryLink := "<https://evil.example/private?token=synthetic-link-canary>; rel=\"next\""
	tests := []struct {
		name       string
		links      []string
		wantState  string
		wantValues []string
	}{
		{name: "absent", wantState: "absent"},
		{name: "one valid next page", links: []string{link2}, wantState: "available", wantValues: []string{link2}},
		{name: "multiple values preserved", links: []string{"<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=1>; rel=\"prev\"", link2}, wantState: "available", wantValues: []string{"<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=1>; rel=\"prev\"", link2}},
		{name: "conflicting next pages preserved", links: []string{link2, link3}, wantState: "available", wantValues: []string{link2, link3}},
		{name: "malformed destination preserved for C08 rejection", links: []string{canaryLink}, wantState: "available", wantValues: []string{canaryLink}},
		{name: "oversized metadata is explicit", links: []string{strings.Repeat("x", (4<<10)+1)}, wantState: "invalid"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var attempts atomic.Int32
			client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				attempts.Add(1)
				response := successResponse(request, []byte(`[]`))
				for _, link := range test.links {
					response.Header.Add("Link", link)
				}
				return response, nil
			})
			response, err := client.GetReviewCommentsPage(context.Background(), target, 1)
			if err != nil {
				t.Fatalf("comments page: %v", err)
			}
			state, values, metadataFormatting := inspectCommentsLinkMetadata(t, response)
			if state != test.wantState || len(values) != len(test.wantValues) {
				t.Fatalf("metadata state=%q values=%d, want state=%q values=%d", state, len(values), test.wantState, len(test.wantValues))
			}
			for index, want := range test.wantValues {
				if string(values[index]) != want {
					t.Fatalf("Link value %d = %q, want %q", index, values[index], want)
				}
			}
			if len(test.links) == 1 && test.links[0] == link2 {
				linkTarget := strings.TrimSuffix(strings.TrimPrefix(string(values[0]), "<"), ">; rel=\"next\"")
				page, err := ValidateNextCommentsPage(target, linkTarget)
				if err != nil || page.Page() != 2 {
					t.Fatalf("preserved valid next link page=%d err=%v", page.Page(), err)
				}
			}
			if len(test.links) == 1 && test.links[0] == canaryLink {
				linkTarget := strings.TrimSuffix(strings.TrimPrefix(string(values[0]), "<"), ">; rel=\"next\"")
				if _, err := ValidateNextCommentsPage(target, linkTarget); err == nil || strings.Contains(fmt.Sprint(err), "synthetic-link-canary") {
					t.Fatalf("malicious Link validator error = %v", err)
				}
			}
			formatted := fmt.Sprintf("%+v %#v %v %s", response, response.Payload, response.Payload, metadataFormatting)
			if strings.Contains(formatted, "synthetic-link-canary") {
				t.Fatalf("response formatting leaked Link canary: %s", formatted)
			}
			if attempts.Load() != 1 || client.budget.RequestCount() != 1 {
				t.Fatalf("Link metadata caused follow-up request: attempts=%d requests=%d", attempts.Load(), client.budget.RequestCount())
			}
			response.Payload.Release()
			releasedState, releasedValues, _ := inspectCommentsLinkMetadata(t, response)
			if releasedState != "released" || len(releasedValues) != 0 {
				t.Fatalf("released metadata state=%q values=%d", releasedState, len(releasedValues))
			}
		})
	}
}

func TestGraphQLVariablesRemainDataAndInputIsBounded(t *testing.T) {
	target := testTarget(t)
	cursor := "cursor-canary-01"
	var body []byte
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		body, _ = io.ReadAll(request.Body)
		return successResponse(request, []byte(`{"data":null,"errors":[{"message":"synthetic error"}]}`)), nil
	})
	response, err := client.ReviewThreads(context.Background(), target, &cursor)
	if err != nil {
		t.Fatalf("HTTP 200 GraphQL error envelope should be preserved: %v", err)
	}
	defer response.Payload.Release()
	var envelope map[string]any
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatal(err)
	}
	variables := envelope["variables"].(map[string]any)
	if variables["cursor"] != cursor || variables["owner"] != "Owner" || variables["name"] != "Repo_Name" || variables["number"] != float64(42) {
		t.Fatalf("typed variables = %#v", variables)
	}
	if strings.Contains(string(body), "cursor-canary-01\" )") || strings.Contains(string(body), "mutation") {
		t.Fatalf("caller data changed the fixed GraphQL document: %s", body)
	}

	longCursor := strings.Repeat("x", 4097)
	if _, err := client.ReviewThreads(context.Background(), target, &longCursor); err == nil {
		t.Fatal("oversized cursor was accepted")
	}
	if _, err := client.ThreadComments(context.Background(), "", nil); err == nil {
		t.Fatal("empty thread ID was accepted")
	}
}

func TestInvalidInputsAndUnsafePaginationTargetsDoNotMakeRequests(t *testing.T) {
	var attempts int
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		attempts++
		return successResponse(request, []byte(`{}`)), nil
	})
	validTarget := testTarget(t)
	if _, err := client.GetRepository(context.Background(), domain.Target{}); err == nil {
		t.Fatal("zero target was accepted")
	}
	if _, err := client.GetReviewCommentsPage(context.Background(), validTarget, 0); err == nil {
		t.Fatal("zero comments page was accepted")
	}
	if _, err := client.GetComparison(context.Background(), validTarget, domain.SHA{}, domain.SHA{}); err == nil {
		t.Fatal("zero SHAs were accepted")
	}
	if _, err := client.GetContents(context.Background(), validTarget, domain.RepoPath{}, domain.SHA{}); err == nil {
		t.Fatal("zero path/ref was accepted")
	}
	longPath, err := domain.NewRepoPath(strings.Repeat("雪", 6000))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.GetContents(context.Background(), validTarget, longPath, mustSHA(t, testOwnerSHA)); !HasErrorClass(err, ErrorResourceLimit) {
		t.Fatalf("unbounded escaped request path error = %v", err)
	}
	invalidTargets := []string{
		"http://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=2",
		"https://evil.example/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=2",
		"https://api.github.com.evil.example/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=2",
		"https://user@api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=2",
		"https://api.github.com:443/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=2",
		"https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=2#fragment",
		"//api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=2",
		"https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments/%2e%2e?per_page=100&page=2",
		"https://api.github.com/repos/Owner/Other/pulls/42/comments?per_page=100&page=2",
		"https://api.github.com/repos/Owner/Repo_Name/pulls/43/comments?per_page=100&page=2",
		"https://api.github.com/repos/Owner/Repo_Name/pulls/42%2Fcomments?per_page=100&page=2",
		"https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=2&page=3",
		"https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=10&page=2",
		"https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=0",
		"https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=1000001",
		"https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=2&download_url=https://evil.example",
	}
	for _, raw := range invalidTargets {
		if _, err := ValidateNextCommentsPage(validTarget, raw); err == nil {
			t.Errorf("ValidateNextCommentsPage() accepted %q", raw)
		}
	}
	if attempts != 0 || client.budget.RequestCount() != 0 {
		t.Fatalf("invalid preflight made requests: attempts=%d budget=%d", attempts, client.budget.RequestCount())
	}
	valid, err := ValidateNextCommentsPage(validTarget, "https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=2")
	if err != nil || valid.Page() != 2 {
		t.Fatalf("valid next page = %d, %v", valid.Page(), err)
	}
}

func TestCredentialVersionAndTransportErrorsAreSanitized(t *testing.T) {
	budget := testBudget(t)
	if _, err := NewClient(Credential{}, "0.1.0-alpha", budget); err == nil {
		t.Fatal("missing credential was accepted")
	}
	if _, err := NewClient(Credential{value: testCredentialValue}, "bad\r\nX-Injected: yes", budget); err == nil {
		t.Fatal("header-injecting version was accepted")
	}
	client := testClient(t, budget, func(*http.Request) (*http.Response, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New(testCredentialValue + " synthetic network details")}
	})
	client.sleep = func(context.Context, time.Duration) error { return nil }
	_, err := client.GetRepository(context.Background(), testTarget(t))
	if err == nil || strings.Contains(err.Error(), testCredentialValue) || strings.Contains(err.Error(), "synthetic network details") {
		t.Fatalf("network error was not sanitized: %v", err)
	}
}

func TestRedirectsAreRejectedWithoutASecondRequest(t *testing.T) {
	var attempts int
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		attempts++
		header := make(http.Header)
		header.Set("Location", "https://api.github.com/repos/Owner/Repo_Name")
		return &http.Response{StatusCode: http.StatusFound, Header: header, Body: io.NopCloser(strings.NewReader("ignored")), Request: request}, nil
	})
	_, err := client.GetRepository(context.Background(), testTarget(t))
	if !HasErrorClass(err, ErrorUnsafeRedirect) {
		t.Fatalf("redirect error = %v, want unsafe redirect", err)
	}
	if attempts != 1 || client.budget.RequestCount() != 1 {
		t.Fatalf("redirect generated follow-up traffic: attempts=%d requests=%d", attempts, client.budget.RequestCount())
	}
}

func TestErrorResponseBodyIsCanceledBeforeClose(t *testing.T) {
	var body *closeWaitBody
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		body = &closeWaitBody{ctx: request.Context()}
		return &http.Response{StatusCode: http.StatusForbidden, Header: make(http.Header), Body: body, Request: request}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	target := testTarget(t)
	done := make(chan error, 1)
	go func() {
		_, err := client.GetRepository(ctx, target)
		done <- err
	}()
	select {
	case err := <-done:
		if !HasErrorClass(err, ErrorPermissionDenied) || !body.closed {
			t.Fatalf("error=%v body_closed=%t", err, body.closed)
		}
	case <-time.After(300 * time.Millisecond):
		cancel()
		<-done
		t.Fatal("error response body Close ran before request cancellation")
	}
}

type closeWaitBody struct {
	ctx    context.Context
	closed bool
}

func (*closeWaitBody) Read([]byte) (int, error) { return 0, io.EOF }

func (body *closeWaitBody) Close() error {
	<-body.ctx.Done()
	body.closed = true
	return nil
}

func TestTransportDeadlineErrorsAreTypedAndNotRetried(t *testing.T) {
	var attempts int
	client := testClient(t, testBudget(t), func(*http.Request) (*http.Response, error) {
		attempts++
		return nil, context.DeadlineExceeded
	})
	client.sleep = func(context.Context, time.Duration) error {
		t.Fatal("deadline failure must not sleep for a retry")
		return nil
	}
	_, err := client.GetRepository(context.Background(), testTarget(t))
	if !HasErrorClass(err, ErrorDeadline) || attempts != 1 {
		t.Fatalf("error=%v attempts=%d", err, attempts)
	}
}

func TestPermanentDNSFailureIsNotRetried(t *testing.T) {
	var attempts int
	client := testClient(t, testBudget(t), func(*http.Request) (*http.Response, error) {
		attempts++
		return nil, &net.OpError{
			Op:  "dial",
			Net: "tcp",
			Err: &net.DNSError{Err: "no such host", Name: apiHost, IsNotFound: true},
		}
	})
	client.sleep = func(context.Context, time.Duration) error {
		t.Fatal("permanent DNS failure must not sleep for a retry")
		return nil
	}
	_, err := client.GetRepository(context.Background(), testTarget(t))
	if !HasErrorClass(err, ErrorInvalidResponse) || attempts != 1 {
		t.Fatalf("error=%v attempts=%d, want a single non-retried permanent DNS failure", err, attempts)
	}
}

func TestUnclassifiedNetworkFailureIsNotRetried(t *testing.T) {
	var attempts int
	client := testClient(t, testBudget(t), func(*http.Request) (*http.Response, error) {
		attempts++
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("unclassified network canary")}
	})
	client.sleep = func(context.Context, time.Duration) error {
		t.Fatal("unclassified network failure must not be retried")
		return nil
	}
	_, err := client.GetRepository(context.Background(), testTarget(t))
	if !HasErrorClass(err, ErrorInvalidResponse) || attempts != 1 {
		t.Fatalf("error=%v attempts=%d, want one non-retried unclassified failure", err, attempts)
	}
}

func TestPermanentDNSFailureWrappedByNetOpErrorIsNotRetried(t *testing.T) {
	var attempts int
	client := testClient(t, testBudget(t), func(*http.Request) (*http.Response, error) {
		attempts++
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: apiHost}}
	})
	client.sleep = func(context.Context, time.Duration) error {
		t.Fatal("unclassified permanent DNS failure must not be retried")
		return nil
	}
	_, err := client.GetRepository(context.Background(), testTarget(t))
	if !HasErrorClass(err, ErrorInvalidResponse) || attempts != 1 || client.budget.RequestCount() != 1 {
		t.Fatalf("error=%v attempts=%d requests=%d", err, attempts, client.budget.RequestCount())
	}
}

func TestExplicitTemporaryNetworkFailureCanRecover(t *testing.T) {
	var attempts int
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			return nil, &net.OpError{Op: "read", Net: "tcp", Err: syntheticNetworkError{message: "temporary reset", temporary: true}}
		}
		return successResponse(request, []byte(`{}`)), nil
	})
	client.sleep = func(context.Context, time.Duration) error { return nil }
	response, err := client.GetRepository(context.Background(), testTarget(t))
	if err != nil {
		t.Fatalf("temporary network failure did not recover: %v", err)
	}
	response.Payload.Release()
	if attempts != 2 || response.Retries != 1 || client.budget.RequestCount() != 2 {
		t.Fatalf("attempts=%d retries=%d requests=%d", attempts, response.Retries, client.budget.RequestCount())
	}
}

func TestPermanentServerStatusesAreNotRetried(t *testing.T) {
	for _, status := range []int{http.StatusNotImplemented, http.StatusHTTPVersionNotSupported} {
		t.Run(fmt.Sprintf("status_%d", status), func(t *testing.T) {
			var attempts int
			client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				attempts++
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ignored")), Request: request}, nil
			})
			client.sleep = func(context.Context, time.Duration) error {
				t.Fatal("permanent server status must not be retried")
				return nil
			}
			_, err := client.GetRepository(context.Background(), testTarget(t))
			if !HasErrorClass(err, ErrorInvalidResponse) || attempts != 1 || client.budget.RequestCount() != 1 {
				t.Fatalf("status=%d error=%v attempts=%d requests=%d", status, err, attempts, client.budget.RequestCount())
			}
		})
	}
}

func TestRetryAfterConstrainsTransientServerErrors(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Second)
	for _, test := range []struct {
		name       string
		retryAfter string
		minimum    time.Duration
	}{
		{name: "delta seconds", retryAfter: "5", minimum: 5 * time.Second},
		{name: "HTTP date", retryAfter: start.Add(7 * time.Second).Format(http.TimeFormat), minimum: 7 * time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			budget, err := NewInvocationBudget(start.Add(55 * time.Second))
			if err != nil {
				t.Fatal(err)
			}
			budget.deadline = start.Add(55 * time.Second)
			budget.now = func() time.Time { return start }
			var attempts int
			var waited time.Duration
			client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
				attempts++
				if attempts == 1 {
					header := make(http.Header)
					header.Set("Retry-After", test.retryAfter)
					return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: header, Body: io.NopCloser(strings.NewReader("ignored")), Request: request}, nil
				}
				return successResponse(request, []byte(`{}`)), nil
			})
			client.now = func() time.Time { return start }
			client.sleep = func(_ context.Context, delay time.Duration) error { waited = delay; return nil }
			response, err := client.GetRepository(context.Background(), testTarget(t))
			if err != nil {
				t.Fatalf("503 did not recover: %v", err)
			}
			response.Payload.Release()
			if attempts != 2 || waited < test.minimum {
				t.Fatalf("attempts=%d waited=%s, require at least %s", attempts, waited, test.minimum)
			}
		})
	}
}

func TestRetryAfterServerDelayMustFitSharedRequestWindow(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Second)
	budget, err := NewInvocationBudget(start.Add(22 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	budget.deadline = start.Add(22 * time.Second)
	budget.now = func() time.Time { return start }
	var attempts, sleeps int
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		attempts++
		header := make(http.Header)
		header.Set("Retry-After", "3")
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: header, Body: io.NopCloser(strings.NewReader("ignored")), Request: request}, nil
	})
	client.now = func() time.Time { return start }
	client.sleep = func(context.Context, time.Duration) error { sleeps++; return nil }
	_, err = client.GetRepository(context.Background(), testTarget(t))
	if !HasErrorClass(err, ErrorResourceLimit) || attempts != 1 || sleeps != 0 || budget.RequestCount() != 1 {
		t.Fatalf("error=%v attempts=%d sleeps=%d requests=%d", err, attempts, sleeps, budget.RequestCount())
	}
}

func TestMalformedOrDuplicateRetryAfterOnServerErrorStopsRetry(t *testing.T) {
	for _, test := range []struct {
		name   string
		values []string
	}{
		{name: "malformed", values: []string{"tomorrow"}},
		{name: "negative", values: []string{"-1"}},
		{name: "overflow", values: []string{"999999999999999999999999999999"}},
		{name: "duplicate", values: []string{"5", "6"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var attempts, sleeps int
			client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				attempts++
				header := make(http.Header)
				for _, value := range test.values {
					header.Add("Retry-After", value)
				}
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: header, Body: io.NopCloser(strings.NewReader("ignored")), Request: request}, nil
			})
			client.sleep = func(context.Context, time.Duration) error { sleeps++; return nil }
			_, err := client.GetRepository(context.Background(), testTarget(t))
			if !HasErrorClass(err, ErrorTransientTransport) || attempts != 1 || sleeps != 0 {
				t.Fatalf("error=%v attempts=%d sleeps=%d", err, attempts, sleeps)
			}
		})
	}
}

func TestCancellationAfterDoPrecedesResponseStatusHandling(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var attempts int
	body := &trackingBody{Reader: strings.NewReader("redirect body")}
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		attempts++
		header := make(http.Header)
		header.Set("Location", "https://api.github.com/repos/Owner/Repo_Name")
		return &http.Response{StatusCode: http.StatusFound, Header: header, Body: body, Request: request}, nil
	})
	client.httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		cancel()
		return http.ErrUseLastResponse
	}
	_, err := client.GetRepository(ctx, testTarget(t))
	if !HasErrorClass(err, ErrorCanceled) || attempts != 1 || client.budget.RequestCount() != 1 || !body.closed {
		t.Fatalf("error=%v attempts=%d requests=%d bodyClosed=%t", err, attempts, client.budget.RequestCount(), body.closed)
	}
}

func TestResponseBodyLimitAndClosure(t *testing.T) {
	const responseLimit = int64(8 << 20)
	target := testTarget(t)
	for _, test := range []struct {
		name      string
		size      int
		length    int64
		wantError bool
	}{
		{name: "exact limit", size: int(responseLimit), length: responseLimit},
		{name: "one byte over despite short content length", size: int(responseLimit + 1), length: 1, wantError: true},
		{name: "one byte over chunked", size: int(responseLimit + 1), length: -1, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := &trackingBody{Reader: bytes.NewReader(bytes.Repeat([]byte{'x'}, test.size))}
			client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body, ContentLength: test.length, Request: request}, nil
			})
			response, err := client.GetRepository(context.Background(), target)
			if test.wantError {
				if !HasErrorClass(err, ErrorResourceLimit) {
					t.Fatalf("oversized body error = %v", err)
				}
			} else {
				if err != nil {
					t.Fatalf("exact limit error = %v", err)
				}
				if int64(len(response.Payload.Bytes())) != responseLimit {
					t.Fatalf("payload length = %d, want %d", len(response.Payload.Bytes()), responseLimit)
				}
				response.Payload.Release()
			}
			if !body.closed {
				t.Fatal("response body was not closed")
			}
			if test.wantError && client.budget.RetainedPayloads().Used() != 0 {
				t.Fatalf("failed response retained %d bytes", client.budget.RetainedPayloads().Used())
			}
		})
	}
}

type trackingBody struct {
	io.Reader
	closed bool
}

func (body *trackingBody) Close() error {
	body.closed = true
	return nil
}

func TestErrorStatusesAndRetryAccounting(t *testing.T) {
	target := testTarget(t)
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone} {
		t.Run(fmt.Sprintf("status_%d", status), func(t *testing.T) {
			var attempts int
			client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				attempts++
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(testCredentialValue)), Request: request}, nil
			})
			_, err := client.GetRepository(context.Background(), target)
			if attempts != 1 || client.budget.RequestCount() != 1 {
				t.Fatalf("status %d attempts=%d requests=%d", status, attempts, client.budget.RequestCount())
			}
			if strings.Contains(fmt.Sprint(err), testCredentialValue) {
				t.Fatalf("error response body leaked: %v", err)
			}
			want := map[int]ErrorClass{401: ErrorAuthenticationRejected, 403: ErrorPermissionDenied, 404: ErrorNotFoundOrHidden, 410: ErrorNotFoundOrHidden}[status]
			if !HasErrorClass(err, want) {
				t.Fatalf("status %d error = %v, want %s", status, err, want)
			}
		})
	}

	var attempts int
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		attempts++
		if attempts < 3 {
			return &http.Response{StatusCode: http.StatusInternalServerError, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ignored")), Request: request}, nil
		}
		return successResponse(request, []byte(`{}`)), nil
	})
	client.sleep = func(context.Context, time.Duration) error { return nil }
	response, err := client.GetRepository(context.Background(), target)
	if err != nil {
		t.Fatalf("transient 5xx did not recover: %v", err)
	}
	response.Payload.Release()
	if attempts != 3 || client.budget.RequestCount() != 3 || response.Retries != 2 {
		t.Fatalf("attempts=%d budget=%d retries=%d", attempts, client.budget.RequestCount(), response.Retries)
	}
}

func TestFinalizationReservationProtectsCountAndTime(t *testing.T) {
	target := testTarget(t)
	var attempts int
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		attempts++
		return successResponse(request, []byte(`{}`)), nil
	})
	for range 148 {
		response, err := client.GetRepository(context.Background(), target)
		if err != nil {
			t.Fatalf("ordinary request %d: %v", attempts, err)
		}
		response.Payload.Release()
	}
	if _, err := client.GetRepository(context.Background(), target); !HasErrorClass(err, ErrorResourceLimit) {
		t.Fatalf("ordinary request consumed reserved slot: %v", err)
	}
	for _, call := range []func() (Response, error){
		func() (Response, error) { return client.FinalRepository(context.Background(), target) },
		func() (Response, error) { return client.FinalPullRequest(context.Background(), target) },
	} {
		response, err := call()
		if err != nil {
			t.Fatalf("reserved finalization request: %v", err)
		}
		response.Payload.Release()
	}
	if _, err := client.FinalRepository(context.Background(), target); !HasErrorClass(err, ErrorResourceLimit) {
		t.Fatalf("request 151 was admitted: %v", err)
	}
	if attempts != 150 || client.budget.RequestCount() != 150 {
		t.Fatalf("attempts=%d budget=%d, want 150", attempts, client.budget.RequestCount())
	}

	clock := time.Now()
	shortBudget, err := NewInvocationBudget(clock.Add(10 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	shortBudget.now = func() time.Time { return clock }
	shortClient := testClient(t, shortBudget, func(request *http.Request) (*http.Response, error) {
		attempts++
		return successResponse(request, []byte(`{}`)), nil
	})
	if _, err := shortClient.GetRepository(context.Background(), target); !HasErrorClass(err, ErrorResourceLimit) {
		t.Fatalf("ordinary request entered the protected time window: %v", err)
	}
	if shortBudget.RequestCount() != 0 {
		t.Fatalf("request admitted in finalization time window: %d", shortBudget.RequestCount())
	}
}

func TestFinalizationAdmissionRejectsDuplicateOperationsWithoutStealingSlot(t *testing.T) {
	target := testTarget(t)
	tests := []struct {
		name      string
		first     func(*Client) (Response, error)
		duplicate func(*Client) (Response, error)
		other     func(*Client) (Response, error)
	}{
		{
			name: "duplicate final head",
			first: func(client *Client) (Response, error) {
				return client.FinalPullRequest(context.Background(), target)
			},
			duplicate: func(client *Client) (Response, error) {
				return client.FinalPullRequest(context.Background(), target)
			},
			other: func(client *Client) (Response, error) {
				return client.FinalRepository(context.Background(), target)
			},
		},
		{
			name: "duplicate final visibility",
			first: func(client *Client) (Response, error) {
				return client.FinalRepository(context.Background(), target)
			},
			duplicate: func(client *Client) (Response, error) {
				return client.FinalRepository(context.Background(), target)
			},
			other: func(client *Client) (Response, error) {
				return client.FinalPullRequest(context.Background(), target)
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var attempts int
			client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				attempts++
				return successResponse(request, []byte(`{}`)), nil
			})
			for range ordinaryRequestLimit {
				response, err := client.GetRepository(context.Background(), target)
				if err != nil {
					t.Fatalf("ordinary request: %v", err)
				}
				response.Payload.Release()
			}
			response, err := test.first(client)
			if err != nil {
				t.Fatalf("first finalization: %v", err)
			}
			response.Payload.Release()
			if _, err := test.duplicate(client); !HasErrorClass(err, ErrorResourceLimit) {
				t.Fatalf("duplicate finalization error = %v, want resource limit", err)
			}
			response, err = test.other(client)
			if err != nil {
				t.Fatalf("other required finalization lost its slot: %v", err)
			}
			response.Payload.Release()
			if client.budget.RequestCount() != requestCountLimit || attempts != requestCountLimit {
				t.Fatalf("requests=%d attempts=%d, want %d", client.budget.RequestCount(), attempts, requestCountLimit)
			}
		})
	}
}

func TestConcurrentDuplicateFinalizationCannotStealOtherSlot(t *testing.T) {
	target := testTarget(t)
	var attempts atomic.Int32
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		attempts.Add(1)
		return successResponse(request, []byte(`{}`)), nil
	})
	for range ordinaryRequestLimit {
		response, err := client.GetRepository(context.Background(), target)
		if err != nil {
			t.Fatalf("ordinary request: %v", err)
		}
		response.Payload.Release()
	}

	const callers = 12
	start := make(chan struct{})
	var successes atomic.Int32
	var rejected atomic.Int32
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			response, err := client.FinalRepository(context.Background(), target)
			if err == nil {
				response.Payload.Release()
				successes.Add(1)
				return
			}
			if HasErrorClass(err, ErrorResourceLimit) {
				rejected.Add(1)
				return
			}
			t.Errorf("concurrent finalization error = %v", err)
		}()
	}
	close(start)
	wg.Wait()
	if successes.Load() != 1 || rejected.Load() != callers-1 {
		t.Fatalf("duplicate finalization results: success=%d rejected=%d", successes.Load(), rejected.Load())
	}
	response, err := client.FinalPullRequest(context.Background(), target)
	if err != nil {
		t.Fatalf("concurrent duplicate consumed final head slot: %v", err)
	}
	response.Payload.Release()
	if attempts.Load() != requestCountLimit || client.budget.RequestCount() != requestCountLimit {
		t.Fatalf("attempts=%d requests=%d, want %d", attempts.Load(), client.budget.RequestCount(), requestCountLimit)
	}
}

func TestFinalizationRetriesAreDisabledToProtectRequiredReads(t *testing.T) {
	target := testTarget(t)
	var attempts, sleeps int
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		attempts++
		if request.URL.Path == "/repos/Owner/Repo_Name" {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ignored")), Request: request}, nil
		}
		return successResponse(request, []byte(`{}`)), nil
	})
	client.sleep = func(context.Context, time.Duration) error { sleeps++; return nil }
	if _, err := client.FinalRepository(context.Background(), target); !HasErrorClass(err, ErrorTransientTransport) {
		t.Fatalf("final visibility error = %v, want one failed read", err)
	}
	response, err := client.FinalPullRequest(context.Background(), target)
	if err != nil {
		t.Fatalf("retry consumed the other required finalization slot: %v", err)
	}
	response.Payload.Release()
	if attempts != 2 || sleeps != 0 || client.budget.RequestCount() != 2 {
		t.Fatalf("attempts=%d sleeps=%d requests=%d, want two final reads and no retry", attempts, sleeps, client.budget.RequestCount())
	}
}

func TestRetryAdmissionRechecksCapacityAfterInterveningRequest(t *testing.T) {
	target := testTarget(t)
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return successResponse(request, []byte(`{}`)), nil
	})
	for range ordinaryRequestLimit - 2 {
		response, err := client.GetRepository(context.Background(), target)
		if err != nil {
			t.Fatalf("ordinary request: %v", err)
		}
		response.Payload.Release()
	}
	var attempts int
	client.httpClient.Transport = transportRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ignored")), Request: request}, nil
		}
		return successResponse(request, []byte(`{}`)), nil
	})
	var interleavingErr error
	client.sleep = func(ctx context.Context, _ time.Duration) error {
		response, err := client.GetRepository(ctx, target)
		interleavingErr = err
		if err == nil {
			response.Payload.Release()
		}
		return nil
	}
	_, err := client.GetRepository(context.Background(), target)
	if interleavingErr != nil || !HasErrorClass(err, ErrorResourceLimit) || attempts != 2 || client.budget.RequestCount() != ordinaryRequestLimit {
		t.Fatalf("interleaving=%v error=%v attempts=%d requests=%d", interleavingErr, err, attempts, client.budget.RequestCount())
	}
}

func TestLogicalOperationBlocksAttemptTransitionDuringRetryBackoff(t *testing.T) {
	target := testTarget(t)
	budget := testBudget(t)
	var retryPhase atomic.Bool
	var retryAttempts atomic.Int32
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		if !retryPhase.Load() {
			return successResponse(request, []byte(`{}`)), nil
		}
		if retryAttempts.Add(1) == 1 {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ignored")), Request: request}, nil
		}
		return successResponse(request, []byte(`{}`)), nil
	})
	final, err := client.FinalRepository(context.Background(), target)
	if err != nil {
		t.Fatalf("seed finalization marker: %v", err)
	}
	final.Payload.Release()
	retryPhase.Store(true)

	sleepEntered := make(chan struct{})
	releaseSleep := make(chan struct{})
	client.sleep = func(ctx context.Context, _ time.Duration) error {
		close(sleepEntered)
		select {
		case <-releaseSleep:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	type result struct {
		response Response
		err      error
	}
	done := make(chan result, 1)
	go func() {
		response, callErr := client.GetRepository(context.Background(), target)
		done <- result{response: response, err: callErr}
	}()
	<-sleepEntered

	if budget.RestartFits(context.Background(), 0, 0) {
		t.Error("RestartFits accepted a transition while the logical operation was in retry backoff")
	}
	budget.mu.Lock()
	requestsBefore := budget.requests
	markerBefore := budget.finalizationRequests[OperationRepository]
	restartedBefore := budget.restarted
	budget.mu.Unlock()
	transitionErr := budget.BeginNextAttempt(context.Background(), 0, 0)
	if !HasErrorClass(transitionErr, ErrorResourceLimit) {
		t.Errorf("BeginNextAttempt during backoff error = %v, want resource limit", transitionErr)
	}
	budget.mu.Lock()
	requestsAfter := budget.requests
	markerAfter := budget.finalizationRequests[OperationRepository]
	restartedAfter := budget.restarted
	budget.mu.Unlock()
	if requestsAfter != requestsBefore || markerAfter != markerBefore || restartedAfter != restartedBefore {
		t.Errorf("rejected transition mutated state: requests %d->%d marker %t->%t restarted %t->%t", requestsBefore, requestsAfter, markerBefore, markerAfter, restartedBefore, restartedAfter)
	}

	close(releaseSleep)
	completed := <-done
	if completed.response.Payload != nil {
		completed.response.Payload.Release()
	}
	if completed.err != nil || retryAttempts.Load() != 2 {
		t.Errorf("original retry did not complete before transition: error=%v attempts=%d", completed.err, retryAttempts.Load())
	}
	if transitionErr != nil {
		if err := budget.BeginNextAttempt(context.Background(), 0, 0); err != nil {
			t.Errorf("transition after logical operation completed: %v", err)
		}
	}
}

type blockingReadFailureBody struct {
	ctx                 context.Context
	closeEntered        chan struct{}
	releaseClose        chan struct{}
	canceledBeforeClose atomic.Bool
}

func (*blockingReadFailureBody) Read([]byte) (int, error) {
	return 0, errors.New("synthetic body read failure")
}

func (body *blockingReadFailureBody) Close() error {
	body.canceledBeforeClose.Store(body.ctx.Err() != nil)
	close(body.closeEntered)
	<-body.releaseClose
	return nil
}

func TestLogicalOperationBlocksAttemptTransitionDuringResponseCleanup(t *testing.T) {
	budget := testBudget(t)
	target := testTarget(t)
	closeEntered := make(chan struct{})
	releaseClose := make(chan struct{})
	body := &blockingReadFailureBody{closeEntered: closeEntered, releaseClose: releaseClose}
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		body.ctx = request.Context()
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body, ContentLength: -1, Request: request}, nil
	})
	budget.mu.Lock()
	budget.finalizationRequests[OperationRepository] = true
	budget.mu.Unlock()
	type result struct{ err error }
	done := make(chan result, 1)
	go func() {
		_, err := client.GetRepository(context.Background(), target)
		done <- result{err: err}
	}()
	<-closeEntered
	if !body.canceledBeforeClose.Load() {
		t.Error("attempt context was not canceled before incomplete response Body.Close")
	}
	if budget.RestartFits(context.Background(), 0, 0) {
		t.Error("RestartFits accepted a transition while response cleanup was blocked")
	}
	budget.mu.Lock()
	requestsBefore := budget.requests
	markerBefore := budget.finalizationRequests[OperationRepository]
	restartedBefore := budget.restarted
	budget.mu.Unlock()
	transitionErr := budget.BeginNextAttempt(context.Background(), 0, 0)
	if !HasErrorClass(transitionErr, ErrorResourceLimit) {
		t.Errorf("BeginNextAttempt during response cleanup error = %v, want resource limit", transitionErr)
	}
	budget.mu.Lock()
	requestsAfter := budget.requests
	markerAfter := budget.finalizationRequests[OperationRepository]
	restartedAfter := budget.restarted
	budget.mu.Unlock()
	if requestsAfter != requestsBefore || markerAfter != markerBefore || restartedAfter != restartedBefore {
		t.Errorf("rejected cleanup transition mutated state: requests %d->%d marker %t->%t restarted %t->%t", requestsBefore, requestsAfter, markerBefore, markerAfter, restartedBefore, restartedAfter)
	}
	close(releaseClose)
	completed := <-done
	if !HasErrorClass(completed.err, ErrorInvalidResponse) {
		t.Errorf("failed response cleanup result = %v, want invalid response", completed.err)
	}
	if transitionErr != nil {
		if err := budget.BeginNextAttempt(context.Background(), 0, 0); err != nil {
			t.Errorf("transition after response cleanup completed: %v", err)
		}
	}
}

func assertAttemptTransitionAfterCompletion(t *testing.T, budget *InvocationBudget) {
	t.Helper()
	if err := budget.BeginNextAttempt(context.Background(), 0, 0); err != nil {
		t.Fatalf("attempt transition after completed operation: %v", err)
	}
}

func TestLogicalOperationOwnershipIsReleasedOnAllExitPaths(t *testing.T) {
	target := testTarget(t)
	t.Run("success", func(t *testing.T) {
		budget := testBudget(t)
		client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
			return successResponse(request, []byte(`{}`)), nil
		})
		response, err := client.GetRepository(context.Background(), target)
		if err != nil {
			t.Fatal(err)
		}
		response.Payload.Release()
		assertAttemptTransitionAfterCompletion(t, budget)
	})
	t.Run("admission rejection", func(t *testing.T) {
		budget := testBudget(t)
		client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
			return successResponse(request, []byte(`{}`)), nil
		})
		response, err := client.FinalRepository(context.Background(), target)
		if err != nil {
			t.Fatal(err)
		}
		response.Payload.Release()
		if _, err := client.FinalRepository(context.Background(), target); !HasErrorClass(err, ErrorResourceLimit) {
			t.Fatalf("duplicate final read error = %v", err)
		}
		assertAttemptTransitionAfterCompletion(t, budget)
	})
	t.Run("non-retryable failure", func(t *testing.T) {
		budget := testBudget(t)
		client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ignored")), Request: request}, nil
		})
		if _, err := client.GetRepository(context.Background(), target); !HasErrorClass(err, ErrorNotFoundOrHidden) {
			t.Fatalf("non-retryable result = %v", err)
		}
		assertAttemptTransitionAfterCompletion(t, budget)
	})
	t.Run("retry exhaustion", func(t *testing.T) {
		budget := testBudget(t)
		var attempts int
		client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
			attempts++
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ignored")), Request: request}, nil
		})
		client.sleep = func(context.Context, time.Duration) error { return nil }
		if _, err := client.GetRepository(context.Background(), target); !HasErrorClass(err, ErrorTransientTransport) || attempts != 3 {
			t.Fatalf("retry exhaustion: attempts=%d error=%v", attempts, err)
		}
		assertAttemptTransitionAfterCompletion(t, budget)
	})
	t.Run("backoff cancellation", func(t *testing.T) {
		budget := testBudget(t)
		ctx, cancel := context.WithCancel(context.Background())
		client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ignored")), Request: request}, nil
		})
		client.sleep = func(context.Context, time.Duration) error {
			cancel()
			return context.Canceled
		}
		if _, err := client.GetRepository(ctx, target); !HasErrorClass(err, ErrorCanceled) {
			t.Fatalf("backoff cancellation result = %v", err)
		}
		cancel()
		assertAttemptTransitionAfterCompletion(t, budget)
	})
	t.Run("response-size rejection", func(t *testing.T) {
		budget := testBudget(t)
		body := &trackingBody{Reader: strings.NewReader("ignored")}
		client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body, ContentLength: maxResponsePayloadBytes + 1, Request: request}, nil
		})
		if _, err := client.GetRepository(context.Background(), target); !HasErrorClass(err, ErrorResourceLimit) || !body.closed {
			t.Fatalf("response-size rejection: closed=%t error=%v", body.closed, err)
		}
		assertAttemptTransitionAfterCompletion(t, budget)
	})
	t.Run("retained-budget rejection", func(t *testing.T) {
		budget := testBudget(t)
		lease, err := budget.RetainedPayloads().Reserve(retainedPayloadLimit)
		if err != nil {
			t.Fatal(err)
		}
		client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
			return successResponse(request, []byte(`{}`)), nil
		})
		if _, err := client.GetRepository(context.Background(), target); !HasErrorClass(err, ErrorResourceLimit) {
			t.Fatalf("retained-budget rejection = %v", err)
		}
		lease.Release()
		assertAttemptTransitionAfterCompletion(t, budget)
	})
	t.Run("caller deadline", func(t *testing.T) {
		budget := testBudget(t)
		client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
			return successResponse(request, []byte(`{}`)), nil
		})
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		if _, err := client.GetRepository(ctx, target); !HasErrorClass(err, ErrorDeadline) {
			t.Fatalf("expired caller result = %v", err)
		}
		assertAttemptTransitionAfterCompletion(t, budget)
	})
}

func TestConcurrentLogicalOperationsAndAttemptTransitionsDoNotOverlap(t *testing.T) {
	budget := testBudget(t)
	var exchanges atomic.Int32
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		if exchanges.Add(1) == 1 {
			close(firstEntered)
			<-releaseFirst
		}
		return successResponse(request, []byte(`{}`)), nil
	})
	target := testTarget(t)
	type responseResult struct {
		response Response
		err      error
	}
	firstDone := make(chan responseResult, 1)
	go func() {
		response, err := client.GetRepository(context.Background(), target)
		firstDone <- responseResult{response: response, err: err}
	}()
	<-firstEntered
	if budget.RestartFits(context.Background(), 0, 0) {
		t.Fatal("RestartFits accepted active logical work")
	}

	const workers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	var transitionRejected atomic.Int32
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			err := budget.BeginNextAttempt(context.Background(), 0, 0)
			if HasErrorClass(err, ErrorResourceLimit) {
				transitionRejected.Add(1)
			} else {
				t.Errorf("transition during active work error = %v", err)
			}
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			response, err := client.GetRepository(context.Background(), target)
			if err != nil {
				t.Errorf("concurrent operation error = %v", err)
				return
			}
			response.Payload.Release()
		}()
	}
	close(start)
	wg.Wait()
	if transitionRejected.Load() != workers {
		t.Fatalf("transitions rejected=%d, want %d", transitionRejected.Load(), workers)
	}
	close(releaseFirst)
	first := <-firstDone
	if first.err != nil {
		t.Fatalf("first operation error = %v", first.err)
	}
	first.response.Payload.Release()
	requestsBeforeTransitions := budget.RequestCount()

	start = make(chan struct{})
	var transitionSucceeded atomic.Int32
	var transitionRejectedAfterCompletion atomic.Int32
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			err := budget.BeginNextAttempt(context.Background(), 0, 0)
			if err == nil {
				transitionSucceeded.Add(1)
			} else if HasErrorClass(err, ErrorResourceLimit) {
				transitionRejectedAfterCompletion.Add(1)
			} else {
				t.Errorf("concurrent post-completion transition error = %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if transitionSucceeded.Load() != 1 || transitionRejectedAfterCompletion.Load() != workers-1 {
		t.Fatalf("post-completion transitions: succeeded=%d rejected=%d", transitionSucceeded.Load(), transitionRejectedAfterCompletion.Load())
	}
	if budget.RequestCount() != requestsBeforeTransitions {
		t.Fatalf("attempt transitions changed request count: %d -> %d", requestsBeforeTransitions, budget.RequestCount())
	}
}

func TestValidateNextCommentsPagePageOneReconstructsCanonicalFirstPage(t *testing.T) {
	target := testTarget(t)
	page, err := ValidateNextCommentsPage(target, "https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=1")
	if err != nil || page.Page() != 1 {
		t.Fatalf("page-1 validation = %d, %v", page.Page(), err)
	}
	route, err := commentsRoute(target, page.Page())
	if err != nil || !validateRequestSpec(route) {
		t.Fatalf("canonical page-1 route = %#v, %v", route, err)
	}
	query, err := url.ParseQuery(route.url.RawQuery)
	if err != nil || len(query) != 1 || query.Get("per_page") != "100" {
		t.Fatalf("page-1 canonical query = %q, %v", route.url.RawQuery, err)
	}
	if _, exists := query["page"]; exists {
		t.Fatalf("canonical page 1 contains explicit page parameter: %q", route.url.RawQuery)
	}
}

func TestEarlierContextDeadlineAndRestartFitArePreserved(t *testing.T) {
	start := time.Now()
	budget, err := NewInvocationBudget(start.Add(50 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	budget.deadline = start.Add(20 * time.Second)
	budget.now = func() time.Time { return start }
	if !budget.RestartFits(context.Background(), 10, time.Second) {
		t.Fatal("restart with room for finalization should fit")
	}
	if budget.RestartFits(context.Background(), 149, time.Second) {
		t.Fatal("restart without two finalization slots should not fit")
	}
	if budget.RestartFits(context.Background(), 1, 11*time.Second) {
		t.Fatal("restart that consumes the time reserve should not fit")
	}

	var requestDeadline time.Time
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requestDeadline, _ = request.Context().Deadline()
		return successResponse(request, []byte(`{}`)), nil
	})
	callerDeadline := start.Add(12 * time.Second)
	ctx, cancel := context.WithDeadline(context.Background(), callerDeadline)
	defer cancel()
	response, err := client.GetRepository(ctx, testTarget(t))
	if err != nil {
		t.Fatal(err)
	}
	response.Payload.Release()
	if requestDeadline.After(callerDeadline) {
		t.Fatalf("request deadline %s extended caller deadline %s", requestDeadline, callerDeadline)
	}
}

type invocationAttemptTransitioner interface {
	BeginNextAttempt(context.Context, int, time.Duration) error
}

func beginNextAttempt(budget *InvocationBudget, ctx context.Context, ordinaryRequests int, estimatedDuration time.Duration) error {
	transitioner, ok := any(budget).(invocationAttemptTransitioner)
	if !ok {
		return errors.New("InvocationBudget does not expose the narrow BeginNextAttempt transition")
	}
	return transitioner.BeginNextAttempt(ctx, ordinaryRequests, estimatedDuration)
}

func TestBeginNextAttemptRefreshesFinalizationWithoutResettingInvocationState(t *testing.T) {
	target := testTarget(t)
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		return successResponse(request, []byte(`{}`)), nil
	})
	for _, call := range []func() (Response, error){
		func() (Response, error) { return client.FinalPullRequest(context.Background(), target) },
		func() (Response, error) { return client.FinalRepository(context.Background(), target) },
	} {
		response, err := call()
		if err != nil {
			t.Fatalf("first attempt finalization: %v", err)
		}
		response.Payload.Release()
	}
	retained, err := budget.RetainedPayloads().Reserve(17)
	if err != nil {
		t.Fatal(err)
	}
	originalDeadline := budget.Deadline()
	originalRequests := budget.RequestCount()
	if err := beginNextAttempt(budget, context.Background(), 4, time.Second); err != nil {
		t.Fatalf("valid second attempt transition: %v", err)
	}
	if budget.Deadline() != originalDeadline || budget.RequestCount() != originalRequests || budget.RetainedPayloads().Used() != 17 {
		t.Fatalf("transition reset shared state: deadline=%s requests=%d retained=%d", budget.Deadline(), budget.RequestCount(), budget.RetainedPayloads().Used())
	}
	for _, call := range []func() (Response, error){
		func() (Response, error) { return client.FinalPullRequest(context.Background(), target) },
		func() (Response, error) { return client.FinalRepository(context.Background(), target) },
	} {
		response, err := call()
		if err != nil {
			t.Fatalf("fresh second-attempt finalization reservation: %v", err)
		}
		response.Payload.Release()
	}
	if _, err := client.FinalRepository(context.Background(), target); !HasErrorClass(err, ErrorResourceLimit) {
		t.Fatalf("duplicate second-attempt finalization error = %v", err)
	}
	if err := beginNextAttempt(budget, context.Background(), 0, 0); !HasErrorClass(err, ErrorResourceLimit) {
		t.Fatalf("second restart transition error = %v, want bounded rejection", err)
	}
	retained.Release()
}

func TestBeginNextAttemptHonorsCallerCancellationAndDeadline(t *testing.T) {
	budget := testBudget(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := beginNextAttempt(budget, ctx, 1, time.Second); !HasErrorClass(err, ErrorCanceled) {
		t.Fatalf("canceled transition error = %v", err)
	}
	deadlineCtx, deadlineCancel := context.WithDeadline(context.Background(), time.Now().Add(time.Second))
	defer deadlineCancel()
	if err := beginNextAttempt(budget, deadlineCtx, 1, time.Second); !HasErrorClass(err, ErrorResourceLimit) {
		t.Fatalf("transition that exceeds caller deadline error = %v", err)
	}
	if err := beginNextAttempt(budget, context.Background(), 1, 0); err != nil {
		t.Fatalf("failed transitions consumed the one restart: %v", err)
	}
}

func TestBeginNextAttemptRejectsInsufficientCapacityTimeAndInflightWork(t *testing.T) {
	t.Run("request capacity", func(t *testing.T) {
		budget := testBudget(t)
		budget.mu.Lock()
		budget.requests = requestCountLimit - 1
		budget.mu.Unlock()
		if err := beginNextAttempt(budget, context.Background(), 0, 0); !HasErrorClass(err, ErrorResourceLimit) {
			t.Fatalf("insufficient request capacity error = %v", err)
		}
	})

	t.Run("time reserve", func(t *testing.T) {
		start := time.Now()
		budget, err := NewInvocationBudget(start.Add(30 * time.Second))
		if err != nil {
			t.Fatal(err)
		}
		budget.now = func() time.Time { return start.Add(21 * time.Second) }
		if err := beginNextAttempt(budget, context.Background(), 0, 0); !HasErrorClass(err, ErrorResourceLimit) {
			t.Fatalf("insufficient time reserve error = %v", err)
		}
	})

	t.Run("in-flight request and overlapping transitions", func(t *testing.T) {
		budget := testBudget(t)
		entered := make(chan struct{})
		release := make(chan struct{})
		client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
			close(entered)
			<-release
			return successResponse(request, []byte(`{}`)), nil
		})
		requestDone := make(chan error, 1)
		defer func() {
			select {
			case <-release:
			default:
				close(release)
			}
		}()
		go func() {
			response, err := client.GetRepository(context.Background(), testTarget(t))
			if err == nil {
				response.Payload.Release()
			}
			requestDone <- err
		}()
		<-entered
		if err := beginNextAttempt(budget, context.Background(), 0, 0); !HasErrorClass(err, ErrorResourceLimit) {
			t.Fatalf("transition with in-flight request error = %v", err)
		}
		close(release)
		if err := <-requestDone; err != nil {
			t.Fatal(err)
		}

		const callers = 8
		var successes, rejected atomic.Int32
		start := make(chan struct{})
		var wg sync.WaitGroup
		for range callers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				err := beginNextAttempt(budget, context.Background(), 0, 0)
				if err == nil {
					successes.Add(1)
				} else if HasErrorClass(err, ErrorResourceLimit) {
					rejected.Add(1)
				} else {
					t.Errorf("overlapping transition error = %v", err)
				}
			}()
		}
		close(start)
		wg.Wait()
		if successes.Load() != 1 || rejected.Load() != callers-1 {
			t.Fatalf("transition results: success=%d rejected=%d", successes.Load(), rejected.Load())
		}
	})
}

func TestInvocationBudgetKeepsReviewCommentAdmissionAcrossAttemptRestart(t *testing.T) {
	first, err := NewInvocationBudget(time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	quota := first.ReviewCommentAdmission()
	if quota == nil {
		t.Fatal("invocation returned no review-comment admission")
	}
	for range 1_500 {
		if quota.Admit() != ports.ReviewCommentAdmissionAdmitted {
			t.Fatal("admission refused before the invocation limit")
		}
	}
	if err := first.BeginNextAttempt(context.Background(), 0, 0); err != nil {
		t.Fatalf("BeginNextAttempt() error = %v", err)
	}
	if first.ReviewCommentAdmission() != quota || first.ReviewCommentAdmission().Admitted() != 1_500 {
		t.Fatal("attempt transition replaced or reset the invocation admission")
	}
	second, err := NewInvocationBudget(time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if second.ReviewCommentAdmission() == quota || second.ReviewCommentAdmission().Admitted() != 0 {
		t.Fatal("new invocation reused the prior review-comment admission")
	}
}

func TestRetainedPayloadBudgetIsSharedAndReleaseIsIdempotent(t *testing.T) {
	const total = int64(32 << 20)
	budget := NewPayloadBudget()
	lease, err := budget.Reserve(total)
	if err != nil {
		t.Fatal(err)
	}
	if budget.Used() != total {
		t.Fatalf("used=%d, want %d", budget.Used(), total)
	}
	if _, err := budget.Reserve(1); !HasErrorClass(err, ErrorResourceLimit) {
		t.Fatalf("one byte over retained limit error = %v", err)
	}
	lease.Release()
	lease.Release()
	if budget.Used() != 0 {
		t.Fatalf("double release created/retained capacity: %d", budget.Used())
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	var leases []*PayloadLease
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if next, err := budget.Reserve(1 << 20); err == nil {
				mu.Lock()
				leases = append(leases, next)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	mu.Lock()
	if len(leases) != 32 || budget.Used() != total {
		t.Fatalf("concurrent reservations=%d used=%d", len(leases), budget.Used())
	}
	for _, lease := range leases {
		lease.Release()
	}
	mu.Unlock()
	if budget.Used() != 0 {
		t.Fatalf("release left %d bytes reserved", budget.Used())
	}
}

func TestPayloadLeaseValueCopiesCannotReleaseAnotherOwnersReservation(t *testing.T) {
	const leaseSize = int64(16 << 20)
	budget := NewPayloadBudget()
	first, err := budget.Reserve(leaseSize)
	if err != nil {
		t.Fatal(err)
	}
	second, err := budget.Reserve(leaseSize)
	if err != nil {
		t.Fatal(err)
	}
	firstAlias := *first
	first.Release()
	firstAlias.Release()
	if budget.Used() != leaseSize || second.Size() != leaseSize {
		t.Fatalf("copy release freed the other live lease: used=%d other=%d", budget.Used(), second.Size())
	}
	second.Release()
	if budget.Used() != 0 {
		t.Fatalf("remaining lease release left %d bytes", budget.Used())
	}
}

func TestConcurrentPayloadLeaseAliasGrowAndReleaseIsSafe(t *testing.T) {
	budget := NewPayloadBudget()
	lease, err := budget.Reserve(1)
	if err != nil {
		t.Fatal(err)
	}
	alias := *lease
	start := make(chan struct{})
	var wg sync.WaitGroup
	var growErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		growErr = lease.Grow(1024)
	}()
	go func() {
		defer wg.Done()
		<-start
		alias.Release()
	}()
	close(start)
	wg.Wait()
	if budget.Used() != 0 {
		t.Fatalf("concurrent alias release left %d bytes reserved (grow error=%v)", budget.Used(), growErr)
	}
}

func TestPayloadValueCopiesShareReleaseLifecycle(t *testing.T) {
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		return successResponse(request, []byte("payload-copy-canary")), nil
	})
	response, err := client.GetRepository(context.Background(), testTarget(t))
	if err != nil {
		t.Fatal(err)
	}
	alias := *response.Payload
	otherLease, err := budget.RetainedPayloads().Reserve(100)
	if err != nil {
		t.Fatal(err)
	}
	response.Payload.Release()
	if alias.Bytes() != nil || budget.RetainedPayloads().Used() != otherLease.Size() {
		t.Fatalf("payload copy stayed live after shared release: bytes=%d used=%d other=%d", len(alias.Bytes()), budget.RetainedPayloads().Used(), otherLease.Size())
	}
	alias.Release()
	if alias.Bytes() != nil || budget.RetainedPayloads().Used() != otherLease.Size() {
		t.Fatalf("payload alias retained data or freed another lease: bytes=%d used=%d other=%d", len(alias.Bytes()), budget.RetainedPayloads().Used(), otherLease.Size())
	}
	otherLease.Release()
}

func TestContentsRouteRejectsHugeRawPathBeforeEscaping(t *testing.T) {
	path, err := domain.NewRepoPath(strings.Repeat("?", 2<<20))
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err = contentsRoute(testTarget(t), path, mustSHA(t, testOwnerSHA))
	runtime.ReadMemStats(&after)
	if !HasErrorClass(err, ErrorResourceLimit) {
		t.Fatalf("oversized raw path error = %v", err)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated >= 1<<20 {
		t.Fatalf("oversized raw path allocated %d bytes before rejection", allocated)
	}
}

func TestFailedPayloadLeaseGrowthPreservesExistingAndOtherOwnership(t *testing.T) {
	budget := NewPayloadBudget()
	first, err := budget.Reserve(1)
	if err != nil {
		t.Fatal(err)
	}
	other, err := budget.Reserve(retainedPayloadLimit - 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Grow(1); !HasErrorClass(err, ErrorResourceLimit) {
		t.Fatalf("over-budget grow error = %v", err)
	}
	if first.Size() != 1 || other.Size() != retainedPayloadLimit-1 || budget.Used() != retainedPayloadLimit {
		t.Fatalf("failed growth changed ownership: first=%d other=%d used=%d", first.Size(), other.Size(), budget.Used())
	}
	first.Release()
	if budget.Used() != retainedPayloadLimit-1 {
		t.Fatalf("first release changed the other lease: %d", budget.Used())
	}
	other.Release()
}

type repeatedByteReader struct{ remaining int }

func (reader *repeatedByteReader) Read(destination []byte) (int, error) {
	if reader.remaining == 0 {
		return 0, io.EOF
	}
	count := len(destination)
	if count > reader.remaining {
		count = reader.remaining
	}
	for index := 0; index < count; index++ {
		destination[index] = 'x'
	}
	reader.remaining -= count
	return count, nil
}

func (*repeatedByteReader) Close() error { return nil }

func TestResponseRetainsAccountForBackingCapacityAndSharedPayloadLimit(t *testing.T) {
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: &repeatedByteReader{remaining: 17}, ContentLength: 17, Request: request}, nil
	})
	response, err := client.GetRepository(context.Background(), testTarget(t))
	if err != nil {
		t.Fatal(err)
	}
	backingCapacity := int64(cap(response.Payload.Bytes()))
	if budget.RetainedPayloads().Used() != backingCapacity || backingCapacity < int64(len(response.Payload.Bytes())) {
		t.Fatalf("retained=%d backing capacity=%d length=%d", budget.RetainedPayloads().Used(), backingCapacity, len(response.Payload.Bytes()))
	}
	response.Payload.Release()
	if budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("release left backing reservation %d", budget.RetainedPayloads().Used())
	}

	const responseLimit = 8 << 20
	sharedBudget := testBudget(t)
	sharedClient := testClient(t, sharedBudget, func(request *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: &repeatedByteReader{remaining: responseLimit}, ContentLength: responseLimit, Request: request}, nil
	})
	responses := make([]Response, 0, 4)
	for range 4 {
		response, err := sharedClient.GetRepository(context.Background(), testTarget(t))
		if err != nil {
			t.Fatalf("retained response: %v", err)
		}
		responses = append(responses, response)
	}
	if sharedBudget.RetainedPayloads().Used() != retainedPayloadLimit {
		t.Fatalf("four maximum payloads retained %d bytes, want %d", sharedBudget.RetainedPayloads().Used(), retainedPayloadLimit)
	}
	if _, err := sharedClient.GetRepository(context.Background(), testTarget(t)); !HasErrorClass(err, ErrorResourceLimit) {
		t.Fatalf("payload over shared retained limit error = %v", err)
	}
	responses[0].Payload.Release()
	if sharedBudget.RetainedPayloads().Used() != retainedPayloadLimit-(8<<20) {
		t.Fatalf("releasing one response left %d bytes", sharedBudget.RetainedPayloads().Used())
	}
	for index := 1; index < len(responses); index++ {
		responses[index].Payload.Release()
	}
}

func TestConcurrentRequestAdmissionNeverConsumesFinalizationReserve(t *testing.T) {
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		return successResponse(request, []byte(`{}`)), nil
	})
	target := testTarget(t)
	var wg sync.WaitGroup
	var success int
	var mu sync.Mutex
	for range 300 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			response, err := client.GetRepository(context.Background(), target)
			if err == nil {
				response.Payload.Release()
				mu.Lock()
				success++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if success != 148 || budget.RequestCount() != 148 {
		t.Fatalf("ordinary concurrent admissions success=%d request_count=%d", success, budget.RequestCount())
	}
}

func TestHeaderEnvironmentAndTransportPolicyArePinned(t *testing.T) {
	transport := newProductionHTTPTransport()
	if transport.Proxy != nil {
		t.Fatal("production transport must not use an environment proxy")
	}
	if transport.DisableKeepAlives != true || len(transport.TLSNextProto) != 0 {
		t.Fatal("production transport must prevent connection reuse and automatic replay")
	}
	if transport.TLSClientConfig == nil || transport.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("TLS verification is disabled")
	}
	if transport.TLSClientConfig.RootCAs != nil {
		t.Fatal("production TLS roots must come from the operating system trust store")
	}
	if transport.MaxResponseHeaderBytes <= 0 || transport.MaxResponseHeaderBytes > 64<<10 {
		t.Fatalf("response header limit = %d", transport.MaxResponseHeaderBytes)
	}
}

func TestTLSVerificationRejectsUntrustedAndWrongHostCertificates(t *testing.T) {
	for _, test := range []struct {
		name     string
		dnsName  string
		trusted  bool
		wantPass bool
	}{
		{name: "untrusted certificate", dnsName: "api.github.com", trusted: false},
		{name: "trusted matching test certificate", dnsName: "api.github.com", trusted: true, wantPass: true},
		{name: "trusted hostname mismatch", dnsName: "wrong.example", trusted: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			certificate, roots := selfSignedAPICertificate(t, test.dnsName)
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.Host != "api.github.com" {
					t.Errorf("TLS test request host = %q", request.Host)
				}
				writer.Header().Set("Content-Type", "application/json")
				writer.WriteHeader(http.StatusOK)
				_, _ = writer.Write([]byte(`{}`))
			}))
			server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
			server.StartTLS()
			t.Cleanup(server.Close)

			transport := newProductionHTTPTransport()
			localAddress := server.Listener.Addr().String()
			dialer := &net.Dialer{}
			transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, localAddress)
			}
			if test.trusted {
				transport.TLSClientConfig.RootCAs = roots
			}
			budget := testBudget(t)
			client := testClient(t, budget, func(*http.Request) (*http.Response, error) {
				return nil, errors.New("unexpected RoundTripper")
			})
			client.httpClient = &http.Client{
				Transport: transport,
				CheckRedirect: func(*http.Request, []*http.Request) error {
					return http.ErrUseLastResponse
				},
			}

			response, err := client.GetRepository(context.Background(), testTarget(t))
			if test.wantPass {
				if err != nil {
					t.Fatalf("trusted test certificate rejected: %v", err)
				}
				response.Payload.Release()
				return
			}
			if !HasErrorClass(err, ErrorTransportSecurity) {
				t.Fatalf("TLS failure error = %v, want permanent transport security failure", err)
			}
			if budget.RequestCount() != 1 {
				t.Fatalf("permanent TLS failure attempts = %d, want one", budget.RequestCount())
			}
		})
	}
}

func selfSignedAPICertificate(t *testing.T, dnsName string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: dnsName},
		DNSNames:              []string{dnsName},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &privateKey.PublicKey, privateKey)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := tls.X509KeyPair(
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
	)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(parsed)
	return certificate, roots
}

func TestUnsupportedContentEncodingIsRejectedAndBodyClosed(t *testing.T) {
	body := &trackingBody{Reader: strings.NewReader("compressed-canary")}
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		header := make(http.Header)
		header.Set("Content-Encoding", "gzip")
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: body, ContentLength: -1, Request: request}, nil
	})
	_, err := client.GetRepository(context.Background(), testTarget(t))
	if !HasErrorClass(err, ErrorInvalidResponse) || !body.closed {
		t.Fatalf("unsupported encoding error=%v body_closed=%t", err, body.closed)
	}
	if client.budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("unsupported body retained %d bytes", client.budget.RetainedPayloads().Used())
	}
}

func TestCancellationDuringBodyReadClosesAndReleasesPayload(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	body := &cancelOnReadBody{cancel: cancel}
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body, ContentLength: -1, Request: request}, nil
	})
	_, err := client.GetRepository(ctx, testTarget(t))
	if !HasErrorClass(err, ErrorCanceled) {
		t.Fatalf("body cancellation error = %v", err)
	}
	if !body.closed || client.budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("body_closed=%t retained=%d", body.closed, client.budget.RetainedPayloads().Used())
	}
}

func TestErrorResponseCloseCancelsBeforeUnboundedDrain(t *testing.T) {
	certificate, roots := selfSignedAPICertificate(t, "api.github.com")
	var bytesWritten atomic.Int64
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusForbidden)
		flusher, _ := writer.(http.Flusher)
		chunk := bytes.Repeat([]byte{'x'}, 32<<10)
		for {
			if _, err := writer.Write(chunk); err != nil {
				return
			}
			bytesWritten.Add(int64(len(chunk)))
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
	server.StartTLS()
	t.Cleanup(server.Close)

	transport := newProductionHTTPTransport()
	transport.TLSClientConfig.RootCAs = roots
	localAddress := server.Listener.Addr().String()
	dialer := &net.Dialer{}
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, localAddress)
	}
	client := testClient(t, testBudget(t), func(*http.Request) (*http.Response, error) {
		return nil, errors.New("unexpected RoundTripper")
	})
	client.httpClient = &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	target := testTarget(t)
	done := make(chan error, 1)
	go func() {
		_, err := client.GetRepository(ctx, target)
		done <- err
	}()
	select {
	case err := <-done:
		if !HasErrorClass(err, ErrorPermissionDenied) {
			t.Fatalf("streaming 403 error = %v", err)
		}
	case <-time.After(2 * time.Second):
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("canceling the request did not stop response cleanup")
		}
		t.Fatalf("error response cleanup waited while draining the upstream body (%d bytes)", bytesWritten.Load())
	}
}

type cancelOnReadBody struct {
	cancel context.CancelFunc
	closed bool
}

func (body *cancelOnReadBody) Read([]byte) (int, error) {
	body.cancel()
	return 0, context.Canceled
}

func (body *cancelOnReadBody) Close() error {
	body.closed = true
	return nil
}

func TestHTTPDateRateLimitAndCombinedWaitConstraints(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Second)
	budget, err := NewInvocationBudget(start.Add(55 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	budget.deadline = start.Add(55 * time.Second)
	budget.now = func() time.Time { return start }
	var attempts int
	var slept time.Duration
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			header := make(http.Header)
			header.Set("Retry-After", start.Add(3*time.Second).Format(http.TimeFormat))
			header.Set("X-RateLimit-Remaining", "0")
			header.Set("X-RateLimit-Reset", fmt.Sprint(start.Add(5*time.Second).Unix()))
			return &http.Response{StatusCode: http.StatusForbidden, Header: header, Body: io.NopCloser(strings.NewReader("ignored")), Request: request}, nil
		}
		return successResponse(request, []byte(`{}`)), nil
	})
	client.now = func() time.Time { return start }
	client.sleep = func(_ context.Context, delay time.Duration) error {
		slept = delay
		start = start.Add(delay)
		return nil
	}
	response, err := client.GetRepository(context.Background(), testTarget(t))
	if err != nil {
		t.Fatalf("explicit rate-limited 403 did not recover: %v", err)
	}
	response.Payload.Release()
	if attempts != 2 || slept < 5*time.Second {
		t.Fatalf("attempts=%d slept=%s, want two attempts and both server waits", attempts, slept)
	}
}

func TestMalformedAndDistantRateHeadersDoNotSleepOrRetry(t *testing.T) {
	start := time.Now().UTC()
	for _, test := range []struct {
		name       string
		retryAfter string
		reset      string
		remaining  string
	}{
		{name: "negative delta", retryAfter: "-1"},
		{name: "overflowing delta", retryAfter: "999999999999999999999999999999"},
		{name: "malformed date", retryAfter: "tomorrow"},
		{name: "distant date", retryAfter: start.Add(25 * time.Hour).Format(time.RFC1123)},
		{name: "overflowing reset", remaining: "0", reset: "999999999999999999999999999999"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var attempts, sleeps int
			client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				attempts++
				header := make(http.Header)
				if test.retryAfter != "" {
					header.Set("Retry-After", test.retryAfter)
				}
				if test.remaining != "" {
					header.Set("X-RateLimit-Remaining", test.remaining)
					header.Set("X-RateLimit-Reset", test.reset)
				}
				return &http.Response{StatusCode: http.StatusTooManyRequests, Header: header, Body: io.NopCloser(strings.NewReader("ignored")), Request: request}, nil
			})
			client.sleep = func(context.Context, time.Duration) error { sleeps++; return nil }
			_, err := client.GetRepository(context.Background(), testTarget(t))
			if !HasErrorClass(err, ErrorRateLimited) || attempts != 1 || sleeps != 0 {
				t.Fatalf("error=%v attempts=%d sleeps=%d", err, attempts, sleeps)
			}
		})
	}
}

func TestSetCookieIsNotPersistedAcrossRequests(t *testing.T) {
	var requests []recordedRequest
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		recorded, err := recordRequest(request)
		if err != nil {
			return nil, err
		}
		requests = append(requests, recorded)
		response := successResponse(request, []byte(`{}`))
		response.Header.Set("Set-Cookie", "session=synthetic-cookie-canary; Path=/")
		return response, nil
	})
	for range 2 {
		response, err := client.GetRepository(context.Background(), testTarget(t))
		if err != nil {
			t.Fatal(err)
		}
		response.Payload.Release()
	}
	if len(requests) != 2 || requests[0].Header.Get("Cookie") != "" || requests[1].Header.Get("Cookie") != "" {
		t.Fatalf("cookie state crossed requests: %#v", requests)
	}
}

func TestRedactedTransportErrorHasOnlyFixedMetadata(t *testing.T) {
	client := testClient(t, testBudget(t), func(*http.Request) (*http.Response, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("token=" + testCredentialValue + " url=https://api.github.com/private?secret=canary")}
	})
	_, err := client.GetRepository(context.Background(), testTarget(t))
	var safe *TransportError
	if !errors.As(err, &safe) {
		t.Fatalf("error type = %T, want *TransportError", err)
	}
	formatted := fmt.Sprintf("%+v %#v", err, client)
	for _, canary := range []string{testCredentialValue, "private", "secret=canary", "api.github.com"} {
		if strings.Contains(formatted, canary) {
			t.Fatalf("sanitized formatting leaked %q: %s", canary, formatted)
		}
	}
	if safe.Operation() != OperationRepository || safe.Class() != ErrorInvalidResponse || safe.RetryCount() != 0 {
		t.Fatalf("safe error metadata = operation %q class %q retries %d", safe.Operation(), safe.Class(), safe.RetryCount())
	}
}

func TestPaginationValidatorRejectsAmbiguousEscapedPathsAndQueries(t *testing.T) {
	target := testTarget(t)
	bad := []string{
		"https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100", // required value is present but query ordering is harmless
	}
	for _, raw := range bad {
		if _, err := ValidateNextCommentsPage(target, raw); err != nil {
			t.Fatalf("query ordering should not affect validation: %v", err)
		}
	}
	for _, raw := range []string{
		"https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments/%2fextra?per_page=100&page=2",
		"https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments/../comments?per_page=100&page=2",
		"https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=2&x=1",
		"https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=%2B2",
		"https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=999999999999999999999999999999",
		"https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=" + strings.Repeat("0", 5000) + "2",
	} {
		if _, err := ValidateNextCommentsPage(target, raw); err == nil {
			t.Errorf("accepted ambiguous pagination URL %q", raw)
		}
	}
}

func mustSHA(t *testing.T, value string) domain.SHA {
	t.Helper()
	sha, err := domain.ParseSHA(value)
	if err != nil {
		t.Fatal(err)
	}
	return sha
}

func TestAPIResponseVersionMismatchRequiresExplicitHeader(t *testing.T) {
	for _, test := range []struct {
		name   string
		header string
		want   ErrorClass
	}{
		{name: "explicit selected version", header: "2022-11-28", want: ErrorUnsupportedAPIVersion},
		{name: "missing evidence", header: "", want: ErrorInvalidResponse},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				header := make(http.Header)
				if test.header != "" {
					header.Set("X-GitHub-Api-Version-Selected", test.header)
				}
				return &http.Response{StatusCode: http.StatusBadRequest, Header: header, Body: io.NopCloser(strings.NewReader("unsupported API version token=" + testCredentialValue)), Request: request}, nil
			})
			_, err := client.GetRepository(context.Background(), testTarget(t))
			if !HasErrorClass(err, test.want) {
				t.Fatalf("error = %v, want class %s", err, test.want)
			}
			if strings.Contains(fmt.Sprint(err), testCredentialValue) {
				t.Fatalf("error leaked response body: %v", err)
			}
		})
	}
}

func TestRateLimitRetryAfterAndHTTPDateAreHonored(t *testing.T) {
	start := time.Now()
	budget := testBudget(t)
	budget.deadline = start.Add(55 * time.Second)
	budget.now = func() time.Time { return start }
	var sleeps []time.Duration
	var attempts int
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			header := make(http.Header)
			header.Set("Retry-After", "2")
			header.Set("X-RateLimit-Remaining", "0")
			header.Set("X-RateLimit-Reset", fmt.Sprint(start.Add(time.Second).Unix()))
			return &http.Response{StatusCode: http.StatusTooManyRequests, Header: header, Body: io.NopCloser(strings.NewReader("private message")), Request: request}, nil
		}
		return successResponse(request, []byte(`{}`)), nil
	})
	client.sleep = func(ctx context.Context, delay time.Duration) error {
		sleeps = append(sleeps, delay)
		start = start.Add(delay)
		return ctx.Err()
	}
	client.now = func() time.Time { return start }
	response, err := client.GetRepository(context.Background(), testTarget(t))
	if err != nil {
		t.Fatalf("rate limit did not recover: %v", err)
	}
	response.Payload.Release()
	if attempts != 2 || len(sleeps) != 1 || sleeps[0] < 2*time.Second {
		t.Fatalf("attempts=%d sleeps=%v", attempts, sleeps)
	}
}

func TestRetryStopsWhenDelayCannotFitOrContextCancels(t *testing.T) {
	start := time.Now()
	budget, err := NewInvocationBudget(start.Add(11 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	budget.deadline = start.Add(11 * time.Second)
	budget.now = func() time.Time { return start }
	var attempts int
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		attempts++
		header := make(http.Header)
		header.Set("Retry-After", "2")
		return &http.Response{StatusCode: http.StatusTooManyRequests, Header: header, Body: io.NopCloser(strings.NewReader("ignored")), Request: request}, nil
	})
	client.now = func() time.Time { return start }
	_, err = client.GetRepository(context.Background(), testTarget(t))
	if !HasErrorClass(err, ErrorRateLimited) || attempts != 1 {
		t.Fatalf("delay-fit result error=%v attempts=%d", err, attempts)
	}

	var cancelAttempts int
	ctx, cancel := context.WithCancel(context.Background())
	cancelClient := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		cancelAttempts++
		return &http.Response{StatusCode: http.StatusInternalServerError, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ignored")), Request: request}, nil
	})
	cancelClient.sleep = func(ctx context.Context, _ time.Duration) error {
		cancel()
		return ctx.Err()
	}
	_, err = cancelClient.GetRepository(ctx, testTarget(t))
	if !HasErrorClass(err, ErrorCanceled) || cancelAttempts != 1 {
		t.Fatalf("cancellation result error=%v attempts=%d", err, cancelAttempts)
	}
}
