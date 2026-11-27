package github

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

func FuzzParseCommentsLinkValues(f *testing.F) {
	f.Add([]byte(`<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; rel="next"`))
	f.Add([]byte(`<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=1&per_page=100>; rel="first prev"`))
	f.Add([]byte(`<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; title="comma, semicolon; quote: \"x\""; rel="prev next"`))
	f.Add([]byte(`<https://evil.example/comments?page=2>; rel=next`))
	f.Add([]byte(`<unterminated; rel=next`))
	target, err := domain.NewTarget("Owner", "Repo_Name", 42)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, value []byte) {
		if len(value) > maxCommentsLinkBytes {
			return
		}
		nextURL, hasNext, parseErr := parseCommentsLinkValues([][]byte{value})
		if parseErr != nil {
			if hasNext || nextURL != "" {
				t.Fatalf("parse error returned a usable next decision: found=%t url-bytes=%d", hasNext, len(nextURL))
			}
			return
		}
		if !hasNext {
			if nextURL != "" {
				t.Fatalf("terminal Link result retained a destination of %d bytes", len(nextURL))
			}
			return
		}
		page, validationErr := ValidateNextCommentsPage(target, nextURL)
		if validationErr == nil && page.Page() != 2 {
			t.Fatalf("page-one next decision accepted noncontiguous page %d", page.Page())
		}
	})
}

func FuzzDecodeReviewCommentPage(f *testing.F) {
	f.Add([]byte(`[]`))
	f.Add([]byte(`[{"id":9007199254740993,"node_id":"opaque","in_reply_to_id":null}]`))
	f.Add([]byte(`[{"id":1.0,"node_id":"opaque"},{"id":2e3,"node_id":"other"}]`))
	f.Add([]byte(`[true,{"id":1,"node_id":"valid"}]`))
	f.Add([]byte(`[{"id":1,"id":2,"node_id":"valid"}]`))
	f.Add([]byte(`{} []`))
	f.Fuzz(func(t *testing.T, page []byte) {
		if len(page) > 1<<20 {
			return
		}
		var observations int64
		visited, decoded, crossed, err := decodeReviewCommentPage(page, reviewCommentAcquisitionLimit,
			func(raw []byte, tokens *int) error {
				observations++
				result := decodeReviewCommentElement(raw, tokens, 2)
				restID, restOK := result.observation.RESTID().Value()
				nodeID, nodeOK := result.observation.NodeID().Value()
				if result.usable != (restOK || nodeOK) {
					t.Fatal("usable identity state disagrees with independently observed identity fields")
				}
				if restOK {
					parsed, parseErr := strconv.ParseUint(restID, 10, 64)
					if parseErr != nil || parsed == 0 || strconv.FormatUint(parsed, 10) != restID {
						t.Fatalf("REST identity is not a canonical exact positive integer: %q", restID)
					}
				}
				if nodeOK && !validOpaqueValue(nodeID, maxReviewCommentNodeIDBytes, false) {
					t.Fatal("accepted node identity violates the opaque value bounds")
				}
				if sha, ok := result.observation.Anchor().OriginalCommitID().Value(); ok && !sha.Valid() {
					t.Fatal("accepted original commit is not a valid immutable SHA")
				}
				return nil
			})
		if err == nil && !json.Valid(page) {
			t.Fatal("decoder accepted a page rejected by encoding/json validity")
		}
		if err == nil && !decoded && !crossed {
			t.Fatal("decoder returned no error without a complete or capped decision")
		}
		if err != nil && (decoded || crossed) {
			t.Fatal("decoder marked an errored page as complete or capped")
		}
		if visited < 0 || visited > reviewCommentAcquisitionLimit+1 || observations > reviewCommentAcquisitionLimit {
			t.Fatalf("decoder exceeded bounded work: visited=%d callbacks=%d", visited, observations)
		}
	})
}
