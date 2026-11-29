package domain

import (
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

// ObservationState preserves upstream absence and failure independently from
// an ordinary Go zero value. ObservationUnknown is the safe zero value.
type ObservationState uint8

const (
	ObservationUnknown ObservationState = iota
	ObservationMissing
	ObservationNull
	ObservationValid
	ObservationInvalid
	ObservationLimited
	ObservationErrorAffected
	ObservationUnsupported
	ObservationConflicted
)

func (state ObservationState) String() string {
	switch state {
	case ObservationUnknown:
		return "unknown"
	case ObservationMissing:
		return "missing"
	case ObservationNull:
		return "null"
	case ObservationValid:
		return "valid"
	case ObservationInvalid:
		return "invalid"
	case ObservationLimited:
		return "limited"
	case ObservationErrorAffected:
		return "error_affected"
	case ObservationUnsupported:
		return "unsupported"
	case ObservationConflicted:
		return "conflicted"
	default:
		return ""
	}
}

// Observation carries a typed value only when its state says the value is
// trustworthy. A nonvalid state is never converted into a zero-value fact.
type Observation[T any] struct {
	State ObservationState
	Value T
}

func UnknownObservation[T any]() Observation[T] { return Observation[T]{State: ObservationUnknown} }
func MissingObservation[T any]() Observation[T] { return Observation[T]{State: ObservationMissing} }
func NullObservation[T any]() Observation[T]    { return Observation[T]{State: ObservationNull} }
func KnownObservation[T any](value T) Observation[T] {
	return Observation[T]{State: ObservationValid, Value: value}
}
func InvalidObservation[T any]() Observation[T] { return Observation[T]{State: ObservationInvalid} }
func LimitedObservation[T any]() Observation[T] { return Observation[T]{State: ObservationLimited} }
func ErrorAffectedObservation[T any]() Observation[T] {
	return Observation[T]{State: ObservationErrorAffected}
}
func UnsupportedObservation[T any]() Observation[T] {
	return Observation[T]{State: ObservationUnsupported}
}
func ConflictedObservation[T any]() Observation[T] {
	return Observation[T]{State: ObservationConflicted}
}
func (observation Observation[T]) Known() bool { return observation.State == ObservationValid }
func (observation Observation[T]) ValueIfKnown() (T, bool) {
	return observation.Value, observation.Known()
}
func (observation Observation[T]) ValueIfKnownOrZero() T { return observation.Value }
func (Observation[T]) String() string                    { return "Observation(<redacted>)" }
func (Observation[T]) GoString() string                  { return "Observation(<redacted>)" }
func (Observation[T]) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "Observation(<redacted>)")
}

// AnchorObservation is one normalized source's original review location.
// Missing, null, invalid, unsupported and conflicted fields remain distinct.
type AnchorObservation struct {
	OriginalCommit    Observation[SHA]
	CommentCommit     Observation[SHA]
	Path              Observation[RepoPath]
	Side              Observation[Side]
	StartSide         Observation[Side]
	Subject           Observation[SubjectType]
	OriginalLine      Observation[int64]
	OriginalStartLine Observation[int64]
	Range             Observation[LineRange]
}

// HunkConsistency records only bounded corroboration of a comment's original
// range. It is not patch verification or evidence about file contents.
type HunkConsistency uint8

const (
	HunkUnavailable HunkConsistency = iota
	HunkAmbiguous
	HunkSupportsAnchor
	HunkContradictsAnchor
)

// ReconciledAnchor retains each source observation as well as their
// conservative field-by-field result. Structural eligibility is false unless
// identity and provenance were independently established.
type ReconciledAnchor struct {
	REST                 AnchorObservation
	GraphQL              AnchorObservation
	OriginalCommit       Observation[SHA]
	CommentCommit        Observation[SHA]
	Path                 Observation[RepoPath]
	Side                 Observation[Side]
	StartSide            Observation[Side]
	Subject              Observation[SubjectType]
	OriginalLine         Observation[int64]
	OriginalStartLine    Observation[int64]
	Range                Observation[LineRange]
	Hunk                 HunkConsistency
	StructuralEligible   bool
	ProvenanceConsistent bool
	IdentityTrusted      bool
	Limitations          []Reason
}

// ReconcileAnchor trusts only overlapping valid facts. A missing source value
// does not conflict with a valid value from the other source. Exact unequal
// values and explicit source conflicts remain conflicted. currentHead is
// intentionally unused: C10 never substitutes it for the original commit.
func ReconcileAnchor(rest, graphql AnchorObservation, hunk Observation[string], currentHead SHA,
	provenanceConsistent, identityTrusted bool) ReconciledAnchor {
	_ = currentHead
	result := ReconciledAnchor{
		REST:                 rest,
		GraphQL:              graphql,
		ProvenanceConsistent: provenanceConsistent,
		IdentityTrusted:      identityTrusted,
		OriginalCommit:       mergeObservation(rest.OriginalCommit, graphql.OriginalCommit),
		CommentCommit:        mergeObservation(rest.CommentCommit, graphql.CommentCommit),
		Path:                 mergeObservation(rest.Path, graphql.Path),
		Side:                 mergeObservation(rest.Side, graphql.Side),
		StartSide:            mergeStartSideObservation(rest.StartSide, graphql.StartSide),
		Subject:              mergeObservation(rest.Subject, graphql.Subject),
		OriginalLine:         mergeObservation(rest.OriginalLine, graphql.OriginalLine),
		OriginalStartLine:    mergeObservation(rest.OriginalStartLine, graphql.OriginalStartLine),
		Range:                mergeObservation(rest.Range, graphql.Range),
	}

	if result.StartSide.State == ObservationMissing || result.StartSide.State == ObservationNull ||
		result.StartSide.State == ObservationUnknown {
		if result.Side.Known() && result.Side.Value == SideRight && result.Subject.Known() &&
			result.Subject.Value == SubjectLine && result.Range.Known() && result.Range.Value.Valid() &&
			result.Range.Value.Start == result.Range.Value.End {
			result.StartSide = KnownObservation(SideRight)
		}
	}

	if hunk.State == ObservationValid && result.Range.Known() {
		result.Hunk = CorroborateAnchorRange(result.Range.Value, result.Side.Value, hunk.Value)
	} else if hunk.State == ObservationInvalid || hunk.State == ObservationLimited ||
		hunk.State == ObservationUnsupported || hunk.State == ObservationErrorAffected ||
		hunk.State == ObservationConflicted {
		result.Hunk = HunkAmbiguous
	}
	if result.Hunk == HunkContradictsAnchor {
		result.Range = ConflictedObservation[LineRange]()
		result.addLimitation(ReasonIdentityConflict)
	}
	if !sourceAnchorCoherent(rest) || !sourceAnchorCoherent(graphql) || !anchorCoordinatesCoherent(result.OriginalLine, result.OriginalStartLine, result.Range, result.Subject) {
		result.OriginalLine = ConflictedObservation[int64]()
		result.OriginalStartLine = ConflictedObservation[int64]()
		result.Range = ConflictedObservation[LineRange]()
	}

	for _, field := range []ObservationState{
		result.OriginalCommit.State, result.CommentCommit.State, result.Path.State,
		result.Side.State, result.StartSide.State, result.Subject.State, result.Range.State,
		result.OriginalLine.State, result.OriginalStartLine.State,
	} {
		switch field {
		case ObservationConflicted:
			result.addLimitation(ReasonIdentityConflict)
		case ObservationInvalid, ObservationErrorAffected:
			result.addLimitation(ReasonInvalidResponse)
		}
	}
	if !provenanceConsistent {
		result.addLimitation(ReasonInvalidResponse)
	}
	if !identityTrusted {
		result.addLimitation(ReasonIdentityConflict)
	}

	anchor := Anchor{
		OriginalCommit: knownValue(result.OriginalCommit),
		CommentCommit:  knownValue(result.CommentCommit),
		Path:           knownValue(result.Path),
		Side:           knownValue(result.Side),
		StartSide:      knownValue(result.StartSide),
		Subject:        knownValue(result.Subject),
		OriginalRange:  knownValue(result.Range),
	}
	eligibility := EvaluateAnchorEligibility(anchor)
	for _, reason := range eligibility.Reasons {
		result.addLimitation(reason)
	}
	restAnchor := Anchor{
		OriginalCommit: knownValue(rest.OriginalCommit), Path: knownValue(rest.Path),
		Side: knownValue(rest.Side), StartSide: knownValue(rest.StartSide),
		Subject: knownValue(rest.Subject), OriginalRange: knownValue(rest.Range),
	}
	restAnchor = NormalizeKnownSingleLineRightAnchor(restAnchor)
	restSufficient := sourceAnchorCoherent(rest) && EvaluateAnchorEligibility(restAnchor).Eligible
	result.StructuralEligible = eligibility.Eligible && restSufficient && provenanceConsistent && identityTrusted &&
		result.Hunk != HunkContradictsAnchor
	return result
}

func (result *ReconciledAnchor) addLimitation(reason Reason) {
	if result == nil || !reason.Valid() {
		return
	}
	for _, existing := range result.Limitations {
		if existing == reason {
			return
		}
	}
	result.Limitations = append(result.Limitations, reason)
}

// mergeObservation keeps a valid fact when the other source merely lacks an
// observation. Unequal valid facts and explicit conflicts remain conflicted;
// null, invalid, limited, unsupported and error-affected states are not erased
// by a valid value from the other source. Source-specific states remain in
// ReconciledAnchor.REST and GraphQL for callers that need their provenance.
func mergeObservation[T comparable](left, right Observation[T]) Observation[T] {
	if left.State == ObservationConflicted || right.State == ObservationConflicted {
		return ConflictedObservation[T]()
	}
	if left.Known() && right.Known() {
		if left.Value != right.Value {
			return ConflictedObservation[T]()
		}
		return left
	}
	if left.Known() && (right.State == ObservationMissing || right.State == ObservationUnknown) {
		return left
	}
	if right.Known() && (left.State == ObservationMissing || left.State == ObservationUnknown) {
		return right
	}
	if observationPriority(right.State) > observationPriority(left.State) {
		return right
	}
	return left
}

// mergeStartSideObservation treats null, missing and unknown as absent
// corroboration when the other source provides an explicit side. In
// particular, an explicit LEFT side can never be erased and later normalized
// to RIGHT.
func mergeStartSideObservation(left, right Observation[Side]) Observation[Side] {
	if left.State == ObservationConflicted || right.State == ObservationConflicted {
		return ConflictedObservation[Side]()
	}
	if left.Known() && right.Known() {
		if left.Value != right.Value {
			return ConflictedObservation[Side]()
		}
		return left
	}
	if left.Known() && (right.State == ObservationNull || right.State == ObservationMissing || right.State == ObservationUnknown) {
		return left
	}
	if right.Known() && (left.State == ObservationNull || left.State == ObservationMissing || left.State == ObservationUnknown) {
		return right
	}
	if observationPriority(right.State) > observationPriority(left.State) {
		return right
	}
	return left
}

func sourceAnchorCoherent(observation AnchorObservation) bool {
	if observation.Subject.Known() && observation.Subject.Value == SubjectFile &&
		(observation.Range.Known() || observation.OriginalLine.Known() || observation.OriginalStartLine.Known()) {
		return false
	}
	return anchorCoordinatesCoherent(observation.OriginalLine, observation.OriginalStartLine, observation.Range, observation.Subject)
}

func anchorCoordinatesCoherent(line, start Observation[int64], normalized Observation[LineRange], subject Observation[SubjectType]) bool {
	if invalidCoordinateState(line.State) || invalidCoordinateState(start.State) || invalidCoordinateState(normalized.State) {
		return false
	}
	if !normalized.Known() {
		return true
	}
	if subject.Known() && subject.Value != SubjectLine {
		return false
	}
	if line.Known() && (line.Value <= 0 || int64(normalized.Value.End) != line.Value) {
		return false
	}
	if start.Known() && (start.Value <= 0 || int64(normalized.Value.Start) != start.Value) {
		return false
	}
	if start.State == ObservationNull || start.State == ObservationMissing {
		if line.Known() && normalized.Value.Start != normalized.Value.End {
			return false
		}
	}
	return true
}

func invalidCoordinateState(state ObservationState) bool {
	switch state {
	case ObservationInvalid, ObservationLimited, ObservationUnsupported, ObservationErrorAffected, ObservationConflicted:
		return true
	default:
		return false
	}
}

func observationPriority(state ObservationState) int {
	switch state {
	case ObservationConflicted:
		return 9
	case ObservationErrorAffected:
		return 8
	case ObservationLimited:
		return 7
	case ObservationInvalid:
		return 6
	case ObservationUnsupported:
		return 5
	case ObservationNull:
		return 4
	case ObservationMissing:
		return 3
	case ObservationUnknown:
		return 2
	case ObservationValid:
		return 1
	default:
		return 0
	}
}

func knownValue[T any](observation Observation[T]) T {
	if observation.Known() {
		return observation.Value
	}
	var zero T
	return zero
}

// CorroborateAnchorRange recognizes a complete single unified hunk. Any
// multiple, malformed, clipped or unsupported representation is ambiguous;
// only a complete hunk whose old range excludes the anchor is contradictory.
func CorroborateAnchorRange(anchor LineRange, side Side, hunk string) HunkConsistency {
	if !anchor.Valid() || side != SideRight && side != SideLeft || hunk == "" || !strings.HasPrefix(hunk, "@@ ") {
		return HunkAmbiguous
	}
	headerEnd := strings.IndexByte(hunk, '\n')
	if headerEnd < 0 {
		return HunkAmbiguous
	}
	header := hunk[:headerEnd]
	if !strings.HasPrefix(header, "@@ ") {
		return HunkAmbiguous
	}
	close := strings.Index(header[3:], " @@")
	if close < 0 {
		return HunkAmbiguous
	}
	ranges := header[3 : 3+close]
	separator := strings.Index(ranges, " +")
	if separator < 0 {
		return HunkAmbiguous
	}
	oldStart, oldCount, ok := parseUnifiedHunkRange(ranges[:separator])
	if !ok {
		return HunkAmbiguous
	}
	newStart, newCount, ok := parseUnifiedHunkRange(ranges[separator+1:])
	if !ok {
		return HunkAmbiguous
	}
	if oldCount > 0 && oldStart == 0 || newCount > 0 && newStart == 0 {
		return HunkAmbiguous
	}
	oldConsumed, newConsumed := int64(0), int64(0)
	for position := headerEnd + 1; position < len(hunk); {
		end := strings.IndexByte(hunk[position:], '\n')
		line := hunk[position:]
		if end >= 0 {
			line = hunk[position : position+end]
		}
		if strings.HasSuffix(line, "\r") {
			return HunkAmbiguous
		}
		if line == "" {
			return HunkAmbiguous
		}
		switch line[0] {
		case ' ':
			oldConsumed++
			newConsumed++
		case '-':
			oldConsumed++
		case '+':
			newConsumed++
		case '\\':
			if line != `\ No newline at end of file` || end >= 0 && position+end+1 != len(hunk) {
				return HunkAmbiguous
			}
		default:
			return HunkAmbiguous
		}
		if end < 0 {
			break
		}
		position += end + 1
	}
	if oldConsumed != oldCount || newConsumed != newCount {
		return HunkAmbiguous
	}
	selectedStart, selectedCount := oldStart, oldCount
	if side == SideRight {
		selectedStart, selectedCount = newStart, newCount
	}
	if selectedCount == 0 {
		return HunkContradictsAnchor
	}
	if selectedStart > math.MaxInt64-(selectedCount-1) {
		return HunkAmbiguous
	}
	selectedEnd := selectedStart + selectedCount - 1
	if int64(anchor.Start) < selectedStart || int64(anchor.End) > selectedEnd {
		return HunkContradictsAnchor
	}
	return HunkSupportsAnchor
}

func parseUnifiedHunkRange(value string) (start, count int64, ok bool) {
	if len(value) < 2 || value[0] != '-' && value[0] != '+' {
		return 0, 0, false
	}
	value = value[1:]
	startText, countText, hasCount := strings.Cut(value, ",")
	if !asciiDigits(startText) || hasCount && !asciiDigits(countText) {
		return 0, 0, false
	}
	parsedStart, err := strconv.ParseInt(startText, 10, 64)
	if err != nil || parsedStart < 0 {
		return 0, 0, false
	}
	parsedCount := int64(1)
	if hasCount {
		parsedCount, err = strconv.ParseInt(countText, 10, 64)
		if err != nil || parsedCount < 0 {
			return 0, 0, false
		}
	}
	if parsedCount > 0 && parsedStart > math.MaxInt64-(parsedCount-1) {
		return 0, 0, false
	}
	return parsedStart, parsedCount, true
}

func asciiDigits(value string) bool {
	if value == "" {
		return false
	}
	for index := 0; index < len(value); index++ {
		if value[index] < '0' || value[index] > '9' {
			return false
		}
	}
	return true
}

// ReplyCandidate describes one possibly relevant, already linked comment.
// LinkKnown=false keeps an ambiguous relationship from proving a negative.
type ReplyCandidate struct {
	LinkKnown       bool
	LinkedToRoot    bool
	IdentityTrusted bool
	Conflicted      bool
	AuthorMatches   Observation[bool]
	RootCreatedAt   Observation[time.Time]
	ReplyCreatedAt  Observation[time.Time]
}

// DecideAuthorReply returns true on one independently confirmed positive even
// when unrelated enumeration is partial. False requires complete, unambiguous
// enumeration, a known PR/root author and no unresolved candidate.
func DecideAuthorReply(prAuthorKnown, rootAuthorKnown, rootIdentityTrusted,
	relevantEnumerationComplete, relationshipsUnambiguous bool, candidates []ReplyCandidate) BoolObservation {
	if !prAuthorKnown || !rootIdentityTrusted {
		return UnknownBool()
	}
	for _, candidate := range candidates {
		if !candidate.LinkKnown || !candidate.LinkedToRoot || !candidate.IdentityTrusted || candidate.Conflicted ||
			!candidate.AuthorMatches.Known() || !candidate.AuthorMatches.Value ||
			!candidate.RootCreatedAt.Known() || !candidate.ReplyCreatedAt.Known() {
			continue
		}
		if candidate.ReplyCreatedAt.Value.After(candidate.RootCreatedAt.Value) {
			return KnownBool(true)
		}
	}
	if !rootAuthorKnown || !relevantEnumerationComplete || !relationshipsUnambiguous {
		return UnknownBool()
	}
	for _, candidate := range candidates {
		if !candidate.LinkKnown {
			return UnknownBool()
		}
		if !candidate.LinkedToRoot {
			continue
		}
		if !candidate.IdentityTrusted || candidate.Conflicted || !candidate.AuthorMatches.Known() ||
			!candidate.RootCreatedAt.Known() || !candidate.ReplyCreatedAt.Known() {
			return UnknownBool()
		}
		if candidate.AuthorMatches.Value && candidate.ReplyCreatedAt.Value.After(candidate.RootCreatedAt.Value) {
			return UnknownBool()
		}
	}
	return KnownBool(false)
}

// ValidDecimalIdentity accepts positive decimal IDs without converting them
// through a machine integer or floating point representation.
func ValidDecimalIdentity(value string) bool {
	if value == "" {
		return false
	}
	allZero := true
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
		if value[i] != '0' {
			allZero = false
		}
	}
	return !allZero
}

// CanonicalDecimalIdentity provides a map key for numeric corroboration while
// leaving the original exact decimal string available to the caller.
func CanonicalDecimalIdentity(value string) string {
	if !ValidDecimalIdentity(value) {
		return ""
	}
	first := 0
	for first < len(value)-1 && value[first] == '0' {
		first++
	}
	return value[first:]
}
