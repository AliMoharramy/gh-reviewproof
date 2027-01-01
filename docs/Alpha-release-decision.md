# Alpha release decision for ReviewProof

**Proposed on 2027-01-02. Decision pending. Publication blocked.** Reviewed source [28c3af5](https://github.com/AliMoharramy/gh-reviewproof/commit/28c3af5b9111416d62b61efea1d8a0bf812a5d55). [Option C](C21-PLAN-methodology-decision.md) remains in force. This document grants no authorization for collection, labeling, credential use, publication or changing acceptance criteria.

## Decision for the owner and independent reviewer

The current route requires C21 before formal C22. Retaining it avoids any methodology change. Resume only after the owner confirms the custodian, two independent assessments per case, a separate adjudicator, private storage and a credible route to the missing strata. Review existing whole-PR membership and exclusions before acquiring anything. In particular, account for file subjects, adjacent insertion, rename and independently proven removal. A file subject can exercise conservative abstention. It cannot count as a supported result merely because it fills a stratum.

The alternative below would permit a limited developer preview before independent accuracy results. Users would be exposed to a tool with unmeasured field accuracy. Approve only if the release notes, CLI documentation and release review clearly describe that risk. A reviewer must be able to reject this tradeoff. Continue the existing route if either decision is absent.

| Requirement | Proposed Alpha evidence | Required before Beta |
| --- | --- | --- |
| [AT-10b–e](ACCEPTANCE-TESTS.md) and [PRD §5](PRD.md) | Freeze a distinct set of at least 30 deterministic synthetic scenarios. Independently review expected facts before execution. Use the actual Go engine and report validators. Reject a wrong definitive, unbound record, invalid report, unresolved disagreement or all-unknown result. Publish only measured synthetic coverage with clear limits. | Complete C21 under the original protocol, including 30 controlled scenarios, 20 additional public PRs, 50 independently labeled supported roots, five repositories, three anchor types, all six classes and four change types. Preserve every exclusion and receipt. |
| AT-08d and independent metrics | Preserve the cold workload, report all failures and make no live latency claim. Defer the live series only if explicitly approved. | Five cold runs of 100 threads and at least 20 eligible live measurements, including failures, with independent review of coverage, latency and disagreement. |
| [G4](QUALITY-GATES.md), [#42](https://github.com/AliMoharramy/gh-reviewproof/issues/42) and [#43](https://github.com/AliMoharramy/gh-reviewproof/issues/43) | Only the C21 dependency would move for Alpha. Retain the independent security review, real authenticated public inspection, native installation, reporting, licensing and owner controls. Record the missing field evidence. | Require formal C21 and re-evaluate all of C22 against the exact release revision. |
| Public claims | Experimental structural observations only. Require human review. Exclude accuracy, productivity, correctness of fixes and merge recommendations. | Limit metrics to the actual evaluated cohorts and report uncertainty and abstentions. |

Before implementation, record a separate accepted ADR, independent review, owner disposition, affected requirements and traceability, versioned test plan, and explicit edits to PRD, TDD, acceptance tests, quality gates, task dependencies and roadmap. Preserve the existing benchmark ledger and readiness predicate. Synthetic runs must never enter live denominators. A change to this proposal requires renewed review.

## Engineering checks available today

From a clean checkout with the reviewed Go builder, exercise the existing synthetic regression suites.

```sh
go test -count=1 -v ./internal/domain -run '^TestCorrelate(AnchorEligibilityMatrix|PatchVerificationMatrixFailsClosed|RelationshipMatrix|InsertionBoundaryMatrix)$'
go test -count=1 -v ./internal/cli -run '^TestStructuralCLI'
go test -count=1 ./internal/report
```

[CLI cases](../internal/cli/inspect_structure_acceptance_test.go) cover overlap, adjacent insertion, same-file changes, unchanged, renamed, removed and unavailable evidence. [Domain cases](../internal/domain/correlation_acceptance_test.go) cover unsupported anchors, uncertain identity, patch state and boundaries. Repeated formats do not create extra scenarios. These development cases cannot serve as held-out evidence. No independent label freeze is recorded.

## Required on either path

1. Confirm a public support mailbox, recheck private reporting without sending a report, and resolve the four baseline contracts in the [fixture inventory](C23-fixture-provenance.md). Obtain documented provenance or review a separately authored replacement before distribution.
2. Review dependencies and the selected Go builder at the proposed revision. Check the actual patched gh binary and its origin. Verify its no-refresh flag before approval of a bounded public inspection. Use isolated profiles, no login or refresh, a private evidence directory and a separate reviewer. Stop on credential exposure, private access, changed visibility, unbounded processes or a write attempt.
3. Review the exact release identity including the current development suffix, build from clean source, record all five digests and validate the actual assets. Re-run native checks for candidate identity. Keep source, binary and checksum identities together. Require independent security and release sign-off before staging.
4. If testing requires publication, obtain separate approval for a validation prerelease and record its visibility, version, SHA and withdrawal plan. A public prerelease exposes the binaries. A local installation cannot verify published asset selection. On a clean profile verify the installed digest, version, help and approved public inspection before promotion.
5. On mismatch or a bad result, stop promotion, preserve receipts privately, notify the owner and seek withdrawal approval. Never silently replace an asset under an existing version. Record the final go/no-go, affected versions, corrective release and user notice.

## Decision record to complete

| Decision | Current evidence |
| --- | --- |
| Method and publication scope | Option C remains active. No staged release exception recorded. |
| Independent protocol and security reviewers | Pending confirmation. Record conflicts and access privately. |
| Public support address and baseline fixture disposition | Pending owner confirmation. |
| Live scope, approved public PR, account, environment and limits | Pending separate authorization. Never put tokens or raw evidence here. |
| Approved version, source, asset manifest and publication decision | Pending final candidate review. |
