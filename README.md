# ReviewProof

Deterministic, traceable structural evidence for GitHub pull request reviews and coding agents.

**Status:** M0.1 owner-approved baseline for bounded C01 bootstrap. No installable implementation or release exists. Structural evidence does not establish that a review comment is fixed, that a thread should be resolved, or that a PR is safe to merge.

Planned interface: `gh reviewproof inspect owner/repo#123 --format json`. Alpha scope: public GitHub.com PRs, supported RIGHT-side inline anchors, read-only acquisition, local correlation, explicit uncertainty. No AI model, backend, telemetry, or repository mutations.

Read [baseline status](docs/BASELINE-STATUS.md), [product draft](docs/PRD.md), [design](docs/TDD.md), [quality gates](docs/QUALITY-GATES.md), and [task queue](planning/TASKS.md).

This repository is not ready for public distribution. MIT license selected for original project material; support contact and public release approval remain open. No upstream code or raw live evidence included in this seed.

M0.4 proposes replacement [requirements](docs/REQUIREMENTS.md) and [acceptance suites](docs/ACCEPTANCE-TESTS.md); see [baseline status](docs/BASELINE-STATUS.md) for the explicit owner ratification gate. C01 CLI bootstrap is merged; inspect is not implemented. No installable alpha release exists.

Authentication contract amendment (ADR-020/021): the alpha will require a supported patched GitHub CLI with `--no-refresh` (feature floor v2.103.0; actual minimum/current native matrix pending). ReviewProof will not automatically refresh credentials or fall back to the old command; stale credentials may be rejected by GitHub. Five-second authentication context assumes responsive local OS/PATH; no hard wall-clock guarantee. Implementation and live verification remain pending.
