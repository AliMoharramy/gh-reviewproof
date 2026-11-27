package github

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

const (
	maxResponsePayloadBytes = int64(8 << 20)
	maxResponseHeaderBytes  = int64(64 << 10)
	maxCredentialBytes      = 4096
	readChunkBytes          = 32 << 10
)

// Client is a fixed-destination GitHub transport. Its public methods expose
// only the approved read operations; it has no arbitrary URL or method API.
type Client struct {
	credential Credential
	version    string
	budget     *InvocationBudget
	httpClient *http.Client
	now        func() time.Time
	sleep      func(context.Context, time.Duration) error
	jitter     func(time.Duration) time.Duration
}

// NewClient creates a production client for api.github.com using a validated
// C05 credential, a trusted application version, and a shared invocation
// budget. It does not accept a destination, proxy, transport or header override.
func NewClient(credential Credential, version string, budget *InvocationBudget) (*Client, error) {
	if budget == nil || !validUserAgentVersion(version) {
		return nil, transportError(ErrorInvalidInput, OperationBudget, 0, 0)
	}
	value := readCredentialValue(credential)
	if !validCredential(value) {
		return nil, transportError(ErrorAuthenticationMissing, OperationBudget, 0, 0)
	}
	return &Client{
		credential: credential,
		version:    version,
		budget:     budget,
		httpClient: newProductionHTTPClient(),
		now:        time.Now,
		sleep:      sleepWithContext,
		jitter:     randomJitter,
	}, nil
}

func (client *Client) String() string { return "GitHubClient(<credential redacted>)" }

func (client *Client) GoString() string { return client.String() }

func (client *Client) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, client.String())
}

// Response contains a successful HTTP status, the bounded response payload,
// and sanitized per-operation evidence. Call Payload.Release when ownership
// of the response bytes is no longer needed.
type Response struct {
	Operation  Operation
	StatusCode int
	Retries    int
	Latency    time.Duration
	Payload    *Payload
}

// Payload owns a response byte slice and its retained-budget lease.
type Payload struct {
	mu       sync.RWMutex
	data     []byte
	lease    *PayloadLease
	released bool
}

// Bytes returns the payload while the caller owns it. Do not use the returned
// slice after Release, and do not release concurrently with reading it.
func (payload *Payload) Bytes() []byte {
	if payload == nil {
		return nil
	}
	payload.mu.RLock()
	defer payload.mu.RUnlock()
	return payload.data
}

// Release clears the owned response bytes and returns their shared budget.
func (payload *Payload) Release() {
	if payload == nil {
		return
	}
	payload.mu.Lock()
	defer payload.mu.Unlock()
	if payload.released {
		return
	}
	for index := range payload.data {
		payload.data[index] = 0
	}
	payload.data = nil
	if payload.lease != nil {
		payload.lease.Release()
	}
	payload.released = true
}

func (payload *Payload) String() string {
	if payload == nil {
		return "Payload(<nil>)"
	}
	return "Payload(<bounded bytes>)"
}

func (payload *Payload) GoString() string { return payload.String() }

func (payload *Payload) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, payload.String())
}

// GetRepository performs GET /repos/{owner}/{repo}.
func (client *Client) GetRepository(ctx context.Context, target domain.Target) (Response, error) {
	spec, err := repositoryRoute(target)
	if err != nil {
		return Response{}, err
	}
	return client.execute(ctx, spec, false)
}

// FinalRepository performs the repository visibility read using reserved
// finalization capacity.
func (client *Client) FinalRepository(ctx context.Context, target domain.Target) (Response, error) {
	spec, err := repositoryRoute(target)
	if err != nil {
		return Response{}, err
	}
	return client.execute(ctx, spec, true)
}

// GetPullRequest performs GET /repos/{owner}/{repo}/pulls/{number}.
func (client *Client) GetPullRequest(ctx context.Context, target domain.Target) (Response, error) {
	spec, err := pullRequestRoute(target)
	if err != nil {
		return Response{}, err
	}
	return client.execute(ctx, spec, false)
}

// FinalPullRequest performs the final head identity read using reserved
// finalization capacity.
func (client *Client) FinalPullRequest(ctx context.Context, target domain.Target) (Response, error) {
	spec, err := pullRequestRoute(target)
	if err != nil {
		return Response{}, err
	}
	return client.execute(ctx, spec, true)
}

// GetReviewCommentsPage reads one validated REST comments page. Pagination
// collection and loop detection belong to the later adapter task.
func (client *Client) GetReviewCommentsPage(ctx context.Context, target domain.Target, page int) (Response, error) {
	spec, err := commentsRoute(target, page)
	if err != nil {
		return Response{}, err
	}
	return client.execute(ctx, spec, false)
}

// GetComparison performs only the approved first-page comparison request.
func (client *Client) GetComparison(ctx context.Context, target domain.Target, original, head domain.SHA) (Response, error) {
	spec, err := compareRoute(target, original, head)
	if err != nil {
		return Response{}, err
	}
	return client.execute(ctx, spec, false)
}

// GetContents reads a path at a full immutable commit SHA.
func (client *Client) GetContents(ctx context.Context, target domain.Target, path domain.RepoPath, ref domain.SHA) (Response, error) {
	spec, err := contentsRoute(target, path, ref)
	if err != nil {
		return Response{}, err
	}
	return client.execute(ctx, spec, false)
}

// GetCommit reads a Git commit object by full SHA.
func (client *Client) GetCommit(ctx context.Context, target domain.Target, sha domain.SHA) (Response, error) {
	spec, err := gitObjectRoute(target, sha, OperationCommit)
	if err != nil {
		return Response{}, err
	}
	return client.execute(ctx, spec, false)
}

// GetTree reads a non-recursive Git tree object by full SHA.
func (client *Client) GetTree(ctx context.Context, target domain.Target, sha domain.SHA) (Response, error) {
	spec, err := gitObjectRoute(target, sha, OperationTree)
	if err != nil {
		return Response{}, err
	}
	return client.execute(ctx, spec, false)
}

// GetBlob reads a Git blob by full SHA. The caller owns proof that provider
// metadata authorized this blob identity.
func (client *Client) GetBlob(ctx context.Context, target domain.Target, sha domain.SHA) (Response, error) {
	spec, err := gitObjectRoute(target, sha, OperationBlob)
	if err != nil {
		return Response{}, err
	}
	return client.execute(ctx, spec, false)
}

// ReviewThreads dispatches the fixed, read-only ReviewThreads GraphQL query.
func (client *Client) ReviewThreads(ctx context.Context, target domain.Target, cursor *string) (Response, error) {
	spec, err := reviewThreadsRoute(target, cursor)
	if err != nil {
		return Response{}, err
	}
	return client.execute(ctx, spec, false)
}

// ThreadComments dispatches the fixed nested-comment GraphQL query for an
// opaque PullRequestReviewThread node ID.
func (client *Client) ThreadComments(ctx context.Context, threadID string, cursor *string) (Response, error) {
	spec, err := threadCommentsRoute(threadID, cursor)
	if err != nil {
		return Response{}, err
	}
	return client.execute(ctx, spec, false)
}

func (client *Client) execute(ctx context.Context, spec requestSpec, finalization bool) (Response, error) {
	if client == nil || ctx == nil || client.budget == nil || client.httpClient == nil || !validOperation(spec.operation) ||
		spec.url == nil || spec.url.Scheme != apiScheme || spec.url.Host != apiHost || (spec.method != http.MethodGet && !spec.graphql) ||
		(spec.graphql && (spec.method != http.MethodPost || spec.url.Path != "/graphql" || len(spec.body) == 0 || len(spec.body) > maxGraphQLRequestBytes)) {
		return Response{}, transportError(ErrorUnsafeDestination, spec.operation, 0, 0)
	}
	if class := contextErrorClass(ctx.Err()); class != "" {
		return Response{}, transportError(class, spec.operation, 0, 0)
	}
	token := readCredentialValue(client.credential)
	if !validCredential(token) {
		return Response{}, transportError(ErrorAuthenticationMissing, spec.operation, 0, 0)
	}
	if spec.graphql && spec.operation != OperationReviewThreads && spec.operation != OperationThreadComments {
		return Response{}, transportError(ErrorUnsafeDestination, spec.operation, 0, 0)
	}
	if !spec.graphql && spec.method != http.MethodGet {
		return Response{}, transportError(ErrorUnsafeDestination, spec.operation, 0, 0)
	}

	for retries := 0; retries <= 2; retries++ {
		request, err := newRequest(ctx, spec, client.version, token)
		if err != nil {
			return Response{}, transportError(ErrorUnsafeDestination, spec.operation, 0, retries)
		}
		admission, err := client.budget.admit(ctx, spec.operation, finalization, retries > 0)
		if err != nil {
			return Response{}, withRetryCount(err, retries)
		}
		request = request.WithContext(admission.ctx)
		started := client.currentTime()
		if class := contextErrorClass(admission.ctx.Err()); class != "" {
			latency := elapsed(started, client.currentTime())
			client.budget.record(RequestDiagnostic{Operation: spec.operation, Retries: retries, Latency: latency, ErrorClass: class})
			admission.cancel()
			return Response{}, transportError(class, spec.operation, 0, retries)
		}
		response, exchangeErr := client.httpClient.Do(request)
		if exchangeErr != nil {
			class := classifyNetworkError(exchangeErr, admission.ctx)
			cancelAndCloseResponse(admission.cancel, response)
			latency := elapsed(started, client.currentTime())
			client.budget.record(RequestDiagnostic{Operation: spec.operation, Retries: retries, Latency: latency, ErrorClass: class})
			if class == ErrorTransientTransport && retries < 2 {
				if shouldRetry, waitErr := client.waitBeforeRetry(ctx, spec, finalization, retries, nil, 0); shouldRetry {
					continue
				} else if waitErr != nil {
					return Response{}, withRetryCount(waitErr, retries)
				}
			}
			return Response{}, transportError(class, spec.operation, 0, retries)
		}

		if response == nil {
			latency := elapsed(started, client.currentTime())
			client.budget.record(RequestDiagnostic{Operation: spec.operation, Retries: retries, Latency: latency, ErrorClass: ErrorInvalidResponse})
			admission.cancel()
			return Response{}, transportError(ErrorInvalidResponse, spec.operation, 0, retries)
		}
		status := response.StatusCode
		if !spec.graphql {
			selectedVersion := response.Header.Get("X-GitHub-Api-Version-Selected")
			if selectedVersion != "" && selectedVersion != restAPIVersion {
				cancelAndCloseResponse(admission.cancel, response)
				latency := elapsed(started, client.currentTime())
				client.budget.record(RequestDiagnostic{Operation: spec.operation, StatusCode: status, Retries: retries, Latency: latency, ErrorClass: ErrorUnsupportedAPIVersion})
				return Response{}, transportError(ErrorUnsupportedAPIVersion, spec.operation, status, retries)
			}
		}
		if status < http.StatusOK || status >= http.StatusMultipleChoices {
			class, retryable, rateLimited := classifyStatus(response)
			cancelAndCloseResponse(admission.cancel, response)
			latency := elapsed(started, client.currentTime())
			client.budget.record(RequestDiagnostic{Operation: spec.operation, StatusCode: status, Retries: retries, Latency: latency, ErrorClass: class})
			if retryable && retries < 2 {
				if shouldRetry, waitErr := client.waitBeforeRetry(ctx, spec, finalization, retries, response.Header, status); shouldRetry {
					continue
				} else if waitErr != nil {
					return Response{}, withRetryCount(waitErr, retries)
				}
			}
			if rateLimited {
				class = ErrorRateLimited
			}
			return Response{}, transportError(class, spec.operation, status, retries)
		}

		payload, payloadClass := readBoundedPayload(response, client.budget.RetainedPayloads(), admission.ctx, admission.cancel)
		latency := elapsed(started, client.currentTime())
		if payloadClass != "" {
			client.budget.record(RequestDiagnostic{Operation: spec.operation, StatusCode: status, Retries: retries, Latency: latency, ErrorClass: payloadClass})
			admission.cancel()
			if payloadClass == ErrorTransientTransport && retries < 2 {
				if shouldRetry, waitErr := client.waitBeforeRetry(ctx, spec, finalization, retries, nil, 0); shouldRetry {
					continue
				} else if waitErr != nil {
					return Response{}, withRetryCount(waitErr, retries)
				}
			}
			return Response{}, transportError(payloadClass, spec.operation, status, retries)
		}
		client.budget.record(RequestDiagnostic{Operation: spec.operation, StatusCode: status, Retries: retries, Latency: latency})
		admission.cancel()
		return Response{Operation: spec.operation, StatusCode: status, Retries: retries, Latency: latency, Payload: payload}, nil
	}
	return Response{}, transportError(ErrorTransientTransport, spec.operation, 0, 2)
}

func newRequest(ctx context.Context, spec requestSpec, version, token string) (*http.Request, error) {
	var body io.Reader
	if spec.body != nil {
		body = bytes.NewReader(spec.body)
	}
	request, err := http.NewRequestWithContext(ctx, spec.method, spec.url.String(), body)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "ReviewProof/"+version)
	request.Header.Set("Accept-Encoding", "identity")
	request.Header.Set("Authorization", "Bearer "+token)
	if spec.graphql {
		request.Header.Set("Accept", "application/vnd.github+json")
		request.Header.Set("Content-Type", "application/json")
	} else {
		request.Header.Set("Accept", "application/vnd.github+json")
		request.Header.Set("X-GitHub-Api-Version", restAPIVersion)
	}
	return request, nil
}

func readBoundedPayload(response *http.Response, retained *PayloadBudget, ctx context.Context, cancel context.CancelFunc) (*Payload, ErrorClass) {
	if response == nil || response.Body == nil || retained == nil {
		if cancel != nil {
			cancel()
		}
		closeResponseBody(response)
		return nil, ErrorInvalidResponse
	}
	defer response.Body.Close()
	fullyConsumed := false
	// Cancel first on every incomplete read. net/http's response Body.Close may
	// otherwise drain unread bytes while trying to preserve a connection.
	defer func() {
		if !fullyConsumed && cancel != nil {
			cancel()
		}
	}()
	if response.ContentLength < -1 || response.ContentLength > maxResponsePayloadBytes {
		return nil, ErrorResourceLimit
	}
	if !identityEncoding(response.Header) {
		return nil, ErrorInvalidResponse
	}
	lease, err := retained.Reserve(0)
	if err != nil {
		return nil, ErrorResourceLimit
	}
	buffer := make([]byte, 0)
	scratch := make([]byte, readChunkBytes)
	for {
		if class := contextErrorClass(ctx.Err()); class != "" {
			lease.Release()
			return nil, class
		}
		count, readErr := response.Body.Read(scratch)
		if count < 0 || count > len(scratch) {
			lease.Release()
			return nil, ErrorInvalidResponse
		}
		if count > 0 {
			if int64(len(buffer)) > maxResponsePayloadBytes-int64(count) {
				lease.Release()
				return nil, ErrorResourceLimit
			}
			if err := lease.Grow(int64(count)); err != nil {
				lease.Release()
				return nil, ErrorResourceLimit
			}
			buffer = append(buffer, scratch[:count]...)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			lease.Release()
			if class := contextErrorClass(ctx.Err()); class != "" {
				return nil, class
			}
			return nil, classifyNetworkError(readErr, ctx)
		}
		if count == 0 {
			lease.Release()
			return nil, ErrorInvalidResponse
		}
	}
	if response.ContentLength >= 0 && int64(len(buffer)) != response.ContentLength {
		lease.Release()
		return nil, ErrorInvalidResponse
	}
	if class := contextErrorClass(ctx.Err()); class != "" {
		lease.Release()
		return nil, class
	}
	fullyConsumed = true
	return &Payload{data: buffer, lease: lease}, ""
}

func identityEncoding(header http.Header) bool {
	values := header.Values("Content-Encoding")
	if len(values) == 0 {
		return true
	}
	return len(values) == 1 && strings.EqualFold(strings.TrimSpace(values[0]), "identity")
}

func closeResponseBody(response *http.Response) {
	if response != nil && response.Body != nil {
		_ = response.Body.Close()
	}
}

func cancelAndCloseResponse(cancel context.CancelFunc, response *http.Response) {
	if cancel != nil {
		cancel()
	}
	closeResponseBody(response)
}

func readCredentialValue(credential Credential) string {
	var value string
	credential.WithValue(func(found string) { value = found })
	return value
}

func validCredential(value string) bool {
	if value == "" || len(value) > maxCredentialBytes {
		return false
	}
	for index := 0; index < len(value); index++ {
		if value[index] < 0x21 || value[index] > 0x7e {
			return false
		}
	}
	return true
}

func validUserAgentVersion(value string) bool {
	if value == "" || len(value) > 64 {
		return false
	}
	for _, character := range value {
		if character < 0x20 || character > 0x7e || unicode.IsControl(character) {
			return false
		}
	}
	return true
}

func (client *Client) currentTime() time.Time {
	if client != nil && client.now != nil {
		return client.now()
	}
	return time.Now()
}

func elapsed(start, end time.Time) time.Duration {
	result := end.Sub(start)
	if result < 0 {
		return 0
	}
	return result
}

func newProductionHTTPClient() *http.Client {
	return &http.Client{
		Transport: newProductionHTTPTransport(),
		Jar:       nil,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func newProductionHTTPTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: requestLimit, KeepAlive: -1}
	// HTTP/1.1 without connection reuse keeps Go's automatic replay path out
	// of accounting. Go 1.26 retries some idempotent requests after errors on a
	// reused connection; this transport never reuses one and disables HTTP/2's
	// alternate path. The tradeoff is one TLS handshake per request. After an
	// ambiguous network failure, this still cannot prove whether GitHub executed
	// the request before the connection failed.
	return &http.Transport{
		Proxy:                  nil,
		DialContext:            dialer.DialContext,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    requestLimit,
		ResponseHeaderTimeout:  requestLimit,
		MaxResponseHeaderBytes: maxResponseHeaderBytes,
		MaxConnsPerHost:        requestCountLimit,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		ForceAttemptHTTP2:      false,
		TLSNextProto:           make(map[string]func(string, *tls.Conn) http.RoundTripper),
	}
}

func classifyNetworkError(err error, ctx context.Context) ErrorClass {
	if class := contextErrorClass(ctx.Err()); class != "" {
		return class
	}
	if errors.Is(err, context.Canceled) {
		return ErrorCanceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrorDeadline
	}
	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var certificateInvalid x509.CertificateInvalidError
	var roots x509.SystemRootsError
	var certificateVerification *tls.CertificateVerificationError
	var tlsRecord tls.RecordHeaderError
	var tlsAlert tls.AlertError
	if errors.As(err, &unknownAuthority) || errors.As(err, &hostname) || errors.As(err, &certificateInvalid) ||
		errors.As(err, &roots) || errors.As(err, &certificateVerification) || errors.As(err, &tlsRecord) || errors.As(err, &tlsAlert) {
		return ErrorTransportSecurity
	}
	if isTransientNetworkError(err) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ErrorTransientTransport
	}
	return ErrorInvalidResponse
}

func isTransientNetworkError(err error) bool {
	var dnsError *net.DNSError
	if errors.As(err, &dnsError) {
		return !dnsError.IsNotFound
	}
	var operationError *net.OpError
	if errors.As(err, &operationError) {
		return true
	}
	var networkError net.Error
	return errors.As(err, &networkError) && (networkError.Timeout() || networkError.Temporary())
}

func withRetryCount(err error, retries int) error {
	var safe *TransportError
	if errors.As(err, &safe) {
		return transportError(safe.class, safe.operation, safe.status, retries)
	}
	return transportError(ErrorInvalidResponse, OperationBudget, 0, retries)
}
