# C22PS-F01 — CI Python Runtime Security Patch

Recorded: 2026-12-13  
Task: [C22PS-F01 / issue #53](https://github.com/AliMoharramy/gh-reviewproof/issues/53)  
Reviewed base: `7586d93e065be934f8a2762d4e566a5ca01d174b`  
Workflow patch commit: `a9748eff7cab21bd0ed97c4db2e39a85c4d1af67`

## Change

Both `actions/setup-python` invocations in `.github/workflows/ci.yml` changed from the exact patch `3.12.14` to `3.12.16`: one in the verification job and one in the cross-build job.

The diff is limited to those two version values. The full-SHA action pin, Go version, module baseline, dependency pins, validation commands, workflow events, `contents: read` permission, `persist-credentials: false`, and five-target cross-build matrix remain as reviewed.

## Runtime source and compatibility

The official Python release page identifies Python 3.12.16 as a security release dated October 25, 2026. Python 3.12 remains in security-fixes-only support through October 2028. Python.org no longer supplies binary installers for this series; the official [actions/python-versions release](https://github.com/actions/python-versions/releases/tag/3.12.16-40260402378) provides the prebuilt `python-3.12.16-linux-26.04-x64.tar.gz` distribution needed by this workflow.

The base push CI log for [run 49107474027](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49107474027) identifies the actual `ubuntu-latest` runner as Ubuntu 26.04 x64. The existing pinned [setup-python action](https://github.com/actions/setup-python/tree/v6.1.0) accepts exact semantic versions and uses the official `actions/python-versions` distributions on GitHub.com. The exact build, action pin and runner architecture therefore match.

Sources: [Python 3.12.16 release](https://www.python.org/downloads/release/python-31216/) and [actions/python-versions build tag](https://github.com/actions/python-versions/releases/tag/3.12.16-40260402378).

## Hosted verification

The exact workflow patch commit `a9748eff7cab21bd0ed97c4db2e39a85c4d1af67` passed [pull-request CI run 49108364931](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49108364931).

- Setup-python reported `python-version: 3.12.16`, successfully set up CPython 3.12.16, and exposed `/opt/hostedtoolcache/Python/3.12.16/x64`.
- Installation of all nine existing packages from `validation/requirements-ci.txt` succeeded with their pinned versions unchanged.
- Formatting check passed for 119 tracked Go files.
- Go test, vet, race test, build and module verification steps passed.
- Python offline validation tests: 58 passed.
- Schema validation passed, including valid/invalid fixtures and negative schema/format canaries.
- All six existing CLI smoke cases passed.
- All five cross-build jobs passed: Linux amd64/arm64, macOS amd64/arm64 and Windows amd64.

The base run confirmed the prior hosted interpreter was Python 3.12.14 on the same runner image and architecture.

## Local verification and limitations

A direct public-repository clone in the local environment failed before transfer because DNS could not resolve `github.com`. The isolated remote branch `fix/53-ci-python-security-patch` was created from the reviewed base and updated through the connected GitHub integration. The original workspace’s pre-existing dirty file was preserved.

`git diff --check` passed in a task-owned scratch Git repository using the exact base and proposed workflow file contents; the checked diff contains two insertions and two deletions. Project tests were verified by the exact hosted CI run above.

This patch changes the CI interpreter only. It does not establish exact-version dependency advisory clearance, package artifact integrity or hash verification. The draft PR has no post-merge CI yet; that run requires owner-approved merge.
