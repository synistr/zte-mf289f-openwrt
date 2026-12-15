"""Offline regression tests for the standalone MF289F verifier."""
import contextlib
import gzip
import io
from pathlib import Path
import subprocess
import tempfile
import unittest

import verify_sysupgrade as verifier


def template(name):
    lines = (Path(__file__).resolve().parents[1] / "templates" / name).read_text().splitlines()
    return {line.strip() for line in lines if line.strip() and not line.startswith("#")}


PROFILE_24 = template("openwrt-24.10.8-packages.txt")
ADDITIONS = template("openwrt-25.12-addon-packages.txt")
# These two official MF289F profiles differ only in the package manager.
PROFILE_25 = (PROFILE_24 - {"opkg"}) | {"apk-mbedtls"}
DEPENDENCIES = {"busybox", "kernel", "procd", "ubus", "ubusd", "wifi-scripts"}


class StandaloneChecks(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.directory = Path(temp.name)
        self.defaults = self.directory / "99-asu-defaults"
        capture = contextlib.redirect_stdout(io.StringIO())
        capture.__enter__()
        self.addCleanup(capture.__exit__, None, None, None)

    def test_every_documented_package_is_required(self):
        self.assertEqual(ADDITIONS, verifier.CUSTOM_ADDITIONS)
        for version, manager, selection in [("24.10.8", "opkg", PROFILE_24), ("25.12.6", "apk", PROFILE_25)]:
            installed = selection | DEPENDENCIES
            verifier.check_base_packages(installed, manager)
            verifier.check_selection(installed, version, version, ())
            for name in selection:
                with self.subTest(version=version, omitted=name), self.assertRaises(RuntimeError):
                    verifier.check_base_packages(installed - {name}, manager)
                    verifier.check_selection(installed - {name}, version, version, ())

    def test_package_aliases_and_additional_requests(self):
        installed = (PROFILE_25 - {"libgcc", "libustream-mbedtls", "nftables"}) | DEPENDENCIES
        installed.update({"libgcc1", "libustream-mbedtls20201210", "nftables-json", "htop"})
        verifier.check_base_packages(installed, "apk")
        verifier.check_selection(installed, "25.12.6", "25.12.6", ("htop", "libgcc"))
        for item in ["missing-package", "-dropbear", "", "two names"]:
            with self.subTest(item=item), self.assertRaises(RuntimeError):
                verifier.check_selection(installed, "25.12.6", "25.12.6", (item,))
        with self.assertRaisesRegex(RuntimeError, "Expected custom"):
            verifier.check_selection(installed, "25.12.6", "24.10.8", ())

    def test_custom_build_and_base_image_are_distinct(self):
        installed = (PROFILE_25 | DEPENDENCIES) - {"watchcat", "luci-app-watchcat"}
        verifier.check_base_packages(installed, "apk")
        verifier.check_selection(installed, "25.12.6", None, ())
        with self.assertRaisesRegex(RuntimeError, "luci-app-watchcat, watchcat"):
            verifier.check_selection(installed, "25.12.6", "25.12.6", ())
        with self.assertRaisesRegex(RuntimeError, "dropbear"):
            verifier.check_base_packages(installed - {"dropbear"}, "apk")

    def test_profile_requires_the_selected_providers(self):
        alternate = (PROFILE_25 | DEPENDENCIES) - {"dnsmasq", "wpad-basic-mbedtls"}
        alternate.update({"dnsmasq-full", "wpad-openssl"})
        verifier.check_base_packages(alternate, "apk")
        with self.assertRaisesRegex(RuntimeError, "dnsmasq, wpad-basic-mbedtls"):
            verifier.check_selection(alternate, "25.12.6", "25.12.6", ())

    def test_first_boot_script(self):
        verifier.check_defaults(self.defaults, required=False, expected=None)
        with self.assertRaisesRegex(RuntimeError, "Missing first-boot"):
            verifier.check_defaults(self.defaults, required=True, expected=None)
        for script in [b"", b"#!/bin/sh\n# comment\n", b'WIFI_WPA2_KEY="CHANGE-ME-STRONG-WPA2-KEY"\n']:
            self.defaults.write_bytes(script)
            with self.assertRaises(RuntimeError):
                verifier.check_defaults(self.defaults, required=True, expected=None)
        self.defaults.write_bytes(b"if then\n")
        with self.assertRaises(subprocess.CalledProcessError):
            verifier.check_defaults(self.defaults, required=True, expected=None)

    def test_defaults_compare_bytes_and_ignore_placeholder_in_instructions(self):
        reference = self.directory / "requested"
        reference.write_bytes(b"#!/bin/sh\n# Replace CHANGE-ME-STRONG-WPA2-KEY\nexit 0\n")
        self.defaults.write_bytes(reference.read_bytes())
        verifier.check_defaults(self.defaults, required=True, expected=reference)
        self.defaults.write_bytes(b"exit 0\n")
        with self.assertRaisesRegex(RuntimeError, "differs"):
            verifier.check_defaults(self.defaults, required=True, expected=reference)

    def test_truncated_gzip_footer(self):
        compressed = gzip.compress(b"image")
        self.assertEqual(verifier._decompress_if_gzip(compressed), b"image")
        with self.assertRaises(EOFError):
            verifier._decompress_if_gzip(compressed[:-4])

    def test_digest_checked_before_parsing(self):
        image = self.directory / "sysupgrade.bin"
        image.write_bytes(b"image")
        with self.assertRaisesRegex(RuntimeError, "SHA-256"):
            verifier.verify_sysupgrade(image, sha256="0" * 64)


if __name__ == "__main__":
    unittest.main()
