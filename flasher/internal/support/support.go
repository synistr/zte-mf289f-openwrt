// Package support collects a strictly read-only, privacy-safe hardware and
// partitioning diagnostic report so owners of untested ZTE firmware builds or
// related devices can file actionable GitHub support issues without leaking
// device-unique data (no ART bytes, MACs, NVRAM, IMEI, or credentials).
package support

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/transport"
)

const (
	// NewIssueBaseURL is the GitHub issue creation endpoint for this repository.
	NewIssueBaseURL = "https://github.com/synistr/zte-openwrt-flasher/issues/new"

	// CompatibilityIssueTemplate selects the GitHub compatibility report form.
	CompatibilityIssueTemplate = "compatibility_report.yml"

	// ReportFilename is the default filename written inside the flasher workspace.
	ReportFilename = "device-support-report.md"
)

// CollectOptions provides context about the firmware probe and failure that triggered collection.
type CollectOptions struct {
	FlasherVersion   string
	Trigger          string // e.g. "backup", "stage1-preflight", "manual"
	FailureReason    string
	Firmware         string
	VerifiedFirmware bool
}

// Report holds structured non-sensitive device facts plus a ready-to-paste GitHub Markdown block.
type Report struct {
	GeneratedAt      string   `json:"generated_at"`
	FlasherVersion   string   `json:"flasher_version"`
	Trigger          string   `json:"trigger,omitempty"`
	FailureReason    string   `json:"failure_reason,omitempty"`
	Firmware         string   `json:"firmware,omitempty"`
	VerifiedFirmware bool     `json:"verified_firmware"`
	Uname            string   `json:"uname,omitempty"`
	DTModel          string   `json:"dt_model,omitempty"`
	CPUInfo          string   `json:"cpu_info,omitempty"`
	MemInfo          string   `json:"mem_info,omitempty"`
	Cmdline          string   `json:"cmdline,omitempty"`
	ProcMTD          string   `json:"proc_mtd,omitempty"`
	UBIInfo          string   `json:"ubi_info,omitempty"`
	Mounts           string   `json:"mounts,omitempty"`
	TmpFree          string   `json:"tmp_free,omitempty"`
	Tools            string   `json:"tools,omitempty"`
	UBootPartition   string   `json:"uboot_partition,omitempty"`
	UBootLines       []string `json:"uboot_lines,omitempty"`
	KernelMagic      string   `json:"kernel_magic,omitempty"`
	ARTCheck         string   `json:"art_check,omitempty"`
	HardwareIDs      string   `json:"hardware_ids,omitempty"`
	SavedPath        string   `json:"saved_path,omitempty"`
	Markdown         string   `json:"markdown"`
	IssueURL         string   `json:"issue_url"`
}

// collectScript gathers only read-only, non-personal system/partition layout details in one shell run.
// It explicitly avoids reading mac, cfg-param, NVRAM, modem IMEI, or raw ART calibration bytes.
const collectScript = `
emit() { printf '===MF289F_SEC:%s===\n' "$1"; }

emit UNAME
uname -a 2>/dev/null || true

emit DT_MODEL
if [ -r /proc/device-tree/model ]; then
  tr '\0' ' ' < /proc/device-tree/model 2>/dev/null || true
  echo
fi
if [ -r /proc/device-tree/compatible ]; then
  tr '\0' ',' < /proc/device-tree/compatible 2>/dev/null || true
  echo
fi

emit CPUINFO
grep -iE '^(Processor|model name|Hardware|CPU architecture|CPU part|machine|system type)[[:space:]]*:' /proc/cpuinfo 2>/dev/null | head -n 12 || true

emit MEMINFO
grep -E '^(MemTotal|MemFree|MemAvailable):' /proc/meminfo 2>/dev/null || true

emit CMDLINE
cat /proc/cmdline 2>/dev/null || true

emit PROC_MTD
cat /proc/mtd 2>/dev/null || true

emit UBINFO
if which ubinfo >/dev/null 2>&1; then
  ubinfo -a 2>/dev/null || true
elif [ -d /sys/class/ubi ]; then
  for d in /sys/class/ubi/ubi*; do
    [ -e "$d" ] || continue
    b=$(basename "$d")
    n=$(cat "$d/name" 2>/dev/null || true)
    m=$(cat "$d/mtd_num" 2>/dev/null || true)
    eb=$(cat "$d/reserved_ebs" 2>/dev/null || true)
    av=$(cat "$d/avail_eraseblocks" 2>/dev/null || true)
    bp=$(cat "$d/bad_peb_count" 2>/dev/null || true)
    printf '%s name=%s mtd=%s reserved_ebs=%s avail_ebs=%s bad_pebs=%s\n' "$b" "$n" "$m" "$eb" "$av" "$bp"
  done
fi

emit MOUNTS
cat /proc/mounts 2>/dev/null || mount 2>/dev/null || true

emit DF_TMP
df -h /tmp 2>/dev/null || df -k /tmp 2>/dev/null || true

emit TOOLS
for t in ubinfo ubirsvol ubiupdatevol ubirmvol nanddump flash_erase mtd curl md5sum sha256sum kexec sysupgrade dd hexdump; do
  which "$t" >/dev/null 2>&1 && printf '%s ' "$t"
done
echo

emit UBOOT
ub_line=$(grep -iE '"(0:APPSBL|APPSBL|u-boot|uboot|bootloader)"$' /proc/mtd 2>/dev/null | head -n 1 || true)
if [ -n "$ub_line" ]; then
  ub_dev=$(printf '%s\n' "$ub_line" | awk -F: '{print $1}')
  ub_idx=$(printf '%s' "$ub_dev" | sed 's/^mtd//')
  ub_name=$(printf '%s\n' "$ub_line" | awk -F'"' '{print $2}')
  printf 'PARTITION=%s (%s)\n' "$ub_dev" "$ub_name"
  ub_src="/dev/mtdblock${ub_idx}"
  [ -r "$ub_src" ] || ub_src="/dev/${ub_dev}"
  if [ -r "$ub_src" ]; then
    dd if="$ub_src" bs=65536 count=16 2>/dev/null | tr -cs ' -~' '\n' | grep -E 'U-Boot [0-9]|jenkins-|Soft4_|bootipq' | head -n 12 || true
  fi
fi

emit KERNEL_MAGIC
k_found=0
for v in /sys/class/ubi/ubi0_*; do
  [ -r "$v/name" ] || continue
  vn=$(cat "$v/name" 2>/dev/null || true)
  case "$vn" in
    kernel|uImage|linux*|boot*)
      vb=$(basename "$v")
      if [ -r "/dev/$vb" ]; then
        kh=$(head -c 4 "/dev/$vb" 2>/dev/null | hexdump -v -e '1/1 "%02x"' 2>/dev/null || true)
        printf '%s (%s): %s\n' "$vb" "$vn" "$kh"
        k_found=1
      fi
      ;;
  esac
done
if [ "$k_found" = "0" ]; then
  km=$(grep -iE '"(kernel|uImage|linux|boot)"$' /proc/mtd 2>/dev/null | head -n 1 || true)
  if [ -n "$km" ]; then
    kd=$(printf '%s\n' "$km" | awk -F: '{print $1}')
    kn=$(printf '%s\n' "$km" | awk -F'"' '{print $2}')
    kh=$(head -c 4 "/dev/$kd" 2>/dev/null | hexdump -v -e '1/1 "%02x"' 2>/dev/null || true)
    printf '%s (%s): %s\n' "$kd" "$kn" "$kh"
  fi
fi

emit ART_CHECK
check_art_off() {
  hx=$(dd if="$1" bs=2048 skip="$2" count=1 2>/dev/null | head -c 32 | hexdump -v -e '1/1 "%02x"' 2>/dev/null || true)
  if [ "${#hx}" -lt 64 ]; then printf 'unreadable'; return; fi
  rem=$(printf '%s' "$hx" | tr -d 'f')
  if [ -n "$rem" ]; then printf 'populated'; else printf 'empty'; fi
}
art_line=$(grep -iE '"(0:ART|ART)"$' /proc/mtd 2>/dev/null | head -n 1 || true)
if [ -n "$art_line" ]; then
  ad=$(printf '%s\n' "$art_line" | awk -F: '{print $1}')
  ai=$(printf '%s' "$ad" | sed 's/^mtd//')
  an=$(printf '%s\n' "$art_line" | awk -F'"' '{print $2}')
  asrc="/dev/mtdblock${ai}"
  [ -r "$asrc" ] || asrc="/dev/${ad}"
  if [ -r "$asrc" ]; then
    s1=$(check_art_off "$asrc" 2)
    s5=$(check_art_off "$asrc" 10)
    s9=$(check_art_off "$asrc" 18)
    printf '%s (%s): 0x1000=%s 0x5000=%s 0x9000=%s\n' "$ad" "$an" "$s1" "$s5" "$s9"
  fi
fi

emit USB_PCI
for u in /sys/bus/usb/devices/*; do
  [ -r "$u/idVendor" ] && [ -r "$u/idProduct" ] || continue
  printf 'usb %s:%s\n' "$(cat "$u/idVendor" 2>/dev/null)" "$(cat "$u/idProduct" 2>/dev/null)"
done | sort -u 2>/dev/null || true
for p in /sys/bus/pci/devices/*; do
  [ -r "$p/vendor" ] && [ -r "$p/device" ] || continue
  printf 'pci %s:%s\n' "$(cat "$p/vendor" 2>/dev/null)" "$(cat "$p/device" 2>/dev/null)"
done | sort -u 2>/dev/null || true

emit END
`

var (
	macColonRe    = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?::[0-9a-f]{2}){5}\b`)
	macDashRe     = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?:-[0-9a-f]{2}){5}\b`)
	sensitiveKVRe = regexp.MustCompile(`(?i)\b(serialno|androidboot\.serialno|sn|serial|ethaddr|macaddr|wifi_mac|lan_mac|wan_mac|imei|imsi|iccid|password|passwd|psk|key)=([^\s,;]+)`)
	secHeaderRe   = regexp.MustCompile(`^===MF289F_SEC:([A-Z0-9_]+)===$`)
	multiSpaceRe  = regexp.MustCompile(`[ \t]{2,}`)
)

// SanitizeText redacts MAC addresses and sensitive key=value fields from router command output.
func SanitizeText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = macColonRe.ReplaceAllString(s, "<REDACTED_MAC>")
	s = macDashRe.ReplaceAllString(s, "<REDACTED_MAC>")
	s = sensitiveKVRe.ReplaceAllString(s, "$1=<REDACTED>")
	return strings.TrimSpace(s)
}

// Collect runs the read-only probe script through runner and builds a copyable GitHub report.
func Collect(ctx context.Context, runner transport.Runner, opts CollectOptions) (*Report, error) {
	if runner == nil {
		return nil, fmt.Errorf("support report collector requires a runner")
	}
	res, err := runner.Run(ctx, collectScript)
	if err != nil {
		return nil, fmt.Errorf("collect device support info: %w", err)
	}
	raw := res.Stdout
	if strings.TrimSpace(raw) == "" && strings.TrimSpace(res.Stderr) != "" {
		raw = res.Stderr
	}
	return ParseOutput(raw, opts), nil
}

// ParseOutput parses sectioned output from collectScript into a sanitized Report.
func ParseOutput(raw string, opts CollectOptions) *Report {
	sections := splitSections(raw)
	rep := &Report{
		GeneratedAt:      time.Now().UTC().Format(time.RFC3339),
		FlasherVersion:   strings.TrimSpace(opts.FlasherVersion),
		Trigger:          strings.TrimSpace(opts.Trigger),
		FailureReason:    SanitizeText(opts.FailureReason),
		Firmware:         SanitizeText(opts.Firmware),
		VerifiedFirmware: opts.VerifiedFirmware,
		Uname:            SanitizeText(sections["UNAME"]),
		DTModel:          strings.TrimRight(SanitizeText(sections["DT_MODEL"]), ", "),
		CPUInfo:          SanitizeText(sections["CPUINFO"]),
		MemInfo:          SanitizeText(sections["MEMINFO"]),
		Cmdline:          SanitizeText(sections["CMDLINE"]),
		ProcMTD:          SanitizeText(sections["PROC_MTD"]),
		UBIInfo:          SanitizeText(sections["UBINFO"]),
		Mounts:           SanitizeText(sections["MOUNTS"]),
		TmpFree:          SanitizeText(sections["DF_TMP"]),
		Tools:            SanitizeText(sections["TOOLS"]),
		KernelMagic:      SanitizeText(sections["KERNEL_MAGIC"]),
		ARTCheck:         SanitizeText(sections["ART_CHECK"]),
		HardwareIDs:      SanitizeText(sections["USB_PCI"]),
	}

	// Parse U-Boot section (first PARTITION= line + filtered printable banner lines)
	if ubRaw := SanitizeText(sections["UBOOT"]); ubRaw != "" {
		for _, line := range strings.Split(ubRaw, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if strings.HasPrefix(line, "PARTITION=") {
				rep.UBootPartition = strings.TrimSpace(strings.TrimPrefix(line, "PARTITION="))
				continue
			}
			if len(line) > 140 {
				line = line[:140] + "..."
			}
			rep.UBootLines = append(rep.UBootLines, line)
		}
	}

	rep.Markdown = FormatMarkdown(rep)
	rep.IssueURL = BuildIssueURL(rep)
	return rep
}

func splitSections(raw string) map[string]string {
	out := make(map[string]string)
	var cur string
	var buf []string
	flush := func() {
		if cur != "" && cur != "END" {
			out[cur] = strings.TrimSpace(strings.Join(buf, "\n"))
		}
		buf = nil
	}
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if m := secHeaderRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			flush()
			cur = m[1]
			continue
		}
		if cur != "" {
			buf = append(buf, line)
		}
	}
	flush()
	return out
}

func kernelMagicSummary(raw string) string {
	if raw == "" {
		return "unknown"
	}
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "d00dfeed") {
		return raw + " (raw FIT header; Secure Boot state not inferred)"
	}
	return raw + " (non-FIT header; inspect the boot format separately)"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return "unknown"
}

func sanitizeTableCell(s string) string {
	s = strings.ReplaceAll(s, "\n", "; ")
	s = strings.ReplaceAll(s, "|", "\\|")
	s = multiSpaceRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// FormatMarkdown builds a GitHub-ready Markdown issue snippet from a sanitized Report.
func FormatMarkdown(r *Report) string {
	var b strings.Builder
	b.WriteString("### Device Support Report\n\n")
	b.WriteString("_Collected read-only by ZTE2WRT. No flash was modified by this report, and no MAC addresses, IMEI, NVRAM, credentials, or raw ART calibration bytes are included._\n\n")

	b.WriteString("| Field | Value |\n")
	b.WriteString("|---|---|\n")
	if r.FlasherVersion != "" {
		b.WriteString("| Flasher version | " + sanitizeTableCell(r.FlasherVersion) + " |\n")
	}
	fwVal := firstNonEmpty(r.Firmware)
	if r.Firmware != "" {
		if r.VerifiedFirmware {
			fwVal += " (exact supported profile)"
		} else {
			fwVal += " (untested)"
		}
	}
	b.WriteString("| Stock firmware (`cr_version`) | `" + sanitizeTableCell(fwVal) + "` |\n")
	if r.Trigger != "" {
		b.WriteString("| Trigger | `" + sanitizeTableCell(r.Trigger) + "` |\n")
	}
	if r.FailureReason != "" {
		b.WriteString("| Guard / Error | " + sanitizeTableCell(r.FailureReason) + " |\n")
	}
	b.WriteString("| Kernel (`uname -a`) | `" + sanitizeTableCell(firstNonEmpty(r.Uname)) + "` |\n")
	if r.DTModel != "" {
		b.WriteString("| Device tree | `" + sanitizeTableCell(r.DTModel) + "` |\n")
	}
	if r.MemInfo != "" {
		b.WriteString("| Memory | `" + sanitizeTableCell(r.MemInfo) + "` |\n")
	}
	ubootSummary := "unknown"
	if r.UBootPartition != "" || len(r.UBootLines) > 0 {
		banner := ""
		hasBootIPQ := false
		for _, line := range r.UBootLines {
			if banner == "" && strings.Contains(line, "U-Boot ") {
				banner = line
			}
			if strings.Contains(line, "bootipq") {
				hasBootIPQ = true
			}
		}
		if banner == "" && len(r.UBootLines) > 0 {
			banner = r.UBootLines[0]
		}
		parts := []string{}
		if r.UBootPartition != "" {
			parts = append(parts, r.UBootPartition)
		}
		if banner != "" {
			parts = append(parts, banner)
		}
		if hasBootIPQ {
			parts = append(parts, "bootipq=yes")
		}
		ubootSummary = strings.Join(parts, " — ")
	}
	b.WriteString("| U-Boot | `" + sanitizeTableCell(ubootSummary) + "` |\n")
	b.WriteString("| Kernel header magic | `" + sanitizeTableCell(kernelMagicSummary(r.KernelMagic)) + "` |\n")
	if r.ARTCheck != "" {
		b.WriteString("| ART offset check | `" + sanitizeTableCell(r.ARTCheck) + "` |\n")
	}
	if r.HardwareIDs != "" {
		b.WriteString("| USB / PCI IDs | `" + sanitizeTableCell(r.HardwareIDs) + "` |\n")
	}
	if r.Tools != "" {
		b.WriteString("| Available stock tools | `" + sanitizeTableCell(r.Tools) + "` |\n")
	}

	writeBlock := func(title, content string) {
		if strings.TrimSpace(content) == "" {
			return
		}
		safe := strings.ReplaceAll(strings.TrimSpace(content), "```", "'''")
		b.WriteString("\n#### " + title + "\n\n```text\n")
		b.WriteString(safe)
		b.WriteString("\n```\n")
	}

	writeBlock("Partition table (`/proc/mtd`)", r.ProcMTD)
	writeBlock("UBI layout (`ubinfo -a`)", r.UBIInfo)

	if len(r.UBootLines) > 1 {
		writeBlock("U-Boot strings ("+firstNonEmpty(r.UBootPartition, "bootloader")+")", strings.Join(r.UBootLines, "\n"))
	}

	// Put secondary verbose diagnostics in a collapsible block so the issue stays easy to scan.
	var details strings.Builder
	writeSub := func(heading, content string) {
		if strings.TrimSpace(content) == "" {
			return
		}
		safe := strings.ReplaceAll(strings.TrimSpace(content), "```", "'''")
		details.WriteString("\n**" + heading + "**\n```text\n")
		details.WriteString(safe)
		details.WriteString("\n```\n")
	}
	writeSub("CPU info", r.CPUInfo)
	writeSub("Kernel command line (`/proc/cmdline`)", r.Cmdline)
	writeSub("Mounts (`/proc/mounts`)", r.Mounts)
	writeSub("`/tmp` free space", r.TmpFree)

	if details.Len() > 0 {
		b.WriteString("\n<details>\n<summary>Additional diagnostics (CPU, cmdline, mounts, /tmp)</summary>\n")
		b.WriteString(details.String())
		b.WriteString("\n</details>\n")
	}

	return b.String()
}

// BuildIssueURL returns a GitHub New Issue URL using the compatibility report
// form and a prefilled concise title.
func BuildIssueURL(r *Report) string {
	title := "[Compatibility]: Device support request"
	if r != nil {
		if fw := strings.TrimSpace(r.Firmware); fw != "" {
			title = "[Compatibility]: " + fw
		}
	}
	q := url.Values{}
	q.Set("template", CompatibilityIssueTemplate)
	q.Set("title", title)
	return NewIssueBaseURL + "?" + q.Encode()
}

// SaveToWorkspace writes the report Markdown to <workspaceDir>/device-support-report.md.
func SaveToWorkspace(workspaceDir string, r *Report) (string, error) {
	if r == nil {
		return "", fmt.Errorf("nil support report")
	}
	if strings.TrimSpace(workspaceDir) == "" {
		return "", fmt.Errorf("empty workspace directory")
	}
	if err := os.MkdirAll(workspaceDir, 0700); err != nil {
		return "", fmt.Errorf("create workspace dir: %w", err)
	}
	path := filepath.Join(workspaceDir, ReportFilename)
	if err := os.WriteFile(path, []byte(r.Markdown), 0600); err != nil {
		return "", fmt.Errorf("write support report: %w", err)
	}
	r.SavedPath = path
	return path, nil
}
