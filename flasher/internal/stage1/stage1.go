package stage1

import (
	"context"
	"crypto/md5"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/fit"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/transport"
)

//go:embed router_stage1_initramfs.sh
var EmbeddedStage1Script []byte

const (
	ModePreflight = "preflight"
	ModeExecute   = "execute"

	RemoteScriptPath = "/tmp/router_stage1_initramfs.sh"
	RemoteImagePath  = "/tmp/openwrt-initramfs.itb"

	StatusPreflightOK            = "preflight_ok"
	StatusStage1VerifiedOK       = "stage1_verified_ok"
	StatusRollbackVerifiedOK     = "rollback_verified_ok"
	StatusCriticalRollbackFailed = "critical_rollback_failed"
	StatusCriticalUBIState       = "critical_ubi_state"
	StatusFailed                 = "failed"
)

// Result is the structured outcome of running router_stage1_initramfs.sh (via LAN Relay or SSH).
type Result struct {
	DeviceID           string   `json:"device_id"`
	Mode               string   `json:"mode"`
	ExitCode           int      `json:"exit_code"`
	Status             string   `json:"status"` // preflight_ok | stage1_verified_ok | rollback_verified_ok | critical_rollback_failed | critical_ubi_state | failed
	Summary            string   `json:"summary"`
	DoNotReboot        bool     `json:"do_not_reboot,omitempty"`
	BadPEBs            int      `json:"bad_pebs"`
	Warnings           []string `json:"warnings,omitempty"`
	ImageMD5           string   `json:"image_md5"`
	StockFITMagic      string   `json:"stock_fit_magic,omitempty"`
	StockBackupMD5     string   `json:"stock_backup_md5,omitempty"`
	OriginalKernelLEBs int      `json:"original_kernel_lebs,omitempty"`
	VerifiedMD5        string   `json:"verified_md5,omitempty"`
	PreflightLine      string   `json:"preflight_line,omitempty"`
	VerifiedLine       string   `json:"verified_line,omitempty"`
	RawOutput          string   `json:"raw_output"`
	CompletedAt        string   `json:"completed_at"`
}

// ScriptMD5 returns the lowercase hex MD5 of the embedded router_stage1_initramfs.sh.
func ScriptMD5() string {
	sum := md5.Sum(EmbeddedStage1Script)
	return hex.EncodeToString(sum[:])
}

// ExitCodeExplanation maps every exit code of router_stage1_initramfs.sh to a clear diagnostic.
func ExitCodeExplanation(rc int) string {
	switch rc {
	case 0:
		return "Completed successfully"
	case 2:
		return "Invalid parameters or MD5 format"
	case 10:
		return "Initramfs image not found under /tmp on the router"
	case 11:
		return "Aborted by the device profile or ART partition guard."
	case 12:
		return "Aborted by the MAC partition guard."
	case 13:
		return "Aborted by the exact static MTD layout guard."
	case 14:
		return "Required router tool is missing: ubinfo, ubirsvol, ubiupdatevol, or md5sum."
	case 15:
		return "Initramfs MD5 on the router does not match the expected MD5."
	case 16:
		return "Invalid FIT magic in initramfs image (expected d00dfeed)."
	case 17:
		return "Unexpected UBI LEB size (expected 126976 bytes)."
	case 18:
		return "Could not read a valid bad_peb_count from ubi0."
	case 19:
		return "ubi0_0 is not named kernel."
	case 20:
		return "ubi0_0 is already marked corrupted."
	case 21:
		return "ubi0_1 is not named ubi_rootfs."
	case 22:
		return "ubi0_1 is already marked corrupted."
	case 23:
		return "Not enough free UBI LEBs on ubi0 for the initramfs image."
	case 24:
		return "mtdblock20 shows active block I/O."
	case 25:
		return "Less than 20,000 KiB free RAM in /tmp."
	case 26:
		return "Aborted: ubi0 is not attached to the profile's rootfs MTD."
	case 27:
		return "Stock kernel guard: running ubi0_0 does not start with raw FIT magic d00dfeed."
	case 28:
		return "RAM backup of stock kernel failed validation. Aborted before any flash write."
	case 29:
		return "Unexpected UBI volume count: Stage 1 requires exactly kernel and stock ubi_rootfs."
	case 30:
		return "UBI update in progress or volume update status unavailable. Inspect UBI before continuing."
	case 31:
		return "Rollback requires confirmation. Keep the router powered on until the restored kernel, stock rootfs and sync have been verified."
	case 32:
		return "CRITICAL: automatic rollback failed! Do NOT reboot or unplug power. Restore the original kernel volume allocation before writing /tmp/stock_kernel_backup.bin, then verify its MD5, UBI state, and sync before rebooting."
	case 33:
		return "CRITICAL: the initramfs write verified, but the untouched stock ubi_rootfs volume changed. Do NOT reboot or restore the stock kernel; keep the shell open and inspect UBI."
	case 34:
		return "CRITICAL: the initramfs read-back verified, but sync failed. Do NOT reboot; keep the shell open and inspect UBI."
	case 35:
		return "Stage 1 RAM backup already exists or could not be created exclusively. Preserve it and check the previous result."
	default:
		return fmt.Sprintf("Unexpected exit code %d", rc)
	}
}

var (
	reStockFIT    = regexp.MustCompile(`stock_fit=([0-9a-fA-F]{8})`)
	reBadPEBs     = regexp.MustCompile(`bad_pebs=([0-9]+)`)
	reKernelLEBs  = regexp.MustCompile(`ubi0_0=kernel\(([0-9]+) LEBs\)`)
	reStockBakMD5 = regexp.MustCompile(`STOCK_BACKUP_MD5=([0-9a-fA-F]{32})`)
	reRollbackMD5 = regexp.MustCompile(`(?m)^ROLLBACK_VERIFIED_OK: stock kernel allocation and bytes restored \(([0-9a-fA-F]{32})\); untouched ubi_rootfs and sync verified\.`)
	reStage1MD5   = regexp.MustCompile(`STAGE1_VERIFIED_OK:.*md5=([0-9a-fA-F]{32})`)
	reHex32       = regexp.MustCompile(`\b([0-9a-fA-F]{32})\b`)
)

// ParseResult interprets the exact exit code and stdout/stderr from router_stage1_initramfs.sh.
func ParseResult(mode string, exitCode int, imageMD5, rawOutput string) *Result {
	res := &Result{
		Mode:        mode,
		ExitCode:    exitCode,
		ImageMD5:    strings.ToLower(strings.TrimSpace(imageMD5)),
		RawOutput:   rawOutput,
		CompletedAt: time.Now().UTC().Format(time.RFC3339),
	}

	seenWarn := make(map[string]bool)
	addWarning := func(w string) {
		w = strings.TrimSpace(w)
		if w == "" || seenWarn[w] {
			return
		}
		seenWarn[w] = true
		res.Warnings = append(res.Warnings, w)
	}

	for _, line := range strings.Split(strings.ReplaceAll(rawOutput, "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "PREFLIGHT_OK:") {
			res.PreflightLine = trim
		}
		if strings.HasPrefix(trim, "STAGE1_VERIFIED_OK:") {
			res.VerifiedLine = trim
		}
		if strings.HasPrefix(trim, "WARN:") {
			addWarning(strings.TrimSpace(strings.TrimPrefix(trim, "WARN:")))
		}
	}
	if m := reStockFIT.FindStringSubmatch(rawOutput); m != nil {
		res.StockFITMagic = strings.ToLower(m[1])
	}
	if m := reBadPEBs.FindStringSubmatch(rawOutput); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			res.BadPEBs = n
		}
	}
	if m := reKernelLEBs.FindStringSubmatch(rawOutput); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			res.OriginalKernelLEBs = n
		}
	}
	if res.BadPEBs > 0 {
		hasBadPEBWarn := false
		for _, w := range res.Warnings {
			if strings.Contains(w, "bad_peb") {
				hasBadPEBWarn = true
				break
			}
		}
		if !hasBadPEBWarn {
			addWarning(fmt.Sprintf("ubi0 reports bad_peb_count=%d. UBI handles bad blocks automatically as long as free LEBs are sufficient; continuing with warning.", res.BadPEBs))
		}
	}
	if m := reStockBakMD5.FindStringSubmatch(rawOutput); m != nil {
		res.StockBackupMD5 = strings.ToLower(m[1])
	}
	if m := reStage1MD5.FindStringSubmatch(rawOutput); m != nil {
		res.VerifiedMD5 = strings.ToLower(m[1])
	}

	switch {
	case exitCode == 32 || strings.Contains(rawOutput, "CRITICAL: ROLLBACK FAILED"):
		res.Status = StatusCriticalRollbackFailed
		res.DoNotReboot = true
		res.Summary = ExitCodeExplanation(32)
	case exitCode == 33 || strings.Contains(rawOutput, "untouched UBI state changed"):
		res.Status = StatusCriticalUBIState
		res.DoNotReboot = true
		res.Summary = ExitCodeExplanation(33)
	case exitCode == 34 || strings.Contains(rawOutput, "but sync failed"):
		res.Status = StatusCriticalUBIState
		res.DoNotReboot = true
		res.Summary = ExitCodeExplanation(34)
	case exitCode == 31:
		// A partial log or inconsistent digest must never produce retry guidance.
		m := reRollbackMD5.FindStringSubmatch(rawOutput)
		if mode != ModeExecute || m == nil || (res.StockBackupMD5 != "" && !strings.EqualFold(res.StockBackupMD5, m[1])) {
			res.Status = StatusCriticalUBIState
			res.DoNotReboot = true
			res.Summary = ExitCodeExplanation(31)
			break
		}
		res.Status = StatusRollbackVerifiedOK
		res.Summary = "Automatic rollback restored the original kernel allocation and bytes. The stock rootfs and sync were verified."
	case exitCode == 0 && mode == ModePreflight:
		if res.PreflightLine != "" {
			res.Status = StatusPreflightOK
			if len(res.Warnings) > 0 {
				res.Summary = "Preflight passed with warning(s) (read-only; zero flash writes). Device profile, MTD, UBI, and stock FIT format confirmed — review warnings before continuing."
			} else {
				res.Summary = "Preflight passed (read-only; zero flash writes). Device profile, MTD, UBI, and stock FIT format confirmed."
			}
		} else {
			res.Status = StatusFailed
			res.Summary = "Preflight exited 0, but the PREFLIGHT_OK marker is missing from output."
		}
	case exitCode == 0 && mode == ModeExecute:
		if res.VerifiedLine != "" && (res.ImageMD5 == "" || res.VerifiedMD5 == res.ImageMD5) {
			res.Status = StatusStage1VerifiedOK
			if len(res.Warnings) > 0 {
				res.Summary = "Stage 1 verified with warning(s). Review warnings, then trigger a manual reboot (`sync && reboot`) when ready."
			} else {
				res.Summary = "Stage 1 verified successfully. Trigger a manual reboot (`sync && reboot`) when ready."
			}
		} else {
			res.Status = StatusFailed
			res.Summary = "Execute exited 0, but STAGE1_VERIFIED_OK or the expected MD5 is missing. Inspect manually before rebooting."
		}
	default:
		res.Status = StatusFailed
		res.Summary = ExitCodeExplanation(exitCode)
	}
	return res
}

func validateStage1Inputs(mode, initramfsPath, expectedMD5 string) (*fit.InitramfsReport, error) {
	if mode != ModePreflight && mode != ModeExecute {
		return nil, fmt.Errorf("invalid stage1 mode %q (expected %q or %q)", mode, ModePreflight, ModeExecute)
	}
	rep, err := fit.VerifyInitramfs(initramfsPath, false)
	if err != nil {
		return nil, fmt.Errorf("local initramfs failed strict verification before Stage 1: %w", err)
	}
	exp := strings.ToLower(strings.TrimSpace(expectedMD5))
	if exp != "" && exp != rep.MD5 {
		return nil, fmt.Errorf("initramfs MD5 mismatch on disk: file=%s expected=%s", rep.MD5, exp)
	}
	return rep, nil
}

// RelaySession serves router_stage1_initramfs.sh + initramfs.itb over a token-protected LAN relay
// so any stock root shell can run Stage 1 preflight or execute with one copy-paste curl command.
type RelaySession struct {
	mu          sync.Mutex
	Mode        string
	ExpectedMD5 string
	DeviceID    string
	Relay       *transport.LANRelayServer
	ScriptURL   string
	ShellCmd    string
	Started     bool
	Done        bool
	Result      *Result
	onLog       func(string)
	onComplete  func(*Result)
	completed   chan struct{}
}

// StartRelaySession launches a token-protected LAN HTTP relay for Stage 1 (--preflight or --execute).
// It re-verifies initramfsPath strictly offline before exposing anything on the LAN.
func StartRelaySession(
	localIP, routerIP, mode, initramfsPath, expectedMD5 string,
	onLog func(string),
	onComplete func(*Result),
) (*RelaySession, error) {
	rep, err := validateStage1Inputs(mode, initramfsPath, expectedMD5)
	if err != nil {
		return nil, err
	}

	relay, err := transport.NewLANRelayServer(localIP, routerIP)
	if err != nil {
		return nil, err
	}

	s := &RelaySession{
		Mode:        mode,
		ExpectedMD5: rep.MD5,
		DeviceID:    rep.DeviceID,
		Relay:       relay,
		onLog:       onLog,
		onComplete:  onComplete,
		completed:   make(chan struct{}),
	}

	scriptURL := relay.RegisterBytes("router_stage1_initramfs.sh", "text/plain; charset=utf-8", EmbeddedStage1Script)
	imageURL := relay.RegisterFile("initramfs.itb", "application/octet-stream", initramfsPath)

	reportURL := relay.RegisterUploadHook("report", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 64*1024))
		msg := strings.TrimSpace(string(body))
		if msg != "" {
			s.mu.Lock()
			s.Started = true
			s.mu.Unlock()
			if s.onLog != nil {
				s.onLog("[router-stage1] " + msg)
			}
		}
		w.WriteHeader(http.StatusOK)
	})

	doneURL := relay.RegisterUploadHook("done", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 512*1024))
		rcStr := strings.TrimSpace(r.URL.Query().Get("rc"))
		rc, err := strconv.Atoi(rcStr)
		if err != nil {
			rc = 99
		}
		rawOut := string(body)
		res := ParseResult(s.Mode, rc, s.ExpectedMD5, rawOut)
		res.DeviceID = s.DeviceID

		s.mu.Lock()
		if s.Done {
			s.mu.Unlock()
			w.WriteHeader(http.StatusOK)
			return
		}
		s.Started = true
		s.Done = true
		s.Result = res
		close(s.completed)
		s.mu.Unlock()

		if s.onLog != nil {
			for _, line := range strings.Split(strings.ReplaceAll(rawOut, "\r\n", "\n"), "\n") {
				if strings.TrimSpace(line) != "" {
					s.onLog("[router-stage1] " + line)
				}
			}
			s.onLog(fmt.Sprintf("Stage 1 %s finished: exit=%d status=%s: %s", s.Mode, res.ExitCode, res.Status, res.Summary))
		}
		if s.onComplete != nil {
			s.onComplete(res)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "OK\n")
	})

	wrapper := buildRelayStage1Wrapper(rep.DeviceID, mode, scriptURL, ScriptMD5(), imageURL, rep.MD5, reportURL, doneURL)
	s.ScriptURL = relay.RegisterBytes("run_stage1.sh", "text/plain; charset=utf-8", []byte(wrapper))
	s.ShellCmd = fmt.Sprintf("curl -fsSL %s | sh", s.ScriptURL)
	return s, nil
}

// RunRelay starts the SIGPIPE-safe relay wrapper and invokes it through any root Runner.
// It is used by the chkSvr stock root transport and preserves the exact rollback path
// used by the manual router-shell workflow.
func RunRelay(
	ctx context.Context,
	runner transport.Runner,
	localIP, routerIP, mode, initramfsPath, expectedMD5 string,
	onLog func(string),
) (*Result, error) {
	if runner == nil {
		return nil, errors.New("stage 1 root runner is nil")
	}
	sess, err := StartRelaySession(localIP, routerIP, mode, initramfsPath, expectedMD5, onLog, nil)
	if err != nil {
		return nil, err
	}
	defer sess.Close()

	runRes, runErr := runner.Run(ctx, sess.ShellCmd)
	snap := sess.Snapshot()
	// The outer connection can finish before the independent completion report.
	// Keep the receiver alive for a bounded grace period, respecting cancellation.
	if snap.Result == nil && (snap.Started || runErr != nil) {
		grace := 2 * time.Second
		if snap.Started && mode == ModeExecute && (runErr != nil || runRes == nil) {
			grace = 90 * time.Second
		}
		select {
		case <-sess.completed:
		case <-ctx.Done():
		case <-time.After(grace):
		}
		snap = sess.Snapshot()
	}
	if snap.Result != nil {
		if runErr != nil && onLog != nil {
			onLog("Stage 1 completed on the router; the outer chkSvr response was lost, using the verified relay result.")
		}
		return snap.Result, nil
	}
	if runErr != nil {
		return nil, fmt.Errorf("execute Stage 1 relay: %w", runErr)
	}
	if runRes == nil {
		return nil, errors.New("no Stage 1 completion result received")
	}
	combined := runRes.Stdout
	if strings.TrimSpace(runRes.Stderr) != "" {
		combined += "\n" + runRes.Stderr
	}
	parsed := ParseResult(mode, runRes.ExitCode, sess.ExpectedMD5, combined)
	parsed.DeviceID = sess.DeviceID
	return parsed, nil
}

// RelaySnapshot is a race-free view of a RelaySession.
type RelaySnapshot struct {
	Mode      string  `json:"mode"`
	ShellCmd  string  `json:"shell_cmd"`
	ScriptURL string  `json:"script_url"`
	Started   bool    `json:"started"`
	Done      bool    `json:"done"`
	Result    *Result `json:"result,omitempty"`
}

// Snapshot returns a thread-safe copy of the session status.
func (s *RelaySession) Snapshot() RelaySnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	var resCopy *Result
	if s.Result != nil {
		cp := *s.Result
		resCopy = &cp
	}
	return RelaySnapshot{
		Mode:      s.Mode,
		ShellCmd:  s.ShellCmd,
		ScriptURL: s.ScriptURL,
		Started:   s.Started,
		Done:      s.Done,
		Result:    resCopy,
	}
}

// Close shuts down the ephemeral LAN relay server.
func (s *RelaySession) Close() error {
	if s.Relay != nil {
		return s.Relay.Close()
	}
	return nil
}

func buildRelayStage1Wrapper(profileID, mode, scriptURL, scriptMD5, imageURL, imageMD5, reportURL, doneURL string) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("set -eu\n")
	b.WriteString("PATH=/sbin:/usr/sbin:/bin:/usr/bin; export PATH\n")
	b.WriteString("MODE=" + transport.ShellQuote(mode) + "\n")
	b.WriteString("PROFILE=" + transport.ShellQuote(profileID) + "\n")
	b.WriteString("SCRIPT_URL=" + transport.ShellQuote(scriptURL) + "\n")
	b.WriteString("SCRIPT_MD5=" + transport.ShellQuote(scriptMD5) + "\n")
	b.WriteString("IMAGE_URL=" + transport.ShellQuote(imageURL) + "\n")
	b.WriteString("IMAGE_MD5=" + transport.ShellQuote(imageMD5) + "\n")
	b.WriteString("REPORT_URL=" + transport.ShellQuote(reportURL) + "\n")
	b.WriteString("DONE_URL=" + transport.ShellQuote(doneURL) + "\n")
	b.WriteString("SCRIPT_DST=" + transport.ShellQuote(RemoteScriptPath) + "\n")
	b.WriteString("IMAGE_DST=" + transport.ShellQuote(RemoteImagePath) + "\n")
	b.WriteString(`report() {
  printf '%s' "$1" | curl -fsSL --connect-timeout 15 -X POST --data-binary @- "$REPORT_URL" >/dev/null 2>&1 || true
  (printf '%s\n' "$1") 2>/dev/null || true
}
fail_early() {
  rc="$1"; msg="$2"
  printf '%s\n' "$msg" | curl -fsSL --connect-timeout 15 -X POST --data-binary @- "${DONE_URL}?rc=${rc}" >/dev/null 2>&1 || true
  (printf '%s\n' "$msg" >&2) 2>/dev/null || true
  exit "$rc"
}
for tool in curl md5sum awk sh rm mv cat; do
  which "$tool" >/dev/null 2>&1 || fail_early 14 "FAIL: missing required tool on router: ${tool}"
done
report "Downloading verified router_stage1_initramfs.sh into /tmp/..."
curl -fsSL --connect-timeout 15 -o "${SCRIPT_DST}.tmp" "$SCRIPT_URL" || fail_early 10 "FAIL: failed to download router_stage1_initramfs.sh"
GOT_SCRIPT_MD5="$(md5sum "${SCRIPT_DST}.tmp" | awk '{print $1}')"
[ "$GOT_SCRIPT_MD5" = "$SCRIPT_MD5" ] || { rm -f "${SCRIPT_DST}.tmp"; fail_early 15 "FAIL: router_stage1_initramfs.sh MD5 mismatch (${GOT_SCRIPT_MD5} != ${SCRIPT_MD5})"; }
mv "${SCRIPT_DST}.tmp" "$SCRIPT_DST"
chmod 755 "$SCRIPT_DST"

NEED_DL=1
if [ -f "$IMAGE_DST" ]; then
  CUR_MD5="$(md5sum "$IMAGE_DST" | awk '{print $1}')"
  if [ "$CUR_MD5" = "$IMAGE_MD5" ]; then
    report "Reusing already-verified initramfs in /tmp/ (md5=${CUR_MD5})"
    NEED_DL=0
  fi
fi
if [ "$NEED_DL" = "1" ]; then
  report "Downloading verified OpenWrt initramfs into /tmp/..."
  curl -fsSL --connect-timeout 15 -o "${IMAGE_DST}.tmp" "$IMAGE_URL" || fail_early 10 "FAIL: failed to download initramfs.itb"
  GOT_IMG_MD5="$(md5sum "${IMAGE_DST}.tmp" | awk '{print $1}')"
  [ "$GOT_IMG_MD5" = "$IMAGE_MD5" ] || { rm -f "${IMAGE_DST}.tmp"; fail_early 15 "FAIL: downloaded initramfs MD5 mismatch (${GOT_IMG_MD5} != ${IMAGE_MD5})"; }
  mv "${IMAGE_DST}.tmp" "$IMAGE_DST"
fi

# Run router_stage1_initramfs.sh directly to a local RAM log file (NEVER piped over network)
# so no network hiccup or SIGPIPE can ever interrupt ubirsvol/ubiupdatevol or rollback!
LOG_FILE="/tmp/stage1_run_$$.log"
rm -f "$LOG_FILE"
report "Executing router_stage1_initramfs.sh --${MODE} (SIGPIPE-safe local log)..."
set +e
sh "$SCRIPT_DST" --profile "$PROFILE" "--${MODE}" --md5 "$IMAGE_MD5" "$IMAGE_DST" > "$LOG_FILE" 2>&1
RC=$?
# Deliver DONE_URL BEFORE writing to stdout so a broken outer chkSvr/SSH pipe (SIGPIPE on cat)
# can never suppress the verified relay result. Keep LOG_FILE on disk if DONE_URL upload fails.
if curl -fsSL --connect-timeout 15 -X POST --data-binary @"$LOG_FILE" "${DONE_URL}?rc=${RC}" >/dev/null 2>&1; then
  (cat "$LOG_FILE") 2>/dev/null || true
  rm -f "$LOG_FILE"
else
  (cat "$LOG_FILE") 2>/dev/null || true
fi
exit "$RC"
`)
	return b.String()
}

// SSHExecutor combines Runner + Uploader for direct SSH Stage-1 execution (e.g. if stock has SSH).
type SSHExecutor interface {
	transport.Runner
	transport.Uploader
}

// RunSSH uploads the embedded router_stage1_initramfs.sh and verified initramfs.itb over SSH,
// verifies both remote MD5s, runs router_stage1_initramfs.sh --preflight or --execute,
// and returns the parsed Result. It NEVER reboots the router automatically.
func RunSSH(
	ctx context.Context,
	exec SSHExecutor,
	mode, initramfsPath, expectedMD5 string,
	onProgress func(sent, total int64),
	onLog func(string),
) (*Result, error) {
	rep, err := validateStage1Inputs(mode, initramfsPath, expectedMD5)
	if err != nil {
		return nil, err
	}
	emit := func(msg string) {
		if onLog != nil {
			onLog(msg)
		}
	}

	// 1. Upload router_stage1_initramfs.sh and verify remote MD5
	emit("Uploading verified router_stage1_initramfs.sh to /tmp/...")
	_, scriptMD5, _, err := exec.UploadBytes(ctx, EmbeddedStage1Script, RemoteScriptPath)
	if err != nil {
		return nil, fmt.Errorf("upload router_stage1_initramfs.sh: %w", err)
	}
	chkScript, err := exec.Run(ctx, fmt.Sprintf("chmod 755 %s && md5sum %s", transport.ShellQuote(RemoteScriptPath), transport.ShellQuote(RemoteScriptPath)))
	if err != nil {
		return nil, fmt.Errorf("verify remote script MD5: %w", err)
	}
	if chkScript.ExitCode != 0 {
		return nil, fmt.Errorf("verify remote script failed (exit %d): %s", chkScript.ExitCode, strings.TrimSpace(chkScript.Stderr))
	}
	if m := reHex32.FindStringSubmatch(chkScript.Stdout); m == nil || !strings.EqualFold(m[1], scriptMD5) {
		return nil, fmt.Errorf("remote router_stage1_initramfs.sh MD5 mismatch: output=%q expected=%s", strings.TrimSpace(chkScript.Stdout), scriptMD5)
	}

	// 2. Upload initramfs if not already present with matching MD5
	needUpload := true
	if cur, err := exec.Run(ctx, fmt.Sprintf("[ -f %s ] && md5sum %s", transport.ShellQuote(RemoteImagePath), transport.ShellQuote(RemoteImagePath))); err == nil && cur.ExitCode == 0 {
		if m := reHex32.FindStringSubmatch(cur.Stdout); m != nil && strings.EqualFold(m[1], rep.MD5) {
			needUpload = false
			emit(fmt.Sprintf("Reusing already-verified initramfs in /tmp/ (md5=%s).", rep.MD5))
		}
	}
	if needUpload {
		emit(fmt.Sprintf("Uploading verified OpenWrt initramfs (%d B) to %s ...", rep.Size, RemoteImagePath))
		_, upMD5, _, err := exec.UploadFile(ctx, initramfsPath, RemoteImagePath, onProgress)
		if err != nil {
			return nil, fmt.Errorf("upload initramfs: %w", err)
		}
		if upMD5 != rep.MD5 {
			return nil, fmt.Errorf("local initramfs changed during upload (%s != %s)", upMD5, rep.MD5)
		}
		chkImg, err := exec.Run(ctx, fmt.Sprintf("md5sum %s", transport.ShellQuote(RemoteImagePath)))
		if err != nil {
			return nil, fmt.Errorf("verify remote initramfs MD5: %w", err)
		}
		if m := reHex32.FindStringSubmatch(chkImg.Stdout); m == nil || !strings.EqualFold(m[1], rep.MD5) {
			return nil, fmt.Errorf("remote initramfs MD5 mismatch: got=%q expected=%s", strings.TrimSpace(chkImg.Stdout), rep.MD5)
		}
		emit("Remote initramfs MD5 verified: " + rep.MD5)
	}

	// 3. Execute router_stage1_initramfs.sh (--preflight or --execute) to a local RAM log
	// so a transient SSH disconnect cannot deliver SIGPIPE to ubirsvol/ubiupdatevol or rollback.
	const remoteLogPath = "/tmp/stage1.log"
	cmd := fmt.Sprintf("sh %s --profile %s --%s --md5 %s %s > %s 2>&1; rc=$?; cat %s; exit $rc",
		transport.ShellQuote(RemoteScriptPath),
		transport.ShellQuote(rep.DeviceID),
		mode,
		transport.ShellQuote(rep.MD5),
		transport.ShellQuote(RemoteImagePath),
		transport.ShellQuote(remoteLogPath),
		transport.ShellQuote(remoteLogPath),
	)
	emit("Running on router: " + cmd)
	runRes, err := exec.Run(ctx, cmd)
	if err != nil {
		return nil, fmt.Errorf("execute router_stage1_initramfs.sh: %w", err)
	}
	if runRes == nil {
		return nil, errors.New("no Stage 1 completion result received")
	}
	combined := runRes.Stdout
	if strings.TrimSpace(runRes.Stderr) != "" {
		if combined != "" && !strings.HasSuffix(combined, "\n") {
			combined += "\n"
		}
		combined += runRes.Stderr
	}
	for _, line := range strings.Split(strings.ReplaceAll(combined, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			emit("[router-stage1] " + line)
		}
	}

	parsed := ParseResult(mode, runRes.ExitCode, rep.MD5, combined)
	parsed.DeviceID = rep.DeviceID
	emit(fmt.Sprintf("Stage 1 %s finished: exit=%d status=%s: %s", mode, parsed.ExitCode, parsed.Status, parsed.Summary))
	return parsed, nil
}

// TriggerReboot explicitly runs synchronous `sync` before scheduling a background
// reboot, ONLY when invoked manually by the user after Stage 1 returned STAGE1_VERIFIED_OK.
func TriggerReboot(ctx context.Context, runner transport.Runner) error {
	if runner == nil {
		return errors.New("runner is nil")
	}
	rebootCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// Group the background subshell inside `{ ... & }` so POSIX shell executes
	// `sync` synchronously before detaching the delayed reboot; without braces,
	// trailing `&` backgrounds the entire `sync && (...)` list and hides sync errors.
	const rebootCmd = "sync && { (sleep 1; reboot) </dev/null >/dev/null 2>&1 & } && echo REBOOT_SCHEDULED"
	res, err := runner.Run(rebootCtx, rebootCmd)
	if err != nil {
		return fmt.Errorf("reboot scheduling unconfirmed, check router state: %w", err)
	}
	if res == nil {
		return errors.New("reboot scheduling unconfirmed: missing response")
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(res.Stderr)
		if detail == "" {
			detail = strings.TrimSpace(res.Stdout)
		}
		return fmt.Errorf("reboot command exited with %d: %s", res.ExitCode, detail)
	}
	for _, line := range strings.Split(res.Stdout, "\n") {
		if strings.TrimSpace(line) == "REBOOT_SCHEDULED" {
			return nil
		}
	}
	return errors.New("reboot scheduling unconfirmed: missing REBOOT_SCHEDULED acknowledgement")
}
