# ReviewProof — reconstructed product requirements draft

**Status: proposed replacement outline, not the missing original PRD.** Reconstructed from supplied TDD, historical validation README, schema and task/backlog records. Owner must approve or provide original before feature implementation beyond bounded bootstrap. FR/NFR/AT identifiers in planning/traceability.csv are preserved but not authoritatively defined here.

## Problem and audience
A GitHub review thread's resolution status does not establish whether the relevant source code changed. Engineers, maintainers and coding-agent workflows need inspectable structural observations and clear uncertainty. Product-market fit, competitor superiority and user time savings remain unverified.

## Alpha product contract
- Accept explicit public GitHub.com PR URL or owner/repo#N; help/version offline. No local repository discovery, private repositories, enterprise hosts or repository writes.
- Acquire authenticated read-only REST and GraphQL observations using existing gh authentication. Enumerate comments, replies and threads; preserve orphans, partial collections and nullable state.
- Use immutable original/head commit and verified regular-file identity. Support RIGHT-side inline anchors only; retain unsupported records with reasons. Verify ancestor relationship and patch reconstruction, then derive old-line intervals and pure insertion boundaries. Same endpoint bytes do not imply no intermediate changes.
- Separate platform observations from structural evidence. Never infer semantic resolution; always mark semantic verification unknown and human review required.
- Report terminal, JSON and Markdown, with versioned schema, provenance, coverage, limitations and deterministic ordering. Unresolved filtering includes unknown state. Exit 0 complete, 3 partial, 1 fatal, 2 usage; reports never imply safe merge.
- Recheck head and public visibility before output, bounded retry and resource use. Fail closed for private/unknown visibility; no telemetry, credential persistence, execution of upstream content or mutation.

## Out of scope
Local Git provider, private repositories, LEFT/file-level anchor analysis, cross-file/AST reasoning, history reconstruction, automatic fixes, approval/merge, backend, AI dependency. Verified rename mapping deferred; report known rename/removal only with evidence, range unknown.

## Acceptance approach
Offline deterministic fixtures, malformed/unsupported cases, schema/invariant checks, HTTP contract tests and security tests. Early authorized live smoke, then independent held-out cohort (20 additional PRs, >=50 supported independently labeled roots as proposed in TDD), explicit coverage and false definitive findings, native install smoke and performance measurement. Targets are proposals, not achieved results.

## Open decisions
Original requirement definitions and acceptance suites; support contact (MIT selected); final gh version and API/toolchain validation; publication approval; product/user research. Historical traceability does not prove acceptance.
