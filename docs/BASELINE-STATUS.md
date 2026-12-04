# Baseline decisions — historical record

> **Current status:** see [STATUS.md](STATUS.md). The M0.1/M0.4 and C05 entries below preserve their original decision-time context; pending or blocked statements are not current implementation status. C01–C19 and AT10A-F01 are merged; live acceptance remains pending a corrected-code rerun.

Date: 2026-11-26. Owner approved role allocation, private development, MIT licensing and M0.1 for bounded C01 bootstrap on 2026-11-26. Original source gaps remain. This is not production approval or public release authorization.

## Source inventory
- TDD.md, THREAT-MODEL.md, report-v0.1.0.json, backlog.csv, traceability.csv, codex-tasks.csv: supplied; adjusted as described in CHANGE-LOG-M0.1.md.
- Original PRD, ADR rationale, AGENTS.md, individual task files, Python spike and raw replay fixtures: not supplied. PRD/ADR/AGENTS/task files here are reconstructed drafts, not originals. Existing FR/NFR/AT identifiers retained; their authoritative definitions are missing. Do not infer exact original definitions.
- Historical validation: 29 Python tests reported, 11 roots across three public PRs, six file-version pairs, two replay observations. No independent run of the historical engine or authenticated Go CLI. Raw live evidence excluded pending provenance/license review.

## Gate status
- M0.1: owner-approved for bounded C01; MIT selected; repository private. Public sharing, support contact and authoritative replacement requirements remain open.
- C01: baseline approved; eligible for bounded offline implementation once this approval record is merged and environment verification passes. CI may remain separately blocked pending verified action pins. No subsequent task is authorized by C01.
- C02 onward: blocked by dependencies; Feature implementation beyond C01 requires original PRD or explicit approval of replacement requirements; C03/C04 and evidence work additionally require original PRD/AT reconciliation or explicit owner approval of replacement definitions.
- Release: blocked by live correctness, security, install matrix, upstream fixture license review, support contact and owner publication approval.

Source priority: owner-approved change decisions > approved PRD for behavior > TDD and schema for technical contracts > task scope. If sources conflict, stop and record the discrepancy; never silently weaken a contract. M0.1 is approved for C01 only; feature-specific requirements and replacement acceptance definitions must be reconciled before dependent work.

## M0.4 proposal (pending explicit owner ratification)
- C01 accepted by Tech Lead after merge: PR #2, implementation f6fc6e6499c6735c6a52d9ce528d7037d059f0cd, merge 087a2e8571f44d25ec28fb8313bd30c43f79d538; reviewed CI run 45870574378 (format/test/vet/race/build success on Linux Go 1.26.11); local Windows Go 1.26.0 checks reported, not independently rerun. No full AT suite accepted.
- This PR proposes replacement PRD 2.0, 35 requirements and 11 suites with revised traceability. Original definitions remain unavailable. Explicit owner ratification AND merge of this PR satisfy the replacement-requirements gate; C02 needs separate assignment and verified current base/environment. If merged without explicit ratification, gate stays blocked. Earlier C01-only approval statements describe the historical baseline; this conditional decision governs subsequent tasks if ratified. No feature/release approval implied.
- C01-R01 writer failure regression assigned to C02; C01-R02 formatting path robustness and C01-R03 automated binary smoke planned for C20 (or separately approved bounded remediation).

## C05 security contract amendment (2026-11-27)
- Product Owner explicitly approved ADR-020/021 in conversation following [C05 review](https://github.com/AliMoharramy/gh-reviewproof/pull/7#issuecomment-7213145849). Contract becomes effective upon merge of this documentation amendment; C05-R requires separate assignment against verified new main. M0.4 ratification and M1A closure previously recorded in [PR #3](https://github.com/AliMoharramy/gh-reviewproof/pull/3#issuecomment-7199936171) and [PR #6](https://github.com/AliMoharramy/gh-reviewproof/pull/6#issuecomment-7212225097); earlier historical blocked labels do not override those decisions. No C05 acceptance, C06 authorization or release approval implied.
- Existing C05 PR #7 remains open and must implement the new contract before acceptance. No real gh credential/refresh/network test performed. Feature floor v2.103.0 verified from upstream source; supported patched versions and native matrix remain release gates. No full suite accepted.
