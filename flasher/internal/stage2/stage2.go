package stage2

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/backup"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/device"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/fit"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/transport"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/tuning"
)

//go:embed lte-reconnect.sh
var EmbeddedLTEReconnectScript []byte

//go:embed mf289f-tune-irq.sh
var EmbeddedTuneIRQScript []byte

const (
	RemoteSysupgradePath = "/tmp/openwrt-sysupgrade.bin"
	MinTmpFreeKiB        = int64(24576) // 24 MiB
	sysupgradeHandoffLog = "Commencing upgrade. Closing all shell sessions."
)

// SSHExecutor combines Runner + Uploader for Stage-2 and Post-Install operations over OpenWrt Dropbear SSH.
type SSHExecutor interface {
	transport.Runner
	transport.Uploader
}

// UBIVolumeInfo describes one UBI volume under /sys/class/ubi/.
type UBIVolumeInfo struct {
	Device      string `json:"device"`
	Name        string `json:"name"`
	ReservedEBs int64  `json:"reserved_ebs"`
	DataBytes   int64  `json:"data_bytes"`
	Corrupted   int    `json:"corrupted"`
	UpdMarker   int    `json:"upd_marker"`
}

// InitramfsInspectReport is the read-only hardware and safety audit inside OpenWrt initramfs.
type InitramfsInspectReport struct {
	DeviceID       string          `json:"device_id"`
	Board          string          `json:"board"`
	RootfsMTD      int             `json:"rootfs_mtd"`
	Uname          string          `json:"uname"`
	OpenWrtRelease string          `json:"openwrt_release"`
	OpenWrtRev     string          `json:"openwrt_revision"`
	OpenWrtTarget  string          `json:"openwrt_target"`
	OpenWrtTaints  string          `json:"openwrt_taints"`
	IsInitramfs    bool            `json:"is_initramfs"`
	HasOverlay     bool            `json:"has_overlay"`
	MTDValid       bool            `json:"mtd_valid"`
	MTDError       string          `json:"mtd_error,omitempty"`
	UBI0MTDNum     int             `json:"ubi0_mtd_num"`
	UBI0OnMTD17    bool            `json:"ubi0_on_mtd17"`
	UBI0OnRootfs   bool            `json:"ubi0_on_rootfs"`
	BadPEBs        int             `json:"bad_pebs"`
	AvailLEBs      int64           `json:"avail_lebs"`
	UsableEBSize   int64           `json:"usable_eb_size"`
	Volumes        []UBIVolumeInfo `json:"volumes"`
	HasStockRootfs bool            `json:"has_stock_ubi_rootfs"`
	Radios         []string        `json:"radios"`
	HasModemWDM    bool            `json:"has_modem_wdm"`
	ModemNodes     []string        `json:"modem_nodes"`
	ModemUSBMatch  bool            `json:"modem_usb_match"`
	TmpFreeKiB     int64           `json:"tmp_free_kib"`
	DmesgExcerpt   string          `json:"dmesg_excerpt,omitempty"`
	UBInfoOutput   string          `json:"ubinfo_output,omitempty"`
	ReadyForStage2 bool            `json:"ready_for_stage2"`
	Errors         []string        `json:"errors,omitempty"`
	Warnings       []string        `json:"warnings,omitempty"`
	CheckedAt      string          `json:"checked_at"`
}

// SysupgradeRunResult captures the outcome of Stage 2 permanent flashing.
type SysupgradeRunResult struct {
	StartedAt          string `json:"started_at"`
	ImagePath          string `json:"image_path"`
	ImageSHA256        string `json:"image_sha256"`
	DeviceID           string `json:"device_id"`
	OpenWrtRelease     string `json:"openwrt_release"`
	CleanupUnconfirmed bool   `json:"cleanup_unconfirmed,omitempty"`
	FlashUnconfirmed   bool   `json:"flash_unconfirmed,omitempty"`
	ImageMD5           string `json:"image_md5"`
	ImageSize          int64  `json:"image_size"`
	RemovedStockVol    bool   `json:"removed_stock_ubi_rootfs"`
	AvailLEBsBefore    int64  `json:"avail_lebs_before"`
	AvailLEBsAfterRM   int64  `json:"avail_lebs_after_rm"`
	TestAttempted      bool   `json:"sysupgrade_test_attempted"`
	TestPassed         bool   `json:"sysupgrade_test_passed"`
	FlashInitiated     bool   `json:"flash_initiated"`
	TestOutput         string `json:"test_output,omitempty"`
	FlashOutput        string `json:"flash_output,omitempty"`
	Message            string `json:"message"`
}

// CheckImage binds a verified sysupgrade to the inspected OpenWrt board.
func (rep *InitramfsInspectReport) CheckImage(image *fit.SysupgradeReport) error {
	if rep.DeviceID == "" || rep.DeviceID != image.DeviceID {
		return fmt.Errorf("sysupgrade is for %s but running initramfs is %s", image.DeviceID, rep.DeviceID)
	}
	return nil
}

// RadioStatus summarizes one wireless radio from `wifi status`.
type RadioStatus struct {
	Name    string   `json:"name"`
	Up      bool     `json:"up"`
	Band    string   `json:"band,omitempty"`
	Channel string   `json:"channel,omitempty"`
	Country string   `json:"country,omitempty"`
	SSIDs   []string `json:"ssids,omitempty"`
}

// PostInstallReport summarizes the final read-only health verification on permanent OpenWrt.
type PostInstallReport struct {
	DeviceID              string          `json:"device_id"`
	Board                 string          `json:"board"`
	RootfsMTD             int             `json:"rootfs_mtd"`
	Uname                 string          `json:"uname"`
	OpenWrtRelease        string          `json:"openwrt_release"`
	OpenWrtRev            string          `json:"openwrt_revision"`
	OpenWrtTaints         string          `json:"openwrt_taints"`
	IsPermanent           bool            `json:"is_permanent"`
	MTDValid              bool            `json:"mtd_valid"`
	UBI0OnMTD17           bool            `json:"ubi0_on_mtd17"`
	UBI0OnRootfs          bool            `json:"ubi0_on_rootfs"`
	BadPEBs               int             `json:"bad_pebs"`
	Volumes               []UBIVolumeInfo `json:"volumes"`
	UBILayoutOK           bool            `json:"ubi_layout_ok"` // kernel + rootfs + rootfs_data all healthy
	OverlaySummary        string          `json:"overlay_summary"`
	Radios                []RadioStatus   `json:"radios"`
	HasModemWDM           bool            `json:"has_modem_wdm"`
	ModemNodes            []string        `json:"modem_nodes"`
	MultiCoreTuningActive bool            `json:"multicore_tuning_active"`
	FirstBootPending      bool            `json:"first_boot_pending,omitempty"`
	DmesgCrashes          []string        `json:"dmesg_crashes,omitempty"`
	AllHealthy            bool            `json:"all_healthy"`
	Errors                []string        `json:"errors,omitempty"`
	Warnings              []string        `json:"warnings,omitempty"`
	CheckedAt             string          `json:"checked_at"`
}

var (
	reHex32 = regexp.MustCompile(`\b([0-9a-fA-F]{32})\b`)
)

// A nonzero remote status is a ShellResult, not necessarily a transport error.
// Require a final record even on exit 0 so truncated probes cannot look complete.
func completeProbe(res *transport.ShellResult) bool {
	return res != nil && res.ExitCode == 0 &&
		strings.HasSuffix(strings.TrimSpace(res.Stdout), "\n===PROBE_DONE===")
}

// InspectInitramfs runs read-only hardware, MTD, UBI, Wi-Fi, and X24 modem checks inside OpenWrt initramfs.
func InspectInitramfs(ctx context.Context, runner transport.Runner, onLog func(string)) (*InitramfsInspectReport, error) {
	emit := func(msg string) {
		if onLog != nil {
			onLog(msg)
		}
	}
	rep := &InitramfsInspectReport{
		UBI0MTDNum: -1,
		BadPEBs:    -1,
		CheckedAt:  time.Now().UTC().Format(time.RFC3339),
	}

	emit("Inspecting running OpenWrt system over SSH (read-only)...")

	// 1. uname, openwrt_release, mounts, /tmp space
	sysRes, err := runner.Run(ctx, `
printf '===UNAME===\n'; uname -a 2>&1 || true
printf '===BOARD===\n'; cat /tmp/sysinfo/board_name 2>/dev/null || true
printf '===RELEASE===\n'; cat /etc/openwrt_release 2>/dev/null || true
printf '===MOUNTS===\n'; cat /proc/mounts 2>/dev/null || true
printf '===TMPFREE===\n'; df -k /tmp 2>/dev/null | awk 'NR==2 {print $4}'
printf '===MTD===\n'; cat /proc/mtd 2>/dev/null || true
printf '===RADIOS===\n'; ls -1 /sys/class/ieee80211 2>/dev/null || true
printf '===MODEM===\n'; ls -1 /dev/cdc-wdm0 /dev/ttyUSB* 2>/dev/null || true
printf '===USBID===\n'; grep -l '^19d2$' /sys/bus/usb/devices/*/idVendor 2>/dev/null | while read f; do d="$(dirname "$f")"; printf '%s:%s\n' "$(cat "$d/idVendor" 2>/dev/null)" "$(cat "$d/idProduct" 2>/dev/null)"; done
printf '===DMESG===\n'; dmesg 2>/dev/null | grep -E 'ath10k|qmi_wwan|19d2|ubi0' | tail -n 25 || true
printf '===PROBE_DONE===\n'
`)
	if err != nil {
		return nil, fmt.Errorf("SSH system probe failed: %w", err)
	}

	if !completeProbe(sysRes) {
		return nil, errors.New("incomplete or unsuccessful initramfs probe, inspect the router again")
	}

	sections := parseTaggedSections(sysRes.Stdout)
	rep.Uname = strings.TrimSpace(sections["UNAME"])
	rep.Board = strings.TrimSpace(sections["BOARD"])
	profile, profileOK := device.ByOpenWrtBoard(rep.Board)
	if !profileOK {
		rep.Errors = append(rep.Errors, fmt.Sprintf("unsupported OpenWrt board %q", rep.Board))
	} else {
		rep.DeviceID = profile.ID
		rep.RootfsMTD = profile.RootfsMTD
	}
	rep.OpenWrtRelease, rep.OpenWrtRev, rep.OpenWrtTarget, rep.OpenWrtTaints = fit.ParseOpenWrtRelease(sections["RELEASE"])

	mounts := sections["MOUNTS"]
	rep.HasOverlay = strings.Contains(mounts, " /overlay ") || strings.Contains(mounts, "ubifs") && strings.Contains(mounts, "/overlay")
	// Both supported initramfs releases switch to tmpfs at boot.
	ramRoot := strings.Contains(mounts, " / tmpfs ") || strings.Contains(mounts, " / rootfs ") || strings.Contains(mounts, " / ramfs ")
	rep.IsInitramfs = rep.OpenWrtRelease != "" && ramRoot && !rep.HasOverlay && !strings.Contains(mounts, " /rom ")

	rep.TmpFreeKiB, _ = strconv.ParseInt(strings.TrimSpace(sections["TMPFREE"]), 10, 64)

	// Check the full layout using the OpenWrt labels allowed for mtd7 and mtd9.
	entries, mtdErr := backup.ParseProcMTD(sections["MTD"])
	if mtdErr != nil {
		rep.MTDError = mtdErr.Error()
		rep.Errors = append(rep.Errors, "Failed to read MTD table: "+mtdErr.Error())
	} else if !profileOK {
		rep.MTDError = "cannot validate MTD table without a supported board profile"
	} else if err := backup.ValidateMTDTable(entries, profile, true); err != nil {
		rep.MTDError = err.Error()
		rep.Errors = append(rep.Errors, "MTD guard failed: "+err.Error())
	} else {
		rep.MTDValid = true
	}

	for _, line := range strings.Split(sections["RADIOS"], "\n") {
		if s := strings.TrimSpace(line); s != "" {
			rep.Radios = append(rep.Radios, s)
		}
	}
	for _, line := range strings.Split(sections["MODEM"], "\n") {
		if s := strings.TrimSpace(line); s != "" {
			rep.ModemNodes = append(rep.ModemNodes, s)
			if s == "/dev/cdc-wdm0" {
				rep.HasModemWDM = true
			}
		}
	}
	rep.ModemUSBMatch = profileOK && strings.Contains(sections["USBID"], profile.ExpectedModemUSB)
	rep.DmesgExcerpt = strings.TrimSpace(sections["DMESG"])

	// 2. UBI state (read-only first; if ubi0 is not yet attached in verified initramfs,
	// mirror OpenWrt's platform.sh fallback with ubiattach -m <rootfsMTD>).
	ubi, ubiErr := readUBIState(ctx, runner)
	if ubiErr != nil {
		return nil, fmt.Errorf("SSH UBI probe failed: %w", ubiErr)
	}
	if ubi.mtdNum < 0 && rep.IsInitramfs && rep.MTDValid && profileOK {
		emit(fmt.Sprintf("ubi0 is not attached yet in initramfs; attempting ubiattach -m %d ...", profile.RootfsMTD))
		attachCmd := fmt.Sprintf("command -v ubiattach >/dev/null 2>&1 && ubiattach -m %d", profile.RootfsMTD)
		if aRes, aErr := runner.Run(ctx, attachCmd); aErr == nil && aRes.ExitCode == 0 {
			if ubi2, err2 := readUBIState(ctx, runner); err2 == nil {
				ubi = ubi2
			}
		}
	}
	rep.UBI0MTDNum = ubi.mtdNum
	rep.UBI0OnMTD17 = ubi.mtdNum == 17
	rep.UBI0OnRootfs = profileOK && ubi.mtdNum == profile.RootfsMTD
	rep.BadPEBs = ubi.badPEBs
	rep.AvailLEBs = ubi.availLEBs
	rep.UsableEBSize = ubi.ebSize
	rep.Volumes = ubi.vols
	rep.UBInfoOutput = ubi.ubinfo
	rep.HasStockRootfs = ubi.hasStockRootfs()

	// Evaluate hard requirements & warnings
	if rep.OpenWrtRelease == "" {
		rep.Errors = append(rep.Errors, "No OpenWrt release detected (/etc/openwrt_release is empty). Is stock firmware still running?")
	}
	if strings.Contains(rep.Uname, " 3.14.") {
		rep.Errors = append(rep.Errors, "Router is still running stock Linux 3.14. Stage 1 has not booted yet.")
	}
	if rep.HasOverlay {
		rep.Warnings = append(rep.Warnings, "Router is already running permanent OpenWrt (/overlay mounted), not initramfs.")
	} else if !rep.IsInitramfs && rep.OpenWrtRelease != "" {
		rep.Errors = append(rep.Errors, "Cannot confirm an initramfs root mount.")
	}
	if rep.IsInitramfs {
		if profileOK {
			if err := ubi.checkStage2Layout(profile.RootfsMTD); err != nil {
				rep.Errors = append(rep.Errors, err.Error())
			}
		} else {
			rep.Errors = append(rep.Errors, "cannot validate UBI layout without a supported board profile")
		}
	}
	if rep.BadPEBs > 0 {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("ubi0 reports bad_peb_count=%d on mtd%d. Stage 2 will check the remaining capacity before installation.", rep.BadPEBs, rep.UBI0MTDNum))
	}
	if rep.TmpFreeKiB < MinTmpFreeKiB {
		rep.Errors = append(rep.Errors, fmt.Sprintf("/tmp only has %d KiB free (need >= %d KiB)", rep.TmpFreeKiB, MinTmpFreeKiB))
	}
	if len(rep.Radios) < 2 {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("Only %d Wi-Fi radio(s) detected (%v; this profile expects 2 radios).", len(rep.Radios), rep.Radios))
	}
	if !rep.HasModemWDM {
		rep.Warnings = append(rep.Warnings, "/dev/cdc-wdm0 not found (Snapdragon X24 QMI control device not initialized or disabled).")
	}

	rep.ReadyForStage2 = len(rep.Errors) == 0 && rep.IsInitramfs && rep.MTDValid && rep.UBI0OnRootfs && rep.BadPEBs >= 0

	emit(fmt.Sprintf("Initramfs check: OpenWrt=%s (%s), initramfs=%v, mtd=%v, ubi0=mtd%d, bad_pebs=%d, radios=%v, modem_wdm=%v, ready=%v",
		rep.OpenWrtRelease, rep.Uname, rep.IsInitramfs, rep.MTDValid, rep.UBI0MTDNum, rep.BadPEBs, rep.Radios, rep.HasModemWDM, rep.ReadyForStage2))
	return rep, nil
}

// OpenWrt's validate_firmware_image runs these two fwtool checks before its
// platform check. On ipq40xx the latter always rejects the stock volume.
// Match the clean install (-n) for both checks. A config migration check
// would reject a compatible image on a different minor compat version.
func checkUploadedImage(profile device.Profile) string {
	return `
. /lib/functions.sh
. /lib/functions/system.sh
. /usr/share/libubox/jshn.sh
include /lib/upgrade
export VERBOSE=1 SAVE_CONFIG=0 IGNORE_MINOR_COMPAT=0 FORCE=0
REQUIRE_IMAGE_METADATA=1
command -v sysupgrade >/dev/null && [ -x /usr/libexec/validate_firmware_image ] && type platform_check_image >/dev/null || {
    echo 'OpenWrt sysupgrade validator unavailable' >&2
    exit 1
}
[ "$(board_name)" = ` + transport.ShellQuote(profile.OpenWrtBoard) + ` ] || { echo 'Unexpected OpenWrt board' >&2; exit 1; }
image=` + RemoteSysupgradePath + `
fwtool_check_signature "$image" >&2 || { echo 'Image signature check failed' >&2; exit 1; }
fwtool_check_image "$image" >&2 || { echo 'Image metadata or device check failed' >&2; exit 1; }
echo DEVICE_IMAGE_OK
`
}

// ExecuteSysupgrade validates the uploaded image and available space before
// removing the stock rootfs. Only a successful full OpenWrt test can start
// the permanent install, including on retries where cleanup is already done.
func ExecuteSysupgrade(
	ctx context.Context,
	exec SSHExecutor,
	sysupgradePath string,
	onProgress func(sent, total int64),
	onLog func(string),
) (*SysupgradeRunResult, error) {
	return executeSysupgrade(ctx, exec, sysupgradePath, "", onProgress, onLog, nil)
}

// ExecuteSelectedSysupgrade binds the upload to the selection confirmed by the user.
func ExecuteSelectedSysupgrade(ctx context.Context, exec SSHExecutor, image *fit.SysupgradeReport, onProgress func(int64, int64), onLog func(string)) (*SysupgradeRunResult, error) {
	return ExecuteWithCheckpoints(ctx, exec, image, onProgress, onLog, nil)
}

// ExecuteWithCheckpoints persists a copy of the pending operation before
// each irreversible command. A failed save stops the command from running.
func ExecuteWithCheckpoints(ctx context.Context, exec SSHExecutor, image *fit.SysupgradeReport, onProgress func(int64, int64), onLog func(string), save func(SysupgradeRunResult) error) (*SysupgradeRunResult, error) {
	if image == nil || image.SHA256 == "" {
		return nil, errors.New("select and verify the sysupgrade image before confirming")
	}
	return executeSysupgrade(ctx, exec, image.Path, image.SHA256, onProgress, onLog, save)
}

func executeSysupgrade(ctx context.Context, exec SSHExecutor, sysupgradePath, expectedSHA256 string, onProgress func(int64, int64), onLog func(string), save func(SysupgradeRunResult) error) (*SysupgradeRunResult, error) {
	emit := func(msg string) {
		if onLog != nil {
			onLog(msg)
		}
	}

	// 1. Offline re-verification right before touching router
	emit("Re-verifying squashfs-sysupgrade.bin locally with strict device identity checks...")
	sysRep, err := fit.VerifySysupgrade(sysupgradePath)
	if err != nil {
		return nil, fmt.Errorf("local sysupgrade verification failed: %w", err)
	}
	if expectedSHA256 != "" && sysRep.SHA256 != expectedSHA256 {
		return nil, errors.New("sysupgrade image changed since selection (SHA-256 mismatch). Select and confirm the image again")
	}
	emit(fmt.Sprintf("Local image OK: %d B, md5=%s, kernel=%d B, root=%d B, %s_packages=%d, FIT_hashes_verified=%d, headroom=%.2f MiB, hashes=%v",
		sysRep.Size, sysRep.MD5, sysRep.KernelSize, sysRep.RootSize, sysRep.RootfsPackageManager, sysRep.RootfsPackageCount, sysRep.FIT.VerifiedHashNodes, float64(sysRep.HeadroomBytes)/1048576.0, sysRep.FIT.HashAlgos))

	// 2. Live initramfs preflight check
	inspect, err := InspectInitramfs(ctx, exec, onLog)
	if err != nil {
		return nil, fmt.Errorf("initramfs preflight failed: %w", err)
	}
	if !inspect.ReadyForStage2 {
		reason := strings.Join(inspect.Errors, "; ")
		if reason == "" && inspect.HasOverlay {
			reason = "router is already running permanent OpenWrt (not initramfs)"
		}
		return nil, fmt.Errorf("router not ready for Stage 2 sysupgrade: %s", reason)
	}
	if err := inspect.CheckImage(sysRep); err != nil {
		return nil, err
	}
	profile, ok := device.ByID(inspect.DeviceID)
	if !ok {
		return nil, fmt.Errorf("unsupported running device profile %q", inspect.DeviceID)
	}

	out := &SysupgradeRunResult{
		StartedAt:       time.Now().UTC().Format(time.RFC3339),
		ImagePath:       sysupgradePath,
		ImageMD5:        sysRep.MD5,
		ImageSHA256:     sysRep.SHA256,
		DeviceID:        sysRep.DeviceID,
		OpenWrtRelease:  sysRep.OpenWrtRelease,
		ImageSize:       sysRep.Size,
		AvailLEBsBefore: inspect.AvailLEBs,
	}

	// 3. Upload sysupgrade.bin over SSH (`cat >`)
	emit(fmt.Sprintf("Uploading %d bytes to %s over SSH...", sysRep.Size, RemoteSysupgradePath))
	sent, upMD5, upSHA, err := exec.UploadFile(ctx, sysupgradePath, RemoteSysupgradePath, onProgress)
	if err != nil {
		return out, fmt.Errorf("upload sysupgrade.bin failed: %w", err)
	}
	if sent != sysRep.Size || upMD5 != sysRep.MD5 || upSHA != sysRep.SHA256 {
		return out, fmt.Errorf("local image changed during upload (size or SHA-256/MD5 mismatch, sent=%d/%d md5=%s/%s)", sent, sysRep.Size, upMD5, sysRep.MD5)
	}

	// 4. Verify remote MD5 on router
	emit("Verifying uploaded file MD5 on the router...")
	md5Res, err := exec.Run(ctx, fmt.Sprintf("md5sum %s", transport.ShellQuote(RemoteSysupgradePath)))
	if err != nil {
		return out, fmt.Errorf("remote md5sum failed: %w", err)
	}
	if md5Res.ExitCode != 0 {
		return out, fmt.Errorf("remote md5sum exited with %d: %s", md5Res.ExitCode, strings.TrimSpace(md5Res.Stderr))
	}
	m := reHex32.FindStringSubmatch(md5Res.Stdout)
	if m == nil || !strings.EqualFold(m[1], sysRep.MD5) {
		_, _ = exec.Run(ctx, fmt.Sprintf("rm -f %s", transport.ShellQuote(RemoteSysupgradePath)))
		return out, fmt.Errorf("remote sysupgrade.bin MD5 mismatch: got=%q expected=%s (aborted before touching UBI)", strings.TrimSpace(md5Res.Stdout), sysRep.MD5)
	}
	emit("Remote MD5 verified: " + sysRep.MD5)

	// 5. Validate independently of the platform check before any UBI change.
	if inspect.HasStockRootfs {
		emit("Checking the uploaded image against OpenWrt's signature policy and device metadata...")
		check, err := exec.Run(ctx, checkUploadedImage(profile))
		if err != nil {
			return out, fmt.Errorf("OpenWrt image pre-check failed before UBI cleanup: %w", err)
		}
		if check.ExitCode != 0 {
			return out, fmt.Errorf("OpenWrt image pre-check failed before UBI cleanup (exit %d): %s", check.ExitCode, strings.TrimSpace(check.Stdout+"\n"+check.Stderr))
		}
		if strings.TrimSpace(check.Stdout) != "DEVICE_IMAGE_OK" {
			return out, errors.New("OpenWrt image pre-check failed before UBI cleanup: missing or unexpected validation result")
		}
	}

	// 6. Re-read UBI after the upload, then verify the actual layout and space
	// again after cleanup. A kernel-only retry never runs ubirmvol.
	ubi, err := readStage2UBI(ctx, exec, profile.RootfsMTD, inspect.HasStockRootfs)
	if err != nil {
		return out, fmt.Errorf("UBI preflight failed: %w", err)
	}
	out.AvailLEBsBefore = ubi.availLEBs
	if err := ubi.checkUpgradeSpace(sysRep); err != nil {
		return out, fmt.Errorf("UBI preflight failed: %w", err)
	}
	if inspect.HasStockRootfs {
		out.CleanupUnconfirmed = true
		if save != nil {
			if err := save(*out); err != nil {
				out.CleanupUnconfirmed = false
				return out, fmt.Errorf("cannot save Stage 2 state before stock removal: %w", err)
			}
		}
		emit("Image and projected UBI space verified. Removing stock ubi_rootfs...")
		rmRes, err := exec.Run(ctx, "ubirmvol /dev/ubi0 -N ubi_rootfs")
		if err != nil {
			return out, fmt.Errorf("ubirmvol ubi_rootfs failed: %w", err)
		}
		if rmRes.ExitCode != 0 {
			return out, fmt.Errorf("ubirmvol ubi_rootfs exited with %d: %s", rmRes.ExitCode, strings.TrimSpace(rmRes.Stdout+"\n"+rmRes.Stderr))
		}
		emit("Checking that ubi_rootfs was removed and enough space is available...")
		ubi, err = readStage2UBI(ctx, exec, profile.RootfsMTD, false)
		if err != nil {
			return out, fmt.Errorf("could not confirm stock removal: %w", err)
		}
		out.CleanupUnconfirmed = false
		out.RemovedStockVol = true
		if err := ubi.checkUpgradeSpace(sysRep); err != nil {
			return out, fmt.Errorf("UBI check after stock removal failed: %w", err)
		}
	} else {
		emit("Stock ubi_rootfs is already absent. Skipping removal.")
	}
	out.AvailLEBsAfterRM = ubi.availLEBs
	if ubi.badPEBs > 0 {
		emit(fmt.Sprintf("WARN: ubi0 reports bad_peb_count=%d on mtd%d. UBI has sufficient usable space.", ubi.badPEBs, profile.RootfsMTD))
	}
	emit(fmt.Sprintf("UBI space confirmed: %d free LEBs plus %d reusable kernel LEBs.", ubi.availLEBs, ubi.vols[0].ReservedEBs))

	// 7. The full platform check must pass unconditionally before installation.
	emit("Running the full OpenWrt image check (sysupgrade -T -n)...")
	out.TestAttempted = true
	testRes, err := exec.Run(ctx, "sysupgrade -T -n "+transport.ShellQuote(RemoteSysupgradePath))
	if err != nil {
		return out, fmt.Errorf("sysupgrade -T -n failed: %w", err)
	}
	out.TestOutput = strings.TrimSpace(testRes.Stdout + "\n" + testRes.Stderr)
	if testRes.ExitCode != 0 {
		return out, fmt.Errorf("sysupgrade -T -n failed (exit %d): %s", testRes.ExitCode, out.TestOutput)
	}
	out.TestPassed = true
	emit("sysupgrade -T -n passed.")

	// 8. Launch `sysupgrade -n` (expected to terminate Dropbear and reboot router autonomously)
	if save != nil {
		pending := *out
		pending.FlashUnconfirmed = true
		if err := save(pending); err != nil {
			return out, fmt.Errorf("cannot save Stage 2 state before sysupgrade, keep the router powered: %w", err)
		}
	}
	emit("Starting permanent flash: sysupgrade -n " + RemoteSysupgradePath + ". Do not unplug power!")
	flashCmd := fmt.Sprintf("sysupgrade -n %s", transport.ShellQuote(RemoteSysupgradePath))
	flashRes, flashErr := exec.Run(ctx, flashCmd)

	if flashRes != nil {
		out.FlashOutput = strings.TrimSpace(flashRes.Stdout + "\n" + flashRes.Stderr)
		if out.FlashOutput != "" {
			emit("[sysupgrade] " + out.FlashOutput)
		}
	}

	if isExpectedSysupgradeHandoff(flashRes, flashErr) {
		out.FlashInitiated = true
		out.Message = "sysupgrade -n handed control to procd and closed SSH as expected. The router is flashing NAND and may take several minutes to reboot. Do not unplug power."
		emit(out.Message)
		return out, nil
	}
	// Past this point, loss of a response is not evidence that flashing stopped.
	out.FlashUnconfirmed = true
	out.Message = "Upgrade status unconfirmed. Keep power connected and inspect the router before retrying."
	if flashErr != nil {
		if isExpectedSysupgradeDisconnect(flashErr) {
			return out, fmt.Errorf("SSH disconnected during sysupgrade -n before the OpenWrt commencement marker was received (%w); flash state is unconfirmed, do NOT unplug power, allow several minutes and inspect the router (output=%s)", flashErr, out.FlashOutput)
		}
		return out, fmt.Errorf("sysupgrade -n error (%w); flash state is unconfirmed, do NOT unplug power until you inspect the router (output=%s)", flashErr, out.FlashOutput)
	}
	if flashRes == nil {
		return out, errors.New("sysupgrade -n returned no shell result; flash state is unconfirmed, do NOT unplug power and inspect the router")
	}

	// The SSH session can terminate before its output is delivered. A status
	// alone cannot establish that NAND was left untouched.
	if flashRes.ExitCode != 0 {
		return out, fmt.Errorf("sysupgrade -n returned exit %d with unconfirmed flash state. Do not unplug power: %s", flashRes.ExitCode, out.FlashOutput)
	}
	if !strings.Contains(flashRes.Stdout+"\n"+flashRes.Stderr, sysupgradeHandoffLog) {
		return out, errors.New("sysupgrade -n returned success without the OpenWrt commencement marker; flash state is unconfirmed, do not unplug power and inspect the router")
	}

	out.FlashUnconfirmed = false
	out.FlashInitiated = true
	out.Message = "sysupgrade -n started. The router is flashing NAND and may take several minutes to reboot. Do not unplug power."
	emit(out.Message)
	return out, nil
}

// OpenWrt (both 24.10 and 25.12) hands the upgrade to procd over ubus. procd
// replaces itself with the stage2 process before replying, so ubus reports
// connection failure and sysupgrade can exit as 10 (or 246 through an 8-bit
// shell/SSH status), or stage2 can terminate the SSH shell with SIGTERM/SIGKILL
// (reported by x/crypto/ssh as exit status 143/137). The exact handoff log
// distinguishes that successful transition from an ordinary synchronous
// sysupgrade failure with the same status.
func isExpectedSysupgradeHandoff(result *transport.ShellResult, err error) bool {
	if result == nil {
		return false
	}
	output := result.Stdout + "\n" + result.Stderr
	if !strings.Contains(output, sysupgradeHandoffLog) {
		return false
	}
	if err != nil {
		return isExpectedSysupgradeDisconnect(err)
	}
	switch result.ExitCode {
	case 10, 246, 137, 143:
		return true
	default:
		return false
	}
}

func isExpectedSysupgradeDisconnect(err error) bool {
	if err == nil {
		return false
	}
	var missing *ssh.ExitMissingError
	if errors.As(err, &missing) {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "eof") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "closed by remote host") ||
		strings.Contains(msg, "remote command exited without exit status")
}

// CheckInstallation compares the live system with the image actually handed off.
func (rep *PostInstallReport) CheckInstallation(run *SysupgradeRunResult) {
	// Older workspaces could drop FlashUnconfirmed on a missing marker.
	if run == nil || (!run.FlashInitiated && !run.FlashUnconfirmed && !run.CleanupUnconfirmed && !run.TestPassed) {
		return
	}
	if run.DeviceID != "" && rep.DeviceID != run.DeviceID {
		rep.Errors = append(rep.Errors, fmt.Sprintf("running device %q differs from expected %q", rep.DeviceID, run.DeviceID))
	}
	if run.OpenWrtRelease != "" && rep.OpenWrtRelease != run.OpenWrtRelease {
		rep.Errors = append(rep.Errors, fmt.Sprintf("running OpenWrt %q differs from selected image %q", rep.OpenWrtRelease, run.OpenWrtRelease))
	}
	if len(rep.Errors) > 0 {
		rep.AllHealthy = false
	}
}

func tuningActive(text string) bool {
	values := map[string]string{}
	for line := range strings.SplitSeq(text, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok {
			if _, duplicate := values[k]; duplicate {
				return false
			}
			values[k] = strings.TrimLeft(strings.ToLower(v), "0")
		}
	}
	return values["flow"] == "1" && values["irq"] == "1" && values["steering"] == "2" &&
		values["usb"] == "2" && values["ath0"] == "4" && values["ath1"] == "8" &&
		values["wwan0"] == "d" && values["phy1-ap0"] == "7"
}

func permanentMounts(mounts string) bool {
	var rom, overlay, root bool
	for line := range strings.SplitSeq(mounts, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		options := "," + f[3] + ","
		writable := strings.Contains(options, ",rw,") && !strings.Contains(options, ",ro,")
		switch f[1] {
		case "/":
			// A mounted data volume alone does not mean the active root uses it.
			root = false
			if f[2] == "overlay" && writable {
				for opt := range strings.SplitSeq(f[3], ",") {
					if upper, ok := strings.CutPrefix(opt, "upperdir="); ok {
						root = strings.HasPrefix(path.Clean(upper), "/overlay/")
					}
				}
			}
		case "/rom":
			rom = f[2] == "squashfs"
		case "/overlay":
			overlay = f[2] == "ubifs" && (f[0] == "/dev/ubi0_2" || f[0] == "ubi0:rootfs_data" || f[0] == "ubi:rootfs_data") && writable
		}
	}
	return rom && overlay && root
}

// WaitForPermanentOpenWrt waits for a read-only reply from the booted
// system. A local forwarding socket can accept connections throughout reboot.
// Leave the final health and version checks to the independent follow-up.
func WaitForPermanentOpenWrt(ctx context.Context, runner transport.Runner, interval time.Duration) error {
	var lastErr error
	for {
		if err := ctx.Err(); err != nil {
			if lastErr != nil {
				return fmt.Errorf("%w (last OpenWrt probe: %v)", err, lastErr)
			}
			return err
		}
		rep, err := VerifyPostInstall(ctx, runner, nil)
		if err == nil && rep.DeviceID != "" && rep.OpenWrtRelease != "" && rep.IsPermanent {
			return nil
		}
		lastErr = err
		if err == nil {
			lastErr = errors.New("permanent OpenWrt root or board not detected yet")
		}
		select {
		case <-ctx.Done():
		case <-time.After(interval):
		}
	}
}

// VerifyPostInstall checks the running system independently of the expected image.
func VerifyPostInstall(ctx context.Context, runner transport.Runner, onLog func(string)) (*PostInstallReport, error) {
	emit := func(msg string) {
		if onLog != nil {
			onLog(msg)
		}
	}
	rep := &PostInstallReport{
		BadPEBs:   -1,
		CheckedAt: time.Now().UTC().Format(time.RFC3339),
	}

	emit("Running post-install verification on permanent OpenWrt...")
	res, err := runner.Run(ctx, `
printf '===UNAME===\n'; uname -a 2>&1 || true
printf '===BOARD===\n'; cat /tmp/sysinfo/board_name 2>/dev/null || true
printf '===RELEASE===\n'; cat /etc/openwrt_release 2>/dev/null || true
printf '===MOUNTS===\n'; cat /proc/mounts 2>/dev/null || true
printf '===MTD===\n'; cat /proc/mtd 2>/dev/null || true
printf '===OVERLAY===\n'; df -h /overlay 2>/dev/null | tail -n 1 || true
printf '===WIFI===\n'; wifi status 2>/dev/null || true
printf '===MODEM===\n'; ls -1 /dev/cdc-wdm0 /dev/ttyUSB* 2>/dev/null || true
printf '===TUNING===\n'; printf 'flow=%s\nirq=%s\n' "$(uci -q get firewall.@defaults[0].flow_offloading 2>/dev/null || echo 0)" "$([ -x /usr/sbin/mf289f-tune-irq.sh ] && echo 1 || echo 0)"
printf 'steering=%s\n' "$(uci -q get network.globals.packet_steering 2>/dev/null || echo 0)"
# Check masks actually applied by the optional tuner. IRQ numbers vary at boot.
awk -F: '/xhci-hcd:usb1/ {gsub(/ /,"",$1); print "usb", $1}
         /ath10k_ahb/    {gsub(/ /,"",$1); print "ath" n++, $1}' /proc/interrupts |
while read -r source irq; do
  printf '%s=%s\n' "$source" "$(cat /proc/irq/$irq/smp_affinity 2>/dev/null)"
done
for net in wwan0 phy1-ap0; do
  printf '%s=%s\n' "$net" "$(cat /sys/class/net/$net/queues/rx-0/rps_cpus 2>/dev/null)"
done
printf '===DEFAULTS===\n'; ls -1 /etc/uci-defaults 2>/dev/null || true
printf '===CRASHES===\n'; dmesg 2>/dev/null | grep -Ei 'ath10k.*(crash|panic|firmware crashed)|kernel panic|Call Trace' || true
printf '===PROBE_DONE===\n'
`)
	if err != nil {
		return nil, fmt.Errorf("SSH post-install probe failed: %w", err)
	}
	if !completeProbe(res) {
		return nil, errors.New("incomplete post-install probe")
	}
	sec := parseTaggedSections(res.Stdout)
	rep.Uname = strings.TrimSpace(sec["UNAME"])
	rep.Board = strings.TrimSpace(sec["BOARD"])
	profile, profileOK := device.ByOpenWrtBoard(rep.Board)
	if profileOK {
		rep.DeviceID = profile.ID
		rep.RootfsMTD = profile.RootfsMTD
	} else {
		rep.Errors = append(rep.Errors, fmt.Sprintf("unsupported OpenWrt board %q", rep.Board))
	}
	rep.OpenWrtRelease, rep.OpenWrtRev, _, rep.OpenWrtTaints = fit.ParseOpenWrtRelease(sec["RELEASE"])
	rep.IsPermanent = permanentMounts(sec["MOUNTS"])
	if rep.OpenWrtRelease == "" {
		rep.Errors = append(rep.Errors, "OpenWrt release missing")
	}
	rep.OverlaySummary = strings.TrimSpace(sec["OVERLAY"])

	entries, mtdErr := backup.ParseProcMTD(sec["MTD"])
	if mtdErr == nil && profileOK && backup.ValidateMTDTable(entries, profile, true) == nil {
		rep.MTDValid = true
	} else {
		rep.Errors = append(rep.Errors, "MTD validation failed")
	}

	ubi, ubiErr := readUBIState(ctx, runner)
	if ubiErr != nil {
		return nil, fmt.Errorf("post-install UBI check failed: %w", ubiErr)
	}
	rep.UBI0OnMTD17 = ubi.mtdNum == 17
	rep.UBI0OnRootfs = profileOK && ubi.mtdNum == profile.RootfsMTD
	rep.BadPEBs = ubi.badPEBs
	rep.Volumes = ubi.vols

	layoutErr := ubi.checkPermanentLayout(rep.RootfsMTD)
	rep.UBILayoutOK = profileOK && layoutErr == nil
	if layoutErr != nil {
		rep.Errors = append(rep.Errors, "UBI layout incomplete or unhealthy: "+layoutErr.Error())
	}

	rep.Radios = parseWifiStatusJSON(sec["WIFI"])

	for _, line := range strings.Split(sec["MODEM"], "\n") {
		if s := strings.TrimSpace(line); s != "" {
			rep.ModemNodes = append(rep.ModemNodes, s)
			if s == "/dev/cdc-wdm0" {
				rep.HasModemWDM = true
			}
		}
	}
	tuningSec := sec["TUNING"]
	rep.MultiCoreTuningActive = tuningActive(tuningSec)
	rep.FirstBootPending = strings.TrimSpace(sec["DEFAULTS"]) != ""

	for _, line := range strings.Split(sec["CRASHES"], "\n") {
		if s := strings.TrimSpace(line); s != "" {
			rep.DmesgCrashes = append(rep.DmesgCrashes, s)
		}
	}

	if !rep.IsPermanent {
		rep.Errors = append(rep.Errors, "Expected SquashFS on /rom, writable UBIFS on /overlay (rootfs_data), and a writable overlay root (/) with upperdir under /overlay.")
	}
	if rep.BadPEBs > 0 {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("ubi0 reports bad_peb_count=%d on mtd%d (factory or worn NAND blocks; UBI handles them automatically while all volumes stay healthy).", rep.BadPEBs, ubi.mtdNum))
	}
	if rep.FirstBootPending {
		rep.Warnings = append(rep.Warnings, "first-boot configuration (/etc/uci-defaults) is still running; re-run verification in a few seconds if Wi-Fi or tuning is not active yet.")
	}
	if len(rep.DmesgCrashes) > 0 {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("dmesg contains %d crash/kernel warning(s)", len(rep.DmesgCrashes)))
	}
	if !rep.HasModemWDM {
		rep.Warnings = append(rep.Warnings, "/dev/cdc-wdm0 not found (check Snapdragon X24 QMI device node).")
	}
	var inactive []string
	for _, radio := range rep.Radios {
		if !radio.Up {
			inactive = append(inactive, radio.Name)
		}
	}
	if len(inactive) != 0 {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("Wi-Fi inactive on %s. If Wi-Fi should be enabled, check the wireless configuration after first boot.", strings.Join(inactive, ", ")))
	}
	if len(rep.Radios) < 2 {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("wifi status reports %d radio(s) (this profile expects two radios).", len(rep.Radios)))
	}

	rep.AllHealthy = !rep.FirstBootPending && len(rep.Errors) == 0 && rep.IsPermanent && rep.UBILayoutOK && rep.MTDValid
	emit(fmt.Sprintf("Post-install: OpenWrt=%s, permanent=%v, ubi_ok=%v, bad_pebs=%d, radios=%d, modem=%v",
		rep.OpenWrtRelease, rep.IsPermanent, rep.UBILayoutOK, rep.BadPEBs, len(rep.Radios), rep.HasModemWDM))
	return rep, nil
}

// Verify again at the time of the requested change. A different router
// or an earlier release may have appeared since the last UI report.
func verifyForChanges(ctx context.Context, exec SSHExecutor, expected *SysupgradeRunResult) (*PostInstallReport, error) {
	rep, err := VerifyPostInstall(ctx, exec, nil)
	if err != nil {
		return nil, err
	}
	rep.CheckInstallation(expected)
	if !rep.AllHealthy {
		return nil, fmt.Errorf("refusing to modify OpenWrt until permanent installation checks pass: %s", strings.Join(append(rep.Errors, rep.Warnings...), "; "))
	}
	return rep, nil
}

// InstallIRQTuning installs the verified multi-core IPQ4019 IRQ/RPS + Flow Offloading tuning
// from guides/03-wifi-lte-and-post-install.md (only on permanent OpenWrt).
func InstallIRQTuning(ctx context.Context, exec SSHExecutor, expected *SysupgradeRunResult, onLog func(string)) error {
	emit := func(msg string) {
		if onLog != nil {
			onLog(msg)
		}
	}
	rep, err := verifyForChanges(ctx, exec, expected)
	if err != nil {
		return err
	}
	if rep.DeviceID != device.MF289F {
		return fmt.Errorf("IRQ tuning is currently verified only for mf289f, running device is %s", rep.DeviceID)
	}

	emit("Installing /usr/sbin/mf289f-tune-irq.sh (IPQ4019 4-core IRQ/RPS tuning)...")
	if _, _, _, err := exec.UploadBytes(ctx, EmbeddedTuneIRQScript, "/usr/sbin/mf289f-tune-irq.sh"); err != nil {
		return fmt.Errorf("upload mf289f-tune-irq.sh: %w", err)
	}

	setupCmd := `
set -e
chmod 755 /usr/sbin/mf289f-tune-irq.sh
` + tuning.InstallPacketSteering + `
uci set firewall.@defaults[0].flow_offloading='1'
uci set firewall.@defaults[0].flow_offloading_hw='0'
uci commit firewall
/etc/init.d/firewall reload >/dev/null 2>&1 || true
uci set network.globals.packet_steering='2'
uci commit network
[ -x /etc/init.d/packet_steering ] && /etc/init.d/packet_steering reload >/dev/null 2>&1 || true
mkdir -p /etc/hotplug.d/net
cat > /etc/hotplug.d/net/30-mf289f-tune-irq <<'EOF'
#!/bin/sh
[ "$ACTION" = "add" ] && [ -x /usr/sbin/mf289f-tune-irq.sh ] && case "$INTERFACE" in wwan0|phy1-ap*) /usr/sbin/mf289f-tune-irq.sh ;; esac
EOF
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
`
	res, err := exec.Run(ctx, setupCmd)
	if err != nil {
		return fmt.Errorf("configure IRQ tuning: %w", err)
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("configure IRQ tuning failed (exit %d): %s", res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	emit("IRQ/RPS tuning and Software Flow Offloading installed and enabled (upgrade-safe in /etc/sysupgrade.conf).")
	return nil
}

// InstallWatchcatLTEReconnect installs templates/lte-reconnect.sh to /usr/sbin/lte-reconnect.sh
// and registers it in /etc/sysupgrade.conf on permanent OpenWrt.
func InstallWatchcatLTEReconnect(ctx context.Context, exec SSHExecutor, expected *SysupgradeRunResult, onLog func(string)) error {
	emit := func(msg string) {
		if onLog != nil {
			onLog(msg)
		}
	}
	_, err := verifyForChanges(ctx, exec, expected)
	if err != nil {
		return err
	}

	emit("Installing /usr/sbin/lte-reconnect.sh (Watchcat QMI Dual-Stack reconnect helper)...")
	if _, _, _, err := exec.UploadBytes(ctx, EmbeddedLTEReconnectScript, "/usr/sbin/lte-reconnect.sh"); err != nil {
		return fmt.Errorf("upload lte-reconnect.sh: %w", err)
	}
	res, err := exec.Run(ctx, `set -e; chmod 755 /usr/sbin/lte-reconnect.sh; grep -qxF '/usr/sbin/lte-reconnect.sh' /etc/sysupgrade.conf 2>/dev/null || echo '/usr/sbin/lte-reconnect.sh' >> /etc/sysupgrade.conf`)
	if err != nil {
		return fmt.Errorf("register lte-reconnect.sh: %w", err)
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("register lte-reconnect.sh failed (exit %d): %s", res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	emit("/usr/sbin/lte-reconnect.sh installed and registered in /etc/sysupgrade.conf.")
	return nil
}

func parseTaggedSections(raw string) map[string]string {
	out := make(map[string]string)
	var cur string
	var buf strings.Builder
	flush := func() {
		if cur != "" {
			out[cur] = buf.String()
		}
		buf.Reset()
	}
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "===") && strings.HasSuffix(line, "===") && len(line) > 6 {
			flush()
			cur = strings.TrimSuffix(strings.TrimPrefix(line, "==="), "===")
			continue
		}
		if cur != "" {
			buf.WriteString(line)
			buf.WriteByte('\n')
		}
	}
	flush()
	return out
}

func parseWifiStatusJSON(raw string) []RadioStatus {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var parsed map[string]struct {
		Up     bool `json:"up"`
		Config struct {
			Band    string `json:"band"`
			Channel any    `json:"channel"`
			Country string `json:"country"`
		} `json:"config"`
		Interfaces []struct {
			Config struct {
				SSID string `json:"ssid"`
			} `json:"config"`
		} `json:"interfaces"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil
	}
	names := make([]string, 0, len(parsed))
	for k := range parsed {
		names = append(names, k)
	}
	sort.Strings(names)
	out := make([]RadioStatus, 0, len(names))
	for _, name := range names {
		r := parsed[name]
		rs := RadioStatus{
			Name:    name,
			Up:      r.Up,
			Band:    r.Config.Band,
			Country: r.Config.Country,
		}
		if r.Config.Channel != nil {
			rs.Channel = fmt.Sprintf("%v", r.Config.Channel)
		}
		for _, iface := range r.Interfaces {
			if iface.Config.SSID != "" {
				rs.SSIDs = append(rs.SSIDs, iface.Config.SSID)
			}
		}
		out = append(out, rs)
	}
	return out
}
