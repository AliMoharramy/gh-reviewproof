# C22-PV — Offline GitHub CLI Extension Installation and Dispatch Verification

## Windows dispatch recheck on 2026-12-27

Both GitHub CLI commands passed in a fresh local profile. This resolves the offline dispatch evidence gap for [issue #31](https://github.com/AliMoharramy/gh-reviewproof/issues/31) on the configuration below. The earlier attempts are preserved under R1.

The source was a clean, detached local clone at `11531a5bac62286729705b0394bdbf2c3ce124d1` ([push CI](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/52002120141)). The host ran Windows 10.0.26300 on AMD64, GitHub CLI 2.106.1, Git 2.44.0.windows.1 and Go 1.26.12. The child PATH selected Git for Windows `usr/bin/sh.exe` (GNU bash 5.2.26(1)-release). The run took place outside the sandbox. These conditions differ from R1, so the cause of the earlier failure remains unknown.

From the clean clone named `gh-reviewproof`, the harness ran the following commands with closed stdin and captured stdout and stderr separately.

```powershell
git rev-parse HEAD
git status --porcelain
go build -trimpath -buildvcs=true -o gh-reviewproof.exe .
go version -m gh-reviewproof.exe
gh extension install .
gh reviewproof --help
gh reviewproof --version
```

The harness built the child environment from an allowlist with temporary home, Windows profile, AppData, XDG, GitHub CLI and Go cache directories. It set `GOENV=off`, `GOWORK=off`, `GOTOOLCHAIN=local`, `GOPROXY=off` and `CGO_ENABLED=0`. It supplied no credentials and disabled prompts, update notices and telemetry. The GitHub CLI commands had a 15-second timeout each.

The build metadata confirmed the full revision above, `vcs.modified=false`, Go 1.26.12, windows/amd64 and CGO disabled. The 13,317,120-byte executable had SHA-256 `a3a2c46385e2fcb6feb78a5d54fc0429c868761c0f1e277444d4d080aad921b8` before installation and after dispatch. Registration created a file at `$XDG_DATA_HOME/gh/extensions/gh-reviewproof`.

| Command | Expected and observed exit | Observed stdout | Observed stderr |
| --- | --- | --- | --- |
| `gh extension install .` | 0 | Empty | Empty |
| `gh reviewproof --help` | 0 | 251 bytes, exact `HELP` match | Empty |
| `gh reviewproof --version` | 0 | 41 bytes, exact `VERSION` match | Empty |

Both dispatch checks compared raw bytes with the [offline smoke expectations](../validation/check_cli_smoke.py), including the final LF. The ordinary GitHub CLI profile and extension paths, sizes and modification times matched before and after the run. The temporary clone, executable, caches and profile were removed.

This result covers local registration and offline dispatch only. The [packaged candidate](C23-candidate-packaging.md) uses a different revision. Published installation, authenticated operation and formal C22 acceptance remain open.

## R1 historical evidence

Recorded: 2026-12-13
Task: C22-PV / [issue #31](https://github.com/AliMoharramy/gh-reviewproof/issues/31)
Status: `C22_PV_R1_PARTIAL_EVIDENCE_READY` (dispatch recovery remains blocked)

## Scope

This note records credential-free Windows build, direct executable smoke, local extension registration, and the attempted GitHub CLI dispatch. It does not claim published-release installation, authenticated inspection, or formal C22 completion.

## Prerequisites and base

- PR [#50](https://github.com/AliMoharramy/gh-reviewproof/pull/50) was merged. Its approved head was `53ad7443ebd691fb7e85d2c05786125b4ba1ae05`.
- Post-merge `main` is `a0a995d0550d025ac8c1a13c7a0fcf9c82c0699e`; the merge commit includes the approved PR head as its second parent.
- Exact-SHA post-merge CI [run 49093020057](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49093020057) ran on push for `a0a995d0550d025ac8c1a13c7a0fcf9c82c0699e` and succeeded. Its verify job and all five cross-build jobs succeeded.
- Issue [#30](https://github.com/AliMoharramy/gh-reviewproof/issues/30) is closed. Before work, issue #31 had no comments, and no open related PR or task branch was found.
- The isolated checkout was created from that exact main SHA as local branch `validation/31-offline-extension-dispatch`. `core.autocrlf=false`; the checkout was clean before build.

## Environment

- Native host: Windows, `windows/amd64` (PowerShell 7.7.0; OS version `10.0.26300`).
- GitHub CLI: `gh version 2.106.1 (2026-12-04)`.
- Go: `go1.26.0 windows/amd64`.
- Git: `2.44.0.windows.1`.
- The installed CLI’s `gh extension install --help` documents `gh extension install .` for local repositories. It states the local extension is represented by a symbolic link or equivalent on Windows and resolves to the repository’s root executable named for the repository. The upstream [extension manual](https://cli.github.com/manual/gh_extension_install) and [extension creation guide](https://docs.github.com/en/github-cli/github-cli/creating-github-cli-extensions) describe the same local install and executable naming contract.

## Build and executable identity

The build used the repository module and CI `-trimpath` convention. Go caches and module lookup were confined to task temporary storage; module/network lookups were disabled.

```powershell
$taskTemp='<task-temp>'
$env:GOENV='off'
$env:GOTOOLCHAIN='local'
$env:GOWORK='off'
$env:GOPROXY='off'
$env:GOSUMDB='off'
$env:GOCACHE=Join-Path $taskTemp 'go-cache'
$env:GOMODCACHE=Join-Path $taskTemp 'go-mod-cache'
$env:CGO_ENABLED='0'
$env:GOOS='windows'
$env:GOARCH='amd64'
go build -trimpath -o (Join-Path $taskTemp 'artifacts\gh-reviewproof-windows-amd64.exe') .
```

- Source revision: `a0a995d0550d025ac8c1a13c7a0fcf9c82c0699e`.
- Platform build: Windows/amd64, `CGO_ENABLED=0`.
- `go version -m` reported `vcs=git`, `vcs.revision=a0a995d0550d025ac8c1a13c7a0fcf9c82c0699e`, `vcs.time=2026-12-13T09:30:35Z`, and `vcs.modified=false`.
- Executable name: `gh-reviewproof.exe`; SHA-256: `1116263016117FBF501D2DF6C7280548E4578E2098A5C22B795CE8E59118BEB0`.
- The binary was built outside the tracked source tree, then temporarily copied to the checkout root for local registration. The temporary root copy was removed during cleanup.

## Direct executable smoke

Both direct commands ran with a 10-second bound in a restricted environment. They returned exit 0 with empty stderr.

| Command | Exit | Elapsed | Stdout |
| --- | ---: | ---: | --- |
| `gh-reviewproof.exe --help` | 0 | 239 ms | Help text below |
| `gh-reviewproof.exe --version` | 0 | 31 ms | `gh-reviewproof 0.1.0-alpha (development)` |

Direct help stdout:

```text
Usage: gh-reviewproof <command>

Commands:
  inspect   Inspect pull request review evidence

Inspect usage:
  gh-reviewproof inspect TARGET [--format terminal|json|markdown] [--unresolved]

Options:
  --help    Show this help
  --version Show version
```

## Existing offline smoke check

The existing `validation/check_cli_smoke.py` was run on a supplemental Windows/amd64 build from a detached checkout of the exact approved source SHA:

```powershell
python -B validation/check_cli_smoke.py <task-temp>\smoke-artifacts\gh-reviewproof-windows-amd64.exe
```

It exited 0; all six cases passed: help, version, missing command, unknown command, invalid inspect arguments, and malformed target. The runner uses a clean child environment without credentials and a five-second timeout per case. This supplemental binary was used only for behavior checks; `go version -m` reported `(devel)` without VCS fields in that linked worktree. The primary build and its VCS revision/clean metadata are recorded above. An optional standalone-clone rebuild attempt later exited 128 when Git `sh.exe` hit the same `NtCreateDirectoryObject` access-denied condition (`0xC0000022`). The earlier smoke run had already passed; no further clone or dispatch retries were made.

## Isolated local registration

`gh extension install .` was run from the clean checkout with a fresh temporary `GH_CONFIG_DIR` and temporary `APPDATA`, `LOCALAPPDATA`, `USERPROFILE`, `HOME`, and XDG config/data/cache directories. The child environment was constructed from an empty environment. It contained no `GH_TOKEN`, `GITHUB_TOKEN`, `GH_ENTERPRISE_TOKEN`, or `GITHUB_ENTERPRISE_TOKEN`; prompts, update notices, and telemetry were disabled.

- Registration command: `gh extension install .` — exit 0, 81 ms, empty stdout and stderr.
- A registration entry was created under the isolated profile at `xdg-data/gh/extensions/gh-reviewproof`. Its target record pointed to the clean checkout directory. The checked-out root executable had the build artifact’s SHA-256.
- Non-sensitive metadata for the ordinary GitHub CLI profile was identical before and after registration. No profile contents or credential values were read.
- A supplemental `gh extension list` invocation exited 4 with `gh: To use GitHub CLI in automation, set the GH_TOKEN environment variable.` No token was supplied or retrieved. Registration was verified from the isolated profile entry.

## GitHub CLI dispatch (retained Windows attempts)

The original two Windows dispatch attempts are retained and were not rerun. The sanitized execution JSON stores the process exit and stderr summary in separate fields; the earlier evidence note also records the stderr prefix. Full raw stderr bytes are not retained in the JSON record.

| Attempt | Command | Signed process exit | Unsigned 32-bit hex | Elapsed | Stdout | Separate stderr evidence |
| --- | --- | ---: | --- | ---: | --- | --- |
| Initial restricted environment | `gh reviewproof --help` | `-1073741502` | `0xC0000142` | 512 ms | Empty | Prefix: `NtCreateDirectoryObject(...): 0xC0000022`; JSON summary: `Git Bash NtCreateDirectoryObject access denied` |
| Corrected `PATHEXT=.EXE` | `gh reviewproof --help` | `-1073741502` | `0xC0000142` | 461 ms | Empty | Prefix: `NtCreateDirectoryObject(...): 0xC0000022`; JSON summary: `Git Bash NtCreateDirectoryObject access denied` |

The earlier note incorrectly mapped the signed process exit `-1073741502` to `0xC0000022`. Its exact unsigned 32-bit representation is `0xC0000142`. The retained JSON `status` field and the earlier stderr note record `0xC0000022` separately from the signed process exit; `0xC0000022` would be signed `-1073741790`, so it is not the process exit. The stderr prefix `NtCreateDirectoryObject(...): 0xC0000022` is the separately observed Git Bash access-denied diagnostic (the JSON summarizes it as `Git Bash NtCreateDirectoryObject access denied`). That diagnostic is confirmed, but the full stderr is not in the sanitized JSON, and the observations do not establish why access was denied or the causal root of the process termination.

No ReviewProof stdout was observed, so installed-executable dispatch identity and output equivalence remain unverified. The required `gh reviewproof --version` dispatch was not attempted after the original stop condition. These observations do not establish a ReviewProof production-code defect or a confirmed root cause. No further attempt was made in the blocked Windows environment.

## Upstream dispatch path (`gh` v2.106.1)

The installed version recorded for the original run was GitHub CLI `2.106.1`. Its supported `gh extension install .` path is a local install. In the pinned upstream source, `InstallLocal` creates a symlink or equivalent local registration; the manager recognizes either a symlink or a Windows path-record file as `LocalKind`. Only `BinaryKind` satisfies `IsBinary`. The retained registration record points to the checkout, but does not preserve the registration entry's file type; both supported local forms are classified as `LocalKind`.

For Windows dispatch, `Dispatch` runs `sh.exe` for any non-`BinaryKind` extension. It finds `sh.exe` and invokes the wrapper `sh.exe -c 'command "$@"' -- <extension-executable> ...`. Therefore the registered local extension follows the `sh.exe` path on this Windows host. This confirms the applicable upstream dispatch route, but does not identify the cause of the observed process exit or imply a ReviewProof defect. The GitHub CLI manager was not modified.

Upstream references: [manager.go, install and dispatch](https://github.com/cli/cli/blob/v2.106.1/pkg/cmd/extension/manager.go#L88-L130), [manager.go, local-kind recognition](https://github.com/cli/cli/blob/v2.106.1/pkg/cmd/extension/manager.go#L142-L182), [extension.go, kind definitions](https://github.com/cli/cli/blob/v2.106.1/pkg/cmd/extension/extension.go#L18-L55), and [gh extension install manual](https://cli.github.com/manual/gh_extension_install).

## R1 authorized environment check

- The host used for the retained run is Windows `10.0.26300`, amd64. `wsl.exe` is present, but the read-only `wsl.exe --list --quiet` check returned `Access is denied` / `Wsl/E_ACCESSDENIED`. No WSL settings or security controls were changed, and no retry was made.
- `Get-Command sh.exe -All` found only `C:\msys64\usr\bin\sh.exe` on the current PATH. The already-attempted Windows host is not a healthy alternate environment for this dispatch.
- The accessible Codex Cloud listing showed the repo-specific `gh-reviewproof` environment as not runnable. The default configuration was marked runnable but had no repository attached and no command-execution interface available in this task. Existing PR CI is a completed build/verify run, not an interactive runner; no workflow changes are allowed.
- No separately permitted Linux environment, usable WSL distribution, or healthy native Windows environment was available. Execution recovery stopped here: no Linux build or dispatch was attempted, and the original Windows attempts remain retained.

## Isolation and cleanup

- All actual GitHub CLI task processes used a freshly constructed restricted environment with temporary profile paths; no authentication token variables were included.
- Ordinary user GitHub CLI profile metadata was unchanged across local registration. No credentials were retrieved, printed, copied, hashed, or passed as arguments.
- No login, token retrieval, refresh, authenticated inspection, private repository access, remote extension install, or published-release install was run.
- The first local install setup created a task-owned `.local` fallback in the checkout because the initial environment omitted isolated XDG data paths. That directory was removed before the final isolated registration.
- Temporary profiles, build caches, artifact binary, and checkout-root executable copy were removed. The isolated clean checkout and this sanitized evidence note remain on the local task branch for review. A sanitized execution summary was retained outside the tracked source tree.

## Acceptance mapping and remaining limits

| Acceptance item | Outcome |
| --- | --- |
| Build approved clean source, inspect VCS metadata, locally register | Build and registration passed; source revision and binary hash recorded. |
| Existing offline CLI smoke | All six direct-executable cases passed on the approved source SHA. |
| Run actual `gh reviewproof --help` and `--version` dispatch | Two retained Windows help attempts exited `-1073741502` (`0xC0000142`); no usable alternate environment was available, so neither command has successful dispatch evidence. |
| Verify ordinary profile unchanged and clean owned temporary resources | Metadata remained unchanged; task-owned profiles/artifacts were cleaned. |
| Record outcomes and distinguish install types | Recorded here. Published-release installation and native authenticated inspection remain unverified. |

The local evidence does not establish successful GitHub CLI dispatch on Windows or Linux, published-release installation, native authenticated behavior, C21 completion, formal C22 acceptance, or release readiness. `C22_PV_R1_PARTIAL_EVIDENCE_READY` means the evidence correction and upstream-path analysis are ready for independent review; dispatch recovery remains blocked pending an already-authorized execution environment.