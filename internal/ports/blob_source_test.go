package ports

import (
	"context"
	"strings"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

func TestFileVersionStatesKeepAbsenceUnsupportedAndUnavailableDistinct(t *testing.T) {
	if FileIdentityUnavailable == FileIdentityPathAbsent ||
		FileIdentityUnavailable == FileIdentityRegularFile ||
		FileIdentityUnavailable == FileIdentityUnsupportedObject {
		t.Fatal("the zero value must not represent an acquired file state")
	}
	if FileContentUnavailable == FileContentVerifiedSupportedText ||
		FileContentUnavailable == FileContentVerifiedUnsupportedText {
		t.Fatal("the zero value must not represent verified content")
	}
	if !FileIdentityPathAbsent.Valid() || !FileIdentityRegularFile.Valid() ||
		!FileIdentityUnsupportedObject.Valid() || !FileContentVerifiedSupportedText.Valid() ||
		!FileContentVerifiedUnsupportedText.Valid() {
		t.Fatal("acquisition states must be valid explicit values")
	}
}

func TestBlobFailureIsTypedAndSanitized(t *testing.T) {
	failure := NewBlobError(BlobFailureBlobHashMismatch)
	if got := failure.Kind(); got != BlobFailureBlobHashMismatch {
		t.Fatalf("Kind() = %q", got)
	}
	if strings.Contains(failure.Error(), "blob hash mismatch") || strings.Contains(failure.Error(), "sha") {
		t.Fatalf("diagnostic exposes untrusted details: %q", failure.Error())
	}
	if got, ok := BlobErrorOf(failure); !ok || got.Kind() != BlobFailureBlobHashMismatch {
		t.Fatal("BlobErrorOf did not recover the typed failure")
	}
	if NewBlobError("untrusted upstream text").Kind() != BlobFailureSource {
		t.Fatal("unknown failure kinds must normalize to the sanitized source failure")
	}
}

type blobSourceFunc func(context.Context, PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (FileVersion, error)

func (source blobSourceFunc) ReadFile(ctx context.Context, repository PublicRepositoryIdentity, commit domain.SHA, path domain.RepoPath) (FileVersion, error) {
	return source(ctx, repository, commit, path)
}

func TestBlobSourceAcceptsValidatedImmutableIdentity(t *testing.T) {
	target, err := domain.NewTarget("owner", "repo", 7)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := NewPublicRepositoryIdentity(target)
	if err != nil {
		t.Fatal(err)
	}
	commit, err := domain.ParseSHA("0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		t.Fatal(err)
	}
	path, err := domain.NewRepoPath("src/example.go")
	if err != nil {
		t.Fatal(err)
	}
	called := false
	var source BlobSource = blobSourceFunc(func(_ context.Context, gotRepository PublicRepositoryIdentity, gotCommit domain.SHA, gotPath domain.RepoPath) (FileVersion, error) {
		called = true
		if !gotRepository.Valid() || gotRepository.Visibility() != VisibilityPublic || gotCommit != commit || gotPath != path {
			t.Fatal("BlobSource received an unvalidated or changed identity")
		}
		return nil, nil
	})
	if _, err := source.ReadFile(context.Background(), repository, commit, path); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("BlobSource was not called")
	}
}
