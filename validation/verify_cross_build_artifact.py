#!/usr/bin/env python3
"""Check cross-compiled artifact name, suffix, and target binary header."""

from __future__ import annotations

import argparse
import struct
import sys
from pathlib import Path


def expected_name(goos: str, goarch: str) -> str:
    name = f"gh-reviewproof-{goos}-{goarch}"
    return name + (".exe" if goos == "windows" else "")


def verify_header(path: Path, goos: str, goarch: str) -> None:
    data = path.read_bytes()
    if goos == "linux":
        if len(data) < 20 or data[:4] != b"\x7fELF" or data[4] != 2:
            raise ValueError("artifact is not a 64-bit ELF executable")
        byte_order = "<" if data[5] == 1 else ">" if data[5] == 2 else None
        if byte_order is None:
            raise ValueError("artifact has an invalid ELF byte order")
        machine = struct.unpack_from(f"{byte_order}H", data, 18)[0]
        expected_machine = {"amd64": 62, "arm64": 183}[goarch]
        if machine != expected_machine:
            raise ValueError(f"ELF machine code {machine} does not match {goarch}")
        return

    if goos == "darwin":
        if len(data) < 8 or data[:4] not in (b"\xcf\xfa\xed\xfe", b"\xfe\xed\xfa\xcf"):
            raise ValueError("artifact is not a 64-bit Mach-O executable")
        byte_order = "<" if data[:4] == b"\xcf\xfa\xed\xfe" else ">"
        cpu_type = struct.unpack_from(f"{byte_order}I", data, 4)[0]
        expected_cpu = {"amd64": 0x01000007, "arm64": 0x0100000C}[goarch]
        if cpu_type != expected_cpu:
            raise ValueError(f"Mach-O CPU type {cpu_type:#x} does not match {goarch}")
        return

    if goos == "windows":
        if len(data) < 64 or data[:2] != b"MZ":
            raise ValueError("artifact does not have a Windows PE header")
        pe_offset = struct.unpack_from("<I", data, 0x3C)[0]
        if len(data) < pe_offset + 6 or data[pe_offset : pe_offset + 4] != b"PE\0\0":
            raise ValueError("artifact has an invalid Windows PE signature")
        machine = struct.unpack_from("<H", data, pe_offset + 4)[0]
        expected_machine = {"amd64": 0x8664}[goarch]
        if machine != expected_machine:
            raise ValueError(f"PE machine code {machine:#x} does not match {goarch}")
        return

    raise ValueError(f"unsupported target {goos}/{goarch}")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--path", required=True, type=Path)
    parser.add_argument("--goos", required=True, choices=("linux", "darwin", "windows"))
    parser.add_argument("--goarch", required=True, choices=("amd64", "arm64"))
    args = parser.parse_args()
    if (args.goos, args.goarch) == ("windows", "arm64"):
        parser.error("windows/arm64 is not one of the approved cross-build targets")
    expected = expected_name(args.goos, args.goarch)
    if args.path.name != expected:
        print(f"artifact name mismatch: got {args.path.name!r}, want {expected!r}", file=sys.stderr)
        return 1
    if not args.path.is_file() or args.path.stat().st_size == 0:
        print("cross-build artifact is missing or empty", file=sys.stderr)
        return 1
    try:
        verify_header(args.path, args.goos, args.goarch)
    except (OSError, ValueError, KeyError) as error:
        print(f"cross-build artifact check failed: {error}", file=sys.stderr)
        return 1
    print(
        f"cross-build artifact verified: {args.goos}/{args.goarch} {expected} "
        "(cross-compilation; not executed natively)"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
