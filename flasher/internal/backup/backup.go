package backup

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/fit"
	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/transport"
)

// PartitionSpec defines one expected MTD partition on Vodafone DE ZTE MF289F Ver.A(T2).
type PartitionSpec struct {
	Index        int    `json:"index"`
	MTD          string `json:"partition"`
	File         string `json:"file"`
	ExpectedName string `json:"expected_name"`
	ExpectedSize int64  `json:"expected_size"`
	IsNAND       bool   `json:"is_nand"`
	Critical     bool   `json:"critical"`
	openWrtName  string // Optional alternate label from the MF289F OpenWrt device tree.
}

// ExpectedTotalBytes is the exact sum across mtd0..mtd19 (130 MiB).
const ExpectedTotalBytes = int64(136314880)

// MF289FPartitions lists all 20 SPI-NOR (mtd0..mtd7) and SPI-NAND (mtd8..mtd19) partitions.
var MF289FPartitions = []PartitionSpec{
	{Index: 0, MTD: "mtd0", File: "mtd00.bin", ExpectedName: "0:SBL1", ExpectedSize: 0x040000, IsNAND: false, Critical: true},
	{Index: 1, MTD: "mtd1", File: "mtd01.bin", ExpectedName: "0:MIBIB", ExpectedSize: 0x020000, IsNAND: false, Critical: true},
	{Index: 2, MTD: "mtd2", File: "mtd02.bin", ExpectedName: "0:QSEE", ExpectedSize: 0x060000, IsNAND: false, Critical: true},
	{Index: 3, MTD: "mtd3", File: "mtd03.bin", ExpectedName: "0:CDT", ExpectedSize: 0x010000, IsNAND: false, Critical: true},
	{Index: 4, MTD: "mtd4", File: "mtd04.bin", ExpectedName: "0:DDRPARAMS", ExpectedSize: 0x010000, IsNAND: false, Critical: true},
	{Index: 5, MTD: "mtd5", File: "mtd05.bin", ExpectedName: "0:APPSBLENV", ExpectedSize: 0x010000, IsNAND: false, Critical: true},
	{Index: 6, MTD: "mtd6", File: "mtd06.bin", ExpectedName: "0:APPSBL", ExpectedSize: 0x0c0000, IsNAND: false, Critical: true},
	{Index: 7, MTD: "mtd7", File: "mtd07.bin", ExpectedName: "reserved1", openWrtName: "0:reserved1", ExpectedSize: 0x050000, IsNAND: false, Critical: false},
	{Index: 8, MTD: "mtd8", File: "mtd08.bin", ExpectedName: "fota-flag", ExpectedSize: 0x0a0000, IsNAND: true, Critical: false},
	{Index: 9, MTD: "mtd9", File: "mtd09.bin", ExpectedName: "0:ART", openWrtName: "ART", ExpectedSize: 0x080000, IsNAND: true, Critical: true},
	{Index: 10, MTD: "mtd10", File: "mtd10.bin", ExpectedName: "mac", ExpectedSize: 0x080000, IsNAND: true, Critical: true},
	{Index: 11, MTD: "mtd11", File: "mtd11.bin", ExpectedName: "reserved2", ExpectedSize: 0x0c0000, IsNAND: true, Critical: false},
	{Index: 12, MTD: "mtd12", File: "mtd12.bin", ExpectedName: "cfg-param", ExpectedSize: 0x400000, IsNAND: true, Critical: true},
	{Index: 13, MTD: "mtd13", File: "mtd13.bin", ExpectedName: "log", ExpectedSize: 0x400000, IsNAND: true, Critical: false},
	{Index: 14, MTD: "mtd14", File: "mtd14.bin", ExpectedName: "oops", ExpectedSize: 0x0a0000, IsNAND: true, Critical: false},
	{Index: 15, MTD: "mtd15", File: "mtd15.bin", ExpectedName: "reserved3", ExpectedSize: 0x500000, IsNAND: true, Critical: false},
	{Index: 16, MTD: "mtd16", File: "mtd16.bin", ExpectedName: "web", ExpectedSize: 0x800000, IsNAND: true, Critical: true},
	{Index: 17, MTD: "mtd17", File: "mtd17.bin", ExpectedName: "rootfs", ExpectedSize: 0x1d00000, IsNAND: true, Critical: true},
	{Index: 18, MTD: "mtd18", File: "mtd18.bin", ExpectedName: "data", ExpectedSize: 0x1900000, IsNAND: true, Critical: false},
	{Index: 19, MTD: "mtd19", File: "mtd19.bin", ExpectedName: "fota", ExpectedSize: 0x3200000, IsNAND: true, Critical: false},
}

// DumpCmd returns the exact read-only dump command for a partition.
func (p PartitionSpec) DumpCmd() string {
	if p.IsNAND {
		return fmt.Sprintf("nanddump --bb=padbad /dev/%s", p.MTD)
	}
	return fmt.Sprintf("cat /dev/mtdblock%d", p.Index)
}

// Method returns the manifest method tag matching the community documentation.
func (p PartitionSpec) Method() string {
	if p.IsNAND {
		return "nanddump-padbad-data-only"
	}
	return "mtdblock"
}

// PartitionRecord represents one verified partition in manifest.json.
type PartitionRecord struct {
	File        string `json:"file"`
	Partition   string `json:"partition"`
	Name        string `json:"name"`
	Method      string `json:"method"`
	Source      string `json:"source"`
	OOBIncluded bool   `json:"oob_included"`
	Size        int64  `json:"size"`
	MD5         string `json:"md5"`
	OnDeviceMD5 string `json:"on_device_md5"`
	SHA256      string `json:"sha256"`
	Verified    bool   `json:"verified"`
}

// Manifest is written to manifest.json inside the backup directory.
type Manifest struct {
	CreatedAt  string                     `json:"created_at"`
	Device     string                     `json:"device"`
	TotalBytes int64                      `json:"total_bytes"`
	Verified   bool                       `json:"verified"`
	Audit      *fit.BackupAuditReport     `json:"audit,omitempty"`
	Partitions map[string]PartitionRecord `json:"partitions"`
}

// MTDEntry is one parsed row from /proc/mtd.
type MTDEntry struct {
	Dev       string `json:"dev"`
	Size      int64  `json:"size"`
	EraseSize int64  `json:"erasesize"`
	Name      string `json:"name"`
}

var procMTDLineRe = regexp.MustCompile(`^(mtd\d+):\s+([0-9a-fA-F]+)\s+([0-9a-fA-F]+)\s+"([^"]+)"`)
var hex32Re = regexp.MustCompile(`\b([0-9a-fA-F]{32})\b`)

// ParseProcMTD parses /proc/mtd text into structured entries.
func ParseProcMTD(text string) (map[string]MTDEntry, error) {
	out := make(map[string]MTDEntry)
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		m := procMTDLineRe.FindStringSubmatch(strings.TrimSpace(raw))
		if m == nil {
			continue
		}
		sz, err := strconv.ParseInt(m[2], 16, 64)
		if err != nil {
			continue
		}
		esz, _ := strconv.ParseInt(m[3], 16, 64)
		out[m[1]] = MTDEntry{
			Dev:       m[1],
			Size:      sz,
			EraseSize: esz,
			Name:      m[4],
		}
	}
	if len(out) == 0 {
		return nil, errors.New("failed to parse any partitions from /proc/mtd")
	}
	return out, nil
}

// ValidateMF289FMTDTable checks all MF289F partition names and sizes. Stock
// backups require the stock labels. OpenWrt may also use the per-partition aliases.
func ValidateMF289FMTDTable(entries map[string]MTDEntry, allowOpenWrtNames bool) error {
	for _, spec := range MF289FPartitions {
		e, ok := entries[spec.MTD]
		if !ok {
			return fmt.Errorf("missing %s (%s) in /proc/mtd", spec.MTD, spec.ExpectedName)
		}
		allowAlias := allowOpenWrtNames && spec.openWrtName != ""
		nameOK := e.Name == spec.ExpectedName || (allowAlias && e.Name == spec.openWrtName)
		if !nameOK {
			if spec.Index == 9 && e.Name == "rootfs" {
				return fmt.Errorf("ABORT: mtd9 is %q (looks like ZTE MF286D, NOT MF289F where mtd9 is 0:ART!)", e.Name)
			}
			expected := strconv.Quote(spec.ExpectedName)
			if allowAlias {
				expected += " or " + strconv.Quote(spec.openWrtName)
			}
			return fmt.Errorf("partition %s name mismatch: got %q, expected %s", spec.MTD, e.Name, expected)
		}
		if e.Size != spec.ExpectedSize {
			return fmt.Errorf("partition %s (%s) size mismatch: got 0x%x, expected 0x%x", spec.MTD, e.Name, e.Size, spec.ExpectedSize)
		}
	}
	return nil
}

// Progress reports live partition-by-partition backup status.
type Progress struct {
	Index     int    `json:"index"`
	Total     int    `json:"total"`
	Partition string `json:"partition"`
	Name      string `json:"name"`
	Phase     string `json:"phase"` // "skipped", "dumping", "verifying", "verified", "failed"
	Bytes     int64  `json:"bytes"`
	MD5       string `json:"md5,omitempty"`
	Message   string `json:"message"`
}

func loadManifest(dir string) *Manifest {
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return &Manifest{
			CreatedAt:  time.Now().UTC().Format(time.RFC3339),
			Device:     "ZTE MF289F Ver.A(T2)",
			Partitions: make(map[string]PartitionRecord),
		}
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil || m.Partitions == nil {
		return &Manifest{
			CreatedAt:  time.Now().UTC().Format(time.RFC3339),
			Device:     "ZTE MF289F Ver.A(T2)",
			Partitions: make(map[string]PartitionRecord),
		}
	}
	return &m
}

func saveManifestAndChecksums(dir string, m *Manifest) error {
	var total int64
	allOK := len(m.Partitions) == len(MF289FPartitions)
	var shaLines []string

	for _, spec := range MF289FPartitions {
		rec, ok := m.Partitions[spec.MTD]
		if !ok || !rec.Verified || rec.Size != spec.ExpectedSize {
			allOK = false
			continue
		}
		total += rec.Size
		shaLines = append(shaLines, fmt.Sprintf("%s  %s", rec.SHA256, rec.File))
	}
	m.TotalBytes = total
	m.Verified = allOK && total == ExpectedTotalBytes

	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmpManifest := filepath.Join(dir, "manifest.json.tmp")
	if err := os.WriteFile(tmpManifest, append(data, '\n'), 0600); err != nil {
		return err
	}
	if err := os.Rename(tmpManifest, filepath.Join(dir, "manifest.json")); err != nil {
		return err
	}
	if len(shaLines) > 0 {
		_ = os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(strings.Join(shaLines, "\n")+"\n"), 0600)
	}
	return nil
}

func hashLocalFile(path string) (size int64, md5Hex, sha256Hex string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", "", err
	}
	defer f.Close()
	mh := md5.New()
	sh := sha256.New()
	n, err := io.Copy(io.MultiWriter(mh, sh), f)
	if err != nil {
		return 0, "", "", err
	}
	return n, hex.EncodeToString(mh.Sum(nil)), hex.EncodeToString(sh.Sum(nil)), nil
}

// RunAutomatedBackup dumps all 20 partitions (mtd0..mtd19) via Runner with dual-read
// on-device MD5 verification, resumable checkpoints, manifest.json, and offline audit.
func RunAutomatedBackup(ctx context.Context, runner transport.Runner, dir string, onProgress func(Progress)) (*Manifest, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create backup directory: %w", err)
	}

	// 1. Live /proc/mtd safety check before reading anything else
	mtdRes, err := runner.Run(ctx, "cat /proc/mtd")
	if err != nil {
		return nil, fmt.Errorf("read /proc/mtd: %w", err)
	}
	if mtdRes.ExitCode != 0 {
		return nil, fmt.Errorf("cat /proc/mtd exited with %d: %s", mtdRes.ExitCode, strings.TrimSpace(mtdRes.Stderr))
	}
	entries, err := ParseProcMTD(mtdRes.Stdout)
	if err != nil {
		return nil, err
	}
	if err := ValidateMF289FMTDTable(entries, false); err != nil {
		return nil, err
	}

	m := loadManifest(dir)
	m.CreatedAt = time.Now().UTC().Format(time.RFC3339)

	for i, spec := range MF289FPartitions {
		select {
		case <-ctx.Done():
			return m, ctx.Err()
		default:
		}

		dstPath := filepath.Join(dir, spec.File)
		// Resume support: skip already-verified partitions on disk
		if existing, ok := m.Partitions[spec.MTD]; ok && existing.Verified && existing.Size == spec.ExpectedSize {
			if sz, fMD5, fSHA, err := hashLocalFile(dstPath); err == nil && sz == spec.ExpectedSize && fMD5 == existing.MD5 && fSHA == existing.SHA256 {
				if onProgress != nil {
					onProgress(Progress{
						Index: i + 1, Total: len(MF289FPartitions), Partition: spec.MTD, Name: spec.ExpectedName,
						Phase: "skipped", Bytes: sz, MD5: fMD5,
						Message: fmt.Sprintf("%s (%s) already verified on disk (%d bytes)", spec.MTD, spec.ExpectedName, sz),
					})
				}
				continue
			}
		}

		if onProgress != nil {
			onProgress(Progress{
				Index: i + 1, Total: len(MF289FPartitions), Partition: spec.MTD, Name: spec.ExpectedName,
				Phase: "dumping", Bytes: spec.ExpectedSize,
				Message: fmt.Sprintf("Dumping %s (%s, %.2f MiB) via %s...", spec.MTD, spec.ExpectedName, float64(spec.ExpectedSize)/1048576.0, spec.DumpCmd()),
			})
		}

		tmpPath := dstPath + ".tmp"
		var streamRes *transport.ShellResult
		var devMD5 string
		var lastErr error
		for attempt := 1; attempt <= 3; attempt++ {
			outFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
			if err != nil {
				return m, fmt.Errorf("open %s: %w", tmpPath, err)
			}

			sRes, streamErr := runner.Stream(ctx, spec.DumpCmd(), outFile)
			closeErr := outFile.Close()
			if streamErr != nil {
				_ = os.Remove(tmpPath)
				lastErr = fmt.Errorf("dump %s failed (attempt %d/3): %w", spec.MTD, attempt, streamErr)
				if errors.Is(streamErr, context.Canceled) || errors.Is(streamErr, context.DeadlineExceeded) {
					return m, lastErr
				}
				continue
			}
			if closeErr != nil {
				_ = os.Remove(tmpPath)
				return m, fmt.Errorf("close %s: %w", tmpPath, closeErr)
			}
			if sRes.ExitCode != 0 {
				_ = os.Remove(tmpPath)
				return m, fmt.Errorf("dump %s exited with %d: %s", spec.MTD, sRes.ExitCode, strings.TrimSpace(sRes.Stderr))
			}
			if sRes.Bytes != spec.ExpectedSize {
				_ = os.Remove(tmpPath)
				lastErr = fmt.Errorf("%s byte count mismatch (attempt %d/3): got %d, expected %d", spec.MTD, attempt, sRes.Bytes, spec.ExpectedSize)
				continue
			}

			// Dual-read verification: compute independent MD5 directly on the router
			if onProgress != nil {
				onProgress(Progress{
					Index: i + 1, Total: len(MF289FPartitions), Partition: spec.MTD, Name: spec.ExpectedName,
					Phase: "verifying", Bytes: sRes.Bytes, MD5: sRes.MD5,
					Message: fmt.Sprintf("Verifying on-device MD5 for %s (attempt %d/3)...", spec.MTD, attempt),
				})
			}

			md5Cmd := fmt.Sprintf("%s | md5sum", spec.DumpCmd())
			md5Res, err := runner.Run(ctx, md5Cmd)
			if err != nil {
				_ = os.Remove(tmpPath)
				lastErr = fmt.Errorf("on-device MD5 check for %s failed (attempt %d/3): %w", spec.MTD, attempt, err)
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return m, lastErr
				}
				continue
			}
			match := hex32Re.FindStringSubmatch(md5Res.Stdout)
			if match == nil {
				_ = os.Remove(tmpPath)
				return m, fmt.Errorf("could not parse on-device MD5 for %s from %q", spec.MTD, strings.TrimSpace(md5Res.Stdout))
			}
			candMD5 := strings.ToLower(match[1])
			if candMD5 != sRes.MD5 {
				_ = os.Remove(tmpPath)
				lastErr = fmt.Errorf("MD5 mismatch on %s (attempt %d/3): local=%s on_device=%s (transfer or live YAFFS2 change)", spec.MTD, attempt, sRes.MD5, candMD5)
				if onProgress != nil && attempt < 3 {
					onProgress(Progress{
						Index: i + 1, Total: len(MF289FPartitions), Partition: spec.MTD, Name: spec.ExpectedName,
						Phase: "dumping", Bytes: spec.ExpectedSize,
						Message: fmt.Sprintf("Retrying %s after live MD5 mismatch (%d/3)...", spec.MTD, attempt+1),
					})
				}
				continue
			}
			streamRes = sRes
			devMD5 = candMD5
			lastErr = nil
			break
		}
		if lastErr != nil {
			return m, lastErr
		}

		if err := os.Rename(tmpPath, dstPath); err != nil {
			return m, fmt.Errorf("finalize %s: %w", dstPath, err)
		}

		m.Partitions[spec.MTD] = PartitionRecord{
			File:        spec.File,
			Partition:   spec.MTD,
			Name:        spec.ExpectedName,
			Method:      spec.Method(),
			Source:      spec.DumpCmd(),
			OOBIncluded: false,
			Size:        streamRes.Bytes,
			MD5:         streamRes.MD5,
			OnDeviceMD5: devMD5,
			SHA256:      streamRes.SHA256,
			Verified:    true,
		}
		if err := saveManifestAndChecksums(dir, m); err != nil {
			return m, err
		}

		if onProgress != nil {
			onProgress(Progress{
				Index: i + 1, Total: len(MF289FPartitions), Partition: spec.MTD, Name: spec.ExpectedName,
				Phase: "verified", Bytes: streamRes.Bytes, MD5: streamRes.MD5,
				Message: fmt.Sprintf("%s (%s) verified: %d B, md5=%s", spec.MTD, spec.ExpectedName, streamRes.Bytes, streamRes.MD5),
			})
		}
	}

	audit, err := fit.AuditBackupDir(dir)
	if err != nil {
		return m, fmt.Errorf("offline backup audit failed: %w", err)
	}
	m.Audit = audit
	if err := saveManifestAndChecksums(dir, m); err != nil {
		return m, err
	}
	return m, nil
}

// VerifyExistingBackupDir validates an already-saved mtd00.bin..mtd19.bin folder offline
// (exact sizes totaling 130 MiB, manifest checksums if present, plus U-Boot/ART/UBI audit).
func VerifyExistingBackupDir(dir string) (*Manifest, error) {
	m := loadManifest(dir)
	var total int64
	for _, spec := range MF289FPartitions {
		p := filepath.Join(dir, spec.File)
		sz, fMD5, fSHA, err := hashLocalFile(p)
		if err != nil {
			return nil, fmt.Errorf("missing or unreadable %s (%s): %w", spec.File, spec.ExpectedName, err)
		}
		if sz != spec.ExpectedSize {
			return nil, fmt.Errorf("%s size mismatch: got %d bytes, expected %d", spec.File, sz, spec.ExpectedSize)
		}
		if prev, ok := m.Partitions[spec.MTD]; ok && prev.MD5 != "" && prev.MD5 != fMD5 {
			return nil, fmt.Errorf("%s MD5 mismatch vs manifest.json: disk=%s manifest=%s", spec.File, fMD5, prev.MD5)
		}
		onDev := fMD5
		if prev, ok := m.Partitions[spec.MTD]; ok && prev.OnDeviceMD5 != "" {
			onDev = prev.OnDeviceMD5
		}
		m.Partitions[spec.MTD] = PartitionRecord{
			File:        spec.File,
			Partition:   spec.MTD,
			Name:        spec.ExpectedName,
			Method:      spec.Method(),
			Source:      spec.DumpCmd(),
			OOBIncluded: false,
			Size:        sz,
			MD5:         fMD5,
			OnDeviceMD5: onDev,
			SHA256:      fSHA,
			Verified:    true,
		}
		total += sz
	}
	if total != ExpectedTotalBytes {
		return nil, fmt.Errorf("total backup size mismatch: %d != %d", total, ExpectedTotalBytes)
	}
	audit, err := fit.AuditBackupDir(dir)
	if err != nil {
		return nil, fmt.Errorf("offline backup audit failed: %w", err)
	}
	m.Audit = audit
	m.TotalBytes = total
	m.Verified = true
	if err := saveManifestAndChecksums(dir, m); err != nil {
		return nil, err
	}
	return m, nil
}

// RelayBackupSession exposes a one-command LAN HTTP backup receiver so users with ANY
// root shell on the router (UART, Telnet, SSH, etc.) can stream all 20 verified MTD partitions
// directly to their PC with dual-read MD5 checking and live Web UI progress.
type RelayBackupSession struct {
	mu         sync.Mutex
	Dir        string
	Relay      *transport.LANRelayServer
	ScriptURL  string
	ShellCmd   string
	Manifest   *Manifest
	Done       bool
	LastError  string
	onProgress func(Progress)
	onLog      func(string)
}

// StartRelayBackupSession starts a LAN relay session that serves backup.sh and accepts
// verified PUT uploads for mtd00.bin..mtd19.bin.
func StartRelayBackupSession(localIP, routerIP, dir string, onProgress func(Progress), onLog func(string)) (*RelayBackupSession, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create backup dir: %w", err)
	}
	relay, err := transport.NewLANRelayServer(localIP, routerIP)
	if err != nil {
		return nil, err
	}

	s := &RelayBackupSession{
		Dir:        dir,
		Relay:      relay,
		Manifest:   loadManifest(dir),
		onProgress: onProgress,
		onLog:      onLog,
	}

	// Detect already-verified partitions on disk so resumed relay runs skip them safely.
	skipFiles := make(map[string]bool)
	for _, spec := range MF289FPartitions {
		if existing, ok := s.Manifest.Partitions[spec.MTD]; ok && existing.Verified && existing.Size == spec.ExpectedSize {
			dstPath := filepath.Join(dir, spec.File)
			if sz, fMD5, fSHA, err := hashLocalFile(dstPath); err == nil && sz == spec.ExpectedSize && fMD5 == existing.MD5 && fSHA == existing.SHA256 {
				skipFiles[spec.File] = true
			}
		}
	}

	byFile := make(map[string]PartitionSpec, len(MF289FPartitions))
	for _, spec := range MF289FPartitions {
		byFile[spec.File] = spec
	}

	uploadBase := relay.RegisterUploadHook("upload/", func(w http.ResponseWriter, r *http.Request) {
		fileName := filepath.Base(r.URL.Path)
		spec, ok := byFile[fileName]
		if !ok {
			http.Error(w, "unknown partition file", http.StatusBadRequest)
			return
		}
		devMD5 := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("md5")))
		if len(devMD5) != 32 {
			http.Error(w, "missing or invalid ?md5= query parameter", http.StatusBadRequest)
			return
		}

		s.emitProgress(Progress{
			Index: spec.Index + 1, Total: len(MF289FPartitions), Partition: spec.MTD, Name: spec.ExpectedName,
			Phase: "dumping", Bytes: spec.ExpectedSize,
			Message: fmt.Sprintf("Receiving %s (%s, %.2f MiB) from router...", spec.MTD, spec.ExpectedName, float64(spec.ExpectedSize)/1048576.0),
		})

		dstPath := filepath.Join(s.Dir, spec.File)
		tmpPath := dstPath + ".tmp"
		f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
		if err != nil {
			http.Error(w, "failed to open temp file", http.StatusInternalServerError)
			return
		}
		mh := md5.New()
		sh := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(f, mh, sh), r.Body)
		closeErr := f.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(tmpPath)
			s.recordError(fmt.Sprintf("upload stream error on %s: %v", spec.MTD, copyErr))
			http.Error(w, "stream read failed", http.StatusBadRequest)
			return
		}
		if n != spec.ExpectedSize {
			_ = os.Remove(tmpPath)
			msg := fmt.Sprintf("%s size mismatch: received %d != expected %d", spec.MTD, n, spec.ExpectedSize)
			s.recordError(msg)
			http.Error(w, msg, http.StatusBadRequest)
			return
		}
		gotMD5 := hex.EncodeToString(mh.Sum(nil))
		gotSHA := hex.EncodeToString(sh.Sum(nil))
		if gotMD5 != devMD5 {
			_ = os.Remove(tmpPath)
			msg := fmt.Sprintf("%s MD5 mismatch: received=%s on_device=%s", spec.MTD, gotMD5, devMD5)
			s.recordError(msg)
			http.Error(w, msg, http.StatusConflict)
			return
		}
		if err := os.Rename(tmpPath, dstPath); err != nil {
			s.recordError(fmt.Sprintf("rename %s failed: %v", spec.File, err))
			http.Error(w, "finalize failed", http.StatusInternalServerError)
			return
		}

		s.mu.Lock()
		s.Manifest.Partitions[spec.MTD] = PartitionRecord{
			File:        spec.File,
			Partition:   spec.MTD,
			Name:        spec.ExpectedName,
			Method:      spec.Method(),
			Source:      spec.DumpCmd(),
			OOBIncluded: false,
			Size:        n,
			MD5:         gotMD5,
			OnDeviceMD5: devMD5,
			SHA256:      gotSHA,
			Verified:    true,
		}
		_ = saveManifestAndChecksums(s.Dir, s.Manifest)
		complete := s.Manifest.Verified
		auditPassed := false
		var auditErrMsg string
		if complete {
			if audit, err := fit.AuditBackupDir(s.Dir); err == nil {
				s.Manifest.Audit = audit
				_ = saveManifestAndChecksums(s.Dir, s.Manifest)
				s.Done = true
				s.LastError = ""
				auditPassed = true
			} else {
				auditErrMsg = fmt.Sprintf("offline backup audit failed: %v", err)
				s.LastError = auditErrMsg
				s.Done = false
			}
		}
		s.mu.Unlock()

		s.emitProgress(Progress{
			Index: spec.Index + 1, Total: len(MF289FPartitions), Partition: spec.MTD, Name: spec.ExpectedName,
			Phase: "verified", Bytes: n, MD5: gotMD5,
			Message: fmt.Sprintf("%s (%s) verified: %d B, md5=%s", spec.MTD, spec.ExpectedName, n, gotMD5),
		})
		if auditPassed {
			s.emitLog("BACKUP_COMPLETE: all 20 partitions (130 MiB) verified + offline U-Boot/ART audit passed.")
		} else if auditErrMsg != "" {
			s.emitLog("ERROR: " + auditErrMsg)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "OK\n")
	})

	reportURL := relay.RegisterUploadHook("report", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 64*1024))
		msg := strings.TrimSpace(string(body))
		if msg != "" {
			s.emitLog("[router-backup] " + msg)
		}
		w.WriteHeader(http.StatusOK)
	})

	script := buildRelayBackupScript(uploadBase, reportURL, skipFiles)
	s.ScriptURL = relay.RegisterBytes("backup.sh", "text/plain; charset=utf-8", []byte(script))
	s.ShellCmd = fmt.Sprintf("curl -fsSL %s | sh", s.ScriptURL)
	return s, nil
}

// RunRelayBackup starts the proven relay backup and invokes it through any root Runner.
// The chkSvr stock root client uses this path, while an existing shell can still run
// sess.ShellCmd manually. Completion is verified again from the files on disk.
func RunRelayBackup(
	ctx context.Context,
	runner transport.Runner,
	localIP, routerIP, dir string,
	onProgress func(Progress),
	onLog func(string),
) (*Manifest, error) {
	if runner == nil {
		return nil, errors.New("backup root runner is nil")
	}
	sess, err := StartRelayBackupSession(localIP, routerIP, dir, onProgress, onLog)
	if err != nil {
		return nil, err
	}
	defer sess.Close()

	res, runErr := runner.Run(ctx, sess.ShellCmd)
	snap := sess.Snapshot()
	if runErr != nil {
		if snap.Done && snap.LastError == "" {
			if onLog != nil {
				onLog("Backup completed on the router; the outer chkSvr response was lost, verifying local files.")
			}
		} else {
			return nil, fmt.Errorf("execute relay backup: %w", runErr)
		}
	} else if res.ExitCode != 0 {
		return nil, fmt.Errorf("relay backup exited with status %d: %s", res.ExitCode, strings.TrimSpace(res.Stdout))
	}
	if snap.LastError != "" {
		return nil, errors.New(snap.LastError)
	}
	manifest, err := VerifyExistingBackupDir(dir)
	if err != nil {
		return nil, fmt.Errorf("verify completed relay backup: %w", err)
	}
	return manifest, nil
}

// RelayBackupSnapshot is a race-free copy of RelayBackupSession state for UI polling / tests.
type RelayBackupSnapshot struct {
	Dir           string                     `json:"dir"`
	ShellCmd      string                     `json:"shell_cmd"`
	ScriptURL     string                     `json:"script_url"`
	Done          bool                       `json:"done"`
	LastError     string                     `json:"last_error,omitempty"`
	VerifiedCount int                        `json:"verified_count"`
	TotalCount    int                        `json:"total_count"`
	TotalBytes    int64                      `json:"total_bytes"`
	Audit         *fit.BackupAuditReport     `json:"audit,omitempty"`
	Partitions    map[string]PartitionRecord `json:"partitions"`
}

// Snapshot returns a thread-safe deep copy of the session progress and manifest.
func (s *RelayBackupSession) Snapshot() RelayBackupSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	parts := make(map[string]PartitionRecord, len(s.Manifest.Partitions))
	verified := 0
	for k, v := range s.Manifest.Partitions {
		parts[k] = v
		if v.Verified {
			verified++
		}
	}
	var auditCopy *fit.BackupAuditReport
	if s.Manifest.Audit != nil {
		ac := *s.Manifest.Audit
		ac.Warnings = append([]string(nil), s.Manifest.Audit.Warnings...)
		auditCopy = &ac
	}
	return RelayBackupSnapshot{
		Dir:           s.Dir,
		ShellCmd:      s.ShellCmd,
		ScriptURL:     s.ScriptURL,
		Done:          s.Done,
		LastError:     s.LastError,
		VerifiedCount: verified,
		TotalCount:    len(MF289FPartitions),
		TotalBytes:    s.Manifest.TotalBytes,
		Audit:         auditCopy,
		Partitions:    parts,
	}
}

func (s *RelayBackupSession) emitProgress(p Progress) {
	if s.onProgress != nil {
		s.onProgress(p)
	}
}

func (s *RelayBackupSession) emitLog(line string) {
	if s.onLog != nil {
		s.onLog(line)
	}
}

func (s *RelayBackupSession) recordError(msg string) {
	s.mu.Lock()
	s.LastError = msg
	s.mu.Unlock()
	s.emitLog("ERROR: " + msg)
}

// Close shuts down the relay HTTP server cleanly.
func (s *RelayBackupSession) Close() error {
	if s.Relay != nil {
		return s.Relay.Close()
	}
	return nil
}

func buildRelayBackupScript(uploadBase, reportURL string, skipFiles map[string]bool) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("set -eu\n")
	b.WriteString("PATH=/sbin:/usr/sbin:/bin:/usr/bin; export PATH\n")
	b.WriteString(fmt.Sprintf("UPLOAD_BASE=%s\n", transport.ShellQuote(strings.TrimRight(uploadBase, "/"))))
	b.WriteString(fmt.Sprintf("REPORT_URL=%s\n", transport.ShellQuote(reportURL)))
	b.WriteString("report() { printf '%s\\n' \"$1\"; printf '%s' \"$1\" | curl -fsSL -X POST --data-binary @- \"$REPORT_URL\" >/dev/null 2>&1 || true; }\n")
	b.WriteString("for tool in curl nanddump md5sum awk head hexdump; do\n")
	b.WriteString("  which \"$tool\" >/dev/null 2>&1 || { report \"FAIL: missing required tool: ${tool}\"; exit 14; }\n")
	b.WriteString("done\n")
	b.WriteString("grep -q '^mtd9: .*\"0:ART\"$' /proc/mtd || { report 'FAIL: mtd9 is not 0:ART (refusing to continue — MF286D?)'; exit 11; }\n")
	b.WriteString("grep -q '^mtd10: .*\"mac\"$' /proc/mtd || { report 'FAIL: mtd10 is not mac'; exit 12; }\n")
	b.WriteString("grep -q '^mtd17: 01d00000 .*\"rootfs\"$' /proc/mtd || { report 'FAIL: mtd17 is not 29 MiB rootfs'; exit 13; }\n")
	b.WriteString("UBI0_MTD=$(cat /sys/class/ubi/ubi0/mtd_num 2>/dev/null || echo unknown)\n")
	b.WriteString("BAD_PEBS=$(cat /sys/class/ubi/ubi0/bad_peb_count 2>/dev/null || echo unknown)\n")
	b.WriteString("FIT_HEX=$(head -c 4 /dev/ubi0_0 2>/dev/null | hexdump -v -e '1/1 \"%02x\"' || echo unreadable)\n")
	b.WriteString("report \"MTD_OK mtd9=0:ART mtd10=mac mtd17=rootfs ubi0_mtd=${UBI0_MTD} bad_pebs=${BAD_PEBS} stock_ubi0_0_magic=${FIT_HEX}\"\n")
	b.WriteString("dump_one() {\n")
	b.WriteString("  idx=\"$1\"; fname=\"$2\"; is_nand=\"$3\"\n")
	b.WriteString("  attempt=1\n")
	b.WriteString("  while [ \"$attempt\" -le 3 ]; do\n")
	b.WriteString("    if [ \"$is_nand\" = \"1\" ]; then\n")
	b.WriteString("      dev_md5=$(nanddump --bb=padbad \"/dev/mtd${idx}\" | md5sum | awk '{print $1}')\n")
	b.WriteString("      if nanddump --bb=padbad \"/dev/mtd${idx}\" | curl -fsSL -T- \"${UPLOAD_BASE}/${fname}?md5=${dev_md5}\" >/dev/null; then\n")
	b.WriteString("        report \"VERIFIED mtd${idx} -> ${fname} md5=${dev_md5}\"\n")
	b.WriteString("        return 0\n")
	b.WriteString("      fi\n")
	b.WriteString("    else\n")
	b.WriteString("      dev_md5=$(cat \"/dev/mtdblock${idx}\" | md5sum | awk '{print $1}')\n")
	b.WriteString("      if cat \"/dev/mtdblock${idx}\" | curl -fsSL -T- \"${UPLOAD_BASE}/${fname}?md5=${dev_md5}\" >/dev/null; then\n")
	b.WriteString("        report \"VERIFIED mtd${idx} -> ${fname} md5=${dev_md5}\"\n")
	b.WriteString("        return 0\n")
	b.WriteString("      fi\n")
	b.WriteString("    fi\n")
	b.WriteString("    report \"WARN: retry ${attempt}/3 for mtd${idx} (${fname}) — live YAFFS2 write or transient transfer error\"\n")
	b.WriteString("    attempt=$((attempt + 1))\n")
	b.WriteString("    sleep 1\n")
	b.WriteString("  done\n")
	b.WriteString("  report \"FAIL: mtd${idx} (${fname}) failed after 3 attempts\"\n")
	b.WriteString("  return 1\n")
	b.WriteString("}\n")
	for _, spec := range MF289FPartitions {
		if skipFiles[spec.File] {
			b.WriteString(fmt.Sprintf("report 'SKIP mtd%d (%s) — already verified on PC'\n", spec.Index, spec.File))
			continue
		}
		nandFlag := "0"
		if spec.IsNAND {
			nandFlag = "1"
		}
		b.WriteString(fmt.Sprintf("dump_one %d %s %s\n", spec.Index, spec.File, nandFlag))
	}
	b.WriteString("report 'ALL_20_PARTITIONS_UPLOADED_OK'\n")
	return b.String()
}
