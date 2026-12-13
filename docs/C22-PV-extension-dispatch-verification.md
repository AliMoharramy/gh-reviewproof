# C22-PV — Offline GitHub CLI Extension Installation and Dispatch Verification

Recorded: 2026-12-13
Task: C22-PV / [issue #31](https://github.com/AliMoharramy/gh-reviewproof/issues/31)
Status: `C22_PV_EXECUTION_APPROVAL_BLOCKED`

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

## GitHub CLI dispatch

The required local dispatch was attempted as `gh reviewproof --help` through the installed `gh.exe`, with a 15-second process bound and the isolated profile. The first attempt used the restricted environment without `PATHEXT`; the corrected retry supplied `PATHEXT=.EXE`. Both stopped before ReviewProof output:

| Attempt | Exit | Elapsed | Result |
| --- | ---: | ---: | --- |
| Initial restricted environment | `-1073741502` (`0xC0000022`) | 512 ms | Git Bash failed to create an MSYS named object; Windows returned access denied. |
| Corrected Windows executable suffix | `-1073741502` (`0xC0000022`) | 461 ms | Same Git Bash named-object access denial. |

Both attempts had empty stdout. Git Bash stderr began with `NtCreateDirectoryObject(\\BaseNamedObjects\\msys-2.0...): 0xC0000022`. The failure occurred before the ReviewProof executable produced output, so installed-executable dispatch identity and output equivalence could not be confirmed. Following the task stop condition, `gh reviewproof --version` was not run after the dispatch blocker.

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
| Run actual `gh reviewproof --help` and `--version` dispatch | Help dispatch blocked by Windows access denial in Git Bash; version dispatch not run under the stop condition. |
| Verify ordinary profile unchanged and clean owned temporary resources | Metadata remained unchanged; task-owned profiles/artifacts were cleaned. |
| Record outcomes and distinguish install types | Recorded here. Published-release installation and native authenticated inspection remain unverified. |

The local evidence does not establish successful GitHub CLI dispatch, published-release installation, native authentication behavior, C21 completion, formal C22 acceptance, or release readiness.