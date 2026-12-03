package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func TestInspectorSummaryPreservesNestedIssueThreadIdentity(t *testing.T) {
	identity := testIdentity(t, true)
	rest, threads := completeViews(identity)
	wantThreadID := domain.KnownObservation("THREAD_nested_failure")
	threads.issues = []ports.CollectionIssue{{
		Code:     "rate_limited",
		Impact:   ports.CollectionIssueRecordLimitation,
		Scope:    ports.CollectionIssueScopeNested,
		Count:    1,
		ThreadID: wantThreadID,
	}}
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) {
			return rest, nil
		}),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) {
			return threads, nil
		}),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			t.Fatal("comparison should not run without reconciled anchors")
			return nil, nil
		}),
		inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			t.Fatal("blob acquisition should not run without reconciled anchors")
			return nil, nil
		}),
		&inspectAdmission{limit: 32 << 20},
		&inspectBudget{deadline: time.Now().Add(time.Minute)},
	)
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	result := inspector.Inspect(context.Background(), identity.Target())
	defer result.Release()

	issues := result.CollectionSummary().Issues
	if len(issues) != 1 {
		t.Fatalf("collection issue count = %d, want 1", len(issues))
	}
	if got := issues[0].ThreadID; got != wantThreadID {
		t.Fatalf("collection issue thread identity = %#v, want %#v", got, wantThreadID)
	}
}

func TestResourceAdmissionDiagnosticScopesStayDistinct(t *testing.T) {
	result := &AttemptResult{mu: &sync.RWMutex{}, release: &attemptReleaseState{}}
	result.addGlobalResourceAdmissionDiagnostic(1)
	result.addRecordResourceAdmissionDiagnostic(2)

	diagnostics := result.Diagnostics()
	if len(diagnostics) != 2 {
		t.Fatalf("resource admission diagnostics = %#v, want distinct global and record scopes", diagnostics)
	}
	got := make(map[InspectDiagnosticScope]int64, len(diagnostics))
	for _, diagnostic := range diagnostics {
		if diagnostic.Code != InspectIssueResourceAdmission {
			t.Fatalf("unexpected diagnostic = %#v", diagnostic)
		}
		got[diagnostic.Scope] = diagnostic.Count
	}
	if got[InspectDiagnosticScopeGlobal] != 1 || got[InspectDiagnosticScopeRecord] != 2 {
		t.Fatalf("resource admission scopes = %#v, want global=1 record=2", got)
	}
}

func TestInspectorSummaryPreservesTypedCollectionFailuresWithoutIssueRows(t *testing.T) {
	identity := testIdentity(t, true)
	restErr := ports.NewReviewCollectionError(ports.CollectionFailureRateLimited, "", false)
	graphQLErr := ports.NewReviewCollectionError(ports.CollectionFailurePermissionDenied, "", false)
	dependencies := inspectTestDependencies(identity,
		inspectCommentsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewCommentsView, error) {
			return nil, restErr
		}),
		inspectThreadsSourceFunc(func(context.Context, ports.PRIdentity) (ports.ReviewThreadsView, error) {
			return nil, graphQLErr
		}),
		inspectComparisonSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.SHA) (ports.ComparisonView, error) {
			t.Fatal("comparison should not run without reconciled anchors")
			return nil, nil
		}),
		inspectBlobSourceFunc(func(context.Context, ports.PublicRepositoryIdentity, domain.SHA, domain.RepoPath) (ports.FileVersion, error) {
			t.Fatal("blob acquisition should not run without reconciled anchors")
			return nil, nil
		}),
		&inspectAdmission{limit: 32 << 20},
		&inspectBudget{deadline: time.Now().Add(time.Minute)},
	)
	inspector, err := NewInspector(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	result := inspector.Inspect(context.Background(), identity.Target())
	defer result.Release()

	summary := result.CollectionSummary()
	if !summary.RESTFailure.Known() || summary.RESTFailure.Value != ports.CollectionFailureRateLimited {
		t.Fatalf("REST failure = %#v, want rate limited", summary.RESTFailure)
	}
	if !summary.GraphQLFailure.Known() || summary.GraphQLFailure.Value != ports.CollectionFailurePermissionDenied {
		t.Fatalf("GraphQL failure = %#v, want permission denied", summary.GraphQLFailure)
	}
	if len(summary.Issues) != 0 {
		t.Fatalf("collection issue rows = %#v, want none", summary.Issues)
	}
}
