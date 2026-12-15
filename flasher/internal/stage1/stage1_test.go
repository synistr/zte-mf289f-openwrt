package stage1

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/device"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/testdata"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/transport"
)

func buildTestInitramfsFile(t *testing.T, kernelDesc, hashAlgo string, includeRamdisk bool) (string, string) {
	return buildTestInitramfsFileForDevice(t, device.MF289F, kernelDesc, hashAlgo, includeRamdisk)
}

func buildTestInitramfsFileForDevice(t *testing.T, deviceID, kernelDesc, hashAlgo string, includeRamdisk bool) (string, string) {
	t.Helper()
	profile, ok := device.ByID(deviceID)
	if !ok {
		t.Fatalf("missing profile %s", deviceID)
	}
	data := testdata.BuildFIT(profile.OpenWrtProfile, profile.FITCompatible, profile.Model, kernelDesc, hashAlgo, includeRamdisk)

	p := filepath.Join(t.TempDir(), "initramfs.itb")
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
	m := md5.Sum(data)
	return p, hex.EncodeToString(m[:])
}

func TestMF286DStage1UsesImageProfile(t *testing.T) {
	path, md5sum := buildTestInitramfsFileForDevice(t, device.MF286D, "ARM OpenWrt Linux-6.12.112", "sha1", false)
	sess, err := StartRelaySession("127.0.0.1", "127.0.0.1", ModePreflight, path, md5sum, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if sess.DeviceID != device.MF286D {
		t.Fatalf("unexpected session profile: %s", sess.DeviceID)
	}
	resp, err := http.Get(sess.ScriptURL)
	if err != nil {
		t.Fatal(err)
	}
	wrapper, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Contains(wrapper, []byte("PROFILE='mf286d'")) || !bytes.Contains(wrapper, []byte(`--profile "$PROFILE"`)) {
		t.Fatalf("MF286D profile missing from Stage 1 wrapper:\n%s", wrapper)
	}
	if !bytes.Contains(EmbeddedStage1Script, []byte("ROOTFS_MTD=9; ART_MTD=1; MAC_MTD=2")) {
		t.Fatal("embedded Stage 1 script lacks MF286D role mapping")
	}
}

func TestEmbeddedScriptMatchesCanonicalCommunityScript(t *testing.T) {
	canonicalPath := filepath.Join("..", "..", "..", "scripts", "router_stage1_initramfs.sh")
	canonical, err := os.ReadFile(canonicalPath)
	if err != nil {
		t.Skipf("canonical script not found at %s (standalone build): %v", canonicalPath, err)
	}
	if !bytes.Equal(EmbeddedStage1Script, canonical) {
		t.Fatalf("EmbeddedStage1Script drifted from %s — keep them byte-for-byte identical!", canonicalPath)
	}
	rollbackDef := bytes.Index(EmbeddedStage1Script, []byte("rollback_stock_kernel()"))
	resize := bytes.Index(EmbeddedStage1Script, []byte("if ! ubirsvol /dev/ubi0 -N kernel"))
	if rollbackDef < 0 || resize < 0 || rollbackDef > resize || !bytes.Contains(EmbeddedStage1Script, []byte("rollback_stock_kernel \"Resize resulted")) {
		t.Fatal("Stage 1 must arm the verified stock-kernel rollback before resizing ubi0_0")
	}
	if !bytes.Contains(EmbeddedStage1Script, []byte("upd_marker 2>/dev/null || true")) ||
		!bytes.Contains(EmbeddedStage1Script, []byte("V1_NAME_POST=\"$(cat /sys/class/ubi/ubi0_1/name 2>/dev/null || true)\"")) {
		t.Fatal("post-write sysfs reads must route failures through rollback or the strict do-not-reboot guard")
	}
	rollbackResize := bytes.Index(EmbeddedStage1Script[rollbackDef:], []byte(`ubirsvol /dev/ubi0 -N kernel -S "$V0_LEBS"`))
	rollbackWrite := bytes.Index(EmbeddedStage1Script[rollbackDef:], []byte(`if ubiupdatevol /dev/ubi0_0 "$BACKUP"`))
	if rollbackResize < 0 || rollbackWrite < 0 || rollbackResize > rollbackWrite {
		t.Fatal("rollback must restore the original kernel allocation before writing the stock backup")
	}
	if !bytes.Contains(EmbeddedStage1Script, []byte(`RB_V1_LEBS="$(cat /sys/class/ubi/ubi0_1/reserved_ebs`)) ||
		!bytes.Contains(EmbeddedStage1Script, []byte(`&& [ "$RB_V1_CORR" = "0" ] && sync`)) {
		t.Fatal("rollback must verify untouched ubi_rootfs and sync before reporting success")
	}
	if shPath, err := exec.LookPath("sh"); err == nil {
		cmd := exec.Command(shPath, "-n")
		cmd.Stdin = bytes.NewReader(EmbeddedStage1Script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("router_stage1_initramfs.sh failed sh -n: %v\n%s", err, string(out))
		}
	}
}

func TestParseCriticalUntouchedVolumeChange(t *testing.T) {
	r := ParseResult(ModeExecute, 33, "", "CRITICAL: initramfs write verified, but untouched UBI state changed")
	if r.Status != StatusCriticalUBIState || !r.DoNotReboot || !strings.Contains(r.Summary, "ubi_rootfs") {
		t.Fatalf("expected strict do-not-reboot UBI state, got %+v", r)
	}
}

func TestParseResultAllCriticalStates(t *testing.T) {
	const wantMD5 = "0123456789abcdef0123456789abcdef"

	// 1. Preflight OK
	r := ParseResult(ModePreflight, 0, wantMD5, "PREFLIGHT_OK: mtd9=0:ART mtd17=rootfs(ubi0) stock_fit=d00dfeed ubi0_0=kernel(34 LEBs) ubi0_1=ubi_rootfs(124 LEBs) avail=50 LEBs need=60 LEBs bad_pebs=0 tmp_free=110000KiB\n")
	if r.Status != StatusPreflightOK || r.StockFITMagic != "d00dfeed" || r.OriginalKernelLEBs != 34 || r.DoNotReboot {
		t.Fatalf("unexpected preflight OK result: %+v", r)
	}

	// 2. Exit 0 without PREFLIGHT_OK marker must fail safely
	r = ParseResult(ModePreflight, 0, wantMD5, "something else\n")
	if r.Status != StatusFailed {
		t.Fatalf("expected failure when PREFLIGHT_OK marker is missing, got %+v", r)
	}

	// 3. Execute verified OK
	r = ParseResult(ModeExecute, 0, wantMD5, "STOCK_BACKUP_MD5=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\nSTAGE1_VERIFIED_OK: ubi0_0=kernel(60 LEBs) md5="+wantMD5+"\n")
	if r.Status != StatusStage1VerifiedOK || r.StockBackupMD5 != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || r.VerifiedMD5 != wantMD5 || r.DoNotReboot {
		t.Fatalf("unexpected execute OK result: %+v", r)
	}

	// 4. Exit 31: verified automatic rollback
	const marker = "ROLLBACK_VERIFIED_OK: stock kernel allocation and bytes restored (aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa); untouched ubi_rootfs and sync verified. Safe to inspect and reboot."
	r = ParseResult(ModeExecute, 31, wantMD5, "STOCK_BACKUP_MD5=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\r\n"+marker+"\r\n")
	if r.Status != StatusRollbackVerifiedOK || r.DoNotReboot {
		t.Fatalf("unexpected rollback OK result: %+v", r)
	}
	for _, partial := range []string{"", "ROLLBACK_VERIFIED_OK: stock kernel", "STOCK_BACKUP_MD5=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\n" + marker} {
		got := ParseResult(ModeExecute, 31, wantMD5, partial)
		if !got.DoNotReboot || got.Status != StatusCriticalUBIState || !strings.Contains(got.Summary, "powered on") {
			t.Fatalf("unconfirmed rollback: %+v", got)
		}
	}

	// 5. Exit 32: CRITICAL rollback failed -> DO NOT REBOOT
	r = ParseResult(ModeExecute, 32, wantMD5, "CRITICAL: ROLLBACK FAILED! DO NOT REBOOT! Keep this shell open and manually restore /tmp/stock_kernel_backup.bin to /dev/ubi0_0!\n")
	if r.Status != StatusCriticalRollbackFailed || !r.DoNotReboot {
		t.Fatalf("expected critical_rollback_failed + DoNotReboot=true, got %+v", r)
	}

	// 6. Exit 27: incompatible stock kernel format guard
	r = ParseResult(ModePreflight, 27, wantMD5, "FAIL: stock ubi0_0 magic='d1dc4b84' (expected d00dfeed; Secure Boot / MBN header?)\n")
	if r.Status != StatusFailed || !strings.Contains(strings.ToLower(r.Summary), "stock kernel") {
		t.Fatalf("expected stock kernel format explanation, got %+v", r)
	}

	// 7. Nonzero bad PEBs warns but still passes preflight when free LEBs are sufficient
	r = ParseResult(ModePreflight, 0, wantMD5,
		"WARN: ubi0 reports bad_peb_count=2 on mtd17 (factory or worn NAND blocks). UBI handles bad blocks automatically as long as free LEBs are sufficient; continuing with warning.\n"+
			"PREFLIGHT_OK: mtd9=0:ART mtd17=rootfs(ubi0) stock_fit=d00dfeed ubi0_0=kernel(34 LEBs) ubi0_1=ubi_rootfs(124 LEBs) avail=48 LEBs need=60 LEBs bad_pebs=2 tmp_free=110000KiB\n")
	if r.Status != StatusPreflightOK || r.BadPEBs != 2 || len(r.Warnings) == 0 || !strings.Contains(r.Warnings[0], "bad_peb_count=2") {
		t.Fatalf("expected preflight OK with bad_peb warning, got %+v", r)
	}

	// 8. Exit 18: unreadable / invalid bad_peb_count still fails safely
	r = ParseResult(ModePreflight, 18, wantMD5, "FAIL: invalid bad_peb_count=''\n")
	if r.Status != StatusFailed || !strings.Contains(r.Summary, "bad_peb_count") {
		t.Fatalf("expected exit 18 invalid bad_peb_count failure, got %+v", r)
	}
}

func TestRelaySessionLifecycleAndWrapperSyntax(t *testing.T) {
	itbPath, itbMD5 := buildTestInitramfsFile(t, "ARM OpenWrt Linux-6.6.144", "sha1", false)

	// Reject ramdisk initramfs BEFORE opening relay
	rdPath, rdMD5 := buildTestInitramfsFile(t, "ARM OpenWrt Linux-6.6.144", "sha1", true)
	if _, err := StartRelaySession("127.0.0.1", "127.0.0.1", ModePreflight, rdPath, rdMD5, nil, nil); err == nil {
		t.Fatal("expected ramdisk-1 initramfs to be rejected before Stage 1 relay")
	}

	// Linux 6.12 (OpenWrt 25.12.x) initramfs with valid DE B08 U-Boot metadata must be accepted
	l612Path, l612MD5 := buildTestInitramfsFile(t, "ARM OpenWrt Linux-6.12.112", "sha1", false)
	s612, err := StartRelaySession("127.0.0.1", "127.0.0.1", ModePreflight, l612Path, l612MD5, nil, nil)
	if err != nil {
		t.Fatalf("expected valid Linux 6.12 initramfs accepted, got: %v", err)
	}
	_ = s612.Close()

	var completed *Result
	sess, err := StartRelaySession("127.0.0.1", "127.0.0.1", ModeExecute, itbPath, itbMD5, nil, func(res *Result) {
		completed = res
	})
	if err != nil {
		t.Fatalf("StartRelaySession failed: %v", err)
	}
	defer sess.Close()

	// Verify wrapper syntax with sh -n and confirm DONE_URL is delivered before cat (SIGPIPE-safe)
	resp, err := http.Get(sess.ScriptURL)
	if err != nil {
		t.Fatal(err)
	}
	wrapper, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	wrapperText := string(wrapper)
	donePos := strings.Index(wrapperText, `"${DONE_URL}?rc=${RC}"`)
	catPos := strings.Index(wrapperText, `(cat "$LOG_FILE")`)
	if donePos < 0 || catPos < 0 || donePos > catPos {
		t.Fatalf("wrapper must POST DONE_URL before cat'ing LOG_FILE (SIGPIPE safety): donePos=%d catPos=%d", donePos, catPos)
	}
	if !strings.Contains(wrapperText, "--connect-timeout 15") {
		t.Fatalf("wrapper curl calls missing --connect-timeout 15")
	}
	if shPath, err := exec.LookPath("sh"); err == nil {
		cmd := exec.Command(shPath, "-n")
		cmd.Stdin = bytes.NewReader(wrapper)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("relay stage1 wrapper failed sh -n: %v\n%s", err, string(out))
		}
	}

	// Simulate router reporting critical exit 32
	doneURL := fmt.Sprintf("%s/%s/done?rc=32", sess.Relay.BaseURL(), sess.Relay.Token())
	postResp, err := http.Post(doneURL, "text/plain", strings.NewReader("CRITICAL: ROLLBACK FAILED! DO NOT REBOOT!\n"))
	if err != nil {
		t.Fatal(err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on done hook, got %d", postResp.StatusCode)
	}
	snap := sess.Snapshot()
	if !snap.Done || snap.Result == nil || snap.Result.Status != StatusCriticalRollbackFailed || !snap.Result.DoNotReboot {
		t.Fatalf("unexpected critical snapshot: %+v", snap)
	}
	if completed == nil || !completed.DoNotReboot {
		t.Fatalf("expected onComplete callback with DoNotReboot=true")
	}
}

type mockSSHExec struct {
	files    map[string][]byte
	stageRC  int
	stageOut string
}

func (m *mockSSHExec) Mode() string { return "mock-ssh" }
func (m *mockSSHExec) Stream(ctx context.Context, cmd string, dst io.Writer) (*transport.ShellResult, error) {
	return &transport.ShellResult{}, nil
}
func (m *mockSSHExec) UploadFile(ctx context.Context, localPath, remotePath string, onProgress func(sent, total int64)) (int64, string, string, error) {
	b, err := os.ReadFile(localPath)
	if err != nil {
		return 0, "", "", err
	}
	m.files[remotePath] = b
	sum := md5.Sum(b)
	if onProgress != nil {
		onProgress(int64(len(b)), int64(len(b)))
	}
	return int64(len(b)), hex.EncodeToString(sum[:]), "", nil
}
func (m *mockSSHExec) UploadBytes(ctx context.Context, data []byte, remotePath string) (int64, string, string, error) {
	m.files[remotePath] = append([]byte(nil), data...)
	sum := md5.Sum(data)
	return int64(len(data)), hex.EncodeToString(sum[:]), "", nil
}
func (m *mockSSHExec) Run(ctx context.Context, cmd string) (*transport.ShellResult, error) {
	switch {
	case strings.Contains(cmd, "md5sum") && strings.Contains(cmd, RemoteScriptPath):
		b, ok := m.files[RemoteScriptPath]
		if !ok {
			return &transport.ShellResult{ExitCode: 1}, nil
		}
		sum := md5.Sum(b)
		return &transport.ShellResult{ExitCode: 0, Stdout: hex.EncodeToString(sum[:]) + "  " + RemoteScriptPath + "\n"}, nil
	case strings.Contains(cmd, "md5sum") && strings.Contains(cmd, RemoteImagePath):
		b, ok := m.files[RemoteImagePath]
		if !ok {
			return &transport.ShellResult{ExitCode: 1}, nil
		}
		sum := md5.Sum(b)
		return &transport.ShellResult{ExitCode: 0, Stdout: hex.EncodeToString(sum[:]) + "  " + RemoteImagePath + "\n"}, nil
	case strings.HasPrefix(cmd, "sh '"+RemoteScriptPath+"'"):
		return &transport.ShellResult{ExitCode: m.stageRC, Stdout: m.stageOut}, nil
	default:
		return &transport.ShellResult{ExitCode: 0}, nil
	}
}

func TestRunSSHStage1PreflightAndExecute(t *testing.T) {
	itbPath, itbMD5 := buildTestInitramfsFile(t, "ARM OpenWrt Linux-6.6.144", "sha1", false)

	mock := &mockSSHExec{
		files:    map[string][]byte{},
		stageRC:  0,
		stageOut: "PREFLIGHT_OK: mtd9=0:ART mtd17=rootfs(ubi0) stock_fit=d00dfeed ubi0_0=kernel(34 LEBs) ubi0_1=ubi_rootfs(124 LEBs) avail=50 LEBs need=60 LEBs bad_pebs=0 tmp_free=110000KiB\n",
	}
	res, err := RunSSH(context.Background(), mock, ModePreflight, itbPath, itbMD5, nil, nil)
	if err != nil {
		t.Fatalf("RunSSH preflight failed: %v", err)
	}
	if res.Status != StatusPreflightOK || res.StockFITMagic != "d00dfeed" {
		t.Fatalf("unexpected SSH preflight result: %+v", res)
	}

	// Execute OK (must reuse uploaded file & verify STAGE1_VERIFIED_OK)
	mock.stageRC = 0
	mock.stageOut = "STOCK_BACKUP_MD5=11111111111111111111111111111111\nSTAGE1_VERIFIED_OK: ubi0_0=kernel(60 LEBs) md5=" + itbMD5 + "\n"
	res, err = RunSSH(context.Background(), mock, ModeExecute, itbPath, itbMD5, nil, nil)
	if err != nil {
		t.Fatalf("RunSSH execute failed: %v", err)
	}
	if res.Status != StatusStage1VerifiedOK || res.VerifiedMD5 != itbMD5 {
		t.Fatalf("unexpected SSH execute result: %+v", res)
	}
}

type captureRebootRunner struct {
	gotCmd string
	rc     int
	stdout string
	stderr string
}

func (c *captureRebootRunner) Mode() string { return "mock" }
func (c *captureRebootRunner) Stream(ctx context.Context, cmd string, dst io.Writer) (*transport.ShellResult, error) {
	return &transport.ShellResult{}, nil
}
func (c *captureRebootRunner) Run(ctx context.Context, cmd string) (*transport.ShellResult, error) {
	c.gotCmd = cmd
	return &transport.ShellResult{ExitCode: c.rc, Stdout: c.stdout, Stderr: c.stderr}, nil
}

func TestTriggerRebootRunsSyncSynchronouslyBeforeBackgroundReboot(t *testing.T) {
	runner := &captureRebootRunner{rc: 0, stdout: "REBOOT_SCHEDULED\n"}
	if err := TriggerReboot(context.Background(), runner); err != nil {
		t.Fatalf("TriggerReboot failed: %v", err)
	}
	if !strings.Contains(runner.gotCmd, "sync && { (sleep 1; reboot) </dev/null >/dev/null 2>&1 & } && echo REBOOT_SCHEDULED") {
		t.Fatalf("unexpected reboot command: %q", runner.gotCmd)
	}
	if shPath, err := exec.LookPath("sh"); err == nil {
		// Verify POSIX syntax and confirm failing sync aborts with nonzero exit
		// instead of being silently backgrounded.
		check := exec.Command(shPath, "-n")
		check.Stdin = strings.NewReader(runner.gotCmd + "\n")
		if out, err := check.CombinedOutput(); err != nil {
			t.Fatalf("reboot command failed sh -n: %v\n%s", err, out)
		}
		failCmd := strings.Replace(runner.gotCmd, "sync &&", "false &&", 1)
		failCmd = strings.Replace(failCmd, "reboot", "true", 1)
		out, err := exec.Command(shPath, "-c", failCmd).CombinedOutput()
		if err == nil || strings.Contains(string(out), "REBOOT_SCHEDULED") {
			t.Fatalf("failed sync must exit nonzero and skip REBOOT_SCHEDULED: err=%v out=%q", err, out)
		}
	}

	failRunner := &captureRebootRunner{rc: 1, stdout: "sync: I/O error\n"}
	if err := TriggerReboot(context.Background(), failRunner); err == nil || !strings.Contains(err.Error(), "sync: I/O error") {
		t.Fatalf("expected TriggerReboot to surface nonzero exit and stdout detail, got: %v", err)
	}
}

type delayedRelayRunner struct {
	captureRebootRunner
	late       bool
	postResult chan error
}

func (r *delayedRelayRunner) Run(ctx context.Context, s string) (*transport.ShellResult, error) {
	fields := strings.Fields(s)
	if len(fields) < 3 {
		return nil, fmt.Errorf("unexpected launch format")
	}
	url := fields[2]
	if !strings.HasPrefix(url, "http://127.0.0.1:") {
		return nil, fmt.Errorf("nonlocal URL")
	}
	base := strings.TrimSuffix(url, "/run_stage1.sh")
	ack, err := http.Post(base+"/report", "text/plain", strings.NewReader("preflight in progress"))
	if err != nil {
		return nil, err
	}
	ack.Body.Close()
	post := func() {
		resp, e := http.Post(base+"/done?rc=0", "text/plain", strings.NewReader("PREFLIGHT_OK: local fixture\n"))
		if e != nil {
			r.postResult <- fmt.Errorf("post failed")
			return
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			r.postResult <- fmt.Errorf("HTTP %d", resp.StatusCode)
			return
		}
		r.postResult <- nil
	}
	if r.late {
		time.AfterFunc(100*time.Millisecond, post)
	} else {
		post()
	}
	return nil, io.ErrUnexpectedEOF
}

func TestRelayCompletionAroundEOF(t *testing.T) {
	p, d := buildTestInitramfsFile(t, "ARM OpenWrt Linux-6.6.144", "sha1", false)
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprintf("late=%v", late), func(t *testing.T) {
			r := &delayedRelayRunner{late: late, postResult: make(chan error, 1)}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			out, err := RunRelay(ctx, r, "127.0.0.1", "127.0.0.1", ModePreflight, p, d, nil)
			select {
			case postErr := <-r.postResult:
				if postErr != nil || err != nil || out == nil || out.Status != StatusPreflightOK {
					t.Errorf("missing preflight acknowledgement, callback=%v, run=%v", postErr, err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("no local callback")
			}
		})
	}
}

type disconnectedRunner struct{ captureRebootRunner }

func (*disconnectedRunner) Run(context.Context, string) (*transport.ShellResult, error) {
	return nil, fmt.Errorf("synthetic: TCP connection refused")
}

func TestRebootRequiresAcknowledgement(t *testing.T) {
	for _, c := range []struct {
		name    string
		runner  transport.Runner
		wantErr bool
	}{
		{"connection_refused", &disconnectedRunner{}, true},
		{"missing_marker", &captureRebootRunner{}, true},
		{"sync_error", &captureRebootRunner{rc: 1, stderr: "sync error"}, true},
		{"scheduled", &captureRebootRunner{stdout: "REBOOT_SCHEDULED\n"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := TriggerReboot(t.Context(), c.runner); (err != nil) != c.wantErr {
				t.Errorf("want error=%t, got %v", c.wantErr, err)
			}
		})
	}
}
