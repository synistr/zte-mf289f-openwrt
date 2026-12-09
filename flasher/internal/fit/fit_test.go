package fit

import (
	"archive/tar"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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

	begin("")
	begin("images")
	begin("kernel-1")
	if kernelDesc != "" {
		propStr("description", kernelDesc)
	}
	propStr("type", "kernel")
	propU32("load", loadAddr)
	propU32("entry", entryAddr)
	begin("hash-1")
	propStr("algo", hashAlgo)
	end()
	end()
	if includeRamdisk {
		begin("ramdisk-1")
		propStr("type", "ramdisk")
		propU32("load", 0x86000000)
		end()
	}
	end() // images

	begin("configurations")
	propStr("default", defaultCfg)
	begin(defaultCfg)
	propStr("kernel", "kernel-1")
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
	if err := ValidateMF289FUBoot(info, false); err != nil {
		t.Fatalf("expected valid Linux 6.12 / 25.12 FIT to pass, got: %v", err)
	}
}

func TestSyntheticSysupgrade(t *testing.T) {
	dir := t.TempDir()
	goodKernel := buildSyntheticFIT(ExpectedDefaultConfig, uint32(ExpectedLoadEntry), uint32(ExpectedLoadEntry), "crc32", false)
	goodRoot := append([]byte("hsqs"), make([]byte, 4096)...)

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

	badBoard := makeTar("badboard.bin", "BOARD=zte_mf286d\n", goodKernel, goodRoot)
	if _, err := VerifySysupgrade(badBoard); err == nil {
		t.Fatal("expected MF286D board rejection")
	}

	badRoot := makeTar("badroot.bin", "BOARD=zte_mf289f\n", goodKernel, []byte("not-squashfs"))
	if _, err := VerifySysupgrade(badRoot); err == nil {
		t.Fatal("expected invalid SquashFS rejection")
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
