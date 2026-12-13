# C22-PS-R1 — Exact Dependency Advisory Assessment

- **Disposition:** `C22_PS_R1_PARTIAL_EVIDENCE_READY`
- **Assessment timestamp:** 2026-12-13 19:22 Asia/Tehran (2026-12-13 15:52 UTC)
- **Repository identity:** `github.com/AliMoharramy/gh-reviewproof`
- **Reviewed base:** `0554e95a9e968bb5cc549a424c14b400de018bf0` (`main`)
- **Reviewed tree:** `b7f4785dabc35e985e4367e7ded5184c93b7d549`
**Scope:** Exact Python release metadata and the current revision-bound dependency/toolchain inventory. This evidence does not grant C22 acceptance, release approval, or blanket advisory clearance.

## Decision

The nine exact PyPI release JSON records checked below each returned the requested `info.version` and an empty `vulnerabilities` array. The source-limited disposition for each is `NO_KNOWN_MATCH_IN_CHECKED_SOURCES` (PyPI release metadata only).

The exact OSV queries have no returned response, and GitHub Advisory Database search pages did not expose readable, versioned advisory records. Neither source can be treated as clear. The complete installed dependency graph is also not retained as a CI artifact. Therefore the exact-version advisory acceptance criterion remains partial and issue #34 stays open. No package-specific advisory was confirmed applicable by the available PyPI evidence; this is not a finding of no vulnerabilities in OSV or GitHub Advisory Database.

## Revision-bound inventory and accepted remediations

- `go.mod` identifies `github.com/AliMoharramy/gh-reviewproof`, with language compatibility baseline `go 1.26.0` and no external Go module requirements. The language baseline is distinct from the selected build toolchain.
- PR #56 completed the CI Python runtime update to 3.12.16. Its exact-SHA post-merge push CI evidence is [run 49112065916](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49112065916).
- PR #57 selected Go 1.26.12 as the shared CI and proposed release builder. Its approved head was `149fcc1be821afeae7b2472a3a93bc39136e4815`; the merge commit and current base are `0554e95a9e968bb5cc549a424c14b400de018bf0`. Exact-SHA post-merge push CI [run 49119531755](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49119531755) succeeded.
- The earlier review's Go 1.27.4 release-builder observation is historical and was superseded by PR #57. Go 1.26.12 remains the selected builder in this assessment; this report does not change it or repeat the Go advisory review.
- ADR-020's GitHub CLI v2.103.0 `--no-refresh` feature floor remains a feature requirement, not an accepted security minimum. Supported patched minimum/current versions and native compatibility remain separate work tracked by #42.
- The workflow retains full-SHA pins for checkout, setup-go and setup-python; `contents: read`, `persist-credentials: false`, and `pull_request` plus `main` push triggers. It has no `pull_request_target` trigger or explicit secrets reference. Hosted runner image integrity and repository secret settings were not assessed here.

The unchanged validation manifest contains nine exact pins:

| Query ID | Distribution | Exact version |
| --- | --- | --- |
| PYPI-01 | `attrs` | `26.1.0` |
| PYPI-02 | `jsonschema` | `4.26.0` |
| PYPI-03 | `jsonschema-specifications` | `2025.9.1` |
| PYPI-04 | `referencing` | `0.37.0` |
| PYPI-05 | `rpds-py` | `2026.6.3` |
| PYPI-06 | `rfc3339-validator` | `0.1.4` |
| PYPI-07 | `rfc3987` | `1.3.8` |
| PYPI-08 | `six` | `1.17.0` |
| PYPI-09 | `typing-extensions` | `4.15.0` |

## Exact PyPI release queries

Each query was a version-specific `GET /pypi/{project}/{version}/json`. The current browser retrieval marked all nine endpoint pages “Crawled: today” on 2026-12-13. A parallel extraction request was recorded as `extract_dba687e570a8cbe2651caa0cadcbd9bb`. The PyPI API documentation describes release-specific JSON endpoints; it does not establish that its vulnerability field is a complete substitute for OSV or the GitHub Advisory Database.

| Query ID | Exact endpoint | Returned `info.version` | Returned `vulnerabilities` | Disposition |
| --- | --- | --- | --- | --- |
| PYPI-01 | [attrs 26.1.0 JSON](https://pypi.org/pypi/attrs/26.1.0/json) | `26.1.0` | `[]` | `NO_KNOWN_MATCH_IN_CHECKED_SOURCES` (PyPI only) |
| PYPI-02 | [jsonschema 4.26.0 JSON](https://pypi.org/pypi/jsonschema/4.26.0/json) | `4.26.0` | `[]` | `NO_KNOWN_MATCH_IN_CHECKED_SOURCES` (PyPI only) |
| PYPI-03 | [jsonschema-specifications 2025.9.1 JSON](https://pypi.org/pypi/jsonschema-specifications/2025.9.1/json) | `2025.9.1` | `[]` | `NO_KNOWN_MATCH_IN_CHECKED_SOURCES` (PyPI only) |
| PYPI-04 | [referencing 0.37.0 JSON](https://pypi.org/pypi/referencing/0.37.0/json) | `0.37.0` | `[]` | `NO_KNOWN_MATCH_IN_CHECKED_SOURCES` (PyPI only) |
| PYPI-05 | [rpds-py 2026.6.3 JSON](https://pypi.org/pypi/rpds-py/2026.6.3/json) | `2026.6.3` | `[]` | `NO_KNOWN_MATCH_IN_CHECKED_SOURCES` (PyPI only) |
| PYPI-06 | [rfc3339-validator 0.1.4 JSON](https://pypi.org/pypi/rfc3339-validator/0.1.4/json) | `0.1.4` | `[]` | `NO_KNOWN_MATCH_IN_CHECKED_SOURCES` (PyPI only) |
| PYPI-07 | [rfc3987 1.3.8 JSON](https://pypi.org/pypi/rfc3987/1.3.8/json) | `1.3.8` | `[]` | `NO_KNOWN_MATCH_IN_CHECKED_SOURCES` (PyPI only) |
| PYPI-08 | [six 1.17.0 JSON](https://pypi.org/pypi/six/1.17.0/json) | `1.17.0` | `[]` | `NO_KNOWN_MATCH_IN_CHECKED_SOURCES` (PyPI only) |
| PYPI-09 | [typing-extensions 4.15.0 JSON](https://pypi.org/pypi/typing-extensions/4.15.0/json) | `4.15.0` | `[]` | `NO_KNOWN_MATCH_IN_CHECKED_SOURCES` (PyPI only) |

Because every returned array was empty, PyPI supplied no advisory objects from which to record identifiers, affected ranges, fixed versions, or withdrawn status. Those fields are “no record returned by this endpoint,” not proof that no advisory exists in other sources.

## OSV and GitHub Advisory Database coverage

### OSV

The intended exact package checks are OSV `POST /v1/query` requests for the nine PyPI coordinates above. No completed exact response, server query identifier, advisory ID, range, fix, or withdrawn record is available. The historical review recorded an OSV query-batch DNS failure; an additional research transport attempt also ended before a response was received. Neither failure is vulnerability evidence. All nine OSV dispositions are `CHECK_UNAVAILABLE`.

The blocked route was not retried again. Completion requires an explicitly authorized network path that can return OSV's exact-version responses; source coverage must be recorded before interpreting applicability.

### GitHub Advisory Database

Package-name searches used the `ecosystem:pip` filter at [GitHub Advisory Database](https://github.com/advisories). The rendered pages showed aggregate counts for some searches, but the dynamic advisory rows failed to load; the available output did not identify versioned records. Aggregate counts are not package/version matches. The exact affected ranges, fixes and withdrawn status therefore remain unavailable. Disposition for each package: `CHECK_UNAVAILABLE` in this source.

The checked query form was the package name plus `ecosystem:pip`; the package pages are not an exact-version API result. No package is assigned `NOT_APPLICABLE_WITH_EVIDENCE` on this basis.

## Resolved graph, integrity and private reporting limits

- `validation/requirements-ci.txt` provides nine version pins, and the hosted CI log confirms those pinned requirements were installed. The workflow retains no complete machine-readable `pip freeze`, resolver report, lockfile, SBOM, or provenance artifact. The full resolved runtime environment graph is therefore not independently captured in this evidence.
- The manifest has no wheel hashes and the install does not enforce `--require-hashes`. Artifact integrity is tracked separately in #55; this audit did not change requirements or workflow behavior.
- The earlier public review recorded a sanitized Python runtime advisory concern. PR #56 updates the runtime to 3.12.16, but its withheld advisory-specific mapping remains private and is not reproduced here. Issue #37 is still open; the owner-confirmed private reporting route/contact remains unresolved. No sensitive details are posted in this report.
- No scanners were installed. The evidence does not verify package artifact integrity, index compromise status, every optional dependency, hosted runner state, or absence of unknown vulnerabilities. No exploit, malicious artifact, or credential exposure was observed.

## Acceptance mapping and bounded follow-up

| Acceptance area | Result |
| --- | --- |
| Revision-bound identity and exact pinned package inventory | Confirmed at base `0554e95a9e968bb5cc549a424c14b400de018bf0`; module identity and nine manifest pins recorded. |
| PyPI exact-version metadata | Nine version-specific records returned the exact versions with empty vulnerability arrays. Scope is limited to this source. |
| OSV exact-version coverage | `CHECK_UNAVAILABLE`; no response or query ID. |
| GitHub Advisory Database version applicability | `CHECK_UNAVAILABLE`; exact versioned records could not be inspected. |
| Full resolved dependency graph | Not present as a retained machine-readable CI artifact. |
| Sensitive/private finding disposition | Unresolved; #37 remains owner-controlled and open. |
| Workflow controls and Go builder | Existing controls retained; selected Go builder remains 1.26.12. |

Follow-up remains bounded to: (1) obtain exact OSV and GitHub Advisory Database results through an authorized readable path; (2) capture the resolved graph under the separately approved scope of #55; and (3) have the owner confirm the private reporting route in #37 before any sensitive finding is expanded publicly. No remediation issue was created. #34 is not closed by this partial evidence.

## Primary sources and records

- [PyPI JSON API documentation](https://docs.pypi.org/api/json/) and the nine version-specific release URLs in the table.
- [OSV exact-version query API](https://google.github.io/osv.dev/post-v1-query/) and [OSV data sources](https://google.github.io/osv.dev/data/). No successful exact query response was obtained.
- [GitHub Advisory Database](https://github.com/advisories). Dynamic query results were not readable during this assessment.
- [ADR-020](ADR.md) for the `--no-refresh` feature floor.
- [Issue #37](https://github.com/AliMoharramy/gh-reviewproof/issues/37), [issue #42](https://github.com/AliMoharramy/gh-reviewproof/issues/42), and [issue #55](https://github.com/AliMoharramy/gh-reviewproof/issues/55) for separate owner-controlled work.
