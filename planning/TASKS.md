# Task queue

All tasks require explicit assignment. M0.4 replacement requirements must be explicitly ratified and merged before feature work. C01 accepted: PR #2 / CI run 45870574378. C02 remains blocked pending ratification; other tasks remain blocked. Status is planning state except C01, which has recorded review evidence.

| ID | Title | Dependencies | Status |
|---|---|---|---|
| [C01](tasks/C01.md) | Go module and offline CLI shell | M0.1 approval merged + environment verification | accepted_merged |
| [C02](tasks/C02.md) | Strict PR target and option parser | C01 + ratified M0.4 + explicit assignment | blocked_pending_m04_ratification |
| [C03](tasks/C03.md) | Domain identities and nullable observations | C02 | blocked |
| [C04](tasks/C04.md) | Report DTO and invariant foundation | C03 | blocked |
| [C05](tasks/C05.md) | Safe GitHub CLI auth adapter / C05-R | C01 + merged ADR-020/021 + explicit assignment | remediation_pending_contract_merge_and_assignment |
| [C06](tasks/C06.md) | Bounded HTTP transport | C05 | blocked |
| [C07](tasks/C07.md) | Public repo and PR identity | C03;C06 | blocked |
| [C08](tasks/C08.md) | REST review comments pagination | C07 | blocked |
| [C09](tasks/C09.md) | GraphQL thread and nested comment pagination | C08 | blocked |
| [C10](tasks/C10.md) | Identity join and platform observations | C09 | blocked |
| [C11](tasks/C11.md) | Compare relationship and list coverage | C07 | blocked |
| [C12](tasks/C12.md) | Immutable file identity and blobs | C11 | blocked |
| [C13](tasks/C13.md) | Strict unified patch parser | C03 | blocked |
| [C14](tasks/C14.md) | Patch replay verifier | C13 | blocked |
| [C15](tasks/C15.md) | Pure correlation engine | C12;C14 | blocked |
| [C16](tasks/C16.md) | Inspect orchestration and cache | C04;C10;C15 | blocked |
| [C17](tasks/C17.md) | Head recheck and retry | C16 | blocked |
| [C18](tasks/C18.md) | JSON renderer and unresolved filter | C17 | blocked |
| [C19](tasks/C19.md) | Terminal and Markdown renderers | C18 | blocked |
| [C20](tasks/C20.md) | Offline regression and CI matrix | C19 | blocked |
| [C21](tasks/C21.md) | Live CLI smoke and held-out benchmark | C20 | blocked |
| [C22](tasks/C22.md) | Independent security and install checks | C21 | blocked |
| [C23](tasks/C23.md) | Release readiness and public docs | C22 | blocked |
| [C24](tasks/C24.md) | Owner publication and registration handoff | C23 | blocked |
