package ports

import (
	"sync"
	"testing"
)

func TestReviewCommentAdmissionCountsMonotonicallyToLimit(t *testing.T) {
	quota := NewReviewCommentAdmission()
	if quota == nil || quota.Admitted() != 0 || quota.Remaining() != MaximumReviewCommentObservations {
		t.Fatalf("fresh quota = %#v admitted=%d remaining=%d", quota, quota.Admitted(), quota.Remaining())
	}
	if result := quota.Admit(); result != ReviewCommentAdmissionAdmitted {
		t.Fatalf("first admission = %v, want admitted", result)
	}
	for index := uint64(1); index < MaximumReviewCommentObservations; index++ {
		if result := quota.Admit(); result != ReviewCommentAdmissionAdmitted {
			t.Fatalf("admission %d = %v, want admitted", index+1, result)
		}
	}
	if quota.Admitted() != MaximumReviewCommentObservations || quota.Remaining() != 0 {
		t.Fatalf("full quota admitted=%d remaining=%d", quota.Admitted(), quota.Remaining())
	}
	for index := 0; index < 3; index++ {
		if result := quota.Admit(); result != ReviewCommentAdmissionRefused {
			t.Fatalf("refusal %d = %v, want refused", index, result)
		}
	}
	if quota.Admitted() != MaximumReviewCommentObservations || quota.Remaining() != 0 {
		t.Fatalf("refusal changed quota admitted=%d remaining=%d", quota.Admitted(), quota.Remaining())
	}
}

func TestReviewCommentAdmissionConcurrentConsumersCannotOverAdmit(t *testing.T) {
	quota := NewReviewCommentAdmission()
	const workers = 64
	const attemptsPerWorker = 64
	var wait sync.WaitGroup
	var mu sync.Mutex
	accepted := uint64(0)
	wait.Add(workers)
	for range workers {
		go func() {
			defer wait.Done()
			local := uint64(0)
			for range attemptsPerWorker {
				if quota.Admit() == ReviewCommentAdmissionAdmitted {
					local++
				}
			}
			mu.Lock()
			accepted += local
			mu.Unlock()
		}()
	}
	wait.Wait()
	if accepted != MaximumReviewCommentObservations || quota.Admitted() != accepted || quota.Remaining() != 0 {
		t.Fatalf("accepted=%d counter=%d remaining=%d, want exactly %d", accepted, quota.Admitted(), quota.Remaining(), MaximumReviewCommentObservations)
	}
}

func TestReviewCommentAdmissionsAreIndependentPerInvocation(t *testing.T) {
	first := NewReviewCommentAdmission()
	second := NewReviewCommentAdmission()
	if first == second {
		t.Fatal("separate constructor calls reused one quota")
	}
	if first.Admit() != ReviewCommentAdmissionAdmitted || first.Admitted() != 1 || second.Admitted() != 0 {
		t.Fatalf("quota state leaked across instances: first=%d second=%d", first.Admitted(), second.Admitted())
	}
}
