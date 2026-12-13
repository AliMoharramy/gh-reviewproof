# C22-PS-R2 — Hosted Exact-Version Advisory Verification

- **Disposition:** C22_PS_R2_EVIDENCE_PENDING
- **Approved base:** 7eece7ddae9d41f201a70bf109dd3541d513e64b
- **Scope:** One credential-free hosted diagnostic. This note will be completed from the single authorized run; it does not claim advisory clearance, private reporting acceptance, or release approval.

The diagnostic is restricted to the same-repository branch audit/34-hosted-advisory-diagnostic, installs the unchanged validation/requirements-ci.txt pins into a fresh Python 3.12.16 virtual environment, and queries OSV, the GitHub Advisory Database (reviewed and unreviewed), and exact-version PyPI release metadata. It emits only sanitized package-level evidence. The workflow excludes documentation paths so that this post-run evidence update does not trigger a second diagnostic execution.

Private reporting remains owner-controlled under issue #37. Artifact integrity remains separate under issue #55. Issue #34 stays open.
