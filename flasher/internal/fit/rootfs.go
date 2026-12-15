package fit

import (
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"

	backendfile "github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/squashfs"
	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/device"
)

const rootfsAuditCacheBytes = 32 * 1024 * 1024

var rootfsCriticalFiles = []string{
	"etc/board.d/02_network",
	"etc/init.d/network",
	"etc/init.d/dropbear",
	"etc/init.d/dnsmasq",
	"lib/upgrade/platform.sh",
	"sbin/sysupgrade",
	"usr/libexec/validate_firmware_image",
}

type rootFSAudit struct {
	Release        string
	PackageManager string
	PackageCount   int
	Packages       []string
	VerifiedFiles  []string
}

type packageRequirement struct {
	Description string
	AnyOf       []string
	Prefix      string
}

func requiredRootFSPackages(profile device.Profile) []packageRequirement {
	required := []packageRequirement{
		{AnyOf: []string{"base-files"}},
		{AnyOf: []string{"busybox"}},
		{AnyOf: []string{"kernel"}},
		{AnyOf: []string{"libc"}},
		{AnyOf: []string{"logd"}},
		{AnyOf: []string{"netifd"}},
		{Description: "dnsmasq", AnyOf: []string{"dnsmasq", "dnsmasq-full"}},
		{AnyOf: []string{"dropbear"}},
		{AnyOf: []string{"firewall4"}},
		{AnyOf: []string{"fstools"}},
		{AnyOf: []string{"mtd"}},
		{AnyOf: []string{"procd"}},
		{AnyOf: []string{"procd-ujail"}},
		{AnyOf: []string{"ubus"}},
		{AnyOf: []string{"ubusd"}},
		{AnyOf: []string{"uci"}},
		{AnyOf: []string{"uclient-fetch"}},
		{Description: "nftables", AnyOf: []string{"nftables", "nftables-json"}},
		{AnyOf: []string{"odhcp6c"}},
		{Description: "odhcpd", AnyOf: []string{"odhcpd-ipv6only", "odhcpd"}},
		{AnyOf: []string{"ath10k-board-qca4019"}},
		{Description: "ath10k driver", AnyOf: []string{"kmod-ath10k-ct", "kmod-ath10k"}},
		{Description: "QCA4019 firmware", AnyOf: []string{"ath10k-firmware-qca4019-ct", "ath10k-firmware-qca4019"}},
		{Description: "WPA access-point service", Prefix: "wpad-"},
		{AnyOf: []string{"kmod-gpio-button-hotplug"}},
		{AnyOf: []string{"kmod-usb-dwc3"}},
		{AnyOf: []string{"kmod-usb-dwc3-qcom"}},
		{AnyOf: []string{"kmod-usb3"}},
		{AnyOf: []string{"kmod-usb-net-qmi-wwan"}},
		{AnyOf: []string{"kmod-usb-serial-option"}},
		{AnyOf: []string{"uqmi"}},
	}
	if profile.ID == device.MF289F {
		required = append(required, packageRequirement{
			Description: "QCA9984 firmware",
			AnyOf:       []string{"ath10k-firmware-qca9984-ct", "ath10k-firmware-qca9984"},
		})
	}
	return required
}

func auditRootFS(root []byte, profile device.Profile, defaults string) (*rootFSAudit, error) {
	tmp, err := os.CreateTemp("", "mf289f-rootfs-*.squashfs")
	if err != nil {
		return nil, fmt.Errorf("create temporary SquashFS: %w", err)
	}
	name := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}()
	if _, err := tmp.Write(root); err != nil {
		return nil, fmt.Errorf("stage SquashFS for inspection: %w", err)
	}

	sqfs, err := squashfs.Read(backendfile.New(tmp, true), int64(len(root)), 0, 0)
	if err != nil {
		return nil, fmt.Errorf("parse SquashFS: %w", err)
	}
	sqfs.SetCacheSize(rootfsAuditCacheBytes)

	manager, packageDir, entries, err := rootFSPackageEntries(sqfs)
	if err != nil {
		return nil, err
	}
	packages := make(map[string]bool)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".list") {
			continue
		}
		packages[strings.TrimSuffix(entry.Name(), ".list")] = true
	}
	if len(packages) == 0 {
		return nil, fmt.Errorf("%s package metadata directory %s contains no installed packages", manager, packageDir)
	}
	packageNames := make([]string, 0, len(packages))
	for name := range packages {
		packageNames = append(packageNames, name)
	}
	sort.Strings(packageNames)

	var missing []string
	for _, requirement := range requiredRootFSPackages(profile) {
		if packageRequirementMet(packages, requirement) {
			continue
		}
		label := requirement.Description
		if label == "" {
			label = strings.Join(requirement.AnyOf, " or ")
		}
		missing = append(missing, label)
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("missing required packages: %s", strings.Join(missing, ", "))
	}

	verified := make([]string, 0, len(rootfsCriticalFiles))
	for _, path := range rootfsCriticalFiles {
		info, err := sqfs.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("required file %s is missing: %w", path, err)
		}
		if info.IsDir() {
			return nil, fmt.Errorf("required file %s is a directory", path)
		}
		verified = append(verified, path)
	}

	const releaseFile = "etc/openwrt_release"
	info, err := sqfs.Stat(releaseFile)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 16384 {
		return nil, fmt.Errorf("missing or invalid %s", releaseFile)
	}
	raw, err := sqfs.ReadFile(releaseFile)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", releaseFile, err)
	}
	release, _, _, _ := ParseOpenWrtRelease(string(raw))
	if release == "" {
		return nil, fmt.Errorf("missing DISTRIB_RELEASE in %s", releaseFile)
	}
	verified = append(verified, releaseFile)
	if defaults != "" {
		// The contents include private Wi-Fi settings. Compare in memory only.
		const name = "etc/uci-defaults/99-asu-defaults"
		info, err := sqfs.Stat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(defaults)) {
			return nil, fmt.Errorf("missing or unexpected first-boot defaults in %s", name)
		}
		script, err := sqfs.ReadFile(name)
		if err != nil || string(script) != defaults {
			return nil, fmt.Errorf("first-boot defaults in %s differ from the requested configuration", name)
		}
		verified = append(verified, name)
	}
	return &rootFSAudit{
		Release:        release,
		PackageManager: manager,
		PackageCount:   len(packages),
		Packages:       packageNames,
		VerifiedFiles:  verified,
	}, nil
}

func rootFSPackageEntries(sqfs *squashfs.FileSystem) (manager, dir string, entries []fs.DirEntry, err error) {
	entries, apkErr := sqfs.ReadDir("lib/apk/packages")
	if apkErr == nil {
		return "apk", "lib/apk/packages", entries, nil
	}
	entries, opkgErr := sqfs.ReadDir("usr/lib/opkg/info")
	if opkgErr == nil {
		return "opkg", "usr/lib/opkg/info", entries, nil
	}
	return "", "", nil, fmt.Errorf("installed package metadata unavailable (apk: %v; opkg: %v)", apkErr, opkgErr)
}

func packageRequirementMet(packages map[string]bool, requirement packageRequirement) bool {
	for _, name := range requirement.AnyOf {
		if packages[name] {
			return true
		}
	}
	if requirement.Prefix != "" {
		for name := range packages {
			if strings.HasPrefix(name, requirement.Prefix) {
				return true
			}
		}
	}
	return false
}

// ParseOpenWrtRelease reads OpenWrt metadata without evaluating shell expressions.
func ParseOpenWrtRelease(text string) (release, rev, target, taints string) {
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(raw), "=")
		if !found {
			continue
		}
		val := strings.Trim(value, `"'`)
		switch key {
		case "DISTRIB_RELEASE":
			release = val
		case "DISTRIB_REVISION":
			rev = val
		case "DISTRIB_TARGET":
			target = val
		case "DISTRIB_TAINTS":
			taints = val
		}
	}
	return
}
