package backup

import (
	"bytes"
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

	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/device"
	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/testdata"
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
		{"stock rejects OpenWrt mtd7", withStockMTD9, false, "mtd7 name mismatch"},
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
	if !strings.Contains(string(scriptBody), `mtd0: 00040000 00010000 \"0:SBL1\"`) {
		t.Fatalf("relay script does not enforce the exact erase size: %s", scriptBody)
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
