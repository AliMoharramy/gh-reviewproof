package ports

import (
	"context"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

const (
	comparisonOriginalText = "0123456789abcdef0123456789abcdef01234567"
	comparisonHeadText     = "89abcdef0123456789abcdef0123456789abcdef"
	comparisonOtherText    = "fedcba9876543210fedcba9876543210fedcba98"
)

func comparisonSHA(t *testing.T, value string) domain.SHA {
	t.Helper()
	sha, err := domain.ParseSHA(value)
	if err != nil {
		t.Fatal(err)
	}
	return sha
}

func TestVerifyComparisonRelationshipRequiresImmutableEvidence(t *testing.T) {
	original := comparisonSHA(t, comparisonOriginalText)
	head := comparisonSHA(t, comparisonHeadText)
	other := comparisonSHA(t, comparisonOtherText)
	validAhead := domain.KnownObservation(ComparisonStatusAhead)
	zero := domain.KnownObservation(int64(0))
	positive := domain.KnownObservation(int64(1))

	tests := []struct {
		name      string
		original  domain.SHA
		head      domain.SHA
		base      domain.Observation[domain.SHA]
		mergeBase domain.Observation[domain.SHA]
		status    domain.Observation[ComparisonProviderStatus]
		aheadBy   domain.Observation[int64]
		behindBy  domain.Observation[int64]
		want      VerifiedRelationship
	}{
		{
			name:     "equal full SHAs are definitive without provider observations",
			original: original, head: original,
			want: VerifiedRelationshipIdentical,
		},
		{
			name:     "verified ahead relationship",
			original: original, head: head,
			base: domain.KnownObservation(original), mergeBase: domain.KnownObservation(original),
			status: validAhead, aheadBy: positive, behindBy: zero,
			want: VerifiedRelationshipAncestor,
		},
		{
			name:     "base mismatch",
			original: original, head: head,
			base: domain.KnownObservation(other), mergeBase: domain.KnownObservation(original),
			status: validAhead, aheadBy: positive, behindBy: zero,
			want: VerifiedRelationshipUnknown,
		},
		{
			name:     "merge base mismatch",
			original: original, head: head,
			base: domain.KnownObservation(original), mergeBase: domain.KnownObservation(other),
			status: validAhead, aheadBy: positive, behindBy: zero,
			want: VerifiedRelationshipUnknown,
		},
		{
			name:     "behind",
			original: original, head: head,
			base: domain.KnownObservation(original), mergeBase: domain.KnownObservation(original),
			status: domain.KnownObservation(ComparisonStatusBehind), aheadBy: zero, behindBy: positive,
			want: VerifiedRelationshipUnknown,
		},
		{
			name:     "diverged",
			original: original, head: head,
			base: domain.KnownObservation(original), mergeBase: domain.KnownObservation(original),
			status: domain.KnownObservation(ComparisonStatusDiverged), aheadBy: positive, behindBy: positive,
			want: VerifiedRelationshipUnknown,
		},
		{
			name:     "provider identical cannot prove distinct SHAs",
			original: original, head: head,
			base: domain.KnownObservation(original), mergeBase: domain.KnownObservation(original),
			status: domain.KnownObservation(ComparisonStatusIdentical), aheadBy: zero, behindBy: zero,
			want: VerifiedRelationshipUnknown,
		},
		{
			name:     "nonzero behind count",
			original: original, head: head,
			base: domain.KnownObservation(original), mergeBase: domain.KnownObservation(original),
			status: validAhead, aheadBy: positive, behindBy: positive,
			want: VerifiedRelationshipUnknown,
		},
		{
			name:     "missing ahead count",
			original: original, head: head,
			base: domain.KnownObservation(original), mergeBase: domain.KnownObservation(original),
			status: validAhead, aheadBy: domain.MissingObservation[int64](), behindBy: zero,
			want: VerifiedRelationshipUnknown,
		},
		{
			name:     "missing behind count",
			original: original, head: head,
			base: domain.KnownObservation(original), mergeBase: domain.KnownObservation(original),
			status: validAhead, aheadBy: positive, behindBy: domain.MissingObservation[int64](),
			want: VerifiedRelationshipUnknown,
		},
		{
			name:     "conflicted status",
			original: original, head: head,
			base: domain.KnownObservation(original), mergeBase: domain.KnownObservation(original),
			status: domain.ConflictedObservation[ComparisonProviderStatus](), aheadBy: positive, behindBy: zero,
			want: VerifiedRelationshipUnknown,
		},
		{
			name:     "abbreviated requested SHA",
			original: domain.SHA{}, head: head,
			base: domain.KnownObservation(original), mergeBase: domain.KnownObservation(original),
			status: validAhead, aheadBy: positive, behindBy: zero,
			want: VerifiedRelationshipUnknown,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := VerifyComparisonRelationship(test.original, test.head, test.base, test.mergeBase,
				test.status, test.aheadBy, test.behindBy)
			if got != test.want {
				t.Fatalf("VerifyComparisonRelationship() = %v, want %v", got, test.want)
			}
		})
	}
}

type comparisonSourceFunc func(context.Context, PublicRepositoryIdentity, domain.SHA, domain.SHA) (ComparisonView, error)

func (source comparisonSourceFunc) Compare(ctx context.Context, repository PublicRepositoryIdentity, original, head domain.SHA) (ComparisonView, error) {
	return source(ctx, repository, original, head)
}

func TestComparisonSourceUsesValidatedPublicIdentityAndImmutablePair(t *testing.T) {
	var _ ComparisonSource = comparisonSourceFunc(nil)
	target, err := domain.NewTarget("owner", "repo", 7)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := NewPublicRepositoryIdentity(target)
	if err != nil {
		t.Fatal(err)
	}
	original := comparisonSHA(t, comparisonOriginalText)
	head := comparisonSHA(t, comparisonHeadText)
	called := false
	source := comparisonSourceFunc(func(_ context.Context, gotRepository PublicRepositoryIdentity, gotOriginal, gotHead domain.SHA) (ComparisonView, error) {
		called = true
		if !gotRepository.Valid() || gotRepository.Visibility() != VisibilityPublic ||
			gotOriginal != original || gotHead != head {
			t.Fatal("comparison source received unvalidated or changed identity")
		}
		return nil, nil
	})
	if _, err := source.Compare(context.Background(), repository, original, head); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("comparison source was not called")
	}
}
