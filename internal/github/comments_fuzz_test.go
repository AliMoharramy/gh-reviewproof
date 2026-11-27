package github

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

func FuzzParseCommentsLinkValues(f *testing.F) {
	f.Add([]byte(`<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=1&per_page=100>; rel="first last"`))
	f.Add([]byte(`<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; rel="next"`))
	f.Add([]byte(`<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=3&per_page=100>; rel="next"`))
	f.Add([]byte(`<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=1&per_page=100>; rel="first prev"`))
	f.Add([]byte(`<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; title="comma, semicolon; quote: \"x\""; rel="prev next"`))
	f.Add([]byte(`<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; title="link without rel"`))
	f.Add([]byte(`<https://api.github.com/repos/Owner/Repo_Name/pulls/42/comments?page=2&per_page=100>; rel=next; anchor="https://api.github.com/other"`))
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
		links, parseErr := parseCommentsLinkValues([][]byte{value})
		if parseErr != nil {
			if len(links) != 0 {
				t.Fatalf("parse error returned %d usable pagination links", len(links))
			}
			return
		}
		for _, link := range links {
			const recognized = commentsRelationNext | commentsRelationPrev | commentsRelationFirst | commentsRelationLast
			if link.relations&^recognized != 0 {
				t.Fatalf("parser returned unsupported pagination relation bits %#x", link.relations&^recognized)
			}
			if link.relations == 0 {
				continue
			}
			page, validationErr := ValidateNextCommentsPage(target, link.target)
			if validationErr == nil && (page.Page() < 1 || page.Page() > maxCommentsPage) {
				t.Fatalf("C06 validator returned out-of-range typed page %d", page.Page())
			}
			if validationErr == nil {
				parsed, parseErr := url.Parse(link.target)
				if parseErr != nil {
					t.Fatalf("C06 accepted an unparsable pagination target: %q", link.target)
				}
				query, queryErr := url.ParseQuery(parsed.RawQuery)
				if queryErr != nil || len(query["page"]) > 1 {
					t.Fatalf("C06 accepted a pagination target that cannot be independently read: %q", link.target)
				}
				wantPage := 1
				if values := query["page"]; len(values) == 1 {
					parsedPage, pageErr := strconv.Atoi(values[0])
					if pageErr != nil {
						t.Fatalf("C06 accepted non-integer page value %q", values[0])
					}
					wantPage = parsedPage
				}
				if page.Page() != wantPage {
					t.Fatalf("C06 typed page %d differs from explicit Link target page %d", page.Page(), wantPage)
				}
			}
		}
		decision := validateCommentsPagination(target, 1, links, commentsPaginationState{})
		if decision.issue == "" {
			if decision.hasNext != (decision.nextURL != "") {
				t.Fatal("pagination decision lost next-relation semantics")
			}
			if decision.hasNext {
				found := false
				for _, link := range links {
					found = found || link.has(commentsRelationNext) && link.target == decision.nextURL
				}
				if !found {
					t.Fatal("pagination decision returned a destination without a next relation")
				}
			}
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
	f.Add([]byte(`[{"id":17,"node_id":"node-\ud800"}]`))
	f.Add([]byte(`[{"id":17,"node_id":"node-\udc00"}]`))
	f.Add([]byte(`[{"id":17,"node_id":"node-\ud83d\ude00"}]`))
	f.Add([]byte(`[{"id":17,"node_id":"node-\ud83d\ud83d"}]`))
	f.Add([]byte(`[{"id":17,"node_id":"node-\ude00\ude00"}]`))
	f.Add([]byte(`[{"id":17,"node_id":"node-\ude00\ud83d"}]`))
	f.Add([]byte(`[{"id":17,"node_id":"node-\ufffd"}]`))
	f.Add([]byte(`[{"id":17,"node_id":"node-�"}]`))
	f.Add([]byte(`[{"id":17,"node_id":"node-\\ud800"}]`))
	f.Add([]byte(`[{"id":17,"path":"src/\ud800.go","original_commit_id":"` + testOwnerSHA + `","side":"RIGHT","subject_type":"line","original_line":4}]`))
	f.Add([]byte(`[{"id":17,"path":"src/\ud83d\ude00.go","original_commit_id":"` + testOwnerSHA + `","side":"RIGHT","subject_type":"line","original_line":4}]`))
	f.Add([]byte(`[{"id":17,"path":"src/�.go","original_commit_id":"` + testOwnerSHA + `","side":"RIGHT","subject_type":"line","original_line":4}]`))
	f.Add([]byte(`[{"id":17,"path":"src/\\ufffd.go","original_commit_id":"` + testOwnerSHA + `","side":"RIGHT","subject_type":"line","original_line":4}]`))
	f.Add([]byte(`[{"id":17,"path":"src/main.go","diff_hunk":"@@ -1 +1 @@\n\ud800","original_commit_id":"` + testOwnerSHA + `","side":"RIGHT","subject_type":"line","original_line":4}]`))
	f.Add([]byte(`[{"id":17,"created_at":"2026-11-27T12:00:00.1234567891Z"}]`))
	f.Add([]byte(`[{"id":17,"start_side":"BOGUS","original_commit_id":"` + testOwnerSHA + `","path":"src/main.go","side":"RIGHT","subject_type":"line","original_line":4}]`))
	f.Add([]byte(`[{"id":17,"in_reply_to_id":0}]`))
	f.Add([]byte(`[{"id":17,"id":18,"node_id":"duplicate"}]`))
	f.Add([]byte(`[{"id":17,"ID":18,"node_id":"alias"}]`))
	f.Add([]byte(`[{"id":17,"node_id":"opaque","original_commit_id":"` + testOwnerSHA + `","path":"src/main.go","in_reply_to_id":0}]`))
	f.Add([]byte(`[{"id":17,"node_id":"valid","\ud800":0}]`))
	f.Add([]byte(`[{"id":18,"node_id":"valid","\uD800\u0041":0}]`))
	f.Add([]byte(`[{"id":19,"node_id":"valid","雪":0}]`))
	f.Add([]byte(`[{"id":18446744073709551615,"node_id":"opaque-�","path":"src/�.go"}]`))
	f.Fuzz(func(t *testing.T, page []byte) {
		if len(page) > 1<<20 {
			return
		}
		var observations int64
		visited, decoded, crossed, err := decodeReviewCommentPage(page, reviewCommentAcquisitionLimit,
			func(raw []byte, tokens *int) error {
				observations++
				tokensAtEntry := -1
				if tokens != nil {
					tokensAtEntry = *tokens
				}
				result := decodeReviewCommentElement(raw, tokens, 2)
				assertReviewCommentFuzzObjectOutcome(t, raw, tokensAtEntry, result)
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

func TestReviewCommentFuzzOracleCumulativeTokenBudget(t *testing.T) {
	runOraclePage := func(t *testing.T, page []byte) []decodedReviewComment {
		t.Helper()
		results := make([]decodedReviewComment, 0, 2)
		visited, decoded, crossed, err := decodeReviewCommentPage(page, reviewCommentAcquisitionLimit,
			func(raw []byte, tokens *int) error {
				tokensAtEntry := -1
				if tokens != nil {
					tokensAtEntry = *tokens
				}
				result := decodeReviewCommentElement(raw, tokens, 2)
				assertReviewCommentFuzzObjectOutcome(t, raw, tokensAtEntry, result)
				results = append(results, result)
				return nil
			})
		if err != nil || !decoded || crossed {
			t.Fatalf("decodeReviewCommentPage() = visited %d, decoded %t, crossed %t, err %v", visited, decoded, crossed, err)
		}
		return results
	}

	t.Run("near-exhausted page budget permits intentional rejection without fabrication", func(t *testing.T) {
		page := []byte(`[{"id":1,"node_id":"first"` +
			strings.Repeat(`,"x":0`, 49_996) +
			`},{"id":2,"node_id":"second"}]`)
		results := runOraclePage(t, page)
		if len(results) != 2 {
			t.Fatalf("oracle observed %d objects, want 2", len(results))
		}
		if results[1].usable || !results[1].wholeObjectRejected {
			t.Fatalf("second object outcome = usable %t, whole-object rejected %t, want false/true", results[1].usable, results[1].wholeObjectRejected)
		}
	})

	t.Run("ample page budget requires exact source observations", func(t *testing.T) {
		page := []byte(`[{"id":17,"node_id":"node-exact","in_reply_to_id":41,"original_commit_id":"` + testOwnerSHA +
			`","path":"src/main.go","subject_type":"line","side":"RIGHT","start_side":"BOGUS","original_line":4}]`)
		results := runOraclePage(t, page)
		if len(results) != 1 {
			t.Fatalf("oracle observed %d objects, want 1", len(results))
		}
		result := results[0]
		if result.wholeObjectRejected || !result.usable {
			t.Fatalf("ample-budget object outcome = usable %t, whole-object rejected %t", result.usable, result.wholeObjectRejected)
		}
		if value, ok := result.observation.RESTID().Value(); !ok || value != "17" {
			t.Fatalf("REST ID = %q, valid %t; want exact 17", value, ok)
		}
		if value, ok := result.observation.NodeID().Value(); !ok || value != "node-exact" {
			t.Fatalf("node ID = %q, valid %t; want node-exact", value, ok)
		}
		if value, ok := result.observation.ParentRESTID().Value(); !ok || value != "41" || result.observation.Relation() != ReviewCommentReply {
			t.Fatalf("parent = %q, valid %t, relation %q; want exact 41/reply", value, ok, result.observation.Relation())
		}
		wantSHA, err := domain.ParseSHA(testOwnerSHA)
		if err != nil {
			t.Fatal(err)
		}
		if value, ok := result.observation.Anchor().OriginalCommitID().Value(); !ok || value != wantSHA {
			t.Fatalf("original SHA = %q, valid %t; want source SHA %s", value, ok, wantSHA)
		}
		wantPath, err := domain.NewRepoPath("src/main.go")
		if err != nil {
			t.Fatal(err)
		}
		if value, ok := result.observation.Anchor().Path().Value(); !ok || value != wantPath {
			t.Fatalf("path = %q, valid %t; want source path %s", value, ok, wantPath)
		}
		if domain.EvaluateAnchorEligibility(result.observation.Anchor().NormalizedDomainAnchor()).Eligible {
			t.Fatal("invalid start-side became an eligible structural anchor")
		}
	})
}

func assertReviewCommentFuzzObjectOutcome(t *testing.T, raw []byte, tokensAtEntry int, result decodedReviewComment) {
	t.Helper()
	if fields, isObject, validKeys := reviewCommentFuzzFields(raw); isObject {
		// A small object can still be rejected after earlier page elements
		// consume the shared token budget. Keep positive fidelity assertions
		// for objects with a conservative remaining-work allowance; rejected
		// objects still receive negative no-fabrication checks.
		admissible := validKeys && len(raw) <= maxReviewCommentJSONTokens/8 &&
			reviewCommentFuzzHasRemainingTokenBudget(tokensAtEntry, len(raw))
		if !validKeys || result.wholeObjectRejected {
			assertReviewCommentFuzzWholeObjectRejected(t, result)
			if admissible {
				t.Fatal("independently admissible structured object was rejected as a whole")
			}
		} else if admissible {
			assertReviewCommentFuzzSourceFidelity(t, fields, result)
		}
	}
}

func reviewCommentFuzzHasRemainingTokenBudget(tokensAtEntry, objectBytes int) bool {
	if tokensAtEntry < 0 || tokensAtEntry > maxReviewCommentJSONTokens || objectBytes < 0 {
		return false
	}
	remaining := maxReviewCommentJSONTokens - tokensAtEntry
	return objectBytes <= remaining/8
}

type reviewCommentFuzzField struct {
	name  string
	value json.RawMessage
}

func reviewCommentFuzzFields(raw []byte) ([]reviewCommentFuzzField, bool, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	opening, err := decoder.Token()
	if err != nil || opening != json.Delim('{') {
		return nil, false, false
	}
	fields := make([]reviewCommentFuzzField, 0, 8)
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil, false, false
		}
		name, ok := key.(string)
		if !ok {
			return nil, false, false
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, false, false
		}
		fields = append(fields, reviewCommentFuzzField{name: name, value: value})
	}
	closing, err := decoder.Token()
	return fields, err == nil && closing == json.Delim('}'), reviewCommentFuzzObjectKeysHaveValidEscapes(raw)
}

func reviewCommentFuzzObjectKeysHaveValidEscapes(raw []byte) bool {
	if !json.Valid(raw) {
		return false
	}
	position := fuzzSkipJSONWhitespace(raw, 0)
	if position >= len(raw) || raw[position] != '{' {
		return false
	}
	position++
	for {
		position = fuzzSkipJSONWhitespace(raw, position)
		if position >= len(raw) {
			return false
		}
		if raw[position] == '}' {
			position = fuzzSkipJSONWhitespace(raw, position+1)
			return position == len(raw)
		}
		keyStart := position
		keyEnd, ok := fuzzJSONStringEnd(raw, position)
		if !ok || !fuzzJSONStringHasValidSurrogatePairs(raw[keyStart:keyEnd]) {
			return false
		}
		position = fuzzSkipJSONWhitespace(raw, keyEnd)
		if position >= len(raw) || raw[position] != ':' {
			return false
		}
		position = fuzzSkipJSONWhitespace(raw, position+1)
		var value json.RawMessage
		if err := json.NewDecoder(bytes.NewReader(raw[position:])).Decode(&value); err != nil || len(value) == 0 {
			return false
		}
		position += len(value)
		position = fuzzSkipJSONWhitespace(raw, position)
		if position >= len(raw) {
			return false
		}
		switch raw[position] {
		case ',':
			position++
		case '}':
			position = fuzzSkipJSONWhitespace(raw, position+1)
			return position == len(raw)
		default:
			return false
		}
	}
}

func fuzzSkipJSONWhitespace(raw []byte, position int) int {
	for position < len(raw) {
		switch raw[position] {
		case ' ', '\t', '\r', '\n':
			position++
		default:
			return position
		}
	}
	return position
}

func fuzzJSONStringEnd(raw []byte, position int) (int, bool) {
	if position >= len(raw) || raw[position] != '"' {
		return 0, false
	}
	for position++; position < len(raw); {
		switch raw[position] {
		case '\\':
			position += 2
		case '"':
			return position + 1, true
		default:
			position++
		}
	}
	return 0, false
}

func assertReviewCommentFuzzWholeObjectRejected(t *testing.T, result decodedReviewComment) {
	t.Helper()
	if !result.wholeObjectRejected || !result.invalid || result.usable {
		t.Fatal("whole-object rejection did not remain an explicit unusable outcome")
	}
	comment := result.observation
	if _, ok := comment.RESTID().Value(); ok {
		t.Fatal("whole-object rejection fabricated a valid REST identity")
	}
	if _, ok := comment.NodeID().Value(); ok {
		t.Fatal("whole-object rejection fabricated a valid node identity")
	}
	if _, ok := comment.Anchor().OriginalCommitID().Value(); ok {
		t.Fatal("whole-object rejection fabricated a valid original SHA")
	}
	if _, ok := comment.Anchor().Path().Value(); ok {
		t.Fatal("whole-object rejection fabricated a valid repository path")
	}
	if comment.Relation() == ReviewCommentRoot || comment.Relation() == ReviewCommentReply {
		t.Fatal("whole-object rejection fabricated a parent relationship")
	}
	if domain.EvaluateAnchorEligibility(comment.Anchor().NormalizedDomainAnchor()).Eligible {
		t.Fatal("whole-object rejection fabricated an eligible anchor")
	}
}

func reviewCommentFuzzFieldValue(fields []reviewCommentFuzzField, canonical string) ([]byte, int, bool) {
	var raw []byte
	count := 0
	exact := false
	for _, field := range fields {
		if !strings.EqualFold(field.name, canonical) {
			continue
		}
		count++
		raw = field.value
		exact = field.name == canonical
	}
	return raw, count, exact && count == 1
}

func reviewCommentFuzzString(raw []byte) (string, bool) {
	if !fuzzJSONStringHasValidSurrogatePairs(raw) {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

// This small oracle checks only JSON string escape pairing; it does not reuse
// the production decoder's scanner or Unicode validator.
func fuzzJSONStringHasValidSurrogatePairs(raw []byte) bool {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return false
	}
	for index := 1; index < len(raw)-1; {
		if raw[index] != '\\' {
			index++
			continue
		}
		if index+1 >= len(raw)-1 {
			return false
		}
		if raw[index+1] != 'u' {
			index += 2
			continue
		}
		if index+6 > len(raw)-1 {
			return false
		}
		unit, err := strconv.ParseUint(string(raw[index+2:index+6]), 16, 16)
		if err != nil {
			return false
		}
		switch {
		case unit >= 0xd800 && unit <= 0xdbff:
			if index+12 > len(raw)-1 || raw[index+6] != '\\' || raw[index+7] != 'u' {
				return false
			}
			low, err := strconv.ParseUint(string(raw[index+8:index+12]), 16, 16)
			if err != nil || low < 0xdc00 || low > 0xdfff {
				return false
			}
			index += 12
		case unit >= 0xdc00 && unit <= 0xdfff:
			return false
		default:
			index += 6
		}
	}
	return true
}

func assertReviewCommentFuzzSourceFidelity(t *testing.T, fields []reviewCommentFuzzField, result decodedReviewComment) {
	t.Helper()
	comment := result.observation

	idRaw, idCount, idCanonical := reviewCommentFuzzFieldValue(fields, "id")
	idValue, idOK := fuzzPositiveRESTID(idRaw)
	if idCanonical && idOK {
		if value, ok := comment.RESTID().Value(); !ok || value != idValue {
			t.Fatalf("REST ID lost source precision: got=%q valid=%t want=%q", value, ok, idValue)
		}
	} else if comment.RESTID().State() == CommentFieldValid {
		t.Fatalf("REST ID became valid without one exact positive integer field (count=%d canonical=%t)", idCount, idCanonical)
	}

	nodeRaw, nodeCount, nodeCanonical := reviewCommentFuzzFieldValue(fields, "node_id")
	nodeValue, nodeStringOK := reviewCommentFuzzString(nodeRaw)
	if nodeCanonical && nodeStringOK && nodeValue != "" && len(nodeValue) <= maxReviewCommentNodeIDBytes && validOpaqueValue(nodeValue, maxReviewCommentNodeIDBytes, false) {
		if value, ok := comment.NodeID().Value(); !ok || value != nodeValue {
			t.Fatalf("opaque node ID lost source fidelity: got=%q valid=%t want=%q", value, ok, nodeValue)
		}
	} else if comment.NodeID().State() == CommentFieldValid {
		t.Fatalf("node ID became valid without one exact bounded source string (count=%d canonical=%t)", nodeCount, nodeCanonical)
	}

	shaRaw, shaCount, shaCanonical := reviewCommentFuzzFieldValue(fields, "original_commit_id")
	shaText, shaStringOK := reviewCommentFuzzString(shaRaw)
	expectedSHA, shaErr := domain.ParseSHA(shaText)
	if !shaCanonical || !shaStringOK || shaErr != nil {
		if comment.Anchor().OriginalCommitID().State() == CommentFieldValid {
			t.Fatalf("original SHA became valid without one exact valid source SHA (count=%d canonical=%t)", shaCount, shaCanonical)
		}
	} else if value, ok := comment.Anchor().OriginalCommitID().Value(); ok && value != expectedSHA {
		t.Fatalf("original SHA changed from its explicit source value: got=%q want=%q", value.String(), expectedSHA.String())
	} else if !ok {
		t.Fatalf("valid explicit original SHA was not preserved: state=%q", comment.Anchor().OriginalCommitID().State())
	}

	pathRaw, pathCount, pathCanonical := reviewCommentFuzzFieldValue(fields, "path")
	pathText, pathStringOK := reviewCommentFuzzString(pathRaw)
	expectedPath, pathErr := domain.NewRepoPath(pathText)
	pathValid := pathStringOK && pathErr == nil && len(pathText) <= maxReviewCommentRepoPathBytes
	if !pathCanonical || !pathValid {
		if comment.Anchor().Path().State() == CommentFieldValid {
			t.Fatalf("path became valid without one exact valid source path (count=%d canonical=%t)", pathCount, pathCanonical)
		}
	} else if value, ok := comment.Anchor().Path().Value(); ok && value != expectedPath {
		t.Fatalf("repository path changed from its source value: got=%q want=%q", value.String(), expectedPath.String())
	} else if !ok {
		t.Fatalf("valid explicit repository path was not preserved: state=%q", comment.Anchor().Path().State())
	}

	hunkRaw, hunkCount, hunkCanonical := reviewCommentFuzzFieldValue(fields, "diff_hunk")
	hunkText, hunkStringOK := reviewCommentFuzzString(hunkRaw)
	if !hunkCanonical || !hunkStringOK || len(hunkText) > maxReviewCommentHunkBytes {
		if comment.Anchor().DiffHunk().State() == CommentFieldValid {
			t.Fatalf("diff hunk became valid without one exact bounded source string (count=%d canonical=%t)", hunkCount, hunkCanonical)
		}
	} else if value, ok := comment.Anchor().DiffHunk().Value(); ok && value != hunkText {
		t.Fatalf("retained diff hunk changed from its source value")
	}

	parentRaw, parentCount, parentCanonical := reviewCommentFuzzFieldValue(fields, "in_reply_to_id")
	parentID, parentValid := fuzzPositiveRESTID(parentRaw)
	expectedRelation := ReviewCommentUnknown
	if parentCount == 0 || (parentCanonical && bytes.Equal(bytes.TrimSpace(parentRaw), []byte("null"))) {
		expectedRelation = ReviewCommentRoot
	} else if parentCanonical && parentValid {
		expectedRelation = ReviewCommentReply
		if value, ok := comment.ParentRESTID().Value(); !ok || value != parentID {
			t.Fatalf("parent REST ID lost source precision: got=%q valid=%t want=%q", value, ok, parentID)
		}
	}
	if comment.Relation() != expectedRelation {
		t.Fatalf("parent relationship fabricated: got=%q want=%q (count=%d canonical=%t)", comment.Relation(), expectedRelation, parentCount, parentCanonical)
	}

	startSide := comment.Anchor().StartSide()
	if startSide.State() == CommentFieldInvalid || startSide.State() == CommentFieldLimited {
		if domain.EvaluateAnchorEligibility(comment.Anchor().NormalizedDomainAnchor()).Eligible {
			t.Fatal("invalid or limited start-side became an eligible structural anchor")
		}
	}
}

func fuzzPositiveRESTID(raw []byte) (string, bool) {
	value := bytes.TrimSpace(raw)
	if len(value) == 0 || len(value) > 20 {
		return "", false
	}
	for _, current := range value {
		if current < '0' || current > '9' {
			return "", false
		}
	}
	parsed, err := strconv.ParseUint(string(value), 10, 64)
	if err != nil || parsed == 0 {
		return "", false
	}
	return strconv.FormatUint(parsed, 10), true
}
