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
)

func buildStockProcMTD() string {
	var b strings.Builder
	b.WriteString("dev:    size   erasesize  name\n")
	for _, p := range MF289FPartitions {
		es := 0x00010000
		if p.IsNAND {
			es = 0x00020000
		}
		b.WriteString(fmt.Sprintf("%s: %08x %08x %q\n", p.MTD, p.ExpectedSize, es, p.ExpectedName))
	}
	return b.String()
}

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

func TestParseAndValidateProcMTD(t *testing.T) {
	entries, err := ParseProcMTD(buildStockProcMTD())
	if err != nil {
		t.Fatalf("ParseProcMTD failed: %v", err)
	}
	if err := ValidateMF289FMTDTable(entries, false); err != nil {
		t.Fatalf("ValidateMF289FMTDTable stock failed: %v", err)
	}

	// OpenWrt labels mtd9 as "ART" instead of stock "0:ART"
	owrt := make(map[string]MTDEntry, len(entries))
	for k, v := range entries {
		owrt[k] = v
	}
	e9 := owrt["mtd9"]
	e9.Name = "ART"
	owrt["mtd9"] = e9
	if err := ValidateMF289FMTDTable(owrt, false); err == nil {
		t.Fatal("expected strict stock check to reject mtd9=ART")
	}
	if err := ValidateMF289FMTDTable(owrt, true); err != nil {
		t.Fatalf("expected OpenWrt check to accept mtd9=ART, got: %v", err)
	}

	// MF286D inverted layout (mtd9 == rootfs) must always abort
	mf286d := make(map[string]MTDEntry, len(entries))
	for k, v := range entries {
		mf286d[k] = v
	}
	bad9 := mf286d["mtd9"]
	bad9.Name = "rootfs"
	mf286d["mtd9"] = bad9
	if err := ValidateMF289FMTDTable(mf286d, true); err == nil || !strings.Contains(err.Error(), "MF286D") {
		t.Fatalf("expected MF286D abort error, got: %v", err)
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
