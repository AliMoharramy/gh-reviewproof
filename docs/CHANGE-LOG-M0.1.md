# Proposed M0.1 changes

- Reconstructed missing PRD, ADR and AGENTS as drafts, not recovered originals. Preserved legacy FR/NFR/AT mappings without inventing definitions.
- TDD: clarified domain-owned patch facts, anchor conflict handling, finalization reserve, head recheck provenance, warning semantics, repo identity and provisional release naming.
- Schema: required nullable rechecked_head_sha, coverage.warnings, provenance source rest_git_commit. Version 0.1.0 remains unpublished; proposed contract change, no released compatibility claim. Invariants must be checked in Go at C04/C17.
- Task queue: generated individual task files from CSV, adjusted C01/C03/C04/C06/C10/C13/C14/C16/C17/C19/C20/C22/C23, preserved identifiers/dependencies. Added workflow, quality gates and first prompt.
- Excluded live ledger/raw upstream fixtures, historical transcripts and original spike; no license selected or production code added.
- Outstanding: original PRD and acceptance definitions (or explicit replacement approval), owner license/public sharing/contact, verified toolchain/CI pins, live API contract, implementation, install/security/market validation. No GitHub mutation performed.

## M0.2 owner decision — 2026-11-26
- Product Owner selected private development, MIT licensing and approved M0.1 for C01 bootstrap. Historical notes above describe the earlier seed preparation, not current status.
- C01 remains gated by merged approval record and verified environment; no feature implementation or public release is authorized.
