package github

import (
	"strings"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func FuzzDecodeRepositoryMetadata(f *testing.F) {
	for _, seed := range []string{
		identityTestRepositoryBody,
		`{"full_name":"Owner/Repo_Name","private":false}`,
		`{"full_name":"Owner/Repo_Name","visibility":"public"}`,
		`{"full_name":"Owner/Repo_Name","private":false,"visibility":"private"}`,
		`{"full_name":"Owner/Repo_Name","private":false,"private":true}`,
		`[]`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > int(maxResponsePayloadBytes) {
			return
		}
		target := identityTestTarget(t)
		identity, err := decodeRepositoryMetadata(data, target)
		if err == nil {
			if !identity.Valid() || !identity.ConfirmedPublic() || !identity.Target().SameRepository(target) {
				t.Fatalf("decoder accepted an invalid or non-public identity: %#v", identity)
			}
			return
		}
		if len(data) > 0 && strings.Contains(err.Error(), string(data)) {
			t.Fatal("safe error included upstream JSON")
		}
	})
}

func FuzzDecodePRResponse(f *testing.F) {
	for _, seed := range []string{
		identityTestPRBody,
		`{"number":42,"state":"open","merged":true}`,
		`{"number":42,"state":"closed","merged":true,"base":{"repo":{"full_name":"Other/Repo_Name"}},"head":{"sha":"short"}}`,
		`{"number":42,"state":"closed","merged":false,"base":{"repo":{"full_name":"Owner/Repo_Name"}},"head":{"sha":"89abcdef0123456789abcdef0123456789abcdef"}}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > int(maxResponsePayloadBytes) {
			return
		}
		target := identityTestTarget(t)
		observedAt := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
		observation, err := decodePRResponse(data, target, func() time.Time { return observedAt })
		if err == nil {
			if !observation.Valid() || !observation.Target().SameRepository(target) || observation.Target().PRNumber() != target.PRNumber() {
				t.Fatalf("decoder accepted an invalid or mismatched PR observation: %#v", observation)
			}
			if !observation.HeadSHA().Valid() || !observation.State().Valid() {
				t.Fatal("decoder accepted an invalid head or state")
			}
			return
		}
		if len(data) > 0 && strings.Contains(err.Error(), string(data)) {
			t.Fatal("safe error included upstream JSON")
		}
	})
}

func TestIdentityDecoderRejectsInvalidUTF8ExcessiveNestingAndTokenWork(t *testing.T) {
	target := identityTestTarget(t)
	invalidUTF8 := []byte(`{"full_name":"Owner/Repo_Name","private":false,"extra":"`)
	invalidUTF8 = append(invalidUTF8, 0xff, '"', '}')
	deep := `{"full_name":"Owner/Repo_Name","private":false,"extra":` + strings.Repeat("[", maxIdentityJSONDepth) + `0` + strings.Repeat("]", maxIdentityJSONDepth) + `}`
	tokens := `{"full_name":"Owner/Repo_Name","private":false,"extra":[` + strings.Repeat("0,", maxIdentityJSONTokens) + `0]}`
	for name, body := range map[string][]byte{
		"invalid UTF-8": invalidUTF8,
		"nesting limit": []byte(deep),
		"token limit":   []byte(tokens),
	} {
		t.Run(name, func(t *testing.T) {
			identity, err := decodeRepositoryMetadata(body, target)
			if kind, ok := ports.FailureKindOf(err); !ok || kind != ports.FailureInvalidResponse || identity.Valid() {
				t.Fatalf("decoder identity=%#v failure=%q known=%t", identity, kind, ok)
			}
		})
	}
}
