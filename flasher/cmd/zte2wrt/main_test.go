package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/fit"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stage2"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/testdata"
)

func TestValidateLoopbackAddr(t *testing.T) {
	for _, okAddr := range []string{"127.0.0.1:18289", "127.0.0.1:0", "localhost:8080", "[::1]:18289"} {
		if err := validateLoopbackAddr(okAddr); err != nil {
			t.Fatalf("expected loopback %q allowed, got: %v", okAddr, err)
		}
	}
	for _, badAddr := range []string{"0.0.0.0:18289", "192.168.0.5:18289", ":18289", "not-an-addr"} {
		if err := validateLoopbackAddr(badAddr); err == nil {
			t.Fatalf("expected non-loopback/invalid %q rejected", badAddr)
		}
	}
}

func TestCLIVersionAndHelp(t *testing.T) {
	var out, errBuf bytes.Buffer
	if rc := run([]string{"version"}, &out, &errBuf); rc != 0 || !strings.Contains(out.String(), "OpenWrt") {
		t.Fatalf("version failed: rc=%d out=%q err=%q", rc, out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	t.Setenv("MF289F_LANG", "en")
	if rc := run([]string{"help"}, &out, &errBuf); rc != 0 ||
		!strings.Contains(out.String(), "Usage:") ||
		!strings.Contains(out.String(), "verify-initramfs") ||
		!strings.Contains(out.String(), "wizard [options]") ||
		!strings.Contains(out.String(), "root [options]") ||
		!strings.Contains(out.String(), "backup [options]") ||
		!strings.Contains(out.String(), "stage1 [options]") ||
		!strings.Contains(out.String(), "stage2 [options]") {
		t.Fatalf("English help failed: rc=%d out=%q", rc, out.String())
	}

	out.Reset()
	errBuf.Reset()
	t.Setenv("MF289F_LANG", "de")
	if rc := run([]string{"help"}, &out, &errBuf); rc != 0 ||
		!strings.Contains(out.String(), "Verwendung:") ||
		!strings.Contains(out.String(), "wizard [Optionen]") ||
		!strings.Contains(out.String(), "stage2 [Optionen]") {
		t.Fatalf("German help failed: rc=%d out=%q", rc, out.String())
	}

	out.Reset()
	errBuf.Reset()
	if rc := run([]string{"--addr", "0.0.0.0:18289"}, &out, &errBuf); rc == 0 {
		t.Fatal("expected non-loopback --addr to be rejected")
	}
}

func TestLiveCLIArgumentSafetyGates(t *testing.T) {
	t.Setenv("MF289F_LANG", "en")
	for _, args := range [][]string{
		{"root", "id", "uname"},
		{"backup", "unexpected"},
		{"stage1", "--image", "missing.itb", "--mode", "execute"},
		{"stage2", "--mode", "execute"},
		{"stage2", "--image", "missing.bin", "--mode", "execute"},
		{"stage2", "--mode", "invalid"},
		{"wizard", "--from", "invalid"},
		{"wizard", "--lang", "invalid"},
	} {
		var out, errBuf bytes.Buffer
		if rc := run(args, &out, &errBuf); rc != 2 {
			t.Fatalf("expected usage error for %v, got rc=%d out=%q err=%q", args, rc, out.String(), errBuf.String())
		}
		if strings.Contains(errBuf.String(), "FEHLER:") || strings.Contains(errBuf.String(), "Verwendung:") {
			t.Fatalf("German text leaked into English CLI mode for %v: %q", args, errBuf.String())
		}
	}

	t.Setenv("MF289F_LANG", "de")
	var out, errBuf bytes.Buffer
	if rc := run([]string{"stage1", "--image", "missing.itb", "--mode", "execute"}, &out, &errBuf); rc != 2 || !strings.Contains(errBuf.String(), "FEHLER:") {
		t.Fatalf("expected German error in DE CLI mode, got rc=%d err=%q", rc, errBuf.String())
	}
}

func TestStage1RequiresMatchingBackupProfile(t *testing.T) {
	for _, pair := range [][2]string{{"mf286d", "mf289f"}, {"mf289f", "mf286d"}} {
		model, other := pair[0], pair[1]
		dir := t.TempDir()
		path := filepath.Join(dir, "initramfs.itb")
		image := testdata.BuildFIT("zte_"+model, "zte,"+model, "ZTE "+strings.ToUpper(model), "ARM OpenWrt Linux-6.12.112", "sha1", false)
		if err := os.WriteFile(path, image, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"device_id":"`+other+`","partitions":{}}`), 0600); err != nil {
			t.Fatal(err)
		}
		var out, diag bytes.Buffer
		code := cmdStage1([]string{"--image", path, "--backup-dir", dir}, &out, &diag)
		if code != 1 || !strings.Contains(diag.String(), "backup manifest device_id") || !strings.Contains(diag.String(), model) || !strings.Contains(diag.String(), other) {
			t.Fatalf("model %s, code %d, diagnostic %q", model, code, diag.String())
		}
	}
}

func TestStage2InspectionWithOptionalImage(t *testing.T) {
	for _, board := range []string{"mf286d", "mf289f"} {
		for _, id := range []string{"", "mf289f", "mf286d"} {
			var image *fit.SysupgradeReport
			if id != "" {
				image = &fit.SysupgradeReport{DeviceID: id}
			}
			var out, diag bytes.Buffer
			inspect := &stage2.InitramfsInspectReport{DeviceID: board, ReadyForStage2: true}
			ok := reportStage2Inspection("en", inspect, image, true, &out, &diag)
			want := id == "" || board == id
			if ok != want || strings.Contains(out.String(), "STAGE2_INSPECT_OK") != want || (!want && !strings.Contains(diag.String(), board)) {
				t.Fatalf("board=%s image=%s, out=%s err=%s", board, id, &out, &diag)
			}
		}
	}
}

func TestDefaultWorkDirKeepsAWorkspaceFromBeforeTheRename(t *testing.T) {
	t.Chdir(t.TempDir())
	if got := defaultWorkDir(); got != "./zte2wrt-workspace" {
		t.Fatalf("fresh: %q", got)
	}
	if err := os.Mkdir("mf289f-workspace", 0o755); err != nil {
		t.Fatal(err)
	}
	if got := defaultWorkDir(); got != "./mf289f-workspace" {
		t.Fatalf("legacy only: %q", got)
	}
	if err := os.Mkdir("zte2wrt-workspace", 0o755); err != nil {
		t.Fatal(err)
	}
	if got := defaultWorkDir(); got != "./zte2wrt-workspace" {
		t.Fatalf("both: %q", got)
	}
}
