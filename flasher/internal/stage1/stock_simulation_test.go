package stage1

import (
	"bytes"
	"crypto/md5"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/testdata"
)

// All paths below are ordinary files under t.TempDir. The script runs with
// simulated UBI tools. The layout and LEB counts come from the DE B08 capture.
func TestStockStage1(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("requires a POSIX shell")
	}
	const doubles = `
which() { command -v "$1"; }
hexdump() { od -An -tx1 | tr -d ' \n'; }
df() { printf 'header\nvol 0 0 122252\n'; }
fixture_info() { :; }
fixture_resize() {
 echo "resize $5" >> trace
 echo "$5" > sys/class/ubi/ubi0_0/reserved_ebs
 echo "$(($5*126976))" > sys/class/ubi/ubi0_0/data_bytes
}
fixture_update() {
 echo "write $2" >> trace
 if [ "$CASE" = no_restore ]; then : > dev/ubi0_0; return 1; fi
 if [ "$2" = image ]; then
   case "$CASE" in
      rollback) : > dev/ubi0_0; return 1 ;;
      other_marker) echo 1 > sys/class/ubi/ubi0_1/upd_marker ;;
   esac
 fi
 cat "$2" > dev/ubi0_0
}
sync() { echo sync >> trace; [ "$CASE" != sync_error ]; }
`
	script := strings.NewReplacer("/dev/ubi", "./dev/ubi", "/proc/", "./proc/", "/sys/", "./sys/", "/tmp", "./tmp",
		"ubiupdatevol", "fixture_update", "ubirsvol", "fixture_resize", "ubinfo", "fixture_info").Replace(string(EmbeddedStage1Script))
	stock := append([]byte{0xd0, 0x0d, 0xfe, 0xed}, make([]byte, 34*126976-4)...)
	image := append([]byte{0xd0, 0x0d, 0xfe, 0xed}, bytes.Repeat([]byte{1}, 7529680-4)...)
	digest := fmt.Sprintf("%x", md5.Sum(image))
	for _, tc := range []struct {
		name string
		code int
	}{
		{"success", 0}, {"invalid_label", 13}, {"pending", 30}, {"rollback", 31},
		{"no_restore", 32}, {"other_marker", 33}, {"sync_error", 34},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			put := func(path string, data []byte) {
				path = filepath.Join(dir, path)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			read := func(path string) []byte {
				b, err := os.ReadFile(filepath.Join(dir, path))
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			put("image", image)
			put("dev/ubi0_0", stock)
			if err := os.Mkdir(filepath.Join(dir, "tmp"), 0700); err != nil {
				t.Fatal(err)
			}
			put("trace", nil)
			table := testdata.StockMF289FMTD
			if tc.name == "invalid_label" {
				table = strings.Replace(table, "0:reserved1", "0:reserved2", 1)
			}
			put("proc/mtd", []byte(table))
			for key, val := range map[string]string{
				"ubi0/mtd_num": "17", "ubi0/bad_peb_count": "0", "ubi0/volumes_count": "2", "ubi0/avail_eraseblocks": "50",
				"ubi0_0/usable_eb_size": "126976", "ubi0_0/data_bytes": "4317184", "ubi0_0/name": "kernel", "ubi0_0/reserved_ebs": "34", "ubi0_0/corrupted": "0", "ubi0_0/upd_marker": "0",
				"ubi0_1/name": "ubi_rootfs", "ubi0_1/reserved_ebs": "124", "ubi0_1/corrupted": "0", "ubi0_1/upd_marker": "0",
			} {
				put("sys/class/ubi/"+key, []byte(val+"\n"))
			}
			if tc.name == "pending" {
				put("sys/class/ubi/ubi0_1/upd_marker", []byte("1\n"))
			}
			run := func(code int) string {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), sh, "-s", "--", "--profile", "mf289f", "--execute", "--md5", digest, "image")
				cmd.Dir = dir
				cmd.Env = []string{"PATH=/usr/bin:/bin", "CASE=" + tc.name}
				cmd.Stdin = strings.NewReader(doubles + script)
				out, err := cmd.CombinedOutput()
				if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code {
					t.Fatalf("expected %d, err=%v\n%s", code, err, out)
				}
				return string(out)
			}
			out := run(tc.code)
			trace := string(read("trace"))
			switch tc.name {
			case "success":
				if !strings.Contains(out, "STAGE1_VERIFIED_OK") || trace != "resize 60\nwrite image\nsync\n" {
					t.Fatal(out, trace)
				}
				run(35)
				if string(read("trace")) != trace || !bytes.Equal(read("tmp/stock_kernel_backup.bin"), stock) {
					t.Fatal("second run modified the original backup or volume")
				}
			case "rollback":
				if r := ParseResult(ModeExecute, tc.code, digest, out); r.Status != StatusRollbackVerifiedOK || r.DoNotReboot {
					t.Fatal(r.Summary, out)
				}
				run(35)
				if string(read("trace")) != trace || !bytes.Equal(read("tmp/stock_kernel_backup.bin"), stock) {
					t.Fatal("retry after rollback did not preserve the RAM backup")
				}
				if !strings.Contains(trace, "resize 34\nwrite ./tmp/stock_kernel_backup.bin\nsync\n") || !bytes.Equal(stock, read("dev/ubi0_0")) || !strings.Contains(out, "ROLLBACK_VERIFIED_OK") {
					t.Fatal(out, trace)
				}
			case "no_restore", "other_marker", "sync_error":
				if !ParseResult(ModeExecute, tc.code, digest, out).DoNotReboot {
					t.Fatal("critical failure did not block reboot")
				}
			default:
				if trace != "" {
					t.Fatal("writes before validation", trace)
				}
			}
		})
	}
}
