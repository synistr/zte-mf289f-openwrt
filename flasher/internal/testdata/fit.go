package testdata

import (
	"archive/tar"
	"bytes"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"

	backendfile "github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/squashfs"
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
	var out bytes.Buffer
	tw := tar.NewWriter(&out)
	add := func(name string, data []byte) {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data))})
		_, _ = tw.Write(data)
	}
	prefix := "sysupgrade-" + profile + "/"
	add(prefix+"CONTROL", []byte("BOARD="+profile+"\n"))
	add(prefix+"kernel", kernel)
	add(prefix+"root", BuildRootFS(profile))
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
	packages := []string{
		"base-files", "busybox", "kernel", "libc", "logd", "netifd", "dnsmasq", "dropbear", "firewall4", "fstools", "mtd",
		"procd", "procd-ujail", "ubus", "ubusd", "uci", "uclient-fetch", "nftables-json", "odhcp6c", "odhcpd-ipv6only",
		"ath10k-board-qca4019", "kmod-ath10k-ct", "ath10k-firmware-qca4019-ct", "wpad-basic-mbedtls", "kmod-gpio-button-hotplug",
		"kmod-usb-dwc3", "kmod-usb-dwc3-qcom", "kmod-usb3", "kmod-usb-net-qmi-wwan", "kmod-usb-serial-option", "uqmi",
	}
	if profile == "zte_mf289f" {
		packages = append(packages, "ath10k-firmware-qca9984-ct")
	}
	packages = append(packages, extra...)
	return buildRootFS(packages, release, defaults)
}

// BuildRootFSWithPackages returns a structurally valid fixture containing the
// exact package metadata requested by a verifier regression test.
func BuildRootFSWithPackages(packages []string) []byte {
	return buildRootFS(packages, "24.10.8", "")
}

func buildRootFS(packages []string, release, defaults string) []byte {
	tmp, err := os.CreateTemp("", "mf289f-test-rootfs-*.squashfs")
	if err != nil {
		panic(err)
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	sqfs, err := squashfs.Create(backendfile.New(tmp, false), 0, 0, 4096)
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(sqfs.Workspace())

	writeTestRootFile(sqfs.Workspace(), "etc/openwrt_release", []byte("DISTRIB_RELEASE='"+release+"'\n"))
	if defaults != "" {
		writeTestRootFile(sqfs.Workspace(), "etc/uci-defaults/99-asu-defaults", []byte(defaults))
	}
	for _, pkg := range packages {
		writeTestRootFile(sqfs.Workspace(), filepath.Join("lib/apk/packages", pkg+".list"), []byte("fixture\n"))
	}
	for _, name := range []string{
		"etc/board.d/02_network",
		"etc/init.d/network",
		"etc/init.d/dropbear",
		"etc/init.d/dnsmasq",
		"lib/upgrade/platform.sh",
		"sbin/sysupgrade",
		"usr/libexec/validate_firmware_image",
	} {
		writeTestRootFile(sqfs.Workspace(), name, []byte("#!/bin/sh\n"))
	}
	if err := sqfs.Finalize(squashfs.FinalizeOptions{
		Compression: &squashfs.CompressorGzip{CompressionLevel: 9, WindowSize: 15},
	}); err != nil {
		panic(err)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		panic(err)
	}
	root, err := io.ReadAll(tmp)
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
