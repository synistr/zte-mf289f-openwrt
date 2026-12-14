#!/usr/bin/env bash
# Host-side offline verifier for ZTE MF289F OpenWrt initramfs-zImage.itb images.
#
# Checks compatibility with Vodafone DE B08 U-Boot 2012.07:
#   - Raw FIT magic (d00dfeed)
#   - Default Configuration: config@ap.dk04.1-c1
#   - Kernel Load Address / Entry Point: 0x80208000
#   - NO sha256 hash nodes (U-Boot 2012.07 only supports crc32/sha1/md5)
#   - Default kernel/FDT references, recomputed payload digests (crc32/sha1/md5), and MF289F DT identity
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

md5_file() {
    if command -v md5sum >/dev/null 2>&1; then
        md5sum "$1" | awk '{print $1}'
    else
        md5 -q "$1"
    fi
}

ITB_SIZE="$(wc -c < "${ITB_PATH}" | tr -d '[:space:]')"
if command -v md5sum >/dev/null 2>&1 || command -v md5 >/dev/null 2>&1; then
    ITB_MD5="$(md5_file "${ITB_PATH}")"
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

config_block() {
    awk -v wanted="($1)" '
        $0 ~ /^ Configuration [0-9]+ \(/ && substr($0, index($0, "(")) == wanted { active=1; next }
        active && ($0 ~ /^ Configuration [0-9]+ / || $0 ~ /^ Image [0-9]+ /) { exit }
        active { print }
    ' <<<"${DUMP_OUT}"
}

image_index_by_name() {
    awk -v wanted="($1)" '
        $0 ~ /^ Image [0-9]+ \(/ && substr($0, index($0, "(")) == wanted { print $2; exit }
    ' <<<"${DUMP_OUT}"
}

image_block() {
    awk -v wanted="$1" '
        $0 ~ "^ Image " wanted " " { active=1 }
        active && ($0 ~ "^ Image [0-9]+ " || $0 ~ "^ Configuration [0-9]+ ") && $0 !~ "^ Image " wanted " " { exit }
        active { print }
    ' <<<"${DUMP_OUT}"
}

DEFAULT_CFG_BLOCK="$(config_block "config@ap.dk04.1-c1")"
[[ -n "${DEFAULT_CFG_BLOCK}" ]] || { echo "ERROR: Configuration block 'config@ap.dk04.1-c1' missing" >&2; exit 1; }
SELECTED_KERNEL="$(awk '/^  Kernel:[[:space:]]+/ { print $2; exit }' <<<"${DEFAULT_CFG_BLOCK}")"
SELECTED_FDT="$(awk '/^  FDT:[[:space:]]+/ { print $2; exit }' <<<"${DEFAULT_CFG_BLOCK}")"
[[ -n "${SELECTED_KERNEL}" ]] || { echo "ERROR: Default configuration 'config@ap.dk04.1-c1' does not select a Kernel image" >&2; exit 1; }
[[ -n "${SELECTED_FDT}" ]] || { echo "ERROR: Default configuration 'config@ap.dk04.1-c1' does not select an FDT image" >&2; exit 1; }

KERNEL_IDX="$(image_index_by_name "${SELECTED_KERNEL}")"
FDT_IDX="$(image_index_by_name "${SELECTED_FDT}")"
[[ -n "${KERNEL_IDX}" ]] || { echo "ERROR: Selected kernel image '${SELECTED_KERNEL}' not found in FIT" >&2; exit 1; }
[[ -n "${FDT_IDX}" ]] || { echo "ERROR: Selected FDT image '${SELECTED_FDT}' not found in FIT" >&2; exit 1; }
image_block "${KERNEL_IDX}" | grep -q "^  Type:[[:space:]]*Kernel Image$" || { echo "ERROR: Selected image '${SELECTED_KERNEL}' is not a Kernel Image" >&2; exit 1; }
image_block "${FDT_IDX}" | grep -q "^  Type:[[:space:]]*Flat Device Tree$" || { echo "ERROR: Selected image '${SELECTED_FDT}' is not a Flat Device Tree" >&2; exit 1; }

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/mf289f-fit-verify.XXXXXX")"
trap 'rm -rf "${TMP_DIR}"' EXIT
dumpimage -T flat_dt -p "${KERNEL_IDX}" -o "${TMP_DIR}/kernel" "${ITB_PATH}" >/dev/null 2>&1
dumpimage -T flat_dt -p "${FDT_IDX}" -o "${TMP_DIR}/fdt" "${ITB_PATH}" >/dev/null 2>&1

sha1_file() {
    if command -v sha1sum >/dev/null 2>&1; then
        sha1sum "$1" | awk '{print $1}'
    else
        shasum -a 1 "$1" | awk '{print $1}'
    fi
}
crc32_file() {
    if command -v python3 >/dev/null 2>&1; then
        python3 -c 'import sys, zlib; f = open(sys.argv[1], "rb"); data = f.read(); f.close(); print(f"{zlib.crc32(data) & 0xFFFFFFFF:08x}")' "$1"
    elif command -v gzip >/dev/null 2>&1 && command -v od >/dev/null 2>&1; then
        gzip -1 -c "$1" | tail -c 8 | od -An -tx1 | tr -s ' \n' ' ' | awk '{printf "%s%s%s%s\n", $4, $3, $2, $1}'
    else
        echo "ERROR: neither python3 nor gzip+od found for CRC32 verification" >&2
        exit 1
    fi
}
command -v sha1sum >/dev/null 2>&1 || command -v shasum >/dev/null 2>&1 || {
    echo "ERROR: neither sha1sum nor shasum found" >&2
    exit 1
}

extract_hashes() {
    awk '
        /^  Hash algo:[[:space:]]+/ {
            algo = tolower($3)
            if (getline <= 0 || $1 != "Hash" || $2 != "value:" || $3 !~ /^[0-9a-fA-F]+$/) {
                print "INVALID " algo
                next
            }
            print algo " " tolower($3)
        }
    '
}

VERIFIED_HASH_COUNT=0
verify_image_hashes() {
    local label="$1"
    local idx="$2"
    local payload="$3"
    local pairs
    pairs="$(image_block "${idx}" | extract_hashes)"
    [[ -n "${pairs}" ]] || { echo "ERROR: ${label} has no hash nodes" >&2; exit 1; }
    local algo expected actual
    while read -r algo expected; do
        [[ -n "${algo}" ]] || continue
        case "${algo}" in
            crc32)
                [[ "${expected}" =~ ^[0-9a-f]{8}$ ]] || { echo "ERROR: ${label} has invalid CRC32 hash '${expected}'" >&2; exit 1; }
                actual="$(crc32_file "${payload}")"
                ;;
            sha1)
                [[ "${expected}" =~ ^[0-9a-f]{40}$ ]] || { echo "ERROR: ${label} has invalid SHA-1 hash '${expected}'" >&2; exit 1; }
                actual="$(sha1_file "${payload}")"
                ;;
            md5)
                [[ "${expected}" =~ ^[0-9a-f]{32}$ ]] || { echo "ERROR: ${label} has invalid MD5 hash '${expected}'" >&2; exit 1; }
                actual="$(md5_file "${payload}")"
                ;;
            *)
                echo "ERROR: ${label} has invalid or unsupported hash node (${algo} ${expected})" >&2
                exit 1
                ;;
        esac
        [[ "${actual}" = "${expected}" ]] || {
            echo "ERROR: ${label} ${algo} digest mismatch (got ${actual}, expected ${expected})" >&2
            exit 1
        }
        VERIFIED_HASH_COUNT=$((VERIFIED_HASH_COUNT + 1))
    done <<<"${pairs}"
}

verify_image_hashes "${SELECTED_KERNEL}" "${KERNEL_IDX}" "${TMP_DIR}/kernel"
verify_image_hashes "${SELECTED_FDT}" "${FDT_IDX}" "${TMP_DIR}/fdt"

DT_MODEL="$(fdtget -t s "${TMP_DIR}/fdt" / model)"
DT_COMPATIBLE="$(fdtget -t s "${TMP_DIR}/fdt" / compatible)"
[[ "${DT_MODEL}" = "ZTE MF289F" ]] || { echo "ERROR: Device tree model is '${DT_MODEL}', expected 'ZTE MF289F'" >&2; exit 1; }
grep -qw 'zte,mf289f' <<<"${DT_COMPATIBLE}" || { echo "ERROR: Device tree compatible is '${DT_COMPATIBLE}', expected zte,mf289f" >&2; exit 1; }

echo "Image  : ${ITB_PATH}"
echo "Size   : ${ITB_SIZE} bytes (requires ${NEEDED_LEBS} UBI LEBs of ${EXPECTED_LEB_SIZE} B)"
echo "MD5    : ${ITB_MD5}"
echo "SHA256 : ${ITB_SHA256}"
echo "Status : PASS (MF289F DT, ${VERIFIED_HASH_COUNT} selected kernel/FDT hashes verified, d00dfeed, config@ap.dk04.1-c1, 0x80208000, crc32/sha1/md5 only, no ramdisk-1)"
