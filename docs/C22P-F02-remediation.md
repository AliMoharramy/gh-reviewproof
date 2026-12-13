# C22P-F02 Windows formatter test remediation

Recorded: 2026-12-13

Issue: [#30 — Fix isolated formatter-test PATH on Windows](https://github.com/AliMoharramy/gh-reviewproof/issues/30)
Approved base: `563c165c7876dbc5a7004b39949710e16a0d9fb8`
Branch: `fix/30-formatter-test-portability`

Status: Native focused verification is complete. Hosted Linux CI and independent review are linked from the draft PR. This is preparatory validation remediation, not formal C22 acceptance or release authorization.

## Finding and root cause

At the approved baseline, `GofmtCheckerTests._check` resolved `gofmt` and set the child `PATH` to the `gofmt` directory plus `os.defpath`. The isolated checker also runs `git ls-files`, but the resolved Git directory was not in that `PATH`. On this Windows host, Git and Go are installed separately:

- Python 3.12.3 (`C:\Python312\python.exe`)
- Git 2.44.0.windows.1 (`C:\Program Files\Git\cmd\git.exe`)
- Go 1.26.0, `windows/amd64` (`C:\Program Files\Go\bin\gofmt.exe`)
- `os.defpath`: `.;C:\bin`

The direct formatter checker could find Git and passed, while the tests' restricted child environment could not.

## Pre-fix Windows evidence

- `python -B -m unittest -v validation.test_check_gofmt` — **failed**, exit 1. Both existing tests failed because the child checker returned 2 and printed `gofmt check failed: could not list tracked Go files`.
- `python -B validation/check_gofmt.py` — **passed**, exit 0: `gofmt check passed for 119 tracked Go files`.
- The new separate-directory regression was run against the original helper — **failed**, exit 1. It observed `shutil.which` called only for `gofmt`, with no independent Git resolution.

## Minimal correction

`validation/test_check_gofmt.py` now resolves Git and `gofmt` independently, reports either missing executable explicitly, and prepends both resolved executable directories to the isolated child `PATH` before `os.defpath`. The child still receives only `PATH` and `PYTHONIOENCODING`; the parent environment is not copied.

The regression supplies distinct synthetic Git and Go directories, checks the exact `PATH` and restricted environment keys, and verifies both resolutions. Existing formatted-source, spaced-path, and leading-dash tests remain. Synthetic Go files are written with LF and the temporary test repository disables `core.autocrlf`, so the formatted-source case has stable bytes on Windows.

## Native Windows verification

- `python -B -m unittest -v validation.test_check_gofmt` — **passed**, exit 0; all 3 tests passed.
- `python -B validation/check_gofmt.py` — **passed**, exit 0; all 119 tracked Go files passed.
- `git diff --check` — **passed**, exit 0.

The mixed Linux-oriented Python validation suite was not required or run natively on Windows. The draft PR's exact-head hosted Linux CI provides Linux compatibility and complete-suite evidence. No production code, report schema, CI workflow, or acceptance gate was changed.

## Scope and limitations

Changed paths are limited to `validation/test_check_gofmt.py` and this note. The remediation covers the formatter test harness and its synthetic fixture line endings; it does not change `validation/check_gofmt.py` or establish formal C22 completion. Native verification covers the focused Windows tests and direct checker only.
