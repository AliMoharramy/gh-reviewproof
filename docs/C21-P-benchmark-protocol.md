# C21-P benchmark protocol and evidence contract

## Status and sequencing

This document defines offline benchmark preparation. The Product Owner has temporarily suspended live and authenticated verification until a compatible execution environment is available. C20-P is merged and accepted, but formal C20 acceptance and AT-10a remain outstanding. This work does not complete C21, acquire public PR evidence, create independent labels, or establish ReviewProof performance.

The Python tools in `validation/` accept private, preregistered case ledgers and evidence captured by the existing Windows V2 collector or Linux evidence runner. Their output is an aggregate readiness report. They do not execute ReviewProof, make network requests, create labels, or claim that independent review has occurred.

## Cohorts, sampling, and separation

Before product classifications are observed, create and retain a signed or otherwise access-controlled registration record containing the sampling-rule identifier, hash of the fixed sampling-rule document, candidate-frame hash, and UTC registration time. The ledger recomputes the candidate-frame hash from the registered case IDs, cohorts, eligibility/exclusions, source identities, strata, and sampling-rule hashes. It separately recomputes a label hash over each case's complete ground truth, including all independent assessments, provenance, disagreement codes, and adjudication decision. Preserve these hashes in the external registration receipt; the JSON ledger alone is not a signature or proof of custody. Freeze independent labels before unblinding product output. Record label freeze and result-unblinding times in that order. The ledger validator rejects reversed chronology and post-freeze edits that do not match the recorded hashes.

Both hashes use UTF-8 compact JSON (`sort_keys=true`, separators `,` and `:`), then SHA-256 lowercase hex. The selection material is `{sampling_rule_id, sampling_rules_sha256, cases}` with case entries sorted by `case_id`; each entry contains `case_id`, `cohort`, `eligible`, `exclusion_reason`, `scenario_id`, `repository_id`, full `source`, and `strata`. The label material is a `case_id`-sorted array of `{case_id, ground_truth}` entries. Run records are excluded from both hashes.

Keep four nonoverlapping cohorts:

| Cohort | Use |
| --- | --- |
| `development` | Iterative design and implementation examples; never acceptance evidence. |
| `smoke` | Process and integration checks; never acceptance evidence. |
| `controlled` | At least 30 predeclared structural scenarios, selected to exercise supported, unsupported, ambiguous, and boundary behavior. |
| `held_out` | At least 20 additional public PRs and at least 50 independently labeled supported roots. |

The `controlled` and `held_out` frames must be fixed before observing classifications. Use distinct public PRs and root identities across cohorts. Stratify by repository identity, include at least five repositories in held-out data, and represent `line_old`, `line_new`, and `file` anchors. Stratify held-out supported roots across every supported structural class (`range_overlap_observed`, `adjacent_insertion_observed`, `change_elsewhere_in_file`, `file_unchanged`, `file_renamed`, and `file_removed`) and record `unknown` as an explicit abstention class rather than a supported expected class. Record change types separately (`overlap`, `adjacent_insertion`, `elsewhere_change`, `no_change`, `rename`, `removal`, `boundary`, and `unsupported_encoding`). The numeric gate requires all six non-unknown classes to be represented in supported held-out labels.

Define the eligible frame, selection probability, inclusion rules, exclusion codes, and boundary cases before product output is unblinded. Keep excluded candidates and their fixed exclusion reason in the private ledger. Do not remove failures, difficult anchors, ambiguous labels, or roots after seeing product output. Do not reuse a PR or root across cohorts. The analyzer rejects duplicate root hashes and PR overlap across cohorts. It also rejects duplicate case, run, evidence-directory, and report-record bindings.

## Independent labels and private ledger

The private JSON input uses `reviewproof-benchmark-ledger-1`. The executable validator is `validation/benchmark_analysis.py`; all object shapes are closed and unknown properties are rejected. The ledger separates `ground_truth` from execution records and observed reports. Runs must start at or after label freeze and finish at or before results unblinding.

The closed contract is:

| Object | Required fields |
| --- | --- |
| Ledger | `format`, `dataset_classification`, `registration`, `build`, `cases`, `runs` |
| Registration | `registered_at`, `labels_frozen_at`, `results_unblinded_at`, `selection_sha256`, `labels_sha256`, `sampling_rule_id`, `sampling_rules_sha256` |
| Build | `source_sha`, `tool_version`, `executable_sha256` |
| Case | `case_id`, `cohort`, `eligible`, `exclusion_reason`, `scenario_id`, `repository_id`, `source`, `strata`, `ground_truth` |
| Source | `reference`, `original_sha`, `head_sha`, `root_reference_sha256`, `old_blob`, `head_blob`, `head_path_status`, `head_path_evidence_sha256`, `anchor_evidence_sha256`, `visibility`, `visibility_evidence_sha256`, `observed_at`, `anchor` |
| Anchor | `path`, `side`, `start_side`, `subject`, `start`, `end`, `original_commit_sha`, `comment_commit_sha` |
| Strata | `anchor_type`, `structural_class`, `change_type` |
| Ground truth | `state`, `known_fact_fields`, `expected_facts`, `assessments`, `provenance`, `disagreement`, `adjudication` |
| Assessment | `assessor_id`, `state`, `known_fact_fields`, `expected_facts`, `evidence_sha256`, `assessed_at` |
| Label provenance | `method`, `assessor_ids`, `evidence_sha256s`, `assessed_at` |
| Disagreement | `present`, `codes` |
| Adjudication | `status`, `adjudicator_id`, `timestamp`, `evidence_sha256`, `decision` |
| Run | `run_id`, `case_ids`, `cohort`, `purpose`, `evidence_format`, `evidence_dir`, `collector_exit_code`, `collector_missing_reason`, `arguments`, `invocation_started_at`, `invocation_finished_at`, `elapsed_ms`, `elapsed_missing_reason`, `manifest_sha256`, `stdout_sha256`, `stderr_sha256`, `bindings` |

Each case has two to sixteen independently retained assessment objects. The assessor IDs and evidence hashes must match the label provenance; each assessment timestamp is at or before label freeze. If the assessments agree, their state and expected facts must equal the frozen label and adjudication is `not_required`. If they disagree, `disagreement.present` and nonempty reason codes are required. A resolved adjudication stores a decision object (`state`, `known_fact_fields`, `expected_facts`) equal to the frozen label. An unresolved adjudication stores no decision and the case must remain `ambiguous` with no known expected facts. Adjudication follows all assessment timestamps. This preserves assessor-level claims instead of replacing them with a consensus label.

Each case records:

- Stable case and cohort IDs, eligibility and predeclared exclusion code, scenario ID, and a repository pseudonym.
- A canonical public PR reference, explicit `public` or `synthetic` visibility label with evidence hash, per-root original commit identity, one shared pinned head per PR invocation, root identity SHA-256, old and head blob IDs, head-path state with evidence hash when known, anchor evidence SHA-256, and evidence timestamp. `head_path_status` is `present`, `absent`, or `unavailable`; an omitted field in an older ledger is treated as unavailable. A null head blob is an unavailable or contractually absent blob identity, never proof that the path is absent. Original commit, anchor, blob, and path-state observations that cannot be independently established remain unavailable; do not infer missing identities. A single PR invocation may bind multiple roots with different original commits when they share the pinned head. Live held-out candidates must be recorded as public.
- The exact anchor path and side/subject/line facts in the private ledger. The public aggregate does not emit paths or case identities.
- Anchor, structural-class, and change-type strata.
- Label state: `supported`, `unsupported`, `ambiguous`, or `unlabeled`.
- A complete expected-fact object plus `known_fact_fields`; `null` values outside that list mean the dimension was not independently established. Supported labels require an expected non-unknown classification.
- Label method, two or more assessor pseudonyms, each assessor's complete state and expected-fact assessment with evidence hash and time, a coded disagreement record, and any separate adjudication record.

Independent assessors construct expected facts from immutable Git objects and the agreed structural rules without consulting ReviewProof output. They preserve the source commit identities, root identity, anchor range, old/head blob identities, independently verified head-path state when applicable, and hashes of the private evidence they used. A supported `file_removed` label requires retained evidence for the removal finding and a `head_path_status` of `absent` backed by `head_path_evidence_sha256`, together with a known old blob. A missing head blob by itself does not establish removal. A verified `present` head path can disprove a `file_removed` claim even when its blob identity is unavailable. Assessing `file_renamed` requires both endpoint blob identities and retained path-state evidence. The report contract requires all line-range assertions to remain null for file-level rename/removal classifications. When assessors disagree, retain both coded assessments and the adjudication record; do not overwrite the original labels. Unsupported, ambiguous, and unlabeled records have no expected structural facts and are never included in accuracy denominators. An unresolved disagreement blocks numeric readiness.

Each run records the exact `inspect URL --format json` argument vector, collector format and exit code, separate product process exit code (from the manifest), UTC attempt times, monotonic elapsed milliseconds or a missing-time reason, manifest and output hashes, and independently evidenced record-to-root bindings. A report record must bind to a root in the registered case frame. Every emitted record must be mapped; an unmapped output invalidates that run. A missing record remains an unreported eligible case, not an abstention. Every eligible case is in the supported denominator even when its run fails or has no output.

## Evidence ingestion and trust boundaries

Evidence directories must be beneath the explicit evidence root and are addressed with safe relative paths. Traversal, symlink components, non-regular files, duplicate directories, oversized inputs, duplicate JSON keys, malformed JSON, and hash mismatches fail closed. Maximum sizes are 16 MiB for a ledger, 64 KiB for a manifest, 8 MiB for stdout, and 32 KiB for sanitized stderr.

The analyzer preserves the two collector formats:

- **Windows V2** (`evidence_version: 2`): validates the exact V2 manifest field set, source and executable identity, process and collection state, complete streams, output limits, finalization and sanitization flags, stream byte counts, final output sizes and hashes, and absence of partial/raw files. The Windows manifest has no collector exit-code field and no retained raw-stderr hash. The external run ledger therefore records the collector process exit separately. The sanitized stderr file is checked by its final size and SHA-256.
- **Linux** (`reviewproof-linux-evidence-1`): requires `v2_compatible: false`; validates exact arguments, source and executable identity, collector/process exits, termination state, UTC timestamps, complete streams, stream hashes and lengths, final files, sanitized-stderr verification/removal state, private file permissions, and output hashes. Linux remains a distinct format and is not V2-compatible.

For both formats, collector exit 0 does not mean the product succeeded. A complete capture with product exit 0 or 3 is accepted only when stdout is strict UTF-8 JSON, duplicate-key-free, passes Draft 2020-12 validation with `FormatChecker`, and passes the authoritative `internal/report.Decode` bridge (including `Report.Validate`). The validation-only bridge is in `validation/reportcheck/`; it compiles outside the checkout with the pinned Go toolchain and emits no report diagnostics. The analyzer also matches `tool_version` to the recorded build, checks source and record bindings, and rejects filtered or omitted output for the exact unfiltered invocation. Timestamp order uses parsed RFC 3339 instants. A schema and Go-valid report can still be contextually contradictory or unbound; such reports are retained as valid captures but excluded from accepted observations and block readiness when unresolved.

Report validity, root binding, and structural assessment are separate outcomes. A report that passes both validators is `product_report_valid`; bound records are counted only when source, invocation, record ID, and root bindings agree. Definitive claims enter structural scoring only when the root anchor, head, immutable blob evidence, and report head recheck are independently established. A valid partial report with an unavailable anchor or recheck stays a valid report and a bound abstention, but is not treated as a scored definitive result. Known anchor or provenance contradictions remain visible and block readiness. Product exit 1 or 2 is retained as a captured product failure. Unknown exits, incomplete streams, timeout/interruption, truncation, missing manifests, invalid output, and unverifiable integrity are failed attempts. They remain in attempt and failure-inclusive runtime distributions but never contribute an accepted product observation. The analyzer does not print raw stderr, report bodies, schema error details, paths, or exception text.

Collector manifests are integrity evidence, not signed attestations. Preserve originals in access-controlled storage, retain the exact executable and source checkout, and independently verify their hashes. A matching manifest hash proves consistency with the ledger snapshot, not signer identity or custody by itself.

## Metric definitions

Metrics are calculated independently for controlled and held-out cohorts. `N_supported` is the count of eligible cases labeled supported, regardless of whether a run completed. The analyzer reports attempted cases, valid bound observations, successfully assessed observations across label states, and successfully assessed supported roots separately. A supported root counts toward the 50-root gate only when its valid bound observation is independently assessable. Controlled scenarios are reported as registered, attempted, and successfully assessed; a scenario is successfully assessed only when every eligible case assigned to it has a valid bound scored outcome. Correct conservative abstention on unsupported or ambiguous cases is a scored outcome. Failed executions, missing reports, unbound records, unverifiable definitive claims, and unlabeled abstentions do not complete a scenario. Runtime repeats are excluded from primary accuracy counts but every valid bound repeat is scored independently; a false definitive in any repeat blocks readiness.

| Metric | Definition |
| --- | --- |
| Eligible cases | Eligible cases with any label state. Excluded candidates are reported separately. |
| Supported denominator | `N_supported`. Unsupported, ambiguous, and unlabeled roots are excluded from accuracy and remain separate counts. |
| Successfully assessed supported roots | Unique supported roots with a valid bound observation and independently assessable structural evidence. This intersection, not the all-label-state observation count, supplies the 50-root held-out gate. |
| Registered scenarios | Distinct eligible controlled `scenario_id` values in the frozen frame. |
| Attempted scenarios | Registered controlled scenarios with at least one case included in a primary run, regardless of run success. |
| Successfully assessed scenarios | Registered controlled scenarios for which every eligible case has a valid bound scored outcome. Correct conservative abstention on unsupported or ambiguous cases counts; failed or missing observations do not. |
| Definitive observation | A bound, validated, independently assessable product record with classification other than `unknown` or at least one non-null structural fact. A definitive claim without independent anchor/provenance binding is reported as unassessed and blocks readiness. `unavailable` and `not_applicable` patch-verification values alone are not definitive. |
| Correct definitive | A supported root with at least one claim, every claimed dimension independently known, and every claim equal to its expected fact. |
| Incorrect definitive / false definitive | A supported root with at least one claimed, independently known dimension that conflicts with expected facts. Count at most one false definitive per root. |
| Unverifiable definitive | A claim on unsupported/ambiguous/unlabeled data, or any claim for which independent expected facts do not cover every claimed dimension. It is not counted as correct or incorrect. |
| Definitive coverage | Supported roots with at least one assessable definitive product claim divided by `N_supported`. Failed, unreported, unbound, unassessable, or all-unknown roots stay in the denominator. The result is `null` when the denominator is zero. |
| Abstention | A valid mapped record with no definitive claim. Correct abstention is an unsupported or ambiguous root; incorrect abstention is a supported root; unlabeled abstention has its own count. Missing records and failed executions are not abstentions. |
| Per-class agreement | Correct emitted classifications for a supported expected class divided by all eligible supported roots of that class. Abstentions, failures, and missing records remain in that class denominator. A zero denominator yields `null`. |
| Median runtime | Median of measured monotonic elapsed milliseconds. Even-sized medians are the arithmetic mean of the two middle values. |
| Nearest-rank p95 | Sorted sample at one-based rank `ceil(0.95 * n)`. |
| Failure-inclusive runtime | Includes every attempted primary and repeated run with a measured duration, including collector, process, schema, and capture failures. |
| Success-only runtime | Includes only runs with complete verified evidence, process exit 0 or 3, and a valid bound report. |

No samples produce `null`; a measured runtime of zero remains numeric zero. The machine summary includes sorted runtime samples, sample counts, and missing counts so the calculation can be reproduced. A cohort with no supported roots, no correct definitive observations, all-unknown output, unresolved labels, missing runs, or failed numeric gates cannot be candidate-ready. Unsupported, ambiguous, or unlabeled observations are not presented as product accuracy.

The readiness gate requires `live_private` independent evidence and public sources for every eligible controlled and held-out case, plus at least 30 successfully assessed controlled scenarios, including unsupported, ambiguous, and boundary cases; at least 20 held-out public PRs; at least 50 held-out supported roots with at least 50 successfully assessed supported-root observations; five held-out repositories counted from normalized owner/repository identities in the source URLs (repository pseudonyms do not establish diversity); all three anchor types, all six supported structural classes, and four change types; at least one correct definitive observation in each cohort; zero false definitives in primary and repeated executions; no unverifiable definitive claims on supported, unsupported, or ambiguous roots; no unassessed definitive claims; no invalid reports, capture-integrity failures, unbound reports, or known evidence contradictions; no eligible unlabeled cases or unresolved disagreements; every eligible case attempted; at least 20 measured held-out primary attempts; and failure-inclusive held-out nearest-rank p95 no greater than 15,000 ms. The 50-observation requirement applies the existing 50-root minimum to supported roots with valid independent assessment; it does not introduce a coverage percentage. Where no coverage threshold is ratified, report the observed coverage and require independent review rather than inventing a threshold. Synthetic classifications or sources can never set this gate to `candidate_ready`. That status is a numeric benchmark candidate for independent review, never formal C21 acceptance.

For AT-08d, separately retain its prescribed cold-start workload and repeated 100-thread runs, including the provisional median target of 3 seconds. Keep those measurements distinct from live end-to-end runs. For AT-10b–e, report all failures in the applicable runtime distribution and retain the success-only distribution as a diagnostic view. No network timing may be reported as a cold structural-analysis benchmark.

## Reproducible future execution

After AT-10a and the approved environment gates pass:

1. Select the exact approved source commit and build the actual CLI with the repository's pinned Go toolchain. Record full source SHA, tool version, executable SHA-256, build command, and clean-checkout result.
2. Freeze the candidate frame, stratification, inclusion/exclusion rules, and sampling hash. Have independent assessors label immutable source evidence and root/anchor facts. Record disagreements and adjudication. Freeze labels and timestamps before product-output unblinding.
3. For each eligible PR, create one fresh evidence directory outside the checkout. Run exactly `inspect https://github.com/OWNER/REPOSITORY/pull/NUMBER --format json` with the reviewed OS collector and its approved authorization procedure. Do not add a filter that silently removes roots. Store actual collector exit separately from the executable's process exit. Never automatically retry; a retry is a new, explicitly authorized run and directory.
4. Record each invocation, exact argument vector, UTC timestamps and monotonic duration, evidence format, manifest hash, output hashes, and independently established record/root bindings. Preserve failed or interrupted attempts as attempts; do not replace them with a success-only record.
5. After all runs, freeze the private ledger and run the offline analysis command below. Archive ledger, raw evidence, exact JSON reports, executable/source identity, schema hash, and aggregate JSON/Markdown in access-controlled evidence storage. A reviewer should verify original hashes and repeat analysis from the same immutable inputs.

Example command, using private paths supplied by the approved operator:

```bash
python3 -B validation/analyze_benchmark.py \
  --ledger /private/evidence/benchmark-ledger.json \
  --evidence-root /private/evidence/runs \
  --schema schemas/report-v0.1.0.json \
  --json-out /private/evidence/benchmark-summary.json \
  --markdown-out /private/evidence/benchmark-summary.md
```

The command is offline and performs no authenticated or network operation. Its summary is deterministic for the same ledger, schema, and evidence bytes. Keep the ledger, case evidence, exact reports, and raw collector evidence private. Only reviewed aggregate output may be considered for publication; even aggregate counts require an independent privacy review before sharing.
