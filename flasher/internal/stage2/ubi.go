package stage2

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/synistr/zte-openwrt-flasher/flasher/internal/fit"
	"github.com/synistr/zte-openwrt-flasher/flasher/internal/transport"
)

type ubiState struct {
	mtdNum, badPEBs, volumeCount int
	availLEBs, ebSize            int64
	vols                         []UBIVolumeInfo
	ubinfo                       string
}

// An unreadable counter must never turn into a healthy zero.
func ubiNumber(raw string) int64 {
	v, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		return -1
	}
	return v
}

func readUBIState(ctx context.Context, runner transport.Runner) (ubiState, error) {
	const probeCmd = `
printf 'MTD_NUM=%s\n' "$(cat /sys/class/ubi/ubi0/mtd_num 2>/dev/null || echo -1)"
printf 'BAD_PEBS=%s\n' "$(cat /sys/class/ubi/ubi0/bad_peb_count 2>/dev/null || echo -1)"
printf 'AVAIL_LEBS=%s\n' "$(cat /sys/class/ubi/ubi0/avail_eraseblocks 2>/dev/null || echo -1)"
printf 'EB_SIZE=%s\n' "$(cat /sys/class/ubi/ubi0/eraseblock_size 2>/dev/null || echo 0)"
printf 'VOL_COUNT=%s\n' "$(cat /sys/class/ubi/ubi0/volumes_count 2>/dev/null || echo -1)"
for v in /sys/class/ubi/ubi0_*; do
  [ -d "$v" ] || continue
  dev="$(basename "$v")"
  name="$(cat "$v/name" 2>/dev/null || true)"
  rebs="$(cat "$v/reserved_ebs" 2>/dev/null || echo 0)"
  dbytes="$(cat "$v/data_bytes" 2>/dev/null || echo 0)"
  corr="$(cat "$v/corrupted" 2>/dev/null || echo 1)"
  upd="$(cat "$v/upd_marker" 2>/dev/null || echo -1)"
  ues="$(cat "$v/usable_eb_size" 2>/dev/null || echo 0)"
  printf 'VOL=%s|%s|%s|%s|%s|%s|%s\n' "$dev" "$name" "$rebs" "$dbytes" "$corr" "$upd" "$ues"
done
printf '===UBINFO===\n'
ubinfo -a 2>&1 || true
`
	res, err := runner.Run(ctx, probeCmd)
	if err != nil {
		return ubiState{}, err
	}
	if res.ExitCode != 0 {
		return ubiState{}, fmt.Errorf("UBI probe exited with %d: %s", res.ExitCode, strings.TrimSpace(res.Stderr))
	}

	header, detail, _ := strings.Cut(strings.ReplaceAll(res.Stdout, "\r\n", "\n"), "===UBINFO===\n")
	s := ubiState{mtdNum: -1, badPEBs: -1, availLEBs: -1, volumeCount: -1, ubinfo: strings.TrimSpace(detail)}
	for _, line := range strings.Split(header, "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "MTD_NUM":
			s.mtdNum = int(ubiNumber(value))
		case "BAD_PEBS":
			s.badPEBs = int(ubiNumber(value))
		case "AVAIL_LEBS":
			s.availLEBs = ubiNumber(value)
		case "EB_SIZE":
			s.ebSize = ubiNumber(value)
		case "VOL_COUNT":
			s.volumeCount = int(ubiNumber(value))
		case "VOL":
			c := strings.Split(value, "|")
			if len(c) != 7 || ubiNumber(c[6]) != s.ebSize {
				return ubiState{}, fmt.Errorf("invalid UBI volume record or inconsistent LEB size: %q", value)
			}
			s.vols = append(s.vols, UBIVolumeInfo{
				Device: c[0], Name: c[1], ReservedEBs: ubiNumber(c[2]), DataBytes: ubiNumber(c[3]),
				Corrupted: int(ubiNumber(c[4])), UpdMarker: int(ubiNumber(c[5])),
			})
		}
	}
	sort.Slice(s.vols, func(i, j int) bool { return s.vols[i].Device < s.vols[j].Device })
	return s, nil
}

func (s ubiState) hasStockRootfs() bool {
	for _, v := range s.vols {
		if v.Name == "ubi_rootfs" {
			return true
		}
	}
	return false
}

// Stage 1 leaves kernel and ubi_rootfs. A retry after successful cleanup has
// only kernel. Never remove additional volumes (including ubi_rootfs_data).
func (s ubiState) checkStage2Layout(rootfsMTD int) error {
	return s.checkLayout(rootfsMTD, []string{"kernel", "ubi_rootfs"})
}

func (s ubiState) checkPermanentLayout(rootfsMTD int) error {
	if len(s.vols) != 3 {
		return fmt.Errorf("expected exactly kernel, rootfs and rootfs_data, got %d volumes", len(s.vols))
	}
	return s.checkLayout(rootfsMTD, []string{"kernel", "rootfs", "rootfs_data"})
}

func (s ubiState) checkLayout(rootfsMTD int, expected []string) error {
	switch {
	case s.mtdNum != rootfsMTD:
		return fmt.Errorf("ubi0 is attached to mtd%d (expected mtd%d)", s.mtdNum, rootfsMTD)
	case s.badPEBs < 0:
		return fmt.Errorf("could not read ubi0 bad_peb_count (got %d)", s.badPEBs)
	case s.availLEBs < 0:
		return fmt.Errorf("could not read ubi0 avail_eraseblocks")
	case s.ebSize != fit.ExpectedLEBSize:
		return fmt.Errorf("unexpected ubi0 LEB size %d (expected %d)", s.ebSize, fit.ExpectedLEBSize)
	case s.volumeCount != len(s.vols):
		return fmt.Errorf("ubi0 volume count mismatch: expected %d, read %d", s.volumeCount, len(s.vols))
	case len(s.vols) == 0:
		return fmt.Errorf("missing ubi0_0 kernel volume")
	}
	for i, v := range s.vols {
		if i >= len(expected) || v.Device != fmt.Sprintf("ubi0_%d", i) || v.Name != expected[i] {
			return fmt.Errorf("unexpected UBI volume %s (%q), expected %v in order", v.Device, v.Name, expected)
		}
		if v.ReservedEBs <= 0 || v.DataBytes <= 0 || v.DataBytes > v.ReservedEBs*s.ebSize || v.Corrupted != 0 || v.UpdMarker != 0 {
			return fmt.Errorf("unhealthy %s volume (LEBs=%d, bytes=%d, corrupted=%d, upd_marker=%d)", v.Name, v.ReservedEBs, v.DataBytes, v.Corrupted, v.UpdMarker)
		}
	}
	return nil
}

func readStage2UBI(ctx context.Context, runner transport.Runner, rootfsMTD int, expectStock bool) (ubiState, error) {
	s, err := readUBIState(ctx, runner)
	if err != nil {
		return s, err
	}
	if err := s.checkStage2Layout(rootfsMTD); err != nil {
		return s, err
	}
	if present := s.hasStockRootfs(); present != expectStock {
		return s, fmt.Errorf("unexpected ubi_rootfs state: present=%v, expected=%v", present, expectStock)
	}
	return s, nil
}

// On the verified Stage 2 layout sysupgrade can reuse the kernel blocks.
// The stock blocks count toward projected capacity only before removal.
func (s ubiState) checkUpgradeSpace(image *fit.SysupgradeReport) error {
	total := s.availLEBs
	for _, vol := range s.vols {
		total += vol.ReservedEBs
	}
	lebs := func(size int64) int64 { return (size + s.ebSize - 1) / s.ebSize }
	const overlayReserve = 16
	required := lebs(image.KernelSize) + lebs(image.RootSize) + overlayReserve
	if total < required {
		return fmt.Errorf("insufficient UBI LEBs for sysupgrade: %d available including reusable volumes, need %d", total, required)
	}
	return nil
}
