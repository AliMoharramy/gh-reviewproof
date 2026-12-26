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
git ls-files --eol
```

### Portable Go, formatting, and schema checks

Run the Go commands above on either platform. Create an isolated Python environment beside the checkout for the formatting and schema checks. The pinned requirements can be installed once before running validation offline.

On Windows (PowerShell):

```powershell
py -3.12 -m venv ../reviewproof-venv
..\reviewproof-venv\Scripts\python.exe -m pip install -r validation/requirements-ci.txt
..\reviewproof-venv\Scripts\python.exe -B validation/check_gofmt.py
..\reviewproof-venv\Scripts\python.exe -B validation/validate_schema_fixtures.py
```

On Linux:

```sh
python3.12 -m venv ../reviewproof-venv
../reviewproof-venv/bin/python -m pip install -r validation/requirements-ci.txt
../reviewproof-venv/bin/python -B validation/check_gofmt.py
../reviewproof-venv/bin/python -B validation/validate_schema_fixtures.py
```

For a focused Go check, run `go test ./internal/cli`. The [CI workflow](.github/workflows/ci.yml) also pins hashes for its Linux x86-64 CPython 3.12 wheels in [a CI-specific lockfile](validation/requirements-ci-linux-x86_64-py312.txt).

### Native Windows collector

From Windows PowerShell, run the [synthetic collector regression suite](validation/README.md#windows-collector-lifecycle):

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File internal/cli/test-evidence-collection-offline.ps1 -SourceRoot (Get-Location).Path
```

### Linux validation suite

Run Python test discovery on a Linux filesystem with POSIX permissions, symlinks, and process handling. In WSL, use a checkout inside the Linux filesystem for these tests.

```sh
../reviewproof-venv/bin/python -B -m unittest discover -v -s validation -p 'test_*.py'
```

For a focused [Linux evidence-runner check](validation/README.md#offline-tests), run `../reviewproof-venv/bin/python -B -m unittest -v validation.test_collect_inspection_evidence`.

In your PR, report the commands, platform, tool versions, and actual results. Mark platform-limited or unavailable checks as skipped and give a reason, such as `Linux validation suite skipped: Windows-only environment`.

## Pull requests

Explain the problem, scope, implementation, red/green regression evidence, actual test results, and remaining limitations. Include relevant requirement or issue references. Never paste tokens, raw API payloads, private data, comment bodies, or unreviewed upstream fixtures. Keep unrelated refactoring separate and respect the maintainer's review and merge decisions.

Report non-sensitive bugs and suggestions through [Issues](https://github.com/AliMoharramy/gh-reviewproof/issues). For security issues, follow the [security policy](SECURITY.md).
