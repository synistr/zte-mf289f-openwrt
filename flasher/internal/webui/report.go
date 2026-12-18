package webui

import (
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

// handleSeenReport sends the early report for an untested firmware or an
// unknown flash layout, once per firmware and verdict.
func (s *Server) handleSeenReport(w http.ResponseWriter, r *http.Request) {
	en := reqIsEnglish(r)
	if s.ReportURL == "" {
		writeJSONError(w, http.StatusServiceUnavailable, tr(en, "Kein Bericht-Dienst eingerichtet", "No report service configured"))
		return
	}
	s.State.mu.Lock()
	layout, root := s.State.routerLayout, s.State.stockRoot
	firmware, tested := "", false
	if root != nil {
		firmware, tested = root.Firmware, root.VerifiedFirmware
	}
	payload, err := report.NewSeen(layout, firmware, tested, AppVersion)
	key := payload.Firmware + "|" + payload.Verdict
	prev := s.State.seenReport
	if s.State.seenFor != key {
		prev = nil
	}
	s.State.mu.Unlock()
	if err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	if prev != nil && prev.IssueURL != "" {
		writeJSON(w, http.StatusOK, prev)
		return
	}
	rep := report.Send(r.Context(), s.reportClient, s.ReportURL, payload)
	s.State.mu.Lock()
	s.State.seenReport, s.State.seenFor = rep, key
	s.State.mu.Unlock()
	s.State.broadcastState()
	if rep.Error != "" {
		s.State.Log("warn", "report", tr(en, "Firmware und Partitionstabelle nicht gesendet: ", "Firmware and partition table not sent: ")+rep.Error)
		writeJSON(w, http.StatusBadGateway, rep)
		return
	}
	s.State.Log("ok", "report", tr(en, "Firmware und Partitionstabelle anonym gesendet: ", "Firmware and partition table sent anonymously: ")+rep.IssueURL)
	writeJSON(w, http.StatusOK, rep)
}
