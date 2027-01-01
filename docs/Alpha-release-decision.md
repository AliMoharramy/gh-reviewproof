# ADR-022 · Experimental Alpha release policy

Accepted 2027-01-02 by the project owner through explicit delegation of the solo Alpha plan and publication of v0.1.0-alpha. This supersedes the earlier proposal for this prerelease only. It does not record completion of the independent benchmark or an independent human security audit.

## Scope of the exception

The release is a public, read-only developer preview. Do not rely on a structural observation as proof of a fix, a semantic judgment or a merge decision. Review every result manually. Field accuracy, comparative performance, productivity gains and live latency are unmeasured.

| Gate | Required for this Alpha | Required before Beta |
| --- | --- | --- |
| AT-10b–e, NFR-05, C21 | Versioned synthetic cases, fixed before running the Go implementation, checked by a second AI model. Reject incorrect facts, invalid reports, lost identity, unsupported definitive output or all-unknown results. | Full original independent C21, including controlled and held-out cohorts, human labels, adjudication, coverage, agreement, safety and reproducibility. |
| AT-08d, NFR-06 | Preserve current runtime limits and failure tests. Make no performance claim. | Full cold and failure-inclusive live workloads and review of deviations. |
| AT-07, AT-09, C22 | Security controls and negative tests, multi-model source review, dependency inventory, verified binaries, isolated dispatch and authenticated public smoke. A confirmed release-blocking defect stops publication. | Separate human security assessment and fresh native and authenticated evidence for the selected versions. |
| C23 and C24 | Reviewed workflow, checksums, license and support disposition, exact release candidate, prerelease only, followed by clean pinned install verification. | Re-evaluate the exact revision. Retain the original gate for broader release. |

Option C still pauses actual C21 data collection, labeling and execution. This decision removes that dependency only for the experimental Alpha. Keep #35 and #38–#41 open. The original C21 ledger, analyzer and independence rules remain unchanged. AI review does not supply human labels. The dependency on #41 in #42 and #43 applies before Beta. Do not mark the original human gates passed.

## Evidence and risk disposition

- The [fixed matrix](../internal/cli/alpha_matrix_test.go) uses five original ranges on four lines. For each range, replace each of four lines, insert in each of five gaps, and simulate unavailable comparison evidence. These 45 edits and five abstentions exercise the production CLI path and strict JSON decoder with a synthetic provider. They are narrow development cases. The [existing CLI suite](../internal/cli/inspect_structure_acceptance_test.go) separately covers unchanged files, rename, removal, identity, head change and unavailable objects. Repeated formats do not count as additional scenarios.
- Two AI reviews covered source at 07ef860. GPT-6.2 Sol examined the fixed non-refreshing authentication command, response bounds, public visibility checks, destination restrictions and failure paths. GPT-6.1 Terra reviewed structural coverage and regenerated fixtures and checked the 50 expected matrix entries before CI. These models may share biases. Neither reviewed a private cohort. Unknown short CLI arguments can appear in diagnostics. Never pass secrets as arguments.
- The [generated contract examples](C23-fixture-provenance.md) are accepted for this preview as synthetic development inputs. Existing examples were inspected for compatibility. No historical authorship or third-party rights determination is implied. Distribute only the five executables and checksum file as release assets. The repository MIT license covers original project material.
- Use [Issues](https://github.com/AliMoharramy/gh-reviewproof/issues) for non-sensitive support and [private reporting](https://github.com/AliMoharramy/gh-reviewproof/security/advisories/new) for vulnerabilities. These channels satisfy Alpha support. No support mailbox, delivery guarantee or enrollment in the GitHub Developer Program is claimed. Verify a mailbox before registration.
- Live smoke may use only the repository-scoped read-only Actions token on trusted main, the verified GitHub CLI and public PR #86 at its fixed head. No user login, token refresh, private targets, uploaded raw reports or tokens in arguments. This PR exercises transport and authentication. It is excluded from independent sampling and may have zero review records. An Actions token does not establish personal account or keychain compatibility.
- Select gh 2.108.0 as the patched minimum and current tested version at this snapshot. Verify the archive and no-refresh capability. Require all five native binaries to match the verified manifest before promotion. Recheck the exact main revision and CI, publish only as a prerelease, and validate a fresh installation pinned to that release. If verification fails, stop promotion, preserve receipts, withdraw the affected prerelease where possible, and use a new version for corrections. Never replace published binaries in place.

## Reproduction

Run `go test -count=1 -v ./internal/cli -run '^TestAlphaStructuralMatrix$'` and `go test -count=1 ./...` on the clean reviewed source. Check the [candidate jobs](https://github.com/AliMoharramy/gh-reviewproof/actions/workflows/candidate.yml) and [CI](https://github.com/AliMoharramy/gh-reviewproof/actions/workflows/ci.yml) for actual results. An approval to run a check is not evidence that it passed.

## One-time promotion and installation

[PR #87 CI](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/53200481776) passed. The [candidate run](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/53200481752) passed after retrying HTTP 403 on public client metadata. This covered 50 synthetic cases, five matching native builds and six offline smoke cases per target. The publishing revision repeats these checks and uses the built-in read-only token for public API metadata. It adds no Go module, validation dependency or third-party action.

The owner delegated publication. The release workflow permits one transition from main at 5be5fd6. Only the promotion job has contents write access. It checks the current branch tip, sole parent, exact push CI, absence of an existing tag, same-run artifact ID, six filenames and byte-for-byte manifest before creating a prerelease. It never checks out source or runs the candidate. A separate read-only Linux job downloads all published files, compares them with the native-verified manifest, registers the tagged executable in an isolated profile, and checks version, help and public inspection. Use its result for actual installation status. No remote automatic upgrade or stable release is claimed.

GitHub CLI 2.108.0 checks for a stable release before processing the requested pin. Follow the [local installation procedure](../README.md#install-the-experimental-prerelease) while only a prerelease exists. The checksum file detects corruption. It is not a separate signature.
