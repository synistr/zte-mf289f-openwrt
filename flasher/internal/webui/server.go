package webui

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/backup"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/device"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/fit"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/images"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/report"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stage1"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stage2"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stockroot"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/support"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/transport"
)

//go:embed static/*
var staticFS embed.FS

// SSHExecutorFactory constructs an SSHExecutor (overridable in unit tests).
type SSHExecutorFactory func(cfg transport.SSHConfig) stage2.SSHExecutor

// Server exposes the localhost-only Web UI and JSON/SSE API.
type Server struct {
	State        *AppState
	ImagesClient *images.Client
	SSHFactory   SSHExecutorFactory
	StockFactory func(cfg stockroot.Config) stockroot.Executor
	// ReportURL receives anonymous success reports; empty disables them.
	ReportURL             string
	reportClient          *http.Client
	successRetryDelays    []time.Duration
	postInstallRetryDelay time.Duration
	probeTimeout          time.Duration
	sessionToken          string
	mux                   *http.ServeMux
	staticSub             fs.FS
	indexHTML             string
}

// NewServer creates a localhost Web UI server backed by state.
func NewServer(state *AppState) (*Server, error) {
	tok, err := transport.RandomHex(24)
	if err != nil {
		return nil, err
	}
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, err
	}
	rawIndex, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		return nil, err
	}

	s := &Server{
		State:                 state,
		ImagesClient:          images.NewClient(),
		postInstallRetryDelay: 5 * time.Second,
		probeTimeout:          45 * time.Second,
		SSHFactory: func(cfg transport.SSHConfig) stage2.SSHExecutor {
			return transport.NewSSHRunner(cfg)
		},
		StockFactory: func(cfg stockroot.Config) stockroot.Executor {
			return stockroot.NewClient(cfg)
		},
		sessionToken: tok,
		mux:          http.NewServeMux(),
		staticSub:    sub,
		indexHTML:    strings.ReplaceAll(string(rawIndex), "__SESSION_TOKEN__", tok),
	}
	s.registerRoutes()
	return s, nil
}

// SessionToken returns the per-launch CSRF token (primarily for tests).
func (s *Server) SessionToken() string { return s.sessionToken }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")

	// Guard against cross-site requests from other browser tabs (DNS rebinding / CSRF)
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && !isLoopbackOrigin(origin) {
		writeJSONError(w, http.StatusForbidden, "forbidden cross-origin request")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if r.Header.Get("X-Session-Token") != s.sessionToken {
			writeJSONError(w, http.StatusForbidden, "missing or invalid X-Session-Token")
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

func isLoopbackOrigin(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /{$}", s.handleIndex)
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(s.staticSub))))

	s.mux.HandleFunc("GET /api/state", s.handleGetState)
	s.mux.HandleFunc("GET /api/events", s.handleSSE)
	s.mux.HandleFunc("GET /api/network/detect-ip", s.handleDetectIP)
	s.mux.HandleFunc("POST /api/network/probe", s.handleNetworkProbe)
	s.mux.HandleFunc("POST /api/task/cancel", s.handleCancelTask)

	// Step 1: Images & Offline Verification
	s.mux.HandleFunc("POST /api/images/download-initramfs", s.handleDownloadInitramfs)
	s.mux.HandleFunc("POST /api/images/download-sysupgrade", s.handleDownloadSysupgrade)
	s.mux.HandleFunc("POST /api/images/build-asu", s.handleBuildASU)
	s.mux.HandleFunc("POST /api/images/render-defaults", s.handleRenderDefaults)
	s.mux.HandleFunc("POST /api/images/upload", s.handleUploadImage)
	s.mux.HandleFunc("POST /api/images/select-path", s.handleSelectImagePath)

	// Stock root access and read-only device support report
	s.mux.HandleFunc("POST /api/stock/probe", s.handleStockProbe)
	s.mux.HandleFunc("POST /api/stock/support-report", s.handleStockSupportReport)

	// Step 2: 20-Partition Read-Only Backup + Offline Audit
	s.mux.HandleFunc("POST /api/backup/auto/start", s.handleBackupAutoStart)
	s.mux.HandleFunc("POST /api/backup/relay/start", s.handleBackupRelayStart)
	s.mux.HandleFunc("POST /api/backup/relay/stop", s.handleBackupRelayStop)
	s.mux.HandleFunc("POST /api/backup/ssh/start", s.handleBackupSSHStart)
	s.mux.HandleFunc("POST /api/backup/verify-existing", s.handleBackupVerifyExisting)

	// Step 3: Stage 1 (ubi0_0 initramfs preflight & execute)
	s.mux.HandleFunc("POST /api/stage1/auto/run", s.handleStage1AutoRun)
	s.mux.HandleFunc("POST /api/stage1/auto/reboot", s.handleStage1AutoReboot)
	s.mux.HandleFunc("POST /api/stage1/relay/start", s.handleStage1RelayStart)
	s.mux.HandleFunc("POST /api/stage1/relay/stop", s.handleStage1RelayStop)
	s.mux.HandleFunc("POST /api/stage1/ssh/run", s.handleStage1SSHRun)
	s.mux.HandleFunc("POST /api/stage1/ssh/reboot", s.handleStage1SSHReboot)
	s.mux.HandleFunc("POST /api/stage1/ack-critical-reset", s.handleStage1AckCriticalReset)

	// Step 4: Stage 2 (OpenWrt initramfs over LAN 192.168.1.1 -> sysupgrade -n)
	s.mux.HandleFunc("POST /api/stage2/inspect", s.handleStage2Inspect)
	s.mux.HandleFunc("POST /api/stage2/flash", s.handleStage2Flash)
	s.mux.HandleFunc("POST /api/stage2/wait-reboot", s.handleStage2WaitReboot)

	// Step 5: Post-Install Verification & Optional Tuning Helpers
	s.mux.HandleFunc("POST /api/postinstall/verify", s.handlePostInstallVerify)
	s.mux.HandleFunc("POST /api/postinstall/install-irq-tuning", s.handleInstallIRQTuning)
	s.mux.HandleFunc("POST /api/postinstall/install-watchcat-helper", s.handleInstallWatchcatHelper)
	s.mux.HandleFunc("POST /api/report/success", s.handleSuccessReport)
	s.mux.HandleFunc("POST /api/report/seen", s.handleSeenReport)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

func reqIsEnglish(r *http.Request) bool {
	if lang := strings.ToLower(strings.TrimSpace(r.Header.Get("X-UI-Lang"))); lang != "" {
		return !strings.HasPrefix(lang, "de")
	}
	al := strings.ToLower(r.Header.Get("Accept-Language"))
	if al == "" {
		return false
	}
	deIdx := strings.Index(al, "de")
	enIdx := strings.Index(al, "en")
	if deIdx >= 0 && (enIdx < 0 || deIdx < enIdx) {
		return false
	}
	return true
}

func tr(en bool, deMsg, enMsg string) string {
	if en {
		return enMsg
	}
	return deMsg
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%s: %w", tr(reqIsEnglish(r), "ungültiges JSON", "invalid JSON"), err)
	}
	return nil
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(s.indexHTML))
}

func (s *Server) handleGetState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"state":                 s.State.Snapshot(),
		"logs":                  s.State.RecentLogs(),
		"partitions":            backup.MF289FPartitions,
		"default_packages":      images.DefaultPackages(),
		"firmware_selector_url": images.FirmwareSelectorURL,
		"target_version":        images.TargetOpenWrtVersion,
		"report_service":        s.ReportURL != "",
		"report_host":           reportHost(s.ReportURL),
		"device_profiles":       device.Profiles(),
	})
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := s.State.subscribe()
	defer s.State.unsubscribe(ch)

	// Send initial full snapshot
	initPayload, _ := json.Marshal(map[string]any{
		"state": s.State.Snapshot(),
		"logs":  s.State.RecentLogs(),
	})
	_, _ = fmt.Fprintf(w, "event: init\ndata: %s\n\n", initPayload)
	flusher.Flush()

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Name, ev.Data)
			flusher.Flush()
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) handleDetectIP(w http.ResponseWriter, r *http.Request) {
	target := strings.TrimSpace(r.URL.Query().Get("target"))
	if target == "" {
		target = "192.168.0.1"
	}
	ip, err := transport.LocalIPForTarget(target)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"local_ip": ip, "target": target})
}

type networkProbeReq struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

// probeDialTimeout bounds one reachability check from the Web UI.
const probeDialTimeout = 1500 * time.Millisecond

// handleNetworkProbe reports whether a router on the local network accepts a TCP
// connection (SSH by default). It sends no data and only allows private,
// link-local, or loopback addresses, so it cannot be used to scan the internet.
func (s *Server) handleNetworkProbe(w http.ResponseWriter, r *http.Request) {
	var req networkProbeReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	en := reqIsEnglish(r)
	ip := net.ParseIP(strings.TrimSpace(req.Host))
	if ip == nil || !(ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()) {
		writeJSONError(w, http.StatusBadRequest, tr(en,
			"Router-Adresse muss eine private IP-Adresse sein",
			"router address must be a private IP address"))
		return
	}
	port := req.Port
	if port == 0 {
		port = 22
	}
	if port < 1 || port > 65535 {
		writeJSONError(w, http.StatusBadRequest, tr(en, "ungültiger Port", "invalid port"))
		return
	}
	resp := map[string]any{"host": ip.String(), "port": port, "reachable": false}
	if local, err := transport.LocalIPForTarget(ip.String()); err == nil {
		resp["local_ip"] = local
	}
	start := time.Now()
	dialer := net.Dialer{Timeout: probeDialTimeout}
	conn, err := dialer.DialContext(r.Context(), "tcp", net.JoinHostPort(ip.String(), strconv.Itoa(port)))
	if err == nil {
		_ = conn.Close()
		resp["reachable"] = true
		resp["latency_ms"] = time.Since(start).Milliseconds()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCancelTask(w http.ResponseWriter, r *http.Request) {
	if err := s.State.CancelTask(); err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Step 1 Handlers ---

type versionReq struct {
	Version  string `json:"version"`
	DeviceID string `json:"device_id"`
}

func decodeOptionalVersion(r *http.Request) (string, string, error) {
	if r.Body == nil {
		return images.DefaultOpenWrtVersion, device.MF289F, nil
	}
	var req versionReq
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(&req); err != nil {
		// Empty body is fine and falls back to default version
		return images.DefaultOpenWrtVersion, device.MF289F, nil
	}
	version, err := images.ValidateVersion(req.Version)
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(req.DeviceID) == "" {
		req.DeviceID = device.MF289F
	}
	if _, ok := device.ByID(req.DeviceID); !ok {
		return "", "", fmt.Errorf("unsupported device profile %q", req.DeviceID)
	}
	return version, req.DeviceID, nil
}

func (s *Server) handleDownloadInitramfs(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	ctx, ok := s.beginImageSelection(w, "initramfs", "Download OpenWrt initramfs", true)
	if !ok {
		return
	}
	ver, deviceID, err := decodeOptionalVersion(r)
	if err != nil {
		s.State.finishTask(err)
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	go func() {
		imgDir := filepath.Join(s.State.workspaceDir, "images")
		rep, dlErr := s.ImagesClient.DownloadOfficialInitramfsForDeviceVersion(ctx, ver, deviceID, imgDir,
			func(got, total int64) {
				s.State.updateProgress(got, total, tr(en, "Lade initramfs-zImage.itb...", "Downloading initramfs-zImage.itb..."))
			},
			func(msg string) { s.State.Log("info", "images", msg) },
		)
		if dlErr != nil {
			s.State.Log("error", "images", tr(en, "Initramfs-Download fehlgeschlagen: ", "Initramfs download failed: ")+dlErr.Error())
			s.State.finishTask(dlErr)
			return
		}
		s.State.mu.Lock()
		s.State.initramfs = rep
		s.State.mu.Unlock()
		s.State.Log("ok", "images", fmt.Sprintf(tr(en, "Offizielles OpenWrt %s initramfs bereit: %s, %d LEBs, md5=%s", "Official OpenWrt %s initramfs ready: %s, %d LEBs, md5=%s"), ver, filepath.Base(rep.Path), rep.NeededLEBs, rep.MD5))
		s.State.finishTask(nil)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

// Reserve the whole selection attempt, including local uploads and path checks.
// A failed or interrupted replacement leaves the previous file on disk but
// cannot silently reuse its selection or its approval, even after a restart.
func (s *Server) beginImageSelection(w http.ResponseWriter, kind, task string, cancellable bool) (context.Context, bool) {
	st := s.State
	st.mu.Lock()
	if kind == "initramfs" && st.stage1Relay != nil && !st.stage1Relay.Snapshot().Done {
		st.mu.Unlock()
		writeJSONError(w, http.StatusConflict, "Stage 1 relay is active")
		return nil, false
	}
	ctx, err := st.startTaskLocked(task, cancellable)
	if err != nil {
		st.mu.Unlock()
		writeJSONError(w, http.StatusConflict, err.Error())
		return nil, false
	}
	switch kind {
	case "initramfs":
		// Keep the last result, especially a rollback hold. A new selection
		// cannot authorize a write or a reboot from a previous attempt.
		st.initramfs = nil
		st.stage1Preflight = nil
		st.stage1RebootPending = false
	case "sysupgrade":
		st.sysupgrade = nil
		st.stage2Inspect = nil
	}
	err = st.savePersistedLocked()
	st.mu.Unlock()
	if err != nil {
		st.finishTask(err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return nil, false
	}
	st.broadcastState()
	return ctx, true
}

func (s *Server) handleDownloadSysupgrade(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	ver, deviceID, err := decodeOptionalVersion(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, ok := s.beginImageSelection(w, "sysupgrade", "Download OpenWrt "+ver+" sysupgrade", true)
	if !ok {
		return
	}
	go func() {
		imgDir := filepath.Join(s.State.workspaceDir, "images")
		rep, dlErr := s.ImagesClient.DownloadOfficialSysupgradeForDeviceVersion(ctx, ver, deviceID, imgDir,
			func(got, total int64) {
				s.State.updateProgress(got, total, tr(en, "Lade squashfs-sysupgrade.bin...", "Downloading squashfs-sysupgrade.bin..."))
			},
			func(msg string) { s.State.Log("info", "images", msg) },
		)
		if dlErr != nil {
			s.State.Log("error", "images", tr(en, "Sysupgrade-Download fehlgeschlagen: ", "Sysupgrade download failed: ")+dlErr.Error())
			s.State.finishTask(dlErr)
			return
		}
		s.State.mu.Lock()
		s.State.sysupgrade = rep
		s.State.stage2Inspect = nil
		s.State.mu.Unlock()
		s.State.Log("ok", "images", fmt.Sprintf(tr(en, "Offizielles OpenWrt %s sysupgrade bereit: %s, Headroom %.2f MiB, md5=%s", "Official OpenWrt %s sysupgrade ready: %s, headroom %.2f MiB, md5=%s"), ver, filepath.Base(rep.Path), float64(rep.HeadroomBytes)/1048576.0, rep.MD5))
		s.State.finishTask(nil)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

type buildASUReq struct {
	Version       string                    `json:"version"`
	DeviceID      string                    `json:"device_id"`
	Wifi          images.WifiDefaultsConfig `json:"wifi"`
	ExtraPackages []string                  `json:"extra_packages,omitempty"`
}

func (s *Server) handleBuildASU(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req buildASUReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ver, err := images.ValidateVersion(req.Version)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.DeviceID == "" {
		req.DeviceID = device.MF289F
	}
	if _, ok := device.ByID(req.DeviceID); !ok {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("unsupported device profile %q", req.DeviceID))
		return
	}
	ctx, ok := s.beginImageSelection(w, "sysupgrade", tr(en, "OpenWrt "+ver+" Custom-Image-Build", "OpenWrt "+ver+" custom image build"), true)
	if !ok {
		return
	}
	req.Wifi = images.DefaultsForDevice(req.Wifi, req.DeviceID)
	if _, err := req.Wifi.NormalizeAndValidate(); err != nil {
		s.State.finishTask(err)
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	go func() {
		imgDir := filepath.Join(s.State.workspaceDir, "images")
		rep, bErr := s.ImagesClient.BuildCustomSysupgradeASUForDeviceVersion(ctx, ver, req.DeviceID, imgDir, req.Wifi, req.ExtraPackages,
			func(got, total int64) {
				s.State.updateProgress(got, total, tr(en, "Lade fertiges Custom-sysupgrade...", "Downloading custom sysupgrade..."))
			},
			func(msg string) { s.State.Log("info", "images", msg) },
		)
		if bErr != nil {
			s.State.Log("error", "images", tr(en, "ASU Custom-Build fehlgeschlagen: ", "ASU custom build failed: ")+bErr.Error())
			s.State.finishTask(bErr)
			return
		}
		s.State.mu.Lock()
		s.State.sysupgrade = rep
		s.State.stage2Inspect = nil
		s.State.mu.Unlock()
		s.State.Log("ok", "images", fmt.Sprintf(tr(en, "Custom OpenWrt %s sysupgrade gebaut & verifiziert: %s, Headroom %.2f MiB", "Custom OpenWrt %s sysupgrade built & verified: %s, headroom %.2f MiB"), ver, filepath.Base(rep.Path), float64(rep.HeadroomBytes)/1048576.0))
		s.State.finishTask(nil)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

type renderDefaultsReq struct {
	images.WifiDefaultsConfig
	Version  string `json:"version"`
	DeviceID string `json:"device_id"`
}

func (s *Server) handleRenderDefaults(w http.ResponseWriter, r *http.Request) {
	var req renderDefaultsReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ver, err := images.ValidateVersion(req.Version)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.DeviceID == "" {
		req.DeviceID = device.MF289F
	}
	if _, ok := device.ByID(req.DeviceID); !ok {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("unsupported device profile %q", req.DeviceID))
		return
	}
	req.WifiDefaultsConfig = images.DefaultsForDevice(req.WifiDefaultsConfig, req.DeviceID)
	script, err := images.RenderFirstBootDefaults(req.WifiDefaultsConfig)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	pkgs := images.ManualPackagesForDevice(ver, req.DeviceID)
	packagesMode := "replace"
	if images.ManualPackagesAreAdditive(ver) {
		packagesMode = "append"
	}
	selectorURL, _ := images.FirmwareSelectorURLForDevice(ver, req.DeviceID)
	writeJSON(w, http.StatusOK, map[string]any{
		"version":               ver,
		"script":                script,
		"packages":              strings.Join(pkgs, " "),
		"packages_mode":         packagesMode,
		"firmware_selector_url": selectorURL,
	})
}

func (s *Server) handleUploadImage(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	if kind != "initramfs" && kind != "sysupgrade" {
		writeJSONError(w, http.StatusBadRequest, "query parameter ?kind=initramfs|sysupgrade required")
		return
	}
	if _, ok := s.beginImageSelection(w, kind, tr(en, "Prüfe lokales Image", "Verifying local image"), false); !ok {
		return
	}
	defer s.State.finishTask(nil)
	r.Body = http.MaxBytesReader(w, r.Body, images.MaxImageBytes+2*1024*1024)
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		writeJSONError(w, http.StatusBadRequest, tr(en, "Multipart-Upload fehlgeschlagen: ", "Multipart upload failed: ")+err.Error())
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, tr(en, "Feld 'file' fehlt im Upload", "Missing 'file' field in upload"))
		return
	}
	defer file.Close()

	// Isolate each upload so rejecting a same-named image cannot delete the
	// previous verified file from this workspace.
	imgDir, err := os.MkdirTemp(filepath.Join(s.State.workspaceDir, "images"), "upload-")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer os.Remove(imgDir) // only removes an empty directory after a failed upload
	savedPath, err := images.SaveUploadedImage(imgDir, hdr.Filename, file, images.MaxImageBytes)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.verifyAndStoreImage(w, en, kind, savedPath, r.URL.Query().Get("device_id"), true)
}

type selectPathReq struct {
	DeviceID string `json:"device_id"`
	Kind     string `json:"kind"`
	Path     string `json:"path"`
}

func (s *Server) handleSelectImagePath(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req selectPathReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Kind != "initramfs" && req.Kind != "sysupgrade" {
		writeJSONError(w, http.StatusBadRequest, tr(en, "kind muss 'initramfs' oder 'sysupgrade' sein", "kind must be 'initramfs' or 'sysupgrade'"))
		return
	}
	if _, ok := s.beginImageSelection(w, req.Kind, tr(en, "Prüfe lokales Image", "Verifying local image"), false); !ok {
		return
	}
	defer s.State.finishTask(nil)
	p := strings.TrimSpace(req.Path)
	if p == "" {
		writeJSONError(w, http.StatusBadRequest, tr(en, "Dateipfad darf nicht leer sein", "File path cannot be empty"))
		return
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.verifyAndStoreImage(w, en, req.Kind, abs, req.DeviceID, false)
}

func (s *Server) verifyAndStoreImage(w http.ResponseWriter, en bool, kind, path, deviceID string, deleteOnFail bool) {
	switch kind {
	case "initramfs":
		rep, err := fit.VerifyInitramfs(path, false)
		if err == nil && deviceID != "" && rep.DeviceID != deviceID {
			err = fmt.Errorf("%s is for %s, selected device is %s", kind, rep.DeviceID, deviceID)
		}
		if err != nil {
			if deleteOnFail {
				_ = os.Remove(path)
			}
			s.State.Log("error", "images", tr(en, "Initramfs-Prüfung fehlgeschlagen: ", "Initramfs verification failed: ")+err.Error())
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.State.mu.Lock()
		s.State.initramfs = rep
		s.State.mu.Unlock()
		s.State.Log("ok", "images", fmt.Sprintf(tr(en,
			"Initramfs verifiziert: %s (%d B, %d LEBs, md5=%s, hashes=%v)",
			"Initramfs verified: %s (%d B, %d LEBs, md5=%s, hashes=%v)"),
			filepath.Base(path), rep.Size, rep.NeededLEBs, rep.MD5, rep.FIT.HashAlgos))
		writeJSON(w, http.StatusOK, map[string]any{"report": rep})

	case "sysupgrade":
		rep, err := fit.VerifySysupgrade(path)
		if err == nil && deviceID != "" && rep.DeviceID != deviceID {
			err = fmt.Errorf("%s is for %s, selected device is %s", kind, rep.DeviceID, deviceID)
		}
		if err != nil {
			if deleteOnFail {
				_ = os.Remove(path)
			}
			s.State.Log("error", "images", tr(en, "Sysupgrade-Prüfung fehlgeschlagen: ", "Sysupgrade verification failed: ")+err.Error())
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.State.mu.Lock()
		s.State.sysupgrade = rep
		s.State.stage2Inspect = nil
		s.State.mu.Unlock()
		s.State.Log("ok", "images", fmt.Sprintf(tr(en,
			"Sysupgrade verifiziert: %s (%d B, Headroom %.2f MiB, md5=%s, hashes=%v)",
			"Sysupgrade verified: %s (%d B, headroom %.2f MiB, md5=%s, hashes=%v)"),
			filepath.Base(path), rep.Size, float64(rep.HeadroomBytes)/1048576.0, rep.MD5, rep.FIT.HashAlgos))
		writeJSON(w, http.StatusOK, map[string]any{"report": rep})
	}
}

// --- Stock root access through chkSvr ---

type stockConnReq struct {
	LocalIP  string `json:"local_ip"`
	RouterIP string `json:"router_ip"`
	ChkPort  int    `json:"chk_port"`
}

func (c stockConnReq) toConfig() stockroot.Config {
	routerIP := strings.TrimSpace(c.RouterIP)
	if routerIP == "" {
		routerIP = stockroot.DefaultRouterIP
	}
	return stockroot.Config{
		RouterIP:       routerIP,
		LocalIP:        strings.TrimSpace(c.LocalIP),
		ChkSvrPort:     c.ChkPort,
		CommandTimeout: 30 * time.Minute,
	}
}

// A read-only readiness check must not inherit the full write timeout.
func (s *Server) checkRouter(ctx context.Context, client stockroot.Executor) (*stockroot.ProbeReport, error) {
	checkCtx, cancel := context.WithTimeout(ctx, s.probeTimeout)
	defer cancel()
	rep, err := client.Probe(checkCtx)
	if checkCtx.Err() != nil {
		if err != nil && errors.Is(err, checkCtx.Err()) {
			return nil, err
		}
		return nil, checkCtx.Err()
	}
	return rep, err
}

func (s *Server) recordStockRoot(rep *stockroot.ProbeReport) {
	s.State.mu.Lock()
	s.State.stockRoot = rep
	if rep != nil && rep.Firmware != "" {
		s.State.stockFirmware, s.State.stockFirmwareVerified = rep.Firmware, rep.VerifiedFirmware
		_ = s.State.savePersistedLocked()
	}
	s.State.mu.Unlock()
	s.State.broadcastState()
}

func (s *Server) logNordicB14Note(en bool, rep *stockroot.ProbeReport) {
	if rep == nil || !stockroot.IsMF286DNordicB14(rep.Firmware) {
		return
	}
	s.State.Log("warn", "stockroot", tr(en,
		"Hinweis zum MF286D-Modem: ZTE2WRT lässt die Modemfirmware unverändert. Mit Nordic B14 ist unter OpenWrt ein QMI-Problem bekannt; empfohlen wird Nordic B12. Siehe "+stockroot.MF286DModemWikiURL,
		"MF286D modem note: ZTE2WRT leaves the modem firmware unchanged. Nordic B14 has a known QMI issue under OpenWrt; Nordic B12 is recommended instead. See "+stockroot.MF286DModemWikiURL,
	))
}

func (s *Server) handleStockProbe(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req stockConnReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, err := s.State.startTask(tr(en, "Prüfe Router und Root-Zugriff", "Checking router and root access"), true)
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	// A new check replaces the result of a failed one.
	s.State.mu.Lock()
	s.State.routerAccess = nil
	s.State.mu.Unlock()
	s.State.broadcastState()
	client := s.StockFactory(req.toConfig())
	go func() {
		rep, pErr := s.checkRouter(ctx, client)
		if pErr != nil {
			access := &RouterAccess{Failed: true, Reason: report.AccessReason(pErr)}
			if wf, ok := client.(webFirmwareReader); ok && ctx.Err() == nil {
				if fw, err := wf.ReadWebFirmware(ctx); err == nil {
					access.Firmware = fw
				}
			}
			s.State.mu.Lock()
			s.State.stockRoot = nil
			s.State.routerLayout = nil
			s.State.routerAccess = access
			s.State.syncSeenStateLocked(report.Firmware(access.Firmware) + "|" + report.VerdictNoAccess)
			s.State.mu.Unlock()
			s.State.Log("error", "stockroot", tr(en, "Router-Prüfung fehlgeschlagen: ", "Router check failed: ")+pErr.Error())
			s.State.finishTask(pErr)
			return
		}
		layout := backup.ReadRouterLayout(ctx, client)
		if layout.Match && rep.DeviceID == "" {
			rep.DeviceID = layout.DeviceID
		}
		s.State.mu.Lock()
		s.State.routerLayout = layout
		s.State.routerAccess = nil
		// A seen report belongs to one firmware and verdict; forget it for another router.
		verdict := report.VerdictUnsupported
		if layout.Match {
			verdict = report.VerdictUntested
		}
		s.State.syncSeenStateLocked(report.Firmware(rep.Firmware) + "|" + verdict)
		s.State.mu.Unlock()
		s.recordStockRoot(rep)
		s.logRouterLayout(en, layout)
		if rep.VerifiedFirmware {
			s.State.Log("ok", "stockroot", fmt.Sprintf(tr(en,
				"%s bestätigt, Root-Zugriff aktiv: %s",
				"%s confirmed, root access active: %s",
			), rep.Firmware, rep.Identity))
			s.logNordicB14Note(en, rep)
		} else {
			s.State.Log("warn", "stockroot", fmt.Sprintf(tr(en,
				"Ungetestete Firmware %q, Root-Zugriff aktiv: %s. Du kannst trotzdem fortfahren; exakte MTD-, UBI- und Stock-FIT-Prüfungen bleiben aktiv.",
				"Untested firmware %q, root access active: %s. You can still continue; exact MTD, UBI, and stock FIT checks remain enforced.",
			), rep.Firmware, rep.Identity))
		}
		s.State.finishTask(nil)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

// reportHost is the relay's host name, shown next to a report preview.
func reportHost(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return ""
}

// RouterAccess describes a failed router check: the firmware the router's
// normal web API reports, if any, and a coarse reason.
type RouterAccess struct {
	Failed   bool   `json:"failed"`
	Firmware string `json:"firmware,omitempty"`
	Reason   string `json:"reason"`
}

// webFirmwareReader is implemented by the real stock client.
type webFirmwareReader interface {
	ReadWebFirmware(ctx context.Context) (string, error)
}

// RouterLayout and LayoutDiff describe the stock router's flash layout.
type (
	RouterLayout = backup.RouterLayout
	LayoutDiff   = backup.LayoutDiff
)

func (s *Server) logRouterLayout(en bool, layout *RouterLayout) {
	switch {
	case layout.Match:
		s.State.Log("ok", "stockroot", fmt.Sprintf(tr(en,
			"Flash-Aufteilung passt exakt zum Profil %s",
			"Flash layout matches the %s profile exactly",
		), layout.DeviceID))
	case layout.Checked:
		s.State.Log("warn", "stockroot", fmt.Sprintf(tr(en,
			"Flash-Aufteilung passt zu keinem unterstützten Profil (am nächsten: %s, %d Abweichungen). Es wird nichts geschrieben; ein Support-Bericht hilft, den Router aufzunehmen.",
			"Flash layout matches no supported profile (closest: %s, %d differences). Nothing will be written; a support report helps add this router.",
		), layout.Closest, len(layout.Diffs)))
	default:
		s.State.Log("warn", "stockroot", tr(en, "Flash-Aufteilung nicht lesbar: ", "Could not read the flash layout: ")+layout.Error)
	}
}

func (s *Server) recordSupportReport(rep *support.Report) {
	if rep == nil {
		return
	}
	_, _ = support.SaveToWorkspace(s.State.workspaceDir, rep)
	s.State.mu.Lock()
	s.State.supportReport = rep
	s.State.mu.Unlock()
	s.State.broadcastState()
}

func (s *Server) collectAndRecordSupportReport(ctx context.Context, runner transport.Runner, probeRep *stockroot.ProbeReport, en bool, trigger, failureReason string) *support.Report {
	if ctx.Err() != nil || runner == nil {
		return nil
	}
	collectCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	opts := support.CollectOptions{
		FlasherVersion: AppVersion,
		Trigger:        trigger,
		FailureReason:  failureReason,
	}
	if probeRep != nil {
		opts.Firmware = probeRep.Firmware
		opts.VerifiedFirmware = probeRep.VerifiedFirmware
	}
	sr, err := support.Collect(collectCtx, runner, opts)
	if err != nil {
		s.State.Log("warn", "support", tr(en,
			"Gerätebericht konnte nicht automatisch gesammelt werden: ",
			"Could not collect device support report automatically: ")+err.Error())
		return nil
	}
	s.recordSupportReport(sr)
	msg := tr(en,
		"Read-only-Support-Bericht für GitHub erstellt (keine Flash-Änderungen, ohne MAC/IMEI/ART-Daten).",
		"Read-only GitHub support report created (no flash changes, excludes MAC/IMEI/ART data).")
	if sr.SavedPath != "" {
		msg += " " + sr.SavedPath
	}
	s.State.Log("info", "support", msg)
	return sr
}

func (s *Server) handleStockSupportReport(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req stockConnReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, err := s.State.startTask(tr(en, "Gerätebericht für GitHub-Issue erstellen", "Collecting device support report"), true)
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	s.State.broadcastState()
	client := s.StockFactory(req.toConfig())
	go func() {
		rep, pErr := s.checkRouter(ctx, client)
		if pErr != nil {
			s.State.Log("error", "support", tr(en, "Router-Prüfung fehlgeschlagen: ", "Router check failed: ")+pErr.Error())
			s.State.finishTask(pErr)
			return
		}
		s.recordStockRoot(rep)
		sr := s.collectAndRecordSupportReport(ctx, client, rep, en, "manual", "")
		if sr == nil {
			s.State.finishTask(errors.New(tr(en, "Support-Bericht fehlgeschlagen", "support report failed")))
			return
		}
		s.State.finishTask(nil)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

// --- Step 2: Backup Handlers ---

type backupAutoReq struct {
	DeviceID string `json:"device_id"`
	stockConnReq
	Dir string `json:"dir"`
}

func (s *Server) handleBackupAutoStart(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req backupAutoReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	dir, err := s.resolveBackupDir(req.Dir)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, err := s.State.startTask(tr(en, "Automatisches 20-Partitionen-Vollbackup", "Automatic 20-partition full backup"), true)
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	s.State.broadcastState()
	cfg := req.toConfig()
	client := s.StockFactory(cfg)
	go func() {
		rep, pErr := s.checkRouter(ctx, client)
		if pErr != nil {
			s.State.Log("error", "stockroot", tr(en, "Router-Prüfung fehlgeschlagen: ", "Router check failed: ")+pErr.Error())
			s.State.finishTask(pErr)
			return
		}
		s.recordStockRoot(rep)
		if req.DeviceID != "" {
			if err := device.CheckStockModel(req.DeviceID, rep.DeviceID, rep.Firmware); err != nil {
				s.State.finishTask(err)
				return
			}
		}
		if !rep.VerifiedFirmware {
			s.State.Log("warn", "stockroot", fmt.Sprintf(tr(en,
				"Ungetestete Firmware %q; fahre mit Backup und exakter Profilprüfung fort.",
				"Untested firmware %q; continuing with backup and exact profile validation.",
			), rep.Firmware))
		} else {
			s.logNordicB14Note(en, rep)
		}
		manifest, bErr := backup.RunRelayBackup(ctx, client, cfg.LocalIP, cfg.RouterIP, dir,
			func(p backup.Progress) {
				s.State.mu.Lock()
				s.State.backupProgress = &p
				s.State.mu.Unlock()
				s.State.updateProgress(int64(p.Index), int64(p.Total), fmt.Sprintf("%s (%s)", p.Partition, p.Name))
				lvl := "info"
				if p.Phase == "verified" || p.Phase == "skipped" {
					lvl = "ok"
				} else if p.Phase == "failed" {
					lvl = "error"
				}
				s.State.Log(lvl, "backup", p.Message)
			},
			func(line string) { s.State.Log("info", "backup", line) },
		)
		if bErr != nil {
			s.State.Log("error", "backup", tr(en, "Automatisches Backup fehlgeschlagen: ", "Automatic backup failed: ")+bErr.Error())
			if ctx.Err() == nil {
				s.collectAndRecordSupportReport(ctx, client, rep, en, "backup", bErr.Error())
			}
			s.State.finishTask(bErr)
			return
		}
		s.State.mu.Lock()
		s.State.backupDir = dir
		s.State.backupManifest = manifest
		s.State.mu.Unlock()
		s.State.Log("ok", "backup", fmt.Sprintf(tr(en,
			"Vollbackup und Offline-Audit bestanden: 20 Partitionen, %d Bytes, Variante %s",
			"Full backup and offline audit passed: 20 partitions, %d bytes, variant %s",
		), manifest.TotalBytes, manifest.Audit.HardwareVariant))
		s.State.finishTask(nil)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

type backupRelayReq struct {
	LocalIP  string `json:"local_ip"`
	RouterIP string `json:"router_ip"`
	Dir      string `json:"dir"`
	DeviceID string `json:"device_id"`
}

func (s *Server) resolveBackupDir(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		s.State.mu.Lock()
		d := s.State.backupDir
		s.State.mu.Unlock()
		return d, nil
	}
	return filepath.Abs(raw)
}

func (s *Server) handleBackupRelayStart(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req backupRelayReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	dir, err := s.resolveBackupDir(req.Dir)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	routerIP := strings.TrimSpace(req.RouterIP)
	if routerIP == "" {
		routerIP = "192.168.0.1"
	}
	if req.DeviceID == "" {
		s.State.mu.Lock()
		if s.State.initramfs != nil {
			req.DeviceID = s.State.initramfs.DeviceID
		}
		s.State.mu.Unlock()
	}
	if req.DeviceID == "" {
		req.DeviceID = device.MF289F
	}

	// Close any previous backup relay cleanly
	s.State.mu.Lock()
	old := s.State.backupRelay
	s.State.backupRelay = nil
	s.State.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}

	var sess *backup.RelayBackupSession
	sess, err = backup.StartRelayBackupSessionForProfile(strings.TrimSpace(req.LocalIP), routerIP, dir, req.DeviceID,
		func(p backup.Progress) {
			s.State.mu.Lock()
			s.State.backupProgress = &p
			if sess != nil {
				snap := sess.Snapshot()
				if snap.Done && snap.Audit != nil {
					if m, verr := backup.VerifyExistingBackupDirForProfile(dir, req.DeviceID); verr == nil {
						s.State.backupManifest = m
						s.State.savePersistedLocked()
					}
				}
			}
			s.State.mu.Unlock()
			lvl := "info"
			if p.Phase == "verified" {
				lvl = "ok"
			} else if p.Phase == "failed" {
				lvl = "error"
			}
			s.State.Log(lvl, "backup", p.Message)
			s.State.broadcastState()
		},
		func(line string) {
			lvl := "info"
			if strings.HasPrefix(line, "BACKUP_COMPLETE") {
				lvl = "ok"
			} else if strings.HasPrefix(line, "ERROR:") || strings.Contains(line, "FAIL:") {
				lvl = "error"
			}
			s.State.Log(lvl, "backup", line)
			s.State.broadcastState()
		},
	)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	snap := sess.Snapshot()
	s.State.mu.Lock()
	s.State.backupDir = dir
	s.State.backupProgress = nil
	s.State.backupManifest = nil
	if snap.Done {
		s.State.backupManifest = sess.Manifest
	} else {
		s.State.backupRelay = sess
	}
	s.State.savePersistedLocked()
	s.State.mu.Unlock()
	if snap.Done {
		s.State.Log("ok", "backup", tr(en,
			"Alle 20 Partitionen sind vorhanden und geprüft. Keine Übertragung erforderlich.",
			"All 20 partitions are present and verified. No transfer is needed."))
		s.State.broadcastState()
		writeJSON(w, http.StatusOK, snap)
		return
	}
	s.State.Log("info", "backup", tr(en,
		"LAN-Backup-Relay gestartet. Befehl auf der Stock-Root-Shell ausführen: ",
		"LAN backup relay started. Run this command in the stock root shell: ")+sess.ShellCmd)
	s.State.broadcastState()
	writeJSON(w, http.StatusOK, sess.Snapshot())
}

func (s *Server) handleBackupRelayStop(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	s.State.mu.Lock()
	old := s.State.backupRelay
	s.State.backupRelay = nil
	s.State.mu.Unlock()
	if old != nil {
		_ = old.Close()
		s.State.Log("info", "backup", tr(en, "LAN-Backup-Relay beendet.", "LAN backup relay stopped."))
	}
	s.State.broadcastState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type sshConnReq struct {
	Host           string `json:"host"`
	Port           int    `json:"port"`
	User           string `json:"user"`
	Password       string `json:"password"`
	PrivateKeyPath string `json:"private_key_path"`
}

func (c sshConnReq) toConfig(defaultHost string) transport.SSHConfig {
	host := strings.TrimSpace(c.Host)
	if host == "" {
		host = defaultHost
	}
	port := c.Port
	if port <= 0 {
		port = 22
	}
	user := strings.TrimSpace(c.User)
	if user == "" {
		user = "root"
	}
	return transport.SSHConfig{
		Host:           host,
		Port:           port,
		User:           user,
		Password:       c.Password,
		PrivateKeyPath: strings.TrimSpace(c.PrivateKeyPath),
		ConnectTimeout: 10 * time.Second,
		CommandTimeout: 180 * time.Second,
	}
}

type backupSSHReq struct {
	sshConnReq
	Dir string `json:"dir"`
}

func (s *Server) handleBackupSSHStart(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req backupSSHReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	dir, err := s.resolveBackupDir(req.Dir)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, err := s.State.startTask(tr(en, "20-Partitionen-Vollbackup via SSH", "20-partition full backup via SSH"), true)
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	s.State.broadcastState()

	runner := s.SSHFactory(req.toConfig("192.168.0.1"))
	go func() {
		manifest, bErr := backup.RunAutomatedBackup(ctx, runner, dir, func(p backup.Progress) {
			s.State.mu.Lock()
			s.State.backupProgress = &p
			s.State.mu.Unlock()
			s.State.updateProgress(int64(p.Index), int64(p.Total), fmt.Sprintf("%s (%s)", p.Partition, p.Name))
			lvl := "info"
			if p.Phase == "verified" || p.Phase == "skipped" {
				lvl = "ok"
			}
			s.State.Log(lvl, "backup", p.Message)
		})
		if bErr != nil {
			s.State.Log("error", "backup", tr(en, "SSH-Backup fehlgeschlagen: ", "SSH backup failed: ")+bErr.Error())
			s.State.finishTask(bErr)
			return
		}
		s.State.mu.Lock()
		s.State.backupDir = dir
		s.State.backupManifest = manifest
		s.State.mu.Unlock()
		s.State.Log("ok", "backup", fmt.Sprintf(tr(en,
			"Vollbackup & Offline-Audit bestanden: 20 Partitionen (%d B), Variante=%s",
			"Full backup and offline audit passed: 20 partitions (%d B), variant=%s"),
			manifest.TotalBytes, manifest.Audit.HardwareVariant))
		s.State.finishTask(nil)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

type verifyBackupReq struct {
	DeviceID string `json:"device_id"`
	Dir      string `json:"dir"`
}

func (s *Server) handleBackupVerifyExisting(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req verifyBackupReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	dir, err := s.resolveBackupDir(req.Dir)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, err := s.State.startTask(tr(en, "Prüfe vorhandenes Vollbackup", "Verifying existing full backup"), true)
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	s.State.broadcastState()
	go func() {
		_ = ctx
		s.State.Log("info", "backup", tr(en,
			"Verifiziere alle 20 Dateien (mtd00.bin..mtd19.bin) + U-Boot/ART/UBI-Audit in: ",
			"Verifying all 20 files (mtd00.bin..mtd19.bin) and U-Boot/ART/UBI audit in: ")+dir)
		var manifest *backup.Manifest
		var vErr error
		if req.DeviceID != "" {
			manifest, vErr = backup.VerifyExistingBackupDirForProfile(dir, req.DeviceID)
		} else {
			manifest, vErr = backup.VerifyExistingBackupDir(dir)
		}
		if vErr != nil {
			s.State.Log("error", "backup", tr(en, "Backup-Prüfung fehlgeschlagen: ", "Backup verification failed: ")+vErr.Error())
			s.State.finishTask(vErr)
			return
		}
		s.State.mu.Lock()
		s.State.backupDir = dir
		s.State.backupManifest = manifest
		s.State.mu.Unlock()
		s.State.Log("ok", "backup", fmt.Sprintf(tr(en,
			"Vorhandenes Backup VERIFIED_OK: 20 Partitionen (130 MiB), U-Boot=%q, Variante=%s, RawFIT=%v",
			"Existing backup VERIFIED_OK: 20 partitions (130 MiB), U-Boot=%q, variant=%s, RawFIT=%v"),
			manifest.Audit.UBootBanner, manifest.Audit.HardwareVariant, manifest.Audit.MTD17HasRawFIT))
		s.State.finishTask(nil)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

// --- Step 3: Stage-1 Handlers ---

type stage1StartReq struct {
	SysupgradeSHA256 string `json:"sysupgrade_sha256"`
	ImageSHA256      string `json:"image_sha256"`
	DeviceID         string `json:"device_id"`
	Mode             string `json:"mode"` // preflight | execute
	LocalIP          string `json:"local_ip"`
	RouterIP         string `json:"router_ip"`
	Confirm          bool   `json:"confirm"`
	ConfirmNoUART    bool   `json:"confirm_no_uart"`
}

func (s *Server) checkStage1Gate(en bool, mode, selected string, confirmed bool) (*fit.InitramfsReport, error) {
	s.State.mu.Lock()
	defer s.State.mu.Unlock()

	return s.checkStage1GateLocked(en, mode, selected, confirmed)
}

// Reserve the attempt and revoke stale permissions before exposing a command or starting I/O.
func (s *Server) beginStage1(en bool, mode, selected, imageSHA256, sysupgradeSHA256 string, confirmed bool, via string) (*fit.InitramfsReport, context.Context, uint64, error) {
	st := s.State
	st.mu.Lock()
	revoked := false
	defer func() {
		st.mu.Unlock()
		if revoked {
			st.broadcastState()
		}
	}()
	image, err := s.checkStage1GateLocked(en, mode, selected, confirmed)
	if err != nil {
		return nil, nil, 0, err
	}
	if mode == stage1.ModeExecute && (imageSHA256 == "" || imageSHA256 != image.SHA256) {
		return nil, nil, 0, errors.New(tr(en,
			"Bitte das ausgewählte Initramfs erneut prüfen und bestätigen.",
			"Please verify and confirm the current initramfs selection again."))
	}
	if st.busy || (st.stage1Relay != nil && !st.stage1Relay.Snapshot().Done) {
		return nil, nil, 0, errors.New("another operation is in progress")
	}
	if mode == stage1.ModeExecute {
		if sysupgradeSHA256 == "" || sysupgradeSHA256 != st.sysupgrade.SHA256 {
			return nil, nil, 0, errors.New(tr(en, "Bitte das dauerhafte OpenWrt-Image erneut bestätigen.", "Confirm the current permanent OpenWrt image again."))
		}
		if err := images.CheckSelectedSysupgrade(st.sysupgrade); err != nil {
			st.sysupgrade = nil
			st.stage1Preflight = nil
			st.stage2Inspect = nil
			revoked = true
			return nil, nil, 0, errors.Join(err, st.savePersistedLocked())
		}
	}
	st.stage1Attempt++
	st.stage1Preflight = nil
	st.stage1Execute = nil
	st.stage1RebootPending = false
	st.stage2Inspect = nil
	st.postInstall = nil
	if err := st.savePersistedLocked(); err != nil {
		return nil, nil, 0, fmt.Errorf("cannot save Stage 1 state: %w", err)
	}
	// Only the automatic execution path has a separate read-only probe.
	ctx, err := st.startTaskLocked("Stage 1 "+mode+" via "+via, mode == stage1.ModePreflight || via == "chkSvr")
	if err == nil && mode != stage1.ModePreflight {
		st.markRouterTaskLocked(RouterTaskStage1Flash)
	}
	return image, ctx, st.stage1Attempt, err
}

func (s *Server) checkStage1GateLocked(en bool, mode, selected string, confirmed bool) (*fit.InitramfsReport, error) {
	gates := s.State.computeGatesLocked()
	if gates.CriticalRollbackHold {
		return nil, errors.New(tr(en,
			"Kritischer Stage-1-Zustand. Router nicht neu starten. Zuerst das letzte Ergebnis und den UBI-Zustand prüfen.",
			"Critical Stage 1 hold. Do not reboot. Check the last result and UBI state first.",
		))
	}
	if s.State.initramfs == nil {
		return nil, errors.New(tr(en,
			"Kein verifiziertes OpenWrt-initramfs in Schritt 1 vorhanden.",
			"No verified OpenWrt initramfs image from Step 1.",
		))
	}
	if selected != "" && selected != s.State.initramfs.DeviceID {
		return nil, fmt.Errorf("initramfs is for %s, selected device is %s", s.State.initramfs.DeviceID, selected)
	}
	if err := s.State.stockModelErrorLocked(); err != nil {
		return nil, err
	}
	if !gates.BackupReady {
		return nil, errors.New(tr(en,
			"Verifiziertes 20-Partitionen-Vollbackup samt Offline-Audit aus Schritt 2 erforderlich.",
			"Verified 20-partition full backup with offline audit from Step 2 required.",
		))
	}
	if mode == stage1.ModePreflight {
		return s.State.initramfs, nil
	}
	if mode != stage1.ModeExecute {
		return nil, fmt.Errorf("%s %q", tr(en, "ungültiger Stage-1-Modus", "invalid Stage 1 mode"), mode)
	}
	if !gates.ImagesReady {
		return nil, errors.New(tr(en,
			"Beide OpenWrt-Images müssen vor Stage 1 bereit und geprüft sein.",
			"Both OpenWrt images must be verified before Stage 1.",
		))
	}
	if !gates.Stage1ExecuteReady {
		return nil, errors.New(tr(en,
			"Der Lese-Preflight muss für genau dieses initramfs-Image zuerst bestehen.",
			"The read-only safety check must pass for this exact initramfs image first.",
		))
	}
	if !confirmed {
		return nil, errors.New(tr(en,
			"Bitte kurz bestätigen, um Stage 1 auszuführen.",
			"Please check the confirmation box before running Stage 1.",
		))
	}
	return s.State.initramfs, nil
}

func (s *Server) recordStage1Result(res *stage1.Result) {
	s.recordStage1Attempt(res, 0)
}

func (s *Server) recordStage1Attempt(res *stage1.Result, attempt uint64) {
	s.State.mu.Lock()
	if attempt != 0 && s.State.stage1Attempt != attempt {
		s.State.mu.Unlock()
		return
	}
	if res.Mode == stage1.ModePreflight {
		s.State.stage1Preflight = res
	} else {
		s.State.stage1Preflight = nil
		s.State.stage1Execute = res
		s.State.stage1RebootPending = res.Status == stage1.StatusStage1VerifiedOK && !res.DoNotReboot
		if s.State.stage1RebootPending {
			// A new verified Stage 1 supersedes an earlier installation. A
			// diagnostic preflight alone must not erase a pending Stage 2.
			s.State.stage2Result = nil
		}
	}
	s.State.savePersistedLocked()
	s.State.mu.Unlock()
	s.State.broadcastState()
}

type stage1AutoReq struct {
	SysupgradeSHA256 string `json:"sysupgrade_sha256"`
	ImageSHA256      string `json:"image_sha256"`
	DeviceID         string `json:"device_id"`
	stockConnReq
	Mode          string `json:"mode"`
	Confirm       bool   `json:"confirm"`
	ConfirmNoUART bool   `json:"confirm_no_uart"`
}

func (s *Server) handleStage1AutoRun(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req stage1AutoReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Mode == "" {
		req.Mode = stage1.ModePreflight
	}
	image, ctx, _, err := s.beginStage1(en, req.Mode, req.DeviceID, req.ImageSHA256, req.SysupgradeSHA256, req.Confirm || req.ConfirmNoUART, "chkSvr")
	if err != nil {
		writeJSONError(w, http.StatusPreconditionFailed, err.Error())
		return
	}
	s.State.broadcastState()
	cfg := req.toConfig()
	client := s.StockFactory(cfg)
	go func() {
		rep, pErr := s.checkRouter(ctx, client)
		if pErr != nil {
			s.State.Log("error", "stockroot", tr(en, "Router-Prüfung fehlgeschlagen: ", "Router check failed: ")+pErr.Error())
			s.State.finishTask(pErr)
			return
		}
		s.recordStockRoot(rep)
		if err := device.CheckStockModel(image.DeviceID, rep.DeviceID, rep.Firmware); err != nil {
			s.State.finishTask(err)
			return
		}
		if !rep.VerifiedFirmware {
			s.State.Log("warn", "stockroot", fmt.Sprintf(tr(en,
				"Ungetestete Firmware %q; exakte MTD-, UBI- und Stock-FIT-Prüfungen bleiben aktiv.",
				"Untested firmware %q; exact MTD, UBI, and stock FIT checks remain enforced.",
			), rep.Firmware))
		}
		if req.Mode == stage1.ModeExecute {
			if err := s.State.protectWrite(ctx); err != nil {
				s.State.finishTask(err)
				return
			}
		}
		res, runErr := stage1.RunRelay(ctx, client, cfg.LocalIP, cfg.RouterIP, req.Mode, image.Path, image.MD5,
			func(line string) {
				lvl := "info"
				switch {
				case strings.Contains(line, "PREFLIGHT_OK") || strings.Contains(line, "STAGE1_VERIFIED_OK"):
					lvl = "ok"
				case strings.Contains(line, "CRITICAL") || strings.Contains(line, "FAIL:"):
					lvl = "error"
				case strings.Contains(line, "ROLLBACK") || strings.Contains(line, "WARN:"):
					lvl = "warn"
				}
				s.State.Log(lvl, "stage1", line)
			},
		)
		if runErr != nil {
			s.State.Log("error", "stage1", tr(en, "Automatische Stage-1-Ausführung fehlgeschlagen: ", "Automatic Stage 1 run failed: ")+runErr.Error())
			s.State.finishTask(runErr)
			return
		}
		s.recordStage1Result(res)
		for _, warn := range res.Warnings {
			s.State.Log("warn", "stage1", tr(en, "WARNUNG: ", "WARNING: ")+warn)
		}
		if res.Status == stage1.StatusPreflightOK || res.Status == stage1.StatusStage1VerifiedOK {
			lvl := "ok"
			if len(res.Warnings) > 0 {
				lvl = "warn"
			}
			s.State.Log(lvl, "stage1", res.Summary)
			s.State.finishTask(nil)
		} else {
			s.State.Log("error", "stage1", res.Summary)
			if res.Mode == stage1.ModePreflight && ctx.Err() == nil {
				s.collectAndRecordSupportReport(ctx, client, rep, en, "stage1-preflight", res.Summary)
			}
			s.State.finishTask(errors.New(res.Summary))
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

type stage1AutoRebootReq struct {
	stockConnReq
	ConfirmReboot bool `json:"confirm_reboot"`
}

// Reserve the task while checking the result, so a new attempt cannot
// invalidate a reboot approval between the check and the request.
func (s *Server) beginStage1Reboot(w http.ResponseWriter, en bool) *fit.InitramfsReport {
	st := s.State
	st.mu.Lock()
	g := st.computeGatesLocked()
	if !g.Stage1RebootReady {
		st.mu.Unlock()
		writeJSONError(w, http.StatusPreconditionFailed, tr(en, "Keine offene Neustartfreigabe für Stage 1.", "No pending Stage 1 reboot approval."))
		return nil
	}
	image := st.initramfs
	_, err := st.startTaskLocked(tr(en, "Neustart nach Stage 1", "Reboot after Stage 1"), false)
	if err == nil {
		st.markRouterTaskLocked(RouterTaskStage1Reboot)
	}
	st.mu.Unlock()
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return nil
	}
	st.broadcastState()
	return image
}

// Save consumption before dispatch. A lost response must not authorize
// another reboot, including when a different transport is selected.
func (s *Server) consumeStage1Reboot(w http.ResponseWriter) bool {
	st := s.State
	st.mu.Lock()
	st.stage1RebootPending = false
	err := st.savePersistedLocked()
	if err != nil {
		st.stage1RebootPending = true // no command was dispatched
	}
	st.mu.Unlock()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return false
	}
	return true
}

func (s *Server) handleStage1AutoReboot(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req stage1AutoRebootReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !req.ConfirmReboot {
		writeJSONError(w, http.StatusPreconditionFailed, tr(en, "explizite Reboot-Bestätigung erforderlich", "explicit reboot confirmation required"))
		return
	}
	image := s.beginStage1Reboot(w, en)
	if image == nil {
		return
	}
	defer s.State.finishTask(nil)
	client := s.StockFactory(req.toConfig())
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	rep, err := client.Probe(ctx)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.recordStockRoot(rep)
	if err := device.CheckStockModel(image.DeviceID, rep.DeviceID, rep.Firmware); err != nil {
		writeJSONError(w, http.StatusPreconditionFailed, err.Error())
		return
	}
	if !s.consumeStage1Reboot(w) {
		return
	}
	if err := stage1.TriggerReboot(ctx, client); err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.State.Log("warn", "stage1", tr(en,
		"Neustart über chkSvr ausgelöst. Bitte einige Minuten warten und das Ethernet-Kabel am LAN-Port anschließen.",
		"Reboot triggered through chkSvr. Allow several minutes and connect Ethernet to the LAN port.",
	))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleStage1RelayStart(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req stage1StartReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Mode == "" {
		req.Mode = stage1.ModePreflight
	}
	image, _, attempt, err := s.beginStage1(en, req.Mode, req.DeviceID, req.ImageSHA256, req.SysupgradeSHA256, req.Confirm || req.ConfirmNoUART, "relay")
	if err != nil {
		writeJSONError(w, http.StatusPreconditionFailed, err.Error())
		return
	}
	routerIP := strings.TrimSpace(req.RouterIP)
	if routerIP == "" {
		routerIP = "192.168.0.1"
	}

	s.State.mu.Lock()
	old := s.State.stage1Relay
	s.State.stage1Relay = nil
	s.State.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}

	sess, err := stage1.StartRelaySession(strings.TrimSpace(req.LocalIP), routerIP, req.Mode, image.Path, image.MD5,
		func(line string) {
			lvl := "info"
			switch {
			case strings.Contains(line, "PREFLIGHT_OK") || strings.Contains(line, "STAGE1_VERIFIED_OK"):
				lvl = "ok"
			case strings.Contains(line, "CRITICAL") || strings.Contains(line, "FAIL:"):
				lvl = "error"
			case strings.Contains(line, "ROLLBACK") || strings.Contains(line, "WARN:"):
				lvl = "warn"
			}
			s.State.Log(lvl, "stage1", line)
			s.State.broadcastState()
		},
		func(res *stage1.Result) {
			s.recordStage1Attempt(res, attempt)
		},
	)
	if err != nil {
		s.State.finishTask(err)
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	s.State.mu.Lock()
	s.State.stage1Relay = sess
	s.State.mu.Unlock()
	s.State.finishTask(nil)
	s.State.Log("info", "stage1", fmt.Sprintf(tr(en,
		"Stage-1-Relay (--%s) gestartet. Befehl auf der Stock-Root-Shell ausführen: %s",
		"Stage 1 relay (--%s) started. Run this command in the stock root shell: %s"),
		req.Mode, sess.ShellCmd))
	s.State.broadcastState()
	writeJSON(w, http.StatusOK, sess.Snapshot())
}

func (s *Server) handleStage1RelayStop(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	s.State.mu.Lock()
	old := s.State.stage1Relay
	if old != nil {
		snap := old.Snapshot()
		if snap.Mode == stage1.ModeExecute && snap.Started && !snap.Done {
			s.State.mu.Unlock()
			writeJSONError(w, http.StatusConflict, tr(en, "Stage 1 läuft noch. Auf die Rückmeldung warten.", "Stage 1 is active. Wait for the result."))
			return
		}
		if !snap.Done {
			s.State.stage1Attempt++
		}
	}
	s.State.stage1Relay = nil
	s.State.mu.Unlock()
	if old != nil {
		_ = old.Close()
		s.State.Log("info", "stage1", tr(en, "Stage-1-Relay beendet.", "Stage 1 relay stopped."))
	}
	s.State.broadcastState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type stage1SSHReq struct {
	SysupgradeSHA256 string `json:"sysupgrade_sha256"`
	ImageSHA256      string `json:"image_sha256"`
	DeviceID         string `json:"device_id"`
	sshConnReq
	Mode          string `json:"mode"`
	Confirm       bool   `json:"confirm"`
	ConfirmNoUART bool   `json:"confirm_no_uart"`
}

func (s *Server) handleStage1SSHRun(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req stage1SSHReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Mode == "" {
		req.Mode = stage1.ModePreflight
	}
	image, ctx, _, err := s.beginStage1(en, req.Mode, req.DeviceID, req.ImageSHA256, req.SysupgradeSHA256, req.Confirm || req.ConfirmNoUART, "SSH")
	if err != nil {
		writeJSONError(w, http.StatusPreconditionFailed, err.Error())
		return
	}
	s.State.broadcastState()

	exec := s.SSHFactory(req.toConfig("192.168.0.1"))
	go func() {
		res, runErr := stage1.RunSSH(ctx, exec, req.Mode, image.Path, image.MD5,
			func(sent, total int64) {
				s.State.updateProgress(sent, total, tr(en, "Übertrage initramfs.itb nach /tmp/...", "Uploading initramfs.itb to /tmp/..."))
			},
			func(line string) { s.State.Log("info", "stage1", line) },
		)
		if runErr != nil {
			s.State.Log("error", "stage1", tr(en, "Stage-1 SSH-Ausführung fehlgeschlagen: ", "Stage 1 SSH execution failed: ")+runErr.Error())
			s.State.finishTask(runErr)
			return
		}
		s.recordStage1Result(res)
		for _, warn := range res.Warnings {
			s.State.Log("warn", "stage1", tr(en, "WARNUNG: ", "WARNING: ")+warn)
		}
		if res.Status == stage1.StatusPreflightOK || res.Status == stage1.StatusStage1VerifiedOK {
			lvl := "ok"
			if len(res.Warnings) > 0 {
				lvl = "warn"
			}
			s.State.Log(lvl, "stage1", res.Summary)
			s.State.finishTask(nil)
		} else {
			s.State.Log("error", "stage1", res.Summary)
			if res.Mode == stage1.ModePreflight && ctx.Err() == nil {
				s.collectAndRecordSupportReport(ctx, exec, nil, en, "stage1-preflight", res.Summary)
			}
			s.State.finishTask(errors.New(res.Summary))
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

type stage1RebootReq struct {
	sshConnReq
	ConfirmReboot bool `json:"confirm_reboot"`
}

func (s *Server) handleStage1SSHReboot(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req stage1RebootReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !req.ConfirmReboot {
		writeJSONError(w, http.StatusPreconditionFailed, tr(en, "explizite Reboot-Bestätigung erforderlich", "explicit reboot confirmation required"))
		return
	}
	if s.beginStage1Reboot(w, en) == nil {
		return
	}
	defer s.State.finishTask(nil)
	exec := s.SSHFactory(req.toConfig("192.168.0.1"))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if !s.consumeStage1Reboot(w) {
		return
	}
	if err := stage1.TriggerReboot(ctx, exec); err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.State.Log("warn", "stage1", tr(en,
		"Manueller Neustart per sync && reboot ausgelöst. Bitte einige Minuten warten und das Ethernet-Kabel am LAN-Port anschließen.",
		"Manual reboot triggered via sync && reboot. Allow several minutes and connect Ethernet to the LAN port.",
	))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type ackCriticalReq struct {
	Confirm     bool   `json:"confirm"`
	ConfirmText string `json:"confirm_text"`
}

func (s *Server) handleStage1AckCriticalReset(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req ackCriticalReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !req.Confirm && strings.ToUpper(strings.TrimSpace(req.ConfirmText)) != "RECOVERED" {
		snap := s.State.Snapshot()
		if snap.Stage1Execute != nil && snap.Stage1Execute.Status == stage1.StatusCriticalRollbackFailed {
			writeJSONError(w, http.StatusBadRequest, tr(en,
				"Bitte zuerst bestätigen, dass der Stock-Kernel manuell wiederhergestellt wurde.",
				"Please confirm that you manually restored and verified the stock kernel first.",
			))
		} else {
			writeJSONError(w, http.StatusBadRequest, tr(en,
				"Bitte zuerst bestätigen, dass der kritische UBI-Zustand geprüft und behoben wurde.",
				"Please confirm that the critical UBI state was inspected and resolved first.",
			))
		}
		return
	}
	s.State.mu.Lock()
	if s.State.busy || (s.State.stage1Relay != nil && !s.State.stage1Relay.Snapshot().Done) {
		s.State.mu.Unlock()
		writeJSONError(w, http.StatusConflict, "Stage 1 is active")
		return
	}
	s.State.stage1Execute = nil
	s.State.stage1RebootPending = false
	s.State.stage1Preflight = nil
	s.State.savePersistedLocked()
	s.State.mu.Unlock()
	s.State.Log("warn", "stage1", tr(en,
		"Kritische Stage-1-Sperre aufgehoben. Preflight muss vor einem neuen Versuch erneut laufen.",
		"Critical Stage 1 hold cleared. The preflight check must be re-run before another attempt.",
	))
	s.State.broadcastState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Step 4: Stage-2 Handlers ---

func (s *Server) handleStage2Inspect(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req sshConnReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, err := s.State.startTask(tr(en, "Prüfe OpenWrt initramfs", "Inspecting OpenWrt initramfs"), true)
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	s.State.mu.Lock()
	s.State.stage2Inspect = nil
	s.State.mu.Unlock()
	s.State.broadcastState()

	cfg := req.toConfig("192.168.1.1")
	exec := s.SSHFactory(cfg)
	go func() {
		rep, iErr := stage2.InspectInitramfs(ctx, exec, func(msg string) {
			s.State.Log("info", "stage2", msg)
		})
		if iErr != nil {
			hint := fmt.Sprintf(tr(en,
				"SSH-Verbindung zu %s:%d fehlgeschlagen: %v. Tipp: einige Minuten nach dem Neustart warten und prüfen, ob das Ethernet-Kabel am LAN-Port statt am WAN-Port steckt.",
				"SSH connection to %s:%d failed: %v. Allow several minutes after reboot and make sure the Ethernet cable is plugged into the LAN port.",
			), cfg.Host, cfg.Port, iErr)
			s.State.Log("error", "stage2", hint)
			s.State.finishTask(errors.New(hint))
			return
		}
		s.State.mu.Lock()
		s.State.stage2Inspect = rep
		if rep.MTDValid && (rep.IsInitramfs || rep.HasOverlay) {
			// Manual reboots do not pass through the reboot endpoint.
			s.State.stage1RebootPending = false
			s.State.stage1Preflight = nil
		}
		s.State.mu.Unlock()
		if rep.ReadyForStage2 {
			for _, warn := range rep.Warnings {
				s.State.Log("warn", "stage2", tr(en, "WARNUNG: ", "WARNING: ")+warn)
			}
			lvl := "ok"
			if len(rep.Warnings) > 0 {
				lvl = "warn"
			}
			s.State.Log(lvl, "stage2", fmt.Sprintf("OpenWrt %s initramfs ready for Stage 2 (device=%s, ubi0=mtd%d, bad_pebs=%d, radios=%v, modem=%v).", rep.OpenWrtRelease, rep.DeviceID, rep.RootfsMTD, rep.BadPEBs, rep.Radios, rep.HasModemWDM))
			s.State.finishTask(nil)
		} else {
			msg := strings.Join(rep.Errors, "; ")
			if msg == "" {
				msg = tr(en, "Router ist nicht im initramfs-Zustand bereit für Stage 2", "Router is not in initramfs state ready for Stage 2")
			}
			s.State.Log("warn", "stage2", msg)
			s.State.finishTask(nil)
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

type stage2FlashReq struct {
	ImageSHA256 string `json:"image_sha256"`
	DeviceID    string `json:"device_id"`
	sshConnReq
	Confirm            bool `json:"confirm"`
	ConfirmNoPowerLoss bool `json:"confirm_no_power_loss"`
}

func (s *Server) handleStage2Flash(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req stage2FlashReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	s.State.mu.Lock()
	gates := s.State.computeGatesLocked()
	image := s.State.sysupgrade
	inspection := s.State.stage2Inspect
	s.State.mu.Unlock()

	if gates.CriticalRollbackHold {
		writeJSONError(w, http.StatusPreconditionFailed, tr(en, "Kritische Stage-1-Rollback-Sperre ist aktiv.", "Critical Stage 1 rollback hold is active."))
		return
	}
	if image == nil {
		writeJSONError(w, http.StatusPreconditionFailed, tr(en, "Kein verifiziertes squashfs-sysupgrade.bin aus Schritt 1 vorhanden.", "No verified squashfs-sysupgrade.bin from Step 1."))
		return
	}
	if req.DeviceID != "" && req.DeviceID != image.DeviceID {
		writeJSONError(w, http.StatusPreconditionFailed, fmt.Sprintf("sysupgrade is for %s, selected device is %s", image.DeviceID, req.DeviceID))
		return
	}
	if !gates.Stage2FlashReady {
		writeJSONError(w, http.StatusPreconditionFailed, tr(en, "Die Hardwareprüfung im initramfs aus Schritt 4 muss zuerst bestehen.", "The initramfs hardware inspection in Step 4 must pass first."))
		return
	}
	if req.ImageSHA256 == "" || req.ImageSHA256 != image.SHA256 {
		writeJSONError(w, http.StatusPreconditionFailed, tr(en, "Die Image-Auswahl hat sich geändert. Bitte erneut prüfen.", "The image selection changed. Verify the current selection again."))
		return
	}
	if !req.Confirm && !req.ConfirmNoPowerLoss {
		writeJSONError(w, http.StatusPreconditionFailed, tr(en, "Bitte kurz bestätigen, um Stage 2 zu flashen.", "Please check the confirmation box before installing OpenWrt."))
		return
	}

	// Non-cancellable once started so user cannot accidentally interrupt mid-NAND flash!
	s.State.mu.Lock()
	if image != s.State.sysupgrade || inspection != s.State.stage2Inspect || !s.State.computeGatesLocked().Stage2FlashReady {
		s.State.mu.Unlock()
		writeJSONError(w, http.StatusPreconditionFailed, "Inspect the selected image and router again")
		return
	}
	ctx, err := s.State.startTaskLocked(tr(en, "Stage 2 permanenter Flash", "Stage 2 permanent install"), false)
	if err == nil {
		s.State.markRouterTaskLocked(RouterTaskStage2Flash)
		s.State.stage2Inspect = nil
		s.State.stage2Result = nil
		s.State.postInstall = nil
		if saveErr := s.State.savePersistedLocked(); saveErr != nil {
			s.State.mu.Unlock()
			s.State.finishTask(saveErr)
			writeJSONError(w, http.StatusInternalServerError, saveErr.Error())
			return
		}
	}
	s.State.mu.Unlock()
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	s.State.broadcastState()

	exec := s.SSHFactory(req.toConfig("192.168.1.1"))
	go func() {
		res, fErr := stage2.ExecuteWithCheckpoints(ctx, exec, image,
			func(sent, total int64) {
				s.State.updateProgress(sent, total, tr(en, "Übertrage sysupgrade.bin nach /tmp/...", "Uploading sysupgrade.bin to /tmp/..."))
			},
			func(msg string) { s.State.Log("info", "stage2", msg) },
			s.State.saveStage2Checkpoint,
		)
		// A failed preflight can return nil. Clear any earlier install status.
		s.State.mu.Lock()
		s.State.stage2Result = res
		s.State.mu.Unlock()
		if fErr != nil {
			if res != nil && (res.FlashUnconfirmed || res.CleanupUnconfirmed) {
				s.State.Log("warn", "stage2", tr(en, "Status unbestätigt. Strom angeschlossen lassen. ", "Status unconfirmed. Keep power connected. ")+fErr.Error())
			} else {
				s.State.Log("error", "stage2", tr(en, "Stage-2 Flash fehlgeschlagen: ", "Stage 2 install failed: ")+fErr.Error())
			}
			s.State.finishTask(fErr)
			return
		}
		s.State.Log("ok", "stage2", res.Message)
		s.State.finishTask(nil)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

type waitRebootReq struct {
	sshConnReq
	InitialDelayS  int `json:"initial_delay_s"`
	TimeoutSeconds int `json:"timeout_s"`
}

func (s *Server) handleStage2WaitReboot(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req waitRebootReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg := req.toConfig("192.168.1.1")
	host, port := cfg.Host, cfg.Port
	timeout := req.TimeoutSeconds
	if timeout <= 0 || timeout > 300 {
		timeout = 180
	}
	initDelay := req.InitialDelayS
	if initDelay < 0 || initDelay > 90 {
		initDelay = 30
	}

	ctx, err := s.State.startTask(fmt.Sprintf(tr(en, "Warte auf Router-Neustart unter %s:%d", "Waiting for router reboot at %s:%d"), host, port), true)
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	s.State.broadcastState()

	go func() {
		wCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
		defer cancel()

		if initDelay > 0 {
			s.State.Log("info", "stage2", fmt.Sprintf(tr(en, "Warte %ds auf Abschluss des NAND-Flash-Vorgangs (STROM NICHT TRENNEN)...", "Waiting %ds for NAND flash to finish (DO NOT UNPLUG POWER)..."), initDelay))
			for i := 0; i < initDelay; i++ {
				s.State.updateProgress(int64(i+1), int64(initDelay), fmt.Sprintf(tr(en, "Warte auf Neustart (%d/%ds)...", "Waiting for reboot (%d/%ds)..."), i+1, initDelay))
				select {
				case <-wCtx.Done():
					s.State.finishTask(wCtx.Err())
					return
				case <-time.After(1 * time.Second):
				}
			}
		}

		s.State.Log("info", "stage2", fmt.Sprintf(tr(en, "Prüfe Erreichbarkeit von %s:%d ...", "Checking reachability of %s:%d ..."), host, port))
		if err := stage2.WaitForPermanentOpenWrt(wCtx, s.SSHFactory(cfg), 3*time.Second); err != nil {
			s.State.Log("warn", "stage2", fmt.Sprintf(tr(en, "Permanentes OpenWrt unter %s:%d noch nicht bestätigt (%v). Strom angeschlossen lassen und SSH-Verbindung prüfen.", "Permanent OpenWrt at %s:%d not confirmed yet (%v). Keep power connected and check SSH connectivity."), host, port, err))
			s.State.finishTask(err)
			return
		}
		s.State.Log("ok", "stage2", fmt.Sprintf(tr(en, "%s:%d ist wieder erreichbar. Jetzt Schritt 5 ausführen.", "%s:%d is reachable again. Continue with Step 5."), host, port))
		s.State.finishTask(nil)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

// --- Step 5: Post-Install Handlers ---

func (s *Server) handlePostInstallVerify(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req sshConnReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, err := s.State.startTask(tr(en, "Post-Install-Prüfung auf OpenWrt", "Post-install verification on OpenWrt"), true)
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	s.State.mu.Lock()
	expected := s.State.stage2Result
	s.State.postInstall = nil
	s.State.savePersistedLocked()
	s.State.mu.Unlock()
	s.State.broadcastState()

	exec := s.SSHFactory(req.toConfig("192.168.1.1"))
	retryDelay := s.postInstallRetryDelay
	if retryDelay <= 0 {
		retryDelay = 5 * time.Second
	}
	go func() {
		var (
			rep  *stage2.PostInstallReport
			vErr error
		)
		const settlingRetries = 4
		maxRetries := settlingRetries
		if expected != nil && (expected.FlashInitiated || expected.FlashUnconfirmed) {
			// Step 5 can be opened directly, skipping the reboot wait. Bound
			// the entire retry window even when SSH itself times out slowly.
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, 3*time.Minute)
			defer cancel()
			maxRetries = 36
		}
		for attempt := 0; attempt <= maxRetries; attempt++ {
			rep, vErr = stage2.VerifyPostInstall(ctx, exec, func(msg string) {
				s.State.Log("info", "postinstall", msg)
			})
			if vErr == nil {
				rep.CheckInstallation(expected)
				// Once the permanent root is up, retain the shorter setup
				// window and show pending defaults instead of a boot timeout.
				if rep.IsPermanent {
					maxRetries = min(maxRetries, attempt+settlingRetries)
				}
				if (!rep.FirstBootPending && rep.IsPermanent) || attempt == maxRetries {
					break
				}
			} else if attempt == maxRetries || ctx.Err() != nil || expected == nil {
				s.State.Log("error", "postinstall", tr(en, "Post-Install-Prüfung fehlgeschlagen: ", "Post-install verification failed: ")+vErr.Error())
				s.State.finishTask(vErr)
				return
			}
			s.State.Log("info", "postinstall", tr(en,
				"Erststart noch nicht bestätigt. Nächste Prüfung in 5 Sekunden.",
				"First boot not confirmed yet. Checking again in 5 seconds.",
			))
			select {
			case <-ctx.Done():
				s.State.finishTask(ctx.Err())
				return
			case <-time.After(retryDelay):
			}
		}
		s.State.mu.Lock()
		s.State.postInstall = rep
		if rep.MTDValid && rep.OpenWrtRelease != "" {
			s.State.stage1RebootPending = false
			s.State.stage1Preflight = nil
		}
		if rep.IsPermanent {
			s.State.stage2Inspect = nil
		}
		if payload, pErr := report.NewSuccess(rep, s.State.stage2Result, s.State.stockFirmware, s.State.stockFirmwareVerified, AppVersion); pErr == nil {
			if url := s.State.successSent[successKey(payload)]; url != "" {
				s.State.successReport = &SuccessReport{IssueURL: url}
			}
		}
		s.State.mu.Unlock()
		if rep.AllHealthy {
			for _, warn := range rep.Warnings {
				s.State.Log("warn", "postinstall", tr(en, "WARNUNG: ", "WARNING: ")+warn)
			}
			s.State.Log("ok", "postinstall", fmt.Sprintf(tr(en,
				"Permanentes OpenWrt %s und UBI geprüft (kernel+rootfs+rootfs_data, %d Bad PEBs), Overlay=%s, Radios=%d, X24=%v",
				"Permanent OpenWrt %s and UBI verified (kernel+rootfs+rootfs_data, %d bad PEBs), overlay=%s, radios=%d, X24=%v",
			), rep.OpenWrtRelease, rep.BadPEBs, rep.OverlaySummary, len(rep.Radios), rep.HasModemWDM))
		} else {
			s.State.Log("warn", "postinstall", tr(en, "Post-Install-Prüfung meldet Hinweise: ", "Post-install verification warnings: ")+strings.Join(append(rep.Errors, rep.Warnings...), "; "))
		}
		s.State.finishTask(nil)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

func (s *Server) handleInstallIRQTuning(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req sshConnReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, err := s.State.startTask(tr(en, "Aktiviere 4-Kern-Performance-Fix", "Enabling 4-core speed fix"), true)
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	s.State.mu.Lock()
	expected := s.State.stage2Result
	s.State.mu.Unlock()
	s.State.broadcastState()

	exec := s.SSHFactory(req.toConfig("192.168.1.1"))
	go func() {
		if iErr := stage2.InstallIRQTuning(ctx, exec, expected, func(msg string) { s.State.Log("info", "postinstall", msg) }); iErr != nil {
			s.State.Log("error", "postinstall", tr(en, "4-Kern-Fix fehlgeschlagen: ", "4-core fix failed: ")+iErr.Error())
			s.State.finishTask(iErr)
			return
		}
		s.State.Log("ok", "postinstall", tr(en, "IRQ/RPS-Tuning & Software Flow Offloading erfolgreich aktiviert.", "IRQ/RPS tuning and Software Flow Offloading enabled."))
		s.State.finishTask(nil)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

func (s *Server) handleInstallWatchcatHelper(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req sshConnReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, err := s.State.startTask(tr(en, "Installiere LTE-Reconnect-Helfer", "Installing LTE reconnect helper"), true)
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	s.State.mu.Lock()
	expected := s.State.stage2Result
	s.State.mu.Unlock()
	s.State.broadcastState()

	exec := s.SSHFactory(req.toConfig("192.168.1.1"))
	go func() {
		if iErr := stage2.InstallWatchcatLTEReconnect(ctx, exec, expected, func(msg string) { s.State.Log("info", "postinstall", msg) }); iErr != nil {
			s.State.Log("error", "postinstall", tr(en, "Watchcat-Helfer fehlgeschlagen: ", "Watchcat helper failed: ")+iErr.Error())
			s.State.finishTask(iErr)
			return
		}
		s.State.Log("ok", "postinstall", tr(en, "/usr/sbin/lte-reconnect.sh installiert und in /etc/sysupgrade.conf eingetragen.", "/usr/sbin/lte-reconnect.sh installed and persisted in /etc/sysupgrade.conf."))
		s.State.finishTask(nil)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}
