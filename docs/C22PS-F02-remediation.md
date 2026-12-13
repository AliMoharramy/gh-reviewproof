# C22PS-F02 — Supported Patched Go Release Builder Alignment

Recorded: 2026-12-13
Task: [C22PS-F02 / issue #54](https://github.com/AliMoharramy/gh-reviewproof/issues/54)
Reviewed main base: `973bf9a157d8660190de8fc1fabbce6256a44ffd`

## Prerequisite and scope

PR #56 is merged. Its reviewed head was `94e43e22290bf90c521fb364c58c5ee743601414`; issue #53 is closed. The successful exact-main post-merge push CI is [run 49112065916](https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49112065916), associated with the reviewed main SHA above. This remediation changes only `docs/TDD.md` and this evidence note. It does not change `go.mod`, workflow configuration, production code, release automation, packaging or gates.

## Toolchain decision

- **Module language baseline:** `go.mod` remains `go 1.26.0`.
- **Actual CI builder:** Go `1.26.12`, selected by the existing exact setup-go input with `GOTOOLCHAIN=local`.
- **Selected future release builder:** Go `1.26.12`, matching the current CI builder so the project uses one supported patched toolchain.
- **Historical design-environment observation:** Go `1.23.2` was recorded in the original TDD dated 2026-11-26. It is not the selected builder and is not evidence for the later hosted builds.

As assessed on 2026-12-13, Go's release policy supports the two most recent major releases; the release history lists Go 1.27 and Go 1.26, with Go 1.26.12 released on December 8, 2026. Its release notes list security fixes in `mime`, `mime/multipart`, and `net/http`. The Go Vulnerability Database records the 1.26 fix threshold at 1.26.12 for reports including [GO-2026-7037](https://pkg.go.dev/vuln/GO-2026-7037), [GO-2026-7039](https://pkg.go.dev/vuln/GO-2026-7039), [GO-2026-7049](https://pkg.go.dev/vuln/GO-2026-7049), [GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051), and [GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052). [GO-2026-7038](https://pkg.go.dev/vuln/GO-2026-7038) lists the Go 1.27 line before 1.27.5. This supports choosing 1.26.12 over the stale TDD proposal of 1.27.4; it does not establish that the toolchain is permanently free of vulnerabilities or that every advisory trigger is reachable in ReviewProof.

## Existing hosted verification

The post-merge run above checked out `origin/main`; its log records `git rev-parse refs/remotes/origin/main` as `973bf9a157d8660190de8fc1fabbce6256a44ffd`. The hosted setup-go log reports `go version go1.26.12 linux/amd64` and `GOTOOLCHAIN=local`.

The existing run passed:

- `go test ./...`, `go vet ./...`, `go test -race ./...`, `go build ./...` and `go mod verify`.
- The offline Python validation suite (58 tests), schema validation, and all six existing no-auth CLI smoke cases on the Linux amd64 runner.
- All five `CGO_ENABLED=0` cross-builds, with target metadata verification:
  - Linux amd64
  - Linux arm64
  - macOS amd64
  - macOS arm64
  - Windows amd64

Each cross-build log says the output was cross-compiled and not executed natively. These checks verify CI's selected builder and source build behavior; they do not produce or attest release packages.

## Patch-maintenance policy and remaining limits

Before each release candidate, recheck official Go support, security releases and the vulnerability database. Keep CI and release packaging on the same supported patched Go version where possible, pin the exact version, and require explicit review plus regression verification for every update.

CI checked out the exact reviewed main SHA, but it does not emit a separate clean-tree status. The existing workflow validates temporary build outputs; it does not publish release assets or expose release-artifact hashes, build provenance, checksums or signatures. Native execution is evidenced only for the Linux amd64 offline CLI smoke; cross-compilation is not native verification for macOS or Windows.

Actual release packaging remains tracked by [issue #44](https://github.com/AliMoharramy/gh-reviewproof/issues/44); native compatibility and formal review remain tracked by [issue #42](https://github.com/AliMoharramy/gh-reviewproof/issues/42) and [issue #43](https://github.com/AliMoharramy/gh-reviewproof/issues/43). This note is a toolchain selection and documentation correction, not release readiness or formal C22 acceptance.

## Sources

- [Go release history and support policy](https://go.dev/doc/devel/release)
- [Go security resources](https://go.dev/security/)
- [Go Vulnerability Database](https://pkg.go.dev/vuln/)
- [C22-PS supply-chain review](https://github.com/AliMoharramy/gh-reviewproof/blob/7586d93e065be934f8a2762d4e566a5ca01d174b/docs/C22-PS-supply-chain-review.md)
- [PR #56 and its hosted verification](https://github.com/AliMoharramy/gh-reviewproof/pull/56)
