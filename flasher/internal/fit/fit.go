package fit

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	FDTHeaderMagic = uint32(0xD00DFEED)

	fdtBeginNode = uint32(1)
	fdtEndNode   = uint32(2)
	fdtProp      = uint32(3)
	fdtNop       = uint32(4)
	fdtEnd       = uint32(9)

	ExpectedLoadEntry     = uint64(0x80208000)
	ExpectedDefaultConfig = "config@ap.dk04.1-c1"
	ExpectedBoardControl  = "BOARD=zte_mf289f"
	ExpectedLEBSize       = int64(126976)
	MTD17Size             = int64(0x1D00000) // 30,408,704 bytes (29 MiB)
	MinMTD17Headroom      = int64(10 * 1024 * 1024)
)

var allowedUBootHashes = map[string]bool{
	"crc32": true,
	"sha1":  true,
	"md5":   true,
}

// FITImageInfo holds parsed metadata from a U-Boot Flattened Image Tree (FDT/FIT).
type FITImageInfo struct {
	DefaultConfig     string   `json:"default_config"`
	KernelDescription string   `json:"kernel_description,omitempty"`
	KernelLoads       []string `json:"kernel_loads"`
	KernelEntries     []string `json:"kernel_entries"`
	HashAlgos         []string `json:"hash_algos"`
	HasRamdisk        bool     `json:"has_ramdisk"`
	RamdiskNodes      []string `json:"ramdisk_nodes,omitempty"`
	ImageNodes        []string `json:"image_nodes"`
	TotalFDTSize      uint32   `json:"total_fdt_size"`
	Warnings          []string `json:"warnings,omitempty"`
}

// InitramfsReport is the complete offline verification result for a Stage-1 initramfs .itb.
type InitramfsReport struct {
	Path       string       `json:"path"`
	Size       int64        `json:"size"`
	NeededLEBs int64        `json:"needed_lebs"`
	MD5        string       `json:"md5"`
	SHA256     string       `json:"sha256"`
	FIT        FITImageInfo `json:"fit"`
	Warnings   []string     `json:"warnings,omitempty"`
}

// SysupgradeReport is the complete offline verification result for a Stage-2 sysupgrade .bin.
type SysupgradeReport struct {
	Path          string       `json:"path"`
	Size          int64        `json:"size"`
	MD5           string       `json:"md5"`
	SHA256        string       `json:"sha256"`
	Board         string       `json:"board"`
	KernelSize    int64        `json:"kernel_size"`
	KernelMD5     string       `json:"kernel_md5"`
	RootSize      int64        `json:"root_size"`
	RootMD5       string       `json:"root_md5"`
	HeadroomBytes int64        `json:"headroom_bytes"`
	FIT           FITImageInfo `json:"fit"`
	Warnings      []string     `json:"warnings,omitempty"`
}

func align4(n int) int {
	return (n + 3) &^ 3
}

func readCString(buf []byte, off int) (string, int, error) {
	if off < 0 || off >= len(buf) {
		return "", 0, errors.New("FDT string offset out of bounds")
	}
	end := bytes.IndexByte(buf[off:], 0)
	if end < 0 {
		return "", 0, errors.New("unterminated FDT string")
	}
	return string(buf[off : off+end]), off + end + 1, nil
}

func parseAddrProp(val []byte) (uint64, bool) {
	switch len(val) {
	case 4:
		return uint64(binary.BigEndian.Uint32(val)), true
	case 8:
		return binary.BigEndian.Uint64(val), true
	default:
		return 0, false
	}
}

// ParseFIT parses a raw Flattened Device Tree (FIT .itb) blob in pure Go without external tools.
func ParseFIT(data []byte) (*FITImageInfo, error) {
	if len(data) < 40 {
		return nil, fmt.Errorf("file too small for FDT/FIT header (%d bytes)", len(data))
	}
	magic := binary.BigEndian.Uint32(data[0:4])
	if magic != FDTHeaderMagic {
		return nil, fmt.Errorf("invalid FIT magic 0x%08x (expected 0xd00dfeed)", magic)
	}
	totalSize := binary.BigEndian.Uint32(data[4:8])
	offStruct := binary.BigEndian.Uint32(data[8:12])
	offStrings := binary.BigEndian.Uint32(data[12:16])
	sizeStrings := binary.BigEndian.Uint32(data[32:36])
	sizeStruct := binary.BigEndian.Uint32(data[36:40])

	if int64(totalSize) > int64(len(data)) || totalSize < 40 {
		return nil, fmt.Errorf("invalid FDT totalsize %d (file size %d)", totalSize, len(data))
	}
	if uint64(offStruct)+uint64(sizeStruct) > uint64(totalSize) {
		return nil, errors.New("FDT structure block exceeds totalsize")
	}
	if uint64(offStrings)+uint64(sizeStrings) > uint64(totalSize) {
		return nil, errors.New("FDT strings block exceeds totalsize")
	}

	structBuf := data[offStruct : offStruct+sizeStruct]
	strBuf := data[offStrings : offStrings+sizeStrings]

	type imageMeta struct {
		imgType  string
		desc     string
		hasLoad  bool
		load     uint64
		hasEntry bool
		entry    uint64
	}

	info := &FITImageInfo{TotalFDTSize: totalSize}
	images := map[string]*imageMeta{}
	hashSet := map[string]bool{}
	ramdiskSet := map[string]bool{}
	cfgRamdisk := map[string]string{}

	var stack []string
	pos := 0
	foundEnd := false

	for pos < len(structBuf) {
		if pos+4 > len(structBuf) {
			return nil, errors.New("truncated FDT token")
		}
		tok := binary.BigEndian.Uint32(structBuf[pos : pos+4])
		pos += 4

		switch tok {
		case fdtBeginNode:
			name, nextOff, err := readCString(structBuf, pos)
			if err != nil {
				return nil, fmt.Errorf("FDT node name: %w", err)
			}
			pos = align4(nextOff)
			stack = append(stack, name)
			if len(stack) == 3 && stack[1] == "images" {
				if _, ok := images[name]; !ok {
					images[name] = &imageMeta{}
				}
			}

		case fdtEndNode:
			if len(stack) == 0 {
				return nil, errors.New("unbalanced FDT_END_NODE")
			}
			stack = stack[:len(stack)-1]

		case fdtProp:
			if pos+8 > len(structBuf) {
				return nil, errors.New("truncated FDT_PROP header")
			}
			propLen := int(binary.BigEndian.Uint32(structBuf[pos : pos+4]))
			nameOff := int(binary.BigEndian.Uint32(structBuf[pos+4 : pos+8]))
			pos += 8
			if propLen < 0 || pos+propLen > len(structBuf) {
				return nil, errors.New("FDT_PROP payload out of bounds")
			}
			propVal := structBuf[pos : pos+propLen]
			pos = align4(pos + propLen)

			propName, _, err := readCString(strBuf, nameOff)
			if err != nil {
				return nil, fmt.Errorf("FDT property name: %w", err)
			}

			// Skip bulky binary payloads immediately (data / value).
			if propName == "data" {
				continue
			}

			// /configurations -> default
			if len(stack) == 2 && stack[1] == "configurations" && propName == "default" {
				info.DefaultConfig = strings.TrimRight(string(propVal), "\x00")
			}
			// /configurations/<cfg> -> ramdisk
			if len(stack) == 3 && stack[1] == "configurations" && propName == "ramdisk" {
				rd := strings.TrimRight(string(propVal), "\x00")
				if rd != "" {
					cfgRamdisk[stack[2]] = rd
					ramdiskSet[rd] = true
				}
			}
			// /images/<imgName> -> type / description / load / entry
			if len(stack) == 3 && stack[1] == "images" {
				im := images[stack[2]]
				switch propName {
				case "type":
					im.imgType = strings.TrimRight(string(propVal), "\x00")
				case "description":
					im.desc = strings.TrimRight(string(propVal), "\x00")
				case "load":
					if v, ok := parseAddrProp(propVal); ok {
						im.hasLoad = true
						im.load = v
					}
				case "entry":
					if v, ok := parseAddrProp(propVal); ok {
						im.hasEntry = true
						im.entry = v
					}
				}
			}
			// /images/<imgName>/hash* -> algo
			if len(stack) == 4 && stack[1] == "images" && strings.HasPrefix(stack[3], "hash") && propName == "algo" {
				algo := strings.TrimRight(string(propVal), "\x00")
				if algo != "" {
					hashSet[algo] = true
				}
			}

		case fdtNop:
			continue

		case fdtEnd:
			foundEnd = true
			pos = len(structBuf)

		default:
			return nil, fmt.Errorf("unknown FDT token 0x%08x at offset %d", tok, pos-4)
		}
	}

	if !foundEnd {
		return nil, errors.New("missing FDT_END token")
	}

	loadSet := map[string]bool{}
	entrySet := map[string]bool{}
	for name, im := range images {
		info.ImageNodes = append(info.ImageNodes, fmt.Sprintf("%s (%s)", name, im.imgType))
		if im.imgType == "ramdisk" || strings.HasPrefix(name, "ramdisk") {
			ramdiskSet[name] = true
		}
		if im.imgType == "kernel" {
			if im.desc != "" && info.KernelDescription == "" {
				info.KernelDescription = im.desc
			}
			if im.hasLoad {
				loadSet[fmt.Sprintf("0x%08x", im.load)] = true
			}
			if im.hasEntry {
				entrySet[fmt.Sprintf("0x%08x", im.entry)] = true
			}
		}
	}
	sort.Strings(info.ImageNodes)
	for k := range loadSet {
		info.KernelLoads = append(info.KernelLoads, k)
	}
	sort.Strings(info.KernelLoads)
	for k := range entrySet {
		info.KernelEntries = append(info.KernelEntries, k)
	}
	sort.Strings(info.KernelEntries)
	for k := range hashSet {
		info.HashAlgos = append(info.HashAlgos, k)
	}
	sort.Strings(info.HashAlgos)
	for k := range ramdiskSet {
		info.RamdiskNodes = append(info.RamdiskNodes, k)
	}
	sort.Strings(info.RamdiskNodes)
	info.HasRamdisk = len(info.RamdiskNodes) > 0 || cfgRamdisk[info.DefaultConfig] != ""

	return info, nil
}

// ValidateMF289FUBoot enforces Vodafone DE B08 U-Boot 2012.07 compatibility rules on a parsed FIT.
func ValidateMF289FUBoot(info *FITImageInfo, allowRamdisk bool) error {
	if info.DefaultConfig != ExpectedDefaultConfig {
		return fmt.Errorf("unexpected FIT default configuration %q (expected %q)", info.DefaultConfig, ExpectedDefaultConfig)
	}
	expectedHex := fmt.Sprintf("0x%08x", ExpectedLoadEntry)
	if len(info.KernelLoads) != 1 || info.KernelLoads[0] != expectedHex {
		return fmt.Errorf("unexpected kernel Load Address %v (expected %s)", info.KernelLoads, expectedHex)
	}
	if len(info.KernelEntries) != 1 || info.KernelEntries[0] != expectedHex {
		return fmt.Errorf("unexpected kernel Entry Point %v (expected %s)", info.KernelEntries, expectedHex)
	}
	if len(info.HashAlgos) == 0 {
		return errors.New("FIT contains no hash nodes")
	}
	var unsupported []string
	for _, a := range info.HashAlgos {
		if !allowedUBootHashes[strings.ToLower(a)] {
			unsupported = append(unsupported, a)
		}
	}
	if len(unsupported) > 0 {
		return fmt.Errorf("unsupported FIT hash algorithm(s) %v for DE B08 U-Boot 2012.07 (only crc32/sha1/md5 supported)", unsupported)
	}
	if info.HasRamdisk {
		msg := "FIT contains an external ramdisk node. DE B08 U-Boot 2012.07 ft_board_setup() can overwrite tail bytes of small ramdisk-1 overlays with its stack. Use the unmodified official OpenWrt initramfs or a Buildroot initramfs without FIT ramdisk-1."
		info.Warnings = append(info.Warnings, msg)
		if !allowRamdisk {
			return errors.New(msg)
		}
	}
	return nil
}

// VerifyInitramfs verifies a Stage-1 initramfs-zImage.itb file on disk.
func VerifyInitramfs(path string, allowRamdisk bool) (*InitramfsReport, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read initramfs: %w", err)
	}
	info, err := ParseFIT(data)
	if err != nil {
		return nil, err
	}
	if err := ValidateMF289FUBoot(info, allowRamdisk); err != nil {
		return nil, err
	}
	sz := int64(len(data))
	neededLEBs := (sz + ExpectedLEBSize - 1) / ExpectedLEBSize
	if sz > MTD17Size-MinMTD17Headroom {
		return nil, fmt.Errorf("initramfs image too large (%d bytes, %d LEBs)", sz, neededLEBs)
	}
	m := md5.Sum(data)
	s := sha256.Sum256(data)
	return &InitramfsReport{
		Path:       path,
		Size:       sz,
		NeededLEBs: neededLEBs,
		MD5:        hex.EncodeToString(m[:]),
		SHA256:     hex.EncodeToString(s[:]),
		FIT:        *info,
		Warnings:   append([]string(nil), info.Warnings...),
	}, nil
}

// VerifySysupgrade verifies a Stage-2 squashfs-sysupgrade.bin tar archive offline.
func VerifySysupgrade(path string) (*SysupgradeReport, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read sysupgrade: %w", err)
	}
	imgMD5 := md5.Sum(raw)
	imgSHA := sha256.Sum256(raw)

	var reader io.Reader = bytes.NewReader(raw)
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("gzip reader: %w", err)
		}
		defer gz.Close()
		reader = gz
	}

	tr := tar.NewReader(reader)
	var controlBytes, kernelBytes, rootBytes []byte
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("invalid sysupgrade tar archive: %w", err)
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		switch name {
		case "sysupgrade-zte_mf289f/CONTROL":
			controlBytes, err = io.ReadAll(tr)
		case "sysupgrade-zte_mf289f/kernel":
			kernelBytes, err = io.ReadAll(tr)
		case "sysupgrade-zte_mf289f/root":
			rootBytes, err = io.ReadAll(tr)
		default:
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read tar entry %s: %w", name, err)
		}
	}

	if len(controlBytes) == 0 {
		return nil, errors.New("missing sysupgrade-zte_mf289f/CONTROL in archive")
	}
	if len(kernelBytes) == 0 {
		return nil, errors.New("missing sysupgrade-zte_mf289f/kernel in archive")
	}
	if len(rootBytes) == 0 {
		return nil, errors.New("missing sysupgrade-zte_mf289f/root in archive")
	}

	boardOK := false
	for _, line := range strings.Split(strings.ReplaceAll(string(controlBytes), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == ExpectedBoardControl {
			boardOK = true
			break
		}
	}
	if !boardOK {
		return nil, fmt.Errorf("CONTROL board mismatch (expected %q, got %q)", ExpectedBoardControl, strings.TrimSpace(string(controlBytes)))
	}

	if len(rootBytes) < 4 || string(rootBytes[:4]) != "hsqs" {
		return nil, fmt.Errorf("root is not a valid SquashFS image (magic=%x)", rootBytes[:min(4, len(rootBytes))])
	}

	fitInfo, err := ParseFIT(kernelBytes)
	if err != nil {
		return nil, fmt.Errorf("sysupgrade kernel FIT invalid: %w", err)
	}
	if err := ValidateMF289FUBoot(fitInfo, false); err != nil {
		return nil, fmt.Errorf("sysupgrade kernel incompatible with DE B08 U-Boot: %w", err)
	}

	headroom := MTD17Size - int64(len(kernelBytes)+len(rootBytes))
	if headroom < MinMTD17Headroom {
		return nil, fmt.Errorf("insufficient mtd17 headroom: %d bytes remaining (need >= %d)", headroom, MinMTD17Headroom)
	}

	kMD5 := md5.Sum(kernelBytes)
	rMD5 := md5.Sum(rootBytes)

	return &SysupgradeReport{
		Path:          path,
		Size:          int64(len(raw)),
		MD5:           hex.EncodeToString(imgMD5[:]),
		SHA256:        hex.EncodeToString(imgSHA[:]),
		Board:         "zte_mf289f",
		KernelSize:    int64(len(kernelBytes)),
		KernelMD5:     hex.EncodeToString(kMD5[:]),
		RootSize:      int64(len(rootBytes)),
		RootMD5:       hex.EncodeToString(rMD5[:]),
		HeadroomBytes: headroom,
		FIT:           *fitInfo,
		Warnings:      append([]string(nil), fitInfo.Warnings...),
	}, nil
}

// BackupAuditReport summarizes offline bootloader, ART calibration, and UBI/FIT checks on a saved backup.
type BackupAuditReport struct {
	UBootBanner     string   `json:"uboot_banner"`
	IsUBoot201207   bool     `json:"is_uboot_2012_07"`
	IsVodafoneDE    bool     `json:"is_vodafone_de"`
	HasBootIPQ      bool     `json:"has_bootipq"`
	ARTValid        bool     `json:"art_valid"`
	HardwareVariant string   `json:"hardware_variant"` // "Ver.A(T2)", "Ver.A(T1)", or "unknown"
	MTD17HasUBI     bool     `json:"mtd17_has_ubi"`
	MTD17HasRawFIT  bool     `json:"mtd17_has_raw_fit"`
	Warnings        []string `json:"warnings,omitempty"`
}

func isAllFF(b []byte) bool {
	for _, c := range b {
		if c != 0xff {
			return false
		}
	}
	return true
}

func extractPrintableBanner(data []byte, prefix []byte) string {
	idx := bytes.Index(data, prefix)
	if idx < 0 {
		return ""
	}
	end := idx
	maxEnd := min(len(data), idx+160)
	for end < maxEnd && data[end] >= 0x20 && data[end] <= 0x7e {
		end++
	}
	return strings.TrimSpace(string(data[idx:end]))
}

// AuditBackupBytes inspects raw mtd06 (0:APPSBL), mtd09 (0:ART), and mtd17 (rootfs) dumps offline.
func AuditBackupBytes(mtd06, mtd09, mtd17 []byte) (*BackupAuditReport, error) {
	rep := &BackupAuditReport{HardwareVariant: "unknown"}

	if len(mtd06) != 786432 {
		return nil, fmt.Errorf("mtd06.bin size mismatch: got %d bytes, expected 786432", len(mtd06))
	}
	if len(mtd09) != 524288 {
		return nil, fmt.Errorf("mtd09.bin size mismatch: got %d bytes, expected 524288", len(mtd09))
	}
	if len(mtd17) != int(MTD17Size) {
		return nil, fmt.Errorf("mtd17.bin size mismatch: got %d bytes, expected %d", len(mtd17), MTD17Size)
	}

	rep.UBootBanner = extractPrintableBanner(mtd06, []byte("U-Boot 2012.07"))
	if rep.UBootBanner == "" {
		rep.UBootBanner = extractPrintableBanner(mtd06, []byte("U-Boot "))
	}
	rep.IsUBoot201207 = bytes.Contains(mtd06, []byte("U-Boot 2012.07"))
	rep.IsVodafoneDE = bytes.Contains(mtd06, []byte("VDFDE_CPE"))
	rep.HasBootIPQ = bytes.Contains(mtd06, []byte("bootipq"))

	if !rep.IsUBoot201207 {
		rep.Warnings = append(rep.Warnings, "U-Boot 2012.07 banner not detected in mtd06.bin — verify bootloader compatibility before flashing.")
	}
	if !rep.IsVodafoneDE {
		rep.Warnings = append(rep.Warnings, "Vodafone DE build marker (VDFDE_CPE) not found in mtd06.bin — non-DE regional firmwares may differ.")
	}

	art2gPopulated := !isAllFF(mtd09[0x1000 : 0x1000+256])
	art5gPopulated := !isAllFF(mtd09[0x5000 : 0x5000+256])
	artPciePopulated := !isAllFF(mtd09[0x9000 : 0x9000+256])
	rep.ARTValid = art2gPopulated && art5gPopulated
	if !rep.ARTValid {
		return nil, errors.New("mtd09.bin (0:ART) appears blank or invalid at Wi-Fi calibration offsets 0x1000/0x5000")
	}
	if artPciePopulated {
		rep.HardwareVariant = "Ver.A(T1)"
	} else {
		rep.HardwareVariant = "Ver.A(T2)"
	}

	rep.MTD17HasUBI = bytes.Contains(mtd17[:min(len(mtd17), 512*1024)], []byte("UBI#"))
	fitMagic := []byte{0xd0, 0x0d, 0xfe, 0xed}
	rep.MTD17HasRawFIT = bytes.Contains(mtd17[:min(len(mtd17), 2*1024*1024)], fitMagic)
	if !rep.MTD17HasRawFIT {
		// UBI wear-leveling can place LEB 0 of ubi0_0 anywhere in mtd17.
		// On 128 KiB PEB / 2 KiB page SPI-NAND, UBI LEB data starts at PEB offset 0x1000.
		const pebSize = 131072
		const lebDataOff = 4096
		for off := lebDataOff; off+4 <= len(mtd17); off += pebSize {
			if bytes.Equal(mtd17[off:off+4], fitMagic) {
				rep.MTD17HasRawFIT = true
				break
			}
		}
	}
	if !rep.MTD17HasUBI {
		return nil, errors.New("mtd17.bin does not contain a UBI# header")
	}
	if !rep.MTD17HasRawFIT {
		rep.Warnings = append(rep.Warnings, "Raw unsigned FIT magic (0xd00dfeed) not found in mtd17.bin — confirm Secure Boot is OFF on live ubi0_0 before Stage 1.")
	}

	return rep, nil
}

// AuditBackupDir reads mtd06.bin, mtd09.bin, and mtd17.bin from dir and runs offline checks.
func AuditBackupDir(dir string) (*BackupAuditReport, error) {
	m6, err := os.ReadFile(filepath.Join(dir, "mtd06.bin"))
	if err != nil {
		return nil, fmt.Errorf("read mtd06.bin: %w", err)
	}
	m9, err := os.ReadFile(filepath.Join(dir, "mtd09.bin"))
	if err != nil {
		return nil, fmt.Errorf("read mtd09.bin: %w", err)
	}
	m17, err := os.ReadFile(filepath.Join(dir, "mtd17.bin"))
	if err != nil {
		return nil, fmt.Errorf("read mtd17.bin: %w", err)
	}
	return AuditBackupBytes(m6, m9, m17)
}
