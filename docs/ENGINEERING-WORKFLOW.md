# Engineering workflow

Owner: Founder / Product Owner / Maintainer (accountable, final decision). ChatGPT: Principal Engineer / Tech Lead (specification, architecture, review, recommendations). Codex: implementation engineer (assigned code/tests). CI: automated verification, not approval. No claim of independent human audit from AI review.

Use main as canonical baseline. One bounded task, short-lived branch, focused PR. Owner initializes main; agent works from a recorded commit. Read scope, verify prerequisites, test-first, implement, provide evidence, separate technical review, remediate in bounded scope, owner approves merge, then update backlog. Use squash merge when appropriate; no force-push, no automatic merge/release. Configure branch protection once main and CI exist; a solo maintainer must not set an impossible independent-review requirement. Require verified status checks when available; explicitly document unavailable controls.

A contract change needs a proposed ADR/change note, impacted tasks/tests and owner decision. Security findings create separate remediation tasks with explicit source paths. Never weaken tests or scope silently.

Early walking skeleton: after C19, execute a separately authorized live smoke before C20/C21; do not wait for full cohort. Offline work remains offline. No secrets in Codex environment initially; live smoke on owner's authorized local machine or explicitly approved environment. C21 still performs held-out validation after C20.
