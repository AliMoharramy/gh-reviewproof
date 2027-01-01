# Architecture decision register — reconstructed proposals

> **Release amendment (2027-01-02).** [ADR-022](Alpha-release-decision.md) governs v0.1.0-alpha only. Synthetic structural checks, multi-model review, security controls, authenticated public inspection and native checks apply now. The independent human benchmark, full timing series and independent human security sign-off below remain mandatory before Beta. The original empirical gates are unfulfilled.

## ADR-022 — Solo experimental Alpha

Accepted by the owner. See the [decision, scope and evidence requirements](Alpha-release-decision.md).

Original ADR files were not supplied. These decisions summarize the supplied TDD and proposed audit amendments; not a claim of original ADR rationale or owner approval.

| ID | Decision | Rationale / revisit trigger |
|---|---|---|
| ADR-001 | Single modular CLI, ports/adapters | Testable core; revisit if actual deployment needs change |
| ADR-002 | Go, stdlib-first | Single binary; revisit dependency when maintenance risk exceeds reviewed library risk |
| ADR-003 | Remote public GitHub provider | Avoid local checkout requirement; revisit validated demand |
| ADR-004 | Existing gh token, fixed argv (amended by ADR-020) | Avoid new credential store; verify authorization |
| ADR-005 | REST + GraphQL | Complementary observations; verify live fields |
| ADR-006 | SHA pinning + head/visibility recheck | Preserve immutable evidence and privacy; no atomicity |
| ADR-007 | Verified patch replay | Avoid false range conclusions; abstain if unverifiable |
| ADR-008 | Structural vs semantic separation | No unsupported fix verdict |
| ADR-009 | Invocation-local cache | No persistence; tune after measured need |
| ADR-010 | Versioned schema + invariants | Machine consumption; reject unsupported versions |
| ADR-011 | Public-only alpha | Limit credential/data exposure |
| ADR-012 | Fail closed + explicit partial | Unknown preferable to unsupported assertion |
| ADR-013 | Bounded requests/workers | Protect resource use; optimize after measurements |
| ADR-014 | Precompiled gh extension | Verify install naming/matrix before release |
| ADR-015 | Domain owns verified patch fact types | Prevent import cycles and keep core pure |
| ADR-016 | Reserve finalization budget | Head/visibility checks must not starve |
| ADR-017 | Separate nonfatal warnings from missing evidence reasons | Preserve truthful completeness |

Alternative considered for ADR-015: domain importing parser (violates boundary); shared generic package (unnecessary indirection now). ADR-016 alternative: spend entire budget then finalize (unsafe). ADR-017 alternative: mark any truncation partial (unnecessarily pessimistic where target evidence verified). Owner accepted the M0.1 baseline for bounded C01 bootstrap on 2026-11-26; subsequent feature decisions remain subject to source reconciliation and review.

## M0.4 proposed product policy (not yet ratified)
ADR-018 — Strict alpha CLI grammar: exact target forms, bounded ASCII components, positive signed GraphQL Int PR number, options only after target and no aliases/equal syntax. Rationale: deterministic portable validation before auth/network, small attack surface. Alternative: permissive normalization/flag parser; risks accepting ambiguous inputs. Tradeoff: some otherwise usable URLs/options are rejected intentionally. Revisit via explicit owner-approved compatibility change; details and tests in C02.
ADR-019 — Replacement requirements and traceability: preserve legacy IDs/priorities, define new meanings from source design, map to actual Cxx/WBS and AT suites; preserve historical mappings in the prior commit, no inferred historical semantics. Owner ratification and merge required before feature work. Alternative: wait for unavailable originals; retain this proposal as replacement, not recovery. Any later recovered originals require reconciliation, not silent overwrite.

## Owner-ratified C05 security contract amendments (2026-11-27)

Approved by Product Owner in the project conversation on 2026-11-27; effective for implementation only after this documentation PR is merged and a separate C05-R assignment records the new main SHA. Review evidence: [PR #7 security review](https://github.com/AliMoharramy/gh-reviewproof/pull/7#issuecomment-7213145849).

### ADR-020 — Non-refreshing credential acquisition

**Decision:** Amend ADR-004 and M0.4's four-argument command to exactly `gh auth token --hostname github.com --no-refresh`. Use one direct invocation; no shell, login, refresh, scope escalation, fallback to the old command, retry, or credential persistence. Fail closed on unsupported flags or command failures with fixed sanitized diagnostics. Use existing user authentication only. Disable prompts, both GH_DEBUG and legacy DEBUG, update/extension-update notifications, and child telemetry (GH_TELEMETRY=false; prevent conflicting case variants on Windows). No parent environment mutation. This last control enforces the existing no-telemetry policy, not a new product capability.

**Evidence and compatibility:** The [official token manual](https://cli.github.com/manual/gh_auth_token) documents automatic refresh unless the flag is supplied; [GitHub authentication documentation](https://docs.github.com/en/github-cli/github-cli/authenticating-with-github-cli) identifies v2.103.0 for expiring tokens. [Tagged v2.103.0 source](https://github.com/cli/cli/blob/v2.103.0/pkg/cmd/auth/token/token.go) defines the flag and selects read-only token retrieval. The [environment reference](https://cli.github.com/manual/gh_help_environment) documents legacy DEBUG, update notices and telemetry opt-out. Set v2.103.0 as the documented feature floor, not a recommendation to install an old/unpatched release. Supported patched minimum/current binaries, behavior and native install must be verified before release (C22/AT-09c); no runtime version probe or unsafe compatibility fallback required. A syntactically valid expired or revoked stored token can still be returned by gh with --no-refresh; C05 does not determine expiry or server validity. C06 must fail safely on authentication rejection (401, no refresh/retry); the user manages authentication outside ReviewProof. No live refresh or token retrieval performed in this decision review.

**Alternatives:** Keep the previous command (implicit refresh risk); conditional old-command fallback (unsafe); directly read credential stores (additional platform/security complexity). Chosen explicit no-refresh contract limits compatibility in exchange for a smaller trust boundary. Trusted gh implementation/OS are assumed; no claim of sandboxed third-party process or cryptographic executable authenticity.

### ADR-021 — Authentication deadline semantics

**Decision:** Retain a five-second authentication context from entry, constrained by the caller's earlier deadline. Check cancellation/expiry before and after synchronous executable resolution and immediately before invoking the runner; do not start a new child after observed expiry. Run the direct child with context cancellation; bounded stdout capture (4096 raw bytes), zero automatic retries and a 100 ms configured WaitDelay for pipe cleanup. Return no credential on failure, overflow, cancellation or timeout.

**Assumption and limitation:** Trusted responsive local PATH/filesystem, OS process startup and termination are assumed. OS lookup/start syscalls are not generally cancellable; five seconds is a context deadline, not an unconditional wall-clock guarantee for blocked syscalls or arbitrary process trees. Cleanup/scheduling can extend observed return time; 100 ms is the configured pipe cleanup delay, not an absolute real-time bound. No unbounded resolver goroutines or process-tree-isolation claim. Retain the shared 60-second orchestration budget and other TDD caps. Tests must cover delayed resolution returning after expiry (no runner), shorter caller deadline, cancellation, actual helper termination, output overflow and inherited pipes. Do not fabricate proof of interrupting a blocked filesystem syscall.

**Alternatives:** Unbounded asynchronous resolver work (resource leakage); process-tree isolation/platform-specific supervisors (deferred complexity). Revisit if responsive-local-environment assumption fails in native validation.

**Impact:** FR-02/21, NFR-01/03; AT-01c, AT-07b/d; AT-09c compatibility gate; T01/T05/T06/T07/T11; C05-R, C06 error handling, C20 regression, C22 native/security verification. No schema, CLI syntax, production code, release or visibility change.
