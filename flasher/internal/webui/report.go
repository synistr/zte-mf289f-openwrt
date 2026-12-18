package webui

import (
	"context"
	"net/http"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/report"
)

// SuccessReport is the outcome of sending a success report.
type SuccessReport = report.Result

func (s *Server) successPayload() (report.Success, error) {
	s.State.mu.Lock()
	defer s.State.mu.Unlock()
	return report.NewSuccess(s.State.postInstall, s.State.stage2Result, s.State.stockFirmware, s.State.stockFirmwareVerified, AppVersion)
}

// handleSuccessReport sends the anonymous success report once per verified install.
func (s *Server) handleSuccessReport(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	if s.ReportURL == "" {
		writeJSONError(w, http.StatusServiceUnavailable, tr(en, "Kein Bericht-Dienst eingerichtet", "No report service configured"))
		return
	}
	payload, err := s.successPayload()
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	s.State.mu.Lock()
	prev := s.State.successReport
	s.State.mu.Unlock()
	if prev != nil && prev.IssueURL != "" {
		writeJSON(w, http.StatusOK, prev)
		return
	}
	rep := report.Send(r.Context(), s.reportClient, s.ReportURL, payload)
	s.State.mu.Lock()
	s.State.successReport = rep
	s.State.mu.Unlock()
	s.State.broadcastState()
	if rep.Error != "" {
		s.State.Log("warn", "report", tr(en, "Erfolgsbericht nicht gesendet: ", "Success report not sent: ")+rep.Error)
		writeJSON(w, http.StatusBadGateway, rep)
		return
	}
	s.State.Log("ok", "report", tr(en, "Erfolgsbericht gesendet: ", "Success report sent: ")+rep.IssueURL)
	writeJSON(w, http.StatusOK, rep)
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
		if req.Action == "arm" {
			s.State.seenArmed = key
		}
		s.State.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]bool{"armed": req.Action == "arm"})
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
	s.State.mu.Unlock()
	s.State.broadcastState()
	if rep.Error != "" {
		s.State.Log("warn", "report", tr(en, "Firmware und Partitionstabelle nicht gesendet: ", "Firmware and partition table not sent: ")+rep.Error)
	} else {
		s.State.Log("ok", "report", tr(en, "Firmware und Partitionstabelle anonym gesendet: ", "Firmware and partition table sent anonymously: ")+rep.IssueURL)
	}
	return rep
}

// SendPendingReports sends an early report the user left ticked. ZTE2WRT
// calls it while shutting down; it returns the issue URL if one was sent.
func (s *Server) SendPendingReports(ctx context.Context, en bool) string {
	if s.ReportURL == "" {
		return ""
	}
	payload, key, err := s.seenPayload()
	if err != nil {
		return ""
	}
	s.State.mu.Lock()
	armed := s.State.seenArmed == key
	s.State.mu.Unlock()
	if !armed {
		return ""
	}
	return s.sendSeen(ctx, en, payload, key).IssueURL
}
