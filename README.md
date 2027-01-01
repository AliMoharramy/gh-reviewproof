# ReviewProof

**Traceable structural evidence for GitHub pull request reviews.**

[![CI](https://github.com/AliMoharramy/gh-reviewproof/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/AliMoharramy/gh-reviewproof/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Status: experimental alpha](https://img.shields.io/badge/status-experimental%20alpha-orange.svg)](docs/STATUS.md)
[![Report schema: 0.1.0](https://img.shields.io/badge/schema-0.1.0-blue.svg)](schemas/report-v0.1.0.json)

ReviewProof is an open-source, read-only CLI written in Go for developers, maintainers, and AI coding agents. It correlates original pull request review anchors with changes between immutable Git commits and reports the structural facts, provenance, coverage, and uncertainty behind each observation.

> **Experimental developer preview.** Independent human accuracy and security assessment are pending. Review every result manually. Do not automate merge decisions. [Alpha scope](docs/Alpha-release-decision.md). [Current project status](docs/STATUS.md)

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

## Quick start

### Install the experimental prerelease

Use GitHub CLI 2.108.0 with an existing github.com login. With only a prerelease, even `gh extension install ... --pin` first looks for a stable release to recognize binary extensions ([installer](https://github.com/cli/cli/blob/v2.108.0/pkg/cmd/extension/manager.go), [lookup](https://github.com/cli/cli/blob/v2.108.0/pkg/cmd/extension/http.go)). Download the [tagged assets](https://github.com/AliMoharramy/gh-reviewproof/releases/tag/v0.1.0-alpha) and register the checked binary locally.

**Linux and macOS** — run this in a fresh directory or profile with no previous ReviewProof installation. Keep the installation directory because GitHub CLI links to it.

```sh
(
  set -eu
  case "$(uname -s)-$(uname -m)" in
    Linux-x86_64) target=linux-amd64 ;;
    Linux-aarch64|Linux-arm64) target=linux-arm64 ;;
    Darwin-x86_64) target=darwin-amd64 ;;
    Darwin-arm64) target=darwin-arm64 ;;
    *) exit 1 ;;
  esac
  asset="gh-reviewproof-$target"
  mkdir -p "$HOME/.local/share/reviewproof/v0.1.0-alpha"
  cd "$HOME/.local/share/reviewproof/v0.1.0-alpha"
  mkdir gh-reviewproof
  cd gh-reviewproof
  gh release download v0.1.0-alpha -R AliMoharramy/gh-reviewproof -p "$asset" -p SHA256SUMS
  awk -v file="$asset" '$2==file {print $1 "  " file}' SHA256SUMS > selected.sha256
  test "$(wc -l < selected.sha256)" -eq 1
  if command -v sha256sum >/dev/null; then sha256sum -c selected.sha256; else shasum -a 256 -c selected.sha256; fi
  mv "$asset" gh-reviewproof
  chmod 755 gh-reviewproof
  gh extension install .
  gh reviewproof --version
  gh reviewproof --help
  gh reviewproof inspect 'AliMoharramy/gh-reviewproof#86' --format json
)
```

**Windows x64** — in a fresh PowerShell directory, verify the executable before running directly.

```powershell
$asset = 'gh-reviewproof-windows-amd64.exe'
gh release download v0.1.0-alpha -R AliMoharramy/gh-reviewproof -p $asset -p SHA256SUMS
if ($LASTEXITCODE -ne 0) { throw 'Download failed' }
$expected = @(Get-Content SHA256SUMS | Where-Object { $_ -match '^[a-f0-9]{64}  gh-reviewproof-windows-amd64\.exe$' })
if ($expected.Count -ne 1 -or (Get-FileHash $asset -Algorithm SHA256).Hash -ne $expected[0].Substring(0,64)) { throw 'Checksum mismatch' }
.\gh-reviewproof-windows-amd64.exe --version
.\gh-reviewproof-windows-amd64.exe inspect 'AliMoharramy/gh-reviewproof#86' --format json
```

The expected prerelease version is `gh-reviewproof 0.1.0-alpha`. An empty result can be correct for a PR without inline review comments. Remove the local extension with `gh extension remove reviewproof`. Never pass a token as a command argument.

### Build and check the development CLI

Install Git and Go 1.26 or newer. The module declares Go 1.26.0, and CI uses Go 1.26.12. The help and version checks run offline once you have the source.

```bash
git clone https://github.com/AliMoharramy/gh-reviewproof.git
cd gh-reviewproof
go build -o gh-reviewproof .
./gh-reviewproof --help
./gh-reviewproof --version
```

On Windows PowerShell, run these commands from the cloned repository.

```powershell
go build -o gh-reviewproof.exe .
.\gh-reviewproof.exe --help
.\gh-reviewproof.exe --version
```

These commands build the development executable from source. The development version includes a separate suffix. [Current project status](docs/STATUS.md)

### Inspect a pull request

Inspection uses the network and requires existing GitHub.com authentication in a trusted, patched GitHub CLI (`gh`) on your PATH. Check support for `--no-refresh` with `gh auth token --help`. The flag first appeared in v2.103.0. ReviewProof uses the existing credential without initiating login or refresh. [Authentication design](docs/ADR.md#adr-020--non-refreshing-credential-acquisition)

```text
gh-reviewproof inspect TARGET [--format terminal|json|markdown] [--unresolved]
```

Replace the placeholder with a public GitHub.com pull request URL or quoted `owner/repo#123`. Put flags after the target. In Windows PowerShell, use `.\gh-reviewproof.exe` in place of `./gh-reviewproof`.

```bash
./gh-reviewproof inspect 'owner/repo#123'
./gh-reviewproof inspect 'https://github.com/owner/repo/pull/123' --format json --unresolved
./gh-reviewproof inspect 'owner/repo#123' --format markdown
```

Terminal is the default. Use JSON for structured consumers and Markdown for readable reports. The `--unresolved` filter omits records known to be resolved, retains unresolved and unknown-resolution records, and preserves relevant report-wide limitations.

| Exit code | Meaning |
| --- | --- |
| 0 | Complete validated report |
| 3 | Valid partial report with explicit limitations |
| 1 | Fatal error. A write failure can leave incomplete bytes on stdout. |
| 2 | Invalid command or usage |

Reports go to stdout and diagnostics go to stderr. For automation, accept reports only from exits 0 and 3, then validate the JSON and its invariants. [JSON Schema 0.1.0](schemas/report-v0.1.0.json) · [Technical design](docs/TDD.md)

### Interpret the report

| Classification | Evidence |
| --- | --- |
| `range_overlap_observed` | Verified changed old-line intervals overlap the original anchor. |
| `adjacent_insertion_observed` | A verified insertion is adjacent to or within the anchor boundaries. |
| `change_elsewhere_in_file` | The verified endpoint change is elsewhere in the file. |
| `file_unchanged` | The endpoint file bytes are identical. |
| `file_renamed` | File-level rename evidence is verified. Range mapping remains unknown. |
| `file_removed` | File-level removal evidence is verified. Range evidence remains unknown. |
| `unknown` | Required evidence is unsupported, missing, conflicting, or otherwise insufficient. Check the coverage reasons. |

#### Why is the report empty?

Check `coverage.report_status` and `coverage.unresolved_filter` before interpreting `records`. The first two synthetic reports below both have `records: []`. The second observed one record and filtered it out.

| Offline example | Status | Observed | Selected | Omitted |
| --- | --- | ---: | ---: | ---: |
| [No records observed](internal/report/testdata/c18/complete.json) | Complete | 0 | 0 | 0 |
| [All records filtered out](internal/report/testdata/c18/empty-selected.json) | Complete | 1 | 0 | 1 |
| [Unresolved and unknown states](internal/report/testdata/c18/unresolved-filter.json) | Partial | 3 | 2 | 1 |

The counts come from `coverage.observed_record_count`, `coverage.selected_record_count` and `coverage.omitted_record_count`. In the third example, `--unresolved` kept both a thread with `platform_state.resolved: false` and one with `null`. The latter thread’s resolution is unknown.

#### Why is a report partial?

Check both `coverage.reasons` and each record’s `coverage.reasons`. In the [synthetic partial report](internal/report/testdata/c18/partial.json), the report-wide list is empty, but `records[0].coverage.reasons` includes `missing_original_commit`. Even though the thread is resolved and the PR head matched on recheck, ReviewProof cannot establish overlap. It reports `evidence.classification` as `unknown` and `evidence.direct_overlap` as `null`. [Compare the Markdown output](internal/report/testdata/c19/partial-markdown.txt).

The endpoint net diff compares two immutable revisions. Intermediate edits can disappear from that comparison. Thread state is observed separately and remains non-atomic even with a matched head recheck. Every record has `semantic_verification` set to `"unknown"` and `requires_human_review` set to `true`. Review the original concern and code yourself before deciding whether to resolve a thread or merge the PR.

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

See the status page for current acceptance evidence and remaining validation gates. [Current project status](docs/STATUS.md)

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

Use [GitHub Issues](https://github.com/AliMoharramy/gh-reviewproof/issues) for non-sensitive bugs, questions and feature requests. Do not post credentials or sensitive evidence. A dedicated support email is pending maintainer confirmation.

[Report vulnerabilities privately](https://github.com/AliMoharramy/gh-reviewproof/security/advisories/new). See the [security policy](SECURITY.md) for what to include and how to request help if you cannot access the form.

Released under the [MIT License](LICENSE) for original project material. ReviewProof is an independent project and is not affiliated with or endorsed by GitHub.
