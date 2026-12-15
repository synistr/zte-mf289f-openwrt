package images

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/device"
	"github.com/synistr/zte-mf289f-openwrt/flasher/internal/fit"
)

const (
	MaxImageBytes = int64(32 * 1024 * 1024) // 32 MiB cap (the rootfs MTD is 29 MiB)
)

// Client manages downloading and verifying official OpenWrt images
// and optionally building personalized sysupgrade images via OpenWrt ASU.
type Client struct {
	HTTPClient     *http.Client
	ReleaseBaseURL string // Optional override (mainly for tests); empty uses ReleaseBaseURLFor(version)
	ASUBaseURL     string
	PollInterval   time.Duration
}

// NewClient constructs a Client pointing at official OpenWrt endpoints.
func NewClient() *Client {
	return &Client{
		HTTPClient: &http.Client{
			Timeout: 5 * time.Minute,
		},
		ASUBaseURL:   OfficialASUBaseURL,
		PollInterval: 3 * time.Second,
	}
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 5 * time.Minute}
}

func (c *Client) releaseBaseFor(version string) string {
	if c.ReleaseBaseURL != "" {
		return strings.TrimRight(c.ReleaseBaseURL, "/")
	}
	return ReleaseBaseURLFor(version)
}

func (c *Client) asuBase() string {
	if c.ASUBaseURL != "" {
		return strings.TrimRight(c.ASUBaseURL, "/")
	}
	return OfficialASUBaseURL
}

func (c *Client) pollInterval() time.Duration {
	if c.PollInterval > 0 {
		return c.PollInterval
	}
	return 3 * time.Second
}

var sha256HexRe = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// ParseSHA256Sums extracts the expected SHA-256 hex digest for filename from an OpenWrt sha256sums file.
func ParseSHA256Sums(text, filename string) (string, error) {
	for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		hash := strings.ToLower(fields[0])
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(name, "./")
		if name == filename && sha256HexRe.MatchString(hash) {
			return hash, nil
		}
	}
	return "", fmt.Errorf("filename %q not found in upstream sha256sums", filename)
}

// CheckSelectedSysupgrade ensures the permanent image is still available
// and byte-identical to the audited selection before committing to Stage 1.
// Stage 2 additionally reopens and audits the image before transferring it.
func CheckSelectedSysupgrade(image *fit.SysupgradeReport) error {
	if image == nil || !sha256HexRe.MatchString(image.SHA256) {
		return errors.New("select and verify the permanent OpenWrt image before Stage 1")
	}
	info, err := os.Stat(image.Path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != image.Size || info.Size() > MaxImageBytes {
		return errors.New("the selected sysupgrade is missing or changed in size, select and verify it again")
	}
	digest, err := fileSHA256(image.Path)
	if err != nil {
		return fmt.Errorf("recheck selected sysupgrade: %w", err)
	}
	if digest != image.SHA256 {
		return errors.New("sysupgrade SHA-256 changed since verification, select and verify it again")
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (c *Client) fetchText(ctx context.Context, url string, maxBytes int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "mf289f-flasher/1.0")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s returned HTTP %d", url, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (c *Client) downloadToFile(ctx context.Context, url, tmpPath, expectedSHA256 string, onProgress func(got, total int64)) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "mf289f-flasher/1.0")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s returned HTTP %d", url, resp.StatusCode)
	}
	if resp.ContentLength > MaxImageBytes {
		return "", fmt.Errorf("remote file too large (%d bytes > max %d)", resp.ContentLength, MaxImageBytes)
	}

	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return "", fmt.Errorf("create temp file: %w", err)
	}

	h := sha256.New()
	buf := make([]byte, 32*1024)
	var received int64
	lastReport := time.Now()
	limited := io.LimitReader(resp.Body, MaxImageBytes+1)

	for {
		n, rerr := limited.Read(buf)
		if n > 0 {
			received += int64(n)
			if received > MaxImageBytes {
				_ = out.Close()
				_ = os.Remove(tmpPath)
				return "", fmt.Errorf("download exceeded safety cap (%d bytes)", MaxImageBytes)
			}
			chunk := buf[:n]
			if _, werr := out.Write(chunk); werr != nil {
				_ = out.Close()
				_ = os.Remove(tmpPath)
				return "", fmt.Errorf("write temp file: %w", werr)
			}
			_, _ = h.Write(chunk)
			if onProgress != nil && (time.Since(lastReport) >= 150*time.Millisecond || (resp.ContentLength > 0 && received >= resp.ContentLength)) {
				onProgress(received, resp.ContentLength)
				lastReport = time.Now()
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			_ = out.Close()
			_ = os.Remove(tmpPath)
			return "", fmt.Errorf("download stream failed: %w", rerr)
		}
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}

	gotSHA := hex.EncodeToString(h.Sum(nil))
	if expectedSHA256 != "" && !strings.EqualFold(gotSHA, expectedSHA256) {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("SHA-256 mismatch for %s: got %s, expected %s", url, gotSHA, expectedSHA256)
	}
	return gotSHA, nil
}

// DownloadOfficialInitramfs downloads the default official OpenWrt initramfs-zImage.itb.
func (c *Client) DownloadOfficialInitramfs(ctx context.Context, destDir string, onProgress func(got, total int64), onLog func(string)) (*fit.InitramfsReport, error) {
	return c.DownloadOfficialInitramfsForVersion(ctx, DefaultOpenWrtVersion, destDir, onProgress, onLog)
}

// DownloadOfficialInitramfsForVersion downloads the unmodified official OpenWrt initramfs-zImage.itb
// for version, verifies its SHA-256 against upstream sha256sums, and runs strict FIT verification.
func (c *Client) DownloadOfficialInitramfsForVersion(ctx context.Context, version, destDir string, onProgress func(got, total int64), onLog func(string)) (*fit.InitramfsReport, error) {
	return c.DownloadOfficialInitramfsForDeviceVersion(ctx, version, device.MF289F, destDir, onProgress, onLog)
}

// DownloadOfficialInitramfsForDeviceVersion downloads and verifies one supported device image.
func (c *Client) DownloadOfficialInitramfsForDeviceVersion(ctx context.Context, version, deviceID, destDir string, onProgress func(got, total int64), onLog func(string)) (*fit.InitramfsReport, error) {
	ver, err := ValidateVersion(version)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(destDir, 0700); err != nil {
		return nil, fmt.Errorf("create image dir: %w", err)
	}
	emit := func(msg string) {
		if onLog != nil {
			onLog(msg)
		}
	}

	filename, err := InitramfsFilenameForDevice(ver, deviceID)
	if err != nil {
		return nil, err
	}
	base := c.releaseBaseFor(ver)
	sumsURL := base + "/sha256sums"
	emit("Fetching upstream sha256sums from " + sumsURL + " ...")
	sumsText, err := c.fetchText(ctx, sumsURL, 512*1024)
	if err != nil {
		return nil, fmt.Errorf("fetch upstream sha256sums: %w", err)
	}
	wantSHA, err := ParseSHA256Sums(sumsText, filename)
	if err != nil {
		return nil, err
	}
	emit(fmt.Sprintf("Expected upstream SHA-256: %s", wantSHA))

	dstPath := filepath.Join(destDir, filename)
	if existingSHA, err := fileSHA256(dstPath); err == nil && strings.EqualFold(existingSHA, wantSHA) {
		if rep, verr := fit.VerifyInitramfsForProfile(dstPath, deviceID, false); verr == nil {
			emit(fmt.Sprintf("Verified existing OpenWrt %s initramfs on disk.", ver))
			return rep, nil
		}
	}

	imgURL := base + "/" + filename
	tmpPath := dstPath + ".tmp"
	emit(fmt.Sprintf("Downloading official OpenWrt %s initramfs from %s ...", ver, imgURL))
	if _, err := c.downloadToFile(ctx, imgURL, tmpPath, wantSHA, onProgress); err != nil {
		return nil, err
	}
	emit("SHA-256 matches upstream sha256sums. Verifying FIT structure and embedded device identity...")

	rep, err := fit.VerifyInitramfsForProfile(tmpPath, deviceID, false)
	if err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("offline FIT verification failed: %w", err)
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	rep.Path = dstPath
	emit(fmt.Sprintf("initramfs VERIFIED_OK: %d B, %d LEBs, hashes=%v, load=%v", rep.Size, rep.NeededLEBs, rep.FIT.HashAlgos, rep.FIT.KernelLoads))
	return rep, nil
}

// DownloadOfficialSysupgrade downloads the default official OpenWrt squashfs-sysupgrade.bin.
func (c *Client) DownloadOfficialSysupgrade(ctx context.Context, destDir string, onProgress func(got, total int64), onLog func(string)) (*fit.SysupgradeReport, error) {
	return c.DownloadOfficialSysupgradeForVersion(ctx, DefaultOpenWrtVersion, destDir, onProgress, onLog)
}

// DownloadOfficialSysupgradeForVersion downloads the standard official OpenWrt squashfs-sysupgrade.bin
// for version, verifies its SHA-256 against upstream sha256sums, and runs strict offline sysupgrade verification.
func (c *Client) DownloadOfficialSysupgradeForVersion(ctx context.Context, version, destDir string, onProgress func(got, total int64), onLog func(string)) (*fit.SysupgradeReport, error) {
	return c.DownloadOfficialSysupgradeForDeviceVersion(ctx, version, device.MF289F, destDir, onProgress, onLog)
}

// DownloadOfficialSysupgradeForDeviceVersion downloads and verifies one supported device image.
func (c *Client) DownloadOfficialSysupgradeForDeviceVersion(ctx context.Context, version, deviceID, destDir string, onProgress func(got, total int64), onLog func(string)) (*fit.SysupgradeReport, error) {
	ver, err := ValidateVersion(version)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(destDir, 0700); err != nil {
		return nil, fmt.Errorf("create image dir: %w", err)
	}
	emit := func(msg string) {
		if onLog != nil {
			onLog(msg)
		}
	}

	filename, err := SysupgradeFilenameForDevice(ver, deviceID)
	if err != nil {
		return nil, err
	}
	base := c.releaseBaseFor(ver)
	sumsURL := base + "/sha256sums"
	emit("Fetching upstream sha256sums from " + sumsURL + " ...")
	sumsText, err := c.fetchText(ctx, sumsURL, 512*1024)
	if err != nil {
		return nil, fmt.Errorf("fetch upstream sha256sums: %w", err)
	}
	wantSHA, err := ParseSHA256Sums(sumsText, filename)
	if err != nil {
		return nil, err
	}

	dstPath := filepath.Join(destDir, filename)
	if existingSHA, err := fileSHA256(dstPath); err == nil && strings.EqualFold(existingSHA, wantSHA) {
		if rep, verr := fit.VerifySysupgradeForBuild(dstPath, deviceID, ver, ""); verr == nil {
			emit(fmt.Sprintf("Verified existing OpenWrt %s sysupgrade on disk.", ver))
			return rep, nil
		}
	}

	imgURL := base + "/" + filename
	tmpPath := dstPath + ".tmp"
	emit(fmt.Sprintf("Downloading official OpenWrt %s sysupgrade from %s ...", ver, imgURL))
	if _, err := c.downloadToFile(ctx, imgURL, tmpPath, wantSHA, onProgress); err != nil {
		return nil, err
	}
	rep, err := fit.VerifySysupgradeForBuild(tmpPath, deviceID, ver, "")
	if err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("offline sysupgrade verification failed: %w", err)
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	rep.Path = dstPath
	emit(fmt.Sprintf("sysupgrade VERIFIED_OK: %d B, kernel=%d B, root=%d B, %s_packages=%d, FIT_hashes_verified=%d, headroom=%.2f MiB",
		rep.Size, rep.KernelSize, rep.RootSize, rep.RootfsPackageManager, rep.RootfsPackageCount, rep.FIT.VerifiedHashNodes, float64(rep.HeadroomBytes)/1048576.0))
	return rep, nil
}

type asuBuildRequest struct {
	Distro       string   `json:"distro"`
	Version      string   `json:"version"`
	Target       string   `json:"target"`
	Profile      string   `json:"profile"`
	Packages     []string `json:"packages"`
	DiffPackages bool     `json:"diff_packages"`
	Defaults     string   `json:"defaults"`
	Client       string   `json:"client"`
}

type asuImageEntry struct {
	Filesystem string `json:"filesystem"`
	Name       string `json:"name"`
	SHA256     string `json:"sha256"`
	Type       string `json:"type"`
}

type asuBuildResponse struct {
	Detail             string          `json:"detail"`
	ImageBuilderStatus string          `json:"imagebuilder_status"`
	Status             int             `json:"status"`
	RequestHash        string          `json:"request_hash"`
	BinDir             string          `json:"bin_dir"`
	VersionNumber      string          `json:"version_number"`
	Target             string          `json:"target"`
	Images             []asuImageEntry `json:"images"`
}

var safePkgRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
var safeASUPathPartRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

type openWrtProfilesManifest struct {
	Version         string   `json:"version_number"`
	Target          string   `json:"target"`
	DefaultPackages []string `json:"default_packages"`
	Profiles        map[string]struct {
		DevicePackages []string `json:"device_packages"`
	} `json:"profiles"`
}

// asuPackagePlan obtains the release-native default and device packages from
// OpenWrt's profiles.json. The request itself contains only additions and uses
// diff_packages=false, while required contains everything that must be present
// in the returned rootfs. Sending additions with absolute mode is what produced
// the unusable issue #2 image.
func (c *Client) asuPackagePlan(ctx context.Context, version string, profile device.Profile, extraPackages []string) (requested, required []string, err error) {
	baseURL := c.releaseBaseFor(version)
	manifestURL := baseURL + "/profiles.json"
	raw, err := c.fetchText(ctx, manifestURL, 8*1024*1024)
	if err != nil {
		return nil, nil, fmt.Errorf("fetch OpenWrt profile package manifest: %w", err)
	}
	sums, err := c.fetchText(ctx, baseURL+"/sha256sums", 512*1024)
	if err != nil {
		return nil, nil, fmt.Errorf("fetch checksum for OpenWrt profile package manifest: %w", err)
	}
	wantSHA, err := ParseSHA256Sums(sums, "profiles.json")
	if err != nil {
		return nil, nil, fmt.Errorf("verify OpenWrt profile package manifest: %w", err)
	}
	gotSHA := sha256.Sum256([]byte(raw))
	if !strings.EqualFold(hex.EncodeToString(gotSHA[:]), wantSHA) {
		return nil, nil, fmt.Errorf("OpenWrt profiles.json SHA-256 mismatch: got %s, expected %s", hex.EncodeToString(gotSHA[:]), wantSHA)
	}
	var manifest openWrtProfilesManifest
	if err := json.Unmarshal([]byte(raw), &manifest); err != nil {
		return nil, nil, fmt.Errorf("decode OpenWrt profile package manifest: %w", err)
	}
	if manifest.Version != version || manifest.Target != TargetPlatform {
		return nil, nil, fmt.Errorf("OpenWrt profiles.json has version %q and target %q, expected %s %s", manifest.Version, manifest.Target, version, TargetPlatform)
	}
	profileManifest, ok := manifest.Profiles[profile.OpenWrtProfile]
	if !ok {
		return nil, nil, fmt.Errorf("OpenWrt %s profiles.json has no %s profile", version, profile.OpenWrtProfile)
	}
	if len(profileManifest.DevicePackages) == 0 {
		return nil, nil, fmt.Errorf("OpenWrt %s profiles.json has no device packages for %s", version, profile.OpenWrtProfile)
	}
	if len(manifest.DefaultPackages) == 0 {
		return nil, nil, fmt.Errorf("OpenWrt %s profiles.json has no default package set", version)
	}

	seenRequired := make(map[string]bool)
	seenRequested := make(map[string]bool)
	add := func(raw string, callerSupplied bool, includeInRequest bool) error {
		pkg := strings.TrimSpace(raw)
		if pkg == "" && !callerSupplied {
			return errors.New("OpenWrt profiles.json contains an empty package name")
		}
		if pkg == "" {
			return nil
		}
		if !safePkgRe.MatchString(pkg) {
			if callerSupplied {
				return fmt.Errorf("invalid extra package name %q", pkg)
			}
			return fmt.Errorf("unsafe package name %q in OpenWrt profiles.json", pkg)
		}
		if !seenRequired[pkg] {
			seenRequired[pkg] = true
			required = append(required, pkg)
		}
		if includeInRequest && !seenRequested[pkg] {
			seenRequested[pkg] = true
			requested = append(requested, pkg)
		}
		return nil
	}
	for _, source := range [][]string{manifest.DefaultPackages, profileManifest.DevicePackages} {
		for _, pkg := range source {
			if err := add(pkg, false, false); err != nil {
				return nil, nil, err
			}
		}
	}
	for _, source := range []struct {
		packages       []string
		callerSupplied bool
	}{{AddedPackages(), false}, {extraPackages, true}} {
		for _, pkg := range source.packages {
			if err := add(pkg, source.callerSupplied, true); err != nil {
				return nil, nil, err
			}
		}
	}
	return requested, required, nil
}

const (
	asuTLSAlias      = "libustream-mbedtls"
	asuTLSPackage    = "libustream-mbedtls20201210"
	asuSectionDetail = "Error: Impossible package selection: missing (openwrt:section)"
)

var errASUSection = errors.New("ASU could not resolve the package selection (openwrt:section)")

// Keep actionable package diagnostics without forwarding arbitrary server output.
var asuPackageFailure = regexp.MustCompile(`^Error: Impossible package selection:( (missing|conflicts|wget-fails) \([A-Za-z0-9._+:, -]+\))+$`)

// The 25.12.6 ImageBuilder can read the section tag as part of the ABI
// suffix (openwrt/asu#1684). Only replace the verified profile's alias.
func (r asuBuildRequest) canRetrySection(required []string) bool {
	return r.Version == "25.12.6" && r.Target == "ipq40xx/generic" &&
		(r.Profile == "zte_mf289f" || r.Profile == "zte_mf286d") && !r.DiffPackages &&
		slices.Contains(required, asuTLSAlias) && !slices.Contains(r.Packages, asuTLSAlias) &&
		!slices.Contains(required, asuTLSPackage)
}

// ASU can return a cached failure on submission or a fresh one while polling.
// Never log the full response. It can echo the first-boot script and Wi-Fi key.
func readASUResponse(resp *http.Response, requestHash string) (*asuBuildResponse, error) {
	defer resp.Body.Close()
	const limit = 4 * 1024 * 1024
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read ASU response: %w", err)
	}
	if len(raw) > limit {
		return nil, errors.New("ASU response too large")
	}
	var result asuBuildResponse
	code := resp.StatusCode
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("invalid ASU response (HTTP %d): %w", code, err)
	}
	if requestHash != "" && result.RequestHash != "" && result.RequestHash != requestHash {
		return nil, errors.New("ASU poll response returned a different request_hash")
	}
	detail := strings.TrimSpace(result.Detail)
	if result.ImageBuilderStatus == "failed" && len(result.Images) == 0 &&
		(code == http.StatusInternalServerError || code == http.StatusOK) &&
		(result.Status == 0 || result.Status == http.StatusInternalServerError) &&
		detail == asuSectionDetail {
		return nil, errASUSection
	}
	if (code != http.StatusOK && code != http.StatusAccepted) || result.Status >= 400 || result.ImageBuilderStatus == "failed" {
		if len(detail) <= 512 && asuPackageFailure.MatchString(detail) {
			return nil, fmt.Errorf("ASU build failed (HTTP %d): %s", code, detail)
		}
		return nil, fmt.Errorf("ASU build failed (HTTP %d)", code)
	}
	if result.RequestHash == "" {
		result.RequestHash = requestHash
	}
	if result.RequestHash == "" {
		return nil, errors.New("ASU response missing request_hash")
	}
	if !safeASUPathPartRe.MatchString(result.RequestHash) {
		return nil, fmt.Errorf("ASU response has unsafe request_hash %q", result.RequestHash)
	}
	return &result, nil
}

func (c *Client) requestASUBuild(ctx context.Context, payload asuBuildRequest, emit func(string)) (*asuBuildResponse, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	buildURL := c.asuBase() + "/api/v1/build"
	emit(fmt.Sprintf("Starting OpenWrt %s custom image build at %s with %d package selections...", payload.Version, buildURL, len(payload.Packages)))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, buildURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	var requestHash string
	for polls := 0; ; polls++ {
		req.Header.Set("User-Agent", payload.Client)
		resp, err := c.httpClient().Do(req)
		if err != nil {
			return nil, fmt.Errorf("ASU build request failed: %w", err)
		}
		result, err := readASUResponse(resp, requestHash)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusOK && (result.ImageBuilderStatus == "done" || len(result.Images) > 0) {
			return result, nil
		}
		if polls >= 120 {
			return nil, errors.New("ASU build timed out waiting for completion")
		}
		requestHash = result.RequestHash
		status := result.ImageBuilderStatus
		if status == "" {
			status = "waiting"
		}
		emit(fmt.Sprintf("ASU Build %s: status=%s...", requestHash[:min(12, len(requestHash))], status))
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(c.pollInterval()):
		}
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, buildURL+"/"+requestHash, nil)
		if err != nil {
			return nil, err
		}
	}
}

// BuildCustomSysupgradeASU builds a personalized squashfs-sysupgrade.bin for the default OpenWrt version.
func (c *Client) BuildCustomSysupgradeASU(
	ctx context.Context,
	destDir string,
	wifiCfg WifiDefaultsConfig,
	extraPackages []string,
	onProgress func(got, total int64),
	onLog func(string),
) (*fit.SysupgradeReport, error) {
	return c.BuildCustomSysupgradeASUForVersion(ctx, DefaultOpenWrtVersion, destDir, wifiCfg, extraPackages, onProgress, onLog)
}

// BuildCustomSysupgradeASUForVersion requests a personalized OpenWrt squashfs-sysupgrade.bin
// for version from the official OpenWrt Attended Sysupgrade server using the legacy MF289F defaults.
// and race-free Wi-Fi + 4-core tuning first-boot script, verifies SHA-256, and runs offline FIT/SquashFS checks.
func (c *Client) BuildCustomSysupgradeASUForVersion(
	ctx context.Context,
	version string,
	destDir string,
	wifiCfg WifiDefaultsConfig,
	extraPackages []string,
	onProgress func(got, total int64),
	onLog func(string),
) (*fit.SysupgradeReport, error) {
	return c.BuildCustomSysupgradeASUForDeviceVersion(ctx, version, device.MF289F, destDir, wifiCfg, extraPackages, onProgress, onLog)
}

// BuildCustomSysupgradeASUForDeviceVersion requests and verifies an image for one device profile.
func (c *Client) BuildCustomSysupgradeASUForDeviceVersion(
	ctx context.Context,
	version, deviceID string,
	destDir string,
	wifiCfg WifiDefaultsConfig,
	extraPackages []string,
	onProgress func(got, total int64),
	onLog func(string),
) (*fit.SysupgradeReport, error) {
	ver, err := ValidateVersion(version)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(destDir, 0700); err != nil {
		return nil, fmt.Errorf("create image dir: %w", err)
	}
	emit := func(msg string) {
		if onLog != nil {
			onLog(msg)
		}
	}

	profile, ok := device.ByID(deviceID)
	if !ok {
		return nil, fmt.Errorf("unsupported device profile %q", deviceID)
	}
	wifiCfg = DefaultsForDevice(wifiCfg, deviceID)
	defaultsScript, err := RenderFirstBootDefaults(wifiCfg)
	if err != nil {
		return nil, fmt.Errorf("invalid Wi-Fi defaults config: %w", err)
	}

	pkgs, requiredPkgs, err := c.asuPackagePlan(ctx, ver, profile, extraPackages)
	if err != nil {
		return nil, err
	}

	payload := asuBuildRequest{
		Distro:       "openwrt",
		Version:      ver,
		Target:       TargetPlatform,
		Profile:      profile.OpenWrtProfile,
		Packages:     pkgs,
		DiffPackages: false,
		Defaults:     defaultsScript,
		Client:       "mf289f-flasher/1.0",
	}
	parsed, err := c.requestASUBuild(ctx, payload, emit)
	if errors.Is(err, errASUSection) && payload.canRetrySection(requiredPkgs) {
		// Replace only the manifest's alias. Keep the original requirements and
		// additionally demand the exact ABI package in the downloaded SquashFS.
		payload.Packages = append(pkgs, "-"+asuTLSAlias, asuTLSPackage)
		requiredPkgs = append(requiredPkgs, asuTLSPackage)
		emit("ASU reported openwrt:section. Retrying once with " + asuTLSPackage + ".")
		parsed, err = c.requestASUBuild(ctx, payload, emit)
	}
	if err != nil {
		return nil, err
	}

	if parsed.ImageBuilderStatus != "done" {
		return nil, fmt.Errorf("ASU returned images without a completed build status: %q", parsed.ImageBuilderStatus)
	}
	if parsed.VersionNumber != ver {
		return nil, fmt.Errorf("ASU returned unexpected OpenWrt version %q (expected %q)", parsed.VersionNumber, ver)
	}
	if parsed.Target != TargetPlatform {
		return nil, fmt.Errorf("ASU returned unexpected target %q (expected %q)", parsed.Target, TargetPlatform)
	}

	var sysImg *asuImageEntry
	for i := range parsed.Images {
		if parsed.Images[i].Type == "sysupgrade" && parsed.Images[i].Filesystem == "squashfs" {
			sysImg = &parsed.Images[i]
			break
		}
	}
	if sysImg == nil {
		return nil, errors.New("ASU build succeeded but no squashfs sysupgrade image found in manifest")
	}
	if !sha256HexRe.MatchString(sysImg.SHA256) {
		return nil, fmt.Errorf("ASU image manifest has invalid SHA-256 %q", sysImg.SHA256)
	}

	cleanName := filepath.Base(sysImg.Name)
	if cleanName != sysImg.Name || !safeASUPathPartRe.MatchString(cleanName) || strings.Contains(cleanName, "..") || !strings.HasSuffix(cleanName, ".bin") {
		return nil, fmt.Errorf("unsafe image filename from ASU: %q", sysImg.Name)
	}
	binDir := parsed.BinDir
	if binDir == "" {
		binDir = parsed.RequestHash
	}
	cleanBinDir := filepath.Base(binDir)
	if cleanBinDir != binDir || !safeASUPathPartRe.MatchString(cleanBinDir) || strings.Contains(cleanBinDir, "..") {
		return nil, fmt.Errorf("unsafe bin_dir from ASU: %q", binDir)
	}

	dlURL := fmt.Sprintf("%s/store/%s/%s", c.asuBase(), cleanBinDir, cleanName)
	dstPath := filepath.Join(destDir, cleanName)
	tmpPath := dstPath + ".tmp"
	emit("ASU build finished. Downloading " + cleanName + " ...")
	if _, err := c.downloadToFile(ctx, dlURL, tmpPath, sysImg.SHA256, onProgress); err != nil {
		return nil, err
	}
	emit("SHA-256 verified against ASU manifest. Checking FIT, SquashFS, release and first-boot defaults...")

	rep, err := fit.VerifySysupgradeForBuild(tmpPath, deviceID, ver, defaultsScript)
	if err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("ASU sysupgrade failed offline verification: %w", err)
	}
	installed := make(map[string]bool, len(rep.RootfsPackages))
	for _, pkg := range rep.RootfsPackages {
		installed[pkg] = true
	}
	var missingRequired []string
	for _, pkg := range requiredPkgs {
		if !asuSelectionInstalled(installed, pkg) {
			missingRequired = append(missingRequired, pkg)
		}
	}
	if len(missingRequired) > 0 {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("ASU sysupgrade omitted required profile or requested packages: %s", strings.Join(missingRequired, ", "))
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	rep.Path = dstPath
	emit(fmt.Sprintf("Custom-sysupgrade VERIFIED_OK: %s (%d B, %s_packages=%d, FIT_hashes_verified=%d, headroom=%.2f MiB, hashes=%v)",
		cleanName, rep.Size, rep.RootfsPackageManager, rep.RootfsPackageCount, rep.FIT.VerifiedHashNodes, float64(rep.HeadroomBytes)/1048576.0, rep.FIT.HashAlgos))
	return rep, nil
}

// Some ImageBuilder selections resolve to versioned or provider package
// names in the installed package metadata. Keep this explicit: broad
// fuzzy matching could hide a genuinely omitted package.
func asuSelectionInstalled(installed map[string]bool, selection string) bool {
	if installed[selection] {
		return true
	}
	switch selection {
	case "libgcc":
		return installed["libgcc1"]
	case "nftables":
		return installed["nftables-json"]
	case asuTLSAlias:
		return installed[asuTLSPackage]
	}
	return false
}

// SaveUploadedImage safely saves an uploaded firmware image into destDir with size limits and filename sanitization.
func SaveUploadedImage(destDir, rawName string, r io.Reader, maxBytes int64) (string, error) {
	if maxBytes <= 0 || maxBytes > MaxImageBytes {
		maxBytes = MaxImageBytes
	}
	if err := os.MkdirAll(destDir, 0700); err != nil {
		return "", fmt.Errorf("create image dir: %w", err)
	}
	base := filepath.Base(strings.ReplaceAll(rawName, "\\", "/"))
	base = strings.Map(func(ch rune) rune {
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '_' || ch == '-' {
			return ch
		}
		return '_'
	}, base)
	if base == "" || base == "." || base == ".." {
		base = "uploaded-image.bin"
	}

	dstPath := filepath.Join(destDir, base)
	tmpPath := dstPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	n, err := io.Copy(f, io.LimitReader(r, maxBytes+1))
	cerr := f.Close()
	if err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if cerr != nil {
		_ = os.Remove(tmpPath)
		return "", cerr
	}
	if n > maxBytes {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("uploaded file exceeds maximum size (%d bytes)", maxBytes)
	}
	if n == 0 {
		_ = os.Remove(tmpPath)
		return "", errors.New("uploaded file is empty")
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return dstPath, nil
}
