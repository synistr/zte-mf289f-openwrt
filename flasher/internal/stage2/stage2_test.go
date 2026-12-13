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
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/fit"
	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/testdata"
	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/transport"
)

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
	boardName       string
	editUBI         func(string) string
	imageCheck      *transport.ShellResult
	failRemoval     bool
	steps           []string
	badPEBs         int
	hasStockRootfs  bool
	permanentUBI    bool
	corruptUpload   bool
	failTestRC      int
	disconnectFlash bool
	flashSyncFailRC int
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
		mounts:          "tmpfs / tmpfs rw 0 0\ntmpfs /tmp tmpfs rw 0 0\n",
		procMTD:         testdata.OpenWrtMTD,
		boardName:       "zte,mf289f",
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
			"===UNAME===\n%s\n===RELEASE===\n%s\n===BOARD===\n%s\n===MOUNTS===\n%s\n===TMPFREE===\n110000\n===MTD===\n%s\n===RADIOS===\nphy0\nphy1\n===MODEM===\n/dev/cdc-wdm0\n/dev/ttyUSB0\n===USBID===\n19d2:1432\n===DMESG===\nath10k_ahb ok\n",
			f.uname, f.release, f.boardName, f.mounts, f.procMTD,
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
		f.steps = append(f.steps, "ubi")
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
		out := fmt.Sprintf("MTD_NUM=17\nBAD_PEBS=%d\nAVAIL_LEBS=%d\nEB_SIZE=126976\nVOL_COUNT=%d\n%s===UBINFO===\nubi0 ok\n", f.badPEBs, avail, strings.Count(vols.String(), "VOL="), vols.String())
		if f.editUBI != nil {
			out = f.editUBI(out)
		}
		return &transport.ShellResult{ExitCode: 0, Stdout: out}, nil

	case strings.HasPrefix(cmd, "md5sum "):
		f.steps = append(f.steps, "md5")
		b := f.uploaded[RemoteSysupgradePath]
		sum := md5.Sum(b)
		return &transport.ShellResult{ExitCode: 0, Stdout: hex.EncodeToString(sum[:]) + "  " + RemoteSysupgradePath + "\n"}, nil

	case strings.HasPrefix(cmd, "rm -f "):
		delete(f.uploaded, RemoteSysupgradePath)
		return &transport.ShellResult{ExitCode: 0}, nil

	case strings.Contains(cmd, "fwtool_check_image") && strings.Contains(cmd, "fwtool_check_signature"):
		f.steps = append(f.steps, "fwtool")
		if f.imageCheck != nil {
			return f.imageCheck, nil
		}
		return &transport.ShellResult{Stdout: "MF289F_IMAGE_OK\n"}, nil

	case cmd == "ubirmvol /dev/ubi0 -N ubi_rootfs":
		f.steps = append(f.steps, "remove")
		if !f.hasStockRootfs || f.failRemoval {
			return &transport.ShellResult{ExitCode: 1, Stderr: "volume busy"}, nil
		}
		f.hasStockRootfs = false
		return &transport.ShellResult{ExitCode: 0}, nil

	case strings.HasPrefix(cmd, "sysupgrade -T "):
		f.steps = append(f.steps, "test")
		if cmd != "sysupgrade -T -n "+transport.ShellQuote(RemoteSysupgradePath) {
			return nil, fmt.Errorf("expected a clean install test, got %q", cmd)
		}
		// OpenWrt ipq40xx platform_check_image rejects the stock volume even for -T.
		if f.hasStockRootfs {
			return &transport.ShellResult{ExitCode: 1, Stderr: "ubi_rootfs partition is still present.\nImage check failed."}, nil
		}
		if f.failTestRC != 0 {
			return &transport.ShellResult{ExitCode: f.failTestRC, Stderr: "Image check failed"}, nil
		}
		return &transport.ShellResult{ExitCode: 0, Stdout: "Image check passed\n"}, nil

	case strings.HasPrefix(cmd, "sysupgrade -n "):
		f.steps = append(f.steps, "flash")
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
	r286.procMTD = strings.Replace(testdata.OpenWrtMTD, `"ART"`, `"rootfs"`, 1)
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

// Run the actual shell guard with stand-ins for the OpenWrt libraries. Either
// fwtool failure must stop the script before it emits the success marker.
func TestUploadedImageGuard(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh unavailable")
	}
	const functions = `
include() { :; }
sysupgrade() { exit 90; }
platform_check_image() { exit 91; }
board_name() { echo zte,mf289f; }
fwtool_check_signature() {
	[ "$1" = "$IMAGE" ] && [ "$FAIL" != signature ]
}
fwtool_check_image() {
	[ "$1" = "$IMAGE" ] && [ "$FAIL" != metadata ] &&
	[ "$REQUIRE_IMAGE_METADATA:$SAVE_CONFIG:$IGNORE_MINOR_COMPAT:$FORCE" = "1:0:0:0" ]
}
`
	script := strings.NewReplacer(
		". /lib/functions.sh", functions,
		". /lib/functions/system.sh", "",
		". /usr/share/libubox/jshn.sh", "",
		"/usr/libexec/validate_firmware_image", `"$VALIDATOR"`,
	).Replace(checkUploadedImage)
	for _, tc := range []struct{ fail, wantError string }{
		{"validator", "validator unavailable"},
		{"signature", "signature check failed"},
		{"metadata", "metadata or device check failed"},
		{"none", ""},
	} {
		t.Run(tc.fail, func(t *testing.T) {
			validator := "/bin/sh"
			if tc.fail == "validator" {
				validator = "./missing"
			}
			cmd := exec.CommandContext(t.Context(), sh, "-c", script)
			cmd.Dir = t.TempDir()
			cmd.Env = []string{"PATH=/nonexistent", "IMAGE=" + RemoteSysupgradePath, "VALIDATOR=" + validator, "FAIL=" + tc.fail}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if tc.wantError == "" {
				if err != nil || strings.TrimSpace(string(out)) != "MF289F_IMAGE_OK" {
					t.Fatalf("check failed: %v, stdout=%q, stderr=%q", err, out, stderr.String())
				}
			} else if err == nil || len(out) != 0 || !strings.Contains(stderr.String(), tc.wantError) {
				t.Fatalf("expected %q: %v, stdout=%q, stderr=%q", tc.wantError, err, out, stderr.String())
			}
		})
	}
}

func TestExecuteSysupgradeOrder(t *testing.T) {
	path := writeValidSysupgradeFixture(t)
	for _, release := range []string{"24.10.8", "25.12.6"} {
		t.Run(release, func(t *testing.T) {
			r := newInitramfsRouter()
			r.release = "DISTRIB_RELEASE='" + release + "'\n"
			r.badPEBs = 2
			var logs []string
			res, err := ExecuteSysupgrade(t.Context(), r, path, nil, func(msg string) { logs = append(logs, msg) })
			if err != nil {
				t.Fatal(err)
			}
			if !res.RemovedStockVol || !res.TestAttempted || !res.TestPassed || !res.FlashInitiated || res.AvailLEBsBefore != 24 || res.AvailLEBsAfterRM != 148 {
				t.Fatalf("unexpected result: %+v", res)
			}
			if got := strings.Join(r.steps, " "); got != "ubi md5 fwtool ubi remove ubi test flash" {
				t.Fatalf("unexpected Stage 2 sequence: %s", got)
			}
			if !strings.Contains(strings.Join(logs, "\n"), "WARN: ubi0 reports bad_peb_count=2") {
				t.Fatalf("missing bad block warning: %v", logs)
			}
		})
	}
}

func TestStage2PreservesStockOnPreflightError(t *testing.T) {
	path := writeValidSysupgradeFixture(t)
	for _, tc := range []struct {
		name   string
		modify func(*fakeRouter)
		want   string
	}{
		{"wrong board", func(r *fakeRouter) { r.boardName = "zte,mf286d" }, "zte,mf286d"},
		{"missing mounts", func(r *fakeRouter) { r.mounts = "" }, "initramfs root"},
		{"flash root", func(r *fakeRouter) { r.mounts = "/dev/root / squashfs ro 0 0\n" }, "initramfs root"},
		{"corrupt upload", func(r *fakeRouter) { r.corruptUpload = true }, "MD5 mismatch"},
		{"image rejected", func(r *fakeRouter) {
			r.imageCheck = &transport.ShellResult{ExitCode: 1, Stderr: "Device not supported by this image"}
		}, "Device not supported"},
		{"missing validation result", func(r *fakeRouter) { r.imageCheck = &transport.ShellResult{} }, "image pre-check failed"},
		{"extra stock data", func(r *fakeRouter) {
			r.editUBI = func(s string) string {
				return strings.NewReplacer("VOL_COUNT=2", "VOL_COUNT=3", "===UBINFO===", "VOL=ubi0_2|ubi_rootfs_data|2|253952|0|0|126976\n===UBINFO===").Replace(s)
			}
		}, "ubi_rootfs_data"},
		{"incomplete probe", func(r *fakeRouter) {
			r.editUBI = func(s string) string { return strings.Replace(s, "VOL_COUNT=2", "VOL_COUNT=3", 1) }
		}, "volume count"},
		{"permanent volumes", func(r *fakeRouter) { r.permanentUBI = true }, "unexpected UBI volume"},
		{"inconsistent LEB sizes", func(r *fakeRouter) {
			r.editUBI = func(s string) string { return strings.Replace(s, "EB_SIZE=126976", "EB_SIZE=131072", 1) }
		}, "inconsistent LEB size"},
		{"unhealthy kernel", func(r *fakeRouter) {
			r.editUBI = func(s string) string { return strings.Replace(s, "7529680|0|0", "7529680|0|1", 1) }
		}, "kernel"},
		{"unreadable available space", func(r *fakeRouter) {
			r.editUBI = func(s string) string { return strings.Replace(s, "AVAIL_LEBS=24", "AVAIL_LEBS=?", 1) }
		}, "avail_eraseblocks"},
		{"insufficient projected space", func(r *fakeRouter) {
			r.editUBI = func(s string) string {
				return strings.NewReplacer("AVAIL_LEBS=24", "AVAIL_LEBS=0", "kernel|60|7529680", "kernel|8|1015808", "ubi_rootfs|124|15745024", "ubi_rootfs|9|1142784").Replace(s)
			}
		}, "insufficient UBI"},
		{"attachment changed during upload", func(r *fakeRouter) {
			r.editUBI = func(s string) string {
				if len(r.uploaded) > 0 {
					return strings.Replace(s, "MTD_NUM=17", "MTD_NUM=9", 1)
				}
				return s
			}
		}, "mtd9"},
		{"removal failed", func(r *fakeRouter) { r.failRemoval = true }, "volume busy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newInitramfsRouter()
			tc.modify(r)
			res, err := ExecuteSysupgrade(t.Context(), r, path, nil, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wanted %q, got %v (steps %v)", tc.want, err, r.steps)
			}
			if !r.hasStockRootfs || slices.Contains(r.steps, "remove") != r.failRemoval ||
				slices.Contains(r.steps, "test") || slices.Contains(r.steps, "flash") ||
				(res != nil && (res.RemovedStockVol || res.TestAttempted || res.TestPassed || res.FlashInitiated)) {
				t.Fatalf("advanced after error: steps=%v, result=%+v", r.steps, res)
			}
		})
	}
}

func TestStage2ChecksRemoval(t *testing.T) {
	r := newInitramfsRouter()
	var before string
	r.editUBI = func(s string) string {
		if r.hasStockRootfs {
			before = s
		}
		return before // The device still reports the old layout despite exit code 0.
	}
	res, err := ExecuteSysupgrade(t.Context(), r, writeValidSysupgradeFixture(t), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "unexpected ubi_rootfs state") || res.RemovedStockVol || res.TestAttempted || res.FlashInitiated {
		t.Fatalf("expected stop on unconfirmed removal: steps=%v, result=%+v, err=%v", r.steps, res, err)
	}
}

func TestStage2ChecksActualSpaceAfterRemoval(t *testing.T) {
	r := newInitramfsRouter()
	r.editUBI = func(s string) string {
		if r.hasStockRootfs {
			return s
		}
		return strings.NewReplacer("AVAIL_LEBS=148", "AVAIL_LEBS=0", "kernel|60|7529680", "kernel|8|1015808").Replace(s)
	}
	res, err := ExecuteSysupgrade(t.Context(), r, writeValidSysupgradeFixture(t), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "insufficient UBI") || !res.RemovedStockVol ||
		res.TestAttempted || res.FlashInitiated || strings.Join(r.steps, " ") != "ubi md5 fwtool ubi remove ubi" {
		t.Fatalf("expected stop after cleanup: steps=%v, result=%+v, err=%v", r.steps, res, err)
	}
}

func TestStage2FinalRejectionAndRetry(t *testing.T) {
	path := writeValidSysupgradeFixture(t)
	r := newInitramfsRouter()
	r.failTestRC = 1
	res, err := ExecuteSysupgrade(t.Context(), r, path, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "sysupgrade -T -n") || !res.RemovedStockVol ||
		!res.TestAttempted || res.TestPassed || res.FlashInitiated || res.TestOutput != "Image check failed" || r.steps[len(r.steps)-1] != "test" {
		t.Fatalf("expected rejection before flash: steps=%v, result=%+v, err=%v", r.steps, res, err)
	}
	r.steps = nil
	r.failTestRC = 0
	res, err = ExecuteSysupgrade(t.Context(), r, path, nil, nil)
	if err != nil || res.RemovedStockVol || !res.TestPassed || !res.FlashInitiated || strings.Join(r.steps, " ") != "ubi md5 ubi test flash" {
		t.Fatalf("retry on kernel-only layout: steps=%v, result=%+v, err=%v", r.steps, res, err)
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
