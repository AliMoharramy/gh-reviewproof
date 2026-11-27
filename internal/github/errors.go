package github

import (
	"fmt"
	"io"
)

// Operation is a fixed, safe name for an approved API operation.
type Operation string

const (
	OperationRepository     Operation = "repository"
	OperationPullRequest    Operation = "pull_request"
	OperationReviewComments Operation = "review_comments"
	OperationCompare        Operation = "compare"
	OperationContents       Operation = "contents"
	OperationCommit         Operation = "git_commit"
	OperationTree           Operation = "git_tree"
	OperationBlob           Operation = "git_blob"
	OperationReviewThreads  Operation = "review_threads"
	OperationThreadComments Operation = "thread_comments"
	OperationBudget         Operation = "invocation_budget"
	OperationUnknown        Operation = "unknown"
)

// ErrorClass is a stable, sanitized internal transport failure category.
type ErrorClass string

const (
	ErrorInvalidInput           ErrorClass = "invalid_input"
	ErrorAuthenticationMissing  ErrorClass = "authentication_missing"
	ErrorAuthenticationRejected ErrorClass = "authentication_rejected"
	ErrorPermissionDenied       ErrorClass = "permission_denied"
	ErrorNotFoundOrHidden       ErrorClass = "not_found_or_hidden"
	ErrorRateLimited            ErrorClass = "rate_limited"
	ErrorTransientTransport     ErrorClass = "transient_transport_failure"
	ErrorUnsupportedAPIVersion  ErrorClass = "api_version_unsupported"
	ErrorInvalidResponse        ErrorClass = "invalid_response"
	ErrorResourceLimit          ErrorClass = "resource_limit_exceeded"
	ErrorCanceled               ErrorClass = "canceled"
	ErrorDeadline               ErrorClass = "deadline_exceeded"
	ErrorUnsafeDestination      ErrorClass = "unsafe_destination"
	ErrorUnsafeRedirect         ErrorClass = "unsafe_redirect"
	ErrorTransportSecurity      ErrorClass = "transport_security_failure"
)

// TransportError contains only fixed operation names, enum classes, numeric
// status codes and bounded retry counts. It deliberately does not wrap the
// underlying network error or retain upstream text.
type TransportError struct {
	class     ErrorClass
	operation Operation
	status    int
	retries   int
}

func (err *TransportError) Error() string {
	if err == nil {
		return "GitHub transport failure"
	}
	if err.status > 0 {
		return fmt.Sprintf("GitHub %s request failed: %s (HTTP %d, %d retries)", err.operation, err.class, err.status, err.retries)
	}
	return fmt.Sprintf("GitHub %s request failed: %s (%d retries)", err.operation, err.class, err.retries)
}

func (err *TransportError) String() string { return err.Error() }

func (err *TransportError) GoString() string { return err.Error() }

func (err *TransportError) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, err.Error())
}

func (err *TransportError) Class() ErrorClass {
	if err == nil {
		return ""
	}
	return err.class
}

func (err *TransportError) Operation() Operation {
	if err == nil {
		return ""
	}
	return err.operation
}

func (err *TransportError) StatusCode() int {
	if err == nil {
		return 0
	}
	return err.status
}

func (err *TransportError) RetryCount() int {
	if err == nil {
		return 0
	}
	return err.retries
}

func transportError(class ErrorClass, operation Operation, status, retries int) *TransportError {
	if !validErrorClass(class) {
		class = ErrorInvalidResponse
	}
	operation = safeOperation(operation)
	if status < 100 || status > 599 {
		status = 0
	}
	if retries < 0 {
		retries = 0
	}
	if retries > 2 {
		retries = 2
	}
	return &TransportError{class: class, operation: operation, status: status, retries: retries}
}

func safeOperation(operation Operation) Operation {
	if operation == OperationBudget || validOperation(operation) {
		return operation
	}
	return OperationUnknown
}

func validErrorClass(class ErrorClass) bool {
	switch class {
	case ErrorInvalidInput, ErrorAuthenticationMissing, ErrorAuthenticationRejected, ErrorPermissionDenied,
		ErrorNotFoundOrHidden, ErrorRateLimited, ErrorTransientTransport, ErrorUnsupportedAPIVersion,
		ErrorInvalidResponse, ErrorResourceLimit, ErrorCanceled, ErrorDeadline, ErrorUnsafeDestination,
		ErrorUnsafeRedirect, ErrorTransportSecurity:
		return true
	default:
		return false
	}
}

func normalizeDiagnostic(diagnostic RequestDiagnostic) RequestDiagnostic {
	diagnostic.Operation = safeOperation(diagnostic.Operation)
	if diagnostic.ErrorClass != "" && !validErrorClass(diagnostic.ErrorClass) {
		diagnostic.ErrorClass = ErrorInvalidResponse
	}
	if diagnostic.StatusCode < 100 || diagnostic.StatusCode > 599 {
		diagnostic.StatusCode = 0
	}
	if diagnostic.Retries < 0 {
		diagnostic.Retries = 0
	}
	if diagnostic.Retries > 2 {
		diagnostic.Retries = 2
	}
	if diagnostic.Latency < 0 {
		diagnostic.Latency = 0
	}
	return diagnostic
}

// HasErrorClass reports whether err is a sanitized transport error of class.
func HasErrorClass(err error, class ErrorClass) bool {
	safe, ok := err.(*TransportError)
	if ok {
		return safe.class == class
	}
	return false
}
