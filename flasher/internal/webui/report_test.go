package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

func TestSeenReportDeduplicatesAcrossRestarts(t *testing.T) {
	var sent atomic.Int32
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]string{"issue_url": "https://github.com/x/y/issues/13#c1"})
	}))
	defer relay.Close()

	workDir := t.TempDir()
	st1, err := NewAppState(workDir)
	if err != nil {
		t.Fatal(err)
	}
	srv1, err := NewServer(st1)
	if err != nil {
		t.Fatal(err)
	}
	srv1.ReportURL = relay.URL
	st1.mu.Lock()
	st1.routerAccess = &RouterAccess{Failed: true, Firmware: "CR_VDFDEMF289FV1.0.0B11", Reason: report.ReasonFactoryMode}
	st1.mu.Unlock()
	if rec := doAuthedJSON(t, srv1, http.MethodPost, "/api/report/seen", map[string]any{"action": "send"}); rec.Code != http.StatusOK || sent.Load() != 1 {
		t.Fatalf("first send: %d sent=%d", rec.Code, sent.Load())
	}
	st1.Close()

	// Restart in the same workspace and probe the same failing router again.
	st2, err := NewAppState(workDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	srv2, err := NewServer(st2)
	if err != nil {
		t.Fatal(err)
	}
	srv2.ReportURL = relay.URL
	srv2.StockFactory = func(stockroot.Config) stockroot.Executor {
		return &noAccessStock{probeErr: stockroot.ErrFactoryMode, webFW: "CR_VDFDEMF289FV1.0.0B11"}
	}
	if rec := doAuthedJSON(t, srv2, http.MethodPost, "/api/stock/probe", map[string]any{"router_ip": "127.0.0.1", "local_ip": "127.0.0.1"}); rec.Code != http.StatusAccepted {
		t.Fatalf("probe: %d", rec.Code)
	}
	snap := waitIdle(t, st2)
	if snap.SeenReport == nil || snap.SeenReport.IssueURL != "https://github.com/x/y/issues/13#c1" {
		t.Fatalf("expected persisted seen report after restart, got %+v", snap.SeenReport)
	}
	if rec := doAuthedJSON(t, srv2, http.MethodPost, "/api/report/seen", map[string]any{"action": "arm"}); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"armed":true`) {
		t.Fatalf("re-armed already-sent report: %d %s", rec.Code, rec.Body.String())
	}
	if srv2.SendPendingReports(t.Context(), true) != "" || sent.Load() != 1 {
		t.Fatalf("duplicate sent on shutdown: sent=%d", sent.Load())
	}
	if rec := doAuthedJSON(t, srv2, http.MethodPost, "/api/report/seen", map[string]any{"action": "send"}); rec.Code != http.StatusOK || sent.Load() != 1 {
		t.Fatalf("duplicate sent on explicit send: %d sent=%d", rec.Code, sent.Load())
	}
}

func TestSuccessReportRetriesWhenBackOnlineAndPersistsAcrossRestarts(t *testing.T) {
	var online atomic.Bool
	var sent atomic.Int32
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !online.Load() {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "offline"})
			return
		}
		sent.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]string{"issue_url": "https://github.com/x/y/issues/14#c1"})
	}))
	defer relay.Close()

	// 1. Background retry succeeds as soon as connectivity returns while open.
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
	srv.successRetryDelays = []time.Duration{20 * time.Millisecond}
	st.mu.Lock()
	st.stockFirmware, st.stockFirmwareVerified = "CR_PLMF289FV1.0.0B03", false
	st.stage2Result = &stage2.SysupgradeRunResult{DeviceID: "mf289f", OpenWrtRelease: "25.12.6", FlashInitiated: true}
	st.postInstall = &stage2.PostInstallReport{DeviceID: "mf289f", OpenWrtRelease: "25.12.6", IsPermanent: true, AllHealthy: true}
	st.mu.Unlock()

	if rec := doAuthedJSON(t, srv, http.MethodPost, "/api/report/success", map[string]any{}); rec.Code != http.StatusBadGateway {
		t.Fatalf("offline send: %d", rec.Code)
	}
	if !st.Snapshot().SuccessPending {
		t.Fatal("expected success_pending=true after retryable offline failure")
	}
	online.Store(true)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap := st.Snapshot()
		if !snap.SuccessPending && snap.SuccessReport != nil && snap.SuccessReport.IssueURL != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if snap := st.Snapshot(); snap.SuccessPending || snap.SuccessReport == nil || snap.SuccessReport.IssueURL == "" || sent.Load() != 1 {
		t.Fatalf("background retry did not complete cleanly: snap=%+v sent=%d", snap.SuccessReport, sent.Load())
	}

	// 2. Queued report survives restart and is flushed by ResumePendingReports.
	online.Store(false)
	sent.Store(0)
	workDir := t.TempDir()
	st1, err := NewAppState(workDir)
	if err != nil {
		t.Fatal(err)
	}
	srv1, err := NewServer(st1)
	if err != nil {
		t.Fatal(err)
	}
	srv1.ReportURL = relay.URL
	srv1.successRetryDelays = []time.Duration{time.Hour}
	st1.mu.Lock()
	st1.stockFirmware = "CR_PLMF289FV1.0.0B03"
	st1.stage2Result = &stage2.SysupgradeRunResult{DeviceID: "mf289f", OpenWrtRelease: "25.12.6", FlashInitiated: true}
	st1.postInstall = &stage2.PostInstallReport{DeviceID: "mf289f", OpenWrtRelease: "25.12.6", IsPermanent: true, AllHealthy: true}
	st1.mu.Unlock()
	if rec := doAuthedJSON(t, srv1, http.MethodPost, "/api/report/success", map[string]any{}); rec.Code != http.StatusBadGateway {
		t.Fatalf("offline send before restart: %d", rec.Code)
	}
	st1.Close()

	online.Store(true)
	st2, err := NewAppState(workDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	if !st2.Snapshot().SuccessPending {
		t.Fatal("expected pending_success to survive restart")
	}
	srv2, err := NewServer(st2)
	if err != nil {
		t.Fatal(err)
	}
	srv2.ReportURL = relay.URL
	srv2.ResumePendingReports(true)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap := st2.Snapshot()
		if !snap.SuccessPending && snap.SuccessReport != nil && snap.SuccessReport.IssueURL != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if snap := st2.Snapshot(); snap.SuccessPending || sent.Load() != 1 {
		t.Fatalf("resume did not flush pending success: pending=%v sent=%d", snap.SuccessPending, sent.Load())
	}
	if srv2.SendPendingReports(t.Context(), true) != "" || sent.Load() != 1 {
		t.Fatalf("duplicate sent on shutdown after resume: sent=%d", sent.Load())
	}

	// 3. Disarm cancels a queued success report.
	online.Store(false)
	sent.Store(0)
	st3, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st3.Close()
	srv3, err := NewServer(st3)
	if err != nil {
		t.Fatal(err)
	}
	srv3.ReportURL = relay.URL
	srv3.successRetryDelays = []time.Duration{time.Hour}
	st3.mu.Lock()
	st3.stockFirmware = "CR_PLMF289FV1.0.0B03"
	st3.stage2Result = &stage2.SysupgradeRunResult{DeviceID: "mf289f", OpenWrtRelease: "25.12.6", FlashInitiated: true}
	st3.postInstall = &stage2.PostInstallReport{DeviceID: "mf289f", OpenWrtRelease: "25.12.6", IsPermanent: true, AllHealthy: true}
	st3.mu.Unlock()
	doAuthedJSON(t, srv3, http.MethodPost, "/api/report/success", map[string]any{})
	if rec := doAuthedJSON(t, srv3, http.MethodPost, "/api/report/success", map[string]any{"action": "disarm"}); rec.Code != http.StatusOK {
		t.Fatalf("disarm: %d", rec.Code)
	}
	online.Store(true)
	if st3.Snapshot().SuccessPending || srv3.SendPendingReports(t.Context(), true) != "" || sent.Load() != 0 {
		t.Fatalf("disarmed report should not send: pending=%v sent=%d", st3.Snapshot().SuccessPending, sent.Load())
	}
}
