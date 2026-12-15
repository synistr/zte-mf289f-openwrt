package backup

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/device"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/testdata"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/transport"
)

func TestPartitionTableSumsTo130MiB(t *testing.T) {
	if len(MF289FPartitions) != 20 {
		t.Fatalf("expected 20 partitions, got %d", len(MF289FPartitions))
	}
	var sum int64
	for i, p := range MF289FPartitions {
		if p.Index != i {
			t.Fatalf("partition index mismatch at %d: %+v", i, p)
		}
		sum += p.ExpectedSize
	}
	if sum != ExpectedTotalBytes {
		t.Fatalf("partition sum mismatch: got %d, expected %d", sum, ExpectedTotalBytes)
	}
}

func TestDetectMF286DLayout(t *testing.T) {
	entries, err := ParseProcMTD(testdata.MF286DOpenWrtMTD)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := DetectProfileFromMTD(entries, true)
	if err != nil {
		t.Fatal(err)
	}
	if profile.ID != device.MF286D || profile.ARTMTD != 1 || profile.RootfsMTD != 9 || profile.UBootMTD != 18 {
		t.Fatalf("unexpected MF286D profile: %+v", profile)
	}
	if err := ValidateMF289FMTDTable(entries, true); err == nil {
		t.Fatal("MF286D layout must not pass the MF289F guard")
	}
	entries["mtd9"] = MTDEntry{Dev: "mtd9", Size: 0x1d00000, EraseSize: 0x10000, Name: "rootfs"}
	if err := ValidateMTDTable(entries, profile, true); err == nil || !strings.Contains(err.Error(), "erase size") {
		t.Fatalf("expected strict erase-size failure, got %v", err)
	}
}

func TestParseAndValidateProcMTD(t *testing.T) {
	const openWrt = testdata.OpenWrtMTD
	withStockMTD7 := strings.Replace(openWrt, `"0:reserved1"`, `"reserved1"`, 1)
	withStockMTD9 := strings.Replace(openWrt, `"ART"`, `"0:ART"`, 1)
	stock := strings.Replace(withStockMTD7, `"ART"`, `"0:ART"`, 1)

	for _, tc := range []struct {
		name              string
		table             string
		allowOpenWrtNames bool
		wantErr           string
	}{
		{"stock", stock, false, ""},
		{"DE B08 capture", testdata.StockMF289FMTD, false, ""},
		{"stock prefixed mtd7", withStockMTD9, false, ""},
		{"stock inconsistent mtd7", strings.Replace(testdata.StockMF289FMTD, "0:reserved1", "0:reserved2", 1), false, "mtd7 name mismatch"},
		{"stock rejects OpenWrt mtd9", withStockMTD7, false, "mtd9 name mismatch"},
		{"OpenWrt capture", openWrt, true, ""},
		{"OpenWrt with unprefixed reserved1", withStockMTD7, true, ""},
		{"OpenWrt with prefixed ART", withStockMTD9, true, ""},
		{"wrong reserved name", strings.Replace(openWrt, "0:reserved1", "0:reserved2", 1), true, "mtd7 name mismatch"},
		{"wrong reserved size", strings.Replace(openWrt, "00050000", "00040000", 1), true, "size mismatch"},
		{"missing mtd7", strings.Replace(openWrt, "mtd7:", "mtd27:", 1), true, "missing mtd7"},
		{"unexpected prefix", strings.Replace(openWrt, `"mac"`, `"0:mac"`, 1), true, "mtd10 name mismatch"},
		{"missing prefix", strings.Replace(openWrt, `"0:APPSBL"`, `"APPSBL"`, 1), true, "mtd6 name mismatch"},
		{"MF286D", strings.Replace(openWrt, `"ART"`, `"rootfs"`, 1), true, "MF286D"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entries, err := ParseProcMTD(tc.table)
			if err != nil {
				t.Fatal(err)
			}
			err = ValidateMF289FMTDTable(entries, tc.allowOpenWrtNames)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestRelayBackupSessionUploadValidation(t *testing.T) {
	dir := t.TempDir()
	sess, err := StartRelayBackupSession("127.0.0.1", "127.0.0.1", dir, nil, nil)
	if err != nil {
		t.Fatalf("StartRelayBackupSession failed: %v", err)
	}
	defer sess.Close()

	// Use mtd3 (0:CDT, 64 KiB) for fast verified PUT testing
	payload := bytes.Repeat([]byte{0x5a, 0xa5}, 32768)
	sum := md5.Sum(payload)
	md5Hex := hex.EncodeToString(sum[:])

	uploadURL := fmt.Sprintf("%s/%s/upload/mtd03.bin?md5=%s", sess.Relay.BaseURL(), sess.Relay.Token(), md5Hex)

	// 1. Wrong MD5 must fail with 409 Conflict and leave no file
	badMD5URL := fmt.Sprintf("%s/%s/upload/mtd03.bin?md5=%s", sess.Relay.BaseURL(), sess.Relay.Token(), strings.Repeat("0", 32))
	req, _ := http.NewRequest(http.MethodPut, badMD5URL, bytes.NewReader(payload))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 for bad MD5, got %d", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(dir, "mtd03.bin")); !os.IsNotExist(err) {
		t.Fatal("corrupt partition file should not be finalized")
	}

	// 2. Wrong size must fail with 400 Bad Request
	req, _ = http.NewRequest(http.MethodPut, uploadURL, bytes.NewReader(payload[:1024]))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for truncated upload, got %d", resp.StatusCode)
	}

	// 3. Valid upload must succeed and record verified manifest entry
	req, _ = http.NewRequest(http.MethodPut, uploadURL, bytes.NewReader(payload))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for valid upload, got %d", resp.StatusCode)
	}
	got, err := os.ReadFile(filepath.Join(dir, "mtd03.bin"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("saved mtd03.bin mismatch: err=%v len=%d", err, len(got))
	}
	if rec, ok := sess.Manifest.Partitions["mtd3"]; !ok || !rec.Verified || rec.MD5 != md5Hex {
		t.Fatalf("unexpected manifest record for mtd3: %+v", rec)
	}
	snap := sess.Snapshot()
	if snap.VerifiedCount != 1 || snap.TotalCount != 20 || snap.Done {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	// 4. Generated relay script must pass `sh -n` syntax check
	scriptResp, err := http.Get(sess.ScriptURL)
	if err != nil {
		t.Fatal(err)
	}
	scriptBody, _ := io.ReadAll(scriptResp.Body)
	scriptResp.Body.Close()
	if !strings.Contains(string(scriptBody), `mtd0: 00040000 00010000 "0:SBL1"`) {
		t.Fatalf("relay script does not enforce the exact erase size: %s", scriptBody)
	}
	if !strings.Contains(string(scriptBody), `nanddump -q --bb=padbad`) {
		t.Fatalf("relay script missing quiet nanddump flag: %s", scriptBody)
	}
	if shPath, err := exec.LookPath("sh"); err == nil {
		cmd := exec.Command(shPath, "-n")
		cmd.Stdin = bytes.NewReader(scriptBody)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("relay backup.sh failed sh -n: %v\n%s", err, string(out))
		}
	}

	// 5. Starting a new session on the same dir must skip already-verified mtd03.bin
	sess2, err := StartRelayBackupSession("127.0.0.1", "127.0.0.1", dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess2.Close()
	resp2, err := http.Get(sess2.ScriptURL)
	if err != nil {
		t.Fatal(err)
	}
	script2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if !strings.Contains(string(script2), "SKIP mtd3 (mtd03.bin)") {
		t.Fatalf("expected resumed script to skip verified mtd03.bin")
	}
}

type backupDestinationRunner struct{ t *testing.T }

func (r backupDestinationRunner) Mode() string { return "test" }
func (r backupDestinationRunner) Run(_ context.Context, cmd string) (*transport.ShellResult, error) {
	if cmd != "cat /proc/mtd" {
		r.t.Fatalf("unexpected command during destination validation: %s", cmd)
	}
	stock := testdata.StockMF289FMTD
	return &transport.ShellResult{Stdout: stock}, nil
}
func (r backupDestinationRunner) Stream(context.Context, string, io.Writer) (*transport.ShellResult, error) {
	r.t.Fatal("streaming began before checking every partition")
	return nil, nil
}

func TestBackupWritersPreserveAmbiguousDestinations(t *testing.T) {
	for name, raw := range map[string]string{
		"missing": "", "invalid": "{", "no map": `{"device_id":"mf289f"}`,
		"empty map":   `{"device_id":"mf289f","partitions":{}}`,
		"other model": `{"device_id":"mf286d","partitions":{}}`,
		"unreadable":  "directory",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			manifest := filepath.Join(dir, "manifest.json")
			if raw == "directory" {
				if err := os.Mkdir(manifest, 0700); err != nil {
					t.Fatal(err)
				}
			} else if raw != "" {
				if err := os.WriteFile(manifest, []byte(raw), 0600); err != nil {
					t.Fatal(err)
				}
			}
			// A conflict in the last partition must stop the first write.
			sentinel := filepath.Join(dir, "mtd19.bin")
			if err := os.WriteFile(sentinel, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := RunAutomatedBackup(context.Background(), backupDestinationRunner{t}, dir, nil); err == nil || !strings.Contains(err.Error(), "fresh directory") {
				t.Fatalf("automated writer: %v", err)
			}
			sess, err := StartRelayBackupSession("127.0.0.1", "127.0.0.1", dir, nil, nil)
			if sess != nil {
				sess.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "fresh directory") {
				t.Fatalf("relay writer: %v", err)
			}
			if b, err := os.ReadFile(sentinel); err != nil || string(b) != "original" {
				t.Fatalf("sentinel changed: %q, %v", b, err)
			}
			if raw != "directory" {
				b, err := os.ReadFile(manifest)
				if raw == "" && !os.IsNotExist(err) || string(b) != raw {
					t.Fatalf("manifest changed: %q, %v", b, err)
				}
			}
		})
	}
}

func TestBackupLegacyManifestResume(t *testing.T) {
	dir := t.TempDir()
	p := mustProfile(device.MF289F)
	spec := p.Partitions[3]
	path := filepath.Join(dir, spec.File)
	data := make([]byte, spec.ExpectedSize)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	size, mh, sh, err := hashLocalFile(path)
	if err != nil {
		t.Fatal(err)
	}
	legacy := &Manifest{Partitions: map[string]PartitionRecord{spec.MTD: {
		File: spec.File, Size: size, MD5: mh, SHA256: sh, Verified: true,
	}}}
	if err := saveManifestAndChecksums(dir, legacy); err != nil {
		t.Fatal(err)
	}
	m, err := prepareBackupDestination(dir, p)
	if err != nil || m.DeviceID != device.MF289F || len(m.Partitions) != 1 {
		t.Fatalf("resume: %+v %v", m, err)
	}
	if _, err := prepareBackupDestination(dir, mustProfile(device.MF286D)); err == nil {
		t.Fatal("misidentified a legacy MF289F backup")
	}
	data[0]++
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareBackupDestination(dir, p); err == nil {
		t.Fatal("changed partition accepted")
	}
}

func TestBackupVerificationPreservesConflictingChecksum(t *testing.T) {
	dir := t.TempDir()
	spec := MF289FPartitions[0]
	if err := os.WriteFile(filepath.Join(dir, spec.File), make([]byte, spec.ExpectedSize), 0600); err != nil {
		t.Fatal(err)
	}
	bad := strings.Repeat("a", 64)
	m := &Manifest{Partitions: map[string]PartitionRecord{spec.MTD: {SHA256: bad}}}
	if err := saveManifestAndChecksums(dir, m); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyExistingBackupDir(dir); err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
		t.Fatalf("expected a checksum error, got %v", err)
	}
	after, err := loadManifestForProfile(dir, mustProfile(device.MF289F))
	if err != nil || after.Partitions[spec.MTD].SHA256 != bad {
		t.Fatal("offline verification replaced the recorded checksum")
	}
}

type fakePerPartitionRelayRunner struct {
	t           *testing.T
	cancelAfter string
	cancel      context.CancelFunc
	failOnce    map[string]bool
	commands    []string
	dumped      []string
}

func (r *fakePerPartitionRelayRunner) Mode() string { return "mock-chksvr" }
func (r *fakePerPartitionRelayRunner) Stream(context.Context, string, io.Writer) (*transport.ShellResult, error) {
	r.t.Fatal("RunRelayBackup should upload via relay HTTP, not Stream")
	return nil, nil
}
func (r *fakePerPartitionRelayRunner) Run(ctx context.Context, cmd string) (*transport.ShellResult, error) {
	r.commands = append(r.commands, cmd)
	if cmd == "cat /proc/mtd" {
		stock := testdata.StockMF289FMTD
		return &transport.ShellResult{Stdout: stock}, nil
	}
	if strings.Contains(cmd, "MTD_OK device=mf289f") {
		if shPath, err := exec.LookPath("sh"); err == nil {
			check := exec.Command(shPath, "-n")
			check.Stdin = strings.NewReader(cmd)
			if out, err := check.CombinedOutput(); err != nil {
				r.t.Fatalf("preflight cmd failed sh -n: %v\n%s", err, out)
			}
		}
		return &transport.ShellResult{
			Stdout: "MTD_OK device=mf289f art=mtd9 mac=mtd10 rootfs=mtd17 ubi0_mtd=17 bad_pebs=0 stock_ubi0_0_magic=d00dfeed\n",
		}, nil
	}
	// Each partition transfer must be a standalone valid sh command, never monolithic backup.sh.
	if strings.Contains(cmd, "backup.sh") {
		r.t.Fatalf("RunRelayBackup invoked monolithic backup.sh instead of per-partition commands: %s", cmd)
	}
	if shPath, err := exec.LookPath("sh"); err == nil {
		check := exec.Command(shPath, "-n")
		check.Stdin = strings.NewReader(cmd)
		if out, err := check.CombinedOutput(); err != nil {
			r.t.Fatalf("partition cmd failed sh -n: %v\n%s", err, out)
		}
	}
	// Parse target URL prefix 'http://.../upload/mtdNN.bin?md5='
	start := strings.Index(cmd, "'http://")
	if start < 0 {
		r.t.Fatalf("missing upload URL in partition cmd: %s", cmd)
	}
	end := strings.Index(cmd[start+1:], "'")
	if end < 0 {
		r.t.Fatalf("unterminated upload URL in partition cmd: %s", cmd)
	}
	urlPrefix := cmd[start+1 : start+1+end]
	fileName := filepath.Base(strings.Split(urlPrefix, "?")[0])
	var matched PartitionSpec
	found := false
	for _, spec := range MF289FPartitions {
		if spec.File == fileName {
			matched = spec
			found = true
			break
		}
	}
	if !found {
		r.t.Fatalf("unknown partition file %q in cmd: %s", fileName, cmd)
	}
	if matched.IsNAND && !strings.Contains(cmd, "nanddump -q --bb=padbad") {
		r.t.Fatalf("NAND partition %s missing quiet nanddump: %s", matched.MTD, cmd)
	}
	r.dumped = append(r.dumped, matched.MTD)

	payload := bytes.Repeat([]byte{byte(matched.Index + 1)}, int(matched.ExpectedSize))
	sum := md5.Sum(payload)
	md5Hex := hex.EncodeToString(sum[:])
	if r.failOnce[matched.MTD] {
		delete(r.failOnce, matched.MTD)
		// Simulate transient YAFFS2 MD5 mismatch -> HTTP 409 Conflict -> curl exit 22
		req, _ := http.NewRequestWithContext(ctx, http.MethodPut, urlPrefix+strings.Repeat("0", 32), bytes.NewReader(payload))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		resp.Body.Close()
		return &transport.ShellResult{ExitCode: 22, Stdout: "curl: (22) The requested URL returned error: 409"}, nil
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPut, urlPrefix+md5Hex, bytes.NewReader(payload))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &transport.ShellResult{ExitCode: 22}, nil
	}
	if matched.MTD == r.cancelAfter && r.cancel != nil {
		r.cancel()
	}
	return &transport.ShellResult{ExitCode: 0}, nil
}

func TestRunRelayBackupPerPartitionRetryCancelAndResume(t *testing.T) {
	dir := t.TempDir()
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()

	runner1 := &fakePerPartitionRelayRunner{
		t:           t,
		cancelAfter: "mtd1",
		cancel:      cancel1,
		failOnce:    map[string]bool{"mtd1": true},
	}
	_, err := RunRelayBackup(ctx1, runner1, "127.0.0.1", "127.0.0.1", dir, nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled after mtd1, got: %v", err)
	}
	// Expect mtd0 (once) + mtd1 (failed once + retried once), never mtd2.
	wantRun1 := []string{"mtd0", "mtd1", "mtd1"}
	if strings.Join(runner1.dumped, ",") != strings.Join(wantRun1, ",") {
		t.Fatalf("unexpected run1 partition sequence: got=%v want=%v", runner1.dumped, wantRun1)
	}

	// Resume in the same directory: mtd0 and mtd1 must be skipped, and mtd2 dumped immediately.
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	var skipped []string
	runner2 := &fakePerPartitionRelayRunner{
		t:           t,
		cancelAfter: "mtd2",
		cancel:      cancel2,
		failOnce:    map[string]bool{},
	}
	_, err = RunRelayBackup(ctx2, runner2, "127.0.0.1", "127.0.0.1", dir, func(p Progress) {
		if p.Phase == "skipped" {
			skipped = append(skipped, p.Partition)
		}
	}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled after mtd2 on resume, got: %v", err)
	}
	if strings.Join(skipped, ",") != "mtd0,mtd1" {
		t.Fatalf("expected mtd0,mtd1 skipped on resume, got %v", skipped)
	}
	if strings.Join(runner2.dumped, ",") != "mtd2" {
		t.Fatalf("expected only mtd2 dumped on resume before cancel, got %v", runner2.dumped)
	}

	// Also verify every NAND partition command syntax and -q flag.
	for _, spec := range MF289FPartitions {
		cmd := buildRelayPartitionCmd(spec, "http://127.0.0.1:12345/tok/upload")
		if spec.IsNAND && !strings.Contains(cmd, "nanddump -q --bb=padbad") {
			t.Fatalf("missing nanddump -q on %s: %s", spec.MTD, cmd)
		}
		if shPath, err := exec.LookPath("sh"); err == nil {
			check := exec.Command(shPath, "-n")
			check.Stdin = strings.NewReader(cmd)
			if out, err := check.CombinedOutput(); err != nil {
				t.Fatalf("partition cmd for %s failed sh -n: %v\n%s", spec.MTD, err, out)
			}
		}
	}
}

func TestStockBackupCommandsMatchCapture(t *testing.T) {
	profile := mustProfile(device.MF289F)
	for _, cmd := range []string{buildRelayPreflightCmd(profile), buildRelayBackupScript(profile, "", "", nil)} {
		for _, row := range strings.Split(strings.TrimSpace(testdata.StockMF289FMTD), "\n")[1:21] {
			if !strings.Contains(cmd, "grep -q '^"+row+"$' /proc/mtd") {
				t.Fatalf("stock guard missing %q", row)
			}
		}
	}
}

func TestOfflineBackupMeasurement(t *testing.T) {
	profile := mustProfile(device.MF289F)
	dir := t.TempDir()
	first := profile.Partitions[0]
	if err := os.WriteFile(filepath.Join(dir, first.File), make([]byte, first.ExpectedSize), 0600); err != nil {
		t.Fatal(err)
	}
	// Deliberately omit the second partition. No large, device-specific fixture required.
	m := &Manifest{Partitions: map[string]PartitionRecord{}}
	if _, err := verifyExistingBackupDirForProfile(dir, m, profile); err == nil || !strings.Contains(err.Error(), profile.Partitions[1].File) {
		t.Fatal(err)
	}
	rec := m.Partitions[first.MTD]
	if rec.OnDeviceMD5 != "" || rec.MD5 == "" {
		t.Fatal("incorrect provenance for offline file")
	}
	rec.OnDeviceMD5 = strings.Repeat("0", 32)
	m.Partitions[first.MTD] = rec
	if _, err := verifyExistingBackupDirForProfile(dir, m, profile); err == nil || !strings.Contains(err.Error(), "on-device") {
		t.Fatal("ignored conflicting device digest", err)
	}
	if err := saveManifestAndChecksums(dir, m); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareBackupDestination(dir, profile); err == nil {
		t.Fatal("resumed despite conflicting device digest")
	}
}
