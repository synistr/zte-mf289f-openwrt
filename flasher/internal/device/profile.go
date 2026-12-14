// Package device defines the exact flash and OpenWrt identities supported by
// the flasher. Profiles keep model-specific write targets out of shared code.
package device

import (
	"fmt"
	"strings"
)

const (
	MF289F = "mf289f"
	MF286D = "mf286d"

	ExpectedLEBSize    = int64(126976)
	RootfsSize         = int64(0x1d00000)
	MinRootfsHeadroom  = int64(10 * 1024 * 1024)
	ExpectedTotalBytes = int64(136314880)
)

// PartitionSpec describes one static MTD partition in stock or OpenWrt.
type PartitionSpec struct {
	Index         int    `json:"index"`
	MTD           string `json:"partition"`
	File          string `json:"file"`
	ExpectedName  string `json:"expected_name"`
	AlternateName string `json:"alternate_name,omitempty"`
	OpenWrtName   string `json:"openwrt_name,omitempty"`
	ExpectedSize  int64  `json:"expected_size"`
	EraseSize     int64  `json:"erase_size"`
	IsNAND        bool   `json:"is_nand"`
	Critical      bool   `json:"critical"`
}

// DumpCmd returns the read-only backup command for this flash type.
func (p PartitionSpec) DumpCmd() string {
	if p.IsNAND {
		return fmt.Sprintf("nanddump -q --bb=padbad /dev/%s", p.MTD)
	}
	return fmt.Sprintf("cat /dev/mtdblock%d", p.Index)
}

// Method is the backup manifest method for this flash type.
func (p PartitionSpec) Method() string {
	if p.IsNAND {
		return "nanddump-padbad-data-only"
	}
	return "mtdblock"
}

// Profile binds image identity to one exact partition layout.
type Profile struct {
	ID               string          `json:"id"`
	Model            string          `json:"model"`
	StockFirmware    string          `json:"stock_firmware"`
	OpenWrtBoard     string          `json:"openwrt_board"`
	OpenWrtProfile   string          `json:"openwrt_profile"`
	FITCompatible    string          `json:"fit_compatible"`
	RootfsMTD        int             `json:"rootfs_mtd"`
	ARTMTD           int             `json:"art_mtd"`
	MacMTD           int             `json:"mac_mtd"`
	ConfigMTD        int             `json:"config_mtd"`
	WebMTD           int             `json:"web_mtd"`
	UBootMTD         int             `json:"uboot_mtd"`
	ExpectedModemUSB string          `json:"expected_modem_usb"`
	Partitions       []PartitionSpec `json:"partitions"`
}

func part(index int, name string, size int64, nand, critical bool) PartitionSpec {
	eraseSize := int64(0x10000)
	if nand {
		eraseSize = 0x20000
	}
	return PartitionSpec{
		Index: index, MTD: fmt.Sprintf("mtd%d", index), File: fmt.Sprintf("mtd%02d.bin", index),
		ExpectedName: name, ExpectedSize: size, EraseSize: eraseSize, IsNAND: nand, Critical: critical,
	}
}

var mf289f = Profile{
	ID: MF289F, Model: "ZTE MF289F Ver.A(T2)", StockFirmware: "CR_VDFDEMF289FV1.0.0B08",
	OpenWrtBoard: "zte,mf289f", OpenWrtProfile: "zte_mf289f", FITCompatible: "zte,mf289f",
	RootfsMTD: 17, ARTMTD: 9, MacMTD: 10, ConfigMTD: 12, WebMTD: 16, UBootMTD: 6,
	ExpectedModemUSB: "19d2:1432",
	Partitions: []PartitionSpec{
		part(0, "0:SBL1", 0x040000, false, true),
		part(1, "0:MIBIB", 0x020000, false, true),
		part(2, "0:QSEE", 0x060000, false, true),
		part(3, "0:CDT", 0x010000, false, true),
		part(4, "0:DDRPARAMS", 0x010000, false, true),
		part(5, "0:APPSBLENV", 0x010000, false, true),
		part(6, "0:APPSBL", 0x0c0000, false, true),
		{Index: 7, MTD: "mtd7", File: "mtd07.bin", ExpectedName: "0:reserved1", AlternateName: "reserved1", ExpectedSize: 0x050000, EraseSize: 0x10000},
		part(8, "fota-flag", 0x0a0000, true, false),
		{Index: 9, MTD: "mtd9", File: "mtd09.bin", ExpectedName: "0:ART", OpenWrtName: "ART", ExpectedSize: 0x080000, EraseSize: 0x20000, IsNAND: true, Critical: true},
		part(10, "mac", 0x080000, true, true),
		part(11, "reserved2", 0x0c0000, true, false),
		part(12, "cfg-param", 0x400000, true, true),
		part(13, "log", 0x400000, true, false),
		part(14, "oops", 0x0a0000, true, false),
		part(15, "reserved3", 0x500000, true, false),
		part(16, "web", 0x800000, true, true),
		part(17, "rootfs", RootfsSize, true, true),
		part(18, "data", 0x1900000, true, false),
		part(19, "fota", 0x3200000, true, false),
	},
}

var mf286d = Profile{
	ID: MF286D, Model: "ZTE MF286D", StockFirmware: "Nordic_MF286D_B14",
	OpenWrtBoard: "zte,mf286d", OpenWrtProfile: "zte_mf286d", FITCompatible: "zte,mf286d",
	RootfsMTD: 9, ARTMTD: 1, MacMTD: 2, ConfigMTD: 4, WebMTD: 8, UBootMTD: 18,
	ExpectedModemUSB: "19d2:1485",
	Partitions: []PartitionSpec{
		part(0, "fota-flag", 0x0a0000, true, false),
		{Index: 1, MTD: "mtd1", File: "mtd01.bin", ExpectedName: "0:ART", OpenWrtName: "ART", ExpectedSize: 0x080000, EraseSize: 0x20000, IsNAND: true, Critical: true},
		part(2, "mac", 0x080000, true, true),
		part(3, "reserved2", 0x0c0000, true, false),
		part(4, "cfg-param", 0x400000, true, true),
		part(5, "log", 0x400000, true, false),
		part(6, "oops", 0x0a0000, true, false),
		part(7, "reserved3", 0x500000, true, false),
		part(8, "web", 0x800000, true, true),
		part(9, "rootfs", RootfsSize, true, true),
		part(10, "data", 0x1900000, true, false),
		part(11, "fota", 0x3200000, true, false),
		part(12, "0:SBL1", 0x040000, false, true),
		part(13, "0:MIBIB", 0x020000, false, true),
		part(14, "0:QSEE", 0x060000, false, true),
		part(15, "0:CDT", 0x010000, false, true),
		part(16, "0:DDRPARAMS", 0x010000, false, true),
		part(17, "0:APPSBLENV", 0x010000, false, true),
		part(18, "0:APPSBL", 0x0c0000, false, true),
		part(19, "0:reserved1", 0x050000, false, false),
	},
}

// Profiles returns copies of all supported profiles.
func Profiles() []Profile {
	return []Profile{clone(mf289f), clone(mf286d)}
}

func clone(p Profile) Profile {
	p.Partitions = append([]PartitionSpec(nil), p.Partitions...)
	return p
}

// ByID returns one supported profile.
func ByID(id string) (Profile, bool) {
	for _, p := range Profiles() {
		if p.ID == strings.TrimSpace(id) {
			return p, true
		}
	}
	return Profile{}, false
}

// ByOpenWrtBoard accepts either the comma or underscore board spelling.
func ByOpenWrtBoard(board string) (Profile, bool) {
	board = strings.TrimSpace(board)
	for _, p := range Profiles() {
		if board == p.OpenWrtBoard || board == p.OpenWrtProfile {
			return p, true
		}
	}
	return Profile{}, false
}

// ByStockFirmware selects only an exact supported stock build.
func ByStockFirmware(firmware string) (Profile, bool) {
	firmware = strings.TrimSpace(firmware)
	for _, p := range Profiles() {
		if firmware == p.StockFirmware {
			return p, true
		}
	}
	return Profile{}, false
}

// CheckStockModel rejects positive evidence of a different model. Unrecognized
// firmware still needs the independent hardware and image checks.
func CheckStockModel(want, reported, firmware string) error {
	if reported != "" && reported != want {
		return fmt.Errorf("detected device is %s, selected device is %s", reported, want)
	}
	if p, ok := ByStockFirmware(firmware); ok && p.ID != want {
		return fmt.Errorf("stock firmware is for %s, selected device is %s", p.ID, want)
	}
	return nil
}
