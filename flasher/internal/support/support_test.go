package support

import (
	"context"
	"io"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/transport"
)

type fakeRunner struct {
	stdout string
	stderr string
	err    error
	last   string
}

func (f *fakeRunner) Mode() string { return "mock-chksvr" }
func (f *fakeRunner) Run(_ context.Context, cmd string) (*transport.ShellResult, error) {
	f.last = cmd
	if f.err != nil {
		return nil, f.err
	}
	return &transport.ShellResult{Stdout: f.stdout, Stderr: f.stderr, ExitCode: 0}, nil
}
func (f *fakeRunner) Stream(_ context.Context, _ string, _ io.Writer) (*transport.ShellResult, error) {
	return &transport.ShellResult{}, nil
}

func TestSanitizeTextRedactsMACAndSecrets(t *testing.T) {
	in := "console=ttyMSM0,115200n8 mac AA:BB:CC:DD:EE:FF ethaddr=11-22-33-44-55-66 androidboot.serialno=ZTE12345678 imei=861234567890123 mtd17: 01d00000 00020000 \"rootfs\" d00dfeed"
	got := SanitizeText(in)
	for _, forbidden := range []string{"AA:BB:CC:DD:EE:FF", "ZTE12345678", "861234567890123", "11-22-33-44-55-66"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("expected %q to be redacted in %q", forbidden, got)
		}
	}
	for _, keep := range []string{"console=ttyMSM0,115200n8", "01d00000", "d00dfeed", "<REDACTED_MAC>", "<REDACTED>"} {
		if !strings.Contains(got, keep) {
			t.Fatalf("expected %q to be preserved in %q", keep, got)
		}
	}
}

func TestCollectAndFormatMarkdown(t *testing.T) {
	sampleOut := strings.Join([]string{
		"===MF289F_SEC:UNAME===",
		"Linux MF289F 3.14.77 #1 SMP PREEMPT Thu Jun 17 14:11:13 CST 2022 armv7l GNU/Linux",
		"===MF289F_SEC:DT_MODEL===",
		"Qualcomm Technologies, Inc. IPQ40xx/AP-DK04.1-C1",
		"qcom,ipq4019-ap-dk04.1-c1,qcom,ipq4019,",
		"===MF289F_SEC:CPUINFO===",
		"model name\t: ARMv7 Processor rev 5 (v7l)",
		"Hardware\t: Qualcomm (Flattened Device Tree)",
		"===MF289F_SEC:MEMINFO===",
		"MemTotal:         248520 kB",
		"MemFree:          112340 kB",
		"===MF289F_SEC:CMDLINE===",
		"ubi.mtd=rootfs root=mtd:ubi_rootfs rootfstype=squashfs ethaddr=de:ad:be:ef:00:01 serialno=SECRET999",
		"===MF289F_SEC:PROC_MTD===",
		"dev:    size   erasesize  name",
		`mtd0: 00100000 00020000 "SBL1"`,
		`mtd9: 02000000 00020000 "rootfs"`,
		"===MF289F_SEC:UBINFO===",
		"UBI version:                    1",
		"Count of UBI devices:           1",
		"ubi0 (mtd9, 256 PEBs, 0 bad)",
		"===MF289F_SEC:MOUNTS===",
		"/dev/mtdblock21 / squashfs ro 0 0",
		"tmpfs /tmp tmpfs rw 0 0",
		"===MF289F_SEC:DF_TMP===",
		"tmpfs                   121.3M      1.2M    120.1M   1% /tmp",
		"===MF289F_SEC:TOOLS===",
		"ubinfo ubirsvol ubiupdatevol ubirmvol nanddump curl md5sum dd hexdump",
		"===MF289F_SEC:UBOOT===",
		"PARTITION=mtd6 (0:APPSBL)",
		"U-Boot 2012.07 [Chaos Calmer 15.05.1,IPQ4019.ILQ.6.1.0.r2-00006-P-1] (Jul 10 2021 - 09:00:00)",
		"jenkins-Soft4_MF289F1_VDFIT_CPE-42",
		"bootcmd=bootipq",
		"===MF289F_SEC:KERNEL_MAGIC===",
		"ubi0_0 (kernel): d00dfeed",
		"===MF289F_SEC:ART_CHECK===",
		"mtd9 (0:ART): 0x1000=populated 0x5000=populated 0x9000=populated",
		"===MF289F_SEC:USB_PCI===",
		"usb 19d2:1432",
		"pci 0x168c:0x0046",
		"===MF289F_SEC:END===",
	}, "\n")

	runner := &fakeRunner{stdout: sampleOut}
	rep, err := Collect(context.Background(), runner, CollectOptions{
		FlasherVersion:   "1.0.0",
		Trigger:          "backup",
		FailureReason:    `ABORT: mtd9 is "rootfs" (looks like ZTE MF286D, NOT MF289F where mtd9 is 0:ART!)`,
		Firmware:         "CR_VDFITMF289F1V1.0.0B10",
		VerifiedFirmware: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rep.Markdown, "de:ad:be:ef:00:01") || strings.Contains(rep.Markdown, "SECRET999") {
		t.Fatalf("markdown leaked sensitive values:\n%s", rep.Markdown)
	}
	for _, want := range []string{
		"### Device Support Report",
		"CR_VDFITMF289F1V1.0.0B10 (untested)",
		"d00dfeed (raw FIT header; Secure Boot state not inferred)",
		"jenkins-Soft4_MF289F1_VDFIT_CPE-42",
		"bootipq=yes",
		`mtd9: 02000000 00020000 "rootfs"`,
		"usb 19d2:1432",
		"pci 0x168c:0x0046",
		"0x1000=populated 0x5000=populated 0x9000=populated",
	} {
		if !strings.Contains(rep.Markdown, want) {
			t.Fatalf("expected %q in markdown:\n%s", want, rep.Markdown)
		}
	}
	parsedIssueURL, err := url.Parse(rep.IssueURL)
	if err != nil {
		t.Fatalf("parse issue URL %q: %v", rep.IssueURL, err)
	}
	if !strings.HasPrefix(rep.IssueURL, NewIssueBaseURL+"?") {
		t.Fatalf("unexpected issue URL base: %s", rep.IssueURL)
	}
	if got := parsedIssueURL.Query().Get("template"); got != CompatibilityIssueTemplate {
		t.Fatalf("expected template=%q, got %q in %s", CompatibilityIssueTemplate, got, rep.IssueURL)
	}
	if got := parsedIssueURL.Query().Get("title"); got != "[Compatibility]: CR_VDFITMF289F1V1.0.0B10" {
		t.Fatalf("unexpected issue title %q in %s", got, rep.IssueURL)
	}

	dir := t.TempDir()
	savedPath, err := SaveToWorkspace(dir, rep)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(savedPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != rep.Markdown {
		t.Fatalf("saved file mismatch")
	}
}

func TestBuildIssueURLFallbackUsesCompatibilityTemplate(t *testing.T) {
	for _, rep := range []*Report{nil, {}} {
		raw := BuildIssueURL(rep)
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse issue URL %q: %v", raw, err)
		}
		if got := u.Query().Get("template"); got != CompatibilityIssueTemplate {
			t.Fatalf("expected template=%q, got %q", CompatibilityIssueTemplate, got)
		}
		if got := u.Query().Get("title"); got != "[Compatibility]: Device support request" {
			t.Fatalf("unexpected fallback title %q", got)
		}
	}
}
