# C20-P offline preparation evidence

## Sequencing and status

Approved base: `fb2117c32b49faa3315f8753916beef20c228b79`.

The Product Owner authorized this offline preparation while authenticated live acceptance remains suspended because the Cloud environment could not complete ReviewProof's required direct GitHub API transport preflight. Earlier acceptance reports document that blocker; the exact historical failure cause remains unconfirmed. This preparation neither waives AT-10a nor completes C20. AT-10a's direct DNS, TCP, certificate-verified TLS, production Go transport, existing `gh` authentication, first controlled public inspection, and independent report review gates remain outstanding. No authenticated inspection, live benchmark, merge, or release was performed for this task.

The sequence in the approved acceptance plan places the walking-skeleton smoke before C20. The owner-authorized exception here is limited to developing and reviewing offline infrastructure while that live gate is blocked. C20 acceptance and later tasks still require their separately authorized gates.

## Acceptance mapping and synthetic inventory

| Requirement | Existing coverage and this preparation |
| --- | --- |
| C01-R02 / tracked Go formatting | `validation/check_gofmt.py` enumerates tracked paths with NUL separators and feeds file bytes to `gofmt` on stdin, so spaces, newlines, and leading dashes are not shell-parsed. `validation/test_check_gofmt.py` exercises a spaced directory and a leading-dash filename. |
| C01-R03 / AT-01a executable boundary | `validation/check_cli_smoke.py` runs a freshly built Linux executable and checks exact stdout, stderr, and exit status for help, version, missing command, unknown command, invalid inspect arguments, and malformed target. These commands exit before authentication in an environment without credential variables or inherited `gh` configuration. |
| AT-06a contract and schema | Existing `TestContractFixtures` covers two valid and two invalid contract files; `TestBuildGoldenReports` covers the six preserved C18 JSON goldens; `TestF02SyntheticJSONReports` exercises the three preserved F02 reports through the synthetic CLI. `validation/validate_schema_fixtures.py` independently checks these exact fixture sets with `Draft202012Validator` and an explicit `FormatChecker`, including invalid schema, date-time, and URI canaries. |
| AT-06b report process contract | Existing CLI JSON output tests cover complete/partial publication and validation failures. The new executable smoke verifies process-level success and usage boundaries. The full Go suite remains the source for report and CLI invariants. |
| AT-06c unresolved filtering and global limitations | Existing `TestBuildFiltersResolvedOnlyAfterFinalizedAnalysis`, `TestBuildUnresolvedFilterRetainsAllUnresolvedAndUnknownRows`, `TestStructuralCLIUnresolvedFilterPreservesGlobalUnmaterializedLimitations`, and `TestF02SyntheticJSONReports` remain active under `go test ./...`. |
| F02 identity, author, parent, and cycle boundaries | Existing synthetic CLI tests include `TestStructuralCLIUnavailableReplyIdentityPreservesVerifiedEvidence`, `TestStructuralCLIUnavailableReplyOriginDoesNotDeferIdentityUncertainty`, `TestStructuralCLIReplyAndRootObservationConflictsKeepTheirOrigins` (including root-author and reply-author/chronology/numeric conflicts), `TestStructuralCLIMixedReplyAndStructuralReasonOrigins`, `TestStructuralCLICyclicReplyBoundaryRemainsNondefinitive`, `TestStructuralCLIReplyParentBoundariesRemainNarrow`, and `TestStructuralCLIUnresolvedFilterPreservesGlobalUnmaterializedLimitations`. Static outputs are the three F02 reports checked by the integrated test and schema validator. |
| C18/C19 regression snapshots | The six C18 JSON snapshots are individually enumerated by the independent schema job and compared by `TestBuildGoldenReports`. Eight existing C19 renderer snapshots are exercised by `TestHumanRendererGoldenSnapshots`; terminal/Markdown renderings are treated as snapshots of those scenarios, not additional acceptance scenarios. |
| AT-09a CI controls | Existing Go tests, vet, race, build, and formatting gates remain. Workflow permissions are `contents: read`; checkout credentials are not persisted; no secrets are referenced by offline validation steps. The full action pins were matched to upstream tags: checkout v6.1.0 (`d23441a48e516b6c34aea4fa41551a30e30af803`), setup-go v6.5.0 (`924ae3a1cded613372ab5595356fb5720e22ba16`), and setup-python v6.1.0 (`83679a892e2d95755f2dac6acb0bfd1e9ac5d548`). Python schema tooling is isolated in `validation/requirements-ci.txt` and does not enter Go product dependencies. |
| AT-09b cross-builds | The matrix compiles Linux amd64/arm64, macOS amd64/arm64, and Windows amd64 with `CGO_ENABLED=0`. Artifact names, `.exe` suffix, and target binary headers are checked. Cross-build artifacts are never executed; only the native Linux CLI is executed in this environment. |

No contract fixtures or golden contents were added, regenerated, or changed: the required existing fixture inventory had no demonstrated gap for these C20-P checks. Negative schema and format cases are constructed in memory by the validation script.

## Reproducible validation commands

CI uses Python 3.12.14 and the exact Python package pins in `requirements-ci.txt`. To reproduce the schema checks locally:

```sh
python3 -m pip install -r validation/requirements-ci.txt
python3 -B -m unittest discover -v -s validation -p 'test_*.py'
python3 -B validation/validate_schema_fixtures.py
python3 -B validation/check_gofmt.py
```

The CI job also runs `go test ./...`, `go vet ./...`, `go test -race ./...`, `go build ./...`, `go mod verify`, then builds and smokes the native Linux CLI. The cross-build job runs one matrix target per approved OS/architecture pair and validates the produced artifact without executing it.

## Local results

All checks below used Go 1.26.12 on Linux amd64. Go, Python unit, and schema validations were run in a clean environment with no inherited GitHub credential variables. No network-backed ReviewProof command was run.

- `python3 -B -m unittest discover -v -s validation -p 'test_*.py'`: **PASS**, 20 tests (18 Linux evidence-runner tests and 2 formatter tests).
- `python3 -B validation/validate_schema_fixtures.py`: **PASS**; Draft 2020-12 schema valid; 2 valid and 2 invalid contract fixtures behaved as expected; 6 C18 reports and 3 F02 reports accepted; negative schema, URI, and date-time canaries rejected.
- `python3 -B validation/check_gofmt.py`: **PASS**, all 118 tracked Go files formatted. Synthetic tests confirmed paths containing spaces and a leading dash are checked.
- Linux binary smoke: **PASS**, six cases; help/version exit 0 with stdout only; invalid/missing/unknown input exit 2 with exact diagnostics on stderr and empty stdout.
- Cross-build matrix: **PASS** for Linux amd64, Linux arm64, macOS amd64, macOS arm64, and Windows amd64. Names and binary headers matched. These are cross-compilation checks, not native execution results.
- `go test ./...`: **PASS**.
- `go vet ./...`: **PASS**.
- `go build ./...`: **PASS**.
- `go mod verify`: **PASS** (`all modules verified`).
- `go test -race ./...`: **PASS**.
- `git diff --check`: **PASS** after the final diff review.

Hosted CI evidence is reported by the PR's check rollup. No live acceptance result is claimed by this document.
