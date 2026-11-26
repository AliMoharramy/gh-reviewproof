package domain

// BoolObservation preserves unknown separately from known false. Its zero
// value is unknown.
type BoolObservation struct {
	known bool
	value bool
}

func UnknownBool() BoolObservation {
	return BoolObservation{}
}

func KnownBool(value bool) BoolObservation {
	return BoolObservation{known: true, value: value}
}

// Value returns the observed value and whether it is known.
func (o BoolObservation) Value() (value bool, known bool) {
	return o.value, o.known
}

func (o BoolObservation) Known() bool {
	return o.known
}

// PlatformState contains independent nullable observations from the review
// platform. Its zero value leaves every observation unknown.
type PlatformState struct {
	Resolved            BoolObservation
	Outdated            BoolObservation
	AuthorReplyObserved BoolObservation
}

// CoverageState describes how much of an observation is supported. Unknown is
// the zero value and therefore the safe default.
type CoverageState uint8

const (
	CoverageUnknown CoverageState = iota
	CoveragePartial
	CoverageComplete
)

func (c CoverageState) String() string {
	switch c {
	case CoverageComplete:
		return "complete"
	case CoveragePartial:
		return "partial"
	case CoverageUnknown:
		return "unknown"
	default:
		return ""
	}
}

func (c CoverageState) Valid() bool {
	return c == CoverageUnknown || c == CoveragePartial || c == CoverageComplete
}
