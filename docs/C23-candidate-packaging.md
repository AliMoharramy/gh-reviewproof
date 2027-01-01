# Candidate packaging verification

C23-PKG · [Issue #44](https://github.com/AliMoharramy/gh-reviewproof/issues/44) · Candidate source `42a67ac4900c47e8dac0d18a9140b84db6ec0f69`

The owner authorized early local packaging preparation while formal C22 remains open. The build used a clean detached checkout of the verified main commit, Go 1.26.12 on Windows/amd64, CPython 3.12.3, and no credentials. Go 1.26 was a supported release line and 1.26.12 was its latest listed patch when checked. Recheck support and advisories for any later candidate. [Go release history](https://go.dev/doc/devel/release) · [Approved builder selection](C22PS-F02-remediation.md)

## Candidate assets

GitHub CLI uses platform and architecture suffixes for binary extension assets. These names follow that convention and the repository's [technical design](TDD.md). The module metadata in each binary reports `v0.0.0-20261226123938-42a67ac4900c`, the exact source revision and `vcs.modified=false`. The Windows executable reports `0.1.0-alpha (development)`. [GitHub CLI asset naming](https://docs.github.com/en/github-cli/github-cli/creating-github-cli-extensions#creating-a-precompiled-extension-manually)

| Target | Asset | Bytes | SHA-256 |
| --- | --- | ---: | --- |
| darwin/amd64 | `gh-reviewproof-darwin-amd64` | 13432576 | `0b2491bde854b0d17c9a3cacf1fcd947b965537e6da97efdb83c2d7fb75abdb3` |
| darwin/arm64 | `gh-reviewproof-darwin-arm64` | 12536642 | `ca049a0adae197821a8b908582aaab7d035fda028c0aa407f93e221288d20b29` |
| linux/amd64 | `gh-reviewproof-linux-amd64` | 13202624 | `ff264da9284b47c1de378d0edac330541ed6617f94631b069925d9a1d60137bf` |
| linux/arm64 | `gh-reviewproof-linux-arm64` | 12246597 | `79716331ee3444fd8f73f68ecbd9cff70e46eca7d002663bbfc31c0bf0091f37` |
| windows/amd64 | `gh-reviewproof-windows-amd64.exe` | 13317120 | `36abaeb354cc1967f84a3b502cfb92c0338d33037fa3b7629208f1a72a553bcf` |

All five names and ELF, Mach-O, or PE headers passed the [existing artifact verifier](../validation/verify_cross_build_artifact.py). The `go version -m` checks confirmed the module path, Go 1.26.12, target, CGO setting, and clean VCS identity for each file. The initial local check assumed module version `(devel)` and stopped after building and checking the headers. Reverification of the same files matched the actual pseudo-version to the Git commit timestamp and SHA. PowerShell produced `SHA256SUMS`; a separate Python SHA-256 pass verified all five files, exact inventory, order, and sizes. The Windows executable passed all six [offline smoke cases](../validation/check_cli_smoke.py), including help and version. The [subsequent native smoke checks](C22-PN-candidate-native-smoke.md) passed for the retained Linux/amd64 and Windows/amd64 binaries. Linux/arm64 and both macOS targets still lack native execution evidence.

The binaries, `SHA256SUMS` and `build-metadata.json` are retained locally outside the checkout for review. A second clean checkout on the same host reproduced all five SHA-256 digests using the recipe below. Cross-host byte-for-byte reproducibility remains unverified.

## Reproduce the local build

From a clean checkout of the candidate revision fetched without tags, use the approved Go 1.26.12 executable and Python 3.12. The output must be outside the checkout so the build is stamped with a clean source revision.

```powershell
$revision = '42a67ac4900c47e8dac0d18a9140b84db6ec0f69'
if ((git rev-parse HEAD) -ne $revision -or (git status --porcelain)) {
    throw 'Check out the verified revision in a clean worktree.'
}
if ((go version) -ne 'go version go1.26.12 windows/amd64') {
    throw 'Use the verified Go 1.26.12 Windows/amd64 toolchain.'
}
$out = Join-Path ([IO.Path]::GetTempPath()) ('reviewproof-candidate-' + [guid]::NewGuid())
New-Item -ItemType Directory -Path $out | Out-Null
$env:GOENV = 'off'
$env:GOFLAGS = ''
$env:GOWORK = 'off'
$env:GOTOOLCHAIN = 'local'
$env:GOPROXY = 'off'
$env:GOSUMDB = 'off'
$env:GOMODCACHE = $out + '-module-cache'
$env:CGO_ENABLED = '0'
foreach ($name in 'GOEXPERIMENT', 'GOAMD64', 'GOARM64') {
    Remove-Item -LiteralPath "Env:$name" -ErrorAction SilentlyContinue
}
$sums = foreach ($target in 'darwin/amd64', 'darwin/arm64', 'linux/amd64', 'linux/arm64', 'windows/amd64') {
    $env:GOOS, $env:GOARCH = $target.Split('/')
    $asset = 'gh-reviewproof-' + $target.Replace('/', '-')
    if ($env:GOOS -eq 'windows') { $asset += '.exe' }
    $path = Join-Path $out $asset
    go build -p 2 -trimpath -buildvcs=true -o $path .
    if ($LASTEXITCODE -ne 0) { throw "Build failed for $target" }
    python -B validation/verify_cross_build_artifact.py --path $path --goos $env:GOOS --goarch $env:GOARCH | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "Header verification failed for $target" }
    go version -m $path | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "Build metadata unavailable for $target" }
    $digest = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant()
    "$digest  $asset"
}
[IO.File]::WriteAllText((Join-Path $out 'SHA256SUMS'), ($sums -join "`n") + "`n", [Text.UTF8Encoding]::new($false))
```

For each asset, compare the emitted build settings with the target and source revision and require `CGO_ENABLED=0` and `vcs.modified=false`.

## Verify the retained candidate offline

Use this check only for the candidate at `42a67ac4900c47e8dac0d18a9140b84db6ec0f69`. In PowerShell, set `$out` to the directory containing the five binaries and `SHA256SUMS`, or keep the value from the build above. Run Python 3.12 from a trusted checkout outside that directory.

The check compares the exact manifest bytes against the SHA-256 derived from the table above before using any filenames. Each line contains a lowercase digest, two spaces, the asset name and an LF terminator, in table order. The retained package also includes the original `build-metadata.json`. The build recipe prints metadata instead, so the check accepts either layout and verifies the receipt byte for byte when present.

```powershell
@'
import hashlib
import sys
from pathlib import Path

root = Path(sys.argv[1])

def checked_file(name):
    path = root / name
    if path.is_symlink() or not path.is_file():
        raise SystemExit(f"Missing or non-regular file: {name}")
    return path

def check(name, expected):
    with checked_file(name).open("rb") as stream:
        if hashlib.file_digest(stream, "sha256").hexdigest() != expected:
            raise SystemExit(f"SHA-256 mismatch: {name}")

manifest = "SHA256SUMS"
receipt = "build-metadata.json"
data = checked_file(manifest).read_bytes()
if hashlib.sha256(data).hexdigest() != "cd9dd2aa9d0fbff4a1cf50124abc911534cab928d03cd6b3ffeb6ce1df19c6ef":
    raise SystemExit("SHA-256 mismatch: SHA256SUMS")
lines = data.decode("ascii").splitlines()
assets = {name: digest for digest, name in (line.split("  ") for line in lines)}
expected = set(assets) | {manifest}
actual = {p.name for p in root.iterdir()}
if actual == expected | {receipt}:
    check(receipt, "bd01f1b1231b66058b41f613ed8549451b94cbe132b6bd4fcdb7cf40faa457bb")
elif actual != expected:
    raise SystemExit("Unexpected candidate inventory")
for name, digest in assets.items():
    check(name, digest)
print("Verified all five candidate binaries and SHA256SUMS")
'@ | python -I -B - $out
if ($LASTEXITCODE -ne 0) { throw 'Candidate verification failed' }
```

This checks local file identity against the reviewed record. It does not authenticate a publisher or run the binaries. For a different revision, review its own source, toolchain, headers and manifest before using its artifacts. Run `python -B validation/check_cli_smoke.py <native-binary>` only on a matching native environment.

## Proposed separation of build and publication

- Use a separate, manually dispatched workflow limited to a reviewed commit on the protected main branch. Give the candidate job only `contents: read`, set checkout `persist-credentials: false`, and pin checkout and setup-go to the immutable SHAs already reviewed in [CI](../.github/workflows/ci.yml). The current pins are `actions/checkout@d23441a48e516b6c34aea4fa41551a30e30af803` and `actions/setup-go@924ae3a1cded613372ab5595356fb5720e22ba16`.
- Check out the full reviewed SHA and run the same five-target build and verification. Retain the five binaries, checksum manifest and build receipts as run artifacts only after verifying their exact inventory. If hosted artifact upload is added, verify and pin the upload action to its full commit SHA before enabling it. Give the build job no repository-write privileges or secrets.
- Use a distinct owner-approved publication job with `contents: write` only when publication is authorized under protected release controls. Verify the approved source SHA and recompute checksums on the exact downloaded build artifacts before upload. Keep untrusted PR events away from that job and from release credentials. SBOM and signed provenance are options for separate review.
- Verify native direct execution on each available target. After separate authorization, test install and dispatch with the supported patched minimum and current GitHub CLI from clean environments against an approved candidate. Record the selected asset, checksum and source revision, exact gh version, platform, dispatch and smoke results, and any untested target. Authenticated inspect remains a separately authorized check under [AT-09](ACCEPTANCE-TESTS.md#at-09--distribution-and-maintainability).

This proposal adds no active workflow. No tag, release, upload, or extension install was performed. Formal C22, C23, and release decisions remain subject to their existing prerequisites. [Status and release gates](STATUS.md)

## Candidate verification workflow

The [candidate workflow](../.github/workflows/candidate.yml) builds from a single clean source SHA. A same-repository pull request changing that workflow exercises the build without retaining binaries. The initial [dry run](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/53196515826) at `90f0566ce36dcb851836fd8c611223414126bb96` verified five headers, embedded source, clean flags, CGO, target and manifest. It also checked six direct Linux cases and isolated local help and version dispatch with the runner's gh 2.106.0. That result cannot establish support for the selected 2.108.0 candidate.

The revised job fetches the [official Linux amd64 release](https://github.com/cli/cli/releases/tag/v2.108.0) over HTTPS. Both the GitHub release asset digest and the upstream checksum manifest must match the archive before extraction. Both originate from GitHub. They cannot establish an independent publisher signature. Only the verified CLI path is used for local registration and dispatch. The token subcommand is invoked with help only. The profile is temporary, with closed stdin, no inherited credentials, disabled prompts and timeout protection. Do not treat this as credentialed acceptance.

### Retain a review build

1. After review and merge, select the candidate workflow on main. Enter the full reviewed main SHA in the revision field. If it differs from the event SHA or the ref is not main, the packaging job skips. A skipped job supplies no evidence.
2. Require the exact main CI and package job to succeed. Compare the source and artifact hashes with the log. The manual path uses the pinned [upload-artifact v7.0.2](https://github.com/actions/upload-artifact/releases/tag/v7.0.2) with seven-day retention. Treat the archive as public. Retain the artifact ID, archive digest, manifest digest and source revision separately before expiry. Pull requests never upload.
3. Extract into an empty directory outside the source tree. Require exactly five regular, non-symlink assets and SHA256SUMS. Check the SHA-256 of SHA256SUMS against the trusted job receipt before running `sha256sum --strict -c SHA256SUMS`. Restore execute permission on Unix copies only after verification. Repeat header and native checks on the actual candidate. A matching manifest alone does not authenticate the publisher.
4. Only promote an independently reviewed build after release approval. Check the proposed tag against the executable version and revalidate the final bytes before publishing. The workflow has read-only repository access. It cannot create a tag or release. No upload or published installation has been verified by the dry run.

[Follow-up dry run](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/53196861740) at `519ec9e8619fbc206b561221bf360318ad6e0e2b` passed the same build and isolated dispatch checks on Linux amd64 with gh 2.108.0. The official archive SHA-256 was `09e70fd99387e52be0194131aafbac111d3404970ccc0a936f77654bba5f691e`. The executable SHA-256 was `2b97bfda7384af0f6015b4dbe90e5179e85d875e0f074d83b29a38c62ac11bba`. The help output listed the no-refresh option. No token was retrieved. The workflow now requires the recorded archive digest as well as both live checks. Before retention it checks the exact upload action tag and both reviewed and unreviewed advisory results. A failed query or returned record requires review. Empty results apply only to that database query at execution time.

### Version identity for new candidates

Ordinary source builds retain `gh-reviewproof 0.1.0-alpha (development)`. Only the explicit candidate build adds `-ldflags="-X github.com/AliMoharramy/gh-reviewproof/internal/cli.buildChannel=alpha"` to the clean build command. The CLI then prints `gh-reviewproof 0.1.0-alpha`. Report version and schema are unchanged. Run `python -B validation/check_cli_smoke.py --alpha <native-binary>` on new candidates. The original smoke invocation still requires the development suffix.

The version string does not certify publication or provenance. The historical receipts above cover development builds. A candidate with the new flag requires fresh hashes, native execution and release review. Never reuse the previous manifest for a new build.

Each native job checks out the same immutable revision, builds with the same Go version and flags, and compares its binary against the cross-build manifest before execution. Only a byte match permits the six offline Alpha smoke cases. Treat any unavailable job, skipped job, hash mismatch or failed smoke as incomplete validation. The manual review archive can exist before these jobs finish. Never promote it on the basis of its existence or the package job alone.
