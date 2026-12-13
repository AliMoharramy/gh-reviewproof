# C22P-F01 bounded Windows evidence collector remediation

Recorded: 2026-12-13

## Scope and baseline

This remediation addresses C22P-01's unbounded child-process and redirected-stream waits and the C22P-F01-R1-01 lifecycle-failure promotion finding. It changes no Go production code, public report schema, benchmark thresholds, acceptance gates, CI workflow, C21 evidence, or formal C22 requirement. The C22-P audit remains historical evidence.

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

## R1 lifecycle-failure correction

The R1 review found that `Complete-EvidenceDirectory` could promote `collection_status: interrupted` after a collector-declared late exit or drain failure. The same state could be promoted by later recovery once a running child exited. The approved narrow contract amendment adds optional boolean `collector_lifecycle_failed` to the Windows V2 evidence manifest and updates the Windows V2 benchmark validator. It does not change the public ReviewProof report schema.

New V2 manifests publish the marker as false. When the collector declares a lifecycle failure—late natural exit, pump failure, unreadable process state, child still running after the termination grace, or incomplete drain—it sets and publishes the marker before finalization. Stream abandonment, exception cleanup, and finalization preserve it. Finalization may still produce sanitized files and record complete stream flags and the observed process exit code, but the collection remains interrupted with a null collection completion timestamp. Recovery and repeated recovery may update factual process status or exit code; they never clear a true marker or promote the collection.

The collector and benchmark validator accept historical V2 manifests without the property, preserving the previous shape and completion rules. This keeps valid interrupted-finalization recovery working, including `stdout-finalized-recovery`. Markerless historical evidence that had already been misclassified as complete cannot be distinguished retroactively. A current V2 manifest with the marker must contain a boolean; the benchmark validator returns the exact failure code `collector_lifecycle_failed` for true before reading stdout. Marker false and markerless complete fixtures both remain admissible. Older strict readers may reject the additive field; both readers changed in this remediation accept both shapes.

The drain wait now checks its monotonic deadline before accepting completed pump tasks. The deadline boundary therefore fails closed even when stream completion is observed at or after the budget. It does not rewrite the observed stream flags or process exit code to force rejection.

## R0 native Windows verification (prior implementation)

The final native offline suite passed on Windows PowerShell 5.1. It used synthetic Go executables and an independent 10-minute PowerShell watchdog. Synthetic descendants self-terminate within 8 seconds; the suite also verifies their exact executable path and performs PID-checked cleanup.

With test-only overrides of 350 ms capture, 500 ms termination grace, and 350 ms drain, three direct-child deadline runs took 2,997 ms, 1,853 ms, and 1,883 ms end to end. All returned nonzero with collection_status interrupted, process_status terminated_by_collector_failure, an observed process exit code of -1, no collection completion timestamp, finalized stdout, sanitized stderr, accurate complete-stream flags, and a released evidence lock. These wall-clock values include PowerShell subprocess startup and are test observations, not timing guarantees.

With a 5,000 ms capture deadline, 500 ms termination grace, and 300 ms post-exit drain budget, the inherited stdout case took 2,048 ms and the inherited stderr case took 1,990 ms end to end. The direct parent exited with its actual code 0, but each manifest stayed interrupted and incomplete: the stream held by the descendant was marked incomplete, while the other stream was marked complete. Each descendant was confirmed running at the assertion point, then explicitly cleaned up; both cleanup observations were true. Sanitized stderr contained no synthetic credential canary, and both locks were available.

The suite also passed ordinary capture with product exit-code preservation (synthetic exit code 7), output-limit termination, repeated timeout recovery, finalization-exception cleanup, active/missing/reused/inaccessible-process recovery, and legacy/V2 recovery cases. The exception case retained raw stderr as restricted recovery material when manifest finalization was forced to fail, released the lock, then recovery sanitized and removed the raw file while preserving unknown / interrupted state. No deterministic pump I/O failure injection was available in this harness; the bounded pump-failure path is implemented, while exception cleanup is covered through the deterministic finalization failure.

R0's validator assertions rejected incomplete manifests with `timestamp_invalid` because those fixtures had no collection completion timestamp. That established rejection for those fixtures, but did not prove the R1 lifecycle-specific invariant. R1 replaces those assertions with a state-complete marker fixture and requires the precise `collector_lifecycle_failed` reason. R0 used Python 3.12.3 without `jsonschema`; no dependency was installed during that earlier run.

## R1 native Windows verification

The R1 offline suite passed on Windows PowerShell 5.1.26100.10248 with Go 1.26.0 and an independent 10-minute PowerShell watchdog. It ran the current and historical V2 validator cases, malformed-marker rejection, lifecycle-failed completed-process recovery and repeated recovery, complete streams despite lifecycle failure, the after-drain-deadline inherited-pipe case, a child surviving the first recovery wait and exiting during the second wait, and the unchanged output-limit, inherited-handle, exception-cleanup, and valid interrupted-finalization cases. All synthetic descendants were bounded and cleaned up.

The deterministic native suite models a completed natural child exit observed after the capture deadline with both streams complete, and separately models fully file-finalized streams at the drain-deadline boundary. The controlled inherited-pipe case closed its stream after the 300 ms drain budget. The late child was still running after a 100 ms recovery wait; the next recovery observed its actual exit code 0 during a 6,000 ms wait, retained `collector_lifecycle_failed: true`, and left collection interrupted. These state-transition cases avoid a sleep-only race, but the completed-process fixture is not a direct wall-clock reproduction of a natural exit observed just after the capture deadline. That timing reproduction remains outstanding.

On the passing run, three direct-child deadline cases took 2,813 ms, 2,941 ms, and 3,192 ms end to end; each retained `collector_lifecycle_failed: true`, returned nonzero, and recorded observed exit code -1 after collector termination. Inherited stdout and stderr drain cases took 2,961 ms and 2,973 ms end to end; their synthetic descendants were each confirmed and cleaned up. The full suite printed a Go stat-cache rename warning (`The device object parameter is either not a valid device object or is not attached to the volume specified by the file name.`) during its offline Go build, but all checks completed and the script exited 0.

The pinned validation dependencies were installed into a temporary isolated venv from `https://pypi.org/simple`, using only `validation/requirements-ci.txt`. Python 3.12.3 is installed locally; CI pins Python 3.12.14, so this patch-level difference remains. Installed packages were attrs 26.1.0, jsonschema 4.26.0, jsonschema-specifications 2025.9.1, referencing 0.37.0, rpds-py 2026.6.3, rfc3339-validator 0.1.4, rfc3987 1.3.8, six 1.17.0, and typing-extensions 4.15.0. `pip check` reported `No broken requirements found.`

The pinned schema fixture validator passed. A pinned-environment synthetic Windows V2 validator smoke admitted both marker-false current V2 and markerless historical V2, rejected a true marker with exact reason `collector_lifecycle_failed` and no stdout, and rejected a non-boolean marker with `manifest_type_invalid`. The full `unittest discover` command was attempted on Windows and did not pass: 57 tests ran with 31 failures and 20 errors. Observed blockers included POSIX/Linux evidence-runner behavior and private-mode expectations on Windows, symlink creation failing with WinError 1314, benchmark fixtures reported as `evidence_file_invalid`, and `check_gofmt` subprocesses unable to list tracked Go files. Treat this as a Windows platform limitation of that mixed validation suite; the direct V2 benchmark-validator checks and schema fixture check passed. Hosted Linux CI remains necessary for the complete validation suite.

## Commands and outcomes

Run the R1 commands from the isolated checkout at the base SHA above.

- `powershell.exe -NoProfile -ExecutionPolicy Bypass -File internal/cli/test-evidence-collection-offline.ps1 -SourceRoot (Get-Location).Path` - passed; exit 0 under the 10-minute watchdog. The Go stat-cache warning is recorded above.
- `powershell.exe -NoProfile -Command "$e=$null; foreach($p in @('internal/cli/collect-inspection-evidence.ps1','internal/cli/test-evidence-collection-offline.ps1')){[void][System.Management.Automation.Language.Parser]::ParseFile((Resolve-Path $p),[ref]$null,[ref]$e)}; if($e.Count){$e;exit 1}; 'PowerShell parser checks passed'"` - passed.
- `.\.tmp-c22p-f01-r1-venv\Scripts\python.exe -B -c "import ast, pathlib; ast.parse(pathlib.Path('validation/benchmark_analysis.py').read_text(encoding='utf-8')); print('Python AST parse passed')"` - passed.
- `.\.tmp-c22p-f01-r1-venv\Scripts\python.exe -m pip check` - passed; `No broken requirements found.`
- `.\.tmp-c22p-f01-r1-venv\Scripts\python.exe -B validation/validate_schema_fixtures.py` - passed.
- `.\.tmp-c22p-f01-r1-venv\Scripts\python.exe -B -m unittest discover -v -s validation -p 'test_*.py'` - failed on Windows: 57 tests, 31 failures and 20 errors; the observed platform-limited failure classes are described above.
- Pinned-venv direct `_validate_windows_capture` smoke with a synthetic Windows V2 fixture - passed for marker-false current V2, markerless historical V2, exact `collector_lifecycle_failed` rejection with no stdout, and `manifest_type_invalid` for a non-boolean marker.
- `git diff --check` - passed; a separate trailing-whitespace scan of all five changed text files also passed.

The earlier R0 verification recorded passing `python.exe -B validation/check_gofmt.py`, `go test ./...`, `go vet ./...`, `go test -race ./...`, and `go build ./...` at its implementation point. They were not rerun for R1 because R1 changes no Go files. The native R1 suite itself rebuilt the Go CLI and synthetic binaries successfully, with the warning noted above.

Local verification is complete within the native Windows platform limits recorded above. The draft PR's hosted Linux checks must still be reviewed independently.

## Changed paths

- internal/cli/collect-inspection-evidence.ps1 - bounded monotonic lifecycle, synchronized pump abandonment, truthful incomplete-state recording, and cleanup.
- internal/cli/test-evidence-collection-offline.ps1 - watchdog-protected synthetic deadline, inherited-handle, cleanup, recovery, lifecycle-marker, and validator regressions.
- validation/README.md - corrected the job-object statement and documented the Windows lifecycle, failure behavior, recovery, and platform assumptions.
- validation/benchmark_analysis.py - narrow amended V2 reader: preserves markerless history and gives marked lifecycle failures their specific rejection code.
- docs/C22P-F01-remediation.md - this remediation record.
