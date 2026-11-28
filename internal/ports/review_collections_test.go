package ports

import (
	"context"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

type fakeReviewCommentsSource struct{}

func (fakeReviewCommentsSource) ListReviewComments(context.Context, PRIdentity) (ReviewCommentsView, error) {
	return nil, nil
}

type fakeReviewThreadsSource struct{}

func (fakeReviewThreadsSource) ListReviewThreads(context.Context, PRIdentity) (ReviewThreadsView, error) {
	return nil, nil
}

var _ ReviewCommentsSource = fakeReviewCommentsSource{}
var _ ReviewThreadsSource = fakeReviewThreadsSource{}

func TestCollectionProvenanceRequiresSamePublicIdentityAttempt(t *testing.T) {
	target, err := domain.NewTarget("owner", "repo", 17)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := NewPublicRepositoryIdentity(target)
	if err != nil {
		t.Fatal(err)
	}
	head, _ := domain.ParseSHA("0123456789abcdef0123456789abcdef01234567")
	author, _ := NewAuthorLogin("review-author")
	observedAt := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	pr, err := NewPRObservation(target, PRStateOpen, author, head, observedAt)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := NewPRIdentity(repository, pr)
	if err != nil {
		t.Fatal(err)
	}
	provenance := ReviewCollectionProvenance{
		Identity:          identity,
		PinnedHead:        domain.KnownObservation(head),
		PinnedObservedAt:  observedAt,
		CaptureStartedAt:  observedAt.Add(time.Second),
		CaptureFinishedAt: observedAt.Add(2 * time.Second),
	}
	if !provenance.ValidFor(identity) {
		t.Fatal("matching valid provenance rejected")
	}
	otherTarget, _ := domain.NewTarget("someone-else", "repo", 17)
	otherRepository, _ := NewPublicRepositoryIdentity(otherTarget)
	otherPR, _ := NewPRObservation(otherTarget, PRStateOpen, author, head, observedAt)
	otherIdentity, _ := NewPRIdentity(otherRepository, otherPR)
	if provenance.ValidFor(otherIdentity) {
		t.Fatal("different repository provenance accepted")
	}
	otherAuthor, _ := NewAuthorLogin("different-author")
	otherAuthorPR, _ := NewPRObservation(target, PRStateOpen, otherAuthor, head, observedAt)
	otherAuthorIdentity, _ := NewPRIdentity(repository, otherAuthorPR)
	if SameIdentityAttempt(identity, otherAuthorIdentity) {
		t.Fatal("different pinned PR author accepted as the same identity attempt")
	}
	provenance.PinnedObservedAt = observedAt.Add(-time.Second)
	if provenance.ValidFor(identity) {
		t.Fatal("provenance from a different initial identity observation accepted")
	}
	provenance.PinnedObservedAt = observedAt
	provenance.PinnedHead = domain.MissingObservation[domain.SHA]()
	if provenance.ValidFor(identity) {
		t.Fatal("missing pinned head provenance accepted")
	}
}

func TestReviewCollectionErrorIsFixedAndSanitized(t *testing.T) {
	err := NewReviewCollectionError(CollectionFailureRateLimited, "rate_limited", false)
	if err == nil || err.Fatal() || err.Kind() != CollectionFailureRateLimited {
		t.Fatalf("error = %#v; want nonfatal rate limit", err)
	}
	if got := err.Error(); got == "" || got == "rate_limited" || got == "raw upstream body" {
		t.Fatalf("unsafe collection error text %q", got)
	}
}
