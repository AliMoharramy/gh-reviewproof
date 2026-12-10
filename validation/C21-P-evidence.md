# C21-P offline preparation evidence

## Sequencing and status

Approved source base: `5debb73a924fd3b59c197ccf1055fdccfa147fd5` (main, post-merge CI #99 run `48580719346`). The Product Owner authorized offline preparation while authenticated live verification is suspended pending a compatible execution environment. C20-P is merged and accepted; formal C20 acceptance and AT-10a remain outstanding. This task prepares benchmark and evidence tooling only. It does not complete C21, acquire public PR evidence, create independent labels, or establish ReviewProof performance.

No authenticated inspection, live benchmark, external label acquisition, release, or merge is part of this preparation. The analyzer is offline: it reads a private ledger, schema, and retained collector artifacts, and it writes aggregate JSON and Markdown. Synthetic test metrics are explicitly marked as synthetic and never count as product performance evidence.

## Remaining live gates

Before a future live acceptance run, an authorized environment must pass AT-10a's direct DNS, TCP, certificate-verified TLS, production Go transport, existing GitHub CLI authentication, and first controlled public inspection gates. Independent expected facts must be constructed from immutable source evidence before product output is unblinded. The controlled and held-out cohort sizes, strata, labeling review, evidence custody, and privacy review defined in [the C21-P protocol](../docs/C21-P-benchmark-protocol.md) remain required. This preparation is not a waiver of those gates.

## Implemented offline contracts

- The private `reviewproof-benchmark-ledger-1` format keeps source/anchor evidence, independent assessor records, frozen expected facts, disagreement and adjudication evidence, build identity, executions, and observed report bindings separate.
- Selection and label hashes bind the registered candidate frame and every retained ground-truth assessment. Chronology checks require source and label evidence before label freeze, runs to start only after label freeze and finish before results unblinding, and resolved adjudication after assessments.
- Bounded ingestion preserves the Windows V2 and Linux evidence formats as distinct contracts. A collector exit of zero is not treated as ReviewProof success. Unknown product exits, incomplete capture, invalid reports, or integrity failures remain attempted failures and cannot count as successful observations.
- Aggregate output excludes case IDs, PR URLs, anchor paths, repository pseudonyms, report bodies, diagnostics, and evidence directory paths. It includes deterministic cohort metrics and non-identifying provenance hashes. The output remains subject to independent privacy review before sharing.
- The only workflow change is one `go mod verify` step in the existing verification job; all existing actions, permissions, and gates are preserved.

## C21-P-R1 validity and readiness corrections

- One invocation may bind multiple roots with distinct original commit SHAs as long as each root retains its own anchor and endpoint evidence and the PR head is shared. Missing original-commit, anchor, anchor-evidence, or required endpoint-blob facts remain explicit `null` values and make structural assessment ineligible when required; file removal is assessed through the separate path-state evidence described below.
- Reports enter the valid-report count only after strict Draft 2020-12 validation with explicit format checking and the validation-only `validation/reportcheck` bridge calls `internal/report.Decode` / `Report.Validate`. The Go bridge is compiled into a temporary directory with `GOPROXY=off`; it suppresses raw report diagnostics. The recorded report tool version must match the ledger build.
- Report validity, source/root binding, and structural assessment are reported separately. The analyzer compares parsed RFC 3339 times, rejects filtered or omitted output for the unfiltered invocation, retains valid partial reports with unavailable recheck/provenance as unassessable, and surfaces known provenance contradictions as readiness blockers.
- Accuracy uses primary runs once per unique root. Valid bound runtime repeats are scored separately; any false definitive repeat blocks readiness. Attempted, valid bound, and successfully assessed unique roots have separate counts. The 50 held-out requirement is applied to successfully assessed roots as well as the registered supported-root frame.
- Repository diversity is calculated from case-normalized owner/repository identities in source URLs. Caller-assigned repository pseudonyms cannot increase it. Candidate readiness requires public source visibility for eligible controlled and held-out cases in addition to `live_private` classification, so synthetic sources cannot yield `candidate_ready`.
- No product packages, schema, report validator, workflow, dependencies, collectors, or golden fixtures changed. The existing `go mod verify` workflow step is preserved.
- Red-before checks against the original required-base analyzer reproduced `run_original_mismatch` for the multi-root frame, accepted a schema-valid Go-invalid report into `valid_report_count`, accepted a report with a mismatched tool version, and omitted false-definitive findings from runtime repeats.

## C21-P-R2 final assessment semantics correction

Red-before reproductions against required HEAD `25f9302271b9b8c69a17933083e54ac100b37a5e` confirmed both requested defects:

- An actual Go-validated `file_removed` report with its contractually null `head_blob` was retained as valid but had zero assessable roots, with `root_immutable_evidence_unavailable` and `root_provenance_unavailable` blocking scoring.
- A 50-report held-out synthetic frame containing one supported root and 49 unsupported or ambiguous conservative abstentions reported 50 `successfully_assessed_case_count` observations and passed `held_out_independently_assessed_roots_at_least_50`. The same baseline readiness helper reported 30 registered controlled scenarios as sufficient even when its supplied successful-assessment count was zero.

The correction records `head_path_status` (`present`, `absent`, or `unavailable`) separately from endpoint blob identity. A known path state requires its retained evidence SHA-256; old ledgers without these fields are treated as unavailable. A missing `head_blob` never proves absence. Correct removal scoring requires the supported independently assessed removal label, a known old blob, the report contract's null head blob, and independently retained evidence that the anchored path is absent at the pinned head. A verified present path can falsify a `file_removed` claim even when the head blob identity is unavailable. `file_renamed` continues to require both endpoint blob identities. Both file-level classes keep all line-range assertions unknown, and every accepted synthetic report passes the production Go report decoder and validator bridge.

The aggregate now distinguishes all-label-state assessed observations from independently assessed supported roots. The held-out 50-root gate uses only supported roots with valid bound, independently assessable observations. Controlled metrics distinguish registered scenarios, attempted scenarios, and scenarios with scored outcomes; every eligible case in a scenario must have an outcome for that scenario to count as assessed. Correct conservative abstention for unsupported or ambiguous labels is scored; failed executions, missing reports, unbound records, unverifiable definitive claims, and unlabeled abstentions do not complete a scenario. Failure-inclusive runtime and separate runtime-repeat scoring remain unchanged.

## C21-P-R3 fail-closed assessment correction

The focused regression was first run against required HEAD `a27ec512d53e622dcb74f162611989d3084297f9`. A synthetic partial `file_renamed` report with both endpoint blob identities and unavailable independent head-path evidence passed JSON Schema and the authoritative Go report validator (`product_report_valid`, `valid_report_count` 1). The test failed because the duplicate `record_assessable = recheck_verified` assignment reset the earlier unavailable-path decision: the analyzer counted one successfully assessed supported root instead of zero.

Removing only the duplicate initialization preserves the fail-closed state through anchor and provenance checks. The regression now confirms the report remains valid, structural assessment is unavailable, the correct definitive count is zero, the unassessed definitive count is one, and `no_unassessed_definitive_claims` is false so the numeric readiness gate is blocked. No other benchmark behavior was changed.

## Offline verification results

All commands below used synthetic/offline data. Python ran with the existing pinned `validation/requirements-ci.txt` environment; no repository dependency declaration changed. Go ran with Go 1.26.12, `GOTOOLCHAIN=local`, `GOPROXY=off`, and an isolated cache. `GOFLAGS=-buildvcs=false` was needed locally because the linked worktree metadata layout caused the Go VCS scanner to inspect the parent temporary directory; hosted CI uses a normal checkout and the existing workflow commands.

- Focused `python3 -B -m unittest -v validation.test_benchmark_analysis`: **PASS**, 37 tests, including the C21-P-R2 file removal/rename and denominator regressions and the C21-P-R3 unavailable rename path-state regression. Every accepted synthetic ReviewProof report passes the Go decoder and `Report.Validate` bridge.
- `python3 -B -m unittest discover -v -s validation -p 'test_*.py'`: **PASS**, 57 tests (37 benchmark-analysis, 18 Linux evidence-runner, 2 formatting-checker tests). Includes the multi-root/different-original regression, authoritative report validation, file-level evidence distinctions, partial unavailable-evidence cases, source/tool-version/filter/provenance blockers, supported-root and scenario gates, false-definitive runtime-repeat regression, and fail-closed unavailable rename evidence.
- `python3 -B validation/validate_schema_fixtures.py`: **PASS**; Draft 2020-12 and explicit URI/date-time formats; valid/invalid contract fixtures, six C18 goldens, three F02 reports, and negative schema/format canaries behaved as expected.
- `python3 -B validation/check_gofmt.py`: **PASS**, all 119 tracked Go files formatted; direct `gofmt -d validation/reportcheck/main.go` produced no diff. The synthetic path tests cover spaces and a leading dash.
- `go test ./...`: **PASS**, including `validation/reportcheck` build inclusion.
- `go vet ./...`: **PASS**.
- `go test -race ./...`: **PASS**.
- `go build ./...`: **PASS**.
- `go mod verify`: **PASS** (`all modules verified`).
- Native Linux CLI build plus `python3 -B validation/check_cli_smoke.py <binary>`: **PASS**, six cases (help/version exit 0; missing/unknown/invalid input exit 2 with stdout/stderr boundaries checked). Go version: `go1.26.12 linux/amd64`; tested executable SHA-256: `bd94aa6d04d1e077cd07d2078ce9b3430a1ca69096e43fc28a113f4e96341bde`.
- `CGO_ENABLED=0` cross-build and artifact verification: **PASS** for Linux amd64/arm64, macOS amd64/arm64, and Windows amd64. Artifact names and `.exe` suffix were checked. These checks are cross-compilation, not native execution or native compatibility claims.
- `git diff --check`: **PASS** after the final diff review.
- Fresh hosted CI run [`48629033358`](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/48629033358) on correction HEAD `72a0465d506a3d17843bb66da5e04b850ca44db3`: **PASS**, all six jobs (verification and five cross-build targets).

Hosted CI evidence is reported in the draft PR check rollup and final handoff. No authenticated inspection, live benchmark, or external label acquisition was performed.
