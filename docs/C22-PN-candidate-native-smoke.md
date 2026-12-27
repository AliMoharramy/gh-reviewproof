# Native offline smoke of the C23 candidate

C22-PN · [Issue #32](https://github.com/AliMoharramy/gh-reviewproof/issues/32) · Evidence base `e65cc6ec1cc86fd3eebb4194bcd15823dbe02b8e`

This follow-up checks the retained candidate built from clean source revision `42a67ac4900c47e8dac0d18a9140b84db6ec0f69`. It reuses the recorded asset names, sizes, headers and checksums from [candidate packaging](C23-candidate-packaging.md). The [earlier native-smoke inventory](C22-PN-native-offline-verification.md) remains historical evidence.

## Windows/amd64 candidate

The executable ran directly on a Windows x64 host (build 26300). SHA-256 was recomputed before execution and matched the candidate manifest. The file was 13,317,120 bytes and its digest was `36abaeb354cc1967f84a3b502cfb92c0338d33037fa3b7629208f1a72a553bcf`. The PE/amd64 header was verified at packaging. `go version -m` confirmed Go 1.26.12, `windows/amd64`, `CGO_ENABLED=0`, `-trimpath=true`, the exact candidate revision and `vcs.modified=false`.

```powershell
Get-FileHash -Algorithm SHA256 <candidate-windows-executable>
go version -m <candidate-windows-executable>
python -B validation/check_cli_smoke.py <candidate-windows-executable>
```

The [smoke helper](../validation/check_cli_smoke.py) ran with a clean, credential-free child environment and checked the exact contents of both streams. The helper exited 0.

| Arguments | Expected exit | Observed exit | Verified output |
| --- | ---: | ---: | --- |
| `--help` | 0 | 0 | Help text on stdout, empty stderr |
| `--version` | 0 | 0 | Development version on stdout, empty stderr |
| No arguments | 2 | 2 | Empty stdout, missing-command diagnostic on stderr |
| `not-a-command` | 2 | 2 | Empty stdout, unknown-command diagnostic on stderr |
| `inspect` | 2 | 2 | Empty stdout, usage diagnostic on stderr |
| `inspect not-a-target` | 2 | 2 | Empty stdout, usage diagnostic on stderr |

## Linux/amd64 and remaining targets

The retained Linux/amd64 candidate was 13,202,624 bytes. Its independently recomputed SHA-256 matched the manifest, `ff264da9284b47c1de378d0edac330541ed6617f94631b069925d9a1d60137bf`. The ELF64/amd64 header was verified at packaging.

The existing Ubuntu 24.04 WSL2 distribution failed to start. WSL reported `Wsl/Service/CreateInstance/MountDisk/HCS/ERROR_PATH_NOT_FOUND` while attaching its registered virtual disk. No Linux process or candidate smoke case started. No environment repair or installation was performed.

The existing GitHub Actions verify job on the exact candidate source used Go 1.26.12 on Linux/amd64, built its own executable, and passed all six offline cases. The run did not retain the executable's SHA-256 or size. Its success cannot be attributed to the bytes of the retained package. [Exact-source Linux verify job](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/51948995275/job/160616415977)

### Linux/amd64 candidate execution on 2026-12-27

Evidence base `11531a5bac62286729705b0394bdbf2c3ce124d1`. The original Ubuntu disk remained unavailable. The existing `docker-desktop` WSL2 distribution ran the retained ELF directly on Linux `6.18.33.2-microsoft-standard-WSL2`, x86_64 on an AMD64 Windows host. WSL2 provides virtualization here with no CPU architecture emulation. No Docker engine, container image, new distribution or settings change was required.

The [header verifier](../validation/verify_cross_build_artifact.py) passed for all five retained assets and their SHA-256 values matched the packaging record. The Windows/amd64 smoke rerun also passed all six cases. For Linux/amd64, `go version -m` confirmed Go 1.26.12, `CGO_ENABLED=0`, `-trimpath=true`, `vcs.modified=false` and the full candidate revision above. The Windows and Linux SHA-256 checks agreed with the Linux digest above before execution. The digest remained unchanged afterward.

To reproduce, use the Windows path to the retained asset for `$asset` and its absolute WSL mount path for `$linuxAsset`. Repeat the last command with each argument list in the table, setting `$caseArgs` to an empty array for the no-argument case.

```powershell
Get-FileHash -Algorithm SHA256 $asset
go version -m $asset
python -I -B validation/verify_cross_build_artifact.py --path $asset --goos linux --goarch amd64
wsl -d docker-desktop --exec /bin/uname -srmo
wsl -d docker-desktop --exec sha256sum $linuxAsset
wsl -d docker-desktop -u nobody --cd /tmp --exec /usr/bin/env -i PATH=/usr/bin:/bin LANG=C.UTF-8 $linuxAsset @caseArgs
```

The Windows Python harness called the existing smoke helper's `main()` with an in-memory adapter for `subprocess.run`. It replaced the executable path with the WSL invocation above, passed the original arguments unchanged and supplied minimal Windows launcher variables. The Linux process ran as UID 65534 with only PATH and LANG. The helper retained its five-second timeout, closed stdin, separate byte captures and exact exit and stream comparisons. No tracked helper changed.

| Arguments | Expected exit | Observed exit | Verified stdout | Verified stderr |
| --- | ---: | ---: | --- | --- |
| `--help` | 0 | 0 | Help, 251 bytes | Empty |
| `--version` | 0 | 0 | Version, 41 bytes | Empty |
| No arguments | 2 | 2 | Empty | Missing command, 35 bytes |
| `not-a-command` | 2 | 2 | Empty | Unknown command, 33 bytes |
| `inspect` | 2 | 2 | Empty | Usage, 98 bytes |
| `inspect not-a-target` | 2 | 2 | Empty | Usage, 98 bytes |

### Coverage summary

| Target | Disposition for the retained candidate |
| --- | --- |
| Windows/amd64 | Six native smoke cases passed with verified executable identity. |
| Linux/amd64 | Six cases passed on the retained candidate under x86_64 WSL2. |
| Linux/arm64 | Cross-build header evidence. No native run recorded here. |
| macOS/amd64 | Cross-build header evidence. No native run recorded here. |
| macOS/arm64 | Cross-build header evidence. No native run recorded here. |

Repeat the digest and smoke checks on Linux/arm64 and both macOS architectures when matching hosts are available. Issue #32 remains open for missing coverage. This evidence covers direct offline execution and does not complete extension dispatch, authenticated behavior, or published-install verification.
