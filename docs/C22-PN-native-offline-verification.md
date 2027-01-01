# C22-PN - Revision-Bound Native Offline Smoke Verification

Recorded: 2026-12-14
Issue: [#32](https://github.com/AliMoharramy/gh-reviewproof/issues/32)
Status: `C22_PN_PARTIAL_EVIDENCE_READY`
Task branch: `audit/32-native-offline-smoke`

## Prerequisites, owner disposition, and claim

PR [#62](https://github.com/AliMoharramy/gh-reviewproof/pull/62) was merged by Product Owner AliMoharramy on 2026-12-14. Its approved head was `2f1445dd9f50e0b13f73d19348fc2d6633f2310b`; the merge commit and current `main` are `1b32e1a9bfcc21d5919602ffbf6a7e2b3bda6d63`. The two commits have the same tree SHA, `e6a1113cc92e2161285e32ab3f925c0197c05ef2`. Exact PR-head [CI run 49257536338](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49257536338) and exact-SHA post-merge push [run 49264127319](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49264127319) passed all six jobs.

Issue #55 remains open. The owner's recorded conditional provenance exception remains limited to `rfc3339_validator-0.1.4-py2.py3-none-any.whl`, `rfc3987-1.3.8-py2.py3-none-any.whl`, and `six-1.17.0-py2.py3-none-any.whl`. Six other available PyPI provenance statements still lack cryptographic signature/transparency verification with the permitted tooling; this remains unavailable, not failed. The owner merge records disposition of the implementation, not final artifact, advisory, formal C22, or release acceptance. No separate post-merge owner comment on #55 explicitly changes the six-attestation limitation.

Issue #32 was open in milestone C22, had no prior claim comments, and no open C22-PN PR or task branch was found. The task claim was posted as [comment 7695902784](https://github.com/AliMoharramy/gh-reviewproof/issues/32#issuecomment-7695902784). The isolated checkout was created from current `main`; it was clean at the entry SHA above.

## Evidence reconciliation

- [AT-09b](ACCEPTANCE-TESTS.md) requires clean cross-builds for five targets, native smoke where available, and explicit unavailable-platform reporting. Cross-compilation is not native execution.
- The unchanged [smoke script](../validation/check_cli_smoke.py) runs each child with stdin closed, captures stdout/stderr, supplies only `PATH=os.defpath` and `LANG=C.UTF-8`, and enforces a five-second timeout. It compares exact byte output and exit status; it does not print captured stdout/stderr.
- [The cross-build verifier](../validation/verify_cross_build_artifact.py) checks artifact name and target header. Its success message explicitly says the binary was not executed natively.
- Historical [C22-PV evidence](C22-PV-extension-dispatch-verification.md) records a native Windows/amd64 build and smoke on source `a0a995d0550d025ac8c1a13c7a0fcf9c82c0699e`, using Go 1.26.0. That source predates this approved tree. Its identified primary executable SHA-256 was `1116263016117FBF501D2DF6C7280548E4578E2098A5C22B795CE8E59118BEB0`, with `vcs.modified=false`; the note does not record its size. The six-case smoke was run on a supplemental executable from the same historical source, whose `go version -m` lacked VCS fields; the primary executable digest is not attributed to that supplemental binary. The historical note reports aggregate success for all six cases, but retains no per-case output/exit transcript. Separate historical `gh reviewproof --help` dispatch attempts failed in Git Bash; those concern extension dispatch under #31, not direct executable smoke, and were not retried.
- This task does not verify extension registration/dispatch (#31), authentication or native `gh` behavior (#42), published release installation, or live ReviewProof API access.

## Native environment inventory and dispositions

| Target | Available execution environment | Current revision-bound evidence | Disposition |
| --- | --- | --- | --- |
| linux/amd64 | Existing GitHub Actions `ubuntu-latest` verify job; runner reported Linux/X64 and Ubuntu 26.04 image. Native hosted execution, not emulated. | Post-merge run 49264127319 checked out merge SHA `1b32e1a9bfcc21d5919602ffbf6a7e2b3bda6d63`, recorded Go 1.26.12, and built and ran the six-case smoke. The verify job sets `GOTOOLCHAIN=local` and uses `-trimpath`; it does not explicitly set `CGO_ENABLED=0`. Executable size, SHA-256, `go version -m` VCS fields, and a separate native-header check were not retained. | `PARTIAL_NATIVE_EVIDENCE` |
| linux/arm64 | No permitted native ARM64 Linux host/runner was available for this task. | Run 49264127319 cross-built on Linux/amd64 with Go 1.26.12, `GOTOOLCHAIN=local`, `CGO_ENABLED=0`, and `-trimpath`; the ELF64 ARM64 header check passed. The log says cross-compilation, not execution. | `CROSS_BUILD_ONLY` |
| windows/amd64 | Native Windows/X64 host is available. PowerShell 7.7.0, CPython 3.12.3, Git 2.44.0, and Go 1.26.0 were present. The selected Go 1.26.12 builder was absent from PATH, the checked local toolchain cache, and the checked Actions toolcache path. | The exact-tree CI cross-build passed PE/amd64 header verification but was not executed. Historical native Windows smoke exists only at the older C22-PV source SHA above. No current-source build or smoke was run because the pinned compiler was unavailable; Go 1.26.0 was not substituted. | `HISTORICAL_NATIVE_EVIDENCE` |
| darwin/amd64 | No permitted native macOS/amd64 host or runner was available. | Run 49264127319 cross-built on Linux/amd64 with the pinned builder and verified the Mach-O amd64 header. No native execution. | `CROSS_BUILD_ONLY` |
| darwin/arm64 | No permitted native macOS/arm64 host or runner was available. | Run 49264127319 cross-built on Linux/amd64 with the pinned builder and verified the Mach-O ARM64 header. No native execution. | `CROSS_BUILD_ONLY` |

No emulated execution was performed. The prior C22-PV record says WSL enumeration was denied with `Wsl/E_ACCESSDENIED`; no recovery attempt was repeated because no changed condition was established. No WSL, Docker, VM, runner service, or toolchain was installed. No native target is classified `NATIVE_VERIFIED`; no current-revision native verification failed.

## Current Linux/amd64 direct smoke

The post-merge verify job (job 151565336877) ran `go build -trimpath -o "$build_dir/gh-reviewproof" .` and `"$VALIDATION_PYTHON" -B validation/check_cli_smoke.py "$build_dir/gh-reviewproof"`. The runner reported Go `1.26.12 linux/amd64`, CPython 3.12.16, Linux/X64, and x86_64. The exact source commit is the merge SHA above. The Actions checkout began from that commit; no explicit `git status` or `go version -m` receipt was logged. `CGO_ENABLED` was not explicitly set or recorded for this verify-job build.

The unchanged script checked exact stdout/stderr bytes and logged each case below as passed. Its pass result means captured streams matched the existing script constants, though the streams themselves were not retained in the CI log.

| Executable arguments | Expected exit | Observed exit | Expected stdout / stderr | Result |
| --- | ---: | ---: | --- | --- |
| `--help` | 0 | 0 | Exact `HELP` constant / empty | PASS |
| `--version` | 0 | 0 | `gh-reviewproof 0.1.0-alpha (development)\n` / empty | PASS |
| (no arguments) | 2 | 2 | Empty / `a command is required (use --help)\n` | PASS |
| `not-a-command` | 2 | 2 | Empty / `unknown command: "not-a-command"\n` | PASS |
| `inspect` | 2 | 2 | Empty / exact `USAGE_DIAGNOSTIC` constant | PASS |
| `inspect not-a-target` | 2 | 2 | Empty / exact `USAGE_DIAGNOSTIC` constant | PASS |

All cases ran before authentication or API access with no credentials, a five-second per-case timeout, captured output, and `stdin=DEVNULL`. The workflow log retains the six pass lines and exit values, not the captured streams, executable SHA-256, size, or VCS metadata. No artifact was uploaded. The successful direct run confirms an executable could be loaded and invoked on Linux/amd64, but does not supply the missing artifact identity receipts.

For the historical Windows run, the prior note records `python -B validation/check_cli_smoke.py <task-temp>\smoke-artifacts\gh-reviewproof-windows-amd64.exe` exiting 0 with all six cases passed on the older source. It does not retain per-case exit/output records for that supplemental executable. That historical aggregate is not current-revision verification.

## Cross-build records and cleanup

In post-merge run 49264127319, all five existing cross-build jobs passed on a Linux/amd64 runner using Go 1.26.12, `GOTOOLCHAIN=local`, `CGO_ENABLED=0`, and `go build -trimpath`. The helper verified the target headers for `gh-reviewproof-linux-amd64`, `gh-reviewproof-linux-arm64`, `gh-reviewproof-windows-amd64.exe`, `gh-reviewproof-darwin-amd64`, and `gh-reviewproof-darwin-arm64`. These jobs explicitly identify themselves as cross-compilation and do not provide native execution. They do not retain target binary sizes or SHA-256 digests.

The Linux verify job's task-owned temporary root cleanup passed after the direct smoke; the executable was under that root. Cross-build jobs used a unique temporary directory and an EXIT cleanup trap and completed successfully. No task-owned native build directory was created on the Windows host, so there was nothing local to clean. The historical C22-PV note records removal of its task-owned Windows profiles, caches, and artifact copies.

## Smallest follow-up actions and remaining limits

1. **Windows/amd64:** provide the pinned Go 1.26.12 compiler in an already authorized native Windows environment. Then build from a clean checkout of `1b32e1a9bfcc21d5919602ffbf6a7e2b3bda6d63` with `GOTOOLCHAIN=local`, `CGO_ENABLED=0`, and `-trimpath`; record `go version -m`, executable size, SHA-256, target header, and the six smoke outcomes. No alternate Go patch is an acceptable substitute.
2. **Linux/amd64:** retain the existing successful native smoke. To complete its build receipt, a later owner-approved run would need to set `CGO_ENABLED=0` explicitly and log VCS metadata, executable size/SHA-256, and the header check alongside the same six smoke cases. This task does not modify CI.
3. **linux/arm64 and both Darwin targets:** provide already-authorized native hardware/runners, or obtain a separate owner decision for native hosted runners/workflow changes. No runner or workflow changes are authorized here.

This is preparatory compatibility evidence only. Cross-compilation is not native execution; one current Linux native smoke lacks a retained executable identity, current Windows native verification is blocked by the unavailable pinned compiler, and four targets have no current native run. C21, formal C22, native authentication, extension dispatch, advisory clearance, publisher provenance, and release acceptance remain separate and unresolved.

## C22-PN-R1 — Five-Target Hosted Native Offline Verification

Recorded: 2026-12-14
Status: `C22_PN_R1_PARTIAL_EVIDENCE_READY`
Authorized task branch: `audit/32-native-hosted-matrix`
Owner authorization: [issue #32 comment 7703720446](https://github.com/AliMoharramy/gh-reviewproof/issues/32#issuecomment-7703720446)

### Baseline and diagnostic attempt

The approved source baseline remained main commit `09f341a10fc2c83fb333890008ffdb20e3253a99`, tree `f0d473fef79e04ac3f7d2e657d3f75ebd2bcfac3`. Temporary diagnostic workflow commit `0a9c617ddbee977f1f0c79287ff95a1e7200d0c9` added only `.github/workflows/native-smoke-diagnostic.yml` to the task branch. Static validation of its workflow structure and embedded Python passed before publication.

GitHub recorded [workflow run 49335202506](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49335202506) against that workflow commit. The run metadata reports event `push`, attempt 1, completed with conclusion `failure`; the run has zero jobs, and the commit has zero check runs. No pull request existed when this run appeared. The workflow source was configured for `pull_request` opened only, so the recorded push event was unexpected. Available run metadata does not identify a runner or failed step.

The attempt ended before any matrix job was created. No matrix step checked out the approved product source, built an executable, verified an artifact header, ran the smoke checker, or performed runner cleanup. There are no R1 platform receipts, artifact sizes or hashes, VCS build records, native smoke outcomes, or task-root cleanup results. Static validation is workflow-file evidence only; it is not hosted execution evidence.

No rerun, reopen, dispatch, retry, or recovery attempt was made. This record captures the single attempt and stops within the owner's no-recovery boundary. The temporary diagnostic workflow was removed from the proposed final branch tree by ordinary cleanup; its commit and run remain in history for audit.

### Per-target R1 disposition

| Runner | Target | R1 outcome |
| --- | --- | --- |
| `ubuntu-24.04` | `linux/amd64` | `NOT RUN — no matrix job was created` |
| `ubuntu-24.04-arm` | `linux/arm64` | `NOT RUN — no matrix job was created` |
| `windows-2025` | `windows/amd64` | `NOT RUN — no matrix job was created` |
| `macos-15-intel` | `darwin/amd64` | `NOT RUN — no matrix job was created` |
| `macos-15` | `darwin/arm64` | `NOT RUN — no matrix job was created` |

These outcomes do not mean a platform was unavailable or that a native build or smoke failed. No target runner was allocated. The earlier C22-PN evidence above remains unchanged and historical; it does not become R1 evidence.

### Scope and remaining limits

The proposed PR records this outcome as documentation only. Its final branch diff contains this evidence note; the temporary workflow is absent. Existing CI configuration and product, validation, test, schema, lock, and gate files remain unchanged. Issue #32 remains open. This partial record does not establish native verification for any target and does not imply formal C22, security, or release acceptance.

## R2 and R3 native execution on 2027-01-01

All five hosted targets passed the same six offline cases for [#32](https://github.com/AliMoharramy/gh-reviewproof/issues/32). Each job checked out clean main `f10fb0bc734f951e8256e5a0c51b70e1dc55ea61`, tree `76e2eda6a84664bcc05c480c512f2a8f1c04ce98`, independently of the workflow revision. The following receipts cover new native builds, not the retained [candidate assets](C22-PN-candidate-native-smoke.md).

| Host and job | Executable | Bytes | SHA-256 |
| --- | --- | ---: | --- |
| [Linux 7.0.0-1018-aws x86_64](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/53130125713/job/164524508722) | `gh-reviewproof-linux-amd64` | 13202624 | `d63c82014a4ca20fdad63b0e205f63358c99bf04f1e9b2a50376cb1d420fa63a` |
| [Linux 7.0.0-1020-azure aarch64](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/53130125713/job/164524508885) | `gh-reviewproof-linux-arm64` | 12246597 | `35acf42d061e6069ba57ee5b092e07f415f3905d95f4e7978229e742651eabce` |
| [Windows 2025Server AMD64](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/53130249005/job/164524891104) | `gh-reviewproof-windows-amd64.exe` | 13317120 | `3832cc5b427eb17afeba9de8dafccefaa2475e46072f3485bcdaf5ebc6bfe078` |
| [Darwin 24.6.0 x86_64](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/53130249005/job/164524891320) | `gh-reviewproof-darwin-amd64` | 13432576 | `ad2bdcc03ac11aacb57ded9b3584861890226e3f9b608f5aadc4a0f60ecd9f88` |
| [Darwin 24.6.0 arm64](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/53130249005/job/164524891418) | `gh-reviewproof-darwin-arm64` | 12536642 | `71c8a1593c32b7a978dfc3544c5c7bb7df6864c5dc7e8f13f76e42ceb09d036e` |

[R2](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/53130125713) used workflow commit `74771a2ad2915aef31e8c63c3ebe11b7209dd8ce`. Both Linux jobs passed with Python 3.12.16. The overall run failed during Python setup on Windows and both macOS runners because that patch was unavailable. No CLI cases ran on those three hosts in R2. [R3](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/53130249005) used `d47872ce3796e33c3f5fbb469c911f4464513148` and selected Python 3.14 for the standard-library smoke harness only. All three jobs reported 3.14.11 and passed. The normal CI pins were unchanged.

The runner architecture, Python host and Go host/target agreed in each job. No cross-target override or emulator was selected. Each job ran `CGO_ENABLED=0` with local Go 1.26.12, module downloads disabled and `go build -trimpath -buildvcs=true -o <binary> .`. The job checked `go version -m` for the expected compiler, target, CGO setting, source revision and clean VCS state, then ran [header verification](../validation/verify_cross_build_artifact.py) and `python -B validation/check_cli_smoke.py <binary>`. Each digest matched again after execution. Temporary directory removal and clean Git status passed.

| Arguments | Expected and observed exit on all five targets | stdout | stderr |
| --- | ---: | --- | --- |
| `--help` | 0 | HELP, 251 bytes | Empty |
| `--version` | 0 | VERSION, 41 bytes | Empty |
| No arguments | 2 | Empty | Missing command diagnostic |
| `not-a-command` | 2 | Empty | Unknown command diagnostic |
| `inspect` | 2 | Empty | USAGE_DIAGNOSTIC |
| `inspect not-a-target` | 2 | Empty | USAGE_DIAGNOSTIC |

The [smoke checker](../validation/check_cli_smoke.py) compares both streams byte for byte with a five-second timeout per case and no inherited credentials. These 30 passes cover direct execution only. Extension installation, authenticated inspection, benchmark acceptance and release approval remain separate.
