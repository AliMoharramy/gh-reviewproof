package github

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const (
	blobTestCommitSHA = testOwnerSHA
	blobTestRootSHA   = testHeadSHA
	blobTestChildSHA  = "1111111111111111111111111111111111111111"
	blobTestHelloSHA  = "b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0"
	blobTestEmptySHA  = "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391"
)

type blobTestTreeEntry struct {
	path     string
	mode     string
	typeName string
	sha      string
}

func blobTestRepository(t *testing.T) ports.PublicRepositoryIdentity {
	t.Helper()
	repository, err := ports.NewPublicRepositoryIdentity(testTarget(t))
	if err != nil {
		t.Fatal(err)
	}
	return repository
}

func blobTestPath(t *testing.T, value string) domain.RepoPath {
	t.Helper()
	path, err := domain.NewRepoPath(value)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func blobTestSHA(t *testing.T, value string) domain.SHA {
	t.Helper()
	sha, err := domain.ParseSHA(value)
	if err != nil {
		t.Fatal(err)
	}
	return sha
}

func blobTestAdapter(t *testing.T, budget *InvocationBudget, roundTrip transportRoundTripFunc) *BlobAdapter {
	t.Helper()
	t.Cleanup(budget.Release)
	adapter, err := NewBlobAdapter(testClient(t, budget, roundTrip))
	if err != nil {
		t.Fatal(err)
	}
	return adapter
}

func blobTestRead(t *testing.T, path string, roundTrip transportRoundTripFunc) (ports.FileVersion, error, *InvocationBudget) {
	t.Helper()
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, roundTrip)
	view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, path))
	return view, err, budget
}

func blobCommitJSON(commitSHA, rootTreeSHA string) []byte {
	body, _ := json.Marshal(map[string]any{
		"sha":      commitSHA,
		"url":      "https://untrusted.example/commit",
		"html_url": "https://untrusted.example/commit-page",
		"tree":     map[string]any{"sha": rootTreeSHA, "url": "https://untrusted.example/tree"},
		"message":  "synthetic fixture",
	})
	return body
}

func blobTreeJSON(treeSHA string, entries []blobTestTreeEntry, truncated bool) []byte {
	wireEntries := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		wireEntries = append(wireEntries, map[string]any{
			"path": entry.path,
			"mode": entry.mode,
			"type": entry.typeName,
			"sha":  entry.sha,
			"size": 5,
			"url":  "https://untrusted.example/blob",
		})
	}
	body, _ := json.Marshal(map[string]any{
		"sha":       treeSHA,
		"url":       "https://untrusted.example/tree",
		"tree":      wireEntries,
		"truncated": truncated,
	})
	return body
}

func blobContentsJSON(path, blobSHA string, content []byte) []byte {
	return blobContentsJSONWithFields(map[string]any{
		"type":         "file",
		"path":         path,
		"sha":          blobSHA,
		"size":         len(content),
		"encoding":     "base64",
		"content":      base64.StdEncoding.EncodeToString(content),
		"url":          "https://untrusted.example/blob",
		"git_url":      "https://untrusted.example/git-blob",
		"download_url": "https://untrusted.example/download",
	})
}

func blobContentsJSONWithFields(fields map[string]any) []byte {
	body, _ := json.Marshal(fields)
	return body
}

func blobResponse(request *http.Request, body []byte) (*http.Response, error) {
	return successResponse(request, body), nil
}

func blobSingleFileTransport(path string, treeEntry blobTestTreeEntry, contents []byte) transportRoundTripFunc {
	return blobSingleFileTransportWithBodies(path, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA),
		blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{treeEntry}, false), contents)
}

func blobSingleFileTransportWithBodies(path string, commitBody, treeBody, contentsBody []byte) transportRoundTripFunc {
	commitRoute := "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA
	treeRoute := "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA
	contentsRoute := "/repos/Owner/Repo_Name/contents/" + path
	return func(request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case commitRoute:
			return blobResponse(request, commitBody)
		case treeRoute:
			return blobResponse(request, treeBody)
		case contentsRoute:
			return blobResponse(request, contentsBody)
		default:
			return nil, fmt.Errorf("unexpected synthetic request path %q", request.URL.Path)
		}
	}
}

func isBlobError(err error) bool {
	_, ok := ports.BlobErrorOf(err)
	return ok
}

func requireBlobFailure(t *testing.T, err error, want ports.BlobFailureKind) {
	t.Helper()
	blobError, ok := ports.BlobErrorOf(err)
	if !ok || blobError.Kind() != want {
		t.Fatalf("error = %v, want typed blob failure %q", err, want)
	}
}

func TestBlobAdapterReadsExactNestedFileAtImmutableCommit(t *testing.T) {
	path := "dir/has ?%#雪.txt"
	fileEntry := blobTestTreeEntry{path: "has ?%#雪.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA}
	var requests []string
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
		requests = append(requests, request.URL.String())
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			return blobResponse(request, blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: "dir", mode: "040000", typeName: "tree", sha: blobTestChildSHA}}, false))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestChildSHA:
			return blobResponse(request, blobTreeJSON(blobTestChildSHA, []blobTestTreeEntry{fileEntry}, false))
		case "/repos/Owner/Repo_Name/contents/" + path:
			return blobResponse(request, blobContentsJSON(path, blobTestHelloSHA, []byte("hello")))
		default:
			return nil, fmt.Errorf("unexpected request URL %q", request.URL.String())
		}
	})

	view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, path))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	defer view.Release()
	wantRequests := []string{
		"https://api.github.com/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA,
		"https://api.github.com/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA,
		"https://api.github.com/repos/Owner/Repo_Name/git/trees/" + blobTestChildSHA,
		"https://api.github.com/repos/Owner/Repo_Name/contents/dir/has%20%3F%25%23%E9%9B%AA.txt?ref=" + blobTestCommitSHA,
	}
	if fmt.Sprint(requests) != fmt.Sprint(wantRequests) {
		t.Fatalf("requests = %#v, want fixed immutable routes %#v", requests, wantRequests)
	}
	if len(requests) != 4 || budget.RequestCount() != 4 || view.TraversalCount() != 2 {
		t.Fatalf("request/traversal counts = %d/%d/%d, want 4/4/2", len(requests), budget.RequestCount(), view.TraversalCount())
	}
	if strings.Contains(strings.Join(requests, " "), "untrusted.example") {
		t.Fatal("a response-provided URL controlled an acquisition request")
	}
	if !view.Retained() || view.Repository().Visibility() != ports.VisibilityPublic ||
		view.RequestedCommit().String() != blobTestCommitSHA || view.RequestedPath().String() != path ||
		view.IdentityState() != ports.FileIdentityRegularFile {
		t.Fatalf("file identity = retained %t, repo %v, commit %v, path %v, state %v",
			view.Retained(), view.Repository().Visibility(), view.RequestedCommit(), view.RequestedPath(), view.IdentityState())
	}
	if got := view.ReturnedCommitSHA(); !got.Known() || got.Value.String() != blobTestCommitSHA {
		t.Fatalf("returned commit SHA = %#v", got)
	}
	if got := view.RootTreeSHA(); !got.Known() || got.Value.String() != blobTestRootSHA {
		t.Fatalf("root tree SHA = %#v", got)
	}
	if got := view.ExpectedBlobSHA(); !got.Known() || got.Value.String() != blobTestHelloSHA ||
		view.ReturnedBlobSHA() != got || view.VerifiedBlobSHA() != got {
		t.Fatalf("expected/returned/verified blob identities = %#v / %#v / %#v", view.ExpectedBlobSHA(), view.ReturnedBlobSHA(), view.VerifiedBlobSHA())
	}
	if view.ContentState() != ports.FileContentVerifiedSupportedText ||
		view.DecodedSize().Value != 5 || view.ReportedSize().Value != 5 ||
		view.LineCount().Value != 1 || view.TrailingNewline().Value {
		t.Fatalf("content evidence = state %v, size %v/%v, lines %v, trailing LF %v",
			view.ContentState(), view.DecodedSize(), view.ReportedSize(), view.LineCount(), view.TrailingNewline())
	}
	first, ok := view.ContentCopy()
	if !ok || string(first) != "hello" {
		t.Fatalf("ContentCopy() = %q, %t", first, ok)
	}
	first[0] = 'H'
	second, ok := view.ContentCopy()
	if !ok || string(second) != "hello" {
		t.Fatalf("ContentCopy() was not detached: %q, %t", second, ok)
	}
	provenance := view.Provenance()
	if !provenance.Valid() || provenance.CommitSource != ports.BlobEndpointGitCommit ||
		provenance.TreeSource != ports.BlobEndpointGitTree || provenance.ContentSource != ports.BlobEndpointRepositoryContents {
		t.Fatalf("provenance = %#v", provenance)
	}
	if budget.RetainedPayloads().Used() == 0 {
		t.Fatal("file view did not retain its bounded evidence lease")
	}
	view.Release()
	budget.Release()
	if view.Retained() || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("release left view/budget retained: %t/%d", view.Retained(), budget.RetainedPayloads().Used())
	}
	if data, ok := view.ContentCopy(); ok || data != nil || view.ContentState() != ports.FileContentUnavailable {
		t.Fatalf("released content = %q, %t, state %v", data, ok, view.ContentState())
	}
	view.Release()
}

func TestBlobAdapterVerifiedEmptyFileIsDistinctFromUnavailableContent(t *testing.T) {
	path := "empty.txt"
	entry := blobTestTreeEntry{path: path, mode: "100644", typeName: "blob", sha: blobTestEmptySHA}
	view, err, budget := blobTestRead(t, path, blobSingleFileTransport(path, entry,
		blobContentsJSON(path, blobTestEmptySHA, []byte{})))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	defer view.Release()
	data, ok := view.ContentCopy()
	if !ok || len(data) != 0 || view.ContentState() != ports.FileContentVerifiedSupportedText ||
		!view.DecodedSize().Known() || view.DecodedSize().Value != 0 || !view.LineCount().Known() || view.LineCount().Value != 0 {
		t.Fatalf("empty content was not distinguished: data=%#v ok=%t state=%v size=%v lines=%v",
			data, ok, view.ContentState(), view.DecodedSize(), view.LineCount())
	}
	if budget.RetainedPayloads().Used() == 0 {
		t.Fatal("verified empty file did not retain its metadata lease")
	}
}

func TestBlobAdapterPreservesSupportedTextFinalNewline(t *testing.T) {
	path := "line.txt"
	const newlineSHA = "ce013625030ba8dba906f756967f9e9ca394464a"
	view, err, _ := blobTestRead(t, path, blobSingleFileTransport(path,
		blobTestTreeEntry{path: path, mode: "100644", typeName: "blob", sha: newlineSHA},
		blobContentsJSON(path, newlineSHA, []byte("hello\n"))))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	defer view.Release()
	data, ok := view.ContentCopy()
	if !ok || string(data) != "hello\n" || !view.LineCount().Known() || view.LineCount().Value != 1 ||
		!view.TrailingNewline().Known() || !view.TrailingNewline().Value {
		t.Fatalf("final newline was not preserved: content=%q lines=%v trailing LF=%v", data, view.LineCount(), view.TrailingNewline())
	}
}

func TestBlobAdapterDistinguishesPathAbsenceFromProviderNotFound(t *testing.T) {
	path := "missing.txt"
	calls := 0
	adapter := blobTestAdapter(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		calls++
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			return blobResponse(request, blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: "Missing.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA}}, false))
		default:
			return nil, fmt.Errorf("unexpected request %q", request.URL.String())
		}
	})
	view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, path))
	if view == nil {
		t.Fatal("verified path absence should retain its tree evidence")
	}
	defer view.Release()
	requireBlobFailure(t, err, ports.BlobFailurePathAbsent)
	if view.IdentityState() != ports.FileIdentityPathAbsent || view.TerminalEntry().State != domain.ObservationMissing || calls != 2 {
		t.Fatalf("path absence evidence/state/calls = %v/%v/%d", view.TerminalEntry(), view.IdentityState(), calls)
	}
	if got := view.Limitations(); len(got) != 1 || got[0] != ports.BlobFailurePathAbsent {
		t.Fatalf("limitations = %#v", got)
	}

	notFoundAdapter := blobTestAdapter(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		response := successResponse(request, []byte(`{"message":"resource not found"}`))
		response.StatusCode = http.StatusNotFound
		return response, nil
	})
	notFoundView, notFoundErr := notFoundAdapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, path))
	if notFoundView == nil {
		t.Fatal("provider failure should retain the requested-file view")
	}
	defer notFoundView.Release()
	requireBlobFailure(t, notFoundErr, ports.BlobFailureNotFoundOrHidden)
	if notFoundView.IdentityState() != ports.FileIdentityUnavailable || notFoundView.IdentityState() == ports.FileIdentityPathAbsent ||
		notFoundView.TerminalEntry().State != domain.ObservationUnknown || notFoundView.TraversalCount() != 0 {
		t.Fatalf("provider 404 was misreported as exact path absence: identity=%v terminal=%v traversals=%d",
			notFoundView.IdentityState(), notFoundView.TerminalEntry(), notFoundView.TraversalCount())
	}
}

func TestBlobAdapterRejectsCommitTreeAndUnsupportedObjectIdentity(t *testing.T) {
	path := "file.txt"
	tests := []struct {
		name         string
		commitBody   []byte
		treeBody     []byte
		want         ports.BlobFailureKind
		wantState    ports.FileIdentityState
		wantRequests int
	}{
		{
			name:         "commit SHA mismatch",
			commitBody:   blobCommitJSON(blobTestChildSHA, blobTestRootSHA),
			treeBody:     blobTreeJSON(blobTestRootSHA, nil, false),
			want:         ports.BlobFailureCommitIdentityConflict,
			wantState:    ports.FileIdentityUnavailable,
			wantRequests: 1,
		},
		{
			name:         "tree SHA mismatch",
			commitBody:   blobCommitJSON(blobTestCommitSHA, blobTestRootSHA),
			treeBody:     blobTreeJSON(blobTestChildSHA, nil, false),
			want:         ports.BlobFailureTreeIdentityConflict,
			wantState:    ports.FileIdentityUnavailable,
			wantRequests: 2,
		},
		{
			name:         "truncated tree",
			commitBody:   blobCommitJSON(blobTestCommitSHA, blobTestRootSHA),
			treeBody:     blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: path, mode: "100644", typeName: "blob", sha: blobTestHelloSHA}}, true),
			want:         ports.BlobFailureTreeTruncated,
			wantState:    ports.FileIdentityUnavailable,
			wantRequests: 2,
		},
		{
			name:         "missing truncation metadata",
			commitBody:   blobCommitJSON(blobTestCommitSHA, blobTestRootSHA),
			treeBody:     []byte(`{"sha":"` + blobTestRootSHA + `","tree":[]}`),
			want:         ports.BlobFailureInvalidMetadata,
			wantState:    ports.FileIdentityUnavailable,
			wantRequests: 2,
		},
		{
			name:         "malformed truncation metadata",
			commitBody:   blobCommitJSON(blobTestCommitSHA, blobTestRootSHA),
			treeBody:     []byte(`{"sha":"` + blobTestRootSHA + `","truncated":"false","tree":[]}`),
			want:         ports.BlobFailureInvalidMetadata,
			wantState:    ports.FileIdentityUnavailable,
			wantRequests: 2,
		},
		{
			name:         "missing entries array",
			commitBody:   blobCommitJSON(blobTestCommitSHA, blobTestRootSHA),
			treeBody:     []byte(`{"sha":"` + blobTestRootSHA + `","truncated":false}`),
			want:         ports.BlobFailureInvalidMetadata,
			wantState:    ports.FileIdentityUnavailable,
			wantRequests: 2,
		},
		{
			name:         "malformed entries array",
			commitBody:   blobCommitJSON(blobTestCommitSHA, blobTestRootSHA),
			treeBody:     []byte(`{"sha":"` + blobTestRootSHA + `","truncated":false,"tree":{}}`),
			want:         ports.BlobFailureInvalidMetadata,
			wantState:    ports.FileIdentityUnavailable,
			wantRequests: 2,
		},
		{
			name:         "symlink",
			commitBody:   blobCommitJSON(blobTestCommitSHA, blobTestRootSHA),
			treeBody:     blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: path, mode: "120000", typeName: "blob", sha: blobTestHelloSHA}}, false),
			want:         ports.BlobFailureUnsupportedObjectType,
			wantState:    ports.FileIdentityUnsupportedObject,
			wantRequests: 2,
		},
		{
			name:         "submodule",
			commitBody:   blobCommitJSON(blobTestCommitSHA, blobTestRootSHA),
			treeBody:     blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: path, mode: "160000", typeName: "commit", sha: blobTestHelloSHA}}, false),
			want:         ports.BlobFailureUnsupportedObjectType,
			wantState:    ports.FileIdentityUnsupportedObject,
			wantRequests: 2,
		},
		{
			name:         "directory at terminal path",
			commitBody:   blobCommitJSON(blobTestCommitSHA, blobTestRootSHA),
			treeBody:     blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: path, mode: "040000", typeName: "tree", sha: blobTestChildSHA}}, false),
			want:         ports.BlobFailureUnsupportedObjectType,
			wantState:    ports.FileIdentityUnsupportedObject,
			wantRequests: 2,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			transport := blobSingleFileTransportWithBodies(path, test.commitBody, test.treeBody, blobContentsJSON(path, blobTestHelloSHA, []byte("hello")))
			view, err, _ := blobTestRead(t, path, func(request *http.Request) (*http.Response, error) {
				calls++
				return transport(request)
			})
			if view == nil {
				t.Fatal("failure did not retain partial file evidence")
			}
			defer view.Release()
			requireBlobFailure(t, err, test.want)
			if calls != test.wantRequests || view.IdentityState() != test.wantState {
				t.Fatalf("requests/state = %d/%v, want %d/%v", calls, view.IdentityState(), test.wantRequests, test.wantState)
			}
			if view.IdentityState() == ports.FileIdentityPathAbsent || view.TerminalEntry().State == domain.ObservationMissing {
				t.Fatalf("invalid or unsupported tree evidence became definitive absence: identity=%v terminal=%v", view.IdentityState(), view.TerminalEntry())
			}
			if test.wantRequests == 2 {
				traversal, ok := view.TraversalAt(0)
				if !ok || traversal.Entry.State == domain.ObservationMissing {
					t.Fatalf("invalid or unsupported tree observation became Missing: traversal=%v present=%t", traversal.Entry, ok)
				}
			}
		})
	}
}

func TestBlobAdapterValidatesContentsMetadataSizeEncodingAndGitHash(t *testing.T) {
	path := "file.txt"
	base := map[string]any{
		"type": "file", "path": path, "sha": blobTestHelloSHA, "size": 5,
		"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte("hello")),
	}
	tests := []struct {
		name   string
		mutate func(map[string]any)
		want   ports.BlobFailureKind
	}{
		{name: "wrong content type", mutate: func(fields map[string]any) { fields["type"] = "symlink" }, want: ports.BlobFailureUnsupportedObjectType},
		{name: "wrong returned path", mutate: func(fields map[string]any) { fields["path"] = "other.txt" }, want: ports.BlobFailureConflictingObservation},
		{name: "returned blob differs from tree", mutate: func(fields map[string]any) { fields["sha"] = blobTestChildSHA }, want: ports.BlobFailureConflictingObservation},
		{name: "reported size mismatch", mutate: func(fields map[string]any) { fields["size"] = 6 }, want: ports.BlobFailureSizeMismatch},
		{name: "invalid base64", mutate: func(fields map[string]any) { fields["content"] = "%%%=" }, want: ports.BlobFailureInvalidBase64},
		{name: "decoded bytes hash mismatch", mutate: func(fields map[string]any) { fields["content"] = base64.StdEncoding.EncodeToString([]byte("other")) }, want: ports.BlobFailureBlobHashMismatch},
		{name: "unsupported response encoding", mutate: func(fields map[string]any) { fields["encoding"] = "none" }, want: ports.BlobFailureUnsupportedContentEncoding},
		{name: "missing content", mutate: func(fields map[string]any) { delete(fields, "content") }, want: ports.BlobFailureMissingContent},
		{name: "missing content encoding", mutate: func(fields map[string]any) { delete(fields, "encoding") }, want: ports.BlobFailureInvalidMetadata},
		{name: "reported content exceeds limit", mutate: func(fields map[string]any) { fields["size"] = maximumDecodedFileBytes + 1 }, want: ports.BlobFailureResourceLimit},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fields := make(map[string]any, len(base)+2)
			for key, value := range base {
				fields[key] = value
			}
			test.mutate(fields)
			view, err, _ := blobTestRead(t, path, blobSingleFileTransport(path,
				blobTestTreeEntry{path: path, mode: "100644", typeName: "blob", sha: blobTestHelloSHA}, blobContentsJSONWithFields(fields)))
			if view == nil {
				t.Fatal("contents failure did not retain tree identity")
			}
			defer view.Release()
			requireBlobFailure(t, err, test.want)
			if view.IdentityState() != ports.FileIdentityRegularFile || view.ExpectedBlobSHA().Value.String() != blobTestHelloSHA {
				t.Fatalf("validated tree identity was lost: state=%v expected=%v", view.IdentityState(), view.ExpectedBlobSHA())
			}
			if test.want != ports.BlobFailureUnsupportedObjectType && test.want != ports.BlobFailureUnsupportedContentEncoding &&
				view.ContentState() != ports.FileContentUnavailable {
				t.Fatalf("failed content was exposed with state %v", view.ContentState())
			}
		})
	}
}

func TestBlobAdapterRetainsHashVerifiedUnsupportedTextWithoutRangeFacts(t *testing.T) {
	lfs := []byte("version https://git-lfs.github.com/spec/v1\n")
	tests := []struct {
		name    string
		content []byte
		sha     string
		want    ports.BlobFailureKind
	}{
		{name: "CRLF", content: []byte("a\r\nb"), sha: "0c991fcb4fe1739224d4a0df2973df2de4eef4ad", want: ports.BlobFailureUnsupportedTextEncoding},
		{name: "bare CR", content: []byte("a\rb"), sha: "2fe40ba389048204a83882bc3f75bf2188db6d47", want: ports.BlobFailureUnsupportedTextEncoding},
		{name: "binary NUL", content: []byte{0, 1, 2}, sha: "8352675d67aed6625ece79af41c27fdb4ee2e867", want: ports.BlobFailureUnsupportedTextEncoding},
		{name: "invalid UTF-8", content: []byte{255, 'a'}, sha: "19c9347c902bfcc15fe23e50046459a13fc9efeb", want: ports.BlobFailureUnsupportedTextEncoding},
		{name: "Git LFS pointer", content: lfs, sha: "f8a898db217a5a85ed8b3d25b34c1df1d1094c46", want: ports.BlobFailureLFSAmbiguity},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := "opaque.dat"
			view, err, _ := blobTestRead(t, path, blobSingleFileTransport(path,
				blobTestTreeEntry{path: path, mode: "100644", typeName: "blob", sha: test.sha},
				blobContentsJSON(path, test.sha, test.content)))
			if view == nil {
				t.Fatal("unsupported text did not retain its independently verified identity")
			}
			defer view.Release()
			requireBlobFailure(t, err, test.want)
			if view.ContentState() != ports.FileContentVerifiedUnsupportedText ||
				view.VerifiedBlobSHA().Value.String() != test.sha || view.LineCount().State != domain.ObservationUnsupported ||
				view.TrailingNewline().State != domain.ObservationUnsupported {
				t.Fatalf("unsupported content facts = state %v, hash %v, lines %v, trailing LF %v",
					view.ContentState(), view.VerifiedBlobSHA(), view.LineCount(), view.TrailingNewline())
			}
			copy, ok := view.ContentCopy()
			if !ok || string(copy) != string(test.content) {
				t.Fatalf("verified unsupported bytes = %q, %t", copy, ok)
			}
		})
	}
}

func TestBlobAdapterRejectsMalformedAndDuplicateCriticalMetadata(t *testing.T) {
	path := "file.txt"
	tests := []struct {
		name         string
		commitBody   []byte
		treeBody     []byte
		contentsBody []byte
		want         ports.BlobFailureKind
	}{
		{
			name:       "duplicate commit SHA",
			commitBody: []byte(`{"sha":"` + blobTestCommitSHA + `","sha":"` + blobTestCommitSHA + `","tree":{"sha":"` + blobTestRootSHA + `"}}`),
			want:       ports.BlobFailureConflictingObservation,
		},
		{
			name:       "duplicate tree entry path",
			commitBody: blobCommitJSON(blobTestCommitSHA, blobTestRootSHA),
			treeBody:   []byte(`{"sha":"` + blobTestRootSHA + `","truncated":false,"tree":[{"path":"file.txt","path":"file.txt","mode":"100644","type":"blob","sha":"` + blobTestHelloSHA + `"}]}`),
			want:       ports.BlobFailureConflictingObservation,
		},
		{
			name:         "duplicate contents SHA",
			commitBody:   blobCommitJSON(blobTestCommitSHA, blobTestRootSHA),
			treeBody:     blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: path, mode: "100644", typeName: "blob", sha: blobTestHelloSHA}}, false),
			contentsBody: []byte(`{"type":"file","path":"file.txt","sha":"` + blobTestHelloSHA + `","sha":"` + blobTestHelloSHA + `","size":5,"encoding":"base64","content":"aGVsbG8="}`),
			want:         ports.BlobFailureConflictingObservation,
		},
		{
			name:       "tree array duplicated exact path",
			commitBody: blobCommitJSON(blobTestCommitSHA, blobTestRootSHA),
			treeBody:   blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: path, mode: "100644", typeName: "blob", sha: blobTestHelloSHA}, {path: path, mode: "100644", typeName: "blob", sha: blobTestHelloSHA}}, false),
			want:       ports.BlobFailureConflictingObservation,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			commitBody := test.commitBody
			if commitBody == nil {
				commitBody = blobCommitJSON(blobTestCommitSHA, blobTestRootSHA)
			}
			treeBody := test.treeBody
			if treeBody == nil {
				treeBody = blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: path, mode: "100644", typeName: "blob", sha: blobTestHelloSHA}}, false)
			}
			contentsBody := test.contentsBody
			if contentsBody == nil {
				contentsBody = blobContentsJSON(path, blobTestHelloSHA, []byte("hello"))
			}
			view, err, _ := blobTestRead(t, path, blobSingleFileTransportWithBodies(path, commitBody, treeBody, contentsBody))
			if view == nil {
				t.Fatal("malformed upstream metadata did not return a typed partial view")
			}
			defer view.Release()
			requireBlobFailure(t, err, test.want)
		})
	}
}

func TestBlobAdapterRejectsInvalidUTF8MetadataWithoutLeakingBody(t *testing.T) {
	path := "file.txt"
	invalid := []byte{'{', '"', 'x', '"', ':', '"', 0xff, '"', '}'}
	adapter := blobTestAdapter(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return blobResponse(request, invalid)
	})
	view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, path))
	if view == nil {
		t.Fatal("invalid provider response should return its typed partial view")
	}
	defer view.Release()
	requireBlobFailure(t, err, ports.BlobFailureInvalidMetadata)
	if strings.Contains(err.Error(), string([]byte{0xff})) || view.ReturnedCommitSHA().Known() {
		t.Fatalf("invalid provider bytes leaked or produced identity: err=%q sha=%v", err, view.ReturnedCommitSHA())
	}
}

func TestBlobAdapterEnforcesSharedRetainedPayloadBudgetAndNoBlobFallback(t *testing.T) {
	path := "large.txt"
	budget := testBudget(t)
	filler, err := budget.RetainedPayloads().Reserve((32 << 20) - 1)
	if err != nil {
		t.Fatal(err)
	}
	defer filler.Release()
	calls := 0
	adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
		calls++
		return blobResponse(request, []byte(`{}`))
	})
	view, readErr := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, path))
	if view != nil {
		view.Release()
	}
	requireBlobFailure(t, readErr, ports.BlobFailureResourceLimit)
	if calls != 0 || budget.RequestCount() != 0 {
		t.Fatalf("resource admission issued requests: calls=%d count=%d", calls, budget.RequestCount())
	}

	largeContents := blobContentsJSONWithFields(map[string]any{
		"type": "file", "path": path, "sha": blobTestHelloSHA,
		"size": maximumDecodedFileBytes + 1, "encoding": "base64",
	})
	calls = 0
	adapter = blobTestAdapter(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		calls++
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			return blobResponse(request, blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: path, mode: "100644", typeName: "blob", sha: blobTestHelloSHA}}, false))
		case "/repos/Owner/Repo_Name/contents/" + path:
			return blobResponse(request, largeContents)
		default:
			return nil, fmt.Errorf("unexpected route; Git blob fallback is forbidden: %q", request.URL.String())
		}
	})
	view, readErr = adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, path))
	if view == nil {
		t.Fatal("size limit should retain the verified tree identity")
	}
	defer view.Release()
	requireBlobFailure(t, readErr, ports.BlobFailureResourceLimit)
	if calls != 3 || view.Provenance().ContentSource != ports.BlobEndpointRepositoryContents {
		t.Fatalf("oversized content fallback/source = %d/%v, want three fixed routes and Contents", calls, view.Provenance().ContentSource)
	}
}

func TestBlobAdapterRejectsInvalidInputsBeforeNetwork(t *testing.T) {
	var calls int
	adapter := blobTestAdapter(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		calls++
		return blobResponse(request, []byte(`{}`))
	})
	validRepo := blobTestRepository(t)
	validSHA := blobTestSHA(t, blobTestCommitSHA)
	validPath := blobTestPath(t, "file.txt")
	if _, err := adapter.ReadFile(context.Background(), ports.PublicRepositoryIdentity{}, validSHA, validPath); !isBlobError(err) {
		t.Fatalf("invalid repository error = %v", err)
	}
	if _, err := adapter.ReadFile(context.Background(), validRepo, domain.SHA{}, validPath); !isBlobError(err) {
		t.Fatalf("invalid commit error = %v", err)
	}
	if _, err := adapter.ReadFile(context.Background(), validRepo, validSHA, domain.RepoPath{}); !isBlobError(err) {
		t.Fatalf("invalid path error = %v", err)
	}
	if _, err := adapter.ReadFile(nil, validRepo, validSHA, validPath); !isBlobError(err) {
		t.Fatalf("nil context error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := adapter.ReadFile(ctx, validRepo, validSHA, validPath); !isBlobError(err) {
		t.Fatalf("canceled context error = %v", err)
	}
	if calls != 0 {
		t.Fatalf("invalid inputs issued %d network requests", calls)
	}
}

func TestBlobFileVersionConcurrentReadsAndReleaseAreSafe(t *testing.T) {
	path := "file.txt"
	view, err, _ := blobTestRead(t, path, blobSingleFileTransport(path,
		blobTestTreeEntry{path: path, mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
		blobContentsJSON(path, blobTestHelloSHA, []byte("hello"))))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	start := make(chan struct{})
	var workers sync.WaitGroup
	for index := 0; index < 8; index++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			for count := 0; count < 100; count++ {
				_, _ = view.ContentCopy()
				_ = view.VerifiedBlobSHA()
				_ = view.Limitations()
			}
		}()
	}
	workers.Add(1)
	go func() {
		defer workers.Done()
		<-start
		view.Release()
	}()
	close(start)
	workers.Wait()
	view.Release()
	if view.Retained() {
		t.Fatal("concurrent Release left file version retained")
	}
}

func TestBlobCommitAndTreeDecodersKeepMissingAndMalformedIdentityDistinct(t *testing.T) {
	commitCases := []struct {
		name string
		body string
		want ports.BlobFailureKind
	}{
		{name: "missing commit SHA", body: `{"tree":{"sha":"` + blobTestRootSHA + `"}}`, want: ports.BlobFailureCommitIdentityInvalid},
		{name: "null commit SHA", body: `{"sha":null,"tree":{"sha":"` + blobTestRootSHA + `"}}`, want: ports.BlobFailureCommitIdentityInvalid},
		{name: "abbreviated commit SHA", body: `{"sha":"01234567","tree":{"sha":"` + blobTestRootSHA + `"}}`, want: ports.BlobFailureCommitIdentityInvalid},
		{name: "missing root tree", body: `{"sha":"` + blobTestCommitSHA + `"}`, want: ports.BlobFailureTreeIdentityInvalid},
		{name: "null root tree SHA", body: `{"sha":"` + blobTestCommitSHA + `","tree":{"sha":null}}`, want: ports.BlobFailureTreeIdentityInvalid},
		{name: "malformed root tree SHA", body: `{"sha":"` + blobTestCommitSHA + `","tree":{"sha":"bad"}}`, want: ports.BlobFailureTreeIdentityInvalid},
		{name: "duplicate root tree SHA", body: `{"sha":"` + blobTestCommitSHA + `","tree":{"sha":"` + blobTestRootSHA + `","sha":"` + blobTestChildSHA + `"}}`, want: ports.BlobFailureConflictingObservation},
	}
	requested := blobTestSHA(t, blobTestCommitSHA)
	for _, test := range commitCases {
		t.Run("commit/"+test.name, func(t *testing.T) {
			_, failure := decodeCommitObject(context.Background(), []byte(test.body), requested)
			if failure != test.want {
				t.Fatalf("decodeCommitObject() failure = %q, want %q", failure, test.want)
			}
		})
	}

	treeCases := []struct {
		name string
		body string
		want ports.BlobFailureKind
	}{
		{name: "missing tree SHA", body: `{"truncated":false,"tree":[]}`, want: ports.BlobFailureTreeIdentityInvalid},
		{name: "missing truncation", body: `{"sha":"` + blobTestRootSHA + `","tree":[]}`, want: ports.BlobFailureInvalidMetadata},
		{name: "null truncation", body: `{"sha":"` + blobTestRootSHA + `","truncated":null,"tree":[]}`, want: ports.BlobFailureInvalidMetadata},
		{name: "missing entries", body: `{"sha":"` + blobTestRootSHA + `","truncated":false}`, want: ports.BlobFailureInvalidMetadata},
		{name: "missing terminal entry SHA", body: `{"sha":"` + blobTestRootSHA + `","truncated":false,"tree":[{"path":"file.txt","mode":"100644","type":"blob"}]}`, want: ports.BlobFailureInvalidMetadata},
		{name: "malformed terminal entry SHA", body: `{"sha":"` + blobTestRootSHA + `","truncated":false,"tree":[{"path":"file.txt","mode":"100644","type":"blob","sha":"short"}]}`, want: ports.BlobFailureInvalidMetadata},
		{name: "absent path in incomplete tree", body: `{"sha":"` + blobTestRootSHA + `","truncated":true,"tree":[]}`, want: ports.BlobFailureTreeTruncated},
	}
	requestedTree := blobTestSHA(t, blobTestRootSHA)
	for _, test := range treeCases {
		t.Run("tree/"+test.name, func(t *testing.T) {
			_, failure := decodeTreeObject(context.Background(), []byte(test.body), requestedTree, "file.txt")
			if failure != test.want {
				t.Fatalf("decodeTreeObject() failure = %q, want %q", failure, test.want)
			}
		})
	}
}

func TestBlobAdapterAcceptsExecutableModeAndRejectsUnsupportedOrContradictoryModes(t *testing.T) {
	path := "tool"
	view, err, _ := blobTestRead(t, path, blobSingleFileTransport(path,
		blobTestTreeEntry{path: path, mode: "100755", typeName: "blob", sha: blobTestHelloSHA},
		blobContentsJSON(path, blobTestHelloSHA, []byte("hello"))))
	if err != nil {
		t.Fatalf("executable file ReadFile() error = %v", err)
	}
	if view.TerminalEntry().Value.Mode != ports.GitFileModeExecutable || view.IdentityState() != ports.FileIdentityRegularFile {
		t.Fatalf("executable tree entry = %#v state=%v", view.TerminalEntry(), view.IdentityState())
	}
	view.Release()

	cases := []struct {
		name  string
		entry blobTestTreeEntry
		want  ports.BlobFailureKind
	}{
		{name: "syntactically valid unsupported mode", entry: blobTestTreeEntry{path: path, mode: "000000", typeName: "blob", sha: blobTestHelloSHA}, want: ports.BlobFailureUnsupportedObjectType},
		{name: "regular mode with tree type", entry: blobTestTreeEntry{path: path, mode: "100644", typeName: "tree", sha: blobTestHelloSHA}, want: ports.BlobFailureConflictingObservation},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			view, err, _ := blobTestRead(t, path, func(request *http.Request) (*http.Response, error) {
				calls++
				return blobSingleFileTransport(path, test.entry, blobContentsJSON(path, blobTestHelloSHA, []byte("hello")))(request)
			})
			if view == nil {
				t.Fatal("unsupported entry should retain partial identity evidence")
			}
			defer view.Release()
			requireBlobFailure(t, err, test.want)
			if calls != 2 || view.IdentityState() == ports.FileIdentityRegularFile {
				t.Fatalf("unsupported entry issued content request or became eligible: calls=%d state=%v", calls, view.IdentityState())
			}
		})
	}
}

func TestBlobAdapterBoundsDeepTraversalAndStopsAtNonTreeIntermediates(t *testing.T) {
	const depth = 8
	segments := make([]string, 0, depth+1)
	for index := 0; index < depth; index++ {
		segments = append(segments, fmt.Sprintf("dir%d", index))
	}
	segments = append(segments, "leaf.txt")
	path := strings.Join(segments, "/")
	root := blobTestRootSHA
	trees := make(map[string][]byte, depth+1)
	current := root
	for index := 0; index < depth; index++ {
		child := fmt.Sprintf("%040x", index+2)
		trees[current] = blobTreeJSON(current, []blobTestTreeEntry{{path: segments[index], mode: "040000", typeName: "tree", sha: child}}, false)
		current = child
	}
	trees[current] = blobTreeJSON(current, []blobTestTreeEntry{{path: segments[depth], mode: "100644", typeName: "blob", sha: blobTestHelloSHA}}, false)
	var treeRequests int
	adapter := blobTestAdapter(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		switch {
		case request.URL.Path == "/repos/Owner/Repo_Name/git/commits/"+blobTestCommitSHA:
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, root))
		case strings.HasPrefix(request.URL.Path, "/repos/Owner/Repo_Name/git/trees/"):
			treeRequests++
			if request.URL.RawQuery != "" {
				return nil, fmt.Errorf("tree request unexpectedly selected a recursive or user-controlled query")
			}
			sha := strings.TrimPrefix(request.URL.Path, "/repos/Owner/Repo_Name/git/trees/")
			body, ok := trees[sha]
			if !ok {
				return nil, fmt.Errorf("unexpected tree identity %q", sha)
			}
			return blobResponse(request, body)
		case request.URL.Path == "/repos/Owner/Repo_Name/contents/"+path:
			return blobResponse(request, blobContentsJSON(path, blobTestHelloSHA, []byte("hello")))
		default:
			return nil, fmt.Errorf("unexpected deep traversal URL %q", request.URL.String())
		}
	})
	view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, path))
	if err != nil {
		t.Fatalf("deep bounded traversal error = %v", err)
	}
	defer view.Release()
	if treeRequests != depth+1 || view.TraversalCount() != depth+1 {
		t.Fatalf("tree requests/traversals = %d/%d, want %d", treeRequests, view.TraversalCount(), depth+1)
	}

	intermediatePath := "dir/file.txt"
	calls := 0
	intermediateAdapter := blobTestAdapter(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		calls++
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			return blobResponse(request, blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: "dir", mode: "100644", typeName: "blob", sha: blobTestHelloSHA}}, false))
		default:
			return nil, fmt.Errorf("non-tree intermediate triggered an unintended request: %q", request.URL.String())
		}
	})
	partial, failure := intermediateAdapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, intermediatePath))
	if partial == nil {
		t.Fatal("non-tree intermediate should retain verified tree evidence")
	}
	defer partial.Release()
	requireBlobFailure(t, failure, ports.BlobFailureUnsupportedObjectType)
	if calls != 2 || partial.IdentityState() != ports.FileIdentityUnsupportedObject {
		t.Fatalf("non-tree intermediate calls/state = %d/%v", calls, partial.IdentityState())
	}
}

func TestBlobAdapterCancellationDuringTraversalPreservesOnlyPriorEvidence(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	adapter := blobTestAdapter(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		}
		cancel()
		return blobResponse(request, blobTreeJSON(blobTestRootSHA, nil, false))
	})
	view, err := adapter.ReadFile(ctx, blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "file.txt"))
	if view == nil {
		t.Fatal("canceled traversal should preserve the verified commit observation")
	}
	defer view.Release()
	requireBlobFailure(t, err, ports.BlobFailureCanceled)
	if calls != 2 || !view.ReturnedCommitSHA().Known() || view.IdentityState() != ports.FileIdentityUnavailable {
		t.Fatalf("canceled traversal retained calls/commit/state = %d/%v/%v", calls, view.ReturnedCommitSHA(), view.IdentityState())
	}
}

type cancelOnErrContext struct {
	context.Context
	cancelAfter int
	calls       int
}

func (ctx *cancelOnErrContext) Err() error {
	ctx.calls++
	if ctx.calls >= ctx.cancelAfter {
		return context.Canceled
	}
	return nil
}

func TestBlobDecodeCancellationReleasesDecodedBufferReservation(t *testing.T) {
	payload := bytes.Repeat([]byte{'x'}, 100_000)
	budget := NewPayloadBudget()
	lease, err := budget.Reserve(0)
	if err != nil {
		t.Fatal(err)
	}
	ctx := &cancelOnErrContext{Context: context.Background(), cancelAfter: 2}
	decoded, size, failure := decodeBase64File(ctx, base64.StdEncoding.EncodeToString(payload), int64(len(payload)), lease)
	if decoded != nil || size.Known() || failure != ports.BlobFailureCanceled || lease.Size() != 0 || budget.Used() != 0 {
		t.Fatalf("canceled Base64 decode = %d bytes, size=%v failure=%q lease=%d budget=%d",
			len(decoded), size, failure, lease.Size(), budget.Used())
	}
	lease.Release()

	ctx = &cancelOnErrContext{Context: context.Background(), cancelAfter: 4}
	_, _, unsupported, failure := inspectSupportedText(ctx, bytes.Repeat([]byte{'x'}, 100_000))
	if failure != ports.BlobFailureCanceled || unsupported != "" {
		t.Fatalf("canceled text inspection = unsupported %q failure %q", unsupported, failure)
	}
}

func TestBlobAdapterMapsHTTPAccessAndRateLimitFailuresWithoutProviderText(t *testing.T) {
	tests := []struct {
		name   string
		status int
		want   ports.BlobFailureKind
	}{
		{name: "401", status: http.StatusUnauthorized, want: ports.BlobFailureAuthenticationRejected},
		{name: "403", status: http.StatusForbidden, want: ports.BlobFailurePermissionDenied},
		{name: "404", status: http.StatusNotFound, want: ports.BlobFailureNotFoundOrHidden},
		{name: "rate limited", status: http.StatusTooManyRequests, want: ports.BlobFailureRateLimited},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			budget := testBudget(t)
			adapter := blobTestAdapter(t, budget, func(request *http.Request) (*http.Response, error) {
				response := successResponse(request, []byte(`{"message":"provider-secret-canary"}`))
				response.StatusCode = test.status
				if test.status == http.StatusTooManyRequests {
					response.Header.Set("Retry-After", "synthetic-invalid-value")
				}
				return response, nil
			})
			view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "file.txt"))
			if view == nil {
				t.Fatal("provider access failure should retain unavailable request identity")
			}
			defer view.Release()
			requireBlobFailure(t, err, test.want)
			if strings.Contains(err.Error(), "provider-secret-canary") || view.IdentityState() == ports.FileIdentityPathAbsent {
				t.Fatalf("provider text leaked or access failure became path absence: %q state=%v", err, view.IdentityState())
			}
		})
	}
}

func TestBlobAdapterDeadlineBeforeAcquisitionIsTypedAndOffline(t *testing.T) {
	calls := 0
	adapter := blobTestAdapter(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		calls++
		return blobResponse(request, []byte(`{}`))
	})
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	view, err := adapter.ReadFile(ctx, blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, "file.txt"))
	if view != nil {
		view.Release()
	}
	requireBlobFailure(t, err, ports.BlobFailureDeadline)
	if calls != 0 {
		t.Fatalf("expired deadline issued %d requests", calls)
	}
}

func blobTestGitSHA(data []byte) string {
	payload := make([]byte, 0, len(data)+32)
	payload = append(payload, []byte(fmt.Sprintf("blob %d\x00", len(data)))...)
	payload = append(payload, data...)
	sum := sha1.Sum(payload)
	return hex.EncodeToString(sum[:])
}

func TestGitBlobSHAUsesIndependentKnownAnswers(t *testing.T) {
	for _, test := range []struct {
		content []byte
		want    string
	}{
		{content: []byte("hello"), want: blobTestHelloSHA},
		{content: []byte{}, want: blobTestEmptySHA},
		{content: []byte("hello\n"), want: "ce013625030ba8dba906f756967f9e9ca394464a"},
	} {
		got, failure := gitBlobSHA(context.Background(), test.content)
		if failure != "" || got.String() != test.want {
			t.Fatalf("gitBlobSHA(%q) = %s, %q; want %s", test.content, got, failure, test.want)
		}
	}
}

func TestBlobAdapterBoundarySizesAndBase64LineWrapping(t *testing.T) {
	for _, size := range []int{(1 << 20) - 1, 1 << 20} {
		t.Run(fmt.Sprintf("size_%d", size), func(t *testing.T) {
			path := "boundary.bin"
			content := bytes.Repeat([]byte{'x'}, size)
			sha := blobTestGitSHA(content)
			view, err, _ := blobTestRead(t, path, blobSingleFileTransport(path,
				blobTestTreeEntry{path: path, mode: "100644", typeName: "blob", sha: sha}, blobContentsJSON(path, sha, content)))
			if err != nil {
				t.Fatalf("ReadFile() at supported size %d error = %v", size, err)
			}
			defer view.Release()
			if !view.DecodedSize().Known() || view.DecodedSize().Value != int64(size) || view.ContentState() != ports.FileContentVerifiedSupportedText {
				t.Fatalf("size boundary evidence = %v / %v", view.DecodedSize(), view.ContentState())
			}
		})
	}

	path := "wrapped.txt"
	content := bytes.Repeat([]byte("wrap me "), 20)
	sha := blobTestGitSHA(content)
	encoded := base64.StdEncoding.EncodeToString(content)
	var wrapped strings.Builder
	for offset := 0; offset < len(encoded); offset += 76 {
		end := offset + 76
		if end > len(encoded) {
			end = len(encoded)
		}
		if offset > 0 {
			wrapped.WriteString("\r\n")
		}
		wrapped.WriteString(encoded[offset:end])
	}
	body := blobContentsJSONWithFields(map[string]any{
		"type": "file", "path": path, "sha": sha, "size": len(content), "encoding": "base64", "content": wrapped.String(),
	})
	view, err, _ := blobTestRead(t, path, blobSingleFileTransport(path,
		blobTestTreeEntry{path: path, mode: "100644", typeName: "blob", sha: sha}, body))
	if err != nil {
		t.Fatalf("wrapped Base64 ReadFile() error = %v", err)
	}
	defer view.Release()
	got, ok := view.ContentCopy()
	if !ok || !bytes.Equal(got, content) {
		t.Fatalf("wrapped Base64 bytes changed: %d bytes, %t", len(got), ok)
	}
}

func TestBlobAdapterCountsMultipleLinesAndTrailingBlankLinesExactly(t *testing.T) {
	path := "lines.txt"
	content := []byte("first\nsecond\n\n")
	sha := blobTestGitSHA(content)
	view, err, _ := blobTestRead(t, path, blobSingleFileTransport(path,
		blobTestTreeEntry{path: path, mode: "100644", typeName: "blob", sha: sha}, blobContentsJSON(path, sha, content)))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	defer view.Release()
	got, ok := view.ContentCopy()
	if !ok || !bytes.Equal(got, content) || !view.LineCount().Known() || view.LineCount().Value != 3 ||
		!view.TrailingNewline().Known() || !view.TrailingNewline().Value {
		t.Fatalf("line/EOF observations changed: bytes=%q ok=%t lines=%v trailing=%v", got, ok, view.LineCount(), view.TrailingNewline())
	}
}

func TestBlobAdapterCompetingLeasePreventsDecodedAllocationAndIsReleased(t *testing.T) {
	path := "budgeted.txt"
	content := bytes.Repeat([]byte{'x'}, 100_000)
	sha := blobTestGitSHA(content)
	contentsBody := blobContentsJSON(path, sha, content)
	fillerSize := retainedPayloadLimit - blobViewMetadataBytes - int64(len(contentsBody)*3) - int64(len(content)/2)
	budget, err := NewInvocationBudget(time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	filler, err := budget.RetainedPayloads().Reserve(fillerSize)
	if err != nil {
		t.Fatal(err)
	}
	adapter := blobTestAdapter(t, budget, blobSingleFileTransportWithBodies(path,
		blobCommitJSON(blobTestCommitSHA, blobTestRootSHA),
		blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: path, mode: "100644", typeName: "blob", sha: sha}}, false),
		contentsBody))
	view, readErr := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, path))
	if view == nil {
		filler.Release()
		t.Fatal("shared-budget failure should retain validated tree evidence")
	}
	requireBlobFailure(t, readErr, ports.BlobFailureResourceLimit)
	if view.ContentState() != ports.FileContentUnavailable || view.VerifiedBlobSHA().Known() {
		t.Fatalf("competing lease exposed unverified content: state=%v verified=%v", view.ContentState(), view.VerifiedBlobSHA())
	}
	view.Release()
	budget.Release()
	if got := budget.RetainedPayloads().Used(); got != fillerSize {
		filler.Release()
		t.Fatalf("view release did not preserve only the competing lease: used=%d want=%d", got, fillerSize)
	}
	filler.Release()
	if got := budget.RetainedPayloads().Used(); got != 0 {
		t.Fatalf("competing lease release left %d retained bytes", got)
	}
}

func TestBlobAdapterReleasesAllPayloadsAfterContentFailure(t *testing.T) {
	path := "hash-error.txt"
	budget := testBudget(t)
	adapter := blobTestAdapter(t, budget, blobSingleFileTransport(path,
		blobTestTreeEntry{path: path, mode: "100644", typeName: "blob", sha: blobTestHelloSHA},
		blobContentsJSON(path, blobTestHelloSHA, []byte("other"))))
	view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, path))
	if view == nil {
		t.Fatal("hash mismatch should retain verified path identity")
	}
	requireBlobFailure(t, err, ports.BlobFailureBlobHashMismatch)
	if budget.RetainedPayloads().Used() == 0 {
		t.Fatal("partial evidence should retain its view lease until Release")
	}
	view.Release()
	budget.Release()
	if got := budget.RetainedPayloads().Used(); got != 0 {
		t.Fatalf("hash mismatch leaked response or view payload bytes: %d", got)
	}
}

func TestBlobAdapterDoesNotInferAbsenceFromTruncatedIntermediateTree(t *testing.T) {
	path := "dir/file.txt"
	calls := 0
	adapter := blobTestAdapter(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		calls++
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			return blobResponse(request, blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: "dir", mode: "040000", typeName: "tree", sha: blobTestChildSHA}}, false))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestChildSHA:
			return blobResponse(request, blobTreeJSON(blobTestChildSHA, nil, true))
		default:
			return nil, fmt.Errorf("unexpected request after incomplete tree: %q", request.URL.String())
		}
	})
	view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, path))
	if view == nil {
		t.Fatal("truncated intermediate traversal should retain its prior tree evidence")
	}
	defer view.Release()
	requireBlobFailure(t, err, ports.BlobFailureTreeTruncated)
	first, firstOK := view.TraversalAt(0)
	second, secondOK := view.TraversalAt(1)
	if calls != 3 || view.IdentityState() == ports.FileIdentityPathAbsent || view.TerminalEntry().State != domain.ObservationUnknown ||
		!firstOK || !first.Entry.Known() || !secondOK || second.Entry.State == domain.ObservationMissing {
		t.Fatalf("incomplete traversal became absence or continued: calls=%d identity=%v terminal=%v", calls, view.IdentityState(), view.TerminalEntry())
	}
	if second.Truncated.State != domain.ObservationValid || !second.Truncated.Value {
		t.Fatalf("terminal traversal did not preserve the observed truncation: %#v", second.Truncated)
	}
}

func TestC12RTreeEntryIsMissingOnlyAfterValidatedCompleteAbsence(t *testing.T) {
	treeSHA := blobTestSHA(t, blobTestRootSHA)
	requestedSegment := "target.go"
	validAbsence := []byte(`{"sha":"` + blobTestRootSHA + `","truncated":false,"tree":[]}`)
	decoded, failure := decodeTreeObject(context.Background(), validAbsence, treeSHA, requestedSegment)
	if failure != "" || decoded.observation.Entry.State != domain.ObservationMissing {
		t.Fatalf("complete valid absence = entry state %v, failure %q; want Missing and success", decoded.observation.Entry.State, failure)
	}

	cases := []struct {
		name string
		body string
		want ports.BlobFailureKind
	}{
		{name: "truncated", body: `{"sha":"` + blobTestRootSHA + `","truncated":true,"tree":[]}`, want: ports.BlobFailureTreeTruncated},
		{name: "wrong tree SHA", body: `{"sha":"` + blobTestChildSHA + `","truncated":false,"tree":[]}`, want: ports.BlobFailureTreeIdentityConflict},
		{name: "missing truncation", body: `{"sha":"` + blobTestRootSHA + `","tree":[]}`, want: ports.BlobFailureInvalidMetadata},
		{name: "malformed truncation", body: `{"sha":"` + blobTestRootSHA + `","truncated":"false","tree":[]}`, want: ports.BlobFailureInvalidMetadata},
		{name: "missing entries", body: `{"sha":"` + blobTestRootSHA + `","truncated":false}`, want: ports.BlobFailureInvalidMetadata},
		{name: "malformed entries", body: `{"sha":"` + blobTestRootSHA + `","truncated":false,"tree":{}}`, want: ports.BlobFailureInvalidMetadata},
		{name: "malformed row after valid row", body: `{"sha":"` + blobTestRootSHA + `","truncated":false,"tree":[{"path":"other.go","mode":"100644","type":"blob","sha":"` + blobTestHelloSHA + `"},{"path":"broken.go","mode":"100644","type":"blob"}]}`, want: ports.BlobFailureInvalidMetadata},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			decoded, failure := decodeTreeObject(context.Background(), []byte(test.body), treeSHA, requestedSegment)
			if failure != test.want {
				t.Fatalf("decodeTreeObject() failure = %q, want %q", failure, test.want)
			}
			if decoded.observation.Entry.State == domain.ObservationMissing {
				t.Fatal("incomplete or invalid tree exposed definitive Missing entry evidence")
			}
		})
	}

	t.Run("canceled before validation completes", func(t *testing.T) {
		body := []byte(`{"sha":"` + blobTestRootSHA + `","truncated":false,"tree":[` +
			`{"path":"one.go","mode":"100644","type":"blob","sha":"` + blobTestHelloSHA + `"},` +
			`{"path":"two.go","mode":"100644","type":"blob","sha":"` + blobTestHelloSHA + `"}]}`)
		ctx := &cancelOnErrContext{Context: context.Background(), cancelAfter: 18}
		decoded, failure := decodeTreeObject(ctx, body, treeSHA, requestedSegment)
		if failure != ports.BlobFailureCanceled || decoded.observation.Entry.State == domain.ObservationMissing {
			t.Fatalf("canceled tree decode = entry state %v, failure %q", decoded.observation.Entry.State, failure)
		}
	})
	t.Run("canceled after shared index reservation", func(t *testing.T) {
		entries := make([]blobTestTreeEntry, 41)
		for index := 0; index < 40; index++ {
			entries[index] = blobTestTreeEntry{
				path: fmt.Sprintf("entry-%02d.go", index), mode: "100644", typeName: "blob", sha: blobTestHelloSHA,
			}
		}
		entries[40] = entries[0]
		budget := NewPayloadBudget()
		lease, err := budget.Reserve(0)
		if err != nil {
			t.Fatal(err)
		}
		ctx := &cancelAfterPayloadLeaseGrowthContext{
			Context: context.Background(), lease: lease, threshold: treeNameIndexEntryBytes,
		}
		decoded, failure := decodeTreeObjectWithLease(ctx, blobTreeJSON(blobTestRootSHA, entries, false), treeSHA, requestedSegment, lease)
		if failure != ports.BlobFailureCanceled || decoded.observation.Entry.State == domain.ObservationMissing {
			t.Fatalf("canceled indexed tree = entry state %v, failure %q", decoded.observation.Entry.State, failure)
		}
		if lease.Size() != 0 || budget.Used() != 0 {
			t.Fatalf("canceled duplicate index was not released: lease=%d budget=%d", lease.Size(), budget.Used())
		}
		lease.Release()
	})
}

type cancelAfterPayloadLeaseGrowthContext struct {
	context.Context
	lease     *PayloadLease
	threshold int64
}

func (ctx *cancelAfterPayloadLeaseGrowthContext) Err() error {
	if ctx.lease != nil && ctx.lease.Size() >= ctx.threshold {
		return context.Canceled
	}
	return nil
}

func TestC12RTreeRejectsDuplicateNamesAcrossTheWholeResponse(t *testing.T) {
	path := "target.go"
	duplicate := blobTestTreeEntry{path: "other.go", mode: "100644", typeName: "blob", sha: blobTestHelloSHA}
	target := blobTestTreeEntry{path: path, mode: "100644", typeName: "blob", sha: blobTestHelloSHA}
	cases := []struct {
		name    string
		entries []blobTestTreeEntry
	}{
		{name: "duplicate requested name", entries: []blobTestTreeEntry{target, target}},
		{name: "contradictory unrelated names before target", entries: []blobTestTreeEntry{duplicate, {path: duplicate.path, mode: "100644", typeName: "blob", sha: blobTestEmptySHA}}},
		{name: "duplicate before and after target", entries: []blobTestTreeEntry{duplicate, target, duplicate}},
		{name: "identical unrelated duplicate", entries: []blobTestTreeEntry{duplicate, duplicate}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			body := blobTreeJSON(blobTestRootSHA, test.entries, false)
			decoded, failure := decodeTreeObject(context.Background(), body, blobTestSHA(t, blobTestRootSHA), path)
			if failure != ports.BlobFailureConflictingObservation || decoded.observation.Entry.State != domain.ObservationConflicted {
				t.Fatalf("duplicate tree result = entry state %v, failure %q", decoded.observation.Entry.State, failure)
			}
			calls := 0
			adapter := blobTestAdapter(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				calls++
				switch request.URL.Path {
				case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
					return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
				case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
					return blobResponse(request, body)
				default:
					return nil, fmt.Errorf("unexpected request after duplicate tree: %q", request.URL.String())
				}
			})
			view, readErr := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, path))
			if view == nil {
				t.Fatal("duplicate tree should retain its bounded partial view")
			}
			defer view.Release()
			requireBlobFailure(t, readErr, ports.BlobFailureConflictingObservation)
			traversal, ok := view.TraversalAt(0)
			if !ok || view.IdentityState() != ports.FileIdentityUnavailable || calls != 2 ||
				traversal.Entry.State != domain.ObservationConflicted || view.TerminalEntry().State != domain.ObservationConflicted {
				t.Fatalf("duplicate tree became path evidence: identity=%v traversal=%v terminal=%v calls=%d",
					view.IdentityState(), traversal.Entry, view.TerminalEntry(), calls)
			}
		})
	}
}

func TestC12RTreeDuplicateIndexUsesSharedPayloadBudget(t *testing.T) {
	path := "absent.go"
	entries := make([]blobTestTreeEntry, 201)
	for index := 0; index < 200; index++ {
		entries[index] = blobTestTreeEntry{
			path: fmt.Sprintf("source-%03d.go", index), mode: "100644", typeName: "blob", sha: blobTestHelloSHA,
		}
	}
	entries[200] = entries[0]
	treeBody := blobTreeJSON(blobTestRootSHA, entries, false)
	parserAndResponseBytes := int64(len(treeBody)) * 3
	indexAllowance := treeNameIndexEntryBytes * 199
	remaining := blobViewMetadataBytes + parserAndResponseBytes + indexAllowance + 64
	if remaining >= retainedPayloadLimit {
		t.Fatalf("synthetic tree leaves no useful shared-budget pressure: remaining=%d", remaining)
	}

	budget := testBudget(t)
	filler, err := budget.RetainedPayloads().Reserve(retainedPayloadLimit - remaining)
	if err != nil {
		t.Fatal(err)
	}
	defer filler.Release()
	adapter := blobTestAdapter(t, budget, blobSingleFileTransportWithBodies(path,
		blobCommitJSON(blobTestCommitSHA, blobTestRootSHA), treeBody,
		blobContentsJSON(path, blobTestHelloSHA, []byte("hello"))))
	view, readErr := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, path))
	if view == nil {
		t.Fatal("budget-limited tree should retain its bounded partial view")
	}
	defer view.Release()
	requireBlobFailure(t, readErr, ports.BlobFailureResourceLimit)
	if view.IdentityState() == ports.FileIdentityPathAbsent || view.TerminalEntry().State == domain.ObservationMissing ||
		budget.RequestCount() != 2 {
		t.Fatalf("budget-limited duplicate index established absence or continued: state=%v terminal=%v requests=%d",
			view.IdentityState(), view.TerminalEntry(), budget.RequestCount())
	}
	adapter.cache.mu.Lock()
	retainedTrees := len(adapter.cache.trees)
	adapter.cache.mu.Unlock()
	if retainedTrees != 0 {
		t.Fatalf("memory refusal retained a partial tree index: %d entries", retainedTrees)
	}
	view.Release()
	budget.Release()
	if got := budget.RetainedPayloads().Used(); got != filler.Size() {
		t.Fatalf("failed tree parse retained parser/index bytes: used=%d filler=%d", got, filler.Size())
	}
	filler.Release()
	if got := budget.RetainedPayloads().Used(); got != 0 {
		t.Fatalf("shared-budget regression test leaked %d payload bytes", got)
	}
}

func TestC12RRejectsLossyJSONUnicodeIdentity(t *testing.T) {
	requested := "file.\uFFFD.txt"
	treeSHA := blobTestSHA(t, blobTestRootSHA)
	malformedPaths := []struct {
		name string
		json string
	}{
		{name: "isolated high surrogate", json: `"file.\ud800.txt"`},
		{name: "isolated low surrogate", json: `"file.\udfff.txt"`},
		{name: "invalid surrogate pair", json: `"file.\ud800\u0041.txt"`},
		{name: "high surrogate followed by literal", json: `"file.\ud800x.txt"`},
	}
	for _, test := range malformedPaths {
		t.Run(test.name, func(t *testing.T) {
			body := []byte(`{"sha":"` + blobTestRootSHA + `","truncated":false,"tree":[{"path":` + test.json +
				`,"mode":"100644","type":"blob","sha":"` + blobTestHelloSHA + `"}]}`)
			decoded, failure := decodeTreeObject(context.Background(), body, treeSHA, requested)
			if failure != ports.BlobFailureInvalidMetadata || decoded.observation.Entry.Known() ||
				decoded.observation.Entry.State == domain.ObservationMissing {
				t.Fatalf("malformed Unicode tree path = entry state %v, failure %q", decoded.observation.Entry.State, failure)
			}
		})
	}

	validPaths := []struct {
		name     string
		path     string
		pathJSON string
	}{
		{name: "valid escaped surrogate pair", path: "dir.😀.txt", pathJSON: `"dir.\ud83d\ude00.txt"`},
		{name: "escaped replacement rune", path: requested, pathJSON: `"file.\ufffd.txt"`},
		{name: "literal replacement rune", path: requested, pathJSON: `"file.�.txt"`},
		{name: "ordinary non-ASCII", path: "雪/файл.go", pathJSON: `"雪"`},
	}
	for _, test := range validPaths {
		t.Run(test.name, func(t *testing.T) {
			segment := test.path
			if slash := strings.LastIndex(segment, "/"); slash >= 0 {
				segment = segment[slash+1:]
				test.pathJSON = `"` + segment + `"`
			}
			body := []byte(`{"sha":"` + blobTestRootSHA + `","truncated":false,"tree":[{"path":` + test.pathJSON +
				`,"mode":"100644","type":"blob","sha":"` + blobTestHelloSHA + `"}]}`)
			decoded, failure := decodeTreeObject(context.Background(), body, treeSHA, segment)
			if failure != "" || !decoded.observation.Entry.Known() || decoded.observation.Entry.Value.PathSegment != segment {
				t.Fatalf("valid Unicode path = entry state %v, failure %q", decoded.observation.Entry.State, failure)
			}
		})
	}

	contentsCases := []struct {
		name string
		body string
	}{
		{name: "malformed contents path", body: `{"path":"file.\ud800.txt"}`},
		{name: "malformed identity field name", body: `{"pa\ud800th":"file.\ufffd.txt"}`},
	}
	for _, test := range contentsCases {
		t.Run(test.name, func(t *testing.T) {
			_, failure := decodeContentsObject(context.Background(), []byte(test.body))
			if failure != ports.BlobFailureInvalidMetadata {
				t.Fatalf("decodeContentsObject() failure = %q, want invalid metadata", failure)
			}
		})
	}
	validContentsUnicode := []byte(`{"path":"dir.\ud83d\ude00/file.\ufffd.txt"}`)
	decodedContents, failure := decodeContentsObject(context.Background(), validContentsUnicode)
	if failure != "" || !decodedContents.path.Known() || decodedContents.path.Value != "dir.😀/file.\uFFFD.txt" {
		t.Fatalf("valid escaped Contents path = %v, failure %q", decodedContents.path, failure)
	}
	pathWithEscapes := "dir/quoted\"and\\backslash.go"
	pathWire, err := json.Marshal(map[string]string{"path": pathWithEscapes})
	if err != nil {
		t.Fatal(err)
	}
	pathWire = bytes.ReplaceAll(pathWire, []byte("/"), []byte("\\/"))
	decodedContents, failure = decodeContentsObject(context.Background(), pathWire)
	if failure != "" || !decodedContents.path.Known() || decodedContents.path.Value != pathWithEscapes {
		t.Fatalf("escaped slash/quote/backslash path = %v, failure %q", decodedContents.path, failure)
	}
	if _, failure := decodeCommitObject(context.Background(), []byte(`{"sh\ud800a":"`+blobTestCommitSHA+`","tree":{"sha":"`+blobTestRootSHA+`"}}`), blobTestSHA(t, blobTestCommitSHA)); failure != ports.BlobFailureInvalidMetadata {
		t.Fatalf("malformed commit field name failure = %q, want invalid metadata", failure)
	}
	if _, failure := decodeTreeObject(context.Background(), []byte(`{"sha":"`+blobTestRootSHA+`","tr\ud800uncated":false,"tree":[]}`), treeSHA, "target.go"); failure != ports.BlobFailureInvalidMetadata {
		t.Fatalf("malformed tree field name failure = %q, want invalid metadata", failure)
	}

	malformedTree := []byte(`{"sha":"` + blobTestRootSHA + `","truncated":false,"tree":[{"path":"file.\ud800.txt","mode":"100644","type":"blob","sha":"` + blobTestHelloSHA + `"}]}`)
	goodContents := blobContentsJSON(requested, blobTestHelloSHA, []byte("hello"))
	adapter := blobTestAdapter(t, testBudget(t), blobSingleFileTransportWithBodies(requested,
		blobCommitJSON(blobTestCommitSHA, blobTestRootSHA), malformedTree, goodContents))
	view, readErr := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, requested))
	if view == nil {
		t.Fatal("malformed tree path should retain bounded response evidence")
	}
	defer view.Release()
	requireBlobFailure(t, readErr, ports.BlobFailureInvalidMetadata)
	if view.IdentityState() == ports.FileIdentityPathAbsent || view.IdentityState() == ports.FileIdentityRegularFile ||
		view.TerminalEntry().State == domain.ObservationMissing || view.ContentState() != ports.FileContentUnavailable {
		t.Fatalf("malformed tree path aliased a legitimate U+FFFD path: identity=%v terminal=%v content=%v",
			view.IdentityState(), view.TerminalEntry(), view.ContentState())
	}

	validTree := blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: requested, mode: "100644", typeName: "blob", sha: blobTestHelloSHA}}, false)
	malformedContents := []byte(`{"type":"file","path":"file.\ud800.txt","sha":"` + blobTestHelloSHA + `","size":5,"encoding":"base64","content":"aGVsbG8="}`)
	adapter = blobTestAdapter(t, testBudget(t), blobSingleFileTransportWithBodies(requested,
		blobCommitJSON(blobTestCommitSHA, blobTestRootSHA), validTree, malformedContents))
	view, readErr = adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, requested))
	if view == nil {
		t.Fatal("malformed Contents path should retain bounded tree identity")
	}
	defer view.Release()
	requireBlobFailure(t, readErr, ports.BlobFailureInvalidMetadata)
	if view.ContentState() != ports.FileContentUnavailable || view.VerifiedBlobSHA().Known() {
		t.Fatalf("malformed Contents path established verified content: state=%v verified=%v", view.ContentState(), view.VerifiedBlobSHA())
	}

	nestedPath := "雪/файл.go"
	childTree := "2222222222222222222222222222222222222222"
	var nestedCalls int
	nestedAdapter := blobTestAdapter(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		nestedCalls++
		switch request.URL.Path {
		case "/repos/Owner/Repo_Name/git/commits/" + blobTestCommitSHA:
			return blobResponse(request, blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
		case "/repos/Owner/Repo_Name/git/trees/" + blobTestRootSHA:
			return blobResponse(request, blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: "雪", mode: "040000", typeName: "tree", sha: childTree}}, false))
		case "/repos/Owner/Repo_Name/git/trees/" + childTree:
			return blobResponse(request, blobTreeJSON(childTree, []blobTestTreeEntry{{path: "файл.go", mode: "100644", typeName: "blob", sha: blobTestHelloSHA}}, false))
		case "/repos/Owner/Repo_Name/contents/" + nestedPath:
			return blobResponse(request, blobContentsJSON(nestedPath, blobTestHelloSHA, []byte("hello")))
		default:
			return nil, fmt.Errorf("unexpected nested Unicode path request %q", request.URL.String())
		}
	})
	nestedView, nestedErr := nestedAdapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, nestedPath))
	if nestedView == nil {
		t.Fatal("valid non-ASCII nested path should retain file evidence")
	}
	defer nestedView.Release()
	if nestedErr != nil || nestedView.IdentityState() != ports.FileIdentityRegularFile ||
		nestedView.ContentState() != ports.FileContentVerifiedSupportedText || nestedCalls != 4 {
		t.Fatalf("valid non-ASCII nested path was rejected: identity=%v content=%v calls=%d err=%v",
			nestedView.IdentityState(), nestedView.ContentState(), nestedCalls, nestedErr)
	}
}

func TestC12RGitLFSPointersRemainVerifiedUnsupportedText(t *testing.T) {
	const (
		current  = "https://git-lfs.github.com/spec/v1"
		hawser   = "https://hawser.github.com/spec/v1"
		gitMedia = "http://git-media.io/v/2"
	)
	pointer := func(version string, oid byte) []byte {
		return []byte("version " + version + "\noid sha256:" + strings.Repeat(string(oid), 64) + "\nsize 7\n")
	}
	extension := func(priority, name string, oid byte) []byte {
		return []byte("ext-" + priority + "-" + name + " sha256:" + strings.Repeat(string(oid), 64) + "\n")
	}
	canonical := pointer(current, 'a')
	extensionPrefixed := append(extension("1", "filter", 'e'), pointer(current, 'e')...)
	multipleExtensions := append(extension("1", "filter", 'f'), extension("2", "transform", 'f')...)
	multipleExtensions = append(multipleExtensions, pointer(current, 'f')...)
	indentedExtensions := append(extension("1", "filter", '1'), []byte("\n\n  ")...)
	indentedExtensions = append(indentedExtensions, extension("2", "transform", '2')...)
	indentedExtensions = append(indentedExtensions, []byte("\n\n\t")...)
	indentedExtensions = append(indentedExtensions, pointer(current, '1')...)
	cases := []struct {
		name         string
		body         []byte
		wantPointer  bool
		wantLines    int64
		wantTrailing bool
	}{
		{name: "canonical pointer", body: canonical, wantPointer: true},
		{name: "pointer preceded by extension record", body: extensionPrefixed, wantPointer: true},
		{name: "multiple extension records before version", body: multipleExtensions, wantPointer: true},
		{name: "indented extension records and empty lines", body: indentedExtensions, wantPointer: true},
		{name: "canonical pointer with initial LF", body: append([]byte{'\n'}, canonical...), wantPointer: true},
		{name: "pointer preceded by spaces and tabs", body: append([]byte(" \t  "), canonical...), wantPointer: true},
		{name: "pointer surrounded by whitespace", body: append(append([]byte(" \t\n"), canonical...), []byte("\n\t ")...), wantPointer: true},
		{name: "legacy hawser pointer with leading whitespace", body: append([]byte("\n  "), pointer(hawser, 'b')...), wantPointer: true},
		{name: "legacy git-media pointer with leading whitespace", body: append([]byte("\t "), pointer(gitMedia, 'c')...), wantPointer: true},
		{name: "canonical hawser pointer", body: pointer(hawser, '2'), wantPointer: true},
		{name: "canonical git-media pointer", body: pointer(gitMedia, '3'), wantPointer: true},
		{name: "hawser pointer after extension", body: append(extension("3", "filter", '4'), pointer(hawser, '4')...), wantPointer: true},
		{name: "git-media pointer after extension", body: append(extension("4", "filter", '5'), pointer(gitMedia, '5')...), wantPointer: true},
		{name: "malformed known version with leading whitespace", body: []byte(" \tversion " + current + "\noid nope\nsize many\n"), wantPointer: true},
		{name: "ambiguous version prefix with leading whitespace", body: []byte("\n\tversion https://git-lfs.github.com/spec/v2\noid sha256:" + strings.Repeat("d", 64) + "\nsize 7\n"), wantPointer: true},
		{name: "malformed extension value before known version", body: []byte("ext-1-filter broken-value\nversion " + current + "\noid nope\nsize many\n"), wantPointer: true},
		{name: "ambiguous version after extension", body: append(extension("5", "filter", '6'), []byte("version https://git-lfs.github.com/spec/v2\noid sha256:"+strings.Repeat("d", 64)+"\nsize 7\n")...), wantPointer: true},
		{name: "ordinary source mentioning Git LFS later", body: []byte("// Git LFS pointers use version " + current + "\nconst message = \"not a pointer\"\n"), wantLines: 2, wantTrailing: true},
		{name: "ordinary source mentioning extension metadata", body: []byte("// ext-1-filter sha256:" + strings.Repeat("e", 64) + " is metadata, not a pointer\nconst note = \"Git LFS\"\n"), wantLines: 2, wantTrailing: true},
		{name: "ordinary extension-like preamble without version", body: []byte("ext-1-filter arbitrary metadata\nGit LFS is mentioned here\n"), wantLines: 2, wantTrailing: true},
		{name: "ordinary whitespace-only content", body: []byte(" \t\n \t"), wantLines: 2},
		{name: "ordinary empty file", body: []byte{}, wantLines: 0},
		{name: "ordinary LF text with leading whitespace", body: []byte(" \tleading\ncode\n"), wantLines: 2, wantTrailing: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			path := "pointer.txt"
			sha := blobTestGitSHA(test.body)
			entry := blobTestTreeEntry{path: path, mode: "100644", typeName: "blob", sha: sha}
			calls := 0
			view, err, _ := blobTestRead(t, path, func(request *http.Request) (*http.Response, error) {
				calls++
				return blobSingleFileTransport(path, entry, blobContentsJSON(path, sha, test.body))(request)
			})
			if view == nil {
				t.Fatal("verified content should retain a file view")
			}
			defer view.Release()
			if test.wantPointer {
				requireBlobFailure(t, err, ports.BlobFailureLFSAmbiguity)
				data, ok := view.ContentCopy()
				verifiedSHA := view.VerifiedBlobSHA()
				if !ok || !bytes.Equal(data, test.body) || !verifiedSHA.Known() || verifiedSHA.Value.String() != sha ||
					view.ContentState() != ports.FileContentVerifiedUnsupportedText ||
					view.LineCount().State != domain.ObservationUnsupported ||
					view.TrailingNewline().State != domain.ObservationUnsupported {
					t.Fatalf("LFS pointer evidence = bytes %t verified %v want %s state %v lines %v trailing %v",
						ok, verifiedSHA, sha, view.ContentState(), view.LineCount(), view.TrailingNewline())
				}
			} else {
				data, ok := view.ContentCopy()
				verifiedSHA := view.VerifiedBlobSHA()
				if err != nil || !ok || !bytes.Equal(data, test.body) || !verifiedSHA.Known() || verifiedSHA.Value.String() != sha ||
					view.ContentState() != ports.FileContentVerifiedSupportedText || !view.LineCount().Known() ||
					view.LineCount().Value != test.wantLines || !view.TrailingNewline().Known() ||
					view.TrailingNewline().Value != test.wantTrailing {
					t.Fatalf("ordinary content facts = bytes %t verified %v want %s state %v lines %v trailing %v err=%v",
						ok, verifiedSHA, sha, view.ContentState(), view.LineCount(), view.TrailingNewline(), err)
				}
			}
			if calls != 3 {
				t.Fatalf("pointer detection issued %d requests, want the three fixed routes", calls)
			}
		})
	}
}

func TestBlobAdapterReleasesEveryResponseLeaseAfterAcquisitionFailure(t *testing.T) {
	path := "file.txt"
	tests := []struct {
		name     string
		commit   []byte
		tree     []byte
		contents []byte
		want     ports.BlobFailureKind
	}{
		{name: "invalid commit", commit: []byte(`{"sha":"` + blobTestCommitSHA + `"}`), want: ports.BlobFailureTreeIdentityInvalid},
		{name: "truncated tree", commit: blobCommitJSON(blobTestCommitSHA, blobTestRootSHA), tree: blobTreeJSON(blobTestRootSHA, nil, true), want: ports.BlobFailureTreeTruncated},
		{name: "hash mismatch", commit: blobCommitJSON(blobTestCommitSHA, blobTestRootSHA), tree: blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: path, mode: "100644", typeName: "blob", sha: blobTestHelloSHA}}, false), contents: blobContentsJSON(path, blobTestHelloSHA, []byte("other")), want: ports.BlobFailureBlobHashMismatch},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			commit := test.commit
			if commit == nil {
				commit = blobCommitJSON(blobTestCommitSHA, blobTestRootSHA)
			}
			tree := test.tree
			if tree == nil {
				tree = blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: path, mode: "100644", typeName: "blob", sha: blobTestHelloSHA}}, false)
			}
			contents := test.contents
			if contents == nil {
				contents = blobContentsJSON(path, blobTestHelloSHA, []byte("hello"))
			}
			budget := testBudget(t)
			adapter := blobTestAdapter(t, budget, blobSingleFileTransportWithBodies(path, commit, tree, contents))
			view, err := adapter.ReadFile(context.Background(), blobTestRepository(t), blobTestSHA(t, blobTestCommitSHA), blobTestPath(t, path))
			if view == nil {
				t.Fatal("failed acquisition should retain its bounded partial view")
			}
			requireBlobFailure(t, err, test.want)
			view.Release()
			budget.Release()
			if got := budget.RetainedPayloads().Used(); got != 0 {
				t.Fatalf("failure path leaked response or view bytes: %d", got)
			}
		})
	}
}
