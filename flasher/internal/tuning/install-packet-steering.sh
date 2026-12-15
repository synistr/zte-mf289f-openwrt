(
	# OpenWrt runs the platform hook instead of packet-steering.uc.
	hook=/usr/libexec/platform/packet-steering.sh
	if [ -L "$hook" ] || { [ -e "$hook" ] && ! grep -qxF '# Managed by mf289f-flasher' "$hook"; }; then
		echo "Preserving existing platform hook $hook" >&2
		exit 1
	fi
	[ -x /usr/libexec/network/packet-steering.uc ] || exit 1
	mkdir -p /usr/libexec/platform || exit 1
	tmp="$(mktemp "$hook.XXXXXX")" || exit 1
	trap 'rm -f "$tmp"' EXIT
	cat > "$tmp" <<'STEERING_EOF' || exit 1
#!/bin/sh
# Managed by mf289f-flasher
mode="$1"
flows="$(uci -q get 'network.@globals[0].steering_flows')"
if [ "${flows:-0}" -gt 0 ] 2>/dev/null; then
	set -- -l "$flows" "$mode"
fi
/usr/libexec/network/packet-steering.uc "$@" || exit $?
if [ "$mode" = 2 ] && [ -x /usr/sbin/mf289f-tune-irq.sh ]; then
	/usr/sbin/mf289f-tune-irq.sh
fi
STEERING_EOF
	chmod 755 "$tmp" && mv -f "$tmp" "$hook" || exit 1
	grep -qxF "$hook" /etc/sysupgrade.conf 2>/dev/null || echo "$hook" >> /etc/sysupgrade.conf
)
