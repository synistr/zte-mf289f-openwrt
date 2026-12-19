package webui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/backup"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/device"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/fit"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/report"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stage1"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stage2"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stockroot"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/support"
)

const (
	AppVersion  = "1.2.3"
	maxLogLines = 2000
)

// LogEntry is one structured live-log line streamed over SSE and written to flasher.log.
type LogEntry struct {
	ID      int64  `json:"id"`
	Time    string `json:"time"`
	Level   string `json:"level"` // info | ok | warn | error
	Step    string `json:"step"`
	Message string `json:"message"`
}

// TaskProgress reports byte/item progress for an active background operation.
type TaskProgress struct {
	Current int64  `json:"current"`
	Total   int64  `json:"total"`
	Label   string `json:"label,omitempty"`
}

// Gates summarizes backend-enforced safety prerequisites for each migration stage.
type Gates struct {
	StockRootReady       bool `json:"stock_root_ready"`
	ImagesReady          bool `json:"images_ready"`
	BackupReady          bool `json:"backup_ready"`
	Stage1PreflightReady bool `json:"stage1_preflight_ready"`
	Stage1ExecuteReady   bool `json:"stage1_execute_ready"`
	Stage1Complete       bool `json:"stage1_complete"`
	Stage1RebootReady    bool `json:"stage1_reboot_ready"`
	CriticalRollbackHold bool `json:"critical_rollback_hold"`
	Stage2FlashReady     bool `json:"stage2_flash_ready"`
}

// StateSnapshot is the JSON payload returned by GET /api/state and SSE "state" events.
type StateSnapshot struct {
	Version         string                         `json:"version"`
	WorkspaceDir    string                         `json:"workspace_dir"`
	Busy            bool                           `json:"busy"`
	ActiveTask      string                         `json:"active_task,omitempty"`
	CanCancel       bool                           `json:"can_cancel"`
	RouterTask      string                         `json:"router_task,omitempty"` // set while a task writes to or reboots the router
	Progress        *TaskProgress                  `json:"progress,omitempty"`
	LastError       string                         `json:"last_error,omitempty"`
	StockRoot       *stockroot.ProbeReport         `json:"stock_root,omitempty"`
	RouterLayout    *RouterLayout                  `json:"router_layout,omitempty"`
	RouterAccess    *RouterAccess                  `json:"router_access,omitempty"`
	StockFirmware   string                         `json:"stock_firmware,omitempty"`
	StockFirmwareOK bool                           `json:"stock_firmware_verified,omitempty"`
	SuccessReport   *SuccessReport                 `json:"success_report,omitempty"`
	SuccessPending  bool                           `json:"success_pending,omitempty"`
	SeenReport      *SuccessReport                 `json:"seen_report,omitempty"`
	Initramfs       *fit.InitramfsReport           `json:"initramfs,omitempty"`
	Sysupgrade      *fit.SysupgradeReport          `json:"sysupgrade,omitempty"`
	BackupDir       string                         `json:"backup_dir,omitempty"`
	Backup          *backup.Manifest               `json:"backup,omitempty"`
	BackupProgress  *backup.Progress               `json:"backup_progress,omitempty"`
	BackupRelay     *backup.RelayBackupSnapshot    `json:"backup_relay,omitempty"`
	Stage1Preflight *stage1.Result                 `json:"stage1_preflight,omitempty"`
	Stage1Execute   *stage1.Result                 `json:"stage1_execute,omitempty"`
	Stage1Relay     *stage1.RelaySnapshot          `json:"stage1_relay,omitempty"`
	Stage2Inspect   *stage2.InitramfsInspectReport `json:"stage2_inspect,omitempty"`
	Stage2Result    *stage2.SysupgradeRunResult    `json:"stage2_result,omitempty"`
	PostInstall     *stage2.PostInstallReport      `json:"post_install,omitempty"`
	SupportReport   *support.Report                `json:"support_report,omitempty"`
	Gates           Gates                          `json:"gates"`
}

const workspaceVersion = 1

type persistedState struct {
	// Older workspaces did not record whether the reboot had already been requested.
	Stage1RebootPending bool                        `json:"stage1_reboot_pending,omitempty"`
	Version             int                         `json:"version"`
	InitramfsPath       string                      `json:"initramfs_path,omitempty"`
	InitramfsSHA256     string                      `json:"initramfs_sha256,omitempty"`
	SysupgradeSHA256    string                      `json:"sysupgrade_sha256,omitempty"`
	SysupgradePath      string                      `json:"sysupgrade_path,omitempty"`
	BackupDir           string                      `json:"backup_dir,omitempty"`
	Stage1Preflight     *stage1.Result              `json:"stage1_preflight,omitempty"`
	Stage1Execute       *stage1.Result              `json:"stage1_execute,omitempty"`
	Stage2Result        *stage2.SysupgradeRunResult `json:"stage2_result,omitempty"`
	// The stock firmware string survives the restart into OpenWrt for the success report.
	StockFirmware         string            `json:"stock_firmware,omitempty"`
	StockFirmwareVerified bool              `json:"stock_firmware_verified,omitempty"`
	SeenSent              map[string]string `json:"seen_sent,omitempty"`
	SuccessSent           map[string]string `json:"success_sent,omitempty"`
	PendingSuccess        *report.Success   `json:"pending_success,omitempty"`
}

type sseEvent struct {
	Name string
	Data []byte
}

// AppState manages the wizard state machine, active tasks/relays, workspace persistence, and SSE subscribers.
type AppState struct {
	mu           sync.Mutex
	workspaceDir string
	logFile      *os.File

	busy       bool
	activeTask string
	canCancel  bool
	cancelFn   context.CancelFunc
	progress   *TaskProgress
	lastError  string
	routerTask string

	stockRoot    *stockroot.ProbeReport
	routerLayout *RouterLayout
	routerAccess *RouterAccess // set when the last router check failed
	// Last stock firmware seen by a probe; persisted for the success report.
	stockFirmware         string
	stockFirmwareVerified bool
	successReport         *SuccessReport
	successSent           map[string]string
	pendingSuccess        *report.Success
	successSending        bool
	successRetrying       bool
	successDisarmed       uint64
	retryStopCh           chan struct{}
	// Early report for untested firmware or an unknown layout, and the
	// firmware and verdict it was sent for.
	seenReport     *SuccessReport
	seenFor        string
	seenArmed      string // key of a report to send when the user leaves or ZTE2WRT closes
	seenSending    bool
	seenSent       map[string]string
	done           chan struct{}
	closeOnce      sync.Once
	initramfs      *fit.InitramfsReport
	sysupgrade     *fit.SysupgradeReport
	backupDir      string
	backupManifest *backup.Manifest
	backupProgress *backup.Progress
	backupRelay    *backup.RelayBackupSession

	stage1Preflight     *stage1.Result
	stage1Execute       *stage1.Result
	stage1Relay         *stage1.RelaySession
	stage1Attempt       uint64
	stage1RebootPending bool

	stage2Inspect *stage2.InitramfsInspectReport
	stage2Result  *stage2.SysupgradeRunResult
	postInstall   *stage2.PostInstallReport
	supportReport *support.Report

	nextLogID int64
	logs      []LogEntry

	subMu sync.Mutex
	subs  map[chan sseEvent]struct{}
}

// NewAppState initializes workspace directories, opens flasher.log, and re-verifies any persisted workspace state.
func NewAppState(workspaceDir string) (*AppState, error) {
	absDir, err := filepath.Abs(workspaceDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(absDir, "images"), 0700); err != nil {
		return nil, fmt.Errorf("create workspace images dir: %w", err)
	}
	defaultBackupDir := filepath.Join(absDir, "backup-mtd00-mtd19")
	if err := os.MkdirAll(defaultBackupDir, 0700); err != nil {
		return nil, fmt.Errorf("create workspace backup dir: %w", err)
	}

	logF, _ := os.OpenFile(filepath.Join(absDir, "flasher.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)

	s := &AppState{
		workspaceDir: absDir,
		logFile:      logF,
		backupDir:    defaultBackupDir,
		seenSent:     make(map[string]string),
		successSent:  make(map[string]string),
		done:         make(chan struct{}),
		subs:         make(map[chan sseEvent]struct{}),
	}
	s.loadPersisted()
	s.Log("info", "system", fmt.Sprintf("ZTE2WRT started. Workspace: %s", absDir))
	return s, nil
}

// Close shuts down active relays and closes flasher.log cleanly.
func (s *AppState) Close() {
	s.closeOnce.Do(func() { close(s.done) })
	s.mu.Lock()
	if s.cancelFn != nil {
		s.cancelFn()
	}
	if s.retryStopCh != nil {
		close(s.retryStopCh)
		s.retryStopCh = nil
		s.successRetrying = false
	}
	br := s.backupRelay
	s.backupRelay = nil
	s1r := s.stage1Relay
	s.stage1Relay = nil
	lf := s.logFile
	s.logFile = nil
	s.mu.Unlock()

	if br != nil {
		_ = br.Close()
	}
	if s1r != nil {
		_ = s1r.Close()
	}
	if lf != nil {
		_ = lf.Close()
	}
}

func (s *AppState) loadPersisted() {
	raw, err := os.ReadFile(filepath.Join(s.workspaceDir, "workspace-state.json"))
	if err != nil {
		return
	}
	var p persistedState
	if err := json.Unmarshal(raw, &p); err != nil {
		return
	}
	if p.BackupDir != "" {
		s.backupDir = p.BackupDir
		if m, err := backup.VerifyExistingBackupDir(p.BackupDir); err == nil {
			s.backupManifest = m
		}
	}
	if p.InitramfsPath != "" && p.InitramfsSHA256 != "" {
		if rep, err := fit.VerifyInitramfs(p.InitramfsPath, false); err == nil && p.InitramfsSHA256 == rep.SHA256 {
			s.initramfs = rep
		}
	}
	if p.SysupgradePath != "" {
		if rep, err := fit.VerifySysupgrade(p.SysupgradePath); err == nil && p.SysupgradeSHA256 == rep.SHA256 {
			s.sysupgrade = rep
		}
	}
	// Older workspaces could retain a success from an earlier attempt after
	// the most recent attempt lost its connection. Keep their rollback holds.
	if p.Version == workspaceVersion && p.Stage1Execute == nil && p.Stage1Preflight != nil && s.initramfs != nil && p.Stage1Preflight.ImageMD5 == s.initramfs.MD5 {
		s.stage1Preflight = p.Stage1Preflight
	}
	if p.Stage1Execute != nil && (p.Version == workspaceVersion || p.Stage1Execute.DoNotReboot) {
		s.stage1Execute = p.Stage1Execute
		s.stage1RebootPending = p.Version == workspaceVersion && p.Stage1RebootPending && p.Stage2Result == nil && s.initramfs != nil
	}
	s.stockFirmware, s.stockFirmwareVerified = p.StockFirmware, p.StockFirmwareVerified
	for k, v := range p.SeenSent {
		if k != "" && v != "" {
			s.seenSent[k] = v
		}
	}
	for k, v := range p.SuccessSent {
		if k != "" && v != "" {
			s.successSent[k] = v
		}
	}
	if p.PendingSuccess != nil {
		cp := *p.PendingSuccess
		if s.successSent[successKey(cp)] == "" {
			s.pendingSuccess = &cp
		}
	}
	if p.Stage2Result != nil {
		s.stage2Result = p.Stage2Result
	}
	// A previous health check is not evidence that the router is still ready.
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (s *AppState) syncSeenStateLocked(key string) {
	if url := s.seenSent[key]; url != "" {
		s.seenFor, s.seenReport, s.seenArmed = key, &SuccessReport{IssueURL: url}, ""
		return
	}
	if key != s.seenFor {
		s.seenReport, s.seenFor, s.seenArmed = nil, "", ""
	}
}

// saveStage2Checkpoint takes a value, so the active run cannot mutate an
// already published snapshot when it receives the router's response.
func (s *AppState) saveStage2Checkpoint(pending stage2.SysupgradeRunResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.stage2Result
	s.stage2Result = &pending
	if err := s.savePersistedLocked(); err != nil {
		s.stage2Result = previous
		return err
	}
	return nil
}

// savePersistedLocked writes non-secret workspace metadata atomically; caller must hold s.mu.
func (s *AppState) savePersistedLocked() error {
	p := persistedState{
		Version:               workspaceVersion,
		BackupDir:             s.backupDir,
		Stage1Preflight:       s.stage1Preflight,
		Stage1Execute:         s.stage1Execute,
		Stage1RebootPending:   s.stage1RebootPending,
		Stage2Result:          s.stage2Result,
		StockFirmware:         s.stockFirmware,
		StockFirmwareVerified: s.stockFirmwareVerified,
		SeenSent:              cloneStringMap(s.seenSent),
		SuccessSent:           cloneStringMap(s.successSent),
	}
	if s.pendingSuccess != nil {
		cp := *s.pendingSuccess
		p.PendingSuccess = &cp
	}
	if s.initramfs != nil {
		p.InitramfsPath = s.initramfs.Path
		p.InitramfsSHA256 = s.initramfs.SHA256
	}
	if s.sysupgrade != nil {
		p.SysupgradePath = s.sysupgrade.Path
		p.SysupgradeSHA256 = s.sysupgrade.SHA256
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(s.workspaceDir, "workspace-state.json.tmp")
	if err := os.WriteFile(tmp, append(data, '\n'), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(s.workspaceDir, "workspace-state.json"))
}

func (s *AppState) stockModelErrorLocked() error {
	if s.stockRoot == nil || s.initramfs == nil {
		return nil
	}
	return device.CheckStockModel(s.initramfs.DeviceID, s.stockRoot.DeviceID, s.stockRoot.Firmware)
}

func (s *AppState) computeGatesLocked() Gates {
	g := Gates{}
	g.StockRootReady = s.stockRoot != nil && s.stockRoot.Root
	g.ImagesReady = s.initramfs != nil && s.sysupgrade != nil &&
		s.initramfs.DeviceID == s.sysupgrade.DeviceID
	backupDeviceID := ""
	if s.backupManifest != nil {
		backupDeviceID = s.backupManifest.DeviceID
		if backupDeviceID == "" {
			backupDeviceID = device.MF289F
		}
	}
	backupDeviceMatches := s.backupManifest != nil && s.initramfs != nil && backupDeviceID == s.initramfs.DeviceID
	rootfsAuditOK := s.backupManifest != nil && s.backupManifest.Audit != nil &&
		(s.backupManifest.Audit.RootfsHasUBI ||
			backupDeviceID == device.MF289F && s.backupManifest.Audit.MTD17HasUBI)
	g.BackupReady = s.backupManifest != nil &&
		s.backupManifest.Verified &&
		s.backupManifest.Audit != nil &&
		s.backupManifest.Audit.ARTValid &&
		rootfsAuditOK && backupDeviceMatches
	g.CriticalRollbackHold = s.stage1Execute != nil && s.stage1Execute.DoNotReboot
	relayActive := s.stage1Relay != nil && !s.stage1Relay.Snapshot().Done
	g.Stage1PreflightReady = !relayActive && g.BackupReady && !g.CriticalRollbackHold && s.stockModelErrorLocked() == nil
	preflightDeviceMatches := s.stage1Preflight != nil && s.initramfs != nil &&
		(s.stage1Preflight.DeviceID == s.initramfs.DeviceID || s.stage1Preflight.DeviceID == "" && s.initramfs.DeviceID == device.MF289F)
	g.Stage1ExecuteReady = g.ImagesReady && g.Stage1PreflightReady &&
		s.stage1Preflight != nil &&
		s.stage1Preflight.Status == stage1.StatusPreflightOK &&
		s.stage1Preflight.ImageMD5 == s.initramfs.MD5 &&
		preflightDeviceMatches
	executeDeviceMatches := s.stage1Execute != nil && s.initramfs != nil &&
		(s.stage1Execute.DeviceID == s.initramfs.DeviceID || s.stage1Execute.DeviceID == "" && s.initramfs.DeviceID == device.MF289F)
	g.Stage1Complete = s.stage1Execute != nil &&
		s.stage1Execute.Status == stage1.StatusStage1VerifiedOK &&
		executeDeviceMatches && s.stage1Execute.ImageMD5 == s.initramfs.MD5 && s.stockModelErrorLocked() == nil
	g.Stage1RebootReady = g.Stage1Complete && s.stage1RebootPending && !s.busy && !relayActive && !g.CriticalRollbackHold
	g.Stage2FlashReady = !relayActive && s.sysupgrade != nil &&
		!g.CriticalRollbackHold &&
		s.stage2Inspect != nil &&
		s.stage2Inspect.ReadyForStage2 &&
		s.stage2Inspect.DeviceID == s.sysupgrade.DeviceID
	return g
}

// Snapshot returns a race-free copy of the entire wizard state.
func (s *AppState) Snapshot() StateSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *AppState) snapshotLocked() StateSnapshot {
	snap := StateSnapshot{
		Version:         AppVersion,
		WorkspaceDir:    s.workspaceDir,
		Busy:            s.busy,
		ActiveTask:      s.activeTask,
		CanCancel:       s.canCancel,
		RouterTask:      s.routerTask,
		LastError:       s.lastError,
		StockRoot:       s.stockRoot,
		RouterLayout:    s.routerLayout,
		RouterAccess:    s.routerAccess,
		StockFirmware:   s.stockFirmware,
		StockFirmwareOK: s.stockFirmwareVerified,
		SuccessReport:   s.successReport,
		SuccessPending:  s.pendingSuccess != nil,
		SeenReport:      s.seenReport,
		BackupDir:       s.backupDir,
		Initramfs:       s.initramfs,
		Sysupgrade:      s.sysupgrade,
		Backup:          s.backupManifest,
		Stage1Preflight: s.stage1Preflight,
		Stage1Execute:   s.stage1Execute,
		Stage2Inspect:   s.stage2Inspect,
		Stage2Result:    s.stage2Result,
		PostInstall:     s.postInstall,
		SupportReport:   s.supportReport,
		Gates:           s.computeGatesLocked(),
	}
	if s.progress != nil {
		cp := *s.progress
		snap.Progress = &cp
	}
	if s.backupProgress != nil {
		cp := *s.backupProgress
		snap.BackupProgress = &cp
	}
	if s.backupRelay != nil {
		rs := s.backupRelay.Snapshot()
		snap.BackupRelay = &rs
	}
	if s.stage1Relay != nil {
		rs := s.stage1Relay.Snapshot()
		snap.Stage1Relay = &rs
	}
	return snap
}

// RecentLogs returns a copy of buffered log lines.
func (s *AppState) RecentLogs() []LogEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]LogEntry, len(s.logs))
	copy(out, s.logs)
	return out
}

// Log appends a structured log entry, writes to flasher.log, and broadcasts it to SSE clients.
func (s *AppState) Log(level, step, message string) {
	s.mu.Lock()
	s.nextLogID++
	entry := LogEntry{
		ID:      s.nextLogID,
		Time:    time.Now().Format("15:04:05"),
		Level:   level,
		Step:    step,
		Message: message,
	}
	s.logs = append(s.logs, entry)
	if len(s.logs) > maxLogLines {
		s.logs = append([]LogEntry(nil), s.logs[len(s.logs)-maxLogLines:]...)
	}
	if s.logFile != nil {
		_, _ = fmt.Fprintf(s.logFile, "%s [%s] [%s] %s\n", time.Now().Format(time.RFC3339), level, step, message)
	}
	s.mu.Unlock()

	if data, err := json.Marshal(entry); err == nil {
		s.broadcast(sseEvent{Name: "log", Data: data})
	}
}

func (s *AppState) broadcastState() {
	snap := s.Snapshot()
	if data, err := json.Marshal(snap); err == nil {
		s.broadcast(sseEvent{Name: "state", Data: data})
	}
}

func (s *AppState) broadcast(ev sseEvent) {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	for ch := range s.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (s *AppState) subscribe() chan sseEvent {
	ch := make(chan sseEvent, 128)
	s.subMu.Lock()
	s.subs[ch] = struct{}{}
	s.subMu.Unlock()
	return ch
}

func (s *AppState) unsubscribe(ch chan sseEvent) {
	s.subMu.Lock()
	delete(s.subs, ch)
	s.subMu.Unlock()
}

// startTask acquires the exclusive busy lock for an async task and returns a cancellable context.
func (s *AppState) startTask(name string, canCancel bool) (context.Context, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startTaskLocked(name, canCancel)
}

func (s *AppState) startTaskLocked(name string, canCancel bool) (context.Context, error) {
	if s.busy {
		return nil, fmt.Errorf("another task is already running: %s. Please wait or cancel it first", s.activeTask)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.busy = true
	s.activeTask = name
	s.canCancel = canCancel
	s.cancelFn = cancel
	s.progress = nil
	s.lastError = ""
	s.routerTask = ""
	return ctx, nil
}

// Values for StateSnapshot.RouterTask.
const (
	RouterTaskStage1Flash  = "stage1_flash"
	RouterTaskStage1Reboot = "stage1_reboot"
	RouterTaskStage2Flash  = "stage2_flash"
)

// markRouterTaskLocked tags the running task as one that writes to or reboots
// the router, so the UI can keep the user from interrupting it; caller must hold s.mu.
func (s *AppState) markRouterTaskLocked(kind string) {
	if s.busy {
		s.routerTask = kind
	}
}

func (s *AppState) finishTask(err error) {
	s.mu.Lock()
	if s.cancelFn != nil {
		s.cancelFn()
	}
	s.busy = false
	s.activeTask = ""
	s.canCancel = false
	s.cancelFn = nil
	s.progress = nil
	s.routerTask = ""
	if err != nil {
		s.lastError = err.Error()
	}
	s.savePersistedLocked()
	s.mu.Unlock()
	s.broadcastState()
}

func (s *AppState) updateProgress(cur, total int64, label string) {
	s.mu.Lock()
	s.progress = &TaskProgress{Current: cur, Total: total, Label: label}
	s.mu.Unlock()
	s.broadcastState()
}

// The UI must either accept a cancellation before writing or protect the
// write. Serialize this transition with CancelTask, including cancel().
func (s *AppState) protectWrite(ctx context.Context) error {
	s.mu.Lock()
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return err
	}
	s.canCancel = false
	s.mu.Unlock()
	s.broadcastState()
	return nil
}

// CancelTask cancels the currently running task if cancellable.
func (s *AppState) CancelTask() error {
	s.mu.Lock()
	if !s.busy {
		s.mu.Unlock()
		return nil
	}
	if !s.canCancel {
		task := s.activeTask
		s.mu.Unlock()
		return fmt.Errorf("critical flash operation cannot be canceled: %s", task)
	}
	task := s.activeTask
	if s.cancelFn != nil {
		s.cancelFn()
	}
	s.mu.Unlock()
	s.Log("warn", "system", "Cancellation requested for: "+task)
	return nil
}
