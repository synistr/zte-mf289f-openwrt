package webui

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/backup"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/device"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/fit"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stage1"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stage2"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stockroot"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/testdata"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/transport"
)

func buildTestFIT(desc, algo string) []byte {
	return testdata.BuildFIT("zte_mf289f", "zte,mf289f", "ZTE MF289F", desc, algo, false)
}

func buildTestSysTar(kernel []byte) []byte {
	return testdata.BuildSysupgrade("zte_mf289f", kernel)
}

func buildMF286DFIT() []byte {
	return testdata.BuildFIT("zte_mf286d", "zte,mf286d", "ZTE MF286D", "ARM OpenWrt Linux-6.12.112", "sha1", false)
}

func doAuthedJSON(t *testing.T, srv *Server, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-Token", srv.SessionToken())
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func uploadMultipart(t *testing.T, srv *Server, path, filename string, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(data)
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Session-Token", srv.SessionToken())
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestCSRFAndOriginGuards(t *testing.T) {
	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}

	// GET / embeds session token
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), srv.SessionToken()) {
		t.Fatalf("GET / missing session token: code=%d", rec.Code)
	}

	// POST without token -> 403
	req := httptest.NewRequest(http.MethodPost, "/api/task/cancel", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without session token, got %d", rec.Code)
	}

	// POST with evil Origin -> 403
	req = httptest.NewRequest(http.MethodPost, "/api/task/cancel", nil)
	req.Header.Set("X-Session-Token", srv.SessionToken())
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-origin request, got %d", rec.Code)
	}
}

func TestStrictBackendSafetyGatesAndUploads(t *testing.T) {
	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Reject sha256 FIT (incompatible with DE B08 U-Boot 2012.07)
	badSHA256 := buildTestFIT("ARM OpenWrt Linux-6.12.112", "sha256")
	rec := uploadMultipart(t, srv, "/api/images/upload?kind=initramfs", "bad-sha256-initramfs.itb", badSHA256)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "sha256") {
		t.Fatalf("expected sha256 FIT rejection, got code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Upload valid OpenWrt 25.12.6 (Linux 6.12) initramfs & sysupgrade -> both accepted!
	goodFIT := buildTestFIT("ARM OpenWrt Linux-6.12.112", "sha1")
	rec = uploadMultipart(t, srv, "/api/images/upload?kind=initramfs", "openwrt-25.12.6-initramfs.itb", goodFIT)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid initramfs upload, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = uploadMultipart(t, srv, "/api/images/upload?kind=sysupgrade", "openwrt-25.12.6-sysupgrade.bin", buildTestSysTar(goodFIT))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid sysupgrade upload, got %d: %s", rec.Code, rec.Body.String())
	}
	if !st.Snapshot().Gates.ImagesReady {
		t.Fatal("expected ImagesReady=true after both uploads")
	}

	// 3. Stage 1 execute must FAIL (412) without backup + preflight
	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/stage1/relay/start", map[string]any{
		"mode":    "execute",
		"confirm": true,
	})
	if rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("expected 412 when backup & preflight missing, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Simulate verified backup + preflight OK; execute must still fail without confirm=true
	st.mu.Lock()
	st.backupManifest = &backup.Manifest{
		Verified:   true,
		TotalBytes: backup.ExpectedTotalBytes,
		Audit:      &fit.BackupAuditReport{ARTValid: true, MTD17HasUBI: true, HardwareVariant: "Ver.A(T2)"},
	}
	st.stage1Preflight = &stage1.Result{
		Mode:     stage1.ModePreflight,
		Status:   stage1.StatusPreflightOK,
		ImageMD5: st.initramfs.MD5,
	}
	st.mu.Unlock()

	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/stage1/relay/start", map[string]any{
		"mode":              "execute",
		"sysupgrade_sha256": st.Snapshot().Sysupgrade.SHA256,
		"image_sha256":      st.Snapshot().Initramfs.SHA256,
		"local_ip":          "127.0.0.1",
		"router_ip":         "127.0.0.1",
		"confirm":           false,
	})
	if rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("expected 412 without confirm=true, got %d", rec.Code)
	}

	// 5. With confirm=true, Stage 1 execute relay opens cleanly
	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/stage1/relay/start", map[string]any{
		"mode":              "execute",
		"sysupgrade_sha256": st.Snapshot().Sysupgrade.SHA256,
		"image_sha256":      st.Snapshot().Initramfs.SHA256,
		"local_ip":          "127.0.0.1",
		"router_ip":         "127.0.0.1",
		"confirm":           true,
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "curl -fsSL") {
		t.Fatalf("expected 200 and curl command on valid Stage 1 execute relay, got %d: %s", rec.Code, rec.Body.String())
	}
	_ = doAuthedJSON(t, srv, http.MethodPost, "/api/stage1/relay/stop", map[string]any{})

	// 6. Simulate Critical Rollback Failed (Exit 32) -> locks reboot & requires confirm reset
	srv.recordStage1Result(stage1.ParseResult(stage1.ModeExecute, 32, st.initramfs.MD5, "CRITICAL: ROLLBACK FAILED! DO NOT REBOOT!"))
	if !st.Snapshot().Gates.CriticalRollbackHold {
		t.Fatal("expected CriticalRollbackHold=true on Exit 32")
	}
	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/stage1/ssh/reboot", map[string]any{"confirm_reboot": true})
	if rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("expected reboot blocked during CriticalRollbackHold, got %d", rec.Code)
	}
	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/stage1/ack-critical-reset", map[string]any{"confirm": true})
	if rec.Code != http.StatusOK || st.Snapshot().Gates.CriticalRollbackHold {
		t.Fatalf("expected CriticalRollbackHold cleared after confirm, got code=%d hold=%v", rec.Code, st.Snapshot().Gates.CriticalRollbackHold)
	}

	// 7. Stage 2 flash must be blocked without live initramfs inspect
	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/stage2/flash", map[string]any{
		"confirm": true,
	})
	if rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("expected Stage 2 flash blocked before inspect, got %d", rec.Code)
	}

	// 8. Localized backend error messages via X-UI-Lang header
	reqEn := httptest.NewRequest(http.MethodPost, "/api/stage2/flash", strings.NewReader(`{"confirm":true}`))
	reqEn.Header.Set("Content-Type", "application/json")
	reqEn.Header.Set("X-Session-Token", srv.SessionToken())
	reqEn.Header.Set("X-UI-Lang", "en")
	recEn := httptest.NewRecorder()
	srv.ServeHTTP(recEn, reqEn)
	if recEn.Code != http.StatusPreconditionFailed || !strings.Contains(recEn.Body.String(), "initramfs hardware inspection") {
		t.Fatalf("expected English Stage 2 gate error, got code=%d body=%s", recEn.Code, recEn.Body.String())
	}
}

func TestMF286DWebUploadsBindBothImagesToOneProfile(t *testing.T) {
	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}

	mf286dFIT := buildMF286DFIT()
	rec := uploadMultipart(t, srv, "/api/images/upload?kind=initramfs", "zte_mf286d-initramfs.itb", mf286dFIT)
	if rec.Code != http.StatusOK {
		t.Fatalf("MF286D initramfs upload failed: %d %s", rec.Code, rec.Body.String())
	}

	// A valid image for the other model is accepted as a file, but cannot open the pair gate.
	mf289fFIT := buildTestFIT("ARM OpenWrt Linux-6.12.112", "sha1")
	rec = uploadMultipart(t, srv, "/api/images/upload?kind=sysupgrade", "zte_mf289f-sysupgrade.bin", buildTestSysTar(mf289fFIT))
	if rec.Code != http.StatusOK {
		t.Fatalf("MF289F sysupgrade upload failed: %d %s", rec.Code, rec.Body.String())
	}
	if st.Snapshot().Gates.ImagesReady {
		t.Fatal("cross-model image pair must not pass ImagesReady")
	}

	rec = uploadMultipart(t, srv, "/api/images/upload?kind=sysupgrade", "zte_mf286d-sysupgrade.bin", testdata.BuildSysupgrade("zte_mf286d", mf286dFIT))
	if rec.Code != http.StatusOK {
		t.Fatalf("MF286D sysupgrade upload failed: %d %s", rec.Code, rec.Body.String())
	}
	snap := st.Snapshot()
	if !snap.Gates.ImagesReady || snap.Initramfs.DeviceID != device.MF286D || snap.Sysupgrade.DeviceID != device.MF286D {
		t.Fatalf("MF286D image pair not bound to profile: gates=%+v init=%+v sys=%+v", snap.Gates, snap.Initramfs, snap.Sysupgrade)
	}
}

type fakeStockExec struct {
	firmware   string
	mtdOut     string
	supportOut string
	stageOut   string
	stageRC    int
	runs       []string
}

func (f *fakeStockExec) Mode() string { return "mock-chksvr" }
func (f *fakeStockExec) Stream(ctx context.Context, cmd string, dst io.Writer) (*transport.ShellResult, error) {
	return &transport.ShellResult{}, nil
}
func (f *fakeStockExec) Probe(ctx context.Context) (*stockroot.ProbeReport, error) {
	fw := f.firmware
	if fw == "" {
		fw = stockroot.SupportedFirmware
	}
	return &stockroot.ProbeReport{
		RouterIP:         "127.0.0.1",
		Firmware:         fw,
		VerifiedFirmware: stockroot.IsVerifiedFirmware(fw),
		Identity:         "uid=0(admin) gid=0(admin)",
		Root:             true,
		Transport:        "mock-chksvr",
	}, nil
}
func (f *fakeStockExec) Run(ctx context.Context, cmd string) (*transport.ShellResult, error) {
	f.runs = append(f.runs, cmd)
	if strings.Contains(cmd, "===MF289F_SEC:") {
		return &transport.ShellResult{ExitCode: 0, Stdout: f.supportOut}, nil
	}
	if strings.TrimSpace(cmd) == "cat /proc/mtd" && f.mtdOut != "" {
		return &transport.ShellResult{ExitCode: 0, Stdout: f.mtdOut}, nil
	}
	if strings.Contains(cmd, "reboot") {
		return &transport.ShellResult{Stdout: "REBOOT_SCHEDULED\n"}, nil
	}
	return &transport.ShellResult{ExitCode: f.stageRC, Stdout: f.stageOut}, nil
}

func TestStockRootProbeAndAutomaticStage1API(t *testing.T) {
	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeStockExec{}
	srv.StockFactory = func(cfg stockroot.Config) stockroot.Executor { return fake }

	rec := doAuthedJSON(t, srv, http.MethodPost, "/api/stock/probe", map[string]any{
		"router_ip": "127.0.0.1",
		"local_ip":  "127.0.0.1",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("stock probe failed: %d %s", rec.Code, rec.Body.String())
	}
	snap := waitIdle(t, st)
	if !snap.Gates.StockRootReady || snap.StockRoot == nil || !snap.StockRoot.Root || !snap.StockRoot.VerifiedFirmware {
		t.Fatalf("expected verified stock root state: %+v", snap)
	}

	goodFIT := buildTestFIT("ARM OpenWrt Linux-6.12.112", "sha1")
	rec = uploadMultipart(t, srv, "/api/images/upload?kind=initramfs", "openwrt-25.12.6-initramfs.itb", goodFIT)
	if rec.Code != http.StatusOK {
		t.Fatalf("initramfs upload failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = uploadMultipart(t, srv, "/api/images/upload?kind=sysupgrade", "openwrt-25.12.6-sysupgrade.bin", buildTestSysTar(goodFIT))
	if rec.Code != http.StatusOK {
		t.Fatalf("sysupgrade upload failed: %d %s", rec.Code, rec.Body.String())
	}
	st.mu.Lock()
	st.backupManifest = &backup.Manifest{
		Verified:   true,
		TotalBytes: backup.ExpectedTotalBytes,
		Audit:      &fit.BackupAuditReport{ARTValid: true, MTD17HasUBI: true, HardwareVariant: "Ver.A(T2)"},
	}
	st.mu.Unlock()

	fake.stageOut = "PREFLIGHT_OK: mtd9=0:ART mtd17=rootfs(ubi0) stock_fit=d00dfeed ubi0_0=kernel(34 LEBs) ubi0_1=ubi_rootfs(124 LEBs) avail=50 LEBs need=60 LEBs bad_pebs=0 tmp_free=110000KiB\n"
	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/stage1/auto/run", map[string]any{
		"mode":      "preflight",
		"router_ip": "127.0.0.1",
		"local_ip":  "127.0.0.1",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("automatic preflight failed: %d %s", rec.Code, rec.Body.String())
	}
	snap = waitIdle(t, st)
	if snap.Stage1Preflight == nil || snap.Stage1Preflight.Status != stage1.StatusPreflightOK || !snap.Gates.Stage1ExecuteReady {
		t.Fatalf("expected automatic preflight success: %+v", snap.Stage1Preflight)
	}
	if len(fake.runs) == 0 || !strings.Contains(fake.runs[len(fake.runs)-1], "curl -fsSL http://127.0.0.1:") {
		t.Fatalf("expected chkSvr runner to invoke relay shell command: %q", fake.runs)
	}

	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/stage1/auto/run", map[string]any{
		"mode":              "execute",
		"sysupgrade_sha256": st.Snapshot().Sysupgrade.SHA256,
		"image_sha256":      st.Snapshot().Initramfs.SHA256,
		"router_ip":         "127.0.0.1",
		"local_ip":          "127.0.0.1",
		"confirm":           false,
	})
	if rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("expected execute confirmation gate, got %d", rec.Code)
	}
	fake.stageOut = "STOCK_BACKUP_MD5=11111111111111111111111111111111\nSTAGE1_VERIFIED_OK: ubi0_0=kernel(60 LEBs) md5=" + snap.Initramfs.MD5 + "\n"
	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/stage1/auto/run", map[string]any{
		"mode":              "execute",
		"sysupgrade_sha256": st.Snapshot().Sysupgrade.SHA256,
		"image_sha256":      st.Snapshot().Initramfs.SHA256,
		"router_ip":         "127.0.0.1",
		"local_ip":          "127.0.0.1",
		"confirm":           true,
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("automatic execute failed: %d %s", rec.Code, rec.Body.String())
	}
	snap = waitIdle(t, st)
	if !snap.Gates.Stage1Complete || snap.Stage1Execute == nil || snap.Stage1Execute.VerifiedMD5 != snap.Initramfs.MD5 {
		t.Fatalf("expected automatic Stage 1 success: %+v", snap.Stage1Execute)
	}

	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/stage1/auto/reboot", map[string]any{
		"router_ip":      "127.0.0.1",
		"local_ip":       "127.0.0.1",
		"confirm_reboot": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("automatic reboot endpoint failed: %d %s", rec.Code, rec.Body.String())
	}
	if g := st.Snapshot().Gates; !g.Stage1Complete || g.Stage1RebootReady {
		t.Fatalf("verified result should survive consumption of its reboot approval: %+v", g)
	}
	srv.SSHFactory = func(transport.SSHConfig) stage2.SSHExecutor {
		t.Fatal("a second reboot reached the other transport")
		return nil
	}
	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/stage1/ssh/reboot", map[string]any{"confirm_reboot": true})
	if rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("second reboot returned %d", rec.Code)
	}
}

type fakeStage2Exec struct {
	permanent            bool
	hasStockRootfs       bool
	pendingDefaultsCalls int
	postCalls            int
	uploaded             map[string][]byte
}

func (f *fakeStage2Exec) Mode() string { return "mock" }
func (f *fakeStage2Exec) Stream(ctx context.Context, cmd string, dst io.Writer) (*transport.ShellResult, error) {
	return &transport.ShellResult{}, nil
}
func (f *fakeStage2Exec) UploadFile(ctx context.Context, localPath, remotePath string, onProgress func(sent, total int64)) (int64, string, string, error) {
	b, err := os.ReadFile(localPath)
	if err != nil {
		return 0, "", "", err
	}
	f.uploaded[remotePath] = b
	m := md5.Sum(b)
	return int64(len(b)), hex.EncodeToString(m[:]), fmt.Sprintf("%x", sha256.Sum256(b)), nil
}
func (f *fakeStage2Exec) UploadBytes(ctx context.Context, data []byte, remotePath string) (int64, string, string, error) {
	f.uploaded[remotePath] = append([]byte(nil), data...)
	m := md5.Sum(data)
	return int64(len(data)), hex.EncodeToString(m[:]), "", nil
}
func (f *fakeStage2Exec) Run(ctx context.Context, cmd string) (*transport.ShellResult, error) {
	mounts := "rootfs / rootfs rw 0 0\n"
	if f.permanent {
		mounts = testdata.PermanentMounts
	}
	switch {
	case strings.Contains(cmd, "===RADIOS==="):
		out := fmt.Sprintf("===UNAME===\nLinux OpenWrt 6.6.144 armv7l\n===RELEASE===\nDISTRIB_RELEASE='24.10.8'\nDISTRIB_REVISION='r29233'\n===BOARD===\nzte,mf289f\n===MOUNTS===\n%s===TMPFREE===\n100000\n===MTD===\n%s===RADIOS===\nphy0\nphy1\n===MODEM===\n/dev/cdc-wdm0\n===USBID===\n19d2:1432\n===DMESG===\n===PROBE_DONE===\n", mounts, testdata.OpenWrtMTD)
		return &transport.ShellResult{Stdout: out}, nil
	case strings.Contains(cmd, "===OVERLAY==="):
		f.postCalls++
		defaultsOut := ""
		tuningOut := "flow=1\nirq=1\nsteering=2\nusb=2\nath0=4\nath1=8\nwwan0=d\nphy1-ap0=7\n"
		if f.pendingDefaultsCalls > 0 && f.postCalls <= f.pendingDefaultsCalls {
			defaultsOut = "99-asu-defaults\n"
			tuningOut = "flow=0\nirq=0\n"
		}
		out := fmt.Sprintf("===UNAME===\nLinux MF289F 6.6.144 armv7l\n===BOARD===\nzte,mf289f\n===RELEASE===\nDISTRIB_RELEASE='24.10.8'\nDISTRIB_REVISION='r29233'\n===MOUNTS===\n%s===MTD===\n%s===OVERLAY===\n/dev/ubi0_2 13.3M 0.7M 12.6M 5%% /overlay\n===WIFI===\n{\"radio0\":{\"up\":true,\"config\":{\"band\":\"2g\",\"channel\":1}},\"radio1\":{\"up\":true,\"config\":{\"band\":\"5g\",\"channel\":36}}}\n===MODEM===\n/dev/cdc-wdm0\n===TUNING===\n%s===DEFAULTS===\n%s===CRASHES===\n===PROBE_DONE===\n", mounts, testdata.OpenWrtMTD, tuningOut, defaultsOut)
		return &transport.ShellResult{Stdout: out}, nil
	case strings.Contains(cmd, "===UBINFO==="):
		if f.permanent {
			return &transport.ShellResult{Stdout: "MTD_NUM=17\nBAD_PEBS=0\nAVAIL_LEBS=0\nEB_SIZE=126976\nVOL_COUNT=3\nVOL=ubi0_0|kernel|27|3343104|0|0|126976\nVOL=ubi0_1|rootfs|45|5667840|0|0|126976\nVOL=ubi0_2|rootfs_data|136|17268736|0|0|126976\n===UBINFO===\nok\n"}, nil
		}
		if f.hasStockRootfs {
			return &transport.ShellResult{Stdout: "MTD_NUM=17\nBAD_PEBS=0\nAVAIL_LEBS=24\nEB_SIZE=126976\nVOL_COUNT=2\nVOL=ubi0_0|kernel|60|7529680|0|0|126976\nVOL=ubi0_1|ubi_rootfs|124|15745024|0|0|126976\n===UBINFO===\nok\n"}, nil
		}
		return &transport.ShellResult{Stdout: "MTD_NUM=17\nBAD_PEBS=0\nAVAIL_LEBS=148\nEB_SIZE=126976\nVOL_COUNT=1\nVOL=ubi0_0|kernel|60|7529680|0|0|126976\n===UBINFO===\nok\n"}, nil
	case strings.HasPrefix(cmd, "md5sum "):
		m := md5.Sum(f.uploaded[stage2.RemoteSysupgradePath])
		return &transport.ShellResult{Stdout: hex.EncodeToString(m[:]) + "  file\n"}, nil
	case strings.Contains(cmd, "fwtool_check_image") && strings.Contains(cmd, "fwtool_check_signature"):
		return &transport.ShellResult{Stdout: "DEVICE_IMAGE_OK\n"}, nil
	case cmd == "ubirmvol /dev/ubi0 -N ubi_rootfs":
		f.hasStockRootfs = false
		return &transport.ShellResult{}, nil
	case strings.HasPrefix(cmd, "sysupgrade -T "):
		if f.hasStockRootfs {
			return &transport.ShellResult{ExitCode: 1, Stderr: "ubi_rootfs partition is still present."}, nil
		}
		return &transport.ShellResult{Stdout: "OK\n"}, nil
	case strings.HasPrefix(cmd, "sysupgrade -n "):
		return &transport.ShellResult{ExitCode: -1, Stdout: "Commencing upgrade. Closing all shell sessions.\n"}, io.EOF
	default:
		return &transport.ShellResult{}, nil
	}
}

func waitIdle(t *testing.T, st *AppState) StateSnapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := st.Snapshot()
		if !snap.Busy {
			return snap
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("timed out waiting for async task to complete")
	return StateSnapshot{}
}

func TestEndToEndStage2AndPostInstallAPI(t *testing.T) {
	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}

	fake := &fakeStage2Exec{hasStockRootfs: true, uploaded: map[string][]byte{}}
	srv.SSHFactory = func(cfg transport.SSHConfig) stage2.SSHExecutor { return fake }

	// Upload verified 24.10.8 sysupgrade
	goodFIT := buildTestFIT("ARM OpenWrt Linux-6.6.144", "sha1")
	rec := uploadMultipart(t, srv, "/api/images/upload?kind=sysupgrade", "openwrt-24.10.8-sysupgrade.bin", buildTestSysTar(goodFIT))
	if rec.Code != http.StatusOK {
		t.Fatalf("sysupgrade upload failed: %d %s", rec.Code, rec.Body.String())
	}

	// Render defaults API check
	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/images/render-defaults", map[string]any{
		"wpa2_key": "MyStrongCustomKey24108!",
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "mf289f-apply-wifi-defaults") {
		t.Fatalf("render-defaults failed: %d %s", rec.Code, rec.Body.String())
	}

	// Stage 2 inspect
	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/stage2/inspect", map[string]any{"host": "192.168.1.1"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("stage2 inspect failed: %d %s", rec.Code, rec.Body.String())
	}
	snap := waitIdle(t, st)
	if !snap.Gates.Stage2FlashReady || snap.Stage2Inspect == nil || !snap.Stage2Inspect.ReadyForStage2 {
		t.Fatalf("expected Stage2FlashReady=true, got: %+v", snap.Gates)
	}

	for _, digest := range []string{"", strings.Repeat("0", 64)} {
		rec = doAuthedJSON(t, srv, http.MethodPost, "/api/stage2/flash", map[string]any{
			"confirm": true, "image_sha256": digest,
		})
		if rec.Code != http.StatusPreconditionFailed || !st.Snapshot().Gates.Stage2FlashReady {
			t.Fatal("missing or stale confirmation must be rejected before starting a task")
		}
	}
	// Stage 2 flash
	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/stage2/flash", map[string]any{
		"image_sha256": snap.Sysupgrade.SHA256,
		"host":         "192.168.1.1",
		"confirm":      true,
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("stage2 flash failed: %d %s", rec.Code, rec.Body.String())
	}
	snap = waitIdle(t, st)
	if r := snap.Stage2Result; r == nil || !r.RemovedStockVol || !r.TestAttempted || !r.TestPassed || !r.FlashInitiated {
		t.Fatalf("expected cleanup, a successful test and install start, got: %+v", r)
	}

	// Every attempt consumes the inspection. A second request must not start
	// another task or discard the identity of the first handoff.
	fake.permanent = true
	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/stage2/flash", map[string]any{"host": "192.168.1.1", "confirm": true})
	if rec.Code != http.StatusPreconditionFailed || st.Snapshot().Gates.Stage2FlashReady || st.Snapshot().Stage2Result != snap.Stage2Result {
		t.Fatalf("repeated install without inspection, HTTP %d", rec.Code)
	}

	// Verify permanent OpenWrt (including settling while /etc/uci-defaults is still running).
	srv.postInstallRetryDelay = 10 * time.Millisecond
	fake.pendingDefaultsCalls = 2
	fake.postCalls = 0
	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/postinstall/verify", map[string]any{"host": "192.168.1.1"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("postinstall verify failed: %d %s", rec.Code, rec.Body.String())
	}
	snap = waitIdle(t, st)
	if snap.PostInstall == nil || !snap.PostInstall.AllHealthy || !snap.PostInstall.UBILayoutOK || snap.PostInstall.FirstBootPending || !snap.PostInstall.MultiCoreTuningActive || fake.postCalls != 3 {
		t.Fatalf("expected settled PostInstall after FirstBootPending cleared, got: postCalls=%d rep=%+v", fake.postCalls, snap.PostInstall)
	}
}

func TestSupportReportManualAndAutoOnMTDMismatch(t *testing.T) {
	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeStockExec{
		firmware: "CR_OTHERZTE_V1.0.0B01",
		mtdOut:   "dev:    size   erasesize  name\nmtd0: 00100000 00020000 \"SBL1\"\nmtd9: 02000000 00020000 \"rootfs\"\n",
		supportOut: strings.Join([]string{
			"===MF289F_SEC:UNAME===",
			"Linux ZTE 3.14.77 armv7l",
			"===MF289F_SEC:PROC_MTD===",
			"dev:    size   erasesize  name",
			`mtd9: 02000000 00020000 "rootfs"`,
			"===MF289F_SEC:KERNEL_MAGIC===",
			"ubi0_0 (kernel): d00dfeed",
			"===MF289F_SEC:END===",
		}, "\n"),
	}
	srv.StockFactory = func(cfg stockroot.Config) stockroot.Executor { return fake }

	// 1. Automatic backup fails on unexpected MTD layout and auto-collects a GitHub support report.
	rec := doAuthedJSON(t, srv, http.MethodPost, "/api/backup/auto/start", map[string]any{
		"router_ip": "127.0.0.1",
		"local_ip":  "127.0.0.1",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("backup auto start failed: %d %s", rec.Code, rec.Body.String())
	}
	snap := waitIdle(t, st)
	if snap.Gates.BackupReady {
		t.Fatalf("backup must stay blocked on mismatched MTD layout")
	}
	if snap.SupportReport == nil {
		t.Fatalf("expected support report auto-collected after MTD mismatch, got nil (lastError=%q)", snap.LastError)
	}
	if snap.SupportReport.Trigger != "backup" || !strings.Contains(snap.SupportReport.Markdown, "CR_OTHERZTE_V1.0.0B01") || !strings.Contains(snap.SupportReport.Markdown, `mtd9: 02000000 00020000 "rootfs"`) {
		t.Fatalf("unexpected auto support report: %+v", snap.SupportReport)
	}
	if snap.SupportReport.SavedPath == "" {
		t.Fatalf("expected support report saved in workspace")
	}
	if _, err := os.Stat(snap.SupportReport.SavedPath); err != nil {
		t.Fatalf("expected saved support report file on disk: %v", err)
	}

	// 2. Manual support report endpoint works directly on demand.
	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/stock/support-report", map[string]any{
		"router_ip": "127.0.0.1",
		"local_ip":  "127.0.0.1",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("manual support report failed: %d %s", rec.Code, rec.Body.String())
	}
	snap = waitIdle(t, st)
	if snap.SupportReport == nil || snap.SupportReport.Trigger != "manual" || !strings.Contains(snap.SupportReport.IssueURL, "CR_OTHERZTE_V1.0.0B01") {
		t.Fatalf("unexpected manual support report: %+v", snap.SupportReport)
	}
}

func TestStockModelMismatchBlocksStage1(t *testing.T) {
	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}
	st.initramfs = &fit.InitramfsReport{DeviceID: device.MF286D}
	st.backupManifest = &backup.Manifest{Verified: true, DeviceID: device.MF286D, Audit: &fit.BackupAuditReport{ARTValid: true, RootfsHasUBI: true}}
	st.stockRoot = &stockroot.ProbeReport{Firmware: "unrecognized carrier"}
	if !st.Snapshot().Gates.Stage1PreflightReady {
		t.Fatal("unknown firmware incorrectly treated as conflicting model")
	}
	fake := &fakeStockExec{firmware: stockroot.SupportedFirmware}
	srv.StockFactory = func(stockroot.Config) stockroot.Executor { return fake }
	rec := doAuthedJSON(t, srv, http.MethodPost, "/api/stage1/auto/run", map[string]any{
		"mode": "preflight", "router_ip": "127.0.0.1", "local_ip": "127.0.0.1",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("preflight request: %d %s", rec.Code, rec.Body.String())
	}
	snap := waitIdle(t, st)
	if !strings.Contains(snap.LastError, "mf289f") || snap.Gates.Stage1PreflightReady || len(fake.runs) > 0 {
		t.Fatalf("unexpected preflight after conflicting probe: %+v, %s", snap.Gates, snap.LastError)
	}
	if _, err := srv.checkStage1Gate(true, stage1.ModePreflight, device.MF286D, false); err == nil {
		t.Fatal("cached conflicting identity ignored")
	}
}

func TestWebImageSelectionRejectsMismatchedModel(t *testing.T) {
	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}
	const url = "/api/images/upload?kind=initramfs&device_id=mf286d"
	data := buildMF286DFIT()
	rec := uploadMultipart(t, srv, url, "model.itb", data)
	if rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	saved := st.Snapshot().Initramfs.Path
	rec = uploadMultipart(t, srv, url, "model.itb", buildTestFIT("ARM OpenWrt Linux-6.12.112", "sha1"))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "mf289f") {
		t.Fatalf("wrong upload accepted: %s", rec.Body)
	}
	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/images/select-path", map[string]string{"device_id": "mf289f", "kind": "initramfs", "path": saved})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("wrong local image accepted: %s", rec.Body)
	}
	b, err := os.ReadFile(saved)
	if err != nil || !bytes.Equal(b, data) || st.Snapshot().Initramfs != nil {
		t.Fatal("preserve the verified file but revoke its selection after a failed replacement")
	}
	rec = doAuthedJSON(t, srv, http.MethodPost, "/api/images/select-path", map[string]string{"device_id": "mf286d", "kind": "initramfs", "path": saved})
	if rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	if _, err := srv.checkStage1Gate(true, stage1.ModePreflight, device.MF289F, false); err == nil || !strings.Contains(err.Error(), "mf286d") {
		t.Fatalf("selected model ignored: %v", err)
	}
}

func TestRenderDefaultsPackagesMode(t *testing.T) {
	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		version  string
		wantMode string
		wantBase bool
	}{
		{version: "25.12.6", wantMode: "append", wantBase: false},
		{version: "24.10.8", wantMode: "replace", wantBase: true},
	} {
		rec := doAuthedJSON(t, srv, http.MethodPost, "/api/images/render-defaults", map[string]any{
			"version":   tc.version,
			"device_id": device.MF289F,
			"wpa2_key":  "StrongPassphrase123!",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("%s render-defaults failed: %d %s", tc.version, rec.Code, rec.Body.String())
		}
		var resp struct {
			Version      string `json:"version"`
			Packages     string `json:"packages"`
			PackagesMode string `json:"packages_mode"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.PackagesMode != tc.wantMode {
			t.Fatalf("%s packages_mode = %q, want %q", tc.version, resp.PackagesMode, tc.wantMode)
		}
		hasBase := strings.Contains(" "+resp.Packages+" ", " base-files ")
		if hasBase != tc.wantBase {
			t.Fatalf("%s packages contains base-files = %v, want %v", tc.version, hasBase, tc.wantBase)
		}
	}
}

func TestFailedReplacementRevokesStage2Approval(t *testing.T) {
	download := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "Forbidden", http.StatusForbidden)
	}))
	defer download.Close()
	for _, source := range []string{"download-sysupgrade", "build-asu", "upload", "select-path"} {
		t.Run(source, func(t *testing.T) {
			dir := t.TempDir()
			st, err := NewAppState(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			server, err := NewServer(st)
			if err != nil {
				t.Fatal(err)
			}
			server.ImagesClient.ReleaseBaseURL = download.URL
			server.ImagesClient.ASUBaseURL = download.URL
			server.ImagesClient.HTTPClient = download.Client()
			router := &fakeStage2Exec{hasStockRootfs: true, uploaded: map[string][]byte{}}
			server.SSHFactory = func(transport.SSHConfig) stage2.SSHExecutor { return router }
			image := buildTestSysTar(buildTestFIT("ARM OpenWrt Linux-6.6.144", "sha1"))
			const uploadURL = "/api/images/upload?kind=sysupgrade"
			if rec := uploadMultipart(t, server, uploadURL, "previous.bin", image); rec.Code != 200 {
				t.Fatal(rec.Body.String())
			}
			if rec := doAuthedJSON(t, server, "POST", "/api/stage2/inspect", map[string]any{}); rec.Code != 202 {
				t.Fatal(rec.Body.String())
			}
			before := waitIdle(t, st)
			if !before.Gates.Stage2FlashReady {
				t.Fatal("missing initial approval")
			}
			switch source {
			case "upload":
				if rec := uploadMultipart(t, server, uploadURL, "previous.bin", []byte("incomplete")); rec.Code != 400 {
					t.Fatal(rec.Code)
				}
			case "select-path":
				if rec := doAuthedJSON(t, server, "POST", "/api/images/select-path", map[string]any{"kind": "sysupgrade", "path": before.Sysupgrade.Path + ".missing"}); rec.Code != 400 {
					t.Fatal(rec.Code)
				}
			default:
				rec := doAuthedJSON(t, server, "POST", "/api/images/"+source, map[string]any{"version": "25.12.6", "wifi": map[string]string{"wpa2_key": "Unit-Test-Only-0289"}})
				if rec.Code != 202 || !strings.Contains(waitIdle(t, st).LastError, "403") {
					t.Fatalf("expected download failure, HTTP %d", rec.Code)
				}
			}
			if after := st.Snapshot(); after.Sysupgrade != nil || after.Stage2Inspect != nil || after.Gates.Stage2FlashReady {
				t.Fatal("prior selection survived replacement")
			}
			if rec := doAuthedJSON(t, server, "POST", "/api/stage2/flash", map[string]any{"confirm": true, "image_sha256": before.Sysupgrade.SHA256}); rec.Code != 412 {
				t.Fatalf("old approval accepted, HTTP %d", rec.Code)
			}
			reloaded, err := NewAppState(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer reloaded.Close()
			if reloaded.Snapshot().Sysupgrade != nil {
				t.Fatal("reloaded stale selection")
			}
			if data, err := os.ReadFile(before.Sysupgrade.Path); err != nil || !bytes.Equal(data, image) {
				t.Fatal("previous file should remain available for explicit selection")
			}
		})
	}
}

func readyStage1Server(t *testing.T) *Server {
	t.Helper()
	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}
	img := buildTestFIT("ARM OpenWrt Linux-6.12.112", "sha1")
	for kind, b := range map[string][]byte{"initramfs": img, "sysupgrade": buildTestSysTar(img)} {
		if r := uploadMultipart(t, srv, "/api/images/upload?kind="+kind, "fixture", b); r.Code != 200 {
			t.Fatal(r.Body.String())
		}
	}
	st.backupManifest = &backup.Manifest{Verified: true, Audit: &fit.BackupAuditReport{ARTValid: true, MTD17HasUBI: true}}
	srv.recordStage1Result(stage1.ParseResult(stage1.ModePreflight, 0, st.initramfs.MD5, "PREFLIGHT_OK: device=mf289f"))
	if !st.Snapshot().Gates.Stage1ExecuteReady {
		t.Fatal("missing initial approval")
	}
	return srv
}

func TestInitramfsReplacementRevokesApproval(t *testing.T) {
	download := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "Forbidden", http.StatusForbidden)
	}))
	defer download.Close()
	for _, source := range []string{"download", "upload", "path", "same", "disk-swap", "legacy"} {
		t.Run(source, func(t *testing.T) {
			srv := readyStage1Server(t)
			st := srv.State
			img := st.Snapshot().Initramfs
			switch source {
			case "download":
				srv.ImagesClient.ReleaseBaseURL = download.URL
				srv.ImagesClient.HTTPClient = download.Client()
				rec := doAuthedJSON(t, srv, "POST", "/api/images/download-initramfs", map[string]string{"version": "24.10.8"})
				if rec.Code != 202 || !strings.Contains(waitIdle(t, st).LastError, "403") {
					t.Fatal("expected 403")
				}
			case "upload":
				if r := uploadMultipart(t, srv, "/api/images/upload?kind=initramfs", "fixture", []byte("truncated")); r.Code != 400 {
					t.Fatal(r.Code)
				}
			case "path", "same":
				path, want := img.Path, 200
				if source == "path" {
					path += ".missing"
					want = 400
				}
				if r := doAuthedJSON(t, srv, "POST", "/api/images/select-path", map[string]string{"kind": "initramfs", "path": path}); r.Code != want {
					t.Fatal(r.Code)
				}
			case "disk-swap":
				if err := os.WriteFile(img.Path, buildTestFIT("ARM OpenWrt Linux-6.6.144", "sha1"), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := fit.VerifyInitramfs(img.Path, false); err != nil {
					t.Fatal(err)
				}
			case "legacy":
				raw, err := json.Marshal(persistedState{Version: workspaceVersion, InitramfsPath: img.Path, Stage1Preflight: st.Snapshot().Stage1Preflight})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(st.workspaceDir, "workspace-state.json"), raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if source != "disk-swap" && source != "legacy" {
				if after := st.Snapshot(); after.Gates.Stage1ExecuteReady || after.Stage1Preflight != nil || (after.Initramfs != nil) != (source == "same") {
					t.Fatal("old preflight survived replacement")
				}
				if _, err := os.Stat(img.Path); err != nil {
					t.Fatal(err)
				}
			}
			reopened, err := NewAppState(st.workspaceDir)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			if got := reopened.Snapshot(); got.Stage1Preflight != nil || (got.Initramfs != nil) != (source == "same") {
				t.Fatal("unexpected persisted selection or approval")
			}
		})
	}
}

func TestStage1RequiresImageConfirmation(t *testing.T) {
	srv := readyStage1Server(t)
	for _, path := range []string{"auto/run", "ssh/run", "relay/start"} {
		for _, digest := range []string{"", strings.Repeat("0", 64)} {
			r := doAuthedJSON(t, srv, "POST", "/api/stage1/"+path, map[string]any{"mode": "execute", "confirm": true, "image_sha256": digest})
			if r.Code != 412 || !srv.State.Snapshot().Gates.Stage1ExecuteReady {
				t.Fatalf("stale confirmation for %s: %d", path, r.Code)
			}
		}
	}
}

func TestReplacementPreservesRollbackHold(t *testing.T) {
	srv := readyStage1Server(t)
	img := srv.State.Snapshot().Initramfs
	srv.recordStage1Result(stage1.ParseResult(stage1.ModeExecute, 32, img.MD5, "CRITICAL: ROLLBACK FAILED"))
	if r := uploadMultipart(t, srv, "/api/images/upload?kind=initramfs", "fixture", []byte("truncated")); r.Code != 400 {
		t.Fatal(r.Code)
	}
	st, err := NewAppState(srv.State.workspaceDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if g := st.Snapshot().Gates; !g.CriticalRollbackHold || g.Stage1RebootReady || g.Stage1ExecuteReady {
		t.Fatalf("lost hold: %+v", g)
	}
}

func TestReselectingInitramfsCannotRestoreRebootPermission(t *testing.T) {
	srv := readyStage1Server(t)
	a := srv.State.Snapshot().Initramfs
	srv.recordStage1Result(stage1.ParseResult(stage1.ModeExecute, 0, a.MD5, "STAGE1_VERIFIED_OK: md5="+a.MD5))
	if !srv.State.Snapshot().Gates.Stage1RebootReady {
		t.Fatal("expected unused reboot approval for A")
	}
	if r := uploadMultipart(t, srv, "/api/images/upload?kind=initramfs", "B.itb", buildTestFIT("ARM OpenWrt Linux-6.6.144", "sha1")); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	if r := doAuthedJSON(t, srv, "POST", "/api/images/select-path", map[string]string{"kind": "initramfs", "path": a.Path}); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	st, err := NewAppState(srv.State.workspaceDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, s := range []*AppState{srv.State, st} {
		if g := s.Snapshot().Gates; !g.Stage1Complete || g.Stage1RebootReady {
			t.Fatalf("keep the result without a reboot permission: %+v", g)
		}
	}
}

type waitingProbe struct {
	*fakeStockExec
	started chan struct{}
}

func (p *waitingProbe) Probe(ctx context.Context) (*stockroot.ProbeReport, error) {
	close(p.started)
	<-ctx.Done()
	// Even a late success must not start a write after cancellation.
	return p.fakeStockExec.Probe(ctx)
}

func TestStage1ReadOnlyProbeStopsBeforeWrite(t *testing.T) {
	for _, name := range []string{"cancel", "timeout"} {
		t.Run(name, func(t *testing.T) {
			srv := readyStage1Server(t)
			probe := &waitingProbe{&fakeStockExec{}, make(chan struct{})}
			srv.StockFactory = func(stockroot.Config) stockroot.Executor { return probe }
			if name == "timeout" {
				srv.probeTimeout = 25 * time.Millisecond
			}
			r := doAuthedJSON(t, srv, "POST", "/api/stage1/auto/run", map[string]any{"mode": "execute", "confirm": true, "sysupgrade_sha256": srv.State.Snapshot().Sysupgrade.SHA256, "image_sha256": srv.State.Snapshot().Initramfs.SHA256})
			if r.Code != 202 {
				t.Fatal(r.Body.String())
			}
			select {
			case <-probe.started:
			case <-time.After(time.Second):
				t.Fatal("probe not reached")
			}
			want := context.DeadlineExceeded
			if name == "cancel" {
				if !srv.State.Snapshot().CanCancel || doAuthedJSON(t, srv, "POST", "/api/task/cancel", nil).Code != 200 {
					t.Fatal("read-only probe not cancellable")
				}
				want = context.Canceled
			}
			snap := waitIdle(t, srv.State)
			if !strings.Contains(snap.LastError, want.Error()) || len(probe.runs) > 0 || snap.Gates.Stage1RebootReady {
				t.Fatalf("unexpected result: %v, runs=%d", snap.LastError, len(probe.runs))
			}
		})
	}
}

func TestWriteProtectionAndCancelAreMutuallyExclusive(t *testing.T) {
	st := readyStage1Server(t).State
	ctx, err := st.startTask("probe", true)
	if err != nil {
		t.Fatal(err)
	}
	if st.CancelTask() != nil || st.protectWrite(ctx) != context.Canceled {
		t.Fatal("canceled task allowed to write")
	}
	st.finishTask(nil)
	ctx, err = st.startTask("probe", true)
	if err != nil {
		t.Fatal(err)
	}
	if st.protectWrite(ctx) != nil || st.CancelTask() == nil || ctx.Err() != nil {
		t.Fatal("cancel interrupted a protected write")
	}
	st.finishTask(nil)
}

func TestManualBackupAlreadyComplete(t *testing.T) {
	srv := readyStage1Server(t)
	dir := t.TempDir()
	// Sparse fixtures avoid shipping or copying any actual device data.
	for _, spec := range backup.MF289FPartitions {
		p := filepath.Join(dir, spec.File)
		var header []byte
		if spec.MTD == "mtd17" {
			header = []byte("UBI#")
		}
		if err := os.WriteFile(p, header, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(p, spec.ExpectedSize); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := backup.VerifyExistingBackupDirForProfile(dir, device.MF289F); err != nil {
		t.Fatal(err)
	}
	rec := doAuthedJSON(t, srv, "POST", "/api/backup/relay/start", map[string]string{"dir": dir, "device_id": device.MF289F, "local_ip": "127.0.0.1", "router_ip": "127.0.0.1"})
	var reply backup.RelayBackupSnapshot
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &reply) != nil || !reply.Done || reply.VerifiedCount != 20 || reply.Audit == nil || reply.ShellCmd != "" || reply.ScriptURL != "" {
		t.Fatalf("expected completed backup without transfer, got HTTP %d: %+v", rec.Code, reply)
	}
	snap := srv.State.Snapshot()
	if snap.BackupDir != dir || snap.BackupRelay != nil || !snap.Gates.BackupReady || len(snap.Backup.Partitions) != 20 {
		t.Fatal("verified backup not adopted")
	}
}

func TestStage1RefusesChangedPermanentImage(t *testing.T) {
	for _, route := range []string{"auto/run", "ssh/run", "relay/start"} {
		t.Run(route, func(t *testing.T) {
			srv := readyStage1Server(t)
			snap := srv.State.Snapshot()
			req := map[string]any{"mode": "execute", "confirm": true, "image_sha256": snap.Initramfs.SHA256}
			post := func() {
				t.Helper()
				r := doAuthedJSON(t, srv, "POST", "/api/stage1/"+route, req)
				if r.Code != http.StatusPreconditionFailed {
					t.Fatalf("expected refusal, got %d", r.Code)
				}
			}
			post()
			req["sysupgrade_sha256"] = strings.Repeat("0", 64)
			post()
			if !srv.State.Snapshot().Gates.Stage1ExecuteReady {
				t.Fatal("stale confirmation consumed preflight")
			}
			b, err := os.ReadFile(snap.Sysupgrade.Path)
			if err != nil {
				t.Fatal(err)
			}
			b[len(b)/2] ^= 1
			if err := os.WriteFile(snap.Sysupgrade.Path, b, 0600); err != nil {
				t.Fatal(err)
			}
			req["sysupgrade_sha256"] = snap.Sysupgrade.SHA256
			post()
			if after := srv.State.Snapshot(); after.Sysupgrade != nil || after.Gates.Stage1ExecuteReady || after.Stage1Preflight != nil || after.Busy {
				t.Fatal("changed sysupgrade kept an approval or started Stage 1")
			}
		})
	}
}

func TestStockProbeLogsMF286DNordicB14ModemNote(t *testing.T) {
	for _, tc := range []struct {
		name     string
		firmware string
		deviceID string
		wantNote bool
	}{
		{"mf286d_b14", stockroot.SupportedMF286DFirmware, device.MF286D, true},
		{"mf289f_b08", stockroot.SupportedFirmware, device.MF289F, false},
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
				return &fakeStockExec{firmware: tc.firmware}
			}
			rec := doAuthedJSON(t, srv, "POST", "/api/stock/probe", map[string]any{})
			if rec.Code != http.StatusAccepted {
				t.Fatalf("probe returned HTTP %d: %s", rec.Code, rec.Body.String())
			}
			waitIdle(t, st)
			logs := st.RecentLogs()
			found := false
			for _, entry := range logs {
				if strings.Contains(entry.Message, stockroot.MF286DModemWikiURL) {
					found = true
					break
				}
			}
			if found != tc.wantNote {
				t.Fatalf("Nordic B14 modem note logged = %v, want %v (logs=%+v)", found, tc.wantNote, logs)
			}
		})
	}
}
