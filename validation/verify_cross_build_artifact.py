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


def check_range(data: bytes, offset: int, size: int) -> None:
    if offset + size > len(data):
        raise ValueError("artifact ends before the declared file range")


def verify_elf(data: bytes, arch: str) -> None:
    # The approved Go targets both use little-endian ELF64.
    if len(data) < 64 or data[:7] != b"\x7fELF\x02\x01\x01":
        raise ValueError("expected a little-endian ELF64 header")
    kind, machine, version = struct.unpack_from("<HHI", data, 16)
    if kind not in (2, 3) or version != 1 or machine != {"amd64": 62, "arm64": 183}[arch]:
        raise ValueError(f"expected an ELF executable or PIE for {arch}")
    entry, table, sections = struct.unpack_from("<QQQ", data, 24)
    if not entry:
        raise ValueError("missing ELF entry point")
    section_stride, section_count = struct.unpack_from("<HH", data, 58)
    if sections or section_count:
        if sections < 64 or section_stride != 64 or not section_count:
            raise ValueError("invalid or unsupported ELF section table")
        check_range(data, sections, section_stride * section_count)
    header, stride, count = struct.unpack_from("<HHH", data, 52)
    if header != 64 or table < header or stride != 56:
        raise ValueError("invalid ELF program header layout")
    check_range(data, table, count * stride)
    executable = False
    for pos in range(table, table + count * stride, stride):
        segment, flags, offset, address = struct.unpack_from("<IIQQ", data, pos)
        size = struct.unpack_from("<Q", data, pos + 32)[0]
        if size:
            check_range(data, offset, size)
            if segment == 1 and flags & 1 and address <= entry < address + size:  # PT_LOAD, PF_X
                executable = True
    if not executable:
        raise ValueError("ELF entry point outside executable load segments")


def verify_macho(data: bytes, arch: str) -> None:
    if len(data) < 32 or data[:4] != b"\xcf\xfa\xed\xfe":
        raise ValueError("expected a little-endian Mach-O 64 header")
    cpu, _, kind, count, size = struct.unpack_from("<5I", data, 4)
    if kind != 2 or cpu != {"amd64": 0x01000007, "arm64": 0x0100000C}[arch]:
        raise ValueError(f"expected a Mach-O executable for {arch}")
    pos = 32
    end = pos + size
    check_range(data, pos, size)
    executable = False
    for _ in range(count):
        if pos + 8 > end:
            raise ValueError("missing Mach-O load command")
        command, length = struct.unpack_from("<II", data, pos)
        if length < 8 or length % 8 or pos + length > end:
            raise ValueError("invalid Mach-O load command length")
        if command == 0x19:  # LC_SEGMENT_64
            if length < 72:
                raise ValueError("short Mach-O segment command")
            offset, file_size, _, protection, sections = struct.unpack_from("<QQIII", data, pos + 40)
            if length != 72 + 80 * sections:
                raise ValueError("invalid Mach-O section count")
            if file_size:
                check_range(data, offset, file_size)
                if protection & 4:  # VM_PROT_EXECUTE
                    executable = True
        pos += length
    if pos != end or not executable:
        raise ValueError("inconsistent Mach-O commands or missing executable segment")


def verify_pe(data: bytes, arch: str) -> None:
    if len(data) < 64 or data[:2] != b"MZ":
        raise ValueError("missing DOS header")
    pe = struct.unpack_from("<I", data, 60)[0]
    check_range(data, pe, 24)
    if pe < 64 or data[pe:pe + 4] != b"PE\0\0":
        raise ValueError("invalid PE signature")
    machine, count, size, flags = struct.unpack_from("<HH12xHH", data, pe + 4)
    if arch != "amd64" or machine != 0x8664 or not flags & 2 or flags & 0x2000:
        raise ValueError("expected an amd64 PE executable, excluding DLLs")
    optional = pe + 24
    check_range(data, optional, size)
    if size < 112 or data[optional:optional + 2] != b"\x0b\x02":
        raise ValueError("missing PE32+ optional header")
    table = optional + size
    check_range(data, table, count * 40)
    executable = False
    for pos in range(table, table + count * 40, 40):
        raw_size, offset, characteristics = struct.unpack_from("<II12xI", data, pos + 16)
        if raw_size:
            check_range(data, offset, raw_size)
            if characteristics & 0x20000000:  # IMAGE_SCN_MEM_EXECUTE
                executable = True
    if not executable:
        raise ValueError("missing executable PE section")


def verify_header(path: Path, goos: str, goarch: str) -> None:
    verifier = {"linux": verify_elf, "darwin": verify_macho, "windows": verify_pe}[goos]
    verifier(path.read_bytes(), goarch)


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
