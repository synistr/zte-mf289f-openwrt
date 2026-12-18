package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/backup"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/device"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/fit"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/report"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stage1"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stage2"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stockroot"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/transport"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/webui"
)

type wizardFakeStock struct {
	probeCalls    int
	probeDeadline time.Time
	runCalls      int
	firmware      string
	runOut        string
}

func (f *wizardFakeStock) Mode() string { return "mock-chksvr" }
func (f *wizardFakeStock) Probe(ctx context.Context) (*stockroot.ProbeReport, error) {
	f.probeCalls++
	f.probeDeadline, _ = ctx.Deadline()
	fw := f.firmware
	if fw == "" {
		fw = stockroot.SupportedFirmware
	}
	return &stockroot.ProbeReport{
		RouterIP:         "192.168.0.1",
		Firmware:         fw,
		VerifiedFirmware: stockroot.IsVerifiedFirmware(fw),
		Identity:         "uid=0(admin) gid=0(admin)",
		Root:             true,
	}, nil
}
func (f *wizardFakeStock) Run(ctx context.Context, cmd string) (*transport.ShellResult, error) {
	f.runCalls++
	return &transport.ShellResult{Stdout: f.runOut}, nil
}
func (f *wizardFakeStock) Stream(ctx context.Context, cmd string, dst io.Writer) (*transport.ShellResult, error) {
	return &transport.ShellResult{}, nil
}

type wizardTestRun struct {
	app           *wizardApp
	stock         *wizardFakeStock
	stdout        *bytes.Buffer
	stderr        *bytes.Buffer
	initPath      string
	backupDirUsed string
	stage1Mode    []string
	reboots       int
	waitInitramfs int
	waitReboots   int
	waitSSHCalls  int
	backupRuns    int
	verifyBackups int
	inspect       int
	flash         int
	post          int
	installIRQ    int
	installWatch  int
}

func newWizardTestRun(t *testing.T, input string, existingBackup bool) *wizardTestRun {
	t.Helper()
	opts := wizardOptions{
		workDir:        t.TempDir(),
		fromStep:       "images",
		lang:           "de",
		initramfsPath:  "",
		sysupgradePath: "sysupgrade.bin",
		stock: &stockCLIFlags{
			routerIP: "192.168.0.1",
			chkPort:  3535,
			timeout:  time.Minute,
		},
		sshHost: "192.168.1.1",
		sshPort: 22,
		sshUser: "root",
	}
	if existingBackup {
		opts.backupDir = "existing-backup"
		opts.initramfsPath = "initramfs.itb"
	}
	return newWizardTestRunWithOpts(t, opts, input)
}

func newWizardTestRunWithOpts(t *testing.T, opts wizardOptions, input string) *wizardTestRun {
	t.Helper()
	if opts.workDir == "" {
		opts.workDir = t.TempDir()
	}
	if opts.lang == "" {
		opts.lang = "de"
	}
	if opts.stock == nil {
		opts.stock = &stockCLIFlags{
			routerIP: "192.168.0.1",
			chkPort:  3535,
			timeout:  time.Minute,
		}
	}
	if opts.sshHost == "" {
		opts.sshHost = "192.168.1.1"
	}
	if opts.sshPort == 0 {
		opts.sshPort = 22
	}
	if opts.sshUser == "" {
		opts.sshUser = "root"
	}
	tr := &wizardTestRun{
		stock:  &wizardFakeStock{},
		stdout: &bytes.Buffer{},
		stderr: &bytes.Buffer{},
	}
	tr.app = newWizardApp(opts, strings.NewReader(input), tr.stdout, tr.stderr)
	tr.app.stockFactory = func(cfg stockroot.Config) stockroot.Executor { return tr.stock }
	tr.app.hooks.verifyInitramfs = func(path string) (*fit.InitramfsReport, error) {
		tr.initPath = path
		return &fit.InitramfsReport{Path: path, MD5: strings.Repeat("1", 32)}, nil
	}
	tr.app.hooks.verifySysupgrade = func(path string) (*fit.SysupgradeReport, error) {
		return &fit.SysupgradeReport{Path: path, MD5: strings.Repeat("2", 32)}, nil
	}
	tr.app.hooks.checkSelectedSysupgrade = func(*fit.SysupgradeReport) error { return nil }
	tr.app.hooks.verifyBackup = func(dir string) (*backup.Manifest, error) {
		tr.verifyBackups++
		tr.backupDirUsed = dir
		return &backup.Manifest{Verified: true, TotalBytes: backup.ExpectedTotalBytes}, nil
	}
	tr.app.hooks.runBackup = func(ctx context.Context, runner transport.Runner, localIP, routerIP, dir string) (*backup.Manifest, error) {
		tr.backupRuns++
		return &backup.Manifest{Verified: true, TotalBytes: backup.ExpectedTotalBytes}, nil
	}
	tr.app.hooks.runStage1 = func(ctx context.Context, runner transport.Runner, localIP, routerIP, mode, imagePath, imageMD5 string) (*stage1.Result, error) {
		tr.stage1Mode = append(tr.stage1Mode, mode)
		if mode == stage1.ModePreflight {
			return &stage1.Result{Mode: mode, Status: stage1.StatusPreflightOK}, nil
		}
		return &stage1.Result{Mode: mode, Status: stage1.StatusStage1VerifiedOK}, nil
	}
	tr.app.hooks.triggerReboot = func(ctx context.Context, runner transport.Runner) error {
		tr.reboots++
		return nil
	}
	tr.app.hooks.waitInitramfs = func(ctx context.Context, host string, port int) error {
		tr.waitInitramfs++
		return nil
	}
	tr.app.hooks.inspectStage2 = func(ctx context.Context, runner transport.Runner) (*stage2.InitramfsInspectReport, error) {
		tr.inspect++
		return &stage2.InitramfsInspectReport{DeviceID: "mf289f", ReadyForStage2: true}, nil
	}
	tr.app.hooks.executeStage2 = func(ctx context.Context, exec stage2.SSHExecutor, image *fit.SysupgradeReport) (*stage2.SysupgradeRunResult, error) {
		tr.flash++
		return &stage2.SysupgradeRunResult{FlashInitiated: true, Message: "sysupgrade gestartet"}, nil
	}
	tr.app.hooks.waitReboot = func(ctx context.Context, host string, port int) error {
		tr.waitReboots++
		return nil
	}
	tr.app.hooks.waitSSH = func(ctx context.Context, host string, port int) error {
		tr.waitSSHCalls++
		return nil
	}
	tr.app.hooks.verifyPost = func(ctx context.Context, runner transport.Runner) (*stage2.PostInstallReport, error) {
		tr.post++
		return &stage2.PostInstallReport{
			AllHealthy: true, OpenWrtRelease: "25.12.6", MultiCoreTuningActive: true,
		}, nil
	}
	tr.app.hooks.installIRQ = func(ctx context.Context, exec stage2.SSHExecutor) error {
		tr.installIRQ++
		return nil
	}
	tr.app.hooks.installWatchcat = func(ctx context.Context, exec stage2.SSHExecutor) error {
		tr.installWatch++
		return nil
	}
	tr.app.hooks.sleep = func(ctx context.Context, d time.Duration) error { return nil }
	return tr
}

func TestWizardFullAutomaticRunWithBuildrootWiFiOption(t *testing.T) {
	input := strings.Join([]string{
		"2",        // local Buildroot Wi-Fi initramfs (no version prompt needed when local)
		"wifi.itb", // image path
		"",         // backup: create automatically
		"",         // router IP: default
		"",         // local IP: auto
		"ja",       // Stage 1 write
		"ja",       // Stage 1 reboot
		"",         // Enter once rebooted and connected to temporary setup Wi-Fi
		"ja",       // Stage 2 flash
		"nein",     // Watchcat optional
		"",
	}, "\n")
	tr := newWizardTestRun(t, input, false)
	if err := tr.app.execute(context.Background()); err != nil {
		t.Fatalf("wizard failed: %v\nstdout=%s\nstderr=%s", err, tr.stdout.String(), tr.stderr.String())
	}
	if tr.initPath != "wifi.itb" || !tr.app.usedBuildrootWiFi {
		t.Fatalf("Buildroot Wi-Fi option not used, path=%q wifi=%v", tr.initPath, tr.app.usedBuildrootWiFi)
	}
	if tr.backupRuns != 1 || tr.stock.probeCalls != 2 || tr.reboots != 1 || tr.waitInitramfs != 1 || tr.waitReboots != 1 {
		t.Fatalf("automatic backup/handoff mismatch: backup=%d probes=%d reboots=%d waitInit=%d waitReboot=%d",
			tr.backupRuns, tr.stock.probeCalls, tr.reboots, tr.waitInitramfs, tr.waitReboots)
	}
	if strings.Join(tr.stage1Mode, ",") != "preflight,execute" || tr.inspect != 1 || tr.flash != 1 || tr.post != 1 {
		t.Fatalf("unexpected wizard sequence: stage1=%v inspect=%d flash=%d post=%d", tr.stage1Mode, tr.inspect, tr.flash, tr.post)
	}
	if !strings.Contains(tr.stdout.String(), "temporären Setup-WLAN") ||
		!strings.Contains(tr.stdout.String(), "--device mf289f --from stage2 --sysupgrade 'sysupgrade.bin'") ||
		!strings.Contains(tr.stdout.String(), "Fertig. Öffne https://192.168.1.1") {
		t.Fatalf("missing expected handoff or final instructions:\n%s", tr.stdout.String())
	}
}

func TestWizardAbortsBeforeStage1WriteWithoutConfirmation(t *testing.T) {
	input := strings.Join([]string{
		"",     // router IP
		"",     // local IP
		"nein", // reject Stage 1 write
		"",
	}, "\n")
	tr := newWizardTestRun(t, input, true)
	err := tr.app.execute(context.Background())
	if err == nil || !strings.Contains(err.Error(), "vor jedem Schreibzugriff") {
		t.Fatalf("expected safe Stage 1 abort, got %v", err)
	}
	if strings.Join(tr.stage1Mode, ",") != "preflight" || tr.reboots != 0 || tr.flash != 0 {
		t.Fatalf("write/reboot/flash ran without confirmation: stage1=%v reboots=%d flash=%d", tr.stage1Mode, tr.reboots, tr.flash)
	}
}

func TestWizardStage1ToStage2RetryAndPostInstallSettle(t *testing.T) {
	input := strings.Join([]string{
		"",     // router IP
		"",     // local IP
		"ja",   // Stage 1 write
		"ja",   // Stage 1 reboot
		"",     // Enter after reboot
		"",     // Retry waitInitramfs (default Ja)
		"",     // Retry inspectStage2 (default Ja)
		"ja",   // Stage 2 flash
		"",     // Retry waitReboot via waitSSH (default Ja)
		"ja",   // Install IRQ tuning
		"nein", // Skip Watchcat
		"",
	}, "\n")
	tr := newWizardTestRun(t, input, true)

	tr.app.hooks.waitInitramfs = func(ctx context.Context, host string, port int) error {
		tr.waitInitramfs++
		if tr.waitInitramfs == 1 {
			return errors.New("timeout waiting for 192.168.1.1:22")
		}
		return nil
	}
	tr.app.hooks.inspectStage2 = func(ctx context.Context, runner transport.Runner) (*stage2.InitramfsInspectReport, error) {
		tr.inspect++
		if tr.inspect == 1 {
			return nil, errors.New("connection refused")
		}
		return &stage2.InitramfsInspectReport{DeviceID: "mf289f", ReadyForStage2: true}, nil
	}
	tr.app.hooks.waitReboot = func(ctx context.Context, host string, port int) error {
		tr.waitReboots++
		return errors.New("wifi reconnect pending")
	}
	tr.app.hooks.verifyPost = func(ctx context.Context, runner transport.Runner) (*stage2.PostInstallReport, error) {
		tr.post++
		if tr.post < 3 {
			return &stage2.PostInstallReport{
				AllHealthy: false,
				Errors:     []string{"/overlay ist nicht gemountet"},
			}, nil
		}
		return &stage2.PostInstallReport{
			AllHealthy:            true,
			OpenWrtRelease:        "24.10.8",
			MultiCoreTuningActive: false,
		}, nil
	}

	if err := tr.app.execute(context.Background()); err != nil {
		t.Fatalf("expected retries and settle to succeed, got: %v\nstdout=%s\nstderr=%s", err, tr.stdout.String(), tr.stderr.String())
	}
	if tr.waitInitramfs != 3 || tr.inspect != 2 || tr.waitReboots != 1 || tr.waitSSHCalls != 1 || tr.post != 3 || tr.installIRQ != 1 {
		t.Fatalf("unexpected retry counts: waitInit=%d inspect=%d waitReboot=%d waitSSH=%d post=%d irq=%d",
			tr.waitInitramfs, tr.inspect, tr.waitReboots, tr.waitSSHCalls, tr.post, tr.installIRQ)
	}
}

func TestWizardResumeFromStage2AndPostInstall(t *testing.T) {
	// 1. Resume directly at Stage 2 (skips stock chkSvr, backup, and Stage 1)
	trStage2 := newWizardTestRunWithOpts(t, wizardOptions{
		fromStep:       "stage2",
		sysupgradePath: "custom-sysupgrade.bin",
	}, "ja\nnein\n")
	if err := trStage2.app.execute(context.Background()); err != nil {
		t.Fatalf("resume from stage2 failed: %v", err)
	}
	if trStage2.stock.probeCalls != 0 || trStage2.backupRuns != 0 || len(trStage2.stage1Mode) != 0 || trStage2.inspect != 1 || trStage2.flash != 1 || trStage2.post != 1 {
		t.Fatalf("stage2 resume ran wrong steps: probes=%d backups=%d stage1=%v inspect=%d flash=%d post=%d",
			trStage2.stock.probeCalls, trStage2.backupRuns, trStage2.stage1Mode, trStage2.inspect, trStage2.flash, trStage2.post)
	}

	// 2. Resume directly at Post-Install (skips Steps 1..4)
	trPost := newWizardTestRunWithOpts(t, wizardOptions{
		fromStep: "postinstall",
	}, "ja\n")
	if err := trPost.app.execute(context.Background()); err != nil {
		t.Fatalf("resume from postinstall failed: %v", err)
	}
	if trPost.stock.probeCalls != 0 || trPost.inspect != 0 || trPost.flash != 0 || trPost.post != 1 || trPost.installWatch != 1 {
		t.Fatalf("postinstall resume ran wrong steps: probes=%d inspect=%d flash=%d post=%d watch=%d",
			trPost.stock.probeCalls, trPost.inspect, trPost.flash, trPost.post, trPost.installWatch)
	}
}

func TestWizardFromStage1StillRequiresVerifiedBackup(t *testing.T) {
	input := strings.Join([]string{
		"",            // backup choice: default 2 (verify existing backup)
		"/tmp/my-bak", // existing backup path
		"",            // router IP
		"",            // local IP
		"nein",        // abort before Stage 1 write
		"",
	}, "\n")
	tr := newWizardTestRunWithOpts(t, wizardOptions{
		fromStep:       "stage1",
		initramfsPath:  "initramfs.itb",
		sysupgradePath: "sysupgrade.bin",
	}, input)
	err := tr.app.execute(context.Background())
	if err == nil || !strings.Contains(err.Error(), "vor jedem Schreibzugriff") {
		t.Fatalf("expected safe abort before Stage 1 write, got: %v", err)
	}
	if tr.verifyBackups != 1 || tr.backupDirUsed != "/tmp/my-bak" {
		t.Fatalf("expected --from stage1 to enforce backup verification, got count=%d dir=%q", tr.verifyBackups, tr.backupDirUsed)
	}
}

func TestWizardReadWifiConfigRepromptsOnInvalidInput(t *testing.T) {
	input := strings.Join([]string{
		"MF289F-OpenWrt", // hostname
		"INVALID",        // invalid country -> triggers reprompt
		"MF289F-2G",
		"MF289F-5G",
		"MF289F-OpenWrt", // valid retry
		"de",             // normalized to DE
		"MF289F-2G",
		"MF289F-5G",
		"short",                 // invalid WPA2 key -> triggers reprompt
		"StrongPassphrase2026!", // valid WPA2 key
		"",
	}, "\n")
	tr := newWizardTestRun(t, input, true)
	cfg, err := tr.app.readWifiConfig()
	if err != nil {
		t.Fatalf("readWifiConfig failed: %v", err)
	}
	if cfg.Country != "DE" || cfg.WPA2Key != "StrongPassphrase2026!" {
		t.Fatalf("unexpected wifi config: %+v", cfg)
	}
}

func TestWizardEnglishLanguageFlow(t *testing.T) {
	input := strings.Join([]string{
		"",    // router IP
		"",    // local IP
		"yes", // Stage 1 write
		"yes", // Stage 1 reboot
		"",    // Enter after reboot
		"yes", // Stage 2 flash
		"no",  // Skip Watchcat
		"",
	}, "\n")
	tr := newWizardTestRunWithOpts(t, wizardOptions{
		fromStep:       "images",
		lang:           "en",
		initramfsPath:  "initramfs.itb",
		sysupgradePath: "sysupgrade.bin",
		backupDir:      "existing-backup",
	}, input)
	if err := tr.app.execute(context.Background()); err != nil {
		t.Fatalf("English wizard failed: %v\nstdout=%s\nstderr=%s", err, tr.stdout.String(), tr.stderr.String())
	}
	out := tr.stdout.String()
	if !strings.Contains(out, "ZTE MF289F Ver.A(T2) guided CLI mode") ||
		!strings.Contains(out, "Write only ubi0_0 now? [yes/No]") ||
		!strings.Contains(out, "Done. Open https://192.168.1.1 and set a root password first.") {
		t.Fatalf("expected English prompts and summary, got:\n%s", out)
	}
}

func TestWizardPermanentOpenWrtExplainsBlockedInstall(t *testing.T) {
	tr := newWizardTestRunWithOpts(t, wizardOptions{fromStep: "stage2", sysupgradePath: "custom.bin"}, "nein\n")
	tr.app.hooks.inspectStage2 = func(context.Context, transport.Runner) (*stage2.InitramfsInspectReport, error) {
		return &stage2.InitramfsInspectReport{HasOverlay: true}, nil
	}
	if err := tr.app.execute(t.Context()); err == nil || !strings.Contains(err.Error(), "Permanentes OpenWrt") || tr.flash != 0 {
		t.Fatalf("unexpected result: %v, flashes=%d", err, tr.flash)
	}
}

func TestWizardStage1RollbackGuidance(t *testing.T) {
	// 1. Exit 31: verified automatic rollback (EN)
	trOK := newWizardTestRunWithOpts(t, wizardOptions{
		fromStep:       "stage1",
		lang:           "en",
		initramfsPath:  "initramfs.itb",
		sysupgradePath: "sysupgrade.bin",
		backupDir:      "existing-backup",
	}, "\n\nyes\n")
	trOK.app.hooks.runStage1 = func(ctx context.Context, runner transport.Runner, localIP, routerIP, mode, initramfsPath, expectedMD5 string) (*stage1.Result, error) {
		if mode == stage1.ModePreflight {
			return &stage1.Result{Mode: mode, ExitCode: 0, Status: stage1.StatusPreflightOK, Summary: "ok"}, nil
		}
		return &stage1.Result{
			Mode:           mode,
			ExitCode:       31,
			Status:         stage1.StatusRollbackVerifiedOK,
			StockBackupMD5: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Summary:        stage1.ExitCodeExplanation(31),
		}, nil
	}
	if err := trOK.app.execute(context.Background()); err == nil {
		t.Fatal("expected wizard to stop after Stage 1 rollback")
	}
	if errOut := trOK.stderr.String(); !strings.Contains(errOut, "Automatic rollback succeeded") ||
		!strings.Contains(errOut, "exit 35") || !strings.Contains(errOut, "Do not delete") ||
		!strings.Contains(errOut, "ubinfo -a; dmesg | tail -n 40") ||
		!strings.Contains(errOut, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa") {
		t.Fatalf("expected actionable rollback guidance on stderr, got:\n%s", errOut)
	}

	// 2. Exit 32: critical rollback failure (DE)
	trFail := newWizardTestRunWithOpts(t, wizardOptions{
		fromStep:       "stage1",
		lang:           "de",
		initramfsPath:  "initramfs.itb",
		sysupgradePath: "sysupgrade.bin",
		backupDir:      "existing-backup",
	}, "\n\nyes\n")
	trFail.app.hooks.runStage1 = func(ctx context.Context, runner transport.Runner, localIP, routerIP, mode, initramfsPath, expectedMD5 string) (*stage1.Result, error) {
		if mode == stage1.ModePreflight {
			return &stage1.Result{Mode: mode, ExitCode: 0, Status: stage1.StatusPreflightOK, Summary: "ok"}, nil
		}
		return &stage1.Result{
			Mode:               mode,
			ExitCode:           32,
			Status:             stage1.StatusCriticalRollbackFailed,
			DoNotReboot:        true,
			StockBackupMD5:     "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			OriginalKernelLEBs: 34,
			Summary:            stage1.ExitCodeExplanation(32),
		}, nil
	}
	if err := trFail.app.execute(context.Background()); err == nil || !strings.Contains(err.Error(), "KRITISCH") {
		t.Fatalf("expected critical error on Exit 32, got: %v", err)
	}
	if errOut := trFail.stderr.String(); !strings.Contains(errOut, "ROUTER NICHT NEU STARTEN") ||
		!strings.Contains(errOut, "./zte2wrt root 'ubirsvol /dev/ubi0 -N kernel -S 34 && ubiupdatevol /dev/ubi0_0 /tmp/stock_kernel_backup.bin") ||
		!strings.Contains(errOut, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb") {
		t.Fatalf("expected critical manual restore guidance on stderr, got:\n%s", errOut)
	}
}

func TestWizardAllowsNonzeroBadPEBsAfterWarning(t *testing.T) {
	input := strings.Join([]string{
		"",    // router IP
		"",    // local IP
		"yes", // Stage 1 write despite warning
		"yes", // Stage 1 reboot
		"",    // Enter after reboot
		"yes", // Stage 2 flash despite warning
		"no",  // Skip Watchcat
		"",
	}, "\n")
	tr := newWizardTestRunWithOpts(t, wizardOptions{
		fromStep:       "stage1",
		lang:           "en",
		initramfsPath:  "initramfs.itb",
		sysupgradePath: "sysupgrade.bin",
		backupDir:      "existing-backup",
	}, input)
	tr.app.hooks.runStage1 = func(ctx context.Context, runner transport.Runner, localIP, routerIP, mode, initramfsPath, expectedMD5 string) (*stage1.Result, error) {
		if mode == stage1.ModePreflight {
			return &stage1.Result{
				Mode:     mode,
				ExitCode: 0,
				Status:   stage1.StatusPreflightOK,
				BadPEBs:  2,
				Warnings: []string{"ubi0 reports bad_peb_count=2 on mtd17"},
				Summary:  "ok with warning",
			}, nil
		}
		return &stage1.Result{
			Mode:     mode,
			ExitCode: 0,
			Status:   stage1.StatusStage1VerifiedOK,
			BadPEBs:  2,
			Warnings: []string{"ubi0 reports bad_peb_count=2 on mtd17"},
			Summary:  "ok",
		}, nil
	}
	tr.app.hooks.inspectStage2 = func(ctx context.Context, runner transport.Runner) (*stage2.InitramfsInspectReport, error) {
		return &stage2.InitramfsInspectReport{
			OpenWrtRelease: "25.12.6",
			IsInitramfs:    true,
			MTDValid:       true,
			UBI0OnMTD17:    true,
			BadPEBs:        2,
			DeviceID:       "mf289f", ReadyForStage2: true,
			Warnings: []string{"ubi0 reports bad_peb_count=2 on mtd17"},
		}, nil
	}
	if err := tr.app.execute(context.Background()); err != nil {
		t.Fatalf("wizard failed on nonzero bad PEBs: %v\nstdout=%s\nstderr=%s", err, tr.stdout.String(), tr.stderr.String())
	}
	out := tr.stdout.String()
	errOut := tr.stderr.String()
	if !strings.Contains(errOut, "[stage1] WARNING: ubi0 reports bad_peb_count=2 on mtd17") ||
		!strings.Contains(errOut, "[stage2] WARNING: ubi0 reports bad_peb_count=2 on mtd17") ||
		!strings.Contains(out, "Continue despite warning(s) and write only ubi0_0 now?") ||
		!strings.Contains(out, "Continue despite warning(s) and install permanent OpenWrt now?") {
		t.Fatalf("expected bad_peb_count warnings on stderr and explicit continuation prompts on stdout\nstdout:\n%s\nstderr:\n%s", out, errOut)
	}
}

func TestWizardLocalOfficialInitramfsUsesEthernetGuidance(t *testing.T) {
	input := strings.Join([]string{
		"2", // local image
		"openwrt-25.12.6-ipq40xx-generic-zte_mf289f-initramfs-zImage.itb",
		"",     // backup: create automatically
		"",     // router IP: default
		"",     // local IP: auto
		"ja",   // Stage 1 write
		"ja",   // Stage 1 reboot
		"",     // Enter after reboot
		"ja",   // Stage 2 flash
		"nein", // Watchcat optional
		"",
	}, "\n")
	tr := newWizardTestRun(t, input, false)
	if err := tr.app.execute(context.Background()); err != nil {
		t.Fatalf("wizard failed: %v\nstdout=%s\nstderr=%s", err, tr.stdout.String(), tr.stderr.String())
	}
	if tr.app.usedBuildrootWiFi {
		t.Fatal("expected official local initramfs filename not to set usedBuildrootWiFi")
	}
	out := tr.stdout.String()
	if !strings.Contains(out, "per Ethernet-Kabel direkt mit dem LAN-Port") || strings.Contains(out, "temporären Setup-WLAN") {
		t.Fatalf("expected Ethernet LAN handoff instructions for non-Wi-Fi local initramfs, got:\n%s", out)
	}
}

func TestWizardUntestedFirmwarePromptsAndAllowsContinueOrAbort(t *testing.T) {
	abortInput := strings.Join([]string{
		"",   // router IP
		"",   // local IP
		"no", // decline untested firmware
		"",
	}, "\n")
	trAbort := newWizardTestRunWithOpts(t, wizardOptions{
		fromStep:       "stage1",
		lang:           "en",
		initramfsPath:  "initramfs.itb",
		sysupgradePath: "sysupgrade.bin",
		backupDir:      "existing-backup",
	}, abortInput)
	trAbort.stock.firmware = "CR_VDFITMF289F1V1.0.0B10"
	if err := trAbort.app.execute(context.Background()); err == nil || !strings.Contains(err.Error(), "Aborted due to untested stock firmware") {
		t.Fatalf("expected abort on declined untested firmware, got %v", err)
	}
	if len(trAbort.stage1Mode) != 0 {
		t.Fatalf("stage1 must not run when untested firmware is declined: %v", trAbort.stage1Mode)
	}

	contInput := strings.Join([]string{
		"",    // backup: create automatically
		"",    // router IP
		"",    // local IP
		"yes", // confirm untested firmware once
		"yes", // Stage 1 write
		"yes", // Stage 1 reboot
		"",    // Enter after reboot
		"yes", // Stage 2 flash
		"no",  // Watchcat optional
		"",
	}, "\n")
	trCont := newWizardTestRunWithOpts(t, wizardOptions{
		fromStep:       "backup",
		lang:           "en",
		initramfsPath:  "initramfs.itb",
		sysupgradePath: "sysupgrade.bin",
	}, contInput)
	trCont.stock.firmware = "CR_VDFITMF289F1V1.0.0B10"
	if err := trCont.app.execute(context.Background()); err != nil {
		t.Fatalf("expected wizard to continue after user confirmed untested firmware: %v\nstdout=%s\nstderr=%s", err, trCont.stdout.String(), trCont.stderr.String())
	}
	if !strings.Contains(trCont.stderr.String(), "WARNING: untested stock firmware") {
		t.Fatalf("expected untested firmware warning on stderr, got:\n%s", trCont.stderr.String())
	}
	if strings.Count(trCont.stdout.String(), "Continue anyway and attempt on this untested firmware?") != 1 {
		t.Fatalf("expected untested firmware prompt exactly once, got:\n%s", trCont.stdout.String())
	}
}

func TestWizardEmitsSupportReportOnBackupPartitionMismatch(t *testing.T) {
	input := strings.Join([]string{
		"",    // backup: create automatically
		"",    // router IP
		"",    // local IP
		"yes", // confirm untested firmware
		"",
	}, "\n")
	tr := newWizardTestRunWithOpts(t, wizardOptions{
		fromStep:       "backup",
		lang:           "en",
		initramfsPath:  "initramfs.itb",
		sysupgradePath: "sysupgrade.bin",
	}, input)
	tr.stock.firmware = "CR_VDFITMF289F1V1.0.0B10"
	tr.stock.runOut = strings.Join([]string{
		"===MF289F_SEC:UNAME===",
		"Linux MF289F 3.14.77 armv7l",
		"===MF289F_SEC:PROC_MTD===",
		"dev:    size   erasesize  name",
		`mtd9: 02000000 00020000 "rootfs"`,
		"===MF289F_SEC:KERNEL_MAGIC===",
		"ubi0_0 (kernel): d00dfeed",
		"===MF289F_SEC:END===",
	}, "\n")
	tr.app.hooks.runBackup = func(ctx context.Context, runner transport.Runner, localIP, routerIP, dir string) (*backup.Manifest, error) {
		return nil, errors.New(`ABORT: mtd9 is "rootfs" (looks like ZTE MF286D, NOT MF289F where mtd9 is 0:ART!)`)
	}

	err := tr.app.execute(context.Background())
	if err == nil || !strings.Contains(err.Error(), "mtd9") {
		t.Fatalf("expected backup partition mismatch error, got %v", err)
	}
	if len(tr.stage1Mode) != 0 {
		t.Fatalf("stage1 must never run after backup mismatch: %v", tr.stage1Mode)
	}
	out := tr.stdout.String()
	for _, want := range []string{
		"### Device Support Report",
		"CR_VDFITMF289F1V1.0.0B10 (untested)",
		`mtd9: 02000000 00020000 "rootfs"`,
		"https://github.com/synistr/zte-openwrt-flasher/issues/new",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in wizard stdout:\n%s", want, out)
		}
	}
	savedPath := filepath.Join(tr.app.opts.workDir, "device-support-report.md")
	if _, statErr := os.Stat(savedPath); statErr != nil {
		t.Fatalf("expected saved support report at %s: %v", savedPath, statErr)
	}
}

func TestWizardResumeCommands(t *testing.T) {
	for _, lang := range []string{"en", "de"} {
		for _, model := range []string{"mf286d", "mf289f"} {
			t.Run(lang+"/"+model, func(t *testing.T) {
				const path = "Sam's router/$image file.bin"
				tr := newWizardTestRunWithOpts(t, wizardOptions{
					deviceID: model, lang: lang, sshPassword: "secret",
				}, "yes\nno\n\nno\n")
				tr.stock.firmware = stockroot.SupportedFirmware
				if model == "mf286d" {
					tr.stock.firmware = stockroot.SupportedMF286DFirmware
				}
				sys := &fit.SysupgradeReport{Path: path, DeviceID: model}
				cmd := tr.app.stage2ResumeCommand(path)
				if strings.Contains(cmd, "secret") {
					t.Fatal("resume text included password")
				}
				if runtime.GOOS == "windows" {
					if !strings.HasSuffix(cmd, "--device "+model+" --from stage2 --sysupgrade 'Sam''s router/$image file.bin'") {
						t.Fatalf("incorrect PowerShell command %q", cmd)
					}
				} else {
					// Let the shell parse only the generated words, without running the installer.
					out, err := exec.Command("sh", "-c", "printf '%s\\n' "+cmd).Output()
					want := []string{"zte2wrt", "wizard", "--device", model, "--from", "stage2", "--sysupgrade", path}
					if err != nil || string(out) != strings.Join(want, "\n")+"\n" {
						t.Fatalf("resume arguments %q, err=%v", out, err)
					}
				}
				tr.app.stockClient = tr.stock
				if err := tr.app.runStage1(context.Background(), &fit.InitramfsReport{DeviceID: model}, sys); err != nil {
					t.Fatal(err)
				}
				if model == "mf286d" {
					if !strings.Contains(tr.stderr.String(), stockroot.MF286DModemWikiURL) {
						t.Fatalf("expected MF286D Nordic B14 modem note in stderr: %s", tr.stderr)
					}
				} else if strings.Contains(tr.stderr.String(), stockroot.MF286DModemWikiURL) {
					t.Fatalf("unexpected MF286D modem note for MF289F: %s", tr.stderr)
				}
				tr.app.hooks.waitInitramfs = func(context.Context, string, int) error { return errors.New("offline") }
				if err := tr.app.runStage2(context.Background(), sys, true); err == nil {
					t.Fatal("expected wait failure")
				}
				if strings.Count(tr.stdout.String(), cmd) != 2 {
					t.Fatalf("handoff and retry must agree: %s", tr.stdout)
				}
			})
		}
	}
}

func TestWizardStage2RejectsMismatchedBoardBeforeConfirmation(t *testing.T) {
	tr := newWizardTestRun(t, "yes\n", true)
	err := tr.app.runStage2(context.Background(), &fit.SysupgradeReport{DeviceID: "mf286d"}, false)
	if err == nil || !strings.Contains(err.Error(), "mf289f") || tr.flash != 0 {
		t.Fatalf("err=%v flashes=%d", err, tr.flash)
	}
}

func TestWizardFinishWaitsForFirstBootDefaultsToSettle(t *testing.T) {
	tr := newWizardTestRun(t, "no\n", false)
	tr.app.hooks.verifyPost = func(ctx context.Context, runner transport.Runner) (*stage2.PostInstallReport, error) {
		tr.post++
		if tr.post < 3 {
			return &stage2.PostInstallReport{
				AllHealthy:            true,
				FirstBootPending:      true,
				OpenWrtRelease:        "25.12.6",
				MultiCoreTuningActive: false,
			}, nil
		}
		return &stage2.PostInstallReport{
			AllHealthy:            true,
			FirstBootPending:      false,
			OpenWrtRelease:        "25.12.6",
			MultiCoreTuningActive: true,
		}, nil
	}
	if err := tr.app.finish(context.Background(), true); err != nil {
		t.Fatalf("finish failed while waiting for uci-defaults: %v", err)
	}
	if tr.post != 3 {
		t.Fatalf("expected finish to poll 3 times until FirstBootPending cleared, got %d", tr.post)
	}
	if tr.installIRQ != 0 {
		t.Fatalf("should not prompt to install IRQ tuning once settled report shows MultiCoreTuningActive=true")
	}
}

func TestWizardRejectsWrongReleaseAndPendingSetup(t *testing.T) {
	for _, pending := range []bool{false, true} {
		t.Run(fmt.Sprintf("pending=%t", pending), func(t *testing.T) {
			tr := newWizardTestRun(t, "n\n", true)
			tr.app.lastInstall = &stage2.SysupgradeRunResult{FlashInitiated: true, OpenWrtRelease: "25.12.6"}
			tr.app.hooks.verifyPost = func(context.Context, transport.Runner) (*stage2.PostInstallReport, error) {
				tr.post++
				rep := &stage2.PostInstallReport{AllHealthy: true, OpenWrtRelease: "24.10.8"}
				if pending {
					rep.OpenWrtRelease = "25.12.6"
					rep.FirstBootPending = true
				}
				return rep, nil
			}
			if err := tr.app.finish(t.Context(), true); err == nil || tr.installIRQ != 0 || tr.post != 7 {
				t.Fatalf("post=%d tuning=%d err=%v", tr.post, tr.installIRQ, err)
			}
		})
	}
}

func TestWizardUnconfirmedInstallKeepsTarget(t *testing.T) {
	tr := newWizardTestRunWithOpts(t, wizardOptions{
		fromStep: "stage2", sysupgradePath: "custom-sysupgrade.bin",
	}, "ja\nnein\n")
	tr.app.hooks.executeStage2 = func(context.Context, stage2.SSHExecutor, *fit.SysupgradeReport) (*stage2.SysupgradeRunResult, error) {
		tr.flash++
		return &stage2.SysupgradeRunResult{FlashUnconfirmed: true, OpenWrtRelease: "24.10.8"}, errors.New("unconfirmed exit 143")
	}
	err := tr.app.execute(t.Context())
	if err == nil || !strings.Contains(err.Error(), "differs from selected image") || tr.flash != 1 || tr.waitReboots != 1 || tr.installWatch != 0 || tr.installIRQ != 0 {
		t.Fatalf("flash=%d wait=%d post=%d err=%v", tr.flash, tr.waitReboots, tr.post, err)
	}
}

func TestReadOnlyCheckDeadline(t *testing.T) {
	for _, timeout := range []time.Duration{time.Second, 30 * time.Minute} {
		opts := stockCLIFlags{timeout: timeout}
		fake := &wizardFakeStock{}
		start := time.Now()
		if _, err := opts.checkRouter(t.Context(), fake); err != nil {
			t.Fatal(err)
		}
		limit := min(timeout, 45*time.Second)
		if fake.probeDeadline.Before(start.Add(limit)) || fake.probeDeadline.After(time.Now().Add(limit)) {
			t.Fatalf("unexpected probe deadline %v for timeout %v", fake.probeDeadline, timeout)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := opts.checkRouter(ctx, fake); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation, got %v", err)
		}
	}
}

func TestWizardStopsWhenPermanentImageChangesBeforeStage1(t *testing.T) {
	tr := newWizardTestRun(t, "\n\nja\n", true)
	tr.app.hooks.checkSelectedSysupgrade = func(*fit.SysupgradeReport) error { return errors.New("sysupgrade changed") }
	err := tr.app.execute(t.Context())
	if err == nil || !strings.Contains(err.Error(), "sysupgrade changed") || strings.Join(tr.stage1Mode, ",") != "preflight" || tr.reboots != 0 || tr.flash != 0 {
		t.Fatalf("unexpected stage 1 actions %v, error %v", tr.stage1Mode, err)
	}
}

func TestWizardOffersTheSuccessReportOnlyForItsOwnVerifiedInstall(t *testing.T) {
	run := func(t *testing.T, answers string, probe *stockroot.ProbeReport, reportURL string) (*wizardTestRun, []report.Success) {
		t.Helper()
		tr := newWizardTestRunWithOpts(t, wizardOptions{lang: "en", reportURL: reportURL}, answers)
		tr.app.lastProbe = probe
		tr.app.lastInstall = &stage2.SysupgradeRunResult{DeviceID: device.MF286D, OpenWrtRelease: "25.12.6", FlashInitiated: true}
		tr.app.hooks.verifyPost = func(context.Context, transport.Runner) (*stage2.PostInstallReport, error) {
			return &stage2.PostInstallReport{DeviceID: device.MF286D, OpenWrtRelease: "25.12.6", AllHealthy: true, IsPermanent: true}, nil
		}
		var sent []report.Success
		tr.app.hooks.sendReport = func(_ context.Context, url string, p any) *report.Result {
			if url != reportURL {
				t.Errorf("sent to %q", url)
			}
			sent = append(sent, p.(report.Success))
			return &report.Result{IssueURL: "https://github.com/x/y/issues/9#c1"}
		}
		if err := tr.app.finish(t.Context(), false); err != nil {
			t.Fatal(err)
		}
		return tr, sent
	}
	probe := &stockroot.ProbeReport{Firmware: "BD_MF286DV1.0.0B21"}

	// Watchcat: no; report: default yes.
	tr, sent := run(t, "no\n\n", probe, "https://relay.example/report")
	want := report.Success{Kind: "works", ToolVersion: webui.AppVersion, DeviceID: device.MF286D, Model: "ZTE MF286D", Firmware: "BD_MF286DV1.0.0B21", OpenWrtRelease: "25.12.6"}
	if len(sent) != 1 || sent[0] != want || !strings.Contains(tr.stdout.String(), "issues/9") {
		t.Fatalf("sent %+v\n%s", sent, tr.stdout.String())
	}
	if _, sent = run(t, "no\nno\n", probe, "https://relay.example/report"); len(sent) != 0 {
		t.Fatalf("sent after no: %+v", sent)
	}
	if _, sent = run(t, "no\n\n", nil, "https://relay.example/report"); len(sent) != 0 {
		t.Fatalf("sent without a stock probe: %+v", sent)
	}
	if tr, sent = run(t, "no\n\n", probe, ""); len(sent) != 0 || strings.Contains(tr.stdout.String(), "Send success report") {
		t.Fatalf("asked or sent with reports off: %+v", sent)
	}
}

func TestWizardOffersTheSeenReportOnceForNewFirmware(t *testing.T) {
	parts := []backup.MTDPartition{{MTD: "mtd0", Name: "0:SBL1", Size: 262144, EraseSize: 65536}}
	setup := func(t *testing.T, firmware, input, reportURL string) (*wizardTestRun, *[]report.Seen) {
		tr := newWizardTestRunWithOpts(t, wizardOptions{lang: "en", reportURL: reportURL}, input)
		tr.stock.firmware = firmware
		tr.app.hooks.readLayout = func(context.Context, transport.Runner) *backup.RouterLayout {
			return &backup.RouterLayout{Checked: true, Match: true, DeviceID: device.MF289F, Partitions: parts}
		}
		sent := &[]report.Seen{}
		tr.app.hooks.sendReport = func(_ context.Context, _ string, p any) *report.Result {
			*sent = append(*sent, p.(report.Seen))
			return &report.Result{IssueURL: "https://github.com/x/y/issues/8#c1"}
		}
		return tr, sent
	}
	const untested = "CR_VDFITMF289F1V1.0.0B10"

	// Router IP, local IP, send: Enter (yes), untested firmware: yes.
	tr, sent := setup(t, untested, "\n\n\nyes\n", "https://relay.example/report")
	for i := 0; i < 2; i++ {
		if err := tr.app.probeStock(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	out := tr.stdout.String()
	if len(*sent) != 1 || (*sent)[0].Verdict != report.VerdictUntested || (*sent)[0].Firmware != untested || !strings.Contains(out, "Sent: https://github.com/x/y/issues/8") ||
		strings.Count(out, "Send firmware name and partition table?") != 1 {
		t.Fatalf("sent %+v\n%s", *sent, out)
	}
	if tr, sent = setup(t, untested, "\n\nno\nyes\n", "https://relay.example/report"); tr.app.probeStock(t.Context()) != nil || len(*sent) != 0 {
		t.Fatalf("sent after no: %+v", *sent)
	}
	tr, sent = setup(t, "CR_VDFDEMF289FV1.0.0B08", "\n\n", "https://relay.example/report")
	if err := tr.app.probeStock(t.Context()); err != nil || len(*sent) != 0 || strings.Contains(tr.stdout.String(), "partition table") {
		t.Fatalf("asked about a tested router: %v %+v\n%s", err, *sent, tr.stdout.String())
	}
	if tr, sent = setup(t, untested, "\n\nyes\n", ""); tr.app.probeStock(t.Context()) != nil || len(*sent) != 0 {
		t.Fatalf("sent with reports off: %+v", *sent)
	}
}

// wizardNoAccessStock fails the root check but answers the normal web API.
type wizardNoAccessStock struct {
	wizardFakeStock
	webFW string
}

func (f *wizardNoAccessStock) Probe(context.Context) (*stockroot.ProbeReport, error) {
	return nil, errors.New("dial tcp 192.168.0.1:3535: connect: connection refused")
}
func (f *wizardNoAccessStock) ReadWebFirmware(context.Context) (string, error) {
	if f.webFW == "" {
		return "", errors.New("no answer")
	}
	return f.webFW, nil
}

func TestWizardOffersTheNoAccessReportOnceWhenTheCheckFails(t *testing.T) {
	run := func(t *testing.T, webFW, input string) (*wizardTestRun, []report.Seen) {
		tr := newWizardTestRunWithOpts(t, wizardOptions{lang: "en", reportURL: "https://relay.example/report"}, input)
		stock := &wizardNoAccessStock{webFW: webFW}
		tr.app.stockFactory = func(stockroot.Config) stockroot.Executor { return stock }
		var sent []report.Seen
		tr.app.hooks.sendReport = func(_ context.Context, _ string, p any) *report.Result {
			sent = append(sent, p.(report.Seen))
			return &report.Result{IssueURL: "https://github.com/x/y/issues/9#c1"}
		}
		for i := 0; i < 2; i++ {
			if err := tr.app.probeStock(t.Context()); err == nil {
				t.Fatal("probe succeeded")
			}
		}
		return tr, sent
	}
	// Router IP, local IP, send: Enter.
	tr, sent := run(t, "BD_MF287PROV1.0.0B04", "\n\n\n")
	out := tr.stdout.String()
	if len(sent) != 1 || sent[0].Verdict != report.VerdictNoAccess || sent[0].Reason != report.ReasonUnreachable || sent[0].Firmware != "BD_MF287PROV1.0.0B04" ||
		strings.Count(out, "Send firmware name and error?") != 1 || !strings.Contains(out, "Sent: https://github.com/x/y/issues/9") {
		t.Fatalf("sent %+v\n%s", sent, out)
	}
	if tr, sent = run(t, "", "\n\n"); len(sent) != 0 || strings.Contains(tr.stdout.String(), "Send firmware name") {
		t.Fatalf("asked without a firmware name: %+v", sent)
	}
}
