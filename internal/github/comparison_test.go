package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func comparisonRepository(t *testing.T) ports.PublicRepositoryIdentity {
	t.Helper()
	repository, err := ports.NewPublicRepositoryIdentity(testTarget(t))
	if err != nil {
		t.Fatal(err)
	}
	return repository
}

func comparisonSourceForTest(t *testing.T, budget *InvocationBudget, roundTrip transportRoundTripFunc) *ComparisonAdapter {
	t.Helper()
	source, err := NewComparisonAdapter(testClient(t, budget, roundTrip))
	if err != nil {
		t.Fatal(err)
	}
	return source
}

func comparisonAPIResponse(files string) []byte {
	return []byte(fmt.Sprintf(
		`{"base_commit":{"sha":"%s"},"merge_base_commit":{"sha":"%s"},"status":"ahead","ahead_by":1,"behind_by":0,"files":%s}`,
		testOwnerSHA, testOwnerSHA, files))
}

func comparisonAPIResponseWithStatus(base, mergeBase, status string, aheadBy, behindBy int64, files string) []byte {
	return []byte(fmt.Sprintf(
		`{"base_commit":{"sha":"%s"},"merge_base_commit":{"sha":"%s"},"status":"%s","ahead_by":%d,"behind_by":%d,"files":%s}`,
		base, mergeBase, status, aheadBy, behindBy, files))
}

func TestComparisonUsesGitHubBaseCommitWireField(t *testing.T) {
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	body := fmt.Sprintf(
		`{"url":"https://api.github.com/repos/Owner/Repo_Name/compare/%s...%s","html_url":"https://github.com/Owner/Repo_Name/compare/%s...%s","permalink_url":"https://github.com/Owner/Repo_Name/commit/%s","diff_url":"https://github.com/Owner/Repo_Name/compare/%s...%s.diff","patch_url":"https://github.com/Owner/Repo_Name/compare/%s...%s.patch","base_commit":{"sha":"%s","url":"https://api.github.com/repos/Owner/Repo_Name/commits/%s","node_id":"synthetic-base-node","commit":{"message":"synthetic base metadata"}},"merge_base_commit":{"sha":"%s","url":"https://api.github.com/repos/Owner/Repo_Name/commits/%s"},"status":"ahead","ahead_by":1,"behind_by":0,"total_commits":1,"commits":[{"sha":"%s","commit":{"message":"synthetic head metadata"}}],"files":[],"synthetic_future_metadata":{"value":"ignored"}}`,
		testOwnerSHA, testHeadSHA, testOwnerSHA, testHeadSHA, testHeadSHA,
		testOwnerSHA, testHeadSHA, testOwnerSHA, testHeadSHA,
		testOwnerSHA, testOwnerSHA, testOwnerSHA, testOwnerSHA, testHeadSHA)
	source := comparisonSourceForTest(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return successResponse(request, []byte(body)), nil
	})
	view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
	if err != nil {
		t.Fatalf("Compare() error = %v, want a verified result for the GitHub base_commit field", err)
	}
	if got := view.ReturnedBase(); !got.Known() || got.Value != original {
		t.Fatalf("returned base = %#v, want %s", got, original)
	}
	if got := view.Relationship(); got != ports.VerifiedRelationshipAncestor {
		t.Fatalf("relationship = %v, want verified ancestor", got)
	}
	view.Release()
}

func comparisonFileJSON(filename, status string, additions, deletions, changes int64) []byte {
	file := map[string]any{
		"filename":  filename,
		"status":    status,
		"additions": additions,
		"deletions": deletions,
		"changes":   changes,
		"sha":       testHeadSHA,
	}
	encoded, err := json.Marshal(file)
	if err != nil {
		panic(err)
	}
	return encoded
}

func TestComparisonAdapterUsesApprovedRouteAndRetainsTypedObservations(t *testing.T) {
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	budget := testBudget(t)
	var requests []recordedRequest
	source := comparisonSourceForTest(t, budget, func(request *http.Request) (*http.Response, error) {
		recorded, err := recordRequest(request)
		if err != nil {
			return nil, err
		}
		requests = append(requests, recorded)
		response := comparisonAPIResponse(`[{"filename":"src/file.go","previous_filename":null,"status":"modified","additions":2,"deletions":1,"changes":3,"patch":"@@ -1 +1 @@\n-old\n+new","sha":"` + testHeadSHA + `"}]`)
		return successResponse(request, response), nil
	})

	view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
	if err != nil {
		t.Fatalf("Compare() error = %v", err)
	}
	if len(requests) != 1 || requests[0].Method != http.MethodGet || requests[0].URL !=
		"https://api.github.com/repos/Owner/Repo_Name/compare/"+testOwnerSHA+"..."+testHeadSHA+"?page=1&per_page=1" {
		t.Fatalf("requests = %#v", requests)
	}
	if requests[0].Header.Get("Accept") != "application/vnd.github+json" || len(requests[0].Body) != 0 {
		t.Fatalf("comparison request headers/body = %#v / %q", requests[0].Header, requests[0].Body)
	}
	if budget.RequestCount() != 1 {
		t.Fatalf("request accounting = %d, want one admitted comparison", budget.RequestCount())
	}
	if view == nil || !view.Retained() || view.Repository().Visibility() != ports.VisibilityPublic ||
		view.RequestedOriginal() != original || view.RequestedHead() != head {
		t.Fatalf("comparison identity not retained: %#v", view)
	}
	if view.ProviderStatus().Value != ports.ComparisonStatusAhead ||
		view.Relationship() != ports.VerifiedRelationshipAncestor ||
		view.FileListCoverage() != ports.ComparisonFileListNotTruncatedObserved {
		t.Fatalf("comparison observations = status %v, relation %v, list %v", view.ProviderStatus(), view.Relationship(), view.FileListCoverage())
	}
	if view.Counts() != (ports.ComparisonFileCounts{Examined: 1, Retained: 1}) || view.FileCount() != 1 {
		t.Fatalf("file counts = %+v, file count = %d", view.Counts(), view.FileCount())
	}
	file, ok := view.FileAt(0)
	if !ok || !file.Filename.Known() || file.Filename.Value.String() != "src/file.go" ||
		file.PreviousFilename.State != domain.ObservationNull ||
		!file.Status.Known() || file.Status.Value != ports.ComparisonFileStatusModified ||
		!file.Additions.Known() || file.Additions.Value != 2 || !file.Deletions.Known() || file.Deletions.Value != 1 ||
		!file.Changes.Known() || file.Changes.Value != 3 || !file.Patch.Known() || !strings.Contains(file.Patch.Value, "-old") ||
		!file.BlobSHA.Known() || file.BlobSHA.Value.String() != testHeadSHA {
		t.Fatalf("file observation = %#v", file)
	}
	view.Release()
	view.Release()
	if view.Retained() || budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("release did not clear the comparison lease: retained=%t used=%d", view.Retained(), budget.RetainedPayloads().Used())
	}
}

func TestComparisonFileListCoverageBoundaries(t *testing.T) {
	for _, count := range []int{0, 1, 299, 300, 301} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			var files strings.Builder
			files.WriteByte('[')
			for index := 0; index < count; index++ {
				if index > 0 {
					files.WriteByte(',')
				}
				files.Write(comparisonFileJSON(fmt.Sprintf("path/%03d.go", index), "modified", 1, 0, 1))
			}
			files.WriteByte(']')
			budget := testBudget(t)
			source := comparisonSourceForTest(t, budget, func(request *http.Request) (*http.Response, error) {
				return successResponse(request, comparisonAPIResponse(files.String())), nil
			})
			original, _ := domain.ParseSHA(testOwnerSHA)
			head, _ := domain.ParseSHA(testHeadSHA)
			view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
			if count <= 300 && err != nil {
				t.Fatalf("Compare() error = %v", err)
			}
			if count == 301 {
				comparisonError, ok := ports.ComparisonErrorOf(err)
				if !ok || comparisonError.Kind() != ports.ComparisonFailureResourceLimit {
					t.Fatalf("Compare() error = %v, want typed resource limit", err)
				}
			}
			wantCoverage := ports.ComparisonFileListNotTruncatedObserved
			if count >= 300 {
				wantCoverage = ports.ComparisonFileListPotentiallyTruncated
			}
			wantCount := count
			if wantCount > 300 {
				wantCount = 300
			}
			wantExamined := count
			if wantExamined > 301 {
				wantExamined = 301
			}
			if view.FileListCoverage() != wantCoverage || view.FileCount() != wantCount ||
				view.Counts().Examined != int64(wantExamined) || view.Counts().Retained != int64(wantCount) {
				t.Fatalf("coverage/counts = %v/%d/%+v, want %v/%d", view.FileListCoverage(), view.FileCount(), view.Counts(), wantCoverage, wantCount)
			}
			if count == 301 && view.FileListObservation().State != domain.ObservationLimited {
				t.Fatalf("oversized list state = %v, want limited", view.FileListObservation().State)
			}
			if count == 300 {
				if view.Relationship() != ports.VerifiedRelationshipAncestor || !hasComparisonIssue(view.Issues(), ports.ComparisonIssueFilesPotentiallyTruncated) {
					t.Fatalf("300-row warning changed relationship or was omitted: relation=%v issues=%v", view.Relationship(), view.Issues())
				}
			}
			view.Release()
			if got := budget.RetainedPayloads().Used(); got != 0 {
				t.Fatalf("retained payload bytes after release = %d", got)
			}
		})
	}
}

func TestComparisonDuplicateHeavyOversizedListIsBounded(t *testing.T) {
	row := comparisonFileJSON("same.go", "modified", 1, 0, 1)
	var files strings.Builder
	files.WriteByte('[')
	for index := 0; index < maximumComparisonFilesExamined; index++ {
		if index > 0 {
			files.WriteByte(',')
		}
		files.Write(row)
	}
	files.WriteByte(']')
	requests := 0
	budget := testBudget(t)
	source := comparisonSourceForTest(t, budget, func(request *http.Request) (*http.Response, error) {
		requests++
		response := successResponse(request, comparisonAPIResponse(files.String()))
		response.Header.Set("Link", `<https://attacker.invalid/page=2>; rel="next"`)
		return response, nil
	})
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
	if comparisonError, ok := ports.ComparisonErrorOf(err); !ok || comparisonError.Kind() != ports.ComparisonFailureResourceLimit {
		t.Fatalf("Compare() error = %v, want resource limit", err)
	}
	if requests != 1 || budget.RequestCount() != 1 || view.FileCount() != 1 ||
		view.Counts() != (ports.ComparisonFileCounts{Examined: 301, Retained: 1, Duplicates: 300}) {
		t.Fatalf("requests=%d budget=%d files=%d counts=%+v", requests, budget.RequestCount(), view.FileCount(), view.Counts())
	}
	view.Release()
}

func hasComparisonIssue(issues []ports.ComparisonIssue, code ports.ComparisonIssueCode) bool {
	for _, issue := range issues {
		if issue.Code == code {
			return true
		}
	}
	return false
}

func TestComparisonMissingNullAndMalformedFileListsStayDistinct(t *testing.T) {
	tests := []struct {
		name  string
		files string
		state domain.ObservationState
	}{
		{name: "missing", files: ``, state: domain.ObservationMissing},
		{name: "null", files: `,"files":null`, state: domain.ObservationNull},
		{name: "malformed shape", files: `,"files":{}`, state: domain.ObservationInvalid},
		{name: "duplicate key", files: `,"files":[],"files":[]`, state: domain.ObservationConflicted},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"base_commit":{"sha":"%s"},"merge_base_commit":{"sha":"%s"},"status":"ahead","ahead_by":1,"behind_by":0%s}`,
				testOwnerSHA, testOwnerSHA, test.files)
			source := comparisonSourceForTest(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				return successResponse(request, []byte(body)), nil
			})
			original, _ := domain.ParseSHA(testOwnerSHA)
			head, _ := domain.ParseSHA(testHeadSHA)
			view, _ := source.Compare(context.Background(), comparisonRepository(t), original, head)
			if got := view.FileListObservation().State; got != test.state {
				t.Fatalf("file list state = %v, want %v", got, test.state)
			}
			if view.FileListCoverage() != ports.ComparisonFileListCoverageUnknown {
				t.Fatalf("coverage = %v, want unknown", view.FileListCoverage())
			}
			view.Release()
		})
	}
}

func TestComparisonPreservesValidRowsAmongMalformedFileEntries(t *testing.T) {
	files := `[{"filename":"valid/a.go","status":"modified","additions":1,"deletions":0,"changes":1},null,{"filename":"../bad.go","status":"modified","additions":1,"deletions":0,"changes":1},{"filename":"valid/b.go","status":"added","additions":2,"deletions":0,"changes":2}]`
	source := comparisonSourceForTest(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return successResponse(request, comparisonAPIResponse(files)), nil
	})
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
	if _, ok := ports.ComparisonErrorOf(err); !ok {
		t.Fatalf("Compare() error = %v, want typed partial-response error", err)
	}
	if view.FileCount() != 4 || view.Counts().Examined != 4 || view.Counts().Retained != 4 || view.Counts().Invalid != 2 {
		t.Fatalf("partial file evidence lost: count=%d counts=%+v", view.FileCount(), view.Counts())
	}
	first, _ := view.FileAt(0)
	fourth, _ := view.FileAt(3)
	if !first.Filename.Known() || first.Filename.Value.String() != "valid/a.go" ||
		!fourth.Filename.Known() || fourth.Filename.Value.String() != "valid/b.go" {
		t.Fatal("valid file observations around malformed entries were not preserved")
	}
	view.Release()
}

func TestComparisonDeduplicatesExactRowsAndMarksContradictions(t *testing.T) {
	first := `{"filename":"same.go","status":"modified","additions":1,"deletions":0,"changes":1}`
	conflict := `{"filename":"same.go","status":"modified","additions":2,"deletions":0,"changes":2}`
	files := "[" + first + "," + first + "," + conflict + "]"
	source := comparisonSourceForTest(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return successResponse(request, comparisonAPIResponse(files)), nil
	})
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
	if err == nil {
		t.Fatal("contradictory rows did not produce a typed limitation")
	}
	counts := view.Counts()
	if counts.Examined != 3 || counts.Retained != 2 || counts.Duplicates != 1 || counts.Conflicted != 3 || view.FileCount() != 2 {
		t.Fatalf("counts = %+v; rows = %d", counts, view.FileCount())
	}
	for index := 0; index < view.FileCount(); index++ {
		file, _ := view.FileAt(index)
		if !file.Conflicted {
			t.Fatalf("file %d did not retain its conflict marker: %#v", index, file)
		}
	}
	view.Release()
}

func TestComparisonSamePathConflictPropagatesAcrossObservationPermutations(t *testing.T) {
	rows := []string{
		`{"filename":"main.go","status":"modified","additions":1,"deletions":0,"changes":1,"patch":"patch A"}`,
		`{"filename":"main.go","status":"modified","additions":1,"deletions":0,"changes":1}`,
		`{"filename":"main.go","status":"modified","additions":1,"deletions":0,"changes":1,"patch":"patch B"}`,
	}
	permutations := [][]int{
		{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0},
	}
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	for permutationIndex, permutation := range permutations {
		t.Run(fmt.Sprint(permutationIndex+1), func(t *testing.T) {
			ordered := make([]string, 0, len(rows))
			for _, index := range permutation {
				ordered = append(ordered, rows[index])
			}
			source := comparisonSourceForTest(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				return successResponse(request, comparisonAPIResponse("["+strings.Join(ordered, ",")+"]")), nil
			})
			view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
			if comparisonError, ok := ports.ComparisonErrorOf(err); !ok || comparisonError.Kind() != ports.ComparisonFailureInvalidResponse {
				t.Fatalf("Compare() error = %v, want same-path conflict", err)
			}
			if got, want := view.Counts(), (ports.ComparisonFileCounts{Examined: 3, Retained: 3, Conflicted: 3}); got != want {
				t.Fatalf("counts = %+v, want %+v", got, want)
			}
			missingPatchSeen := false
			knownPatches := make(map[string]bool, 2)
			for index := 0; index < view.FileCount(); index++ {
				file, _ := view.FileAt(index)
				if !file.Conflicted {
					t.Fatalf("same-path row %d was not included in the conflicted group: %#v", index, file)
				}
				if file.Patch.State == domain.ObservationMissing {
					missingPatchSeen = true
				}
				if file.Patch.Known() {
					knownPatches[file.Patch.Value] = true
				}
			}
			if !missingPatchSeen {
				t.Fatal("missing optional patch state was not preserved")
			}
			if !knownPatches["patch A"] || !knownPatches["patch B"] {
				t.Fatalf("conflict propagation erased valid patch facts: %v", knownPatches)
			}
			view.Release()
		})
	}
}

func TestComparisonSamePathContradictionsCoverAllKnownMetadata(t *testing.T) {
	tests := []struct {
		name  string
		first string
		other string
	}{
		{
			name:  "status",
			first: `{"filename":"same.go","status":"modified","additions":1,"deletions":0,"changes":1}`,
			other: `{"filename":"same.go","status":"added","additions":1,"deletions":0,"changes":1}`,
		},
		{
			name:  "numeric metadata",
			first: `{"filename":"same.go","status":"modified","additions":1,"deletions":0,"changes":1}`,
			other: `{"filename":"same.go","status":"modified","additions":2,"deletions":0,"changes":2}`,
		},
		{
			name:  "blob SHA",
			first: `{"filename":"same.go","status":"modified","additions":1,"deletions":0,"changes":1,"sha":"` + testHeadSHA + `"}`,
			other: `{"filename":"same.go","status":"modified","additions":1,"deletions":0,"changes":1,"sha":"` + testOwnerSHA + `"}`,
		},
		{
			name:  "previous filename",
			first: `{"filename":"same.go","previous_filename":"old-a.go","status":"renamed","additions":0,"deletions":0,"changes":0}`,
			other: `{"filename":"same.go","previous_filename":"old-b.go","status":"renamed","additions":0,"deletions":0,"changes":0}`,
		},
	}
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := comparisonSourceForTest(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				return successResponse(request, comparisonAPIResponse("["+test.first+","+test.other+"]")), nil
			})
			view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
			if comparisonError, ok := ports.ComparisonErrorOf(err); !ok || comparisonError.Kind() != ports.ComparisonFailureInvalidResponse {
				t.Fatalf("Compare() error = %v, want same-path conflict", err)
			}
			if got, want := view.Counts().Conflicted, int64(2); got != want {
				t.Fatalf("conflicted count = %d, want %d", got, want)
			}
			for index := 0; index < view.FileCount(); index++ {
				file, _ := view.FileAt(index)
				if !file.Conflicted {
					t.Fatalf("contradictory metadata row %d was not marked: %#v", index, file)
				}
			}
			view.Release()
		})
	}
}

func TestComparisonUnavailableOptionalMetadataDoesNotCreateConflict(t *testing.T) {
	limitedPatch := strings.Repeat("x", (2<<20)+1)
	rows := []map[string]any{
		{"filename": "same.go", "status": "modified", "additions": 1, "deletions": 0, "changes": 1, "patch": "observed patch"},
		{"filename": "same.go", "status": "modified", "additions": 1, "deletions": 0, "changes": 1, "patch": nil},
		{"filename": "same.go", "status": "modified", "additions": 1, "deletions": 0, "changes": 1, "patch": limitedPatch},
	}
	encoded, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	source := comparisonSourceForTest(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return successResponse(request, comparisonAPIResponse(string(encoded))), nil
	})
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
	if comparisonError, ok := ports.ComparisonErrorOf(err); !ok || comparisonError.Kind() != ports.ComparisonFailureResourceLimit {
		t.Fatalf("Compare() error = %v, want the independent patch resource limit", err)
	}
	if got, want := view.Counts(), (ports.ComparisonFileCounts{Examined: 3, Retained: 3}); got != want {
		t.Fatalf("optional absence became a conflict: counts=%+v want=%+v", got, want)
	}
	for index, wantState := range []domain.ObservationState{domain.ObservationValid, domain.ObservationNull, domain.ObservationLimited} {
		file, _ := view.FileAt(index)
		if file.Conflicted || file.Patch.State != wantState {
			t.Fatalf("optional patch row %d = %#v, want unconflicted patch state %v", index, file, wantState)
		}
	}
	view.Release()
}

func TestComparisonSamePathConflictLeavesUnrelatedGroupValid(t *testing.T) {
	files := `[{"filename":"main.go","status":"modified","additions":1,"deletions":0,"changes":1,"patch":"patch A"},` +
		`{"filename":"main.go","status":"modified","additions":1,"deletions":0,"changes":1},` +
		`{"filename":"main.go","status":"modified","additions":1,"deletions":0,"changes":1,"patch":"patch B"},` +
		`{"filename":"other.go","status":"modified","additions":1,"deletions":0,"changes":1}]`
	source := comparisonSourceForTest(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return successResponse(request, comparisonAPIResponse(files)), nil
	})
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
	if err == nil {
		t.Fatal("same-path contradiction was not reported")
	}
	if got, want := view.Counts().Conflicted, int64(3); got != want {
		t.Fatalf("conflicted count = %d, want %d", got, want)
	}
	for index := 0; index < view.FileCount(); index++ {
		file, _ := view.FileAt(index)
		if !file.Filename.Known() {
			t.Fatalf("file %d has no filename: %#v", index, file)
		}
		if file.Filename.Value.String() == "other.go" && file.Conflicted {
			t.Fatalf("unrelated path inherited a conflict: %#v", file)
		}
		if file.Filename.Value.String() == "other.go" && !file.Status.Known() {
			t.Fatalf("unrelated valid file metadata was lost: %#v", file)
		}
		if file.Filename.Value.String() == "main.go" && !file.Conflicted {
			t.Fatalf("same-path row did not inherit conflict: %#v", file)
		}
	}
	view.Release()
}

func TestComparisonDuplicateConflictAccountingIsOrderIndependent(t *testing.T) {
	first := `{"filename":"same.go","status":"modified","additions":1,"deletions":0,"changes":1,"patch":"patch A"}`
	contradictory := `{"filename":"same.go","status":"modified","additions":1,"deletions":0,"changes":1,"patch":"patch B"}`
	permutations := [][]string{{first, first, contradictory}, {first, contradictory, first}, {contradictory, first, first}}
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	for permutationIndex, rows := range permutations {
		t.Run(fmt.Sprint(permutationIndex+1), func(t *testing.T) {
			source := comparisonSourceForTest(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				return successResponse(request, comparisonAPIResponse("["+strings.Join(rows, ",")+"]")), nil
			})
			view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
			if err == nil {
				t.Fatal("contradictory duplicate group was not reported")
			}
			if got, want := view.Counts(), (ports.ComparisonFileCounts{Examined: 3, Retained: 2, Duplicates: 1, Conflicted: 3}); got != want {
				t.Fatalf("counts = %+v, want %+v", got, want)
			}
			for index := 0; index < view.FileCount(); index++ {
				file, _ := view.FileAt(index)
				if !file.Conflicted {
					t.Fatalf("retained duplicate-group row %d is not conflicted: %#v", index, file)
				}
			}
			var conflictIssueCount int64
			for _, issue := range view.Issues() {
				if issue.Code == ports.ComparisonIssueConflictedFileEntry {
					conflictIssueCount = issue.Count
				}
			}
			if conflictIssueCount != 3 {
				t.Fatalf("same-path conflict issue count = %d, want one per examined row", conflictIssueCount)
			}
			view.Release()
		})
	}
}

func TestComparisonThreeHundredFirstSentinelPropagatesGroupConflict(t *testing.T) {
	var files strings.Builder
	files.WriteByte('[')
	rows := []string{
		`{"filename":"main.go","status":"modified","additions":1,"deletions":0,"changes":1,"patch":"patch A"}`,
		`{"filename":"main.go","status":"modified","additions":1,"deletions":0,"changes":1}`,
	}
	for index := 0; index < 298; index++ {
		rows = append(rows, string(comparisonFileJSON(fmt.Sprintf("other/%03d.go", index), "modified", 1, 0, 1)))
	}
	rows = append(rows, `{"filename":"main.go","status":"modified","additions":1,"deletions":0,"changes":1,"patch":"patch B"}`)
	files.WriteString(strings.Join(rows, ","))
	files.WriteByte(']')
	budget := testBudget(t)
	source := comparisonSourceForTest(t, budget, func(request *http.Request) (*http.Response, error) {
		return successResponse(request, comparisonAPIResponse(files.String())), nil
	})
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
	if comparisonError, ok := ports.ComparisonErrorOf(err); !ok || comparisonError.Kind() != ports.ComparisonFailureResourceLimit {
		t.Fatalf("Compare() error = %v, want sentinel resource limit", err)
	}
	if got, want := view.Counts(), (ports.ComparisonFileCounts{Examined: 301, Retained: 300, Conflicted: 3}); got != want {
		t.Fatalf("sentinel counts = %+v, want %+v", got, want)
	}
	if view.FileCount() != 300 || view.FileListObservation().State != domain.ObservationLimited {
		t.Fatalf("sentinel changed retained size/state: count=%d state=%v", view.FileCount(), view.FileListObservation().State)
	}
	for index := 0; index < 2; index++ {
		file, _ := view.FileAt(index)
		if !file.Conflicted {
			t.Fatalf("sentinel contradiction did not reach retained row %d: %#v", index, file)
		}
	}
	for index := 2; index < view.FileCount(); index++ {
		file, _ := view.FileAt(index)
		if file.Conflicted {
			t.Fatalf("sentinel conflict escaped its path group at row %d: %#v", index, file)
		}
	}
	view.Release()
	if got := budget.RetainedPayloads().Used(); got != 0 {
		t.Fatalf("sentinel view release left %d budget bytes", got)
	}
}

func TestComparisonRequiredCountsAndReturnedSHAsFailClosed(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(string) string
		field  string
		state  domain.ObservationState
		want   ports.VerifiedRelationship
	}{
		{name: "missing ahead_by", field: "ahead_by", mutate: func(body string) string { return strings.Replace(body, `,"ahead_by":1`, "", 1) }, state: domain.ObservationMissing, want: ports.VerifiedRelationshipUnknown},
		{name: "null behind_by", field: "behind_by", mutate: func(body string) string { return strings.Replace(body, `"behind_by":0`, `"behind_by":null`, 1) }, state: domain.ObservationNull, want: ports.VerifiedRelationshipUnknown},
		{name: "negative behind_by", field: "behind_by", mutate: func(body string) string { return strings.Replace(body, `"behind_by":0`, `"behind_by":-1`, 1) }, state: domain.ObservationInvalid, want: ports.VerifiedRelationshipUnknown},
		{name: "overflow ahead_by", field: "ahead_by", mutate: func(body string) string {
			return strings.Replace(body, `"ahead_by":1`, `"ahead_by":9223372036854775808`, 1)
		}, state: domain.ObservationInvalid, want: ports.VerifiedRelationshipUnknown},
		{name: "fractional ahead_by", field: "ahead_by", mutate: func(body string) string { return strings.Replace(body, `"ahead_by":1`, `"ahead_by":1.0`, 1) }, state: domain.ObservationInvalid, want: ports.VerifiedRelationshipUnknown},
		{name: "wrong type behind_by", field: "behind_by", mutate: func(body string) string { return strings.Replace(body, `"behind_by":0`, `"behind_by":"0"`, 1) }, state: domain.ObservationInvalid, want: ports.VerifiedRelationshipUnknown},
		{name: "duplicate behind_by", field: "behind_by", mutate: func(body string) string {
			return strings.Replace(body, `"behind_by":0`, `"behind_by":0,"behind_by":0`, 1)
		}, state: domain.ObservationConflicted, want: ports.VerifiedRelationshipUnknown},
		{name: "missing base_commit with legacy alias ignored", field: "base_commit", mutate: func(body string) string {
			return strings.Replace(body, `"base_commit":{"sha":"`+testOwnerSHA+`"}`, `"base":{"sha":"`+testOwnerSHA+`"}`, 1)
		}, state: domain.ObservationMissing, want: ports.VerifiedRelationshipUnknown},
		{name: "null base_commit", field: "base_commit", mutate: func(body string) string {
			return strings.Replace(body, `"base_commit":{"sha":"`+testOwnerSHA+`"}`, `"base_commit":null`, 1)
		}, state: domain.ObservationNull, want: ports.VerifiedRelationshipUnknown},
		{name: "invalid base_commit SHA", field: "base_commit", mutate: func(body string) string {
			return strings.Replace(body, `"base_commit":{"sha":"`+testOwnerSHA+`"}`, `"base_commit":{"sha":"0123456"}`, 1)
		}, state: domain.ObservationInvalid, want: ports.VerifiedRelationshipUnknown},
		{name: "mismatched base_commit SHA", field: "base_commit", mutate: func(body string) string {
			return strings.Replace(body, `"base_commit":{"sha":"`+testOwnerSHA+`"}`, `"base_commit":{"sha":"`+testHeadSHA+`"}`, 1)
		}, state: domain.ObservationValid, want: ports.VerifiedRelationshipUnknown},
		{name: "merge base mismatch", field: "merge_base", mutate: func(body string) string {
			return strings.Replace(body, `"merge_base_commit":{"sha":"`+testOwnerSHA+`"}`, `"merge_base_commit":{"sha":"`+testHeadSHA+`"}`, 1)
		}, state: domain.ObservationValid, want: ports.VerifiedRelationshipUnknown},
		{name: "duplicate base_commit fields", field: "base_commit", mutate: func(body string) string {
			return strings.Replace(body, `"base_commit":{"sha":"`+testOwnerSHA+`"}`, `"base_commit":{"sha":"`+testOwnerSHA+`"},"base_commit":{"sha":"`+testOwnerSHA+`"}`, 1)
		}, state: domain.ObservationConflicted, want: ports.VerifiedRelationshipUnknown},
		{name: "duplicate nested base_commit sha fields", field: "base_commit", mutate: func(body string) string {
			return strings.Replace(body, `"base_commit":{"sha":"`+testOwnerSHA+`"}`, `"base_commit":{"sha":"`+testOwnerSHA+`","sha":"`+testHeadSHA+`"}`, 1)
		}, state: domain.ObservationConflicted, want: ports.VerifiedRelationshipUnknown},
		{name: "duplicate status", field: "status", mutate: func(body string) string {
			return strings.Replace(body, `"status":"ahead"`, `"status":"ahead","status":"ahead"`, 1)
		}, state: domain.ObservationConflicted, want: ports.VerifiedRelationshipUnknown},
		{name: "status count mismatch", field: "none", mutate: func(body string) string { return strings.Replace(body, `"ahead_by":1`, `"ahead_by":0`, 1) }, state: domain.ObservationUnknown, want: ports.VerifiedRelationshipUnknown},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := string(comparisonAPIResponse(`[]`))
			body = test.mutate(body)
			source := comparisonSourceForTest(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				return successResponse(request, []byte(body)), nil
			})
			original, _ := domain.ParseSHA(testOwnerSHA)
			head, _ := domain.ParseSHA(testHeadSHA)
			view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
			if test.field == "base_commit" {
				comparisonError, ok := ports.ComparisonErrorOf(err)
				if !ok || comparisonError.Kind() != ports.ComparisonFailureInvalidResponse {
					t.Fatalf("Compare() error = %v, want invalid response for base_commit case %q", err, test.name)
				}
			}
			if got := view.Relationship(); got != test.want {
				t.Fatalf("relationship = %v, want %v", got, test.want)
			}
			var gotState domain.ObservationState
			switch test.field {
			case "ahead_by":
				gotState = view.AheadBy().State
			case "behind_by":
				gotState = view.BehindBy().State
			case "base_commit":
				gotState = view.ReturnedBase().State
			case "merge_base":
				gotState = view.MergeBase().State
			case "status":
				gotState = view.ProviderStatus().State
			}
			if test.field != "none" && gotState != test.state {
				t.Fatalf("%s state = %v, want %v", test.field, gotState, test.state)
			}
			if test.name == "merge base mismatch" && view.MergeBase().Value.String() != testHeadSHA {
				t.Fatalf("merge base = %v, want %s", view.MergeBase(), testHeadSHA)
			}
			view.Release()
		})
	}
}

func TestComparisonProviderStatusRemainsSeparateFromVerifiedRelationship(t *testing.T) {
	tests := []struct {
		name         string
		status       string
		aheadBy      int64
		behindBy     int64
		equalSHAs    bool
		wantStatus   ports.ComparisonProviderStatus
		wantState    domain.ObservationState
		wantRelation ports.VerifiedRelationship
		wantError    ports.ComparisonFailureKind
	}{
		{name: "behind", status: "behind", aheadBy: 0, behindBy: 2, wantStatus: ports.ComparisonStatusBehind, wantState: domain.ObservationValid, wantRelation: ports.VerifiedRelationshipUnknown},
		{name: "diverged", status: "diverged", aheadBy: 2, behindBy: 1, wantStatus: ports.ComparisonStatusDiverged, wantState: domain.ObservationValid, wantRelation: ports.VerifiedRelationshipUnknown},
		{name: "identical distinct pair", status: "identical", aheadBy: 0, behindBy: 0, wantStatus: ports.ComparisonStatusIdentical, wantState: domain.ObservationValid, wantRelation: ports.VerifiedRelationshipUnknown, wantError: ports.ComparisonFailureInvalidResponse},
		{name: "identical equal pair", status: "identical", aheadBy: 0, behindBy: 0, equalSHAs: true, wantStatus: ports.ComparisonStatusIdentical, wantState: domain.ObservationValid, wantRelation: ports.VerifiedRelationshipIdentical},
		{name: "unsupported", status: "sideways", aheadBy: 1, behindBy: 0, wantStatus: ports.ComparisonStatusUnknown, wantState: domain.ObservationUnsupported, wantRelation: ports.VerifiedRelationshipUnknown, wantError: ports.ComparisonFailureInvalidResponse},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			budget := testBudget(t)
			source := comparisonSourceForTest(t, budget, func(request *http.Request) (*http.Response, error) {
				return successResponse(request, comparisonAPIResponseWithStatus(testOwnerSHA, testOwnerSHA, test.status, test.aheadBy, test.behindBy, `[]`)), nil
			})
			original, _ := domain.ParseSHA(testOwnerSHA)
			head, _ := domain.ParseSHA(testHeadSHA)
			if test.equalSHAs {
				head = original
			}
			view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
			if got := view.ProviderStatus(); got.State != test.wantState || (got.Known() && got.Value != test.wantStatus) {
				t.Fatalf("provider status = %#v, want state=%v value=%v", got, test.wantState, test.wantStatus)
			}
			if got := view.Relationship(); got != test.wantRelation {
				t.Fatalf("verified relationship = %v, want %v", got, test.wantRelation)
			}
			if test.wantError == "" && err != nil {
				t.Fatalf("Compare() error = %v", err)
			}
			if test.wantError != "" {
				comparisonError, ok := ports.ComparisonErrorOf(err)
				if !ok || comparisonError.Kind() != test.wantError {
					t.Fatalf("Compare() error = %v, want %s", err, test.wantError)
				}
			}
			if test.name == "behind" || test.name == "diverged" {
				if !hasComparisonIssue(view.Issues(), ports.ComparisonIssueUnverifiedRelationship) {
					t.Fatal("unverified relation was not reported as a limitation")
				}
			}
			view.Release()
			if got := budget.RetainedPayloads().Used(); got != 0 {
				t.Fatalf("retained bytes after release = %d", got)
			}
		})
	}
}

func TestComparisonMissingNullAndMalformedStatusStayDistinct(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(string) string
		state  domain.ObservationState
	}{
		{name: "missing", mutate: func(body string) string { return strings.Replace(body, `,"status":"ahead"`, "", 1) }, state: domain.ObservationMissing},
		{name: "null", mutate: func(body string) string { return strings.Replace(body, `"status":"ahead"`, `"status":null`, 1) }, state: domain.ObservationNull},
		{name: "wrong type", mutate: func(body string) string { return strings.Replace(body, `"status":"ahead"`, `"status":1`, 1) }, state: domain.ObservationInvalid},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := test.mutate(string(comparisonAPIResponse(`[]`)))
			source := comparisonSourceForTest(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
				return successResponse(request, []byte(body)), nil
			})
			original, _ := domain.ParseSHA(testOwnerSHA)
			head, _ := domain.ParseSHA(testHeadSHA)
			view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
			if comparisonError, ok := ports.ComparisonErrorOf(err); !ok || comparisonError.Kind() != ports.ComparisonFailureInvalidResponse {
				t.Fatalf("Compare() error = %v, want invalid response", err)
			}
			if got := view.ProviderStatus().State; got != test.state {
				t.Fatalf("provider status state = %v, want %v", got, test.state)
			}
			if view.Relationship() != ports.VerifiedRelationshipUnknown {
				t.Fatalf("invalid provider status yielded %v", view.Relationship())
			}
			view.Release()
		})
	}
}

func TestComparisonFileStatusesAndValidationStates(t *testing.T) {
	files := `[` +
		`{"filename":"added.go","status":"added","additions":2,"deletions":0,"changes":2},` +
		`{"filename":"modified.go","status":"modified","previous_filename":null,"additions":1,"deletions":1,"changes":2},` +
		`{"filename":"removed.go","status":"removed","additions":0,"deletions":1,"changes":1},` +
		`{"filename":"new.go","previous_filename":"old.go","status":"renamed","additions":0,"deletions":0,"changes":0},` +
		`{"filename":"copied.go","status":"copied","additions":0,"deletions":0,"changes":0},` +
		`{"filename":"rename-missing.go","status":"renamed","additions":0,"deletions":0,"changes":0},` +
		`{"filename":"../invalid.go","status":"modified","additions":0,"deletions":0,"changes":0},` +
		`{"filename":"bad-count.go","status":"modified","additions":1,"deletions":0,"changes":2}` + `]`
	budget := testBudget(t)
	source := comparisonSourceForTest(t, budget, func(request *http.Request) (*http.Response, error) {
		return successResponse(request, comparisonAPIResponse(files)), nil
	})
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
	comparisonError, ok := ports.ComparisonErrorOf(err)
	if !ok || comparisonError.Kind() != ports.ComparisonFailureInvalidResponse {
		t.Fatalf("Compare() error = %v, want typed invalid response", err)
	}
	if view.FileCount() != 8 || view.Counts().Examined != 8 || view.Counts().Invalid != 4 {
		t.Fatalf("file count = %d; counts = %+v", view.FileCount(), view.Counts())
	}
	wantStatuses := []ports.ComparisonFileStatus{
		ports.ComparisonFileStatusAdded, ports.ComparisonFileStatusModified, ports.ComparisonFileStatusRemoved,
		ports.ComparisonFileStatusRenamed, ports.ComparisonFileStatusUnknown, ports.ComparisonFileStatusRenamed,
		ports.ComparisonFileStatusModified, ports.ComparisonFileStatusModified,
	}
	for index, want := range wantStatuses {
		file, _ := view.FileAt(index)
		if index == 4 {
			if file.Status.State != domain.ObservationUnsupported {
				t.Fatalf("unsupported status state = %v", file.Status.State)
			}
			continue
		}
		if !file.Status.Known() || file.Status.Value != want {
			t.Fatalf("file %d status = %#v, want %v", index, file.Status, want)
		}
	}
	added, _ := view.FileAt(0)
	modified, _ := view.FileAt(1)
	renamed, _ := view.FileAt(3)
	missingRename, _ := view.FileAt(5)
	invalidPath, _ := view.FileAt(6)
	badCounts, _ := view.FileAt(7)
	if added.Patch.State != domain.ObservationMissing || modified.PreviousFilename.State != domain.ObservationNull ||
		!renamed.PreviousFilename.Known() || renamed.PreviousFilename.Value.String() != "old.go" ||
		missingRename.PreviousFilename.State != domain.ObservationMissing || invalidPath.Filename.State != domain.ObservationInvalid ||
		badCounts.Changes.State != domain.ObservationConflicted || !badCounts.Conflicted {
		t.Fatalf("file field states were not preserved: added=%#v modified=%#v renamed=%#v missing=%#v invalid=%#v counts=%#v", added, modified, renamed, missingRename, invalidPath, badCounts)
	}
	if view.Counts().Conflicted != 1 {
		t.Fatalf("conflicted count = %d, want one field-conflicted row", view.Counts().Conflicted)
	}
	view.Release()
}

func TestComparisonPatchObservationsAreOpaqueAndBounded(t *testing.T) {
	largePatch := strings.Repeat("x", (2<<20)+1)
	rows := []map[string]any{
		{"filename": "missing.go", "status": "modified", "additions": 0, "deletions": 0, "changes": 0},
		{"filename": "null.go", "status": "modified", "additions": 0, "deletions": 0, "changes": 0, "patch": nil},
		{"filename": "empty.go", "status": "modified", "additions": 0, "deletions": 0, "changes": 0, "patch": ""},
		{"filename": "malformed-content.go", "status": "modified", "additions": 0, "deletions": 0, "changes": 0, "patch": "not a unified patch"},
		{"filename": "oversized.go", "status": "modified", "additions": 0, "deletions": 0, "changes": 0, "patch": largePatch},
		{"filename": "wrong-type.go", "status": "modified", "additions": 0, "deletions": 0, "changes": 0, "patch": 12},
	}
	encoded, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	budget := testBudget(t)
	source := comparisonSourceForTest(t, budget, func(request *http.Request) (*http.Response, error) {
		return successResponse(request, comparisonAPIResponse(string(encoded))), nil
	})
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
	comparisonError, ok := ports.ComparisonErrorOf(err)
	if !ok || comparisonError.Kind() != ports.ComparisonFailureResourceLimit {
		t.Fatalf("Compare() error = %v, want patch resource limit", err)
	}
	wantStates := []domain.ObservationState{
		domain.ObservationMissing, domain.ObservationNull, domain.ObservationValid,
		domain.ObservationValid, domain.ObservationLimited, domain.ObservationInvalid,
	}
	for index, want := range wantStates {
		file, _ := view.FileAt(index)
		if file.Patch.State != want {
			t.Fatalf("patch observation %d state = %v, want %v", index, file.Patch.State, want)
		}
		if index == 3 && file.Patch.Value != "not a unified patch" {
			t.Fatal("C11 parsed or rewrote opaque patch content")
		}
	}
	view.Release()
	if got := budget.RetainedPayloads().Used(); got != 0 {
		t.Fatalf("retained bytes after patch release = %d", got)
	}
}

func TestComparisonPatchLimitIsPerPatchAndSharedBudgetCoversCombinedPayload(t *testing.T) {
	patch := strings.Repeat("p", (1<<20)+1)
	rows := []map[string]any{
		{"filename": "first.go", "status": "modified", "additions": 0, "deletions": 0, "changes": 0, "patch": patch},
		{"filename": "second.go", "status": "modified", "additions": 0, "deletions": 0, "changes": 0, "patch": patch},
	}
	encoded, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	budget := testBudget(t)
	source := comparisonSourceForTest(t, budget, func(request *http.Request) (*http.Response, error) {
		return successResponse(request, comparisonAPIResponse(string(encoded))), nil
	})
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
	if err != nil {
		t.Fatalf("Compare() error = %v; each patch is under its cap", err)
	}
	for index := 0; index < view.FileCount(); index++ {
		file, _ := view.FileAt(index)
		if !file.Patch.Known() || len(file.Patch.Value) != len(patch) {
			t.Fatalf("patch %d was not retained under the per-patch cap", index)
		}
	}
	if budget.RetainedPayloads().Used() == 0 {
		t.Fatal("comparison metadata did not retain a shared-budget lease")
	}
	view.Release()
	if budget.RetainedPayloads().Used() != 0 {
		t.Fatalf("combined patch lease survived release: %d", budget.RetainedPayloads().Used())
	}
}

func TestComparisonDuplicateRequiredFieldsAndAbsentPathsNeverCreateDeletionFacts(t *testing.T) {
	body := `{"base_commit":{"sha":"` + testOwnerSHA + `","sha":"` + testHeadSHA + `"},` +
		`"merge_base_commit":{"sha":"` + testOwnerSHA + `"},"status":"ahead","ahead_by":1,"behind_by":0,"files":[]}`
	source := comparisonSourceForTest(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return successResponse(request, []byte(body)), nil
	})
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
	if comparisonError, ok := ports.ComparisonErrorOf(err); !ok || comparisonError.Kind() != ports.ComparisonFailureInvalidResponse {
		t.Fatalf("Compare() error = %v, want conflicted required field", err)
	}
	if view.ReturnedBase().State != domain.ObservationConflicted || view.Relationship() != ports.VerifiedRelationshipUnknown {
		t.Fatalf("duplicate required field state=%v relationship=%v", view.ReturnedBase().State, view.Relationship())
	}
	if view.FileCount() != 0 {
		t.Fatalf("absent target path created a file observation: %d", view.FileCount())
	}
	view.Release()
}

func TestComparisonFileOrderingIsStableForIdenticalResponseBytes(t *testing.T) {
	body := comparisonAPIResponse(`[{"filename":"z.go","status":"modified","additions":0,"deletions":0,"changes":0},{"filename":"a.go","status":"modified","additions":0,"deletions":0,"changes":0}]`)
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	for attempt := 0; attempt < 2; attempt++ {
		source := comparisonSourceForTest(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
			return successResponse(request, body), nil
		})
		view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
		if err != nil {
			t.Fatal(err)
		}
		first, _ := view.FileAt(0)
		second, _ := view.FileAt(1)
		if first.Filename.Value.String() != "z.go" || second.Filename.Value.String() != "a.go" {
			t.Fatalf("file ordering changed: %s, %s", first.Filename.Value, second.Filename.Value)
		}
		view.Release()
	}
}

func TestComparisonErrorsAreTypedSanitizedAndNeverConfirm404Absence(t *testing.T) {
	tests := []struct {
		name   string
		status int
		want   ports.ComparisonFailureKind
	}{
		{name: "401", status: http.StatusUnauthorized, want: ports.ComparisonFailureAuthenticationRejected},
		{name: "403", status: http.StatusForbidden, want: ports.ComparisonFailurePermissionDenied},
		{name: "404", status: http.StatusNotFound, want: ports.ComparisonFailureNotFoundOrHidden},
		{name: "rate limited", status: http.StatusTooManyRequests, want: ports.ComparisonFailureRateLimited},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			budget := testBudget(t)
			source := comparisonSourceForTest(t, budget, func(request *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: test.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("raw private body")), ContentLength: int64(len("raw private body")), Request: request}, nil
			})
			original, _ := domain.ParseSHA(testOwnerSHA)
			head, _ := domain.ParseSHA(testHeadSHA)
			view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
			comparisonError, ok := ports.ComparisonErrorOf(err)
			if !ok || comparisonError.Kind() != test.want || strings.Contains(err.Error(), "raw private body") {
				t.Fatalf("error = %v, want sanitized %s", err, test.want)
			}
			if test.status == http.StatusNotFound && view.Relationship() != ports.VerifiedRelationshipUnknown {
				t.Fatalf("404 promoted relationship to %v", view.Relationship())
			}
			view.Release()
			if budget.RetainedPayloads().Used() != 0 || budget.RequestCount() != 1 {
				t.Fatalf("error cleanup/accounting: retained=%d requests=%d", budget.RetainedPayloads().Used(), budget.RequestCount())
			}
		})
	}
}

func TestComparisonEqualFullSHAsRemainIdenticalAfterAcquisitionFailure(t *testing.T) {
	original, _ := domain.ParseSHA(testOwnerSHA)
	source := comparisonSourceForTest(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("hidden comparison")),
			Request:    request,
		}, nil
	})
	view, err := source.Compare(context.Background(), comparisonRepository(t), original, original)
	comparisonError, ok := ports.ComparisonErrorOf(err)
	if !ok || comparisonError.Kind() != ports.ComparisonFailureNotFoundOrHidden {
		t.Fatalf("Compare() error = %v, want sanitized not-found-or-hidden", err)
	}
	if got := view.Relationship(); got != ports.VerifiedRelationshipIdentical {
		t.Fatalf("equal requested SHAs lost their identity proof after acquisition failure: %v", got)
	}
	view.Release()
}

func TestComparisonRejectsInvalidInputsWithoutRequestAndIgnoresPaginationLinks(t *testing.T) {
	requests := 0
	budget := testBudget(t)
	source := comparisonSourceForTest(t, budget, func(request *http.Request) (*http.Response, error) {
		requests++
		response := successResponse(request, comparisonAPIResponse(`[]`))
		response.Header.Set("Link", `<https://attacker.invalid/next>; rel="next"`)
		return response, nil
	})
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	if view, err := source.Compare(context.Background(), ports.PublicRepositoryIdentity{}, original, head); view != nil || err == nil {
		t.Fatalf("invalid public identity returned view=%v error=%v", view, err)
	}
	if view, err := source.Compare(context.Background(), comparisonRepository(t), domain.SHA{}, head); view != nil || err == nil {
		t.Fatalf("invalid SHA returned view=%v error=%v", view, err)
	}
	view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
	if err != nil || view == nil {
		t.Fatalf("valid comparison failed: view=%v error=%v", view, err)
	}
	viewCopy := view
	view.Release()
	viewCopy.Release()
	if requests != 1 || budget.RequestCount() != 1 {
		t.Fatalf("request count = %d budget=%d, want one; invalid inputs and Link metadata must not trigger requests", requests, budget.RequestCount())
	}
}

func TestComparisonMalformedResponseAndCancellationReleasePayloads(t *testing.T) {
	t.Run("malformed JSON", func(t *testing.T) {
		budget := testBudget(t)
		source := comparisonSourceForTest(t, budget, func(request *http.Request) (*http.Response, error) {
			return successResponse(request, []byte(`{"files":`)), nil
		})
		original, _ := domain.ParseSHA(testOwnerSHA)
		head, _ := domain.ParseSHA(testHeadSHA)
		view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
		if comparisonError, ok := ports.ComparisonErrorOf(err); !ok || comparisonError.Kind() != ports.ComparisonFailureInvalidResponse {
			t.Fatalf("Compare() error = %v, want invalid response", err)
		}
		view.Release()
		if budget.RetainedPayloads().Used() != 0 {
			t.Fatalf("malformed response leaked %d retained bytes", budget.RetainedPayloads().Used())
		}
	})

	t.Run("canceled after response", func(t *testing.T) {
		budget := testBudget(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		source := comparisonSourceForTest(t, budget, func(request *http.Request) (*http.Response, error) {
			response := successResponse(request, comparisonAPIResponse(`[]`))
			cancel()
			return response, nil
		})
		original, _ := domain.ParseSHA(testOwnerSHA)
		head, _ := domain.ParseSHA(testHeadSHA)
		view, err := source.Compare(ctx, comparisonRepository(t), original, head)
		if comparisonError, ok := ports.ComparisonErrorOf(err); !ok || comparisonError.Kind() != ports.ComparisonFailureCanceled {
			t.Fatalf("Compare() error = %v, want canceled", err)
		}
		view.Release()
		if budget.RetainedPayloads().Used() != 0 || budget.RequestCount() != 1 {
			t.Fatalf("cancellation cleanup/accounting: retained=%d requests=%d", budget.RetainedPayloads().Used(), budget.RequestCount())
		}
	})
}

func TestComparisonRetainedBudgetAdmissionAndCopySafeRelease(t *testing.T) {
	budget := testBudget(t)
	competitor, err := budget.RetainedPayloads().Reserve((32 << 20) - (64 << 10))
	if err != nil {
		t.Fatal(err)
	}
	source := comparisonSourceForTest(t, budget, func(request *http.Request) (*http.Response, error) {
		return successResponse(request, comparisonAPIResponse(`[]`)), nil
	})
	original, _ := domain.ParseSHA(testOwnerSHA)
	head, _ := domain.ParseSHA(testHeadSHA)
	view, err := source.Compare(context.Background(), comparisonRepository(t), original, head)
	comparisonError, ok := ports.ComparisonErrorOf(err)
	if !ok || comparisonError.Kind() != ports.ComparisonFailureResourceLimit || view == nil {
		t.Fatalf("comparison = %v, %v; want partial resource-limited view", view, err)
	}
	if got, want := budget.RetainedPayloads().Used(), competitor.Size(); got != want {
		t.Fatalf("admission failure changed unrelated lease: used=%d want=%d", got, want)
	}
	view.Release()
	competitor.Release()
	competitor.Release()
	if got := budget.RetainedPayloads().Used(); got != 0 {
		t.Fatalf("retained bytes after releases = %d", got)
	}
}

func TestComparisonCancellationAndDeadlineAreTyped(t *testing.T) {
	tests := []struct {
		name string
		ctx  func() (context.Context, func())
		want ports.ComparisonFailureKind
	}{
		{name: "canceled", ctx: func() (context.Context, func()) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, func() {}
		}, want: ports.ComparisonFailureCanceled},
		{name: "deadline", ctx: func() (context.Context, func()) {
			ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			return ctx, cancel
		}, want: ports.ComparisonFailureDeadline},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			source := comparisonSourceForTest(t, testBudget(t), func(*http.Request) (*http.Response, error) {
				requests++
				return nil, errors.New("request should not start")
			})
			ctx, cleanup := test.ctx()
			defer cleanup()
			original, _ := domain.ParseSHA(testOwnerSHA)
			head, _ := domain.ParseSHA(testHeadSHA)
			view, err := source.Compare(ctx, comparisonRepository(t), original, head)
			comparisonError, ok := ports.ComparisonErrorOf(err)
			if view == nil || !ok || comparisonError.Kind() != test.want || requests != 0 {
				t.Fatalf("view=%v error=%v requests=%d", view, err, requests)
			}
			view.Release()
		})
	}
}

func TestComparisonFileObservationRedactsUpstreamValues(t *testing.T) {
	file := ports.ComparisonFileObservation{Patch: domain.KnownObservation("private-patch-canary")}
	if strings.Contains(fmt.Sprintf("%#v", file), "private-patch-canary") || strings.Contains(fmt.Sprintf("%v", file), "private-patch-canary") {
		t.Fatal("comparison file formatting disclosed patch data")
	}
}

func FuzzComparisonAdapterRejectsMalformedBodiesWithoutPanic(f *testing.F) {
	f.Add(comparisonAPIResponse(`[]`))
	f.Add([]byte(`{"files":[null,{"filename":"../escape"}]}`))
	f.Add([]byte(`{"files":`))
	f.Fuzz(func(t *testing.T, body []byte) {
		budget := testBudget(t)
		source := comparisonSourceForTest(t, budget, func(request *http.Request) (*http.Response, error) {
			return successResponse(request, body), nil
		})
		original, _ := domain.ParseSHA(testOwnerSHA)
		head, _ := domain.ParseSHA(testHeadSHA)
		view, _ := source.Compare(context.Background(), comparisonRepository(t), original, head)
		if view != nil {
			view.Release()
		}
		if got := budget.RetainedPayloads().Used(); got != 0 {
			t.Fatalf("fuzz input leaked retained bytes: %d", got)
		}
	})
}
