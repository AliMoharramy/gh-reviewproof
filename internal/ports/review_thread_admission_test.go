package ports

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestReviewThreadAdmissionIsMonotonicAndIndependent(t *testing.T) {
	threadQuota := NewReviewThreadAdmission()
	commentQuota := NewReviewCommentAdmission()
	if threadQuota.Admitted() != 0 || threadQuota.Remaining() != MaximumReviewThreadObservations {
		t.Fatalf("fresh thread quota admitted=%d remaining=%d", threadQuota.Admitted(), threadQuota.Remaining())
	}
	for index := uint64(0); index < MaximumReviewThreadObservations; index++ {
		if threadQuota.Admit() != ReviewThreadAdmissionAdmitted {
			t.Fatalf("thread observation %d was refused early", index+1)
		}
	}
	if threadQuota.Admitted() != MaximumReviewThreadObservations || threadQuota.Remaining() != 0 {
		t.Fatalf("thread quota at limit admitted=%d remaining=%d", threadQuota.Admitted(), threadQuota.Remaining())
	}
	for range 3 {
		if threadQuota.Admit() != ReviewThreadAdmissionRefused {
			t.Fatal("thread quota admitted beyond its limit")
		}
	}
	if threadQuota.Admitted() != MaximumReviewThreadObservations || commentQuota.Admitted() != 0 {
		t.Fatalf("refusal changed a counter: threads=%d comments=%d", threadQuota.Admitted(), commentQuota.Admitted())
	}
	if commentQuota.Admit() != ReviewCommentAdmissionAdmitted || commentQuota.Admitted() != 1 ||
		threadQuota.Admitted() != MaximumReviewThreadObservations {
		t.Fatal("thread and comment quotas were coupled")
	}
	newInvocationQuota := NewReviewThreadAdmission()
	if newInvocationQuota == threadQuota || newInvocationQuota.Admitted() != 0 ||
		newInvocationQuota.Remaining() != MaximumReviewThreadObservations {
		t.Fatal("independent invocation did not receive fresh thread capacity")
	}
}

func TestReviewThreadAdmissionIsAtomicUnderConcurrency(t *testing.T) {
	quota := NewReviewThreadAdmission()
	var admitted atomic.Uint64
	var workers sync.WaitGroup
	for range 1_000 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			if quota.Admit() == ReviewThreadAdmissionAdmitted {
				admitted.Add(1)
			}
		}()
	}
	workers.Wait()
	if admitted.Load() != MaximumReviewThreadObservations || quota.Admitted() != MaximumReviewThreadObservations ||
		quota.Remaining() != 0 || quota.Admit() != ReviewThreadAdmissionRefused ||
		quota.Admitted() != MaximumReviewThreadObservations {
		t.Fatalf("concurrent admission admitted=%d total=%d remaining=%d", admitted.Load(), quota.Admitted(), quota.Remaining())
	}
}
