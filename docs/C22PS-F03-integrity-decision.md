# C22PS-F03 — Validation dependency artifact-integrity decision

Status: `C22PS_F03_PLAN_ARTIFACT_EVIDENCE_INCOMPLETE`

Recorded: 2026-12-14

Task: [issue #55](https://github.com/AliMoharramy/gh-reviewproof/issues/55) · Milestone C22

Reviewed base: `34eba5edcccdfd910c6e6de8440373715fed87ad` (current `main` at entry; PR #60 merge commit)

PR #60 reviewed head: `e583cb5ebc1f523f6d438d490c0d2df68b4650c6`. PR-head CI [49169052297](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49169052297) passed all six jobs before merge. The exact post-merge push CI [49223238580](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49223238580) passed all six jobs on reviewed base `34eba5edcccdfd910c6e6de8440373715fed87ad`.

## Scope and prerequisites

This is a documentation and feasibility decision only. No package installation, dependency audit, workflow, runtime, schema, test, or gate change was performed. Issue #34 remains open and separate; this record does not repeat the advisory review or claim vulnerability clearance.

At entry, issues #53 and #54 were closed; #34 and #55 were open. C21-PLAN (#35) remains open pending owner disposition and independent assessor capacity. Formal C22 remains blocked on C21; this separate F03 plan neither changes that status nor asserts formal C22 acceptance. GitHub search found no open PR or matching branch before the claim. The decision-only claim is [recorded on #55](https://github.com/AliMoharramy/gh-reviewproof/issues/55#issuecomment-7689753619).

The project instructions, current `main` task file, `SECURITY.md`, quality gates, PRD, TDD, threat model, report schema, and ADR register were reviewed at this base. No F03-specific schema or ADR existed. The report schema is unchanged; ADR-002/TDD keep Python validation tooling outside the stdlib-only Go runtime, and TDD requires review before adding runtime dependencies.

## Accepted validation environment and inventory

The [requirements manifest](../validation/requirements-ci.txt) contains nine exact pins and no environment-marker syntax. The [CI workflow](../.github/workflows/ci.yml) runs Python validation on GitHub-hosted `ubuntu-latest`, Linux x86-64, CPython 3.12.16. Cross-build jobs do not install these Python dependencies. This plan preserves the existing validation target and makes no wider contributor-platform promise.

| Exact requirement pin | Dependency edges observed in historical `pip inspect` |
| --- | --- |
| `attrs==26.1.0` | Required by `jsonschema` and `referencing` |
| `jsonschema==4.26.0` | Requires `attrs`, `jsonschema-specifications`, `referencing`, `rpds-py` |
| `jsonschema-specifications==2025.9.1` | Requires `referencing` |
| `referencing==0.37.0` | Requires `attrs`, `rpds-py`, and `typing-extensions` when `python_version < 3.13` |
| `rpds-py==2026.6.3` | Required by `jsonschema` and `referencing` |
| `rfc3339-validator==0.1.4` | Requires `six`; explicitly pinned |
| `rfc3987==1.3.8` | Explicitly pinned |
| `six==1.17.0` | Required by `rfc3339-validator` |
| `typing-extensions==4.15.0` | Explicit pin; marker is active under Python 3.12 |

All nine appear as explicit requirements in the manifest, including packages that also satisfy transitive edges. `jsonschema` advertises optional `format` and `format-nongpl` extras. The accepted historical install did not request either extra; `rfc3339-validator`, `rfc3987`, and `six` were present because the manifest lists them explicitly. The current schema validator uses `FormatChecker` for date-time and URI canaries, so the existing format-check pins are retained.

`pip` 25.0.1 was bootstrap tooling supplied with the Python 3.12.16 environment, not one of the nine validation packages. This plan does not add pip to `requirements-ci.txt`; the exact CI bootstrap version must be recorded and hash-mode behavior verified if implementation is approved.

### Historical installation evidence

The accepted [R2 verification note](C22-PS-R2-advisory-verification.md) records historical diagnostic run [49152497504](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49152497504), dated 2026-12-13 UTC. In a fresh virtual environment on CPython 3.12.16, all nine pins installed at the requested versions, `pip inspect` 25.0.1 captured a complete graph, `pip check` exited 0, and metadata parsing reported no issues, unresolved active requirements, or inventory warnings. The note records the hosted manifest raw-byte SHA-256 as `126bea7e4244a7147953f1b2a72b221108237c21e43bb90516a7a3003d938428`; F01/F02 say the manifest was unchanged.

This is historical evidence of a resolved package graph and successful installation, not current verification and not artifact integrity. The run did not record installed archive filenames or SHA-256 values. Its nine OSV queries were unavailable; the other source queries do not establish blanket advisory clearance. No OSV request was repeated for this plan.

## Official PyPI release metadata observed

The following filenames, tags, published SHA-256 values, and provenance indicators were read from exact-version PyPI release pages on 2026-12-14. Digests below are PyPI-provided metadata, not independently recomputed hashes and not proof of the artifact installed in the historical run.

| Release | Selected Linux CPython 3.12 wheel | Published SHA-256 | Provenance shown by PyPI |
| --- | --- | --- | --- |
| [attrs 26.1.0](https://pypi.org/project/attrs/26.1.0/) | `attrs-26.1.0-py3-none-any.whl` (`py3-none-any`) | `c647aa4a12dfbad9333ca4e71fe62ddc36f4e63b2d260a37a8b83d2f043ac309` | Yes |
| [jsonschema 4.26.0](https://pypi.org/project/jsonschema/4.26.0/) | `jsonschema-4.26.0-py3-none-any.whl` (`py3-none-any`) | `d489f15263b8d200f8387e64b4c3a75f06629559fb73deb8fdfb525f2dab50ce` | Yes |
| [jsonschema-specifications 2025.9.1](https://pypi.org/project/jsonschema-specifications/2025.9.1/) | `jsonschema_specifications-2025.9.1-py3-none-any.whl` (`py3-none-any`) | `98802fee3a11ee76ecaca44429fda8a41bff98b00a0f2838151b113f210cc6fe` | Yes |
| [referencing 0.37.0](https://pypi.org/project/referencing/0.37.0/) | `referencing-0.37.0-py3-none-any.whl` (`py3-none-any`) | `381329a9f99628c9069361716891d34ad94af76e461dcb0335825aecc7692231` | Yes |
| [rpds-py 2026.6.3](https://pypi.org/project/rpds-py/2026.6.3/) | `rpds_py-2026.6.3-cp312-cp312-manylinux_2_17_x86_64.manylinux2014_x86_64.whl` (CPython 3.12, Linux glibc 2.17+, x86-64) | `ecabd69db66de867690f9797f2f8fa27ba501bbc24540cbdbdc649cd15888ba6` | Yes |
| [rfc3339-validator 0.1.4](https://pypi.org/project/rfc3339-validator/0.1.4/) | `rfc3339_validator-0.1.4-py2.py3-none-any.whl` (`py2.py3-none-any`) | `24f6ec1eda14ef823da9e36ec7113124b39c04d50a4d3d3a3c2859577e7791fa` | No |
| [rfc3987 1.3.8](https://pypi.org/project/rfc3987/1.3.8/) | `rfc3987-1.3.8-py2.py3-none-any.whl` (`py2.py3-none-any`) | `10702b1e51e5658843460b189b185c0366d2cf4cff716f13111b0ea9fd2dce53` | No |
| [six 1.17.0](https://pypi.org/project/six/1.17.0/) | `six-1.17.0-py2.py3-none-any.whl` (`py2.py3-none-any`) | `4721f391ed90541fddacab5acf947aa0d3dc7d27b2e1e8eda2be8970586c3274` | No |
| [typing-extensions 4.15.0](https://pypi.org/project/typing-extensions/4.15.0/) | `typing_extensions-4.15.0-py3-none-any.whl` (`py3-none-any`) | `f0fa19c6845758ab08074a0cfa8b7aecb71c999ca73d62883bc25cc018c4e548` | Yes |

The eight universal wheels are platform-independent Python distributions. `rpds-py` is compiled and platform-tagged; the exact CPython 3.12 Linux x86-64 wheel exists. PyPI also publishes source distributions. Building `rpds-py` from source requires Rust, and all source distributions can invoke build backends and resolve build requirements outside this runtime manifest.

PyPI displays publish provenance for the selected wheels of attrs, jsonschema, jsonschema-specifications, referencing, rpds-py, and typing-extensions. It displays no provenance for rfc3339-validator, rfc3987, or six. These are page-level observations only: no signature or transparency-log entry was independently verified. PyPI describes provenance as origin evidence, not proof that source code or its build environment is safe. See [PyPI provenance documentation](https://docs.pypi.org/using-pypi/package-security/provenance/).

No wheel or source archive bytes were downloaded or hashed in this planning task. These metadata digests cannot yet be copied into an approved lock, and the historical installed artifacts cannot be mapped to the rows above.

## Policy comparison

| Policy | Reproducibility and integrity | Compatibility and provenance | Maintenance |
| --- | --- | --- | --- |
| A. Exact versions only | Preserves package versions, but does not bind installs to archive bytes. Pip can select an sdist or compatible wheel; an index or transport change can alter bytes without changing a version string. | Minimal cross-platform friction, but no artifact-level verification. | Lowest now; does not meet the artifact-integrity objective. |
| B. Exact versions with pip hashes and binary-only selection | Locally reviewed SHA-256 values bind each requirement to an approved wheel. `--require-hashes` requires a pin and local hash for every requirement and transitive dependency; missing or mismatched hashes fail. `--only-binary=:all:` prevents sdist/build-isolation execution and fails if a compatible wheel is unavailable. | Fits the existing Linux x86-64, CPython 3.12.16 validation job. The selected rpds wheel is CPython 3.12 manylinux x86-64. PyPI provenance is shown for six selected wheels and absent for three; hashes still need independent byte verification. | One lock remains small: nine exact pins and nine approved wheel hashes. Any package, Python, OS, or architecture change requires lock review. |
| C. Platform-specific lock manifests or immutable wheelhouse | Can cover separately approved Linux, Windows, and macOS environments with exact artifact sets. A wheelhouse can improve availability and retention. | Would create a broader contributor/platform contract than the current Python job. A wheelhouse adds hosting, access, retention, and synchronization decisions. | More manifests, hashes, CI selection logic, and update work. Defer unless the owner expands supported environments or needs private artifact retention. |

The expected pip behavior follows the [pip secure installs documentation](https://pip.pypa.io/en/stable/topics/secure-installs/). Current hash-mode behavior must still be verified using the exact pip supplied by the approved CI runtime before implementation is accepted.

## Recommendation

Choose option B for the existing validation job only. Preserve all nine package versions and the existing Linux x86-64, CPython 3.12.16 scope. Add one SHA-256 entry for the approved compatible wheel for each manifest package, after independently recomputing each selected archive's digest. Keep source distributions disallowed. Do not select `jsonschema[format]` or `jsonschema[format-nongpl]`; preserve the current explicit format-check pins and verify the installed graph remains the accepted nine packages.

Proposed installation invocation after owner approval:

`python3 -m pip install --disable-pip-version-check --require-hashes --only-binary=:all: --index-url https://pypi.org/simple -r validation/requirements-ci.txt`

With this policy, an unlisted dependency, absent hash, wrong archive digest, unavailable compatible wheel, or attempt to use an sdist must fail closed. An environment change that needs another wheel hash or package is a policy update for owner review, not an automatic fallback. The lock controls distribution bytes after approval; it does not authenticate the repository branch, CI workflow, Python bootstrap, PyPI account, or publisher's source code.

## Proposed later implementation scope

Implementation is not authorized by this decision package. Issue #55 requires owner approval for package-lock or workflow changes and a separate authorized implementation task.

If approved, keep the implementation bounded to:

- `validation/requirements-ci.txt`: preserve all nine versions; add the independently recomputed SHA-256 hash for each approved Linux CPython 3.12 wheel; no extra requirements or version upgrades.
- `.github/workflows/ci.yml`: change only the existing pinned schema-validation install invocation to enforce hashes, binary-only selection, and the official PyPI index.
- `docs/C22PS-F03-integrity-decision.md`: record byte-verification receipts, the accepted lock and installation evidence, test outcomes, and remaining limitations.

No runtime package, new workflow, new manifest, schema, test gate, or platform contract expansion is proposed.

## Proposed verification for that later task

1. Start a clean Linux x86-64 runner and a new virtual environment under CPython 3.12.16. Record Python and bootstrap pip versions; do not treat pip as one of the nine validation packages.
2. Before installing, obtain each exact compatible wheel, record its official URL and PyPI-published SHA-256, independently compute SHA-256 over the downloaded bytes, and compare the results. Separately verify PyPI attestations where present and record the absence of provenance for the other releases. Do not infer the installed artifact from metadata alone.
3. Install from the existing manifest using the proposed hash-enforced, binary-only command. Confirm exact nine-package versions and the expected marker-resolved graph, then run `pip inspect` and `pip check`.
4. Using synthetic local-only distributions and no real package downloads, verify that a mismatched hash, missing hash, unlisted dependency, and sdist-only candidate are rejected. Confirm the sdist-only case fails before a build backend runs.
5. Run the existing Python validation unit suite, schema validation including negative schema and format canaries, and the full existing CI. Keep advisory coverage under #34 separate.

Expected positive result: clean hash-enforced installation, exact versions and dependency graph, `pip check` success, existing tests and schema canaries pass, and all existing CI jobs pass. Expected negative result: each synthetic integrity violation fails installation without executing an sdist build.

## Maintenance, owner decisions, and limitations

Each dependency update must be a reviewed change: inspect the new exact-version PyPI metadata and compatible wheel tags; confirm the dependency graph and markers; independently hash the chosen bytes; inspect provenance and publisher changes; update all direct/transitive pins and hashes together; run the clean installation and full existing CI; retain the verification record. Advisory review remains a separate issue and is not inferred from hash verification.

Owner decisions needed: approve option B and its Linux-only scope; approve the later manifest/workflow implementation; decide whether the three releases without PyPI provenance are acceptable when their exact bytes are independently hashed; and confirm that no additional contributor platforms are being promised. C21-PLAN's owner disposition, formal C22 acceptance, issue #34 advisory coverage, and release approval remain separate decisions.

Remaining limitations: no independently recomputed artifact hash; no identity for the exact archives installed by run 49152497504; no verified attestation signatures; three selected wheels show no PyPI provenance; `ubuntu-latest` is a moving runner label; pip remains bootstrap tooling outside the nine-package lock; no package/index compromise or publisher-code safety is established by hashing.

## Evidence references

- [Issue #55 — C22PS-F03](https://github.com/AliMoharramy/gh-reviewproof/issues/55)
- [PR #60](https://github.com/AliMoharramy/gh-reviewproof/pull/60), [reviewed PR-head CI](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49169052297), and [post-merge exact-SHA push CI](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49223238580)
- [C22PS-F01 runtime remediation](C22PS-F01-remediation.md) and [C22-PS-R2 advisory verification](C22-PS-R2-advisory-verification.md)
- [Pip secure installs](https://pip.pypa.io/en/stable/topics/secure-installs/) and [PyPI provenance](https://docs.pypi.org/using-pypi/package-security/provenance/)
- Exact-version PyPI release links are recorded in the artifact table above.