package cli

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const (
	syntheticInitialHead = "0123456789abcdef0123456789abcdef01234567"
	syntheticRestartHead = "abcdefabcdefabcdefabcdefabcdefabcdefabcd"
	syntheticRootTree    = "cccccccccccccccccccccccccccccccccccccccc"
)

type syntheticEvidenceFixture struct {
	original   domain.SHA
	head       domain.SHA
	path       domain.RepoPath
	start      int64
	end        int64
	comparison syntheticComparisonFixture
	files      []syntheticFileFixture
}

type syntheticComparisonFixture struct {
	returnedBase domain.Observation[domain.SHA]
	mergeBase    domain.Observation[domain.SHA]
	status       domain.Observation[ports.ComparisonProviderStatus]
	ahead        domain.Observation[int64]
	behind       domain.Observation[int64]
	relationship ports.VerifiedRelationship
	presence     domain.Observation[ports.ComparisonFileListPresence]
	coverage     ports.ComparisonFileListCoverage
	rows         []ports.ComparisonFileObservation
	failure      ports.ComparisonFailureKind
}

type syntheticFileFixture struct {
	commit          domain.SHA
	path            domain.RepoPath
	content         []byte
	identity        ports.FileIdentityState
	contentState    ports.FileContentState
	failure         ports.BlobFailureKind
	withoutView     bool
	returnedCommit  domain.Observation[domain.SHA]
	rootTree        domain.Observation[domain.SHA]
	terminal        domain.Observation[ports.FileTreeEntry]
	expectedBlob    domain.Observation[domain.SHA]
	returnedBlob    domain.Observation[domain.SHA]
	verifiedBlob    domain.Observation[domain.SHA]
	reportedSize    domain.Observation[int64]
	decodedSize     domain.Observation[int64]
	lineCount       domain.Observation[int64]
	trailingNewline domain.Observation[bool]
	limitations     []ports.BlobFailureKind
}

func syntheticSHA(t testing.TB, text string) domain.SHA {
	t.Helper()
	value, err := domain.ParseSHA(text)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func syntheticPath(t testing.TB, text string) domain.RepoPath {
	t.Helper()
	value, err := domain.NewRepoPath(text)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func syntheticGitBlobSHA(content []byte) domain.SHA {
	header := []byte(fmt.Sprintf("blob %d\x00", len(content)))
	hash := sha1.New()
	_, _ = hash.Write(header)
	_, _ = hash.Write(content)
	value, _ := domain.ParseSHA(hex.EncodeToString(hash.Sum(nil)))
	return value
}

func newSyntheticComparison(original, head domain.SHA) syntheticComparisonFixture {
	if original == head {
		return syntheticComparisonFixture{
			returnedBase: domain.KnownObservation(original), mergeBase: domain.KnownObservation(original),
			status: domain.KnownObservation(ports.ComparisonStatusIdentical),
			ahead:  domain.KnownObservation[int64](0), behind: domain.KnownObservation[int64](0),
			relationship: ports.VerifiedRelationshipIdentical,
			presence:     domain.KnownObservation(ports.ComparisonFilesPresent),
			coverage:     ports.ComparisonFileListNotTruncatedObserved,
		}
	}
	return syntheticComparisonFixture{
		returnedBase: domain.KnownObservation(original), mergeBase: domain.KnownObservation(original),
		status: domain.KnownObservation(ports.ComparisonStatusAhead),
		ahead:  domain.KnownObservation[int64](1), behind: domain.KnownObservation[int64](0),
		relationship: ports.VerifiedRelationshipAncestor,
		presence:     domain.KnownObservation(ports.ComparisonFilesPresent),
		coverage:     ports.ComparisonFileListNotTruncatedObserved,
	}
}

func newSyntheticModifiedEvidence(t testing.TB, original, head domain.SHA, path string, start, end int64,
	oldContent, headContent []byte, patch string, additions, deletions int64,
) *syntheticEvidenceFixture {
	t.Helper()
	oldPath := syntheticPath(t, path)
	fixture := &syntheticEvidenceFixture{
		original: original, head: head, path: oldPath, start: start, end: end,
		comparison: newSyntheticComparison(original, head),
		files: []syntheticFileFixture{
			newSyntheticRegularFile(original, oldPath, oldContent),
			newSyntheticRegularFile(head, oldPath, headContent),
		},
	}
	blob := syntheticGitBlobSHA(headContent)
	fixture.comparison.rows = []ports.ComparisonFileObservation{{
		Filename: domain.KnownObservation(oldPath), PreviousFilename: domain.MissingObservation[domain.RepoPath](),
		Status:    domain.KnownObservation(ports.ComparisonFileStatusModified),
		Additions: domain.KnownObservation(additions), Deletions: domain.KnownObservation(deletions),
		Changes: domain.KnownObservation(additions + deletions),
		Patch:   domain.KnownObservation(patch), BlobSHA: domain.KnownObservation(blob),
	}}
	return fixture
}

func newSyntheticUnchangedEvidence(t testing.TB, path string, line int64, content []byte) *syntheticEvidenceFixture {
	t.Helper()
	commit := syntheticSHA(t, syntheticInitialHead)
	filePath := syntheticPath(t, path)
	fixture := &syntheticEvidenceFixture{
		original: commit, head: commit, path: filePath, start: line, end: line,
		comparison: newSyntheticComparison(commit, commit),
		files:      []syntheticFileFixture{newSyntheticRegularFile(commit, filePath, content)},
	}
	blob := syntheticGitBlobSHA(content)
	fixture.comparison.rows = []ports.ComparisonFileObservation{{
		Filename: domain.KnownObservation(filePath), PreviousFilename: domain.MissingObservation[domain.RepoPath](),
		Status:    domain.KnownObservation(ports.ComparisonFileStatusModified),
		Additions: domain.KnownObservation[int64](0), Deletions: domain.KnownObservation[int64](0),
		Changes: domain.KnownObservation[int64](0), Patch: domain.MissingObservation[string](),
		BlobSHA: domain.KnownObservation(blob),
	}}
	return fixture
}

func newSyntheticRenameEvidence(t testing.TB, original, head domain.SHA, oldPathText, newPathText string,
	start, end int64, oldContent, newContent []byte,
) *syntheticEvidenceFixture {
	t.Helper()
	oldPath, newPath := syntheticPath(t, oldPathText), syntheticPath(t, newPathText)
	fixture := &syntheticEvidenceFixture{
		original: original, head: head, path: oldPath, start: start, end: end,
		comparison: newSyntheticComparison(original, head),
		files: []syntheticFileFixture{
			newSyntheticRegularFile(original, oldPath, oldContent),
			newSyntheticAbsentFile(head, oldPath),
			newSyntheticRegularFile(head, newPath, newContent),
		},
	}
	fixture.comparison.rows = []ports.ComparisonFileObservation{{
		Filename: domain.KnownObservation(newPath), PreviousFilename: domain.KnownObservation(oldPath),
		Status:    domain.KnownObservation(ports.ComparisonFileStatusRenamed),
		Additions: domain.KnownObservation[int64](1), Deletions: domain.KnownObservation[int64](1),
		Changes: domain.KnownObservation[int64](2), Patch: domain.MissingObservation[string](),
		BlobSHA: domain.KnownObservation(syntheticGitBlobSHA(newContent)),
	}}
	return fixture
}

func newSyntheticRemovalEvidence(t testing.TB, original, head domain.SHA, path string,
	start, end int64, oldContent []byte,
) *syntheticEvidenceFixture {
	t.Helper()
	oldPath := syntheticPath(t, path)
	fixture := &syntheticEvidenceFixture{
		original: original, head: head, path: oldPath, start: start, end: end,
		comparison: newSyntheticComparison(original, head),
		files: []syntheticFileFixture{
			newSyntheticRegularFile(original, oldPath, oldContent), newSyntheticAbsentFile(head, oldPath),
		},
	}
	fixture.comparison.rows = []ports.ComparisonFileObservation{{
		Filename: domain.KnownObservation(oldPath), PreviousFilename: domain.MissingObservation[domain.RepoPath](),
		Status:    domain.KnownObservation(ports.ComparisonFileStatusRemoved),
		Additions: domain.KnownObservation[int64](0), Deletions: domain.KnownObservation[int64](1),
		Changes: domain.KnownObservation[int64](1), Patch: domain.MissingObservation[string](),
		BlobSHA: domain.MissingObservation[domain.SHA](),
	}}
	return fixture
}

func newSyntheticComparisonFailureEvidence(t testing.TB, original, head domain.SHA, path string,
	start, end int64, failure ports.ComparisonFailureKind,
) *syntheticEvidenceFixture {
	t.Helper()
	filePath := syntheticPath(t, path)
	comparison := newSyntheticComparison(original, head)
	comparison.failure = failure
	return &syntheticEvidenceFixture{
		original: original, head: head, path: filePath, start: start, end: end, comparison: comparison,
	}
}

func newSyntheticUnavailableRemovalEvidence(t testing.TB, original, head domain.SHA, path string,
	start, end int64, oldContent []byte,
) *syntheticEvidenceFixture {
	t.Helper()
	filePath := syntheticPath(t, path)
	fixture := &syntheticEvidenceFixture{
		original: original, head: head, path: filePath, start: start, end: end,
		comparison: newSyntheticComparison(original, head),
		files: []syntheticFileFixture{
			newSyntheticRegularFile(original, filePath, oldContent),
			newSyntheticUnavailableFile(head, filePath, ports.BlobFailureTransport),
		},
	}
	fixture.comparison.rows = []ports.ComparisonFileObservation{{
		Filename: domain.KnownObservation(filePath), PreviousFilename: domain.MissingObservation[domain.RepoPath](),
		Status:    domain.KnownObservation(ports.ComparisonFileStatusRemoved),
		Additions: domain.KnownObservation[int64](0), Deletions: domain.KnownObservation[int64](1),
		Changes: domain.KnownObservation[int64](1), Patch: domain.MissingObservation[string](),
		BlobSHA: domain.MissingObservation[domain.SHA](),
	}}
	return fixture
}

func newSyntheticUnsupportedObjectEvidence(t testing.TB, original, head domain.SHA, path string,
	start, end int64, oldContent, headContent []byte, patch string,
) *syntheticEvidenceFixture {
	t.Helper()
	filePath := syntheticPath(t, path)
	fixture := &syntheticEvidenceFixture{
		original: original, head: head, path: filePath, start: start, end: end,
		comparison: newSyntheticComparison(original, head),
		files: []syntheticFileFixture{
			newSyntheticRegularFile(original, filePath, oldContent),
			newSyntheticUnsupportedFile(head, filePath, headContent),
		},
	}
	fixture.comparison.rows = []ports.ComparisonFileObservation{{
		Filename: domain.KnownObservation(filePath), PreviousFilename: domain.MissingObservation[domain.RepoPath](),
		Status:    domain.KnownObservation(ports.ComparisonFileStatusModified),
		Additions: domain.KnownObservation[int64](1), Deletions: domain.KnownObservation[int64](1),
		Changes: domain.KnownObservation[int64](2), Patch: domain.KnownObservation(patch),
		BlobSHA: domain.KnownObservation(syntheticGitBlobSHA(headContent)),
	}}
	return fixture
}

func newSyntheticRegularFile(commit domain.SHA, path domain.RepoPath, content []byte) syntheticFileFixture {
	bytes := append([]byte(nil), content...)
	blob := syntheticGitBlobSHA(bytes)
	segment := path.String()
	if index := strings.LastIndexByte(segment, '/'); index >= 0 {
		segment = segment[index+1:]
	}
	lines := int64(strings.Count(string(bytes), "\n"))
	if len(bytes) > 0 && bytes[len(bytes)-1] != '\n' {
		lines++
	}
	tree := syntheticSHAFromConstant(syntheticRootTree)
	return syntheticFileFixture{
		commit: commit, path: path, content: bytes,
		identity: ports.FileIdentityRegularFile, contentState: ports.FileContentVerifiedSupportedText,
		returnedCommit: domain.KnownObservation(commit), rootTree: domain.KnownObservation(tree),
		terminal: domain.KnownObservation(ports.FileTreeEntry{
			PathSegment: segment, Mode: ports.GitFileModeRegular, Type: ports.GitObjectTypeBlob, ObjectSHA: blob,
		}),
		expectedBlob: domain.KnownObservation(blob), returnedBlob: domain.KnownObservation(blob),
		verifiedBlob: domain.KnownObservation(blob), reportedSize: domain.KnownObservation(int64(len(bytes))),
		decodedSize: domain.KnownObservation(int64(len(bytes))), lineCount: domain.KnownObservation(lines),
		trailingNewline: domain.KnownObservation(len(bytes) > 0 && bytes[len(bytes)-1] == '\n'),
	}
}

func newSyntheticAbsentFile(commit domain.SHA, path domain.RepoPath) syntheticFileFixture {
	return syntheticFileFixture{
		commit: commit, path: path, identity: ports.FileIdentityPathAbsent,
		contentState: ports.FileContentUnavailable, failure: ports.BlobFailurePathAbsent,
		returnedCommit: domain.KnownObservation(commit), rootTree: domain.KnownObservation(syntheticSHAFromConstant(syntheticRootTree)),
		terminal:     domain.MissingObservation[ports.FileTreeEntry](),
		expectedBlob: domain.MissingObservation[domain.SHA](), returnedBlob: domain.MissingObservation[domain.SHA](),
		verifiedBlob: domain.MissingObservation[domain.SHA](), reportedSize: domain.MissingObservation[int64](),
		decodedSize: domain.MissingObservation[int64](), lineCount: domain.MissingObservation[int64](),
		trailingNewline: domain.MissingObservation[bool](),
	}
}

func newSyntheticUnavailableFile(commit domain.SHA, path domain.RepoPath, failure ports.BlobFailureKind) syntheticFileFixture {
	return syntheticFileFixture{commit: commit, path: path, failure: failure, withoutView: true}
}

func newSyntheticUnsupportedFile(commit domain.SHA, path domain.RepoPath, content []byte) syntheticFileFixture {
	blob := syntheticGitBlobSHA(content)
	return syntheticFileFixture{
		commit: commit, path: path, identity: ports.FileIdentityUnsupportedObject,
		contentState: ports.FileContentUnavailable, failure: ports.BlobFailureUnsupportedObjectType,
		returnedCommit: domain.KnownObservation(commit), rootTree: domain.KnownObservation(syntheticSHAFromConstant(syntheticRootTree)),
		terminal: domain.KnownObservation(ports.FileTreeEntry{
			PathSegment: pathSegment(path), Mode: ports.GitFileModeSymlink, Type: ports.GitObjectTypeBlob, ObjectSHA: blob,
		}),
		expectedBlob: domain.MissingObservation[domain.SHA](), returnedBlob: domain.MissingObservation[domain.SHA](),
		verifiedBlob: domain.MissingObservation[domain.SHA](), reportedSize: domain.MissingObservation[int64](),
		decodedSize: domain.MissingObservation[int64](), lineCount: domain.MissingObservation[int64](),
		trailingNewline: domain.MissingObservation[bool](),
	}
}

func pathSegment(path domain.RepoPath) string {
	segment := path.String()
	if index := strings.LastIndexByte(segment, '/'); index >= 0 {
		segment = segment[index+1:]
	}
	return segment
}

func syntheticSHAFromConstant(value string) domain.SHA {
	parsed, _ := domain.ParseSHA(value)
	return parsed
}

func cloneSyntheticAttemptRows(rows [][]syntheticReviewRow) [][]syntheticReviewRow {
	if len(rows) == 0 {
		return nil
	}
	result := make([][]syntheticReviewRow, len(rows))
	for index := range rows {
		result[index] = append([]syntheticReviewRow(nil), rows[index]...)
	}
	return result
}

func (provider *syntheticProvider) rowsFor(identity ports.PRIdentity) []syntheticReviewRow {
	index := provider.budget.AttemptIndex()
	if index < 0 || index >= len(provider.attemptRows) {
		return nil
	}
	if identity.HeadSHA() != provider.identity.HeadSHA() && index == 0 ||
		identity.HeadSHA() != provider.restartIdentity.HeadSHA() && index == 1 {
		return nil
	}
	return provider.attemptRows[index]
}

func (provider *syntheticProvider) evidenceForCurrentAttempt() []*syntheticEvidenceFixture {
	rows := provider.rowsFor(provider.identity)
	if provider.budget.AttemptIndex() == 1 {
		rows = provider.rowsFor(provider.restartIdentity)
	}
	seen := make(map[*syntheticEvidenceFixture]struct{}, len(rows))
	fixtures := make([]*syntheticEvidenceFixture, 0, len(rows))
	for _, row := range rows {
		if row.evidence == nil {
			continue
		}
		if _, ok := seen[row.evidence]; ok {
			continue
		}
		seen[row.evidence] = struct{}{}
		fixtures = append(fixtures, row.evidence)
	}
	return fixtures
}

func syntheticReviewAnchor(identity ports.PRIdentity, row syntheticReviewRow, index int) ports.ReviewCommentAnchor {
	pathText := "src/main.go"
	start, end := int64(index+1), int64(index+1)
	originalStart := domain.NullObservation[int64]()
	var original domain.SHA
	if row.evidence != nil {
		pathText = row.evidence.path.String()
		start, end = row.evidence.start, row.evidence.end
		if start != end {
			originalStart = domain.KnownObservation(start)
		}
		original = row.evidence.original
	}
	path, _ := domain.NewRepoPath(pathText)
	fields := domain.AnchorObservation{
		OriginalCommit:    domain.MissingObservation[domain.SHA](),
		CommentCommit:     domain.KnownObservation(identity.HeadSHA()),
		Path:              domain.KnownObservation(path),
		Side:              domain.KnownObservation(domain.SideRight),
		StartSide:         domain.KnownObservation(domain.SideRight),
		Subject:           domain.KnownObservation(domain.SubjectLine),
		OriginalLine:      domain.KnownObservation(end),
		OriginalStartLine: originalStart,
	}
	if original.Valid() {
		fields.OriginalCommit = domain.KnownObservation(original)
	}
	if start > 0 && end >= start && end <= int64(^uint(0)>>1) {
		lineRange, err := domain.NewLineRange(int(start), int(end))
		if err == nil {
			fields.Range = domain.KnownObservation(lineRange)
		}
	}
	return ports.ReviewCommentAnchor{
		Fields: fields, OriginalLine: domain.KnownObservation(end),
		OriginalStartLine: originalStart, DiffHunk: domain.MissingObservation[string](),
	}
}

func (provider *syntheticProvider) Compare(_ context.Context, repository ports.PublicRepositoryIdentity,
	original, head domain.SHA,
) (ports.ComparisonView, error) {
	provider.budget.requests.Add(1)
	provider.comparisonCalls.Add(1)
	if !sameSyntheticRepository(repository, provider.repository) {
		return nil, ports.NewComparisonError(ports.ComparisonFailureInvalidIdentity)
	}
	var fixtures []*syntheticEvidenceFixture
	for _, fixture := range provider.evidenceForCurrentAttempt() {
		if fixture.original == original && fixture.head == head {
			fixtures = append(fixtures, fixture)
		}
	}
	if len(fixtures) == 0 {
		return nil, ports.NewComparisonError(ports.ComparisonFailureInvalidResponse)
	}
	comparison := fixtures[0].comparison
	var rows []ports.ComparisonFileObservation
	for _, fixture := range fixtures {
		if fixture.comparison.failure != "" {
			return nil, ports.NewComparisonError(fixture.comparison.failure)
		}
		if !sameSyntheticComparisonMetadata(comparison, fixture.comparison) {
			return nil, ports.NewComparisonError(ports.ComparisonFailureInvalidResponse)
		}
		rows = append(rows, fixture.comparison.rows...)
	}
	retainedBytes := int64(128)
	for _, row := range rows {
		retainedBytes += 256
		if row.Patch.Known() {
			retainedBytes += int64(len(row.Patch.Value))
		}
	}
	lease, err := provider.reserveSyntheticView(retainedBytes)
	if err != nil {
		return nil, ports.NewComparisonError(ports.ComparisonFailureResourceLimit)
	}
	view := &syntheticComparisonView{
		provider: provider, repository: repository, original: original, head: head,
		metadata: comparison, rows: rows, lease: lease,
	}
	view.retained.Store(true)
	provider.viewCreations.Add(1)
	return view, nil
}

func (provider *syntheticProvider) ReadFile(_ context.Context, repository ports.PublicRepositoryIdentity,
	commit domain.SHA, path domain.RepoPath,
) (ports.FileVersion, error) {
	provider.budget.requests.Add(1)
	provider.fileCalls.Add(1)
	if !sameSyntheticRepository(repository, provider.repository) {
		return nil, ports.NewBlobError(ports.BlobFailureInvalidInput)
	}
	for _, evidence := range provider.evidenceForCurrentAttempt() {
		for _, fixture := range evidence.files {
			if fixture.commit != commit || fixture.path != path {
				continue
			}
			fixture.content = append([]byte(nil), fixture.content...)
			if fixture.withoutView {
				return nil, ports.NewBlobError(fixture.failure)
			}
			lease, err := provider.reserveSyntheticView(int64(256 + len(fixture.content)))
			if err != nil {
				return nil, ports.NewBlobError(ports.BlobFailureResourceLimit)
			}
			view := &syntheticFileVersionView{provider: provider, repository: repository, fixture: fixture, lease: lease}
			view.retained.Store(true)
			provider.viewCreations.Add(1)
			if fixture.failure != "" {
				return view, ports.NewBlobError(fixture.failure)
			}
			return view, nil
		}
	}
	return nil, ports.NewBlobError(ports.BlobFailureInvalidMetadata)
}

func (provider *syntheticProvider) reserveSyntheticView(size int64) (ports.ReconciliationLease, error) {
	if provider == nil || provider.budget == nil || provider.budget.retained == nil {
		return nil, ports.ErrReconciliationAdmission
	}
	return provider.budget.retained.Reserve(size)
}

func (provider *syntheticProvider) SupportsImmutableTreeCache() bool { return true }

func sameSyntheticRepository(left, right ports.PublicRepositoryIdentity) bool {
	return left.Valid() && right.Valid() && left.Visibility() == right.Visibility() &&
		left.Target().SameRepository(right.Target()) && left.Target().PRNumber() == right.Target().PRNumber()
}

func sameSyntheticComparisonMetadata(left, right syntheticComparisonFixture) bool {
	return left.returnedBase == right.returnedBase && left.mergeBase == right.mergeBase &&
		left.status == right.status && left.ahead == right.ahead && left.behind == right.behind &&
		left.relationship == right.relationship && left.presence == right.presence && left.coverage == right.coverage
}

type syntheticComparisonView struct {
	provider   *syntheticProvider
	repository ports.PublicRepositoryIdentity
	original   domain.SHA
	head       domain.SHA
	metadata   syntheticComparisonFixture
	rows       []ports.ComparisonFileObservation
	retained   atomic.Bool
	lease      ports.ReconciliationLease
}

func (view *syntheticComparisonView) Retained() bool { return view.retained.Load() }
func (view *syntheticComparisonView) Repository() ports.PublicRepositoryIdentity {
	return view.repository
}
func (view *syntheticComparisonView) RequestedOriginal() domain.SHA { return view.original }
func (view *syntheticComparisonView) RequestedHead() domain.SHA     { return view.head }
func (view *syntheticComparisonView) ReturnedBase() domain.Observation[domain.SHA] {
	return view.metadata.returnedBase
}
func (view *syntheticComparisonView) MergeBase() domain.Observation[domain.SHA] {
	return view.metadata.mergeBase
}
func (view *syntheticComparisonView) ProviderStatus() domain.Observation[ports.ComparisonProviderStatus] {
	return view.metadata.status
}
func (view *syntheticComparisonView) AheadBy() domain.Observation[int64] { return view.metadata.ahead }
func (view *syntheticComparisonView) BehindBy() domain.Observation[int64] {
	return view.metadata.behind
}
func (view *syntheticComparisonView) Relationship() ports.VerifiedRelationship {
	return view.metadata.relationship
}
func (view *syntheticComparisonView) FileListObservation() domain.Observation[ports.ComparisonFileListPresence] {
	return view.metadata.presence
}
func (view *syntheticComparisonView) FileListCoverage() ports.ComparisonFileListCoverage {
	return view.metadata.coverage
}
func (view *syntheticComparisonView) Counts() ports.ComparisonFileCounts {
	count := int64(len(view.rows))
	return ports.ComparisonFileCounts{Examined: count, Retained: count}
}
func (view *syntheticComparisonView) Issues() []ports.ComparisonIssue { return nil }
func (view *syntheticComparisonView) FileCount() int                  { return len(view.rows) }
func (view *syntheticComparisonView) FileAt(index int) (ports.ComparisonFileObservation, bool) {
	if !view.Retained() || index < 0 || index >= len(view.rows) {
		return ports.ComparisonFileObservation{}, false
	}
	return view.rows[index], true
}
func (view *syntheticComparisonView) Release() {
	if view != nil && view.retained.CompareAndSwap(true, false) {
		view.rows = nil
		view.lease.Release()
		view.provider.viewReleases.Add(1)
	}
}

type syntheticFileVersionView struct {
	provider   *syntheticProvider
	repository ports.PublicRepositoryIdentity
	fixture    syntheticFileFixture
	retained   atomic.Bool
	lease      ports.ReconciliationLease
}

func (view *syntheticFileVersionView) Retained() bool { return view.retained.Load() }
func (view *syntheticFileVersionView) Repository() ports.PublicRepositoryIdentity {
	return view.repository
}
func (view *syntheticFileVersionView) RequestedCommit() domain.SHA    { return view.fixture.commit }
func (view *syntheticFileVersionView) RequestedPath() domain.RepoPath { return view.fixture.path }
func (view *syntheticFileVersionView) IdentityState() ports.FileIdentityState {
	return view.fixture.identity
}
func (view *syntheticFileVersionView) ReturnedCommitSHA() domain.Observation[domain.SHA] {
	return view.fixture.returnedCommit
}
func (view *syntheticFileVersionView) RootTreeSHA() domain.Observation[domain.SHA] {
	return view.fixture.rootTree
}
func (view *syntheticFileVersionView) TraversalCount() int { return 0 }
func (view *syntheticFileVersionView) TraversalAt(int) (ports.FileTreeTraversalObservation, bool) {
	return ports.FileTreeTraversalObservation{}, false
}
func (view *syntheticFileVersionView) TerminalEntry() domain.Observation[ports.FileTreeEntry] {
	return view.fixture.terminal
}
func (view *syntheticFileVersionView) ExpectedBlobSHA() domain.Observation[domain.SHA] {
	return view.fixture.expectedBlob
}
func (view *syntheticFileVersionView) ReturnedBlobSHA() domain.Observation[domain.SHA] {
	return view.fixture.returnedBlob
}
func (view *syntheticFileVersionView) VerifiedBlobSHA() domain.Observation[domain.SHA] {
	return view.fixture.verifiedBlob
}
func (view *syntheticFileVersionView) ReportedSize() domain.Observation[int64] {
	return view.fixture.reportedSize
}
func (view *syntheticFileVersionView) DecodedSize() domain.Observation[int64] {
	return view.fixture.decodedSize
}
func (view *syntheticFileVersionView) ContentState() ports.FileContentState {
	return view.fixture.contentState
}
func (view *syntheticFileVersionView) LineCount() domain.Observation[int64] {
	return view.fixture.lineCount
}
func (view *syntheticFileVersionView) TrailingNewline() domain.Observation[bool] {
	return view.fixture.trailingNewline
}
func (view *syntheticFileVersionView) Limitations() []ports.BlobFailureKind {
	return append([]ports.BlobFailureKind(nil), view.fixture.limitations...)
}
func (view *syntheticFileVersionView) Provenance() ports.BlobProvenance {
	return ports.BlobProvenance{Provider: ports.BlobProviderGitHub, CommitSource: ports.BlobEndpointGitCommit,
		TreeSource: ports.BlobEndpointGitTree, ContentSource: ports.BlobEndpointGitBlob}
}
func (view *syntheticFileVersionView) ContentCopy() ([]byte, bool) {
	if !view.Retained() || view.fixture.identity != ports.FileIdentityRegularFile ||
		view.fixture.contentState == ports.FileContentUnavailable {
		return nil, false
	}
	return append([]byte(nil), view.fixture.content...), true
}
func (view *syntheticFileVersionView) Release() {
	if view != nil && view.retained.CompareAndSwap(true, false) {
		clear(view.fixture.content)
		view.fixture.content = nil
		view.lease.Release()
		view.provider.viewReleases.Add(1)
	}
}

type syntheticRetainedLedger struct {
	mu           sync.Mutex
	limit        int64
	used         int64
	peak         int64
	reservations int64
	releases     int64
}

func newSyntheticRetainedLedger(limit int64) *syntheticRetainedLedger {
	return &syntheticRetainedLedger{limit: limit}
}

func (ledger *syntheticRetainedLedger) Reserve(size int64) (ports.ReconciliationLease, error) {
	if ledger == nil || size < 0 {
		return nil, ports.ErrReconciliationAdmission
	}
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	if size > ledger.limit-ledger.used {
		return nil, ports.ErrReconciliationAdmission
	}
	ledger.used += size
	ledger.reservations++
	if ledger.used > ledger.peak {
		ledger.peak = ledger.used
	}
	return &syntheticRetainedLease{ledger: ledger, size: size}, nil
}

func (ledger *syntheticRetainedLedger) snapshot() (used, reservations, releases, peak int64) {
	if ledger == nil {
		return 0, 0, 0, 0
	}
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	return ledger.used, ledger.reservations, ledger.releases, ledger.peak
}

type syntheticRetainedLease struct {
	ledger   *syntheticRetainedLedger
	size     int64
	released bool
}

func (lease *syntheticRetainedLease) Grow(size int64) error {
	if lease == nil || lease.ledger == nil || size < 0 {
		return ports.ErrReconciliationAdmission
	}
	lease.ledger.mu.Lock()
	defer lease.ledger.mu.Unlock()
	if lease.released || size > lease.ledger.limit-lease.ledger.used {
		return ports.ErrReconciliationAdmission
	}
	lease.size += size
	lease.ledger.used += size
	if lease.ledger.used > lease.ledger.peak {
		lease.ledger.peak = lease.ledger.used
	}
	return nil
}

func (lease *syntheticRetainedLease) Release() {
	if lease == nil || lease.ledger == nil {
		return
	}
	lease.ledger.mu.Lock()
	defer lease.ledger.mu.Unlock()
	if lease.released {
		return
	}
	lease.ledger.used -= lease.size
	lease.ledger.releases++
	lease.released = true
}

func (lease *syntheticRetainedLease) Size() int64 {
	if lease == nil || lease.ledger == nil {
		return 0
	}
	lease.ledger.mu.Lock()
	defer lease.ledger.mu.Unlock()
	return lease.size
}

var _ ports.ComparisonSource = (*syntheticProvider)(nil)
var _ ports.BlobSource = (*syntheticProvider)(nil)
var _ ports.ComparisonView = (*syntheticComparisonView)(nil)
var _ ports.FileVersion = (*syntheticFileVersionView)(nil)
