package main

import (
	"bytes"
	"strings"
	"testing"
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
