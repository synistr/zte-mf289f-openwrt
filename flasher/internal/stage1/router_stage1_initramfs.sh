#!/bin/sh
# On-router Stage-1 OpenWrt initramfs flasher for supported ZTE device profiles.
#
# Run this script directly ON the router (from /tmp/) only AFTER:
#   1. Completing a full verified read-only backup of mtd0..mtd19,
#   2. Confirming the running stock kernel uses raw FIT format (d00dfeed at offset 0),
#   3. Verifying the OpenWrt initramfs-zImage.itb on your PC with verify_initramfs.sh or mf289f-flasher.
#
# What this script touches:
#   - ONLY UBI volume ubi0_0 ("kernel") inside the profile's rootfs MTD.
#   - NEVER modifies ubi0_1 ("ubi_rootfs"), ART, mac, cfg-param, web, or a raw MTD device.
#
# Safety features:
#   - Default mode is --preflight (100% read-only).
#   - Enforces all 20 static MTD names, sizes, and erase sizes for the selected profile,
#     ubi0 attached to its rootfs MTD, readable bad_peb_count (warns if > 0 while still
#     verifying sufficient free LEBs), and raw FIT magic (d00dfeed) on stock ubi0_0.
#   - Backs up running stock ubi0_0 into RAM (/tmp/stock_kernel_backup.bin) and verifies
#     backup size & FIT magic before resizing.
#   - Verifies exact byte-for-byte MD5 read-back, upd_marker == 0, corrupted == 0 (up to 3 attempts).
#   - Automatically restores stock kernel from RAM (up to 3 attempts + MD5/marker check) on failure.
#   - Does NOT reboot automatically — you reboot manually only after seeing STAGE1_VERIFIED_OK.

set -eu

EXPECTED_LEB_SIZE=126976

MODE="preflight"
EXPECTED_MD5=""
IMG_PATH=""
PROFILE=""
ROOTFS_MTD=""
ART_MTD=""
MAC_MTD=""

usage() {
	cat <<EOF
Usage:
  $0 --profile <mf289f|mf286d> --preflight --md5 <EXPECTED_MD5> <PATH_TO_INITRAMFS_ITB>
  $0 --profile <mf289f|mf286d> --execute   --md5 <EXPECTED_MD5> <PATH_TO_INITRAMFS_ITB>
EOF
}

while [ $# -gt 0 ]; do
	case "$1" in
		--preflight) MODE="preflight"; shift ;;
		--execute)   MODE="execute"; shift ;;
		--profile)
			[ $# -ge 2 ] || { echo "FAIL: --profile requires a value" >&2; usage >&2; exit 2; }
			PROFILE="$2"
			shift 2
			;;
		--md5)
			[ $# -ge 2 ] || { echo "FAIL: --md5 requires a value" >&2; usage >&2; exit 2; }
			EXPECTED_MD5="$2"
			shift 2
			;;
		-h|--help)   usage; exit 0 ;;
		-*)          echo "Unknown option: $1" >&2; usage >&2; exit 2 ;;
		*)           IMG_PATH="$1"; shift ;;
	esac
done

[ -n "$PROFILE" ] && [ -n "$IMG_PATH" ] && [ -n "$EXPECTED_MD5" ] || { usage >&2; exit 2; }
[ -f "$IMG_PATH" ] || { echo "FAIL: Image not found: $IMG_PATH" >&2; exit 10; }

# --- 1. Hardware & exact MTD guards ---
check_mtd() {
	idx="$1"; size="$2"; erase="$3"; name="$4"
	if [ -n "${5:-}" ] && grep -q "^mtd${idx}: ${size} ${erase} \"$5\"$" /proc/mtd; then
		return 0
	fi
	grep -q "^mtd${idx}: ${size} ${erase} \"${name}\"$" /proc/mtd || {
		echo "FAIL: mtd${idx} layout mismatch (expected ${size}/${erase} '${name}')" >&2
		exit 13
	}
}

case "$PROFILE" in
	mf289f)
		ROOTFS_MTD=17; ART_MTD=9; MAC_MTD=10
		check_mtd 0 00040000 00010000 "0:SBL1"
		check_mtd 1 00020000 00010000 "0:MIBIB"
		check_mtd 2 00060000 00010000 "0:QSEE"
		check_mtd 3 00010000 00010000 "0:CDT"
		check_mtd 4 00010000 00010000 "0:DDRPARAMS"
		check_mtd 5 00010000 00010000 "0:APPSBLENV"
		check_mtd 6 000c0000 00010000 "0:APPSBL"
		check_mtd 7 00050000 00010000 "0:reserved1" "reserved1"
		check_mtd 8 000a0000 00020000 "fota-flag"
		check_mtd 9 00080000 00020000 "0:ART"
		check_mtd 10 00080000 00020000 "mac"
		check_mtd 11 000c0000 00020000 "reserved2"
		check_mtd 12 00400000 00020000 "cfg-param"
		check_mtd 13 00400000 00020000 "log"
		check_mtd 14 000a0000 00020000 "oops"
		check_mtd 15 00500000 00020000 "reserved3"
		check_mtd 16 00800000 00020000 "web"
		check_mtd 17 01d00000 00020000 "rootfs"
		check_mtd 18 01900000 00020000 "data"
		check_mtd 19 03200000 00020000 "fota"
		;;
	mf286d)
		ROOTFS_MTD=9; ART_MTD=1; MAC_MTD=2
		check_mtd 0 000a0000 00020000 "fota-flag"
		check_mtd 1 00080000 00020000 "0:ART"
		check_mtd 2 00080000 00020000 "mac"
		check_mtd 3 000c0000 00020000 "reserved2"
		check_mtd 4 00400000 00020000 "cfg-param"
		check_mtd 5 00400000 00020000 "log"
		check_mtd 6 000a0000 00020000 "oops"
		check_mtd 7 00500000 00020000 "reserved3"
		check_mtd 8 00800000 00020000 "web"
		check_mtd 9 01d00000 00020000 "rootfs"
		check_mtd 10 01900000 00020000 "data"
		check_mtd 11 03200000 00020000 "fota"
		check_mtd 12 00040000 00010000 "0:SBL1"
		check_mtd 13 00020000 00010000 "0:MIBIB"
		check_mtd 14 00060000 00010000 "0:QSEE"
		check_mtd 15 00010000 00010000 "0:CDT"
		check_mtd 16 00010000 00010000 "0:DDRPARAMS"
		check_mtd 17 00010000 00010000 "0:APPSBLENV"
		check_mtd 18 000c0000 00010000 "0:APPSBL"
		check_mtd 19 00050000 00010000 "0:reserved1"
		;;
	*) echo "FAIL: unsupported --profile '$PROFILE'" >&2; exit 2 ;;
esac

for tool in ubinfo ubirsvol ubiupdatevol md5sum head dd sync wc awk hexdump tr sed; do
	which "$tool" >/dev/null 2>&1 || { echo "FAIL: missing required tool: $tool" >&2; exit 14; }
done

EXPECTED_MD5="$(printf '%s' "$EXPECTED_MD5" | tr 'A-F' 'a-f')"
case "$EXPECTED_MD5" in
	*[!0-9a-f]*|"") echo "FAIL: invalid --md5 format: $EXPECTED_MD5" >&2; exit 2 ;;
esac
[ "${#EXPECTED_MD5}" -eq 32 ] || { echo "FAIL: --md5 must be 32 hex chars: $EXPECTED_MD5" >&2; exit 2; }

# --- 2. Image integrity & FIT magic check ---
IMG_SZ="$(wc -c < "$IMG_PATH" | tr -d '[:space:]')"
IMG_MD5="$(md5sum "$IMG_PATH" | awk '{print $1}')"
[ "$IMG_MD5" = "$EXPECTED_MD5" ] || { echo "FAIL: image MD5 $IMG_MD5 != $EXPECTED_MD5" >&2; exit 15; }

# Check raw FIT magic 0xd00dfeed
FIT_HEX="$(dd if="$IMG_PATH" bs=4 count=1 2>/dev/null | hexdump -v -e '1/1 "%02x"')"
[ "$FIT_HEX" = "d00dfeed" ] || { echo "FAIL: invalid FIT magic '$FIT_HEX' (expected d00dfeed)" >&2; exit 16; }

# --- 3. UBI health, rootfs attachment, stock FIT format & capacity check ---
UBI0_MTD="$(cat /sys/class/ubi/ubi0/mtd_num)"
[ "$UBI0_MTD" = "$ROOTFS_MTD" ] || { echo "FAIL: ubi0 is attached to mtd${UBI0_MTD} (expected mtd${ROOTFS_MTD})" >&2; exit 26; }

LEB_SZ="$(cat /sys/class/ubi/ubi0_0/usable_eb_size)"
[ "$LEB_SZ" = "$EXPECTED_LEB_SIZE" ] || { echo "FAIL: LEB size $LEB_SZ != $EXPECTED_LEB_SIZE" >&2; exit 17; }

BAD_PEBS="$(cat /sys/class/ubi/ubi0/bad_peb_count 2>/dev/null || true)"
case "$BAD_PEBS" in
	*[!0-9]*|"") echo "FAIL: invalid bad_peb_count='$BAD_PEBS'" >&2; exit 18 ;;
esac
if [ "$BAD_PEBS" -gt 0 ]; then
	echo "WARN: ubi0 reports bad_peb_count=${BAD_PEBS} on mtd${ROOTFS_MTD}. UBI handles bad blocks automatically as long as free LEBs are sufficient; continuing with warning." >&2
fi

V0_NAME="$(cat /sys/class/ubi/ubi0_0/name)"
V0_LEBS="$(cat /sys/class/ubi/ubi0_0/reserved_ebs)"
V0_CORR="$(cat /sys/class/ubi/ubi0_0/corrupted)"
V0_UPD="$(cat /sys/class/ubi/ubi0_0/upd_marker 2>/dev/null || echo 1)"
V1_NAME="$(cat /sys/class/ubi/ubi0_1/name)"
V1_LEBS="$(cat /sys/class/ubi/ubi0_1/reserved_ebs)"
V1_CORR="$(cat /sys/class/ubi/ubi0_1/corrupted)"
V1_UPD="$(cat /sys/class/ubi/ubi0_1/upd_marker 2>/dev/null || echo 1)"
AVAIL_LEBS="$(cat /sys/class/ubi/ubi0/avail_eraseblocks)"
VOLUME_COUNT="$(cat /sys/class/ubi/ubi0/volumes_count)"

[ "$VOLUME_COUNT" = "2" ] || { echo "FAIL: ubi0 has ${VOLUME_COUNT} volumes (expected exactly kernel + ubi_rootfs)" >&2; exit 29; }
[ "$V0_NAME" = "kernel" ] || { echo "FAIL: ubi0_0 name=$V0_NAME (expected kernel)" >&2; exit 19; }
[ "$V0_CORR" = "0" ] || { echo "FAIL: ubi0_0 corrupted=$V0_CORR" >&2; exit 20; }
[ "$V1_NAME" = "ubi_rootfs" ] || { echo "FAIL: ubi0_1 name=$V1_NAME (expected ubi_rootfs)" >&2; exit 21; }
[ "$V1_CORR" = "0" ] || { echo "FAIL: ubi0_1 corrupted=$V1_CORR" >&2; exit 22; }

[ "$V0_UPD" = "0" ] && [ "$V1_UPD" = "0" ] || {
	echo "FAIL: UBI update in progress or unreadable (kernel=$V0_UPD ubi_rootfs=$V1_UPD)" >&2
	exit 30
}

NEED_LEBS="$(( (IMG_SZ + EXPECTED_LEB_SIZE - 1) / EXPECTED_LEB_SIZE ))"
TOTAL_FOR_KERNEL="$(( V0_LEBS + AVAIL_LEBS ))"
[ "$TOTAL_FOR_KERNEL" -ge "$NEED_LEBS" ] || {
	echo "FAIL: need $NEED_LEBS LEBs for kernel, only $TOTAL_FOR_KERNEL available" >&2
	exit 23
}

# Verify gluebi mtdblock20 (kernel) has zero active block I/O
if [ -r /sys/block/mtdblock20/stat ]; then
	M20_STAT="$(tr -s ' ' < /sys/block/mtdblock20/stat | sed 's/^ //;s/ $//')"
	[ "$M20_STAT" = "0 0 0 0 0 0 0 0 0 0 0" ] || {
		echo "FAIL: mtdblock20 has nonzero I/O stats: $M20_STAT" >&2
		exit 24
	}
fi

# Confirm running stock ubi0_0 starts with raw FIT magic (0xd00dfeed).
STOCK_FIT_HEX="$(head -c 4 /dev/ubi0_0 | hexdump -v -e '1/1 "%02x"')"
[ "$STOCK_FIT_HEX" = "d00dfeed" ] || {
	echo "FAIL: stock ubi0_0 magic='${STOCK_FIT_HEX}' (expected d00dfeed; incompatible stock kernel format)" >&2
	exit 27
}

TMP_AVAIL_KB="$(df -k /tmp | awk 'NR==2 {print $4}')"
[ "$TMP_AVAIL_KB" -ge 20000 ] || { echo "FAIL: /tmp free ${TMP_AVAIL_KB} KiB < 20000 KiB" >&2; exit 25; }

# A second run in the same boot could back up the newly written initramfs.
BACKUP="/tmp/stock_kernel_backup.bin"
backup_exists() {
	echo "FAIL: previous Stage 1 RAM backup exists or could not be created exclusively. Preserve it and inspect the previous result before proceeding." >&2
	exit 35
}
[ ! -e "$BACKUP" ] || backup_exists

echo "PREFLIGHT_OK: device=${PROFILE} art=mtd${ART_MTD} mac=mtd${MAC_MTD} rootfs=mtd${ROOTFS_MTD}(ubi0) stock_fit=${STOCK_FIT_HEX} volumes=${VOLUME_COUNT} ubi0_0=kernel(${V0_LEBS} LEBs) ubi0_1=ubi_rootfs(${V1_LEBS} LEBs) avail=${AVAIL_LEBS} LEBs need=${NEED_LEBS} LEBs bad_pebs=${BAD_PEBS} tmp_free=${TMP_AVAIL_KB}KiB"

if [ "$MODE" = "preflight" ]; then
	echo "Preflight passed (read-only; zero flash writes performed)."
	exit 0
fi

# --- 4. Execute Stage 1: RAM backup -> verify backup -> resize ubi0_0 -> write -> MD5 read-back -> auto-rollback ---
ORIG_BYTES="$(cat /sys/class/ubi/ubi0_0/data_bytes)"
[ -n "$ORIG_BYTES" ] && [ "$ORIG_BYTES" -gt 0 ] 2>/dev/null || {
	echo "FAIL: invalid stock ubi0_0 data_bytes='${ORIG_BYTES}'" >&2
	exit 28
}

echo "Backing up stock ubi0_0 (${V0_LEBS} LEBs, ${ORIG_BYTES} bytes) to ${BACKUP}..."
# POSIX noclobber also protects concurrent invocations between the check and open.
(umask 077; set -C; head -c "$ORIG_BYTES" /dev/ubi0_0 > "$BACKUP") || backup_exists
BAK_SZ="$(wc -c < "$BACKUP" | tr -d '[:space:]')"
BAK_FIT="$(head -c 4 "$BACKUP" | hexdump -v -e '1/1 "%02x"')"
[ "$BAK_SZ" = "$ORIG_BYTES" ] && [ "$BAK_FIT" = "d00dfeed" ] || {
	echo "FAIL: stock RAM backup invalid (size=${BAK_SZ}/${ORIG_BYTES}, magic=${BAK_FIT})" >&2
	rm -f "$BACKUP"
	exit 28
}
BAK_MD5="$(md5sum "$BACKUP" | awk '{print $1}')"
echo "STOCK_BACKUP_MD5=${BAK_MD5}"

rollback_stock_kernel() {
	reason="$1"
	echo "ERROR: ${reason} Rolling back stock kernel from RAM..." >&2
	set +e
	RB_OK=0
	REST_MD5=""
	RB_LEBS=""
	for rb_attempt in 1 2 3; do
		echo "Rollback attempt ${rb_attempt}/3: restoring kernel allocation to ${V0_LEBS} LEBs, then writing ${BACKUP}..." >&2
		RB_LEBS="$(cat /sys/class/ubi/ubi0_0/reserved_ebs 2>/dev/null || true)"
		if [ "$RB_LEBS" != "$V0_LEBS" ]; then
			ubirsvol /dev/ubi0 -N kernel -S "$V0_LEBS" >&2 || continue
		fi
		RB_LEBS="$(cat /sys/class/ubi/ubi0_0/reserved_ebs 2>/dev/null || true)"
		[ "$RB_LEBS" = "$V0_LEBS" ] || continue
		if ubiupdatevol /dev/ubi0_0 "$BACKUP"; then
			RB_UPD="$(cat /sys/class/ubi/ubi0_0/upd_marker 2>/dev/null || echo 1)"
			RB_CORR="$(cat /sys/class/ubi/ubi0_0/corrupted 2>/dev/null || echo 1)"
			REST_MD5="$(head -c "$ORIG_BYTES" /dev/ubi0_0 2>/dev/null | md5sum | awk '{print $1}' || true)"
			RB_VOLUMES="$(cat /sys/class/ubi/ubi0/volumes_count 2>/dev/null || true)"
			RB_V1_NAME="$(cat /sys/class/ubi/ubi0_1/name 2>/dev/null || true)"
			RB_V1_LEBS="$(cat /sys/class/ubi/ubi0_1/reserved_ebs 2>/dev/null || true)"
			RB_V1_CORR="$(cat /sys/class/ubi/ubi0_1/corrupted 2>/dev/null || true)"
			RB_V1_UPD="$(cat /sys/class/ubi/ubi0_1/upd_marker 2>/dev/null || true)"
			echo "Rollback attempt ${rb_attempt}: kernel_LEBs=${RB_LEBS:-unknown}/${V0_LEBS} upd_marker=${RB_UPD} corrupted=${RB_CORR} md5=${REST_MD5} (expected ${BAK_MD5}); volumes=${RB_VOLUMES:-unknown}/2 ubi_rootfs=${RB_V1_NAME:-unknown} LEBs=${RB_V1_LEBS:-unknown}/${V1_LEBS} corrupted=${RB_V1_CORR:-unknown} upd_marker=${RB_V1_UPD:-unknown}" >&2
			if [ "$RB_UPD" = "0" ] && [ "$RB_CORR" = "0" ] && [ "$REST_MD5" = "$BAK_MD5" ] && [ "$RB_VOLUMES" = "2" ] && [ "$RB_V1_NAME" = "ubi_rootfs" ] && [ "$RB_V1_LEBS" = "$V1_LEBS" ] && [ "$RB_V1_UPD" = "0" ] && [ "$RB_V1_CORR" = "0" ] && sync; then
				RB_OK=1
				break
			fi
		fi
	done
	if [ "$RB_OK" = "1" ]; then
		echo "ROLLBACK_VERIFIED_OK: stock kernel allocation and bytes restored (${REST_MD5}); untouched ubi_rootfs and sync verified. Safe to inspect and reboot." >&2
		exit 31
	fi
	echo "CRITICAL: ROLLBACK FAILED! DO NOT REBOOT! Keep this shell open. Before writing ${BACKUP}, restore the kernel volume to ${V0_LEBS} LEBs, then verify its bytes and the untouched ubi_rootfs." >&2
	exit 32
}

echo "Resizing /dev/ubi0 -N kernel from ${V0_LEBS} to ${NEED_LEBS} LEBs..."
if ! ubirsvol /dev/ubi0 -N kernel -S "$NEED_LEBS"; then
	rollback_stock_kernel "ubirsvol could not resize ubi0_0."
fi
NEW_LEBS="$(cat /sys/class/ubi/ubi0_0/reserved_ebs 2>/dev/null || true)"
[ "$NEW_LEBS" = "$NEED_LEBS" ] || rollback_stock_kernel "Resize resulted in ${NEW_LEBS:-unknown} LEBs (expected ${NEED_LEBS})."

VERIFIED=0
for attempt in 1 2 3; do
	echo "Attempt ${attempt}/3: ubiupdatevol /dev/ubi0_0 ${IMG_PATH}..."
	if ubiupdatevol /dev/ubi0_0 "$IMG_PATH"; then
		UPD_MARK="$(cat /sys/class/ubi/ubi0_0/upd_marker 2>/dev/null || true)"
		CORR="$(cat /sys/class/ubi/ubi0_0/corrupted 2>/dev/null || true)"
		READ_MD5="$(head -c "$IMG_SZ" /dev/ubi0_0 2>/dev/null | md5sum | awk '{print $1}' || true)"
		echo "Attempt ${attempt}: upd_marker=${UPD_MARK} corrupted=${CORR} read_md5=${READ_MD5}"
		if [ "$UPD_MARK" = "0" ] && [ "$CORR" = "0" ] && [ "$READ_MD5" = "$EXPECTED_MD5" ]; then
			VERIFIED=1
			break
		fi
	fi
done

if [ "$VERIFIED" != "1" ]; then
	rollback_stock_kernel "ubi0_0 verification failed after 3 attempts!"
fi

V1_NAME_POST="$(cat /sys/class/ubi/ubi0_1/name 2>/dev/null || true)"
V1_LEBS_POST="$(cat /sys/class/ubi/ubi0_1/reserved_ebs 2>/dev/null || true)"
V1_CORR_POST="$(cat /sys/class/ubi/ubi0_1/corrupted 2>/dev/null || true)"
V1_UPD_POST="$(cat /sys/class/ubi/ubi0_1/upd_marker 2>/dev/null || true)"
VOLUME_COUNT_POST="$(cat /sys/class/ubi/ubi0/volumes_count 2>/dev/null || true)"
[ "$VOLUME_COUNT_POST" = "2" ] && [ "$V1_NAME_POST" = "ubi_rootfs" ] && [ "$V1_LEBS_POST" = "$V1_LEBS" ] && [ "$V1_UPD_POST" = "0" ] && [ "$V1_CORR_POST" = "0" ] || {
	echo "CRITICAL: initramfs write verified, but untouched UBI state changed: volumes=${VOLUME_COUNT_POST:-unknown}/2 ubi0_1_name=${V1_NAME_POST:-unknown} LEBs=${V1_LEBS_POST:-unknown}/${V1_LEBS} corrupted=${V1_CORR_POST:-unknown} upd_marker=${V1_UPD_POST:-unknown}. Do not reboot or restore the stock kernel; keep this shell open and inspect UBI." >&2
	exit 33
}

if ! sync; then
	echo "CRITICAL: initramfs read-back verified, but sync failed. Do not reboot; keep this shell open and inspect UBI." >&2
	exit 34
fi
ubinfo -a || echo "WARN: ubinfo -a diagnostic failed after all strict UBI checks passed." >&2
echo "STAGE1_VERIFIED_OK: ubi0_0=kernel(${NEW_LEBS} LEBs) md5=${EXPECTED_MD5}"
echo "Next step: run 'sync && reboot', allow several minutes, then connect via Ethernet LAN port to ssh root@192.168.1.1"
