# ReviewProof

Deterministic, traceable structural evidence for GitHub pull request reviews and coding agents.

**Status:** M0.1 proposed engineering baseline. No installable implementation or release exists. Structural evidence does not establish that a review comment is fixed, that a thread should be resolved, or that a PR is safe to merge.

Planned interface: `gh reviewproof inspect owner/repo#123 --format json`. Alpha scope: public GitHub.com PRs, supported RIGHT-side inline anchors, read-only acquisition, local correlation, explicit uncertainty. No AI model, backend, telemetry, or repository mutations.

Read [baseline status](docs/BASELINE-STATUS.md), [product draft](docs/PRD.md), [design](docs/TDD.md), [quality gates](docs/QUALITY-GATES.md), and [task queue](planning/TASKS.md).

This repository is not ready for public distribution. License and security contact remain owner decisions. No upstream code or raw live evidence included in this seed.
