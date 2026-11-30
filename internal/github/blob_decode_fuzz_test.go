package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const maximumBlobFuzzInputBytes = 256 << 10

func FuzzDecodeCommitObject(f *testing.F) {
	requested, _ := domain.ParseSHA(blobTestCommitSHA)
	f.Add(blobCommitJSON(blobTestCommitSHA, blobTestRootSHA))
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"sha":"` + blobTestCommitSHA + `","sha":"` + blobTestCommitSHA + `","tree":{"sha":"` + blobTestRootSHA + `"}}`))
	f.Add([]byte(`{"sh\ud800a":"` + blobTestCommitSHA + `","tree":{"sha":"` + blobTestRootSHA + `"}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > maximumBlobFuzzInputBytes {
			return
		}
		decoded, failure := decodeCommitObject(context.Background(), data, requested)
		if failure != "" && ports.NewBlobError(failure).Kind() != failure {
			t.Fatalf("decoder returned unrecognized failure kind %q", failure)
		}
		if failure == "" && (!decoded.returnedSHA.Known() || decoded.returnedSHA.Value != requested || !decoded.rootTreeSHA.Known()) {
			t.Fatalf("successful commit decode violated identity invariants: %#v", decoded)
		}
	})
}

func FuzzDecodeTreeObject(f *testing.F) {
	requested, _ := domain.ParseSHA(blobTestRootSHA)
	f.Add(blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: "file.txt", mode: "100644", typeName: "blob", sha: blobTestHelloSHA}}, false))
	f.Add([]byte(`{"sha":"` + blobTestRootSHA + `","truncated":true,"tree":[]}`))
	f.Add([]byte(`[]`))
	f.Add([]byte(`{"sha":"` + blobTestRootSHA + `","truncated":false,"tree":[{"path":"file.\ud800.txt","mode":"100644","type":"blob","sha":"` + blobTestHelloSHA + `"}]}`))
	f.Add(blobTreeJSON(blobTestRootSHA, []blobTestTreeEntry{{path: "other.go", mode: "100644", typeName: "blob", sha: blobTestHelloSHA}, {path: "other.go", mode: "100644", typeName: "blob", sha: blobTestEmptySHA}}, false))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > maximumBlobFuzzInputBytes {
			return
		}
		decoded, failure := decodeTreeObject(context.Background(), data, requested, "file.txt")
		if failure != "" && ports.NewBlobError(failure).Kind() != failure {
			t.Fatalf("decoder returned unrecognized failure kind %q", failure)
		}
		if failure != "" && decoded.observation.Entry.State == domain.ObservationMissing {
			t.Fatal("failed tree decode exposed definitive path-absence evidence")
		}
		if failure == "" {
			observation := decoded.observation
			if !observation.ReturnedTreeSHA.Known() || observation.ReturnedTreeSHA.Value != requested ||
				!observation.Truncated.Known() || observation.Truncated.Value || !observation.EntryCount.Known() {
				t.Fatalf("successful tree decode violated completeness invariants: %#v", observation)
			}
		}
	})
}

func FuzzDecodeContentsObject(f *testing.F) {
	valid, _ := json.Marshal(map[string]any{
		"type": "file", "path": "file.txt", "sha": blobTestHelloSHA,
		"size": 5, "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte("hello")),
	})
	f.Add(valid)
	f.Add([]byte(`{"type":"file","path":"file.txt","sha":"x","sha":"y"}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`{"type":"file","path":"file.\ud800.txt","sha":"` + blobTestHelloSHA + `","size":5,"encoding":"base64","content":"aGVsbG8="}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > maximumBlobFuzzInputBytes {
			return
		}
		_, failure := decodeContentsObject(context.Background(), data)
		if failure != "" && ports.NewBlobError(failure).Kind() != failure {
			t.Fatalf("decoder returned unrecognized failure kind %q", failure)
		}
	})
}
