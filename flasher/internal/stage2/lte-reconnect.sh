#!/bin/sh
# Clean QMI LTE reconnect helper for OpenWrt Watchcat (mode='run_script').
#
# Why this is needed instead of Watchcat's built-in "Restart Interface" mode:
#   - On OpenWrt, Watchcat's "restart_iface" only runs `ip link set <dev> down/up`,
#     which does NOT rebuild a dropped QMI PDP session (and qmi.sh disables modem
#     --autoconnect for Dual-Stack ipv4v6).
#   - This script uses `ifdown lte && sleep 3 && ifup lte` so netifd + qmi.sh cleanly
#     tear down and re-establish the QMI session without touching LAN or Wi-Fi.
#
# Install on router:
#   cp lte-reconnect.sh /usr/sbin/lte-reconnect.sh
#   chmod 755 /usr/sbin/lte-reconnect.sh
#   grep -qxF '/usr/sbin/lte-reconnect.sh' /etc/sysupgrade.conf || echo '/usr/sbin/lte-reconnect.sh' >> /etc/sysupgrade.conf

LOCK_FILE="/var/lock/lte-reconnect.lock"
STAMP_FILE="/tmp/lte-reconnect.last"
COOLDOWN=60
LOG_TAG="lte-reconnect"
UCI_IFACE="lte"

mkdir -p /var/lock
lock "$LOCK_FILE"
trap 'lock -u "$LOCK_FILE"' EXIT INT TERM

NOW="$(cut -d. -f1 /proc/uptime)"
if [ -f "$STAMP_FILE" ]; then
	LAST="$(cat "$STAMP_FILE" 2>/dev/null || echo 0)"
	if [ "$((NOW - LAST))" -lt "$COOLDOWN" ]; then
		logger -p daemon.info -t "$LOG_TAG" "Skipping duplicate reconnect (last run $((NOW - LAST))s ago)"
		exit 0
	fi
fi

echo "$NOW" > "$STAMP_FILE"
logger -p daemon.warn -t "$LOG_TAG" "Connectivity lost on ${1:-wwan0}; reconnecting logical QMI interface '${UCI_IFACE}' (ifdown/ifup)"

ifdown "$UCI_IFACE"
sleep 3
ifup "$UCI_IFACE"

logger -p daemon.info -t "$LOG_TAG" "Triggered 'ifup ${UCI_IFACE}' reconnect"
exit 0
