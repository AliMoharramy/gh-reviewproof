package github

import (
	"context"
	"math"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	baseRetryDelay   = 250 * time.Millisecond
	maxRetryDelay    = 2 * time.Second
	maxRetryJitter   = 100 * time.Millisecond
	maxServerWait    = 24 * time.Hour
	secondaryMinWait = time.Minute
)

func classifyStatus(response *http.Response) (ErrorClass, bool, bool) {
	if response == nil {
		return ErrorInvalidResponse, false, false
	}
	switch status := response.StatusCode; {
	case status >= 300 && status < 400:
		return ErrorUnsafeRedirect, false, false
	case status == http.StatusUnauthorized:
		return ErrorAuthenticationRejected, false, false
	case status == http.StatusForbidden:
		if explicitRateLimit(response.Header) {
			return ErrorRateLimited, true, true
		}
		return ErrorPermissionDenied, false, false
	case status == http.StatusNotFound || status == http.StatusGone:
		return ErrorNotFoundOrHidden, false, false
	case status == http.StatusTooManyRequests:
		return ErrorRateLimited, true, true
	case status == http.StatusInternalServerError || status == http.StatusBadGateway ||
		status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout:
		return ErrorTransientTransport, true, false
	case status >= 200 && status < 300:
		return "", false, false
	default:
		// In particular, an arbitrary 400 or 403 is not evidence of an
		// unsupported API version. REST version mismatch is detected only from
		// the explicit selected-version response header.
		return ErrorInvalidResponse, false, false
	}
}

func explicitRateLimit(header http.Header) bool {
	if len(header.Values("Retry-After")) > 0 {
		return true
	}
	remaining := header.Values("X-RateLimit-Remaining")
	return len(remaining) == 1 && strings.TrimSpace(remaining[0]) == "0"
}

func (client *Client) waitBeforeRetry(ctx context.Context, spec requestSpec, finalization bool, retries int, header http.Header, status int) (bool, error) {
	delay := client.backoff(retries)
	if status == http.StatusForbidden || status == http.StatusTooManyRequests {
		serverDelay, valid := rateLimitWait(header, status, client.currentTime())
		if !valid {
			return false, transportError(ErrorRateLimited, spec.operation, status, retries)
		}
		if serverDelay > delay {
			delay = serverDelay
		}
	} else if status >= 500 && status <= 599 {
		values := header.Values("Retry-After")
		if len(values) > 1 {
			return false, transportError(ErrorTransientTransport, spec.operation, status, retries)
		}
		if len(values) == 1 {
			serverDelay, valid := parseRetryAfter(values[0], client.currentTime())
			if !valid {
				return false, transportError(ErrorTransientTransport, spec.operation, status, retries)
			}
			if serverDelay > delay {
				delay = serverDelay
			}
		}
	}
	window, fits, reason := client.budget.retryWindow(ctx, spec.operation, finalization, delay)
	if !fits {
		if reason == ErrorCanceled || reason == ErrorDeadline {
			return false, transportError(reason, spec.operation, status, retries)
		}
		if status == http.StatusForbidden || status == http.StatusTooManyRequests {
			return false, transportError(ErrorRateLimited, spec.operation, status, retries)
		}
		return false, transportError(reason, spec.operation, status, retries)
	}
	waitCtx, cancel := context.WithDeadline(ctx, window)
	defer cancel()
	sleeper := client.sleep
	if sleeper == nil {
		sleeper = sleepWithContext
	}
	if err := sleeper(waitCtx, delay); err != nil {
		if class := contextErrorClass(waitCtx.Err()); class != "" {
			return false, transportError(class, spec.operation, status, retries)
		}
		if class := contextErrorClass(err); class != "" {
			return false, transportError(class, spec.operation, status, retries)
		}
		return false, transportError(ErrorTransientTransport, spec.operation, status, retries)
	}
	if class := contextErrorClass(ctx.Err()); class != "" {
		return false, transportError(class, spec.operation, status, retries)
	}
	return true, nil
}

func (client *Client) backoff(retries int) time.Duration {
	delay := baseRetryDelay
	for index := 0; index < retries && delay < maxRetryDelay; index++ {
		if delay > maxRetryDelay/2 {
			delay = maxRetryDelay
			break
		}
		delay *= 2
	}
	if delay > maxRetryDelay {
		delay = maxRetryDelay
	}
	jitter := time.Duration(0)
	if client.jitter != nil {
		jitter = client.jitter(maxRetryJitter)
	}
	if jitter < 0 {
		jitter = 0
	}
	if jitter > maxRetryJitter {
		jitter = maxRetryJitter
	}
	return delay + jitter
}

func rateLimitWait(header http.Header, status int, now time.Time) (time.Duration, bool) {
	var waits []time.Duration
	retryAfterValues := header.Values("Retry-After")
	if len(retryAfterValues) > 1 {
		return 0, false
	}
	if len(retryAfterValues) == 1 {
		wait, ok := parseRetryAfter(retryAfterValues[0], now)
		if !ok {
			return 0, false
		}
		waits = append(waits, wait)
	}

	remainingValues := header.Values("X-RateLimit-Remaining")
	if len(remainingValues) > 1 {
		return 0, false
	}
	remainingZero := len(remainingValues) == 1 && strings.TrimSpace(remainingValues[0]) == "0"
	if remainingZero {
		resetValues := header.Values("X-RateLimit-Reset")
		if len(resetValues) != 1 {
			return 0, false
		}
		wait, ok := parseRateReset(resetValues[0], now)
		if !ok {
			return 0, false
		}
		waits = append(waits, wait)
	}

	if len(waits) == 0 {
		if status == http.StatusTooManyRequests {
			// GitHub documents a one-minute wait for secondary limits when no
			// Retry-After or exhausted-primary reset value is provided.
			return secondaryMinWait, true
		}
		return 0, false
	}
	var longest time.Duration
	for _, wait := range waits {
		if wait > longest {
			longest = wait
		}
	}
	return longest, true
}

func parseRetryAfter(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if isDecimal(value) {
		seconds, err := strconv.ParseUint(value, 10, 64)
		if err != nil || seconds > uint64(maxServerWait/time.Second) {
			return 0, false
		}
		return time.Duration(seconds) * time.Second, true
	}
	if strings.HasPrefix(value, "-") || strings.HasPrefix(value, "+") {
		return 0, false
	}
	date, err := http.ParseTime(value)
	if err != nil {
		return 0, false
	}
	wait := date.Sub(now)
	if wait < 0 {
		wait = 0
	}
	if wait > maxServerWait {
		return 0, false
	}
	return wait, true
}

func parseRateReset(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" || strings.HasPrefix(value, "-") || strings.HasPrefix(value, "+") {
		return 0, false
	}
	seconds, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0, false
	}
	nowSeconds := now.Unix()
	maximumSeconds := int64(maxServerWait / time.Second)
	if nowSeconds < 0 || nowSeconds > math.MaxInt64-maximumSeconds || seconds > uint64(nowSeconds+maximumSeconds) {
		return 0, false
	}
	if seconds > math.MaxInt64 {
		return 0, false
	}
	reset := time.Unix(int64(seconds), 0)
	wait := reset.Sub(now)
	if wait < 0 {
		wait = 0
	}
	if wait > maxServerWait {
		return 0, false
	}
	return wait, true
}

func isDecimal(value string) bool {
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

func sleepWithContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func randomJitter(maximum time.Duration) time.Duration {
	if maximum <= 0 {
		return 0
	}
	return time.Duration(rand.Int63n(int64(maximum) + 1))
}
