// Package report sends the anonymous reports that both the Web UI and the
// terminal wizard offer: a success report after a verified install, and an
// early "seen" report for a router with untested firmware or an unknown flash
// layout. The relay (relay/worker.js) adds each one as a comment to a GitHub
// issue.
package report

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/backup"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/device"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stage2"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/stockroot"
)

// DefaultURL is the relay that files success reports. The flasher's
// --report-url flag overrides it; an empty value turns reports off.
var DefaultURL = "https://zte2wrt-reports.zte2wrt.workers.dev/report"

// Success is everything a success report contains. It identifies the router
// model and firmware build, never the router or the person.
type Success struct {
	Kind           string `json:"kind"`
	ToolVersion    string `json:"tool_version"`
	DeviceID       string `json:"device_id"`
	Model          string `json:"model"`
	Firmware       string `json:"firmware"`
	FirmwareTested bool   `json:"firmware_tested"`
	OpenWrtRelease string `json:"openwrt_release"`
	Warnings       int    `json:"warnings"`
	MultiCore      bool   `json:"multicore_tuning"`
}

// Seen is the early report for a router whose stock firmware is untested or
// whose flash layout matches no profile. It holds the firmware name and the
// partition table, nothing that identifies the router or the person.
type Seen struct {
	Kind        string                `json:"kind"`
	ToolVersion string                `json:"tool_version"`
	Verdict     string                `json:"verdict"` // untested or unsupported
	DeviceID    string                `json:"device_id,omitempty"`
	Model       string                `json:"model,omitempty"`
	Closest     string                `json:"closest,omitempty"`
	Differences int                   `json:"differences,omitempty"`
	Firmware    string                `json:"firmware"`
	Reason      string                `json:"reason,omitempty"` // no-access only
	Partitions  []backup.MTDPartition `json:"partitions,omitempty"`
}

// Seen verdicts.
const (
	VerdictUntested    = "untested"
	VerdictUnsupported = "unsupported"
	VerdictNoAccess    = "noaccess"
)

// Reasons a router check can fail, kept coarse so a report holds no addresses.
const (
	ReasonUnreachable = "unreachable"
	ReasonFactoryMode = "factory-mode"
	ReasonNoChkSvr    = "no-chksvr"
	ReasonNoCallback  = "no-callback"
	ReasonDenied      = "denied"
	ReasonOther       = "other"
)

// AccessReason sorts a failed router check into a coarse category.
func AccessReason(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, stockroot.ErrFactoryMode):
		return ReasonFactoryMode
	case errors.Is(err, stockroot.ErrChkSvrClosed):
		return ReasonNoChkSvr
	case errors.Is(err, stockroot.ErrNoCallback):
		return ReasonNoCallback
	case errors.Is(err, stockroot.ErrAccessDenied):
		return ReasonDenied
	}
	var netErr net.Error
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "uid 0"):
		return ReasonDenied
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr),
		strings.Contains(msg, "connection refused"), strings.Contains(msg, "no route to host"),
		strings.Contains(msg, "network is unreachable"), strings.Contains(msg, "i/o timeout"):
		return ReasonUnreachable
	}
	return ReasonOther
}

// NewNoAccess builds the early report for a router ZTE2WRT could not get
// access to. It needs the firmware name; without it there is nothing to learn.
func NewNoAccess(firmware, reason, toolVersion string) (Seen, error) {
	fw := Firmware(firmware)
	if len(fw) < 2 {
		return Seen{}, fmt.Errorf("the firmware name is unknown")
	}
	switch reason {
	case ReasonUnreachable, ReasonFactoryMode, ReasonNoChkSvr, ReasonNoCallback, ReasonDenied, ReasonOther:
	default:
		reason = ReasonOther
	}
	return Seen{Kind: "seen", ToolVersion: toolVersion, Verdict: VerdictNoAccess, Firmware: fw, Reason: reason}, nil
}

// NewSeen builds the early report from the router check. It refuses a tested
// firmware on a known layout (nothing new) and an unread layout.
func NewSeen(layout *backup.RouterLayout, firmware string, tested bool, toolVersion string) (Seen, error) {
	if layout == nil || !layout.Checked || len(layout.Partitions) == 0 {
		return Seen{}, fmt.Errorf("the flash layout was not read")
	}
	if layout.Match && tested {
		return Seen{}, fmt.Errorf("this firmware is already tested")
	}
	parts := layout.Partitions
	if len(parts) > 40 {
		parts = parts[:40]
	}
	out := Seen{Kind: "seen", ToolVersion: toolVersion, Firmware: Firmware(firmware), Partitions: make([]backup.MTDPartition, len(parts))}
	for i, p := range parts {
		p.Name = partitionName(p.Name)
		out.Partitions[i] = p
	}
	if layout.Match {
		out.Verdict, out.DeviceID, out.Model = VerdictUntested, layout.DeviceID, layout.DeviceID
		if p, ok := device.ByID(layout.DeviceID); ok {
			out.Model = p.Model
		}
	} else {
		out.Verdict, out.Closest, out.Differences = VerdictUnsupported, layout.Closest, len(layout.Diffs)
	}
	return out, nil
}

// partitionName keeps a partition name within what the relay accepts.
func partitionName(name string) string {
	out := []rune(strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '.', r == '-', r == ':':
			return r
		}
		return '_'
	}, name))
	if len(out) > 32 {
		out = out[:32]
	}
	if len(out) == 0 {
		return "_"
	}
	return string(out)
}

// Result is the outcome of sending a report.
type Result struct {
	SentAt    string `json:"sent_at,omitempty"`
	IssueURL  string `json:"issue_url,omitempty"`
	Error     string `json:"error,omitempty"`
	Retryable bool   `json:"retryable,omitempty"`
}

// NewSuccess builds a report for a verified permanent install: the final check
// passed and its device and release match the image that was flashed.
func NewSuccess(post *stage2.PostInstallReport, run *stage2.SysupgradeRunResult, firmware string, tested bool, toolVersion string) (Success, error) {
	if post == nil || !post.AllHealthy || !post.IsPermanent || run == nil || !run.FlashInitiated ||
		post.DeviceID == "" || post.DeviceID != run.DeviceID || post.OpenWrtRelease != run.OpenWrtRelease {
		return Success{}, fmt.Errorf("the installation is not verified yet")
	}
	model := post.DeviceID
	if p, ok := device.ByID(post.DeviceID); ok {
		model = p.Model
	}
	return Success{
		Kind:           "works",
		ToolVersion:    toolVersion,
		DeviceID:       post.DeviceID,
		Model:          model,
		Firmware:       Firmware(firmware),
		FirmwareTested: tested,
		OpenWrtRelease: post.OpenWrtRelease,
		Warnings:       len(post.Warnings),
		MultiCore:      post.MultiCoreTuningActive,
	}, nil
}

// Firmware limits a stock firmware string to the characters and length the
// relay accepts, so an unusual cr_version cannot make the report fail.
func Firmware(fw string) string {
	out := []rune(strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '.', r == '-':
			return r
		}
		return '_'
	}, strings.TrimSpace(fw)))
	if len(out) > 64 {
		out = out[:64]
	}
	return string(out)
}

// Send posts a Success or Seen report to the relay. client may be nil.
func Send(ctx context.Context, client *http.Client, url string, payload any) *Result {
	body, _ := json.Marshal(payload)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return &Result{Error: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "ZTE2WRT")
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return &Result{Error: err.Error(), Retryable: !errors.Is(ctx.Err(), context.Canceled)}
	}
	defer resp.Body.Close()
	var out struct {
		IssueURL string `json:"issue_url"`
		Error    string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out)
	if resp.StatusCode/100 != 2 || out.IssueURL == "" {
		msg := out.Error
		if msg == "" {
			msg = fmt.Sprintf("report service answered HTTP %d", resp.StatusCode)
		}
		retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return &Result{Error: msg, Retryable: retryable}
	}
	return &Result{SentAt: time.Now().UTC().Format(time.RFC3339), IssueURL: out.IssueURL}
}
