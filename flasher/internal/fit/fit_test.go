package fit

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/device"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/testdata"
)

func buildSyntheticDTB(compatible, model string) []byte {
	var stringsBlock bytes.Buffer
	strOff := func(s string) uint32 {
		off := uint32(stringsBlock.Len())
		stringsBlock.WriteString(s)
		stringsBlock.WriteByte(0)
		return off
	}
	var structure bytes.Buffer
	writeU32 := func(v uint32) { _ = binary.Write(&structure, binary.BigEndian, v) }
	writeProp := func(name, value string) {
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
	writeProp("compatible", compatible)
	writeProp("model", model)
	writeU32(fdtEndNode)
	writeU32(fdtEnd)
	offStruct := uint32(40)
	sizeStruct := uint32(structure.Len())
	offStrings := offStruct + sizeStruct
	sizeStrings := uint32(stringsBlock.Len())
	var out bytes.Buffer
	for _, value := range []uint32{FDTHeaderMagic, offStrings + sizeStrings, offStruct, offStrings, 40, 17, 16, 0, sizeStrings, sizeStruct} {
		_ = binary.Write(&out, binary.BigEndian, value)
	}
	out.Write(structure.Bytes())
	out.Write(stringsBlock.Bytes())
	return out.Bytes()
}

func TestMF286DImageIdentity(t *testing.T) {
	kernel := testdata.BuildFIT("zte_mf286d", "zte,mf286d", "ZTE MF286D", "ARM OpenWrt Linux-6.12.112", "sha1", false)
	initramfs := filepath.Join(t.TempDir(), "mf286d.itb")
	if err := os.WriteFile(initramfs, kernel, 0o600); err != nil {
		t.Fatal(err)
	}
	initRep, err := VerifyInitramfsForProfile(initramfs, device.MF286D, false)
	if err != nil {
		t.Fatal(err)
	}
	if initRep.DeviceID != device.MF286D || initRep.Board != "zte_mf286d" || initRep.FIT.DeviceTreeModel != "ZTE MF286D" {
		t.Fatalf("unexpected MF286D initramfs report: %+v", initRep)
	}
	if _, err := VerifyInitramfsForProfile(initramfs, device.MF289F, false); err == nil {
		t.Fatal("MF286D initramfs must not pass the MF289F profile check")
	}

	sysupgrade := filepath.Join(t.TempDir(), "mf286d-sysupgrade.bin")
	if err := os.WriteFile(sysupgrade, testdata.BuildSysupgrade("zte_mf286d", kernel), 0o600); err != nil {
		t.Fatal(err)
	}
	sysRep, err := VerifySysupgradeForProfile(sysupgrade, device.MF286D)
	if err != nil {
		t.Fatal(err)
	}
	if sysRep.DeviceID != device.MF286D || sysRep.Board != "zte_mf286d" {
		t.Fatalf("unexpected MF286D sysupgrade report: %+v", sysRep)
	}
}

// buildSyntheticFITWithDesc creates a minimal valid FDT/FIT binary with an optional kernel description.
func buildSyntheticFITWithDesc(defaultCfg string, loadAddr, entryAddr uint32, hashAlgo string, includeRamdisk bool, kernelDesc string) []byte {
	var strBuf bytes.Buffer
	strOff := func(s string) uint32 {
		off := uint32(strBuf.Len())
		strBuf.WriteString(s)
		strBuf.WriteByte(0)
		return off
	}

	var st bytes.Buffer
	writeU32 := func(v uint32) { _ = binary.Write(&st, binary.BigEndian, v) }
	pad4 := func() {
		for st.Len()%4 != 0 {
			st.WriteByte(0)
		}
	}
	begin := func(name string) {
		writeU32(fdtBeginNode)
		st.WriteString(name)
		st.WriteByte(0)
		pad4()
	}
	end := func() { writeU32(fdtEndNode) }
	propStr := func(name, val string) {
		b := append([]byte(val), 0)
		writeU32(fdtProp)
		writeU32(uint32(len(b)))
		writeU32(strOff(name))
		st.Write(b)
		pad4()
	}
	propU32 := func(name string, val uint32) {
		writeU32(fdtProp)
		writeU32(4)
		writeU32(strOff(name))
		writeU32(val)
	}
	propData := func(name string, val []byte) {
		writeU32(fdtProp)
		writeU32(uint32(len(val)))
		writeU32(strOff(name))
		st.Write(val)
		pad4()
	}

	begin("")
	begin("images")
	begin("kernel-1")
	kernelData := []byte("synthetic OpenWrt kernel fixture")
	if kernelDesc != "" {
		propStr("description", kernelDesc)
	}
	propStr("type", "kernel")
	propU32("load", loadAddr)
	propU32("entry", entryAddr)
	propData("data", kernelData)
	begin("hash-1")
	propStr("algo", hashAlgo)
	propData("value", testFITHash(hashAlgo, kernelData))
	end()
	end()
	begin("fdt-1")
	fdtData := buildSyntheticDTB("zte,mf289f", "ZTE MF289F")
	propStr("description", "ARM OpenWrt zte_mf289f device tree blob")
	propStr("type", "flat_dt")
	propData("data", fdtData)
	begin("hash-1")
	propStr("algo", hashAlgo)
	propData("value", testFITHash(hashAlgo, fdtData))
	end()
	end()
	if includeRamdisk {
		ramdiskData := []byte("synthetic OpenWrt ramdisk fixture")
		begin("ramdisk-1")
		propStr("type", "ramdisk")
		propU32("load", 0x86000000)
		propData("data", ramdiskData)
		begin("hash-1")
		propStr("algo", hashAlgo)
		propData("value", testFITHash(hashAlgo, ramdiskData))
		end()
		end()
	}
	end() // images

	begin("configurations")
	propStr("default", defaultCfg)
	begin(defaultCfg)
	propStr("kernel", "kernel-1")
	propStr("fdt", "fdt-1")
	if includeRamdisk {
		propStr("ramdisk", "ramdisk-1")
	}
	end()
	end() // configurations
	end() // root
	writeU32(fdtEnd)

	offStruct := uint32(40)
	sizeStruct := uint32(st.Len())
	offStrings := offStruct + sizeStruct
	sizeStrings := uint32(strBuf.Len())
	totalSize := offStrings + sizeStrings

	var hdr bytes.Buffer
	for _, v := range []uint32{
		FDTHeaderMagic, totalSize, offStruct, offStrings, 40, 17, 16, 0, sizeStrings, sizeStruct,
	} {
		_ = binary.Write(&hdr, binary.BigEndian, v)
	}
	hdr.Write(st.Bytes())
	hdr.Write(strBuf.Bytes())
	return hdr.Bytes()
}

func testFITHash(algo string, data []byte) []byte {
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

// buildSyntheticFIT creates a minimal valid FDT/FIT binary for unit testing.
func buildSyntheticFIT(defaultCfg string, loadAddr, entryAddr uint32, hashAlgo string, includeRamdisk bool) []byte {
	return buildSyntheticFITWithDesc(defaultCfg, loadAddr, entryAddr, hashAlgo, includeRamdisk, "ARM OpenWrt Linux-6.6.144")
}

func TestSyntheticFITValidation(t *testing.T) {
	good := buildSyntheticFIT(ExpectedDefaultConfig, uint32(ExpectedLoadEntry), uint32(ExpectedLoadEntry), "sha1", false)
	info, err := ParseFIT(good)
	if err != nil {
		t.Fatalf("ParseFIT good failed: %v", err)
	}
	if err := ValidateMF289FUBoot(info, false); err != nil {
		t.Fatalf("ValidateMF289FUBoot good failed: %v", err)
	}
	if info.VerifiedHashNodes != 2 {
		t.Fatalf("expected two verified hash nodes, got %d", info.VerifiedHashNodes)
	}
	corrupt := append([]byte(nil), good...)
	if at := bytes.Index(corrupt, []byte("synthetic OpenWrt kernel fixture")); at >= 0 {
		corrupt[at] ^= 0x01
	} else {
		t.Fatal("synthetic kernel payload not found")
	}
	if _, err := ParseFIT(corrupt); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("expected corrupted FIT payload rejection, got %v", err)
	}
	corruptFDT := append([]byte(nil), good...)
	if at := bytes.Index(corruptFDT, []byte("ZTE MF289F")); at >= 0 {
		corruptFDT[at] ^= 0x01
	} else {
		t.Fatal("synthetic FDT payload not found")
	}
	if _, err := ParseFIT(corruptFDT); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("expected corrupted default FDT rejection, got %v", err)
	}
	wrongKernelRef := append([]byte(nil), good...)
	if at := bytes.LastIndex(wrongKernelRef, []byte("kernel-1\x00")); at >= 0 {
		copy(wrongKernelRef[at:], []byte("kernel-X\x00"))
	} else {
		t.Fatal("synthetic default kernel reference not found")
	}
	if _, err := ParseFIT(wrongKernelRef); err == nil || !strings.Contains(err.Error(), "invalid kernel image") {
		t.Fatalf("expected invalid default kernel reference rejection, got %v", err)
	}

	// Reject sha256 (U-Boot 2012.07 incompatibility)
	badHash := buildSyntheticFIT(ExpectedDefaultConfig, uint32(ExpectedLoadEntry), uint32(ExpectedLoadEntry), "sha256", false)
	info, err = ParseFIT(badHash)
	if err != nil {
		t.Fatalf("ParseFIT sha256 failed: %v", err)
	}
	if err := ValidateMF289FUBoot(info, false); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("expected sha256 rejection, got: %v", err)
	}

	// Reject wrong load address
	badLoad := buildSyntheticFIT(ExpectedDefaultConfig, 0x84000000, uint32(ExpectedLoadEntry), "crc32", false)
	info, _ = ParseFIT(badLoad)
	if err := ValidateMF289FUBoot(info, false); err == nil || !strings.Contains(err.Error(), "Load Address") {
		t.Fatalf("expected load address error, got: %v", err)
	}

	// Reject ramdisk when allowRamdisk=false, warn when allowRamdisk=true
	withRD := buildSyntheticFIT(ExpectedDefaultConfig, uint32(ExpectedLoadEntry), uint32(ExpectedLoadEntry), "crc32", true)
	info, err = ParseFIT(withRD)
	if err != nil {
		t.Fatalf("ParseFIT ramdisk failed: %v", err)
	}
	if !info.HasRamdisk {
		t.Fatal("expected HasRamdisk=true")
	}
	if err := ValidateMF289FUBoot(info, false); err == nil {
		t.Fatal("expected ramdisk rejection when allowRamdisk=false")
	}
	if err := ValidateMF289FUBoot(info, true); err != nil || len(info.Warnings) == 0 {
		t.Fatalf("expected warning & pass when allowRamdisk=true, got err=%v warnings=%v", err, info.Warnings)
	}

	// Newer Linux 6.12 (OpenWrt 25.12.x) with valid DE B08 U-Boot FIT metadata must be accepted
	linux612 := buildSyntheticFITWithDesc(ExpectedDefaultConfig, uint32(ExpectedLoadEntry), uint32(ExpectedLoadEntry), "sha1", false, "ARM OpenWrt Linux-6.12.112")
	info, err = ParseFIT(linux612)
	if err != nil {
		t.Fatalf("ParseFIT linux612 failed: %v", err)
	}
	if info.KernelDescription != "ARM OpenWrt Linux-6.12.112" {
		t.Fatalf("expected KernelDescription parsed, got %q", info.KernelDescription)
	}
	if info.DeviceTreeModel != "ZTE MF289F" || len(info.DeviceTreeCompatibles) != 1 || info.DeviceTreeCompatibles[0] != "zte,mf289f" {
		t.Fatalf("expected strict embedded MF289F identity, got %+v", info)
	}
	if err := ValidateMF289FUBoot(info, false); err != nil {
		t.Fatalf("expected valid Linux 6.12 / 25.12 FIT to pass, got: %v", err)
	}

	// Empty hash* child node alongside valid hash-1 must be rejected (matches U-Boot)
	emptyHash := buildSyntheticFITWithEmptyHashNode()
	if _, err := ParseFIT(emptyHash); err == nil || !strings.Contains(err.Error(), "incomplete hash metadata") {
		t.Fatalf("expected empty hash node rejection, got: %v", err)
	}
}

func buildSyntheticFITWithEmptyHashNode() []byte {
	var st, strBuf bytes.Buffer
	strMap := map[string]uint32{}
	strOff := func(s string) uint32 {
		if off, ok := strMap[s]; ok {
			return off
		}
		off := uint32(strBuf.Len())
		strBuf.WriteString(s)
		strBuf.WriteByte(0)
		strMap[s] = off
		return off
	}
	pad4 := func() {
		for st.Len()%4 != 0 {
			st.WriteByte(0)
		}
	}
	writeU32 := func(v uint32) { _ = binary.Write(&st, binary.BigEndian, v) }
	begin := func(name string) {
		writeU32(fdtBeginNode)
		st.WriteString(name)
		st.WriteByte(0)
		pad4()
	}
	end := func() { writeU32(fdtEndNode) }
	propStr := func(name, val string) {
		b := append([]byte(val), 0)
		writeU32(fdtProp)
		writeU32(uint32(len(b)))
		writeU32(strOff(name))
		st.Write(b)
		pad4()
	}
	propU32 := func(name string, val uint32) {
		writeU32(fdtProp)
		writeU32(4)
		writeU32(strOff(name))
		writeU32(val)
	}
	propData := func(name string, val []byte) {
		writeU32(fdtProp)
		writeU32(uint32(len(val)))
		writeU32(strOff(name))
		st.Write(val)
		pad4()
	}
	kernelData := []byte("synthetic OpenWrt kernel fixture")
	fdtData := buildSyntheticDTB("zte,mf289f", "ZTE MF289F")

	begin("")
	begin("images")
	begin("kernel-1")
	propStr("type", "kernel")
	propU32("load", uint32(ExpectedLoadEntry))
	propU32("entry", uint32(ExpectedLoadEntry))
	propData("data", kernelData)
	begin("hash-1")
	propStr("algo", "sha1")
	propData("value", testFITHash("sha1", kernelData))
	end()
	begin("hash-empty")
	end()
	end()
	begin("fdt-1")
	propStr("type", "flat_dt")
	propData("data", fdtData)
	begin("hash-1")
	propStr("algo", "sha1")
	propData("value", testFITHash("sha1", fdtData))
	end()
	end()
	end()
	begin("configurations")
	propStr("default", ExpectedDefaultConfig)
	begin(ExpectedDefaultConfig)
	propStr("kernel", "kernel-1")
	propStr("fdt", "fdt-1")
	end()
	end()
	end()
	writeU32(fdtEnd)

	offStruct := uint32(40)
	sizeStruct := uint32(st.Len())
	offStrings := offStruct + sizeStruct
	sizeStrings := uint32(strBuf.Len())
	totalSize := offStrings + sizeStrings
	var hdr bytes.Buffer
	for _, v := range []uint32{
		FDTHeaderMagic, totalSize, offStruct, offStrings, 40, 17, 16, 0, sizeStrings, sizeStruct,
	} {
		_ = binary.Write(&hdr, binary.BigEndian, v)
	}
	hdr.Write(st.Bytes())
	hdr.Write(strBuf.Bytes())
	return hdr.Bytes()
}

func TestSyntheticSysupgrade(t *testing.T) {
	dir := t.TempDir()
	goodKernel := buildSyntheticFIT(ExpectedDefaultConfig, uint32(ExpectedLoadEntry), uint32(ExpectedLoadEntry), "crc32", false)
	goodRoot := testdata.BuildRootFS("zte_mf289f")

	makeTar := func(name, control string, kernel, root []byte) string {
		p := filepath.Join(dir, name)
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		add := func(n string, b []byte) {
			_ = tw.WriteHeader(&tar.Header{Name: n, Mode: 0644, Size: int64(len(b))})
			_, _ = tw.Write(b)
		}
		if control != "" {
			add("sysupgrade-zte_mf289f/CONTROL", []byte(control))
		}
		if kernel != nil {
			add("sysupgrade-zte_mf289f/kernel", kernel)
		}
		if root != nil {
			add("sysupgrade-zte_mf289f/root", root)
		}
		_ = tw.Close()
		if err := os.WriteFile(p, buf.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	okPath := makeTar("ok.bin", "BOARD=zte_mf289f\n", goodKernel, goodRoot)
	rep, err := VerifySysupgrade(okPath)
	if err != nil {
		t.Fatalf("VerifySysupgrade ok failed: %v", err)
	}
	if rep.Board != "zte_mf289f" || rep.HeadroomBytes < MinMTD17Headroom {
		t.Fatalf("unexpected report: %+v", rep)
	}

	rawTar, err := os.ReadFile(okPath)
	if err != nil {
		t.Fatal(err)
	}
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	if _, err := gz.Write(rawTar); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	gzipPath := filepath.Join(dir, "ok.bin.gz")
	if err := os.WriteFile(gzipPath, compressed.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifySysupgrade(gzipPath); err != nil {
		t.Fatalf("valid gzip sysupgrade failed: %v", err)
	}
	corruptGzip := append([]byte(nil), compressed.Bytes()...)
	corruptGzip[len(corruptGzip)-1] ^= 0xff
	corruptGzipPath := filepath.Join(dir, "corrupt-gzip.bin")
	if err := os.WriteFile(corruptGzipPath, corruptGzip, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifySysupgrade(corruptGzipPath); err == nil || !strings.Contains(err.Error(), "compressed sysupgrade stream") {
		t.Fatalf("expected corrupt gzip trailer rejection, got %v", err)
	}

	additionsOnly := testdata.BuildRootFSWithPackages([]string{"luci", "curl", "nano", "watchcat"})
	badPackages := makeTar("missing-default-packages.bin", "BOARD=zte_mf289f\n", goodKernel, additionsOnly)
	if _, err := VerifySysupgrade(badPackages); err == nil || !strings.Contains(err.Error(), "missing required packages") {
		t.Fatalf("expected additions-only image rejection, got %v", err)
	}

	altPackages := []string{
		"ca-bundle", "kmod-leds-gpio", "kmod-nft-offload", "libgcc1", "libustream-mbedtls20201210", "ppp",
		"ppp-mod-pppoe", "uboot-envtools", "urandom-seed", "urngd", "wifi-scripts", "opkg",
		"base-files", "busybox", "kernel", "libc", "logd", "netifd",
		"dnsmasq-full", "dropbear", "firewall4", "fstools", "mtd",
		"procd", "procd-ujail", "ubus", "ubusd", "uci", "uclient-fetch",
		"nftables-json", "odhcp6c", "odhcpd",
		"ath10k-board-qca4019", "kmod-ath10k-ct", "ath10k-firmware-qca4019-ct",
		"ath10k-firmware-qca9984-ct", "wpad-basic-mbedtls",
		"kmod-gpio-button-hotplug", "kmod-usb-dwc3", "kmod-usb-dwc3-qcom",
		"kmod-usb3", "kmod-usb-net-qmi-wwan", "kmod-usb-serial-option", "uqmi",
	}
	altRoot := testdata.BuildRootFSWithPackages(altPackages)
	altPath := makeTar("alt-packages.bin", "BOARD=zte_mf289f\n", goodKernel, altRoot)
	if _, err := VerifySysupgrade(altPath); err != nil {
		t.Fatalf("expected dnsmasq-full + odhcpd alternative rootfs to pass, got: %v", err)
	}

	badBoard := makeTar("badboard.bin", "BOARD=zte_mf286d\n", goodKernel, goodRoot)
	if _, err := VerifySysupgrade(badBoard); err == nil {
		t.Fatal("expected MF286D board rejection")
	}

	badRoot := makeTar("badroot.bin", "BOARD=zte_mf289f\n", goodKernel, []byte("not-squashfs"))
	if _, err := VerifySysupgrade(badRoot); err == nil {
		t.Fatal("expected invalid SquashFS rejection")
	}

	duplicatePath := filepath.Join(dir, "duplicate.bin")
	var duplicate bytes.Buffer
	tw := tar.NewWriter(&duplicate)
	add := func(name string, data []byte) {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data))})
		_, _ = tw.Write(data)
	}
	add("sysupgrade-zte_mf289f/CONTROL", []byte("BOARD=zte_mf289f\n"))
	add("sysupgrade-zte_mf289f/kernel", goodKernel)
	add("sysupgrade-zte_mf289f/root", goodRoot)
	add("sysupgrade-zte_mf289f/root", goodRoot)
	_ = tw.Close()
	if err := os.WriteFile(duplicatePath, duplicate.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifySysupgrade(duplicatePath); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("expected duplicate tar member rejection, got %v", err)
	}

	oversizePath := filepath.Join(dir, "oversize.bin")
	oversize, err := os.Create(oversizePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := oversize.Truncate(maxFirmwareFileBytes + 1); err != nil {
		_ = oversize.Close()
		t.Fatal(err)
	}
	if err := oversize.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifySysupgrade(oversizePath); err == nil || !strings.Contains(err.Error(), "verification limit") {
		t.Fatalf("expected oversized firmware rejection, got %v", err)
	}
}

func TestRealOpenWrt24108FixturesIfPresent(t *testing.T) {
	base := os.Getenv("MF289F_FIXTURE_DIR")
	if base == "" {
		t.Skip("set MF289F_FIXTURE_DIR to run real OpenWrt 24.10.8 fixture checks")
	}
	itb := filepath.Join(base, "openwrt-24.10.8-ipq40xx-generic-zte_mf289f-initramfs-zImage.itb")
	if _, err := os.Stat(itb); err == nil {
		rep, err := VerifyInitramfs(itb, false)
		if err != nil {
			t.Fatalf("official 24.10.8 initramfs failed verification: %v", err)
		}
		t.Logf("Official initramfs PASS: %d B (%d LEBs), hashes=%v, load=%v", rep.Size, rep.NeededLEBs, rep.FIT.HashAlgos, rep.FIT.KernelLoads)
	}

	wifiItb := filepath.Join(base, "openwrt-24.10.8-ipq40xx-generic-zte_mf289f-initramfs-wifi.itb")
	if _, err := os.Stat(wifiItb); err == nil {
		if _, err := VerifyInitramfs(wifiItb, false); err == nil {
			t.Fatal("expected initramfs-wifi.itb (with ramdisk-1) to be rejected in strict mode")
		}
		rep, err := VerifyInitramfs(wifiItb, true)
		if err != nil || !rep.FIT.HasRamdisk || len(rep.Warnings) == 0 {
			t.Fatalf("expected ramdisk warning on initramfs-wifi.itb, got err=%v rep=%+v", err, rep)
		}
		t.Logf("initramfs-wifi.itb ramdisk-1 trap caught cleanly: %v", rep.Warnings)
	}

	sysup := filepath.Join(base, "openwrt-24.10.8-b625584ab28f-ipq40xx-generic-zte_mf289f-squashfs-sysupgrade.bin")
	if _, err := os.Stat(sysup); err == nil {
		rep, err := VerifySysupgrade(sysup)
		if err != nil {
			t.Fatalf("real 24.10.8 sysupgrade failed verification: %v", err)
		}
		if rep.OpenWrtRelease != "24.10.8" {
			t.Fatalf("unexpected rootfs release %q", rep.OpenWrtRelease)
		}
		// If the original ASU request is available, check it against the real
		// SquashFS without printing the user's personalized settings.
		raw, err := os.ReadFile(filepath.Join(base, "asu_build_manifest.json"))
		if err == nil {
			var manifest struct {
				Request struct{ Defaults string }
			}
			if json.Unmarshal(raw, &manifest) != nil || manifest.Request.Defaults == "" {
				t.Fatal("missing ASU request defaults")
			}
			if _, err := VerifySysupgradeForBuild(sysup, device.MF289F, "24.10.8", manifest.Request.Defaults); err != nil {
				t.Fatal(err)
			}
			t.Log("Original ASU defaults match the real image")
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		t.Logf("Real sysupgrade PASS: kernel=%d B, root=%d B, headroom=%.2f MiB, hashes=%v",
			rep.KernelSize, rep.RootSize, float64(rep.HeadroomBytes)/1048576.0, rep.FIT.HashAlgos)
	}
}

func TestAuditBackupBytes(t *testing.T) {
	m6 := bytes.Repeat([]byte{0xff}, 786432)
	copy(m6[100:], []byte("U-Boot 2012.07 [IPQ4019] VDFDE_CPE bootipq\x00"))

	m9 := bytes.Repeat([]byte{0xff}, 524288)
	copy(m9[0x1000:], []byte{0x20, 0x2f, 0xe6, 0xee})
	copy(m9[0x5000:], []byte{0x20, 0x2f, 0xf0, 0xae})

	m17 := bytes.Repeat([]byte{0xff}, int(MTD17Size))
	copy(m17[0:], []byte("UBI#"))
	copy(m17[4096:], []byte{0xd0, 0x0d, 0xfe, 0xed})

	rep, err := AuditBackupBytes(m6, m9, m17)
	if err != nil {
		t.Fatalf("AuditBackupBytes T2 failed: %v", err)
	}
	if !rep.IsUBoot201207 || !rep.IsVodafoneDE || !rep.ARTValid || rep.HardwareVariant != "Ver.A(T2)" || !rep.MTD17HasUBI || !rep.MTD17HasRawFIT {
		t.Fatalf("unexpected audit report: %+v", rep)
	}

	// Blank ART must be rejected
	blank9 := bytes.Repeat([]byte{0xff}, 524288)
	if _, err := AuditBackupBytes(m6, blank9, m17); err == nil {
		t.Fatal("expected blank ART rejection")
	}

	// Wear-leveled FIT magic beyond first 2 MiB at PEB LEB data offset (+0x1000) must still be detected
	m17Wear := bytes.Repeat([]byte{0xff}, int(MTD17Size))
	copy(m17Wear[0:], []byte("UBI#"))
	copy(m17Wear[40*131072+4096:], []byte{0xd0, 0x0d, 0xfe, 0xed})
	wearRep, err := AuditBackupBytes(m6, m9, m17Wear)
	if err != nil || !wearRep.MTD17HasRawFIT {
		t.Fatalf("expected wear-leveled FIT magic detection, got err=%v rep=%+v", err, wearRep)
	}

	// Optional real backup fixture check (set MF289F_BACKUP_DIR to enable)
	if realBackup := os.Getenv("MF289F_BACKUP_DIR"); realBackup != "" {
		if _, err := os.Stat(filepath.Join(realBackup, "mtd06.bin")); err == nil {
			realRep, err := AuditBackupDir(realBackup)
			if err != nil {
				t.Fatalf("AuditBackupDir real fixture failed: %v", err)
			}
			if realRep.HardwareVariant != "Ver.A(T2)" || !realRep.IsVodafoneDE || !realRep.MTD17HasRawFIT {
				t.Fatalf("unexpected real backup audit: %+v", realRep)
			}
			t.Logf("Real DE B08 backup audit PASS: variant=%s banner=%q", realRep.HardwareVariant, realRep.UBootBanner)
		}
	}
}

func TestAuditMF286DBackupRoles(t *testing.T) {
	profile, _ := device.ByID(device.MF286D)
	uboot := bytes.Repeat([]byte{0xff}, 786432)
	copy(uboot[256:], []byte("U-Boot 2012.07 H3GUK bootipq\x00"))
	art := bytes.Repeat([]byte{0xff}, 524288)
	copy(art[0x1000:], []byte{1, 2, 3, 4})
	copy(art[0x5000:], []byte{5, 6, 7, 8})
	rootfs := bytes.Repeat([]byte{0xff}, int(device.RootfsSize))
	copy(rootfs, []byte("UBI#"))
	copy(rootfs[4096:], []byte{0xd0, 0x0d, 0xfe, 0xed})
	rep, err := AuditBackupBytesForProfile(profile, uboot, art, rootfs)
	if err != nil {
		t.Fatal(err)
	}
	if rep.DeviceID != device.MF286D || rep.RootfsMTD != 9 || rep.HardwareVariant != "MF286D" || !rep.RootfsHasUBI || !rep.RootfsHasRawFIT || rep.IsVodafoneDE {
		t.Fatalf("unexpected MF286D audit: %+v", rep)
	}
	for _, warning := range rep.Warnings {
		if strings.Contains(warning, "Vodafone DE") {
			t.Fatalf("MF286D audit must not require VDFDE_CPE: %v", rep.Warnings)
		}
	}
}

func TestRootFilesystemMustContainWorkingComponents(t *testing.T) {
	kernel := buildSyntheticFIT(ExpectedDefaultConfig, uint32(ExpectedLoadEntry), uint32(ExpectedLoadEntry), "sha1", false)
	for _, tc := range []struct{ name, file, change, want string }{
		{"missing package", "usr/lib/opkg/info/ca-bundle.list", "remove", "ca-bundle"},
		{"missing package manager", "usr/lib/opkg/info/opkg.list", "remove", "opkg"},
		{"empty program", "usr/sbin/dnsmasq", "empty", "usr/sbin/dnsmasq"},
		{"non executable", "sbin/netifd", "mode", "sbin/netifd"},
		{"invalid program", "usr/sbin/dropbear", "invalid", "usr/sbin/dropbear"},
		{"wrong board", "etc/board.d/02_network", "invalid", "02_network"},
		{"missing wifi firmware", "lib/firmware/ath10k/QCA9984/hw1.0/firmware-5.bin", "remove", "QCA9984"},
		{"missing usb driver", "lib/modules/6.6.144/dwc3-qcom.ko", "remove", "dwc3-qcom"},
		{"missing service link", "etc/rc.d/S19network", "remove", "startup link"},
		{"wrong service link", "etc/rc.d/S19dropbear", "relink", "does not point"},
		{"missing shell", "bin/sh", "remove", "bin/sh"},
		{"wrong target", "etc/openwrt_release", "target", "ipq40xx/generic"},
		{"wrong package manager", "etc/openwrt_release", "manager", "package metadata"},
		{"wrong module tree", "lib/modules/6.6.144", "move", "lib/modules/6.6.144"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := testdata.BuildTestRoot("zte_mf289f", nil, "24.10.8", "", "6.6.144", func(dir string) {
				name := filepath.Join(dir, tc.file)
				var err error
				switch tc.change {
				case "remove":
					err = os.Remove(name)
				case "empty":
					err = os.Truncate(name, 0)
				case "invalid":
					err = os.WriteFile(name, []byte("placeholder"), 0755)
				case "mode":
					err = os.Chmod(name, 0644)
				case "move":
					err = os.Rename(name, name+"-other")
				case "relink":
					if err = os.Remove(name); err == nil {
						err = os.Symlink("../init.d/network", name)
					}
				case "target":
					err = os.WriteFile(name, []byte("DISTRIB_RELEASE='24.10.8'\nDISTRIB_TARGET='x86/64'\n"), 0644)
				case "manager":
					err = os.WriteFile(name, []byte("DISTRIB_RELEASE='25.12.6'\nDISTRIB_TARGET='ipq40xx/generic'\n"), 0644)
				}
				if err != nil {
					t.Fatal(err)
				}
			})
			path := filepath.Join(t.TempDir(), "custom.bin")
			if err := os.WriteFile(path, testdata.BuildSysupgradeWithRoot("zte_mf289f", kernel, root), 0600); err != nil {
				t.Fatal(err)
			}
			if rep, err := VerifySysupgrade(path); rep != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wanted rejection for %q, got %v", tc.want, err)
			}
		})
	}
}
