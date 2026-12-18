package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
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
)

const defaultAddr = "127.0.0.1:18289"

func main() {
	os.Exit(runWithInput(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	return runWithInput(args, strings.NewReader(""), stdout, stderr)
}

func runWithInput(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "verify-initramfs":
			return cmdVerifyInitramfs(args[1:], stdout, stderr)
		case "verify-sysupgrade":
			return cmdVerifySysupgrade(args[1:], stdout, stderr)
		case "audit-backup":
			return cmdAuditBackup(args[1:], stdout, stderr)
		case "wizard":
			return cmdWizard(args[1:], stdin, stdout, stderr)
		case "root":
			return cmdRoot(args[1:], stdout, stderr)
		case "report":
			return cmdReport(args[1:], stdout, stderr)
		case "backup":
			return cmdBackup(args[1:], stdout, stderr)
		case "stage1":
			return cmdStage1(args[1:], stdout, stderr)
		case "stage2":
			return cmdStage2(args[1:], stdout, stderr)
		case "version":
			fmt.Fprintf(stdout, "ZTE2WRT v%s (targets: ZTE MF289F + MF286D -> OpenWrt, default %s, %s/%s)\n",
				webui.AppVersion, images.DefaultOpenWrtVersion, runtime.GOOS, runtime.GOARCH)
			return 0
		case "help":
			printUsage(stdout)
			return 0
		default:
			fmt.Fprintf(stderr, "%s: %s\n\n", trLang(detectSystemLang(), "Unbekannter Befehl", "Unknown command"), args[0])
			printUsage(stderr)
			return 2
		}
	}
	return cmdServe(args, stdout, stderr)
}

func printUsage(w io.Writer) {
	if detectSystemLang() == "de" {
		fmt.Fprintf(w, `ZTE2WRT v%s - ZTE MF289F / MF286D -> OpenWrt %s

Verwendung:
  zte2wrt [Optionen]                  Startet die localhost-Web-UI und öffnet den Browser
  zte2wrt wizard [Optionen]           Geführter CLI-Ablauf wie in der Web-UI (--from, --lang de|en)
  zte2wrt root [Optionen] [command]   Führt einen Befehl über chkSvr als root aus (Standard: id)
  zte2wrt report [Optionen]           Erstellt einen Read-only-Gerätebericht für ein GitHub-Issue
  zte2wrt backup [Optionen]           Automatisches 20-Partitionen-Backup über chkSvr
  zte2wrt stage1 [Optionen]           Stage-1-Preflight oder Flash über chkSvr
  zte2wrt stage2 [Optionen]           Stage-2-Prüfung oder sysupgrade über OpenWrt-SSH
  zte2wrt verify-initramfs <file.itb> Pure-Go Offline-Prüfung (FIT + eingebettete Geräteidentität)
  zte2wrt verify-sysupgrade <file.bin> Pure-Go Offline-Prüfung (SquashFS + FIT + Rootfs-Headroom)
  zte2wrt audit-backup <backup-dir>   Pure-Go Prüfung aller 20 Partitionen (130 MiB) + U-Boot/ART/UBI-Audit
  zte2wrt version                     Version & Zielplattform anzeigen

Optionen (Web-UI):
  --addr string       Localhost-Adresse (Standard: %s; nur Loopback erlaubt)
  --workdir string    Workspace-Ordner für Images, Backups & Logs (Standard: ./zte2wrt-workspace)
  --no-browser        Browser nicht automatisch öffnen
  --report-url string Dienst für anonyme Berichte (leer schaltet sie ab, auch für wizard)

Gemeinsame Live-Optionen für wizard, root, backup und stage1:
  --router string     Router-IP (Standard: 192.168.0.1)
  --local-ip string   LAN-IP dieses PCs (Standard: automatisch erkennen)
  --chk-port int      chkSvr-Port (Standard: 3535)
  --timeout duration  Timeout pro Router-Aktion (Standard: 30m)

Gemeinsame SSH-Optionen für wizard und stage2:
  --ssh-host string   OpenWrt-SSH-Host nach Stage 1 (Standard: 192.168.1.1)
  --ssh-port int      OpenWrt-SSH-Port (Standard: 22)
  --ssh-user string   OpenWrt-SSH-Benutzer (Standard: root)
  --ssh-password str  OpenWrt-SSH-Passwort (bei Erstboot leer)
`, webui.AppVersion, images.TargetOpenWrtVersion, defaultAddr)
		return
	}
	fmt.Fprintf(w, `ZTE2WRT v%s - ZTE MF289F / MF286D -> OpenWrt %s

Usage:
  zte2wrt [options]                   Start the localhost Web UI and open the browser
  zte2wrt wizard [options]            Guided CLI workflow matching the Web UI (--from, --lang en|de)
  zte2wrt root [options] [command]    Run a root command through chkSvr (default: id)
  zte2wrt report [options]            Collect a read-only device support report for GitHub Issues
  zte2wrt backup [options]            Automated 20-partition full backup through chkSvr
  zte2wrt stage1 [options]            Stage 1 preflight or ubi0_0 flash through chkSvr
  zte2wrt stage2 [options]            Stage 2 initramfs inspect or sysupgrade over OpenWrt SSH
  zte2wrt verify-initramfs <file.itb> Pure-Go offline verification (FIT + embedded device identity)
  zte2wrt verify-sysupgrade <file.bin> Pure-Go offline verification (SquashFS + FIT + rootfs headroom)
  zte2wrt audit-backup <backup-dir>   Pure-Go audit of all 20 partitions (130 MiB) + U-Boot/ART/UBI
  zte2wrt version                     Print version and target platform

Web UI options:
  --addr string       Loopback bind address (default: %s; loopback only)
  --workdir string    Workspace directory for images, backups, and logs (default: ./zte2wrt-workspace)
  --no-browser        Do not automatically open the browser
  --report-url string Service for anonymous reports (empty turns them off, also for wizard)

Common stock live options (wizard, root, backup, stage1):
  --router string     Router LAN IP (default: 192.168.0.1)
  --local-ip string   Local PC LAN IP for router callbacks (default: auto-detect)
  --chk-port int      chkSvr TCP port (default: 3535)
  --timeout duration  Timeout per router action (default: 30m)

Common OpenWrt SSH options (wizard, stage2):
  --ssh-host string   OpenWrt SSH host after Stage 1 (default: 192.168.1.1)
  --ssh-port int      OpenWrt SSH port (default: 22)
  --ssh-user string   OpenWrt SSH user (default: root)
  --ssh-password str  OpenWrt SSH password (empty on first boot)
`, webui.AppVersion, images.TargetOpenWrtVersion, defaultAddr)
}

func cmdVerifyInitramfs(args []string, stdout, stderr io.Writer) int {
	lang := detectSystemLang()
	fs := flag.NewFlagSet("verify-initramfs", flag.ContinueOnError)
	fs.SetOutput(stderr)
	allowRamdisk := fs.Bool("allow-ramdisk", false, trLang(lang,
		"Externen FIT ramdisk-Node nur als Warnung statt Fehler behandeln",
		"Treat an external FIT ramdisk node as a warning instead of an error"))
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, trLang(lang,
			"Verwendung: zte2wrt verify-initramfs <openwrt-...-initramfs-zImage.itb>",
			"Usage: zte2wrt verify-initramfs <openwrt-...-initramfs-zImage.itb>"))
		return 2
	}
	rep, err := fit.VerifyInitramfs(fs.Arg(0), *allowRamdisk)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", trLang(lang, "FEHLER", "ERROR"), err)
		return 1
	}
	fmt.Fprintf(stdout, "Image   : %s\n", rep.Path)
	fmt.Fprintf(stdout, "Device  : %s (%s)\n", rep.DeviceID, rep.Board)
	fmt.Fprintf(stdout, trLang(lang,
		"Größe   : %d Bytes (%d UBI LEBs à %d B)\n",
		"Size    : %d bytes (%d UBI LEBs of %d B)\n"),
		rep.Size, rep.NeededLEBs, fit.ExpectedLEBSize)
	if rep.FIT.KernelDescription != "" {
		fmt.Fprintf(stdout, "Kernel  : %s\n", rep.FIT.KernelDescription)
	}
	fmt.Fprintf(stdout, "Config  : %s\n", rep.FIT.DefaultConfig)
	fmt.Fprintf(stdout, "Load/Ent: %v / %v\n", rep.FIT.KernelLoads, rep.FIT.KernelEntries)
	fmt.Fprintf(stdout, "Hashes  : %v (%d verified)\n", rep.FIT.HashAlgos, rep.FIT.VerifiedHashNodes)
	fmt.Fprintf(stdout, "MD5     : %s\n", rep.MD5)
	fmt.Fprintf(stdout, "SHA-256 : %s\n", rep.SHA256)
	for _, w := range rep.Warnings {
		fmt.Fprintf(stdout, "%s : %s\n", trLang(lang, "WARNUNG", "WARNING"), w)
	}
	fmt.Fprintln(stdout, "Status  : PASS")
	return 0
}

func cmdVerifySysupgrade(args []string, stdout, stderr io.Writer) int {
	lang := detectSystemLang()
	fs := flag.NewFlagSet("verify-sysupgrade", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, trLang(lang,
			"Verwendung: zte2wrt verify-sysupgrade <openwrt-...-squashfs-sysupgrade.bin>",
			"Usage: zte2wrt verify-sysupgrade <openwrt-...-squashfs-sysupgrade.bin>"))
		return 2
	}
	rep, err := fit.VerifySysupgrade(fs.Arg(0))
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", trLang(lang, "FEHLER", "ERROR"), err)
		return 1
	}
	fmt.Fprintf(stdout, "Image    : %s\n", rep.Path)
	fmt.Fprintf(stdout, "Board    : %s\n", rep.Board)
	fmt.Fprintf(stdout, "Device   : %s\n", rep.DeviceID)
	fmt.Fprintf(stdout, trLang(lang,
		"Größe    : %d Bytes (%.2f MiB)\n",
		"Size     : %d bytes (%.2f MiB)\n"),
		rep.Size, float64(rep.Size)/1048576.0)
	fmt.Fprintf(stdout, trLang(lang,
		"Kernel   : %d Bytes (md5=%s)\n",
		"Kernel   : %d bytes (md5=%s)\n"),
		rep.KernelSize, rep.KernelMD5)
	fmt.Fprintf(stdout, trLang(lang,
		"Root     : %d Bytes (md5=%s)\n",
		"Root     : %d bytes (md5=%s)\n"),
		rep.RootSize, rep.RootMD5)
	fmt.Fprintf(stdout, "Packages : %s (%d installed; required set verified)\n", rep.RootfsPackageManager, rep.RootfsPackageCount)
	profile, _ := device.ByID(rep.DeviceID)
	fmt.Fprintf(stdout, trLang(lang,
		"Headroom : %.2f MiB frei in mtd%d rootfs (29 MiB)\n",
		"Headroom : %.2f MiB free in mtd%d rootfs (29 MiB)\n"),
		float64(rep.HeadroomBytes)/1048576.0, profile.RootfsMTD)
	if rep.FIT.KernelDescription != "" {
		fmt.Fprintf(stdout, "Version  : %s\n", rep.FIT.KernelDescription)
	}
	fmt.Fprintf(stdout, "FIT      : config=%s load=%v hashes=%v (%d verified)\n", rep.FIT.DefaultConfig, rep.FIT.KernelLoads, rep.FIT.HashAlgos, rep.FIT.VerifiedHashNodes)
	fmt.Fprintf(stdout, "MD5      : %s\n", rep.MD5)
	fmt.Fprintf(stdout, "SHA-256  : %s\n", rep.SHA256)
	fmt.Fprintln(stdout, "Status   : PASS")
	return 0
}

func cmdAuditBackup(args []string, stdout, stderr io.Writer) int {
	lang := detectSystemLang()
	fs := flag.NewFlagSet("audit-backup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, trLang(lang,
			"Verwendung: zte2wrt audit-backup <backup-verzeichnis>",
			"Usage: zte2wrt audit-backup <backup-dir>"))
		return 2
	}
	m, err := backup.VerifyExistingBackupDir(fs.Arg(0))
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", trLang(lang, "FEHLER", "ERROR"), err)
		return 1
	}
	fmt.Fprintf(stdout, "Backup     : %s\n", fs.Arg(0))
	fmt.Fprintf(stdout, "Device     : %s\n", m.DeviceID)
	fmt.Fprintf(stdout, trLang(lang,
		"Partitionen: %d/20 (%d Bytes = 130 MiB)\n",
		"Partitions : %d/20 (%d bytes = 130 MiB)\n"),
		len(m.Partitions), m.TotalBytes)
	fmt.Fprintf(stdout, "U-Boot     : %s\n", m.Audit.UBootBanner)
	fmt.Fprintf(stdout, "Boot check : U-Boot2012.07=%v VDFDE_CPE=%v bootipq=%v\n", m.Audit.IsUBoot201207, m.Audit.IsVodafoneDE, m.Audit.HasBootIPQ)
	fmt.Fprintf(stdout, trLang(lang,
		"0:ART      : valid=%v Variante=%s\n",
		"0:ART      : valid=%v variant=%s\n"),
		m.Audit.ARTValid, m.Audit.HardwareVariant)
	fmt.Fprintf(stdout, "mtd%-2d      : UBI#=%v RawFIT(d00dfeed)=%v\n", m.Audit.RootfsMTD, m.Audit.RootfsHasUBI, m.Audit.RootfsHasRawFIT)
	for _, w := range m.Audit.Warnings {
		fmt.Fprintf(stdout, "%s    : %s\n", trLang(lang, "WARNUNG", "WARNING"), w)
	}
	fmt.Fprintln(stdout, trLang(lang,
		"Status     : PASS (Vollbackup + Offline-Audit bestanden)",
		"Status     : PASS (full backup and offline audit passed)"))
	return 0
}

type stockCLIFlags struct {
	routerIP string
	localIP  string
	chkPort  int
	timeout  time.Duration
}

func addStockCLIFlags(fs *flag.FlagSet) *stockCLIFlags {
	o := &stockCLIFlags{}
	fs.StringVar(&o.routerIP, "router", stockroot.DefaultRouterIP, "Router LAN IP")
	fs.StringVar(&o.localIP, "local-ip", "", "Local LAN IP used for router callbacks")
	fs.IntVar(&o.chkPort, "chk-port", stockroot.DefaultChkSvrPort, "chkSvr TCP port")
	fs.DurationVar(&o.timeout, "timeout", 30*time.Minute, "Timeout per router action")
	return o
}

func (o *stockCLIFlags) client() *stockroot.Client {
	return stockroot.NewClient(o.clientConfig())
}

// Limit the initial read-only check independently of backup and write times.
func (o *stockCLIFlags) checkRouter(ctx context.Context, client stockroot.Executor) (*stockroot.ProbeReport, error) {
	limit := 45 * time.Second
	if o.timeout > 0 && o.timeout < limit {
		limit = o.timeout
	}
	checkCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	rep, err := client.Probe(checkCtx)
	if checkCtx.Err() != nil {
		return nil, checkCtx.Err()
	}
	return rep, err
}

func (o *stockCLIFlags) probeStockTarget(ctx context.Context, lang string, client *stockroot.Client, stderr io.Writer) (*stockroot.ProbeReport, error) {
	rep, err := o.checkRouter(ctx, client)
	if err != nil {
		return nil, err
	}
	if rep.VerifiedFirmware {
		fmt.Fprintf(stderr, trLang(lang,
			"[zte2wrt] %s bei %s bestätigt: %s\n",
			"[zte2wrt] Confirmed %s at %s: %s\n"),
			rep.Firmware, rep.RouterIP, rep.Identity)
		if stockroot.IsMF286DNordicB14(rep.Firmware) {
			fmt.Fprintln(stderr, trLang(lang,
				"[zte2wrt] Hinweis zum MF286D-Modem: ZTE2WRT lässt die Modemfirmware unverändert. Mit Nordic B14 ist unter OpenWrt ein QMI-Problem bekannt; empfohlen wird Nordic B12. Siehe "+stockroot.MF286DModemWikiURL,
				"[zte2wrt] MF286D modem note: ZTE2WRT leaves the modem firmware unchanged. Nordic B14 has a known QMI issue under OpenWrt; Nordic B12 is recommended instead. See "+stockroot.MF286DModemWikiURL))
		}
	} else {
		fmt.Fprintf(stderr, trLang(lang,
			"[zte2wrt] WARNUNG: Ungetestete Firmware %q bei %s (%s); fahre mit exakten Geräteprofil-/MTD-/UBI-/FIT-Prüfungen fort\n",
			"[zte2wrt] WARNING: untested firmware %q at %s (%s); continuing with exact device-profile/MTD/UBI/FIT checks\n"),
			rep.Firmware, rep.RouterIP, rep.Identity)
	}
	return rep, nil
}

func emitCLISupportReport(ctx context.Context, lang string, runner transport.Runner, probeRep *stockroot.ProbeReport, saveDir, trigger, failureReason string, stdout, stderr io.Writer) {
	if ctx.Err() != nil || runner == nil {
		return
	}
	collectCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	opts := support.CollectOptions{
		FlasherVersion: webui.AppVersion,
		Trigger:        trigger,
		FailureReason:  failureReason,
	}
	if probeRep != nil {
		opts.Firmware = probeRep.Firmware
		opts.VerifiedFirmware = probeRep.VerifiedFirmware
	}
	sr, err := support.Collect(collectCtx, runner, opts)
	if err != nil {
		fmt.Fprintf(stderr, trLang(lang,
			"[zte2wrt] Hinweis: Support-Bericht konnte nicht gesammelt werden: %v\n",
			"[zte2wrt] Note: could not collect device support report: %v\n"), err)
		return
	}
	if saveDir != "" {
		if savedPath, saveErr := support.SaveToWorkspace(saveDir, sr); saveErr == nil {
			fmt.Fprintf(stderr, trLang(lang,
				"[zte2wrt] Read-only-Support-Bericht gespeichert unter: %s\n",
				"[zte2wrt] Read-only support report saved to: %s\n"), savedPath)
		}
	}
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, trLang(lang,
		"=== Gerätebericht zum Kopieren für ein GitHub-Issue (nur lesend, ohne MAC/IMEI/ART) ===",
		"=== Copyable device report for a GitHub issue (read-only, excludes MAC/IMEI/ART) ==="))
	fmt.Fprint(stdout, sr.Markdown)
	fmt.Fprintln(stdout, "=======================================================================================")
	fmt.Fprintf(stderr, trLang(lang,
		"[zte2wrt] GitHub-Issue erstellen: %s\n",
		"[zte2wrt] Open GitHub issue: %s\n"), sr.IssueURL)
}

func cmdReport(args []string, stdout, stderr io.Writer) int {
	lang := detectSystemLang()
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	fs.SetOutput(stderr)
	o := addStockCLIFlags(fs)
	outPath := fs.String("output", "", "Write Markdown report to file instead of stdout")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, trLang(lang,
			"Verwendung: zte2wrt report [--output device-support-report.md] [Live-Optionen]",
			"Usage: zte2wrt report [--output device-support-report.md] [live options]"))
		return 2
	}
	client := o.client()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	probeRep, err := o.probeStockTarget(ctx, lang, client, stderr)
	if err != nil {
		fmt.Fprintf(stderr, trLang(lang,
			"FEHLER: Zielprüfung: %v\n",
			"ERROR: target check: %v\n"), err)
		return 1
	}
	sr, err := support.Collect(ctx, client, support.CollectOptions{
		FlasherVersion:   webui.AppVersion,
		Trigger:          "manual",
		Firmware:         probeRep.Firmware,
		VerifiedFirmware: probeRep.VerifiedFirmware,
	})
	if err != nil {
		fmt.Fprintf(stderr, trLang(lang,
			"FEHLER: Support-Bericht: %v\n",
			"ERROR: support report: %v\n"), err)
		return 1
	}
	if *outPath != "" {
		if err := os.WriteFile(*outPath, []byte(sr.Markdown), 0600); err != nil {
			fmt.Fprintf(stderr, trLang(lang,
				"FEHLER: Datei schreiben: %v\n",
				"ERROR: write report file: %v\n"), err)
			return 1
		}
		fmt.Fprintf(stderr, trLang(lang,
			"[zte2wrt] Support-Bericht gespeichert: %s\n",
			"[zte2wrt] Support report saved: %s\n"), *outPath)
	} else {
		fmt.Fprint(stdout, sr.Markdown)
	}
	fmt.Fprintf(stderr, trLang(lang,
		"[zte2wrt] GitHub-Issue erstellen: %s\n",
		"[zte2wrt] Open GitHub issue: %s\n"), sr.IssueURL)
	return 0
}

func cmdRoot(args []string, stdout, stderr io.Writer) int {
	lang := detectSystemLang()
	fs := flag.NewFlagSet("root", flag.ContinueOnError)
	fs.SetOutput(stderr)
	o := addStockCLIFlags(fs)
	var outputPath string
	fs.StringVar(&outputPath, "o", "", "Write binary-safe router output to this file")
	fs.StringVar(&outputPath, "output", "", "Write binary-safe router output to this file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 1 {
		fmt.Fprintln(stderr, trLang(lang,
			"Verwendung: zte2wrt root [Optionen] ['shell befehl']",
			"Usage: zte2wrt root [options] ['shell command']"))
		return 2
	}
	command := "id"
	if fs.NArg() == 1 {
		command = fs.Arg(0)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client := o.client()
	firmware, err := client.ReadParameter(ctx, "cr_version")
	if err != nil {
		fmt.Fprintf(stderr, trLang(lang,
			"FEHLER: Zielprüfung: %v\n",
			"ERROR: target check: %v\n"), err)
		return 1
	}
	if !stockroot.IsVerifiedFirmware(firmware) {
		fmt.Fprintf(stderr, trLang(lang,
			"[zte2wrt] WARNUNG: Ungetestete Firmware %q; fahre mit strikten Profilprüfungen fort\n",
			"[zte2wrt] WARNING: untested firmware %q; continuing with strict profile checks\n"),
			firmware)
	}

	var (
		res    *transport.ShellResult
		runErr error
	)
	if outputPath != "" {
		var outFile *os.File
		outFile, err = os.OpenFile(outputPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
		if err != nil {
			fmt.Fprintf(stderr, trLang(lang,
				"FEHLER: Ausgabedatei: %v\n",
				"ERROR: output file: %v\n"), err)
			return 1
		}
		res, runErr = client.Stream(ctx, command, outFile)
		if closeErr := outFile.Close(); runErr == nil {
			runErr = closeErr
		}
	} else {
		res, runErr = client.StreamCombined(ctx, command, stdout)
	}
	if runErr != nil {
		fmt.Fprintf(stderr, trLang(lang,
			"FEHLER: chkSvr-Root-Befehl: %v\n",
			"ERROR: chkSvr root command: %v\n"), runErr)
		return 1
	}
	fmt.Fprintf(stderr, trLang(lang,
		"[zte2wrt] %d Bytes verifiziert, sha256=%s, Router-Exit=%d\n",
		"[zte2wrt] verified %d bytes, sha256=%s, router exit=%d\n"),
		res.Bytes, res.SHA256, res.ExitCode)
	return res.ExitCode
}

func cmdBackup(args []string, stdout, stderr io.Writer) int {
	lang := detectSystemLang()
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	o := addStockCLIFlags(fs)
	dir := fs.String("dir", "./backup-mtd00-mtd19", "Backup directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, trLang(lang,
			"Verwendung: zte2wrt backup [--dir backup-mtd00-mtd19] [Live-Optionen]",
			"Usage: zte2wrt backup [--dir backup-mtd00-mtd19] [live options]"))
		return 2
	}
	client := o.client()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	probeRep, err := o.probeStockTarget(ctx, lang, client, stderr)
	if err != nil {
		fmt.Fprintf(stderr, trLang(lang,
			"FEHLER: Zielprüfung: %v\n",
			"ERROR: target check: %v\n"), err)
		return 1
	}
	manifest, err := backup.RunRelayBackup(ctx, client, o.localIP, o.routerIP, *dir,
		func(p backup.Progress) { fmt.Fprintln(stderr, p.Message) },
		func(line string) { fmt.Fprintln(stderr, line) },
	)
	if err != nil {
		fmt.Fprintf(stderr, trLang(lang,
			"FEHLER: Vollbackup: %v\n",
			"ERROR: full backup: %v\n"), err)
		emitCLISupportReport(ctx, lang, client, probeRep, filepath.Dir(*dir), "backup", err.Error(), stdout, stderr)
		return 1
	}
	fmt.Fprintf(stdout, "Backup     : %s\n", *dir)
	fmt.Fprintf(stdout, "Device     : %s\n", manifest.DeviceID)
	fmt.Fprintf(stdout, trLang(lang,
		"Partitionen: 20/20 (%d Bytes = 130 MiB)\n",
		"Partitions : 20/20 (%d bytes = 130 MiB)\n"),
		manifest.TotalBytes)
	fmt.Fprintf(stdout, "U-Boot     : %s\n", manifest.Audit.UBootBanner)
	fmt.Fprintf(stdout, trLang(lang,
		"0:ART      : valid=%v Variante=%s\n",
		"0:ART      : valid=%v variant=%s\n"),
		manifest.Audit.ARTValid, manifest.Audit.HardwareVariant)
	fmt.Fprintf(stdout, "mtd%-2d      : UBI#=%v RawFIT=%v\n", manifest.Audit.RootfsMTD, manifest.Audit.RootfsHasUBI, manifest.Audit.RootfsHasRawFIT)
	fmt.Fprintln(stdout, trLang(lang,
		"Status     : PASS (Vollbackup + Offline-Audit bestanden)",
		"Status     : PASS (full backup and offline audit passed)"))
	return 0
}

func printStage1RollbackGuidance(w io.Writer, lang string, res *stage1.Result) {
	if res == nil {
		return
	}
	switch res.Status {
	case stage1.StatusRollbackVerifiedOK:
		fmt.Fprintln(w)
		fmt.Fprintln(w, trLang(lang,
			"=== Automatischer Rollback erfolgreich (Originalfirmware wiederhergestellt) ===",
			"=== Automatic rollback succeeded (stock firmware restored) ==="))
		fmt.Fprintln(w, trLang(lang,
			"  1. Dein Router ist sicher: Der Original-Kernel (ubi0_0) wurde Byte-für-Byte aus dem RAM",
			"  1. Your router is safe: the stock kernel (ubi0_0) was restored byte-for-byte from RAM"))
		fmt.Fprintln(w, trLang(lang,
			"     wiederhergestellt und geprüft (ursprüngliche LEB-Zahl, MD5, upd_marker=0, corrupted=0). ubi0_1 wurde ebenfalls geprüft.",
			"     and verified (original LEB count, MD5, upd_marker=0, corrupted=0). Stock rootfs (ubi0_1) was verified too."))
		if res.StockBackupMD5 != "" {
			fmt.Fprintf(w, trLang(lang,
				"     Wiederhergestellte Kernel-MD5: %s\n",
				"     Restored stock kernel MD5: %s\n"), res.StockBackupMD5)
		}
		fmt.Fprintln(w, trLang(lang,
			"  2. Ursache prüfen, bevor du es erneut versuchst:",
			"  2. Investigate before retrying:"))
		fmt.Fprintln(w, "     ./zte2wrt root 'ubinfo -a; dmesg | tail -n 40'")
		fmt.Fprintln(w, trLang(lang,
			"  3. Um auf Stock-Firmware zu bleiben, kannst du den Router normal weiterverwenden oder neu starten.",
			"  3. To stay on stock firmware, you can keep using the router normally or reboot it cleanly."))
		fmt.Fprintln(w, trLang(lang,
			"  4. Die RAM-Sicherung schützt vor einem zweiten Versuch im selben Boot (Exit 35). Nicht löschen.",
			"  4. The RAM backup blocks another attempt in this boot (exit 35). Do not delete it."))
		fmt.Fprintln(w, trLang(lang,
			"     Nur nach bestätigtem Rollback und geklärter Ursache für einen neuen Versuch sauber in die Originalfirmware starten. Dann Preflight und freie LEBs erneut prüfen.",
			"     Retry only after a verified rollback and after resolving the cause. Boot the stock firmware cleanly, then repeat the preflight and check free LEBs."))
		fmt.Fprintln(w, trLang(lang,
			"     GitHub-Issues: https://github.com/synistr/zte-openwrt-flasher/issues",
			"     GitHub issues: https://github.com/synistr/zte-openwrt-flasher/issues"))
		fmt.Fprintln(w, trLang(lang,
			"     OpenWrt-Forum / Live-Chat (Matrix/IRC): https://forum.openwrt.org/ | https://openwrt.org/contact",
			"     OpenWrt Forum / live chat (Matrix/IRC): https://forum.openwrt.org/ | https://openwrt.org/contact"))
		fmt.Fprintln(w, trLang(lang,
			"     Oder Logs zusammen mit dem erkannten Geräteprofil auswerten und jeden Schreibbefehl selbst prüfen.",
			"     Or review the logs with the detected device profile and verify every write command yourself."))
	case stage1.StatusCriticalRollbackFailed:
		fmt.Fprintln(w)
		fmt.Fprintln(w, trLang(lang,
			"=== KRITISCH: Automatischer Rollback fehlgeschlagen — ROUTER NICHT NEU STARTEN! ===",
			"=== CRITICAL: Automatic rollback failed — DO NOT REBOOT OR UNPLUG POWER! ==="))
		fmt.Fprintln(w, trLang(lang,
			"  1. Lass den Router eingeschaltet! /tmp/stock_kernel_backup.bin liegt im RAM und geht bei Neustart verloren.",
			"  1. Keep the router powered on! /tmp/stock_kernel_backup.bin lives in RAM and is lost on reboot."))
		fmt.Fprintln(w, trLang(lang,
			"  2. Stelle zuerst die ursprüngliche Kernel-LEB-Zahl wieder her und schreibe erst danach das RAM-Backup:",
			"  2. Restore the original kernel LEB allocation first, and only then write the RAM backup:"))
		if res.OriginalKernelLEBs > 0 {
			fmt.Fprintf(w, "     ./zte2wrt root 'ubirsvol /dev/ubi0 -N kernel -S %d && ubiupdatevol /dev/ubi0_0 /tmp/stock_kernel_backup.bin && sync && printf \"LEBs=\" && cat /sys/class/ubi/ubi0_0/reserved_ebs && printf \"upd_marker/corrupted=\" && cat /sys/class/ubi/ubi0_0/upd_marker /sys/class/ubi/ubi0_0/corrupted && head -c \"$(wc -c < /tmp/stock_kernel_backup.bin)\" /dev/ubi0_0 | md5sum && ubinfo -a'\n", res.OriginalKernelLEBs)
		} else {
			fmt.Fprintln(w, trLang(lang,
				"     Die ursprüngliche LEB-Zahl fehlt im Ergebnis. Nicht blind schreiben: im PREFLIGHT_OK-Log kernel(<N> LEBs) ermitteln und zuerst ubirsvol mit exakt N ausführen.",
				"     The original LEB count is missing from this result. Do not write blindly: find kernel(<N> LEBs) in the PREFLIGHT_OK log and run ubirsvol with exactly N first."))
		}
		fmt.Fprintln(w, trLang(lang,
			"  3. LEB-Zahl, Backup-MD5, upd_marker=0, corrupted=0 und der unveränderte ubi_rootfs-Zustand müssen übereinstimmen.",
			"  3. The LEB count, backup MD5, upd_marker=0, corrupted=0, and unchanged ubi_rootfs state must all match."))
		if res.StockBackupMD5 != "" {
			fmt.Fprintf(w, trLang(lang,
				"     Erwartete Stock-Kernel-MD5: %s\n",
				"     Expected stock kernel MD5: %s\n"), res.StockBackupMD5)
		}
		fmt.Fprintln(w, trLang(lang,
			"  4. Falls auch die manuelle Wiederherstellung fehlschlägt: Router anlassen, Logs sichern und Hilfe holen (3,3-V-UART bleibt als letzte Option):",
			"  4. If manual restore still fails: leave the router powered on, save the logs, and get help (3.3 V UART remains the final recovery path):"))
		fmt.Fprintln(w, trLang(lang,
			"     GitHub-Issues: https://github.com/synistr/zte-openwrt-flasher/issues",
			"     GitHub issues: https://github.com/synistr/zte-openwrt-flasher/issues"))
		fmt.Fprintln(w, trLang(lang,
			"     OpenWrt-Forum / Live-Chat (Matrix/IRC): https://forum.openwrt.org/ | https://openwrt.org/contact",
			"     OpenWrt Forum / live chat (Matrix/IRC): https://forum.openwrt.org/ | https://openwrt.org/contact"))
		fmt.Fprintln(w, trLang(lang,
			"     Oder Logs und erkanntes Geräteprofil gemeinsam auswerten; jeden Schreibbefehl und sein Ziel selbst prüfen.",
			"     Or review the logs together with the detected device profile; verify every write command and target yourself."))
	case stage1.StatusCriticalUBIState:
		fmt.Fprintln(w)
		fmt.Fprintln(w, trLang(lang,
			"=== KRITISCH: UBI-Zustand nach dem Schreiben nicht vollständig bestätigt — NICHT NEU STARTEN! ===",
			"=== CRITICAL: UBI state was not fully confirmed after the write — DO NOT REBOOT! ==="))
		fmt.Fprintln(w, trLang(lang,
			"  Den Stock-Kernel nicht blind zurückschreiben. Router eingeschaltet lassen, 'ubinfo -a' und dmesg sichern und den Zustand zuerst prüfen.",
			"  Do not blindly restore the stock kernel. Keep the router powered on, capture 'ubinfo -a' and dmesg, and inspect the state first."))
	}
}

func runCLIStage1(ctx context.Context, client *stockroot.Client, o *stockCLIFlags, mode string, image *fit.InitramfsReport, stdout, stderr io.Writer) (*stage1.Result, error) {
	res, err := stage1.RunRelay(ctx, client, o.localIP, o.routerIP, mode, image.Path, image.MD5, func(line string) {
		fmt.Fprintln(stderr, line)
	})
	if res != nil {
		if strings.TrimSpace(res.RawOutput) != "" {
			fmt.Fprint(stdout, res.RawOutput)
			if !strings.HasSuffix(res.RawOutput, "\n") {
				fmt.Fprintln(stdout)
			}
		}
		for _, warn := range res.Warnings {
			fmt.Fprintf(stderr, "%s: %s\n", trLang(detectSystemLang(), "WARNUNG", "WARNING"), warn)
		}
		fmt.Fprintf(stderr, "Stage 1 %s: exit=%d status=%s: %s\n", mode, res.ExitCode, res.Status, res.Summary)
	}
	return res, err
}

func cmdStage1(args []string, stdout, stderr io.Writer) int {
	lang := detectSystemLang()
	fs := flag.NewFlagSet("stage1", flag.ContinueOnError)
	fs.SetOutput(stderr)
	o := addStockCLIFlags(fs)
	mode := fs.String("mode", stage1.ModePreflight, "preflight or execute")
	imagePath := fs.String("image", "", "Verified OpenWrt initramfs-zImage.itb")
	backupDir := fs.String("backup-dir", "./backup-mtd00-mtd19", "Verified full backup directory")
	confirm := fs.Bool("confirm", false, "Confirm the Stage 1 write when --mode=execute")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || *imagePath == "" || (*mode != stage1.ModePreflight && *mode != stage1.ModeExecute) {
		fmt.Fprintln(stderr, trLang(lang,
			"Verwendung: zte2wrt stage1 --image openwrt-...-initramfs-zImage.itb [--backup-dir dir] [--mode preflight|execute] [--confirm] [Live-Optionen]",
			"Usage: zte2wrt stage1 --image openwrt-...-initramfs-zImage.itb [--backup-dir dir] [--mode preflight|execute] [--confirm] [live options]"))
		return 2
	}
	if *mode == stage1.ModeExecute && !*confirm {
		fmt.Fprintln(stderr, trLang(lang,
			"FEHLER: --mode=execute benötigt zusätzlich --confirm. Es wird nicht automatisch neu gestartet.",
			"ERROR: --mode=execute also requires --confirm. The router will not reboot automatically."))
		return 2
	}
	image, err := fit.VerifyInitramfs(*imagePath, false)
	if err != nil {
		fmt.Fprintf(stderr, "%s: initramfs: %v\n", trLang(lang, "FEHLER", "ERROR"), err)
		return 1
	}
	if _, err := backup.VerifyExistingBackupDirForProfile(*backupDir, image.DeviceID); err != nil {
		fmt.Fprintf(stderr, trLang(lang,
			"FEHLER: Verifiziertes Vollbackup erforderlich: %v\n",
			"ERROR: verified full backup required: %v\n"), err)
		return 1
	}
	client := o.client()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	probeRep, err := o.probeStockTarget(ctx, lang, client, stderr)
	if err != nil {
		fmt.Fprintf(stderr, trLang(lang,
			"FEHLER: Zielprüfung: %v\n",
			"ERROR: target check: %v\n"), err)
		return 1
	}

	if err := device.CheckStockModel(image.DeviceID, probeRep.DeviceID, probeRep.Firmware); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", trLang(lang, "FEHLER", "ERROR"), err)
		return 1
	}
	preflight, err := runCLIStage1(ctx, client, o, stage1.ModePreflight, image, stdout, stderr)
	if err != nil {
		fmt.Fprintf(stderr, trLang(lang,
			"FEHLER: Stage-1-Preflight: %v\n",
			"ERROR: Stage 1 preflight: %v\n"), err)
		return 1
	}
	if preflight.Status != stage1.StatusPreflightOK {
		emitCLISupportReport(ctx, lang, client, probeRep, filepath.Dir(*backupDir), "stage1-preflight", preflight.Summary, stdout, stderr)
		return 1
	}
	if *mode == stage1.ModePreflight {
		return 0
	}

	result, err := runCLIStage1(ctx, client, o, stage1.ModeExecute, image, stdout, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "%s: Stage 1: %v\n", trLang(lang, "FEHLER", "ERROR"), err)
		return 1
	}
	if result.Status != stage1.StatusStage1VerifiedOK {
		printStage1RollbackGuidance(stderr, lang, result)
		return 1
	}
	fmt.Fprintln(stdout, trLang(lang,
		"STAGE1_VERIFIED_OK. Jetzt manuell auf dem Router ausführen: sync && reboot",
		"STAGE1_VERIFIED_OK. Now run manually on the router: sync && reboot"))
	return 0
}

func stage2BlockReason(lang string, inspect *stage2.InitramfsInspectReport) string {
	if msg := strings.Join(inspect.Errors, "; "); msg != "" {
		return msg
	}
	if inspect.HasOverlay {
		return trLang(lang, "Permanentes OpenWrt läuft bereits. Das Overlay ist eingehängt.", "Permanent OpenWrt is already running with the overlay mounted.")
	}
	return trLang(lang, "Das Initramfs konnte nicht bestätigt werden.", "Could not confirm an initramfs boot.")
}

func reportStage2Inspection(lang string, inspect *stage2.InitramfsInspectReport, image *fit.SysupgradeReport, inspectOnly bool, stdout, stderr io.Writer) bool {
	fmt.Fprintf(stdout, "OpenWrt    : %s (%s)\n", inspect.OpenWrtRelease, inspect.OpenWrtTarget)
	fmt.Fprintf(stdout, "Initramfs  : %v (overlay=%v)\n", inspect.IsInitramfs, inspect.HasOverlay)
	fmt.Fprintf(stdout, "Device     : %s (%s)\n", inspect.DeviceID, inspect.Board)
	fmt.Fprintf(stdout, "MTD/UBI    : mtd_valid=%v ubi0=mtd%d expected=mtd%d match=%v bad_pebs=%d avail_lebs=%d\n",
		inspect.MTDValid, inspect.UBI0MTDNum, inspect.RootfsMTD, inspect.UBI0OnRootfs, inspect.BadPEBs, inspect.AvailLEBs)
	fmt.Fprintf(stdout, "Hardware   : radios=%d modem_wdm=%v modem_usb_match=%v\n",
		len(inspect.Radios), inspect.HasModemWDM, inspect.ModemUSBMatch)
	for _, w := range inspect.Warnings {
		fmt.Fprintf(stderr, "%s: %s\n", trLang(lang, "WARNUNG", "WARNING"), w)
	}
	if !inspect.ReadyForStage2 {
		fmt.Fprintf(stderr, trLang(lang,
			"FEHLER: Router nicht bereit für Stage 2: %s\n",
			"ERROR: router not ready for Stage 2: %s\n"),
			stage2BlockReason(lang, inspect))
		return false
	}
	if image != nil {
		if err := inspect.CheckImage(image); err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", trLang(lang, "FEHLER", "ERROR"), err)
			return false
		}
	}
	if inspectOnly {
		fmt.Fprintln(stdout, "STAGE2_INSPECT_OK")
	}
	return true
}

func cmdStage2(args []string, stdout, stderr io.Writer) int {
	lang := detectSystemLang()
	fs := flag.NewFlagSet("stage2", flag.ContinueOnError)
	fs.SetOutput(stderr)
	mode := fs.String("mode", "inspect", "inspect (read-only) or execute")
	imagePath := fs.String("image", "", "Verified OpenWrt squashfs-sysupgrade.bin (required for execute)")
	confirm := fs.Bool("confirm", false, "Confirm permanent Stage 2 sysupgrade when --mode=execute")
	sshHost := fs.String("ssh-host", "192.168.1.1", "OpenWrt SSH host")
	sshPort := fs.Int("ssh-port", 22, "OpenWrt SSH port")
	sshUser := fs.String("ssh-user", "root", "OpenWrt SSH user")
	sshPassword := fs.String("ssh-password", "", "OpenWrt SSH password, normally empty on first boot")
	timeout := fs.Duration("timeout", 5*time.Minute, "Command timeout for SSH operations")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || (*mode != "inspect" && *mode != "execute") {
		fmt.Fprintln(stderr, trLang(lang,
			"Verwendung: zte2wrt stage2 [--mode inspect|execute] [--image openwrt-...-squashfs-sysupgrade.bin] [--confirm] [--ssh-host 192.168.1.1]",
			"Usage: zte2wrt stage2 [--mode inspect|execute] [--image openwrt-...-squashfs-sysupgrade.bin] [--confirm] [--ssh-host 192.168.1.1]"))
		return 2
	}
	if *mode == "execute" {
		if *imagePath == "" {
			fmt.Fprintln(stderr, trLang(lang,
				"FEHLER: --mode=execute benötigt --image <openwrt-...-squashfs-sysupgrade.bin>.",
				"ERROR: --mode=execute requires --image <openwrt-...-squashfs-sysupgrade.bin>."))
			return 2
		}
		if !*confirm {
			fmt.Fprintln(stderr, trLang(lang,
				"FEHLER: --mode=execute benötigt zusätzlich --confirm.",
				"ERROR: --mode=execute also requires --confirm."))
			return 2
		}
	}
	var image *fit.SysupgradeReport
	if *imagePath != "" {
		var err error
		image, err = fit.VerifySysupgrade(*imagePath)
		if err != nil {
			fmt.Fprintf(stderr, trLang(lang,
				"FEHLER: Offline-Prüfung sysupgrade: %v\n",
				"ERROR: offline sysupgrade verification: %v\n"), err)
			return 1
		}
		fmt.Fprintf(stderr, trLang(lang,
			"[stage2] sysupgrade offline geprüft: %s (board=%s, headroom=%.2f MiB, md5=%s)\n",
			"[stage2] sysupgrade verified offline: %s (board=%s, headroom=%.2f MiB, md5=%s)\n"),
			image.Path, image.Board, float64(image.HeadroomBytes)/1048576.0, image.MD5)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	exec := transport.NewSSHRunner(transport.SSHConfig{
		Host:           *sshHost,
		Port:           *sshPort,
		User:           *sshUser,
		Password:       *sshPassword,
		ConnectTimeout: 10 * time.Second,
		CommandTimeout: *timeout,
	})
	inspect, err := stage2.InspectInitramfs(ctx, exec, func(msg string) {
		fmt.Fprintf(stderr, "[stage2] %s\n", msg)
	})
	if err != nil {
		fmt.Fprintf(stderr, trLang(lang,
			"FEHLER: initramfs-Prüfung über SSH: %v\n",
			"ERROR: initramfs SSH inspection: %v\n"), err)
		return 1
	}
	if !reportStage2Inspection(lang, inspect, image, *mode == "inspect", stdout, stderr) {
		return 1
	}
	if *mode == "inspect" {
		return 0
	}

	res, err := stage2.ExecuteSelectedSysupgrade(ctx, exec, image,
		func(sent, total int64) {
			if total > 0 && sent == total {
				fmt.Fprintf(stderr, trLang(lang,
					"[stage2] Upload fertig: %d Bytes\n",
					"[stage2] Upload complete: %d bytes\n"), total)
			}
		},
		func(msg string) {
			fmt.Fprintf(stderr, "[stage2] %s\n", msg)
		},
	)
	if err != nil {
		fmt.Fprintf(stderr, "%s: Stage 2 sysupgrade: %v\n", trLang(lang, "FEHLER", "ERROR"), err)
		return 1
	}
	if !res.FlashInitiated {
		fmt.Fprintln(stderr, trLang(lang,
			"FEHLER: sysupgrade wurde nicht gestartet.",
			"ERROR: sysupgrade was not initiated."))
		return 1
	}
	fmt.Fprintln(stdout, trLang(lang,
		"STAGE2_SYSUPGRADE_STARTED. Strom NICHT trennen! Einige Minuten warten, danach mit 'zte2wrt wizard --from postinstall' prüfen.",
		"STAGE2_SYSUPGRADE_STARTED. Do NOT unplug power! Allow several minutes, then verify with 'zte2wrt wizard --from postinstall'."))
	return 0
}

func validateLoopbackAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid address %q (expected host:port, e.g. 127.0.0.1:18289): %w", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("for safety, the Web UI may only bind to loopback (127.0.0.1, ::1, or localhost), not %q", host)
	}
	return nil
}

// defaultWorkDir is ./zte2wrt-workspace. A workspace from a release before the
// rename (./mf289f-workspace) stays in use, so its backups and progress are found.
func defaultWorkDir() string {
	const current, legacy = "./zte2wrt-workspace", "./mf289f-workspace"
	if _, err := os.Stat(current); err != nil {
		if fi, err := os.Stat(legacy); err == nil && fi.IsDir() {
			return legacy
		}
	}
	return current
}

func cmdServe(args []string, stdout, stderr io.Writer) int {
	lang := detectSystemLang()
	fs := flag.NewFlagSet("zte2wrt", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { printUsage(stderr) }

	addr := fs.String("addr", defaultAddr, "Localhost bind address")
	workDir := fs.String("workdir", defaultWorkDir(), "Workspace directory for images, backups, and logs")
	noBrowser := fs.Bool("no-browser", false, "Do not automatically open the browser")
	reportURL := fs.String("report-url", report.DefaultURL, "Service for anonymous reports (empty turns them off)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if err := validateLoopbackAddr(*addr); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", trLang(lang, "FEHLER", "ERROR"), err)
		return 2
	}

	absWork, err := filepath.Abs(*workDir)
	if err != nil {
		fmt.Fprintf(stderr, trLang(lang,
			"FEHLER: Workspace-Pfad ungültig: %v\n",
			"ERROR: invalid workspace path: %v\n"), err)
		return 1
	}

	state, err := webui.NewAppState(absWork)
	if err != nil {
		fmt.Fprintf(stderr, trLang(lang,
			"FEHLER: Workspace konnte nicht initialisiert werden: %v\n",
			"ERROR: failed to initialize workspace: %v\n"), err)
		return 1
	}
	defer state.Close()

	srvHandler, err := webui.NewServer(state)
	if err != nil {
		fmt.Fprintf(stderr, trLang(lang,
			"FEHLER: Web-UI konnte nicht initialisiert werden: %v\n",
			"ERROR: failed to initialize Web UI: %v\n"), err)
		return 1
	}
	srvHandler.ReportURL = strings.TrimSpace(*reportURL)

	ln, err := net.Listen("tcp", *addr)
	if err != nil && *addr == defaultAddr {
		// Fall back cleanly to an ephemeral loopback port if 18289 is already occupied
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		fmt.Fprintf(stderr, trLang(lang,
			"FEHLER: Konnte Port %s nicht öffnen: %v\n",
			"ERROR: failed to listen on %s: %v\n"), *addr, err)
		return 1
	}

	httpSrv := &http.Server{
		Handler:           srvHandler,
		ReadHeaderTimeout: 15 * time.Second,
	}

	uiURL := "http://" + ln.Addr().String()
	fmt.Fprintf(stdout, "=================================================================\n")
	fmt.Fprintf(stdout, "  ZTE2WRT - ZTE MF289F / MF286D -> OpenWrt %s (v%s)\n", images.TargetOpenWrtVersion, webui.AppVersion)
	fmt.Fprintf(stdout, "  Web UI    : %s\n", uiURL)
	fmt.Fprintf(stdout, "  Workspace : %s\n", absWork)
	fmt.Fprint(stdout, trLang(lang,
		"  Beenden   : Strg+C\n",
		"  Stop      : Ctrl+C\n"))
	fmt.Fprintf(stdout, "=================================================================\n")

	errCh := make(chan error, 1)
	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	if !*noBrowser {
		go openBrowser(uiURL)
	}

	sigCh := make(chan os.Signal, 1)
	// SIGHUP: the terminal window was closed.
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)

	select {
	case sig := <-sigCh:
		fmt.Fprintf(stdout, trLang(lang,
			"\nSignal %v empfangen — fahre Web-UI und aktive Relays sauber herunter...\n",
			"\nReceived signal %v — shutting down Web UI and active relays cleanly...\n"), sig)
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
		// A report the user left ticked goes out now; keep this short.
		reportCtx, cancelReport := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancelReport()
		if url := srvHandler.SendPendingReports(reportCtx, lang == "en"); url != "" {
			fmt.Fprintf(stdout, trLang(lang,
				"Firmware-Name und Partitionstabelle anonym gesendet: %s\n",
				"Firmware name and partition table sent anonymously: %s\n"), url)
		}
		return 0
	case err := <-errCh:
		if err != nil {
			fmt.Fprintf(stderr, trLang(lang,
				"HTTP-Server-Fehler: %v\n",
				"HTTP server error: %v\n"), err)
			return 1
		}
		return 0
	}
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return
		}
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}
