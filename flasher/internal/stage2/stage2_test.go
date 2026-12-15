package stage2

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/device"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/fit"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/testdata"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/transport"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/tuning"
)

func mustDeviceProfile(t *testing.T, id string) device.Profile {
	t.Helper()
	profile, ok := device.ByID(id)
	if !ok {
		t.Fatalf("missing device profile %s", id)
	}
	return profile
}

func writeValidSysupgradeFixture(t *testing.T) string {
	return writeSysupgradeFixtureForDevice(t, device.MF289F)
}

func writeSysupgradeFixtureForDevice(t *testing.T, deviceID string) string {
	t.Helper()
	profile := mustDeviceProfile(t, deviceID)
	kernel := testdata.BuildFIT(profile.OpenWrtProfile, profile.FITCompatible, profile.Model, "ARM OpenWrt Linux-6.6.144", "sha1", false)
	tarBuf := testdata.BuildSysupgrade(profile.OpenWrtProfile, kernel)

	p := filepath.Join(t.TempDir(), "openwrt-24.10.8-sysupgrade.bin")
	if err := os.WriteFile(p, tarBuf, 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

type fakeRouter struct {
	uname              string
	release            string
	mounts             string
	procMTD            string
	boardName          string
	rootfsMTD          int
	modemUSB           string
	editUBI            func(string) string
	imageCheck         *transport.ShellResult
	failRemoval        bool
	steps              []string
	badPEBs            int
	hasStockRootfs     bool
	permanentUBI       bool
	corruptUpload      bool
	wrongUploadSHA     bool
	failTestRC         int
	disconnectFlash    bool
	unmarkedDisconnect bool
	flashSyncFailRC    int
	flashHandoffRC     int
	ubiDetached        bool
	attachCmds         []string
	defaultsPending    string
	wifiOff            bool
	irqSetupCmd        string
	uploaded           map[string][]byte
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
		rootfsMTD:       17,
		modemUSB:        "19d2:1432",
		badPEBs:         0,
		hasStockRootfs:  true,
		disconnectFlash: true,
		uploaded:        map[string][]byte{},
	}
}

func newMF286DInitramfsRouter() *fakeRouter {
	r := newInitramfsRouter()
	r.boardName = "zte,mf286d"
	r.rootfsMTD = 9
	r.modemUSB = "19d2:1485"
	r.procMTD = testdata.MF286DOpenWrtMTD
	return r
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
	sha := sha256.Sum256(b)
	if f.wrongUploadSHA {
		sha[0] ^= 0xff
	}
	return int64(len(b)), hex.EncodeToString(sum[:]), hex.EncodeToString(sha[:]), nil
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
			"===UNAME===\n%s\n===RELEASE===\n%s\n===BOARD===\n%s\n===MOUNTS===\n%s\n===TMPFREE===\n110000\n===MTD===\n%s\n===RADIOS===\nphy0\nphy1\n===MODEM===\n/dev/cdc-wdm0\n/dev/ttyUSB0\n===USBID===\n%s\n===DMESG===\nath10k_ahb ok\n===PROBE_DONE===\n",
			f.uname, f.release, f.boardName, f.mounts, f.procMTD, f.modemUSB,
		)
		return &transport.ShellResult{ExitCode: 0, Stdout: out}, nil

	case strings.Contains(cmd, "===UNAME===") && strings.Contains(cmd, "===OVERLAY==="):
		wifiJSON := `{"radio0":{"up":true,"config":{"band":"2g","channel":"1","country":"DE"},"interfaces":[{"config":{"ssid":"MF289F-OpenWrt-2G"}}]},"radio1":{"up":true,"config":{"band":"5g","channel":"36","country":"DE"},"interfaces":[{"config":{"ssid":"MF289F-OpenWrt-5G"}}]}}`
		if f.wifiOff {
			wifiJSON = strings.ReplaceAll(wifiJSON, `"up":true`, `"up":false,"disabled":true`)
		}
		out := fmt.Sprintf(
			"===UNAME===\n%s\n===BOARD===\n%s\n===RELEASE===\n%s\n===MOUNTS===\n%s\n===MTD===\n%s\n===OVERLAY===\n/dev/ubi0_2 13.3M 0.7M 12.6M 5%% /overlay\n===WIFI===\n%s\n===MODEM===\n/dev/cdc-wdm0\n/dev/ttyUSB0\n===TUNING===\nflow=1\nirq=1\nsteering=2\nusb=2\nath0=4\nath1=8\nwwan0=d\nphy1-ap0=7\n===DEFAULTS===\n%s\n===CRASHES===\n===PROBE_DONE===\n",
			f.uname, f.boardName, f.release, f.mounts, f.procMTD, wifiJSON, f.defaultsPending,
		)
		return &transport.ShellResult{ExitCode: 0, Stdout: out}, nil

	case strings.Contains(cmd, "ubiattach -m "):
		f.attachCmds = append(f.attachCmds, cmd)
		f.ubiDetached = false
		return &transport.ShellResult{ExitCode: 0}, nil

	case strings.Contains(cmd, "===UBINFO==="):
		f.steps = append(f.steps, "ubi")
		if f.ubiDetached {
			return &transport.ShellResult{
				ExitCode: 0,
				Stdout:   "MTD_NUM=-1\nBAD_PEBS=-1\nAVAIL_LEBS=-1\nEB_SIZE=0\nVOL_COUNT=-1\n===UBINFO===\nubinfo: error!: no UBI devices\n",
			}, nil
		}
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
		out := fmt.Sprintf("MTD_NUM=%d\nBAD_PEBS=%d\nAVAIL_LEBS=%d\nEB_SIZE=126976\nVOL_COUNT=%d\n%s===UBINFO===\nubi0 ok\n", f.rootfsMTD, f.badPEBs, avail, strings.Count(vols.String(), "VOL="), vols.String())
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
		return &transport.ShellResult{Stdout: "DEVICE_IMAGE_OK\n"}, nil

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
		if f.flashHandoffRC != 0 {
			return &transport.ShellResult{
				ExitCode: f.flashHandoffRC,
				Stdout:   sysupgradeHandoffLog + "\n",
				Stderr:   "Command failed: ubus call system sysupgrade (Connection failed)",
			}, nil
		}
		if f.flashSyncFailRC != 0 {
			return &transport.ShellResult{ExitCode: f.flashSyncFailRC, Stderr: "Cannot flash"}, nil
		}
		if f.disconnectFlash {
			if f.unmarkedDisconnect {
				return &transport.ShellResult{ExitCode: -1}, io.EOF
			}
			return &transport.ShellResult{ExitCode: -1, Stdout: "Commencing upgrade. Closing all shell sessions.\n"}, io.EOF
		}
		return &transport.ShellResult{ExitCode: 0, Stdout: sysupgradeHandoffLog + "\n"}, nil

	case strings.Contains(cmd, "packet_steering"):
		f.irqSetupCmd = cmd
		return &transport.ShellResult{ExitCode: 0}, nil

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

func TestMF286DInspectAndSysupgradeProfile(t *testing.T) {
	r := newMF286DInitramfsRouter()
	rep, err := InspectInitramfs(t.Context(), r, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.ReadyForStage2 || rep.DeviceID != device.MF286D || rep.RootfsMTD != 9 || !rep.UBI0OnRootfs || rep.UBI0OnMTD17 || !rep.ModemUSBMatch {
		t.Fatalf("unexpected MF286D inspection: %+v", rep)
	}

	result, err := ExecuteSysupgrade(t.Context(), r, writeSysupgradeFixtureForDevice(t, device.MF286D), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !result.RemovedStockVol || !result.TestPassed || !result.FlashInitiated {
		t.Fatalf("unexpected MF286D sysupgrade result: %+v", result)
	}

	mismatchRouter := newMF286DInitramfsRouter()
	_, err = ExecuteSysupgrade(t.Context(), mismatchRouter, writeValidSysupgradeFixture(t), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "sysupgrade is for mf289f but running initramfs is mf286d") {
		t.Fatalf("expected cross-model image rejection, got %v", err)
	}
	if !mismatchRouter.hasStockRootfs || slices.Contains(mismatchRouter.steps, "md5") || slices.Contains(mismatchRouter.steps, "remove") {
		t.Fatalf("cross-model rejection advanced too far: %v", mismatchRouter.steps)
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
	).Replace(checkUploadedImage(mustDeviceProfile(t, device.MF289F)))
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
				if err != nil || strings.TrimSpace(string(out)) != "DEVICE_IMAGE_OK" {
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

func TestStage2RecognizesProcdHandoff(t *testing.T) {
	path := writeValidSysupgradeFixture(t)
	for _, exitCode := range []int{10, 246, 137, 143} {
		t.Run(fmt.Sprintf("exit-%d", exitCode), func(t *testing.T) {
			r := newInitramfsRouter()
			r.disconnectFlash = false
			r.flashHandoffRC = exitCode
			res, err := ExecuteSysupgrade(t.Context(), r, path, nil, nil)
			if err != nil || !res.FlashInitiated || !strings.Contains(res.FlashOutput, sysupgradeHandoffLog) {
				t.Fatalf("expected successful procd handoff: result=%+v err=%v", res, err)
			}
		})
	}

	for _, exitCode := range []int{10, 246, 137, 143} {
		t.Run(fmt.Sprintf("unmarked-exit-%d", exitCode), func(t *testing.T) {
			r := newInitramfsRouter()
			r.disconnectFlash = false
			r.flashSyncFailRC = exitCode
			res, err := ExecuteSysupgrade(t.Context(), r, path, nil, nil)
			if err == nil || res.FlashInitiated || !res.FlashUnconfirmed || !strings.Contains(err.Error(), "Do not unplug power") {
				t.Fatalf("unmarked exit %d must remain a failure: result=%+v err=%v", exitCode, res, err)
			}
		})
	}

	t.Run("disconnect-without-handoff-marker", func(t *testing.T) {
		result := &transport.ShellResult{ExitCode: -1, Stderr: "connection reset by peer"}
		if isExpectedSysupgradeHandoff(result, io.EOF) {
			t.Fatal("an unmarked network disconnect must not be reported as a confirmed sysupgrade handoff")
		}
		r := newInitramfsRouter()
		r.disconnectFlash = true
		r.unmarkedDisconnect = true
		res, err := ExecuteSysupgrade(t.Context(), r, path, nil, nil)
		if err == nil || res.FlashInitiated {
			t.Fatalf("expected unconfirmed disconnect error, got result=%+v err=%v", res, err)
		}
		if !strings.Contains(err.Error(), "do NOT unplug power") || !strings.Contains(err.Error(), "unconfirmed") {
			t.Fatalf("unmarked disconnect error must warn not to unplug power, got: %v", err)
		}
	})
}

func TestStage2PreservesStockOnPreflightError(t *testing.T) {
	path := writeValidSysupgradeFixture(t)
	for _, tc := range []struct {
		name   string
		modify func(*fakeRouter)
		want   string
	}{
		{"wrong board", func(r *fakeRouter) { r.boardName = "zte,mf286d" }, "MTD guard failed"},
		{"missing mounts", func(r *fakeRouter) { r.mounts = "" }, "initramfs root"},
		{"flash root", func(r *fakeRouter) { r.mounts = "/dev/root / squashfs ro 0 0\n" }, "initramfs root"},
		{"upload SHA-256 mismatch", func(r *fakeRouter) { r.wrongUploadSHA = true }, "changed during upload"},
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
	r.mounts = testdata.PermanentMounts
	r.permanentUBI = true
	rep, err := VerifyPostInstall(context.Background(), r, nil)
	if err != nil {
		t.Fatalf("VerifyPostInstall failed: %v", err)
	}
	if !rep.AllHealthy || !rep.IsPermanent || !rep.UBILayoutOK || !rep.HasModemWDM || !rep.MultiCoreTuningActive || len(rep.Radios) != 2 || !rep.Radios[0].Up || !rep.Radios[1].Up {
		t.Fatalf("unexpected post-install report: %+v", rep)
	}

	// Both radios can be intentionally disabled on an otherwise valid install.
	r.wifiOff = true
	off, err := VerifyPostInstall(t.Context(), r, nil)
	if err != nil || !off.AllHealthy || len(off.Radios) != 2 || !strings.Contains(strings.Join(off.Warnings, " "), "Wi-Fi inactive on radio0, radio1") {
		t.Fatalf("missing warning for inactive radios: %+v, %v", off, err)
	}
	r.wifiOff = false

	// Nonzero bad PEBs on permanent OpenWrt should remain healthy with a warning
	r.badPEBs = 2
	repWarn, err := VerifyPostInstall(context.Background(), r, nil)
	if err != nil {
		t.Fatalf("VerifyPostInstall with nonzero bad PEBs failed: %v", err)
	}
	if !repWarn.AllHealthy || !repWarn.UBILayoutOK || repWarn.BadPEBs != 2 || len(repWarn.Warnings) == 0 || !strings.Contains(repWarn.Warnings[0], "bad_peb_count=2") {
		t.Fatalf("expected healthy post-install with bad_peb warning, got: %+v", repWarn)
	}

	// Pending /etc/uci-defaults must set FirstBootPending + warning
	r.badPEBs = 0
	r.defaultsPending = "99-asu-defaults\n"
	repPending, err := VerifyPostInstall(context.Background(), r, nil)
	if err != nil {
		t.Fatalf("VerifyPostInstall with pending defaults failed: %v", err)
	}
	if repPending.AllHealthy || !repPending.FirstBootPending {
		t.Fatalf("expected FirstBootPending=true, got: %+v", repPending)
	}
}

func TestInspectInitramfsAttachesUBIWhenDetached(t *testing.T) {
	// MF289F detached -> ubiattach -m 17
	r := newInitramfsRouter()
	r.ubiDetached = true
	rep, err := InspectInitramfs(context.Background(), r, nil)
	if err != nil {
		t.Fatalf("InspectInitramfs (MF289F detached) failed: %v", err)
	}
	if !rep.ReadyForStage2 || !rep.UBI0OnRootfs || len(r.attachCmds) != 1 || !strings.Contains(r.attachCmds[0], "ubiattach -m 17") {
		t.Fatalf("expected ubiattach -m 17 recovery, got cmds=%v rep=%+v", r.attachCmds, rep)
	}

	// MF286D detached -> ubiattach -m 9
	r2 := newMF286DInitramfsRouter()
	r2.ubiDetached = true
	rep2, err := InspectInitramfs(context.Background(), r2, nil)
	if err != nil {
		t.Fatalf("InspectInitramfs (MF286D detached) failed: %v", err)
	}
	if !rep2.ReadyForStage2 || !rep2.UBI0OnRootfs || len(r2.attachCmds) != 1 || !strings.Contains(r2.attachCmds[0], "ubiattach -m 9") {
		t.Fatalf("expected ubiattach -m 9 recovery, got cmds=%v rep=%+v", r2.attachCmds, rep2)
	}

	// Invalid MTD layout must NEVER run ubiattach
	r3 := newInitramfsRouter()
	r3.ubiDetached = true
	r3.procMTD = strings.Replace(testdata.OpenWrtMTD, `"rootfs"`, `"wrong"`, 1)
	rep3, err := InspectInitramfs(context.Background(), r3, nil)
	if err != nil {
		t.Fatalf("InspectInitramfs (invalid MTD) unexpected error: %v", err)
	}
	if rep3.ReadyForStage2 || len(r3.attachCmds) != 0 {
		t.Fatalf("invalid MTD must never invoke ubiattach: cmds=%v rep=%+v", r3.attachCmds, rep3)
	}
}

func TestInstallIRQTuningReloadsPacketSteeringAndGuardsRcLocal(t *testing.T) {
	r := newInitramfsRouter()
	r.mounts = testdata.PermanentMounts
	r.permanentUBI = true
	if err := InstallIRQTuning(context.Background(), r, nil, nil); err != nil {
		t.Fatalf("InstallIRQTuning failed: %v", err)
	}
	if !strings.Contains(r.irqSetupCmd, tuning.InstallPacketSteering) || strings.Index(r.irqSetupCmd, tuning.InstallPacketSteering) > strings.Index(r.irqSetupCmd, "/etc/init.d/packet_steering reload") {
		t.Fatal("InstallIRQTuning must install the platform hook before reloading")
	}
	if !strings.Contains(r.irqSetupCmd, "/etc/init.d/packet_steering reload") {
		t.Fatalf("InstallIRQTuning missing packet_steering reload: %s", r.irqSetupCmd)
	}
	if !strings.Contains(r.irqSetupCmd, "[ -x /usr/sbin/mf289f-tune-irq.sh ] && /usr/sbin/mf289f-tune-irq.sh") {
		t.Fatalf("InstallIRQTuning missing guarded rc.local entry: %s", r.irqSetupCmd)
	}
	if strings.Index(r.irqSetupCmd, "packet_steering reload") > strings.LastIndex(r.irqSetupCmd, "/usr/sbin/mf289f-tune-irq.sh") {
		t.Fatalf("packet_steering reload must run before final mf289f-tune-irq.sh invocation")
	}
	if shPath, err := exec.LookPath("sh"); err == nil {
		check := exec.Command(shPath, "-n")
		check.Stdin = strings.NewReader(r.irqSetupCmd)
		if out, err := check.CombinedOutput(); err != nil {
			t.Fatalf("InstallIRQTuning setupCmd failed sh -n: %v\n%s", err, out)
		}
	}
}

func TestConfirmedImageReplaced(t *testing.T) {
	path := writeValidSysupgradeFixture(t)
	chosen, err := fit.VerifySysupgrade(path)
	if err != nil {
		t.Fatal(err)
	}
	if chosen.OpenWrtRelease != "24.10.8" {
		t.Fatalf("missing release inside image: %q", chosen.OpenWrtRelease)
	}
	// Another valid image for the very same board and release must not replace the selection.
	kernel := testdata.BuildFIT("zte_mf289f", "zte,mf289f", "ZTE MF289F", "ARM OpenWrt Linux-6.6.145", "sha1", false)
	if err = os.WriteFile(path, testdata.BuildSysupgrade("zte_mf289f", kernel), 0600); err != nil {
		t.Fatal(err)
	}
	r := newInitramfsRouter()
	if _, err := ExecuteSelectedSysupgrade(t.Context(), r, chosen, nil, nil); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") || len(r.steps) != 0 || len(r.uploaded) != 0 {
		t.Fatalf("replacement was not rejected before I/O: %v %v", r.steps, err)
	}
}

func TestPermanentReadback(t *testing.T) {
	const mounts = testdata.PermanentMounts
	for _, tc := range []struct{ name, from, to string }{
		{"count", "VOL_COUNT=3", "VOL_COUNT=4"},
		{"zero_capacity", "rootfs_data|136|17268736", "rootfs_data|0|0"},
		{"marked", "rootfs|45|5667840|0|0", "rootfs|45|5667840|0|1"},
		{"unreadable", "kernel|27|3343104|0|0", "kernel|27|3343104|0|-1"},
		{"unexpected_id", "ubi0_2|rootfs_data", "ubi0_4|rootfs_data"},
		{"volatile", "/dev/ubi0_2 /overlay ubifs", "tmpfs /overlay tmpfs"},
		{"readonly", "ubifs rw", "ubifs ro"},
		{"missing_rom", "/rom", "/missing"},
		{"volatile_root", "overlayfs:/overlay / overlay", "tmpfs / tmpfs"},
		{"readonly_root", "/ overlay rw,", "/ overlay ro,"},
		{"missing_root", " / overlay ", " /elsewhere overlay "},
		{"missing_upper", "upperdir=", "other="},
		{"volatile_upper", "upperdir=/overlay/upper", "upperdir=/tmp/upper"},
		{"wrong_upper", "upperdir=/overlay/upper", "upperdir=/overlay2/upper"},
		{"outside_upper", "upperdir=/overlay/upper", "upperdir=/overlay/../tmp/upper"},
		{"release", "DISTRIB_RELEASE=", "MISSING="},
		{"wrong_release", "24.10.8", "25.12.6"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newInitramfsRouter()
			r.permanentUBI = true
			replace := func(s string) string { return strings.Replace(s, tc.from, tc.to, 1) }
			r.mounts = replace(mounts)
			r.release = replace(r.release)
			r.editUBI = replace
			report, err := VerifyPostInstall(t.Context(), r, nil)
			if err != nil {
				t.Fatal(err)
			}
			report.CheckInstallation(&SysupgradeRunResult{FlashInitiated: true, DeviceID: "mf289f", OpenWrtRelease: "24.10.8"})
			if report.AllHealthy || len(report.Errors) == 0 {
				t.Fatal("invalid boot marked healthy")
			}
		})
	}
}

func TestTuningRequiresLiveMasks(t *testing.T) {
	const applied = "flow=1\nirq=1\nsteering=2\nath0=04\nusb=00000002\nath1=8\nwwan0=000D\nphy1-ap0=7\n"
	if !tuningActive(applied) {
		t.Fatal("valid masks were rejected")
	}
	for _, bad := range []string{
		"flow=1\nirq=1\nsteering=2\nwwan0=d\nphy1-ap0=7\n",
		strings.Replace(applied, "ath0=04", "ath0=8", 1),
		strings.Replace(applied, "wwan0=000D", "wwan0=0", 1),
		applied + "usb=2\n",
	} {
		if tuningActive(bad) {
			t.Fatalf("unverified masks accepted: %q", bad)
		}
	}
}

func TestCheckpointFailureStopsNextCommand(t *testing.T) {
	img, err := fit.VerifySysupgrade(writeValidSysupgradeFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		stock  bool
		stopAt int
		steps  string
	}{
		{"before removal", true, 1, "ubi md5 fwtool ubi"},
		{"before launch", true, 2, "ubi md5 fwtool ubi remove ubi test"},
		{"kernel only retry", false, 1, "ubi md5 ubi test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newInitramfsRouter()
			r.hasStockRootfs = tc.stock
			saves := 0
			save := func(pending SysupgradeRunResult) error {
				saves++
				if pending.FlashInitiated || pending.ImageSHA256 != img.SHA256 ||
					pending.FlashUnconfirmed != pending.TestPassed || pending.CleanupUnconfirmed == pending.TestPassed {
					t.Fatalf("unexpected checkpoint: %+v", pending)
				}
				if saves == tc.stopAt {
					return os.ErrPermission
				}
				return nil
			}
			result, err := ExecuteWithCheckpoints(t.Context(), r, img, nil, nil, save)
			if err == nil || !strings.Contains(err.Error(), "cannot save") || saves != tc.stopAt || strings.Join(r.steps, " ") != tc.steps || result == nil || result.FlashInitiated || result.FlashUnconfirmed || result.CleanupUnconfirmed {
				t.Fatalf("saves=%d steps=%v result=%+v err=%v", saves, r.steps, result, err)
			}
		})
	}
}

type bootProbe struct {
	*fakeRouter
	edit func(*transport.ShellResult)
}

func (b *bootProbe) Run(ctx context.Context, cmd string) (*transport.ShellResult, error) {
	out, err := b.fakeRouter.Run(ctx, cmd)
	if err == nil && strings.Contains(cmd, "===UNAME===") {
		b.edit(out)
	}
	return out, err
}

func TestInterruptedProbeStopsBeforeUpload(t *testing.T) {
	path := writeValidSysupgradeFixture(t)
	for _, rc := range []int{0, 143} {
		t.Run(fmt.Sprint(rc), func(t *testing.T) {
			r := &bootProbe{newInitramfsRouter(), func(out *transport.ShellResult) {
				if rc == 0 {
					out.Stdout, _, _ = strings.Cut(out.Stdout, "===PROBE_DONE===")
				}
				out.ExitCode = rc
			}}
			if _, err := ExecuteSysupgrade(t.Context(), r, path, nil, nil); err == nil ||
				!strings.Contains(err.Error(), "probe") || len(r.uploaded) != 0 || len(r.steps) != 0 {
				t.Fatalf("interrupted check continued, steps=%v err=%v", r.steps, err)
			}
			r.permanentUBI = true
			r.mounts = testdata.PermanentMounts
			if _, err := VerifyPostInstall(t.Context(), r, nil); err == nil {
				t.Fatal("incomplete post-install probe accepted")
			}
		})
	}
}

func TestRebootWaitRequiresPermanentRoot(t *testing.T) {
	r := newInitramfsRouter()
	tries := 0
	probe := &bootProbe{r, func(out *transport.ShellResult) {
		tries++
		switch tries {
		case 1:
			out.ExitCode = 143
		case 2:
			// A temporary system can already answer over SSH. Only the next
			// response will include the permanent mounts.
			r.mounts = testdata.PermanentMounts
			r.permanentUBI = true
		}
	}}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := WaitForPermanentOpenWrt(ctx, probe, time.Millisecond); err != nil || tries != 3 {
		t.Fatalf("probes=%d err=%v", tries, err)
	}
	cancel()
	if err := WaitForPermanentOpenWrt(ctx, probe, time.Second); err == nil || tries != 3 {
		t.Fatal("cancelled wait ran another probe")
	}
}

func TestOptionalChangesVerifyRunningVersion(t *testing.T) {
	for name, install := range map[string]func(context.Context, SSHExecutor, *SysupgradeRunResult, func(string)) error{
		"irq": InstallIRQTuning, "watchcat": InstallWatchcatLTEReconnect,
	} {
		t.Run(name, func(t *testing.T) {
			r := newInitramfsRouter()
			r.permanentUBI = true
			r.mounts = testdata.PermanentMounts
			want := &SysupgradeRunResult{FlashUnconfirmed: true, DeviceID: "mf289f", OpenWrtRelease: "25.12.6"}
			if err := install(t.Context(), r, want, nil); err == nil || !strings.Contains(err.Error(), "25.12.6") || len(r.uploaded) != 0 {
				t.Fatalf("wrong release did not prevent upload, err=%v", err)
			}
		})
	}
}

func TestStage2RejectsUnusableRootBeforeRouterIO(t *testing.T) {
	for _, p := range device.Profiles() {
		t.Run(p.ID, func(t *testing.T) {
			kernel := testdata.BuildFIT(p.OpenWrtProfile, p.FITCompatible, p.Model, "ARM OpenWrt Linux-6.12.112", "sha1", false)
			root := testdata.BuildTestRoot(p.OpenWrtProfile, nil, "25.12.6", "", "6.12.112", func(dir string) {
				if err := os.Remove(filepath.Join(dir, "usr/sbin/dropbear")); err != nil {
					t.Fatal(err)
				}
			})
			img := testdata.BuildSysupgradeWithRoot(p.OpenWrtProfile, kernel, root)
			path := filepath.Join(t.TempDir(), "missing-ssh.bin")
			if err := os.WriteFile(path, img, 0600); err != nil {
				t.Fatal(err)
			}
			selection := &fit.SysupgradeReport{Path: path, SHA256: fmt.Sprintf("%x", sha256.Sum256(img)), DeviceID: p.ID}
			r := newInitramfsRouter()
			result, err := ExecuteSelectedSysupgrade(t.Context(), r, selection, nil, nil)
			if result != nil || err == nil || !strings.Contains(err.Error(), "usr/sbin/dropbear") || len(r.steps) != 0 || len(r.uploaded) != 0 {
				t.Fatalf("expected rejection before upload, cleanup or flash, got %v, %v", r.steps, err)
			}
		})
	}
}
