package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/backup"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/device"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/fit"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/images"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/report"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stage1"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stage2"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stockroot"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/support"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/transport"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/webui"
	"golang.org/x/term"
)

type wizardOptions struct {
	deviceID       string
	workDir        string
	fromStep       string
	lang           string
	initramfsPath  string
	sysupgradePath string
	backupDir      string
	stock          *stockCLIFlags
	sshHost        string
	sshPort        int
	sshUser        string
	sshPassword    string
	reportURL      string // success-report relay; empty turns reports off
}

type wizardHooks struct {
	verifyInitramfs         func(string) (*fit.InitramfsReport, error)
	verifySysupgrade        func(string) (*fit.SysupgradeReport, error)
	checkSelectedSysupgrade func(*fit.SysupgradeReport) error
	verifyBackup            func(string) (*backup.Manifest, error)
	runBackup               func(context.Context, transport.Runner, string, string, string) (*backup.Manifest, error)
	runStage1               func(context.Context, transport.Runner, string, string, string, string, string) (*stage1.Result, error)
	triggerReboot           func(context.Context, transport.Runner) error
	waitInitramfs           func(context.Context, string, int) error
	inspectStage2           func(context.Context, transport.Runner) (*stage2.InitramfsInspectReport, error)
	executeStage2           func(context.Context, stage2.SSHExecutor, *fit.SysupgradeReport) (*stage2.SysupgradeRunResult, error)
	waitReboot              func(context.Context, string, int) error
	waitSSH                 func(context.Context, string, int) error
	verifyPost              func(context.Context, transport.Runner) (*stage2.PostInstallReport, error)
	installIRQ              func(context.Context, stage2.SSHExecutor) error
	installWatchcat         func(context.Context, stage2.SSHExecutor) error
	collectSupport          func(context.Context, transport.Runner, support.CollectOptions) (*support.Report, error)
	sendReport              func(context.Context, string, any) *report.Result
	readLayout              func(context.Context, transport.Runner) *backup.RouterLayout
	sleep                   func(context.Context, time.Duration) error
}

type wizardApp struct {
	opts                      wizardOptions
	lang                      string
	stdin                     io.Reader
	reader                    *bufio.Reader
	stdout                    io.Writer
	stderr                    io.Writer
	images                    *images.Client
	stockFactory              func(stockroot.Config) stockroot.Executor
	sshFactory                func(transport.SSHConfig) stage2.SSHExecutor
	hooks                     wizardHooks
	stockClient               stockroot.Executor
	sshClient                 stage2.SSHExecutor
	lastProbe                 *stockroot.ProbeReport
	lastInstall               *stage2.SysupgradeRunResult
	usedBuildrootWiFi         bool
	untestedFirmwareConfirmed bool
	seenAsked                 bool
}

func parseWizardStartStep(raw string) (int, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "1", "images":
		return 1, nil
	case "2", "backup":
		return 2, nil
	case "3", "stage1":
		return 3, nil
	case "4", "stage2":
		return 4, nil
	case "5", "postinstall", "post-install", "finish":
		return 5, nil
	default:
		return 0, fmt.Errorf("invalid --from value %q (allowed: 1|images, 2|backup, 3|stage1, 4|stage2, 5|postinstall)", raw)
	}
}

func newWizardApp(opts wizardOptions, stdin io.Reader, stdout, stderr io.Writer) *wizardApp {
	if opts.deviceID == "" {
		opts.deviceID = device.MF289F
	}
	lang, err := parseCLILang(opts.lang)
	if err != nil {
		lang = detectSystemLang()
	}
	w := &wizardApp{
		opts:   opts,
		lang:   lang,
		stdin:  stdin,
		reader: bufio.NewReader(stdin),
		stdout: stdout,
		stderr: stderr,
		images: images.NewClient(),
		stockFactory: func(cfg stockroot.Config) stockroot.Executor {
			return stockroot.NewClient(cfg)
		},
		sshFactory: func(cfg transport.SSHConfig) stage2.SSHExecutor {
			return transport.NewSSHRunner(cfg)
		},
	}
	w.hooks = wizardHooks{
		verifyInitramfs: func(path string) (*fit.InitramfsReport, error) {
			return fit.VerifyInitramfs(path, false)
		},
		verifySysupgrade:        fit.VerifySysupgrade,
		checkSelectedSysupgrade: images.CheckSelectedSysupgrade,
		verifyBackup: func(dir string) (*backup.Manifest, error) {
			return backup.VerifyExistingBackupDirForProfile(dir, w.opts.deviceID)
		},
		runBackup: func(ctx context.Context, runner transport.Runner, localIP, routerIP, dir string) (*backup.Manifest, error) {
			return backup.RunRelayBackup(ctx, runner, localIP, routerIP, dir,
				func(p backup.Progress) { w.log("backup", p.Message) },
				func(line string) { w.log("backup", line) },
			)
		},
		runStage1: func(ctx context.Context, runner transport.Runner, localIP, routerIP, mode, imagePath, imageMD5 string) (*stage1.Result, error) {
			return stage1.RunRelay(ctx, runner, localIP, routerIP, mode, imagePath, imageMD5, func(line string) {
				w.log("stage1", line)
			})
		},
		triggerReboot: stage1.TriggerReboot,
		waitInitramfs: func(ctx context.Context, host string, port int) error {
			waitCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
			defer cancel()
			return transport.WaitForTCP(waitCtx, host, port, 2*time.Second)
		},
		inspectStage2: func(ctx context.Context, runner transport.Runner) (*stage2.InitramfsInspectReport, error) {
			return stage2.InspectInitramfs(ctx, runner, func(msg string) { w.log("stage2", msg) })
		},
		executeStage2: func(ctx context.Context, exec stage2.SSHExecutor, image *fit.SysupgradeReport) (*stage2.SysupgradeRunResult, error) {
			return stage2.ExecuteSelectedSysupgrade(ctx, exec, image,
				func(sent, total int64) { w.progress("Upload sysupgrade", sent, total) },
				func(msg string) { w.log("stage2", msg) },
			)
		},
		waitReboot: func(ctx context.Context, host string, port int) error {
			w.log("stage2", w.tr(
				"Warte 30 Sekunden auf den Abschluss des NAND-Flashvorgangs. Strom nicht trennen.",
				"Waiting 30 seconds for NAND flashing to finish. Do not unplug power.",
			))
			if err := w.hooks.sleep(ctx, 30*time.Second); err != nil {
				return err
			}
			return w.hooks.waitSSH(ctx, host, port)
		},
		waitSSH: func(ctx context.Context, _ string, _ int) error {
			waitCtx, cancel := context.WithTimeout(ctx, 180*time.Second)
			defer cancel()
			return stage2.WaitForPermanentOpenWrt(waitCtx, w.ssh(), 2*time.Second)
		},
		verifyPost: func(ctx context.Context, runner transport.Runner) (*stage2.PostInstallReport, error) {
			return stage2.VerifyPostInstall(ctx, runner, func(msg string) { w.log("postinstall", msg) })
		},
		installIRQ: func(ctx context.Context, exec stage2.SSHExecutor) error {
			return stage2.InstallIRQTuning(ctx, exec, w.lastInstall, func(msg string) { w.log("postinstall", msg) })
		},
		installWatchcat: func(ctx context.Context, exec stage2.SSHExecutor) error {
			return stage2.InstallWatchcatLTEReconnect(ctx, exec, w.lastInstall, func(msg string) { w.log("postinstall", msg) })
		},
		collectSupport: support.Collect,
		sendReport: func(ctx context.Context, url string, p any) *report.Result {
			return report.Send(ctx, nil, url, p)
		},
		readLayout: backup.ReadRouterLayout,
		sleep: func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		},
	}
	return w
}

func (w *wizardApp) tr(de, en string) string {
	return trLang(w.lang, de, en)
}

func (w *wizardApp) log(step, msg string) {
	if strings.TrimSpace(msg) != "" {
		fmt.Fprintf(w.stderr, "[%s] %s\n", step, msg)
	}
}

func (w *wizardApp) progress(label string, current, total int64) {
	if total > 0 && current == total {
		fmt.Fprintf(w.stderr, "[download] %s: %d %s\n", label, total, w.tr("Bytes fertig", "bytes done"))
	}
}

func (w *wizardApp) heading(title string) {
	fmt.Fprintf(w.stdout, "\n%s\n%s\n", title, strings.Repeat("=", len([]rune(title))))
}

func (w *wizardApp) line(prompt, defaultValue string) (string, error) {
	if defaultValue != "" {
		fmt.Fprintf(w.stdout, "%s [%s]: ", prompt, defaultValue)
	} else {
		fmt.Fprintf(w.stdout, "%s: ", prompt)
	}
	value, err := w.reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if errors.Is(err, io.EOF) && value == "" {
		return "", errors.New(w.tr("Eingabe beendet", "input ended"))
	}
	value = strings.TrimSpace(value)
	if value == "" {
		value = defaultValue
	}
	return value, nil
}

func (w *wizardApp) secret(prompt string) (string, error) {
	fmt.Fprintf(w.stdout, "%s: ", prompt)
	if f, ok := w.stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		value, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(w.stdout)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(value)), nil
	}
	value, err := w.reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if errors.Is(err, io.EOF) && value == "" {
		return "", errors.New(w.tr("Eingabe beendet", "input ended"))
	}
	return strings.TrimSpace(value), nil
}

func (w *wizardApp) choice(title string, choices []string, defaultChoice int) (int, error) {
	fmt.Fprintln(w.stdout, title)
	for i, choice := range choices {
		fmt.Fprintf(w.stdout, "  %d) %s\n", i+1, choice)
	}
	for {
		raw, err := w.line(w.tr("Auswahl", "Selection"), strconv.Itoa(defaultChoice))
		if err != nil {
			return 0, err
		}
		value, err := strconv.Atoi(raw)
		if err == nil && value >= 1 && value <= len(choices) {
			return value, nil
		}
		fmt.Fprintf(w.stdout, w.tr("Bitte eine Zahl von 1 bis %d eingeben.\n", "Please enter a number from 1 to %d.\n"), len(choices))
	}
}

func (w *wizardApp) confirm(prompt string) (bool, error) {
	suffix := w.tr(" [ja/Nein]", " [yes/No]")
	def := w.tr("Nein", "No")
	answer, err := w.line(prompt+suffix, def)
	if err != nil {
		return false, err
	}
	switch strings.ToLower(answer) {
	case "ja", "j", "yes", "y":
		return true, nil
	default:
		return false, nil
	}
}

func (w *wizardApp) confirmDefaultYes(prompt string) (bool, error) {
	suffix := w.tr(" [Ja/nein]", " [Yes/no]")
	def := w.tr("Ja", "Yes")
	answer, err := w.line(prompt+suffix, def)
	if err != nil {
		return false, err
	}
	switch strings.ToLower(answer) {
	case "nein", "n", "no":
		return false, nil
	default:
		return true, nil
	}
}

func (w *wizardApp) stock() (stockroot.Executor, error) {
	if w.stockClient != nil {
		return w.stockClient, nil
	}
	routerIP, err := w.line(w.tr("Router-IP", "Router IP"), w.opts.stock.routerIP)
	if err != nil {
		return nil, err
	}
	localIP, err := w.line(w.tr("LAN-IP dieses PCs, leer für Automatik", "Local PC LAN IP, leave empty for auto-detect"), w.opts.stock.localIP)
	if err != nil {
		return nil, err
	}
	w.opts.stock.routerIP = routerIP
	w.opts.stock.localIP = localIP
	w.stockClient = w.stockFactory(w.opts.stock.clientConfig())
	return w.stockClient, nil
}

func (w *wizardApp) probeStock(ctx context.Context) error {
	client, err := w.stock()
	if err != nil {
		return err
	}
	rep, err := w.opts.stock.checkRouter(ctx, client)
	if err != nil {
		w.offerNoAccessReport(ctx, client, err)
		return err
	}
	w.lastProbe = rep
	w.offerSeenReport(ctx, client, rep)
	if err := device.CheckStockModel(w.opts.deviceID, rep.DeviceID, rep.Firmware); err != nil {
		return fmt.Errorf("%s: %w", w.tr("Falsches Geräteprofil", "Device profile mismatch"), err)
	}
	if rep.VerifiedFirmware {
		w.log("stockroot", fmt.Sprintf(w.tr("%s bestätigt: %s", "%s confirmed: %s"), rep.Firmware, rep.Identity))
		if stockroot.IsMF286DNordicB14(rep.Firmware) {
			w.log("stockroot", w.tr(
				"Hinweis zum MF286D-Modem: ZTE2WRT lässt die Modemfirmware unverändert. Mit Nordic B14 ist unter OpenWrt ein QMI-Problem bekannt; empfohlen wird Nordic B12. Siehe "+stockroot.MF286DModemWikiURL,
				"MF286D modem note: ZTE2WRT leaves the modem firmware unchanged. Nordic B14 has a known QMI issue under OpenWrt; Nordic B12 is recommended instead. See "+stockroot.MF286DModemWikiURL,
			))
		}
		return nil
	}
	w.log("stockroot", fmt.Sprintf(w.tr(
		"WARNUNG: Ungetestete Originalfirmware %q (%s). Exakte Geräteprofil-, MTD-, UBI- und Stock-FIT-Prüfungen laufen vor jedem Schreibzugriff.",
		"WARNING: untested stock firmware %q (%s). Exact device-profile, MTD, UBI, and stock-FIT checks run before any write.",
	), rep.Firmware, rep.Identity))
	if !w.untestedFirmwareConfirmed {
		ok, confirmErr := w.confirm(w.tr(
			"Trotzdem fortfahren und den Ablauf auf dieser ungetesteten Firmware versuchen?",
			"Continue anyway and attempt on this untested firmware?",
		))
		if confirmErr != nil {
			return confirmErr
		}
		if !ok {
			return errors.New(w.tr(
				"Abgebrochen wegen ungetesteter Originalfirmware",
				"Aborted due to untested stock firmware",
			))
		}
		w.untestedFirmwareConfirmed = true
	}
	return nil
}

// offerSeenReport asks once per run whether to send the firmware name and
// partition table of a router with untested firmware or an unknown flash
// layout; Enter sends it. A failure here never stops the run.
func (w *wizardApp) offerSeenReport(ctx context.Context, client transport.Runner, rep *stockroot.ProbeReport) {
	if w.opts.reportURL == "" || w.seenAsked || w.hooks.readLayout == nil {
		return
	}
	payload, err := report.NewSeen(w.hooks.readLayout(ctx, client), rep.Firmware, rep.VerifiedFirmware, webui.AppVersion)
	if err != nil {
		return
	}
	w.seenAsked = true
	if payload.Verdict == report.VerdictUnsupported {
		fmt.Fprintln(w.stdout, w.tr(
			"\nDie Flash-Aufteilung dieses Routers passt zu keinem unterstützten Profil.",
			"\nThis router's flash layout matches no supported profile.",
		))
	} else {
		fmt.Fprintf(w.stdout, w.tr("\n%s ist für den %s noch nicht getestet.\n", "\n%s hasn't been tested on the %s yet.\n"), rep.Firmware, payload.Model)
	}
	fmt.Fprintln(w.stdout, w.tr(
		"Anonym, damit die Unterstützung ergänzt werden kann. Keine MAC-Adresse, IMEI, Seriennummer oder Passwörter.",
		"Anonymous, so support can be added. No MAC address, IMEI, serial number or password.",
	))
	send, err := w.confirmDefaultYes(w.tr("Firmware-Namen und Partitionstabelle senden?", "Send firmware name and partition table?"))
	if err != nil || !send {
		return
	}
	res := w.hooks.sendReport(ctx, w.opts.reportURL, payload)
	if res.Error != "" {
		w.log("report", w.tr("Nicht gesendet: ", "Not sent: ")+res.Error)
		return
	}
	fmt.Fprintf(w.stdout, "%s %s\n", w.tr("Gesendet:", "Sent:"), res.IssueURL)
}

// offerNoAccessReport asks once per run whether to send the firmware name
// (from the router's normal web API) and a coarse reason after a failed check.
func (w *wizardApp) offerNoAccessReport(ctx context.Context, client stockroot.Executor, checkErr error) {
	if w.opts.reportURL == "" || w.seenAsked || ctx.Err() != nil {
		return
	}
	wf, ok := client.(interface {
		ReadWebFirmware(context.Context) (string, error)
	})
	if !ok {
		return
	}
	fw, err := wf.ReadWebFirmware(ctx)
	if err != nil {
		return
	}
	payload, err := report.NewNoAccess(fw, report.AccessReason(checkErr), webui.AppVersion)
	if err != nil {
		return
	}
	w.seenAsked = true
	fmt.Fprintf(w.stdout, w.tr(
		"\nKein Zugriff auf den Router mit Firmware %s.\nAnonym, damit die Unterstützung ergänzt werden kann. Keine MAC-Adresse, IMEI, Seriennummer oder Passwörter.\n",
		"\nNo access to the router with firmware %s.\nAnonymous, so support can be added. No MAC address, IMEI, serial number or password.\n",
	), payload.Firmware)
	send, err := w.confirmDefaultYes(w.tr("Firmware-Namen und Fehler senden?", "Send firmware name and error?"))
	if err != nil || !send {
		return
	}
	res := w.hooks.sendReport(ctx, w.opts.reportURL, payload)
	if res.Error != "" {
		w.log("report", w.tr("Nicht gesendet: ", "Not sent: ")+res.Error)
		return
	}
	fmt.Fprintf(w.stdout, "%s %s\n", w.tr("Gesendet:", "Sent:"), res.IssueURL)
}

func (w *wizardApp) emitSupportReport(ctx context.Context, runner transport.Runner, trigger, failureReason string) {
	if ctx.Err() != nil || runner == nil || w.hooks.collectSupport == nil {
		return
	}
	collectCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	opts := support.CollectOptions{
		FlasherVersion: webui.AppVersion,
		Trigger:        trigger,
		FailureReason:  failureReason,
	}
	if w.lastProbe != nil {
		opts.Firmware = w.lastProbe.Firmware
		opts.VerifiedFirmware = w.lastProbe.VerifiedFirmware
	}
	sr, err := w.hooks.collectSupport(collectCtx, runner, opts)
	if err != nil {
		w.log("support", w.tr(
			"Hinweis: Gerätebericht konnte nicht gesammelt werden: ",
			"Note: could not collect device support report: ",
		)+err.Error())
		return
	}
	if w.opts.workDir != "" {
		if savedPath, saveErr := support.SaveToWorkspace(w.opts.workDir, sr); saveErr == nil {
			w.log("support", w.tr(
				"Read-only-Gerätebericht gespeichert unter: ",
				"Read-only device support report saved to: ",
			)+savedPath)
		}
	}
	fmt.Fprintln(w.stdout)
	fmt.Fprintln(w.stdout, w.tr(
		"=== Gerätebericht zum Kopieren für ein GitHub-Issue (nur lesend, ohne MAC/IMEI/ART) ===",
		"=== Copyable device report for a GitHub issue (read-only, excludes MAC/IMEI/ART) ===",
	))
	fmt.Fprint(w.stdout, sr.Markdown)
	fmt.Fprintln(w.stdout, "=======================================================================================")
	fmt.Fprintf(w.stdout, "%s %s\n", w.tr("GitHub-Issue erstellen:", "Open GitHub issue:"), sr.IssueURL)
}

func (w *wizardApp) ssh() stage2.SSHExecutor {
	if w.sshClient == nil {
		w.sshClient = w.sshFactory(transport.SSHConfig{
			Host:           w.opts.sshHost,
			Port:           w.opts.sshPort,
			User:           w.opts.sshUser,
			Password:       w.opts.sshPassword,
			ConnectTimeout: 10 * time.Second,
			CommandTimeout: 180 * time.Second,
		})
	}
	return w.sshClient
}

func isWiFiSetupInitramfsPath(path string) bool {
	return strings.Contains(strings.ToLower(filepath.Base(path)), "wifi")
}

func (w *wizardApp) prepareImages(ctx context.Context, needInitramfs, needSysupgrade bool) (*fit.InitramfsReport, *fit.SysupgradeReport, error) {
	if !needInitramfs && !needSysupgrade {
		return nil, nil, nil
	}
	w.heading(w.tr("1) OpenWrt-Images vorbereiten", "1) Prepare OpenWrt images"))

	imageDir := filepath.Join(w.opts.workDir, "images")
	if err := os.MkdirAll(imageDir, 0700); err != nil {
		return nil, nil, err
	}

	version := ""
	ensureVersion := func() (string, error) {
		if version != "" {
			return version, nil
		}
		for {
			raw, err := w.line(w.tr("OpenWrt-Version (z. B. 25.12.6 oder 24.10.8)", "OpenWrt version (e.g. 25.12.6 or 24.10.8)"), images.DefaultOpenWrtVersion)
			if err != nil {
				return "", err
			}
			valid, verr := images.ValidateVersion(raw)
			if verr == nil {
				version = valid
				return version, nil
			}
			fmt.Fprintf(w.stdout, "%v\n", verr)
		}
	}

	var initRep *fit.InitramfsReport
	if needInitramfs {
		var err error
		if w.opts.initramfsPath != "" {
			w.usedBuildrootWiFi = isWiFiSetupInitramfsPath(w.opts.initramfsPath)
			initRep, err = w.hooks.verifyInitramfs(w.opts.initramfsPath)
		} else {
			choice, choiceErr := w.choice(w.tr("Zwischensystem auswählen:", "Select temporary initramfs image:"), []string{
				w.tr("Offizielles Image herunterladen (für Schritt 4 ist ein LAN-Kabel nötig)", "Download official image (requires an Ethernet cable for Step 4)"),
				w.tr("Lokales Image verwenden (z. B. Buildroot-Image mit Setup-WLAN, kein LAN-Kabel nötig)", "Use local image (e.g. Buildroot Wi-Fi setup image, no Ethernet cable needed)"),
			}, 1)
			if choiceErr != nil {
				return nil, nil, choiceErr
			}
			if choice == 1 {
				ver, verErr := ensureVersion()
				if verErr != nil {
					return nil, nil, verErr
				}
				initRep, err = w.images.DownloadOfficialInitramfsForDeviceVersion(ctx, ver, w.opts.deviceID, imageDir,
					func(got, total int64) { w.progress("initramfs", got, total) },
					func(msg string) { w.log("images", msg) },
				)
			} else {
				path, pathErr := w.line(w.tr("Pfad zum geprüften initramfs-zImage.itb", "Path to verified initramfs-zImage.itb"), "")
				if pathErr != nil {
					return nil, nil, pathErr
				}
				w.usedBuildrootWiFi = isWiFiSetupInitramfsPath(path)
				initRep, err = w.hooks.verifyInitramfs(path)
			}
		}
		if err != nil {
			return nil, nil, fmt.Errorf("initramfs: %w", err)
		}
		initDeviceID := initRep.DeviceID
		if initDeviceID == "" {
			initDeviceID = device.MF289F
		}
		if initDeviceID != w.opts.deviceID {
			return nil, nil, fmt.Errorf("initramfs is for %s, selected device is %s", initRep.DeviceID, w.opts.deviceID)
		}
		initRep.DeviceID = initDeviceID
		w.log("images", w.tr("initramfs geprüft: ", "initramfs verified: ")+initRep.Path)
	}

	var sysRep *fit.SysupgradeReport
	if needSysupgrade {
		var err error
		if w.opts.sysupgradePath != "" {
			sysRep, err = w.hooks.verifySysupgrade(w.opts.sysupgradePath)
		} else {
			choice, choiceErr := w.choice(w.tr("Dauerhaftes OpenWrt auswählen:", "Select permanent OpenWrt sysupgrade image:"), []string{
				w.tr("Custom-Image mit eigenem WLAN, LTE-Paketen und 4-Kern-Fix bauen", "Build custom image with your Wi-Fi, LTE packages, and 4-core tuning"),
				w.tr("Offizielles Standard-Image herunterladen", "Download official standard image"),
				w.tr("Lokale squashfs-sysupgrade.bin verwenden", "Use local squashfs-sysupgrade.bin"),
			}, 1)
			if choiceErr != nil {
				return nil, nil, choiceErr
			}
			switch choice {
			case 1:
				ver, verErr := ensureVersion()
				if verErr != nil {
					return nil, nil, verErr
				}
				wifiCfg, cfgErr := w.readWifiConfig()
				if cfgErr != nil {
					return nil, nil, cfgErr
				}
				sysRep, err = w.images.BuildCustomSysupgradeASUForDeviceVersion(ctx, ver, w.opts.deviceID, imageDir, wifiCfg, nil,
					func(got, total int64) { w.progress("sysupgrade", got, total) },
					func(msg string) { w.log("images", msg) },
				)
			case 2:
				ver, verErr := ensureVersion()
				if verErr != nil {
					return nil, nil, verErr
				}
				sysRep, err = w.images.DownloadOfficialSysupgradeForDeviceVersion(ctx, ver, w.opts.deviceID, imageDir,
					func(got, total int64) { w.progress("sysupgrade", got, total) },
					func(msg string) { w.log("images", msg) },
				)
			case 3:
				path, pathErr := w.line(w.tr("Pfad zur squashfs-sysupgrade.bin", "Path to squashfs-sysupgrade.bin"), "")
				if pathErr != nil {
					return nil, nil, pathErr
				}
				sysRep, err = w.hooks.verifySysupgrade(path)
			}
		}
		if err != nil {
			return nil, nil, fmt.Errorf("sysupgrade: %w", err)
		}
		sysDeviceID := sysRep.DeviceID
		if sysDeviceID == "" {
			sysDeviceID = device.MF289F
		}
		if sysDeviceID != w.opts.deviceID {
			return nil, nil, fmt.Errorf("sysupgrade is for %s, selected device is %s", sysRep.DeviceID, w.opts.deviceID)
		}
		sysRep.DeviceID = sysDeviceID
		w.log("images", w.tr("sysupgrade geprüft: ", "sysupgrade verified: ")+sysRep.Path)
	}

	return initRep, sysRep, nil
}

func (w *wizardApp) readWifiConfig() (images.WifiDefaultsConfig, error) {
	var cfg images.WifiDefaultsConfig
	var err error
	model := "MF289F"
	if w.opts.deviceID == device.MF286D {
		model = "MF286D"
		disabled := false
		cfg.EnableMultiCoreTuning = &disabled
	}
	for {
		if cfg.Hostname, err = w.line(w.tr("Router-Name", "Router hostname"), model+"-OpenWrt"); err != nil {
			return cfg, err
		}
		if cfg.Country, err = w.line(w.tr("WLAN-Ländercode", "Wi-Fi country code"), "DE"); err != nil {
			return cfg, err
		}
		if cfg.SSID2G, err = w.line(w.tr("WLAN-Name 2,4 GHz", "2.4 GHz Wi-Fi SSID"), model+"-OpenWrt-2G"); err != nil {
			return cfg, err
		}
		if cfg.SSID5G, err = w.line(w.tr("WLAN-Name 5 GHz", "5 GHz Wi-Fi SSID"), model+"-OpenWrt-5G"); err != nil {
			return cfg, err
		}
		staticCheck := cfg
		staticCheck.WPA2Key = "validation-only"
		if _, validateErr := staticCheck.NormalizeAndValidate(); validateErr == nil {
			break
		} else {
			fmt.Fprintf(w.stdout, w.tr("Ungültige WLAN-Angaben: %v\nBitte erneut eingeben.\n", "Invalid Wi-Fi settings: %v\nPlease try again.\n"), validateErr)
		}
	}
	for {
		if cfg.WPA2Key, err = w.secret(w.tr("WLAN-Passwort, mindestens 8 Zeichen", "Wi-Fi WPA2 passphrase (at least 8 characters)")); err != nil {
			return cfg, err
		}
		validated, validateErr := cfg.NormalizeAndValidate()
		if validateErr == nil {
			return validated, nil
		}
		fmt.Fprintf(w.stdout, "%v\n", validateErr)
	}
}

func (w *wizardApp) prepareBackup(ctx context.Context, preferExisting bool) (*backup.Manifest, error) {
	w.heading(w.tr("2) Vollbackup: 20 Dateien von mtd00 bis mtd19", "2) Full backup: 20 files from mtd00 to mtd19"))
	if w.opts.backupDir != "" {
		manifest, err := w.hooks.verifyBackup(w.opts.backupDir)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", w.tr("vorhandenes Backup", "existing backup"), err)
		}
		w.log("backup", w.tr("Vorhandenes Backup und Offline-Audit bestanden", "Existing backup and offline audit passed"))
		return manifest, nil
	}
	defaultChoice := 1
	if preferExisting {
		defaultChoice = 2
	}
	choice, err := w.choice(w.tr("Backup auswählen:", "Select backup option:"), []string{
		w.tr("Jetzt automatisch über chkSvr erstellen", "Create automatically via chkSvr now"),
		w.tr("Vorhandenes Backup auf diesem PC prüfen", "Verify an existing backup folder on this PC"),
	}, defaultChoice)
	if err != nil {
		return nil, err
	}
	if choice == 2 {
		dir, err := w.line(w.tr("Pfad zum Backup-Ordner", "Path to backup folder"), "")
		if err != nil {
			return nil, err
		}
		manifest, err := w.hooks.verifyBackup(dir)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", w.tr("vorhandenes Backup", "existing backup"), err)
		}
		w.opts.backupDir = dir
		w.log("backup", w.tr("Vorhandenes Backup und Offline-Audit bestanden", "Existing backup and offline audit passed"))
		return manifest, nil
	}
	if err := w.probeStock(ctx); err != nil {
		return nil, fmt.Errorf("%s: %w", w.tr("Router-Prüfung", "router probe"), err)
	}
	client, _ := w.stock()
	dir := filepath.Join(w.opts.workDir, "backup-mtd00-mtd19")
	manifest, err := w.hooks.runBackup(ctx, client, w.opts.stock.localIP, w.opts.stock.routerIP, dir)
	if err != nil {
		w.emitSupportReport(ctx, client, "backup", err.Error())
		return nil, fmt.Errorf("%s: %w", w.tr("automatisches Backup", "automatic backup"), err)
	}
	w.opts.backupDir = dir
	w.log("backup", fmt.Sprintf(w.tr("20 Partitionen, %d Bytes, Offline-Audit bestanden", "20 partitions, %d bytes, offline audit passed"), manifest.TotalBytes))
	return manifest, nil
}

func (w *wizardApp) runStage1(ctx context.Context, initRep *fit.InitramfsReport, sysRep *fit.SysupgradeReport) error {
	w.heading(w.tr("3) Zwischensystem auf den Router laden", "3) Stage 1: flash temporary OpenWrt initramfs"))
	if err := w.probeStock(ctx); err != nil {
		return fmt.Errorf("%s: %w", w.tr("Router-Prüfung", "router probe"), err)
	}
	client, _ := w.stock()
	preflight, err := w.hooks.runStage1(ctx, client, w.opts.stock.localIP, w.opts.stock.routerIP, stage1.ModePreflight, initRep.Path, initRep.MD5)
	if err != nil {
		return fmt.Errorf("Stage-1-Preflight: %w", err)
	}
	if preflight.Status != stage1.StatusPreflightOK {
		w.emitSupportReport(ctx, client, "stage1-preflight", preflight.Summary)
		return fmt.Errorf("%s: %s", w.tr("Stage-1-Preflight abgelehnt", "Stage 1 preflight rejected"), preflight.Summary)
	}
	for _, warn := range preflight.Warnings {
		w.log("stage1", w.tr("WARNUNG: ", "WARNING: ")+warn)
	}
	w.log("stage1", w.tr("Read-only-Sicherheitsprüfung bestanden", "Read-only preflight passed"))
	stage1Prompt := w.tr(
		"Backup und Prüfung passen. Jetzt ausschließlich ubi0_0 schreiben?",
		"Backup and preflight passed. Write only ubi0_0 now?",
	)
	if len(preflight.Warnings) > 0 {
		stage1Prompt = w.tr(
			"Sicherheitsprüfung mit Warnung(en) oben bestanden. Trotz Warnung fortfahren und ausschließlich ubi0_0 schreiben?",
			"Preflight passed with warning(s) above. Continue despite warning(s) and write only ubi0_0 now?",
		)
	}
	confirmed, err := w.confirm(stage1Prompt)
	if err != nil {
		return err
	}
	if !confirmed {
		return errors.New(w.tr("Stage 1 vor jedem Schreibzugriff abgebrochen", "Stage 1 aborted before any flash write"))
	}
	if err := w.hooks.checkSelectedSysupgrade(sysRep); err != nil {
		return fmt.Errorf("%s: %w", w.tr("Stage 1 vor dem Schreiben gestoppt", "Stage 1 stopped before writing"), err)
	}
	result, err := w.hooks.runStage1(ctx, client, w.opts.stock.localIP, w.opts.stock.routerIP, stage1.ModeExecute, initRep.Path, initRep.MD5)
	if err != nil {
		return fmt.Errorf("stage 1: %w", err)
	}
	if result.Status != stage1.StatusStage1VerifiedOK {
		printStage1RollbackGuidance(w.stderr, w.lang, result)
		if result.DoNotReboot {
			return fmt.Errorf("%s: %s", w.tr("KRITISCH", "CRITICAL"), result.Summary)
		}
		return fmt.Errorf("%s: %s", w.tr("Stage 1 nicht verifiziert", "Stage 1 not verified"), result.Summary)
	}
	w.log("stage1", "STAGE1_VERIFIED_OK")
	reboot, err := w.confirm(w.tr(
		"Router jetzt in das Zwischensystem neu starten?",
		"Reboot router into the temporary initramfs system now?",
	))
	if err != nil {
		return err
	}
	if reboot {
		if err := w.hooks.triggerReboot(ctx, client); err != nil {
			return fmt.Errorf("%s: %w", w.tr("Neustart", "reboot"), err)
		}
		w.log("stage1", w.tr("Neustart ausgelöst", "Reboot triggered"))
	} else {
		fmt.Fprintln(w.stdout, w.tr(
			"Kein automatischer Neustart. Führe auf dem Router manuell 'sync && reboot' aus.",
			"No automatic reboot. Run 'sync && reboot' manually on the router.",
		))
	}

	fmt.Fprintln(w.stdout, w.tr("\nÜbergang zu Schritt 4 (ggf. einige Minuten):", "\nTransition to Step 4 (up to several minutes):"))
	if w.usedBuildrootWiFi {
		fmt.Fprintf(w.stdout, w.tr(
			"  - Verbinde diesen PC nach dem Neustart mit dem temporären Setup-WLAN (oder dem LAN-Port), sodass %s erreichbar ist.\n",
			"  - After reboot, connect this PC to the temporary setup Wi-Fi (or LAN Ethernet port) so %s is reachable.\n",
		), w.opts.sshHost)
	} else {
		profile, _ := device.ByID(w.opts.deviceID)
		fmt.Fprintf(w.stdout, w.tr(
			"  - Verbinde diesen PC jetzt per Ethernet-Kabel direkt mit dem LAN-Port des %s (nicht WAN), sodass %s erreichbar ist.\n",
			"  - Connect this PC directly via Ethernet cable to the %s LAN port (not WAN) so %s is reachable.\n",
		), profile.Model, w.opts.sshHost)
		fmt.Fprintln(w.stdout, w.tr(
			"  - Power und Network leuchten dauerhaft; die WLAN-LED bleibt im offiziellen Zwischensystem aus.",
			"  - Power and Network LEDs stay solid; the Wi-Fi LED stays off in official initramfs.",
		))
	}
	if sysRep != nil && sysRep.Path != "" {
		fmt.Fprintf(w.stdout, w.tr(
			"  - Falls du später weitermachen willst: %s\n",
			"  - To resume later: %s\n",
		), w.stage2ResumeCommand(sysRep.Path))
	}
	_, err = w.line(w.tr(
		"Drücke Enter, sobald der Neustart läuft und dein PC verbunden ist",
		"Press Enter once the router is rebooting and your PC is connected",
	), "")
	return err
}

// Quote a literal path for the native shell. Never include connection secrets.
func (w *wizardApp) stage2ResumeCommand(path string) string {
	arg := transport.ShellQuote(path)
	if runtime.GOOS == "windows" {
		// PowerShell uses two apostrophes inside a single-quoted literal.
		arg = "'" + strings.ReplaceAll(path, "'", "''") + "'"
	}
	return fmt.Sprintf("zte2wrt wizard --device %s --from stage2 --sysupgrade %s", w.opts.deviceID, arg)
}

func (w *wizardApp) runStage2(ctx context.Context, sysRep *fit.SysupgradeReport, waitForInitramfs bool) error {
	w.heading(w.tr("4) OpenWrt dauerhaft installieren", "4) Stage 2: install permanent OpenWrt"))

	resumeCmd := w.stage2ResumeCommand(sysRep.Path)
	needWait := waitForInitramfs
	var stage2Warnings []string
	for {
		if needWait {
			w.log("stage2", fmt.Sprintf(w.tr(
				"Warte auf SSH im OpenWrt-Zwischensystem unter %s:%d ...",
				"Waiting for OpenWrt initramfs SSH at %s:%d ...",
			), w.opts.sshHost, w.opts.sshPort))
			if err := w.hooks.waitInitramfs(ctx, w.opts.sshHost, w.opts.sshPort); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				w.log("stage2", fmt.Sprintf(w.tr("SSH noch nicht erreichbar (%v).", "SSH not reachable yet (%v)."), err))
				fmt.Fprintf(w.stdout, w.tr(
					"Prüfe das Ethernet-Kabel am LAN-Port (nicht WAN) bzw. das Setup-WLAN und %s.\n",
					"Check the Ethernet cable on the LAN port (not WAN) or temporary setup Wi-Fi and %s.\n",
				), w.opts.sshHost)
				fmt.Fprintf(w.stdout, w.tr("Zum späteren Fortsetzen: %s\n", "To resume later: %s\n"), resumeCmd)
				retry, rerr := w.confirmDefaultYes(w.tr("Erneut auf das Zwischensystem warten?", "Keep waiting for initramfs SSH?"))
				if rerr != nil {
					return rerr
				}
				if retry {
					continue
				}
				return fmt.Errorf("%s: %w", w.tr("initramfs nicht erreichbar", "initramfs unreachable"), err)
			}
		}

		inspect, err := w.hooks.inspectStage2(ctx, w.ssh())
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			w.log("stage2", fmt.Sprintf(w.tr("initramfs-Prüfung fehlgeschlagen: %v", "initramfs inspection failed: %v"), err))
			fmt.Fprintf(w.stdout, w.tr(
				"Falls der Router noch startet oder am falschen Port hängt, kurz warten/umstecken. Später fortsetzen: %s\n",
				"If the router is still booting or plugged into the WAN port, wait or move the cable. Resume later: %s\n",
			), resumeCmd)
			retry, rerr := w.confirmDefaultYes(w.tr("initramfs-Prüfung erneut versuchen?", "Retry initramfs inspection?"))
			if rerr != nil {
				return rerr
			}
			if retry {
				needWait = true
				continue
			}
			return fmt.Errorf("%s: %w", w.tr("initramfs-Prüfung über SSH", "initramfs SSH inspection"), err)
		}
		for _, warn := range inspect.Warnings {
			w.log("stage2", w.tr("WARNUNG: ", "WARNING: ")+warn)
		}
		if !inspect.ReadyForStage2 {
			msg := stage2BlockReason(w.lang, inspect)
			w.log("stage2", w.tr("Router ist nicht bereit für Stage 2: ", "Router is not ready for Stage 2: ")+msg)
			fmt.Fprintf(w.stdout, w.tr("Zum späteren Fortsetzen: %s\n", "To resume later: %s\n"), resumeCmd)
			retry, rerr := w.confirmDefaultYes(w.tr("initramfs-Prüfung erneut versuchen?", "Retry initramfs inspection?"))
			if rerr != nil {
				return rerr
			}
			if retry {
				needWait = false
				continue
			}
			return fmt.Errorf("%s: %s", w.tr("Router ist nicht bereit für Stage 2", "router is not ready for Stage 2"), msg)
		}
		if err := inspect.CheckImage(sysRep); err != nil {
			return err
		}
		stage2Warnings = inspect.Warnings
		break
	}

	w.log("stage2", w.tr(
		"OpenWrt-Zwischensystem, MTD, UBI, WLAN und Modem geprüft",
		"OpenWrt initramfs, MTD, UBI, Wi-Fi, and modem verified",
	))
	stage2Prompt := w.tr(
		"OpenWrt jetzt dauerhaft installieren? Der Router darf dabei nicht vom Strom getrennt werden.",
		"Install permanent OpenWrt now? Do not unplug router power during flashing.",
	)
	if len(stage2Warnings) > 0 {
		stage2Prompt = w.tr(
			"Prüfung mit Warnung(en) oben bestanden. Trotz Warnung fortfahren und OpenWrt jetzt dauerhaft installieren? Router nicht vom Strom trennen.",
			"Inspection passed with warning(s) above. Continue despite warning(s) and install permanent OpenWrt now? Do not unplug router power.",
		)
	}
	confirmed, err := w.confirm(stage2Prompt)
	if err != nil {
		return err
	}
	if !confirmed {
		return errors.New(w.tr("Stage 2 vor dem Flash abgebrochen", "Stage 2 aborted before flashing"))
	}
	result, err := w.hooks.executeStage2(ctx, w.ssh(), sysRep)
	if result != nil && result.FlashUnconfirmed {
		// Do not retry the write. Keep the target for the read-only boot check.
		if err != nil {
			w.log("stage2", err.Error())
		}
		fmt.Fprintln(w.stdout, w.tr(
			"Installationsstatus unbestätigt. Strom angeschlossen lassen. Warte auf permanentes OpenWrt.",
			"Installation unconfirmed. Keep power connected. Waiting for permanent OpenWrt.",
		))
	} else {
		if err != nil {
			return fmt.Errorf("stage 2: %w", err)
		}
		if result == nil || !result.FlashInitiated {
			return errors.New(w.tr("sysupgrade wurde nicht gestartet", "sysupgrade did not start"))
		}
		w.log("stage2", result.Message)
		fmt.Fprintln(w.stdout, w.tr(
			"\nsysupgrade läuft. Strom NICHT trennen! Warte ggf. einige Minuten auf den Neustart.",
			"\nsysupgrade is running. Do NOT unplug power. Wait up to several minutes for reboot.",
		))
	}
	w.lastInstall = result
	if w.usedBuildrootWiFi {
		fmt.Fprintln(w.stdout, w.tr(
			"Hinweis: Das temporäre Setup-WLAN ist nach dem Neustart weg. Verbinde diesen PC danach mit deinem dauerhaften OpenWrt-WLAN oder dem LAN-Port.",
			"Note: the temporary setup Wi-Fi disappears after reboot. Connect this PC to your permanent OpenWrt Wi-Fi or the LAN port.",
		))
	}

	waitErr := w.hooks.waitReboot(ctx, w.opts.sshHost, w.opts.sshPort)
	for waitErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		w.log("stage2", fmt.Sprintf(w.tr(
			"Router nach sysupgrade noch nicht unter %s:%d erreichbar: %v",
			"Router not reachable at %s:%d yet after sysupgrade: %v",
		), w.opts.sshHost, w.opts.sshPort, waitErr))
		fmt.Fprintln(w.stdout, w.tr(
			"Verbinde diesen PC ggf. mit dem neuen OpenWrt-WLAN oder dem LAN-Port.",
			"If needed, connect this PC to your new OpenWrt Wi-Fi or the LAN Ethernet port.",
		))
		fmt.Fprintln(w.stdout, w.tr(
			"Zum späteren Prüfen: zte2wrt wizard --from postinstall",
			"To verify later: zte2wrt wizard --from postinstall",
		))
		retry, rerr := w.confirmDefaultYes(w.tr("Erneut auf den Neustart warten?", "Keep waiting for reboot?"))
		if rerr != nil {
			return rerr
		}
		if !retry {
			return fmt.Errorf("%s: %w", w.tr("Warten auf Neustart", "waiting for reboot"), waitErr)
		}
		waitErr = w.hooks.waitSSH(ctx, w.opts.sshHost, w.opts.sshPort)
	}
	return nil
}

func (w *wizardApp) finish(ctx context.Context, justRebooted bool) error {
	w.heading(w.tr("5) Abschluss und volle Geschwindigkeit", "5) Post-install verification and speed tuning"))

	var post *stage2.PostInstallReport
	autoRetries := 0
	if justRebooted {
		autoRetries = 6
	}
	for {
		var err error
		post, err = w.hooks.verifyPost(ctx, w.ssh())
		if err == nil {
			post.CheckInstallation(w.lastInstall)
		}
		if err == nil && post.AllHealthy && !post.FirstBootPending {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if autoRetries > 0 {
			autoRetries--
			if err != nil {
				w.log("postinstall", fmt.Sprintf(w.tr("Erster Start läuft noch (%v), warte 5 Sekunden ...", "First boot still settling (%v), waiting 5 seconds ..."), err))
			} else if post.FirstBootPending {
				w.log("postinstall", w.tr("Erster Start schließt Erstkonfiguration (/etc/uci-defaults) noch ab, warte 5 Sekunden ...", "First boot is still finishing initial setup (/etc/uci-defaults), waiting 5 seconds ..."))
			} else {
				w.log("postinstall", fmt.Sprintf(w.tr("Erster Start läuft noch (%s), warte 5 Sekunden ...", "First boot still settling (%s), waiting 5 seconds ..."), strings.Join(append(post.Errors, post.Warnings...), "; ")))
			}
			if serr := w.hooks.sleep(ctx, 5*time.Second); serr != nil {
				return serr
			}
			continue
		}
		if err != nil {
			w.log("postinstall", fmt.Sprintf(w.tr("Post-Install-Prüfung fehlgeschlagen: %v", "Post-install verification failed: %v"), err))
		} else {
			w.log("postinstall", w.tr("OpenWrt ist noch nicht gesund: ", "OpenWrt is not healthy yet: ")+strings.Join(append(post.Errors, post.Warnings...), "; "))
		}
		fmt.Fprintln(w.stdout, w.tr(
			"Zum späteren Prüfen: zte2wrt wizard --from postinstall",
			"To check later: zte2wrt wizard --from postinstall",
		))
		retry, rerr := w.confirmDefaultYes(w.tr("Post-Install-Prüfung erneut ausführen?", "Retry post-install verification?"))
		if rerr != nil {
			return rerr
		}
		if retry {
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: %w", w.tr("Post-Install-Prüfung", "post-install verification"), err)
		}
		return fmt.Errorf("%s: %s", w.tr("OpenWrt ist noch nicht gesund", "OpenWrt is not healthy yet"), strings.Join(append(post.Errors, post.Warnings...), "; "))
	}

	for _, warn := range post.Warnings {
		w.log("postinstall", w.tr("WARNUNG: ", "WARNING: ")+warn)
	}
	w.log("postinstall", fmt.Sprintf(w.tr(
		"OpenWrt %s läuft dauerhaft und UBI ist gesund",
		"OpenWrt %s is running permanently and UBI is healthy",
	), post.OpenWrtRelease))
	if (post.DeviceID == "" || post.DeviceID == device.MF289F) && !post.MultiCoreTuningActive {
		install, err := w.confirm(w.tr(
			"4-Kern-Geschwindigkeits-Fix jetzt aktivieren?",
			"Enable 4-core IRQ/RPS speed tuning now?",
		))
		if err != nil {
			return err
		}
		if install {
			if err := w.hooks.installIRQ(ctx, w.ssh()); err != nil {
				return fmt.Errorf("%s: %w", w.tr("4-Kern-Fix", "4-core tuning"), err)
			}
			post.MultiCoreTuningActive = true
		}
	}
	watchcat, err := w.confirm(w.tr(
		"Automatische LTE-Wiederverbindung installieren?",
		"Install automatic Watchcat LTE reconnect helper?",
	))
	if err != nil {
		return err
	}
	if watchcat {
		if err := w.hooks.installWatchcat(ctx, w.ssh()); err != nil {
			return fmt.Errorf("%s: %w", w.tr("LTE-Reconnect", "LTE reconnect"), err)
		}
	}
	if err := w.offerSuccessReport(ctx, post); err != nil {
		return err
	}
	fmt.Fprintf(w.stdout, w.tr(
		"\nFertig. Öffne https://%s und vergib zuerst ein Root-Passwort.\n",
		"\nDone. Open https://%s and set a root password first.\n",
	), w.opts.sshHost)
	fmt.Fprintln(w.stdout, w.tr(
		"Richte danach in LuCI das QMI-Interface 'lte' mit /dev/cdc-wdm0, deinem APN und Firewall-Zone 'wan' ein.",
		"Then configure the QMI interface 'lte' in LuCI using /dev/cdc-wdm0, your carrier APN, and firewall zone 'wan'.",
	))
	return nil
}

func (w *wizardApp) execute(ctx context.Context) error {
	startStep, err := parseWizardStartStep(w.opts.fromStep)
	if err != nil {
		return err
	}
	absWork, err := filepath.Abs(w.opts.workDir)
	if err != nil {
		return err
	}
	w.opts.workDir = absWork
	if err := os.MkdirAll(absWork, 0700); err != nil {
		return err
	}
	profile, _ := device.ByID(w.opts.deviceID)
	fmt.Fprintf(w.stdout, w.tr(
		"%s geführter CLI-Modus\nArbeitsordner: %s\n",
		"%s guided CLI mode\nWorkspace: %s\n",
	), profile.Model, absWork)

	var initRep *fit.InitramfsReport
	var sysRep *fit.SysupgradeReport
	switch {
	case startStep <= 3:
		initRep, sysRep, err = w.prepareImages(ctx, true, true)
		if err != nil {
			return err
		}
		backupManifest, err := w.prepareBackup(ctx, startStep == 3)
		if err != nil {
			return err
		}
		backupDeviceID := backupManifest.DeviceID
		if backupDeviceID == "" {
			backupDeviceID = device.MF289F
		}
		if backupDeviceID != initRep.DeviceID {
			return fmt.Errorf("backup is for %s, selected images are for %s", backupDeviceID, initRep.DeviceID)
		}
		if err := w.runStage1(ctx, initRep, sysRep); err != nil {
			return err
		}
		if err := w.runStage2(ctx, sysRep, true); err != nil {
			return err
		}
		return w.finish(ctx, true)
	case startStep == 4:
		_, sysRep, err = w.prepareImages(ctx, false, true)
		if err != nil {
			return err
		}
		if err := w.runStage2(ctx, sysRep, false); err != nil {
			return err
		}
		return w.finish(ctx, true)
	default:
		return w.finish(ctx, false)
	}
}

// offerSuccessReport asks once whether to send the anonymous success report
// for the install this run made. Resumed runs without the stock probe skip it,
// because the stock firmware is unknown there.
func (w *wizardApp) offerSuccessReport(ctx context.Context, post *stage2.PostInstallReport) error {
	if w.opts.reportURL == "" || w.lastProbe == nil {
		return nil
	}
	payload, err := report.NewSuccess(post, w.lastInstall, w.lastProbe.Firmware, w.lastProbe.VerifiedFirmware, webui.AppVersion)
	if err != nil {
		return nil
	}
	fmt.Fprintln(w.stdout, w.tr(
		"\nAnonym, nur mit Modell, Firmware und OpenWrt-Version, damit andere sehen, dass diese Firmware funktioniert. MAC-Adresse, IMEI, Seriennummer und Passwörter werden nicht gesendet.",
		"\nAnonymous, with only the model, firmware and OpenWrt version, so others can see this firmware works. No MAC address, IMEI, serial number or password is sent.",
	))
	send, err := w.confirmDefaultYes(w.tr("Erfolgsbericht senden?", "Send success report?"))
	if err != nil || !send {
		return err
	}
	res := w.hooks.sendReport(ctx, w.opts.reportURL, payload)
	if res.Error != "" {
		w.log("report", w.tr("Erfolgsbericht nicht gesendet: ", "Success report not sent: ")+res.Error)
		return nil
	}
	fmt.Fprintf(w.stdout, "%s %s\n", w.tr("Erfolgsbericht gesendet:", "Success report sent:"), res.IssueURL)
	return nil
}

func cmdWizard(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("wizard", flag.ContinueOnError)
	fs.SetOutput(stderr)
	opts := wizardOptions{stock: addStockCLIFlags(fs)}
	fs.StringVar(&opts.deviceID, "device", device.MF289F, "Device profile: mf289f or mf286d")
	fs.StringVar(&opts.workDir, "workdir", defaultWorkDir(), "Workspace for images, backups, and logs")
	fs.StringVar(&opts.fromStep, "from", "images", "Start or resume step: images (1), backup (2), stage1 (3), stage2 (4), postinstall (5)")
	fs.StringVar(&opts.lang, "lang", "auto", "CLI language: auto, de, or en")
	fs.StringVar(&opts.initramfsPath, "initramfs", "", "Use a local official or Buildroot Wi-Fi initramfs-zImage.itb")
	fs.StringVar(&opts.sysupgradePath, "sysupgrade", "", "Use a local squashfs-sysupgrade.bin")
	fs.StringVar(&opts.backupDir, "backup-dir", "", "Verify and reuse an existing full backup instead of creating one")
	fs.StringVar(&opts.sshHost, "ssh-host", "192.168.1.1", "OpenWrt SSH host after Stage 1")
	fs.IntVar(&opts.sshPort, "ssh-port", 22, "OpenWrt SSH port")
	fs.StringVar(&opts.sshUser, "ssh-user", "root", "OpenWrt SSH user")
	fs.StringVar(&opts.sshPassword, "ssh-password", "", "OpenWrt SSH password, normally empty on first boot")
	fs.StringVar(&opts.reportURL, "report-url", report.DefaultURL, "Service for anonymous reports (empty turns them off)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "Usage: zte2wrt wizard [options]")
		return 2
	}
	lang, err := parseCLILang(opts.lang)
	if err != nil {
		fmt.Fprintf(stderr, "ERROR: %v\n", err)
		return 2
	}
	opts.lang = lang
	if _, ok := device.ByID(opts.deviceID); !ok {
		fmt.Fprintf(stderr, "ERROR: unsupported --device %q (allowed: mf289f, mf286d)\n", opts.deviceID)
		return 2
	}
	if _, err := parseWizardStartStep(opts.fromStep); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", trLang(lang, "FEHLER", "ERROR"), err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	app := newWizardApp(opts, stdin, stdout, stderr)
	if err := app.execute(ctx); err != nil {
		fmt.Fprintf(stderr, "\n%s: %v\n", trLang(lang, "ABBRUCH", "ABORTED"), err)
		return 1
	}
	return 0
}

func (o *stockCLIFlags) clientConfig() stockroot.Config {
	return stockroot.Config{
		RouterIP:       o.routerIP,
		LocalIP:        o.localIP,
		ChkSvrPort:     o.chkPort,
		CommandTimeout: o.timeout,
	}
}
