# C22P-F01 bounded Windows evidence collector remediation

Recorded: 2026-12-13

## Scope and baseline

This change addresses only C22P-01: unbounded child-process and redirected-stream waits in the Windows evidence collector. It changes no Go production code, report schema, benchmark readiness rule, CI workflow, C21 evidence, or formal C22 requirement. The C22-P audit remains historical evidence.

PR #28, the reviewed C22-P audit documentation, is merged. Its reviewed head was 7fdc6f59c54edbec6d3ceea5b310d18a24103a7e. The verified post-merge main baseline is f3096f983bb1450f9d18e8d857f837db83dcdf01. The merge commit contains the approved documentation changes only, and post-merge CI run 49017580964 succeeded: https://github.com/AliMoharramy/gh-reviewproof/actions/runs/49017580964. The remediation checkout is isolated at that exact base; the original dirty workspace and historical evidence directories were preserved.

## Pre-fix reproductions

Two bounded synthetic native Windows reproductions ran against the unmodified collector. No live ReviewProof inspection or real credential was used.

- A synthetic direct child slept for 20 seconds. At the independent 10,079 ms watchdog, the collector was still alive, its manifest remained in running / capturing, and its evidence lock was held.
- A synthetic parent exited while a descendant retained the redirected stdout and stderr handles. At the independent 10,072 ms watchdog, the collector was still alive, the manifest remained in running / capturing, and the evidence lock was held.

In both reproductions, terminating the stalled collector and performing PID- and executable-verified synthetic child cleanup released the lock. The reproductions were stopped at the watchdog; no synthetic process was left running. These observations match the unbounded WaitForExit / WaitAll paths in the pre-fix source.

## Lifecycle policy and evidence semantics

The collector now defaults to a 90,000 ms capture deadline, a 5,000 ms direct-child termination grace, and a 5,000 ms post-exit stream-drain budget. Validated test parameters can shorten each budget but cannot raise it above its default. One monotonic Stopwatch carries elapsed time across process waiting, termination, draining, and exception cleanup; each wait uses the remaining budget.

On deadline, output-limit termination, or pump failure, the collector attempts to terminate only the direct child and waits through the remaining termination grace. It records an operating-system exit code only after observing process exit. If the child is still running, the manifest records process_status: running with a null exit code; if process state is unreadable, it records unknown. A natural direct-child exit and its actual exit code are preserved even when an inherited handle prevents complete stream drain.

The stdout and stderr pumps serialize writes against abandonment. On drain timeout or failure, the collector marks pumps abandoned, closes its evidence-file writers and owned pipe readers, then snapshots output lengths. A pump cannot write after finalization begins. A stream-complete flag is set only after EOF and a successful flush. Incomplete attempts return nonzero and keep collection_status as interrupted or output_limit; incomplete files or process-exit metadata cannot establish complete.

A partially captured stdout can be finalized as stdout.bin to preserve the existing recovery contract. It remains untrusted capture material and is never admitted as a verified product report. Raw stderr is sanitized and removed only after the writer is stopped. If cleanup cannot safely complete, raw stderr remains restricted, untrusted recovery material. Recovery retains the existing legacy/V2 rules and process-identity checks, cannot resume pumps from an interrupted run, and does not turn an incomplete attempt complete merely because files or exit metadata exist. The evidence lock is released in finally whenever the operating system permits.

The collector terminates the direct child only. It does not contain arbitrary descendants. A descendant can outlive the collector independently; if it retains an inherited pipe, the collector abandons that stream and records an incomplete capture. Windows scheduling, process termination, handle closure, and filesystem operations can exceed requested intervals when the OS or storage stack is unresponsive. These are operational bounds, not hard real-time guarantees or universal descendant containment.

## Native Windows verification

The final native offline suite passed on Windows PowerShell 5.1. It used synthetic Go executables and an independent 10-minute PowerShell watchdog. Synthetic descendants self-terminate within 8 seconds; the suite also verifies their exact executable path and performs PID-checked cleanup.

With test-only overrides of 350 ms capture, 500 ms termination grace, and 350 ms drain, three direct-child deadline runs took 2,997 ms, 1,853 ms, and 1,883 ms end to end. All returned nonzero with collection_status interrupted, process_status terminated_by_collector_failure, an observed process exit code of -1, no collection completion timestamp, finalized stdout, sanitized stderr, accurate complete-stream flags, and a released evidence lock. These wall-clock values include PowerShell subprocess startup and are test observations, not timing guarantees.

With a 5,000 ms capture deadline, 500 ms termination grace, and 300 ms post-exit drain budget, the inherited stdout case took 2,048 ms and the inherited stderr case took 1,990 ms end to end. The direct parent exited with its actual code 0, but each manifest stayed interrupted and incomplete: the stream held by the descendant was marked incomplete, while the other stream was marked complete. Each descendant was confirmed running at the assertion point, then explicitly cleaned up; both cleanup observations were true. Sanitized stderr contained no synthetic credential canary, and both locks were available.

The suite also passed ordinary capture with product exit-code preservation (synthetic exit code 7), output-limit termination, repeated timeout recovery, finalization-exception cleanup, active/missing/reused/inaccessible-process recovery, and legacy/V2 recovery cases. The exception case retained raw stderr as restricted recovery material when manifest finalization was forced to fail, released the lock, then recovery sanitized and removed the raw file while preserving unknown / interrupted state. No deterministic pump I/O failure injection was available in this harness; the bounded pump-failure path is implemented, while exception cleanup is covered through the deterministic finalization failure.

The test calls the Windows capture validator on each new incomplete manifest. The validator rejected them with timestamp_invalid because the incomplete collection has no completion timestamp; it did not emit report bytes. This is fail-closed. The local Python environment could not run the full benchmark/schema tests to confirm their timeout-specific diagnostic: Python 3.12.3 was installed rather than the CI pin 3.12.14, and jsonschema was missing. No dependency was installed or fetched.

## Commands and outcomes

Run from the isolated checkout at the base SHA above.

- powershell.exe -NoProfile -ExecutionPolicy Bypass -File internal/cli/test-evidence-collection-offline.ps1 -SourceRoot (Get-Location).Path - passed; all native offline lifecycle, recovery, cleanup, and compatibility checks completed.
- PowerShell parser checks for internal/cli/collect-inspection-evidence.ps1 and internal/cli/test-evidence-collection-offline.ps1 - passed.
- python.exe -B validation/check_gofmt.py - passed for all 119 tracked Go files.
- go test ./... - passed.
- go vet ./... - passed.
- go test -race ./... - passed.
- go build ./... - exit 0; Go printed a stat-cache rename warning: The device object parameter is either not a valid device object or is not attached to the volume specified by the file name.
- git diff --check - passed.
- python.exe -B -m unittest -v validation.test_benchmark_analysis - blocked by missing jsonschema (32 errors and 3 failures across 37 tests).
- python.exe -B validation/validate_schema_fixtures.py - blocked by ModuleNotFoundError: No module named 'jsonschema'.

The pinned Python validation environment and Linux-hosted CI are required to complete the Python compatibility checks. The draft PR's hosted checks must be reviewed independently.

## Changed paths

- internal/cli/collect-inspection-evidence.ps1 - bounded monotonic lifecycle, synchronized pump abandonment, truthful incomplete-state recording, and cleanup.
- internal/cli/test-evidence-collection-offline.ps1 - watchdog-protected synthetic deadline, inherited-handle, cleanup, recovery, and validator regressions.
- validation/README.md - corrected the job-object statement and documented the Windows lifecycle, failure behavior, recovery, and platform assumptions.
- docs/C22P-F01-remediation.md - this remediation record.
