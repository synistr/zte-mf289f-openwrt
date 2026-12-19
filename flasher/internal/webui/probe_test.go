package webui

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"

	"context"
	"errors"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/device"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/report"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stockroot"
	"net/http/httptest"
)

func TestNetworkProbe(t *testing.T) {
	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	openPort := ln.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	probe := func(host string, port int) (int, map[string]any) {
		rec := doAuthedJSON(t, srv, http.MethodPost, "/api/network/probe", map[string]any{"host": host, "port": port})
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body
	}

	if code, body := probe("127.0.0.1", openPort); code != http.StatusOK || body["reachable"] != true {
		t.Fatalf("open port: code=%d body=%v", code, body)
	}
	_ = ln.Close()
	if code, body := probe("127.0.0.1", openPort); code != http.StatusOK || body["reachable"] != false {
		t.Fatalf("closed port: code=%d body=%v", code, body)
	}
	for _, host := range []string{"8.8.8.8", "example.com", "", "192.168.1.1:22"} {
		if code, _ := probe(host, 22); code != http.StatusBadRequest {
			t.Fatalf("host %q: want 400, got %d", host, code)
		}
	}
	if code, _ := probe("127.0.0.1", 70000); code != http.StatusBadRequest {
		t.Fatalf("invalid port accepted: %d", code)
	}
	if body := doAuthedJSON(t, srv, http.MethodPost, "/api/network/probe", nil); body.Code != http.StatusBadRequest {
		t.Fatalf("empty body: want 400, got %d", body.Code)
	}
}

func TestRouterTaskMarksOnlyRunningTasks(t *testing.T) {
	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	st.mu.Lock()
	st.markRouterTaskLocked(RouterTaskStage2Flash)
	st.mu.Unlock()
	if got := st.Snapshot().RouterTask; got != "" {
		t.Fatalf("idle state marked as router task: %q", got)
	}

	if _, err := st.startTask("flash", false); err != nil {
		t.Fatal(err)
	}
	st.mu.Lock()
	st.markRouterTaskLocked(RouterTaskStage2Flash)
	st.mu.Unlock()
	if got := st.Snapshot().RouterTask; got != RouterTaskStage2Flash {
		t.Fatalf("running flash not marked: %q", got)
	}
	st.finishTask(nil)
	if got := st.Snapshot().RouterTask; got != "" {
		t.Fatalf("router task survived finishTask: %q", got)
	}
	if _, err := st.startTask("next", true); err != nil {
		t.Fatal(err)
	}
	if got := st.Snapshot().RouterTask; got != "" {
		t.Fatalf("new task inherited router task: %q", got)
	}
	st.finishTask(nil)
}

// mtdText renders a stock /proc/mtd for a profile; edit changes one entry.
func mtdText(p device.Profile, edit func(i int, name string, size int64) (string, int64)) string {
	var b strings.Builder
	b.WriteString("dev:    size   erasesize  name\n")
	for i, spec := range p.Partitions {
		name, size := spec.ExpectedName, spec.ExpectedSize
		if edit != nil {
			name, size = edit(i, name, size)
		}
		fmt.Fprintf(&b, "%s: %08x %08x \"%s\"\n", spec.MTD, size, spec.EraseSize, name)
	}
	return b.String()
}

func TestStockProbeDetectsFlashLayout(t *testing.T) {
	mf286d, _ := device.ByID(device.MF286D)
	mf289f, _ := device.ByID(device.MF289F)
	for _, tc := range []struct {
		name, firmware, mtd string
		match               bool
		deviceID, closest   string
		diffs               int
	}{
		{"untested firmware, known layout", "BD_MF286DV1.0.0B21", mtdText(mf286d, nil), true, device.MF286D, "", 0},
		{"unknown layout", "BD_MF287PROV1.0.0B04", mtdText(mf289f, func(i int, n string, s int64) (string, int64) {
			if i == 12 {
				return n, s / 2
			}
			return n, s
		}), false, "", device.MF289F, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, err := NewAppState(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			srv, err := NewServer(st)
			if err != nil {
				t.Fatal(err)
			}
			srv.StockFactory = func(stockroot.Config) stockroot.Executor {
				return &fakeStockExec{firmware: tc.firmware, mtdOut: tc.mtd}
			}
			rec := doAuthedJSON(t, srv, http.MethodPost, "/api/stock/probe", map[string]any{"router_ip": "127.0.0.1", "local_ip": "127.0.0.1"})
			if rec.Code != http.StatusAccepted {
				t.Fatalf("probe: %d %s", rec.Code, rec.Body.String())
			}
			snap := waitIdle(t, st)
			lay := snap.RouterLayout
			if lay == nil || !lay.Checked || lay.Match != tc.match || lay.DeviceID != tc.deviceID || lay.Closest != tc.closest || len(lay.Diffs) != tc.diffs {
				t.Fatalf("layout = %+v", lay)
			}
			if snap.StockRoot == nil || snap.StockRoot.VerifiedFirmware || snap.StockRoot.DeviceID != tc.deviceID {
				t.Fatalf("stock root = %+v", snap.StockRoot)
			}
			if !tc.match && (lay.Diffs[0].MTD != "mtd12" || lay.Diffs[0].FoundSize*2 != lay.Diffs[0].ExpectedSize) {
				t.Fatalf("diff = %+v", lay.Diffs[0])
			}
		})
	}
}

// noAccessStock fails the root check but answers the normal web API.
type noAccessStock struct {
	fakeStockExec
	probeErr error
	webFW    string
}

func (f *noAccessStock) Probe(context.Context) (*stockroot.ProbeReport, error) {
	return nil, f.probeErr
}
func (f *noAccessStock) ReadWebFirmware(context.Context) (string, error) {
	if f.webFW == "" {
		return "", errors.New("no answer")
	}
	return f.webFW, nil
}

func TestFailedProbeKeepsTheWebFirmwareForAReport(t *testing.T) {
	var got []report.Seen
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p report.Seen
		_ = json.NewDecoder(r.Body).Decode(&p)
		got = append(got, p)
		_ = json.NewEncoder(w).Encode(map[string]string{"issue_url": "https://github.com/x/y/issues/9#c1"})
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
	probe := func(stock stockroot.Executor) StateSnapshot {
		srv.StockFactory = func(stockroot.Config) stockroot.Executor { return stock }
		if rec := doAuthedJSON(t, srv, http.MethodPost, "/api/stock/probe", map[string]any{"router_ip": "127.0.0.1", "local_ip": "127.0.0.1"}); rec.Code != http.StatusAccepted {
			t.Fatalf("probe: %d", rec.Code)
		}
		return waitIdle(t, st)
	}

	snap := probe(&noAccessStock{probeErr: errors.New("chkSvr command did not return uid 0 (exit 1): "), webFW: "BD_MF287PROV1.0.0B04"})
	if a := snap.RouterAccess; a == nil || !a.Failed || a.Firmware != "BD_MF287PROV1.0.0B04" || a.Reason != report.ReasonDenied {
		t.Fatalf("access = %+v", snap.RouterAccess)
	}
	if rec := doAuthedJSON(t, srv, http.MethodPost, "/api/report/seen", map[string]any{"action": "send"}); rec.Code != http.StatusOK {
		t.Fatalf("send: %d %s", rec.Code, rec.Body.String())
	}
	if len(got) != 1 || got[0].Verdict != report.VerdictNoAccess || got[0].Firmware != "BD_MF287PROV1.0.0B04" || got[0].Reason != report.ReasonDenied || len(got[0].Partitions) != 0 {
		t.Fatalf("sent %+v", got)
	}

	// Without a firmware name there is nothing to report.
	snap = probe(&noAccessStock{probeErr: errors.New("dial tcp 127.0.0.1:3535: connect: connection refused")})
	if a := snap.RouterAccess; a == nil || a.Firmware != "" || a.Reason != report.ReasonUnreachable {
		t.Fatalf("access = %+v", snap.RouterAccess)
	}
	if rec := doAuthedJSON(t, srv, http.MethodPost, "/api/report/seen", map[string]any{"action": "send"}); rec.Code != http.StatusConflict {
		t.Fatalf("send without firmware: %d", rec.Code)
	}

	// A probe timeout inside 0xd1 callback keeps the specific no-callback reason.
	snap = probe(&noAccessStock{
		probeErr: fmt.Errorf("run root identity check: %w: %w", stockroot.ErrNoCallback, context.DeadlineExceeded),
		webFW:    "CR_VDFDEMF289FV1.0.0B11",
	})
	if a := snap.RouterAccess; a == nil || a.Firmware != "CR_VDFDEMF289FV1.0.0B11" || a.Reason != report.ReasonNoCallback {
		t.Fatalf("callback timeout access = %+v", snap.RouterAccess)
	}

	// A later successful check clears the failure.
	if snap = probe(&fakeStockExec{mtdOut: ""}); snap.RouterAccess != nil {
		t.Fatalf("access after success = %+v", snap.RouterAccess)
	}
}
