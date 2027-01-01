# Current implementation and validation status

Status snapshot updated on 2027-01-02. This page supersedes historical status statements in the baseline and specification documents. The normative requirements and release gates still apply.

| Item | Status |
| --- | --- |
| Repository | Public, MIT |
| C01–C19 | Merged, including the integrated development CLI |
| AT10A-F01 and F02 | Report-integrity corrections merged in [PR #23](https://github.com/AliMoharramy/gh-reviewproof/pull/23) and [PR #24](https://github.com/AliMoharramy/gh-reviewproof/pull/24) |
| C22-P source baseline | `12b401cc63d64919703cb0c3b4234059d43daa0c`. [Post-merge CI](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/48638172266) succeeded. |
| Tool and schema | Development builds show `0.1.0-alpha (development)`. Candidate builds show `0.1.0-alpha`, report schema `0.1.0` |
| AT-10a and C20 evidence | The Product Owner's C22-P brief identifies the later AT-10a and C20 evidence as accepted. This status records that decision. C22-P did not rerun or independently review the underlying private acceptance material. |
| C20-P | Merged and accepted as offline preparation. The tracked record describes the offline validation performed at that stage. [PR #26](https://github.com/AliMoharramy/gh-reviewproof/pull/26), [C20-P verification evidence](../validation/C20-P-evidence.md). |
| C21 | On 2026-12-29 the owner [approved Option C](C21-PLAN-methodology-decision.md) and deferred acquisition, labeling and execution. Staffing remains unconfirmed. Registration remains blocked (`C21_A3_REGISTRATION_BLOCKED`). Preserve the C21-A, C21-A2 and C21-A3 evidence. [C21-P verification evidence](../validation/C21-P-evidence.md). |
| C22 preparation | [Historical findings](C22-P-security-distribution-audit.md), [validation dependency integrity](C22PS-F03-integrity-decision.md) and [advisory follow-up](C22-PS-R2-advisory-verification.md). Independent disposition remains open. |
| Experimental Alpha | [PR #87](https://github.com/AliMoharramy/gh-reviewproof/pull/87) adopted the owner decision. See the [tag](https://github.com/AliMoharramy/gh-reviewproof/releases/tag/v0.1.0-alpha) and its linked validation run for publication and clean installation status. |
| Full C22 and C23 | Independent security review, wider credential and installation coverage, licensing and contact follow-up remain open before Beta. |
| Developer Program | Registration remains open. A maintainer-approved support email and terms review are still required. |

## Support and private reporting update (2026-12-29)

[GitHub Issues](https://github.com/AliMoharramy/gh-reviewproof/issues) is available for non-sensitive support. For [#37](https://github.com/AliMoharramy/gh-reviewproof/issues/37), the read-only check `gh api repos/AliMoharramy/gh-reviewproof/private-vulnerability-reporting --jq .enabled` returned `true`. A signed-out request to the [private reporting form](https://github.com/AliMoharramy/gh-reviewproof/security/advisories/new) redirected to GitHub sign-in with the form as its return destination. No report was submitted, so delivery and response remain untested. See the [security policy](../SECURITY.md).

## Validation history

The earlier AT-10a walking-skeleton attempt failed during report preparation. The later owner acceptance record supersedes that historical project status. The offline report-mapping regressions establish the behavior of synthetic cases at the tested revisions. The accepted live evidence and offline CI cover different checks. C21 independent controlled and held-out correctness and runtime acceptance remains incomplete.

## Release evidence on 2027-01-02

[Native smoke](C22-PN-native-offline-verification.md) passed 30 offline cases across five targets at `f10fb0b`. [Windows dispatch](C22-PV-extension-dispatch-verification.md) used a different development build. Neither establishes installation from a published release. The [earlier package](C23-candidate-packaging.md) has its own manifest. The [earlier main CI](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/53131555497) passed at `28c3af5`.

The owner accepted [ADR-022](Alpha-release-decision.md) for v0.1.0-alpha. The original gates below remain open for Beta. Release identity and availability are recorded on the [Releases page](https://github.com/AliMoharramy/gh-reviewproof/releases).

## Remaining full validation gates

1. Preserve and finish the C21 evidence and review process under separate owner authorization.
2. Review and disposition the C22-P findings. Execute formal C22 with separately authorized native and credential verification for the supported patched minimum and current GitHub CLI versions.
3. Exercise actual candidate packaging, source revision and checksums, and clean published-release installation when authorized. Verify the supported Go builder and current advisories, upstream fixture provenance and the owner-approved support email. Recheck private reporting before release.
4. Obtain owner approval before release. Developer Program registration remains a separate decision.

See the [historical baseline decisions](BASELINE-STATUS.md), [product requirements](PRD.md), [technical design](TDD.md), [acceptance tests](ACCEPTANCE-TESTS.md), and [quality gates](QUALITY-GATES.md).
