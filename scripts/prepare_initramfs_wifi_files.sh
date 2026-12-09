#!/usr/bin/env bash
# Generates an OpenWrt Buildroot `files/` overlay that enables temporary setup Wi-Fi
# inside a compiled initramfs-zImage.itb for ZTE MF289F Ver.A(T2) (Vodafone DE B08).
#
# Why Buildroot `files/` instead of a FIT `ramdisk-1` overlay:
#   DE B08 U-Boot 2012.07's ft_board_setup() stack overwrites the tail of small
#   appended FIT ramdisk-1 blobs. Compiling these files directly into the kernel's
#   embedded initramfs avoids FIT ramdisk-1 completely and keeps full U-Boot 2012.07
#   compatibility (crc32/sha1 only, config@ap.dk04.1-c1, load/entry 0x80208000).

set -euo pipefail

OUT_DIR=""
HOSTNAME="MF289F-Initramfs"
WIFI_COUNTRY="DE"
WIFI_SSID_2G="MF289F-Setup-2G"
WIFI_SSID_5G="MF289F-Setup-5G"
WIFI_WPA2_KEY="MF289F-Setup-2026"

usage() {
  cat <<'EOF'
Usage:
  prepare_initramfs_wifi_files.sh --out <files-dir> [options]

Options:
  --out <dir>        Target OpenWrt Buildroot files/ directory (required)
  --hostname <name>  Temporary hostname (default: MF289F-Initramfs)
  --country <CC>     2-letter Wi-Fi regulatory country code (default: DE)
  --ssid-2g <ssid>   2.4 GHz setup SSID (default: MF289F-Setup-2G)
  --ssid-5g <ssid>   5 GHz setup SSID (default: MF289F-Setup-5G)
  --key <wpa2key>    WPA2-PSK setup passphrase, 8..63 chars (default: MF289F-Setup-2026)
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out)      OUT_DIR="${2:-}"; shift 2 ;;
    --hostname) HOSTNAME="${2:-}"; shift 2 ;;
    --country)  WIFI_COUNTRY="${2:-}"; shift 2 ;;
    --ssid-2g)  WIFI_SSID_2G="${2:-}"; shift 2 ;;
    --ssid-5g)  WIFI_SSID_5G="${2:-}"; shift 2 ;;
    --key)      WIFI_WPA2_KEY="${2:-}"; shift 2 ;;
    -h|--help)  usage; exit 0 ;;
    *)          echo "Unknown argument: $1" >&2; usage >&2; exit 2 ;;
  esac
done

[[ -n "$OUT_DIR" ]] || { echo "ERROR: --out is required" >&2; usage >&2; exit 2; }

# --- Strict input validation ---
if [[ ! "$HOSTNAME" =~ ^[A-Za-z0-9][A-Za-z0-9-]{0,62}$ ]]; then
  echo "ERROR: invalid hostname '$HOSTNAME' (allowed: letters, digits, hyphen, max 63 chars)" >&2
  exit 1
fi
WIFI_COUNTRY="$(printf '%s' "$WIFI_COUNTRY" | tr '[:lower:]' '[:upper:]')"
if [[ ! "$WIFI_COUNTRY" =~ ^[A-Z]{2}$ ]]; then
  echo "ERROR: invalid Wi-Fi country '$WIFI_COUNTRY' (expected 2-letter ISO code like DE, US, GB)" >&2
  exit 1
fi
for label_val in "ssid-2g:$WIFI_SSID_2G" "ssid-5g:$WIFI_SSID_5G"; do
  label="${label_val%%:*}"
  val="${label_val#*:}"
  byte_len="$(LC_ALL=C printf '%s' "$val" | wc -c | tr -d '[:space:]')"
  if [[ "$byte_len" -lt 1 || "$byte_len" -gt 32 ]]; then
    echo "ERROR: $label must be 1..32 bytes" >&2
    exit 1
  fi
  if [[ "$val" == *$'\n'* || "$val" == *$'\r'* ]]; then
    echo "ERROR: $label must not contain newlines" >&2
    exit 1
  fi
done
key_len="${#WIFI_WPA2_KEY}"
if [[ "$key_len" -lt 8 || "$key_len" -gt 63 ]]; then
  echo "ERROR: WPA2 passphrase must be 8..63 characters (got $key_len)" >&2
  exit 1
fi
if [[ "$WIFI_WPA2_KEY" == *$'\n'* || "$WIFI_WPA2_KEY" == *$'\r'* ]]; then
  echo "ERROR: WPA2 passphrase must not contain newlines" >&2
  exit 1
fi

sh_quote() {
  printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")"
}

Q_HOSTNAME="$(sh_quote "$HOSTNAME")"
Q_COUNTRY="$(sh_quote "$WIFI_COUNTRY")"
Q_SSID_2G="$(sh_quote "$WIFI_SSID_2G")"
Q_SSID_5G="$(sh_quote "$WIFI_SSID_5G")"
Q_WPA2_KEY="$(sh_quote "$WIFI_WPA2_KEY")"

mkdir -p \
  "$OUT_DIR/usr/sbin" \
  "$OUT_DIR/etc/hotplug.d/ieee80211" \
  "$OUT_DIR/etc/uci-defaults"

# 1. Race-free Wi-Fi activator (supports both OpenWrt 24.10 and 25.12+ UCI schemas)
cat > "$OUT_DIR/usr/sbin/mf289f-apply-wifi-defaults" <<EOF
#!/bin/sh
. /lib/functions.sh

WIFI_COUNTRY=${Q_COUNTRY}
WIFI_SSID_2G=${Q_SSID_2G}
WIFI_SSID_5G=${Q_SSID_5G}
WIFI_WPA2_KEY=${Q_WPA2_KEY}

LOCK_FILE="/var/lock/mf289f-wifi.lock"
mkdir -p /var/lock
lock "\$LOCK_FILE"
trap 'lock -u "\$LOCK_FILE"' EXIT INT TERM

if [ "\${1:-}" = "--detect" ]; then
	/sbin/wifi config 2>/dev/null || true
fi

[ -f /etc/config/wireless ] || exit 0

CHANGED=0

configure_iface() {
	local cfg="\$1"
	local dev ssid iface_dis dev_dis band target_ssid

	config_get dev "\$cfg" device
	config_get ssid "\$cfg" ssid
	config_get iface_dis "\$cfg" disabled
	[ -n "\$dev" ] || return 0
	dev_dis="\$(uci -q get "wireless.\${dev}.disabled" || true)"

	# Only touch untouched default AP sections
	[ "\$ssid" = "OpenWrt" ] || return 0
	[ "\$dev_dis" = "1" ] || [ "\$iface_dis" = "1" ] || return 0

	band="\$(uci -q get "wireless.\${dev}.band" || true)"
	case "\$band" in
		5g|5G) target_ssid="\$WIFI_SSID_5G" ;;
		2g|2G) target_ssid="\$WIFI_SSID_2G" ;;
		*) target_ssid="\${WIFI_SSID_2G}-\${dev}" ;;
	esac

	uci -q set "wireless.\${dev}.country=\${WIFI_COUNTRY}"
	uci -q set "wireless.\${dev}.disabled=0"
	uci -q set "wireless.\${cfg}.network=lan"
	uci -q set "wireless.\${cfg}.ssid=\${target_ssid}"
	uci -q set "wireless.\${cfg}.encryption=psk2"
	uci -q set "wireless.\${cfg}.ieee80211w=0"
	uci -q set "wireless.\${cfg}.key=\${WIFI_WPA2_KEY}"
	uci -q set "wireless.\${cfg}.disabled=0"
	CHANGED=1
}

config_load wireless
config_foreach configure_iface wifi-iface

if [ "\$CHANGED" -eq 1 ]; then
	uci commit wireless
	ubus call network reload >/dev/null 2>&1 || true
	ubus call network.wireless up >/dev/null 2>&1 || /sbin/wifi up >/dev/null 2>&1 || true
fi
exit 0
EOF
chmod 755 "$OUT_DIR/usr/sbin/mf289f-apply-wifi-defaults"

# 2. Hotplug hook (fires right after 10-wifi-detect when ath10k registers phy0/phy1)
cat > "$OUT_DIR/etc/hotplug.d/ieee80211/20-mf289f-wifi-defaults" <<'EOF'
#!/bin/sh
[ "${ACTION}" = "add" ] && /usr/sbin/mf289f-apply-wifi-defaults
EOF
chmod 755 "$OUT_DIR/etc/hotplug.d/ieee80211/20-mf289f-wifi-defaults"

# 3. First-boot uci-defaults script inside initramfs
cat > "$OUT_DIR/etc/uci-defaults/99-mf289f-initramfs-wifi" <<EOF
#!/bin/sh
uci -q set system.@system[0].hostname=${Q_HOSTNAME}
uci -q commit system
/usr/sbin/mf289f-apply-wifi-defaults --detect
exit 0
EOF
chmod 755 "$OUT_DIR/etc/uci-defaults/99-mf289f-initramfs-wifi"

# 4. Late-boot safety net (S95done, after wpad/network/ath10k firmware init)
cat > "$OUT_DIR/etc/rc.local" <<'EOF'
# Temporary initramfs Wi-Fi setup safety net for ZTE MF289F
/usr/sbin/mf289f-apply-wifi-defaults --detect
if [ "$(uci -q show wireless 2>/dev/null | grep -c '=wifi-iface$')" -lt 2 ]; then
	sleep 5
	/usr/sbin/mf289f-apply-wifi-defaults --detect
fi

exit 0
EOF
chmod 755 "$OUT_DIR/etc/rc.local"

# Verify POSIX sh syntax on every generated file
for f in \
  "$OUT_DIR/usr/sbin/mf289f-apply-wifi-defaults" \
  "$OUT_DIR/etc/hotplug.d/ieee80211/20-mf289f-wifi-defaults" \
  "$OUT_DIR/etc/uci-defaults/99-mf289f-initramfs-wifi" \
  "$OUT_DIR/etc/rc.local"; do
  sh -n "$f"
done

echo "Generated verified Buildroot initramfs Wi-Fi overlay in: $OUT_DIR"
