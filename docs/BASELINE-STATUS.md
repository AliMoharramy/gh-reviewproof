# M0.1 — Baseline status

Date: 2026-11-26. Owner approved role allocation, not every proposed design change. This package is a proposed seed for AliMoharramy/gh-reviewproof, not a completed implementation or publication authorization.

## Source inventory
- TDD.md, THREAT-MODEL.md, report-v0.1.0.json, backlog.csv, traceability.csv, codex-tasks.csv: supplied; adjusted as described in CHANGE-LOG-M0.1.md.
- Original PRD, ADR rationale, AGENTS.md, individual task files, Python spike and raw replay fixtures: not supplied. PRD/ADR/AGENTS/task files here are reconstructed drafts, not originals. Existing FR/NFR/AT identifiers retained; their authoritative definitions are missing. Do not infer exact original definitions.
- Historical validation: 29 Python tests reported, 11 roots across three public PRs, six file-version pairs, two replay observations. No independent run of the historical engine or authenticated Go CLI. Raw live evidence excluded pending provenance/license review.

## Gate status
- M0.1: proposed; owner review required for revised contracts, product draft, public sharing, licensing and support contact.
- C01: eligible for bounded offline implementation only after seed approval and environment verification. CI may remain separately blocked pending verified action pins. No subsequent task is authorized by C01.
- C02 onward: blocked by dependencies; C03/C04 and evidence work additionally require original PRD/AT reconciliation or explicit owner approval of replacement definitions.
- Release: blocked by live correctness, security, install matrix, license and owner approval.

Source priority: owner-approved change decisions > approved PRD for behavior > TDD and schema for technical contracts > task scope. If sources conflict, stop and record the discrepancy; never silently weaken a contract. All proposals in this seed need explicit approval before being treated as normative.
