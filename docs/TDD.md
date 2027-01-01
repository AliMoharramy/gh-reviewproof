# ReviewProof — Technical Design Document

> **Release amendment (2027-01-02).** [ADR-022](Alpha-release-decision.md) governs v0.1.0-alpha only. Synthetic structural checks, multi-model review, security controls, authenticated public inspection and native checks apply now. The independent human benchmark, full timing series and independent human security sign-off below remain mandatory before Beta. The original empirical gates are unfulfilled.

**Version:** 1.1 (M0.1 amendment; bounded bootstrap approved) | **Date:** 2026-11-26 | **Release:** v0.1.0-alpha

**Status:** approved baseline and subsequent owner-ratified M0.4 replacement [PRD](PRD.md); original PRD remains missing. C01–C19 and AT10A-F01 are merged, with no released CLI and no accepted live walking-skeleton or independent accuracy benchmark yet. See [current status](STATUS.md) for implementation and verification evidence. Historical context: prior Python spike (29 tests), live connector study (11 roots, six file/version pairs, two local replays). Implementation acceptance does not imply production approval. The technical contracts below remain unchanged.

## 1. Architecture and dependency boundaries

Single process, one invocation, no database, server, AI, telemetry, automatic updates or repository writes. Remote-first evidence acquisition; all correlation and rendering on the user's machine. P0 public GitHub.com PRs only, RIGHT-side inline anchors; private, LEFT, local Git, verified rename mapping, cross-file/AST and history reconstruction deferred. A public PR from a fork is supported only if both immutable file versions can be retrieved through the validated base repository; no automatic fork search. Unknown is a result, not an exception to hide.

```mermaid
flowchart TD
  U[gh reviewproof inspect] --> C[cmd / CLI]
  C --> A[application Inspect use case]
  A --> P[ports: PRSource, ComparisonSource, BlobSource]
  P --> G[github adapter: REST + GraphQL]
  G --> H[GitHub API]
  A --> E[domain / evidence]
  A --> D[patch parser / verifier]
  D --> E
  A --> M[report model / invariants]
  M --> O[terminal / JSON / Markdown]
  G --> K[auth: gh auth token]
```

Dependency rule: domain imports standard library only, never CLI, HTTP, credentials, JSON renderer or GitHub response DTOs. Application imports domain and port interfaces, never concrete provider. Adapters implement ports and translate external DTOs, preserving null/absent vs false. Composition root wires adapters. Domain owns PatchResult/VerifiedPatch fact types; patch imports domain and returns verified facts. Application invokes patch verification before pure correlation; domain never imports patch. Report model owns public schema, not GitHub DTOs. Shared request budgets and per-run memo live in application/adapter, not domain. No background tasks. No runtime third-party dependencies proposed; stdlib flag parsing, net/http, encoding/json, encoding/base64, crypto/sha1 (Git identity only, not authentication), context, time. Production runtime requires gh; Git and Python only development/replay dependencies.

```
gh-reviewproof/
  main.go                  # extension entry / composition root
  go.mod
  internal/cli/            # command, flag/target parsing, exit mapping
  internal/app/            # inspect orchestration, selection, budgets, cache
  internal/domain/         # anchors, immutable identities, evidence facts
  internal/ports/          # provider and clock interfaces
  internal/github/         # HTTP, auth, REST, GraphQL, normalization
  internal/patch/          # strict unified diff parse and replay
  internal/report/         # wire DTOs, invariant checker, rendering
  schemas/report-v0.1.0.json
  testdata/                # synthetic cases; public metadata with attribution
  docs/PRD.md
  docs/TDD.md
  docs/ADR.md
  docs/THREAT-MODEL.md
  .github/workflows/ci.yml
  .github/workflows/release.yml
  README.md LICENSE SECURITY.md CONTRIBUTING.md CHANGELOG.md
```

Go toolchain and release-builder policy:

- **Go module language baseline:** `go.mod` declares `go 1.26.0`. This remains unchanged.
- **CI builder (verified):** Go `1.26.12`, pinned as the exact setup-go version with `GOTOOLCHAIN=local`. Hosted CI at the reviewed main revision recorded `go version go1.26.12 linux/amd64`; source checks and matrix evidence are in [C22PS-F02 remediation](C22PS-F02-remediation.md).
- **Selected future release builder:** Go `1.26.12`, matching the existing CI builder. Go 1.26 and 1.27 are the two supported major releases as of the assessment date, and Go 1.26.12 is the latest 1.26 patch release with the December 8, 2026 security fixes. Recheck support and security status before every release candidate; this is not a permanent vulnerability-free claim.
- **Historical design-environment observation:** Go `1.23.2` was recorded in the original design environment on 2026-11-26. That historical observation is not the selected builder and is not evidence for the later hosted builds.
- **Build boundary:** Hosted CI has verified source builds, native Linux CLI smoke, and five cross-builds. It has not produced or published release packages. Cross-compilation does not establish native execution or release-artifact integrity.
- **Patch maintenance:** Pin exact Go toolchain versions. Before producing each release candidate, recheck official support, security releases and the Go vulnerability database; prefer the same supported patched version for CI and release. Any future version change requires explicit review and regression verification.
- **GitHub CLI compatibility:** ADR-020 documents GitHub CLI `v2.103.0` as the feature floor for `gh auth token --no-refresh`. This records flag capability; it does not set a security minimum. Verify the supported patched minimum and current version with native compatibility checks before release, and raise the supported minimum if those checks require it.
- **Dependencies and module identity:** Do not introduce an additional dependency without ADR review. The confirmed module and repository identity is `github.com/AliMoharramy/gh-reviewproof`.

## 2. Interface contracts

Illustrative Go signatures (types detailed below; implementation deferred):

```go
type PRSource interface {
    GetPR(ctx context.Context, target Target) (PRIdentity, error)
    ListReviewComments(ctx context.Context, target Target) (Collection[ReviewComment], error)
    ListReviewThreads(ctx context.Context, target Target) (Collection[Thread], error)
}
type ComparisonSource interface {
    Compare(ctx context.Context, repo Repo, original, head SHA) (Comparison, error)
}
type BlobSource interface {
    ReadFile(ctx context.Context, repo Repo, commit SHA, path RepoPath) (FileVersion, error)
}
// Core must be a pure function: no network, auth, time or process calls.
func Correlate(anchor Anchor, relation Relation, old, head FileVersion, patch PatchResult) Evidence
```

Collection contains items, complete/partial flag, counts, typed issues and capture timestamps. Return usable items plus issue on partial page; no swallowed errors. A comparison contains requested SHA pair, returned base/merge-base, status, ahead/behind, list coverage, per-file metadata and optional patch. FileVersion contains identity, state, byte payload when verified, line count and blob hash. Errors distinguish not_found_or_hidden from confirmed deletion. Never equate 404 with absence. Provider may return both observations and limitations. Ports must permit fake provider and fake clock. Avoid broad API client methods allowing arbitrary endpoints or GraphQL operations.

### Domain vocabulary

- `Target`: canonical owner/repo (validated ASCII components), positive PR integer; identity comparison case-insensitive, output canonical casing from API.
- `PRIdentity`: PR number, canonical URL, state (open/closed/merged), author login nullable, public visibility confirmed, full 40-hex head SHA and observation time. Read repository visibility separately; fail closed for private/unknown visibility before reading comments.
- `Anchor`: original commit, comment commit, path, side/start side, subject type, original inclusive start/end. Single line => start=end. LEFT/mixed/file-level/missing range => unsupported, retained in report. Use REST original fields, reconcile GraphQL where available. If both provide anchor path/side/range values that disagree after documented normalization, mark identity_conflict and range unknown; do not choose one silently. Missing corroboration is not a conflict; retain only independently sufficient facts. Original commit never substituted with current head. Validate supplied diff_hunk consistency when unambiguous; do not infer unsupported anchors from it. IDs as decimal strings in wire format to prevent JS integer precision loss; graph node IDs as opaque strings. Never use head as fallback original.
- `PlatformState`: nullable resolved/outdated/reply observations. Replies counted only if authored by PR author after root, linked by parent identity; false only on complete, unambiguous enumeration with known author. True can survive partial collection if confirmed. Missing author => null.
- `Evidence`: independent nullable file_changed, direct_overlap, nearest_changed_old_line_distance, closest changed intervals and insertion boundaries; classification is descriptive summary only. Semantic always unknown. `Provenance`: provider, method, SHA, blobs, endpoint names, source URLs, capture intervals and coverage.

## 3. CLI / input / lifecycle

`gh reviewproof inspect <target> [--format terminal|json|markdown] [--unresolved]` plus `--help`, `--version`. Accept options after target (stdlib flag default stops at non-flag; implement strict token parser or rearrange only recognized flags). Accept exact HTTPS github.com/owner/repo/pull/N (optional single trailing slash) or owner/repo#N; reject query, fragment in URL, userinfo, port, non-ASCII owner/repo, dot/dotdot, encoded separators, zero/overflow, extra args, other host. Normalize only after validation. No cwd inference. Validate path components separately for API construction: no empty/./../NUL/control, no leading slash, escape each segment once; do not use filesystem paths. Preserve allowed Unicode filenames; invalid UTF-8 unsupported. No arbitrary user endpoint flags. Build canonical URLs from validated inputs, not returned links. Help/version offline. Auth non-interactive. Stdout exactly one report for 0/3; stderr sanitized diagnostics; fatal 1 and usage 2 have empty report stdout except unavoidable partial bytes when an output writer fails. Output failures fatal; never claim a valid report on write failure. For 3 keep partial result with reasons. Never imply exit 0 means safe merge.

## 4. GitHub adapter and auth

Use `exec.CommandContext` with fixed argv `gh auth token --hostname github.com --no-refresh` (ADR-020/021), no shell, one attempt, no fallback, login, refresh or extra scopes. Resolve from trusted local installation/PATH; reject relative/cwd substitution and Windows .bat/.cmd. Force GH_PROMPT_DISABLED=1, no stdin, strip GH_DEBUG and legacy DEBUG, force GH_NO_UPDATE_NOTIFIER=1, GH_NO_EXTENSION_UPDATE_NOTIFIER=1 and GH_TELEMETRY=false; deduplicate controlled keys (case-insensitive on Windows), no parent environment mutation. Capture at most 4096 raw stdout bytes during execution, cancel on overflow, discard stderr and reject blank/multiline/control/oversized output (one visible-ASCII opaque token, optional single LF/CRLF). Never echo raw output/errors or put the retrieved token in args, logs, report, new environment variables or files. Existing gh authentication environment or credential store remains permitted; no new store or automatic credential update. Store only in process memory; clear captured bytes/references when done (Go cannot guarantee zeroization). Unsupported flag or execution failure is fatal, no fallback. A stored expired/revoked token may still be returned without refresh; C05 validates format only, C06 handles server rejection without retry/refresh. Token is potentially write-capable; enforce read-only capability by fixed methods, not assumed scope. Trusted gh implementation/OS assumed, not sandboxed. Verify actual authorization and supported patched gh minimum/current before release.

Authentication context starts at entry with a five-second maximum, preserving shorter caller deadlines. Check expiry/cancellation before and after synchronous resolution and before invoking the process runner. Context cancels the direct child; configure WaitDelay=100ms for bounded pipe cleanup. No unbounded resolver goroutines, no arbitrary descendant termination claim. Trusted responsive local filesystem/PATH and OS process startup/termination are assumptions: context cannot interrupt every OS syscall, and cleanup/scheduling may extend return time. This is not a hard wall-clock guarantee. See ADR-021; shared orchestration limits remain unchanged.

HTTP client fixed `https://api.github.com`, TLS verification enabled, reject redirects (including same host; surface actionable canonical target issue), no cookies, no proxy by default in alpha; corporate proxy support deferred rather than sending tokens to an unreviewed proxy. Explicit User-Agent ReviewProof/version, Accept application/vnd.github+json, REST version `2026-03-10`. GraphQL uses fixed POST queries and typed variables only, not arbitrary user query. No mutation endpoints or generic URL fetch in exported ports. REST GET only; GraphQL POST query only. Do not reuse returned download_url or follow links to arbitrary hosts. Validate all pagination URLs against exact endpoint path, host/scheme and allowed pagination params. No user-supplied auth headers.

| Operation | Endpoint / purpose | Handling |
|---|---|---|
| public check | GET /repos/{owner}/{repo} | require private=false and visibility=public if provided; no repo content on failure |
| PR identity | GET /repos/{owner}/{repo}/pulls/{n} | capture head, user, state/merged; repeat at end |
| REST roots/replies | GET /repos/{owner}/{repo}/pulls/{n}/comments?per_page=100 | Link rel=next; all pages, dedupe node_id/database ID, detect collisions |
| GraphQL thread flags | POST /graphql fixed ReviewThreads query | outer cursor and per-thread nested comment pagination; check errors even HTTP 200 |
| compare | GET /repos/{owner}/{repo}/compare/{original}...{head}?per_page=1&page=1 | file list first page only, maximum 300; require returned base/merge-base match original, status ahead and behind_by=0 |
| read file | GET /repos/{owner}/{repo}/contents/{encoded_path}?ref={fullSHA} | require regular file, bounded base64, validate blob SHA; no raw redirect |
| optional blob validation | GET /repos/{owner}/{repo}/git/blobs/{blobSHA} | only if previously validated file metadata identifies exact blob; no guessed ref, size cap |

Contents API may return symlink target as file (not trustworthy as regular-file evidence by itself). Require immutable tree-entry check using GET /repos/{owner}/{repo}/git/commits/{sha} then non-recursive GET /repos/{owner}/{repo}/git/trees/{tree_sha} traversing exact path; only regular blob mode 100644/100755, exact hash match; symlink 120000/submodule 160000 or truncated tree => unknown. Use cached tree lookups by SHA. Blob sha verification uses Git object header `blob <byte length>\0` plus exact bytes; not a cryptographic authenticity guarantee. No need to retrieve upstream file content if unsupported anchor or unverified ancestry. For same original/head SHA still validate file and anchor before saying unchanged.

### GraphQL queries

Versioned constants in source; use `first: 50` and `comments(first: 50)` with nested pageInfo. Fields: repository(owner,name) pullRequest(number) { id headRefOid reviewThreads(first:50,after:$cursor) { nodes { id isResolved isOutdated path subjectType diffSide startDiffSide originalLine originalStartLine comments(first:50) { nodes { id databaseId author { login } createdAt replyTo { id } } pageInfo { hasNextPage endCursor } } } pageInfo { hasNextPage endCursor } } }. Verify actual field availability through live contract test (schema can evolve). Nested query: node(id:$threadID) as PullRequestReviewThread, comments(first:50,after:$cursor) same fields/pageInfo. REST original IDs are primary anchor source. Do not use GraphQL databaseId as only join (legacy integer range). If GraphQL returns field errors, retain demonstrably valid portions and mark affected fields unknown, do not pretend enumeration complete. Fixed query strings validated in contract tests. Root selection uses explicit replyTo linkage, not array order alone; conflicting multiple roots => partial, retain records. REST roots (in_reply_to_id absent/null) joined to thread root by node ID; if REST lacks root, keep GraphQL orphan; if GraphQL lacks state, keep REST orphan. Conflict never silently deduplicated. Count logical records separately from observed thread IDs/REST roots.

### Consistency and failure policy

Read identity H1, acquire REST/GraphQL, correlate pinned SHA, re-read H2. If H1 != H2 discard attempt and restart at most once within total deadline; on repeat change return last pinned attempt as partial (`head_changed`) without definitive structural conclusions (clear evidence, retain source state, document observed head in rechecked_head_sha). If final read fails return partial and clear evidence. Matching head means only matching observed heads, not transactionally consistent comments/threads or PR metadata; ABA movement cannot be excluded. Recheck repository visibility before final output (visibility can change; no atomic claim); if private/unknown, fail closed without content. Timebox 60s overall, 10s request, 5s auth context (ADR-021 semantics), max 150 HTTP requests incl retries, 2 concurrent file workers, 500 threads, 2000 comments, 50 distinct comparison pairs, 100 file groups, 1MiB decoded file, 2MiB patch, 8MiB response, 32MiB retained payload budget. These are proposed safety caps; benchmark to tune. Reserve at least 2 HTTP requests and 10 seconds of the shared deadline for the final head and visibility reads on each attempt (no retries in reserved finalization unless remaining budget allows). Stop ordinary acquisition before either reserve is consumed. Restart only if both a new attempt and finalization fit the original budget; otherwise return partial with structural evidence cleared. Unknown visibility is fatal with no report. Check context at loop boundaries and memory budget before allocation; use limit+1 reads, overflow-safe line arithmetic. No unbounded goroutines. If cap reached, preserve partial counts/reasons. Retry idempotent reads at most twice for transient 5xx/network and 429 or explicitly rate-limited 403 only, exponential bounded jitter, honor Retry-After/rate reset if fits remaining deadline (otherwise stop); 401/404/general 403/410/validation errors no retry. REST page loops must detect repeated URLs/cursors and mismatched IDs. Record actual request counts/latencies, never raw request headers/body or response error text. No external telemetry.

## 5. Evidence algorithm (normative)

Use full 40-hex SHA values; no abbreviated refs, mutable branch names or merge-base substitution. Relationship is identical only when SHA equality; ancestor only when response base and merge_base equal original, status ahead and behind_by=0; otherwise unknown with reason. A compare list of 300 entries is potentially truncated (even if exactly 300); smaller list is `not_truncated_observed`, never proof of global completeness. For target absent from list, read both immutable file versions; only identical bytes with validated file identity can establish unchanged; differing bytes without complete selected patch means file_changed=true but range unknown. Confirm rename/deletion only if listed with matching old path and appropriate immutable tree evidence; range remains unknown in P0. Handle non-regular files as unknown.

Patch verification: decode strict UTF-8 (no NUL, reject CR except consistent CRLF handling; P0 accepts LF UTF-8 only, CRLF unknown unless explicitly normalized under a later method). Preserve trailing newline state separately. Split lines losslessly. Validate anchor start/end in original text. Parse only per-file unified hunks `@@ -a[,b] +c[,d] @@`; default count 1, allow zero-count boundaries. Reject malformed, overlapping, out-of-order hunks, invalid counts/positions or unexpected markers. Check both old/new starts against cursor positions (zero-length range is boundary), old context and deleted text exactly match immutable original. Copy untouched spans; process ` ` context, `-` deletion, `+` insertion and explicit no-newline marker only where valid; if EOF metadata ambiguous, unknown. Reconstruct full head lines, compare against independently retrieved head, compare total additions/deletions against metadata. Verify newline/encoding separately; never label byte verification when only line reconstruction checked. If equal bytes, no patch needed. If patch absent/truncated/mismatched, no range verdict; file_changed may be independently known. Validate original range even when unchanged. Multiple valid alignments can exist, so evidence relative to provider's selected diff, not unique attribution.

Collect actual removed OLD line numbers (context is not change), coalesce adjacent into sorted non-overlapping inclusive intervals. Group contiguous edits until context; insertion-only groups yield insertion boundary k (0 before first line, k after old line k). Replacement blocks already have removed intervals; do not pretend their additions are independently anchored. Record all pure insertion boundaries within supported file, sorted unique. For original interval [s,e] and deletion interval [a,b], distance d=max(0, a-e, s-b). Direct overlap iff d=0 for any interval. Nearest distance=min(d) or null if no deletions; include all tied closest intervals. For insertion boundary k, adjacent/interior iff s-1 <= k <= e. Insertion distance tracked separately; proximity label uses old-line deletion distance (display default 3). No threshold-based semantic claims. Class precedence: unknown if invalid/unsupported; confirmed removed/renamed (range unknown), unchanged, direct overlap, adjacent insertion, elsewhere. A file changed with missing patch remains unknown classification, not elsewhere. File-level evidence independent of range. Semantics always unknown/human required. No historical or cross-file inference; changed-and-reverted endpoints may be unchanged.

Per-run cache: key (canonical repo, original SHA, head SHA) for compare, (repo, commit SHA, path) for immutable file, (repo, original, head, path, algorithm version) for verified interval set; don't cache rate limits/errors across attempts; share in-flight results, discard state after retry except immutable verified data; never cache mutable thread state. Compute intervals once per file; per-anchor O(number of intervals), sufficient bounded alpha; optimize with binary search only after benchmarks. Request budget includes tree traversals; no silent fallback to unverified data.

## 6. Report and invariants

Formal contract: `../schemas/report-v0.1.0.json`. Schema version independent of tool version. Example files are synthetic fixtures, not live output. Validate exact shape, then cross-field invariants in `internal/report/validate.go` (JSON Schema alone cannot enforce arithmetic or relationship constraints). Output IDs decimal strings; full SHA lowercase. Null vs false: false only on sufficient valid observations. Unknown reason enum is extensible across schema versions; consumers must reject unsupported versions or treat unknown conservatively. Unknown requires specific reason; don't use empty arrays to mean not observed if unavailable. Invariants: range start<=end; valid anchor for definitive range; valid original/head and ancestry; verified patch or identical bytes for structural observations; direct_overlap iff any removed interval overlaps for verified supported ranges (false with no deletions even when distance is null), closest intervals tie and sorted; adjacent insertion consistent with boundaries; unchanged file implies file_changed=false/direct_overlap=false/no deletions; unknown can retain independent file_changed; resolved and outdated never imply semantics. Head inconsistent => all structural verdicts unknown. Counts: selected+omitted=observed records, len(records)=selected, unique record_id, full collection counts separate. Filter unresolved after analysis; include null resolved. Partial report if any required selected observation missing OR collection/global consistency incomplete; truncated comparison list alone not partial if selected target evidence complete, but warning mandatory in coverage.warnings; use comparison_truncated reason only when missing selected evidence. rechecked_head_sha is required and nullable; matched_on_recheck requires equality to head_sha, changed requires a different valid SHA, unverified requires null. Per-record range unsupported => exit 3 even if file-level verified. Report reason scope includes global and record-specific limitations. Stable record ordering by path, start, comment ID lexicographically (numeric IDs stored as strings), graph ID as tiebreaker; sort reasons and intervals. Generated timestamp not part of deterministic evidence. No comment bodies, code excerpts, credentials, raw patch, reply text or usernames in default report. Sanitized path and generated canonical link in human formats; JSON remains lossless where valid and escaped; downstream consumers treat values as untrusted data. No auto-resolve, fix, approve, merge or CI pass signal.

## 7. Observability, error handling and security

Typed error codes map to safe user-facing text. Include reason, source endpoint class, status (if known), coverage scope, retry count; no raw response text. Distinguish invalid input, auth missing, forbidden, not_found_or_hidden, rate_limited, transient, api_version_unsupported, invalid_response, limit_exceeded, inconsistent_snapshot. Fatal pre-identity errors no report. Once identity valid, preserve trustworthy partial report unless privacy/security/invariant failure. Exit codes per PRD 0/1/2/3. No panics for input; cancellation ends bounded work, fatal if cannot produce valid report. Terminal text escapes C0/C1, DEL, bidi and escape sequences; Markdown use literal escaped text (no HTML, no untrusted links), cap lengths. JSON escape HTML and control chars; output reports may contain public repo metadata, protect exports. Threat model in separate document.

## 8. Test and release design

Test-first for pure domain/patch: table-driven synthetic fixtures for all cases, fuzz parser/target/normalizer, `go test -race ./...`, `go vet ./...`, `go test ./...`, contract checker against schema, deterministic golden output. Use httptest server with injected transport only in test (production endpoint fixed); no live secrets in fixtures, no mutations; assert method/path, auth redaction, pagination host/path, GraphQL queries, 200+errors, partial pages, rate limits, limits, identity mismatch, visibility. Mock gh fixed executable in tests, never run untrusted repo script. Real previous observations as attributed metadata regression cases; independent labels for new live cohort per PRD. Python spike remains historical oracle for common cases, differences documented (strict remote proof may abstain more). No fixture code copied to public repo without license review. Coverage target >=85% core statements as diagnostic, not correctness proof; full assertions for all P0 acceptance cases. 30 controlled scenarios minimum; 20 additional real PRs, >=50 independently labeled supported comments. No claim of superiority until counterbalanced competitor/user tests. Benchmark cold median of five 100-thread runs <=3s excluding network; p95 <=15s over >=20 live runs (<=30 threads <=5 file/baseline pairs) provisional; include failures, rate-limited separately, hardware/toolchain/network. Test matrix Linux amd64/arm64, macOS arm64/amd64, Windows amd64; cross-compile all and smoke native available runners (unsupported/unavailable runners documented, do not claim tested). gh minimum/current tested, Go supported release builder pinned. No external package install for runtime, CGO_ENABLED=0. Proposed release asset names include extension prefix (gh-reviewproof-linux-amd64, gh-reviewproof-linux-arm64, gh-reviewproof-darwin-amd64, gh-reviewproof-darwin-arm64, gh-reviewproof-windows-amd64.exe); verify against official gh extension installation behavior in M2 before tag. CI least privilege contents:read, separate release job contents:write only on protected tag/manual approval, pinned action SHAs, no pull_request_target executing untrusted code, no untrusted PR secrets. Build from clean tagged commit, checksum file, SBOM/attestation optional after verification, draft prerelease then test install from clean accounts. MIT selected by owner for original project material; upstream fixture license review remains required. Support contact and site URL owner-provided. Registration only by user after terms review. Repository private; C01 bootstrap merged and its PR CI verified. No full inspect implementation or release verified.

## 9. Implementation gates and effort

See `../planning/backlog.csv` and `../planning/traceability.csv`. Estimates are engineering planning ranges not commitments; no claim that AI removes testing work. M1 core code and offline gates; M2 authenticated live run, independent accuracy and security gates; M3 installable alpha, support docs and site; M4 registration. Stop if live proof unavailable or unsafe definite verdicts; reduce scope, don't weaken evidence requirements. User research/competitor performance remains exploratory parallel to technical implementation. Name availability, final gh minimum, token scopes and exact GraphQL fields, network caps/latency, install matrix must be verified before release. See [C22PS-F02 remediation](C22PS-F02-remediation.md) for the current supported builder, verified source checks and cross-build evidence; no release artifact has been built or published.

## References

- PRD and historical validation packs (2026-11-26).
- https://docs.github.com/en/rest/about-the-rest-api/api-versions
- https://docs.github.com/en/rest/commits/commits#compare-two-commits
- https://docs.github.com/en/rest/pulls/comments
- https://docs.github.com/en/rest/repos/contents#get-repository-content
- https://docs.github.com/en/rest/git/trees
- https://docs.github.com/en/graphql/reference/pulls
- https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api
- https://cli.github.com/manual/gh_auth_token
- https://docs.github.com/en/github-cli/github-cli/creating-github-cli-extensions
- https://go.dev/doc/devel/release

## 10. M0.4 proposed contract clarifications
Pending owner ratification: exact CLI grammar, bounds and option placement are defined in C02; the report schema 0.1.0 remains unchanged. Wire provenance consists of existing schema fields (including canonical record/report URLs, capture times, source endpoint enums and observed_at). Request counts, retry counts, endpoint error class/status and latency may be retained as sanitized diagnostic/test evidence, not undeclared JSON fields. Use existing reason vocabulary; malformed/mismatched patch is patch_mismatch, unavailable patch is patch_missing, malformed API response is invalid_response. Finalization reserve is a minimum, not a guarantee both reads succeed; unknown/private final visibility remains fatal. M0.4 adds no runtime code or schema change. See PRD, requirements and acceptance suites.
