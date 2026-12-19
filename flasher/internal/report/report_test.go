package report

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"errors"
	"fmt"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/backup"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stage2"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stockroot"
)

func verified() (*stage2.PostInstallReport, *stage2.SysupgradeRunResult) {
	return &stage2.PostInstallReport{DeviceID: "mf286d", OpenWrtRelease: "25.12.6", IsPermanent: true, AllHealthy: true, Warnings: []string{"w"}},
		&stage2.SysupgradeRunResult{DeviceID: "mf286d", OpenWrtRelease: "25.12.6", FlashInitiated: true}
}

func TestNewSuccessNeedsAVerifiedInstall(t *testing.T) {
	post, run := verified()
	got, err := NewSuccess(post, run, " BD MF286D/V1.0 ", false, "1.2.0")
	if err != nil {
		t.Fatal(err)
	}
	want := Success{Kind: "works", ToolVersion: "1.2.0", DeviceID: "mf286d", Model: "ZTE MF286D", Firmware: "BD_MF286D_V1.0", OpenWrtRelease: "25.12.6", Warnings: 1}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for name, change := range map[string]func(*stage2.PostInstallReport, *stage2.SysupgradeRunResult){
		"unhealthy":     func(p *stage2.PostInstallReport, _ *stage2.SysupgradeRunResult) { p.AllHealthy = false },
		"not permanent": func(p *stage2.PostInstallReport, _ *stage2.SysupgradeRunResult) { p.IsPermanent = false },
		"not flashed":   func(_ *stage2.PostInstallReport, r *stage2.SysupgradeRunResult) { r.FlashInitiated = false },
		"other device":  func(_ *stage2.PostInstallReport, r *stage2.SysupgradeRunResult) { r.DeviceID = "mf289f" },
		"other release": func(_ *stage2.PostInstallReport, r *stage2.SysupgradeRunResult) { r.OpenWrtRelease = "24.10.8" },
	} {
		post, run := verified()
		change(post, run)
		if _, err := NewSuccess(post, run, "fw", false, "1.2.0"); err == nil {
			t.Errorf("%s: report built for an unverified install", name)
		}
	}
	if _, err := NewSuccess(nil, nil, "fw", false, "1.2.0"); err == nil {
		t.Error("report built without any install")
	}
}

func TestFirmwareKeepsOnlyRelaySafeCharacters(t *testing.T) {
	cases := map[string]string{
		"CR_VDFDEMF289FV1.0.0B08": "CR_VDFDEMF289FV1.0.0B08",
		" Nordic_MF286D_B14\n":    "Nordic_MF286D_B14",
		"BD MF286D/V1.0 (beta)":   "BD_MF286D_V1.0__beta_",
		"":                        "",
		strings.Repeat("x", 80):   strings.Repeat("x", 64),
	}
	for in, want := range cases {
		if got := Firmware(in); got != want {
			t.Errorf("Firmware(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSendReportsTheIssueOrTheRelayError(t *testing.T) {
	var got Success
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]string{"issue_url": "https://github.com/x/y/issues/7#c1"})
	}))
	defer ok.Close()
	post, run := verified()
	p, _ := NewSuccess(post, run, "fw", true, "1.2.0")
	if res := Send(context.Background(), nil, ok.URL, p); res.IssueURL == "" || res.Error != "" || got != p {
		t.Fatalf("result %+v, relay got %+v", res, got)
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid firmware"})
	}))
	defer bad.Close()
	if res := Send(context.Background(), nil, bad.URL, p); res.Error != "invalid firmware" || res.IssueURL != "" || res.Retryable {
		t.Fatalf("result %+v", res)
	}
	unavailable := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer unavailable.Close()
	if res := Send(context.Background(), nil, unavailable.URL, p); res.Error == "" || !res.Retryable {
		t.Fatalf("502 should be retryable: %+v", res)
	}
	unavailable.Close()
	if res := Send(context.Background(), nil, unavailable.URL, p); res.Error == "" || !res.Retryable {
		t.Fatalf("network failure should be retryable: %+v", res)
	}
}

func TestNewSeenDescribesOnlyNewFirmwareOrLayouts(t *testing.T) {
	parts := []backup.MTDPartition{{MTD: "mtd0", Name: "0:SBL1", Size: 262144, EraseSize: 65536}, {MTD: "mtd12", Name: "cfg param", Size: 2097152, EraseSize: 131072}}
	unsupported := &backup.RouterLayout{Checked: true, Closest: "mf289f", Diffs: make([]backup.LayoutDiff, 3), Partitions: parts}
	got, err := NewSeen(unsupported, "BD_MF287PROV1.0.0B04", false, "1.2.0")
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "seen" || got.Verdict != VerdictUnsupported || got.Closest != "mf289f" || got.Differences != 3 || got.Partitions[1].Name != "cfg_param" || got.DeviceID != "" {
		t.Fatalf("unsupported: %+v", got)
	}
	untested := &backup.RouterLayout{Checked: true, Match: true, DeviceID: "mf286d", Partitions: parts}
	if got, err = NewSeen(untested, "BD_MF286DV1.0.0B21", false, "1.2.0"); err != nil || got.Verdict != VerdictUntested || got.Model != "ZTE MF286D" {
		t.Fatalf("untested: %+v %v", got, err)
	}
	if _, err = NewSeen(untested, "Nordic_MF286D_B14", true, "1.2.0"); err == nil {
		t.Fatal("report built for a tested firmware on a known layout")
	}
	for _, layout := range []*backup.RouterLayout{nil, {Error: "read failed"}, {Checked: true}} {
		if _, err = NewSeen(layout, "fw", false, "1.2.0"); err == nil {
			t.Fatalf("report built without a layout: %+v", layout)
		}
	}
}

func TestNoAccessReportsNeedAFirmwareAndUseCoarseReasons(t *testing.T) {
	for err, want := range map[error]string{
		context.DeadlineExceeded:                                                          ReasonUnreachable,
		errors.New("dial tcp 192.168.0.1:3535: connect: connection refused"):              ReasonUnreachable,
		fmt.Errorf("%w: CHANGE_MODE returned result \"failure\"", stockroot.ErrFactoryMode): ReasonFactoryMode,
		fmt.Errorf("%w on 192.168.0.1:3535", stockroot.ErrChkSvrClosed):                   ReasonNoChkSvr,
		fmt.Errorf("%w: %w", stockroot.ErrNoCallback, context.DeadlineExceeded):           ReasonNoCallback,
		fmt.Errorf("%w: status 0x01", stockroot.ErrAccessDenied):                          ReasonDenied,
		errors.New("chkSvr command did not return uid 0 (exit 1): "):                      ReasonDenied,
		errors.New("unexpected chkSvr response opcode 0x00"):                              ReasonOther,
	} {
		if got := AccessReason(err); got != want {
			t.Errorf("AccessReason(%v) = %q, want %q", err, got, want)
		}
	}
	for _, reason := range []string{ReasonUnreachable, ReasonFactoryMode, ReasonNoChkSvr, ReasonNoCallback, ReasonDenied, ReasonOther} {
		got, err := NewNoAccess("CR_VDFDEMF289FV1.0.0B11", reason, "1.2.4")
		if err != nil || got.Reason != reason {
			t.Fatalf("reason %q -> %+v %v", reason, got, err)
		}
	}
	got, err := NewNoAccess(" BD MF287PRO ", "weird", "1.2.2")
	if err != nil || got.Verdict != VerdictNoAccess || got.Firmware != "BD_MF287PRO" || got.Reason != ReasonOther || got.Partitions != nil {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := NewNoAccess("", ReasonDenied, "1.2.2"); err == nil {
		t.Fatal("report built without a firmware name")
	}
}
