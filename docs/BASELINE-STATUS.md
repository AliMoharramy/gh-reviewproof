# M0.1 — Baseline status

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
