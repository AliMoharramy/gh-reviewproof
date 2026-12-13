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
