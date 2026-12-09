package stage2

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/backup"
	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/fit"
	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/transport"
)

func buildOpenWrtProcMTD(mf286d bool) string {
	var b strings.Builder
	b.WriteString("dev:    size   erasesize  name\n")
	for _, p := range backup.MF289FPartitions {
		es := 0x00010000
		if p.IsNAND {
			es = 0x00020000
		}
		name := p.ExpectedName
		if p.Index == 9 {
			if mf286d {
				name = "rootfs"
			} else {
				name = "ART"
			}
		}
		b.WriteString(fmt.Sprintf("%s: %08x %08x %q\n", p.MTD, p.ExpectedSize, es, name))
	}
	return b.String()
}

func writeValidSysupgradeFixture(t *testing.T) string {
	t.Helper()
	const (
		fdtBeginNode = uint32(1)
		fdtEndNode   = uint32(2)
		fdtProp      = uint32(3)
		fdtEnd       = uint32(9)
	)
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
	propStr("description", "ARM OpenWrt Linux-6.6.144")
	propStr("type", "kernel")
	propU32("load", uint32(fit.ExpectedLoadEntry))
	propU32("entry", uint32(fit.ExpectedLoadEntry))
	begin("hash-1")
	propStr("algo", "sha1")
	end()
	end()
	end()
	begin("configurations")
	propStr("default", fit.ExpectedDefaultConfig)
	begin(fit.ExpectedDefaultConfig)
	propStr("kernel", "kernel-1")
	end()
	end()
	end()
	writeU32(fdtEnd)

	offStruct := uint32(40)
	sizeStruct := uint32(st.Len())
	offStrings := offStruct + sizeStruct
	sizeStrings := uint32(strBuf.Len())
	totalSize := offStrings + sizeStrings
	var khdr bytes.Buffer
	for _, v := range []uint32{
		fit.FDTHeaderMagic, totalSize, offStruct, offStrings, 40, 17, 16, 0, sizeStrings, sizeStruct,
	} {
		_ = binary.Write(&khdr, binary.BigEndian, v)
	}
	khdr.Write(st.Bytes())
	khdr.Write(strBuf.Bytes())

	root := append([]byte("hsqs"), make([]byte, 4096)...)
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	add := func(n string, d []byte) {
		_ = tw.WriteHeader(&tar.Header{Name: n, Mode: 0644, Size: int64(len(d))})
		_, _ = tw.Write(d)
	}
	add("sysupgrade-zte_mf289f/CONTROL", []byte("BOARD=zte_mf289f\n"))
	add("sysupgrade-zte_mf289f/kernel", khdr.Bytes())
	add("sysupgrade-zte_mf289f/root", root)
	_ = tw.Close()

	p := filepath.Join(t.TempDir(), "openwrt-24.10.8-sysupgrade.bin")
	if err := os.WriteFile(p, tarBuf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

type fakeRouter struct {
	uname           string
	release         string
	mounts          string
	procMTD         string
	badPEBs         int
	hasStockRootfs  bool
	permanentUBI    bool
	corruptUpload   bool
	failTestRC      int
	disconnectFlash bool
	flashSyncFailRC int
	ubirmvolCalled  bool
	sysupgradeCalls []string
	uploaded        map[string][]byte
}

func newInitramfsRouter() *fakeRouter {
	return &fakeRouter{
		uname: "Linux OpenWrt 6.6.144 #0 SMP armv7l GNU/Linux",
		release: `DISTRIB_ID='OpenWrt'
DISTRIB_RELEASE='24.10.8'
DISTRIB_REVISION='r29233-443ec4032a'
DISTRIB_TARGET='ipq40xx/generic'
DISTRIB_TAINTS=''
`,
		mounts:          "rootfs / rootfs rw 0 0\ntmpfs /tmp tmpfs rw 0 0\n",
		procMTD:         buildOpenWrtProcMTD(false),
		badPEBs:         0,
		hasStockRootfs:  true,
		disconnectFlash: true,
		uploaded:        map[string][]byte{},
	}
}

func (f *fakeRouter) Mode() string { return "mock-ssh" }
func (f *fakeRouter) Stream(ctx context.Context, cmd string, dst io.Writer) (*transport.ShellResult, error) {
	return &transport.ShellResult{}, nil
}
func (f *fakeRouter) UploadFile(ctx context.Context, localPath, remotePath string, onProgress func(sent, total int64)) (int64, string, string, error) {
	b, err := os.ReadFile(localPath)
	if err != nil {
		return 0, "", "", err
	}
	stored := append([]byte(nil), b...)
	if f.corruptUpload && len(stored) > 0 {
		stored[0] ^= 0xff
	}
	f.uploaded[remotePath] = stored
	sum := md5.Sum(b)
	if onProgress != nil {
		onProgress(int64(len(b)), int64(len(b)))
	}
	return int64(len(b)), hex.EncodeToString(sum[:]), "", nil
}
func (f *fakeRouter) UploadBytes(ctx context.Context, data []byte, remotePath string) (int64, string, string, error) {
	f.uploaded[remotePath] = append([]byte(nil), data...)
	sum := md5.Sum(data)
	return int64(len(data)), hex.EncodeToString(sum[:]), "", nil
}
func (f *fakeRouter) Run(ctx context.Context, cmd string) (*transport.ShellResult, error) {
	switch {
	case strings.Contains(cmd, "===UNAME===") && strings.Contains(cmd, "===RADIOS==="):
		out := fmt.Sprintf(
			"===UNAME===\n%s\n===RELEASE===\n%s\n===MOUNTS===\n%s\n===TMPFREE===\n110000\n===MTD===\n%s\n===RADIOS===\nphy0\nphy1\n===MODEM===\n/dev/cdc-wdm0\n/dev/ttyUSB0\n===USBID===\n19d2:1432\n===DMESG===\nath10k_ahb ok\n",
			f.uname, f.release, f.mounts, f.procMTD,
		)
		return &transport.ShellResult{ExitCode: 0, Stdout: out}, nil

	case strings.Contains(cmd, "===UNAME===") && strings.Contains(cmd, "===OVERLAY==="):
		wifiJSON := `{"radio0":{"up":true,"config":{"band":"2g","channel":"1","country":"DE"},"interfaces":[{"config":{"ssid":"MF289F-OpenWrt-2G"}}]},"radio1":{"up":true,"config":{"band":"5g","channel":"36","country":"DE"},"interfaces":[{"config":{"ssid":"MF289F-OpenWrt-5G"}}]}}`
		out := fmt.Sprintf(
			"===UNAME===\n%s\n===RELEASE===\n%s\n===MOUNTS===\n%s\n===MTD===\n%s\n===OVERLAY===\n/dev/ubi0_2 13.3M 0.7M 12.6M 5%% /overlay\n===WIFI===\n%s\n===MODEM===\n/dev/cdc-wdm0\n/dev/ttyUSB0\n===TUNING===\nflow=1\nirq=1\n===CRASHES===\n",
			f.uname, f.release, f.mounts, f.procMTD, wifiJSON,
		)
		return &transport.ShellResult{ExitCode: 0, Stdout: out}, nil

	case strings.Contains(cmd, "===UBINFO==="):
		avail := int64(24)
		var vols strings.Builder
		if f.permanentUBI {
			avail = 0
			vols.WriteString("VOL=ubi0_0|kernel|27|3343104|0|0|126976\n")
			vols.WriteString("VOL=ubi0_1|rootfs|45|5667840|0|0|126976\n")
			vols.WriteString("VOL=ubi0_2|rootfs_data|136|17268736|0|0|126976\n")
		} else {
			vols.WriteString("VOL=ubi0_0|kernel|60|7529680|0|0|126976\n")
			if f.hasStockRootfs {
				vols.WriteString("VOL=ubi0_1|ubi_rootfs|124|15745024|0|0|126976\n")
			} else {
				avail = 148
			}
		}
		out := fmt.Sprintf("MTD_NUM=17\nBAD_PEBS=%d\nAVAIL_LEBS=%d\nEB_SIZE=126976\n%s===UBINFO===\nubi0 ok\n", f.badPEBs, avail, vols.String())
		return &transport.ShellResult{ExitCode: 0, Stdout: out}, nil

	case strings.HasPrefix(cmd, "md5sum "):
		b := f.uploaded[RemoteSysupgradePath]
		sum := md5.Sum(b)
		return &transport.ShellResult{ExitCode: 0, Stdout: hex.EncodeToString(sum[:]) + "  " + RemoteSysupgradePath + "\n"}, nil

	case strings.HasPrefix(cmd, "rm -f "):
		delete(f.uploaded, RemoteSysupgradePath)
		return &transport.ShellResult{ExitCode: 0}, nil

	case cmd == "ubirmvol /dev/ubi0 -N ubi_rootfs":
		f.ubirmvolCalled = true
		f.hasStockRootfs = false
		return &transport.ShellResult{ExitCode: 0}, nil

	case strings.HasPrefix(cmd, "sysupgrade -T "):
		f.sysupgradeCalls = append(f.sysupgradeCalls, "test")
		if f.failTestRC != 0 {
			return &transport.ShellResult{ExitCode: f.failTestRC, Stderr: "Image check failed"}, nil
		}
		return &transport.ShellResult{ExitCode: 0, Stdout: "Image check passed\n"}, nil

	case strings.HasPrefix(cmd, "sysupgrade -n "):
		f.sysupgradeCalls = append(f.sysupgradeCalls, "flash")
		if f.flashSyncFailRC != 0 {
			return &transport.ShellResult{ExitCode: f.flashSyncFailRC, Stderr: "Cannot flash"}, nil
		}
		if f.disconnectFlash {
			return &transport.ShellResult{ExitCode: -1, Stdout: "Commencing upgrade. Closing all shell sessions.\n"}, io.EOF
		}
		return &transport.ShellResult{ExitCode: 0, Stdout: "Commencing upgrade.\n"}, nil

	default:
		return &transport.ShellResult{ExitCode: 0}, nil
	}
}

func TestEmbeddedPostInstallTemplatesInSync(t *testing.T) {
	checks := []struct {
		rel  string
		data []byte
	}{
		{"lte-reconnect.sh", EmbeddedLTEReconnectScript},
		{"mf289f-tune-irq.sh", EmbeddedTuneIRQScript},
	}
	for _, c := range checks {
		p := filepath.Join("..", "..", "..", "templates", c.rel)
		want, err := os.ReadFile(p)
		if err != nil {
			t.Skipf("template %s not found (standalone build): %v", p, err)
		}
		if !bytes.Equal(c.data, want) {
			t.Fatalf("embedded %s drifted from %s", c.rel, p)
		}
	}
}

func TestInspectInitramfsAndSafetyBlocks(t *testing.T) {
	// 1. Clean 24.10.8 initramfs
	r := newInitramfsRouter()
	rep, err := InspectInitramfs(context.Background(), r, nil)
	if err != nil {
		t.Fatalf("InspectInitramfs failed: %v", err)
	}
	if !rep.ReadyForStage2 || !rep.MTDValid || !rep.HasStockRootfs || !rep.HasModemWDM || len(rep.Radios) != 2 {
		t.Fatalf("unexpected initramfs report: %+v", rep)
	}

	// 2. MF286D inverted MTD must block
	r286 := newInitramfsRouter()
	r286.procMTD = buildOpenWrtProcMTD(true)
	rep, err = InspectInitramfs(context.Background(), r286, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.ReadyForStage2 || rep.MTDValid || !strings.Contains(rep.MTDError, "MF286D") {
		t.Fatalf("expected MF286D block, got: %+v", rep)
	}

	// 3. OpenWrt 25.12.6 / Linux 6.12 initramfs with valid MTD/UBI must also pass
	r2512 := newInitramfsRouter()
	r2512.uname = "Linux OpenWrt 6.12.112 #0 SMP armv7l GNU/Linux"
	r2512.release = "DISTRIB_RELEASE='25.12.6'\n"
	rep, err = InspectInitramfs(context.Background(), r2512, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.ReadyForStage2 || len(rep.Errors) != 0 {
		t.Fatalf("expected 25.12.6 initramfs allowed, got: %+v", rep)
	}

	// 4. Nonzero bad_peb_count must warn but still allow Stage 2 when UBI is healthy
	rBadPEB := newInitramfsRouter()
	rBadPEB.badPEBs = 2
	rep, err = InspectInitramfs(context.Background(), rBadPEB, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.ReadyForStage2 || len(rep.Errors) != 0 || rep.BadPEBs != 2 || len(rep.Warnings) == 0 || !strings.Contains(rep.Warnings[0], "bad_peb_count=2") {
		t.Fatalf("expected Stage 2 allowed with bad_peb warning, got: %+v", rep)
	}

	// 5. Unreadable bad_peb_count (-1) must block Stage 2
	rNegPEB := newInitramfsRouter()
	rNegPEB.badPEBs = -1
	rep, err = InspectInitramfs(context.Background(), rNegPEB, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.ReadyForStage2 || len(rep.Errors) == 0 {
		t.Fatalf("expected unreadable bad_peb_count to block Stage 2, got: %+v", rep)
	}
}

func TestExecuteSysupgradeFlowAndSafetyAborts(t *testing.T) {
	sysPath := writeValidSysupgradeFixture(t)

	// 1. Corrupt upload MD5 must abort BEFORE ubirmvol
	rBadMD5 := newInitramfsRouter()
	rBadMD5.corruptUpload = true
	if _, err := ExecuteSysupgrade(context.Background(), rBadMD5, sysPath, nil, nil); err == nil || !strings.Contains(err.Error(), "MD5 mismatch") {
		t.Fatalf("expected MD5 mismatch abort, got: %v", err)
	}
	if rBadMD5.ubirmvolCalled {
		t.Fatal("ubirmvol must NOT be called after upload MD5 mismatch")
	}

	// 2. sysupgrade -T failure must abort BEFORE ubirmvol
	rBadTest := newInitramfsRouter()
	rBadTest.failTestRC = 1
	if _, err := ExecuteSysupgrade(context.Background(), rBadTest, sysPath, nil, nil); err == nil || !strings.Contains(err.Error(), "sysupgrade -T") {
		t.Fatalf("expected sysupgrade -T abort, got: %v", err)
	}
	if rBadTest.ubirmvolCalled {
		t.Fatal("ubirmvol must NOT be called when pre-check sysupgrade -T fails")
	}

	// 3. Full happy path with expected SSH EOF disconnect during sysupgrade -n
	rOK := newInitramfsRouter()
	res, err := ExecuteSysupgrade(context.Background(), rOK, sysPath, nil, nil)
	if err != nil {
		t.Fatalf("ExecuteSysupgrade happy path failed: %v", err)
	}
	if !res.RemovedStockVol || !res.TestPassed || !res.FlashInitiated || res.AvailLEBsAfterRM != 148 {
		t.Fatalf("unexpected Stage 2 result: %+v", res)
	}
	if !rOK.ubirmvolCalled || len(rOK.sysupgradeCalls) != 3 {
		t.Fatalf("expected pre-test, ubirmvol, post-test, flash; got calls=%v", rOK.sysupgradeCalls)
	}

	// 4. Nonzero bad_peb_count must warn and proceed when free LEBs remain sufficient
	rWarnPEB := newInitramfsRouter()
	rWarnPEB.badPEBs = 2
	var logs []string
	resWarn, err := ExecuteSysupgrade(context.Background(), rWarnPEB, sysPath, nil, func(msg string) {
		logs = append(logs, msg)
	})
	if err != nil {
		t.Fatalf("ExecuteSysupgrade with nonzero bad PEBs failed: %v", err)
	}
	if !resWarn.FlashInitiated || !resWarn.RemovedStockVol {
		t.Fatalf("expected Stage 2 flash initiated despite nonzero bad PEBs, got: %+v", resWarn)
	}
	joinedLogs := strings.Join(logs, "\n")
	if !strings.Contains(joinedLogs, "WARN: ubi0 reports bad_peb_count=2") {
		t.Fatalf("expected bad_peb_count warning in Stage 2 logs, got:\n%s", joinedLogs)
	}
}

func TestVerifyPostInstall(t *testing.T) {
	r := newInitramfsRouter()
	r.mounts = "/dev/ubi0_2 /overlay ubifs rw 0 0\n"
	r.permanentUBI = true
	rep, err := VerifyPostInstall(context.Background(), r, nil)
	if err != nil {
		t.Fatalf("VerifyPostInstall failed: %v", err)
	}
	if !rep.AllHealthy || !rep.IsPermanent || !rep.UBILayoutOK || !rep.HasModemWDM || !rep.MultiCoreTuningActive || len(rep.Radios) != 2 || !rep.Radios[0].Up || !rep.Radios[1].Up {
		t.Fatalf("unexpected post-install report: %+v", rep)
	}

	// Nonzero bad PEBs on permanent OpenWrt should remain healthy with a warning
	r.badPEBs = 2
	repWarn, err := VerifyPostInstall(context.Background(), r, nil)
	if err != nil {
		t.Fatalf("VerifyPostInstall with nonzero bad PEBs failed: %v", err)
	}
	if !repWarn.AllHealthy || !repWarn.UBILayoutOK || repWarn.BadPEBs != 2 || len(repWarn.Warnings) == 0 || !strings.Contains(repWarn.Warnings[0], "bad_peb_count=2") {
		t.Fatalf("expected healthy post-install with bad_peb warning, got: %+v", repWarn)
	}
}
