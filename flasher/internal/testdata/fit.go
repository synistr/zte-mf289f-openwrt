package testdata

import (
	"archive/tar"
	"bytes"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	fdtMagic     = uint32(0xd00dfeed)
	fdtBeginNode = uint32(1)
	fdtEndNode   = uint32(2)
	fdtProp      = uint32(3)
	fdtEnd       = uint32(9)
	defaultCfg   = "config@ap.dk04.1-c1"
	loadEntry    = uint32(0x80208000)
)

// BuildFIT returns a minimal image with a real embedded device tree identity.
func BuildFIT(profile, compatible, model, kernelDesc, hashAlgo string, ramdisk bool) []byte {
	dtb := buildDTB(compatible, model)
	var stringsBlock bytes.Buffer
	strOff := func(value string) uint32 {
		off := uint32(stringsBlock.Len())
		stringsBlock.WriteString(value)
		stringsBlock.WriteByte(0)
		return off
	}
	var structure bytes.Buffer
	writeU32 := func(value uint32) { _ = binary.Write(&structure, binary.BigEndian, value) }
	pad := func() {
		for structure.Len()%4 != 0 {
			structure.WriteByte(0)
		}
	}
	begin := func(name string) {
		writeU32(fdtBeginNode)
		structure.WriteString(name)
		structure.WriteByte(0)
		pad()
	}
	end := func() { writeU32(fdtEndNode) }
	prop := func(name string, data []byte) {
		writeU32(fdtProp)
		writeU32(uint32(len(data)))
		writeU32(strOff(name))
		structure.Write(data)
		pad()
	}
	propString := func(name, value string) { prop(name, append([]byte(value), 0)) }
	propU32 := func(name string, value uint32) {
		var data [4]byte
		binary.BigEndian.PutUint32(data[:], value)
		prop(name, data[:])
	}

	begin("")
	begin("images")
	begin("kernel-1")
	kernelData := []byte("synthetic OpenWrt kernel fixture")
	propString("description", kernelDesc)
	propString("type", "kernel")
	propU32("load", loadEntry)
	propU32("entry", loadEntry)
	prop("data", kernelData)
	begin("hash-1")
	propString("algo", hashAlgo)
	prop("value", fitHash(hashAlgo, kernelData))
	end()
	end()
	begin("fdt-1")
	propString("description", "ARM OpenWrt "+profile+" device tree blob")
	propString("type", "flat_dt")
	prop("data", dtb)
	begin("hash-1")
	propString("algo", hashAlgo)
	prop("value", fitHash(hashAlgo, dtb))
	end()
	end()
	if ramdisk {
		ramdiskData := []byte("synthetic OpenWrt ramdisk fixture")
		begin("ramdisk-1")
		propString("type", "ramdisk")
		prop("data", ramdiskData)
		begin("hash-1")
		propString("algo", hashAlgo)
		prop("value", fitHash(hashAlgo, ramdiskData))
		end()
		end()
	}
	end()
	begin("configurations")
	propString("default", defaultCfg)
	begin(defaultCfg)
	propString("kernel", "kernel-1")
	propString("fdt", "fdt-1")
	if ramdisk {
		propString("ramdisk", "ramdisk-1")
	}
	end()
	end()
	end()
	writeU32(fdtEnd)
	return finishFDT(structure.Bytes(), stringsBlock.Bytes())
}

func fitHash(algo string, data []byte) []byte {
	switch algo {
	case "crc32":
		var out [4]byte
		binary.BigEndian.PutUint32(out[:], crc32.ChecksumIEEE(data))
		return out[:]
	case "md5":
		sum := md5.Sum(data)
		return sum[:]
	case "sha256":
		sum := sha256.Sum256(data)
		return sum[:]
	default:
		sum := sha1.Sum(data)
		return sum[:]
	}
}

func buildDTB(compatible, model string) []byte {
	var stringsBlock bytes.Buffer
	strOff := func(value string) uint32 {
		off := uint32(stringsBlock.Len())
		stringsBlock.WriteString(value)
		stringsBlock.WriteByte(0)
		return off
	}
	var structure bytes.Buffer
	writeU32 := func(value uint32) { _ = binary.Write(&structure, binary.BigEndian, value) }
	propString := func(name, value string) {
		data := append([]byte(value), 0)
		writeU32(fdtProp)
		writeU32(uint32(len(data)))
		writeU32(strOff(name))
		structure.Write(data)
		for structure.Len()%4 != 0 {
			structure.WriteByte(0)
		}
	}
	writeU32(fdtBeginNode)
	writeU32(0)
	propString("compatible", compatible)
	propString("model", model)
	writeU32(fdtEndNode)
	writeU32(fdtEnd)
	return finishFDT(structure.Bytes(), stringsBlock.Bytes())
}

func finishFDT(structure, stringsBlock []byte) []byte {
	offStruct := uint32(40)
	sizeStruct := uint32(len(structure))
	offStrings := offStruct + sizeStruct
	sizeStrings := uint32(len(stringsBlock))
	var out bytes.Buffer
	for _, value := range []uint32{fdtMagic, offStrings + sizeStrings, offStruct, offStrings, 40, 17, 16, 0, sizeStrings, sizeStruct} {
		_ = binary.Write(&out, binary.BigEndian, value)
	}
	out.Write(structure)
	out.Write(stringsBlock)
	return out.Bytes()
}

// BuildSysupgrade returns a minimal OpenWrt sysupgrade tar for one profile.
func BuildSysupgrade(profile string, kernel []byte) []byte {
	ver := regexp.MustCompile("Linux-([0-9.]+)").FindSubmatch(kernel)
	return BuildSysupgradeWithRoot(profile, kernel, BuildTestRoot(profile, nil, "24.10.8", "", string(ver[1]), nil))
}

func BuildSysupgradeWithRoot(profile string, kernel, root []byte) []byte {
	var out bytes.Buffer
	tw := tar.NewWriter(&out)
	add := func(name string, data []byte) {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data))})
		_, _ = tw.Write(data)
	}
	prefix := "sysupgrade-" + profile + "/"
	add(prefix+"CONTROL", []byte("BOARD="+profile+"\n"))
	add(prefix+"kernel", kernel)
	add(prefix+"root", root)
	_ = tw.Close()
	return out.Bytes()
}

// BuildRootFS returns a minimal valid OpenWrt-like SquashFS fixture with the
// packages and files required by the production verifier.
func BuildRootFS(profile string) []byte {
	return BuildRootFSWithExtraPackages(profile, nil)
}

// BuildRootFSWithExtraPackages adds package markers to the standard fixture.
func BuildRootFSWithExtraPackages(profile string, extra []string) []byte {
	return BuildASURootFS(profile, extra, "24.10.8", "")
}

// BuildASURootFS adds release-specific metadata and optional personalized defaults.
func BuildASURootFS(profile string, extra []string, release, defaults string) []byte {
	kernel := "6.6.144"
	if strings.HasPrefix(release, "25.") {
		kernel = "6.12.112"
	}
	return BuildTestRoot(profile, extra, release, defaults, kernel, nil)
}

// BuildTestRoot allows a test to remove real files independently of the package records.
func BuildTestRoot(profile string, extra []string, release, defaults, kernel string, edit func(string)) []byte {
	packages := []string{
		"ca-bundle", "kmod-leds-gpio", "kmod-nft-offload", "libgcc1", "libustream-mbedtls20201210",
		"ppp", "ppp-mod-pppoe", "uboot-envtools", "urandom-seed", "urngd", "wifi-scripts",
		"base-files", "busybox", "kernel", "libc", "logd", "netifd", "dnsmasq", "dropbear", "firewall4", "fstools", "mtd",
		"procd", "procd-ujail", "ubus", "ubusd", "uci", "uclient-fetch", "nftables-json", "odhcp6c", "odhcpd-ipv6only",
		"ath10k-board-qca4019", "kmod-ath10k-ct", "ath10k-firmware-qca4019-ct", "wpad-basic-mbedtls", "kmod-gpio-button-hotplug",
		"kmod-usb-dwc3", "kmod-usb-dwc3-qcom", "kmod-usb3", "kmod-usb-net-qmi-wwan", "kmod-usb-serial-option", "uqmi",
	}
	if profile == "zte_mf289f" {
		packages = append(packages, "ath10k-firmware-qca9984-ct")
	}
	if strings.HasPrefix(release, "24.") {
		packages = append(packages, "opkg")
	} else {
		packages = append(packages, "apk-mbedtls")
	}
	packages = append(packages, extra...)
	return buildRootFS(packages, release, defaults, kernel, edit)
}

// BuildRootFSWithPackages returns a structurally valid fixture containing the
// exact package metadata requested by a verifier regression test.
func BuildRootFSWithPackages(packages []string) []byte {
	return buildRootFS(packages, "24.10.8", "", "6.6.144", nil)
}

func buildRootFS(packages []string, release, defaults, kernel string, edit func(string)) []byte {
	work, err := os.MkdirTemp("", "mf289f-test-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(work)
	dir := filepath.Join(work, "root")
	write := func(name, contents string) { writeTestRootFile(dir, name, []byte(contents)) }
	link := func(name, target string) {
		dst := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			panic(err)
		}
		if err := os.Symlink(target, dst); err != nil {
			panic(err)
		}
	}
	write("etc/openwrt_release", "DISTRIB_RELEASE='"+release+"'\nDISTRIB_TARGET='ipq40xx/generic'\n")
	if defaults != "" {
		write("etc/uci-defaults/99-asu-defaults", defaults)
	}
	pkgDir := "lib/apk/packages"
	if strings.HasPrefix(release, "24.") {
		pkgDir = "usr/lib/opkg/info"
	}
	for _, pkg := range packages {
		write(filepath.Join(pkgDir, pkg+".list"), "fixture\n")
	}
	for _, name := range []string{
		"etc/preinit", "etc/rc.common", "etc/inittab", "etc/config/dhcp", "etc/config/dropbear",
		"lib/upgrade/platform.sh", "sbin/wifi", "sbin/sysupgrade", "usr/libexec/validate_firmware_image",
	} {
		write(name, "#!/bin/sh\nexit 0\n")
	}
	write("etc/board.d/02_network", "zte,mf289f) ;;\nzte,mf286d) ;;\n")
	link("bin/sh", "busybox")
	link("lib/ld-musl-armhf.so.1", "libc.so")
	for _, name := range []string{"boot", "network", "firewall", "dnsmasq", "dropbear", "wpad"} {
		write("etc/init.d/"+name, "#!/bin/sh /etc/rc.common\nSTART=19\n")
		link("etc/rc.d/S19"+name, "../init.d/"+name)
	}
	for _, name := range []string{"bin/busybox", "bin/ubus", "lib/libc.so", "sbin/init", "sbin/procd", "sbin/ubusd", "sbin/uci", "sbin/netifd", "sbin/uqmi", "usr/sbin/dropbear", "usr/sbin/dnsmasq", "usr/sbin/wpad"} {
		writeTestRootFile(dir, name, fixtureELF(false))
	}
	for _, name := range []string{"ath10k_core", "ath10k_pci", "dwc3", "dwc3-qcom", "qmi_wwan", "option"} {
		writeTestRootFile(dir, "lib/modules/"+kernel+"/"+name+".ko", fixtureELF(true))
	}
	for _, radio := range []string{"QCA4019", "QCA9984"} {
		for _, file := range []string{"board-2.bin", "firmware-5.bin"} {
			write("lib/firmware/ath10k/"+radio+"/hw1.0/"+file, "fixture")
		}
	}
	if edit != nil {
		edit(dir)
	}
	// Use OpenWrt's SquashFS format, including the ARM branch filter.
	image := filepath.Join(work, "root.sqfs")
	cmd := exec.Command("mksquashfs", dir, image, "-noappend", "-no-xattrs", "-no-progress", "-processors", "1", "-comp", "xz", "-Xbcj", "arm")
	if out, err := cmd.CombinedOutput(); err != nil {
		panic(fmt.Sprintf("test image creation requires squashfs-tools: %v %s", err, out))
	}
	root, err := os.ReadFile(image)
	if err != nil {
		panic(err)
	}
	return root
}

func writeTestRootFile(root, name string, data []byte) {
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		panic(err)
	}
	if err := os.WriteFile(path, data, 0o755); err != nil {
		panic(err)
	}
}

// Minimal ELF32 ARM headers with one load segment or a .text section.
// Fixtures contain no program instructions.
func fixtureELF(module bool) []byte {
	buf := make([]byte, 192)
	copy(buf, "\x7fELF\x01\x01\x01")
	set16 := func(at int, v uint16) { binary.LittleEndian.PutUint16(buf[at:], v) }
	set32 := func(at int, v uint32) { binary.LittleEndian.PutUint32(buf[at:], v) }
	set16(18, 40) // EM_ARM
	set32(20, 1)
	set16(40, 52)
	if module {
		set16(16, 1) // ET_REL
		set32(32, 52)
		set16(46, 40)
		set16(48, 3)
		set16(50, 1)
		set32(92+4, 3) // string table
		set32(92+16, 172)
		set32(92+20, 7)
		set32(132, 1)
		set32(132+4, 1)
		set32(132+16, 180)
		set32(132+20, 4)
		copy(buf[172:], "\x00.text\x00")
	} else {
		set16(16, 2) // ET_EXEC
		set32(28, 52)
		set16(42, 32)
		set16(44, 1)
		set32(52, 1)
		set32(68, uint32(len(buf)))
		set32(72, uint32(len(buf)))
		set32(76, 5)
	}
	return buf
}
