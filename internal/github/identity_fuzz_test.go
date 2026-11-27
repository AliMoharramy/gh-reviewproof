package github

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func FuzzDecodeRepositoryMetadata(f *testing.F) {
	for _, seed := range []string{
		identityTestRepositoryBody,
		`{"full_name":"Owner/Repo_Name","private":false}`,
		`{"full_name":"Owner/Repo_Name","private":true}`,
		`{"full_name":"Owner/Repo_Name","private":null}`,
		`{"full_name":"Owner/Repo_Name"}`,
		`{"full_name":"Owner/Repo_Name","visibility":"public"}`,
		`{"full_name":"Owner/Repo_Name","private":false,"visibility":"private"}`,
		`{"full_name":"Owner/Repo_Name","private":false,"private":true}`,
		`{"full_name":"Owner/Repo_Name","private":false,"visibility":"private","viſibility":"public"}`,
		`{"full_name":"Owner/Repo_Name","private":false,"viſibility":"public","visibility":"private"}`,
		`{"full_name":"Owner/Repo_Name","private":false,"vi\u017fibility":"public"}`,
		`{"full_name":"Owner/Repo_Name","private":false,"VISIBILITY":"public"}`,
		`{"full_name":"Owner/Repo_Name","private":false,"visibility":"public","visi\u0062ility":"private"}`,
		`a`,
		``,
		`[]`,
		`{"full_name":"Owner/Repo_Name","private":false`,
		`{"full_name":"Owner/Repo_Name","private":false} {}`,
	} {
		f.Add([]byte(seed))
	}
	for _, seed := range identityJSONBoundarySeeds(identityTestRepositoryBody) {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > int(maxResponsePayloadBytes) {
			return
		}
		target := identityTestTarget(t)
		identity, err := decodeRepositoryMetadata(data, target)
		if err != nil {
			assertSafeIdentityFailure(t, err)
			return
		}
		assertRepositoryOutputMatchesStructuredInput(t, data, target, identity)
	})
}

func FuzzDecodePRResponse(f *testing.F) {
	for _, seed := range []string{
		identityTestPRBody,
		`{"number":42,"state":"open","merged":true}`,
		`{"number":42,"state":"open"}`,
		`{"number":42,"state":"open","merged":null}`,
		`{"number":42,"state":"closed","merged":true,"base":{"repo":{"full_name":"Other/Repo_Name"}},"head":{"sha":"short"}}`,
		`{"number":42,"state":"closed","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		`{"number":42,"state":"closed","merged":true,"base":{"repo":{"full_name":"Owner/Repo_Name","private":false}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		`{"number":42,"state":"open","ſtate":"closed","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		`{"number":42,"ſtate":"closed","state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		`{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef","\u017fha":"short"}}`,
		`{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"ſha":"short","sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		`{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name","private":true}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		`{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name","visibility":"internal"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		`{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name","private":null}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		`{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name","private":false,"private":false}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		`{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name","private":false,"private":true}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		`{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name","visibility":"public","visibility":"public"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		`{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name","PRIVATE":false}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		`{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name","private":false,"viſibility":"public"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		`{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name","private":false,"visibility":"public","visi\u0062ility":"private"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		`{"number":42,"NUMBER":41,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name","PRIVATE":false}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		`{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name","private":true,"visibility":"public"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
		`{"number":42,"state":"open","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef","repo":{"full_name":"Other/Fork"}},"html_url":"https://untrusted.example/path"}`,
		`a`,
		``,
		`[]`,
		`{"number":42,"state":"open","merged":false`,
		`{"number":42,"state":"open","merged":false} {}`,
	} {
		f.Add([]byte(seed))
	}
	for _, seed := range identityJSONBoundarySeeds(identityTestPRBody) {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > int(maxResponsePayloadBytes) {
			return
		}
		target := identityTestTarget(t)
		observedAt := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
		observation, err := decodePRResponse(data, target, func() time.Time { return observedAt })
		if err != nil {
			assertSafeIdentityFailure(t, err)
			return
		}
		assertPRObservationMatchesStructuredInput(t, data, target, observation)
	})
}

func TestIdentityDecoderShortMalformedInputUsesFixedClassification(t *testing.T) {
	target := identityTestTarget(t)
	_, err := decodeRepositoryMetadata([]byte("a"), target)
	kind, ok := ports.FailureKindOf(err)
	if !ok || kind != ports.FailureInvalidResponse || err.Error() != "upstream response is invalid" {
		t.Fatal("short malformed input did not produce the fixed invalid-response classification")
	}
}

func TestStructuredJSONBoolOracleDistinguishesFalseFromNull(t *testing.T) {
	tests := []struct {
		name  string
		raw   json.RawMessage
		value bool
		valid bool
	}{
		{name: "explicit false", raw: json.RawMessage(`false`), value: false, valid: true},
		{name: "explicit true", raw: json.RawMessage(" \n true\t"), value: true, valid: true},
		{name: "null", raw: json.RawMessage(`null`)},
		{name: "missing", raw: nil},
		{name: "string false", raw: json.RawMessage(`"false"`)},
		{name: "non-JSON surrounding whitespace", raw: json.RawMessage("\u00a0false\u00a0")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			value, valid := explicitStructuredJSONBool(test.raw)
			if value != test.value || valid != test.valid {
				t.Fatal("independent boolean oracle did not match the explicit JSON token")
			}
		})
	}
}

func TestIdentityDecoderRejectsInvalidUTF8ExcessiveNestingAndTokenWork(t *testing.T) {
	target := identityTestTarget(t)
	for index, body := range identityJSONBoundarySeeds(identityTestRepositoryBody) {
		identity, err := decodeRepositoryMetadata(body, target)
		kind, ok := ports.FailureKindOf(err)
		if !ok || kind != ports.FailureInvalidResponse || identity.Valid() {
			t.Fatalf("boundary seed %d returned a valid identity or wrong failure class", index)
		}
	}
}

func identityJSONBoundarySeeds(baseObject string) [][]byte {
	prefix := strings.TrimSuffix(baseObject, "}")
	invalidUTF8 := append([]byte(prefix+`,"extra":"`), 0xff, '"', '}')
	deep := prefix + `,"extra":` + strings.Repeat("[", maxIdentityJSONDepth) + "0" + strings.Repeat("]", maxIdentityJSONDepth) + `}`
	tokens := prefix + `,"extra":[` + strings.Repeat("0,", maxIdentityJSONTokens) + "0]}"
	return [][]byte{invalidUTF8, []byte(deep), []byte(tokens)}
}

func assertSafeIdentityFailure(t *testing.T, err error) {
	t.Helper()
	kind, ok := ports.FailureKindOf(err)
	if !ok {
		t.Fatal("decoder returned an unclassified failure")
	}
	var fixedMessage string
	switch kind {
	case ports.FailureInvalidTarget:
		fixedMessage = "PR target is invalid"
	case ports.FailurePrivateRepository:
		fixedMessage = "repository is not eligible for public acquisition"
	case ports.FailureUnknownVisibility:
		fixedMessage = "public repository eligibility could not be confirmed"
	case ports.FailureRepositoryIdentity:
		fixedMessage = "repository identity could not be validated"
	case ports.FailurePullRequestIdentity:
		fixedMessage = "pull request identity could not be validated"
	case ports.FailureInvalidResponse:
		fixedMessage = "upstream response is invalid"
	default:
		t.Fatalf("decoder returned an unsupported fixed failure classification: %q", kind)
	}
	if err.Error() != fixedMessage {
		t.Fatal("decoder returned a failure message outside its fixed safe classification")
	}
}

func assertRepositoryOutputMatchesStructuredInput(t *testing.T, data []byte, requested domain.Target, identity ports.PublicRepositoryIdentity) {
	t.Helper()
	fields := decodeStructuredObject(t, data)
	privateRaw, present := fields["private"]
	private, valid := explicitStructuredJSONBool(privateRaw)
	if !present || !valid || private {
		t.Fatal("repository decoder succeeded without explicit private=false")
	}
	if visibilityRaw, present := fields["visibility"]; present {
		var visibility string
		if json.Unmarshal(visibilityRaw, &visibility) != nil || visibility != "public" {
			t.Fatal("repository decoder succeeded with a nonpublic visibility observation")
		}
	}
	var fullName string
	if json.Unmarshal(fields["full_name"], &fullName) != nil {
		t.Fatal("repository decoder succeeded without a canonical full_name")
	}
	parts := strings.Split(fullName, "/")
	canonical := identity.Target()
	if len(parts) != 2 || canonical.Owner() != parts[0] || canonical.Repository() != parts[1] ||
		canonical.PRNumber() != requested.PRNumber() || !canonical.SameRepository(requested) ||
		identity.Visibility() != ports.VisibilityPublic || !identity.ConfirmedPublic() {
		t.Fatal("repository output does not match the explicit canonical public input")
	}
}

func assertPRObservationMatchesStructuredInput(t *testing.T, data []byte, requested domain.Target, observation ports.PRObservation) {
	t.Helper()
	fields := decodeStructuredObject(t, data)
	var number int32
	if json.Unmarshal(fields["number"], &number) != nil || number != requested.PRNumber() {
		t.Fatal("PR decoder succeeded with a number different from the requested PR")
	}
	var state string
	mergedRaw, mergedPresent := fields["merged"]
	merged, mergedValid := explicitStructuredJSONBool(mergedRaw)
	if json.Unmarshal(fields["state"], &state) != nil || !mergedPresent || !mergedValid {
		t.Fatal("PR decoder succeeded without explicit state and merged observations")
	}
	var expectedState ports.PRState
	switch {
	case state == "open" && !merged:
		expectedState = ports.PRStateOpen
	case state == "closed" && !merged:
		expectedState = ports.PRStateClosed
	case state == "closed" && merged:
		expectedState = ports.PRStateMerged
	default:
		t.Fatal("PR decoder succeeded with contradictory state observations")
	}
	base := decodeStructuredObject(t, fields["base"])
	repository := decodeStructuredObject(t, base["repo"])
	if privateRaw, present := repository["private"]; present {
		private, valid := explicitStructuredJSONBool(privateRaw)
		if !valid || private {
			t.Fatal("PR decoder succeeded with a malformed or nonpublic base privacy observation")
		}
	}
	if visibilityRaw, present := repository["visibility"]; present {
		var visibility string
		if json.Unmarshal(visibilityRaw, &visibility) != nil || visibility != "public" {
			t.Fatal("PR decoder succeeded with a malformed or nonpublic base visibility observation")
		}
	}
	var fullName string
	if json.Unmarshal(repository["full_name"], &fullName) != nil {
		t.Fatal("PR decoder succeeded without a canonical base repository identity")
	}
	parts := strings.Split(fullName, "/")
	canonical := observation.Target()
	if len(parts) != 2 || canonical.Owner() != parts[0] || canonical.Repository() != parts[1] ||
		canonical.PRNumber() != number || !canonical.SameRepository(requested) || observation.State() != expectedState {
		t.Fatal("PR output does not match the explicit canonical identity and state inputs")
	}
	head := decodeStructuredObject(t, fields["head"])
	var inputSHA string
	if json.Unmarshal(head["sha"], &inputSHA) != nil {
		t.Fatal("PR decoder succeeded without an explicit head SHA")
	}
	validatedSHA, err := domain.ParseSHA(inputSHA)
	if err != nil || observation.HeadSHA().String() != validatedSHA.String() {
		t.Fatal("PR output head SHA differs from the validated explicit input SHA")
	}
	if !observation.Valid() {
		t.Fatal("PR decoder returned an invalid observation")
	}
}

func explicitStructuredJSONBool(raw json.RawMessage) (bool, bool) {
	switch string(bytes.Trim(raw, " \t\r\n")) {
	case "true":
		return true, true
	case "false":
		return false, true
	default:
		return false, false
	}
}

func decodeStructuredObject(t *testing.T, data []byte) map[string]json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		t.Fatal("successful decoder output could not be interpreted as a JSON object")
	}
	return fields
}
