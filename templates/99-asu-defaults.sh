#!/bin/sh
# OpenWrt first-boot defaults for ZTE MF289F Ver.A(T2) (25.12.x and 24.10.x)
# Paste into OpenWrt Firmware Selector -> "Script to run on first boot (uci-defaults)"
#
# BEFORE BUILDING:
#   1. Replace CHANGE-ME-STRONG-WPA2-KEY below with your own strong WPA2 passphrase!
#   2. Adjust WIFI_COUNTRY, timezone, zonename, and SSIDs if you are outside Germany.
#
# Race-free Wi-Fi auto-enable (prevents First-Boot Race H1):
#   - Uses file locking (/var/lock/mf289f-wifi.lock)
#   - Supports both OpenWrt 24.10 (wifi-device.disabled) and 25.12 (wifi-iface.disabled)
#   - Triggered via uci-defaults, ieee80211 hotplug (20-mf289f-wifi-defaults),
#     AND /etc/rc.local (S95done) late-boot safety net
#   - Only modifies untouched default AP sections (ssid='OpenWrt' + disabled='1');
#     later user edits in LuCI or UCI are NEVER overwritten!

uci -q batch <<'UCI_EOF'
set system.@system[0].hostname='MF289F-OpenWrt'
set system.@system[0].timezone='CET-1CEST,M3.5.0,M10.5.0/3'
set system.@system[0].zonename='Europe/Berlin'
commit system
UCI_EOF

cat <<'HELPER_EOF' > /usr/sbin/mf289f-apply-wifi-defaults
#!/bin/sh
. /lib/functions.sh

WIFI_COUNTRY="DE"
WIFI_WPA2_KEY="CHANGE-ME-STRONG-WPA2-KEY"

LOCK_FILE="/var/lock/mf289f-wifi.lock"
mkdir -p /var/lock
lock "$LOCK_FILE"
trap 'lock -u "$LOCK_FILE"' EXIT INT TERM

if [ "${1:-}" = "--detect" ]; then
	/sbin/wifi config 2>/dev/null || true
fi

[ -f /etc/config/wireless ] || exit 0

CHANGED=0

configure_iface() {
	local cfg="$1"
	local dev ssid iface_dis dev_dis band target_ssid

	config_get dev "$cfg" device
	config_get ssid "$cfg" ssid
	config_get iface_dis "$cfg" disabled
	[ -n "$dev" ] || return 0
	dev_dis="$(uci -q get "wireless.${dev}.disabled" || true)"

	# Only touch untouched default AP sections
	[ "$ssid" = "OpenWrt" ] || return 0
	[ "$dev_dis" = "1" ] || [ "$iface_dis" = "1" ] || return 0

	band="$(uci -q get "wireless.${dev}.band" || true)"
	case "$band" in
		5g|5G) target_ssid="MF289F-OpenWrt-5G" ;;
		2g|2G) target_ssid="MF289F-OpenWrt-2G" ;;
		*) target_ssid="MF289F-OpenWrt-${dev}" ;;
	esac

	uci -q set "wireless.${dev}.country=${WIFI_COUNTRY}"
	uci -q set "wireless.${dev}.disabled=0"
	uci -q set "wireless.${cfg}.ssid=${target_ssid}"
	uci -q set "wireless.${cfg}.encryption=psk2"
	uci -q set "wireless.${cfg}.key=${WIFI_WPA2_KEY}"
	uci -q set "wireless.${cfg}.disabled=0"
	CHANGED=1
}

config_load wireless
config_foreach configure_iface wifi-iface

if [ "$CHANGED" -eq 1 ]; then
	uci commit wireless
	ubus call network reload >/dev/null 2>&1 || true
	ubus call network.wireless up >/dev/null 2>&1 || /sbin/wifi up >/dev/null 2>&1 || true
fi
exit 0
HELPER_EOF
chmod 755 /usr/sbin/mf289f-apply-wifi-defaults

mkdir -p /etc/hotplug.d/ieee80211
cat <<'HP_EOF' > /etc/hotplug.d/ieee80211/20-mf289f-wifi-defaults
#!/bin/sh
[ "${ACTION}" = "add" ] && /usr/sbin/mf289f-apply-wifi-defaults
HP_EOF
chmod 755 /etc/hotplug.d/ieee80211/20-mf289f-wifi-defaults

# Late-boot safety net in /etc/rc.local (S95done, after wpad/network/ath10k probing).
# Becomes a safe no-op on subsequent boots once SSIDs are no longer 'OpenWrt'.
if [ ! -f /etc/rc.local ] || ! grep -q 'mf289f-apply-wifi-defaults' /etc/rc.local; then
	cat <<'RC_EOF' > /etc/rc.local
# Put your custom commands here that should be executed once
# the system init finished. By default this file does nothing.

if [ -x /usr/sbin/mf289f-apply-wifi-defaults ]; then
	/usr/sbin/mf289f-apply-wifi-defaults --detect
	if [ "$(uci -q show wireless 2>/dev/null | grep -c '=wifi-iface$')" -lt 2 ]; then
		sleep 5
		/usr/sbin/mf289f-apply-wifi-defaults --detect
	fi
fi

exit 0
RC_EOF
	chmod 755 /etc/rc.local
fi

/usr/sbin/mf289f-apply-wifi-defaults --detect
exit 0
