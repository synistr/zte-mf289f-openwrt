#!/usr/bin/env python3
"""
Host-side offline verifier for ZTE MF289F OpenWrt squashfs-sysupgrade.bin images.

Verifies before transferring anything to the router:
1. Tar structure: sysupgrade-zte_mf289f/{CONTROL, kernel, root}
2. CONTROL matches BOARD=zte_mf289f
3. kernel is an unsigned FIT compatible with ZTE MF289F DE B08 U-Boot 2012.07:
   - Raw FIT magic 0xd00dfeed
   - Only crc32 / sha1 / md5 hash nodes (NO sha256!)
   - Load/Entry address == 0x80208000
   - Default config == config@ap.dk04.1-c1
4. root is a valid SquashFS ('hsqs') image
5. Sizes fit safely inside mtd17 (29 MiB) with >= 10 MiB headroom for UBI + rootfs_data
6. Checks whether custom /etc/uci-defaults/99-asu-defaults is included (if unsquashfs is installed)
   and warns if the placeholder password was left unchanged.
"""

from __future__ import annotations

import argparse
import hashlib
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
from pathlib import Path

ALLOWED_UBOOT_HASHES = {"crc32", "sha1", "md5"}
EXPECTED_LOAD_ENTRY = "0x80208000"
EXPECTED_DEFAULT_CONFIG = "config@ap.dk04.1-c1"
MTD17_SIZE = 0x1D00000  # 30,408,704 bytes (29 MiB)
MIN_HEADROOM = 10 * 1024 * 1024  # 10 MiB


def md5_bytes(data: bytes) -> str:
    return hashlib.md5(data).hexdigest()


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def check_fit_with_dumpimage(kernel_path: Path) -> None:
    if not shutil.which("dumpimage"):
        raise RuntimeError("dumpimage not found on host; install 'u-boot-tools'")

    proc = subprocess.run(
        ["dumpimage", "-l", str(kernel_path)],
        capture_output=True,
        text=True,
        check=True,
    )
    out = proc.stdout

    algos = set(re.findall(r"Hash algo:\s+(\S+)", out))
    if not algos:
        raise RuntimeError("No FIT hash algorithms found in kernel image")
    bad = algos - ALLOWED_UBOOT_HASHES
    if bad:
        raise RuntimeError(
            f"Unsupported FIT hash algorithm(s) for MF289F U-Boot 2012.07: {sorted(bad)}"
        )

    loads = set(re.findall(r"Load Address:\s+(0x[0-9a-fA-F]+)", out))
    entries = set(re.findall(r"Entry Point:\s+(0x[0-9a-fA-F]+)", out))
    if loads != {EXPECTED_LOAD_ENTRY} or entries != {EXPECTED_LOAD_ENTRY}:
        raise RuntimeError(
            f"Unexpected Load/Entry address: loads={loads}, entries={entries}, expected={EXPECTED_LOAD_ENTRY}"
        )

    m_cfg = re.search(r"Default Configuration:\s+'([^']+)'", out)
    if not m_cfg or m_cfg.group(1) != EXPECTED_DEFAULT_CONFIG:
        raise RuntimeError(
            f"Unexpected Default Configuration: {m_cfg.group(1) if m_cfg else None}, expected={EXPECTED_DEFAULT_CONFIG}"
        )

    print(
        f"  [OK] FIT check passed: hashes={sorted(algos)}, "
        f"load/entry={EXPECTED_LOAD_ENTRY}, config={EXPECTED_DEFAULT_CONFIG}"
    )


def verify_sysupgrade(image_path: Path) -> None:
    if not image_path.is_file():
        raise FileNotFoundError(f"Image not found: {image_path}")

    raw = image_path.read_bytes()
    img_md5 = md5_bytes(raw)
    img_sha256 = sha256_bytes(raw)
    print(f"Image: {image_path}")
    print(f"  size   : {len(raw):,} bytes ({len(raw) / 1048576:.2f} MiB)")
    print(f"  md5    : {img_md5}")
    print(f"  sha256 : {img_sha256}")

    with tempfile.TemporaryDirectory(prefix="mf289f_verify_") as tmp:
        tmp_path = Path(tmp)
        with tarfile.open(image_path, "r:*") as tf:
            names = tf.getnames()
            for req in [
                "sysupgrade-zte_mf289f/CONTROL",
                "sysupgrade-zte_mf289f/kernel",
                "sysupgrade-zte_mf289f/root",
            ]:
                if req not in names:
                    raise RuntimeError(f"Missing required archive member: {req}")

            control_f = tf.extractfile("sysupgrade-zte_mf289f/CONTROL")
            kernel_f = tf.extractfile("sysupgrade-zte_mf289f/kernel")
            root_f = tf.extractfile("sysupgrade-zte_mf289f/root")
            assert control_f is not None and kernel_f is not None and root_f is not None
            control = control_f.read().decode("utf-8", errors="replace")
            kernel = kernel_f.read()
            root = root_f.read()

        if "BOARD=zte_mf289f" not in control.splitlines():
            raise RuntimeError(f"CONTROL mismatch: {control!r}")
        print("  [OK] CONTROL verified: BOARD=zte_mf289f")

        if kernel[:4] != b"\xd0\x0d\xfe\xed":
            raise RuntimeError(f"kernel is not a raw FIT image (magic={kernel[:4].hex()})")
        if root[:4] != b"hsqs":
            raise RuntimeError(f"root is not a SquashFS image (magic={root[:4].hex()})")

        kpath = tmp_path / "kernel"
        kpath.write_bytes(kernel)
        check_fit_with_dumpimage(kpath)

        total_image_size = len(kernel) + len(root)
        margin = MTD17_SIZE - total_image_size
        if margin < MIN_HEADROOM:
            raise RuntimeError(f"Too little headroom in mtd17: {margin} bytes left")

        print(f"  [OK] kernel : {len(kernel):,} bytes ({len(kernel) / 1048576:.2f} MiB), md5={md5_bytes(kernel)}")
        print(f"  [OK] root   : {len(root):,} bytes ({len(root) / 1048576:.2f} MiB), md5={md5_bytes(root)}")
        print(f"  [OK] mtd17  : {margin / 1048576:.2f} MiB headroom remaining for UBI overhead + rootfs_data")

        if shutil.which("unsquashfs"):
            rpath = tmp_path / "root"
            rpath.write_bytes(root)
            listing = subprocess.run(
                ["unsquashfs", "-l", str(rpath)],
                capture_output=True,
                text=True,
                check=True,
            ).stdout
            has_defaults = "etc/uci-defaults/99-asu-defaults" in listing
            print(
                f"  [INFO] Custom Wi-Fi uci-defaults present: "
                f"{'YES (99-asu-defaults)' if has_defaults else 'NO (stock Wi-Fi off by default)'}"
            )
            if has_defaults:
                out_dir = tmp_path / "sq"
                subprocess.run(
                    ["unsquashfs", "-d", str(out_dir), str(rpath), "etc/uci-defaults/99-asu-defaults"],
                    capture_output=True,
                    text=True,
                    check=True,
                )
                script_text = (out_dir / "etc/uci-defaults/99-asu-defaults").read_text(
                    encoding="utf-8", errors="replace"
                )
                if "CHANGE-ME-STRONG-WPA2-KEY" in script_text:
                    print("  [WARN] Placeholder WPA2 key 'CHANGE-ME-STRONG-WPA2-KEY' is still present in 99-asu-defaults!")
                if shutil.which("sh"):
                    subprocess.run(
                        ["sh", "-n", str(out_dir / "etc/uci-defaults/99-asu-defaults")],
                        check=True,
                    )
                    print("  [OK] 99-asu-defaults passed 'sh -n' syntax check")

    print("\nALL OFFLINE CHECKS PASSED.")


def main() -> int:
    ap = argparse.ArgumentParser(
        description="Verify an OpenWrt squashfs-sysupgrade.bin image for ZTE MF289F (DE B08 U-Boot 2012.07)."
    )
    ap.add_argument("image", type=Path, help="Path to openwrt-*-zte_mf289f-squashfs-sysupgrade.bin")
    args = ap.parse_args()
    try:
        verify_sysupgrade(args.image)
        return 0
    except (OSError, RuntimeError, subprocess.SubprocessError) as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
