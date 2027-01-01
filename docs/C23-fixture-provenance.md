# Fixture provenance inventory

C23-FP · [Issue #36](https://github.com/AliMoharramy/gh-reviewproof/issues/36) · Reviewed source `3f4b874b76bf7049aa2da333b79ecf261f4404b0`

The review covers tracked fixture files, snapshot inputs, and fixtures constructed by the validation suite. It uses repository history, generator and consumer source, and the project's recorded provenance. The repository [MIT license](../LICENSE) covers original project material under the [owner's baseline decision](BASELINE-STATUS.md). The release review still needs to disposition any uncertain origin under [AT-09d](ACCEPTANCE-TESTS.md) and the [C22-P distribution audit](C22-P-security-distribution-audit.md).

## Generated contract replacements (2027-01-02)

The four files in [testdata/contracts](../testdata/contracts/) now come from the [standard-library generator](../validation/test_contract_examples.py). The original baseline files were inspected for compatibility. Their authorship remains unconfirmed. The generator constructs the documents from invented values and the [schema](../schemas/report-v0.1.0.json) without reading baseline snapshots, repository data, API responses or product output. It uses the example URL, placeholder hashes, timestamp and numeric ID expected by existing mutation tests. The counter path and opaque IDs are fictional.

The complete case describes unchanged bytes at the same commit. The partial case loses the final recheck, so its conclusion and range facts become unknown. Each invalid example starts from a fresh complete case. One omits the required recheck field and the other asserts a forbidden semantic verdict. These are development examples only. They are excluded from independent benchmark evidence.

Run from the root of a clean LF checkout with Python 3.12. The first command rewrites the four files. The second runs during CI discovery and checks exact bytes without writing. The schema and Go checks remain independent of this generator.

```sh
python -B validation/test_contract_examples.py --write
python -B -m unittest validation.test_contract_examples
git diff --exit-code -- testdata/contracts
python -B validation/validate_schema_fixtures.py
go test -count=1 ./internal/report
```

## Historical inventory at the reviewed source

The five groups contain 22 fixture and helper files plus the F02 README. The introduction commits below establish when the paths first appeared. Later commits changed 13 of the files.

| Path | Origin and evidence | Disposition |
| --- | --- | --- |
| [`testdata/contracts/`](../testdata/contracts/) · 4 JSON contracts | `complete.json`, `partial.json`, `invalid-missing-recheck.json`, and `invalid-semantic.json` entered the repository in [the engineering baseline](https://github.com/AliMoharramy/gh-reviewproof/commit/d1b9884477cef22ed4ec35809e27f62de9e976df). The [Go contract tests](../internal/report/report_test.go) and [schema validator](../validation/validate_schema_fixtures.py) consume them. The baseline excludes the historical raw replay material. No file-specific authoring, generator, or upstream attribution record was found for these four contracts. | **Origin record incomplete.** Maintainer to confirm their origin before release reliance, or separately approve a documented replacement. |
| [`internal/report/testdata/c18/`](../internal/report/testdata/c18/) · 6 JSON goldens | `TestBuildGoldenReports` constructs reports from the project test harness and compares the serialized bytes with the tracked snapshots. The [builder test](../internal/report/build_integration_test.go), [introduction commit](https://github.com/AliMoharramy/gh-reviewproof/commit/9d01d2e79f24333cb68e8137db69e102bb29597c), and [C20-P inventory](../validation/C20-P-evidence.md) document the group. | Synthetic output with a traceable generator. |
| [`internal/report/testdata/c19/`](../internal/report/testdata/c19/) · 8 terminal and Markdown goldens | `TestHumanRendererGoldenSnapshots` renders five reports loaded from C18 and three scenarios assembled by the test. The [renderer test](../internal/report/human_golden_test.go) contains the inputs and regeneration switch. The [introduction commit](https://github.com/AliMoharramy/gh-reviewproof/commit/6bdba54590d851faa7a024923dc838badae6e294) and [C20-P inventory](../validation/C20-P-evidence.md) record the snapshots. | Synthetic renderer output. The unsafe-metadata sample is a deliberate sanitization test. |
| [`internal/cli/testdata/f02/`](../internal/cli/testdata/f02/) · 3 JSON snapshots and a README | The [fixture README](../internal/cli/testdata/f02/README.md) records that all identifiers are invented and gives the regeneration command. `TestF02SyntheticJSONReports` uses the [synthetic CLI runtime](../internal/cli/inspect_structure_acceptance_test.go). The group entered in [the F02 change](https://github.com/AliMoharramy/gh-reviewproof/commit/273bb4ae9f32229c1f7c1cc35446623cecca17c6). | Synthetic, with explicit origin and regeneration instructions. |
| [`internal/github/testdata/gh-helper/main.go`](../internal/github/testdata/gh-helper/main.go) · 1 helper source file | Project test executable introduced with [C05](https://github.com/AliMoharramy/gh-reviewproof/commit/91bad5866465c9607557d7ed20d7746a9c5f13b1). The [auth tests](../internal/github/auth_test.go) compile it locally. Its credential and output canaries are literal synthetic values. | Synthetic test helper source. |

### Revisions that changed fixture content

| Group | Changes since introduction |
| --- | --- |
| C18 | [C18-R](https://github.com/AliMoharramy/gh-reviewproof/commit/4fa7877c8545f8609b7d8741466c74a6187d6296) changed `changed-head.json`, `partial.json`, `unresolved-filter.json` and `unverified-head.json`. The original `complete.json` and `empty-selected.json` are unchanged. |
| C19 | [C19-R](https://github.com/AliMoharramy/gh-reviewproof/commit/e02a48784c8edc4f9672d93d2f81af6ee0f7d6bd) changed all eight snapshots. Five render C18 inputs with matching case names. The renderer test builds the inputs for `mixed-classifications-markdown.txt`, `dense-evidence-terminal.txt` and `unsafe-metadata-markdown.txt` directly. |
| GitHub CLI helper | [C05 revision](https://github.com/AliMoharramy/gh-reviewproof/commit/0f1e901a5686bd2f0ed9fc20fa111384216f7583) changed `gh-helper/main.go`. The authentication test package builds this helper in `TestMain`. |

The contract and F02 files match their introduction commits. To check the history from a full clone, run `git log --name-status 3f4b874b76bf7049aa2da333b79ecf261f4404b0 -- testdata internal/cli/testdata internal/github/testdata internal/report/testdata`.

### Evidence for the four baseline contracts

The [baseline design](https://github.com/AliMoharramy/gh-reviewproof/blob/d1b9884477cef22ed4ec35809e27f62de9e976df/docs/TDD.md#L124) describes the report examples as synthetic. Comparing the parsed JSON explains the two negative cases in `TestContractFixtures`. Relative to `complete.json`, `invalid-missing-recheck.json` omits only `rechecked_head_sha`, and `invalid-semantic.json` changes only `records[0].semantic_verification`. The test accepts both `complete.json` and `partial.json` and rejects both negative cases. These comparisons establish the test cases' purpose. Authorship and the original generation method remain unconfirmed.

## Fixtures constructed by validation code

| Source path | Origin and scope |
| --- | --- |
| [`validation/validate_schema_fixtures.py`](../validation/validate_schema_fixtures.py) | Reads the contracts, C18, and F02 groups above. Builds its negative schema and format canaries in memory. The [C20-P evidence](../validation/C20-P-evidence.md) records the cases. The validator dependency has a separate [CI artifact review](C22PS-F03-integrity-decision.md). |
| [`validation/check_cli_smoke.py`](../validation/check_cli_smoke.py) and [`validation/test_check_gofmt.py`](../validation/test_check_gofmt.py) | Embed expected CLI bytes for smoke and usage cases and construct temporary Git repositories and Go source for formatter tests, respectively. Both entered with [C20-P](https://github.com/AliMoharramy/gh-reviewproof/commit/93b0a3cbcc959852cbe70021ec7047d018869753). |
| [`validation/test_collect_inspection_evidence.py`](../validation/test_collect_inspection_evidence.py) and [`internal/cli/test-evidence-collection-offline.ps1`](../internal/cli/test-evidence-collection-offline.ps1) | Generate temporary child programs, capture data, manifests, and diagnostic canaries. [Offline runner instructions](../validation/README.md) and the [Windows collector verification](C22P-F01-remediation.md) describe their test inputs and usage. |
| [`validation/test_benchmark_analysis.py`](../validation/test_benchmark_analysis.py) | Its factories construct synthetic cases, reports, manifests, captures, and ledgers. The [C21-P evidence](../validation/C21-P-evidence.md) and [benchmark protocol](C21-P-benchmark-protocol.md) describe their use in analyzer checks. |

## Maintainer review

- Review the generated contract replacements above and record the disposition for the release revision. Preserve the baseline inventory as history.
- Keep historical raw replay fixtures and private live benchmark captures outside this inventory. Their provenance and licensing require separate review before any proposed inclusion or distribution. [Baseline source inventory](BASELINE-STATUS.md) · [Benchmark protocol](C21-P-benchmark-protocol.md)
- Recheck any new or replaced fixture before candidate packaging. Record its tracked path, source revision or generator, intended use, and any documented permission or attribution. This inventory records evidence for review. Release clearance remains an owner decision.
