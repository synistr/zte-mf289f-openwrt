#!/bin/sh
# Multi-core IRQ affinity & RPS tuner for ZTE MF289F (IPQ4019 + Snapdragon X24 USB3)
#
# Why this helps (~100 Mbps -> ~350+ Mbps on 4CA LTE + 5 GHz Wi-Fi):
#   By default on IPQ4019, the USB3 X24 modem (xhci-hcd:usb1), both ath10k_ahb radios,
#   and wwan0 RX RPS all land on CPU0 (716 MHz), capping LTE throughput around ~100 Mbps.
#   Pinning each high-rate interrupt to its own core and spreading RPS queues unlocks
#   full multi-core performance alongside nftables Software Flow Offloading.
#
# Core layout:
#   CPU0 (mask 1): System / EDMA / misc
#   CPU1 (mask 2): USB3 X24 LTE modem (xhci-hcd:usb1)
#   CPU2 (mask 4): 2.4 GHz Wi-Fi (ath10k_ahb #1)
#   CPU3 (mask 8): 5 GHz Wi-Fi (ath10k_ahb #2)
#
# Install on router:
#   cp mf289f-tune-irq.sh /usr/sbin/mf289f-tune-irq.sh
#   chmod 755 /usr/sbin/mf289f-tune-irq.sh
#   # Run on boot (/etc/rc.local before 'exit 0') and on net hotplug, then add to /etc/sysupgrade.conf

set_irq_mask() {
	local irq="$1" mask="$2"
	[ -n "$irq" ] && [ -w "/proc/irq/${irq}/smp_affinity" ] && echo "$mask" > "/proc/irq/${irq}/smp_affinity" 2>/dev/null || true
}

USB_IRQ="$(awk -F: '/xhci-hcd:usb1/ {gsub(/ /, "", $1); print $1; exit}' /proc/interrupts)"
set_irq_mask "$USB_IRQ" 2

ATH_IRQS="$(awk -F: '/ath10k_ahb/ {gsub(/ /, "", $1); print $1}' /proc/interrupts)"
idx=0
for irq in $ATH_IRQS; do
	if [ "$idx" -eq 0 ]; then
		set_irq_mask "$irq" 4
	elif [ "$idx" -eq 1 ]; then
		set_irq_mask "$irq" 8
	fi
	idx=$((idx + 1))
done

# Spread wwan0 RX packet processing across CPUs 0, 2, 3 (offloading away from USB3 IRQ on CPU1)
for q in /sys/class/net/wwan0/queues/rx-*/rps_cpus; do
	[ -w "$q" ] && echo d > "$q" 2>/dev/null || true
done
for q in /sys/class/net/wwan0/queues/rx-*/rps_flow_cnt; do
	[ -w "$q" ] && echo 4096 > "$q" 2>/dev/null || true
done
[ -w /proc/sys/net/core/rps_sock_flow_entries ] && echo 8192 > /proc/sys/net/core/rps_sock_flow_entries 2>/dev/null || true

# Spread 5 GHz Wi-Fi RX processing across CPUs 0, 1, 2 (offloading away from 5 GHz IRQ on CPU3)
for q in /sys/class/net/phy1-ap*/queues/rx-*/rps_cpus; do
	[ -w "$q" ] && echo 7 > "$q" 2>/dev/null || true
done

exit 0
