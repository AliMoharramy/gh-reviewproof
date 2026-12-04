# ReviewProof

**Traceable structural evidence for GitHub pull request reviews.**

[![CI](https://github.com/AliMoharramy/gh-reviewproof/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/AliMoharramy/gh-reviewproof/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Status: alpha development](https://img.shields.io/badge/status-alpha%20development-orange.svg)](docs/STATUS.md)
[![Report schema: 0.1.0](https://img.shields.io/badge/schema-0.1.0-blue.svg)](schemas/report-v0.1.0.json)

ReviewProof is an open-source, read-only CLI written in Go for developers, maintainers, and AI coding agents. It correlates original pull request review anchors with changes between immutable Git commits and reports the structural facts, provenance, coverage, and uncertainty behind each observation.

> **Development preview.** The integrated CLI and its offline regression suite are implemented. Authenticated live validation has not yet passed; an offline-reproduced report-mapping defect has been corrected and is awaiting a live rerun. No installable release or verified extension installation is available. See [current project status](docs/STATUS.md).

## Why ReviewProof?

A resolved review thread, an outdated comment, and a changed line are different facts. None proves that the underlying feedback was addressed. ReviewProof helps inspect these facts separately, using GitHub REST and GraphQL observations and locally verified immutable evidence instead of inferring correctness from thread state.

ReviewProof is evidence infrastructure, not an AI reviewer, semantic verifier, or merge gate. Every report record retains unknown semantic verification and requires human review.

## Implemented capabilities

- Inspect explicit public GitHub.com pull requests by URL or `owner/repo#123`.
- Collect inline review comments, threads, and reply observations; reconcile stable identities conservatively.
- Acquire SHA-pinned file versions and verify Git blob identities and supported patch reconstruction.
- Correlate original RIGHT-side inline anchors with verified endpoint changes, retaining limitations where evidence is unavailable.
- Produce terminal, JSON, or Markdown reports from one validated report model, with optional unresolved-thread filtering.
- Recheck the PR head and public repository visibility before publishing a report.
- Use bounded requests, pagination, retries, retained evidence, and cancellation; preserve unknowns instead of guessing.

These capabilities describe the implemented and offline-tested scope, not a claim of full live acceptance or empirical accuracy.

## Quick start — build from source

Requirements:

- Git and Go 1.26 (module baseline: 1.26.0).
- A trusted, supported GitHub CLI (`gh`) with `gh auth token --no-refresh`. The upstream feature floor is v2.103.0; use a current patched version. v2.106.1 was used in the initial Windows live attempt. The full compatibility matrix is pending.
- Existing GitHub.com authentication for inspection. ReviewProof does not initiate login or refresh credentials.

Clone the public repository:

```bash
git clone https://github.com/AliMoharramy/gh-reviewproof.git
cd gh-reviewproof
go build -o gh-reviewproof .
./gh-reviewproof --help
./gh-reviewproof --version
```

On Windows PowerShell, use:

```powershell
go build -o gh-reviewproof.exe .
.\gh-reviewproof.exe --help
.\gh-reviewproof.exe --version
gh --version
gh auth token --help
```

Help and version are offline. Before inspecting, ensure the last help command lists `--no-refresh`. Do not print or paste tokens. These are source-build instructions; installation as a GitHub CLI extension is planned but has not passed the distribution gate.

## Usage

```text
gh-reviewproof inspect TARGET [--format terminal|json|markdown] [--unresolved]
```

Replace the example target below with an actual public PR. Use `.\gh-reviewproof.exe` on Windows.

```bash
./gh-reviewproof inspect 'owner/repo#123'
./gh-reviewproof inspect 'https://github.com/owner/repo/pull/123' --format json
./gh-reviewproof inspect 'owner/repo#123' --format markdown
./gh-reviewproof inspect 'owner/repo#123' --format json --unresolved
```

The default format is terminal. The optional filter retains unresolved and unknown-resolution records, omits only records known to be resolved, and preserves relevant global limitations. JSON is intended for automation and agent workflows; Markdown is suitable for human review.

| Exit code | Meaning |
| --- | --- |
| 0 | Complete validated report |
| 3 | Valid partial report with explicit limitations |
| 1 | Fatal failure; no valid report is published |
| 2 | Invalid command or usage |

A writer failure may leave partial stdout bytes with exit 1. Consumers must check the exit code and validate the report, not interpret the presence of bytes as success. Diagnostics are sent to stderr. Neither exit 0 nor exit 3 authorizes merging.

## Interpreting evidence

| Classification | Meaning |
| --- | --- |
| `range_overlap_observed` | Verified changed old-line intervals overlap the original anchor |
| `adjacent_insertion_observed` | Verified insertion is adjacent to or within the anchor boundary |
| `change_elsewhere_in_file` | Verified endpoint changes occur elsewhere in the file |
| `file_unchanged` | Verified endpoint file bytes are identical |
| `file_renamed` | Verified file-level rename; range mapping remains unknown |
| `file_removed` | Verified file-level removal; range evidence remains unknown |
| `unknown` | Required evidence is unsupported, missing, conflicted, or otherwise insufficient |

A verified endpoint comparison is not a reconstruction of every intermediate edit. Platform state is mutable and not atomically captured. A matched head recheck does not guarantee atomic thread state. Unknown and false are distinct. All records retain `semantic_verification: "unknown"` and `requires_human_review: true`.

For machine consumers, use the [JSON Schema 0.1.0](schemas/report-v0.1.0.json) and the additional [technical invariants](docs/TDD.md). Treat unsupported schema versions conservatively.

## Architecture

```mermaid
flowchart TD
    CLI[CLI and target validation] --> Auth[Existing gh authentication]
    Auth --> API[GitHub REST and GraphQL]
    API --> Collect[Collection and identity reconciliation]
    Collect --> Verify[Immutable file and patch verification]
    Verify --> Correlate[Structural correlation]
    Correlate --> Recheck[Head and public visibility recheck]
    Recheck --> Report[Validated report]
    Report --> Output[Terminal / JSON / Markdown]
```

The engine uses Go's standard library without a hosted backend, AI model, database, or runtime telemetry. GitHub API requests acquire evidence; verification and rendering run locally.

## Security and limitations

- Public GitHub.com targets only. Private or unknown visibility fails closed.
- Existing credentials are obtained through the trusted GitHub CLI without automatic login, refresh, scope escalation, or fallback.
- No review comment, thread, PR, or repository mutation; no automatic fix, resolve, approval, or merge.
- No raw comment bodies, raw source contents, raw patches, credentials, or author logins in the report contract. Reports can include public paths and source identifiers; treat outputs as untrusted data.
- LEFT-side, file-level, conflicting, or otherwise unsupported anchors do not establish definitive range evidence. Fork evidence depends on availability through the verified base repository.
- No universal accuracy, latency, or production-readiness guarantee. Native installation, live compatibility, independent correctness, and performance acceptance remain pending.

See [threat model](docs/THREAT-MODEL.md), [security policy](SECURITY.md), and [acceptance criteria](docs/ACCEPTANCE-TESTS.md).

## Project status and development

C01–C19 and the first live-report-integrity hotfix are merged. The next milestone is the authenticated walking-skeleton rerun (AT-10a), followed by regression/compatibility, independent validation, and release gates.

```bash
go test ./...
go vet ./...
go test -race ./...
go build ./...
go mod verify
```

Offline tests use synthetic observations and fixtures; do not introduce real credentials or raw third-party data. The race detector requires a supported platform/toolchain.

| Resource | Purpose |
| --- | --- |
| [Current status](docs/STATUS.md) | Verified implementation status, live blockers and next gates |
| [Product requirements](docs/PRD.md) | Scope, audience, and evidence semantics |
| [Technical design](docs/TDD.md) | Architecture and technical contracts |
| [Requirements](docs/REQUIREMENTS.md) | Functional and nonfunctional requirements |
| [Acceptance tests](docs/ACCEPTANCE-TESTS.md) | Quality and release criteria |
| [Quality gates](docs/QUALITY-GATES.md) | Engineering acceptance policy |
| [Architecture decisions](docs/ADR.md) | Decision history |
| [Task queue](planning/TASKS.md) | Planned engineering work |
| [Contributing](CONTRIBUTING.md) | Development and issue guidelines |

## Support and license

Use [GitHub Issues](https://github.com/AliMoharramy/gh-reviewproof/issues) for non-sensitive bugs, questions, and feature requests. A dedicated support email is pending maintainer confirmation. Do not post credentials or sensitive evidence. See [SECURITY.md](SECURITY.md) for security reporting guidance.

Released under the [MIT License](LICENSE) for original project material. ReviewProof is an independent project and is not affiliated with or endorsed by GitHub.
