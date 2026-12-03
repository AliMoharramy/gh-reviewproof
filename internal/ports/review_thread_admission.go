package ports

import "sync/atomic"

// MaximumReviewThreadObservations is the invocation-wide limit for raw
// GraphQL thread observations admitted for semantic processing.
const MaximumReviewThreadObservations uint64 = 500

type ReviewThreadAdmissionResult uint8

const (
	ReviewThreadAdmissionRefused ReviewThreadAdmissionResult = iota
	ReviewThreadAdmissionAdmitted
)

// ReviewThreadAdmission is a monotonic, concurrency-safe invocation quota.
// Admission happens before normalization and has no refund operation.
type ReviewThreadAdmission interface {
	Admit() ReviewThreadAdmissionResult
	Admitted() uint64
	Remaining() uint64
}

type reviewThreadAdmission struct {
	admitted atomic.Uint64
}

// NewReviewThreadAdmission creates one independent 500-observation quota.
// The invocation owner must share it across attempts and collections.
func NewReviewThreadAdmission() ReviewThreadAdmission {
	return &reviewThreadAdmission{}
}

func (admission *reviewThreadAdmission) Admit() ReviewThreadAdmissionResult {
	if admission == nil {
		return ReviewThreadAdmissionRefused
	}
	for {
		current := admission.admitted.Load()
		if current >= MaximumReviewThreadObservations {
			return ReviewThreadAdmissionRefused
		}
		if admission.admitted.CompareAndSwap(current, current+1) {
			return ReviewThreadAdmissionAdmitted
		}
	}
}

func (admission *reviewThreadAdmission) Admitted() uint64 {
	if admission == nil {
		return 0
	}
	return admission.admitted.Load()
}

func (admission *reviewThreadAdmission) Remaining() uint64 {
	admitted := admission.Admitted()
	if admitted >= MaximumReviewThreadObservations {
		return 0
	}
	return MaximumReviewThreadObservations - admitted
}
