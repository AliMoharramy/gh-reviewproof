package github

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const (
	identityTestRepositoryBody = `{"full_name":"Owner/Repo_Name","name":"Repo_Name","owner":{"login":"Owner"},"private":false,"visibility":"public"}`
	identityTestPRBody         = `{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name","name":"Repo_Name","owner":{"login":"Owner"}}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"},"user":{"login":"ci-helper[bot]"}}`
)

func TestGetPRChecksPublicRepositoryBeforeUsingCanonicalTarget(t *testing.T) {
	requested, err := domain.NewTarget("canonicalowner", "repo_name", 42)
	if err != nil {
		t.Fatal(err)
	}
	const repoBody = `{"full_name":"CanonicalOwner/Repo_Name","name":"Repo_Name","owner":{"login":"CanonicalOwner"},"private":false,"visibility":"public"}`
	const prBody = `{"number":42,"state":"closed","merged":true,"base":{"repo":{"full_name":"CanonicalOwner/Repo_Name","name":"Repo_Name","owner":{"login":"CanonicalOwner"}}},"head":{"sha":"ABCDEF0123456789ABCDEF0123456789ABCDEF01"},"user":{"login":"ci-helper[bot]"},"html_url":"https://untrusted.example/private?canary=upstream-url","download_url":"https://untrusted.example/file"}`
	requests := make([]recordedRequest, 0, 2)
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		recorded, err := recordRequest(request)
		if err != nil {
			return nil, err
		}
		requests = append(requests, recorded)
		switch request.URL.Path {
		case "/repos/canonicalowner/repo_name":
			return successResponse(request, []byte(repoBody)), nil
		case "/repos/CanonicalOwner/Repo_Name/pulls/42":
			if budget.RetainedPayloads().Used() != 0 {
				t.Errorf("repository payload was retained while requesting PR metadata: %d", budget.RetainedPayloads().Used())
			}
			return successResponse(request, []byte(prBody)), nil
		default:
			t.Errorf("unexpected request path %q", request.URL.Path)
			return successResponse(request, []byte(`{}`)), nil
		}
	})
	observedAt := time.Date(2026, time.November, 27, 9, 30, 0, 0, time.UTC)
	source, err := NewIdentitySourceWithClock(client, func() time.Time { return observedAt })
	if err != nil {
		t.Fatal(err)
	}
	identity, err := source.GetPR(context.Background(), requested)
	if err != nil {
		t.Fatalf("GetPR() error = %v", err)
	}
	if !identity.Valid() || identity.Visibility() != ports.VisibilityPublic {
		t.Fatalf("GetPR() did not return confirmed public identity: %#v", identity)
	}
	if got := identity.Target(); got.Owner() != "CanonicalOwner" || got.Repository() != "Repo_Name" || got.PRNumber() != 42 {
		t.Fatalf("canonical target = %q/%q#%d", got.Owner(), got.Repository(), got.PRNumber())
	}
	if got := identity.SourceURL(); got != "https://github.com/CanonicalOwner/Repo_Name/pull/42" {
		t.Fatalf("canonical source URL = %q", got)
	}
	if identity.State() != ports.PRStateMerged {
		t.Fatalf("state = %q, want merged", identity.State())
	}
	if identity.HeadSHA().String() != "abcdef0123456789abcdef0123456789abcdef01" {
		t.Fatalf("head SHA = %q", identity.HeadSHA().String())
	}
	if author, known := identity.Author().Value(); !known || author != "ci-helper[bot]" {
		t.Fatalf("author = %q, known=%t", author, known)
	}
	if !identity.ObservedAt().Equal(observedAt) {
		t.Fatalf("observation time = %s, want %s", identity.ObservedAt(), observedAt)
	}
	if len(requests) != 2 || requests[0].URL != "https://api.github.com/repos/canonicalowner/repo_name" ||
		requests[1].URL != "https://api.github.com/repos/CanonicalOwner/Repo_Name/pulls/42" {
		t.Fatalf("request sequence = %v", requestSummary(requests))
	}
	if budget.RequestCount() != 2 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("shared budget requests=%d retained=%d", budget.RequestCount(), budget.RetainedPayloads().Used())
	}
}

func TestGetPRRejectsInvalidTargetBeforeAnyRequest(t *testing.T) {
	requests := 0
	client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		requests++
		return successResponse(request, []byte(`{}`)), nil
	})
	source, err := NewIdentitySource(client)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := source.GetPR(context.Background(), domain.Target{})
	if err == nil || identity.Valid() {
		t.Fatal("GetPR() accepted an invalid target")
	}
	if kind, ok := ports.FailureKindOf(err); !ok || kind != ports.FailureInvalidTarget {
		t.Fatalf("failure kind = %q, %t; want invalid target", kind, ok)
	}
	if requests != 0 {
		t.Fatalf("invalid target caused %d HTTP requests", requests)
	}
}

func TestGetPRAcceptsExplicitlyNonPrivateRepositoryWhenVisibilityIsAbsent(t *testing.T) {
	repositoryBody := `{"full_name":"Owner/Repo_Name","private":false}`
	identity, err, requests, budget := runIdentityBodies(t, repositoryBody, identityTestPRBody)
	if err != nil {
		t.Fatalf("GetPR() rejected explicit private=false with absent visibility: %v", err)
	}
	if !identity.Valid() || identity.Visibility() != ports.VisibilityPublic || len(requests) != 2 {
		t.Fatalf("identity=%#v requests=%d", identity, len(requests))
	}
	if budget.RequestCount() != 2 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("shared budget requests=%d retained=%d", budget.RequestCount(), budget.RetainedPayloads().Used())
	}
}

func TestGetPRFailsClosedOnVisibilityAndAmbiguousRepositoryJSON(t *testing.T) {
	tests := []struct {
		name string
		body string
		kind ports.AcquisitionFailureKind
	}{
		{name: "private true despite public label", body: `{"full_name":"Owner/Repo_Name","private":true,"visibility":"public"}`, kind: ports.FailurePrivateRepository},
		{name: "missing private", body: `{"full_name":"Owner/Repo_Name","visibility":"public"}`, kind: ports.FailureUnknownVisibility},
		{name: "null private", body: `{"full_name":"Owner/Repo_Name","private":null}`, kind: ports.FailureUnknownVisibility},
		{name: "wrong private type", body: `{"full_name":"Owner/Repo_Name","private":"false"}`, kind: ports.FailureUnknownVisibility},
		{name: "private visibility", body: `{"full_name":"Owner/Repo_Name","private":false,"visibility":"private"}`, kind: ports.FailurePrivateRepository},
		{name: "internal visibility", body: `{"full_name":"Owner/Repo_Name","private":false,"visibility":"internal"}`, kind: ports.FailurePrivateRepository},
		{name: "null visibility", body: `{"full_name":"Owner/Repo_Name","private":false,"visibility":null}`, kind: ports.FailureUnknownVisibility},
		{name: "empty visibility", body: `{"full_name":"Owner/Repo_Name","private":false,"visibility":""}`, kind: ports.FailureUnknownVisibility},
		{name: "unsupported visibility", body: `{"full_name":"Owner/Repo_Name","private":false,"visibility":"enterprise"}`, kind: ports.FailureUnknownVisibility},
		{name: "conflicting visibility", body: `{"full_name":"Owner/Repo_Name","private":false,"visibility":"public","visibility":"private"}`, kind: ports.FailureInvalidResponse},
		{name: "duplicate private", body: `{"full_name":"Owner/Repo_Name","private":false,"private":true}`, kind: ports.FailureInvalidResponse},
		{name: "case variant private", body: `{"full_name":"Owner/Repo_Name","private":false,"PRIVATE":true}`, kind: ports.FailureInvalidResponse},
		{name: "escaped duplicate private", body: `{"full_name":"Owner/Repo_Name","private":false,"pri\u0076ate":true}`, kind: ports.FailureInvalidResponse},
		{name: "malformed JSON", body: `{"full_name":"Owner/Repo_Name","private":false`, kind: ports.FailureInvalidResponse},
		{name: "trailing JSON value", body: `{"full_name":"Owner/Repo_Name","private":false} {}`, kind: ports.FailureInvalidResponse},
		{name: "wrong top-level type", body: `[]`, kind: ports.FailureInvalidResponse},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			identity, err, requests, budget := runIdentityBodies(t, test.body, identityTestPRBody)
			if err == nil || identity.Valid() {
				t.Fatalf("GetPR() returned identity=%#v, error=%v", identity, err)
			}
			if kind, ok := ports.FailureKindOf(err); !ok || kind != test.kind {
				t.Fatalf("failure kind = %q, %t; want %q", kind, ok, test.kind)
			}
			if len(requests) != 1 || requests[0].Method != http.MethodGet || requests[0].URL != "https://api.github.com/repos/Owner/Repo_Name" {
				t.Fatalf("privacy rejection request sequence = %v", requestSummary(requests))
			}
			if budget.RequestCount() != 1 || budget.RetainedPayloads().Used() != 0 {
				t.Fatalf("privacy rejection budget requests=%d retained=%d", budget.RequestCount(), budget.RetainedPayloads().Used())
			}
		})
	}
}

func TestGetPRRejectsNoncanonicalUnicodeCriticalRepositoryKeys(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{
			name: "canonical private visibility then Unicode alias",
			body: `{"full_name":"Owner/Repo_Name","private":false,"visibility":"private","viſibility":"public"}`,
		},
		{
			name: "Unicode alias before canonical visibility",
			body: `{"full_name":"Owner/Repo_Name","private":false,"viſibility":"public","visibility":"private"}`,
		},
		{
			name: "single literal Unicode alias",
			body: `{"full_name":"Owner/Repo_Name","private":false,"viſibility":"public"}`,
		},
		{
			name: "single escaped Unicode alias",
			body: `{"full_name":"Owner/Repo_Name","private":false,"vi\u017fibility":"public"}`,
		},
		{
			name: "single ASCII case alias",
			body: `{"full_name":"Owner/Repo_Name","private":false,"VISIBILITY":"public"}`,
		},
		{
			name: "escaped exact duplicate visibility",
			body: `{"full_name":"Owner/Repo_Name","private":false,"visibility":"public","visi\u0062ility":"private"}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			identity, err, requests, budget := runIdentityBodies(t, test.body, identityTestPRBody)
			if kind, ok := ports.FailureKindOf(err); !ok || kind != ports.FailureInvalidResponse || identity.Valid() {
				t.Fatalf("ambiguous repository metadata identity=%#v failure=%q known=%t; want invalid response", identity, kind, ok)
			}
			if len(requests) != 1 || budget.RequestCount() != 1 || budget.RetainedPayloads().Used() != 0 {
				t.Fatalf("ambiguous repository metadata requests=%d budget=%d retained=%d", len(requests), budget.RequestCount(), budget.RetainedPayloads().Used())
			}
		})
	}
}

func TestGetPRRejectsNoncanonicalUnicodeCriticalPRKeys(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{
			name: "canonical state then Unicode alias",
			body: `{"number":42,"state":"open","ſtate":"closed","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		},
		{
			name: "Unicode state alias before canonical state",
			body: `{"number":42,"ſtate":"closed","state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		},
		{
			name: "canonical SHA then escaped Unicode alias",
			body: `{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef","\u017fha":"short"}}`,
		},
		{
			name: "Unicode SHA alias before canonical SHA",
			body: `{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"ſha":"short","sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			identity, err, requests, budget := runIdentityBodies(t, identityTestRepositoryBody, test.body)
			if kind, ok := ports.FailureKindOf(err); !ok || kind != ports.FailureInvalidResponse || identity.Valid() {
				t.Fatalf("ambiguous PR metadata identity=%#v failure=%q known=%t; want invalid response", identity, kind, ok)
			}
			if len(requests) != 2 || budget.RequestCount() != 2 || budget.RetainedPayloads().Used() != 0 {
				t.Fatalf("ambiguous PR metadata requests=%d budget=%d retained=%d", len(requests), budget.RequestCount(), budget.RetainedPayloads().Used())
			}
		})
	}
}

func TestGetPRRejectsExplicitNonpublicOrMalformedBasePrivacy(t *testing.T) {
	tests := []struct {
		name     string
		baseRepo string
		kind     ports.AcquisitionFailureKind
	}{
		{name: "private true", baseRepo: `{"full_name":"Owner/Repo_Name","private":true,"description":"c07-r2-base-privacy-canary"}`, kind: ports.FailurePrivateRepository},
		{name: "private visibility", baseRepo: `{"full_name":"Owner/Repo_Name","visibility":"private"}`, kind: ports.FailurePrivateRepository},
		{name: "internal visibility", baseRepo: `{"full_name":"Owner/Repo_Name","visibility":"internal"}`, kind: ports.FailurePrivateRepository},
		{name: "null private", baseRepo: `{"full_name":"Owner/Repo_Name","private":null}`, kind: ports.FailureUnknownVisibility},
		{name: "null visibility", baseRepo: `{"full_name":"Owner/Repo_Name","visibility":null}`, kind: ports.FailureUnknownVisibility},
		{name: "wrong private type", baseRepo: `{"full_name":"Owner/Repo_Name","private":"false"}`, kind: ports.FailureUnknownVisibility},
		{name: "wrong visibility type", baseRepo: `{"full_name":"Owner/Repo_Name","visibility":true}`, kind: ports.FailureUnknownVisibility},
		{name: "unsupported visibility", baseRepo: `{"full_name":"Owner/Repo_Name","visibility":"enterprise"}`, kind: ports.FailureUnknownVisibility},
		{name: "private true contradicts public", baseRepo: `{"full_name":"Owner/Repo_Name","private":true,"visibility":"public"}`, kind: ports.FailurePrivateRepository},
		{name: "private false contradicts private", baseRepo: `{"full_name":"Owner/Repo_Name","private":false,"visibility":"private"}`, kind: ports.FailurePrivateRepository},
		{name: "private evidence remains a privacy failure with bad identity", baseRepo: `{"full_name":"Other/Repo_Name","private":true}`, kind: ports.FailurePrivateRepository},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			prBody := strings.Replace(identityTestPRBody, `{"full_name":"Owner/Repo_Name","name":"Repo_Name","owner":{"login":"Owner"}}`, test.baseRepo, 1)
			if prBody == identityTestPRBody {
				t.Fatal("test PR body did not receive the base repository fixture")
			}
			identity, err, requests, budget := runIdentityBodies(t, identityTestRepositoryBody, prBody)
			if kind, ok := ports.FailureKindOf(err); !ok || kind != test.kind || identity.Valid() {
				t.Fatalf("base privacy identity=%#v failure=%q known=%t; want %q", identity, kind, ok, test.kind)
			}
			if strings.Contains(err.Error(), "c07-r2-base-privacy-canary") {
				t.Fatal("base privacy failure exposed upstream metadata")
			}
			if len(requests) != 2 || budget.RequestCount() != 2 || budget.RetainedPayloads().Used() != 0 {
				t.Fatalf("base privacy rejection requests=%d budget=%d retained=%d", len(requests), budget.RequestCount(), budget.RetainedPayloads().Used())
			}
		})
	}
}

func TestPRBasePrivacyTakesPrecedenceOverOtherPRIdentityFailures(t *testing.T) {
	privateBase := `{"full_name":"Owner/Repo_Name","private":true,"description":"c07-r2-precedence-canary"}`
	unknownBase := `{"full_name":"Owner/Repo_Name","private":null,"description":"c07-r2-precedence-canary"}`
	unsupportedVisibilityBase := `{"full_name":"Owner/Repo_Name","visibility":"enterprise","description":"c07-r2-precedence-canary"}`
	publicBase := `{"full_name":"Owner/Repo_Name","private":false,"visibility":"public","description":"c07-r2-precedence-canary"}`
	withBase := func(base string) string {
		return strings.Replace(identityTestPRBody, `{"full_name":"Owner/Repo_Name","name":"Repo_Name","owner":{"login":"Owner"}}`, base, 1)
	}
	tests := []struct {
		name string
		body string
		kind ports.AcquisitionFailureKind
	}{
		{name: "private before incorrect number", body: strings.Replace(withBase(privateBase), `"number":42`, `"number":43`, 1), kind: ports.FailurePrivateRepository},
		{name: "private before missing number", body: strings.Replace(withBase(privateBase), `"number":42,`, ``, 1), kind: ports.FailurePrivateRepository},
		{name: "private before unsupported state", body: strings.Replace(withBase(privateBase), `"state":"open"`, `"state":"draft"`, 1), kind: ports.FailurePrivateRepository},
		{name: "private before missing state", body: strings.Replace(withBase(privateBase), `"state":"open",`, ``, 1), kind: ports.FailurePrivateRepository},
		{name: "private before open merged contradiction", body: strings.Replace(withBase(privateBase), `"merged":false`, `"merged":true`, 1), kind: ports.FailurePrivateRepository},
		{name: "private before malformed head SHA", body: strings.Replace(withBase(privateBase), `89abcdef0123456789abcdef0123456789abcdef`, `short`, 1), kind: ports.FailurePrivateRepository},
		{name: "null private before invalid state", body: strings.Replace(withBase(unknownBase), `"state":"open"`, `"state":"draft"`, 1), kind: ports.FailureUnknownVisibility},
		{name: "unsupported visibility before incorrect number", body: strings.Replace(withBase(unsupportedVisibilityBase), `"number":42`, `"number":43`, 1), kind: ports.FailureUnknownVisibility},
		{name: "incorrect number with privacy absent remains identity failure", body: strings.Replace(identityTestPRBody, `"number":42`, `"number":43`, 1), kind: ports.FailurePullRequestIdentity},
		{name: "invalid state with public privacy remains identity failure", body: strings.Replace(withBase(publicBase), `"state":"open"`, `"state":"draft"`, 1), kind: ports.FailurePullRequestIdentity},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.body == "" {
				t.Fatal("test PR body fixture construction failed")
			}
			assertInitialAndFinalPRFailure(t, test.body, test.kind)
		})
	}
}

func TestAmbiguousNestedPrivacyFieldsUseFatalPrivacyClassification(t *testing.T) {
	basePrefix := `{"full_name":"Owner/Repo_Name","description":"c07-r2-ambiguity-canary",`
	tests := []struct {
		name     string
		baseRepo string
	}{
		{name: "duplicate private", baseRepo: basePrefix + `"private":false,"private":false}`},
		{name: "conflicting duplicate private", baseRepo: basePrefix + `"private":false,"private":true}`},
		{name: "duplicate visibility", baseRepo: basePrefix + `"visibility":"public","visibility":"public"}`},
		{name: "conflicting duplicate visibility", baseRepo: basePrefix + `"visibility":"public","visibility":"private"}`},
		{name: "single ASCII private alias", baseRepo: basePrefix + `"PRIVATE":false}`},
		{name: "single Unicode visibility alias", baseRepo: basePrefix + `"viſibility":"public"}`},
		{name: "single escaped Unicode visibility alias", baseRepo: basePrefix + `"vi\u017fibility":"public"}`},
		{name: "escaped canonical duplicate private", baseRepo: basePrefix + `"private":false,"pri\u0076ate":true}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			prBody := strings.Replace(identityTestPRBody, `{"full_name":"Owner/Repo_Name","name":"Repo_Name","owner":{"login":"Owner"}}`, test.baseRepo, 1)
			if prBody == identityTestPRBody {
				t.Fatal("test PR body did not receive the base repository fixture")
			}
			assertInitialAndFinalPRFailure(t, prBody, ports.FailureUnknownVisibility)
		})
	}

	privacyAmbiguityAndNumberAlias := strings.Replace(identityTestPRBody, `{"number":42,`, `{"number":42,"NUMBER":41,`, 1)
	privacyAmbiguityAndNumberAlias = strings.Replace(privacyAmbiguityAndNumberAlias,
		`{"full_name":"Owner/Repo_Name","name":"Repo_Name","owner":{"login":"Owner"}}`,
		basePrefix+`"PRIVATE":false}`, 1)
	assertInitialAndFinalPRFailure(t, privacyAmbiguityAndNumberAlias, ports.FailureUnknownVisibility)

	malformedAfterPrivacyAlias := strings.TrimSuffix(
		strings.Replace(identityTestPRBody,
			`{"full_name":"Owner/Repo_Name","name":"Repo_Name","owner":{"login":"Owner"}}`,
			basePrefix+`"PRIVATE":false}`, 1),
		`}`) + ` trailing`
	_, err := decodePRResponse([]byte(malformedAfterPrivacyAlias), identityTestTarget(t), func() time.Time { return time.Time{} })
	kind, ok := ports.FailureKindOf(err)
	if !ok || kind != ports.FailureInvalidResponse || err.Error() != "upstream response is invalid" {
		t.Fatal("syntactically malformed response with ambiguous privacy was salvaged")
	}
}

func TestGetPRAcceptsAbsentOrConsistentBasePrivacy(t *testing.T) {
	tests := []struct {
		name     string
		baseRepo string
		forkHead bool
	}{
		{name: "both privacy fields absent", baseRepo: `{"full_name":"Owner/Repo_Name"}`},
		{name: "explicit private false", baseRepo: `{"full_name":"Owner/Repo_Name","private":false}`},
		{name: "explicit public visibility", baseRepo: `{"full_name":"Owner/Repo_Name","visibility":"public"}`},
		{name: "consistent private false and public", baseRepo: `{"full_name":"Owner/Repo_Name","private":false,"visibility":"public"}`},
		{name: "fork head repository is unrelated", baseRepo: `{"full_name":"Owner/Repo_Name"}`, forkHead: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			prBody := strings.Replace(identityTestPRBody, `{"full_name":"Owner/Repo_Name","name":"Repo_Name","owner":{"login":"Owner"}}`, test.baseRepo, 1)
			if prBody == identityTestPRBody {
				t.Fatal("test PR body did not receive the base repository fixture")
			}
			if test.forkHead {
				prBody = strings.Replace(prBody, `"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}`, `"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef","repo":{"full_name":"ForkOwner/OtherRepo"}}`, 1)
			}
			identity, err, requests, budget := runIdentityBodies(t, identityTestRepositoryBody, prBody)
			if err != nil || !identity.Valid() || identity.Target().Owner() != "Owner" || identity.Target().Repository() != "Repo_Name" || identity.Target().PRNumber() != 42 {
				t.Fatalf("valid base privacy identity=%#v error=%v", identity, err)
			}
			if !identity.HeadSHA().Valid() || len(requests) != 2 || budget.RequestCount() != 2 || budget.RetainedPayloads().Used() != 0 {
				t.Fatalf("valid base privacy head=%q requests=%d budget=%d retained=%d", identity.HeadSHA().String(), len(requests), budget.RequestCount(), budget.RetainedPayloads().Used())
			}
		})
	}
}

func TestGetPRAcceptsUnrelatedNestedFieldsThatUseIdentityNames(t *testing.T) {
	repositoryBody := strings.TrimSuffix(identityTestRepositoryBody, "}") + `,"metadata":{"VISIBILITY":"private","ſtate":"closed","private":true}}`
	prBody := strings.TrimSuffix(identityTestPRBody, "}") + `,"metadata":{"STATE":"draft","head":{"SHA":"short"}}}`
	identity, err, requests, budget := runIdentityBodies(t, repositoryBody, prBody)
	if err != nil || !identity.Valid() {
		t.Fatal("valid unrelated nested metadata prevented PR identity validation")
	}
	if len(requests) != 2 || budget.RequestCount() != 2 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("unrelated nested metadata requests=%d budget=%d retained=%d", len(requests), budget.RequestCount(), budget.RetainedPayloads().Used())
	}
}

func TestGetPRRejectsRepositoryIdentityMismatchAndContradictions(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "different owner", body: `{"full_name":"Other/Repo_Name","private":false,"visibility":"public"}`},
		{name: "different repository", body: `{"full_name":"Owner/Other","private":false,"visibility":"public"}`},
		{name: "missing canonical full name", body: `{"private":false,"visibility":"public"}`},
		{name: "malformed full name", body: `{"full_name":"Owner/Repo_Name/Extra","private":false,"visibility":"public"}`},
		{name: "invalid owner grammar", body: `{"full_name":"bad owner/Repo_Name","private":false,"visibility":"public"}`},
		{name: "invalid repository grammar", body: `{"full_name":"Owner/../Repo","private":false,"visibility":"public"}`},
		{name: "name contradiction", body: `{"full_name":"Owner/Repo_Name","name":"Other","private":false,"visibility":"public"}`},
		{name: "malformed name", body: `{"full_name":"Owner/Repo_Name","name":null,"private":false,"visibility":"public"}`},
		{name: "owner contradiction", body: `{"full_name":"Owner/Repo_Name","owner":{"login":"Other"},"private":false,"visibility":"public"}`},
		{name: "malformed owner", body: `{"full_name":"Owner/Repo_Name","owner":[],"private":false,"visibility":"public"}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			identity, err, requests, budget := runIdentityBodies(t, test.body, identityTestPRBody)
			if err == nil || identity.Valid() {
				t.Fatalf("GetPR() returned identity=%#v, error=%v", identity, err)
			}
			if kind, ok := ports.FailureKindOf(err); !ok || kind != ports.FailureRepositoryIdentity {
				t.Fatalf("failure kind = %q, %t; want repository identity", kind, ok)
			}
			if len(requests) != 1 || budget.RequestCount() != 1 || budget.RetainedPayloads().Used() != 0 {
				t.Fatalf("failed repository identity made requests=%d budget=%d retained=%d", len(requests), budget.RequestCount(), budget.RetainedPayloads().Used())
			}
		})
	}
}

func TestGetPRRejectsMalformedOrMismatchedPRIdentity(t *testing.T) {
	tests := []struct {
		name string
		body string
		kind ports.AcquisitionFailureKind
	}{
		{name: "different number", body: `{"number":43,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "missing number", body: `{"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "null number", body: `{"number":null,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "zero number", body: `{"number":0,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "negative number", body: `{"number":-1,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "overflow number", body: `{"number":2147483648,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "fractional number", body: `{"number":42.0,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "string number", body: `{"number":"42","state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "missing base", body: `{"number":42,"state":"open","merged":false,"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "missing base repository", body: `{"number":42,"state":"open","merged":false,"base":{},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "missing base full name", body: `{"number":42,"state":"open","merged":false,"base":{"repo":{"name":"Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "different base repository", body: `{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Other"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "contradictory base owner", body: `{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name","owner":{"login":"Other"}}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "missing head SHA without fallback", body: `{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name","sha":"0123456789abcdef0123456789abcdef01234567"}},"head":{"ref":"main"},"merge_commit_sha":"0123456789abcdef0123456789abcdef01234567"}`, kind: ports.FailurePullRequestIdentity},
		{name: "null head SHA", body: `{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":null}}`, kind: ports.FailurePullRequestIdentity},
		{name: "short head SHA", body: `{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "non-hex head SHA", body: `{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"zzabcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "mutable head ref", body: `{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"main"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "missing state", body: `{"number":42,"merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "unsupported state", body: `{"number":42,"state":"draft","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "open merged contradiction", body: `{"number":42,"state":"open","merged":true,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "missing merged observation", body: `{"number":42,"state":"closed","base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "null merged observation", body: `{"number":42,"state":"closed","merged":null,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailurePullRequestIdentity},
		{name: "duplicate number", body: `{"number":42,"NUMBER":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`, kind: ports.FailureInvalidResponse},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			identity, err, requests, budget := runIdentityBodies(t, identityTestRepositoryBody, test.body)
			if err == nil || identity.Valid() {
				t.Fatalf("GetPR() returned identity=%#v, error=%v", identity, err)
			}
			if kind, ok := ports.FailureKindOf(err); !ok || kind != test.kind {
				t.Fatalf("failure kind = %q, %t; want %q", kind, ok, test.kind)
			}
			if len(requests) != 2 || budget.RequestCount() != 2 || budget.RetainedPayloads().Used() != 0 {
				t.Fatalf("PR identity failure requests=%d budget=%d retained=%d", len(requests), budget.RequestCount(), budget.RetainedPayloads().Used())
			}
		})
	}
}

func TestIdentityFailuresDoNotExposeUpstreamMetadataCanaries(t *testing.T) {
	repositoryBody := `{"full_name":"Bad Owner/Repo_Name","private":false,"visibility":"public","description":"repository-metadata-canary"}`
	identity, err, requests, budget := runIdentityBodies(t, repositoryBody, identityTestPRBody)
	if kind, ok := ports.FailureKindOf(err); !ok || kind != ports.FailureRepositoryIdentity || identity.Valid() {
		t.Fatalf("repository identity=%#v failure=%q known=%t", identity, kind, ok)
	}
	if strings.Contains(err.Error(), "repository-metadata-canary") || strings.Contains(err.Error(), "Bad Owner") {
		t.Fatalf("repository failure exposed upstream metadata: %q", err)
	}
	if len(requests) != 1 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("malformed metadata requests=%d retained=%d", len(requests), budget.RetainedPayloads().Used())
	}

	prBody := `{"number":42,"state":"synthetic-pr-metadata-canary","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`
	identity, err, requests, budget = runIdentityBodies(t, identityTestRepositoryBody, prBody)
	if kind, ok := ports.FailureKindOf(err); !ok || kind != ports.FailurePullRequestIdentity || identity.Valid() {
		t.Fatalf("PR identity=%#v failure=%q known=%t", identity, kind, ok)
	}
	if strings.Contains(err.Error(), "synthetic-pr-metadata-canary") {
		t.Fatalf("PR failure exposed upstream metadata: %q", err)
	}
	if len(requests) != 2 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("invalid PR metadata requests=%d retained=%d", len(requests), budget.RetainedPayloads().Used())
	}
}

func TestGetPRNormalizesStateAndTreatsMalformedOptionalAuthorsAsUnknown(t *testing.T) {
	tests := []struct {
		name      string
		state     string
		merged    string
		user      string
		wantState ports.PRState
		wantLogin string
		known     bool
	}{
		{name: "open and missing user", state: `"open"`, merged: `false`, user: ``, wantState: ports.PRStateOpen},
		{name: "closed and not merged", state: `"closed"`, merged: `false`, user: `"user"`, wantState: ports.PRStateClosed},
		{name: "merged with bot author", state: `"closed"`, merged: `true`, user: `{"login":"ci-helper[bot]"}`, wantState: ports.PRStateMerged, wantLogin: "ci-helper[bot]", known: true},
		{name: "null user", state: `"open"`, merged: `false`, user: `null`, wantState: ports.PRStateOpen},
		{name: "missing login", state: `"open"`, merged: `false`, user: `{}`, wantState: ports.PRStateOpen},
		{name: "null login", state: `"open"`, merged: `false`, user: `{"login":null}`, wantState: ports.PRStateOpen},
		{name: "empty login", state: `"open"`, merged: `false`, user: `{"login":""}`, wantState: ports.PRStateOpen},
		{name: "wrong login type", state: `"open"`, merged: `false`, user: `{"login":4}`, wantState: ports.PRStateOpen},
		{name: "malformed user shape", state: `"open"`, merged: `false`, user: `[]`, wantState: ports.PRStateOpen},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			userField := ""
			if test.user != "" {
				userField = `,"user":` + test.user
			}
			body := `{"number":42,"state":` + test.state + `,"merged":` + test.merged + `,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}` + userField + `}`
			identity, err, _, _ := runIdentityBodies(t, identityTestRepositoryBody, body)
			if err != nil {
				t.Fatalf("GetPR() error = %v", err)
			}
			if identity.State() != test.wantState {
				t.Fatalf("state = %q, want %q", identity.State(), test.wantState)
			}
			login, known := identity.Author().Value()
			if known != test.known || login != test.wantLogin {
				t.Fatalf("author = %q, known=%t; want %q, %t", login, known, test.wantLogin, test.known)
			}
		})
	}
}

func TestGetPRDoesNotReadForkMetadataOrRetainUntrustedURLs(t *testing.T) {
	prBody := `{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef","repo":{"full_name":"ForkOwner/ForkRepo"}},"user":{"login":"fork-author"},"html_url":"https://attacker.invalid/pull/42?canary=secret","download_url":"https://attacker.invalid/archive?canary=secret"}`
	identity, err, requests, budget := runIdentityBodies(t, identityTestRepositoryBody, prBody)
	if err != nil {
		t.Fatalf("GetPR() rejected a public base PR from a fork: %v", err)
	}
	if identity.HeadSHA().String() != "89abcdef0123456789abcdef0123456789abcdef" {
		t.Fatalf("head SHA = %q", identity.HeadSHA().String())
	}
	if len(requests) != 2 || strings.Contains(requests[0].URL, "ForkOwner") || strings.Contains(requests[1].URL, "ForkOwner") {
		t.Fatalf("fork metadata was requested: %v", requestSummary(requests))
	}
	if budget.RequestCount() != 2 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("fork PR budget requests=%d retained=%d", budget.RequestCount(), budget.RetainedPayloads().Used())
	}
	if got := fmt.Sprintf("%+v", identity); strings.Contains(got, "fork-author") || strings.Contains(got, "attacker.invalid") || strings.Contains(got, "canary=secret") {
		t.Fatalf("identity formatting retained sensitive upstream values: %q", got)
	}
}

func TestGetPRTranslatesTransportFailuresAndNeverContinuesAfterVisibilityRead(t *testing.T) {
	tests := []struct {
		name   string
		status int
		header http.Header
		kind   ports.AcquisitionFailureKind
	}{
		{name: "authentication rejected", status: http.StatusUnauthorized, kind: ports.FailureAuthenticationRejected},
		{name: "permission denied", status: http.StatusForbidden, kind: ports.FailurePermissionDenied},
		{name: "not found or hidden", status: http.StatusNotFound, kind: ports.FailureNotFoundOrHidden},
		{name: "gone", status: http.StatusGone, kind: ports.FailureNotFoundOrHidden},
		{name: "rate limited", status: http.StatusTooManyRequests, kind: ports.FailureRateLimited},
		{name: "redirect rejected", status: http.StatusFound, kind: ports.FailureUnsafeRedirect},
		{name: "unsupported selected API version", status: http.StatusOK, header: http.Header{"X-Github-Api-Version-Selected": []string{"2099-01-01"}}, kind: ports.FailureUnsupportedAPIVersion},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := make([]recordedRequest, 0, 1)
			budget := testBudget(t)
			client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
				recorded, err := recordRequest(request)
				if err != nil {
					return nil, err
				}
				requests = append(requests, recorded)
				header := make(http.Header)
				for key, values := range test.header {
					for _, value := range values {
						header.Add(key, value)
					}
				}
				header.Set("Content-Type", "application/json")
				body := []byte(`{"message":"synthetic upstream canary"}`)
				return &http.Response{StatusCode: test.status, Header: header, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body)), Request: request}, nil
			})
			source, err := NewIdentitySource(client)
			if err != nil {
				t.Fatal(err)
			}
			identity, err := source.GetPR(context.Background(), identityTestTarget(t))
			if err == nil || identity.Valid() {
				t.Fatalf("GetPR() returned identity=%#v, error=%v", identity, err)
			}
			if kind, ok := ports.FailureKindOf(err); !ok || kind != test.kind {
				t.Fatalf("failure kind = %q, %t; want %q", kind, ok, test.kind)
			}
			if strings.Contains(err.Error(), "synthetic upstream canary") {
				t.Fatalf("safe error exposed upstream body: %q", err)
			}
			if len(requests) != 1 || requests[0].URL != "https://api.github.com/repos/Owner/Repo_Name" || budget.RetainedPayloads().Used() != 0 {
				t.Fatalf("transport failure requests=%v retained=%d", requestSummary(requests), budget.RetainedPayloads().Used())
			}
		})
	}
}

func TestGetPRStopsAfterExhaustedRateLimitAtVisibilityGate(t *testing.T) {
	requests := 0
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requests++
		header := make(http.Header)
		header.Set("Retry-After", "0")
		body := []byte(`{"message":"synthetic upstream canary"}`)
		return &http.Response{StatusCode: http.StatusTooManyRequests, Header: header, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body)), Request: request}, nil
	})
	client.sleep = func(context.Context, time.Duration) error { return nil }
	source, err := NewIdentitySource(client)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := source.GetPR(context.Background(), identityTestTarget(t))
	if kind, ok := ports.FailureKindOf(err); !ok || kind != ports.FailureRateLimited || identity.Valid() {
		t.Fatalf("GetPR() identity=%#v failure=%q known=%t", identity, kind, ok)
	}
	if requests != 3 || budget.RequestCount() != 3 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("exhausted rate-limit requests=%d budget=%d retained=%d", requests, budget.RequestCount(), budget.RetainedPayloads().Used())
	}
}

func TestGetPRTranslatesExhaustedTransientFailureAtVisibilityGate(t *testing.T) {
	requests := 0
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requests++
		body := []byte(`{"message":"synthetic upstream canary"}`)
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body)), Request: request}, nil
	})
	client.sleep = func(context.Context, time.Duration) error { return nil }
	source, err := NewIdentitySource(client)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := source.GetPR(context.Background(), identityTestTarget(t))
	if kind, ok := ports.FailureKindOf(err); !ok || kind != ports.FailureTransientTransport || identity.Valid() {
		t.Fatalf("GetPR() identity=%#v failure=%q known=%t", identity, kind, ok)
	}
	if requests != 3 || budget.RequestCount() != 3 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("exhausted transient failure requests=%d budget=%d retained=%d", requests, budget.RequestCount(), budget.RetainedPayloads().Used())
	}
}

func TestGetPRStopsOnRepositoryPayloadResourceLimit(t *testing.T) {
	requests := 0
	budget := testBudget(t)
	oversizedBody := bytes.Repeat([]byte{'x'}, int(maxResponsePayloadBytes+1))
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requests++
		return successResponse(request, oversizedBody), nil
	})
	source, err := NewIdentitySource(client)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := source.GetPR(context.Background(), identityTestTarget(t))
	if kind, ok := ports.FailureKindOf(err); !ok || kind != ports.FailureResourceLimit || identity.Valid() {
		t.Fatalf("GetPR() identity=%#v failure=%q known=%t", identity, kind, ok)
	}
	if requests != 1 || budget.RequestCount() != 1 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("oversized response requests=%d budget=%d retained=%d", requests, budget.RequestCount(), budget.RetainedPayloads().Used())
	}
}

func TestGetPRRejectsEmptyRepositoryPayloadBeforePRRead(t *testing.T) {
	requests := 0
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requests++
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(nil)), Request: request}, nil
	})
	source, err := NewIdentitySource(client)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := source.GetPR(context.Background(), identityTestTarget(t))
	if kind, ok := ports.FailureKindOf(err); !ok || kind != ports.FailureInvalidResponse || identity.Valid() {
		t.Fatalf("GetPR() identity=%#v failure=%q known=%t", identity, kind, ok)
	}
	if requests != 1 || budget.RequestCount() != 1 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("empty repository payload requests=%d budget=%d retained=%d", requests, budget.RequestCount(), budget.RetainedPayloads().Used())
	}
}

func TestGetPRRejectsCanceledOrExpiredContextBeforeAnyRequest(t *testing.T) {
	for _, test := range []struct {
		name string
		ctx  func() (context.Context, context.CancelFunc)
		kind ports.AcquisitionFailureKind
	}{
		{name: "canceled", ctx: func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, cancel
		}, kind: ports.FailureCanceled},
		{name: "deadline", ctx: func() (context.Context, context.CancelFunc) {
			return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		}, kind: ports.FailureDeadline},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				requests++
				return successResponse(request, []byte(identityTestRepositoryBody)), nil
			})
			source, err := NewIdentitySource(client)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := test.ctx()
			defer cancel()
			identity, err := source.GetPR(ctx, identityTestTarget(t))
			if err == nil || identity.Valid() {
				t.Fatalf("GetPR() returned identity=%#v, error=%v", identity, err)
			}
			if kind, ok := ports.FailureKindOf(err); !ok || kind != test.kind {
				t.Fatalf("failure kind = %q, %t; want %q", kind, ok, test.kind)
			}
			if requests != 0 {
				t.Fatalf("context failure caused %d HTTP requests", requests)
			}
		})
	}
}

func TestGetPRStopsBeforePullRequestReadWhenCallerCancelsAtVisibilityGate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	requests := make([]recordedRequest, 0, 2)
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		recorded, err := recordRequest(request)
		if err != nil {
			return nil, err
		}
		requests = append(requests, recorded)
		cancel()
		return successResponse(request, []byte(identityTestRepositoryBody)), nil
	})
	source, err := NewIdentitySource(client)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := source.GetPR(ctx, identityTestTarget(t))
	if kind, ok := ports.FailureKindOf(err); !ok || kind != ports.FailureCanceled || identity.Valid() {
		t.Fatalf("GetPR() identity=%#v failure=%q known=%t", identity, kind, ok)
	}
	if len(requests) != 1 || budget.RequestCount() != 1 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("cancellation at visibility gate requests=%d budget=%d retained=%d", len(requests), budget.RequestCount(), budget.RetainedPayloads().Used())
	}
}

func TestIdentitySourceUsesC06ReservedFinalReadsWithoutResettingBudget(t *testing.T) {
	requests := make([]recordedRequest, 0, 4)
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		recorded, err := recordRequest(request)
		if err != nil {
			return nil, err
		}
		requests = append(requests, recorded)
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name":
			return successResponse(request, []byte(identityTestRepositoryBody)), nil
		case "/repos/Owner/Repo_Name/pulls/42":
			return successResponse(request, []byte(identityTestPRBody)), nil
		default:
			t.Errorf("unexpected reserved request path %q", request.URL.Path)
			return successResponse(request, []byte(`{}`)), nil
		}
	})
	source, err := NewIdentitySourceWithClock(client, func() time.Time { return time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC) })
	if err != nil {
		t.Fatal(err)
	}
	initial, err := source.GetPR(context.Background(), identityTestTarget(t))
	if err != nil || !initial.Valid() {
		t.Fatalf("initial GetPR() identity=%#v error=%v", initial, err)
	}
	finalPR, err := source.GetFinalPR(context.Background(), initial.Target())
	if err != nil || !finalPR.Valid() || finalPR.HeadSHA().String() != initial.HeadSHA().String() {
		t.Fatalf("GetFinalPR() observation=%#v error=%v", finalPR, err)
	}
	finalRepository, err := source.GetFinalRepository(context.Background(), initial.Target())
	if err != nil || !finalRepository.Valid() || !finalRepository.ConfirmedPublic() {
		t.Fatalf("GetFinalRepository() identity=%#v error=%v", finalRepository, err)
	}
	if len(requests) != 4 || requests[0].URL != "https://api.github.com/repos/Owner/Repo_Name" ||
		requests[1].URL != "https://api.github.com/repos/Owner/Repo_Name/pulls/42" ||
		requests[2].URL != "https://api.github.com/repos/Owner/Repo_Name/pulls/42" ||
		requests[3].URL != "https://api.github.com/repos/Owner/Repo_Name" {
		t.Fatalf("initial and final read order = %v", requestSummary(requests))
	}
	if budget.RequestCount() != 4 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("shared budget requests=%d retained=%d", budget.RequestCount(), budget.RetainedPayloads().Used())
	}
	if _, err := source.GetFinalPR(context.Background(), initial.Target()); err == nil {
		t.Fatal("reserved final PR operation was not one-shot")
	}
	if budget.RequestCount() != 4 || len(requests) != 4 {
		t.Fatalf("repeated final read consumed a request: budget=%d requests=%d", budget.RequestCount(), len(requests))
	}
}

func TestFinalRepositoryReadReusesFailClosedVisibilityDecoder(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		kind ports.AcquisitionFailureKind
	}{
		{name: "private", body: `{"full_name":"Owner/Repo_Name","private":true}`, kind: ports.FailurePrivateRepository},
		{name: "unknown", body: `{"full_name":"Owner/Repo_Name"}`, kind: ports.FailureUnknownVisibility},
		{name: "Unicode visibility alias", body: `{"full_name":"Owner/Repo_Name","private":false,"visibility":"private","viſibility":"public"}`, kind: ports.FailureInvalidResponse},
		{name: "mismatch", body: `{"full_name":"Other/Repo_Name","private":false}`, kind: ports.FailureRepositoryIdentity},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			budget := testBudget(t)
			client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
				requests++
				return successResponse(request, []byte(test.body)), nil
			})
			source, err := NewIdentitySource(client)
			if err != nil {
				t.Fatal(err)
			}
			repository, err := source.GetFinalRepository(context.Background(), identityTestTarget(t))
			if err == nil || repository.Valid() {
				t.Fatalf("final visibility read returned identity=%#v error=%v", repository, err)
			}
			if kind, ok := ports.FailureKindOf(err); !ok || kind != test.kind {
				t.Fatalf("failure kind = %q, %t; want %q", kind, ok, test.kind)
			}
			if requests != 1 || budget.RequestCount() != 1 || budget.RetainedPayloads().Used() != 0 {
				t.Fatalf("final visibility read requests=%d budget=%d retained=%d", requests, budget.RequestCount(), budget.RetainedPayloads().Used())
			}
		})
	}
}

func TestFinalRepositoryUsesOneShotReservedOperation(t *testing.T) {
	requests := 0
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requests++
		return successResponse(request, []byte(identityTestRepositoryBody)), nil
	})
	source, err := NewIdentitySource(client)
	if err != nil {
		t.Fatal(err)
	}
	target := identityTestTarget(t)
	identity, err := source.GetFinalRepository(context.Background(), target)
	if err != nil || !identity.Valid() {
		t.Fatalf("GetFinalRepository() identity=%#v error=%v", identity, err)
	}
	if _, err := source.GetFinalRepository(context.Background(), target); err == nil {
		t.Fatal("reserved final repository operation was not one-shot")
	}
	if requests != 1 || budget.RequestCount() != 1 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("final repository operation requests=%d budget=%d retained=%d", requests, budget.RequestCount(), budget.RetainedPayloads().Used())
	}
}

func TestFinalPRReadRejectsIdentityMismatch(t *testing.T) {
	wrongBase := `{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Other/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`
	requests := 0
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		requests++
		return successResponse(request, []byte(wrongBase)), nil
	})
	source, err := NewIdentitySource(client)
	if err != nil {
		t.Fatal(err)
	}
	observation, err := source.GetFinalPR(context.Background(), identityTestTarget(t))
	if kind, ok := ports.FailureKindOf(err); !ok || kind != ports.FailurePullRequestIdentity || observation.Valid() {
		t.Fatalf("final PR observation=%#v failure=%q known=%t", observation, kind, ok)
	}
	if requests != 1 || budget.RequestCount() != 1 || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("final PR mismatch requests=%d budget=%d retained=%d", requests, budget.RequestCount(), budget.RetainedPayloads().Used())
	}
}

func TestFinalPRReadValidatesOptionalBasePrivacyEvidence(t *testing.T) {
	tests := []struct {
		name     string
		baseRepo string
		kind     ports.AcquisitionFailureKind
	}{
		{name: "explicit private base is fatal", baseRepo: `{"full_name":"Owner/Repo_Name","private":true,"description":"c07-r2-base-privacy-canary"}`, kind: ports.FailurePrivateRepository},
		{name: "private visibility is fatal", baseRepo: `{"full_name":"Owner/Repo_Name","visibility":"private"}`, kind: ports.FailurePrivateRepository},
		{name: "both privacy fields absent remains valid", baseRepo: `{"full_name":"Owner/Repo_Name"}`},
		{name: "consistent public privacy remains valid", baseRepo: `{"full_name":"Owner/Repo_Name","private":false,"visibility":"public"}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			prBody := strings.Replace(identityTestPRBody, `{"full_name":"Owner/Repo_Name","name":"Repo_Name","owner":{"login":"Owner"}}`, test.baseRepo, 1)
			if prBody == identityTestPRBody {
				t.Fatal("test PR body did not receive the base repository fixture")
			}
			requests := 0
			budget := testBudget(t)
			client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
				requests++
				return successResponse(request, []byte(prBody)), nil
			})
			source, err := NewIdentitySource(client)
			if err != nil {
				t.Fatal(err)
			}
			observation, err := source.GetFinalPR(context.Background(), identityTestTarget(t))
			if test.kind != "" {
				if kind, ok := ports.FailureKindOf(err); !ok || kind != test.kind || observation.Valid() {
					t.Fatalf("final PR observation=%#v failure=%q known=%t; want %q", observation, kind, ok, test.kind)
				}
			} else if err != nil || !observation.Valid() {
				t.Fatalf("valid final PR observation=%#v error=%v", observation, err)
			}
			if requests != 1 || budget.RequestCount() != 1 || budget.RetainedPayloads().Used() != 0 {
				t.Fatalf("final PR privacy requests=%d budget=%d retained=%d", requests, budget.RequestCount(), budget.RetainedPayloads().Used())
			}
			if err != nil && strings.Contains(err.Error(), "c07-r2-base-privacy-canary") {
				t.Fatalf("final PR privacy failure exposed upstream metadata: %q", err)
			}
		})
	}
}

func identityTestTarget(t *testing.T) domain.Target {
	t.Helper()
	target, err := domain.NewTarget("Owner", "Repo_Name", 42)
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func requestSummary(requests []recordedRequest) []string {
	result := make([]string, len(requests))
	for index, request := range requests {
		result[index] = request.Method + " " + request.URL
	}
	return result
}

func runIdentityBodies(t *testing.T, repositoryBody, prBody string) (ports.PRIdentity, error, []recordedRequest, *InvocationBudget) {
	t.Helper()
	target, err := domain.NewTarget("Owner", "Repo_Name", 42)
	if err != nil {
		t.Fatal(err)
	}
	requests := make([]recordedRequest, 0, 2)
	budget := testBudget(t)
	client := testClient(t, budget, func(request *http.Request) (*http.Response, error) {
		recorded, err := recordRequest(request)
		if err != nil {
			return nil, err
		}
		requests = append(requests, recorded)
		if request.URL.Path == "/repos/Owner/Repo_Name" {
			return successResponse(request, []byte(repositoryBody)), nil
		}
		return successResponse(request, []byte(prBody)), nil
	})
	source, err := NewIdentitySourceWithClock(client, func() time.Time {
		return time.Date(2026, time.November, 27, 9, 30, 0, 0, time.UTC)
	})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := source.GetPR(context.Background(), target)
	return identity, err, requests, budget
}

func assertInitialAndFinalPRFailure(t *testing.T, prBody string, wantKind ports.AcquisitionFailureKind) {
	t.Helper()
	identity, err, requests, budget := runIdentityBodies(t, identityTestRepositoryBody, prBody)
	assertIdentityFailure(t, err, wantKind)
	if identity.Valid() {
		t.Fatal("initial PR read returned a valid identity on failure")
	}
	if len(requests) != 2 || budget.RequestCount() != 2 || budget.RetainedPayloads().Used() != 0 ||
		requests[0].URL != "https://api.github.com/repos/Owner/Repo_Name" ||
		requests[1].URL != "https://api.github.com/repos/Owner/Repo_Name/pulls/42" {
		t.Fatalf("initial PR failure request summary=%v budget=%d retained=%d", requestSummary(requests), budget.RequestCount(), budget.RetainedPayloads().Used())
	}

	finalRequests := 0
	finalBudget := testBudget(t)
	client := testClient(t, finalBudget, func(request *http.Request) (*http.Response, error) {
		finalRequests++
		return successResponse(request, []byte(prBody)), nil
	})
	source, err := NewIdentitySource(client)
	if err != nil {
		t.Fatal(err)
	}
	observation, err := source.GetFinalPR(context.Background(), identityTestTarget(t))
	assertIdentityFailure(t, err, wantKind)
	if observation.Valid() {
		t.Fatal("reserved final PR read returned a valid observation on failure")
	}
	if finalRequests != 1 || finalBudget.RequestCount() != 1 || finalBudget.RetainedPayloads().Used() != 0 {
		t.Fatalf("final PR failure requests=%d budget=%d retained=%d", finalRequests, finalBudget.RequestCount(), finalBudget.RetainedPayloads().Used())
	}
}

func assertIdentityFailure(t *testing.T, err error, wantKind ports.AcquisitionFailureKind) {
	t.Helper()
	kind, ok := ports.FailureKindOf(err)
	if !ok || kind != wantKind {
		t.Fatalf("failure kind=%q known=%t; want %q", kind, ok, wantKind)
	}
	wantMessage := ""
	switch wantKind {
	case ports.FailurePrivateRepository:
		wantMessage = "repository is not eligible for public acquisition"
	case ports.FailureUnknownVisibility:
		wantMessage = "public repository eligibility could not be confirmed"
	case ports.FailurePullRequestIdentity:
		wantMessage = "pull request identity could not be validated"
	default:
		t.Fatal("test helper received an unsupported failure kind")
	}
	if err.Error() != wantMessage {
		t.Fatal("failure message did not match its fixed safe classification")
	}
}
