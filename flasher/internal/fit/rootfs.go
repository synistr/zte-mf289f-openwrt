package fit

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/CalebQ42/squashfs"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/device"
)

// Use the reader with ARM BCJ support. OpenWrt uses this XZ filter on
// executable blocks, even when the package directory needs only plain XZ.
// Resolve one component at a time so Windows host separators never enter
// the image path. Keep directory metadata local to this one audit.
type rootFS struct {
	dirs map[string]squashfs.FS
}

func (r rootFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, fs.ErrInvalid
	}
	dir := r.dirs[""]
	prefix := ""
	for {
		part, rest, more := strings.Cut(name, "/")
		if !more {
			return dir.Open(part)
		}
		prefix += part + "/"
		next, ok := r.dirs[prefix]
		if !ok {
			f, err := dir.OpenFile(part)
			if err != nil {
				return nil, err
			}
			next, err = f.FS()
			if err != nil {
				return nil, err
			}
			r.dirs[prefix] = next
		}
		dir, name = next, rest
	}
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

func requiredRootFSPackages(profile device.Profile, manager string) []packageRequirement {
	required := []packageRequirement{
		{AnyOf: []string{"base-files"}},
		{AnyOf: []string{"ca-bundle"}},
		{AnyOf: []string{"kmod-leds-gpio"}},
		{AnyOf: []string{"kmod-nft-offload"}},
		{AnyOf: []string{"libgcc", "libgcc1"}},
		{Description: "libustream-mbedtls", AnyOf: []string{"libustream-mbedtls", "libustream-mbedtls20201210"}},
		{AnyOf: []string{"ppp"}},
		{AnyOf: []string{"ppp-mod-pppoe"}},
		{AnyOf: []string{"uboot-envtools"}},
		{AnyOf: []string{"urandom-seed"}},
		{AnyOf: []string{"urngd"}},
		{AnyOf: []string{"wifi-scripts"}},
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
	if manager == "apk" {
		required = append(required, packageRequirement{AnyOf: []string{"apk-mbedtls"}})
	} else {
		required = append(required, packageRequirement{AnyOf: []string{"opkg"}})
	}
	if profile.ID == device.MF289F {
		required = append(required, packageRequirement{
			Description: "QCA9984 firmware",
			AnyOf:       []string{"ath10k-firmware-qca9984-ct", "ath10k-firmware-qca9984"},
		})
	}
	return required
}

func auditRootFS(root []byte, profile device.Profile, kernelDescription, defaults string) (report *rootFSAudit, err error) {
	// Malformed filesystem metadata must never leave a partially accepted report.
	defer func() {
		if recover() != nil {
			report, err = nil, errors.New("invalid SquashFS data during root filesystem audit")
		}
	}()
	reader, err := squashfs.NewReader(bytes.NewReader(root))
	if err != nil {
		return nil, fmt.Errorf("parse SquashFS: %w", err)
	}
	sqfs := rootFS{dirs: map[string]squashfs.FS{"": reader.FS}}

	manager, packageDir, entries, err := rootFSPackageEntries(sqfs)
	if err != nil {
		return nil, err
	}
	packages := make(map[string]bool)
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".list") {
			continue
		}
		// Meta packages can legitimately have an empty file list.
		if !entry.Type().IsRegular() || entry.Name() == ".list" {
			return nil, fmt.Errorf("invalid %s package record %s", manager, entry.Name())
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
	for _, requirement := range requiredRootFSPackages(profile, manager) {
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

	const releaseFile = "etc/openwrt_release"
	info, err := fs.Stat(sqfs, releaseFile)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 16384 {
		return nil, fmt.Errorf("missing or invalid %s", releaseFile)
	}
	raw, err := fs.ReadFile(sqfs, releaseFile)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", releaseFile, err)
	}
	release, _, target, _ := ParseOpenWrtRelease(string(raw))
	if release == "" {
		return nil, fmt.Errorf("missing DISTRIB_RELEASE in %s", releaseFile)
	}
	if target != "ipq40xx/generic" {
		return nil, fmt.Errorf("expected OpenWrt target ipq40xx/generic, got %q", target)
	}
	if (strings.HasPrefix(release, "24.10.") && manager != "opkg") || (strings.HasPrefix(release, "25.12.") && manager != "apk") {
		return nil, fmt.Errorf("unexpected %s package metadata for OpenWrt %s", manager, release)
	}
	verified, err := verifyRootFiles(sqfs, profile, kernelDescription)
	if err != nil {
		return nil, err
	}
	verified = append(verified, releaseFile)
	if defaults != "" {
		// The contents include private Wi-Fi settings. Compare in memory only.
		const name = "etc/uci-defaults/99-asu-defaults"
		info, err := fs.Stat(sqfs, name)
		if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(defaults)) {
			return nil, fmt.Errorf("missing or unexpected first-boot defaults in %s", name)
		}
		script, err := fs.ReadFile(sqfs, name)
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

func rootFSPackageEntries(sqfs fs.FS) (manager, dir string, entries []fs.DirEntry, err error) {
	entries, apkErr := fs.ReadDir(sqfs, "lib/apk/packages")
	opkgEntries, opkgErr := fs.ReadDir(sqfs, "usr/lib/opkg/info")
	if apkErr == nil && opkgErr == nil {
		return "", "", nil, fmt.Errorf("ambiguous root filesystem contains both apk and opkg package records")
	}
	if apkErr == nil {
		return "apk", "lib/apk/packages", entries, nil
	}
	if opkgErr == nil {
		return "opkg", "usr/lib/opkg/info", opkgEntries, nil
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
