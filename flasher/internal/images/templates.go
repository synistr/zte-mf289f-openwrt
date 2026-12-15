package images

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/device"
	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/transport"
	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/tuning"
)

const (
	DefaultOpenWrtVersion      = "25.12.6"
	TargetOpenWrtVersion       = "25.12.6"
	TargetPlatform             = "ipq40xx/generic"
	TargetProfile              = "zte_mf289f"
	OfficialDownloadsRoot      = "https://downloads.openwrt.org/releases"
	OfficialReleaseBaseURL     = "https://downloads.openwrt.org/releases/25.12.6/targets/ipq40xx/generic"
	OfficialInitramfsFilename  = "openwrt-25.12.6-ipq40xx-generic-zte_mf289f-initramfs-zImage.itb"
	OfficialSysupgradeFilename = "openwrt-25.12.6-ipq40xx-generic-zte_mf289f-squashfs-sysupgrade.bin"
	OfficialASUBaseURL         = "https://sysupgrade.openwrt.org"
	FirmwareSelectorURL        = "https://firmware-selector.openwrt.org/?version=25.12.6&target=ipq40xx%2Fgeneric&id=zte_mf289f"
	PlaceholderWPA2Key         = "CHANGE-ME-STRONG-WPA2-KEY"
)

var openwrtVersionRe = regexp.MustCompile(`^[0-9]{2}\.[0-9]{2}\.[0-9]+(-rc[0-9]+)?$`)

// ValidateVersion validates an OpenWrt release version string (e.g. "25.12.6", "24.10.8").
// Empty input returns DefaultOpenWrtVersion.
func ValidateVersion(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return DefaultOpenWrtVersion, nil
	}
	if !openwrtVersionRe.MatchString(v) {
		return "", fmt.Errorf("invalid OpenWrt version %q (expected e.g. 25.12.6 or 24.10.8)", v)
	}
	return v, nil
}

// ReleaseBaseURLFor returns the official downloads.openwrt.org directory URL for version.
func ReleaseBaseURLFor(version string) string {
	return fmt.Sprintf("%s/%s/targets/%s", OfficialDownloadsRoot, version, TargetPlatform)
}

// InitramfsFilenameFor returns the official unmodified initramfs .itb filename for version.
func InitramfsFilenameFor(version string) string {
	name, _ := InitramfsFilenameForDevice(version, device.MF289F)
	return name
}

// InitramfsFilenameForDevice returns the official image name for one supported device.
func InitramfsFilenameForDevice(version, deviceID string) (string, error) {
	profile, ok := device.ByID(deviceID)
	if !ok {
		return "", fmt.Errorf("unsupported device profile %q", deviceID)
	}
	return fmt.Sprintf("openwrt-%s-ipq40xx-generic-%s-initramfs-zImage.itb", version, profile.OpenWrtProfile), nil
}

// SysupgradeFilenameFor returns the official standard squashfs-sysupgrade.bin filename for version.
func SysupgradeFilenameFor(version string) string {
	name, _ := SysupgradeFilenameForDevice(version, device.MF289F)
	return name
}

// SysupgradeFilenameForDevice returns the official image name for one supported device.
func SysupgradeFilenameForDevice(version, deviceID string) (string, error) {
	profile, ok := device.ByID(deviceID)
	if !ok {
		return "", fmt.Errorf("unsupported device profile %q", deviceID)
	}
	return fmt.Sprintf("openwrt-%s-ipq40xx-generic-%s-squashfs-sysupgrade.bin", version, profile.OpenWrtProfile), nil
}

// FirmwareSelectorURLFor returns the OpenWrt Firmware Selector URL for version.
func FirmwareSelectorURLFor(version string) string {
	url, _ := FirmwareSelectorURLForDevice(version, device.MF289F)
	return url
}

// FirmwareSelectorURLForDevice returns the official selector URL for one device.
func FirmwareSelectorURLForDevice(version, deviceID string) (string, error) {
	profile, ok := device.ByID(deviceID)
	if !ok {
		return "", fmt.Errorf("unsupported device profile %q", deviceID)
	}
	return fmt.Sprintf("https://firmware-selector.openwrt.org/?version=%s&target=ipq40xx%%2Fgeneric&id=%s", version, profile.OpenWrtProfile), nil
}

// AddedPackages returns the curated add-on packages (LuCI SSL, LTE QMI/MBIM/NCM,
// Watchcat, utilities) that work across OpenWrt 24.10 (opkg) and 25.12+ (apk).
// Manual and automated ASU requests use these as additions. Automated builds
// separately require the checksum-verified profile package set in the result.
func AddedPackages() []string {
	return []string{
		"luci",
		"luci-ssl",
		"luci-app-attendedsysupgrade",
		"owut",
		"kmod-usb-net-cdc-ether",
		"kmod-usb-net-cdc-mbim",
		"kmod-usb-net-cdc-ncm",
		"kmod-usb-net-rndis",
		"umbim",
		"wwan",
		"comgt",
		"luci-proto-qmi",
		"luci-proto-mbim",
		"luci-proto-ncm",
		"sms-tool",
		"ubi-utils",
		"picocom",
		"usbutils",
		"curl",
		"nano",
		"watchcat",
		"luci-app-watchcat",
	}
}

// ManualPackagesAreAdditive reports whether ManualPackagesForDevice returns
// only add-on packages that must be appended to Firmware Selector's
// pre-populated defaults (true for 25.12+, false for the complete 24.10 list).
func ManualPackagesAreAdditive(version string) bool {
	return !strings.HasPrefix(strings.TrimSpace(version), "24.10.")
}

// ManualPackagesForDevice returns the package text shown for manual Firmware
// Selector entry. For 24.10.x this is the complete package list; for 25.12+ it
// returns only the add-ons to append to Firmware Selector's pre-populated
// defaults. Automated ASU builds use asuPackagePlan instead.
func ManualPackagesForDevice(version, deviceID string) []string {
	if !ManualPackagesAreAdditive(version) {
		return DefaultPackagesForDevice(deviceID)
	}
	return AddedPackages()
}

// DefaultPackages returns the verified OpenWrt 24.10.8 package profile for ZTE MF289F Ver.A(T2)
// matching community-docs/templates/openwrt-24.10.8-packages.txt.
func DefaultPackages() []string {
	return []string{
		// Default device packages (zte_mf289f)
		"ath10k-board-qca4019",
		"ath10k-firmware-qca4019-ct",
		"ath10k-firmware-qca9984-ct",
		"base-files",
		"ca-bundle",
		"dnsmasq",
		"dropbear",
		"firewall4",
		"fstools",
		"kmod-ath10k-ct",
		"kmod-gpio-button-hotplug",
		"kmod-leds-gpio",
		"kmod-nft-offload",
		"kmod-usb-dwc3",
		"kmod-usb-dwc3-qcom",
		"kmod-usb-net-qmi-wwan",
		"kmod-usb-serial-option",
		"kmod-usb3",
		"libc",
		"libgcc",
		"libustream-mbedtls",
		"logd",
		"mtd",
		"netifd",
		"nftables",
		"odhcp6c",
		"odhcpd-ipv6only",
		"opkg",
		"ppp",
		"ppp-mod-pppoe",
		"procd-ujail",
		"uboot-envtools",
		"uci",
		"uclient-fetch",
		"uqmi",
		"urandom-seed",
		"urngd",
		"wpad-basic-mbedtls",
		// Added packages: Web UI, Attended Sysupgrade, LTE (QMI/MBIM/NCM), Watchcat & Utilities
		"luci",
		"luci-ssl",
		"luci-app-attendedsysupgrade",
		"owut",
		"kmod-usb-net-cdc-ether",
		"kmod-usb-net-cdc-mbim",
		"kmod-usb-net-cdc-ncm",
		"kmod-usb-net-rndis",
		"umbim",
		"wwan",
		"comgt",
		"luci-proto-qmi",
		"luci-proto-mbim",
		"luci-proto-ncm",
		"sms-tool",
		"ubi-utils",
		"picocom",
		"usbutils",
		"curl",
		"nano",
		"watchcat",
		"luci-app-watchcat",
	}
}

// DefaultPackagesForDevice returns the 24.10 default package set plus curated additions.
func DefaultPackagesForDevice(deviceID string) []string {
	packages := DefaultPackages()
	if deviceID != device.MF286D {
		return packages
	}
	out := packages[:0]
	for _, pkg := range packages {
		// MF286D has no QCA9984 PCI radio; profiles.json omits this firmware package.
		if pkg != "ath10k-firmware-qca9984-ct" {
			out = append(out, pkg)
		}
	}
	return out
}

// DefaultsForDevice supplies model-specific names and disables MF289F-only tuning on MF286D.
func DefaultsForDevice(cfg WifiDefaultsConfig, deviceID string) WifiDefaultsConfig {
	if deviceID != device.MF286D {
		return cfg
	}
	if strings.TrimSpace(cfg.Hostname) == "" {
		cfg.Hostname = "MF286D-OpenWrt"
	}
	if strings.TrimSpace(cfg.SSID2G) == "" {
		cfg.SSID2G = "MF286D-OpenWrt-2G"
	}
	if strings.TrimSpace(cfg.SSID5G) == "" {
		cfg.SSID5G = "MF286D-OpenWrt-5G"
	}
	disabled := false
	cfg.EnableMultiCoreTuning = &disabled
	return cfg
}

// WifiDefaultsConfig customizes the race-free 99-asu-defaults.sh first-boot script.
type WifiDefaultsConfig struct {
	Hostname              string `json:"hostname"`
	Country               string `json:"country"`
	Timezone              string `json:"timezone"`
	ZoneName              string `json:"zonename"`
	SSID2G                string `json:"ssid_2g"`
	SSID5G                string `json:"ssid_5g"`
	WPA2Key               string `json:"wpa2_key"`
	EnableMultiCoreTuning *bool  `json:"enable_multicore_tuning,omitempty"`
}

// MultiCoreTuningEnabled returns true unless explicitly set to false.
func (c WifiDefaultsConfig) MultiCoreTuningEnabled() bool {
	if c.EnableMultiCoreTuning == nil {
		return true
	}
	return *c.EnableMultiCoreTuning
}

var (
	hostnameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,62}$`)
	countryRe  = regexp.MustCompile(`^[A-Z]{2}$`)
	zonenameRe = regexp.MustCompile(`^[A-Za-z0-9_/+.-]{1,64}$`)
	timezoneRe = regexp.MustCompile(`^[A-Za-z0-9:+.,/_<>-]{1,64}$`)
)

func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// NormalizeAndValidate fills sensible DE defaults and validates all fields strictly.
func (c WifiDefaultsConfig) NormalizeAndValidate() (WifiDefaultsConfig, error) {
	if strings.TrimSpace(c.Hostname) == "" {
		c.Hostname = "MF289F-OpenWrt"
	} else {
		c.Hostname = strings.TrimSpace(c.Hostname)
	}
	if strings.TrimSpace(c.Country) == "" {
		c.Country = "DE"
	} else {
		c.Country = strings.ToUpper(strings.TrimSpace(c.Country))
	}
	if strings.TrimSpace(c.Timezone) == "" {
		c.Timezone = "CET-1CEST,M3.5.0,M10.5.0/3"
	} else {
		c.Timezone = strings.TrimSpace(c.Timezone)
	}
	if strings.TrimSpace(c.ZoneName) == "" {
		c.ZoneName = "Europe/Berlin"
	} else {
		c.ZoneName = strings.TrimSpace(c.ZoneName)
	}
	if strings.TrimSpace(c.SSID2G) == "" {
		c.SSID2G = "MF289F-OpenWrt-2G"
	} else {
		c.SSID2G = strings.TrimSpace(c.SSID2G)
	}
	if strings.TrimSpace(c.SSID5G) == "" {
		c.SSID5G = "MF289F-OpenWrt-5G"
	} else {
		c.SSID5G = strings.TrimSpace(c.SSID5G)
	}

	if !hostnameRe.MatchString(c.Hostname) {
		return c, fmt.Errorf("invalid hostname %q (use letters, digits, hyphens; max 63 chars)", c.Hostname)
	}
	if !countryRe.MatchString(c.Country) {
		return c, fmt.Errorf("invalid Wi-Fi country code %q (must be 2 uppercase ISO letters, e.g. DE)", c.Country)
	}
	if !timezoneRe.MatchString(c.Timezone) {
		return c, fmt.Errorf("invalid POSIX timezone string %q", c.Timezone)
	}
	if !zonenameRe.MatchString(c.ZoneName) {
		return c, fmt.Errorf("invalid IANA zonename %q (e.g. Europe/Berlin)", c.ZoneName)
	}
	if len(c.SSID2G) < 1 || len(c.SSID2G) > 32 || !isPrintableASCII(c.SSID2G) {
		return c, errors.New("2.4 GHz SSID must be 1–32 printable ASCII characters")
	}
	if len(c.SSID5G) < 1 || len(c.SSID5G) > 32 || !isPrintableASCII(c.SSID5G) {
		return c, errors.New("5 GHz SSID must be 1–32 printable ASCII characters")
	}
	if c.SSID2G == "OpenWrt" || c.SSID5G == "OpenWrt" {
		return c, errors.New("SSID cannot be 'OpenWrt' (reserved as the untouched default sentinel for race-free first-boot Wi-Fi activation)")
	}
	if len(c.WPA2Key) < 8 || len(c.WPA2Key) > 63 || !isPrintableASCII(c.WPA2Key) {
		return c, errors.New("WPA2 passphrase must be 8–63 printable ASCII characters")
	}
	if strings.EqualFold(strings.TrimSpace(c.WPA2Key), PlaceholderWPA2Key) {
		return c, fmt.Errorf("refusing placeholder WPA2 key %q — please set your own strong passphrase", PlaceholderWPA2Key)
	}
	return c, nil
}

// RenderFirstBootDefaults generates the race-free 99-asu-defaults.sh first-boot script
// matching community-docs/templates/99-asu-defaults.sh with strict POSIX single-quoting
// so special characters in WPA2 passphrases or SSIDs are never expanded by /bin/sh.
func RenderFirstBootDefaults(cfg WifiDefaultsConfig) (string, error) {
	c, err := cfg.NormalizeAndValidate()
	if err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("# OpenWrt first-boot defaults for ZTE MF289F Ver.A(T2)\n")
	b.WriteString("# Generated by mf289f-flasher (race-free Wi-Fi auto-enable)\n\n")
	b.WriteString("uci -q set system.@system[0].hostname=" + transport.ShellQuote(c.Hostname) + "\n")
	b.WriteString("uci -q set system.@system[0].timezone=" + transport.ShellQuote(c.Timezone) + "\n")
	b.WriteString("uci -q set system.@system[0].zonename=" + transport.ShellQuote(c.ZoneName) + "\n")
	b.WriteString("uci -q commit system\n\n")

	b.WriteString("cat <<'HELPER_EOF' > /usr/sbin/mf289f-apply-wifi-defaults\n")
	b.WriteString("#!/bin/sh\n")
	b.WriteString(". /lib/functions.sh\n\n")
	b.WriteString("WIFI_COUNTRY=" + transport.ShellQuote(c.Country) + "\n")
	b.WriteString("WIFI_SSID_2G=" + transport.ShellQuote(c.SSID2G) + "\n")
	b.WriteString("WIFI_SSID_5G=" + transport.ShellQuote(c.SSID5G) + "\n")
	b.WriteString("WIFI_WPA2_KEY=" + transport.ShellQuote(c.WPA2Key) + "\n\n")
	b.WriteString(`LOCK_FILE="/var/lock/mf289f-wifi.lock"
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
		5g|5G) target_ssid="$WIFI_SSID_5G" ;;
		2g|2G) target_ssid="$WIFI_SSID_2G" ;;
		*) target_ssid="${WIFI_SSID_2G}-${dev}" ;;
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
`)

	if c.MultiCoreTuningEnabled() {
		b.WriteString(`
# Multi-core IRQ/RPS & Software Flow Offloading fix for IPQ4019 + USB3 X24
# Without this, USB3 modem + both ath10k radios contend on CPU0 (~100 Mbps cap).
uci -q set firewall.@defaults[0].flow_offloading='1'
uci -q set firewall.@defaults[0].flow_offloading_hw='0'
uci -q commit firewall
uci -q set network.globals.packet_steering='2'
uci -q commit network

cat <<'IRQ_EOF' > /usr/sbin/mf289f-tune-irq.sh
#!/bin/sh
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

for q in /sys/class/net/wwan0/queues/rx-*/rps_cpus; do
	[ -w "$q" ] && echo d > "$q" 2>/dev/null || true
done
for q in /sys/class/net/wwan0/queues/rx-*/rps_flow_cnt; do
	[ -w "$q" ] && echo 4096 > "$q" 2>/dev/null || true
done
[ -w /proc/sys/net/core/rps_sock_flow_entries ] && echo 8192 > /proc/sys/net/core/rps_sock_flow_entries 2>/dev/null || true

for q in /sys/class/net/phy1-ap*/queues/rx-*/rps_cpus; do
	[ -w "$q" ] && echo 7 > "$q" 2>/dev/null || true
done
exit 0
IRQ_EOF
chmod 755 /usr/sbin/mf289f-tune-irq.sh
if ! `)
		b.WriteString(tuning.InstallPacketSteering)
		b.WriteString(`then
	logger -t mf289f "Could not install packet steering hook. Check custom platform settings."
fi
[ -x /etc/init.d/packet_steering ] && /etc/init.d/packet_steering reload >/dev/null 2>&1 || true

mkdir -p /etc/hotplug.d/net
cat <<'NETHP_EOF' > /etc/hotplug.d/net/30-mf289f-tune-irq
#!/bin/sh
[ "$ACTION" = "add" ] && [ -x /usr/sbin/mf289f-tune-irq.sh ] && case "$INTERFACE" in wwan0|phy1-ap*) /usr/sbin/mf289f-tune-irq.sh ;; esac
NETHP_EOF
chmod 755 /etc/hotplug.d/net/30-mf289f-tune-irq

if [ ! -f /etc/rc.local ]; then
	printf '#!/bin/sh\n[ -x /usr/sbin/mf289f-tune-irq.sh ] && /usr/sbin/mf289f-tune-irq.sh\nexit 0\n' > /etc/rc.local
	chmod 755 /etc/rc.local
elif ! grep -q 'mf289f-tune-irq.sh' /etc/rc.local; then
	if grep -q '^exit 0' /etc/rc.local; then
		sed -i '/^exit 0/i [ -x /usr/sbin/mf289f-tune-irq.sh ] && /usr/sbin/mf289f-tune-irq.sh' /etc/rc.local
	else
		printf '\n[ -x /usr/sbin/mf289f-tune-irq.sh ] && /usr/sbin/mf289f-tune-irq.sh\n' >> /etc/rc.local
	fi
fi
grep -qxF '/usr/sbin/mf289f-tune-irq.sh' /etc/sysupgrade.conf 2>/dev/null || echo '/usr/sbin/mf289f-tune-irq.sh' >> /etc/sysupgrade.conf
grep -qxF '/etc/hotplug.d/net/30-mf289f-tune-irq' /etc/sysupgrade.conf 2>/dev/null || echo '/etc/hotplug.d/net/30-mf289f-tune-irq' >> /etc/sysupgrade.conf
/usr/sbin/mf289f-tune-irq.sh
`)
	}

	b.WriteString("exit 0\n")
	return b.String(), nil
}
