# ReviewProof — Acceptance test specification (M0.4)

> **Release amendment (2027-01-02).** [ADR-022](Alpha-release-decision.md) governs v0.1.0-alpha only. Synthetic structural checks, multi-model review, security controls, authenticated public inspection and native checks apply now. The independent human benchmark, full timing series and independent human security sign-off below remain mandatory before Beta. The original empirical gates are unfulfilled.

**Owner-ratified replacement**, not recovered original AT definitions. See [historical decision record](BASELINE-STATUS.md) and [current status](STATUS.md). Each case must record requirement IDs, fixture or live source, exact revision, command, environment, expected/actual results and PASS/FAIL/NOT RUN/BLOCKED. A suite is accepted only when all applicable cases pass and evidence is reviewed; a subset passing is not suite completion. Deferred AT-11 is excluded from alpha. Offline tests use synthetic data, fake clock/ports and httptest or fake gh; never real tokens. Release gates are cumulative. AT-09e has a pre-release owner approval component and a separate post-release registration handoff; membership or registration is not a prerequisite for alpha release.

## AT-01 — CLI, authentication and entry boundary
- 01a: --help / --version offline => 0, stdout only, development label; empty/unknown => 2, empty stdout.
- 01b: exhaustive C02 valid/invalid table; accepted target+options at C02 => inspect stub 1, empty stdout; malformed => 2 before any provider/subprocess. Fuzz target parsing.
- 01c: fake gh records exactly five args: auth token --hostname github.com --no-refresh; no shell or stdin; unsupported flag/nonzero/missing binary/timeout/empty/multiline/control/oversized output rejected with sanitized diagnostic and no report. No fallback or retry. Test earlier caller deadline and delayed resolver returning after expiry (no runner); context cancellation and controlled subprocess cleanup per ADR-021. Never use real credentials offline.
- 01d: visibility private/unknown/denied/malformed => no comments or file requests, no report; valid public fixture proceeds.
- 01e: failed stdout writer => 1; no panic, sanitized stderr; no claim that already-written bytes can be retracted.

## AT-02 — Collection, identity and platform state
- 02a: multi-page REST with roots/replies; exact count, original IDs/SHA and stable dedupe; repeated Link or conflicting IDs => partial; preserve collected valid records.
- 02b: GraphQL outer plus nested pagination; repeated/missing cursor and HTTP 200 errors => specific incomplete coverage; known values retained.
- 02c: join by node IDs not array order or legacy numeric ID alone; REST-only and GraphQL-only orphans retained; multiple roots/collisions partial; no silent drop.
- 02d: author reply true only for linked later reply by PR author; absent on complete known-author enumeration => false; missing author/incomplete absence => null; resolved/outdated null preserved.
- 02e: original range single/multiline and RIGHT/LEFT/mixed/file-level, missing original SHA, invalid range; conflict between sources or unambiguous hunk => reason and unknown; no head fallback.
- 02f: root/thread/record counts independently checked, including duplicate inputs; assert no silent omission.

## AT-03 — SHA, comparison and file identity
- 03a: equal full SHA, verified ancestor, behind/diverged/merge-base mismatch/abbreviated SHA; only expected relations definitive; no mutable refs.
- 03b: compare list sizes 299/300; absent target + verified equal bytes => unchanged; absent + different bytes => file_changed true/range unknown; truncation warning vs partial reason distinguished.
- 03c: immutable tree walk and regular blob modes; path/hash mismatch, truncated tree, symlink, submodule, LFS ambiguity, invalid base64, oversized/binary/unsupported CRLF => unknown; verify Git blob header/hash using bytes.
- 03d: 404 => not_found_or_hidden, never alone deletion; rename/removal metadata plus matching tree evidence => file classification, range unknown; fork unavailable => unknown, no fork search.
- 03e: same SHA/bytes still requires valid original anchor and file; independent file-level facts survive missing patch unless global consistency invalidates.

## AT-04 — Patch and correlation
- 04a: valid unified hunk with single/default and zero counts, multiple hunks, beginning/end insertion, no final newline; exact old context, new coordinates, totals and reconstructed head verified.
- 04b: malformed counts/positions/markers, overlapping/out-of-order, overflow, mismatched context, head or totals, truncated/absent patch, ambiguous EOF => no definitive range; fuzz parser with bounded inputs.
- 04c: anchor [20,25], removed [23,27] => overlap true, distance 0; removed [10,19] and [26,30] => false, distance 1, both ties; context unchanged; coalesce adjacent intervals.
- 04d: pure insertion at k=19,20,25 => adjacent for [20,25]; k=18,26 => not adjacent; insertion-only => distance null, overlap false, sorted boundaries; replacement additions do not become separate insertion boundaries.
- 04e: unchanged, overlap, insertion-adjacent, elsewhere, rename/remove and unknown precedence; changed/reverted endpoints not historical inference; repeated text alignment relative to selected diff only.
- 04f: all classifications keep semantic_verification unknown / requires_human_review true; unsupported data cannot yield range verdict.

## AT-05 — Domain and uncertainty invariants
- 05a: SHA/anchor/path/side validation and nullable bool round trip; nil/false/true distinct; unsupported retained with reason.
- 05b: independent file_changed may survive unknown range; unchanged implies false and empty known intervals; unknown range arrays null; invalid anchor not definitive even if bytes equal.
- 05c: head inconsistency clears structural verdicts; privacy/invariant failures produce no report; reason coverage preserved.
- 05d: pure domain import audit (stdlib only), verified patch fact types owned by domain; repeat same inputs produces same facts; fake ports/clock possible.

## AT-06 — Report, rendering and process contract
- 06a: validate complete and partial fixtures against Draft 2020-12 with date-time/URI checks and Go invariants; reject semantic claim, missing recheck field, bad counts, duplicate IDs, unsupported definite facts, invalid distances/ties, inconsistent head/reasons/filter.
- 06b: 0 complete/3 partial each emit exactly one report; 1 fatal/2 usage emit no report (writer failure exception); diagnostics stderr; tests for partial output write failure.
- 06c: unresolved filter retains false/null, omits true; reconcile selected+omitted=observed and records length; global coverage not erased by filter.
- 06d: stable sorted records/reasons/intervals and decimal string IDs, canonical source URLs, required nullable fields, no raw comments/patch/code/username; golden JSON/terminal/Markdown; only observation timestamps may differ.
- 06e: recheck equality/difference/null matches head consistency; thread_state_atomic=false; warning for potentially truncated compare with sufficient target evidence does not force partial; incomplete selected range does.
- 06f: unsupported schema version handled conservatively by consumers; no fix/approval/merge-safe wording; report documentation distinguishes endpoint net diff and mutable platform state.

## AT-07 — Security, transport and resource safety
- 07a: request log asserts fixed HTTPS api.github.com, TLS, REST GET and fixed GraphQL POST query, version/header contract; reject redirects, arbitrary hosts/paths, invalid pagination/userinfo/encoded separators; no proxy by default or mutation.
- 07b: canary token absent from stdout/stderr/logs/argv/files and raw errors; fake gh output bounded during capture (4096 raw bytes); reject script substitution (.bat/.cmd on Windows); no extra scopes, refresh, fallback or persistence; child GH_DEBUG and DEBUG removed, prompts/update notices/telemetry disabled (GH_TELEMETRY=false), conflicting Windows key variants neutralized, parent unchanged.
- 07c: mock 401/403/404/410/429/5xx, malformed response, unsupported API version; retry only transient reads and explicit rate limits, at most two, respect deadline/reset; no raw errors.
- 07d: every TDD cap exercised at boundary and over boundary with fake counters/time; oversized response rejected before decode, retained budget enforced, cancellation and overflow safe; auth context and 100ms configured WaitDelay tested with controlled subprocess, including descendant-held pipes; no claim blocked OS lookup/start is cancellable; no cursor loops/unbounded workers.
- 07e: malicious paths/comments/control/bidi/HTML/Markdown/prompt text rendered safely or excluded; JSON escaped, no untrusted execution, canonical links only; privacy change before output => fatal no report.
- 07f: review STRIDE T01–T12, dependency/CI/fixture inspection; all release blockers remediated and retested; record residual risk and unavailable independent reviewers honestly.

## AT-08 — Orchestration, consistency and performance
- 08a: fake providers with shared SHA/path groups => one acquisition per unique key, in-flight sharing when concurrent; no mutable thread or failure cache across attempts; no cross-run cache.
- 08b: stable head => matched; change => one restart if shared budget allows; second change or failed read => partial with cleared structural facts and accurate rechecked_head_sha; thread-only mutation never atomic.
- 08c: final visibility checked before output; private/unknown => fatal; reserve two requests and ten seconds on each attempt, count all requests/retries, do not restart without reserve; no deadline extension.
- 08d: benchmark five cold 100-thread runs (network excluded, median <=3s provisional); >=20 live runs <=30 threads and <=5 pairs, p95 <=15s provisional. Record raw duration/outcome for every attempted run, failures/rate limits separately, environment; define nearest-rank p95 on all elapsed attempt durations (including failures), report success-only separately; no speed claim absent measurements.

## AT-09 — Distribution and maintainability
- 09a: verified module identity, offline test/vet/race/build/format gates; dependency audit, SHA-pinned actions, read-only PR CI, no PR secrets or untrusted pull_request_target.
- 09b: clean cross-build five target OS/arch pairs with CGO_ENABLED=0; native smoke where available, record unavailable platforms, no claim cross-build is native execution.
- 09c: verify supported patched gh minimum (feature floor v2.103.0 with --no-refresh) and current gh versions; inspect non-secret help/flag capability and separately authorized native/auth behavior, no refresh or token disclosure; test these versions with actual clean extension install/help/version/inspect, verify asset naming and checksums; no production tag until owner release approval.
- 09d: docs show limitations, schema version policy, support/security contact, MIT for original material and reviewed upstream licenses; safe release job permissions, clean tag/draft prerelease verification.
- 09e: publication by owner only; registration handoff separately requires actual product URL, support email and terms review; never imply membership from draft or submission.

## AT-10 — Live contract and independent correctness
- 10a: separately authorized walking-skeleton smoke after C19, before C20; actual authenticated CLI and public PR, capture API/version/GraphQL fields, expected schema, outcome and limitations. No secret in evidence.
- 10b: >=30 controlled scenarios (include unsupported and boundary cases), actual Go engine vs independently constructed expected facts. Historical Python spike/11 roots/2 replays only contextual, not new acceptance results.
- 10c: held-out >=20 additional public PRs and >=50 supported independently labeled roots, stratify repositories, anchors and change types; labels independent of ReviewProof verdicts, disagreements adjudicated or marked ambiguous, publish sampling limitations.
- 10d: report supported denominator, definitive count, correct/incorrect definitive count, false definitive count, abstentions and correctness of abstention, unsupported/ambiguous counts, per-class agreement; zero observed false definitive in controlled and adjudicated held-out cases is release gate; no accuracy claim for unlabeled/ambiguous cases, no universal guarantee. Report useful coverage separately; all-unknown is not success.
- 10e: reproducible pinned public sources, capture timestamps, command/tool version, actual outcome and coverage; independent assessment and license review; no fixture copied without permission. No claim of user time savings or competitive superiority.

## AT-11 — Deferred providers / private repositories
Not alpha acceptance. Before implementation, approve new ADR, scope, threat model and dedicated parity/security suites for local Git or private data. Alpha must not claim either is supported; public-only rejection stays covered by AT-01/07. No tests marked passed for deferred features.

## Historical evidence status at proposal
C01 subset AT-01a and AT-09a reviewed at PR #2 and CI run 45870574378; Windows results reported, Linux logs independently reviewed. No suite in its entirety is declared passed. C01 output-failure test, robust formatting path handling and executable-level automated smoke are follow-ups, not retroactive blockers. All future cases remain planned; no new Go tests run by M0.4.
