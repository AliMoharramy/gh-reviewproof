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

type identityJSONObjectKind uint8

const (
	identityJSONObjectUnknown identityJSONObjectKind = iota
	identityJSONObjectRepository
	identityJSONObjectOwner
	identityJSONObjectPullRequest
	identityJSONObjectPullRequestBase
	identityJSONObjectBaseRepository
	identityJSONObjectPullRequestHead
)

type identityJSONIssue uint8

const (
	identityJSONValid identityJSONIssue = iota
	identityJSONInvalid
	identityJSONAmbiguousBasePrivacy
)

type identityJSONField struct {
	name  string
	child identityJSONObjectKind
}

var (
	identityRepositoryJSONFields = [...]identityJSONField{
		{name: "full_name"}, {name: "name"}, {name: "owner", child: identityJSONObjectOwner},
		{name: "private"}, {name: "visibility"},
	}
	identityOwnerJSONFields       = [...]identityJSONField{{name: "login"}}
	identityPullRequestJSONFields = [...]identityJSONField{
		{name: "number"}, {name: "state"}, {name: "merged"},
		{name: "base", child: identityJSONObjectPullRequestBase},
		{name: "head", child: identityJSONObjectPullRequestHead},
		{name: "user", child: identityJSONObjectOwner},
	}
	identityPullRequestBaseJSONFields = [...]identityJSONField{{name: "repo", child: identityJSONObjectBaseRepository}}
	identityPullRequestHeadJSONFields = [...]identityJSONField{{name: "sha"}}
)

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
	if validIdentityJSON(data, identityJSONObjectRepository) != identityJSONValid {
		return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailureInvalidResponse)
	}
	var response repositoryResponse
	if json.Unmarshal(data, &response) != nil {
		return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailureInvalidResponse)
	}

	if err := validateObservedRepositoryPrivacy(response.Private, response.Visibility, true); err != nil {
		return ports.PublicRepositoryIdentity{}, err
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

// validateObservedRepositoryPrivacy applies the public gate to the initial
// repository read and treats any privacy values on nested base repositories
// as corroborating evidence. Nested privacy fields may both be absent, but
// every explicitly supplied value must be well-formed and public.
func validateObservedRepositoryPrivacy(privateRaw, visibilityRaw json.RawMessage, requirePrivateObservation bool) error {
	if privateRaw == nil {
		if requirePrivateObservation {
			return ports.NewAcquisitionError(ports.FailureUnknownVisibility)
		}
	} else {
		private, _, valid := parseJSONBool(privateRaw)
		if !valid {
			return ports.NewAcquisitionError(ports.FailureUnknownVisibility)
		}
		if private {
			return ports.NewAcquisitionError(ports.FailurePrivateRepository)
		}
	}
	if visibilityRaw == nil {
		return nil
	}
	visibility, _, valid := parseJSONString(visibilityRaw)
	if !valid {
		return ports.NewAcquisitionError(ports.FailureUnknownVisibility)
	}
	switch visibility {
	case "public":
		return nil
	case "private", "internal":
		return ports.NewAcquisitionError(ports.FailurePrivateRepository)
	default:
		return ports.NewAcquisitionError(ports.FailureUnknownVisibility)
	}
}

// decodePRResponse gives structurally available base privacy observations
// precedence over unrelated PR identity checks. Malformed JSON is not salvaged;
// ambiguity in the consumed base privacy fields is classified as unknown.
func decodePRResponse(data []byte, expected domain.Target, observe func() time.Time) (ports.PRObservation, error) {
	if !expected.Valid() {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureInvalidTarget)
	}
	jsonIssue := validIdentityJSON(data, identityJSONObjectPullRequest)
	if jsonIssue == identityJSONInvalid {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureInvalidResponse)
	}
	var response pullRequestResponse
	if json.Unmarshal(data, &response) != nil {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureInvalidResponse)
	}
	if jsonIssue == identityJSONAmbiguousBasePrivacy {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureUnknownVisibility)
	}
	if err := validatePRBasePrivacy(response.Base); err != nil {
		return ports.PRObservation{}, err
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

func validatePRBasePrivacy(raw json.RawMessage) error {
	if !isJSONObject(raw) {
		return nil
	}
	var base pullRequestBaseResponse
	if json.Unmarshal(raw, &base) != nil || !isJSONObject(base.Repo) {
		return nil
	}
	var repository repositoryResponse
	if json.Unmarshal(base.Repo, &repository) != nil {
		return nil
	}
	return validateObservedRepositoryPrivacy(repository.Private, repository.Visibility, false)
}

func decodePRBaseRepository(raw json.RawMessage, expected domain.Target) (domain.Target, error) {
	if !isJSONObject(raw) {
		return domain.Target{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	var base pullRequestBaseResponse
	if json.Unmarshal(raw, &base) != nil || !isJSONObject(base.Repo) {
		return domain.Target{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	var repository repositoryResponse
	if json.Unmarshal(base.Repo, &repository) != nil {
		return domain.Target{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	if err := validateObservedRepositoryPrivacy(repository.Private, repository.Visibility, false); err != nil {
		return domain.Target{}, err
	}
	canonical, err := decodeRepositoryLocation(base.Repo, expected)
	if err != nil {
		return domain.Target{}, err
	}
	return canonical, nil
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
func validIdentityJSON(data []byte, rootKind identityJSONObjectKind) identityJSONIssue {
	if len(data) == 0 || !utf8.Valid(data) || !isJSONObject(data) {
		return identityJSONInvalid
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	tokenCount := 0
	token, err := nextJSONToken(decoder, &tokenCount)
	if err != nil || token != json.Delim('{') {
		return identityJSONInvalid
	}
	var issue identityJSONIssue
	if !scanIdentityObject(decoder, 1, &tokenCount, rootKind, &issue) {
		return identityJSONInvalid
	}
	if _, err := decoder.Token(); err != io.EOF {
		return identityJSONInvalid
	}
	return issue
}

func scanIdentityObject(decoder *json.Decoder, depth int, tokenCount *int, objectKind identityJSONObjectKind, issue *identityJSONIssue) bool {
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
		childKind := identityJSONObjectUnknown
		if index, field, critical := identityCriticalKeyIndex(objectKind, key); critical {
			// encoding/json matches struct field names using Unicode-aware
			// case folding. Require the exact canonical spelling in consumed
			// objects so an alias cannot overwrite a DTO field. Unrelated objects
			// remain forward-compatible and are still bounded while scanning.
			bit := uint64(1) << index
			if key != field.name || seen&bit != 0 {
				detected := identityJSONInvalid
				if objectKind == identityJSONObjectBaseRepository && (field.name == "private" || field.name == "visibility") {
					detected = identityJSONAmbiguousBasePrivacy
				}
				recordIdentityJSONIssue(issue, detected)
			}
			seen |= bit
			childKind = field.child
		}
		if !scanIdentityValue(decoder, depth, tokenCount, childKind, issue) {
			return false
		}
	}
	closing, err := nextJSONToken(decoder, tokenCount)
	return err == nil && closing == json.Delim('}')
}

func scanIdentityArray(decoder *json.Decoder, depth int, tokenCount *int, issue *identityJSONIssue) bool {
	if depth > maxIdentityJSONDepth {
		return false
	}
	for decoder.More() {
		if !scanIdentityValue(decoder, depth, tokenCount, identityJSONObjectUnknown, issue) {
			return false
		}
	}
	closing, err := nextJSONToken(decoder, tokenCount)
	return err == nil && closing == json.Delim(']')
}

func scanIdentityValue(decoder *json.Decoder, parentDepth int, tokenCount *int, childKind identityJSONObjectKind, issue *identityJSONIssue) bool {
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
		return scanIdentityObject(decoder, parentDepth+1, tokenCount, childKind, issue)
	case '[':
		return scanIdentityArray(decoder, parentDepth+1, tokenCount, issue)
	default:
		return false
	}
}

func recordIdentityJSONIssue(current *identityJSONIssue, detected identityJSONIssue) {
	// Syntactically invalid or unbounded JSON is rejected by the scanner before
	// this result is returned. Within a valid bounded document, an ambiguous
	// privacy observation stays fatal even if another consumed identity key is
	// also aliased or duplicated.
	if detected == identityJSONAmbiguousBasePrivacy || *current == identityJSONValid {
		*current = detected
	}
}

func nextJSONToken(decoder *json.Decoder, tokenCount *int) (json.Token, error) {
	(*tokenCount)++
	if *tokenCount > maxIdentityJSONTokens {
		return nil, io.ErrUnexpectedEOF
	}
	return decoder.Token()
}

func identityCriticalKeyIndex(objectKind identityJSONObjectKind, key string) (int, identityJSONField, bool) {
	fields := identityJSONFields(objectKind)
	for index, field := range fields {
		if strings.EqualFold(key, field.name) {
			return index, field, true
		}
	}
	return 0, identityJSONField{}, false
}

func identityJSONFields(objectKind identityJSONObjectKind) []identityJSONField {
	switch objectKind {
	case identityJSONObjectRepository:
		return identityRepositoryJSONFields[:]
	case identityJSONObjectOwner:
		return identityOwnerJSONFields[:]
	case identityJSONObjectPullRequest:
		return identityPullRequestJSONFields[:]
	case identityJSONObjectPullRequestBase:
		return identityPullRequestBaseJSONFields[:]
	case identityJSONObjectBaseRepository:
		return identityRepositoryJSONFields[:]
	case identityJSONObjectPullRequestHead:
		return identityPullRequestHeadJSONFields[:]
	default:
		return nil
	}
}
