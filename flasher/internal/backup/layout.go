package backup

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/device"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/transport"
)

// RouterLayout compares the live /proc/mtd of a stock router with every device
// profile, so an untested firmware with a known layout can be told apart from
// a router that is not supported yet.
type RouterLayout struct {
	Checked    bool           `json:"checked"`
	Match      bool           `json:"match"`
	DeviceID   string         `json:"device_id,omitempty"`
	Closest    string         `json:"closest,omitempty"`
	Diffs      []LayoutDiff   `json:"diffs,omitempty"`
	Partitions []MTDPartition `json:"partitions,omitempty"`
	Error      string         `json:"error,omitempty"`
}

// LayoutDiff is one partition that differs from the closest profile.
type LayoutDiff struct {
	MTD               string `json:"mtd"`
	ExpectedName      string `json:"expected_name"`
	ExpectedSize      int64  `json:"expected_size"`
	ExpectedEraseSize int64  `json:"expected_erasesize"`
	FoundName         string `json:"found_name,omitempty"`
	FoundSize         int64  `json:"found_size,omitempty"`
	FoundEraseSize    int64  `json:"found_erasesize,omitempty"`
	Missing           bool   `json:"missing,omitempty"`
}

// MTDPartition is one /proc/mtd line, in flash order.
type MTDPartition struct {
	MTD       string `json:"mtd"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	EraseSize int64  `json:"erasesize"`
}

// ReadRouterLayout reads /proc/mtd (read-only) and finds the matching profile,
// or the closest one with its differences.
func ReadRouterLayout(ctx context.Context, runner transport.Runner) *RouterLayout {
	res, err := runner.Run(ctx, "cat /proc/mtd")
	if err != nil {
		return &RouterLayout{Error: "read /proc/mtd: " + err.Error()}
	}
	if res == nil || res.ExitCode != 0 {
		return &RouterLayout{Error: "read /proc/mtd failed"}
	}
	entries, err := ParseProcMTD(res.Stdout)
	if err != nil {
		return &RouterLayout{Error: err.Error()}
	}
	return CompareLayout(entries)
}

// CompareLayout matches parsed /proc/mtd entries against the device profiles.
func CompareLayout(entries map[string]MTDEntry) *RouterLayout {
	layout := &RouterLayout{Checked: true, Partitions: sortedPartitions(entries)}
	if profile, err := DetectProfileFromMTD(entries, false); err == nil {
		layout.Match, layout.DeviceID = true, profile.ID
		return layout
	}
	best := -1
	for _, profile := range device.Profiles() {
		diffs := layoutDiffs(entries, profile)
		if best < 0 || len(diffs) < best {
			best, layout.Closest, layout.Diffs = len(diffs), profile.ID, diffs
		}
	}
	return layout
}

func sortedPartitions(entries map[string]MTDEntry) []MTDPartition {
	out := make([]MTDPartition, 0, len(entries))
	for dev, e := range entries {
		out = append(out, MTDPartition{MTD: dev, Name: e.Name, Size: e.Size, EraseSize: e.EraseSize})
	}
	num := func(dev string) int {
		n, _ := strconv.Atoi(strings.TrimPrefix(dev, "mtd"))
		return n
	}
	sort.Slice(out, func(i, j int) bool { return num(out[i].MTD) < num(out[j].MTD) })
	return out
}

func layoutDiffs(entries map[string]MTDEntry, profile device.Profile) []LayoutDiff {
	var diffs []LayoutDiff
	for _, spec := range profile.Partitions {
		d := LayoutDiff{MTD: spec.MTD, ExpectedName: spec.ExpectedName, ExpectedSize: spec.ExpectedSize, ExpectedEraseSize: spec.EraseSize}
		e, ok := entries[spec.MTD]
		if !ok {
			d.Missing = true
			diffs = append(diffs, d)
			continue
		}
		nameOK := e.Name == spec.ExpectedName || (spec.AlternateName != "" && e.Name == spec.AlternateName)
		if nameOK && e.Size == spec.ExpectedSize && e.EraseSize == spec.EraseSize {
			continue
		}
		d.FoundName, d.FoundSize, d.FoundEraseSize = e.Name, e.Size, e.EraseSize
		diffs = append(diffs, d)
	}
	return diffs
}
