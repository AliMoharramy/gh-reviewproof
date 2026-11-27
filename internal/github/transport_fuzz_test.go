package github

import (
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

func FuzzValidateNextCommentsPage(f *testing.F) {
	f.Add("https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=2")
	f.Add("https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=1")
	f.Add("https://api.github.com.evil.example/repos/Owner/Repo_Name/pulls/42/comments?per_page=100&page=2")
	f.Add("https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments/%2f?per_page=100&page=2")
	target, err := domain.NewTarget("Owner", "Repo_Name", 42)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		page, err := ValidateNextCommentsPage(target, raw)
		if err != nil {
			return
		}
		if page.Page() < 1 || page.Page() > 1_000_000 {
			t.Fatalf("accepted out-of-range page %d", page.Page())
		}
		route, err := commentsRoute(target, page.Page())
		if err != nil || route.operation != OperationReviewComments || route.graphql || route.method != http.MethodGet ||
			route.body != nil || !validateRequestSpec(route) || route.url.Scheme != "https" || route.url.Host != "api.github.com" ||
			route.url.Path != "/repos/Owner/Repo_Name/pulls/42/comments" {
			t.Fatalf("accepted page reconstructed an unsafe route: route=%#v err=%v", route, err)
		}
		query, err := url.ParseQuery(route.url.RawQuery)
		if err != nil || len(query["per_page"]) != 1 || query.Get("per_page") != "100" {
			t.Fatalf("accepted page reconstructed unexpected query %q: %v", route.url.RawQuery, err)
		}
		if page.Page() == 1 {
			if len(query) != 1 {
				t.Fatalf("page 1 reconstructed unexpected query %q", route.url.RawQuery)
			}
			if _, exists := query["page"]; exists {
				t.Fatalf("page 1 reconstructed an explicit page parameter: %q", route.url.RawQuery)
			}
		} else if len(query) != 2 || len(query["page"]) != 1 || query.Get("page") != strconv.Itoa(page.Page()) {
			t.Fatalf("later page reconstructed unexpected query %q", route.url.RawQuery)
		}
	})
}

func FuzzRateLimitHeaderArithmetic(f *testing.F) {
	f.Add("0", "", "")
	f.Add("-1", "0", "1700000000")
	f.Add("999999999999999999999999999999", "0", "999999999999999999999999999999")
	f.Add("Wed, 21 Oct 2015 07:28:00 GMT", "0", "1445412480")
	f.Fuzz(func(t *testing.T, retryAfter, remaining, reset string) {
		header := make(http.Header)
		if retryAfter != "" {
			header.Set("Retry-After", retryAfter)
		}
		if remaining != "" {
			header.Set("X-RateLimit-Remaining", remaining)
		}
		if reset != "" {
			header.Set("X-RateLimit-Reset", reset)
		}
		delay, valid := rateLimitWait(header, http.StatusTooManyRequests, time.Unix(1_700_000_000, 0))
		if valid && (delay < 0 || delay > 24*time.Hour) {
			t.Fatalf("accepted unsafe wait duration %s", delay)
		}
	})
}
