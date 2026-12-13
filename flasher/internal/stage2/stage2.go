package stage2

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/backup"
	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/fit"
	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/transport"
)

//go:embed lte-reconnect.sh
var EmbeddedLTEReconnectScript []byte

//go:embed mf289f-tune-irq.sh
var EmbeddedTuneIRQScript []byte

const (
	RemoteSysupgradePath = "/tmp/openwrt-sysupgrade.bin"
	MinTmpFreeKiB        = int64(24576) // 24 MiB
)

// SSHExecutor combines Runner + Uploader for Stage-2 and Post-Install operations over OpenWrt Dropbear SSH.
type SSHExecutor interface {
	transport.Runner
	transport.Uploader
}

// UBIVolumeInfo describes one UBI volume under /sys/class/ubi/ubi0/.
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
	StartedAt        string `json:"started_at"`
	ImagePath        string `json:"image_path"`
	ImageMD5         string `json:"image_md5"`
	ImageSize        int64  `json:"image_size"`
	RemovedStockVol  bool   `json:"removed_stock_ubi_rootfs"`
	AvailLEBsBefore  int64  `json:"avail_lebs_before"`
	AvailLEBsAfterRM int64  `json:"avail_lebs_after_rm"`
	TestPassed       bool   `json:"sysupgrade_test_passed"`
	FlashInitiated   bool   `json:"flash_initiated"`
	TestOutput       string `json:"test_output,omitempty"`
	FlashOutput      string `json:"flash_output,omitempty"`
	Message          string `json:"message"`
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
	Uname                 string          `json:"uname"`
	OpenWrtRelease        string          `json:"openwrt_release"`
	OpenWrtRev            string          `json:"openwrt_revision"`
	OpenWrtTaints         string          `json:"openwrt_taints"`
	IsPermanent           bool            `json:"is_permanent"`
	MTDValid              bool            `json:"mtd_valid"`
	UBI0OnMTD17           bool            `json:"ubi0_on_mtd17"`
	BadPEBs               int             `json:"bad_pebs"`
	Volumes               []UBIVolumeInfo `json:"volumes"`
	UBILayoutOK           bool            `json:"ubi_layout_ok"` // kernel + rootfs + rootfs_data all healthy
	OverlaySummary        string          `json:"overlay_summary"`
	Radios                []RadioStatus   `json:"radios"`
	HasModemWDM           bool            `json:"has_modem_wdm"`
	ModemNodes            []string        `json:"modem_nodes"`
	MultiCoreTuningActive bool            `json:"multicore_tuning_active"`
	DmesgCrashes          []string        `json:"dmesg_crashes,omitempty"`
	AllHealthy            bool            `json:"all_healthy"`
	Errors                []string        `json:"errors,omitempty"`
	Warnings              []string        `json:"warnings,omitempty"`
	CheckedAt             string          `json:"checked_at"`
}

var (
	reHex32 = regexp.MustCompile(`\b([0-9a-fA-F]{32})\b`)
	reKV    = regexp.MustCompile(`^([A-Z0-9_]+)=(.*)$`)
)

func parseOpenWrtRelease(text string) (release, rev, target, taints string) {
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		m := reKV.FindStringSubmatch(strings.TrimSpace(raw))
		if m == nil {
			continue
		}
		val := strings.Trim(m[2], `"'`)
		switch m[1] {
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

func readUBIState(ctx context.Context, runner transport.Runner) (mtdNum int, badPEBs int, availLEBs int64, ebSize int64, vols []UBIVolumeInfo, ubinfoOut string, err error) {
	mtdNum = -1
	badPEBs = -1

	const probeCmd = `
printf 'MTD_NUM=%s\n' "$(cat /sys/class/ubi/ubi0/mtd_num 2>/dev/null || echo -1)"
printf 'BAD_PEBS=%s\n' "$(cat /sys/class/ubi/ubi0/bad_peb_count 2>/dev/null || echo -1)"
printf 'AVAIL_LEBS=%s\n' "$(cat /sys/class/ubi/ubi0/avail_eraseblocks 2>/dev/null || echo 0)"
printf 'EB_SIZE=%s\n' "$(cat /sys/class/ubi/ubi0/eraseblock_size 2>/dev/null || echo 0)"
for v in /sys/class/ubi/ubi0/ubi0_*; do
  [ -d "$v" ] || continue
  dev="$(basename "$v")"
  name="$(cat "$v/name" 2>/dev/null || true)"
  rebs="$(cat "$v/reserved_ebs" 2>/dev/null || echo 0)"
  dbytes="$(cat "$v/data_bytes" 2>/dev/null || echo 0)"
  corr="$(cat "$v/corrupted" 2>/dev/null || echo 1)"
  upd="$(cat "$v/upd_marker" 2>/dev/null || echo 0)"
  ues="$(cat "$v/usable_eb_size" 2>/dev/null || echo 0)"
  printf 'VOL=%s|%s|%s|%s|%s|%s|%s\n' "$dev" "$name" "$rebs" "$dbytes" "$corr" "$upd" "$ues"
done
printf '===UBINFO===\n'
ubinfo -a 2>&1 || true
`
	res, runErr := runner.Run(ctx, probeCmd)
	if runErr != nil {
		return mtdNum, badPEBs, 0, 0, nil, "", runErr
	}

	parts := strings.SplitN(res.Stdout, "===UBINFO===\n", 2)
	header := parts[0]
	if len(parts) == 2 {
		ubinfoOut = strings.TrimSpace(parts[1])
	}

	for _, line := range strings.Split(strings.ReplaceAll(header, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "MTD_NUM="):
			mtdNum, _ = strconv.Atoi(strings.TrimPrefix(line, "MTD_NUM="))
		case strings.HasPrefix(line, "BAD_PEBS="):
			badPEBs, _ = strconv.Atoi(strings.TrimPrefix(line, "BAD_PEBS="))
		case strings.HasPrefix(line, "AVAIL_LEBS="):
			availLEBs, _ = strconv.ParseInt(strings.TrimPrefix(line, "AVAIL_LEBS="), 10, 64)
		case strings.HasPrefix(line, "EB_SIZE="):
			v, _ := strconv.ParseInt(strings.TrimPrefix(line, "EB_SIZE="), 10, 64)
			if v > 0 {
				ebSize = v
			}
		case strings.HasPrefix(line, "VOL="):
			cols := strings.Split(strings.TrimPrefix(line, "VOL="), "|")
			if len(cols) >= 6 {
				rebs, _ := strconv.ParseInt(cols[2], 10, 64)
				dbytes, _ := strconv.ParseInt(cols[3], 10, 64)
				corr, _ := strconv.Atoi(cols[4])
				upd, _ := strconv.Atoi(cols[5])
				if len(cols) >= 7 {
					if ues, _ := strconv.ParseInt(cols[6], 10, 64); ues > 0 {
						ebSize = ues
					}
				}
				vols = append(vols, UBIVolumeInfo{
					Device:      cols[0],
					Name:        cols[1],
					ReservedEBs: rebs,
					DataBytes:   dbytes,
					Corrupted:   corr,
					UpdMarker:   upd,
				})
			}
		}
	}
	sort.Slice(vols, func(i, j int) bool { return vols[i].Device < vols[j].Device })
	return mtdNum, badPEBs, availLEBs, ebSize, vols, ubinfoOut, nil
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
printf '===RELEASE===\n'; cat /etc/openwrt_release 2>/dev/null || true
printf '===MOUNTS===\n'; cat /proc/mounts 2>/dev/null || true
printf '===TMPFREE===\n'; df -k /tmp 2>/dev/null | awk 'NR==2 {print $4}'
printf '===MTD===\n'; cat /proc/mtd 2>/dev/null || true
printf '===RADIOS===\n'; ls -1 /sys/class/ieee80211 2>/dev/null || true
printf '===MODEM===\n'; ls -1 /dev/cdc-wdm0 /dev/ttyUSB* 2>/dev/null || true
printf '===USBID===\n'; grep -l '^19d2$' /sys/bus/usb/devices/*/idVendor 2>/dev/null | while read f; do d="$(dirname "$f")"; printf '%s:%s\n' "$(cat "$d/idVendor" 2>/dev/null)" "$(cat "$d/idProduct" 2>/dev/null)"; done
printf '===DMESG===\n'; dmesg 2>/dev/null | grep -E 'ath10k|qmi_wwan|19d2|ubi0' | tail -n 25 || true
`)
	if err != nil {
		return nil, fmt.Errorf("SSH system probe failed: %w", err)
	}

	sections := parseTaggedSections(sysRes.Stdout)
	rep.Uname = strings.TrimSpace(sections["UNAME"])
	rep.OpenWrtRelease, rep.OpenWrtRev, rep.OpenWrtTarget, rep.OpenWrtTaints = parseOpenWrtRelease(sections["RELEASE"])

	mounts := sections["MOUNTS"]
	rep.HasOverlay = strings.Contains(mounts, " /overlay ") || strings.Contains(mounts, "ubifs") && strings.Contains(mounts, "/overlay")
	// In OpenWrt initramfs, /overlay is not mounted and root is rootfs/tmpfs (no /rom squashfs).
	rep.IsInitramfs = rep.OpenWrtRelease != "" && !rep.HasOverlay && !strings.Contains(mounts, " /rom ")

	rep.TmpFreeKiB, _ = strconv.ParseInt(strings.TrimSpace(sections["TMPFREE"]), 10, 64)

	// Check the full layout using the OpenWrt labels allowed for mtd7 and mtd9.
	entries, mtdErr := backup.ParseProcMTD(sections["MTD"])
	if mtdErr != nil {
		rep.MTDError = mtdErr.Error()
		rep.Errors = append(rep.Errors, "Failed to read MTD table: "+mtdErr.Error())
	} else if err := backup.ValidateMF289FMTDTable(entries, true); err != nil {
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
	rep.ModemUSBMatch = strings.Contains(sections["USBID"], "19d2:1432")
	rep.DmesgExcerpt = strings.TrimSpace(sections["DMESG"])

	// 2. UBI state
	mtdNum, badPEBs, availLEBs, ebSize, vols, ubinfoOut, ubiErr := readUBIState(ctx, runner)
	if ubiErr != nil {
		return nil, fmt.Errorf("SSH UBI probe failed: %w", ubiErr)
	}
	rep.UBI0MTDNum = mtdNum
	rep.UBI0OnMTD17 = mtdNum == 17
	rep.BadPEBs = badPEBs
	rep.AvailLEBs = availLEBs
	rep.UsableEBSize = ebSize
	rep.Volumes = vols
	rep.UBInfoOutput = ubinfoOut
	for _, v := range vols {
		if v.Name == "ubi_rootfs" {
			rep.HasStockRootfs = true
		}
	}

	// Evaluate hard requirements & warnings
	if rep.OpenWrtRelease == "" {
		rep.Errors = append(rep.Errors, "No OpenWrt release detected (/etc/openwrt_release is empty). Is stock firmware still running?")
	}
	if strings.Contains(rep.Uname, " 3.14.") {
		rep.Errors = append(rep.Errors, "Router is still running stock Linux 3.14. Stage 1 has not booted yet.")
	}
	if rep.HasOverlay {
		rep.Warnings = append(rep.Warnings, "Router is already running permanent OpenWrt (/overlay mounted), not initramfs.")
	}
	if !rep.UBI0OnMTD17 {
		rep.Errors = append(rep.Errors, fmt.Sprintf("ubi0 is attached to mtd%d (expected mtd17)", rep.UBI0MTDNum))
	}
	if rep.BadPEBs < 0 {
		rep.Errors = append(rep.Errors, fmt.Sprintf("could not read ubi0 bad_peb_count (got %d)", rep.BadPEBs))
	} else if rep.BadPEBs > 0 {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("ubi0 reports bad_peb_count=%d on mtd17 (factory or worn NAND blocks). UBI handles bad blocks automatically as long as free LEBs are sufficient; continuing is allowed after reviewing this warning.", rep.BadPEBs))
	}
	if rep.TmpFreeKiB < MinTmpFreeKiB {
		rep.Errors = append(rep.Errors, fmt.Sprintf("/tmp only has %d KiB free (need >= %d KiB)", rep.TmpFreeKiB, MinTmpFreeKiB))
	}
	if len(rep.Radios) < 2 {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("Only %d Wi-Fi radio(s) detected (%v; MF289F Ver.A(T2) expects 2 radios phy0+phy1).", len(rep.Radios), rep.Radios))
	}
	if !rep.HasModemWDM {
		rep.Warnings = append(rep.Warnings, "/dev/cdc-wdm0 not found (Snapdragon X24 QMI control device not initialized or disabled).")
	}

	rep.ReadyForStage2 = len(rep.Errors) == 0 && rep.IsInitramfs && rep.MTDValid && rep.UBI0OnMTD17 && rep.BadPEBs >= 0

	emit(fmt.Sprintf("Initramfs check: OpenWrt=%s (%s), initramfs=%v, mtd=%v, ubi0=mtd%d, bad_pebs=%d, radios=%v, modem_wdm=%v, ready=%v",
		rep.OpenWrtRelease, rep.Uname, rep.IsInitramfs, rep.MTDValid, rep.UBI0MTDNum, rep.BadPEBs, rep.Radios, rep.HasModemWDM, rep.ReadyForStage2))
	return rep, nil
}

// ExecuteSysupgrade performs the complete Stage-2 permanent flash sequence over SSH:
//  1. Re-verifies sysupgrade.bin strictly offline (DE B08 U-Boot 2012.07 rules).
//  2. Re-checks live initramfs MTD/UBI safety gates.
//  3. Uploads sysupgrade.bin to /tmp/openwrt-sysupgrade.bin via pure-Go SSH (`cat >`).
//  4. Verifies exact remote MD5 match before touching flash.
//  5. Runs read-only `sysupgrade -T` BEFORE touching `ubi_rootfs`.
//  6. Removes stock `ubi_rootfs` via `ubirmvol /dev/ubi0 -N ubi_rootfs` (if present) and confirms free LEBs.
//  7. Re-runs `sysupgrade -T` cleanly (must exit 0).
//  8. Runs `sysupgrade -n` (handles expected Dropbear disconnect during NAND flash + reboot).
func ExecuteSysupgrade(
	ctx context.Context,
	exec SSHExecutor,
	sysupgradePath string,
	onProgress func(sent, total int64),
	onLog func(string),
) (*SysupgradeRunResult, error) {
	emit := func(msg string) {
		if onLog != nil {
			onLog(msg)
		}
	}

	// 1. Offline re-verification right before touching router
	emit("Re-verifying squashfs-sysupgrade.bin locally (DE B08 U-Boot 2012.07 rules)...")
	sysRep, err := fit.VerifySysupgrade(sysupgradePath)
	if err != nil {
		return nil, fmt.Errorf("local sysupgrade verification failed: %w", err)
	}
	emit(fmt.Sprintf("Local image OK: %d B, md5=%s, kernel=%d B, root=%d B, headroom=%.2f MiB, hashes=%v",
		sysRep.Size, sysRep.MD5, sysRep.KernelSize, sysRep.RootSize, float64(sysRep.HeadroomBytes)/1048576.0, sysRep.FIT.HashAlgos))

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

	out := &SysupgradeRunResult{
		StartedAt:       time.Now().UTC().Format(time.RFC3339),
		ImagePath:       sysupgradePath,
		ImageMD5:        sysRep.MD5,
		ImageSize:       sysRep.Size,
		AvailLEBsBefore: inspect.AvailLEBs,
	}

	// 3. Upload sysupgrade.bin over SSH (`cat >`)
	emit(fmt.Sprintf("Uploading %d bytes to %s over SSH...", sysRep.Size, RemoteSysupgradePath))
	sent, upMD5, _, err := exec.UploadFile(ctx, sysupgradePath, RemoteSysupgradePath, onProgress)
	if err != nil {
		return out, fmt.Errorf("upload sysupgrade.bin failed: %w", err)
	}
	if sent != sysRep.Size || upMD5 != sysRep.MD5 {
		return out, fmt.Errorf("local image changed during upload (sent=%d/%d md5=%s/%s)", sent, sysRep.Size, upMD5, sysRep.MD5)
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

	// 5. Read-only `sysupgrade -T` BEFORE removing stock `ubi_rootfs`
	emit("Running read-only pre-check 'sysupgrade -T' (before removing ubi_rootfs)...")
	preTestCmd := fmt.Sprintf("sysupgrade -T %s", transport.ShellQuote(RemoteSysupgradePath))
	preTestRes, err := exec.Run(ctx, preTestCmd)
	if err != nil {
		return out, fmt.Errorf("pre-check sysupgrade -T failed: %w", err)
	}
	if preTestRes.ExitCode != 0 {
		return out, fmt.Errorf("pre-check sysupgrade -T rejected image (exit %d): %s %s",
			preTestRes.ExitCode, strings.TrimSpace(preTestRes.Stdout), strings.TrimSpace(preTestRes.Stderr))
	}
	emit("Pre-check 'sysupgrade -T' passed.")

	// 6. Remove stock `ubi_rootfs` volume if present (required by OpenWrt ipq40xx platform.sh)
	if inspect.HasStockRootfs {
		emit("Removing stock UBI volume 'ubi_rootfs' (ubirmvol /dev/ubi0 -N ubi_rootfs)...")
		rmRes, err := exec.Run(ctx, "ubirmvol /dev/ubi0 -N ubi_rootfs")
		if err != nil {
			return out, fmt.Errorf("ubirmvol ubi_rootfs failed: %w", err)
		}
		if rmRes.ExitCode != 0 {
			return out, fmt.Errorf("ubirmvol ubi_rootfs exited with %d: %s %s",
				rmRes.ExitCode, strings.TrimSpace(rmRes.Stdout), strings.TrimSpace(rmRes.Stderr))
		}
		out.RemovedStockVol = true
		emit("Stock 'ubi_rootfs' removed.")
	} else {
		emit("Stock ubi_rootfs is already absent; skipping ubirmvol.")
	}

	// Verify UBI free LEBs after ubirmvol
	_, badPEBsAfter, availAfter, ebSizeAfter, volsAfter, _, err := readUBIState(ctx, exec)
	if err != nil {
		return out, fmt.Errorf("re-check UBI after ubirmvol failed: %w", err)
	}
	if badPEBsAfter < 0 {
		return out, fmt.Errorf("could not read bad_peb_count after ubirmvol (got %d) — refusing sysupgrade", badPEBsAfter)
	}
	if badPEBsAfter > inspect.BadPEBs {
		emit(fmt.Sprintf("WARN: bad_peb_count increased from %d to %d after ubirmvol; verifying sufficient free LEBs remain before sysupgrade.", inspect.BadPEBs, badPEBsAfter))
	} else if badPEBsAfter > 0 {
		emit(fmt.Sprintf("WARN: ubi0 reports bad_peb_count=%d on mtd17; continuing because sufficient free LEBs remain.", badPEBsAfter))
	}
	out.AvailLEBsAfterRM = availAfter
	var kernelLEBsNow int64
	for _, v := range volsAfter {
		if v.Name == "kernel" {
			kernelLEBsNow = v.ReservedEBs
		}
	}
	lebSize := ebSizeAfter
	if lebSize <= 0 {
		lebSize = fit.ExpectedLEBSize
	}
	needKernelLEBs := (sysRep.KernelSize + lebSize - 1) / lebSize
	needRootLEBs := (sysRep.RootSize + lebSize - 1) / lebSize
	minRequiredLEBs := needKernelLEBs + needRootLEBs + 16 // headroom for rootfs_data
	if availAfter+kernelLEBsNow < minRequiredLEBs {
		return out, fmt.Errorf("insufficient UBI LEBs for sysupgrade: avail=%d + kernel=%d < required=%d",
			availAfter, kernelLEBsNow, minRequiredLEBs)
	}
	emit(fmt.Sprintf("UBI space confirmed: %d free LEBs (+ %d current kernel LEBs; need ~%d LEBs for kernel+rootfs+overlay), bad_pebs=%d.",
		availAfter, kernelLEBsNow, minRequiredLEBs, badPEBsAfter))

	// 7. Final `sysupgrade -T` check immediately prior to `sysupgrade -n`
	emit("Running final 'sysupgrade -T' check...")
	testRes, err := exec.Run(ctx, preTestCmd)
	if err != nil {
		return out, fmt.Errorf("final sysupgrade -T failed: %w", err)
	}
	out.TestOutput = strings.TrimSpace(testRes.Stdout + "\n" + testRes.Stderr)
	if testRes.ExitCode != 0 {
		return out, fmt.Errorf("final sysupgrade -T failed (exit %d): %s", testRes.ExitCode, out.TestOutput)
	}
	out.TestPassed = true
	emit("Final 'sysupgrade -T' passed (exit 0).")

	// 8. Launch `sysupgrade -n` (expected to terminate Dropbear and reboot router autonomously)
	emit("Starting permanent flash: sysupgrade -n " + RemoteSysupgradePath + ". Do not unplug power!")
	flashCmd := fmt.Sprintf("sysupgrade -n %s", transport.ShellQuote(RemoteSysupgradePath))
	flashRes, flashErr := exec.Run(ctx, flashCmd)

	if flashRes != nil {
		out.FlashOutput = strings.TrimSpace(flashRes.Stdout + "\n" + flashRes.Stderr)
		if out.FlashOutput != "" {
			emit("[sysupgrade] " + out.FlashOutput)
		}
	}

	if flashErr != nil {
		if isExpectedSysupgradeDisconnect(flashErr) {
			out.FlashInitiated = true
			out.Message = "sysupgrade -n started and SSH closed as expected. The router is flashing NAND and will reboot in about 60 to 90 seconds. Do not unplug power."
			emit(out.Message)
			return out, nil
		}
		return out, fmt.Errorf("sysupgrade -n error: %w (output=%s)", flashErr, out.FlashOutput)
	}

	if flashRes.ExitCode != 0 {
		return out, fmt.Errorf("sysupgrade -n aborted synchronously with exit %d: %s", flashRes.ExitCode, out.FlashOutput)
	}

	out.FlashInitiated = true
	out.Message = "sysupgrade -n started. The router is flashing NAND and will reboot in about 60 to 90 seconds. Do not unplug power."
	emit(out.Message)
	return out, nil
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

// VerifyPostInstall connects to permanent OpenWrt and verifies every post-install invariant
// from guides/02-openwrt-installation.md Section 6.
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
printf '===RELEASE===\n'; cat /etc/openwrt_release 2>/dev/null || true
printf '===MOUNTS===\n'; cat /proc/mounts 2>/dev/null || true
printf '===MTD===\n'; cat /proc/mtd 2>/dev/null || true
printf '===OVERLAY===\n'; df -h /overlay 2>/dev/null | tail -n 1 || true
printf '===WIFI===\n'; wifi status 2>/dev/null || true
printf '===MODEM===\n'; ls -1 /dev/cdc-wdm0 /dev/ttyUSB* 2>/dev/null || true
printf '===TUNING===\n'; printf 'flow=%s\nirq=%s\n' "$(uci -q get firewall.@defaults[0].flow_offloading 2>/dev/null || echo 0)" "$([ -x /usr/sbin/mf289f-tune-irq.sh ] && echo 1 || echo 0)"
printf '===CRASHES===\n'; dmesg 2>/dev/null | grep -Ei 'ath10k.*(crash|panic|firmware crashed)|kernel panic|Call Trace' || true
`)
	if err != nil {
		return nil, fmt.Errorf("SSH post-install probe failed: %w", err)
	}
	sec := parseTaggedSections(res.Stdout)
	rep.Uname = strings.TrimSpace(sec["UNAME"])
	rep.OpenWrtRelease, rep.OpenWrtRev, _, rep.OpenWrtTaints = parseOpenWrtRelease(sec["RELEASE"])
	rep.IsPermanent = strings.Contains(sec["MOUNTS"], " /overlay ")
	rep.OverlaySummary = strings.TrimSpace(sec["OVERLAY"])

	entries, mtdErr := backup.ParseProcMTD(sec["MTD"])
	if mtdErr == nil && backup.ValidateMF289FMTDTable(entries, true) == nil {
		rep.MTDValid = true
	} else {
		rep.Errors = append(rep.Errors, "MTD validation failed")
	}

	mtdNum, badPEBs, _, _, vols, _, ubiErr := readUBIState(ctx, runner)
	if ubiErr != nil {
		return nil, fmt.Errorf("post-install UBI check failed: %w", ubiErr)
	}
	rep.UBI0OnMTD17 = mtdNum == 17
	rep.BadPEBs = badPEBs
	rep.Volumes = vols

	var hasKernel, hasRootfs, hasData, anyCorrupt bool
	for _, v := range vols {
		if v.Corrupted != 0 {
			anyCorrupt = true
		}
		switch v.Name {
		case "kernel":
			hasKernel = true
		case "rootfs":
			hasRootfs = true
		case "rootfs_data":
			hasData = true
		}
	}
	rep.UBILayoutOK = rep.UBI0OnMTD17 && badPEBs >= 0 && !anyCorrupt && hasKernel && hasRootfs && hasData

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
	rep.MultiCoreTuningActive = strings.Contains(tuningSec, "flow=1") && strings.Contains(tuningSec, "irq=1")

	for _, line := range strings.Split(sec["CRASHES"], "\n") {
		if s := strings.TrimSpace(line); s != "" {
			rep.DmesgCrashes = append(rep.DmesgCrashes, s)
		}
	}

	if !rep.IsPermanent {
		rep.Errors = append(rep.Errors, "/overlay is not mounted. The router may still be running initramfs.")
	}
	if !rep.UBILayoutOK {
		rep.Errors = append(rep.Errors, fmt.Sprintf("UBI layout incomplete or unhealthy (mtd17=%v, bad_pebs=%d, kernel=%v, rootfs=%v, rootfs_data=%v)",
			rep.UBI0OnMTD17, rep.BadPEBs, hasKernel, hasRootfs, hasData))
	}
	if rep.BadPEBs > 0 {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("ubi0 reports bad_peb_count=%d on mtd17 (factory or worn NAND blocks; UBI handles them automatically while all volumes stay healthy).", rep.BadPEBs))
	}
	if len(rep.DmesgCrashes) > 0 {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("dmesg contains %d crash/kernel warning(s)", len(rep.DmesgCrashes)))
	}
	if !rep.HasModemWDM {
		rep.Warnings = append(rep.Warnings, "/dev/cdc-wdm0 not found (check Snapdragon X24 QMI device node).")
	}
	if len(rep.Radios) < 2 {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("wifi status reports %d radio(s) (Ver.A(T2) expects radio0 2.4 GHz + radio1 5 GHz).", len(rep.Radios)))
	}

	rep.AllHealthy = len(rep.Errors) == 0 && rep.IsPermanent && rep.UBILayoutOK && rep.MTDValid
	emit(fmt.Sprintf("Post-install: OpenWrt=%s, permanent=%v, ubi_ok=%v, bad_pebs=%d, radios=%d, modem=%v, healthy=%v",
		rep.OpenWrtRelease, rep.IsPermanent, rep.UBILayoutOK, rep.BadPEBs, len(rep.Radios), rep.HasModemWDM, rep.AllHealthy))
	return rep, nil
}

// InstallIRQTuning installs the verified multi-core IPQ4019 IRQ/RPS + Flow Offloading tuning
// from guides/03-wifi-lte-and-post-install.md (only on permanent OpenWrt).
func InstallIRQTuning(ctx context.Context, exec SSHExecutor, onLog func(string)) error {
	emit := func(msg string) {
		if onLog != nil {
			onLog(msg)
		}
	}
	rep, err := VerifyPostInstall(ctx, exec, nil)
	if err != nil {
		return err
	}
	if !rep.IsPermanent {
		return errors.New("refusing to install IRQ tuning: router is not running permanent OpenWrt (/overlay not mounted)")
	}

	emit("Installing /usr/sbin/mf289f-tune-irq.sh (IPQ4019 4-core IRQ/RPS tuning)...")
	if _, _, _, err := exec.UploadBytes(ctx, EmbeddedTuneIRQScript, "/usr/sbin/mf289f-tune-irq.sh"); err != nil {
		return fmt.Errorf("upload mf289f-tune-irq.sh: %w", err)
	}

	const setupCmd = `
set -e
chmod 755 /usr/sbin/mf289f-tune-irq.sh
uci set firewall.@defaults[0].flow_offloading='1'
uci set firewall.@defaults[0].flow_offloading_hw='0'
uci commit firewall
/etc/init.d/firewall reload >/dev/null 2>&1 || true
uci set network.globals.packet_steering='2'
uci commit network
mkdir -p /etc/hotplug.d/net
cat > /etc/hotplug.d/net/30-mf289f-tune-irq <<'EOF'
#!/bin/sh
[ "$ACTION" = "add" ] && case "$INTERFACE" in wwan0|phy1-ap*) /usr/sbin/mf289f-tune-irq.sh ;; esac
EOF
chmod 755 /etc/hotplug.d/net/30-mf289f-tune-irq
if [ -f /etc/rc.local ] && ! grep -q 'mf289f-tune-irq.sh' /etc/rc.local; then
  sed -i '/^exit 0/i /usr/sbin/mf289f-tune-irq.sh' /etc/rc.local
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
func InstallWatchcatLTEReconnect(ctx context.Context, exec SSHExecutor, onLog func(string)) error {
	emit := func(msg string) {
		if onLog != nil {
			onLog(msg)
		}
	}
	rep, err := VerifyPostInstall(ctx, exec, nil)
	if err != nil {
		return err
	}
	if !rep.IsPermanent {
		return errors.New("refusing to install lte-reconnect.sh: router is not running permanent OpenWrt (/overlay not mounted)")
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
