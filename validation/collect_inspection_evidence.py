#!/usr/bin/env python3
"""Bounded Linux evidence capture for the ReviewProof CLI."""

from __future__ import annotations

import argparse
import datetime as _datetime
import hashlib
import json
import os
import pathlib
import re
import signal
import stat
import subprocess
import sys
import tempfile
import threading
import time
import uuid
from dataclasses import dataclass
from typing import BinaryIO, Sequence


MAX_MANIFEST_BYTES = 65_536
MAX_STDOUT_BYTES = 8 * 1024 * 1024
MAX_STDERR_BYTES = 32 * 1024
MAX_TIMEOUT_SECONDS = 1_800.0
DEFAULT_TIMEOUT_SECONDS = 600.0
DEFAULT_KILL_GRACE_SECONDS = 1.0
ALLOWED_PROCESS_EXIT_CODES = frozenset((0, 1, 2, 3))

STDOUT_PARTIAL = "stdout.partial"
STDOUT_FINAL = "stdout.bin"
STDERR_RAW = "stderr.raw.partial"
STDERR_FINAL = "stderr.txt"
MANIFEST_NAME = "manifest.json"


class RunnerError(Exception):
    """An expected failure with a non-sensitive diagnostic code."""

    def __init__(self, code: str):
        super().__init__(code)
        self.code = code


class SafeArgumentParser(argparse.ArgumentParser):
    def error(self, _message: str) -> None:
        self.print_usage(sys.stderr)
        self.exit(2, "collect_inspection_evidence.py: invalid runner arguments\n")


@dataclass
class StreamState:
    complete: bool = False
    bytes_written: int = 0
    limit_exceeded: bool = False
    failed: bool = False


def utc_now() -> str:
    return (
        _datetime.datetime.now(_datetime.timezone.utc)
        .isoformat(timespec="microseconds")
        .replace("+00:00", "Z")
    )


def _absolute_path(raw: str, label: str) -> pathlib.Path:
    if not raw or "\x00" in raw:
        raise RunnerError(f"{label}_path_invalid")
    path = pathlib.Path(raw)
    if not path.is_absolute():
        raise RunnerError(f"{label}_path_must_be_absolute")
    if ".." in path.parts:
        raise RunnerError(f"{label}_path_traversal_rejected")
    return path


def _assert_no_symlink_components(path: pathlib.Path, *, allow_missing_tail: bool = False) -> None:
    current = pathlib.Path(path.anchor)
    missing = False
    for component in path.parts[1:]:
        current = current / component
        if missing:
            continue
        try:
            info = current.lstat()
        except FileNotFoundError:
            if not allow_missing_tail:
                raise RunnerError("path_component_missing") from None
            missing = True
            continue
        except OSError:
            raise RunnerError("path_component_unreadable") from None
        if stat.S_ISLNK(info.st_mode):
            raise RunnerError("symlink_path_rejected")


def _validated_source_root(raw: str) -> tuple[pathlib.Path, str]:
    root = _absolute_path(raw, "source")
    _assert_no_symlink_components(root)
    try:
        resolved = root.resolve(strict=True)
    except OSError:
        raise RunnerError("source_root_unavailable") from None
    if not resolved.is_dir():
        raise RunnerError("source_root_not_directory")
    try:
        top = subprocess.run(
            ["git", "-C", str(resolved), "rev-parse", "--show-toplevel"],
            check=True,
            stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            timeout=10,
            text=True,
            encoding="utf-8",
        ).stdout.strip()
        source_sha = subprocess.run(
            ["git", "-C", str(resolved), "rev-parse", "HEAD"],
            check=True,
            stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            timeout=10,
            text=True,
            encoding="ascii",
        ).stdout.strip()
    except (OSError, subprocess.SubprocessError):
        raise RunnerError("source_git_identity_unavailable") from None
    if pathlib.Path(top).resolve(strict=True) != resolved:
        raise RunnerError("source_root_not_repository_root")
    if not re.fullmatch(r"(?:[0-9a-f]{40}|[0-9a-f]{64})", source_sha):
        raise RunnerError("source_sha_unavailable")
    return resolved, source_sha


def _validated_executable(raw: str) -> tuple[pathlib.Path, str]:
    path = _absolute_path(raw, "executable")
    _assert_no_symlink_components(path)
    try:
        info = path.stat()
    except OSError:
        raise RunnerError("executable_unavailable") from None
    if not stat.S_ISREG(info.st_mode) or not os.access(path, os.X_OK):
        raise RunnerError("executable_not_regular_or_executable")
    digest = hashlib.sha256()
    try:
        flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0)
        fd = os.open(path, flags)
        with os.fdopen(fd, "rb") as stream:
            opened = os.fstat(stream.fileno())
            if not stat.S_ISREG(opened.st_mode):
                raise RunnerError("executable_not_regular_or_executable")
            for block in iter(lambda: stream.read(1024 * 1024), b""):
                digest.update(block)
    except RunnerError:
        raise
    except OSError:
        raise RunnerError("executable_unavailable") from None
    return path, digest.hexdigest()


def _validated_evidence_directory(raw: str, source: pathlib.Path) -> pathlib.Path:
    target = _absolute_path(raw, "evidence")
    if target == pathlib.Path(target.anchor):
        raise RunnerError("evidence_directory_unsafe")
    _assert_no_symlink_components(target, allow_missing_tail=True)
    parent = target.parent
    if not parent.is_dir() or not os.access(parent, os.W_OK | os.X_OK):
        raise RunnerError("evidence_parent_unavailable")
    try:
        resolved_parent = parent.resolve(strict=True)
    except OSError:
        raise RunnerError("evidence_parent_unavailable") from None
    resolved_target = resolved_parent / target.name
    try:
        resolved_target.relative_to(source)
    except ValueError:
        pass
    else:
        raise RunnerError("evidence_must_be_outside_source_checkout")
    if target.exists() or target.is_symlink():
        raise RunnerError("evidence_directory_already_exists")
    return resolved_target


def _validate_reviewproof_arguments(arguments: Sequence[str]) -> list[str]:
    tokens = list(arguments)
    if len(tokens) < 2 or tokens[0] != "inspect":
        raise RunnerError("inspection_arguments_invalid")
    if any(not isinstance(token, str) or not token or "\x00" in token for token in tokens):
        raise RunnerError("inspection_arguments_invalid")
    if sum(len(token.encode("utf-8")) for token in tokens) > 2_048:
        raise RunnerError("inspection_arguments_too_long")

    target = tokens[1]
    url_match = re.fullmatch(
        r"https://github\.com/([A-Za-z0-9_.-]{1,100})/([A-Za-z0-9_.-]{1,100})/pull/([1-9][0-9]{0,8})",
        target,
    )
    shorthand_match = re.fullmatch(
        r"([A-Za-z0-9_.-]{1,100})/([A-Za-z0-9_.-]{1,100})#([1-9][0-9]{0,8})",
        target,
    )
    if not (url_match or shorthand_match):
        raise RunnerError("inspection_target_not_allowed")

    seen_format = False
    seen_unresolved = False
    index = 2
    while index < len(tokens):
        token = tokens[index]
        if token == "--unresolved" and not seen_unresolved:
            seen_unresolved = True
            index += 1
            continue
        if token == "--format" and not seen_format and index + 1 < len(tokens):
            if tokens[index + 1] not in ("terminal", "json", "markdown"):
                raise RunnerError("inspection_format_not_allowed")
            seen_format = True
            index += 2
            continue
        raise RunnerError("inspection_arguments_not_allowed")
    return tokens


_PLAIN_DIAGNOSTICS = frozenset(
    (
        "inspection setup failed",
        "inspection canceled",
        "inspection deadline exceeded",
        "GitHub CLI was not found",
        "GitHub CLI executable could not be safely resolved",
        "GitHub CLI authentication was canceled",
        "GitHub CLI authentication timed out",
        "GitHub CLI authentication failed",
        "GitHub CLI did not provide a usable credential",
        "GitHub authentication failed",
        "inspection failed; no report produced",
        "public visibility could not be confirmed; no report produced",
        "final pull request head could not be confirmed; no report produced",
        "final pull request identity was inconsistent; no report produced",
        "inspection report could not be prepared",
        "report output failed",
    )
)
_BASE_MESSAGE = (
    r"(GitHub authentication is unavailable|GitHub rejected authentication|"
    r"GitHub denied permission for the request|the requested GitHub resource was not found or is hidden|"
    r"GitHub rate limit prevented the request|a transient GitHub transport failure prevented the request|"
    r"the GitHub API version is unsupported|GitHub returned an invalid response|"
    r"an inspection resource limit was reached|inspection canceled|inspection deadline exceeded|"
    r"a GitHub request failed a transport security check|a GitHub request could not be formed safely)"
)
_OPERATION = (
    r"(repository lookup|pull request lookup|review comment collection|commit comparison|file content lookup|"
    r"Git commit lookup|Git tree lookup|Git blob lookup|review thread collection|thread reply collection|"
    r"invocation budget)"
)
_REQUEST_SUFFIX = r"( \(HTTP [1-5][0-9]{2}(, [0-9]{1,3} retries)?\)| \([0-9]{1,3} retries\))?"
_RECORD_INVARIANT = (
    r"(record_definitive_reason_incompatible|record_coverage_state_invalid|record_coverage_reasons_invalid|"
    r"record_forbidden_visibility_reason|record_incomplete_replies_without_limitation|"
    r"record_incomplete_range_without_reason|record_unknown_classification_without_reason|"
    r"record_missing_unsupported_anchor_reason|record_definitive_without_complete_range_coverage|"
    r"record_rename_removal_coverage_inconsistent|record_missing_rename_removal_reason|"
    r"record_comparison_truncation_reason_invalid|record_head_consistency_reason_missing)"
)
_CLASS = (
    r"(range_overlap_observed|adjacent_insertion_observed|change_elsewhere_in_file|file_unchanged|"
    r"file_renamed|file_removed|unknown)"
)
_REASON = (
    r"(missing_original_commit|unsupported_anchor_side|unsupported_subject|invalid_anchor_range|"
    r"diverged_history|baseline_unavailable|patch_missing|patch_mismatch|comparison_truncated|"
    r"permission_denied|rate_limited|head_changed|head_recheck_failed|incomplete_threads|"
    r"incomplete_comments|unmatched_comment|identity_conflict|binary_or_unsupported_encoding|"
    r"not_found_or_hidden|limit_exceeded|invalid_response|transient_failure|api_version_unsupported|"
    r"unsupported_rename|unsupported_file_type|file_removed|missing_author|unknown_visibility)"
)
_DIAGNOSTIC_TAIL = (
    r"(report_input_not_reportable|report_mapping_failed|record_mapping_failed|"
    r"collection_reason_mapping_failed|report_validation_failed|serialization_failed|"
    r"human_rendering_failed|output_writer_failed)"
)


def is_safe_diagnostic_line(line: str) -> bool:
    if line in _PLAIN_DIAGNOSTICS:
        return True
    if re.fullmatch(
        rf"{_BASE_MESSAGE}( during {_OPERATION})?{_REQUEST_SUFFIX}", line
    ):
        return True
    match = re.fullmatch(
        rf"diagnostic stage=report_validation invariant={_RECORD_INVARIANT} "
        rf"record=([1-9][0-9]{{0,2}}|overflow|invalid)(?: class={_CLASS})?(?: reason={_REASON})?",
        line,
    )
    if match:
        invariant = re.search(r"invariant=([^ ]+)", line).group(1)  # type: ignore[union-attr]
        klass_match = re.search(r" class=([^ ]+)", line)
        reason_match = re.search(r" reason=([^ ]+)", line)
        record_class = klass_match.group(1) if klass_match else ""
        reason = reason_match.group(1) if reason_match else ""
        if invariant in {
            "record_definitive_reason_incompatible",
            "record_missing_unsupported_anchor_reason",
            "record_missing_rename_removal_reason",
            "record_comparison_truncation_reason_invalid",
            "record_head_consistency_reason_missing",
        } and not reason:
            return False
        if invariant in {
            "record_unknown_classification_without_reason",
            "record_missing_unsupported_anchor_reason",
            "record_definitive_without_complete_range_coverage",
            "record_definitive_reason_incompatible",
            "record_missing_rename_removal_reason",
            "record_comparison_truncation_reason_invalid",
            "record_head_consistency_reason_missing",
        } and not record_class:
            return False
        if invariant in {
            "record_unknown_classification_without_reason",
            "record_missing_unsupported_anchor_reason",
            "record_head_consistency_reason_missing",
        } and record_class != "unknown":
            return False
        if invariant in {
            "record_rename_removal_coverage_inconsistent",
            "record_missing_rename_removal_reason",
        } and record_class not in ("file_renamed", "file_removed"):
            return False
        if invariant == "record_comparison_truncation_reason_invalid" and reason != "comparison_truncated":
            return False
        if invariant == "record_head_consistency_reason_missing" and reason not in (
            "head_changed",
            "head_recheck_failed",
        ):
            return False
        return True
    return bool(
        re.fullmatch(
            rf"diagnostic stage=(report_input|report_mapping|record_mapping|collection_reason_mapping|"
            rf"report_validation|serialization|human_rendering|output_writer) invariant={_DIAGNOSTIC_TAIL}",
            line,
        )
    )


def sanitize_stderr(raw: bytes, maximum_bytes: int) -> tuple[bytes, int]:
    text = raw.decode("utf-8", errors="replace")
    lines = text.replace("\r\n", "\n").replace("\r", "\n").split("\n")
    if lines and lines[-1] == "":
        lines.pop()
    output = bytearray()
    omitted = 0
    for line in lines:
        if not is_safe_diagnostic_line(line):
            omitted += 1
            continue
        encoded = (line + "\n").encode("utf-8")
        if len(output) + len(encoded) > maximum_bytes:
            omitted += 1
            continue
        output.extend(encoded)
    return bytes(output), omitted


def sha256_file(path: pathlib.Path) -> str:
    digest = hashlib.sha256()
    flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0)
    fd = os.open(path, flags)
    with os.fdopen(fd, "rb") as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(block)
    return digest.hexdigest()


def _atomic_write(path: pathlib.Path, data: bytes) -> None:
    if len(data) > MAX_MANIFEST_BYTES and path.name == MANIFEST_NAME:
        raise RunnerError("manifest_too_large")
    temp_fd, temp_name = tempfile.mkstemp(prefix=".manifest-", dir=path.parent)
    temp_path = pathlib.Path(temp_name)
    try:
        os.fchmod(temp_fd, 0o600)
        with os.fdopen(temp_fd, "wb", closefd=True) as stream:
            stream.write(data)
            stream.flush()
            os.fsync(stream.fileno())
        if os.path.lexists(path) and not stat.S_ISREG(path.lstat().st_mode):
            raise RunnerError("manifest_path_unsafe")
        os.replace(temp_path, path)
        directory_fd = os.open(path.parent, os.O_RDONLY | getattr(os, "O_DIRECTORY", 0))
        try:
            os.fsync(directory_fd)
        finally:
            os.close(directory_fd)
    finally:
        try:
            temp_path.unlink()
        except FileNotFoundError:
            pass
        except OSError:
            pass


def write_manifest(directory: pathlib.Path, manifest: dict[str, object]) -> None:
    payload = (json.dumps(manifest, ensure_ascii=False, indent=2, sort_keys=True) + "\n").encode(
        "utf-8"
    )
    _atomic_write(directory / MANIFEST_NAME, payload)


def _create_private_file(path: pathlib.Path) -> int:
    flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_NOFOLLOW", 0)
    return os.open(path, flags, 0o600)


def _capture_stream(
    stream: BinaryIO, path: pathlib.Path, maximum_bytes: int, state: StreamState, limit_event: threading.Event
) -> None:
    try:
        fd = _create_private_file(path)
        with os.fdopen(fd, "wb", buffering=0) as output:
            while True:
                # read1 returns available pipe data immediately; read() may wait for a full buffer.
                chunk = stream.read1(65_536)
                if not chunk:
                    state.complete = True
                    break
                remaining = maximum_bytes - state.bytes_written
                if remaining > 0:
                    kept = chunk[:remaining]
                    view = memoryview(kept)
                    while view:
                        written = output.write(view)
                        if written is None or written <= 0:
                            raise OSError("short evidence write")
                        state.bytes_written += written
                        view = view[written:]
                if len(chunk) > max(remaining, 0):
                    state.limit_exceeded = True
                    limit_event.set()
            output.flush()
            os.fsync(output.fileno())
    except Exception:
        state.failed = True
        state.complete = False
    finally:
        try:
            stream.close()
        except Exception:
            state.failed = True
            state.complete = False


def _signal_group(process: subprocess.Popen[bytes], sig: int) -> None:
    try:
        os.killpg(process.pid, sig)
    except ProcessLookupError:
        pass
    except OSError:
        try:
            process.send_signal(sig)
        except OSError:
            pass


def _terminate_group(process: subprocess.Popen[bytes], grace_seconds: float) -> None:
    _signal_group(process, signal.SIGTERM)
    time.sleep(grace_seconds)
    _signal_group(process, signal.SIGKILL)
    try:
        process.wait(timeout=max(0.5, grace_seconds))
    except subprocess.TimeoutExpired:
        try:
            process.kill()
        except OSError:
            pass
        try:
            process.wait(timeout=1.0)
        except subprocess.TimeoutExpired:
            pass


def _hash_or_none(path: pathlib.Path) -> str | None:
    try:
        return sha256_file(path)
    except OSError:
        return None


def _finalize_files(
    directory: pathlib.Path,
    manifest: dict[str, object],
    stdout_state: StreamState,
    stderr_state: StreamState,
    maximum_stderr_bytes: int,
) -> bool:
    integrity_ok = True
    stdout_partial = directory / STDOUT_PARTIAL
    stdout_final = directory / STDOUT_FINAL
    stderr_raw = directory / STDERR_RAW
    stderr_final = directory / STDERR_FINAL

    try:
        if stdout_partial.exists():
            os.replace(stdout_partial, stdout_final)
        elif not stdout_final.exists():
            fd = _create_private_file(stdout_final)
            os.close(fd)
        manifest["stdout_finalized"] = True
        manifest["stdout_bytes"] = stdout_final.stat().st_size
        manifest["stdout_sha256"] = _hash_or_none(stdout_final)
        manifest["finalization_stage"] = "stdout_finalized"
        if manifest["stdout_sha256"] is None:
            integrity_ok = False
    except OSError:
        manifest["stdout_finalized"] = False
        integrity_ok = False

    raw_bytes = b""
    try:
        if stderr_raw.exists():
            flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0)
            fd = os.open(stderr_raw, flags)
            with os.fdopen(fd, "rb") as stream:
                raw_bytes = stream.read(maximum_stderr_bytes + 1)
            if len(raw_bytes) > maximum_stderr_bytes:
                raw_bytes = raw_bytes[:maximum_stderr_bytes]
                stderr_state.limit_exceeded = True
        safe_bytes, omitted = sanitize_stderr(raw_bytes, maximum_stderr_bytes)
        _atomic_write(stderr_final, safe_bytes)
        manifest["stderr_sanitized"] = True
        manifest["stderr_bytes"] = len(safe_bytes)
        manifest["stderr_sha256"] = hashlib.sha256(safe_bytes).hexdigest()
        manifest["sanitized_stderr_lines_omitted"] = omitted
        manifest["finalization_stage"] = "stderr_sanitized"
        try:
            stderr_raw.unlink()
            manifest["stderr_raw_removed"] = True
        except FileNotFoundError:
            manifest["stderr_raw_removed"] = True
        except OSError:
            manifest["stderr_raw_removed"] = False
            integrity_ok = False
        manifest["finalization_stage"] = "stderr_raw_removed"
    except Exception:
        manifest["stderr_sanitized"] = False
        manifest["stderr_raw_removed"] = not stderr_raw.exists()
        integrity_ok = False

    manifest["stdout_stream_complete"] = stdout_state.complete and not stdout_state.failed
    manifest["stderr_stream_complete"] = stderr_state.complete and not stderr_state.failed
    manifest["stdout_stream_bytes"] = stdout_state.bytes_written
    manifest["stderr_stream_bytes"] = stderr_state.bytes_written
    manifest["stdout_limit_exceeded"] = stdout_state.limit_exceeded
    manifest["stderr_limit_exceeded"] = stderr_state.limit_exceeded
    manifest["output_limit_terminated"] = bool(manifest.get("output_limit_terminated", False))
    if not integrity_ok:
        manifest["finalization_stage"] = "pending"
    return integrity_ok


def validate_completed_capture(directory: pathlib.Path, manifest: dict[str, object]) -> bool:
    if (
        manifest.get("format") != "reviewproof-linux-evidence-1"
        or manifest.get("v2_compatible") is not False
        or manifest.get("collection_status") != "complete"
        or manifest.get("collector_exit_code") != 0
        or manifest.get("process_status") != "completed"
        or manifest.get("process_exit_code") not in ALLOWED_PROCESS_EXIT_CODES
        or manifest.get("termination_reason") is not None
        or manifest.get("stdout_stream_complete") is not True
        or manifest.get("stderr_stream_complete") is not True
        or manifest.get("stdout_limit_exceeded") is not False
        or manifest.get("stderr_limit_exceeded") is not False
        or manifest.get("output_limit_terminated") is not False
        or manifest.get("stdout_finalized") is not True
        or manifest.get("stderr_sanitized") is not True
        or manifest.get("stderr_raw_removed") is not True
    ):
        return False
    if not re.fullmatch(r"(?:[0-9a-f]{40}|[0-9a-f]{64})", str(manifest.get("source_sha", ""))):
        return False
    if not re.fullmatch(r"[0-9a-f]{64}", str(manifest.get("executable_sha256", ""))):
        return False
    try:
        _validate_reviewproof_arguments(manifest["arguments"])  # type: ignore[arg-type]
        timestamp_fields = (
            "collection_started_at_utc",
            "process_started_at_utc",
            "process_completed_at_utc",
            "collection_completed_at_utc",
            "capture_finished_at_utc",
        )
        timestamps: dict[str, _datetime.datetime] = {}
        for field in timestamp_fields:
            value = manifest[field]
            if not isinstance(value, str):
                return False
            parsed = _datetime.datetime.fromisoformat(value.replace("Z", "+00:00"))
            if parsed.utcoffset() != _datetime.timedelta(0):
                return False
            timestamps[field] = parsed
    except (KeyError, TypeError, ValueError, RunnerError):
        return False
    if timestamps["process_completed_at_utc"] < timestamps["process_started_at_utc"]:
        return False
    if timestamps["collection_completed_at_utc"] < timestamps["collection_started_at_utc"]:
        return False
    if timestamps["capture_finished_at_utc"] < timestamps["collection_started_at_utc"]:
        return False
    try:
        directory_info = directory.lstat()
        if not stat.S_ISDIR(directory_info.st_mode) or stat.S_IMODE(directory_info.st_mode) & 0o077:
            return False
        if os.path.lexists(directory / STDOUT_PARTIAL) or os.path.lexists(directory / STDERR_RAW):
            return False
    except OSError:
        return False
    for path, size_field, hash_field, max_field in (
        (directory / STDOUT_FINAL, "stdout_bytes", "stdout_sha256", "maximum_stdout_bytes"),
        (directory / STDERR_FINAL, "stderr_bytes", "stderr_sha256", "maximum_stderr_bytes"),
    ):
        try:
            info = path.lstat()
            if not stat.S_ISREG(info.st_mode) or stat.S_IMODE(info.st_mode) & 0o077:
                return False
            if info.st_size != manifest.get(size_field) or info.st_size > manifest.get(max_field, -1):
                return False
            if sha256_file(path) != manifest.get(hash_field):
                return False
        except (OSError, TypeError):
            return False
    if manifest.get("stdout_bytes") != manifest.get("stdout_stream_bytes"):
        return False
    return True


_INTERRUPTED = threading.Event()
_SIGNAL_NUMBER: int | None = None


def _handle_signal(signum: int, _frame: object) -> None:
    global _SIGNAL_NUMBER
    _SIGNAL_NUMBER = signum
    _INTERRUPTED.set()


def _new_manifest(
    source_sha: str,
    executable_sha256: str,
    arguments: Sequence[str],
    maximum_stdout_bytes: int,
    maximum_stderr_bytes: int,
    timeout_seconds: float,
) -> dict[str, object]:
    return {
        "format": "reviewproof-linux-evidence-1",
        "v2_semantics_reference": 2,
        "v2_compatible": False,
        "capture_id": uuid.uuid4().hex,
        "source_sha": source_sha,
        "executable_sha256": executable_sha256,
        "executable_file_version": "unavailable",
        "arguments": list(arguments),
        "process_status": "launching",
        "process_id": None,
        "process_started_at_utc": None,
        "process_completed_at_utc": None,
        "process_exit_code": None,
        "termination_reason": None,
        "collection_status": "capturing",
        "collector_exit_code": None,
        "collection_started_at_utc": utc_now(),
        "collection_completed_at_utc": None,
        "capture_finished_at_utc": None,
        "maximum_stdout_bytes": maximum_stdout_bytes,
        "maximum_stderr_bytes": maximum_stderr_bytes,
        "timeout_seconds": timeout_seconds,
        "stdout_partial_file": STDOUT_PARTIAL,
        "stdout_file": STDOUT_FINAL,
        "stderr_raw_partial_file": STDERR_RAW,
        "stderr_file": STDERR_FINAL,
        "stdout_bytes": 0,
        "stderr_bytes": 0,
        "sanitized_stderr_lines_omitted": 0,
        "stdout_stream_complete": False,
        "stderr_stream_complete": False,
        "stdout_stream_bytes": 0,
        "stderr_stream_bytes": 0,
        "stdout_limit_exceeded": False,
        "stderr_limit_exceeded": False,
        "output_limit_terminated": False,
        "stdout_finalized": False,
        "stderr_sanitized": False,
        "stderr_raw_removed": False,
        "stdout_sha256": None,
        "stderr_sha256": None,
        "finalization_stage": "pending",
    }


def _classify_capture(
    process_code: int | None,
    stdout_state: StreamState,
    stderr_state: StreamState,
    collector_reason: str | None,
) -> dict[str, object]:
    if collector_reason == "output_limit" or stdout_state.limit_exceeded or stderr_state.limit_exceeded:
        return {
            "process_status": "terminated_by_output_limit",
            "termination_reason": "output_limit",
            "collection_status": "output_limit",
            "collector_exit_code": 2,
            "output_limit_terminated": collector_reason == "output_limit",
        }
    if collector_reason in ("timeout", "interrupted", "incomplete_stream"):
        process_status = {
            "timeout": "terminated_by_timeout",
            "interrupted": "terminated_by_interruption",
            "incomplete_stream": "terminated_by_collector_failure",
        }[collector_reason]
        return {
            "process_status": process_status,
            "termination_reason": collector_reason,
            "collection_status": "interrupted",
            "collector_exit_code": 1,
            "output_limit_terminated": False,
        }
    if stdout_state.failed or stderr_state.failed:
        return {
            "process_status": "terminated_by_collector_failure",
            "termination_reason": "stream_capture_failed",
            "collection_status": "interrupted",
            "collector_exit_code": 1,
            "output_limit_terminated": False,
        }
    if process_code not in ALLOWED_PROCESS_EXIT_CODES:
        return {
            "process_status": "unknown",
            "termination_reason": "unknown_exit",
            "collection_status": "interrupted",
            "collector_exit_code": 1,
            "output_limit_terminated": False,
        }
    if not stdout_state.complete or not stderr_state.complete:
        return {
            "process_status": "completed" if process_code is not None else "unknown",
            "termination_reason": "incomplete_stream",
            "collection_status": "interrupted",
            "collector_exit_code": 1,
            "output_limit_terminated": False,
        }
    return {
        "process_status": "completed",
        "termination_reason": None,
        "collection_status": "complete",
        "collector_exit_code": 0,
        "output_limit_terminated": False,
    }


def run_capture(
    source_root: str,
    executable: str,
    evidence_directory: str,
    arguments: Sequence[str],
    *,
    timeout_seconds: float = DEFAULT_TIMEOUT_SECONDS,
    maximum_stdout_bytes: int = MAX_STDOUT_BYTES,
    maximum_stderr_bytes: int = MAX_STDERR_BYTES,
    kill_grace_seconds: float = DEFAULT_KILL_GRACE_SECONDS,
    authorize_execution: bool = False,
) -> tuple[int, dict[str, object] | None]:
    if not authorize_execution:
        raise RunnerError("execution_authorization_required")
    if not (0.05 <= timeout_seconds <= MAX_TIMEOUT_SECONDS):
        raise RunnerError("timeout_out_of_range")
    if not (1 <= maximum_stdout_bytes <= MAX_STDOUT_BYTES):
        raise RunnerError("stdout_limit_out_of_range")
    if not (1 <= maximum_stderr_bytes <= MAX_STDERR_BYTES):
        raise RunnerError("stderr_limit_out_of_range")
    if not (0.01 <= kill_grace_seconds <= 5.0):
        raise RunnerError("kill_grace_out_of_range")
    if sys.platform != "linux":
        raise RunnerError("linux_required")

    source, source_sha = _validated_source_root(source_root)
    executable_path, executable_sha = _validated_executable(executable)
    safe_arguments = _validate_reviewproof_arguments(arguments)
    evidence = _validated_evidence_directory(evidence_directory, source)

    try:
        evidence.mkdir(mode=0o700, parents=False, exist_ok=False)
        os.chmod(evidence, 0o700)
    except FileExistsError:
        raise RunnerError("evidence_directory_already_exists") from None
    except OSError:
        raise RunnerError("evidence_directory_create_failed") from None

    manifest = _new_manifest(
        source_sha,
        executable_sha,
        safe_arguments,
        maximum_stdout_bytes,
        maximum_stderr_bytes,
        timeout_seconds,
    )
    stdout_state = StreamState()
    stderr_state = StreamState()
    limit_event = threading.Event()
    process: subprocess.Popen[bytes] | None = None
    threads: list[threading.Thread] = []
    collector_reason: str | None = None
    try:
        write_manifest(evidence, manifest)
        stdout_partial = evidence / STDOUT_PARTIAL
        stderr_raw = evidence / STDERR_RAW
        manifest["process_started_at_utc"] = utc_now()
        try:
            process = subprocess.Popen(
                [str(executable_path), *safe_arguments],
                cwd=source,
                stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                shell=False,
                close_fds=True,
                start_new_session=True,
            )
        except (OSError, ValueError):
            manifest["process_status"] = "unknown"
            manifest["termination_reason"] = "launch_failed"
            manifest["collection_status"] = "interrupted"
            manifest["collector_exit_code"] = 1
            _finalize_files(evidence, manifest, stdout_state, stderr_state, maximum_stderr_bytes)
            manifest["capture_finished_at_utc"] = utc_now()
            write_manifest(evidence, manifest)
            return 1, manifest

        manifest["process_status"] = "running"
        manifest["process_id"] = process.pid
        write_manifest(evidence, manifest)
        assert process.stdout is not None and process.stderr is not None
        stdout_thread = threading.Thread(
            target=_capture_stream,
            args=(process.stdout, stdout_partial, maximum_stdout_bytes, stdout_state, limit_event),
            daemon=True,
        )
        stderr_thread = threading.Thread(
            target=_capture_stream,
            args=(process.stderr, stderr_raw, maximum_stderr_bytes, stderr_state, limit_event),
            daemon=True,
        )
        threads = [stdout_thread, stderr_thread]
        for thread in threads:
            thread.start()

        deadline = time.monotonic() + timeout_seconds
        while True:
            if _INTERRUPTED.is_set():
                collector_reason = "interrupted"
                break
            if limit_event.is_set():
                collector_reason = "output_limit"
                break
            if time.monotonic() >= deadline:
                collector_reason = "timeout"
                break
            if process.poll() is not None and all(not thread.is_alive() for thread in threads):
                break
            time.sleep(0.02)

        if collector_reason is not None:
            _terminate_group(process, kill_grace_seconds)
        else:
            try:
                process.wait(timeout=max(0.1, min(2.0, timeout_seconds)))
            except subprocess.TimeoutExpired:
                collector_reason = "timeout"
                _terminate_group(process, kill_grace_seconds)

        join_deadline = time.monotonic() + max(1.0, kill_grace_seconds + 0.5)
        for thread in threads:
            thread.join(timeout=max(0.0, join_deadline - time.monotonic()))
        if any(thread.is_alive() for thread in threads):
            if collector_reason is None:
                collector_reason = "incomplete_stream"
            _terminate_group(process, kill_grace_seconds)
            try:
                assert process.stdout is not None and process.stderr is not None
                process.stdout.close()
                process.stderr.close()
            except OSError:
                pass
            for thread in threads:
                thread.join(timeout=0.25)

        try:
            process_code = process.wait(timeout=1.0)
        except subprocess.TimeoutExpired:
            _terminate_group(process, kill_grace_seconds)
            try:
                process_code = process.wait(timeout=1.0)
            except subprocess.TimeoutExpired:
                process_code = None

        manifest["process_exit_code"] = process_code
        manifest["process_completed_at_utc"] = utc_now() if process_code is not None else None
        manifest.update(_classify_capture(process_code, stdout_state, stderr_state, collector_reason))

        files_ok = _finalize_files(evidence, manifest, stdout_state, stderr_state, maximum_stderr_bytes)
        streams_complete = bool(manifest["stdout_stream_complete"]) and bool(
            manifest["stderr_stream_complete"]
        )
        if manifest["collection_status"] == "complete" and (not files_ok or not streams_complete):
            manifest["collection_status"] = "interrupted"
            manifest["termination_reason"] = "evidence_integrity_failed"
            manifest["collector_exit_code"] = 1
        if manifest["collection_status"] == "complete":
            manifest["collection_completed_at_utc"] = utc_now()
            manifest["finalization_stage"] = "complete"
            manifest["capture_finished_at_utc"] = utc_now()
            if not validate_completed_capture(evidence, manifest):
                manifest["collection_status"] = "interrupted"
                manifest["termination_reason"] = "evidence_integrity_failed"
                manifest["collector_exit_code"] = 1
                manifest["collection_completed_at_utc"] = None
                manifest["finalization_stage"] = "pending"
        else:
            manifest["collection_completed_at_utc"] = None
            manifest["capture_finished_at_utc"] = utc_now()
        write_manifest(evidence, manifest)
        return int(manifest["collector_exit_code"]), manifest
    except RunnerError:
        if process is None:
            raise
        if process.poll() is None:
            _terminate_group(process, kill_grace_seconds)
        for thread in threads:
            thread.join(timeout=max(0.1, kill_grace_seconds + 0.5))
        if any(thread.is_alive() for thread in threads):
            try:
                assert process.stdout is not None and process.stderr is not None
                process.stdout.close()
                process.stderr.close()
            except OSError:
                pass
            for thread in threads:
                thread.join(timeout=0.25)
        try:
            manifest["process_exit_code"] = process.wait(timeout=1.0)
            manifest["process_completed_at_utc"] = utc_now()
        except Exception:
            manifest["process_exit_code"] = None
            manifest["process_completed_at_utc"] = None
        manifest["process_status"] = "terminated_by_collector_failure"
        manifest["termination_reason"] = "collector_failure"
        manifest["collection_status"] = "interrupted"
        manifest["collection_completed_at_utc"] = None
        manifest["collector_exit_code"] = 1
        _finalize_files(evidence, manifest, stdout_state, stderr_state, maximum_stderr_bytes)
        manifest["capture_finished_at_utc"] = utc_now()
        try:
            write_manifest(evidence, manifest)
        except Exception:
            pass
        return 1, manifest
    except Exception:
        if process is not None and process.poll() is None:
            _terminate_group(process, kill_grace_seconds)
        manifest["process_status"] = "terminated_by_collector_failure"
        manifest["termination_reason"] = "collector_failure"
        manifest["collection_status"] = "interrupted"
        manifest["collection_completed_at_utc"] = None
        manifest["collector_exit_code"] = 1
        if process is not None:
            try:
                manifest["process_exit_code"] = process.wait(timeout=1.0)
                manifest["process_completed_at_utc"] = utc_now()
            except Exception:
                manifest["process_exit_code"] = None
        for thread in threads:
            thread.join(timeout=max(0.1, kill_grace_seconds + 0.5))
        if any(thread.is_alive() for thread in threads) and process is not None:
            try:
                assert process.stdout is not None and process.stderr is not None
                process.stdout.close()
                process.stderr.close()
            except OSError:
                pass
            for thread in threads:
                thread.join(timeout=0.25)
        _finalize_files(evidence, manifest, stdout_state, stderr_state, maximum_stderr_bytes)
        manifest["capture_finished_at_utc"] = utc_now()
        try:
            write_manifest(evidence, manifest)
        except Exception:
            pass
        return 1, manifest


def build_parser() -> argparse.ArgumentParser:
    parser = SafeArgumentParser(
        prog="collect_inspection_evidence.py",
        description="Capture one bounded ReviewProof CLI invocation on Linux.",
    )
    parser.add_argument("--source-root", required=True)
    parser.add_argument("--executable", required=True)
    parser.add_argument("--evidence-dir", required=True)
    parser.add_argument("--authorize-execution", action="store_true")
    parser.add_argument("--timeout-seconds", type=float, default=DEFAULT_TIMEOUT_SECONDS)
    parser.add_argument("--max-stdout-bytes", type=int, default=MAX_STDOUT_BYTES)
    parser.add_argument("--max-stderr-bytes", type=int, default=MAX_STDERR_BYTES)
    parser.add_argument("--kill-grace-seconds", type=float, default=DEFAULT_KILL_GRACE_SECONDS)
    parser.add_argument("arguments", nargs=argparse.REMAINDER)
    return parser


def main(argv: Sequence[str] | None = None) -> int:
    previous_handlers: dict[int, object] = {}
    _INTERRUPTED.clear()
    global _SIGNAL_NUMBER
    _SIGNAL_NUMBER = None
    for signum in (signal.SIGINT, signal.SIGTERM):
        try:
            previous_handlers[signum] = signal.signal(signum, _handle_signal)
        except (ValueError, OSError):
            pass
    try:
        parsed = build_parser().parse_args(argv)
        arguments = list(parsed.arguments)
        if arguments and arguments[0] == "--":
            arguments.pop(0)
        if not parsed.authorize_execution:
            raise RunnerError("execution_authorization_required")
        exit_code, manifest = run_capture(
            parsed.source_root,
            parsed.executable,
            parsed.evidence_dir,
            arguments,
            timeout_seconds=parsed.timeout_seconds,
            maximum_stdout_bytes=parsed.max_stdout_bytes,
            maximum_stderr_bytes=parsed.max_stderr_bytes,
            kill_grace_seconds=parsed.kill_grace_seconds,
            authorize_execution=True,
        )
        status = str(manifest["collection_status"]) if manifest else "interrupted"
        print(f"evidence capture finished; collection_status={status}; inspect manifest.json")
        return exit_code
    except RunnerError as error:
        print(f"evidence runner stopped ({error.code})", file=sys.stderr)
        return 2 if error.code == "execution_authorization_required" else 1
    except Exception:
        print("evidence runner stopped (collector_failure)", file=sys.stderr)
        return 1
    except SystemExit as exc:
        return int(exc.code) if isinstance(exc.code, int) else 2
    finally:
        for signum, handler in previous_handlers.items():
            try:
                signal.signal(signum, handler)  # type: ignore[arg-type]
            except (ValueError, OSError):
                pass


if __name__ == "__main__":
    raise SystemExit(main())
