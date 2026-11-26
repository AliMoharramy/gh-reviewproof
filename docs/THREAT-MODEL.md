# Threat model — ReviewProof alpha

Scope: local CLI, user gh installation/credentials, GitHub.com public repositories, fixed outbound HTTPS, untrusted API payloads, stdout/stderr, build/release. No backend. Assets: token, repository metadata, output integrity, maintainer trust, release artifacts. Trust boundaries: user inputs -> CLI; gh subprocess -> token memory; network -> DTO; DTO/patch -> pure domain; report -> terminal/agent; source/CI -> published binary. GitHub and OS TLS trust assumed, malicious local machine out of scope. No claim of formal security audit.

| ID | Threat / STRIDE | Control | Verification |
|---|---|---|---|
| T01 | Token leakage (I) | No shell, argv or file token; captured bounded stdout; redact diagnostics; no redirects/proxy; memory only | fake gh + canary token absent from all outputs and files; redirect blocked |
| T02 | Host spoofing / SSRF (S/I) | Strict GitHub target; fixed API host, TLS, validated pagination; reject arbitrary URLs/redirects | malicious Link/userinfo/encoded host and redirects |
| T03 | Injection from comments/path (T/E) | No code execution or shell interpolation; comments excluded; escape controls/Markdown | malicious strings with escape sequences, bidi, HTML, code and prompt text |
| T04 | False evidence (T/R) | SHA pinned, blob identity, verified patch, null and reasons; no semantic claims | mismatch, repeated lines, force-push, 300 cap, left anchors |
| T05 | Resource exhaustion (D) | Deadline, count/size limits, bounded workers/retry, detect cursor loops, fuzz parser | oversized payload, malformed hunks, repeated cursor, cancellation |
| T06 | Private data access (I) | Public check before reading, recheck before output; no private support advertised; no telemetry | permission/visibility change and denied access fixtures |
| T07 | Overprivileged token / accidental writes (E/T) | Narrow typed client with GET and fixed query-only POST; no mutation capability; no scope escalation | inspect request log, reject unknown operation; review all routes |
| T08 | Supply-chain tampering (T/E) | Stdlib, patched Go, pinned actions, least privilege, protected tag, checksum, no PR secret | audit workflow, clean build and install verification |
| T09 | Ambiguous state / race (T/R) | Head recheck, no atomicity claim, clear evidence on inconsistency | head moves twice, missing second read, thread-only mutation scenario |
| T10 | Untrusted output consumed by agent (E) | Default excludes raw bodies/code; canonical links; machine schema explicitly unknown; document downstream trust boundary | fixtures with instruction-like metadata; no execution in pipeline |
| T11 | Local executable substitution (S/E) | Trusted gh path from environment, no cwd-derived script, reject .cmd/.bat; note malicious PATH is out of scope | fake binary path validation, Windows smoke |
| T12 | Insecure fixture/diagnostic retention (I) | Synthetic/minimal attributed public metadata, no credentials or dumps, no cross-run cache | inspect artifacts and test logs before publication |

Release blockers: credential exposure, arbitrary network destination, mutations, execution of untrusted content, false definitive structural evidence on unsupported input, unreported loss of records, unauthorized private repo access. Mitigate before release; no residual risk waiver by author alone. Residual: platform state races, diff alignment ambiguity, upstream outage, local environment compromise, API policy changes. Report limitations and support/security contact (owner must provide). Review using STRIDE and negative tests at M2; no independent review completed.
