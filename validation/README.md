# Linux evidence runner

`collect_inspection_evidence.py` captures one ReviewProof CLI invocation on Linux. It uses only Python's standard library. The runner is acceptance tooling; it does not change ReviewProof's production behavior and it does not acquire GitHub evidence itself.

## Evidence and compatibility

The runner preserves the Windows collector's key evidence guarantees:

- The source HEAD and executable SHA-256 are recorded before launch.
- The exact, allowlisted ReviewProof argument vector is recorded.
- Collection and process start and finish times use UTC timestamps.
- Stdout and stderr are captured independently with default limits of 8 MiB and 32 KiB.
- Captured lengths, completion flags, SHA-256 hashes, process status, and the actual process exit code are recorded separately from the collector exit code.
- Stderr is filtered through the Windows collector's strict diagnostic allowlist. Unknown lines are omitted. Raw stderr is removed after successful sanitization.
- The manifest is written atomically. Evidence directories are created exclusively, outside the source checkout, with mode `0700`; evidence files use mode `0600`.
- An output limit, timeout, signal, unknown process exit, failed stream, or integrity check cannot produce `collection_status: complete`.

The manifest format is `reviewproof-linux-evidence-1` and sets `v2_compatible` to `false`. Its field semantics follow the Windows V2 collector, with Linux-specific additions for exact arguments, collector status, termination reason, timeout, and POSIX process results. The Windows reader rejects additional manifest properties, and Linux process-group cleanup differs from Windows job-object behavior. Treat this as equivalent bounded evidence capture for review, not as a V2-compatible manifest or an interrupted-process recovery implementation.

Files in a completed evidence directory:

| File | Contents |
| --- | --- |
| `manifest.json` | Atomic capture metadata and hashes |
| `stdout.bin` | Exact bounded stdout bytes; treat reports as untrusted evidence |
| `stderr.txt` | Allowlisted diagnostics only |

Before sanitizing stderr, the runner verifies that `stderr.raw.partial` is a private regular file whose byte count and hash match the captured stream. If that check fails, the manifest is incomplete; safely retained bytes may be sanitized, while the raw file is kept for inspection. The runner removes the raw file only after successful verification and sanitization. Do not share an incomplete evidence directory. A captured report is not itself accepted until it passes the separate report, schema, and independent-evidence checks.

## Safety and interruption

Every launch requires `--authorize-execution`. This is an explicit per-invocation gate; the runner never retries automatically. Give each invocation a fresh evidence path. An existing path, a path inside the checkout, a path containing traversal, or any symlink component is rejected. A nonblocking selector drains both output streams without reader threads. If a pipe remains open 0.5 seconds after the direct child exits, the capture is marked incomplete; timeout and interruption cleanup use bounded termination and drain periods. The runner starts the child in a new POSIX session and sends termination to the child process group on timeout, output-limit violation, or interruption. It escalates from `SIGTERM` to `SIGKILL` after a bounded grace period. A process that deliberately escapes its process group is outside this runner's containment boundary; any incomplete stream still fails closed.

On timeout, interruption, output truncation, or uncertain capture, preserve the generated directory for inspection and do not start a replacement live invocation without explicit authorization. A retry must use a new evidence directory and a new explicit command.

Arguments are limited to the public ReviewProof syntax `inspect TARGET [--format terminal|json|markdown] [--unresolved]`. This prevents credentials, arbitrary upstream errors, or private input strings from being copied into the manifest. The child inherits its environment so ReviewProof can use existing `gh` authentication. The runner does not print environment values, query a token, log in, refresh authentication, or request scopes.

## Offline tests

Run the synthetic child-process suite without GitHub acquisition:

```bash
python3 -B -m unittest -v validation.test_collect_inspection_evidence
```

The suite covers process exits 0, 1, 2, and 3; empty and nonempty output; output limits; timeout and interruption cleanup; manifest/file hashes; symlink and collision rejection; the diagnostic allowlist and credential canaries; and incomplete or unknown captures.

## Subsequent Linux AT-10a invocation

First verify the selected checkout is the approved source revision and that the required offline gates and GitHub-authentication/network preflight have passed. The runner command below performs only the first JSON invocation for `cli/cli#15100`; later cohort invocations must follow the acceptance limits and each needs its own fresh evidence directory and explicit authorization.

From the repository root:

```bash
set -euo pipefail
export PATH="/workspace/.gh-reviewproof-tools/go1.26.12/bin:$PATH"
export GOTOOLCHAIN=local
build_dir="$(mktemp -d /tmp/reviewproof-bin.XXXXXX)"
evidence_dir="/tmp/reviewproof-at10a-$(date -u +%Y%m%dT%H%M%SZ)-$$-$RANDOM"
go build -o "$build_dir/gh-reviewproof" .
python3 validation/collect_inspection_evidence.py \
  --source-root "$PWD" \
  --executable "$build_dir/gh-reviewproof" \
  --evidence-dir "$evidence_dir" \
  --authorize-execution \
  --timeout-seconds 600 \
  -- inspect https://github.com/cli/cli/pull/15100 --format json
```

The evidence path must not exist before launch. The runner's exit code reports capture status; the executable's exit code is in `manifest.json`. Accept process exit 0 or 3 only after checking that capture is complete and the report passes all required local and independent acceptance gates. Do not retry a failed or interrupted invocation automatically.
