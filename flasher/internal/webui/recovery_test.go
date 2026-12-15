package webui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/backup"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/fit"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stage1"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stage2"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/transport"
)

type firstBootExecutor struct {
	*fakeStage2Exec
	missOverlay, offline bool
	probes, unavailable  int
}

func (ui *firstBootExecutor) Run(ctx context.Context, cmd string) (*transport.ShellResult, error) {
	if strings.Contains(cmd, "===OVERLAY===") {
		ui.probes++
		if ui.offline || ui.probes <= ui.unavailable {
			return nil, fmt.Errorf("synthetic: offline")
		}
	}
	res, err := ui.fakeStage2Exec.Run(ctx, cmd)
	if ui.missOverlay && ui.probes == 1 && res != nil {
		res.Stdout = strings.Replace(res.Stdout, " /overlay ubifs ", " /early ubifs ", 1)
	}
	return res, err
}

func TestFirstBootStatus(t *testing.T) {
	for _, c := range []struct {
		name            string
		pending         int
		missed, offline bool
	}{
		{"normal", 2, false, false},
		{"overlay_late", 1, true, false},
		{"still_pending", 99, false, false},
		{"offline", 0, false, true},
		{"second_probe_fails", 0, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			st, err := NewAppState(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			srv, err := NewServer(st)
			if err != nil {
				t.Fatal(err)
			}
			fake := &firstBootExecutor{fakeStage2Exec: &fakeStage2Exec{permanent: true, pendingDefaultsCalls: c.pending}, missOverlay: c.missed, offline: c.offline}
			srv.SSHFactory = func(transport.SSHConfig) stage2.SSHExecutor { return fake }
			srv.postInstallRetryDelay = 2 * time.Millisecond
			probe := func() StateSnapshot {
				rec := doAuthedJSON(t, srv, "POST", "/api/postinstall/verify", map[string]any{"host": "127.0.0.1"})
				if rec.Code != 202 {
					t.Fatal(rec.Code)
				}
				return waitIdle(t, st)
			}
			snap := probe()
			if c.name == "second_probe_fails" {
				if snap.PostInstall == nil || !snap.PostInstall.AllHealthy {
					t.Fatal("no successful baseline")
				}
				fake.offline = true
				snap = probe()
			}

			switch c.name {
			case "normal", "overlay_late":
				if p := snap.PostInstall; p == nil || !p.AllHealthy || p.FirstBootPending || !p.MultiCoreTuningActive {
					t.Error("did not reach the ready fixture")
				}
			case "still_pending":
				if p := snap.PostInstall; p == nil || !p.FirstBootPending || p.AllHealthy {
					t.Error("configuration pending and all_healthy at the same time")
				}
			case "offline", "second_probe_fails":
				if snap.LastError == "" || (snap.PostInstall != nil && snap.PostInstall.AllHealthy) {
					t.Error("failed check must not report a current healthy result")
				}
			}

		})
	}
}

func TestDirectVerificationWaitsForReboot(t *testing.T) {
	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.saveStage2Checkpoint(stage2.SysupgradeRunResult{FlashUnconfirmed: true, DeviceID: "mf289f", OpenWrtRelease: "24.10.8"}); err != nil {
		t.Fatal(err)
	}
	// Simulate over two minutes of failed probes at the normal 5 s interval.
	srv.postInstallRetryDelay = time.Millisecond
	fake := &firstBootExecutor{fakeStage2Exec: &fakeStage2Exec{permanent: true, pendingDefaultsCalls: 2}, unavailable: 25}
	srv.SSHFactory = func(transport.SSHConfig) stage2.SSHExecutor { return fake }
	rec := doAuthedJSON(t, srv, "POST", "/api/postinstall/verify", map[string]any{})
	if rec.Code != 202 {
		t.Fatal(rec.Body.String())
	}
	snap := waitIdle(t, st)
	if snap.PostInstall == nil || !snap.PostInstall.AllHealthy || fake.probes != 28 {
		t.Fatalf("probes=%d err=%s", fake.probes, snap.LastError)
	}
}

type retryExecutor struct {
	*fakeStage2Exec
	sum  string
	runs int
}

func (f *retryExecutor) Run(ctx context.Context, cmd string) (*transport.ShellResult, error) {
	// Pure in-memory mock. Never forward a command or establish a connection.
	switch {
	case strings.HasPrefix(cmd, "chmod "):
		return &transport.ShellResult{Stdout: stage1.ScriptMD5()}, nil
	case strings.Contains(cmd, "md5sum "):
		return &transport.ShellResult{Stdout: f.sum}, nil
	case strings.HasPrefix(cmd, "sh "):
		f.runs++
		if f.runs == 1 {
			return &transport.ShellResult{Stdout: "STAGE1_VERIFIED_OK: md5=" + f.sum + "\n"}, nil
		}
		return nil, io.ErrUnexpectedEOF
	}
	return nil, fmt.Errorf("unexpected mock call")
}

func TestStage1ConsumesPreflightAndClearsPriorSuccess(t *testing.T) {
	dir := t.TempDir()
	st, err := NewAppState(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}
	image := buildTestFIT("ARM OpenWrt Linux-6.6.144", "sha1")
	if r := uploadMultipart(t, srv, "/api/images/upload?kind=initramfs", "fixture.itb", image); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	if r := uploadMultipart(t, srv, "/api/images/upload?kind=sysupgrade", "fixture.bin", buildTestSysTar(image)); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	st.mu.Lock()
	st.backupManifest = &backup.Manifest{Verified: true, Audit: &fit.BackupAuditReport{ARTValid: true, MTD17HasUBI: true}}
	sum := st.initramfs.MD5
	st.stage1Preflight = &stage1.Result{Mode: stage1.ModePreflight, Status: stage1.StatusPreflightOK, ImageMD5: sum}
	st.mu.Unlock()
	fake := &retryExecutor{fakeStage2Exec: &fakeStage2Exec{uploaded: map[string][]byte{}}, sum: sum}
	srv.SSHFactory = func(transport.SSHConfig) stage2.SSHExecutor { return fake }
	for n := 1; n <= 2; n++ {
		if n == 2 {
			// Execution must consume the previous preflight. Independently exercise
			// the EOF case with a second explicit mock preflight approval.
			if st.Snapshot().Gates.Stage1ExecuteReady {
				t.Fatal("preflight was not consumed")
			}
			deny := doAuthedJSON(t, srv, "POST", "/api/stage1/ssh/run", map[string]any{"host": "127.0.0.1", "mode": "execute", "confirm": true, "sysupgrade_sha256": st.Snapshot().Sysupgrade.SHA256, "image_sha256": st.Snapshot().Initramfs.SHA256})
			if deny.Code != 412 || fake.runs != 1 {
				t.Fatal("uninspected second attempt was not rejected")
			}
			srv.recordStage1Result(&stage1.Result{Mode: stage1.ModePreflight, Status: stage1.StatusPreflightOK, ImageMD5: sum})
		}
		r := doAuthedJSON(t, srv, "POST", "/api/stage1/ssh/run", map[string]any{"host": "127.0.0.1", "mode": "execute", "confirm": true, "sysupgrade_sha256": st.Snapshot().Sysupgrade.SHA256, "image_sha256": st.Snapshot().Initramfs.SHA256})
		if r.Code != 202 {
			t.Fatal(r.Body.String())
		}
		snap := waitIdle(t, st)
		if n == 1 && !snap.Gates.Stage1Complete {
			t.Fatal("baseline failed")
		}
		if n == 2 {

			if fake.runs != 2 || !strings.Contains(snap.LastError, "EOF") {
				t.Fatal("second run did not reach the simulated disconnect")
			}
			if snap.Gates.Stage1Complete {
				t.Error("stale Stage 1 success after disconnect")
			}
		}
	}
	st.Close()
	reopened, err := NewAppState(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if reopened.Snapshot().Gates.Stage1Complete {
		t.Error("stale Stage 1 success survives reopening the workspace")
	}
}

// Return a marker and timeout together, as observed with the responsive test SSH server.
type timeoutExecutor struct{ *fakeStage2Exec }

func (f *timeoutExecutor) Run(ctx context.Context, cmd string) (*transport.ShellResult, error) {
	if strings.HasPrefix(cmd, "sysupgrade -n ") {
		return &transport.ShellResult{ExitCode: -1, Stderr: "Commencing upgrade. Closing all shell sessions.\n"}, context.DeadlineExceeded
	}
	return f.fakeStage2Exec.Run(ctx, cmd)
}

func TestStage2UnconfirmedTimeout(t *testing.T) {
	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}
	fake := &timeoutExecutor{&fakeStage2Exec{hasStockRootfs: true, uploaded: map[string][]byte{}}}
	srv.SSHFactory = func(transport.SSHConfig) stage2.SSHExecutor { return fake }
	img := buildTestSysTar(buildTestFIT("ARM OpenWrt Linux-6.6.144", "sha1"))
	if r := uploadMultipart(t, srv, "/api/images/upload?kind=sysupgrade", "fixture.bin", img); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	for _, action := range []string{"inspect", "flash"} {
		r := doAuthedJSON(t, srv, "POST", "/api/stage2/"+action, map[string]any{"host": "127.0.0.1", "confirm": true, "image_sha256": st.Snapshot().Sysupgrade.SHA256})
		if r.Code != 202 {
			t.Fatal(r.Body.String())
		}
		waitIdle(t, st)
	}
	snap := st.Snapshot()

	if r := snap.Stage2Result; r == nil || !r.TestPassed || !strings.Contains(r.FlashOutput, "Commencing upgrade.") {
		t.Fatal("missing handoff marker")
	}
	if !snap.Stage2Result.FlashUnconfirmed || snap.Stage2Result.FlashInitiated || snap.Stage2Result.Message == "" || snap.Gates.Stage2FlashReady {
		t.Fatalf("unexpected handoff status: %+v, ready=%v", snap.Stage2Result, snap.Gates.Stage2FlashReady)
	}
}

func TestRelayStopPreservesActiveExecution(t *testing.T) {
	st, err := NewAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv, err := NewServer(st)
	if err != nil {
		t.Fatal(err)
	}
	st.stage1Relay = &stage1.RelaySession{Mode: stage1.ModeExecute, Started: true}
	rec := doAuthedJSON(t, srv, "POST", "/api/stage1/relay/stop", map[string]any{})
	if rec.Code != 409 || st.stage1Relay == nil {
		t.Fatal("active receiver detached before completion")
	}
}

func TestReloadRequiresMatchingSelectionAndCurrentApproval(t *testing.T) {
	dir := t.TempDir()
	kernel := buildTestFIT("ARM OpenWrt Linux-6.6.144", "sha1")
	itbPath := filepath.Join(dir, "initramfs.itb")
	sysPath := filepath.Join(dir, "image.bin")
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(itbPath, kernel)
	write(sysPath, buildTestSysTar(kernel))
	itb, err := fit.VerifyInitramfs(itbPath, false)
	if err != nil {
		t.Fatal(err)
	}
	sys, err := fit.VerifySysupgrade(sysPath)
	if err != nil {
		t.Fatal(err)
	}
	reload := func() StateSnapshot {
		t.Helper()
		st, err := NewAppState(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		return st.Snapshot()
	}
	state, err := NewAppState(dir)
	if err != nil {
		t.Fatal(err)
	}
	state.initramfs, state.sysupgrade = itb, sys
	result := &stage1.Result{Mode: stage1.ModeExecute, Status: stage1.StatusStage1VerifiedOK, ImageMD5: itb.MD5, VerifiedMD5: itb.MD5}
	state.stage1Execute = result
	state.stage1RebootPending = true
	state.postInstall = &stage2.PostInstallReport{AllHealthy: true}
	if err := state.savePersistedLocked(); err != nil {
		t.Fatal(err)
	}
	state.Close()
	if s := reload(); !s.Gates.Stage1Complete || !s.Gates.Stage1RebootReady || s.Sysupgrade == nil || s.PostInstall != nil {
		t.Fatal("expected current approval and verified selection, without stale health")
	}
	// The same path still contains a supported image, but its SHA-256 changed.
	write(sysPath, buildTestSysTar(buildTestFIT("ARM OpenWrt Linux-6.6.145", "sha1")))
	if _, err := fit.VerifySysupgrade(sysPath); err != nil {
		t.Fatal(err)
	}
	if reload().Sysupgrade != nil {
		t.Fatal("a replacement image inherited an earlier approval")
	}

	// A workspace predating the separate reboot approval may show the result,
	// but cannot establish whether a reboot has already been requested.
	legacy := persistedState{Version: workspaceVersion, InitramfsPath: itbPath, InitramfsSHA256: itb.SHA256, SysupgradePath: sysPath, Stage1Execute: result}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(dir, "workspace-state.json"), raw)
	if g := reload().Gates; !g.Stage1Complete || g.Stage1RebootReady {
		t.Fatalf("old result must not authorize a reboot: %+v", g)
	}
	legacy.Version = 0
	for _, hold := range []bool{false, true} {
		result.DoNotReboot = hold
		if hold {
			result.Status = stage1.StatusCriticalUBIState
		}
		raw, err := json.Marshal(legacy)
		if err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(dir, "workspace-state.json"), raw)
		s := reload()
		if s.Gates.Stage1Complete || s.Gates.CriticalRollbackHold != hold || s.Sysupgrade != nil {
			t.Fatalf("unexpected legacy approvals: %+v", s.Gates)
		}
	}
}

// Only use in-memory router responses. Capture the exact file visible to a
// restarted flasher at each point before a router reply becomes available.
type checkpointExec struct {
	*fakeStage2Exec
	dir                        string
	beforeRemoval, beforeFlash []byte
	reboots                    int
	noAck, wrongRelease        bool
}

func (f *checkpointExec) Run(ctx context.Context, cmd string) (*transport.ShellResult, error) {
	var dst *[]byte
	switch {
	case strings.Contains(cmd, "REBOOT_SCHEDULED"):
		f.reboots++
		if f.noAck {
			return nil, io.ErrUnexpectedEOF
		}
		return &transport.ShellResult{Stdout: "REBOOT_SCHEDULED\n"}, nil
	case strings.HasPrefix(cmd, "ubirmvol "):
		dst = &f.beforeRemoval
	case strings.HasPrefix(cmd, "sysupgrade -n "):
		dst = &f.beforeFlash
	}
	if dst != nil {
		raw, err := os.ReadFile(filepath.Join(f.dir, "workspace-state.json"))
		if err != nil {
			return nil, err
		}
		*dst = raw
	}
	res, err := f.fakeStage2Exec.Run(ctx, cmd)
	if f.wrongRelease && res != nil && strings.Contains(cmd, "===OVERLAY===") {
		res.Stdout = strings.Replace(res.Stdout, "24.10.8", "25.12.6", 1)
	}
	return res, err
}

func TestRebootAndStage2Recovery(t *testing.T) {
	kernel := buildTestFIT("ARM OpenWrt Linux-6.6.144", "sha1")
	image := buildTestSysTar(kernel)
	for _, mode := range []string{"confirmed", "manual", "lost_ack", "save_error"} {
		t.Run(mode, func(t *testing.T) {
			fake := &checkpointExec{fakeStage2Exec: &fakeStage2Exec{uploaded: map[string][]byte{}, hasStockRootfs: true}, dir: t.TempDir(), noAck: mode == "lost_ack"}
			open := func(dir string) *Server {
				t.Helper()
				st, err := NewAppState(dir)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(st.Close)
				srv, err := NewServer(st)
				if err != nil {
					t.Fatal(err)
				}
				srv.SSHFactory = func(transport.SSHConfig) stage2.SSHExecutor { return fake }
				return srv
			}
			call := func(s *Server, action string, code int) StateSnapshot {
				t.Helper()
				body := map[string]any{"host": "127.0.0.1"}
				if action == "stage1/ssh/reboot" {
					body["confirm_reboot"] = true
				}
				if action == "stage2/flash" {
					body["image_sha256"] = s.State.Snapshot().Sysupgrade.SHA256
					body["confirm"] = true
				}
				rec := doAuthedJSON(t, s, "POST", "/api/"+action, body)
				if rec.Code != code {
					t.Fatalf("%s: HTTP %d: %s", action, rec.Code, rec.Body.String())
				}
				return waitIdle(t, s.State)
			}
			s := open(fake.dir)
			for kind, b := range map[string][]byte{"initramfs": kernel, "sysupgrade": image} {
				if r := uploadMultipart(t, s, "/api/images/upload?kind="+kind, kind+".bin", b); r.Code != 200 {
					t.Fatal(r.Body.String())
				}
			}
			snap := s.State.Snapshot()
			sum := snap.Initramfs.MD5
			s.recordStage1Result(stage1.ParseResult(stage1.ModeExecute, 0, sum, "STAGE1_VERIFIED_OK: md5="+sum+"\n"))
			if !s.State.Snapshot().Gates.Stage1RebootReady {
				t.Fatal("missing initial reboot approval")
			}
			switch mode {
			case "save_error":
				if err := os.Mkdir(filepath.Join(fake.dir, "workspace-state.json.tmp"), 0700); err != nil {
					t.Fatal(err)
				}
				call(s, "stage1/ssh/reboot", 500)
				if fake.reboots != 0 || !s.State.Snapshot().Gates.Stage1RebootReady {
					t.Fatal("unsaved approval consumed or command dispatched")
				}
				return
			case "confirmed":
				call(s, "stage1/ssh/reboot", 200)
			case "lost_ack":
				call(s, "stage1/ssh/reboot", 502)
			}
			if mode != "manual" {
				s.State.Close()
				s = open(fake.dir)
				call(s, "stage1/ssh/reboot", 412)
				if fake.reboots != 1 {
					t.Fatal("duplicate reboot after reload")
				}
				if mode == "lost_ack" {
					return
				}
			}
			ready := call(s, "stage2/inspect", 202)
			if !ready.Gates.Stage2FlashReady || ready.Gates.Stage1RebootReady {
				t.Fatal("bad permissions after initramfs detection")
			}
			call(s, "stage1/ssh/reboot", 412)
			if mode == "manual" {
				s.State.Close()
				call(open(fake.dir), "stage1/ssh/reboot", 412)
				return
			}
			result := call(s, "stage2/flash", 202)
			if result.Stage2Result == nil || !result.Stage2Result.FlashInitiated {
				t.Fatal("missing simulated handoff")
			}
			fake.permanent = true
			if post := call(s, "postinstall/verify", 202).PostInstall; post == nil || !post.AllHealthy {
				t.Fatal("expected a successful normal install")
			}
			call(s, "stage1/ssh/reboot", 412)
			if fake.reboots != 1 {
				t.Fatal("another reboot ran after permanent installation")
			}
			fake.wrongRelease = true
			for i, raw := range [][]byte{fake.beforeRemoval, fake.beforeFlash} {
				dir := t.TempDir()
				if len(raw) == 0 {
					t.Fatal("missing on-disk checkpoint")
				}
				if err := os.WriteFile(filepath.Join(dir, "workspace-state.json"), raw, 0600); err != nil {
					t.Fatal(err)
				}
				reopened := open(dir)
				loaded := reopened.State.Snapshot()
				r := loaded.Stage2Result
				if r == nil || r.DeviceID != "mf289f" || r.OpenWrtRelease != "24.10.8" || r.ImageSHA256 != snap.Sysupgrade.SHA256 {
					t.Fatalf("lost target in checkpoint %d: %+v", i, r)
				}
				launch := i == 1
				if r.FlashInitiated || r.CleanupUnconfirmed == launch || r.FlashUnconfirmed != launch || r.TestPassed != launch || r.RemovedStockVol != launch {
					t.Fatalf("wrong checkpoint %d: %+v", i, r)
				}
				if loaded.Gates.Stage2FlashReady || loaded.Gates.Stage1RebootReady {
					t.Fatal("unexpected permission after interruption")
				}
				post := call(reopened, "postinstall/verify", 202).PostInstall
				if post == nil || post.AllHealthy || !strings.Contains(strings.Join(post.Errors, " "), "24.10.8") {
					t.Fatal("lost release binding")
				}
				call(reopened, "stage1/ssh/reboot", 412)
			}
		})
	}
}
