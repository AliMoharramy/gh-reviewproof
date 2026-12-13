> **Current follow-up (2026-12-13):** Exact Python dependency checks are recorded in [C22-PS-R1 advisory verification](C22-PS-R1-advisory-verification.md) at reviewed base `0554e95a9e968bb5cc549a424c14b400de018bf0`. The current disposition is `C22_PS_R1_PARTIAL_EVIDENCE_READY`: PyPI's nine exact release records returned empty vulnerability arrays, while exact OSV/GitHub Advisory Database coverage and a retained full resolved graph remain unavailable. PR #56's Python 3.12.16 update and PR #57's Go 1.26.12 builder selection are merged and their exact-head CI succeeded. The Go 1.27.4 note and all other assessment details below remain historical evidence bound to their stated base; no broad clearance or release approval is implied.

# C22-PS — Supply-Chain, Dependency and Toolchain Security Review

**Assessment state:** `C22_PS_ADVISORY_VERIFICATION_INCOMPLETE`
**Assessment date:** 2026-12-13
**Reviewed base:** `fad95600b3b6c4910a7d16747fed646adedd5814` (`main`)
**Scope:** Evidence-only review for the future alpha release. This is not formal C22 acceptance, blanket vulnerability clearance, or release approval.

## Review boundary and prerequisite evidence

The approved evidence-only prerequisite PR #51 is merged at `fad95600b3b6c4910a7d16747fed646adedd5814`. Its exact-SHA post-merge push CI run [49101099352](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49101099352) succeeded. The merge adds only `docs/C22-PV-extension-dispatch-verification.md`, matching the approved evidence change. Issue #31 remains open and blocked. Issue #34 was claimed after checking its activity; no conflicting open PR or branch existed at review start.

This review used the clean isolated branch `audit/34-supply-chain-review`, based on that SHA. The pre-existing dirty file in the user's original workspace was preserved. The sole tracked path authorized for this report is `docs/C22-PS-supply-chain-review.md`.

## Component and build inventory

| Component | Exact revision-bound observation | Exposure and notes |
| --- | --- | --- |
| Go module | `github.com/AliMoharramy/gh-reviewproof`; `go 1.26.0`; no external `require` entries and no `go.sum`. | Production Go source uses the standard library only. Source imports include `encoding/json` and `net/http`; no third-party Go module is part of the production graph. `go mod verify` therefore does not assess toolchain or standard-library advisories. |
| CI Go builder | `.github/workflows/ci.yml` selects Go `1.26.12`, sets `GOTOOLCHAIN: local`, and disables Go caching. | Go 1.26.12 is the current 1.26 patch release and includes the December 8, 2026 standard-library security fixes listed below. `go.mod` remains the language compatibility baseline, not the exact CI toolchain. |
| Planned release builder | `docs/TDD.md` still names Go `1.27.4` as its release builder proposal. | This proposal is stale as of this assessment: Go 1.27.5 was released December 8 and fixes six standard-library advisories affecting the 1.27 line. No release workflow currently consumes the proposal. |
| GitHub CLI | ADR-020 documents feature floor `v2.103.0` for `gh auth token --no-refresh`. Retained C22-PV evidence records local GitHub CLI `2.106.1`; this was not reinstalled or authenticated for this review. | The feature floor predates seven upstream fixes in `v2.106.0`. Recommend `v2.106.0` or newer as the minimum candidate and `v2.106.1` as the current candidate, subject to the native compatibility matrix. No supported minimum/current matrix is implemented or verified here. |
| CI Python runtime | `actions/setup-python` is configured for a Python 3.12 patch level that is behind an official security update. | This is validation-only and is not linked into the Go executable. It runs the Python validation scripts and installs the pinned packages. An official patched update for the configured Python line is available from upstream. Exact version information is withheld from this public note pending a maintainer-confirmed private reporting route. The CI runtime pin is therefore behind the available patched 3.12 line. |
| Python validation dependencies | `validation/requirements-ci.txt` pins nine versions: `attrs==26.1.0`, `jsonschema==4.26.0`, `jsonschema-specifications==2025.9.1`, `referencing==0.37.0`, `rpds-py==2026.6.3`, `rfc3339-validator==0.1.4`, `rfc3987==1.3.8`, `six==1.17.0`, and `typing-extensions==4.15.0`. | `validation/validate_schema_fixtures.py` imports `jsonschema`; the remaining packages are pinned as its validation/format dependency stack. The manifest pins versions but has no artifact hashes or `--require-hashes` enforcement. These packages are installed during CI and are not shipped with ReviewProof. |
| GitHub Actions | Three third-party actions are pinned by full 40-character commit SHA: `actions/checkout@d23441a48e516b6c34aea4fa41551a30e30af803` (v6.1.0), `actions/setup-go@924ae3a1cded613372ab5595356fb5720e22ba16` (v6.5.0), and `actions/setup-python@83679a892e2d95755f2dac6acb0bfd1e9ac5d548` (v6.1.0). | Each SHA prefix and release correspondence was checked against the upstream signed release page. Full-SHA pinning fixes the selected action source revision but does not independently establish the action build, runner image, downloaded toolchain, or dependency integrity. |
| Build and artifact verification | CI builds tests and five cross-target executables using `go build -trimpath`; `validation/verify_cross_build_artifact.py` checks the expected artifact name, binary format and target metadata. | CI runs the native Linux CLI smoke and cross-builds Linux amd64/arm64, macOS amd64/arm64, and Windows amd64. Cross-built outputs are not natively executed. The current workflow does not upload release artifacts or verify release checksums/signatures. |
| Release automation | Only `.github/workflows/ci.yml` is tracked under `.github/workflows`; no release workflow, packaging script, checksum publication, SBOM, or provenance-attestation flow exists. | TDD text describes future release controls, not implemented controls. No published release exists to verify. |

## Current advisory review

### Go standard library and toolchain

The official Go release history reports Go 1.26.12 and Go 1.27.5 as December 8 security releases. The CI toolchain `1.26.12` is beyond the 1.26 fix threshold for the applicable reports. The planned release builder `1.27.4` falls within the vulnerable 1.27 ranges. The Go advisory records do not provide an upstream severity score; the release-builder recommendation below is based on the supported patched toolchain requirement, not a claim that every reported trigger is reachable in ReviewProof.

| Advisory (published 2026-12-08) | Affected and fixed ranges | ReviewProof applicability at the reviewed revision | Disposition |
| --- | --- | --- | --- |
| [GO-2026-7037 / CVE-2026-97048](https://pkg.go.dev/vuln/GO-2026-7037) | Standard library `mime/multipart`, `net/http`, and `net/http/httputil`; versions before `1.26.12`, and `1.27.0` before `1.27.5`. | `1.27.4` is in range. The documented triggers are multipart/form parsing and `ReverseProxy`; those paths are not used in production source. CI `1.26.12` is fixed. | `NOT_APPLICABLE_WITH_EVIDENCE` to current code paths; planned builder remains stale. |
| [GO-2026-7038 / CVE-2026-97050](https://pkg.go.dev/vuln/GO-2026-7038) | `encoding/json` and `encoding/json/v2` in Go `1.27.0` before `1.27.5`; the current advisory does not list a 1.26 release. | Go 1.27.4 is in range and production source calls `encoding/json` decoding APIs. The triggering malformed-input condition and practical reachability through the bounded GitHub API response path were not established in this review. | `INSUFFICIENT_EVIDENCE` for exploitability; use Go 1.27.5 or later for any release build. |
| [GO-2026-7039 / CVE-2026-97049](https://pkg.go.dev/vuln/GO-2026-7039) | `mime/multipart`; before `1.26.12`, and `1.27.0` before `1.27.5`. | Go 1.27.4 is in range, but production code does not import or call `mime/multipart`. CI Go 1.26.12 is fixed. | `NOT_APPLICABLE_WITH_EVIDENCE` to current code paths. |
| [GO-2026-7049 / CVE-2026-97053](https://pkg.go.dev/vuln/GO-2026-7049) | `net/http`; before `1.26.12`, and `1.27.0` before `1.27.5`. | Go 1.27.4 is in range. The advisory requires use of an HTTPS proxy; the fixed-destination production transport does not configure or use a proxy. CI Go 1.26.12 is fixed. | `NOT_APPLICABLE_WITH_EVIDENCE` to the inspected production transport. |
| [GO-2026-7051 / CVE-2026-97044](https://pkg.go.dev/vuln/GO-2026-7051) | Standard library IDNA handling before `1.26.12` and `1.27.0` before `1.27.5`; the advisory also lists `golang.org/x/net` before `v0.64.0`. | Go 1.27.4 is in range. Production routes validate the fixed GitHub API host; no external `golang.org/x/net` dependency is present. CI Go 1.26.12 is fixed. | `NOT_APPLICABLE_WITH_EVIDENCE` to inspected route/dependency paths. |
| [GO-2026-7052 / CVE-2026-97047](https://pkg.go.dev/vuln/GO-2026-7052) | `net/http` and `net/http/httputil` before `1.26.12`, and `net/http/httputil` / HTTP/2 paths in `1.27.0` before `1.27.5`; `golang.org/x/net/http2` before `v0.64.0`. | Go 1.27.4 is in range. Production code does not implement a reverse proxy or HTTP server and has no external `golang.org/x/net` module. CI Go 1.26.12 is fixed. | `NOT_APPLICABLE_WITH_EVIDENCE` to inspected code/dependency paths. |

**Builder finding:** the checked-in release-builder proposal is Go `1.27.4`, which is in the affected version range for the reports above. This is a confirmed release-toolchain selection gap even though five advisory triggers are not present in the inspected current code and exploitability for the JSON decoder advisory is unverified. Severity is **unrated upstream; release-blocking for a release build using 1.27.4**. Recommend Go `1.27.5` (the latest supported release at assessment time), then verify the target build and native matrix before release. Go `1.26.12` is a patched alternative if maintainers choose to keep the current CI line; the release builder decision remains owner/maintainer work.

### GitHub CLI

The official GitHub CLI release page states that `v2.106.0`, released November 25, fixed seven low-severity security advisories. The affected ranges are at or below `v2.105.0` (with lower bounds in the HTTP logging, skill-update, and Jupyter reports); every listed fix is in `v2.106.0`. The current `v2.106.1` release followed on December 4. The project feature floor `v2.103.0` is consequently not a sufficient security minimum. The reported affected commands are terminal output, skill-management, and Codespaces paths; they do not include the `gh auth token --no-refresh` invocation documented for ReviewProof. No upstream CLI finding was confirmed applicable to that fixed invocation.

| Advisory | Upstream affected range → fixed | Disposition for ReviewProof's documented `gh auth token` call |
| --- | --- | --- |
| [GHSA-45h6-2fh4-pr93](https://github.com/cli/cli/security/advisories/GHSA-45h6-2fh4-pr93) | `<=2.105.0` → `2.106.0` | `NOT_APPLICABLE_WITH_EVIDENCE` to the auth-token call. |
| [GHSA-4946-22jg-pg7m](https://github.com/cli/cli/security/advisories/GHSA-4946-22jg-pg7m) | `>=2.97.0, <=2.105.0` → `2.106.0` | `NOT_APPLICABLE_WITH_EVIDENCE` to the auth-token call. |
| [GHSA-3j6c-526c-w465](https://github.com/cli/cli/security/advisories/GHSA-3j6c-526c-w465) | `<=2.105.0` → `2.106.0` | `NOT_APPLICABLE_WITH_EVIDENCE` to the auth-token call. |
| [GHSA-5v78-vjjq-j2fj](https://github.com/cli/cli/security/advisories/GHSA-5v78-vjjq-j2fj) | `<=2.105.0` → `2.106.0` | `NOT_APPLICABLE_WITH_EVIDENCE` to the auth-token call. |
| [GHSA-q2rq-2r2v-2jm5](https://github.com/cli/cli/security/advisories/GHSA-q2rq-2r2v-2jm5) | `>=2.90.0, <=2.105.0` → `2.106.0` | `NOT_APPLICABLE_WITH_EVIDENCE` to the auth-token call. |
| [GHSA-mjfw-qpmw-c8p9](https://github.com/cli/cli/security/advisories/GHSA-mjfw-qpmw-c8p9) | `<=2.105.0` → `2.106.0` | `NOT_APPLICABLE_WITH_EVIDENCE` to the auth-token call. |
| [GHSA-mrhx-xw2w-4289](https://github.com/cli/cli/security/advisories/GHSA-mrhx-xw2w-4289) | `>=2.10.0` → `2.106.0` | `NOT_APPLICABLE_WITH_EVIDENCE` to the auth-token call. |

The GH advisories are not a claim that older versions are safe for unrelated commands. Recommend a candidate supported minimum of `2.106.0` and current candidate `2.106.1`; explicitly verify the minimum and current binaries, native registration/dispatch, and required host matrix in separately authorized C22 evidence. This review performed no authentication or live API request.

### Python runtime and package dependencies

**Sanitized security finding:** CI pins a Python patch level for which an official security update is available. The configuration and patch gap are confirmed; exact version information and advisory-specific details are withheld from this public note pending a maintainer-confirmed private reporting route. CI also installs its validation requirements using pip over HTTPS. The exact advisory identifiers, trigger details, and exploit material are intentionally omitted from this public evidence note because the repository's [`SECURITY.md`](../SECURITY.md) says private reporting availability is unconfirmed and its dedicated contact remains pending maintainer confirmation. No verified private channel was available during this review, so this is a sanitized blocker for maintainer-private escalation. This note does not assert that a runner connection was intercepted or that exploitation occurred.

- **Severity:** CI security-patch blocker; upstream advisory severity details are withheld here. No interception or exploitation was observed.
- **Confidence/applicability:** `CONFIRMED_APPLICABLE` to the configured CI interpreter patch level; whether the underlying trust conditions existed on a hosted runner was not established.
- **Blocking:** Block release readiness until CI uses a current patched Python 3.12 patch or a separately validated supported runtime. The Python interpreter is validation-only and is not included in the shipped Go executable.
- **Recommended action:** select a current patched release from the official setup-python build feed, then rerun the existing validation job. Send the withheld advisory details through a maintainer-confirmed private route before creating a public issue with greater specificity.

Advisory scanner coverage is **unavailable**: `govulncheck` (Go) and `pip-audit`, `osv-scanner`, `trivy`, and `grype` (dependency scanning) were not installed or otherwise available in this environment. A read-only OSV `querybatch` request for the nine pinned PyPI package/version pairs failed before any response because DNS resolution of `api.osv.dev` failed (`System.Net.Http.HttpRequestException: No such host is known. (api.osv.dev:443)`). Public GitHub Advisory Database searches are not a substitute for an exact resolved environment scan. The nine exact package pins therefore have disposition `CHECK_UNAVAILABLE` for exact-version and artifact-level clearance; no known-match claim is made for those packages. The pins are validation-only and no positive package-specific finding was confirmed during the bounded manual review. This does not establish that the package versions or downloaded artifacts are vulnerability-free.

Version pins constrain the version selected, but no wheel hashes are recorded and the `pip install` step trusts the package index, TLS stack, and runner image. Recommend a separately authorized lock/hash decision and repeatable approved advisory scan. Do not treat `go mod verify` as covering Python packages.

### GitHub Actions and workflow controls

All three `uses:` entries are full-length SHA pins and correspond to the listed upstream releases. The manual GitHub Advisory Database checks for `actions/checkout`, `actions/setup-go`, and `actions/setup-python` found no matching action-specific advisory for these pins in the checked search results. Disposition: `NO_KNOWN_MATCH_IN_CHECKED_SOURCES`; this is not a scanner result or blanket action security clearance.

The workflow declares `contents: read`; checkout uses `persist-credentials: false`; triggers are `pull_request` and pushes to `main`; no `pull_request_target` trigger, explicit secrets reference, write permission, release job, or artifact-upload action was found in the workflow. Repository secret settings were not inspected. The only explicit dependency installation is the pinned Python requirements file. Go module download exposure is absent from the source graph. The selected runner label is `ubuntu-latest`, so the hosted image and its system certificate store remain mutable external inputs.

Current controls reduce the permission and credential exposure of pull-request jobs. They do not prove GitHub-hosted runner integrity, Python package-index integrity, action runtime/dependency integrity, or source-to-binary provenance.

## Findings and follow-up proposals

| ID | Severity / confidence | Finding and disposition | Blocking / bounded follow-up |
| --- | --- | --- | --- |
| PS-01 | Release-readiness blocker; high confidence in the configured patch gap, exploitability not established | CI uses a Python patch level that predates an available official security update. `CONFIRMED_APPLICABLE` to CI toolchain patch level. Specific advisory mapping is withheld from this public report under `SECURITY.md`; private route is unverified. | Release-blocking until a patched Python runtime is selected and the validation CI is rerun. Prepare a sanitized maintainer-private escalation; do not create a public advisory-specific issue until a safe channel is confirmed. |
| PS-02 | Upstream severity unrated; high confidence | TDD's proposed Go 1.27.4 release builder predates six Go 1.27.5 security fixes. Advisory use-site evidence is recorded above; one JSON decoding advisory remains `INSUFFICIENT_EVIDENCE` for practical reachability. | Do not release with the 1.27.4 builder. Separately authorize the TDD/toolchain baseline update to Go 1.27.5 (or a current supported patched version) and verify all target builds/native tests. This report does not modify TDD. |
| PS-03 | Severity not established; high confidence in control gap | Nine pinned Python requirements have no hashes, and exact-version advisory scanning was unavailable. `CHECK_UNAVAILABLE`; no package is declared clear. | Separate maintainer decision: approve an exact-version scanner and artifact-integrity/hash policy, then record results. No dependency or workflow changes in this audit. |
| PS-04 | Informational; high confidence | No release workflow, release asset checksum/signature verification, SBOM, or signed provenance flow exists in the reviewed tree. `NOT_APPLICABLE_WITH_EVIDENCE` to current CI artifact production because no release artifact is produced; these release controls remain unimplemented. | Before a release, authorize and verify the release artifact, checksum, SBOM/provenance and installation workflow independently. |

No remediation issue was created. These are prepared as separate bounded proposals for maintainer triage, subject to duplicate checking: (1) update the planned release-builder proposal to a current supported patched Go release and validate the actual release target matrix; (2) privately disclose the Python runtime advisory evidence through a maintainer-confirmed route, then select and validate a patched CI runtime; (3) choose an approved exact-version dependency scanner and decide whether to enforce wheel hashes for the pinned Python requirements; and (4) define release artifact checksum, SBOM, provenance, and installation verification before introducing a release workflow. The Python-specific proposal remains blocked on a verified private route and its public content must stay sanitized. No vulnerable artifact, malicious package, credential exposure, or exploit was observed in this review.

## Checks, evidence limits and residual risks

- Reviewed the repository and workflow at the exact base SHA shown above; confirmed the module, dependency file, action references, build and artifact-checking paths.
- Reviewed the official Go release history and six Go Vulnerability Database records published December 8, 2026; assessed version ranges against `go.mod`, the CI builder and the recorded TDD release-builder proposal.
- Reviewed GitHub CLI official release/advisory pages for the seven `v2.106.0` fixes and the `v2.106.1` release.
- Reviewed upstream GitHub release pages to map each action SHA to its release and searched the GitHub Advisory Database for action-specific matches.
- Enumerated Python requirements and available package uses. Exact-version scanner coverage was unavailable; no scanner was installed.
- Existing exact-head CI evidence is the post-merge push run [49101099352](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49101099352), which passed at the reviewed base. This audit did not add a workflow, install packages, authenticate, retrieve credentials, run a live ReviewProof inspection, or reproduce an advisory.

The assessment does not verify operating-system trust-store state on hosted runners, action execution integrity, artifact reproducibility, package index compromise status, Python package wheel hashes, a signed SBOM/provenance chain, supported native `gh` compatibility, or live authentication. Scanner absence and the missing verified private reporting route remain explicit blockers; no `PASS` is inferred from unavailable evidence.

## Primary sources

- [Go release history](https://go.dev/doc/devel/release) and [Go Vulnerability Database](https://pkg.go.dev/vuln/).
- [GitHub CLI v2.106.0 security fixes](https://github.com/cli/cli/releases/tag/v2.106.0), [v2.106.1 release](https://github.com/cli/cli/releases/tag/v2.106.1), and the individual advisories linked above.
- Python upstream release evidence for PS-01 is withheld from this public report pending verified private maintainer reporting. The configuration is visible in the reviewed CI workflow.
- Upstream action releases: [checkout v6.1.0](https://github.com/actions/checkout/releases/tag/v6.1.0), [setup-go v6.5.0](https://github.com/actions/setup-go/releases/tag/v6.5.0), and [setup-python v6.1.0](https://github.com/actions/setup-python/releases/tag/v6.1.0).
- [GitHub Advisory Database](https://github.com/advisories) action and Python searches described above.
