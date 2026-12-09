#!/usr/bin/env bash
# Host-side offline verifier for ZTE MF289F OpenWrt initramfs-zImage.itb images.
#
# Checks compatibility with Vodafone DE B08 U-Boot 2012.07:
#   - Raw FIT magic (d00dfeed)
#   - Default Configuration: config@ap.dk04.1-c1
#   - Kernel Load Address / Entry Point: 0x80208000
#   - NO sha256 hash nodes (U-Boot 2012.07 only supports crc32/sha1/md5)
#   - Rejects any external FIT ramdisk-1 (U-Boot ft_board_setup stack overwrite)

set -euo pipefail

if [[ $# -ne 1 ]]; then
    echo "Usage: $0 <openwrt-25.12.6-ipq40xx-generic-zte_mf289f-initramfs-zImage.itb>" >&2
    exit 2
fi

ITB_PATH="$1"
EXPECTED_LEB_SIZE=126976

[[ -f "${ITB_PATH}" ]] || { echo "ERROR: File not found: ${ITB_PATH}" >&2; exit 1; }
command -v dumpimage >/dev/null 2>&1 || { echo "ERROR: dumpimage not found; install u-boot-tools" >&2; exit 1; }

ITB_SIZE="$(wc -c < "${ITB_PATH}" | tr -d '[:space:]')"
if command -v md5sum >/dev/null 2>&1; then
    ITB_MD5="$(md5sum "${ITB_PATH}" | awk '{print $1}')"
elif command -v md5 >/dev/null 2>&1; then
    ITB_MD5="$(md5 -q "${ITB_PATH}")"
else
    echo "ERROR: neither md5sum nor md5 found" >&2
    exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then
    ITB_SHA256="$(sha256sum "${ITB_PATH}" | awk '{print $1}')"
elif command -v shasum >/dev/null 2>&1; then
    ITB_SHA256="$(shasum -a 256 "${ITB_PATH}" | awk '{print $1}')"
else
    echo "ERROR: neither sha256sum nor shasum found" >&2
    exit 1
fi
NEEDED_LEBS="$(( (ITB_SIZE + EXPECTED_LEB_SIZE - 1) / EXPECTED_LEB_SIZE ))"

FIT_MAGIC="$(dd if="${ITB_PATH}" bs=4 count=1 2>/dev/null | od -An -tx1 | tr -d ' \n')"
if [[ "${FIT_MAGIC}" != "d00dfeed" ]]; then
    echo "ERROR: Invalid FIT magic '${FIT_MAGIC}' (expected d00dfeed)" >&2
    exit 1
fi

DUMP_OUT="$(dumpimage -l "${ITB_PATH}" 2>&1)"

grep -q "Default Configuration: 'config@ap.dk04.1-c1'" <<<"${DUMP_OUT}" || {
    echo "ERROR: Missing Default Configuration 'config@ap.dk04.1-c1'" >&2
    exit 1
}
grep -q "Load Address: 0x80208000" <<<"${DUMP_OUT}" || {
    echo "ERROR: Missing Kernel Load Address 0x80208000" >&2
    exit 1
}
grep -q "Entry Point:  0x80208000" <<<"${DUMP_OUT}" || {
    echo "ERROR: Missing Kernel Entry Point 0x80208000" >&2
    exit 1
}
if grep -qi "sha256" <<<"${DUMP_OUT}"; then
    echo "ERROR: FIT contains sha256 hash node (UNSUPPORTED by DE B08 U-Boot 2012.07)" >&2
    exit 1
fi
if grep -q "Init Ramdisk:" <<<"${DUMP_OUT}"; then
    echo "ERROR: FIT contains an external Init Ramdisk node. DE B08 U-Boot 2012.07 ft_board_setup()" >&2
    echo "       can overwrite tail bytes of small ramdisk-1 overlays. Refusing unsafe image." >&2
    exit 1
fi

echo "Image  : ${ITB_PATH}"
echo "Size   : ${ITB_SIZE} bytes (requires ${NEEDED_LEBS} UBI LEBs of ${EXPECTED_LEB_SIZE} B)"
echo "MD5    : ${ITB_MD5}"
echo "SHA256 : ${ITB_SHA256}"
echo "Status : PASS (d00dfeed, config@ap.dk04.1-c1, 0x80208000, crc32/sha1/md5 only, no ramdisk-1)"
