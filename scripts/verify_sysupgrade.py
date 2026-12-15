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
   - Recomputes every selected kernel/FDT hash value
4. root is a valid SquashFS ('hsqs') image containing the required LAN, SSH,
   Wi-Fi, sysupgrade and QMI packages and critical files
5. Sizes fit safely inside mtd17 (29 MiB) with >= 10 MiB headroom for UBI + rootfs_data
6. With --custom, verifies the documented package selection, release and first-boot script.
   The base check also validates the first-boot script when present.
"""

from __future__ import annotations

import argparse
import gzip
import hashlib
import io
import os
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import zlib
from pathlib import Path

ALLOWED_UBOOT_HASHES = {"crc32", "sha1", "md5"}
EXPECTED_LOAD_ENTRY = "0x80208000"
EXPECTED_DEFAULT_CONFIG = "config@ap.dk04.1-c1"
MTD17_SIZE = 0x1D00000  # 30,408,704 bytes (29 MiB)
MIN_HEADROOM = 10 * 1024 * 1024  # 10 MiB
MAX_IMAGE_BYTES = 32 * 1024 * 1024
MAX_EXPANDED_ARCHIVE_BYTES = 64 * 1024 * 1024
CUSTOM_RELEASES = {"24.10.8": "opkg", "25.12.6": "apk-mbedtls"}
# Both MF289F profiles require the same device packages. The base check also
# accepts alternative providers, while the documented selection requests these.
PROFILE_SELECTION = {
    "ath10k-firmware-qca4019-ct", "ath10k-firmware-qca9984-ct", "dnsmasq",
    "kmod-ath10k-ct", "odhcpd-ipv6only", "wpad-basic-mbedtls",
}
CUSTOM_ADDITIONS = {
    "luci", "luci-ssl", "luci-app-attendedsysupgrade", "owut",
    "kmod-usb-net-cdc-ether", "kmod-usb-net-cdc-mbim", "kmod-usb-net-cdc-ncm",
    "kmod-usb-net-rndis", "umbim", "wwan", "comgt", "luci-proto-qmi",
    "luci-proto-mbim", "luci-proto-ncm", "sms-tool", "ubi-utils", "picocom",
    "usbutils", "curl", "nano", "watchcat", "luci-app-watchcat",
}
PACKAGE_ALIASES = {
    "libgcc": "libgcc1", "libustream-mbedtls": "libustream-mbedtls20201210",
    "nftables": "nftables-json",
}
SERVICES = ("boot", "network", "firewall", "dnsmasq", "dropbear", "wpad")
ARM_PROGRAMS = {
    "bin/busybox", "bin/ubus", "lib/libc.so", "sbin/init", "sbin/procd", "sbin/ubusd",
    "sbin/uci", "sbin/netifd", "sbin/uqmi", "usr/sbin/dropbear", "usr/sbin/dnsmasq", "usr/sbin/wpad",
}
STARTUP_SCRIPTS = {
    "etc/preinit", "etc/rc.common", "sbin/wifi", "sbin/sysupgrade", "usr/libexec/validate_firmware_image",
    *(f"etc/init.d/{service}" for service in SERVICES),
}
CRITICAL_ROOTFS_FILES = {
    *ARM_PROGRAMS, *STARTUP_SCRIPTS,
    "etc/board.d/02_network", "etc/openwrt_release", "etc/config/dhcp",
    "etc/config/dropbear", "etc/inittab", "lib/upgrade/platform.sh",
    *(f"lib/firmware/ath10k/{radio}/hw1.0/{name}" for radio in ("QCA4019", "QCA9984")
      for name in ("board-2.bin", "firmware-5.bin")),
}
REQUIRED_PACKAGES = (
    *((pkg, {pkg}, None) for pkg in (
        "ca-bundle", "kmod-leds-gpio", "kmod-nft-offload", "ppp", "ppp-mod-pppoe", "uboot-envtools",
        "urandom-seed", "urngd", "wifi-scripts",
    )),
    *((pkg, {pkg, alias}, None) for pkg, alias in PACKAGE_ALIASES.items()),
    ("base-files", {"base-files"}, None),
    ("busybox", {"busybox"}, None),
    ("kernel", {"kernel"}, None),
    ("libc", {"libc"}, None),
    ("logd", {"logd"}, None),
    ("netifd", {"netifd"}, None),
    ("dnsmasq", {"dnsmasq", "dnsmasq-full"}, None),
    ("dropbear", {"dropbear"}, None),
    ("firewall4", {"firewall4"}, None),
    ("fstools", {"fstools"}, None),
    ("mtd", {"mtd"}, None),
    ("procd", {"procd"}, None),
    ("procd-ujail", {"procd-ujail"}, None),
    ("ubus", {"ubus"}, None),
    ("ubusd", {"ubusd"}, None),
    ("uci", {"uci"}, None),
    ("uclient-fetch", {"uclient-fetch"}, None),
    ("odhcp6c", {"odhcp6c"}, None),
    ("odhcpd", {"odhcpd-ipv6only", "odhcpd"}, None),
    ("ath10k-board-qca4019", {"ath10k-board-qca4019"}, None),
    ("ath10k driver", {"kmod-ath10k-ct", "kmod-ath10k"}, None),
    ("QCA4019 firmware", {"ath10k-firmware-qca4019-ct", "ath10k-firmware-qca4019"}, None),
    ("QCA9984 firmware", {"ath10k-firmware-qca9984-ct", "ath10k-firmware-qca9984"}, None),
    ("WPA access-point service", set(), "wpad-"),
    ("kmod-gpio-button-hotplug", {"kmod-gpio-button-hotplug"}, None),
    ("kmod-usb-dwc3", {"kmod-usb-dwc3"}, None),
    ("kmod-usb-dwc3-qcom", {"kmod-usb-dwc3-qcom"}, None),
    ("kmod-usb3", {"kmod-usb3"}, None),
    ("kmod-usb-net-qmi-wwan", {"kmod-usb-net-qmi-wwan"}, None),
    ("kmod-usb-serial-option", {"kmod-usb-serial-option"}, None),
    ("uqmi", {"uqmi"}, None),
)


def md5_bytes(data: bytes) -> str:
    return hashlib.md5(data).hexdigest()


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def _digest_hex(algo: str, data: bytes) -> str:
    if algo == "crc32":
        return f"{zlib.crc32(data) & 0xFFFFFFFF:08x}"
    if algo == "sha1":
        return hashlib.sha1(data).hexdigest()
    if algo == "md5":
        return hashlib.md5(data).hexdigest()
    raise RuntimeError(f"Unsupported FIT hash algorithm: {algo}")


def check_fit_with_dumpimage(kernel_path: Path, work_dir: Path) -> str:
    if not shutil.which("dumpimage"):
        raise RuntimeError("dumpimage not found on host; install 'u-boot-tools'")
    if not shutil.which("fdtget"):
        raise RuntimeError("fdtget not found on host; install 'device-tree-compiler'")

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

    images: dict[str, dict[str, object]] = {}
    current: dict[str, object] | None = None
    pending_algo: str | None = None
    for line in out.splitlines():
        image_match = re.match(r"^ Image ([0-9]+) \(([^)]+)\)$", line)
        if image_match:
            current = {
                "index": int(image_match.group(1)),
                "name": image_match.group(2),
                "type": "",
                "hashes": [],
            }
            images[image_match.group(2)] = current
            pending_algo = None
            continue
        if current is None:
            continue
        description = re.match(r"^  Description:\s+(.+)$", line)
        if description and "description" not in current:
            current["description"] = description.group(1).strip()
            continue
        type_match = re.match(r"^  Type:\s+(.+)$", line)
        if type_match:
            current["type"] = type_match.group(1).strip()
            continue
        algo_match = re.match(r"^  Hash algo:\s+(\S+)$", line)
        if algo_match:
            pending_algo = algo_match.group(1).lower()
            continue
        value_match = re.match(r"^  Hash value:\s+([0-9a-fA-F]+)$", line)
        if value_match and pending_algo:
            hashes = current["hashes"]
            assert isinstance(hashes, list)
            hashes.append((pending_algo, value_match.group(1).lower()))
            pending_algo = None

    configurations: dict[str, dict[str, str]] = {}
    current_config: dict[str, str] | None = None
    for line in out.splitlines():
        config_match = re.match(r"^ Configuration [0-9]+ \(([^)]+)\)$", line)
        if config_match:
            current_config = {}
            configurations[config_match.group(1)] = current_config
            continue
        if current_config is None:
            continue
        ref_match = re.match(r"^  (Kernel|FDT|Init Ramdisk):\s+(\S+)$", line)
        if ref_match:
            current_config[ref_match.group(1)] = ref_match.group(2)

    selected = configurations.get(EXPECTED_DEFAULT_CONFIG)
    if selected is None:
        raise RuntimeError("Default FIT configuration details are missing")
    expected_types = {"Kernel": "Kernel Image", "FDT": "Flat Device Tree"}
    verified_hashes = 0
    selected_compatibles: set[str] = set()
    for role, expected_type in expected_types.items():
        name = selected.get(role)
        image = images.get(name or "")
        if not name or image is None or image["type"] != expected_type:
            raise RuntimeError(f"Default FIT configuration has invalid {role} reference: {name!r}")
        hashes = image["hashes"]
        assert isinstance(hashes, list)
        if not hashes:
            raise RuntimeError(f"Selected FIT {role} image {name!r} has no hash")
        payload_path = work_dir / f"fit-payload-{image['index']}"
        subprocess.run(
            ["dumpimage", "-T", "flat_dt", "-p", str(image["index"]), "-o", str(payload_path), str(kernel_path)],
            capture_output=True,
            text=True,
            check=True,
        )
        payload = payload_path.read_bytes()
        if role == "FDT":
            compat_proc = subprocess.run(
                ["fdtget", str(payload_path), "/", "compatible"],
                capture_output=True,
                text=True,
                check=True,
            )
            selected_compatibles = set(compat_proc.stdout.split())
            supported = selected_compatibles.intersection({"zte,mf289f", "zte,mf286d"})
            if supported != {"zte,mf289f"}:
                raise RuntimeError(
                    f"Default FIT FDT identifies {sorted(selected_compatibles)}, expected exactly zte,mf289f"
                )
        for algo, expected in hashes:
            actual = _digest_hex(algo, payload)
            if actual != expected:
                raise RuntimeError(
                    f"FIT {role} image {name!r} {algo} digest mismatch: got {actual}, expected {expected}"
                )
            verified_hashes += 1

    print(
        f"  [OK] FIT check passed: hashes={sorted(algos)} ({verified_hashes} selected payload hashes verified), "
        f"load/entry={EXPECTED_LOAD_ENTRY}, config={EXPECTED_DEFAULT_CONFIG}, compatible={sorted(selected_compatibles)}"
    )
    desc = str(images[selected["Kernel"]].get("description", ""))
    version = re.search(r"Linux-([0-9]+\.[0-9]+\.[0-9]+[a-zA-Z0-9._+-]*)$", desc)
    if not version:
        raise RuntimeError("Cannot determine kernel module directory from FIT")
    return version.group(1)


def _decompress_if_gzip(raw: bytes) -> bytes:
    if raw[:2] != b"\x1f\x8b":
        return raw
    chunks: list[bytes] = []
    total = 0
    with gzip.GzipFile(fileobj=io.BytesIO(raw), mode="rb") as gz:
        while True:
            chunk = gz.read(65536)
            if not chunk:
                break
            total += len(chunk)
            if total > MAX_EXPANDED_ARCHIVE_BYTES:
                raise RuntimeError(
                    f"Expanded gzip stream exceeds {MAX_EXPANDED_ARCHIVE_BYTES}-byte verification limit"
                )
            chunks.append(chunk)
    return b"".join(chunks)


def check_base_packages(packages: set[str], manager: str) -> None:
    manager_package = "apk-mbedtls" if manager == "apk" else "opkg"
    missing = [] if manager_package in packages else [manager_package]
    for label, alternatives, prefix in REQUIRED_PACKAGES:
        if packages.intersection(alternatives) or (prefix and any(name.startswith(prefix) for name in packages)):
            continue
        missing.append(label)
    if missing:
        raise RuntimeError(f"Root filesystem is missing required packages: {', '.join(sorted(missing))}")


def check_selection(packages: set[str], release: str, custom: str | None,
                    extra: tuple[str, ...]) -> None:
    required = set(extra)
    if any(not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._+-]{0,63}", name) for name in required):
        raise RuntimeError("Expected a package name without removal or version operators")
    if custom is not None:
        if custom not in CUSTOM_RELEASES or release != custom:
            raise RuntimeError(f"Expected custom OpenWrt {custom}, found {release}")
        required.update(PROFILE_SELECTION, CUSTOM_ADDITIONS, {CUSTOM_RELEASES[custom]})
    missing = sorted(name for name in required if name not in packages and PACKAGE_ALIASES.get(name) not in packages)
    if missing:
        raise RuntimeError(f"Missing selected packages: {', '.join(missing)}")
    if required:
        print(f"  [OK] Selected packages verified for OpenWrt {release}")


def check_defaults(path: Path, *, required: bool, expected: Path | None) -> None:
    if path.is_symlink():
        raise RuntimeError("Expected a regular 99-asu-defaults file")
    if not path.exists():
        if required or expected is not None:
            raise RuntimeError("Missing first-boot script 99-asu-defaults")
        print("  [INFO] No custom first-boot script")
        return
    if not path.is_file() or not 0 < path.stat().st_size <= MAX_IMAGE_BYTES:
        raise RuntimeError("Invalid first-boot script 99-asu-defaults")
    contents = path.read_bytes()
    if expected is not None and contents != expected.read_bytes():
        raise RuntimeError("First-boot script differs from the requested file")
    commands = [line for line in contents.splitlines() if line.strip() and not line.lstrip().startswith(b"#")]
    if not commands or b"\0" in contents:
        raise RuntimeError("Invalid or empty first-boot script")
    if any(b"CHANGE-ME-STRONG-WPA2-KEY" in line for line in commands):
        raise RuntimeError("Replace the placeholder WPA2 key in 99-asu-defaults")
    subprocess.run(["sh", "-n", str(path)], check=True, capture_output=True)
    print("  [OK] First-boot script present and syntax checked")


def audit_rootfs(root_path: Path, work_dir: Path, kernel_version: str, *,
                 custom: str | None = None, extra: tuple[str, ...] = ()) -> tuple[str, set[str], Path]:
    if not shutil.which("unsquashfs"):
        raise RuntimeError("unsquashfs not found on host; install 'squashfs-tools'")
    out_dir = work_dir / "squashfs-root"
    modules = {f"lib/modules/{kernel_version}/{name}.ko" for name in (
        "ath10k_core", "ath10k_pci", "dwc3", "dwc3-qcom", "qmi_wwan", "option",
    )}
    extract_paths = (
        "bin/sh", "lib/ld-musl-armhf.so.1", "etc/rc.d", *sorted(modules),
        "lib/apk/packages",
        "usr/lib/opkg/info",
        *sorted(CRITICAL_ROOTFS_FILES),
        "etc/uci-defaults/99-asu-defaults",
    )
    subprocess.run(
        ["unsquashfs", "-no-progress", "-no-xattrs", "-d", str(out_dir), str(root_path), *extract_paths],
        capture_output=True,
        text=True,
        check=True,
    )
    package_locations = (
        ("apk", out_dir / "lib/apk/packages"),
        ("opkg", out_dir / "usr/lib/opkg/info"),
    )
    manager = ""
    packages: set[str] = set()
    for candidate_manager, package_dir in package_locations:
        if package_dir.is_dir():
            if manager:
                raise RuntimeError("Ambiguous root filesystem contains both apk and opkg package records")
            manager = candidate_manager
            for entry in package_dir.glob("*.list"):
                if not entry.is_file() or entry.is_symlink() or entry.name == ".list":
                    raise RuntimeError(f"Invalid package metadata for {entry.name}")
                packages.add(entry.name.removesuffix(".list"))
    if not manager or not packages:
        raise RuntimeError("Installed apk/opkg package metadata is missing from the root filesystem")

    check_base_packages(packages, manager)

    for name in sorted(CRITICAL_ROOTFS_FILES | modules):
        file = out_dir / name
        if file.is_symlink() or not file.is_file() or not 0 < file.stat().st_size <= MAX_IMAGE_BYTES:
            raise RuntimeError(f"Missing or invalid critical file {name}")
        data = file.read_bytes()
        if not data.strip(b"\0 \r\n\t"):
            raise RuntimeError(f"Empty critical file {name}")
        if name in ARM_PROGRAMS or name in STARTUP_SCRIPTS:
            if not file.stat().st_mode & 0o100:
                raise RuntimeError(f"Required file is not executable: {name}")
        if name in ARM_PROGRAMS or name in modules:
            types = {1} if name in modules else {2, 3}
            if (len(data) < 52 or not data.startswith(b"\x7fELF\x01\x01\x01")
                    or data[18:20] != b"\x28\x00" or int.from_bytes(data[16:18], "little") not in types):
                raise RuntimeError(f"Expected an ARM ELF file at {name}")
        if name in STARTUP_SCRIPTS and (not data.startswith(b"#!") or not data.partition(b"\n")[2].strip()):
            raise RuntimeError(f"Invalid startup script {name}")
    if b"zte,mf289f" not in (out_dir / "etc/board.d/02_network").read_bytes():
        raise RuntimeError("Network setup for zte,mf289f missing")
    metadata = {}
    for line in (out_dir / "etc/openwrt_release").read_text().splitlines():
        key, _, val = line.partition("=")
        metadata[key] = val.strip("'\"")
    release = metadata.get("DISTRIB_RELEASE", "")
    if not release or metadata.get("DISTRIB_TARGET") != "ipq40xx/generic":
        raise RuntimeError("Missing release or incorrect target in etc/openwrt_release")
    if (release.startswith("24.10.") and manager != "opkg") or (release.startswith("25.12.") and manager != "apk"):
        raise RuntimeError(f"Unexpected {manager} package metadata for OpenWrt {release}")
    check_selection(packages, release, custom, extra)
    links = {"bin/sh": "bin/busybox", "lib/ld-musl-armhf.so.1": "lib/libc.so"}
    for service in SERVICES:
        matches = list((out_dir / "etc/rc.d").glob(f"S[0-9][0-9]{service}"))
        if len(matches) != 1:
            raise RuntimeError(f"Expected one startup link for {service}")
        links[str(matches[0].relative_to(out_dir))] = "etc/init.d/" + service
    for name, dest in links.items():
        link = out_dir / name
        if not link.is_symlink() or link.readlink().as_posix() not in {"/" + dest, os.path.relpath(dest, os.path.dirname(name))}:
            raise RuntimeError(f"Required link {name} does not point to {dest}")
    print(f"  [OK] rootfs : {manager}, {len(packages)} installed packages; required package/file set verified")
    return manager, packages, out_dir


def verify_sysupgrade(image_path: Path, *, custom: str | None = None, extra: tuple[str, ...] = (),
                      sha256: str | None = None, defaults: Path | None = None) -> None:
    if not image_path.is_file():
        raise FileNotFoundError(f"Image not found: {image_path}")

    with image_path.open("rb") as stream:
        raw = stream.read(MAX_IMAGE_BYTES + 1)
    if len(raw) > MAX_IMAGE_BYTES:
        raise RuntimeError(f"Image exceeds strict {MAX_IMAGE_BYTES}-byte size cap")
    img_md5 = md5_bytes(raw)
    img_sha256 = sha256_bytes(raw)
    if sha256 is not None and img_sha256 != sha256.lower():
        raise RuntimeError("Image SHA-256 differs from the expected digest")
    print(f"Image: {image_path}")
    print(f"  size   : {len(raw):,} bytes ({len(raw) / 1048576:.2f} MiB)")
    print(f"  md5    : {img_md5}")
    print(f"  sha256 : {img_sha256}")

    tar_raw = _decompress_if_gzip(raw)
    with tempfile.TemporaryDirectory(prefix="mf289f_verify_") as tmp:
        tmp_path = Path(tmp)
        with tarfile.open(fileobj=io.BytesIO(tar_raw), mode="r:") as tf:
            members = tf.getmembers()
            by_name: dict[str, list[tarfile.TarInfo]] = {}
            for member in members:
                norm = member.name.removeprefix("./")
                by_name.setdefault(norm, []).append(member)
            names = list(by_name.keys())
            expanded_size = sum(member.size for member in members if member.isfile())
            if expanded_size > MAX_EXPANDED_ARCHIVE_BYTES:
                raise RuntimeError(
                    f"Expanded archive members exceed {MAX_EXPANDED_ARCHIVE_BYTES}-byte verification limit"
                )
            if any(name.startswith("sysupgrade-zte_mf286d/") for name in names):
                raise RuntimeError("Archive mixes MF289F and MF286D profiles")
            required_members = [
                "sysupgrade-zte_mf289f/CONTROL",
                "sysupgrade-zte_mf289f/kernel",
                "sysupgrade-zte_mf289f/root",
            ]
            resolved: dict[str, tarfile.TarInfo] = {}
            for req in required_members:
                matches = by_name.get(req, [])
                if len(matches) != 1:
                    raise RuntimeError(f"Required archive member must occur exactly once: {req} (found {len(matches)})")
                member = matches[0]
                if not member.isfile() or member.size > MAX_IMAGE_BYTES:
                    raise RuntimeError(f"Required archive member is not a bounded regular file: {req}")
                resolved[req] = member

            control_f = tf.extractfile(resolved["sysupgrade-zte_mf289f/CONTROL"])
            kernel_f = tf.extractfile(resolved["sysupgrade-zte_mf289f/kernel"])
            root_f = tf.extractfile(resolved["sysupgrade-zte_mf289f/root"])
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
        kernel_version = check_fit_with_dumpimage(kpath, tmp_path)

        total_image_size = len(kernel) + len(root)
        margin = MTD17_SIZE - total_image_size
        if margin < MIN_HEADROOM:
            raise RuntimeError(f"Too little headroom in mtd17: {margin} bytes left")

        print(f"  [OK] kernel : {len(kernel):,} bytes ({len(kernel) / 1048576:.2f} MiB), md5={md5_bytes(kernel)}")
        print(f"  [OK] root   : {len(root):,} bytes ({len(root) / 1048576:.2f} MiB), md5={md5_bytes(root)}")
        print(f"  [OK] mtd17  : {margin / 1048576:.2f} MiB headroom remaining for UBI overhead + rootfs_data")

        rpath = tmp_path / "root"
        rpath.write_bytes(root)
        _, _, out_dir = audit_rootfs(rpath, tmp_path, kernel_version, custom=custom, extra=extra)
        check_defaults(out_dir / "etc/uci-defaults/99-asu-defaults", required=custom is not None, expected=defaults)

    if custom is not None:
        print(f"\nCustom MF289F profile checks passed for OpenWrt {custom}.")
    else:
        print("\nBase MF289F checks passed. Use --custom VERSION to check the documented custom profile.")


def main() -> int:
    ap = argparse.ArgumentParser(
        description="Verify an OpenWrt squashfs-sysupgrade.bin image for ZTE MF289F (DE B08 U-Boot 2012.07)."
    )
    ap.add_argument("image", type=Path, help="Path to openwrt-*-zte_mf289f-squashfs-sysupgrade.bin")
    ap.add_argument("--custom", choices=CUSTOM_RELEASES, help="Require the guide's package set and first-boot script")
    ap.add_argument("--require-package", action="append", default=[], metavar="NAME",
                    help="Require an additional installed package (repeatable)")
    ap.add_argument("--sha256", help="Compare the image against this expected SHA-256")
    ap.add_argument("--defaults", type=Path, help="Compare the embedded first-boot script with this file byte for byte")
    args = ap.parse_args()
    try:
        verify_sysupgrade(args.image, custom=args.custom, extra=tuple(args.require_package),
                          sha256=args.sha256, defaults=args.defaults)
        return 0
    except (OSError, RuntimeError, subprocess.SubprocessError, tarfile.TarError, EOFError, zlib.error) as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
