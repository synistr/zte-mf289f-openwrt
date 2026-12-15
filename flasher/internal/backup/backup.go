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

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/device"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/fit"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/transport"
)

// PartitionSpec remains an alias for callers that render partition metadata.
type PartitionSpec = device.PartitionSpec

// ExpectedTotalBytes is the exact sum across mtd0..mtd19 (130 MiB).
const ExpectedTotalBytes = device.ExpectedTotalBytes

// MF289FPartitions lists all 20 SPI-NOR (mtd0..mtd7) and SPI-NAND (mtd8..mtd19) partitions.
var (
	MF289FPartitions = mustProfile(device.MF289F).Partitions
	MF286DPartitions = mustProfile(device.MF286D).Partitions
)

func mustProfile(id string) device.Profile {
	p, ok := device.ByID(id)
	if !ok {
		panic("missing built-in device profile " + id)
	}
	return p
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
	DeviceID   string                     `json:"device_id"`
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

// ValidateMTDTable checks every static partition name and size for one profile.
func ValidateMTDTable(entries map[string]MTDEntry, profile device.Profile, allowOpenWrtNames bool) error {
	for _, spec := range profile.Partitions {
		e, ok := entries[spec.MTD]
		if !ok {
			return fmt.Errorf("missing %s (%s) in /proc/mtd", spec.MTD, spec.ExpectedName)
		}
		allowAlias := allowOpenWrtNames && spec.OpenWrtName != ""
		nameOK := e.Name == spec.ExpectedName || (spec.AlternateName != "" && e.Name == spec.AlternateName) || (allowAlias && e.Name == spec.OpenWrtName)
		if !nameOK {
			if profile.ID == device.MF289F && spec.Index == 9 && e.Name == "rootfs" {
				return fmt.Errorf("ABORT: mtd9 is %q (looks like ZTE MF286D, NOT MF289F where mtd9 is 0:ART!)", e.Name)
			}
			expected := strconv.Quote(spec.ExpectedName)
			if spec.AlternateName != "" {
				expected += " or " + strconv.Quote(spec.AlternateName)
			}
			if allowAlias {
				expected += " or " + strconv.Quote(spec.OpenWrtName)
			}
			return fmt.Errorf("partition %s name mismatch: got %q, expected %s", spec.MTD, e.Name, expected)
		}
		if e.Size != spec.ExpectedSize {
			return fmt.Errorf("partition %s (%s) size mismatch: got 0x%x, expected 0x%x", spec.MTD, e.Name, e.Size, spec.ExpectedSize)
		}
		if e.EraseSize != spec.EraseSize {
			return fmt.Errorf("partition %s (%s) erase size mismatch: got 0x%x, expected 0x%x", spec.MTD, e.Name, e.EraseSize, spec.EraseSize)
		}
	}
	return nil
}

// DetectProfileFromMTD returns the one profile matching all static partitions.
func DetectProfileFromMTD(entries map[string]MTDEntry, allowOpenWrtNames bool) (device.Profile, error) {
	var reasons []string
	for _, profile := range device.Profiles() {
		if err := ValidateMTDTable(entries, profile, allowOpenWrtNames); err == nil {
			return profile, nil
		} else {
			reasons = append(reasons, profile.ID+": "+err.Error())
		}
	}
	return device.Profile{}, fmt.Errorf("unsupported MTD layout (%s)", strings.Join(reasons, "; "))
}

// ValidateMF289FMTDTable preserves the original strict MF289F API.
func ValidateMF289FMTDTable(entries map[string]MTDEntry, allowOpenWrtNames bool) error {
	return ValidateMTDTable(entries, mustProfile(device.MF289F), allowOpenWrtNames)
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

// A missing manifest is allowed for explicit offline verification of raw dumps.
// A present but unreadable manifest must never silently discard the saved hashes.
func loadManifestForProfile(dir string, profile device.Profile) (*Manifest, error) {
	path := filepath.Join(dir, "manifest.json")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return &Manifest{
			CreatedAt:  time.Now().UTC().Format(time.RFC3339),
			DeviceID:   profile.ID,
			Device:     profile.Model,
			Partitions: make(map[string]PartitionRecord),
		}, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("manifest.json is not a regular file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("invalid manifest.json: %w", err)
	}
	if m.Partitions == nil {
		return nil, errors.New("manifest.json has no partition records")
	}
	if m.DeviceID == "" {
		m.DeviceID = device.MF289F // legacy, single-model manifests
	}
	return &m, nil
}

// Validate every existing dump before either writer creates the first file.
// Only verified files still on disk count towards a resumed capture.
func prepareBackupDestination(dir string, profile device.Profile) (*Manifest, error) {
	m, err := loadManifestForProfile(dir, profile)
	if err != nil {
		return nil, fmt.Errorf("cannot resume backup, use a fresh directory: %w", err)
	}
	if m.DeviceID != profile.ID {
		return nil, fmt.Errorf("backup directory belongs to %s, selected profile is %s, use a fresh directory", m.DeviceID, profile.ID)
	}
	for _, spec := range profile.Partitions {
		path := filepath.Join(dir, spec.File)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			delete(m.Partitions, spec.MTD)
			continue
		}
		if err != nil {
			return nil, err
		}
		rec := m.Partitions[spec.MTD]
		if !info.Mode().IsRegular() || !rec.Verified || rec.File != spec.File || rec.Size != spec.ExpectedSize || info.Size() != spec.ExpectedSize {
			return nil, fmt.Errorf("cannot verify existing %s against manifest.json, use a fresh directory", path)
		}
		size, md5sum, sha, err := hashLocalFile(path)
		if err != nil {
			return nil, err
		}
		if size != spec.ExpectedSize || md5sum != rec.MD5 || sha != rec.SHA256 || (rec.OnDeviceMD5 != "" && !strings.EqualFold(rec.OnDeviceMD5, md5sum)) {
			return nil, fmt.Errorf("existing %s differs from manifest.json, use a fresh directory", path)
		}
	}
	m.Device = profile.Model
	if len(m.Partitions) != len(profile.Partitions) {
		m.Verified = false
		m.Audit = nil
	}
	return m, nil
}

func profileForManifest(m *Manifest) (device.Profile, error) {
	id := m.DeviceID
	if id == "" {
		id = device.MF289F
	}
	profile, ok := device.ByID(id)
	if !ok {
		return device.Profile{}, fmt.Errorf("unsupported backup device_id %q", id)
	}
	return profile, nil
}

func saveManifestAndChecksums(dir string, m *Manifest) error {
	profile, err := profileForManifest(m)
	if err != nil {
		return err
	}
	var total int64
	allOK := len(m.Partitions) == len(profile.Partitions)
	var shaLines []string

	for _, spec := range profile.Partitions {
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
	profile, err := DetectProfileFromMTD(entries, false)
	if err != nil {
		return nil, err
	}

	m, err := prepareBackupDestination(dir, profile)
	if err != nil {
		return nil, err
	}

	for i, spec := range profile.Partitions {
		select {
		case <-ctx.Done():
			return m, ctx.Err()
		default:
		}

		dstPath := filepath.Join(dir, spec.File)
		if rec, ok := m.Partitions[spec.MTD]; ok {
			if onProgress != nil {
				onProgress(Progress{
					Index: i + 1, Total: len(profile.Partitions), Partition: spec.MTD, Name: spec.ExpectedName,
					Phase: "skipped", Bytes: rec.Size, MD5: rec.MD5,
					Message: fmt.Sprintf("%s (%s) already verified on disk (%d bytes)", spec.MTD, spec.ExpectedName, rec.Size),
				})
			}
			continue
		}

		if onProgress != nil {
			onProgress(Progress{
				Index: i + 1, Total: len(profile.Partitions), Partition: spec.MTD, Name: spec.ExpectedName,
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
					Index: i + 1, Total: len(profile.Partitions), Partition: spec.MTD, Name: spec.ExpectedName,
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
						Index: i + 1, Total: len(profile.Partitions), Partition: spec.MTD, Name: spec.ExpectedName,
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
				Index: i + 1, Total: len(profile.Partitions), Partition: spec.MTD, Name: spec.ExpectedName,
				Phase: "verified", Bytes: streamRes.Bytes, MD5: streamRes.MD5,
				Message: fmt.Sprintf("%s (%s) verified: %d B, md5=%s", spec.MTD, spec.ExpectedName, streamRes.Bytes, streamRes.MD5),
			})
		}
	}

	audit, err := fit.AuditBackupDirForProfile(dir, profile)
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
	m, err := loadManifestForProfile(dir, mustProfile(device.MF289F))
	if err != nil {
		return nil, err
	}
	profile, err := profileForManifest(m)
	if err != nil {
		return nil, err
	}
	return verifyExistingBackupDirForProfile(dir, m, profile)
}

// VerifyExistingBackupDirForProfile validates a backup against one explicit profile.
func VerifyExistingBackupDirForProfile(dir, profileID string) (*Manifest, error) {
	profile, ok := device.ByID(profileID)
	if !ok {
		return nil, fmt.Errorf("unsupported device profile %q", profileID)
	}
	m, err := loadManifestForProfile(dir, profile)
	if err != nil {
		return nil, err
	}
	if m.DeviceID != profile.ID {
		return nil, fmt.Errorf("backup manifest device_id=%q, expected %q", m.DeviceID, profile.ID)
	}
	return verifyExistingBackupDirForProfile(dir, m, profile)
}

func verifyExistingBackupDirForProfile(dir string, m *Manifest, profile device.Profile) (*Manifest, error) {
	var total int64
	for _, spec := range profile.Partitions {
		p := filepath.Join(dir, spec.File)
		sz, fMD5, fSHA, err := hashLocalFile(p)
		if err != nil {
			return nil, fmt.Errorf("missing or unreadable %s (%s): %w", spec.File, spec.ExpectedName, err)
		}
		if sz != spec.ExpectedSize {
			return nil, fmt.Errorf("%s size mismatch: got %d bytes, expected %d", spec.File, sz, spec.ExpectedSize)
		}
		prev := m.Partitions[spec.MTD]
		if prev.MD5 != "" && prev.MD5 != fMD5 {
			return nil, fmt.Errorf("%s MD5 mismatch vs manifest.json: disk=%s manifest=%s", spec.File, fMD5, prev.MD5)
		}
		if prev.SHA256 != "" && prev.SHA256 != fSHA {
			return nil, fmt.Errorf("%s SHA256 mismatch vs manifest.json", spec.File)
		}
		// Offline verification cannot supply a missing on-device measurement.
		if prev.OnDeviceMD5 != "" && !strings.EqualFold(prev.OnDeviceMD5, fMD5) {
			return nil, fmt.Errorf("%s MD5 mismatch vs on-device measurement", spec.File)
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
			OnDeviceMD5: prev.OnDeviceMD5,
			SHA256:      fSHA,
			Verified:    true,
		}
		total += sz
	}
	if total != ExpectedTotalBytes {
		return nil, fmt.Errorf("total backup size mismatch: %d != %d", total, ExpectedTotalBytes)
	}
	audit, err := fit.AuditBackupDirForProfile(dir, profile)
	if err != nil {
		return nil, fmt.Errorf("offline backup audit failed: %w", err)
	}
	m.Audit = audit
	m.DeviceID = profile.ID
	m.Device = profile.Model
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
	Profile    device.Profile
	Relay      *transport.LANRelayServer
	ScriptURL  string
	ShellCmd   string
	uploadBase string
	Manifest   *Manifest
	Done       bool
	LastError  string
	onProgress func(Progress)
	onLog      func(string)
}

// StartRelayBackupSession starts a LAN relay session that serves backup.sh and accepts
// verified PUT uploads for mtd00.bin..mtd19.bin.
func StartRelayBackupSession(localIP, routerIP, dir string, onProgress func(Progress), onLog func(string)) (*RelayBackupSession, error) {
	return StartRelayBackupSessionForProfile(localIP, routerIP, dir, device.MF289F, onProgress, onLog)
}

// StartRelayBackupSessionForProfile starts a relay constrained to one exact device layout.
// A complete, audited local backup returns a finished session without a listener.
func StartRelayBackupSessionForProfile(localIP, routerIP, dir, profileID string, onProgress func(Progress), onLog func(string)) (*RelayBackupSession, error) {
	profile, ok := device.ByID(profileID)
	if !ok {
		return nil, fmt.Errorf("unsupported device profile %q", profileID)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create backup dir: %w", err)
	}
	m, err := prepareBackupDestination(dir, profile)
	if err != nil {
		return nil, err
	}
	s := &RelayBackupSession{
		Dir:        dir,
		Profile:    profile,
		Manifest:   m,
		onProgress: onProgress,
		onLog:      onLog,
	}

	skipFiles := make(map[string]bool)
	byFile := make(map[string]PartitionSpec, len(profile.Partitions))
	for _, spec := range profile.Partitions {
		if _, ok := m.Partitions[spec.MTD]; ok {
			skipFiles[spec.File] = true
			continue
		}
		byFile[spec.File] = spec
	}

	if len(byFile) == 0 {
		// prepareBackupDestination checked every file and digest. No upload
		// will arrive to trigger the final audit, so perform it here.
		audit, err := fit.AuditBackupDirForProfile(dir, profile)
		if err != nil {
			return nil, fmt.Errorf("offline backup audit failed: %w", err)
		}
		m.Audit = audit
		if err := saveManifestAndChecksums(dir, m); err != nil {
			return nil, err
		}
		if !m.Verified {
			return nil, errors.New("unexpected partition count or size in completed backup")
		}
		s.Done = true
		return s, nil
	}

	relay, err := transport.NewLANRelayServer(localIP, routerIP)
	if err != nil {
		return nil, err
	}
	s.Relay = relay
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
			Index: spec.Index + 1, Total: len(profile.Partitions), Partition: spec.MTD, Name: spec.ExpectedName,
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
		s.LastError = ""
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
			if audit, err := fit.AuditBackupDirForProfile(s.Dir, profile); err == nil {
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
			Index: spec.Index + 1, Total: len(profile.Partitions), Partition: spec.MTD, Name: spec.ExpectedName,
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

	s.uploadBase = strings.TrimRight(uploadBase, "/")
	script := buildRelayBackupScript(profile, uploadBase, reportURL, skipFiles)
	s.ScriptURL = relay.RegisterBytes("backup.sh", "text/plain; charset=utf-8", []byte(script))
	s.ShellCmd = fmt.Sprintf("curl -fsSL %s | sh", s.ScriptURL)
	return s, nil
}

// RunRelayBackup runs the proven relay backup partition-by-partition through any root
// Runner (used by the chkSvr stock root transport), keeping each router command short,
// cancellable, and independently retryable. Manual shells can still run sess.ShellCmd.
// Completion is verified again from the files on disk.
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
	mtdRes, err := runner.Run(ctx, "cat /proc/mtd")
	if err != nil {
		return nil, fmt.Errorf("read /proc/mtd before relay backup: %w", err)
	}
	if mtdRes.ExitCode != 0 {
		return nil, fmt.Errorf("cat /proc/mtd exited with %d before relay backup: %s", mtdRes.ExitCode, strings.TrimSpace(mtdRes.Stderr))
	}
	entries, err := ParseProcMTD(mtdRes.Stdout)
	if err != nil {
		return nil, err
	}
	profile, err := DetectProfileFromMTD(entries, false)
	if err != nil {
		return nil, err
	}
	sess, err := StartRelayBackupSessionForProfile(localIP, routerIP, dir, profile.ID, onProgress, onLog)
	if err != nil {
		return nil, err
	}
	defer sess.Close()

	// 1. Short read-only preflight on the router (tools, all 20 MTD entries, ubi0/mtd_num, bad_pebs, FIT magic).
	preRes, preErr := runner.Run(ctx, buildRelayPreflightCmd(profile))
	if preErr != nil {
		return nil, fmt.Errorf("backup preflight failed: %w", preErr)
	}
	for _, line := range strings.Split(strings.ReplaceAll(preRes.Stdout, "\r\n", "\n"), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			sess.emitLog("[router-backup] " + trimmed)
		}
	}
	if preRes.ExitCode != 0 {
		detail := strings.TrimSpace(preRes.Stderr)
		if detail == "" {
			detail = strings.TrimSpace(preRes.Stdout)
		}
		return nil, fmt.Errorf("backup preflight exited with status %d: %s", preRes.ExitCode, detail)
	}

	// 2. Stream and dual-read verify one partition per router command (matches the live DE B08 procedure).
	total := len(profile.Partitions)
	for _, spec := range profile.Partitions {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if rec, ok := sess.verifiedRecord(spec.MTD); ok {
			sess.emitProgress(Progress{
				Index: spec.Index + 1, Total: total, Partition: spec.MTD, Name: spec.ExpectedName,
				Phase: "skipped", Bytes: rec.Size, MD5: rec.MD5,
				Message: fmt.Sprintf("%s (%s) already verified on disk — skipped", spec.MTD, spec.ExpectedName),
			})
			continue
		}

		partCmd := buildRelayPartitionCmd(spec, sess.uploadBase)
		var lastReason string
		verified := false
		for attempt := 1; attempt <= 3; attempt++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			sess.clearError()
			res, runErr := runner.Run(ctx, partCmd)
			if rec, ok := sess.verifiedRecord(spec.MTD); ok {
				if runErr != nil || (res != nil && res.ExitCode != 0) {
					sess.emitLog(fmt.Sprintf("%s (%s) verified on disk (%s); outer router response ended early.", spec.MTD, spec.ExpectedName, rec.MD5))
				}
				verified = true
				break
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			lastReason = sess.lastError()
			if lastReason == "" {
				if runErr != nil {
					lastReason = runErr.Error()
				} else if res != nil {
					detail := strings.TrimSpace(res.Stderr)
					if detail == "" {
						detail = strings.TrimSpace(res.Stdout)
					}
					if detail != "" {
						lastReason = fmt.Sprintf("exit %d: %s", res.ExitCode, detail)
					} else {
						lastReason = fmt.Sprintf("router upload exited with status %d without completing verification", res.ExitCode)
					}
				} else {
					lastReason = "partition upload did not complete"
				}
			}
			if attempt < 3 {
				sess.emitLog(fmt.Sprintf("WARN: retry %d/3 for %s (%s) — %s", attempt, spec.MTD, spec.ExpectedName, lastReason))
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(time.Second):
				}
			}
		}
		if !verified {
			sess.emitProgress(Progress{
				Index: spec.Index + 1, Total: total, Partition: spec.MTD, Name: spec.ExpectedName,
				Phase:   "failed",
				Message: fmt.Sprintf("%s (%s) failed after 3 attempts: %s", spec.MTD, spec.ExpectedName, lastReason),
			})
			return nil, fmt.Errorf("backup %s (%s) failed after 3 attempts: %s", spec.MTD, spec.ExpectedName, lastReason)
		}
	}

	manifest, err := VerifyExistingBackupDirForProfile(dir, profile.ID)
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
		TotalCount:    len(s.Profile.Partitions),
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

func (s *RelayBackupSession) clearError() {
	s.mu.Lock()
	s.LastError = ""
	s.mu.Unlock()
}

func (s *RelayBackupSession) lastError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.LastError
}

func (s *RelayBackupSession) verifiedRecord(mtd string) (PartitionRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.Manifest.Partitions[mtd]
	return rec, ok && rec.Verified
}

// Close shuts down the relay HTTP server cleanly.
func (s *RelayBackupSession) Close() error {
	if s.Relay != nil {
		return s.Relay.Close()
	}
	return nil
}

// Keep each permitted label tied to the complete, exact stock partition row.
func stockRowCheck(spec PartitionSpec) string {
	check := func(name string) string {
		return fmt.Sprintf("grep -q '^mtd%d: %08x %08x \"%s\"$' /proc/mtd", spec.Index, spec.ExpectedSize, spec.EraseSize, name)
	}
	cmd := check(spec.ExpectedName)
	if spec.AlternateName != "" {
		cmd += " || " + check(spec.AlternateName)
	}
	return cmd
}

func buildRelayPreflightCmd(profile device.Profile) string {
	var b strings.Builder
	b.WriteString("set -eu\n")
	b.WriteString("PATH=/sbin:/usr/sbin:/bin:/usr/bin; export PATH\n")
	b.WriteString("for tool in curl nanddump md5sum awk head hexdump; do\n")
	b.WriteString("  which \"$tool\" >/dev/null 2>&1 || { printf 'FAIL: missing required tool: %s\\n' \"$tool\"; exit 14; }\n")
	b.WriteString("done\n")
	for _, spec := range profile.Partitions {
		b.WriteString(fmt.Sprintf("%s || { printf 'FAIL: %s layout mismatch\\n'; exit 13; }\n",
			stockRowCheck(spec), spec.MTD))
	}
	b.WriteString("UBI0_MTD=$(cat /sys/class/ubi/ubi0/mtd_num 2>/dev/null || echo unknown)\n")
	b.WriteString(fmt.Sprintf("[ \"$UBI0_MTD\" = %s ] || { printf 'FAIL: ubi0 is attached to mtd%%s, expected mtd%s\\n' \"$UBI0_MTD\"; exit 26; }\n",
		transport.ShellQuote(strconv.Itoa(profile.RootfsMTD)), strconv.Itoa(profile.RootfsMTD)))
	b.WriteString("BAD_PEBS=$(cat /sys/class/ubi/ubi0/bad_peb_count 2>/dev/null || echo unknown)\n")
	b.WriteString("FIT_HEX=$(head -c 4 /dev/ubi0_0 2>/dev/null | hexdump -v -e '1/1 \"%02x\"' || echo unreadable)\n")
	b.WriteString(fmt.Sprintf("printf 'MTD_OK device=%s art=mtd%d mac=mtd%d rootfs=mtd%d ubi0_mtd=%%s bad_pebs=%%s stock_ubi0_0_magic=%%s\\n' \"$UBI0_MTD\" \"$BAD_PEBS\" \"$FIT_HEX\"\n",
		profile.ID, profile.ARTMTD, profile.MacMTD, profile.RootfsMTD))
	return b.String()
}

func buildRelayPartitionCmd(spec PartitionSpec, uploadBase string) string {
	var dumpCmd string
	if spec.IsNAND {
		dumpCmd = fmt.Sprintf("nanddump -q --bb=padbad %s", transport.ShellQuote("/dev/"+spec.MTD))
	} else {
		dumpCmd = fmt.Sprintf("cat %s", transport.ShellQuote(fmt.Sprintf("/dev/mtdblock%d", spec.Index)))
	}
	targetPrefix := strings.TrimRight(uploadBase, "/") + "/" + spec.File + "?md5="
	return fmt.Sprintf(
		"set -eu\nPATH=/sbin:/usr/sbin:/bin:/usr/bin; export PATH\ndev_md5=$(%s | md5sum | awk '{print $1}')\n[ -n \"$dev_md5\" ]\n%s | curl -fsSL --connect-timeout 15 -T- %s\"$dev_md5\" >/dev/null\n",
		dumpCmd,
		dumpCmd,
		transport.ShellQuote(targetPrefix),
	)
}

func buildRelayBackupScript(profile device.Profile, uploadBase, reportURL string, skipFiles map[string]bool) string {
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
	for _, spec := range profile.Partitions {
		b.WriteString(fmt.Sprintf("%s || { report 'FAIL: %s layout mismatch'; exit 13; }\n",
			stockRowCheck(spec), spec.MTD))
	}
	b.WriteString("UBI0_MTD=$(cat /sys/class/ubi/ubi0/mtd_num 2>/dev/null || echo unknown)\n")
	b.WriteString(fmt.Sprintf("[ \"$UBI0_MTD\" = %s ] || { report \"FAIL: ubi0 is attached to mtd${UBI0_MTD}, expected mtd%s\"; exit 26; }\n", transport.ShellQuote(strconv.Itoa(profile.RootfsMTD)), strconv.Itoa(profile.RootfsMTD)))
	b.WriteString("BAD_PEBS=$(cat /sys/class/ubi/ubi0/bad_peb_count 2>/dev/null || echo unknown)\n")
	b.WriteString("FIT_HEX=$(head -c 4 /dev/ubi0_0 2>/dev/null | hexdump -v -e '1/1 \"%02x\"' || echo unreadable)\n")
	b.WriteString(fmt.Sprintf("report \"MTD_OK device=%s art=mtd%d mac=mtd%d rootfs=mtd%d ubi0_mtd=${UBI0_MTD} bad_pebs=${BAD_PEBS} stock_ubi0_0_magic=${FIT_HEX}\"\n", profile.ID, profile.ARTMTD, profile.MacMTD, profile.RootfsMTD))
	b.WriteString("dump_one() {\n")
	b.WriteString("  idx=\"$1\"; fname=\"$2\"; is_nand=\"$3\"\n")
	b.WriteString("  attempt=1\n")
	b.WriteString("  while [ \"$attempt\" -le 3 ]; do\n")
	b.WriteString("    if [ \"$is_nand\" = \"1\" ]; then\n")
	b.WriteString("      dev_md5=$(nanddump -q --bb=padbad \"/dev/mtd${idx}\" | md5sum | awk '{print $1}')\n")
	b.WriteString("      if nanddump -q --bb=padbad \"/dev/mtd${idx}\" | curl -fsSL --connect-timeout 15 -T- \"${UPLOAD_BASE}/${fname}?md5=${dev_md5}\" >/dev/null; then\n")
	b.WriteString("        report \"VERIFIED mtd${idx} -> ${fname} md5=${dev_md5}\"\n")
	b.WriteString("        return 0\n")
	b.WriteString("      fi\n")
	b.WriteString("    else\n")
	b.WriteString("      dev_md5=$(cat \"/dev/mtdblock${idx}\" | md5sum | awk '{print $1}')\n")
	b.WriteString("      if cat \"/dev/mtdblock${idx}\" | curl -fsSL --connect-timeout 15 -T- \"${UPLOAD_BASE}/${fname}?md5=${dev_md5}\" >/dev/null; then\n")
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
	for _, spec := range profile.Partitions {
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
