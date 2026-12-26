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

| Target | Disposition for the retained candidate |
| --- | --- |
| Windows/amd64 | Six native smoke cases passed with verified executable identity. |
| Linux/amd64 | Candidate native smoke not run. Existing CI passed on a separate executable from the same source. |
| Linux/arm64 | Cross-build header evidence. No native run recorded here. |
| macOS/amd64 | Cross-build header evidence. No native run recorded here. |
| macOS/arm64 | Cross-build header evidence. No native run recorded here. |

On an authorized Linux/amd64 host, verify the retained asset's SHA-256 before running the same six tests. Record the OS, architecture, whether the CPU is emulated, and the expected and observed exit and stream outcomes. Issue #32 remains open for missing coverage. This evidence covers direct offline execution and does not complete extension dispatch, authenticated behavior, or published-install verification.
