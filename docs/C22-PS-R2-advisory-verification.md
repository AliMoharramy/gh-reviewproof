# C22-PS OSV follow-up on 2027-01-01

For [#34](https://github.com/AliMoharramy/gh-reviewproof/issues/34), [job 164525120836](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/53130320922/job/164525120836) completed nine exact-version OSV queries with nine requests. All nine returned complete, empty results. This resolves the earlier unavailable OSV coverage for these exact pins as of this run. The earlier attempts below retain their original dispositions.

| PyPI project | Version | OSV receipt |
| --- | --- | --- |
| attrs | 26.1.0 | EMPTY_COMPLETE |
| jsonschema | 4.26.0 | EMPTY_COMPLETE |
| jsonschema-specifications | 2025.9.1 | EMPTY_COMPLETE |
| referencing | 0.37.0 | EMPTY_COMPLETE |
| rfc3339-validator | 0.1.4 | EMPTY_COMPLETE |
| rfc3987 | 1.3.8 | EMPTY_COMPLETE |
| rpds-py | 2026.6.3 | EMPTY_COMPLETE |
| six | 1.17.0 | EMPTY_COMPLETE |
| typing-extensions | 4.15.0 | EMPTY_COMPLETE |

The temporary workflow at `0da5ee394c6265d675925c6f9399dc6d73a811f7` read [the requirements](../validation/requirements-ci.txt) from main `f10fb0bc734f951e8256e5a0c51b70e1dc55ea61` (manifest SHA-256 `126bea7e4244a7147953f1b2a72b221108237c21e43bb90516a7a3003d938428`). It used CPython 3.12.16 and the [historical corrected parser](https://github.com/AliMoharramy/gh-reviewproof/blob/c4b224f9b7d8d0dc05c6ec6cafffdf0aa320cc5f/validation/check_dependency_advisories.py), verified against SHA-256 `054e1843c2bdf18cd62490b6a2ea48a3e3666a870f697221a2c5a9620b39c146`. Synthetic response-shape, withdrawn-field and fail-closed checks passed before the queries.

The workflow called `read_and_validate_manifest` and `query_osv` directly for the nine declared pins. It did not install the packages or inspect an installed environment. Each `EMPTY_COMPLETE` receipt required complete coverage, zero records and a no-known-match disposition. The queries sent only public package coordinates to OSV. No GitHub Advisory Database or PyPI refresh was performed. These results do not cover the Go or gh toolchains, Actions, publisher provenance, future disclosures or final release clearance.

## Toolchain refresh for the same source, 2027-01-01

Use **GitHub CLI 2.108.0** as both the proposed patched minimum and current test candidate at this snapshot. This supersedes the older 2.106.x test proposal. It does not change the CLI contract or certify a supported version. Recheck the latest release before [#42](https://github.com/AliMoharramy/gh-reviewproof/issues/42) and split the matrix if the versions then differ.

- The [2.108.0 release](https://github.com/cli/cli/releases/tag/v2.108.0) includes the December 16 fixes. [GHSA-jxhj-jfw3-9f2v](https://github.com/cli/cli/security/advisories/GHSA-jxhj-jfw3-9f2v) covers codespace copy through 2.107.0. [GHSA-pm92-hqc9-6v6p](https://github.com/cli/cli/security/advisories/GHSA-pm92-hqc9-6v6p) covers script extension upgrade through 2.105.0. Both identify 2.108.0 as patched. Neither operation is part of the [token adapter](../internal/github/auth.go). The older 2.106.1 dispatch result remains historical.
- The [token manual](https://cli.github.com/manual/gh_auth_token) documents the no-refresh flag used by the adapter. Verify this capability on the actual binary before any credentialed acceptance. No login, token retrieval or live inspection was performed here.
- The [Go release history](https://go.dev/doc/devel/release) lists 1.26.12 as the latest 1.26 patch at review. Keep the reviewed builder for this source. The [main CI run](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/53130033169) passed all six jobs. No external runtime modules are declared in [go.mod](../go.mod).
- The [CI file](../.github/workflows/ci.yml) and both Python requirements files are unchanged from `1b32e1a9bfcc21d5919602ffbf6a7e2b3bda6d63`. All six action references use full commit IDs. Both checkouts disable credential persistence. CI uses read-only contents access with ordinary pull requests and pushes to main. The configuration review is separate from the following exact-version checks.

### GitHub Actions inventory

[Job 164526728607](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/53130828573/job/164526728607) at workflow revision `f95b5aa4cdde6e2e0af5b6aef864a8ac60b4f622` used public GitHub REST metadata without credentials on 2027-01-01. It resolved each release tag to a commit and compared it against the full workflow pin. It queried [global security advisories](https://docs.github.com/en/rest/security-advisories/global-advisories) with ecosystem `actions`, the exact package and numeric version, and separate reviewed and unreviewed filters. All six responses were complete empty lists.

| Action | Release | Commit matches CI | Reviewed records | Unreviewed records |
| --- | --- | --- | ---: | ---: |
| actions/checkout | v6.1.0 | Yes | 0 | 0 |
| actions/setup-go | v6.5.0 | Yes | 0 | 0 |
| actions/setup-python | v6.1.0 | Yes | 0 | 0 |

These are point-in-time database results. They do not authenticate release signatures or cover unpublished issues, bundled dependencies or runner image contents. Recheck before release.

---

# C22-PS-R2-R1 — OSV parser recovery attempt

- **Status:** `C22_PS_R2_R1_EXECUTION_BLOCKED`
- **Owner authorization:** [Issue #34 authorization comment](https://github.com/AliMoharramy/gh-reviewproof/issues/34#issuecomment-7679642739)
- **Approved base:** `7eece7ddae9d41f201a70bf109dd3541d513e64b`
- **Required starting HEAD:** `df9b7e256e93501e3de8ae2c9824a9fb9f789c2e`
- **Temporary correction commit:** [`c4b224f9b7d8d0dc05c6ec6cafffdf0aa320cc5f`](https://github.com/AliMoharramy/gh-reviewproof/commit/c4b224f9b7d8d0dc05c6ec6cafffdf0aa320cc5f), direct child of the required starting HEAD
- **Hosted workflow record:** [run 49163894923](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49163894923), event `push`, conclusion `failure`; GitHub returned no jobs for the run
- **Executed diagnostic source revision:** None. No hosted diagnostic step or OSV HTTP request ran.

The correction commit contained the parser fix, synthetic regressions and a purpose-bound `pull_request` synchronize gate. GitHub recorded a failed push-event workflow run with no jobs. The intended OSV-only diagnostic never started, so the one-shot recovery could not be established as specified. No retry or second trigger was made. The temporary workflow and script were removed from the final PR diff in the cleanup commit.

## Synthetic correction evidence

Before the fix, a synthetic OSV `{}` response became `CHECK_UNAVAILABLE` / `MALFORMED_RESPONSE`, and a matching record without `withdrawn` was classified as `not_reported` and inactive. After the fix, `python validation/check_dependency_advisories.py --self-test` passed the response-shape, pagination, withdrawn-field, package-identity and fail-closed regression cases. It verified that `{}` and `{"vulns": []}` are complete empty results, token-only pages continue pagination, and malformed/incomplete responses cannot become no-match results. An absent `withdrawn` field is treated as not withdrawn; an RFC3339 UTC timestamp is accepted; explicit `null` and malformed values are rejected under the OSV schema contract. See the [OSV query API](https://google.github.io/osv.dev/post-v1-query/) and [OSV schema](https://ossf.github.io/osv-schema/).

The local checks also passed:

- `python validation/check_dependency_advisories.py --verify-manifest --requirements validation/requirements-ci.txt` — 9 exact pins; local Windows raw-byte manifest SHA-256 `203bd1cde9a79cbaf9cec48fe37cdaa63d0a9eddaa36bc53eb81e31ada5c53f8`.
- In-memory Python syntax compilation — passed.
- Workflow guard static checks — passed.
- `git diff --check` — passed on the final documentation diff.

`python -m py_compile` could not create `validation\\__pycache__` on this Windows worktree and returned `[WinError 5] Access is denied`; the in-memory syntax compilation passed. The manifest itself was not changed. The historical hosted Linux manifest digest remains `126bea7e4244a7147953f1b2a72b221108237c21e43bb90516a7a3003d938428`.

## OSV package dispositions after the blocked recovery

No new source result was collected. Each package retains its historical OSV `CHECK_UNAVAILABLE` disposition because the original nine HTTP 200 response bodies were not retained and the recovery query did not execute.

| Package | Exact version | New recovery result | Retained historical OSV disposition |
| --- | --- | --- | --- |
| attrs | 26.1.0 | Not queried | `CHECK_UNAVAILABLE` |
| jsonschema | 4.26.0 | Not queried | `CHECK_UNAVAILABLE` |
| jsonschema-specifications | 2025.9.1 | Not queried | `CHECK_UNAVAILABLE` |
| referencing | 0.37.0 | Not queried | `CHECK_UNAVAILABLE` |
| rpds-py | 2026.6.3 | Not queried | `CHECK_UNAVAILABLE` |
| rfc3339-validator | 0.1.4 | Not queried | `CHECK_UNAVAILABLE` |
| rfc3987 | 1.3.8 | Not queried | `CHECK_UNAVAILABLE` |
| six | 1.17.0 | Not queried | `CHECK_UNAVAILABLE` |
| typing-extensions | 4.15.0 | Not queried | `CHECK_UNAVAILABLE` |

The historical diagnostic [run 49152497504](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49152497504) remains unchanged: 9 completed GitHub-reviewed queries, 9 completed GitHub-unreviewed queries, 9 completed PyPI queries, and 9 unavailable OSV queries. The failed run 49163894923 is a workflow record without a diagnostic job; it does not add a second advisory diagnostic execution or alter historical evidence.

Private reporting remains owner-controlled and unresolved under #37. Artifact integrity remains separate and unassessed under #55. Issue #34 stays open. This record does not claim blanket vulnerability clearance, private reporting acceptance, or release approval.

---

The original historical R2 snapshot follows with its results preserved. Its dated authorization and trigger statements describe the state at that time; the later authorization and blocked recovery are recorded above.

# C22-PS-R2 - Hosted Exact-Version Advisory Verification

- **Disposition:** C22_PS_R2_PARTIAL_EVIDENCE_READY
- **Owner authorization:** [Issue #34 authorization comment](https://github.com/AliMoharramy/gh-reviewproof/issues/34#issuecomment-7677676921)
- **Draft PR:** [#59](https://github.com/AliMoharramy/gh-reviewproof/pull/59), remains open and in draft
- **Approved base:** 7eece7ddae9d41f201a70bf109dd3541d513e64b
- **Diagnostic source revision:** 57ad22ab0805beebb8ffb79bc2369645772d6452
- **Hosted run:** [Advisory diagnostic run 49152497504](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49152497504), attempt 1 of 1, completed successfully
- **Assessment timestamp:** 2026-12-13 19:20:12 UTC (22:50:12 Asia/Tehran)
- **Runtime:** GitHub-hosted ubuntu-latest, Linux x86_64, CPython 3.12.16, pip 25.0.1
- **Manifest:** validation/requirements-ci.txt; nine direct pins; hosted raw-byte SHA-256 126bea7e4244a7147953f1b2a72b221108237c21e43bb90516a7a3003d938428

The run completed the inventory and all bounded requests, but OSV's nine HTTP 200 responses failed response validation. The other 27 source queries completed with zero records. This is partial source coverage, not an advisory clearance.

## Installed validation environment

The fresh Python 3.12.16 virtual environment installed all nine manifest pins at their exact expected versions. pip inspect 25.0.1 was captured, pip check passed with exit code 0, dependency metadata parsing had zero issues, the graph was complete, and there were no unresolved active requirements or inventory warnings. Bootstrap pip 25.0.1 is reported separately from the validation packages.

The resolved direct packages and dependency edges were:

- attrs 26.1.0
- jsonschema 4.26.0 -> attrs, jsonschema-specifications, referencing, rpds-py
- jsonschema-specifications 2025.9.1 -> referencing
- referencing 0.37.0 -> attrs, rpds-py, typing-extensions
- rfc3339-validator 0.1.4 -> six
- rfc3987 1.3.8
- rpds-py 2026.6.3
- six 1.17.0
- typing-extensions 4.15.0

The referencing -> typing-extensions edge was active under python_version < 3.13 on this Python 3.12.16 runner. The jsonschema format extras were not selected.

## Exact-version source results

The diagnostic used 36 HTTP requests total: one page for each of nine packages in each of four checks. Each request had a 10-second timeout; the run limits were 90 requests, five pages per query, 2 MiB per response, and 600 seconds total.

| Package | Version | OSV | GitHub reviewed | GitHub unreviewed | PyPI |
| --- | --- | --- | --- | --- | --- |
| attrs | 26.1.0 | CHECK_UNAVAILABLE | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES |
| jsonschema | 4.26.0 | CHECK_UNAVAILABLE | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES |
| jsonschema-specifications | 2025.9.1 | CHECK_UNAVAILABLE | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES |
| referencing | 0.37.0 | CHECK_UNAVAILABLE | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES |
| rfc3339-validator | 0.1.4 | CHECK_UNAVAILABLE | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES |
| rfc3987 | 1.3.8 | CHECK_UNAVAILABLE | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES |
| rpds-py | 2026.6.3 | CHECK_UNAVAILABLE | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES |
| six | 1.17.0 | CHECK_UNAVAILABLE | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES |
| typing-extensions | 4.15.0 | CHECK_UNAVAILABLE | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES | NO_KNOWN_MATCH_IN_CHECKED_SOURCES |

All nine OSV queries used POST /v1/query with the exact PyPI package and version. Each returned HTTP 200, but the response was classified MALFORMED_RESPONSE and marked invalid; each OSV result is therefore unavailable, not an empty-result finding. The sanitized run output intentionally omits response bodies, so it does not identify which response field or media-type check failed.

All 18 GitHub Advisory Database queries (reviewed and unreviewed) used exact package@version filters, returned HTTP 200, completed pagination, and reported zero records. All nine exact-version PyPI release metadata queries returned HTTP 200, completed, and reported zero vulnerability records. The 27 NO_KNOWN_MATCH_IN_CHECKED_SOURCES dispositions apply only to those completed source queries. The run recorded nine CHECK_UNAVAILABLE results, 27 source-specific no-match results, and no confirmed advisory records.

## Limits and follow-up

- OSV response validation remains unresolved. Investigating or changing the parser and making another hosted diagnostic attempt requires separate authorization; this task used its single authorized attempt.
- Checked-source results do not cover unknown vulnerabilities or every advisory database. They do not establish package-index compromise, artifact integrity, exploitability, or repository-specific runtime applicability.
- Private reporting remains unconfirmed and owner-controlled under issue #37. No sensitive repository-specific applicability analysis was emitted.
- Artifact integrity remains separate and unassessed under issue #55.
- Issue #34 remains open. This record does not claim blanket advisory clearance, private reporting acceptance, or release approval.
- The post-run follow-up changes documentation only. The workflow listens only to pull_request opened and excludes documentation paths, so the update does not request another diagnostic execution.

The hosted digest above is for the Linux checkout bytes. The local Windows worktree's CRLF bytes produced SHA-256 203bd1cde9a79cbaf9cec48fe37cdaa63d0a9eddaa36bc53eb81e31ada5c53f8 during preflight; converting its CRLF line endings to LF matches the hosted digest and Git blob. The manifest content and nine pins were not changed.
