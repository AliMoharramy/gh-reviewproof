package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func FuzzDecodeGraphQLEnvelope(f *testing.F) {
	for _, seed := range [][]byte{
		[]byte(`{"data":{},"errors":[]}`),
		[]byte(`{"data":null,"errors":[{"extensions":{"code":"FORBIDDEN"}}]}`),
		[]byte(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":null}}}}}}`),
		[]byte(`{"data":{},"errors":[{"path":["repository","pullRequest","reviewThreads","nodes",0,"isResolved"]}]}`),
		[]byte(`{"data":{},"errors":[{"path":["node","comments","pageInfo","endCursor"]}]}`),
		[]byte(`{"data":{},"errors":[{"path":["x",1.5]}]}`),
		[]byte(`{"Data":{},"errors":[]}`),
		[]byte(`{"data":{},"x":"\ud800"}`),
		[]byte(`[]`),
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		if len(body) > 128<<10 {
			return
		}
		envelope, err := decodeGraphQLEnvelope(body, nil)
		if err != nil || envelope.dataState != ThreadFieldValid || envelope.errorsState == graphqlErrorsMalformed {
			return
		}
		if page, decodeErr := decodeOuterThreadPage(envelope, 1, reviewThreadAcquisitionLimit, threadCommentAcquisitionLimit, nil); decodeErr == nil {
			if envelope.errorCount > 0 {
				_ = applyOuterGraphQLErrors(&page, envelope)
			}
		}
		if page, decodeErr := decodeNestedThreadPage(envelope, threadCommentAcquisitionLimit, nil); decodeErr == nil {
			if envelope.errorCount > 0 {
				_ = applyNestedGraphQLErrors(&page, envelope)
			}
		}
	})
}

func FuzzReviewThreadsStructuredEvidence(f *testing.F) {
	f.Add(false, uint8(0))
	f.Add(true, uint8(255))
	f.Fuzz(func(t *testing.T, hasNext bool, selector uint8) {
		threadID := "thread-" + strconv.Itoa(int(selector))
		root := `{"id":"comment-root","databaseId":9007199254740993,"author":{"login":"reviewer-🧪"},"createdAt":"2026-11-27T10:00:00Z","replyTo":null}`
		reply := `{"id":"comment-reply","databaseId":9007199254740994,"author":{"login":"reviewer"},"createdAt":"2026-11-27T10:01:00Z","replyTo":{"id":"comment-root"}}`
		thread := fuzzThreadNode(threadID, `{"nodes":[`+root+`,`+reply+`],"pageInfo":{"hasNextPage":false,"endCursor":null}}`)
		outerCursor := `null`
		if hasNext {
			outerCursor = `"outer-cursor"`
		}
		body := fuzzOuterEnvelope(thread, `{"hasNextPage":`+strconv.FormatBool(hasNext)+`,"endCursor":`+outerCursor+`}`, `[]`)
		envelope, err := decodeGraphQLEnvelope(body, nil)
		if err != nil || envelope.errorsState != graphqlErrorsEmpty || envelope.errorCount != 0 {
			t.Fatalf("valid no-error envelope rejected: state=%d count=%d err=%v", envelope.errorsState, envelope.errorCount, err)
		}
		page, err := decodeOuterThreadPage(envelope, 1, reviewThreadAcquisitionLimit, threadCommentAcquisitionLimit, nil)
		if err != nil || len(page.threads) != 1 {
			t.Fatalf("valid outer fixture rejected: threads=%d err=%v", len(page.threads), err)
		}
		if page.hasNext.State() != ThreadFieldValid {
			t.Fatalf("explicit hasNext state=%q", page.hasNext.State())
		}
		if value, known := page.hasNext.Value(); !known || value != hasNext {
			t.Fatalf("explicit hasNext=%t known=%t, want %t", value, known, hasNext)
		}
		if id, known := page.threads[0].observation.NodeID().Value(); !known || id != threadID {
			t.Fatalf("thread ID=%q known=%t, want exact %q", id, known, threadID)
		}
		if resolved, known := page.threads[0].observation.IsResolved().Value(); !known || resolved {
			t.Fatalf("explicit false isResolved=%t known=%t", resolved, known)
		}
		comments := page.threads[0].comments.nodes
		if len(comments) != 2 {
			t.Fatalf("comments=%d, want root and reply", len(comments))
		}
		if databaseID, known := comments[0].DatabaseID().Value(); !known || databaseID != "9007199254740993" {
			t.Fatalf("database ID=%q known=%t, want exact decimal identity", databaseID, known)
		}
		if comments[0].ReplyToNodeID().State() != ThreadFieldNull {
			t.Fatalf("explicit root linkage state=%q", comments[0].ReplyToNodeID().State())
		}
		if rootID, known := comments[1].ReplyToNodeID().Value(); !known || rootID != "comment-root" {
			t.Fatalf("reply root ID=%q known=%t", rootID, known)
		}
		if author, known := comments[0].AuthorLogin().Value(); !known {
			t.Fatal("valid Unicode author observation was lost")
		} else if login, known := author.Value(); !known || login != "reviewer-🧪" {
			t.Fatalf("Unicode author=%q known=%t", login, known)
		}
		if hasNext {
			if cursor, known := page.endCursor.Value(); !known || cursor != "outer-cursor" {
				t.Fatalf("outer cursor=%q known=%t", cursor, known)
			}
		} else if page.endCursor.State() != ThreadFieldNull {
			t.Fatalf("terminal outer cursor state=%q", page.endCursor.State())
		}

		for _, check := range []struct {
			pageInfo string
			state    ThreadFieldState
		}{{`{"endCursor":null,"hasNextPage":null}`, ThreadFieldNull}, {`{"endCursor":null}`, ThreadFieldMissing}} {
			missingOrNull, decodeErr := decodeGraphQLEnvelope(fuzzOuterEnvelope("", check.pageInfo, `[]`), nil)
			if decodeErr != nil {
				t.Fatal(decodeErr)
			}
			decoded, decodeErr := decodeOuterThreadPage(missingOrNull, 1, reviewThreadAcquisitionLimit, threadCommentAcquisitionLimit, nil)
			if decodeErr != nil || decoded.hasNext.State() != check.state {
				t.Fatalf("hasNext state=%q err=%v, want %q", decoded.hasNext.State(), decodeErr, check.state)
			}
		}

		indexedError := `[{"path":["repository","pullRequest","reviewThreads","nodes",0,"comments","nodes",0,"author","login"]}]`
		indexedEnvelope, err := decodeGraphQLEnvelope(fuzzOuterEnvelope(thread, `{"hasNextPage":false,"endCursor":null}`, indexedError), nil)
		if err != nil {
			t.Fatal(err)
		}
		indexedPage, err := decodeOuterThreadPage(indexedEnvelope, 1, reviewThreadAcquisitionLimit, threadCommentAcquisitionLimit, nil)
		if err != nil || !applyOuterGraphQLErrors(&indexedPage, indexedEnvelope) {
			t.Fatalf("indexed field error was not localizable: err=%v", err)
		}
		indexedComments := indexedPage.threads[0].comments.nodes
		if indexedComments[0].AuthorLogin().State() != ThreadFieldError {
			t.Fatalf("indexed author state=%q, want error", indexedComments[0].AuthorLogin().State())
		}
		if sibling, known := indexedComments[1].AuthorLogin().Value(); !known {
			t.Fatal("unaffected sibling author was lost")
		} else if login, known := sibling.Value(); !known || login != "reviewer" {
			t.Fatalf("unaffected sibling author=%q known=%t", login, known)
		}

		nestedThread := fuzzThreadNode(threadID, `{"nodes":[`+
			`{"id":"comment-error","databaseId":3,"author":{"login":"reviewer"},"createdAt":"2026-11-27T10:00:00Z","replyTo":{"id":"comment-root"}},`+
			`{"id":"comment-root","databaseId":2,"author":{"login":"reviewer"},"createdAt":"2026-11-27T09:59:00Z","replyTo":null}],"pageInfo":{"hasNextPage":false,"endCursor":null}}`)
		nestedBody := `{"data":{"node":` + nestedThread + `},"errors":[{"path":["node","comments","nodes",0]}]}`
		nestedEnvelope, err := decodeGraphQLEnvelope([]byte(nestedBody), nil)
		if err != nil {
			t.Fatal(err)
		}
		nestedPage, err := decodeNestedThreadPage(nestedEnvelope, threadCommentAcquisitionLimit, nil)
		if err != nil || !applyNestedGraphQLErrors(&nestedPage, nestedEnvelope) {
			t.Fatalf("whole-node error was not localizable: err=%v", err)
		}
		if got := nestedPage.comments.nodes[0]; got.nodeID.State() != ThreadFieldError ||
			got.authorLogin.State() != ThreadFieldError || got.replyToNodeID.State() != ThreadFieldError {
			t.Fatalf("whole-node error retained evidence: id=%q author=%q reply=%q", got.nodeID.State(), got.authorLogin.State(), got.replyToNodeID.State())
		}
		if got := nestedPage.comments.nodes[1]; got.nodeID.State() != ThreadFieldValid || got.replyToNodeID.State() != ThreadFieldNull {
			t.Fatalf("unaffected sibling lost exact root observation: id=%q reply=%q", got.nodeID.State(), got.replyToNodeID.State())
		}

		invalidUnicode := []byte(`{"data":{"unknown":"\ud800"}}`)
		if _, err := decodeGraphQLEnvelope(invalidUnicode, nil); !errors.Is(err, errGraphQLMalformed) {
			t.Fatalf("unpaired Unicode escape error=%v, want malformed", err)
		}
	})
}

func FuzzReviewThreadsCursorLayerProgression(f *testing.F) {
	f.Add(false, uint8(1))
	f.Add(true, uint8(255))
	f.Fuzz(func(t *testing.T, outerContinues bool, cursorSelector uint8) {
		nestedCursor := "nested-" + strconv.Itoa(int(cursorSelector))
		outerCursor := `null`
		if outerContinues {
			outerCursor = `"outer-cursor"`
		}
		thread := testThreadNode("thread-A", testCommentsConnection([]string{
			testThreadComment("comment-root", "1", "null"),
		}, true, `"`+nestedCursor+`"`))
		firstOuter := testOuterThreadPage([]string{thread}, outerContinues, outerCursor, "PR_node", testHeadSHA, "")
		var requests []string
		client := testClient(t, testBudget(t), func(request *http.Request) (*http.Response, error) {
			var envelope struct {
				Query     string                     `json:"query"`
				Variables map[string]json.RawMessage `json:"variables"`
			}
			if err := json.NewDecoder(request.Body).Decode(&envelope); err != nil {
				t.Fatal(err)
			}
			var cursor string
			if string(envelope.Variables["cursor"]) != "null" {
				if err := json.Unmarshal(envelope.Variables["cursor"], &cursor); err != nil {
					t.Fatal(err)
				}
			}
			name := "outer"
			if envelope.Query == threadCommentsQuery {
				name = "nested"
			}
			requests = append(requests, name+":"+cursor)
			switch {
			case envelope.Query == reviewThreadsQuery && cursor == "":
				return successResponse(request, firstOuter), nil
			case envelope.Query == threadCommentsQuery && cursor == nestedCursor:
				return successResponse(request, testNestedThreadPage("thread-A", nil, false, "null")), nil
			case envelope.Query == reviewThreadsQuery && cursor == "outer-cursor":
				return successResponse(request, testOuterThreadPage(nil, false, "null", "PR_node", testHeadSHA, "")), nil
			default:
				t.Fatalf("unexpected query/cursor %q/%q", envelope.Query, cursor)
				return nil, nil
			}
		})
		source, err := NewIdentitySourceWithClock(client, fixedCommentClock)
		if err != nil {
			t.Fatal(err)
		}
		collection, err := source.CollectReviewThreads(context.Background(), testPublicPRIdentity(t))
		if collection == nil {
			t.Fatal("collection is nil")
		}
		defer collection.Release()
		want := []string{"outer:", "nested:" + nestedCursor}
		if outerContinues {
			want = append(want, "outer:outer-cursor")
		}
		if err != nil || strings.Join(requests, ",") != strings.Join(want, ",") ||
			collection.OuterCoverage() != ThreadEnumerationComplete || collection.NestedCoverage(0) != ThreadEnumerationComplete {
			t.Fatalf("requests=%v want=%v outer=%q nested=%q err=%v", requests, want,
				collection.OuterCoverage(), collection.NestedCoverage(0), err)
		}
	})
}

func fuzzOuterEnvelope(thread, pageInfo, errorsJSON string) []byte {
	document := `{"data":{"repository":{"pullRequest":{"id":"PR_node","headRefOid":"` + testHeadSHA +
		`","reviewThreads":{"nodes":[` + thread + `],"pageInfo":` + pageInfo + `}}}}}`
	if errorsJSON == "" {
		return []byte(document)
	}
	return []byte(document[:len(document)-1] + `,"errors":` + errorsJSON + `}`)
}

func fuzzThreadNode(id, comments string) string {
	return `{"id":"` + id + `","isResolved":false,"isOutdated":true,"path":"src/test.go","subjectType":"LINE","diffSide":"RIGHT","startDiffSide":"LEFT","originalLine":5,"originalStartLine":null,"comments":` + comments + `}`
}
