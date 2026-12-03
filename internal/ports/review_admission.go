package ports

import "sync/atomic"

// MaximumReviewCommentObservations is the invocation-wide limit for raw REST
// and GraphQL review-comment observations admitted for semantic processing.
const MaximumReviewCommentObservations uint64 = 2_000

type ReviewCommentAdmissionResult uint8

const (
	ReviewCommentAdmissionRefused ReviewCommentAdmissionResult = iota
	ReviewCommentAdmissionAdmitted
)

// ReviewCommentAdmission is a monotonic, concurrency-safe invocation quota.
// Admission consumes one raw comment observation before normalization; it is
// independent of releasable retained-payload leases and has no refund method.
type ReviewCommentAdmission interface {
	Admit() ReviewCommentAdmissionResult
	Admitted() uint64
	Remaining() uint64
}

type reviewCommentAdmission struct {
	admitted atomic.Uint64
}

// NewReviewCommentAdmission creates the one 2,000-observation quota for an
// invocation. A caller owns the returned instance and must share it across
// both review-comment collection sources and every retry in that invocation.
func NewReviewCommentAdmission() ReviewCommentAdmission {
	return &reviewCommentAdmission{}
}

func (admission *reviewCommentAdmission) Admit() ReviewCommentAdmissionResult {
	if admission == nil {
		return ReviewCommentAdmissionRefused
	}
	for {
		current := admission.admitted.Load()
		if current >= MaximumReviewCommentObservations {
			return ReviewCommentAdmissionRefused
		}
		if admission.admitted.CompareAndSwap(current, current+1) {
			return ReviewCommentAdmissionAdmitted
		}
	}
}

func (admission *reviewCommentAdmission) Admitted() uint64 {
	if admission == nil {
		return 0
	}
	return admission.admitted.Load()
}

func (admission *reviewCommentAdmission) Remaining() uint64 {
	admitted := admission.Admitted()
	if admitted >= MaximumReviewCommentObservations {
		return 0
	}
	return MaximumReviewCommentObservations - admitted
}
