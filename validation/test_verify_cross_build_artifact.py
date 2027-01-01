"""Synthetic headers for the five Go cross-build targets. No artifact is run."""

import struct
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

CHECKER = Path(__file__).with_name("verify_cross_build_artifact.py")


def elf(machine):
    data = bytearray(128)
    data[:7] = b"\x7fELF\x02\x01\x01"
    struct.pack_into("<HHI", data, 16, 2, machine, 1)
    struct.pack_into("<QQ", data, 24, 120, 64)
    struct.pack_into("<HHH", data, 52, 64, 56, 1)
    struct.pack_into("<II", data, 64, 1, 5)
    struct.pack_into("<QQ", data, 96, 128, 128)
    return data


def macho(cpu):
    data = bytearray(112)
    struct.pack_into("<6I", data, 0, 0xFEEDFACF, cpu, 0, 2, 1, 72)
    struct.pack_into("<II", data, 32, 0x19, 72)
    struct.pack_into("<Q", data, 80, 112)
    struct.pack_into("<II", data, 88, 7, 5)
    return data


def pe():
    data = bytearray(512)
    data[:2] = b"MZ"
    struct.pack_into("<I", data, 60, 128)
    struct.pack_into("<4sHH", data, 128, b"PE\0\0", 0x8664, 1)
    struct.pack_into("<HHH", data, 148, 240, 0x22, 0x20B)
    struct.pack_into("<II", data, 408, 64, 448)
    struct.pack_into("<I", data, 428, 0x60000020)
    return data


TARGETS = {
    "linux-amd64": elf(62),
    "linux-arm64": elf(183),
    "darwin-amd64": macho(0x01000007),
    "darwin-arm64": macho(0x0100000C),
    "windows-amd64.exe": pe(),
}


class ArtifactTests(unittest.TestCase):
    def check(self, target, data, expected=1, name=None):
        os_name, arch = target.removesuffix(".exe").split("-")
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / (name or f"gh-reviewproof-{target}")
            path.write_bytes(data)
            result = subprocess.run(
                [sys.executable, "-B", str(CHECKER), "--path", str(path),
                 "--goos", os_name, "--goarch", arch],
                capture_output=True, text=True, timeout=10,
            )
        self.assertEqual(result.returncode, expected, result)
        self.assertNotIn("Traceback", result.stderr)
        if expected:
            self.assertFalse(result.stdout)
            self.assertTrue(result.stderr)
        else:
            self.assertFalse(result.stderr)
            self.assertIn("not executed natively", result.stdout)

    def test_matrix(self):
        for target, data in TARGETS.items():
            with self.subTest(target=target):
                self.check(target, data, 0)

    def test_truncation(self):
        for target, data in TARGETS.items():
            for length in (0, 8, 20, 134, len(data) - 1):
                if length < len(data):
                    with self.subTest(target=target, length=length):
                        self.check(target, data[:length])

    def test_invalid_headers(self):
        for target, offset, value in (
            ("linux-amd64", 5, 2), ("linux-amd64", 16, 1),
            ("linux-amd64", 24, 200), ("linux-amd64", 40, 120),
            ("linux-arm64", 32, 255), ("linux-arm64", 68, 4),
            ("darwin-amd64", 12, 6), ("darwin-arm64", 36, 0),
            ("darwin-arm64", 92, 1), ("windows-amd64.exe", 60, 255),
            ("windows-amd64.exe", 151, 0x20), ("windows-amd64.exe", 153, 1),
            ("windows-amd64.exe", 431, 0x40), ("windows-amd64.exe", 132, 0),
        ):
            with self.subTest(target=target, offset=offset):
                data = TARGETS[target].copy()
                data[offset] = value
                self.check(target, data)

    def test_architecture_and_name(self):
        self.check("linux-amd64", elf(183))
        self.check("darwin-amd64", macho(0x0100000C))
        self.check("windows-amd64.exe", pe(), name="gh-reviewproof-windows-amd64")
        self.check("windows-arm64.exe", pe(), 2)
