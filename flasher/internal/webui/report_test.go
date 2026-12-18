package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/backup"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/report"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stage2"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stockroot"
)

func TestSuccessReportSendsOnlyVerifiedInstalls(t *testing.T) {
	var got []report.Success
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p report.Success
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Errorf("decode: %v", err)
		}
		got = append(got, p)
		_ = json.NewEncoder(w).Encode(map[string]string{"issue_url": "https://github.com/x/y/issues/7#c1"})
	}))
	defer relay.Close()

	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}

	if rec := doAuthedJSON(t, srv, http.MethodPost, "/api/report/success", map[string]any{}); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("without a relay: %d", rec.Code)
	}
	srv.ReportURL = relay.URL
	if rec := doAuthedJSON(t, srv, http.MethodPost, "/api/report/success", map[string]any{}); rec.Code != http.StatusConflict || len(got) != 0 {
		t.Fatalf("unverified install: %d, sent %d", rec.Code, len(got))
	}

	st.mu.Lock()
	st.stockFirmware, st.stockFirmwareVerified = "BD_MF286DV1.0.0B21", false
	st.stage2Result = &stage2.SysupgradeRunResult{DeviceID: "mf286d", OpenWrtRelease: "25.12.6", FlashInitiated: true}
	st.postInstall = &stage2.PostInstallReport{DeviceID: "mf286d", OpenWrtRelease: "25.12.6", IsPermanent: true, AllHealthy: true}
	st.mu.Unlock()
	for i := 0; i < 2; i++ {
		rec := doAuthedJSON(t, srv, http.MethodPost, "/api/report/success", map[string]any{})
		if rec.Code != http.StatusOK {
			t.Fatalf("send %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	if len(got) != 1 {
		t.Fatalf("sent %d reports, want exactly one", len(got))
	}
	want := report.Success{Kind: "works", ToolVersion: AppVersion, DeviceID: "mf286d", Model: "ZTE MF286D", Firmware: "BD_MF286DV1.0.0B21", OpenWrtRelease: "25.12.6"}
	if got[0] != want {
		t.Fatalf("payload = %+v, want %+v", got[0], want)
	}
	if snap := st.Snapshot(); snap.SuccessReport == nil || snap.SuccessReport.IssueURL == "" {
		t.Fatalf("state = %+v", snap.SuccessReport)
	}
}

func TestSeenReportSendsOnceForUntestedOrUnknownRouters(t *testing.T) {
	var got []report.Seen
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p report.Seen
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Errorf("decode: %v", err)
		}
		got = append(got, p)
		_ = json.NewEncoder(w).Encode(map[string]string{"issue_url": "https://github.com/x/y/issues/8#c1"})
	}))
	defer relay.Close()
	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}
	srv.ReportURL = relay.URL
	parts := []backup.MTDPartition{{MTD: "mtd0", Name: "0:SBL1", Size: 262144, EraseSize: 65536}}

	set := func(match, verified bool) {
		st.mu.Lock()
		st.stockRoot = &stockroot.ProbeReport{Firmware: "BD_MF287PROV1.0.0B04", VerifiedFirmware: verified}
		st.routerLayout = &backup.RouterLayout{Checked: true, Match: match, DeviceID: map[bool]string{true: "mf286d"}[match], Closest: "mf289f", Partitions: parts}
		st.mu.Unlock()
	}
	set(true, true)
	if rec := doAuthedJSON(t, srv, http.MethodPost, "/api/report/seen", map[string]any{}); rec.Code != http.StatusConflict || len(got) != 0 {
		t.Fatalf("tested firmware: %d, sent %d", rec.Code, len(got))
	}
	set(false, false)
	for i := 0; i < 2; i++ {
		if rec := doAuthedJSON(t, srv, http.MethodPost, "/api/report/seen", map[string]any{}); rec.Code != http.StatusOK {
			t.Fatalf("send %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	if len(got) != 1 || got[0].Verdict != report.VerdictUnsupported || got[0].Closest != "mf289f" || len(got[0].Partitions) != 1 {
		t.Fatalf("sent %+v", got)
	}
	if snap := st.Snapshot(); snap.SeenReport == nil || snap.SeenReport.IssueURL == "" {
		t.Fatalf("state = %+v", snap.SeenReport)
	}
	// The same firmware with a matching layout is a different verdict, so it is sent again.
	set(true, false)
	if rec := doAuthedJSON(t, srv, http.MethodPost, "/api/report/seen", map[string]any{}); rec.Code != http.StatusOK || len(got) != 2 || got[1].Verdict != report.VerdictUntested {
		t.Fatalf("untested: %d, sent %+v", rec.Code, got)
	}
}

func TestSeenReportArmedByTheUIGoesOutOnShutdown(t *testing.T) {
	sent := 0
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent++
		_ = json.NewEncoder(w).Encode(map[string]string{"issue_url": "https://github.com/x/y/issues/8#c1"})
	}))
	defer relay.Close()
	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}
	srv.ReportURL = relay.URL
	st.mu.Lock()
	st.stockRoot = &stockroot.ProbeReport{Firmware: "BD_MF287PROV1.0.0B04"}
	st.routerLayout = &backup.RouterLayout{Checked: true, Closest: "mf289f", Partitions: []backup.MTDPartition{{MTD: "mtd0", Name: "0:SBL1", Size: 262144, EraseSize: 65536}}}
	st.mu.Unlock()

	if srv.SendPendingReports(t.Context(), true) != "" || sent != 0 {
		t.Fatal("sent without being armed")
	}
	for _, action := range []string{"arm", "disarm"} {
		if rec := doAuthedJSON(t, srv, http.MethodPost, "/api/report/seen", map[string]any{"action": action}); rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", action, rec.Code, rec.Body.String())
		}
	}
	if srv.SendPendingReports(t.Context(), true) != "" || sent != 0 {
		t.Fatal("sent after the box was unticked")
	}
	doAuthedJSON(t, srv, http.MethodPost, "/api/report/seen", map[string]any{"action": "arm"})
	if url := srv.SendPendingReports(t.Context(), true); url == "" || sent != 1 {
		t.Fatalf("armed report not sent on shutdown: %q, %d", url, sent)
	}
	if srv.SendPendingReports(t.Context(), true); sent != 1 {
		t.Fatal("sent twice")
	}
	if rec := doAuthedJSON(t, srv, http.MethodPost, "/api/report/seen", map[string]any{"action": "send"}); rec.Code != http.StatusOK || sent != 1 {
		t.Fatalf("resent after shutdown send: %d, %d", rec.Code, sent)
	}
	if rec := doAuthedJSON(t, srv, http.MethodPost, "/api/report/seen", map[string]any{"action": "preview"}); rec.Code != http.StatusOK || sent != 1 || !strings.Contains(rec.Body.String(), `"partitions"`) {
		t.Fatalf("preview: %d, sent %d, %s", rec.Code, sent, rec.Body.String())
	}
	if rec := doAuthedJSON(t, srv, http.MethodPost, "/api/report/seen", map[string]any{"action": "later"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown action: %d", rec.Code)
	}
}
