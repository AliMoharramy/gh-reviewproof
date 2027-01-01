# C22PS-F03 — Validation dependency artifact-integrity decision

Task: [issue #55](https://github.com/AliMoharramy/gh-reviewproof/issues/55) · Milestone C22

## Owner acknowledgement for the existing CI setup (2026-12-29)

The Product Owner acknowledged the following limitation for the current Linux x86-64, CPython 3.12.16 validation job only. CI checks the SHA-256 digests of all nine pinned wheels. The six available publisher attestations remain **cryptographically unverified**. The matching hashes establish that CI used the pinned files. They do not authenticate the publishers.

The existing conditional exception still covers only the exact wheels for `rfc3339-validator==0.1.4`, `rfc3987==1.3.8` and `six==1.17.0` identified below. This acknowledgement grants no new exception for other files, versions or platforms. The [advisory review](https://github.com/AliMoharramy/gh-reviewproof/issues/34) and its [remaining coverage gaps](C22-PS-R2-advisory-verification.md) stay open. Formal C22 acceptance and release approval remain separate decisions.

### Evidence checked for this decision

[PR #62](https://github.com/AliMoharramy/gh-reviewproof/pull/62) merged at `1b32e1a9bfcc21d5919602ffbf6a7e2b3bda6d63`. Its Git tree matches reviewed head `2f1445dd9f50e0b13f73d19348fc2d6633f2310b`. [Post-merge CI](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49264127319) passed.

At `3f4b874b76bf7049aa2da333b79ecf261f4404b0`, the [workflow](../.github/workflows/ci.yml), [requirements](../validation/requirements-ci.txt) and [Linux wheel lock](../validation/requirements-ci-linux-x86_64-py312.txt) were unchanged from that merge. All nine download receipts and all nine installation receipts in the [main verification job](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/52143540731/job/161237808043) matched the filenames, byte counts and SHA-256 values in the receipt table below. The nine package versions and hashes matched the requirements and lock. The job also passed `pip check`, the synthetic integrity checks and schema validation.

## Original planning record (2026-12-14)

Historical planning status: `C22PS_F03_PLAN_ARTIFACT_EVIDENCE_INCOMPLETE` (recorded before the owner authorization below).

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

## Original recommendation (superseded by owner authorization below)

This was the planning-time recommendation. The approved implementation replaces its shared-manifest and direct-index installation approach with a CI-specific lock and verified offline wheelhouse, as recorded in the appended amendment.

Choose option B for the existing validation job only. Preserve all nine package versions and the existing Linux x86-64, CPython 3.12.16 scope. Add one SHA-256 entry for the approved compatible wheel for each manifest package, after independently recomputing each selected archive's digest. Keep source distributions disallowed. Do not select `jsonschema[format]` or `jsonschema[format-nongpl]`; preserve the current explicit format-check pins and verify the installed graph remains the accepted nine packages.

Proposed installation invocation after owner approval:

`python3 -m pip install --disable-pip-version-check --require-hashes --only-binary=:all: --index-url https://pypi.org/simple -r validation/requirements-ci.txt`

With this policy, an unlisted dependency, absent hash, wrong archive digest, unavailable compatible wheel, or attempt to use an sdist must fail closed. An environment change that needs another wheel hash or package is a policy update for owner review, not an automatic fallback. The lock controls distribution bytes after approval; it does not authenticate the repository branch, CI workflow, Python bootstrap, PyPI account, or publisher's source code.

## Original proposed later implementation scope (superseded)

This proposal is retained as a planning-time record only. Its shared-manifest edit, direct installation command, and proposal for no new CI manifest are superseded by the owner authorization below.

Implementation is not authorized by this decision package. Issue #55 requires owner approval for package-lock or workflow changes and a separate authorized implementation task.

If approved, keep the implementation bounded to:

- `validation/requirements-ci.txt`: preserve all nine versions; add the independently recomputed SHA-256 hash for each approved Linux CPython 3.12 wheel; no extra requirements or version upgrades.
- `.github/workflows/ci.yml`: change only the existing pinned schema-validation install invocation to enforce hashes, binary-only selection, and the official PyPI index.
- `docs/C22PS-F03-integrity-decision.md`: record byte-verification receipts, the accepted lock and installation evidence, test outcomes, and remaining limitations.

No runtime package, new workflow, new manifest, schema, test gate, or platform contract expansion is proposed.

## Original proposed verification (planning-time record)

1. Start a clean Linux x86-64 runner and a new virtual environment under CPython 3.12.16. Record Python and bootstrap pip versions; do not treat pip as one of the nine validation packages.
2. Before installing, obtain each exact compatible wheel, record its official URL and PyPI-published SHA-256, independently compute SHA-256 over the downloaded bytes, and compare the results. Separately verify PyPI attestations where present and record the absence of provenance for the other releases. Do not infer the installed artifact from metadata alone.
3. Install from the existing manifest using the proposed hash-enforced, binary-only command. Confirm exact nine-package versions and the expected marker-resolved graph, then run `pip inspect` and `pip check`.
4. Using synthetic local-only distributions and no real package downloads, verify that a mismatched hash, missing hash, unlisted dependency, and sdist-only candidate are rejected. Confirm the sdist-only case fails before a build backend runs.
5. Run the existing Python validation unit suite, schema validation including negative schema and format canaries, and the full existing CI. Keep advisory coverage under #34 separate.

Expected positive result: clean hash-enforced installation, exact versions and dependency graph, `pip check` success, existing tests and schema canaries pass, and all existing CI jobs pass. Expected negative result: each synthetic integrity violation fails installation without executing an sdist build.

## Maintenance, owner decisions, and limitations at planning time

Each dependency update must be a reviewed change: inspect the new exact-version PyPI metadata and compatible wheel tags; confirm the dependency graph and markers; independently hash the chosen bytes; inspect provenance and publisher changes; update all direct/transitive pins and hashes together; run the clean installation and full existing CI; retain the verification record. Advisory review remains a separate issue and is not inferred from hash verification.

Owner decisions needed: approve option B and its Linux-only scope; approve the later manifest/workflow implementation; decide whether the three releases without PyPI provenance are acceptable when their exact bytes are independently hashed; and confirm that no additional contributor platforms are being promised. C21-PLAN's owner disposition, formal C22 acceptance, issue #34 advisory coverage, and release approval remain separate decisions.

Remaining limitations: no independently recomputed artifact hash; no identity for the exact archives installed by run 49152497504; no verified attestation signatures; three selected wheels show no PyPI provenance; `ubuntu-latest` is a moving runner label; pip remains bootstrap tooling outside the nine-package lock; no package/index compromise or publisher-code safety is established by hashing.

## Evidence references

- [Issue #55 — C22PS-F03](https://github.com/AliMoharramy/gh-reviewproof/issues/55)
- [PR #60](https://github.com/AliMoharramy/gh-reviewproof/pull/60), [reviewed PR-head CI](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49169052297), and [post-merge exact-SHA push CI](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49223238580)
- [C22PS-F01 runtime remediation](C22PS-F01-remediation.md) and [C22-PS-R2 advisory verification](C22-PS-R2-advisory-verification.md)
- [Pip secure installs](https://pip.pypa.io/en/stable/topics/secure-installs/) and [PyPI provenance](https://docs.pypi.org/using-pypi/package-security/provenance/)
- Exact-version PyPI release links are recorded in the artifact table above.
## Owner-authorized CI-specific implementation amendment — 2026-12-14

Authorization: [Product Owner comment #7690324080](https://github.com/AliMoharramy/gh-reviewproof/issues/55#issuecomment-7690324080). This amendment supersedes the earlier shared-manifest implementation proposal and the direct-from-index install command above. The planning material remains as history; the approved implementation is CI-specific.

### Entry baseline and scope

PR #61 is merged at 4424abc209761064d822e8118dbf8cbe70c81eca. Its merged tree f1e09c8dfeca9efa57d2eeddd6cb7e1bcb7321cc matches reviewed head 8ee54a1588fbacc218e89cf560921a721171c84f. Exact-SHA post-merge run [49230697453](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49230697453) passed all six jobs. Current main matched the approved starting SHA before implementation; issue #55 remained open and there was no competing open PR or implementation branch.

Authorized tracked paths only:
- validation/requirements-ci-linux-x86_64-py312.txt — new Linux x86-64 / CPython 3.12 CI hash lock.
- .github/workflows/ci.yml — the existing verify job's Python environment, install, parity, integrity, receipt and subsequent Python validation invocations only.
- this decision document — approved policy, artifact receipts, test outcomes and limitations.

The canonical validation/requirements-ci.txt remains unchanged byte-for-byte (base blob a1b65319d5a255c6d095bab436796aa2cc922dc8; historical raw-byte SHA-256 126bea7e4244a7147953f1b2a72b221108237c21e43bb90516a7a3003d938428). All nine versions remain exact. No local contributor platform expansion, runtime dependency, Go/toolchain/action pin, schema, gate, permanent test/tool file, OSV rerun, or production-code change is included.

### Actual wheel byte verification

The nine selected wheels were obtained from the explicit official PyPI index into temporary scratch storage with pip 24.0 on Windows / CPython 3.12.3, targeting CPython 3.12 and manylinux_2_17 x86-64. The command used was:

python -m pip --isolated download --no-deps --only-binary=:all: --no-cache-dir --index-url https://pypi.org/simple --platform manylinux_2_17_x86_64 --implementation cp --python-version 3.12 --abi cp312 --dest "$artifactScratch" -r "$manifest"

No wheel was installed, imported, or executed during artifact review. The exact nine-file set was inspected with Python standard-library zipfile: internal METADATA name/version and WHEEL tags matched the expected release filenames and target. PowerShell Get-FileHash and Python hashlib independently recomputed archive SHA-256; each result matched the exact file's PyPI JSON digests.sha256 value. The URLs below are the file URLs returned by the PyPI release JSON; no file was yanked and no nonempty release comment was present.

| Pin | Selected wheel and internal tag set | Official PyPI file | Published and recomputed SHA-256 |
| --- | --- | --- | --- |
| attrs==26.1.0 | attrs-26.1.0-py3-none-any.whl; py3-none-any | [wheel](https://files.pythonhosted.org/packages/64/b4/17d4b0b2a2dc85a6df63d1157e028ed19f90d4cd97c36717afef2bc2f395/attrs-26.1.0-py3-none-any.whl) | c647aa4a12dfbad9333ca4e71fe62ddc36f4e63b2d260a37a8b83d2f043ac309 |
| jsonschema==4.26.0 | jsonschema-4.26.0-py3-none-any.whl; py3-none-any | [wheel](https://files.pythonhosted.org/packages/69/90/f63fb5873511e014207a475e2bb4e8b2e570d655b00ac19a9a0ca0a385ee/jsonschema-4.26.0-py3-none-any.whl) | d489f15263b8d200f8387e64b4c3a75f06629559fb73deb8fdfb525f2dab50ce |
| jsonschema-specifications==2025.9.1 | jsonschema_specifications-2025.9.1-py3-none-any.whl; py3-none-any | [wheel](https://files.pythonhosted.org/packages/41/45/1a4ed80516f02155c51f51e8cedb3c1902296743db0bbc66608a0db2814f/jsonschema_specifications-2025.9.1-py3-none-any.whl) | 98802fee3a11ee76ecaca44429fda8a41bff98b00a0f2838151b113f210cc6fe |
| referencing==0.37.0 | referencing-0.37.0-py3-none-any.whl; py3-none-any | [wheel](https://files.pythonhosted.org/packages/2c/58/ca301544e1fa93ed4f80d724bf5b194f6e4b945841c5bfd555878eea9fcb/referencing-0.37.0-py3-none-any.whl) | 381329a9f99628c9069361716891d34ad94af76e461dcb0335825aecc7692231 |
| rpds-py==2026.6.3 | rpds_py-2026.6.3-cp312-cp312-manylinux_2_17_x86_64.manylinux2014_x86_64.whl; cp312-cp312-manylinux_2_17_x86_64 and cp312-cp312-manylinux2014_x86_64 | [wheel](https://files.pythonhosted.org/packages/04/8f/d2f3f532616be4d06c316ef119683e832bd3d41e112bf3a88f4151c95b17/rpds_py-2026.6.3-cp312-cp312-manylinux_2_17_x86_64.manylinux2014_x86_64.whl) | ecabd69db66de867690f9797f2f8fa27ba501bbc24540cbdbdc649cd15888ba6 |
| rfc3339-validator==0.1.4 | rfc3339_validator-0.1.4-py2.py3-none-any.whl; py2-none-any and py3-none-any | [wheel](https://files.pythonhosted.org/packages/7b/44/4e421b96b67b2daff264473f7465db72fbdf36a07e05494f50300cc7b0c6/rfc3339_validator-0.1.4-py2.py3-none-any.whl) | 24f6ec1eda14ef823da9e36ec7113124b39c04d50a4d3d3a3c2859577e7791fa |
| rfc3987==1.3.8 | rfc3987-1.3.8-py2.py3-none-any.whl; py2-none-any and py3-none-any | [wheel](https://files.pythonhosted.org/packages/65/d4/f7407c3d15d5ac779c3dd34fbbc6ea2090f77bd7dd12f207ccf881551208/rfc3987-1.3.8-py2.py3-none-any.whl) | 10702b1e51e5658843460b189b185c0366d2cf4cff716f13111b0ea9fd2dce53 |
| six==1.17.0 | six-1.17.0-py2.py3-none-any.whl; py2-none-any and py3-none-any | [wheel](https://files.pythonhosted.org/packages/b7/ce/149a00dd41f10bc29e5921b496af8b574d8413afcd5e30dfa0ed46c2cc5e/six-1.17.0-py2.py3-none-any.whl) | 4721f391ed90541fddacab5acf947aa0d3dc7d27b2e1e8eda2be8970586c3274 |
| typing-extensions==4.15.0 | typing_extensions-4.15.0-py3-none-any.whl; py3-none-any | [wheel](https://files.pythonhosted.org/packages/18/67/36e9267722cc04a6b9f15c7f3441c2363321a3ea07da7ae0c0707beb2a9c/typing_extensions-4.15.0-py3-none-any.whl) | f0fa19c6845758ab08074a0cfa8b7aecb71c999ca73d62883bc25cc018c4e548 |

### Provenance and residual risk

The PyPI Integrity API returned one publish/v1 attestation for each of the six wheels whose release pages show provenance. Each statement named the exact wheel and had a subject SHA-256 equal to both the published digest and the independently recomputed bytes. Publisher repositories/workflows matched the project's PyPI source URLs:
- attrs: python-attrs/attrs, pypi-package.yml.
- jsonschema: python-jsonschema/jsonschema, ci.yml.
- jsonschema-specifications: python-jsonschema/jsonschema-specifications, ci.yml.
- referencing: python-jsonschema/referencing, ci.yml.
- rpds-py: crate-py/rpds, CI.yml.
- typing-extensions: python/typing_extensions, publish.yml.

The three exact legacy wheels rfc3339_validator-0.1.4-py2.py3-none-any.whl, rfc3987-1.3.8-py2.py3-none-any.whl and six-1.17.0-py2.py3-none-any.whl had no PyPI provenance. The Product Owner's conditional exception applies only to these filenames; their archive bytes match the published digests and no yanked/comment warning was observed.

Cryptographic signature and transparency-log verification for the six available attestations was unavailable with the permitted installed tooling. This environment had no pypi-attestations or Sigstore verifier. Existing gh 2.106.1 verifies GitHub attestation bundles and does not directly consume PyPI's PEP 740 Integrity API object format. No verifier dependency was installed and no credentials were used. This is unavailable verification, not a failed attestation; do not treat publisher claims or matching subjects as a verified signature. Final acceptance must account for this limitation. PyPI describes provenance as origin evidence, not proof of safe source or build output; [Integrity API](https://docs.pypi.org/api/integrity/), [attestation consumption guidance](https://docs.pypi.org/attestations/consuming-attestations/) and [PyPI security model](https://docs.pypi.org/attestations/security-model/) explain the format and limits.

### Approved CI behavior and reproducible checks

The existing verify job now uses a fresh temporary CPython 3.12.16 venv, records its Python and bootstrap pip versions, and runs all later Python validation with that interpreter. The bootstrap pip is recorded separately and is not one of the nine lock entries.

Before package use, the inline parity check normalizes names and fails on missing, extra, duplicate, or version-drifted pins and malformed/missing hashes. Synthetic parity mutations exercise each rejection. The workflow downloads only hash-locked binary wheels from https://pypi.org/simple with a bounded timeout/retry and no cache. It verifies the exact nine-file wheelhouse, total-size bound, archive digests, METADATA identity and WHEEL tags before install.

The install is offline from the single verified local wheelhouse, using --no-index, --require-hashes and --only-binary=:all:. Pip's install report records each local wheel URL and SHA-256; pip inspect confirms exact installed versions and emits the resolved dependency metadata; pip check must pass. Synthetic, local-only checks reject wrong and missing hashes, an unlisted dependency, and an sdist-only candidate. The sdist fixture's backend writes a marker if invoked; the check requires failure before that marker appears. No package index, authentication, build backend, or downloaded package is involved in those synthetic checks.

Reproducible commands in the CI verify job:
- Download: python -m pip --disable-pip-version-check download --require-hashes --only-binary=:all: --no-cache-dir --timeout 20 --retries 1 --index-url https://pypi.org/simple --platform manylinux_2_17_x86_64 --implementation cp --python-version 3.12 --abi cp312 --dest "$VALIDATION_WHEELHOUSE" -r validation/requirements-ci-linux-x86_64-py312.txt
- Install from the verified wheelhouse: python -m pip --disable-pip-version-check install --report "$VALIDATION_INSTALL_REPORT" --require-hashes --only-binary=:all: --no-cache-dir --no-index --find-links "$VALIDATION_WHEELHOUSE" -r validation/requirements-ci-linux-x86_64-py312.txt
- Inventory and consistency: python -m pip inspect --local; python -m pip check.
- Existing verification: python -B -m unittest discover -v -s validation -p 'test_*.py'; python -B validation/validate_schema_fixtures.py; python validation/check_gofmt.py; python -B validation/check_cli_smoke.py <built-cli>; go test ./...; go vet ./...; go test -race ./...; go build ./...; go mod verify; five existing cross-build jobs.

Pre-CI local outcomes: all nine actual archive hashes matched PyPI's published digests; exact filenames, internal Name/Version and compatible wheel tags passed; all seven synthetic parity failures rejected; synthetic wrong-hash, missing-hash, unlisted-dependency and sdist-only cases were rejected with pip 24.0, with no build marker. The local host was Windows / CPython 3.12.3 and could not install the Linux rpds wheel; target-platform installation and project gates were therefore verified in GitHub Actions.

CI evidence: [workflow run 49240270408](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49240270408) completed successfully for PR #62 at `b8ebde6e1078ee4a1187a9a5a72e50ef1ae4eb54`. All six jobs passed, including the [verify job](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49240270408/job/151484819676) and all five existing cross-build jobs. The verify job used CPython 3.12.16 and pip 25.0.1. It passed canonical/CI lock parity and synthetic parity failures; downloaded and verified exactly the nine approved wheels; installed them offline from the verified wheelhouse with `--require-hashes --only-binary=:all:`; recorded an install report and per-wheel filename/SHA-256 receipts; confirmed nine validation packages plus the pip bootstrap in `pip inspect`; and passed `pip check`. The logged installed-wheel filenames and hashes match the table above. Synthetic wrong/missing hash, unlisted dependency, and sdist-only pre-backend checks passed. The same run passed 58 Python tests, schema/format fixtures and negative canaries, gofmt over 119 tracked Go files, `go test ./...`, `go vet ./...`, `go test -race ./...`, `go build ./...`, `go mod verify`, CLI smoke checks, and all five cross-build jobs.

### Acceptance boundary

This authorization is for the bounded CI-specific implementation and a draft PR only. It is not final artifact-integrity or release acceptance. Issue #55 remains open; no merge, release, OSV rerun, or formal C22/C21 closure is authorized. The exact three-wheel provenance exception does not extend to other artifacts. Available attestations remain cryptographically unverified under current permitted tooling; issue #34 advisory coverage remains separate.


## C22PS-F03-R1 evidence — 2026-12-14

This section records the bounded R1 follow-up. The planning and original F03 implementation records above remain historical and unchanged.

### Entry, scope, and corrected revision

- Independent findings R1-01 and R1-02 were read from issue #55. The existing draft PR #62 remained open at required starting head `4af7942d0d6fdc17a2d05e481617611da6dd829b`, based on approved `4424abc209761064d822e8118dbf8cbe70c81eca`. Issue #55 remains open.
- R1 changed only `.github/workflows/ci.yml` and this evidence note. The canonical manifest `validation/requirements-ci.txt` remains byte-for-byte unchanged (blob `a1b65319d5a255c6d095bab436796aa2cc922dc8`); the CI hash lock `validation/requirements-ci-linux-x86_64-py312.txt` was not changed by R1 (blob `cbff2d5304f079ebf1287e2012e4eabb82215d31`). No digest was regenerated.
- Corrected R1 workflow revision: `b8b1385a6d743af2e613fda1bbbbaa6a90dddce3`. Its exact [PR-head run 49256197090](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49256197090) passed all six jobs, including the [verify job logs](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49256197090/job/151538365142).

### Environment guard and task-owned isolation

Before artifact acquisition, the verify job now fails closed unless GitHub reports Linux / X64 and the active interpreter reports Linux, x86_64, CPython 3.12.16. The hosted run recorded `runner=Linux/X64; Python=cpython 3.12.16; machine=x86_64`. Six synthetic guard cases rejected a Windows runner, ARM64 runner, Darwin, aarch64, PyPy, and CPython 3.12.15.

The job creates a unique `mktemp -d` root directly under the canonical `RUNNER_TEMP`, scoped by GitHub run ID and attempt. The venv, wheelhouse, pip reports, synthetic fixtures, and CLI executable all live beneath that root. The venv's `pyvenv.cfg` says `include-system-site-packages = false`; runtime checks confirmed `site.ENABLE_USER_SITE is False` and found no external site-packages on `sys.path`. All existing verify-job Python validation continues through this venv interpreter. Pip configuration is cleared and set to `/dev/null`; wheel acquisition uses only official PyPI, and both production and synthetic installs are offline with `--no-index` and a single local `--find-links` directory.

The setup step has a failure trap. A final `if: always()` cleanup validates the canonical direct-child path, run-specific prefix, and owner marker before removing only that root. Synthetic cleanup tests created distinct roots, confirmed that an unowned directory was rejected with exit 64 while its sentinel remained, and confirmed that deleting one task-owned test root preserved its peer and the primary root. The successful run removed the primary root. The intermediate failure run 49254779148 also executed the cleanup step successfully, demonstrating cleanup after a failed validation step.

### Synthetic install-path regressions

The four existing local-only pip-download rejections and all seven manifest-parity rejection cases remain in place. R1 adds five actual offline `pip install` cases, each in a fresh venv verified to exclude system/user site-packages. Each install uses the production flags and the exact printed, fully expanded command is retained in the [verify job log](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49256197090/job/151538365142):

```text
<case-venv>/bin/python -m pip --disable-pip-version-check install --report <case>/install-report.json --require-hashes --only-binary=:all: --no-cache-dir --no-index --find-links <task-root>/.../wheels -r <case>/requirements.txt
```

| Install case | Exit | Observed pip result |
| --- | ---: | --- |
| Positive control, matching wheel hash | 0 | Installed `synthetic-install-positive==1.0`; install report matched its local file URL and SHA-256, and `pip inspect` found it in the fresh venv. |
| Incorrect hash | 1 | `ERROR: THESE PACKAGES DO NOT MATCH THE HASHES FROM THE REQUIREMENTS FILE`. |
| Missing hash | 1 | `ERROR: Hashes are required in --require-hashes mode`. |
| Unlisted transitive dependency | 1 | Same required-hash error; pip's detail line identified `synthetic-install-dependency==1.0` as missing a listed hash. |
| Sdist-only candidate | 1 | `ERROR: No matching distribution found for synthetic-sdist-only==1.0`; backend marker remained absent. |

The preserved download cases also returned exit 1 for wrong hash, missing hash, unlisted dependency, and sdist-only candidate, with the corresponding pip error lines recorded in the job log; both sdist cases confirmed the backend marker was absent. All synthetic commands used only local wheels/sdist, `--no-index`, and `--find-links`; no network, package index, credential, or external test dependency was involved.

Two intermediate R1 runs refined the expected reason assertions. The first log review caught that a broad `hash` substring could match a temporary path. The next run exposed pip 25.0.1's actual unlisted-dependency wording: it reports the required-hash error plus a package-specific missing-hash detail line. The final assertions now require the exact `ERROR:` reason line and, for the transitive case, the package detail line. Run 49254779148 failed only because the assertion expected different wording; its cleanup passed. The corrected exact-head run 49256197090 passed.

### Wheel byte-size and installed-artifact receipts

The successful exact-head run logged matching download and installed-artifact filenames, sizes, and SHA-256 values for all nine approved wheels. The size is the observed archive byte count.

| Package | Wheel filename | Size (bytes) | SHA-256 |
| --- | --- | ---: | --- |
| attrs 26.1.0 | `attrs-26.1.0-py3-none-any.whl` | 67548 | `c647aa4a12dfbad9333ca4e71fe62ddc36f4e63b2d260a37a8b83d2f043ac309` |
| jsonschema 4.26.0 | `jsonschema-4.26.0-py3-none-any.whl` | 90630 | `d489f15263b8d200f8387e64b4c3a75f06629559fb73deb8fdfb525f2dab50ce` |
| jsonschema-specifications 2025.9.1 | `jsonschema_specifications-2025.9.1-py3-none-any.whl` | 18437 | `98802fee3a11ee76ecaca44429fda8a41bff98b00a0f2838151b113f210cc6fe` |
| referencing 0.37.0 | `referencing-0.37.0-py3-none-any.whl` | 26766 | `381329a9f99628c9069361716891d34ad94af76e461dcb0335825aecc7692231` |
| rpds-py 2026.6.3 | `rpds_py-2026.6.3-cp312-cp312-manylinux_2_17_x86_64.manylinux2014_x86_64.whl` | 366189 | `ecabd69db66de867690f9797f2f8fa27ba501bbc24540cbdbdc649cd15888ba6` |
| rfc3339-validator 0.1.4 | `rfc3339_validator-0.1.4-py2.py3-none-any.whl` | 3490 | `24f6ec1eda14ef823da9e36ec7113124b39c04d50a4d3d3a3c2859577e7791fa` |
| rfc3987 1.3.8 | `rfc3987-1.3.8-py2.py3-none-any.whl` | 13377 | `10702b1e51e5658843460b189b185c0366d2cf4cff716f13111b0ea9fd2dce53` |
| six 1.17.0 | `six-1.17.0-py2.py3-none-any.whl` | 11050 | `4721f391ed90541fddacab5acf947aa0d3dc7d27b2e1e8eda2be8970586c3274` |
| typing-extensions 4.15.0 | `typing_extensions-4.15.0-py3-none-any.whl` | 44614 | `f0fa19c6845758ab08074a0cfa8b7aecb71c999ca73d62883bc25cc018c4e548` |

The final install receipt set matched all nine local wheel filenames, sizes, and lock hashes. `pip inspect` reported exactly nine validation packages plus its pip bootstrap (`25.0.1`); `pip check` passed.

### Hosted gates and boundary

Run 49256197090 passed all six jobs. The verify job passed 58 Python tests, schema and format canaries, gofmt across 119 tracked Go files, `go test ./...`, `go vet ./...`, `go test -race ./...`, `go build ./...`, `go mod verify`, all six native Linux offline CLI smoke cases, and task-root cleanup. All five existing cross-build jobs passed. The workflow triggers, repository permissions, action pins, toolchain versions, checkout credential controls, regression gates, and cross-build definitions are unchanged.

**Historical R1 status: `C22PS_F03_R1_READY_FOR_INDEPENDENT_REVIEW`.** Issue #55 and draft PR #62 were open at the time of this review. The six available PyPI provenance statements remain cryptographically unverified with the permitted tooling; the owner-approved exception remains limited to the same three exact legacy wheels. No advisory rerun, verifier/dependency addition, merge, release, or formal C21/C22 closure was performed.