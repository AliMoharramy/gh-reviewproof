# Architecture decision register — reconstructed proposals

Original ADR files were not supplied. These decisions summarize the supplied TDD and proposed audit amendments; not a claim of original ADR rationale or owner approval.

| ID | Decision | Rationale / revisit trigger |
|---|---|---|
| ADR-001 | Single modular CLI, ports/adapters | Testable core; revisit if actual deployment needs change |
| ADR-002 | Go, stdlib-first | Single binary; revisit dependency when maintenance risk exceeds reviewed library risk |
| ADR-003 | Remote public GitHub provider | Avoid local checkout requirement; revisit validated demand |
| ADR-004 | Existing gh token, fixed argv | Avoid new credential store; verify authorization |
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
