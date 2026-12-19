package webui

import (
	"context"
	"net/http"
	"time"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/report"
)

// SuccessReport is the outcome of sending a success report.
type SuccessReport = report.Result

var defaultSuccessRetryDelays = []time.Duration{
	15 * time.Second,
	30 * time.Second,
	time.Minute,
	2 * time.Minute,
	5 * time.Minute,
}

func successKey(p report.Success) string {
	return p.DeviceID + "|" + p.Firmware + "|" + p.OpenWrtRelease
}

func (s *Server) successPayload() (report.Success, error) {
	s.State.mu.Lock()
	defer s.State.mu.Unlock()
	p, err := report.NewSuccess(s.State.postInstall, s.State.stage2Result, s.State.stockFirmware, s.State.stockFirmwareVerified, AppVersion)
	if err == nil {
		return p, nil
	}
	if s.State.pendingSuccess != nil {
		return *s.State.pendingSuccess, nil
	}
	return report.Success{}, err
}

type successReq struct {
	// Action is "send" (default) or "disarm" (cancel a queued offline retry).
	Action string `json:"action"`
}

// handleSuccessReport sends the anonymous success report once per verified
// install, queueing a retry in workspace state when offline.
func (s *Server) handleSuccessReport(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req successReq
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	switch req.Action {
	case "disarm":
		s.State.mu.Lock()
		s.State.successDisarmed++
		changed := s.State.pendingSuccess != nil
		s.State.pendingSuccess = nil
		s.stopSuccessRetryLocked()
		if changed {
			_ = s.State.savePersistedLocked()
		}
		s.State.mu.Unlock()
		if changed {
			s.State.broadcastState()
		}
		writeJSON(w, http.StatusOK, map[string]bool{"armed": false})
		return
	case "", "send":
	default:
		writeJSONError(w, http.StatusBadRequest, "unknown action")
		return
	}
	if s.ReportURL == "" {
		writeJSONError(w, http.StatusServiceUnavailable, tr(en, "Kein Bericht-Dienst eingerichtet", "No report service configured"))
		return
	}
	payload, err := s.successPayload()
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	rep := s.sendSuccess(context.WithoutCancel(r.Context()), en, payload, true)
	if rep.Error != "" {
		writeJSON(w, http.StatusBadGateway, rep)
		return
	}
	if rep.IssueURL == "" {
		writeJSON(w, http.StatusAccepted, rep)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) sendSuccess(ctx context.Context, en bool, payload report.Success, retryOnOffline bool) *SuccessReport {
	key := successKey(payload)
	s.State.mu.Lock()
	if url := s.State.successSent[key]; url != "" {
		rep := &SuccessReport{IssueURL: url}
		s.State.successReport = rep
		if s.State.pendingSuccess != nil && successKey(*s.State.pendingSuccess) == key {
			s.State.pendingSuccess = nil
			s.stopSuccessRetryLocked()
			_ = s.State.savePersistedLocked()
		}
		s.State.mu.Unlock()
		return rep
	}
	if s.State.successSending {
		s.State.mu.Unlock()
		return &SuccessReport{}
	}
	gen := s.State.successDisarmed
	s.State.successSending = true
	s.State.mu.Unlock()

	rep := report.Send(ctx, s.reportClient, s.ReportURL, payload)

	s.State.mu.Lock()
	s.State.successSending = false
	s.State.successReport = rep
	if rep.IssueURL != "" {
		if s.State.successSent == nil {
			s.State.successSent = make(map[string]string)
		}
		s.State.successSent[key] = rep.IssueURL
		s.State.pendingSuccess = nil
		s.stopSuccessRetryLocked()
		_ = s.State.savePersistedLocked()
	} else if rep.Retryable && s.State.successDisarmed == gen {
		cp := payload
		s.State.pendingSuccess = &cp
		_ = s.State.savePersistedLocked()
		if retryOnOffline {
			s.startSuccessRetryLocked(en)
		}
	} else if s.State.pendingSuccess != nil && successKey(*s.State.pendingSuccess) == key {
		s.State.pendingSuccess = nil
		s.stopSuccessRetryLocked()
		_ = s.State.savePersistedLocked()
	}
	s.State.mu.Unlock()
	s.State.broadcastState()

	if rep.Error != "" {
		if rep.Retryable {
			s.State.Log("warn", "report", tr(en, "Erfolgsbericht vorgemerkt (noch kein Internet): ", "Success report queued (waiting for internet): ")+rep.Error)
		} else {
			s.State.Log("warn", "report", tr(en, "Erfolgsbericht nicht gesendet: ", "Success report not sent: ")+rep.Error)
		}
	} else if rep.IssueURL != "" {
		s.State.Log("ok", "report", tr(en, "Erfolgsbericht gesendet: ", "Success report sent: ")+rep.IssueURL)
	}
	return rep
}

func (s *Server) stopSuccessRetryLocked() {
	if s.State.retryStopCh != nil {
		close(s.State.retryStopCh)
		s.State.retryStopCh = nil
	}
	s.State.successRetrying = false
}

func (s *Server) retryDelays() []time.Duration {
	if len(s.successRetryDelays) > 0 {
		return s.successRetryDelays
	}
	return defaultSuccessRetryDelays
}

// startSuccessRetryLocked polls gently while a verified install's success report
// is waiting for internet (for example while the user sets up LTE in LuCI).
func (s *Server) startSuccessRetryLocked(en bool) {
	if s.State.successRetrying || s.ReportURL == "" {
		return
	}
	stopCh := make(chan struct{})
	s.State.retryStopCh = stopCh
	s.State.successRetrying = true
	delays := s.retryDelays()
	go func() {
		defer func() {
			s.State.mu.Lock()
			if s.State.retryStopCh == stopCh {
				s.State.retryStopCh = nil
				s.State.successRetrying = false
			}
			s.State.mu.Unlock()
		}()
		for attempt := 0; ; attempt++ {
			wait := delays[len(delays)-1]
			if attempt < len(delays) {
				wait = delays[attempt]
			}
			timer := time.NewTimer(wait)
			select {
			case <-s.State.done:
				timer.Stop()
				return
			case <-stopCh:
				timer.Stop()
				return
			case <-timer.C:
			}
			s.State.mu.Lock()
			if s.State.pendingSuccess == nil || s.ReportURL == "" {
				s.State.mu.Unlock()
				return
			}
			payload := *s.State.pendingSuccess
			s.State.mu.Unlock()

			ctx, cancel := context.WithCancel(context.Background())
			doneWatch := make(chan struct{})
			go func() {
				select {
				case <-s.State.done:
					cancel()
				case <-stopCh:
					cancel()
				case <-doneWatch:
				}
			}()
			rep := s.sendSuccess(ctx, en, payload, false)
			close(doneWatch)
			cancel()
			if rep.IssueURL != "" || !rep.Retryable {
				return
			}
		}
	}()
}

// ResumePendingReports retries a queued success report saved from an earlier
// offline run as soon as ZTE2WRT starts with a report service configured.
func (s *Server) ResumePendingReports(en bool) {
	if s.ReportURL == "" {
		return
	}
	s.State.mu.Lock()
	if s.State.pendingSuccess == nil {
		s.State.mu.Unlock()
		return
	}
	payload := *s.State.pendingSuccess
	s.State.mu.Unlock()

	go func() {
		ctx, cancel := context.WithCancel(context.Background())
		doneWatch := make(chan struct{})
		go func() {
			select {
			case <-s.State.done:
				cancel()
			case <-doneWatch:
			}
		}()
		defer func() {
			close(doneWatch)
			cancel()
		}()
		s.sendSuccess(ctx, en, payload, true)
	}()
}

type seenReq struct {
	// Action is "arm" (send when the user leaves or ZTE2WRT closes), "disarm"
	// (the box was unticked), "send" (now) or "preview" (show the payload,
	// send nothing). Empty means "send".
	Action string `json:"action"`
}

// handleSeenReport handles the early report for an untested firmware or an
// unknown flash layout. It is sent at most once per firmware and verdict.
func (s *Server) handleSeenReport(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	var req seenReq
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if s.ReportURL == "" {
		writeJSONError(w, http.StatusServiceUnavailable, tr(en, "Kein Bericht-Dienst eingerichtet", "No report service configured"))
		return
	}
	payload, key, err := s.seenPayload()
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	switch req.Action {
	case "preview":
		writeJSON(w, http.StatusOK, payload)
		return
	case "arm", "disarm":
		s.State.mu.Lock()
		s.State.seenArmed = ""
		armed := false
		if req.Action == "arm" && s.State.seenSent[key] == "" {
			s.State.seenArmed = key
			armed = true
		}
		s.State.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]bool{"armed": armed})
		return
	case "", "send":
	default:
		writeJSONError(w, http.StatusBadRequest, "unknown action")
		return
	}
	// The page may be closing; finish the send even if the browser goes away.
	rep := s.sendSeen(context.WithoutCancel(r.Context()), en, payload, key)
	if rep.Error != "" {
		writeJSON(w, http.StatusBadGateway, rep)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) seenPayload() (report.Seen, string, error) {
	s.State.mu.Lock()
	defer s.State.mu.Unlock()
	var payload report.Seen
	var err error
	if access := s.State.routerAccess; access != nil && access.Failed {
		payload, err = report.NewNoAccess(access.Firmware, access.Reason, AppVersion)
	} else {
		firmware, tested := "", false
		if root := s.State.stockRoot; root != nil {
			firmware, tested = root.Firmware, root.VerifiedFirmware
		}
		payload, err = report.NewSeen(s.State.routerLayout, firmware, tested, AppVersion)
	}
	return payload, payload.Firmware + "|" + payload.Verdict, err
}

// sendSeen sends the report unless it was sent, or is being sent, already.
func (s *Server) sendSeen(ctx context.Context, en bool, payload report.Seen, key string) *SuccessReport {
	s.State.mu.Lock()
	if url := s.State.seenSent[key]; url != "" {
		rep := &SuccessReport{IssueURL: url}
		s.State.seenFor, s.State.seenReport, s.State.seenArmed = key, rep, ""
		s.State.mu.Unlock()
		return rep
	}
	if s.State.seenFor == key && s.State.seenReport != nil && (s.State.seenReport.IssueURL != "" || s.State.seenSending) {
		prev := s.State.seenReport
		s.State.mu.Unlock()
		return prev
	}
	s.State.seenFor, s.State.seenReport, s.State.seenSending = key, &SuccessReport{}, true
	s.State.mu.Unlock()

	rep := report.Send(ctx, s.reportClient, s.ReportURL, payload)
	s.State.mu.Lock()
	s.State.seenReport, s.State.seenSending, s.State.seenArmed = rep, false, ""
	if rep.IssueURL != "" {
		if s.State.seenSent == nil {
			s.State.seenSent = make(map[string]string)
		}
		s.State.seenSent[key] = rep.IssueURL
		_ = s.State.savePersistedLocked()
	}
	s.State.mu.Unlock()
	s.State.broadcastState()
	if rep.Error != "" {
		s.State.Log("warn", "report", tr(en, "Firmware und Partitionstabelle nicht gesendet: ", "Firmware and partition table not sent: ")+rep.Error)
	} else {
		s.State.Log("ok", "report", tr(en, "Firmware und Partitionstabelle anonym gesendet: ", "Firmware and partition table sent anonymously: ")+rep.IssueURL)
	}
	return rep
}

// SendPendingReports sends any armed early report and any queued offline
// success report. ZTE2WRT calls it while shutting down; it returns an issue URL
// if a report went out.
func (s *Server) SendPendingReports(ctx context.Context, en bool) string {
	if s.ReportURL == "" {
		return ""
	}
	var sentURL string
	if payload, key, err := s.seenPayload(); err == nil {
		s.State.mu.Lock()
		armed := s.State.seenArmed == key && s.State.seenSent[key] == ""
		s.State.mu.Unlock()
		if armed {
			if url := s.sendSeen(ctx, en, payload, key).IssueURL; url != "" {
				sentURL = url
			}
		}
	}
	s.State.mu.Lock()
	s.stopSuccessRetryLocked()
	var pending *report.Success
	if s.State.pendingSuccess != nil && s.State.successSent[successKey(*s.State.pendingSuccess)] == "" {
		cp := *s.State.pendingSuccess
		pending = &cp
	}
	s.State.mu.Unlock()
	if pending != nil {
		if url := s.sendSuccess(ctx, en, *pending, false).IssueURL; url != "" && sentURL == "" {
			sentURL = url
		}
	}
	return sentURL
}
