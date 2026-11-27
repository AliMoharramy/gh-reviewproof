package ports_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

type fakePRSource struct{}

func (fakePRSource) GetPR(context.Context, domain.Target) (ports.PRIdentity, error) {
	return ports.PRIdentity{}, nil
}

var _ ports.PRSource = fakePRSource{}

func TestPRIdentityRequiresValidatedPublicRepositoryAndObservation(t *testing.T) {
	target, err := domain.NewTarget("CanonicalOwner", "Canonical.Repo", 17)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := ports.NewPublicRepositoryIdentity(target)
	if err != nil {
		t.Fatal(err)
	}
	if !repository.Valid() || !repository.ConfirmedPublic() || repository.Target() != target {
		t.Fatalf("public repository identity did not retain its validated target: %#v", repository)
	}

	head, err := domain.ParseSHA("ABCDEF0123456789ABCDEF0123456789ABCDEF01")
	if err != nil {
		t.Fatal(err)
	}
	observedAt := time.Date(2026, time.November, 27, 9, 30, 0, 0, time.FixedZone("test", 3*60*60+30*60))
	observation, err := ports.NewPRObservation(target, ports.PRStateMerged, ports.UnknownAuthorLogin(), head, observedAt)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := ports.NewPRIdentity(repository, observation)
	if err != nil {
		t.Fatal(err)
	}
	if !identity.Valid() || identity.SourceURL() != "https://github.com/CanonicalOwner/Canonical.Repo/pull/17" {
		t.Fatalf("invalid canonical PR identity: %#v", identity)
	}
	if identity.HeadSHA().String() != "abcdef0123456789abcdef0123456789abcdef01" {
		t.Fatalf("head SHA = %q", identity.HeadSHA().String())
	}
	if got := identity.ObservedAt(); got.Location() != time.UTC || got.Hour() != 6 || got.Minute() != 0 {
		t.Fatalf("observation time was not normalized to UTC: %s", got)
	}
	if _, known := identity.Author().Value(); known {
		t.Fatal("missing author was not preserved as unknown")
	}
}

func TestPRIdentityRejectsMismatchedRepositoryOrPullRequest(t *testing.T) {
	base, _ := domain.NewTarget("Owner", "Repo", 17)
	otherPR, _ := domain.NewTarget("Owner", "Repo", 18)
	repository, err := ports.NewPublicRepositoryIdentity(base)
	if err != nil {
		t.Fatal(err)
	}
	head, _ := domain.ParseSHA("0123456789abcdef0123456789abcdef01234567")
	observation, err := ports.NewPRObservation(otherPR, ports.PRStateOpen, ports.UnknownAuthorLogin(), head, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ports.NewPRIdentity(repository, observation); err == nil {
		t.Fatal("NewPRIdentity accepted a different pull request number")
	}
	if identity, err := ports.NewPRIdentity(ports.PublicRepositoryIdentity{}, observation); err == nil || identity.Valid() {
		t.Fatal("NewPRIdentity accepted an unconfirmed repository")
	}
}

func TestAuthorLoginPreservesBotIdentityAndRedactsFormatting(t *testing.T) {
	login, err := ports.NewAuthorLogin("ci-helper[bot]")
	if err != nil {
		t.Fatal(err)
	}
	if got, known := login.Value(); !known || got != "ci-helper[bot]" {
		t.Fatalf("author login = %q, known=%t", got, known)
	}
	if got := fmt.Sprintf("%+v", login); strings.Contains(got, "ci-helper") {
		t.Fatalf("author identity leaked through formatting: %q", got)
	}
	if _, err := ports.NewAuthorLogin("\n"); err == nil {
		t.Fatal("malformed author login was accepted")
	}
	if _, err := ports.NewAuthorLogin("user\uFFFDname"); err == nil {
		t.Fatal("replacement character in author login was accepted")
	}
}

func TestAcquisitionFailureClassificationIsProviderNeutralAndSanitized(t *testing.T) {
	err := ports.NewAcquisitionError(ports.FailureUnknownVisibility)
	if got, ok := ports.FailureKindOf(err); !ok || got != ports.FailureUnknownVisibility {
		t.Fatalf("FailureKindOf() = %q, %t", got, ok)
	}
	if strings.Contains(err.Error(), "github.com") || strings.Contains(err.Error(), "private") {
		t.Fatalf("failure message exposed provider detail: %q", err)
	}
}
