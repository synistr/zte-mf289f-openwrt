#!/usr/bin/env bash
# Host-side offline verifier for ZTE MF289F OpenWrt initramfs-zImage.itb images.
#
# Checks compatibility with Vodafone DE B08 U-Boot 2012.07:
#   - Raw FIT magic (d00dfeed)
#   - Default Configuration: config@ap.dk04.1-c1
#   - Kernel Load Address / Entry Point: 0x80208000
#   - NO sha256 hash nodes (U-Boot 2012.07 only supports crc32/sha1/md5)
#   - Default kernel/FDT references, recomputed SHA-1 payload digests, and MF289F DT identity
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
command -v fdtget >/dev/null 2>&1 || { echo "ERROR: fdtget not found; install device-tree-compiler" >&2; exit 1; }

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
HASH_ALGOS="$(awk '/Hash algo:/ {print tolower($3)}' <<<"${DUMP_OUT}" | sort -u)"
[[ -n "${HASH_ALGOS}" ]] || { echo "ERROR: FIT contains no hash nodes" >&2; exit 1; }
for algo in ${HASH_ALGOS}; do
    case "${algo}" in
        crc32|sha1|md5) ;;
        *) echo "ERROR: FIT contains unsupported hash algorithm '${algo}' for DE B08 U-Boot 2012.07" >&2; exit 1 ;;
    esac
done
if grep -q "Init Ramdisk:" <<<"${DUMP_OUT}"; then
    echo "ERROR: FIT contains an external Init Ramdisk node. DE B08 U-Boot 2012.07 ft_board_setup()" >&2
    echo "       can overwrite tail bytes of small ramdisk-1 overlays. Refusing unsafe image." >&2
    exit 1
fi

grep -q "^ Image 0 (kernel-1)$" <<<"${DUMP_OUT}" || { echo "ERROR: FIT image 0 is not kernel-1" >&2; exit 1; }
grep -q "^ Image 1 (fdt-1)$" <<<"${DUMP_OUT}" || { echo "ERROR: FIT image 1 is not fdt-1" >&2; exit 1; }
grep -q "^  Kernel:[[:space:]]*kernel-1$" <<<"${DUMP_OUT}" || { echo "ERROR: Default configuration does not select kernel-1" >&2; exit 1; }
grep -q "^  FDT:[[:space:]]*fdt-1$" <<<"${DUMP_OUT}" || { echo "ERROR: Default configuration does not select fdt-1" >&2; exit 1; }

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/mf289f-fit-verify.XXXXXX")"
trap 'rm -rf "${TMP_DIR}"' EXIT
dumpimage -T flat_dt -p 0 -o "${TMP_DIR}/kernel" "${ITB_PATH}" >/dev/null 2>&1
dumpimage -T flat_dt -p 1 -o "${TMP_DIR}/fdt" "${ITB_PATH}" >/dev/null 2>&1

sha1_file() {
    if command -v sha1sum >/dev/null 2>&1; then
        sha1sum "$1" | awk '{print $1}'
    else
        shasum -a 1 "$1" | awk '{print $1}'
    fi
}
command -v sha1sum >/dev/null 2>&1 || command -v shasum >/dev/null 2>&1 || {
    echo "ERROR: neither sha1sum nor shasum found" >&2
    exit 1
}
image_block() {
    awk -v wanted="$1" '
        $0 ~ "^ Image " wanted " " { active=1 }
        active && $0 ~ "^ Image [0-9]+ " && $0 !~ "^ Image " wanted " " { exit }
        active { print }
    ' <<<"${DUMP_OUT}"
}
expected_sha1() {
    awk '/Hash algo:[[:space:]]+sha1$/ { getline; if ($1 == "Hash" && $2 == "value:") { print tolower($3); exit } }'
}
KERNEL_SHA1_EXPECTED="$(image_block 0 | expected_sha1)"
FDT_SHA1_EXPECTED="$(image_block 1 | expected_sha1)"
[[ "${KERNEL_SHA1_EXPECTED}" =~ ^[0-9a-f]{40}$ ]] || { echo "ERROR: kernel-1 has no valid SHA-1 hash" >&2; exit 1; }
[[ "${FDT_SHA1_EXPECTED}" =~ ^[0-9a-f]{40}$ ]] || { echo "ERROR: fdt-1 has no valid SHA-1 hash" >&2; exit 1; }
KERNEL_SHA1_ACTUAL="$(sha1_file "${TMP_DIR}/kernel")"
FDT_SHA1_ACTUAL="$(sha1_file "${TMP_DIR}/fdt")"
[[ "${KERNEL_SHA1_ACTUAL}" = "${KERNEL_SHA1_EXPECTED}" ]] || { echo "ERROR: kernel-1 SHA-1 digest mismatch" >&2; exit 1; }
[[ "${FDT_SHA1_ACTUAL}" = "${FDT_SHA1_EXPECTED}" ]] || { echo "ERROR: fdt-1 SHA-1 digest mismatch" >&2; exit 1; }

DT_MODEL="$(fdtget -t s "${TMP_DIR}/fdt" / model)"
DT_COMPATIBLE="$(fdtget -t s "${TMP_DIR}/fdt" / compatible)"
[[ "${DT_MODEL}" = "ZTE MF289F" ]] || { echo "ERROR: Device tree model is '${DT_MODEL}', expected 'ZTE MF289F'" >&2; exit 1; }
grep -qw 'zte,mf289f' <<<"${DT_COMPATIBLE}" || { echo "ERROR: Device tree compatible is '${DT_COMPATIBLE}', expected zte,mf289f" >&2; exit 1; }

echo "Image  : ${ITB_PATH}"
echo "Size   : ${ITB_SIZE} bytes (requires ${NEEDED_LEBS} UBI LEBs of ${EXPECTED_LEB_SIZE} B)"
echo "MD5    : ${ITB_MD5}"
echo "SHA256 : ${ITB_SHA256}"
echo "Status : PASS (MF289F DT, selected kernel/FDT SHA-1 verified, d00dfeed, config@ap.dk04.1-c1, 0x80208000, crc32/sha1/md5 only, no ramdisk-1)"
