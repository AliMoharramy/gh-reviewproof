package github

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const (
	maxIdentityJSONDepth  = 64
	maxIdentityJSONTokens = 100_000
)

var identityCriticalJSONKeys = [...]string{
	"private", "visibility", "full_name", "owner", "login", "name",
	"number", "state", "merged", "base", "repo", "head", "sha", "user",
}

type repositoryResponse struct {
	FullName   json.RawMessage `json:"full_name"`
	Name       json.RawMessage `json:"name"`
	Owner      json.RawMessage `json:"owner"`
	Private    json.RawMessage `json:"private"`
	Visibility json.RawMessage `json:"visibility"`
}

type repositoryOwnerResponse struct {
	Login json.RawMessage `json:"login"`
}

type pullRequestResponse struct {
	Number json.RawMessage `json:"number"`
	State  json.RawMessage `json:"state"`
	Merged json.RawMessage `json:"merged"`
	Base   json.RawMessage `json:"base"`
	Head   json.RawMessage `json:"head"`
	User   json.RawMessage `json:"user"`
}

type pullRequestBaseResponse struct {
	Repo json.RawMessage `json:"repo"`
}

type pullRequestHeadResponse struct {
	SHA json.RawMessage `json:"sha"`
}

func decodeRepositoryMetadata(data []byte, requested domain.Target) (ports.PublicRepositoryIdentity, error) {
	if !requested.Valid() {
		return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailureInvalidTarget)
	}
	if !validIdentityJSON(data) {
		return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailureInvalidResponse)
	}
	var response repositoryResponse
	if json.Unmarshal(data, &response) != nil {
		return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailureInvalidResponse)
	}

	private, present, valid := parseJSONBool(response.Private)
	if !present || !valid {
		return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailureUnknownVisibility)
	}
	if private {
		return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailurePrivateRepository)
	}
	if response.Visibility != nil {
		visibility, _, valid := parseJSONString(response.Visibility)
		if !valid {
			return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailureUnknownVisibility)
		}
		switch visibility {
		case "public":
		case "private", "internal":
			return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailurePrivateRepository)
		default:
			return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailureUnknownVisibility)
		}
	}

	canonical, err := decodeRepositoryLocation(data, requested)
	if err != nil {
		return ports.PublicRepositoryIdentity{}, err
	}
	identity, err := ports.NewPublicRepositoryIdentity(canonical)
	if err != nil {
		return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailureRepositoryIdentity)
	}
	return identity, nil
}

func decodeRepositoryLocation(data []byte, requested domain.Target) (domain.Target, error) {
	var response repositoryResponse
	if !isJSONObject(data) || json.Unmarshal(data, &response) != nil {
		return domain.Target{}, ports.NewAcquisitionError(ports.FailureRepositoryIdentity)
	}
	fullName, present, valid := parseJSONString(response.FullName)
	if !present || !valid || strings.Count(fullName, "/") != 1 {
		return domain.Target{}, ports.NewAcquisitionError(ports.FailureRepositoryIdentity)
	}
	parts := strings.SplitN(fullName, "/", 2)
	canonical, err := domain.NewTarget(parts[0], parts[1], int64(requested.PRNumber()))
	if err != nil || !canonical.SameRepository(requested) {
		return domain.Target{}, ports.NewAcquisitionError(ports.FailureRepositoryIdentity)
	}
	if err := validateOptionalRepositoryName(response.Name, parts[1]); err != nil {
		return domain.Target{}, err
	}
	if err := validateOptionalRepositoryOwner(response.Owner, parts[0]); err != nil {
		return domain.Target{}, err
	}
	return canonical, nil
}

func validateOptionalRepositoryName(raw json.RawMessage, canonicalName string) error {
	if raw == nil {
		return nil
	}
	name, _, valid := parseJSONString(raw)
	if !valid || !strings.EqualFold(name, canonicalName) {
		return ports.NewAcquisitionError(ports.FailureRepositoryIdentity)
	}
	return nil
}

func validateOptionalRepositoryOwner(raw json.RawMessage, canonicalOwner string) error {
	if raw == nil {
		return nil
	}
	if !isJSONObject(raw) {
		return ports.NewAcquisitionError(ports.FailureRepositoryIdentity)
	}
	var owner repositoryOwnerResponse
	if json.Unmarshal(raw, &owner) != nil {
		return ports.NewAcquisitionError(ports.FailureRepositoryIdentity)
	}
	if owner.Login == nil {
		return nil
	}
	login, _, valid := parseJSONString(owner.Login)
	if !valid || !strings.EqualFold(login, canonicalOwner) {
		return ports.NewAcquisitionError(ports.FailureRepositoryIdentity)
	}
	return nil
}

func decodePRResponse(data []byte, expected domain.Target, observe func() time.Time) (ports.PRObservation, error) {
	if !expected.Valid() {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureInvalidTarget)
	}
	if !validIdentityJSON(data) {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureInvalidResponse)
	}
	var response pullRequestResponse
	if json.Unmarshal(data, &response) != nil {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureInvalidResponse)
	}

	number, present, valid := parseJSONPositiveInt32(response.Number)
	if !present || !valid || number != expected.PRNumber() {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	stateValue, present, valid := parseJSONString(response.State)
	if !present || !valid {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	merged, present, valid := parseJSONBool(response.Merged)
	if !present || !valid {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	state, valid := normalizePRState(stateValue, merged)
	if !valid {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}

	baseTarget, err := decodePRBaseRepository(response.Base, expected)
	if err != nil {
		if kind, ok := ports.FailureKindOf(err); ok && kind == ports.FailureRepositoryIdentity {
			return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
		}
		return ports.PRObservation{}, err
	}
	headSHA, err := decodePRHeadSHA(response.Head)
	if err != nil {
		return ports.PRObservation{}, err
	}
	author := decodeOptionalAuthor(response.User)
	if observe == nil {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureSource)
	}
	observation, err := ports.NewPRObservation(baseTarget, state, author, headSHA, observe())
	if err != nil {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureSource)
	}
	return observation, nil
}

func decodePRBaseRepository(raw json.RawMessage, expected domain.Target) (domain.Target, error) {
	if !isJSONObject(raw) {
		return domain.Target{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	var base pullRequestBaseResponse
	if json.Unmarshal(raw, &base) != nil || !isJSONObject(base.Repo) {
		return domain.Target{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	return decodeRepositoryLocation(base.Repo, expected)
}

func decodePRHeadSHA(raw json.RawMessage) (domain.SHA, error) {
	if !isJSONObject(raw) {
		return domain.SHA{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	var head pullRequestHeadResponse
	if json.Unmarshal(raw, &head) != nil {
		return domain.SHA{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	value, present, valid := parseJSONString(head.SHA)
	if !present || !valid {
		return domain.SHA{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	sha, err := domain.ParseSHA(value)
	if err != nil {
		return domain.SHA{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	return sha, nil
}

func decodeOptionalAuthor(raw json.RawMessage) ports.AuthorLogin {
	if !isJSONObject(raw) {
		return ports.UnknownAuthorLogin()
	}
	var user repositoryOwnerResponse
	if json.Unmarshal(raw, &user) != nil || user.Login == nil {
		return ports.UnknownAuthorLogin()
	}
	value, _, valid := parseJSONString(user.Login)
	if !valid {
		return ports.UnknownAuthorLogin()
	}
	author, err := ports.NewAuthorLogin(value)
	if err != nil {
		return ports.UnknownAuthorLogin()
	}
	return author
}

func normalizePRState(state string, merged bool) (ports.PRState, bool) {
	switch state {
	case "open":
		if merged {
			return "", false
		}
		return ports.PRStateOpen, true
	case "closed":
		if merged {
			return ports.PRStateMerged, true
		}
		return ports.PRStateClosed, true
	default:
		return "", false
	}
}

func parseJSONString(raw json.RawMessage) (value string, present bool, valid bool) {
	if raw == nil {
		return "", false, false
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return "", true, false
	}
	if len(trimmed) == 0 || trimmed[0] != '"' || json.Unmarshal(trimmed, &value) != nil || !utf8.ValidString(value) {
		return "", true, false
	}
	return value, true, true
}

func parseJSONBool(raw json.RawMessage) (value bool, present bool, valid bool) {
	if raw == nil {
		return false, false, false
	}
	switch string(bytes.TrimSpace(raw)) {
	case "true":
		return true, true, true
	case "false":
		return false, true, true
	default:
		return false, true, false
	}
}

func parseJSONPositiveInt32(raw json.RawMessage) (value int32, present bool, valid bool) {
	if raw == nil {
		return 0, false, false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] < '0' || trimmed[0] > '9' {
		return 0, true, false
	}
	parsed, err := strconv.ParseInt(string(trimmed), 10, 32)
	if err != nil || parsed < 1 {
		return 0, true, false
	}
	return int32(parsed), true, true
}

func isJSONObject(data []byte) bool {
	trimmed := bytes.TrimSpace(data)
	return len(trimmed) > 0 && trimmed[0] == '{'
}

// validIdentityJSON checks one bounded object, rejects ambiguous duplicates
// of consumed fields after JSON escape decoding, and caps nesting and token
// work before DTO decoding.
func validIdentityJSON(data []byte) bool {
	if len(data) == 0 || !utf8.Valid(data) || !isJSONObject(data) {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	tokenCount := 0
	token, err := nextJSONToken(decoder, &tokenCount)
	if err != nil || token != json.Delim('{') {
		return false
	}
	if !scanIdentityObject(decoder, 1, &tokenCount) {
		return false
	}
	if _, err := decoder.Token(); err != io.EOF {
		return false
	}
	return true
}

func scanIdentityObject(decoder *json.Decoder, depth int, tokenCount *int) bool {
	if depth > maxIdentityJSONDepth {
		return false
	}
	var seen uint64
	for decoder.More() {
		token, err := nextJSONToken(decoder, tokenCount)
		if err != nil {
			return false
		}
		key, ok := token.(string)
		if !ok {
			return false
		}
		if index, critical := identityCriticalKeyIndex(key); critical {
			bit := uint64(1) << index
			if seen&bit != 0 {
				return false
			}
			seen |= bit
		}
		if !scanIdentityValue(decoder, depth, tokenCount) {
			return false
		}
	}
	closing, err := nextJSONToken(decoder, tokenCount)
	return err == nil && closing == json.Delim('}')
}

func scanIdentityArray(decoder *json.Decoder, depth int, tokenCount *int) bool {
	if depth > maxIdentityJSONDepth {
		return false
	}
	for decoder.More() {
		if !scanIdentityValue(decoder, depth, tokenCount) {
			return false
		}
	}
	closing, err := nextJSONToken(decoder, tokenCount)
	return err == nil && closing == json.Delim(']')
}

func scanIdentityValue(decoder *json.Decoder, parentDepth int, tokenCount *int) bool {
	token, err := nextJSONToken(decoder, tokenCount)
	if err != nil {
		return false
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return true
	}
	switch delimiter {
	case '{':
		return scanIdentityObject(decoder, parentDepth+1, tokenCount)
	case '[':
		return scanIdentityArray(decoder, parentDepth+1, tokenCount)
	default:
		return false
	}
}

func nextJSONToken(decoder *json.Decoder, tokenCount *int) (json.Token, error) {
	(*tokenCount)++
	if *tokenCount > maxIdentityJSONTokens {
		return nil, io.ErrUnexpectedEOF
	}
	return decoder.Token()
}

func identityCriticalKeyIndex(key string) (int, bool) {
	for index, critical := range identityCriticalJSONKeys {
		if asciiEqualFold(key, critical) {
			return index, true
		}
	}
	return 0, false
}

func asciiEqualFold(first, second string) bool {
	if len(first) != len(second) {
		return false
	}
	for index := 0; index < len(first); index++ {
		left, right := first[index], second[index]
		if left >= 'A' && left <= 'Z' {
			left += 'a' - 'A'
		}
		if right >= 'A' && right <= 'Z' {
			right += 'a' - 'A'
		}
		if left != right {
			return false
		}
	}
	return true
}
