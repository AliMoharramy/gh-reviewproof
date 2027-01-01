# Contributing to ReviewProof

ReviewProof is under active alpha development. Contributions are welcome, but proposed changes must respect its conservative evidence and security contracts.

## Start here

Read the [current status](docs/STATUS.md), [product requirements](docs/PRD.md), [technical design](docs/TDD.md), [agent instructions](AGENTS.md), and relevant [acceptance criteria](docs/ACCEPTANCE-TESTS.md). Discuss new scope in a GitHub issue before implementing it.

## Development

Use Go 1.26 (module baseline 1.26.0). Create a focused branch, keep the change within agreed scope, and use synthetic, independently constructed fixtures for tests.

```bash
go test ./...
go vet ./...
go test -race ./...
go build ./...
go mod verify
git diff --check
```

Run gofmt on changed Go files. Keep the domain provider-neutral, preserve unknown observations and provenance, and do not weaken validation or privacy gates. Offline tests must never use live credentials. Live integration tests require separate authorization and bounded public targets.

## Offline validation

Run these checks from the repository root with Git, Go 1.26 (CI uses 1.26.12), and CPython 3.12 with `venv` and `pip`. Use synthetic fixtures. For a fresh checkout with LF line endings, set the option on the clone so it applies before Git checks out files.

```sh
git clone -c core.autocrlf=false https://github.com/AliMoharramy/gh-reviewproof.git
cd gh-reviewproof
git status --porcelain
git ls-files --eol
```

On a fresh clone, `git status --porcelain` should print nothing. In the EOL listing, check the working tree column for `w/lf` on text files. If you see `w/crlf` or `w/mixed`, use a fresh LF clone before comparing byte-exact snapshots. Leave existing work and global Git settings intact.

### Portable Go, formatting, and schema checks

Run the Go commands above on either platform. For `go test -race ./...`, check `go env GOOS GOARCH CGO_ENABLED CC` first. The race detector needs a supported target, cgo enabled (`1`) and a compatible C compiler. A release build environment with `CGO_ENABLED=0` cannot run this check. Use a cgo-enabled development shell or report the race check as skipped with the reason. Run the other checks independently.

Create a fresh virtual environment beside the checkout. Cloning and installing the [pinned packages](validation/requirements-ci.txt) may require network access. Once setup is complete, the checks run offline. Use the same environment for the focused and full Python checks below.

On Windows, use PowerShell with the Python launcher (`py -3.12`).

```powershell
py -3.12 -m venv ../reviewproof-venv
..\reviewproof-venv\Scripts\python.exe -m pip install -r validation/requirements-ci.txt
..\reviewproof-venv\Scripts\python.exe -m pip check
..\reviewproof-venv\Scripts\python.exe -B validation/check_gofmt.py
..\reviewproof-venv\Scripts\python.exe -B -m unittest -v validation.test_check_gofmt
..\reviewproof-venv\Scripts\python.exe -B validation/validate_schema_fixtures.py
```

On Linux, use `python3.12` with the `venv` module.

```sh
python3.12 -m venv ../reviewproof-venv
../reviewproof-venv/bin/python -m pip install -r validation/requirements-ci.txt
../reviewproof-venv/bin/python -m pip check
../reviewproof-venv/bin/python -B validation/check_gofmt.py
../reviewproof-venv/bin/python -B -m unittest -v validation.test_check_gofmt
../reviewproof-venv/bin/python -B validation/validate_schema_fixtures.py
```

For a focused Go check, run `go test ./internal/cli`. The [CI workflow](.github/workflows/ci.yml) also pins hashes for its Linux x86-64 CPython 3.12 wheels in [a CI-specific lockfile](validation/requirements-ci-linux-x86_64-py312.txt).

### Native Windows collector

Run one [synthetic collector regression suite](validation/README.md#windows-collector-lifecycle) at a time per checkout. The script uses and removes `.tmp-go-build-r3` under the repository root. If that path already exists, use a fresh checkout. Run this command from Windows PowerShell after the Go checks finish.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File internal/cli/test-evidence-collection-offline.ps1 -SourceRoot (Get-Location).Path
```

### Linux validation suite

Run the full suite on Linux. In WSL, keep the checkout, virtual environment and temporary files on a Linux filesystem. The [evidence runner tests](validation/README.md#offline-tests) execute temporary scripts and create symlinks. The [benchmark analysis tests](validation/test_benchmark_analysis.py) require private file and directory modes (`0600` and `0700`). They use synthetic inputs and do not run a live benchmark.

```sh
../reviewproof-venv/bin/python -B -m unittest discover -v -s validation -p 'test_*.py'
```

If you see `evidence_file_invalid` or a symlink or execution error, check where Python creates temporary files. If necessary, set `TMPDIR` to a writable Linux directory that supports these operations. Rerun the affected module, then repeat full discovery.

```sh
../reviewproof-venv/bin/python -c 'import tempfile; print(tempfile.gettempdir())'
../reviewproof-venv/bin/python -B -m unittest -v validation.test_collect_inspection_evidence
../reviewproof-venv/bin/python -B -m unittest -v validation.test_benchmark_analysis
```

In your PR, report the commands, platform, tool versions and actual results. Mark unavailable checks as skipped and give a reason, for example `Linux validation suite skipped (Windows-only environment)`. A focused pass covers only the selected tests. Report a check that ran and failed as failed, including the error.

## Pull requests

Explain the problem, scope, implementation, red/green regression evidence, actual test results, and remaining limitations. Include relevant requirement or issue references. Never paste tokens, raw API payloads, private data, comment bodies, or unreviewed upstream fixtures. Keep unrelated refactoring separate and respect the maintainer's review and merge decisions.

Report non-sensitive bugs and suggestions through [Issues](https://github.com/AliMoharramy/gh-reviewproof/issues). For security issues, follow the [security policy](SECURITY.md).
