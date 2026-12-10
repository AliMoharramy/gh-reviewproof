from __future__ import annotations

import hashlib
import json
import os
import pathlib
import signal
import stat
import subprocess
import sys
import tempfile
import threading
import time
import textwrap
import unittest
from unittest import mock

from validation import collect_inspection_evidence as runner


REPO = pathlib.Path(__file__).resolve().parents[1]
SCRIPT = REPO / "validation" / "collect_inspection_evidence.py"
ARGS = ["inspect", "https://github.com/owner/repo/pull/17", "--format", "json"]


def make_child(directory: pathlib.Path, body: str, name: str = "synthetic-child") -> pathlib.Path:
    path = directory / name
    path.write_text(f"#!{sys.executable}\n{textwrap.dedent(body)}\n", encoding="utf-8")
    path.chmod(0o700)
    return path


def runner_command(
    executable: pathlib.Path,
    evidence: pathlib.Path,
    *,
    source: pathlib.Path = REPO,
    authorize: bool = True,
    timeout: float = 5.0,
    stdout_limit: int = runner.MAX_STDOUT_BYTES,
    stderr_limit: int = runner.MAX_STDERR_BYTES,
    arguments: list[str] | None = None,
) -> list[str]:
    command = [
        sys.executable,
        str(SCRIPT),
        "--source-root",
        str(source),
        "--executable",
        str(executable),
        "--evidence-dir",
        str(evidence),
        "--timeout-seconds",
        str(timeout),
        "--max-stdout-bytes",
        str(stdout_limit),
        "--max-stderr-bytes",
        str(stderr_limit),
        "--kill-grace-seconds",
        "0.05",
    ]
    if authorize:
        command.append("--authorize-execution")
    command.append("--")
    command.extend(ARGS if arguments is None else arguments)
    return command


def run_runner(*args: object, **kwargs: object) -> subprocess.CompletedProcess[bytes]:
    return subprocess.run(
        runner_command(*args, **kwargs),  # type: ignore[arg-type]
        stdin=subprocess.DEVNULL,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        timeout=15,
        check=False,
    )


def read_manifest(evidence: pathlib.Path) -> dict[str, object]:
    with (evidence / runner.MANIFEST_NAME).open("r", encoding="utf-8") as stream:
        return json.load(stream)


def wait_until(predicate: object, seconds: float = 5.0) -> bool:
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        if callable(predicate) and predicate():
            return True
        time.sleep(0.02)
    return bool(callable(predicate) and predicate())


def pid_is_gone(pid: int, seconds: float = 2.0) -> bool:
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        try:
            os.kill(pid, 0)
        except ProcessLookupError:
            return True
        except PermissionError:
            return False
        try:
            stat_line = pathlib.Path(f"/proc/{pid}/stat").read_text(encoding="ascii")
            if stat_line.rsplit(") ", 1)[1].startswith("Z"):
                return True
        except (FileNotFoundError, IndexError, OSError):
            return True
        time.sleep(0.02)
    return False


def kill_pid(pid: int) -> None:
    try:
        os.kill(pid, signal.SIGKILL)
    except ProcessLookupError:
        pass


class EvidenceRunnerTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temp = tempfile.TemporaryDirectory(prefix="reviewproof-runner-test-")
        self.root = pathlib.Path(self.temp.name)

    def tearDown(self) -> None:
        self.temp.cleanup()

    def evidence(self, name: str = "evidence") -> pathlib.Path:
        return self.root / name

    def test_allowed_process_exit_codes_are_separate_from_collector_status(self) -> None:
        for code in (0, 3, 1, 2):
            with self.subTest(process_exit_code=code):
                child = make_child(self.root, f"raise SystemExit({code})", f"child-{code}")
                output = run_runner(child, self.evidence(f"evidence-{code}"))
                manifest = read_manifest(self.evidence(f"evidence-{code}"))
                self.assertEqual(output.returncode, 0)
                self.assertEqual(manifest["process_exit_code"], code)
                self.assertEqual(manifest["process_status"], "completed")
                self.assertEqual(manifest["collection_status"], "complete")
                self.assertEqual(manifest["collector_exit_code"], 0)

    def test_empty_and_nonempty_outputs_hash_exactly(self) -> None:
        empty = make_child(self.root, "raise SystemExit(0)", "empty-child")
        empty_dir = self.evidence("empty-evidence")
        empty_result = run_runner(empty, empty_dir)
        empty_manifest = read_manifest(empty_dir)
        self.assertEqual(empty_result.returncode, 0)
        self.assertEqual((empty_dir / runner.STDOUT_FINAL).read_bytes(), b"")
        self.assertEqual(empty_manifest["stdout_bytes"], 0)
        self.assertEqual(empty_manifest["stdout_sha256"], hashlib.sha256(b"").hexdigest())
        self.assertEqual(empty_manifest["stderr_sha256"], hashlib.sha256(b"").hexdigest())

        args_payload = json.dumps(ARGS, separators=(",", ":"))
        nonempty = make_child(
            self.root,
            "import json,sys; sys.stdout.write(json.dumps(sys.argv[1:], separators=(',', ':')))",
            "nonempty-child",
        )
        nonempty_dir = self.evidence("nonempty-evidence")
        result = run_runner(nonempty, nonempty_dir)
        manifest = read_manifest(nonempty_dir)
        expected = args_payload.encode("utf-8")
        self.assertEqual(result.returncode, 0)
        self.assertEqual((nonempty_dir / runner.STDOUT_FINAL).read_bytes(), expected)
        self.assertEqual(manifest["arguments"], ARGS)
        self.assertEqual(manifest["stdout_bytes"], len(expected))
        self.assertEqual(manifest["stdout_sha256"], hashlib.sha256(expected).hexdigest())

    def test_manifest_is_private_atomic_and_matches_output_files(self) -> None:
        child = make_child(
            self.root,
            "import sys; sys.stdout.buffer.write(b'report\\n'); "
            "sys.stderr.write('inspection setup failed\\n')",
        )
        evidence = self.evidence()
        result = run_runner(child, evidence)
        manifest = read_manifest(evidence)
        self.assertEqual(result.returncode, 0)
        self.assertEqual(manifest["format"], "reviewproof-linux-evidence-1")
        self.assertFalse(manifest["v2_compatible"])
        expected_source_sha = subprocess.check_output(
            ["git", "-C", str(REPO), "rev-parse", "HEAD"], text=True
        ).strip()
        self.assertEqual(manifest["source_sha"], expected_source_sha)
        self.assertEqual(manifest["executable_sha256"], hashlib.sha256(child.read_bytes()).hexdigest())
        self.assertEqual(manifest["arguments"], ARGS)
        self.assertEqual(manifest["stdout_bytes"], (evidence / runner.STDOUT_FINAL).stat().st_size)
        self.assertEqual(manifest["stderr_bytes"], (evidence / runner.STDERR_FINAL).stat().st_size)
        self.assertEqual(manifest["stdout_sha256"], runner.sha256_file(evidence / runner.STDOUT_FINAL))
        self.assertEqual(manifest["stderr_sha256"], runner.sha256_file(evidence / runner.STDERR_FINAL))
        self.assertTrue(manifest["stdout_stream_complete"])
        self.assertTrue(manifest["stderr_stream_complete"])
        self.assertTrue(manifest["stderr_sanitized"])
        self.assertTrue(manifest["stderr_raw_removed"])
        self.assertEqual((evidence / runner.STDERR_FINAL).read_text(encoding="utf-8"), "inspection setup failed\n")
        self.assertFalse((evidence / runner.STDERR_RAW).exists())
        self.assertFalse(list(evidence.glob(".manifest-*")))
        self.assertEqual(stat.S_IMODE((evidence / runner.MANIFEST_NAME).stat().st_mode), 0o600)
        self.assertIsNotNone(manifest["collection_started_at_utc"])
        self.assertIsNotNone(manifest["collection_completed_at_utc"])
        self.assertIsNotNone(manifest["capture_finished_at_utc"])
        self.assertTrue(runner.validate_completed_capture(evidence, manifest))
        (evidence / runner.STDOUT_FINAL).write_bytes(b"tampered")
        self.assertFalse(runner.validate_completed_capture(evidence, manifest))

    def test_stdout_and_stderr_output_limits_fail_closed(self) -> None:
        for stream_name, script_body, field in (
            (
                "stdout",
                "import sys,time; sys.stdout.buffer.write(b'x'*8192); sys.stdout.flush(); time.sleep(10)",
                "stdout_limit_exceeded",
            ),
            (
                "stderr",
                "import sys,time; sys.stderr.buffer.write(b'x'*8192); sys.stderr.flush(); time.sleep(10)",
                "stderr_limit_exceeded",
            ),
        ):
            with self.subTest(stream=stream_name):
                child = make_child(self.root, script_body, f"limit-{stream_name}")
                evidence = self.evidence(f"limit-{stream_name}-evidence")
                result = run_runner(child, evidence, stdout_limit=1024, stderr_limit=1024)
                manifest = read_manifest(evidence)
                self.assertEqual(result.returncode, 2)
                self.assertEqual(manifest["collection_status"], "output_limit")
                self.assertTrue(manifest[field])
                self.assertLessEqual((evidence / runner.STDOUT_FINAL).stat().st_size, 1024)
                self.assertLessEqual((evidence / runner.STDERR_FINAL).stat().st_size, 1024)
                self.assertIsNone(manifest["collection_completed_at_utc"])

    def test_timeout_cleans_up_child_process_group(self) -> None:
        child_pid_path = self.root / "grandchild.pid"
        child = make_child(
            self.root,
            "import pathlib,subprocess,sys,time; "
            "p=subprocess.Popen([sys.executable,'-c','import time; time.sleep(30)']); "
            f"pathlib.Path({str(child_pid_path)!r}).write_text(str(p.pid)); time.sleep(30)",
            "timeout-child",
        )
        evidence = self.evidence()
        started = time.monotonic()
        result = run_runner(child, evidence, timeout=0.35)
        elapsed = time.monotonic() - started
        manifest = read_manifest(evidence)
        self.assertLess(elapsed, 2.0, f"timeout cleanup took {elapsed:.3f}s")
        self.assertEqual(result.returncode, 1)
        self.assertEqual(manifest["collection_status"], "interrupted")
        self.assertEqual(manifest["termination_reason"], "timeout")
        self.assertIsNone(manifest["collection_completed_at_utc"])
        self.assertTrue(child_pid_path.exists())
        child_pid = int(child_pid_path.read_text(encoding="ascii"))
        self.assertTrue(pid_is_gone(child_pid), "timed-out descendant remained alive")

    def test_interrupted_capture_is_preserved_and_never_complete(self) -> None:
        child = make_child(self.root, "import time; time.sleep(30)", "interrupt-child")
        evidence = self.evidence()
        command = runner_command(child, evidence, timeout=30)
        process = subprocess.Popen(
            command,
            stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
        )
        try:
            manifest_path = evidence / runner.MANIFEST_NAME
            ready = wait_until(
                lambda: manifest_path.exists()
                and read_manifest(evidence).get("process_status") == "running",
                5.0,
            )
            self.assertTrue(ready, "runner did not reach running state")
            process.send_signal(signal.SIGINT)
            stdout, stderr = process.communicate(timeout=10)
            manifest = read_manifest(evidence)
            self.assertEqual(process.returncode, 1, (stdout, stderr))
            self.assertEqual(manifest["collection_status"], "interrupted")
            self.assertEqual(manifest["termination_reason"], "interrupted")
            self.assertEqual(manifest["process_status"], "terminated_by_interruption")
            self.assertIsNone(manifest["collection_completed_at_utc"])
            self.assertIsNotNone(manifest["capture_finished_at_utc"])
            self.assertTrue(manifest["stdout_finalized"])
            self.assertTrue(manifest["stderr_sanitized"])
            self.assertTrue(pid_is_gone(int(manifest["process_id"])))
        finally:
            if process.poll() is None:
                process.kill()
                process.wait(timeout=3)

    def test_unknown_exit_and_incomplete_stream_are_never_complete(self) -> None:
        child = make_child(self.root, "raise SystemExit(9)", "unknown-exit-child")
        evidence = self.evidence()
        result = run_runner(child, evidence)
        manifest = read_manifest(evidence)
        self.assertEqual(result.returncode, 1)
        self.assertEqual(manifest["process_exit_code"], 9)
        self.assertEqual(manifest["termination_reason"], "unknown_exit")
        self.assertEqual(manifest["collection_status"], "interrupted")
        self.assertIsNone(manifest["collection_completed_at_utc"])

        incomplete = runner._classify_capture(
            0,
            runner.StreamState(complete=False),
            runner.StreamState(complete=True),
            None,
        )
        self.assertEqual(incomplete["collection_status"], "interrupted")
        self.assertEqual(incomplete["termination_reason"], "incomplete_stream")
        self.assertEqual(incomplete["collector_exit_code"], 1)

    def test_diagnostic_allowlist_drops_credentials_paths_and_arbitrary_errors(self) -> None:
        safe_lines = [
            "inspection setup failed",
            "GitHub authentication is unavailable during pull request lookup (HTTP 401, 2 retries)",
            "diagnostic stage=report_validation invariant=record_definitive_reason_incompatible "
            "record=1 class=range_overlap_observed reason=identity_conflict",
            "diagnostic stage=report_mapping invariant=report_mapping_failed",
        ]
        canaries = [
            "Authorization: Bearer ghp_SYNTHETIC_CREDENTIAL_CANARY",
            "token=gho_SYNTHETIC_SECRET_CANARY",
            "GraphQL error at /home/private-user/private/path.txt",
            "comment body contains private@example.invalid",
        ]
        sanitized, omitted = runner.sanitize_stderr(
            ("\n".join(safe_lines + canaries) + "\n").encode("utf-8"), 4096
        )
        self.assertEqual(sanitized.decode("utf-8"), "\n".join(safe_lines) + "\n")
        self.assertEqual(omitted, len(canaries))
        for canary in canaries:
            self.assertNotIn(canary.encode("utf-8"), sanitized)

    def test_unsafe_symlinked_paths_and_existing_collision_are_rejected(self) -> None:
        child = make_child(self.root, "raise SystemExit(0)", "path-child")

        source_link = self.root / "source-link"
        source_link.symlink_to(REPO, target_is_directory=True)
        source_result = run_runner(child, self.evidence("source-link-output"), source=source_link)
        self.assertNotEqual(source_result.returncode, 0)
        self.assertFalse(self.evidence("source-link-output").exists())

        executable_link = self.root / "child-link"
        executable_link.symlink_to(child)
        executable_result = run_runner(executable_link, self.evidence("exe-link-output"))
        self.assertNotEqual(executable_result.returncode, 0)
        self.assertFalse(self.evidence("exe-link-output").exists())

        real_parent = self.root / "real-parent"
        real_parent.mkdir()
        linked_parent = self.root / "linked-parent"
        linked_parent.symlink_to(real_parent, target_is_directory=True)
        evidence_link = linked_parent / "capture"
        evidence_result = run_runner(child, evidence_link)
        self.assertNotEqual(evidence_result.returncode, 0)
        self.assertFalse((real_parent / "capture").exists())

        traversal = str(self.root / "not-created" / ".." / "traversal")
        traversal_result = run_runner(child, pathlib.Path(traversal))
        self.assertNotEqual(traversal_result.returncode, 0)
        self.assertFalse((self.root / "traversal").exists())

        collision = self.evidence("collision")
        collision.mkdir(mode=0o700)
        collision_result = run_runner(child, collision)
        self.assertNotEqual(collision_result.returncode, 0)
        self.assertEqual(list(collision.iterdir()), [])

    def test_concurrent_evidence_directory_collision_launches_only_one_child(self) -> None:
        marker = self.root / "child-invocations"
        child = make_child(
            self.root,
            f"import pathlib; pathlib.Path({str(marker)!r}).open('ab').write(b'x')",
            "concurrent-child",
        )
        evidence = self.evidence("same-evidence")
        barrier = threading.Barrier(2)
        results: list[subprocess.CompletedProcess[bytes]] = []

        def invoke() -> None:
            barrier.wait(timeout=5)
            results.append(subprocess.run(
                runner_command(child, evidence),
                stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                timeout=15,
                check=False,
            ))

        threads = [threading.Thread(target=invoke) for _ in range(2)]
        for thread in threads:
            thread.start()
        for thread in threads:
            thread.join(timeout=20)
        self.assertFalse(any(thread.is_alive() for thread in threads))
        self.assertEqual(len(results), 2)
        self.assertEqual(sorted(result.returncode for result in results), [0, 1])
        self.assertEqual(marker.read_bytes(), b"x")
        self.assertEqual(read_manifest(evidence)["collection_status"], "complete")

    def test_execution_requires_an_explicit_authorization_flag(self) -> None:
        child = make_child(self.root, "raise SystemExit(0)", "unauthorized-child")
        evidence = self.evidence()
        result = run_runner(child, evidence, authorize=False)
        self.assertEqual(result.returncode, 2)
        self.assertFalse(evidence.exists())
        self.assertIn(b"execution_authorization_required", result.stderr)

    def test_argument_validation_rejects_credentials_without_echoing_them(self) -> None:
        child = make_child(self.root, "raise SystemExit(0)", "credential-child")
        evidence = self.evidence()
        canary = "SYNTHETIC_CREDENTIAL_CANARY"
        result = run_runner(
            child,
            evidence,
            arguments=["inspect", f"https://github.com/owner/repo/pull/17?token={canary}"],
        )
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(evidence.exists())
        self.assertNotIn(canary.encode("ascii"), result.stdout + result.stderr)

    def test_descendant_retaining_pipe_has_bounded_shutdown(self) -> None:
        pid_path = self.root / "detached-descendant.pid"
        ready_path = self.root / "detached-descendant.ready"
        child_code = (
            "import os,pathlib,time; os.setsid(); "
            f"pathlib.Path({str(ready_path)!r}).write_text('ready'); time.sleep(30)"
        )
        child = make_child(
            self.root,
            f"""
            import pathlib, subprocess, sys, time
            p = subprocess.Popen([sys.executable, '-c', {child_code!r}])
            pathlib.Path({str(pid_path)!r}).write_text(str(p.pid))
            ready = pathlib.Path({str(ready_path)!r})
            deadline = time.monotonic() + 2
            while not ready.exists() and time.monotonic() < deadline:
                time.sleep(0.005)
            raise SystemExit(0)
            """,
            "pipe-holding-child",
        )
        evidence = self.evidence()
        started = time.monotonic()
        try:
            result = subprocess.run(
                runner_command(child, evidence, timeout=5.0),
                stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                timeout=1.75,
                check=False,
            )
            elapsed = time.monotonic() - started
            manifest = read_manifest(evidence)
            self.assertLess(elapsed, 1.25, f"collector shutdown took {elapsed:.3f}s")
            self.assertEqual(result.returncode, 1)
            self.assertEqual(manifest["collection_status"], "interrupted")
            self.assertEqual(manifest["termination_reason"], "incomplete_stream")
            self.assertEqual(manifest["process_exit_code"], 0)
            self.assertTrue(ready_path.exists(), "pipe-holding descendant never started")
            self.assertFalse(manifest["stdout_stream_complete"])
            self.assertFalse(manifest["stderr_stream_complete"])
            self.assertIsNone(manifest["collection_completed_at_utc"])
        except subprocess.TimeoutExpired:
            self.fail("collector blocked while shutting down a pipe held by a detached descendant")
        finally:
            if pid_path.exists():
                child_pid = int(pid_path.read_text(encoding="ascii"))
                kill_pid(child_pid)
                self.assertTrue(pid_is_gone(child_pid), "synthetic detached descendant was not cleaned up")

    def test_missing_raw_stderr_is_an_integrity_failure(self) -> None:
        evidence = self.evidence()
        raw_path = evidence / runner.STDERR_RAW
        payload = b"inspection setup failed\n"
        child = make_child(
            self.root,
            f"""
            import pathlib, sys, time
            raw = pathlib.Path({str(raw_path)!r})
            payload = {payload!r}
            sys.stderr.buffer.write(payload)
            sys.stderr.flush()
            deadline = time.monotonic() + 2
            while (not raw.exists() or raw.stat().st_size < len(payload)) and time.monotonic() < deadline:
                time.sleep(0.005)
            if raw.exists():
                raw.unlink()
            """,
            "missing-raw-stderr-child",
        )
        result = run_runner(child, evidence)
        manifest = read_manifest(evidence)
        self.assertNotEqual(result.returncode, 0)
        self.assertGreater(manifest["stderr_stream_bytes"], 0)
        self.assertEqual(manifest["stderr_integrity_error"], "raw_missing")
        self.assertEqual(manifest["collection_status"], "interrupted")
        self.assertFalse(manifest["stderr_sanitized"])
        self.assertFalse((evidence / runner.STDERR_FINAL).exists())
        self.assertNotIn(payload, result.stdout + result.stderr)

    def test_truncated_raw_stderr_is_sanitized_but_retained_and_incomplete(self) -> None:
        evidence = self.evidence()
        raw_path = evidence / runner.STDERR_RAW
        safe = b"inspection setup failed\n"
        payload = safe + b"private synthetic raw diagnostic canary\n"
        child = make_child(
            self.root,
            f"""
            import pathlib, sys, time
            raw = pathlib.Path({str(raw_path)!r})
            payload = {payload!r}
            safe = {safe!r}
            sys.stderr.buffer.write(payload)
            sys.stderr.flush()
            deadline = time.monotonic() + 2
            while (not raw.exists() or raw.stat().st_size < len(payload)) and time.monotonic() < deadline:
                time.sleep(0.005)
            raw.write_bytes(safe)
            """,
            "truncated-raw-stderr-child",
        )
        result = run_runner(child, evidence)
        manifest = read_manifest(evidence)
        self.assertEqual(result.returncode, 1)
        self.assertGreater(manifest["stderr_stream_bytes"], (evidence / runner.STDERR_RAW).stat().st_size)
        self.assertEqual(manifest["stderr_integrity_error"], "raw_size_mismatch")
        self.assertEqual(manifest["collection_status"], "interrupted")
        self.assertEqual((evidence / runner.STDERR_RAW).read_bytes(), safe)
        self.assertEqual((evidence / runner.STDERR_FINAL).read_bytes(), safe)
        self.assertFalse(manifest["stderr_raw_removed"])
        self.assertNotIn(b"private synthetic raw diagnostic canary", result.stdout + result.stderr)

    def test_finalization_failure_preserves_sanitized_stderr(self) -> None:
        evidence = self.evidence()
        child = make_child(
            self.root,
            "import sys; sys.stderr.write('inspection setup failed\\n'); sys.stderr.flush()",
            "finalized-stderr-child",
        )
        original_write_manifest = runner.write_manifest
        calls = 0

        def fail_once(directory: pathlib.Path, manifest: dict[str, object]) -> None:
            nonlocal calls
            calls += 1
            if calls == 3:
                raise OSError("synthetic failure after stderr sanitization")
            original_write_manifest(directory, manifest)

        runner._INTERRUPTED.clear()
        with mock.patch.object(runner, "write_manifest", side_effect=fail_once):
            code, manifest = runner.run_capture(
                str(REPO),
                str(child),
                str(evidence),
                ARGS,
                timeout_seconds=5,
                kill_grace_seconds=0.05,
                authorize_execution=True,
            )
        self.assertEqual(code, 1)
        self.assertEqual(manifest["collection_status"], "interrupted")
        self.assertEqual((evidence / runner.STDERR_FINAL).read_bytes(), b"inspection setup failed\n")
        self.assertTrue(manifest["stderr_sanitized"])
        self.assertTrue(manifest["stderr_raw_removed"])
        self.assertIsNone(manifest["stderr_integrity_error"])

    def test_interruption_before_launch_never_starts_child(self) -> None:
        marker = self.root / "child-launched"
        child = make_child(
            self.root,
            f"import pathlib; pathlib.Path({str(marker)!r}).write_text('launched')",
            "prelaunch-interrupt-child",
        )
        evidence = self.evidence()
        runner._INTERRUPTED.set()
        try:
            code, manifest = runner.run_capture(
                str(REPO),
                str(child),
                str(evidence),
                ARGS,
                authorize_execution=True,
            )
        finally:
            runner._INTERRUPTED.clear()
        self.assertEqual(code, 1)
        self.assertFalse(marker.exists())
        self.assertEqual(manifest["collection_status"], "interrupted")
        self.assertEqual(manifest["termination_reason"], "interrupted_before_launch")

    def test_interruption_before_manifest_publish_downgrades_complete_status(self) -> None:
        evidence = self.evidence()
        evidence.mkdir(mode=0o700)
        manifest = runner._new_manifest("a" * 40, "b" * 64, ARGS, 1024, 1024, 10.0)
        manifest.update(
            {
                "process_status": "completed",
                "process_exit_code": 0,
                "collection_status": "complete",
                "collector_exit_code": 0,
                "process_started_at_utc": runner.utc_now(),
                "process_completed_at_utc": runner.utc_now(),
                "collection_completed_at_utc": runner.utc_now(),
                "capture_finished_at_utc": runner.utc_now(),
            }
        )
        runner._INTERRUPTED.set()
        try:
            runner.write_manifest(evidence, manifest)
        finally:
            runner._INTERRUPTED.clear()
        published = read_manifest(evidence)
        self.assertEqual(published["collection_status"], "interrupted")
        self.assertEqual(published["termination_reason"], "interrupted_before_publish")
        self.assertIsNone(published["collection_completed_at_utc"])


if __name__ == "__main__":
    unittest.main()
