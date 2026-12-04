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

## Pull requests

Explain the problem, scope, implementation, red/green regression evidence, actual test results, and remaining limitations. Include relevant requirement or issue references. Never paste tokens, raw API payloads, private data, comment bodies, or unreviewed upstream fixtures. Keep unrelated refactoring separate and respect the maintainer's review and merge decisions.

Report non-sensitive bugs and suggestions through [Issues](https://github.com/AliMoharramy/gh-reviewproof/issues). For security issues, follow the [security policy](SECURITY.md).
