package fit

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/device"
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
	ExpectedLEBSize       = device.ExpectedLEBSize
	MTD17Size             = device.RootfsSize // Kept for API compatibility.
	MinMTD17Headroom      = device.MinRootfsHeadroom
	maxFirmwareFileBytes  = int64(32 * 1024 * 1024)
	maxExpandedTarBytes   = int64(64 * 1024 * 1024)
)

var allowedUBootHashes = map[string]bool{
	"crc32": true,
	"sha1":  true,
	"md5":   true,
}

// FITImageInfo holds parsed metadata from a U-Boot Flattened Image Tree (FDT/FIT).
type FITImageInfo struct {
	DefaultConfig         string   `json:"default_config"`
	KernelDescription     string   `json:"kernel_description,omitempty"`
	KernelLoads           []string `json:"kernel_loads"`
	KernelEntries         []string `json:"kernel_entries"`
	HashAlgos             []string `json:"hash_algos"`
	VerifiedHashNodes     int      `json:"verified_hash_nodes"`
	HasRamdisk            bool     `json:"has_ramdisk"`
	RamdiskNodes          []string `json:"ramdisk_nodes,omitempty"`
	ImageNodes            []string `json:"image_nodes"`
	DefaultKernel         string   `json:"default_kernel,omitempty"`
	DefaultFDT            string   `json:"default_fdt,omitempty"`
	DeviceTreeModel       string   `json:"device_tree_model,omitempty"`
	DeviceTreeCompatibles []string `json:"device_tree_compatibles,omitempty"`
	TotalFDTSize          uint32   `json:"total_fdt_size"`
	Warnings              []string `json:"warnings,omitempty"`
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
	DeviceID   string       `json:"device_id"`
	Board      string       `json:"board"`
}

// SysupgradeReport is the complete offline verification result for a Stage-2 sysupgrade .bin.
type SysupgradeReport struct {
	Path                 string       `json:"path"`
	Size                 int64        `json:"size"`
	MD5                  string       `json:"md5"`
	SHA256               string       `json:"sha256"`
	Board                string       `json:"board"`
	KernelSize           int64        `json:"kernel_size"`
	KernelMD5            string       `json:"kernel_md5"`
	RootSize             int64        `json:"root_size"`
	RootMD5              string       `json:"root_md5"`
	OpenWrtRelease       string       `json:"openwrt_release"`
	RootfsPackageManager string       `json:"rootfs_package_manager"`
	RootfsPackageCount   int          `json:"rootfs_package_count"`
	RootfsPackages       []string     `json:"rootfs_packages,omitempty"`
	RootfsVerifiedFiles  []string     `json:"rootfs_verified_files"`
	HeadroomBytes        int64        `json:"headroom_bytes"`
	FIT                  FITImageInfo `json:"fit"`
	Warnings             []string     `json:"warnings,omitempty"`
	DeviceID             string       `json:"device_id"`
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
		data     []byte
	}
	type hashMeta struct {
		algo  string
		value []byte
	}

	info := &FITImageInfo{TotalFDTSize: totalSize}
	images := map[string]*imageMeta{}
	hashes := map[string]map[string]*hashMeta{}
	hashSet := map[string]bool{}
	ramdiskSet := map[string]bool{}
	cfgRamdisk := map[string]string{}
	cfgKernel := map[string]string{}
	cfgFDT := map[string]string{}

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
			if len(stack) == 4 && stack[1] == "images" && strings.HasPrefix(name, "hash") {
				if hashes[stack[2]] == nil {
					hashes[stack[2]] = make(map[string]*hashMeta)
				}
				if hashes[stack[2]][name] == nil {
					hashes[stack[2]][name] = &hashMeta{}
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

			// Keep references to FIT payloads. The default flat device tree is
			// parsed after its type and configuration reference are known.
			if propName == "data" {
				if len(stack) == 3 && stack[1] == "images" {
					images[stack[2]].data = propVal
				}
				continue
			}

			// /configurations -> default
			if len(stack) == 2 && stack[1] == "configurations" && propName == "default" {
				info.DefaultConfig = strings.TrimRight(string(propVal), "\x00")
			}
			// /configurations/<cfg> -> selected payloads
			if len(stack) == 3 && stack[1] == "configurations" && propName == "kernel" {
				cfgKernel[stack[2]] = strings.TrimRight(string(propVal), "\x00")
			}
			if len(stack) == 3 && stack[1] == "configurations" && propName == "ramdisk" {
				rd := strings.TrimRight(string(propVal), "\x00")
				if rd != "" {
					cfgRamdisk[stack[2]] = rd
					ramdiskSet[rd] = true
				}
			}
			if len(stack) == 3 && stack[1] == "configurations" && propName == "fdt" {
				cfgFDT[stack[2]] = strings.TrimRight(string(propVal), "\x00")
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
			// /images/<imgName>/hash* -> algorithm and expected digest.
			if len(stack) == 4 && stack[1] == "images" && strings.HasPrefix(stack[3], "hash") {
				if hashes[stack[2]] == nil {
					hashes[stack[2]] = make(map[string]*hashMeta)
				}
				hash := hashes[stack[2]][stack[3]]
				if hash == nil {
					hash = &hashMeta{}
					hashes[stack[2]][stack[3]] = hash
				}
				switch propName {
				case "algo":
					hash.algo = strings.TrimRight(string(propVal), "\x00")
					if hash.algo != "" {
						hashSet[hash.algo] = true
					}
				case "value":
					hash.value = append([]byte(nil), propVal...)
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

	verifiedByImage := make(map[string]int)
	for imageName, imageHashes := range hashes {
		image := images[imageName]
		if image == nil {
			return nil, fmt.Errorf("hash node references missing image %q", imageName)
		}
		for nodeName, hash := range imageHashes {
			if hash.algo == "" || len(hash.value) == 0 {
				return nil, fmt.Errorf("FIT image %s/%s has incomplete hash metadata", imageName, nodeName)
			}
			if len(image.data) == 0 {
				return nil, fmt.Errorf("FIT image %s/%s hashes missing embedded data", imageName, nodeName)
			}
			got, supported := calculateFITHash(hash.algo, image.data)
			if !supported {
				continue // ValidateUBoot reports unsupported algorithms with device context.
			}
			if !bytes.Equal(got, hash.value) {
				return nil, fmt.Errorf("FIT image %s/%s %s digest mismatch", imageName, nodeName, hash.algo)
			}
			verifiedByImage[imageName]++
			info.VerifiedHashNodes++
		}
	}

	loadSet := map[string]bool{}
	entrySet := map[string]bool{}
	for name, im := range images {
		info.ImageNodes = append(info.ImageNodes, fmt.Sprintf("%s (%s)", name, im.imgType))
		if im.imgType == "ramdisk" || strings.HasPrefix(name, "ramdisk") {
			ramdiskSet[name] = true
		}
		if im.imgType == "kernel" {
			if verifiedByImage[name] == 0 {
				return nil, fmt.Errorf("FIT kernel image %s has no verified hash", name)
			}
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
	info.DefaultKernel = cfgKernel[info.DefaultConfig]
	if info.DefaultKernel == "" {
		return nil, fmt.Errorf("default configuration %q has no kernel reference", info.DefaultConfig)
	}
	defaultKernel, ok := images[info.DefaultKernel]
	if !ok || defaultKernel.imgType != "kernel" || len(defaultKernel.data) == 0 {
		return nil, fmt.Errorf("default configuration references invalid kernel image %q", info.DefaultKernel)
	}
	if verifiedByImage[info.DefaultKernel] == 0 {
		return nil, fmt.Errorf("default kernel image %q has no verified hash", info.DefaultKernel)
	}
	info.DefaultFDT = cfgFDT[info.DefaultConfig]
	if info.DefaultFDT == "" {
		return nil, fmt.Errorf("default configuration %q has no FDT reference", info.DefaultConfig)
	}
	defaultFDT, ok := images[info.DefaultFDT]
	if !ok || defaultFDT.imgType != "flat_dt" || len(defaultFDT.data) == 0 {
		return nil, fmt.Errorf("default configuration references invalid FDT image %q", info.DefaultFDT)
	}
	if verifiedByImage[info.DefaultFDT] == 0 {
		return nil, fmt.Errorf("default FDT image %q has no verified hash", info.DefaultFDT)
	}
	model, compatibles, err := parseRootIdentity(defaultFDT.data)
	if err != nil {
		return nil, fmt.Errorf("parse embedded device tree %q: %w", info.DefaultFDT, err)
	}
	info.DeviceTreeModel = model
	info.DeviceTreeCompatibles = compatibles

	if defaultRamdisk := cfgRamdisk[info.DefaultConfig]; defaultRamdisk != "" {
		im, ok := images[defaultRamdisk]
		if !ok || im.imgType != "ramdisk" || len(im.data) == 0 {
			return nil, fmt.Errorf("default configuration references invalid ramdisk image %q", defaultRamdisk)
		}
		if verifiedByImage[defaultRamdisk] == 0 {
			return nil, fmt.Errorf("default ramdisk image %q has no verified hash", defaultRamdisk)
		}
	}

	return info, nil
}

func calculateFITHash(algo string, data []byte) ([]byte, bool) {
	switch strings.ToLower(algo) {
	case "crc32":
		var out [4]byte
		binary.BigEndian.PutUint32(out[:], crc32.ChecksumIEEE(data))
		return out[:], true
	case "sha1":
		sum := sha1.Sum(data)
		return sum[:], true
	case "md5":
		sum := md5.Sum(data)
		return sum[:], true
	case "sha256":
		sum := sha256.Sum256(data)
		return sum[:], true
	default:
		return nil, false
	}
}

func parseRootIdentity(data []byte) (string, []string, error) {
	if len(data) < 40 || binary.BigEndian.Uint32(data[:4]) != FDTHeaderMagic {
		return "", nil, errors.New("invalid embedded FDT header")
	}
	total := binary.BigEndian.Uint32(data[4:8])
	offStruct := binary.BigEndian.Uint32(data[8:12])
	offStrings := binary.BigEndian.Uint32(data[12:16])
	sizeStrings := binary.BigEndian.Uint32(data[32:36])
	sizeStruct := binary.BigEndian.Uint32(data[36:40])
	if total < 40 || uint64(total) > uint64(len(data)) || uint64(offStruct)+uint64(sizeStruct) > uint64(total) || uint64(offStrings)+uint64(sizeStrings) > uint64(total) {
		return "", nil, errors.New("embedded FDT bounds invalid")
	}
	structBuf := data[offStruct : offStruct+sizeStruct]
	strBuf := data[offStrings : offStrings+sizeStrings]
	depth, pos := 0, 0
	var model string
	var compatibles []string
	for pos+4 <= len(structBuf) {
		tok := binary.BigEndian.Uint32(structBuf[pos : pos+4])
		pos += 4
		switch tok {
		case fdtBeginNode:
			_, next, err := readCString(structBuf, pos)
			if err != nil {
				return "", nil, err
			}
			pos = align4(next)
			depth++
		case fdtEndNode:
			depth--
		case fdtProp:
			if pos+8 > len(structBuf) {
				return "", nil, errors.New("truncated embedded FDT property")
			}
			propLen := int(binary.BigEndian.Uint32(structBuf[pos : pos+4]))
			nameOff := int(binary.BigEndian.Uint32(structBuf[pos+4 : pos+8]))
			pos += 8
			if propLen < 0 || pos+propLen > len(structBuf) {
				return "", nil, errors.New("embedded FDT property out of bounds")
			}
			val := structBuf[pos : pos+propLen]
			pos = align4(pos + propLen)
			name, _, err := readCString(strBuf, nameOff)
			if err != nil {
				return "", nil, err
			}
			if depth == 1 {
				switch name {
				case "model":
					model = strings.TrimRight(string(val), "\x00")
				case "compatible":
					for _, compatible := range strings.Split(strings.TrimRight(string(val), "\x00"), "\x00") {
						if compatible != "" {
							compatibles = append(compatibles, compatible)
						}
					}
				}
			}
		case fdtNop:
		case fdtEnd:
			if len(compatibles) == 0 {
				return "", nil, errors.New("embedded FDT has no root compatible property")
			}
			return model, compatibles, nil
		default:
			return "", nil, fmt.Errorf("unexpected embedded FDT token 0x%08x", tok)
		}
	}
	return "", nil, errors.New("embedded FDT is missing FDT_END")
}

func profileFromFIT(info *FITImageInfo) (device.Profile, error) {
	var found []device.Profile
	for _, profile := range device.Profiles() {
		for _, compatible := range info.DeviceTreeCompatibles {
			if compatible == profile.FITCompatible {
				found = append(found, profile)
				break
			}
		}
	}
	if len(found) != 1 {
		return device.Profile{}, fmt.Errorf("embedded device tree identifies %v, expected exactly one supported ZTE profile", info.DeviceTreeCompatibles)
	}
	return found[0], nil
}

// ValidateMF289FUBoot enforces Vodafone DE B08 U-Boot 2012.07 compatibility rules on a parsed FIT.
func ValidateMF289FUBoot(info *FITImageInfo, allowRamdisk bool) error {
	profile, _ := device.ByID(device.MF289F)
	return ValidateUBoot(info, profile, allowRamdisk)
}

// ValidateUBoot enforces the shared IPQ4019 U-Boot constraints and exact DT identity.
func ValidateUBoot(info *FITImageInfo, profile device.Profile, allowRamdisk bool) error {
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
		return fmt.Errorf("unsupported FIT hash algorithm(s) %v for the supported U-Boot 2012.07 builds (only crc32/sha1/md5 supported)", unsupported)
	}
	if info.HasRamdisk {
		msg := "fit contains an external ramdisk node; the supported U-Boot 2012.07 builds can overwrite tail bytes of small ramdisk-1 overlays with their stack; use the unmodified official OpenWrt initramfs or a Buildroot initramfs without FIT ramdisk-1"
		info.Warnings = append(info.Warnings, msg)
		if !allowRamdisk {
			return errors.New(msg)
		}
	}
	detected, err := profileFromFIT(info)
	if err != nil {
		return err
	}
	if detected.ID != profile.ID {
		return fmt.Errorf("embedded device tree is for %s (%s), expected %s (%s)", detected.Model, detected.OpenWrtBoard, profile.Model, profile.OpenWrtBoard)
	}
	return nil
}

// VerifyInitramfs verifies a Stage-1 initramfs-zImage.itb file on disk.
func VerifyInitramfs(path string, allowRamdisk bool) (*InitramfsReport, error) {
	stat, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat initramfs: %w", err)
	}
	if stat.Size() > maxFirmwareFileBytes {
		return nil, fmt.Errorf("initramfs exceeds %d-byte verification limit", maxFirmwareFileBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read initramfs: %w", err)
	}
	info, err := ParseFIT(data)
	if err != nil {
		return nil, err
	}
	profile, err := profileFromFIT(info)
	if err != nil {
		return nil, err
	}
	if err := ValidateUBoot(info, profile, allowRamdisk); err != nil {
		return nil, err
	}
	sz := int64(len(data))
	neededLEBs := (sz + ExpectedLEBSize - 1) / ExpectedLEBSize
	if sz > device.RootfsSize-device.MinRootfsHeadroom {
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
		DeviceID:   profile.ID,
		Board:      profile.OpenWrtProfile,
	}, nil
}

// VerifyInitramfsForProfile also requires one caller-selected device.
func VerifyInitramfsForProfile(path, profileID string, allowRamdisk bool) (*InitramfsReport, error) {
	rep, err := VerifyInitramfs(path, allowRamdisk)
	if err != nil {
		return nil, err
	}
	if rep.DeviceID != profileID {
		return nil, fmt.Errorf("initramfs is for %s, expected %s", rep.DeviceID, profileID)
	}
	return rep, nil
}

// VerifySysupgrade verifies a Stage-2 squashfs-sysupgrade.bin tar archive offline.
func VerifySysupgrade(path string) (*SysupgradeReport, error) {
	return verifySysupgrade(path, "")
}

func verifySysupgrade(path, defaults string) (*SysupgradeReport, error) {
	stat, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat sysupgrade: %w", err)
	}
	if stat.Size() > maxFirmwareFileBytes {
		return nil, fmt.Errorf("sysupgrade exceeds %d-byte verification limit", maxFirmwareFileBytes)
	}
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

	expandedReader := &io.LimitedReader{R: reader, N: maxExpandedTarBytes + 1}
	tr := tar.NewReader(expandedReader)
	type archiveParts struct{ control, kernel, root []byte }
	parts := make(map[string]*archiveParts)
	seenParts := make(map[string]bool)
	for _, profile := range device.Profiles() {
		parts[profile.ID] = &archiveParts{}
	}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("invalid sysupgrade tar archive: %w", err)
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		matched := false
		for _, profile := range device.Profiles() {
			prefix := "sysupgrade-" + profile.OpenWrtProfile + "/"
			if !strings.HasPrefix(name, prefix) {
				continue
			}
			matched = true
			partName := strings.TrimPrefix(name, prefix)
			partKey := profile.ID + "/" + partName
			switch partName {
			case "CONTROL":
				if seenParts[partKey] {
					return nil, fmt.Errorf("duplicate sysupgrade tar entry %s", name)
				}
				seenParts[partKey] = true
				parts[profile.ID].control, err = readFirmwareTarPart(tr, name)
			case "kernel":
				if seenParts[partKey] {
					return nil, fmt.Errorf("duplicate sysupgrade tar entry %s", name)
				}
				seenParts[partKey] = true
				parts[profile.ID].kernel, err = readFirmwareTarPart(tr, name)
			case "root":
				if seenParts[partKey] {
					return nil, fmt.Errorf("duplicate sysupgrade tar entry %s", name)
				}
				seenParts[partKey] = true
				parts[profile.ID].root, err = readFirmwareTarPart(tr, name)
			default:
				matched = false
			}
			break
		}
		if !matched {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read tar entry %s: %w", name, err)
		}
	}
	// tar.Reader stops at the archive end marker, before gzip necessarily
	// verifies its trailer. Drain the bounded stream so truncated/corrupt gzip
	// data and expansion beyond the cap cannot be accepted as a valid archive.
	if _, err := io.Copy(io.Discard, expandedReader); err != nil {
		return nil, fmt.Errorf("invalid compressed sysupgrade stream: %w", err)
	}
	if expandedReader.N == 0 {
		return nil, fmt.Errorf("expanded sysupgrade archive exceeds %d-byte verification limit", maxExpandedTarBytes)
	}

	var profile device.Profile
	var selected *archiveParts
	for _, candidate := range device.Profiles() {
		p := parts[candidate.ID]
		if len(p.control)+len(p.kernel)+len(p.root) == 0 {
			continue
		}
		if selected != nil {
			return nil, errors.New("sysupgrade archive contains more than one supported device profile")
		}
		profile, selected = candidate, p
	}
	if selected == nil {
		return nil, errors.New("sysupgrade archive contains no supported ZTE profile")
	}
	controlBytes, kernelBytes, rootBytes := selected.control, selected.kernel, selected.root
	prefix := "sysupgrade-" + profile.OpenWrtProfile
	if len(controlBytes) == 0 || len(kernelBytes) == 0 || len(rootBytes) == 0 {
		return nil, fmt.Errorf("incomplete %s archive (CONTROL=%v kernel=%v root=%v)", prefix, len(controlBytes) > 0, len(kernelBytes) > 0, len(rootBytes) > 0)
	}

	boardOK := false
	for _, line := range strings.Split(strings.ReplaceAll(string(controlBytes), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "BOARD="+profile.OpenWrtProfile {
			boardOK = true
			break
		}
	}
	if !boardOK {
		return nil, fmt.Errorf("CONTROL board mismatch (expected %q, got %q)", "BOARD="+profile.OpenWrtProfile, strings.TrimSpace(string(controlBytes)))
	}

	if len(rootBytes) < 4 || string(rootBytes[:4]) != "hsqs" {
		return nil, fmt.Errorf("root is not a valid SquashFS image (magic=%x)", rootBytes[:min(4, len(rootBytes))])
	}
	rootAudit, err := auditRootFS(rootBytes, profile, defaults)
	if err != nil {
		return nil, fmt.Errorf("root filesystem audit failed: %w", err)
	}

	fitInfo, err := ParseFIT(kernelBytes)
	if err != nil {
		return nil, fmt.Errorf("sysupgrade kernel FIT invalid: %w", err)
	}
	if err := ValidateUBoot(fitInfo, profile, false); err != nil {
		return nil, fmt.Errorf("sysupgrade kernel incompatible with %s U-Boot: %w", profile.Model, err)
	}

	headroom := device.RootfsSize - int64(len(kernelBytes)+len(rootBytes))
	if headroom < device.MinRootfsHeadroom {
		return nil, fmt.Errorf("insufficient rootfs headroom: %d bytes remaining (need >= %d)", headroom, device.MinRootfsHeadroom)
	}

	kMD5 := md5.Sum(kernelBytes)
	rMD5 := md5.Sum(rootBytes)

	return &SysupgradeReport{
		Path:                 path,
		Size:                 int64(len(raw)),
		MD5:                  hex.EncodeToString(imgMD5[:]),
		SHA256:               hex.EncodeToString(imgSHA[:]),
		Board:                profile.OpenWrtProfile,
		DeviceID:             profile.ID,
		KernelSize:           int64(len(kernelBytes)),
		KernelMD5:            hex.EncodeToString(kMD5[:]),
		RootSize:             int64(len(rootBytes)),
		RootMD5:              hex.EncodeToString(rMD5[:]),
		OpenWrtRelease:       rootAudit.Release,
		RootfsPackageManager: rootAudit.PackageManager,
		RootfsPackageCount:   rootAudit.PackageCount,
		RootfsPackages:       rootAudit.Packages,
		RootfsVerifiedFiles:  rootAudit.VerifiedFiles,
		HeadroomBytes:        headroom,
		FIT:                  *fitInfo,
		Warnings:             append([]string(nil), fitInfo.Warnings...),
	}, nil
}

func readFirmwareTarPart(r io.Reader, name string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxFirmwareFileBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxFirmwareFileBytes {
		return nil, fmt.Errorf("tar entry %s exceeds %d-byte verification limit", name, maxFirmwareFileBytes)
	}
	return data, nil
}

// VerifySysupgradeForProfile also requires one caller-selected device.
func VerifySysupgradeForProfile(path, profileID string) (*SysupgradeReport, error) {
	return VerifySysupgradeForBuild(path, profileID, "", "")
}

// VerifySysupgradeForBuild compares the actual SquashFS with the requested
// release and, for personalized builds, the exact submitted first-boot script.
// Empty values mean the caller did not request that part of the build.
func VerifySysupgradeForBuild(path, profileID, release, defaults string) (*SysupgradeReport, error) {
	rep, err := verifySysupgrade(path, defaults)
	if err != nil {
		return nil, err
	}
	if rep.DeviceID != profileID {
		return nil, fmt.Errorf("sysupgrade is for %s, expected %s", rep.DeviceID, profileID)
	}
	if release != "" && rep.OpenWrtRelease != release {
		return nil, fmt.Errorf("sysupgrade contains OpenWrt %q, expected %q", rep.OpenWrtRelease, release)
	}
	return rep, nil
}

// BackupAuditReport summarizes offline bootloader, ART calibration, and UBI/FIT checks on a saved backup.
type BackupAuditReport struct {
	DeviceID        string   `json:"device_id"`
	RootfsMTD       int      `json:"rootfs_mtd"`
	UBootBanner     string   `json:"uboot_banner"`
	IsUBoot201207   bool     `json:"is_uboot_2012_07"`
	IsVodafoneDE    bool     `json:"is_vodafone_de"`
	HasBootIPQ      bool     `json:"has_bootipq"`
	ARTValid        bool     `json:"art_valid"`
	HardwareVariant string   `json:"hardware_variant"` // "Ver.A(T2)", "Ver.A(T1)", or "unknown"
	MTD17HasUBI     bool     `json:"mtd17_has_ubi"`
	MTD17HasRawFIT  bool     `json:"mtd17_has_raw_fit"`
	RootfsHasUBI    bool     `json:"rootfs_has_ubi"`
	RootfsHasRawFIT bool     `json:"rootfs_has_raw_fit"`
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

// AuditBackupBytesForProfile inspects the profile's raw U-Boot, ART, and rootfs dumps offline.
func AuditBackupBytesForProfile(profile device.Profile, uboot, art, rootfs []byte) (*BackupAuditReport, error) {
	rep := &BackupAuditReport{DeviceID: profile.ID, RootfsMTD: profile.RootfsMTD, HardwareVariant: "unknown"}

	if len(uboot) != 786432 {
		return nil, fmt.Errorf("mtd%02d.bin size mismatch: got %d bytes, expected 786432", profile.UBootMTD, len(uboot))
	}
	if len(art) != 524288 {
		return nil, fmt.Errorf("mtd%02d.bin size mismatch: got %d bytes, expected 524288", profile.ARTMTD, len(art))
	}
	if len(rootfs) != int(device.RootfsSize) {
		return nil, fmt.Errorf("mtd%02d.bin size mismatch: got %d bytes, expected %d", profile.RootfsMTD, len(rootfs), device.RootfsSize)
	}

	rep.UBootBanner = extractPrintableBanner(uboot, []byte("U-Boot 2012.07"))
	if rep.UBootBanner == "" {
		rep.UBootBanner = extractPrintableBanner(uboot, []byte("U-Boot "))
	}
	rep.IsUBoot201207 = bytes.Contains(uboot, []byte("U-Boot 2012.07"))
	rep.IsVodafoneDE = bytes.Contains(uboot, []byte("VDFDE_CPE"))
	rep.HasBootIPQ = bytes.Contains(uboot, []byte("bootipq"))

	if !rep.IsUBoot201207 {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("U-Boot 2012.07 banner not detected in mtd%02d.bin — verify bootloader compatibility before flashing.", profile.UBootMTD))
	}
	if profile.ID == device.MF289F && !rep.IsVodafoneDE {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("Vodafone DE build marker (VDFDE_CPE) not found in mtd%02d.bin — non-DE regional firmwares may differ.", profile.UBootMTD))
	}

	art2gPopulated := !isAllFF(art[0x1000 : 0x1000+256])
	art5gPopulated := !isAllFF(art[0x5000 : 0x5000+256])
	artPciePopulated := !isAllFF(art[0x9000 : 0x9000+256])
	rep.ARTValid = art2gPopulated && art5gPopulated
	if !rep.ARTValid {
		return nil, fmt.Errorf("mtd%02d.bin (0:ART) appears blank or invalid at Wi-Fi calibration offsets 0x1000/0x5000", profile.ARTMTD)
	}
	if profile.ID == device.MF286D {
		rep.HardwareVariant = "MF286D"
	} else if artPciePopulated {
		rep.HardwareVariant = "Ver.A(T1)"
	} else {
		rep.HardwareVariant = "Ver.A(T2)"
	}

	rep.RootfsHasUBI = bytes.Contains(rootfs[:min(len(rootfs), 512*1024)], []byte("UBI#"))
	fitMagic := []byte{0xd0, 0x0d, 0xfe, 0xed}
	rep.RootfsHasRawFIT = bytes.Contains(rootfs[:min(len(rootfs), 2*1024*1024)], fitMagic)
	if !rep.RootfsHasRawFIT {
		// UBI wear-leveling can place LEB 0 of ubi0_0 anywhere in rootfs.
		// On 128 KiB PEB / 2 KiB page SPI-NAND, UBI LEB data starts at PEB offset 0x1000.
		const pebSize = 131072
		const lebDataOff = 4096
		for off := lebDataOff; off+4 <= len(rootfs); off += pebSize {
			if bytes.Equal(rootfs[off:off+4], fitMagic) {
				rep.RootfsHasRawFIT = true
				break
			}
		}
	}
	// Legacy fields remain aliases for callers and v1 manifests.
	rep.MTD17HasUBI = rep.RootfsHasUBI
	rep.MTD17HasRawFIT = rep.RootfsHasRawFIT
	if !rep.RootfsHasUBI {
		return nil, fmt.Errorf("mtd%02d.bin does not contain a UBI# header", profile.RootfsMTD)
	}
	if !rep.RootfsHasRawFIT {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("Raw FIT magic (0xd00dfeed) not found in mtd%02d.bin — confirm the live stock ubi0_0 format before Stage 1.", profile.RootfsMTD))
	}

	return rep, nil
}

// AuditBackupBytes preserves the original MF289F API.
func AuditBackupBytes(mtd06, mtd09, mtd17 []byte) (*BackupAuditReport, error) {
	profile, _ := device.ByID(device.MF289F)
	return AuditBackupBytesForProfile(profile, mtd06, mtd09, mtd17)
}

// AuditBackupDirForProfile reads the role partitions selected by profile.
func AuditBackupDirForProfile(dir string, profile device.Profile) (*BackupAuditReport, error) {
	ubootFile := fmt.Sprintf("mtd%02d.bin", profile.UBootMTD)
	artFile := fmt.Sprintf("mtd%02d.bin", profile.ARTMTD)
	rootfsFile := fmt.Sprintf("mtd%02d.bin", profile.RootfsMTD)
	uboot, err := os.ReadFile(filepath.Join(dir, ubootFile))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", ubootFile, err)
	}
	art, err := os.ReadFile(filepath.Join(dir, artFile))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", artFile, err)
	}
	rootfs, err := os.ReadFile(filepath.Join(dir, rootfsFile))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", rootfsFile, err)
	}
	return AuditBackupBytesForProfile(profile, uboot, art, rootfs)
}

// AuditBackupDir preserves the original MF289F API.
func AuditBackupDir(dir string) (*BackupAuditReport, error) {
	profile, _ := device.ByID(device.MF289F)
	return AuditBackupDirForProfile(dir, profile)
}
